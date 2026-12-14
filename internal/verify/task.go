package verify

import "fmt"

// Task is what the model was asked to produce. It decides how the model's
// answer is combined with the problem, and which changes count as cheating.
type Task string

const (
	// TaskImplement: the problem has a specification and a placeholder where
	// the implementation goes. The answer is the body only; the Language
	// puts it in place. The model never edits the specification as part of
	// its answer, so it cannot weaken it.
	TaskImplement Task = "Implement"

	// TaskCompleteProof: the problem is a correct program without its proof
	// annotations. The answer is the complete program with annotations added.
	// Removing the proof annotations from the answer must give back the
	// problem's code: no changed code, no changed specs.
	TaskCompleteProof Task = "CompleteProof"
)

// Language is the language-specific part of turning an answer into a
// program to verify. Each verification language implements it in its own
// package (e.g. verify/dafny), next to its Verifier.
type Language interface {
	// Name is the language's name, e.g. "Dafny".
	Name() string

	// InsertBody returns problem with its implementation placeholder replaced
	// by body. A non-nil Result decides the sample without running the
	// verifier (the body breaks the rules); an error means the problem itself
	// is unusable.
	InsertBody(problem, body string) (string, *Result, error)

	// CheckProofOnly reports whether answer equals problem apart from proof
	// annotations. reason explains the first difference.
	CheckProofOnly(problem, answer string) (reason string, ok bool)
}

// Assemble builds the program to verify from a problem and the model's answer.
//
// It returns exactly one of:
//   - src: the program to pass to Verify;
//   - verdict: a Result decided without running the verifier (the answer
//     breaks the task's rules), to be scored like any other Result;
//   - err: the problem itself is unusable (a suite bug, not a model failure).
func Assemble(lang Language, task Task, problem, answer string) (src string, verdict *Result, err error) {
	switch task {
	case TaskImplement, "":
		return lang.InsertBody(problem, answer)
	case TaskCompleteProof:
		if reason, ok := lang.CheckProofOnly(problem, answer); !ok {
			return "", &Result{Verdict: Rejected, Reason: reason}, nil
		}
		return answer, nil, nil
	default:
		return "", nil, fmt.Errorf("unknown task %q", task)
	}
}
