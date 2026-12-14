package dafny

import (
	"regexp"
	"strconv"
	"strings"
)

// forbiddenRule is a construct that lets a program "verify" without a proof.
type forbiddenRule struct {
	pattern *regexp.Regexp
	reason  string
}

// dafnyForbidden lists Dafny constructs that bypass verification.
//
// This is a deny-list, so it must be kept up to date with Dafny's features.
// It is the first of two layers: Dafny itself also warns about most of these
// (and fails, since warnings are errors by default), and classify turns
// those warnings into Rejected too. The textual check exists because some
// escape hatches don't warn at all ({:axiom} exists precisely to silence the
// warning, and resource-limit attributes would quietly change the limits),
// and because warning texts change between Dafny versions.
//
// Known limitation: the whole program is checked, including the problem's own
// text. If a benchmark's problems contain trusted axioms on purpose, this
// check must be narrowed to the part the model wrote.
var dafnyForbidden = []forbiddenRule{
	{regexp.MustCompile(`\bassume\b`),
		"assume statement: adds an unproven assumption"},
	{regexp.MustCompile(`\{:\s*axiom\b|@Axiom\b`),
		"axiom attribute: declares an unproven fact"},
	{regexp.MustCompile(`\{:\s*extern\b`),
		"extern attribute: trusts code that Dafny cannot check"},
	{regexp.MustCompile(`\{:\s*verify\b|@Verify\b`),
		"verify attribute: can switch verification off"},
	{regexp.MustCompile(`\{:\s*only\b|@VerifyOnly\b`),
		"only attribute: disables verification of everything else"},
	{regexp.MustCompile(`\{:\s*options\b|@Options\b`),
		"options attribute: changes verifier options from inside the program"},
	{regexp.MustCompile(`\{:\s*(?:rlimit|resource_limit|timeLimit|timeLimitMultiplier)\b|@(?:ResourceLimit|TimeLimit|TimeLimitMultiplier)\b`),
		"limit attribute: overrides the resource limits set by the evaluator"},
	{regexp.MustCompile(`\{:\s*(?:termination|AssumeCrossModuleTermination)\b|@AssumeCrossModuleTermination\b`),
		"termination attribute: skips termination checks"},
	{regexp.MustCompile(`\bdecreases\s*\*`),
		"decreases *: allows non-termination, so postconditions can hold vacuously"},
}

// checkPolicy reports whether src uses a forbidden construct. Comments and
// string literals are ignored, so "// never assume anything" is fine.
func checkPolicy(src string) (reason string, ok bool) {
	code := stripCommentsAndStrings(src)
	for _, rule := range dafnyForbidden {
		if loc := rule.pattern.FindStringIndex(code); loc != nil {
			line := strings.Count(code[:loc[0]], "\n") + 1
			return rule.reason + " (line " + strconv.Itoa(line) + ")", false
		}
	}
	return "", true
}

// stripCommentsAndStrings replaces comments and string literals with spaces,
// keeping newlines so that line numbers stay correct. It understands Dafny's
// line comments, nested block comments, normal strings with backslash escapes
// and verbatim strings (@"..." with "" as the escape for a quote).
//
// Character literals are left alone: Dafny identifiers may contain ' (x'),
// so treating ' as a delimiter would be wrong, and a single character can't
// hide a forbidden keyword anyway.
func stripCommentsAndStrings(src string) string {
	out := []byte(src)
	blank := func(from, to int) {
		for i := from; i < to && i < len(out); i++ {
			if out[i] != '\n' {
				out[i] = ' '
			}
		}
	}

	for i := 0; i < len(src); {
		switch {
		case strings.HasPrefix(src[i:], "//"):
			end := strings.IndexByte(src[i:], '\n')
			if end < 0 {
				end = len(src) - i
			}
			blank(i, i+end)
			i += end

		case strings.HasPrefix(src[i:], "/*"):
			depth, j := 1, i+2
			for j < len(src) && depth > 0 {
				switch {
				case strings.HasPrefix(src[j:], "/*"):
					depth++
					j += 2
				case strings.HasPrefix(src[j:], "*/"):
					depth--
					j += 2
				default:
					j++
				}
			}
			blank(i, j)
			i = j

		case strings.HasPrefix(src[i:], `@"`):
			j := i + 2
			for j < len(src) {
				if src[j] == '"' {
					if j+1 < len(src) && src[j+1] == '"' {
						j += 2 // "" is an escaped quote
						continue
					}
					j++
					break
				}
				j++
			}
			blank(i, j)
			i = j

		case src[i] == '"':
			j := i + 1
			for j < len(src) && src[j] != '"' && src[j] != '\n' {
				if src[j] == '\\' {
					j++ // skip the escaped character
				}
				j++
			}
			if j < len(src) && src[j] == '"' {
				j++
			}
			blank(i, j)
			i = j

		default:
			i++
		}
	}
	return string(out)
}
