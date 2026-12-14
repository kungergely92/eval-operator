package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TaskType says what the model is asked to produce for each problem.
// +kubebuilder:validation:Enum=Implement;CompleteProof
type TaskType string

const (
	// TaskImplement: each problem has a specification (requires/ensures) and
	// an empty body marked "// IMPLEMENT". The model writes the implementation
	// plus any proof annotations (loop invariants, assertions, lemmas) the
	// verifier needs. This measures verified code generation.
	TaskImplement TaskType = "Implement"

	// TaskCompleteProof: each problem has a correct implementation whose proof
	// annotations were removed. The model must add them back without changing
	// the code. This measures proof writing on its own.
	TaskCompleteProof TaskType = "CompleteProof"
)

// Language is the verification language of a suite's problems.
// +kubebuilder:validation:Enum=Dafny;Verus
type Language string

const (
	LanguageDafny Language = "Dafny"
	// LanguageVerus is reserved: the worker can't verify Verus yet, so the
	// operator fails runs against Verus suites instead of running them.
	LanguageVerus Language = "Verus"
)

// EvalSuiteSpec defines a set of formal-verification problems.
type EvalSuiteSpec struct {
	// ProblemsConfigMap names a ConfigMap in the same namespace. Each key is
	// one problem ID (e.g. "abs.dfy"); its value is the Dafny source the model
	// works on.
	// +kubebuilder:validation:MinLength=1
	ProblemsConfigMap string `json:"problemsConfigMap"`

	// TaskType says what the model must produce. All problems in a suite share
	// one task type, so results for code writing and proof writing are never
	// mixed in one score.
	// +kubebuilder:default=Implement
	// +optional
	TaskType TaskType `json:"taskType,omitempty"`

	// Verifier configures how answers are checked. The verifier (Dafny) runs
	// inside the worker image; see EvalRunSpec.WorkerImage.
	//
	// The default of {} matters: the API server only applies defaults to
	// fields of objects that exist. Without it, a suite with no "verifier"
	// key would get no verifier object, and so no default timeout either.
	// +kubebuilder:default={}
	// +optional
	Verifier VerifierSpec `json:"verifier,omitempty"`

	// Language is the verification language of the problems.
	// +kubebuilder:default=Dafny
	// +optional
	Language Language `json:"language,omitempty"`
}

// VerifierSpec configures the verification step.
type VerifierSpec struct {
	// Timeout bounds a single verification. Verifiers can run for a very long
	// time on hard (or adversarial) proofs, so this must always be enforced.
	//
	// A pointer, so that "not set" can be told apart from "zero". omitempty
	// does not omit structs: a plain metav1.Duration would be sent by Go
	// clients as "0s", and the API server only defaults fields that are
	// missing, so the default would never apply.
	// +kubebuilder:default="60s"
	// +optional
	Timeout *metav1.Duration `json:"timeout,omitempty"`

	// ResourceLimit is the solver resource budget per proof obligation
	// (Dafny's --resource-limit). Unlike Timeout, it is deterministic, so it
	// is the limit that decides verdicts. Calibrate it per suite: run the
	// reference solutions and set it comfortably above the largest usage.
	// Unset means the worker's default.
	// +kubebuilder:validation:Minimum=1
	// +optional
	ResourceLimit *int64 `json:"resourceLimit,omitempty"`
}

// EvalSuiteStatus defines the observed state of EvalSuite.
type EvalSuiteStatus struct {
	// ProblemCount is the number of problems found in the ConfigMap.
	// +optional
	ProblemCount int32 `json:"problemCount,omitempty"`

	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=es
// +kubebuilder:printcolumn:name="Task",type=string,JSONPath=`.spec.taskType`
// +kubebuilder:printcolumn:name="Problems",type=integer,JSONPath=`.status.problemCount`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// EvalSuite is a set of verification problems that EvalRuns evaluate models against.
type EvalSuite struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   EvalSuiteSpec   `json:"spec"`
	Status EvalSuiteStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// EvalSuiteList contains a list of EvalSuite.
type EvalSuiteList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []EvalSuite `json:"items"`
}

func init() {
	SchemeBuilder.Register(&EvalSuite{}, &EvalSuiteList{})
}
