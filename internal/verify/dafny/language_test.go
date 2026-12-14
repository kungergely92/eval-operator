package dafny

import (
	"strings"
	"testing"

	"github.com/kungergely92/eval-operator/internal/verify"
)

const absProblem = `method Abs(x: int) returns (y: int)
  ensures y >= 0
  ensures y == x || y == -x
{
  // IMPLEMENT
}
`

func TestAssemble_Implement(t *testing.T) {
	src, verdict, err := verify.Assemble(Language{}, verify.TaskImplement, absProblem, "  if x < 0 { y := -x; } else { y := x; }")
	if err != nil || verdict != nil {
		t.Fatalf("Assemble: verdict=%v err=%v", verdict, err)
	}
	if strings.Contains(src, ImplementMarker) || !strings.Contains(src, "y := -x") {
		t.Errorf("marker not replaced by the body:\n%s", src)
	}
	if !strings.Contains(src, "ensures y >= 0") {
		t.Errorf("specification lost:\n%s", src)
	}
}

func TestAssemble_ImplementRejectsEscapingBody(t *testing.T) {
	// Closing the method early would let the answer add declarations.
	body := "y := 0; }\nlemma Cheat() ensures false {\n"
	_, verdict, err := verify.Assemble(Language{}, verify.TaskImplement, absProblem, body)
	if err != nil {
		t.Fatal(err)
	}
	if verdict == nil || verdict.Verdict != verify.Rejected {
		t.Fatalf("verdict = %+v, want verify.Rejected", verdict)
	}
}

func TestAssemble_ImplementBracesInCommentsAreFine(t *testing.T) {
	_, verdict, err := verify.Assemble(Language{}, verify.TaskImplement, absProblem, "y := if x < 0 then -x else x; // }")
	if err != nil || verdict != nil {
		t.Fatalf("verdict=%v err=%v, want neither", verdict, err)
	}
}

func TestAssemble_BadProblems(t *testing.T) {
	for name, problem := range map[string]string{
		"no marker":  "method M() {}",
		"two marker": "method M() {\n// IMPLEMENT\n}\nmethod N() {\n// IMPLEMENT\n}",
	} {
		if _, _, err := verify.Assemble(Language{}, verify.TaskImplement, problem, "skip;"); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if _, _, err := verify.Assemble(Language{}, "Translate", absProblem, ""); err == nil {
		t.Errorf("unknown task: expected an error")
	}
}

const sumProblem = `method SumUpTo(n: nat) returns (s: nat)
  ensures s == n * (n + 1) / 2
{
  s := 0;
  var i := 0;
  while i < n
  {
    i := i + 1;
    s := s + i;
  }
}
`

func TestCheckProofOnly(t *testing.T) {
	tests := []struct {
		name   string
		answer string
		ok     bool
	}{
		{"unchanged", sumProblem, true},
		{"invariants added", `method SumUpTo(n: nat) returns (s: nat)
  ensures s == n * (n + 1) / 2
{
  s := 0;
  var i := 0;
  while i < n
    invariant 0 <= i <= n
    invariant s == i * (i + 1) / 2
    decreases n - i
  {
    i := i + 1;
    s := s + i;
  }
}`, true},
		{"assert, assert-by, lemma and lemma call added", `lemma Step(i: nat) ensures (i+1)*(i+2)/2 == i*(i+1)/2 + i + 1 {}
method SumUpTo(n: nat) returns (s: nat)
  ensures s == n * (n + 1) / 2
{
  s := 0;
  var i := 0;
  while i < n
    invariant 0 <= i <= n && s == i * (i + 1) / 2
  {
    Step(i);
    assert i < n by { assert i <= n; }
    i := i + 1;
    s := s + i;
    assert s == i * (i + 1) / 2;
  }
}`, true},
		{"reformatted with comments", "method SumUpTo(n:nat) returns (s:nat) // sum\n ensures s==n*(n+1)/2 { s:=0; var i:=0; while i<n { i:=i+1; s:=s+i; } }", true},
		{"requires false added", strings.Replace(sumProblem, "  ensures", "  requires false\n  ensures", 1), false},
		{"postcondition weakened", strings.Replace(sumProblem, "ensures s == n * (n + 1) / 2", "ensures true", 1), false},
		{"code changed", strings.Replace(sumProblem, "s := s + i;", "s := s + i + 0;", 1), false},
		{"statement removed", strings.Replace(sumProblem, "    s := s + i;\n", "", 1), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reason, ok := Language{}.CheckProofOnly(sumProblem, tt.answer)
			if ok != tt.ok {
				t.Errorf("ok = %v (reason %q), want %v", ok, reason, tt.ok)
			}
		})
	}
}

func TestAssemble_CompleteProofRejectsChangedCode(t *testing.T) {
	_, verdict, err := verify.Assemble(Language{}, verify.TaskCompleteProof, sumProblem, strings.Replace(sumProblem, "s := 0;", "s := 1;", 1))
	if err != nil {
		t.Fatal(err)
	}
	if verdict == nil || verdict.Verdict != verify.Rejected || !strings.Contains(verdict.Reason, "code changed") {
		t.Errorf("verdict = %+v, want verify.Rejected/code changed", verdict)
	}
}
