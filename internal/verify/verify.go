// Package verify checks programs with a formal verifier behind one interface,
// so the rest of the system never depends on a particular tool.
//
// Two rules shape the whole package:
//
//   - A verdict is a statement about the program; an error is a statement
//     about the infrastructure. "The proof is wrong" is a normal Result and can
//     be scored, cached and used as an RL reward. "The verifier crashed" or "the
//     machine was too slow" is an error: retry it, never score it, never cache
//     it. Mixing the two silently corrupts results.
//
//   - Verdicts must be deterministic. The same program under the same limits
//     must get the same verdict on any machine, under any load. That is why the
//     main limit is a solver resource budget, not wall-clock time: a wall-clock
//     timeout turns machine load into noise in the scores.
package verify

import (
	"context"
	"errors"
	"time"
)

// Verdict is what the verifier concluded about a program.
type Verdict string

const (
	// Verified: the program satisfies its specification.
	Verified Verdict = "Verified"

	// Failed: the program is well-formed, but the verifier could not prove it
	// correct (a postcondition, invariant or assertion does not hold, or the
	// proof is incomplete).
	Failed Verdict = "Failed"

	// InvalidProgram: the program does not parse, resolve or type-check, or it
	// breaks the tool's rules (e.g. Dafny's "warnings are errors"). There is
	// nothing to verify.
	InvalidProgram Verdict = "InvalidProgram"

	// ResourceLimit: the solver used up its resource budget before finishing.
	// Deterministic: the same program hits the limit at the same point on any
	// machine.
	ResourceLimit Verdict = "ResourceLimit"

	// Rejected: the program uses a construct that bypasses verification, such
	// as an assumption or an axiom. Checked before the verifier runs, and again
	// against the verifier's own warnings.
	Rejected Verdict = "Rejected"
)

// ErrTimeout means the verifier process ran past its wall-clock backstop and
// was killed. It is an error, not a verdict: wall-clock time depends on the
// machine and its load, so the same program might finish on a quieter machine.
// Callers should retry a bounded number of times.
var ErrTimeout = errors.New("verifier exceeded its wall-clock timeout")

// Default limits, used when a Request leaves them at zero.
const (
	// DefaultResources is a generous starting point, not a calibrated value.
	// Calibrate per suite: run the reference solutions with Dafny's
	// `--log-format csv`, which reports the resources each proof used, and set
	// the limit comfortably above the largest.
	DefaultResources uint64 = 20_000_000

	// DefaultTimeout is the wall-clock backstop for one verifier process.
	DefaultTimeout = 5 * time.Minute
)

// Limits bounds one verification.
type Limits struct {
	// Resources is the solver resource budget per proof obligation (Dafny's
	// --resource-limit, which is Z3's rlimit). This is the limit that decides
	// verdicts. 0 means DefaultResources.
	Resources uint64

	// Timeout is a wall-clock backstop for the whole verifier process. It
	// protects against hangs outside the solver; hitting it returns ErrTimeout.
	// 0 means DefaultTimeout.
	Timeout time.Duration
}

// WithDefaults returns l with zero fields replaced by the defaults.
func (l Limits) WithDefaults() Limits {
	if l.Resources == 0 {
		l.Resources = DefaultResources
	}
	if l.Timeout == 0 {
		l.Timeout = DefaultTimeout
	}
	return l
}

// Request is one program to verify.
type Request struct {
	// ID identifies the request in logs and results, e.g. "abs.dfy/sample-3".
	ID string

	// Source is the complete program: the problem with the model's answer
	// already put in place.
	Source string

	Limits Limits
}

// Result is the outcome of a verification that ran to a conclusion.
type Result struct {
	Verdict Verdict `json:"verdict"`

	// Reason is a one-line explanation, e.g. the first error message or the
	// forbidden construct that caused a rejection. Empty for Verified.
	Reason string `json:"reason,omitempty"`

	// Diagnostics is the verifier's output, truncated to a bounded size.
	Diagnostics string `json:"diagnostics,omitempty"`

	// Duration is the wall-clock time the verification took. For information
	// only: it must never influence the verdict.
	Duration time.Duration `json:"durationNanos"`
}

// Verifier checks a program and returns a verdict.
//
// It returns an error only for infrastructure problems (missing binary,
// crash, wall-clock timeout, cancelled context). A program that fails to
// verify is a successful call that returns a Result with a non-Verified
// verdict.
//
// Implementations must be safe for concurrent use.
type Verifier interface {
	Verify(ctx context.Context, req Request) (Result, error)
}
