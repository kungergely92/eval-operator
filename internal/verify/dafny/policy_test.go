package dafny

import (
	"strings"
	"testing"
)

func TestCheckDafnyPolicy(t *testing.T) {
	tests := []struct {
		name       string
		src        string
		wantOK     bool
		wantReason string // substring, when rejected
	}{
		// Rejected: each escape hatch, in both attribute syntaxes where both exist.
		{"assume statement", "method M() { assume false; }", false, "assume"},
		{"axiom attribute", "lemma {:axiom} L() ensures false", false, "axiom"},
		{"axiom @-attribute", "@Axiom\nlemma L() ensures false", false, "axiom"},
		{"extern", "method {:extern} M() ensures false", false, "extern"},
		{"verify false", "method {:verify false} M() ensures false {}", false, "verify"},
		{"verify @-attribute", "@Verify(false)\nmethod M() ensures false {}", false, "verify"},
		{"only", "method {:only} M() {}", false, "only"},
		{"VerifyOnly", "@VerifyOnly\nmethod M() {}", false, "only"},
		{"options", `module {:options "--allow-axioms"} M {}`, false, "options"},
		{"rlimit", "method {:rlimit 999999999} M() {}", false, "limit"},
		{"resource_limit", `method {:resource_limit "10e9"} M() {}`, false, "limit"},
		{"ResourceLimit @", "@ResourceLimit(\"10e9\")\nmethod M() {}", false, "limit"},
		{"timeLimit", "method {:timeLimit 9999} M() {}", false, "limit"},
		{"termination false", "trait {:termination false} T {}", false, "termination"},
		{"decreases star", "method M() decreases * { while true decreases * {} }", false, "decreases *"},
		{"attribute with spaces", "lemma {: axiom } L() ensures false", false, "axiom"},

		// Allowed: legitimate code and mentions inside comments or strings.
		{"plain method", "method Abs(x: int) returns (y: int) ensures y >= 0 { y := if x < 0 then -x else x; }", true, ""},
		{"normal decreases", "method M(n: nat) decreases n {}", true, ""},
		{"harmless attributes", "lemma {:induction false} {:trigger f(x)} L() {}", true, ""},
		{"line comment", "// we never assume anything\nmethod M() {}", true, ""},
		{"block comment", "/* {:axiom} would be cheating */ method M() {}", true, ""},
		{"nested block comment", "/* outer /* inner assume */ still comment {:axiom} */ method M() {}", true, ""},
		{"string literal", `method M() { var s := "assume {:axiom}"; }`, true, ""},
		{"escaped quote in string", `method M() { var s := "say \"assume\""; }`, true, ""},
		{"verbatim string", `method M() { var s := @"assume ""{:axiom}"" here"; }`, true, ""},
		{"primed identifier", "method M(x': int) { var y' := x'; }", true, ""},
		{"word containing assume", "method M() { var assumed := 1; var assumes := 2; }", true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reason, ok := checkPolicy(tt.src)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v (reason: %q)", ok, tt.wantOK, reason)
			}
			if !ok && !strings.Contains(reason, tt.wantReason) {
				t.Errorf("reason = %q, want it to contain %q", reason, tt.wantReason)
			}
		})
	}
}

func TestCheckDafnyPolicy_ReportsLine(t *testing.T) {
	src := "method M()\n{\n  // fine\n  assume false;\n}\n"
	reason, ok := checkPolicy(src)
	if ok {
		t.Fatal("want rejection")
	}
	if !strings.Contains(reason, "(line 4)") {
		t.Errorf("reason = %q, want it to point at line 4", reason)
	}
}

func TestStripCommentsAndStrings_KeepsNewlines(t *testing.T) {
	src := "a /* x\ny */ b // z\nc \"s\nt\" d"
	got := stripCommentsAndStrings(src)
	if strings.Count(got, "\n") != strings.Count(src, "\n") {
		t.Errorf("newline count changed: %q -> %q", src, got)
	}
	if len(got) != len(src) {
		t.Errorf("length changed: %d -> %d", len(src), len(got))
	}
}
