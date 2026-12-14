package dafny

import (
	"fmt"
	"strings"

	"github.com/kungergely92/eval-operator/internal/verify"
)

// ImplementMarker marks where an Implement answer goes in a Dafny problem.
const ImplementMarker = "// IMPLEMENT"

// Language is Dafny's verify.Language.
type Language struct{}

var _ verify.Language = Language{}

// Name implements verify.Language.
func (Language) Name() string { return "Dafny" }

// InsertBody implements verify.Language: it replaces the ImplementMarker line
// of problem with body.
func (Language) InsertBody(problem, body string) (string, *verify.Result, error) {
	lines := strings.Split(problem, "\n")
	at := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == ImplementMarker {
			if at >= 0 {
				return "", nil, fmt.Errorf("problem has more than one %q line", ImplementMarker)
			}
			at = i
		}
	}
	if at < 0 {
		return "", nil, fmt.Errorf("problem has no %q line", ImplementMarker)
	}

	// The body must stay inside the method: a "}" that closes the method
	// early would let the answer add declarations after it.
	depth := 0
	for _, c := range stripCommentsAndStrings(body) {
		switch c {
		case '{':
			depth++
		case '}':
			depth--
		}
		if depth < 0 {
			return "", &verify.Result{Verdict: verify.Rejected,
				Reason: "answer closes the method body early: it must contain only the body"}, nil
		}
	}
	if depth != 0 {
		return "", &verify.Result{Verdict: verify.InvalidProgram, Reason: "answer has unbalanced braces"}, nil
	}

	out := make([]string, 0, len(lines))
	out = append(out, lines[:at]...)
	out = append(out, body)
	out = append(out, lines[at+1:]...)
	return strings.Join(out, "\n"), nil, nil
}

// CheckProofOnly implements verify.Language: it reports whether answer equals
// problem once proof annotations are removed from both. Comments, string contents and whitespace are ignored.
//
// Removed as proof annotations: loop and method invariant/decreases clauses,
// assert statements (including "assert ... by { ... }"), calc blocks, reveal
// statements, ghost variables, and new lemma / ghost function / ghost
// predicate declarations together with calls to those lemmas. Everything
// else, including requires, ensures, modifies and reads clauses, must be
// unchanged: adding "requires false" would make any program verify.
func (Language) CheckProofOnly(problem, answer string) (reason string, ok bool) {
	want := stripProof(tokenize(problem))
	got := stripProof(tokenize(answer))
	for i := 0; i < len(want) || i < len(got); i++ {
		switch {
		case i >= len(got):
			return fmt.Sprintf("code changed: answer is missing %q", snippet(want, i)), false
		case i >= len(want):
			return fmt.Sprintf("code changed: answer adds %q", snippet(got, i)), false
		case want[i] != got[i]:
			return fmt.Sprintf("code changed: expected %q, got %q", snippet(want, i), snippet(got, i)), false
		}
	}
	return "", true
}

// snippet returns a few tokens starting at i, for error messages.
func snippet(toks []string, i int) string {
	end := min(i+6, len(toks))
	return strings.Join(toks[i:end], " ")
}

// tokenize splits Dafny source into identifier/number tokens and single
// punctuation characters, after removing comments and string contents.
func tokenize(src string) []string {
	code := stripCommentsAndStrings(src)
	var toks []string
	isWord := func(c byte) bool {
		return c == '_' || c == '\'' || c == '?' ||
			('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9')
	}
	for i := 0; i < len(code); {
		c := code[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case isWord(c):
			j := i
			for j < len(code) && isWord(code[j]) {
				j++
			}
			toks = append(toks, code[i:j])
			i = j
		default:
			toks = append(toks, string(c))
			i++
		}
	}
	return toks
}

// stripProof removes proof annotations from a token stream (see checkProofOnly).
func stripProof(toks []string) []string {
	lemmas := map[string]bool{}
	for i := 0; i+1 < len(toks); i++ {
		if toks[i] == "lemma" {
			lemmas[toks[i+1]] = true
		}
	}

	var out []string
	for i := 0; i < len(toks); {
		t := toks[i]
		switch {
		case t == "invariant" || t == "decreases":
			i = skipClause(toks, i+1)

		case t == "assert" || t == "reveal":
			i = skipStatement(toks, i+1)

		case t == "calc":
			i = skipBlock(toks, i+1)

		case t == "lemma":
			out = dropModifiers(out)
			i = skipBlock(toks, i+1)

		case t == "ghost" && i+1 < len(toks) && toks[i+1] == "var":
			i = skipStatement(toks, i+1)

		case t == "ghost" && i+1 < len(toks) &&
			(toks[i+1] == "function" || toks[i+1] == "predicate"):
			out = dropModifiers(out)
			i = skipBlock(toks, i+1)

		case lemmas[t] && atStatementStart(out):
			i = skipStatement(toks, i+1)

		default:
			out = append(out, t)
			i++
		}
	}
	return out
}

// dropModifiers removes declaration modifiers that belong to a removed
// declaration.
func dropModifiers(out []string) []string {
	for len(out) > 0 && (out[len(out)-1] == "static" || out[len(out)-1] == "ghost") {
		out = out[:len(out)-1]
	}
	return out
}

func atStatementStart(out []string) bool {
	if len(out) == 0 {
		return true
	}
	switch out[len(out)-1] {
	case ";", "{", "}":
		return true
	}
	return false
}

// skipClause skips a specification-style clause expression: up to the next
// top-level "{", ";" or clause keyword.
func skipClause(toks []string, i int) int {
	depth := 0
	for ; i < len(toks); i++ {
		switch t := toks[i]; t {
		case "(", "[":
			depth++
		case ")", "]":
			depth--
		case "{", ";", "invariant", "decreases", "modifies", "requires", "ensures", "reads":
			if depth == 0 {
				return i
			}
		}
	}
	return i
}

// skipStatement skips to just after the next top-level ";". An "assert ...
// by { ... }" has no ";": the statement ends with its block.
func skipStatement(toks []string, i int) int {
	depth := 0
	for ; i < len(toks); i++ {
		switch toks[i] {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			depth--
		case "by":
			if depth == 0 {
				return skipBlock(toks, i+1)
			}
		case ";":
			if depth == 0 {
				return i + 1
			}
		}
	}
	return i
}

// skipBlock skips to the first top-level "{" and then past its matching "}".
func skipBlock(toks []string, i int) int {
	depth := 0
	for ; i < len(toks); i++ {
		switch toks[i] {
		case "(", "[":
			depth++
		case ")", "]":
			depth--
		case "{":
			if depth == 0 {
				braces := 0
				for ; i < len(toks); i++ {
					switch toks[i] {
					case "{":
						braces++
					case "}":
						braces--
						if braces == 0 {
							return i + 1
						}
					}
				}
				return i
			}
		}
	}
	return i
}
