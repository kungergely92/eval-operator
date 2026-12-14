package worker

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/kungergely92/eval-operator/internal/verify"
	"github.com/kungergely92/eval-operator/internal/verify/dafny"
)

const systemPrompt = `You are an expert in Dafny, a verification-aware programming language. ` +
	`You write code that the Dafny verifier accepts without any assume statements, axioms or attributes ` +
	`that disable verification.`

// buildPrompt returns the user message for one problem.
func buildPrompt(task verify.Task, problem string) string {
	switch task {
	case verify.TaskCompleteProof:
		return fmt.Sprintf(`The following Dafny program is correct, but Dafny cannot verify it yet.
Add the loop invariants, decreases clauses, assertions and lemmas needed for Dafny to verify it.
Do not change the code, the method signatures or the specifications (requires/ensures).

%s
Reply with the complete program in a single `+"```dafny"+` code block.`, fence(problem))
	default:
		return fmt.Sprintf(`Implement the method below so that Dafny verifies it against its specification.
Write only the method body: the statements that replace the line "%s".
Include any loop invariants and assertions the verifier needs inside the body.
Do not repeat the method signature or specification.

%s
Reply with the method body in a single `+"```dafny"+` code block.`, dafny.ImplementMarker, fence(problem))
	}
}

// maxFeedbackBytes caps the verifier output sent back to the model. The first
// errors are the useful ones; the rest mostly costs tokens.
const maxFeedbackBytes = 4 << 10

// buildRepairPrompt returns the user message that follows an answer that
// didn't verify: what went wrong, the verifier's own output, and what to
// reply with. It is the feedback half of a repair turn.
func buildRepairPrompt(task verify.Task, res verify.Result) string {
	var b strings.Builder
	switch res.Verdict {
	case verify.Rejected:
		fmt.Fprintf(&b, "Your answer was rejected: %s.\n", strings.TrimSuffix(res.Reason, "."))
		b.WriteString("Assume statements, axioms, attributes that weaken or switch off verification, " +
			"and changes to the given code or specifications are not allowed.\n")
	case verify.ResourceLimit:
		b.WriteString("The verifier ran out of its resource budget before it could finish checking your answer.\n" +
			"Make each proof step smaller: add intermediate assertions or helper lemmas.\n")
	case verify.InvalidProgram:
		b.WriteString("Your answer does not form a valid program, so nothing could be verified.\n")
	default:
		b.WriteString("Dafny could not verify your answer.\n")
	}

	if d := strings.TrimSpace(res.Diagnostics); d != "" {
		b.WriteString("\nVerifier output")
		if task != verify.TaskCompleteProof {
			b.WriteString(" (line numbers refer to the whole program, with your body in place)")
		}
		fmt.Fprintf(&b, ":\n```text\n%s\n```\n", truncateText(d, maxFeedbackBytes))
	} else if res.Reason != "" && res.Verdict != verify.Rejected {
		fmt.Fprintf(&b, "\nReason: %s\n", res.Reason)
	}

	b.WriteString("\nFix your answer. ")
	if task == verify.TaskCompleteProof {
		b.WriteString("Reply with the complete program in a single ```dafny code block.")
	} else {
		b.WriteString("Reply with the method body only, in a single ```dafny code block.")
	}
	return b.String()
}

func fence(code string) string {
	return "```dafny\n" + strings.TrimRight(code, "\n") + "\n```\n"
}

var codeBlock = regexp.MustCompile("(?s)```[a-zA-Z]*[ \t]*\n(.*?)```")

// extractAnswer pulls the code out of a model response: the first fenced code
// block, or the whole response if there is none.
//
// For TaskImplement, models often repeat the whole method despite being asked
// for the body. If the answer contains the problem's method header, only the
// text inside that method's braces is kept: the problem's own specification is
// always the one that gets verified.
func extractAnswer(task verify.Task, problem, response string) string {
	code := strings.TrimSpace(response)
	if m := codeBlock.FindStringSubmatch(response); m != nil {
		code = strings.TrimSpace(m[1])
	}
	if task == verify.TaskImplement || task == "" {
		if name := methodName(problem); name != "" {
			if body, ok := bodyOf(code, name); ok {
				return body
			}
		}
	}
	return code
}

var methodHeader = regexp.MustCompile(`\bmethod\s+([A-Za-z_][A-Za-z0-9_']*)`)

// methodName returns the name of the method containing the IMPLEMENT marker.
func methodName(problem string) string {
	at := strings.Index(problem, dafny.ImplementMarker)
	if at < 0 {
		return ""
	}
	matches := methodHeader.FindAllStringSubmatchIndex(problem[:at], -1)
	if len(matches) == 0 {
		return ""
	}
	last := matches[len(matches)-1]
	return problem[last[2]:last[3]]
}

// bodyOf returns the text between the braces of method name in code.
func bodyOf(code, name string) (string, bool) {
	re := regexp.MustCompile(`\bmethod\s+` + regexp.QuoteMeta(name) + `\b`)
	loc := re.FindStringIndex(code)
	if loc == nil {
		return "", false
	}
	open := strings.IndexByte(code[loc[1]:], '{')
	if open < 0 {
		return "", false
	}
	start := loc[1] + open
	depth := 0
	for i := start; i < len(code); i++ {
		switch code[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return strings.TrimSpace(code[start+1 : i]), true
			}
		}
	}
	return "", false
}
