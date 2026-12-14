package dafny

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/kungergely92/eval-operator/internal/verify"
)

// TestDafny_Real runs the real dafny binary on the testdata programs. It is
// skipped when dafny is not on PATH, so the rest of the suite runs anywhere.
func TestDafny_Real(t *testing.T) {
	if _, err := exec.LookPath("dafny"); err != nil {
		t.Skip("dafny not on PATH")
	}
	tests := []struct {
		file      string
		resources uint64
		want      verify.Verdict
	}{
		{"verified.dfy", 0, verify.Verified},
		{"failed.dfy", 0, verify.Failed},
		{"parse_error.dfy", 0, verify.InvalidProgram},
		{"assume.dfy", 0, verify.Rejected},         // caught by the pre-check
		{"verify_false.dfy", 0, verify.Rejected},   // caught by the pre-check
		{"bodyless_lemma.dfy", 0, verify.Rejected}, // caught by Dafny's own warning
		{"out_of_resource.dfy", 1, verify.ResourceLimit},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			t.Parallel()
			src, err := os.ReadFile(filepath.Join("testdata", tt.file))
			if err != nil {
				t.Fatal(err)
			}
			res, err := Verifier{}.Verify(context.Background(), verify.Request{
				ID:     tt.file,
				Source: string(src),
				Limits: verify.Limits{Resources: tt.resources},
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Verdict != tt.want {
				t.Errorf("verdict = %q, want %q\nreason: %s\ndiagnostics:\n%s",
					res.Verdict, tt.want, res.Reason, res.Diagnostics)
			}
		})
	}
}

// A rejected program never reaches the verifier, so this works without dafny.
func TestDafny_RejectsBeforeRunning(t *testing.T) {
	d := Verifier{Path: "/nonexistent/dafny"}
	res, err := d.Verify(context.Background(), verify.Request{Source: "method M() { assume false; }"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Verdict != verify.Rejected {
		t.Errorf("verdict = %q, want %q", res.Verdict, verify.Rejected)
	}
}

func TestDafny_MissingBinaryIsAnError(t *testing.T) {
	d := Verifier{Path: "/nonexistent/dafny"}
	_, err := d.Verify(context.Background(), verify.Request{Source: "method M() {}"})
	if err == nil {
		t.Fatal("want an error for a missing binary, got a verdict")
	}
	if errors.Is(err, verify.ErrTimeout) {
		t.Errorf("a missing binary is not a timeout: %v", err)
	}
}

func TestDafny_CancelledContextIsAnError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Verifier{Path: fakeDafny(t, "exit 0")}.Verify(ctx, verify.Request{Source: "method M() {}"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

// The wall-clock backstop must return ErrTimeout and kill the whole process
// tree quickly. The fake "dafny" starts a child process (like Z3) and waits.
// If only the parent were killed, the child would keep the output pipe open
// and Verify would hang until WaitDelay (5s) runs out.
func TestDafny_TimeoutKillsProcessTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("process groups are unix-only")
	}
	d := Verifier{Path: fakeDafny(t, "sleep 30 &\nwait")}

	start := time.Now()
	_, err := d.Verify(context.Background(), verify.Request{
		Source: "method M() {}",
		Limits: verify.Limits{Timeout: 300 * time.Millisecond},
	})
	elapsed := time.Since(start)

	if !errors.Is(err, verify.ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout", err)
	}
	if elapsed > 3*time.Second {
		t.Errorf("Verify took %s after a 300ms timeout: the child process was probably not killed", elapsed)
	}
}

// fakeDafny writes a shell script that stands in for dafny and returns its path.
func fakeDafny(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "dafny")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}
