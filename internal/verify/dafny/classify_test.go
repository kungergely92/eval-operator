package dafny

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/kungergely92/eval-operator/internal/verify"
)

// The testdata/*.out and *.exit files are real `dafny verify` output, recorded
// with the version in testdata/dafny-version.txt. To re-record after a Dafny
// upgrade, run from testdata/:
//
//	for f in *.dfy; do
//	  lim=20000000; [ "$f" = out_of_resource.dfy ] && lim=1
//	  dafny verify --cores 1 --resource-limit "$lim" --verification-time-limit 0 "$f" > "${f%.dfy}.out" 2>&1
//	  echo $? > "${f%.dfy}.exit"
//	done
func TestClassifyDafny_RecordedOutput(t *testing.T) {
	tests := []struct {
		name       string
		want       verify.Verdict
		wantReason string // substring of the expected reason
	}{
		{"verified", verify.Verified, ""},
		{"failed", verify.Failed, "postcondition could not be proved"},
		{"parse_error", verify.InvalidProgram, "missing semicolon"},
		{"assume", verify.Rejected, "assume"},
		{"bodyless_lemma", verify.Rejected, "bodyless"},
		{"verify_false", verify.Rejected, "{:verify false}"},
		{"out_of_resource", verify.ResourceLimit, "out of resource"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output, exitCode := readRecording(t, tt.name)
			got, reason, err := classify(exitCode, output)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("verdict = %q, want %q (reason: %q)", got, tt.want, reason)
			}
			if !strings.Contains(reason, tt.wantReason) {
				t.Errorf("reason = %q, want it to contain %q", reason, tt.wantReason)
			}
		})
	}
}

func TestClassifyDafny_InfrastructureErrors(t *testing.T) {
	tests := []struct {
		name      string
		exitCode  int
		output    string
		isTimeout bool
	}{
		{"bad command line", 1, "Invalid option --resource-limt\n", false},
		{"killed by signal", -1, "", false},
		{"unknown exit code", 42, "something odd\n", false},
		{"solver exception", 4, "program.dfy(1,1): Error: Verification encountered solver exception (Abs)\n", false},
		{"per-proof time out", 4, "program.dfy(1,1): Error: Verification of 'Abs' timed out after 30 seconds.\n", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, _, err := classify(tt.exitCode, tt.output)
			if err == nil {
				t.Fatalf("got verdict %q, want an error", v)
			}
			if got := errors.Is(err, verify.ErrTimeout); got != tt.isTimeout {
				t.Errorf("errors.Is(err, ErrTimeout) = %v, want %v (err: %v)", got, tt.isTimeout, err)
			}
		})
	}
}

// Warnings that aren't about cheating still fail the program, because Dafny
// treats warnings as errors by default. They must not be reported as Rejected.
func TestClassifyDafny_OtherWarningsAreInvalidProgram(t *testing.T) {
	output := "program.dfy(3,4): Warning: this loop has no body\n\n" +
		"Dafny program verifier finished with 1 verified, 0 errors\n" +
		"Compilation failed because warnings were found and --allow-warnings is false\n"
	v, reason, err := classify(2, output)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v != verify.InvalidProgram {
		t.Errorf("verdict = %q, want %q", v, verify.InvalidProgram)
	}
	if !strings.Contains(reason, "this loop has no body") {
		t.Errorf("reason = %q, want the warning text", reason)
	}
}

func readRecording(t *testing.T, name string) (string, int) {
	t.Helper()
	out, err := os.ReadFile(filepath.Join("testdata", name+".out"))
	if err != nil {
		t.Fatalf("reading recording: %v", err)
	}
	exit, err := os.ReadFile(filepath.Join("testdata", name+".exit"))
	if err != nil {
		t.Fatalf("reading exit code: %v", err)
	}
	code, err := strconv.Atoi(strings.TrimSpace(string(exit)))
	if err != nil {
		t.Fatalf("parsing exit code: %v", err)
	}
	return string(out), code
}
