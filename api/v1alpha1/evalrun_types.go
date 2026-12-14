package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Condition types reported on EvalRun.Status.Conditions.
const (
	// ConditionSuiteResolved is True once the referenced EvalSuite exists.
	ConditionSuiteResolved = "SuiteResolved"
	// ConditionProgressing is True while shards are being scheduled or run.
	ConditionProgressing = "Progressing"
	// ConditionComplete is True when every shard has finished successfully.
	ConditionComplete = "Complete"
	// ConditionFailed is True when at least one shard ran out of retries.
	ConditionFailed = "Failed"
	// ConditionResultsComplete is True when every succeeded shard's results
	// were collected. False means Status.Results undercounts: a worker
	// finished but its summary could not be read (e.g. its pod was deleted
	// before the operator saw it).
	ConditionResultsComplete = "ResultsComplete"
)

// EvalRunSpec defines one evaluation of one model against one suite.
//
// The spec is immutable: an EvalRun is an experiment record. Changing the
// model or the suite halfway through would mix results from two different
// experiments under one name. To change anything, create a new EvalRun.
// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec is immutable: create a new EvalRun instead"
type EvalRunSpec struct {
	// SuiteRef names the EvalSuite (in the same namespace) to run.
	SuiteRef LocalRef `json:"suiteRef"`

	// Model is the model under evaluation.
	Model ModelSpec `json:"model"`

	// WorkerImage runs one shard: it prompts the model for each problem,
	// runs the verifier on the answer and writes the results. It must contain
	// the Dafny CLI.
	//
	// One image for both jobs is a deliberate trade-off. The worker needs
	// network access to reach the model, and containers in a pod share one
	// network, so a separate verifier container would not be more isolated.
	// `dafny verify` analyses code without executing it, so the main risks are
	// runaway time and memory: the verifier timeout and the Job's resource
	// limits cover those.
	// +kubebuilder:validation:MinLength=1
	WorkerImage string `json:"workerImage"`

	// WorkerResources sets the CPU and memory of each worker pod. The memory
	// limit also bounds the verifier: a proof search that runs away is killed
	// instead of starving the node. Unset means the operator's defaults.
	// +optional
	WorkerResources *corev1.ResourceRequirements `json:"workerResources,omitempty"`

	// SamplesPerProblem is how many completions to request per problem
	// (needed for pass@k with k > 1).
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=1
	// +optional
	SamplesPerProblem int32 `json:"samplesPerProblem,omitempty"`

	// MaxTurns is how many answers the model may give per sample. After each
	// answer that doesn't verify, the model gets the verifier's feedback and
	// tries again, until the answer verifies or the turns run out.
	//
	// 1 means single-shot: one answer, one verdict. More turns measure (and
	// record, as training data) the ability to repair a proof from feedback.
	// A sample's verdict is the verdict of its last answer.
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=20
	// +optional
	MaxTurns int32 `json:"maxTurns,omitempty"`

	// ShardSize is the number of problems handled by one worker Job.
	// +kubebuilder:default=10
	// +kubebuilder:validation:Minimum=1
	// +optional
	ShardSize int32 `json:"shardSize,omitempty"`

	// MaxParallelShards caps how many shard Jobs run at once, so a big suite
	// can't overload the model server.
	// +kubebuilder:default=4
	// +kubebuilder:validation:Minimum=1
	// +optional
	MaxParallelShards int32 `json:"maxParallelShards,omitempty"`

	// MaxRetriesPerShard is how many times a failed shard is retried.
	//
	// This is a pointer on purpose: 0 is a valid value ("never retry"). With a
	// plain int32 and omitempty, 0 would be dropped when serialised and the API
	// server would apply the default instead, silently turning 0 into 2.
	// +kubebuilder:default=2
	// +kubebuilder:validation:Minimum=0
	// +optional
	MaxRetriesPerShard *int32 `json:"maxRetriesPerShard,omitempty"`
}

// LocalRef refers to an object in the same namespace.
type LocalRef struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

// ModelSpec describes how to reach the model under evaluation.
type ModelSpec struct {
	// Endpoint is the base URL of an OpenAI-compatible API, for example a
	// vLLM server. Later this can be complemented by a ModelServerRef whose
	// vLLM deployment the operator manages itself.
	// +kubebuilder:validation:Pattern=`^https?://`
	Endpoint string `json:"endpoint"`

	// Name is the model name sent in API requests.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// APIKeySecretRef optionally points to a Secret key holding an API key.
	// +optional
	APIKeySecretRef *corev1.SecretKeySelector `json:"apiKeySecretRef,omitempty"`

	// Temperature is the sampling temperature sent with every request, as a
	// decimal string (floats are discouraged in Kubernetes APIs). Unset means
	// 0 with one sample per problem and 0.8 with more. "none" sends no
	// temperature at all, so the API's default applies: some models reject the
	// parameter (for example Claude models with extended thinking).
	// +kubebuilder:validation:Pattern=`^(none|[0-9]+(\.[0-9]+)?)$`
	// +optional
	Temperature *string `json:"temperature,omitempty"`
}

// EvalRunPhase is a coarse summary of the run, for humans and `kubectl get`.
// Controllers and tools should rely on Conditions.
// +kubebuilder:validation:Enum=Pending;Running;Succeeded;Failed
type EvalRunPhase string

const (
	PhasePending   EvalRunPhase = "Pending"
	PhaseRunning   EvalRunPhase = "Running"
	PhaseSucceeded EvalRunPhase = "Succeeded"
	PhaseFailed    EvalRunPhase = "Failed"
)

// EvalRunStatus defines the observed state of EvalRun.
type EvalRunStatus struct {
	// ObservedGeneration is the .metadata.generation this status describes.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// +optional
	Phase EvalRunPhase `json:"phase,omitempty"`

	// Shards counts shard Jobs by state.
	// +optional
	Shards ShardCounts `json:"shards,omitempty"`

	// Results is a summary only. Full per-sample results belong in object
	// storage (ResultsURI): a Kubernetes object is capped at about 1.5 MiB in
	// etcd, and a large status slows down every watcher of this resource.
	// +optional
	Results ResultSummary `json:"results,omitempty"`

	// ResultsURI points to the full results, e.g. s3://evals/<namespace>/<run>/.
	// +optional
	ResultsURI string `json:"resultsURI,omitempty"`

	// +optional
	StartTime *metav1.Time `json:"startTime,omitempty"`

	// +optional
	CompletionTime *metav1.Time `json:"completionTime,omitempty"`

	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// ShardCounts counts a run's shards by state.
//
// The fields are optional (omitted when zero) on purpose. Status is written
// with merge patches, which only carry the fields that changed: if a count
// stays 0 it is not sent, and a required field would fail validation.
type ShardCounts struct {
	// +optional
	Total int32 `json:"total,omitempty"`
	// +optional
	Pending int32 `json:"pending,omitempty"`
	// +optional
	Running int32 `json:"running,omitempty"`
	// +optional
	Succeeded int32 `json:"succeeded,omitempty"`
	// +optional
	Failed int32 `json:"failed,omitempty"`
}

// ResultSummary aggregates verification results across all shards.
//
// It stores integers, not a pass rate: floats are discouraged in Kubernetes
// APIs because they don't round-trip reliably across languages and encodings.
// pass@1 = VerifiedSamples / TotalSamples.
//
// Optional for the same reason as ShardCounts.
type ResultSummary struct {
	// +optional
	TotalSamples int32 `json:"totalSamples,omitempty"`
	// +optional
	VerifiedSamples int32 `json:"verifiedSamples,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=er
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Shards",type=integer,JSONPath=`.status.shards.total`
// +kubebuilder:printcolumn:name="Done",type=integer,JSONPath=`.status.shards.succeeded`
// +kubebuilder:printcolumn:name="Verified",type=integer,JSONPath=`.status.results.verifiedSamples`
// +kubebuilder:printcolumn:name="Samples",type=integer,JSONPath=`.status.results.totalSamples`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// EvalRun evaluates one model against one EvalSuite by running shard Jobs.
type EvalRun struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   EvalRunSpec   `json:"spec"`
	Status EvalRunStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// EvalRunList contains a list of EvalRun.
type EvalRunList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []EvalRun `json:"items"`
}

func init() {
	SchemeBuilder.Register(&EvalRun{}, &EvalRunList{})
}
