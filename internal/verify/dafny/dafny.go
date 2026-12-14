package dafny

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kungergely92/eval-operator/internal/verify"
)

// Dafny exit codes (from Dafny's ExitValue enum).
const (
	dafnyExitSuccess           = 0
	dafnyExitPreprocessing     = 1 // bad command line or project: our fault
	dafnyExitDafnyError        = 2 // parse/resolution/type errors, or warnings
	dafnyExitCompileError      = 3
	dafnyExitVerificationError = 4
)

const (
	// maxOutputBytes caps how much verifier output is kept in memory. A program
	// can produce huge error output; one answer must not exhaust the worker.
	maxOutputBytes = 1 << 20
	// defaultDiagnosticBytes caps Result.Diagnostics.
	defaultDiagnosticBytes = 16 << 10
	// programFile is the file name Dafny sees. It appears in diagnostics, so
	// it's fixed and short rather than a random temp path.
	programFile = "program.dfy"
)

// Verifier verifies programs with the `dafny` command-line tool.
//
// Each call runs one `dafny verify` process with --cores 1. Parallelism comes
// from running several verifications at once, which keeps every verification's
// resource use bounded and predictable.
type Verifier struct {
	// Path to the dafny executable. Empty means "dafny" on PATH.
	Path string

	// MaxDiagnosticBytes caps Result.Diagnostics. 0 means 16 KiB.
	MaxDiagnosticBytes int
}

var _ verify.Verifier = Verifier{}

// Verify implements Verifier.
func (d Verifier) Verify(ctx context.Context, req verify.Request) (verify.Result, error) {
	start := time.Now()

	// Layer 1: refuse escape hatches before spending any solver time.
	if reason, ok := checkPolicy(req.Source); !ok {
		return verify.Result{Verdict: verify.Rejected, Reason: reason, Duration: time.Since(start)}, nil
	}

	limits := req.Limits.WithDefaults()

	dir, err := os.MkdirTemp("", "verify-dafny-*")
	if err != nil {
		return verify.Result{}, fmt.Errorf("creating work dir: %w", err)
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, programFile), []byte(req.Source), 0o600); err != nil {
		return verify.Result{}, fmt.Errorf("writing program: %w", err)
	}

	runCtx, cancel := context.WithTimeout(ctx, limits.Timeout)
	defer cancel()

	path := d.Path
	if path == "" {
		path = "dafny"
	}
	// Flags that matter for correctness:
	//   --resource-limit: the deterministic limit that decides verdicts.
	//   --verification-time-limit 0: no per-proof wall-clock limit, so load
	//     can't change a verdict. The process-wide Timeout is the backstop.
	//   --cores 1: one verification, one core.
	// Never pass --allow-warnings or --allow-axioms: Dafny's warnings are part
	// of the cheating check (layer 2, in classify).
	cmd := exec.CommandContext(runCtx, path, "verify",
		"--cores", "1",
		"--resource-limit", strconv.FormatUint(limits.Resources, 10),
		"--verification-time-limit", "0",
		programFile,
	)
	cmd.Dir = dir
	out := &cappedBuffer{limit: maxOutputBytes}
	cmd.Stdout = out
	cmd.Stderr = out
	verify.KillProcessGroupOnCancel(cmd)
	// After the process is killed, don't wait forever for its output pipes.
	cmd.WaitDelay = 5 * time.Second

	runErr := cmd.Run()
	duration := time.Since(start)

	// Check the contexts first: when they end, runErr is just "killed".
	if err := ctx.Err(); err != nil {
		return verify.Result{}, fmt.Errorf("verification cancelled: %w", err)
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return verify.Result{}, fmt.Errorf("%w (after %s)", verify.ErrTimeout, limits.Timeout)
	}

	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(runErr, &exitErr) {
			// Couldn't start at all, e.g. dafny is not installed.
			return verify.Result{}, fmt.Errorf("running dafny: %w", runErr)
		}
		exitCode = exitErr.ExitCode() // -1 if killed by a signal
	}

	output := out.String()
	verdict, reason, err := classify(exitCode, output)
	if err != nil {
		return verify.Result{}, err
	}
	return verify.Result{
		Verdict:     verdict,
		Reason:      reason,
		Diagnostics: truncate(output, d.maxDiagnosticBytes()),
		Duration:    duration,
	}, nil
}

// Version returns the output of `dafny --version`. Verdicts are only
// reproducible for the same Dafny version, so results should record it.
func (d Verifier) Version(ctx context.Context) (string, error) {
	path := d.Path
	if path == "" {
		path = "dafny"
	}
	out, err := exec.CommandContext(ctx, path, "--version").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("dafny --version: %w", err)
	}
	return firstLine(string(out)), nil
}

func (d Verifier) maxDiagnosticBytes() int {
	if d.MaxDiagnosticBytes > 0 {
		return d.MaxDiagnosticBytes
	}
	return defaultDiagnosticBytes
}

// dafnyCheatWarnings are fragments of Dafny warnings that mean a program
// bypasses verification. Texts differ between Dafny versions, so this lists
// several variants (4.11 says "assume statement has no {:axiom} annotation",
// newer sources say "program contains an assume statement").
var dafnyCheatWarnings = []string{
	"has no {:axiom} annotation",
	"contains an assume statement",
	"part of a bodyless",
	"{:verify false} attribute",
	"temporarily disable the verification",
	"temporarily transforms other assertions into assumptions",
	"{:extern} annotation",
}

// classify maps a finished `dafny verify` run to a verdict. It returns an
// error for outcomes that say something about the infrastructure, not the
// program. It is a pure function so it can be tested against recorded output.
func classify(exitCode int, output string) (verify.Verdict, string, error) {
	// Layer 2: Dafny's own warnings about axioms and disabled verification.
	// Checked first because Dafny can report "verified" for the rest of the
	// program while still warning about an assume.
	for _, line := range strings.Split(output, "\n") {
		if !strings.Contains(line, ": Warning: ") {
			continue
		}
		for _, fragment := range dafnyCheatWarnings {
			if strings.Contains(line, fragment) {
				return verify.Rejected, messageOf(line), nil
			}
		}
	}

	switch exitCode {
	case dafnyExitSuccess:
		return verify.Verified, "", nil

	case dafnyExitVerificationError:
		switch {
		case strings.Contains(output, "out of resource"),
			strings.Contains(output, "out of memory"):
			return verify.ResourceLimit, firstMessage(output, ": Error: "), nil
		case strings.Contains(output, "solver exception"):
			return "", "", fmt.Errorf("dafny reported a solver exception: %s", firstMessage(output, ": Error: "))
		case strings.Contains(output, "timed out after"):
			// We disable the per-proof time limit, so this shouldn't happen.
			// If it does, it's wall-clock dependent: an error, not a verdict.
			return "", "", fmt.Errorf("%w: dafny reported a per-proof time out", verify.ErrTimeout)
		default:
			return verify.Failed, firstMessage(output, ": Error: "), nil
		}

	case dafnyExitDafnyError:
		if strings.Contains(output, "Compilation failed because warnings were found") {
			return verify.InvalidProgram, "warnings are errors: " + firstMessage(output, ": Warning: "), nil
		}
		return verify.InvalidProgram, firstMessage(output, ": Error: "), nil

	case dafnyExitPreprocessing:
		return "", "", fmt.Errorf("dafny rejected its command line (exit 1): %s", firstLine(output))

	case -1:
		// Killed by a signal we didn't send, most likely the kernel's
		// out-of-memory killer enforcing the pod's memory limit.
		return "", "", errors.New("dafny was killed by a signal (out of memory?)")

	default:
		return "", "", fmt.Errorf("unexpected dafny exit code %d: %s", exitCode, firstLine(output))
	}
}

// firstMessage returns the message of the first output line containing
// marker, without its "file(line,col): Error: " prefix.
func firstMessage(output, marker string) string {
	for _, line := range strings.Split(output, "\n") {
		if strings.Contains(line, marker) {
			return messageOf(line)
		}
	}
	return firstLine(output)
}

// messageOf strips the location and severity prefix from a diagnostic line.
func messageOf(line string) string {
	for _, sep := range []string{": Error: ", ": Warning: "} {
		if i := strings.Index(line, sep); i >= 0 {
			return strings.TrimSpace(line[i+len(sep):])
		}
	}
	return strings.TrimSpace(line)
}

func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "\n... (truncated)"
}

// cappedBuffer keeps at most limit bytes and silently drops the rest. It never
// returns an error: failing the write would make the child process see a
// broken pipe and change its behaviour.
type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if room := c.limit - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

func (c *cappedBuffer) String() string { return c.buf.String() }
