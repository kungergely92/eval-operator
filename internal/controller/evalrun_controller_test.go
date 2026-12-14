package controller

import (
	"context"
	"fmt"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	evalsv1alpha1 "github.com/kungergely92/eval-operator/api/v1alpha1"
)

func newReconciler() *EvalRunReconciler {
	return &EvalRunReconciler{Client: k8sClient, Scheme: testScheme}
}

func newRun(name, suite string) *evalsv1alpha1.EvalRun {
	return &evalsv1alpha1.EvalRun{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: evalsv1alpha1.EvalRunSpec{
			SuiteRef: evalsv1alpha1.LocalRef{Name: suite},
			Model: evalsv1alpha1.ModelSpec{
				Endpoint: "http://vllm.default.svc:8000/v1",
				Name:     "test-model",
			},
			WorkerImage: "eval-worker:dev",
		},
	}
}

func newSuite(name string) *evalsv1alpha1.EvalSuite {
	return &evalsv1alpha1.EvalSuite{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: evalsv1alpha1.EvalSuiteSpec{
			ProblemsConfigMap: name + "-problems",
		},
	}
}

// createSuite creates a suite and its problems ConfigMap with n problems.
func createSuite(t *testing.T, name string, n int) {
	t.Helper()
	data := map[string]string{}
	for i := 0; i < n; i++ {
		data[fmt.Sprintf("p%02d.dfy", i)] = "method M() {\n  // IMPLEMENT\n}\n"
	}
	create(t, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: name + "-problems", Namespace: "default"},
		Data:       data,
	})
	create(t, newSuite(name))
}

func create(t *testing.T, obj client.Object) {
	t.Helper()
	ctx := context.Background()
	if err := k8sClient.Create(ctx, obj); err != nil {
		t.Fatalf("creating %T %s: %v", obj, obj.GetName(), err)
	}
	t.Cleanup(func() { _ = k8sClient.Delete(ctx, obj) })
}

func reconcileRun(t *testing.T, run *evalsv1alpha1.EvalRun) ctrl.Result {
	t.Helper()
	res, err := newReconciler().Reconcile(context.Background(),
		ctrl.Request{NamespacedName: client.ObjectKeyFromObject(run)})
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	return res
}

func getRun(t *testing.T, run *evalsv1alpha1.EvalRun) *evalsv1alpha1.EvalRun {
	t.Helper()
	var got evalsv1alpha1.EvalRun
	if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(run), &got); err != nil {
		t.Fatalf("getting EvalRun: %v", err)
	}
	return &got
}

// listJobs returns the run's Jobs. envtest has no garbage collector, so
// cleanup deletes them explicitly.
func listJobs(t *testing.T, run *evalsv1alpha1.EvalRun) []batchv1.Job {
	t.Helper()
	var jobs batchv1.JobList
	if err := k8sClient.List(context.Background(), &jobs, client.InNamespace(run.Namespace),
		client.MatchingLabels{LabelRun: runLabelValue(run.Name)}); err != nil {
		t.Fatal(err)
	}
	return jobs.Items
}

func cleanupJobs(t *testing.T, run *evalsv1alpha1.EvalRun) {
	t.Cleanup(func() {
		_ = k8sClient.DeleteAllOf(context.Background(), &batchv1.Job{}, client.InNamespace(run.Namespace),
			client.MatchingLabels{LabelRun: runLabelValue(run.Name)},
			client.PropagationPolicy(metav1.DeletePropagationBackground))
		_ = k8sClient.DeleteAllOf(context.Background(), &corev1.Pod{}, client.InNamespace(run.Namespace),
			client.MatchingLabels{LabelRun: runLabelValue(run.Name)})
	})
}

// finishJob sets a Job's status as the Job controller would (envtest has no
// Job controller). The API server validates Job status transitions, so the
// "target" conditions and timestamps come first.
func finishJob(t *testing.T, job *batchv1.Job, succeeded bool) {
	t.Helper()
	now := metav1.Now()
	job.Status.StartTime = &now
	if succeeded {
		job.Status.Succeeded = 1
		job.Status.CompletionTime = &now
		job.Status.Conditions = []batchv1.JobCondition{
			{Type: batchv1.JobSuccessCriteriaMet, Status: corev1.ConditionTrue, LastTransitionTime: now},
			{Type: batchv1.JobComplete, Status: corev1.ConditionTrue, LastTransitionTime: now},
		}
	} else {
		job.Status.Failed = 1
		job.Status.Conditions = []batchv1.JobCondition{
			{Type: batchv1.JobFailureTarget, Status: corev1.ConditionTrue, LastTransitionTime: now},
			{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, LastTransitionTime: now},
		}
	}
	if err := k8sClient.Status().Update(context.Background(), job); err != nil {
		t.Fatalf("updating Job %s status: %v", job.Name, err)
	}
}

// finishPod creates the worker pod of a Job with the given termination message.
func finishPod(t *testing.T, job *batchv1.Job, message string) {
	t.Helper()
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: job.Name + "-pod", Namespace: job.Namespace, Labels: job.Spec.Template.Labels},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: workerContainer, Image: "x"}}},
	}
	if err := k8sClient.Create(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	pod.Status.Phase = corev1.PodSucceeded
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name: workerContainer, Image: "x", ImageID: "x",
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
			ExitCode: 0, Message: message, Reason: "Completed",
		}},
	}}
	if err := k8sClient.Status().Update(context.Background(), pod); err != nil {
		t.Fatalf("updating pod status: %v", err)
	}
}

func condition(run *evalsv1alpha1.EvalRun, condType string) *metav1.Condition {
	return meta.FindStatusCondition(run.Status.Conditions, condType)
}

func TestReconcile_MissingSuite_ReportsAndRequeues(t *testing.T) {
	needEnvtest(t)
	run := newRun("missing-suite", "does-not-exist")
	create(t, run)

	res := reconcileRun(t, run)
	if res.RequeueAfter == 0 {
		t.Errorf("expected a requeue while the suite is missing")
	}

	got := getRun(t, run)
	cond := condition(got, evalsv1alpha1.ConditionSuiteResolved)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "SuiteNotFound" {
		t.Errorf("SuiteResolved condition = %+v, want False/SuiteNotFound", cond)
	}
	if got.Status.Phase != evalsv1alpha1.PhasePending {
		t.Errorf("phase = %q, want %q", got.Status.Phase, evalsv1alpha1.PhasePending)
	}
}

func TestReconcile_MissingConfigMap_ReportsAndRequeues(t *testing.T) {
	needEnvtest(t)
	create(t, newSuite("no-problems"))
	run := newRun("missing-configmap", "no-problems")
	create(t, run)

	if res := reconcileRun(t, run); res.RequeueAfter == 0 {
		t.Errorf("expected a requeue while the ConfigMap is missing")
	}
	cond := condition(getRun(t, run), evalsv1alpha1.ConditionSuiteResolved)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "ProblemsConfigMapNotFound" {
		t.Errorf("SuiteResolved condition = %+v, want False/ProblemsConfigMapNotFound", cond)
	}
}

func TestReconcile_SuiteFound_InitializesStatus(t *testing.T) {
	needEnvtest(t)
	createSuite(t, "basics", 1)
	run := newRun("happy-path", "basics")
	create(t, run)
	cleanupJobs(t, run)

	reconcileRun(t, run)
	got := getRun(t, run)

	cond := condition(got, evalsv1alpha1.ConditionSuiteResolved)
	if cond == nil || cond.Status != metav1.ConditionTrue {
		t.Errorf("SuiteResolved condition = %+v, want True", cond)
	}
	if got.Status.ObservedGeneration != got.Generation {
		t.Errorf("observedGeneration = %d, want %d", got.Status.ObservedGeneration, got.Generation)
	}
	if got.Status.StartTime == nil {
		t.Fatalf("startTime not set")
	}

	// Reconciling again must not change what's already been recorded.
	firstStart := got.Status.StartTime.DeepCopy()
	reconcileRun(t, run)
	again := getRun(t, run)
	if !again.Status.StartTime.Equal(firstStart) {
		t.Errorf("startTime changed on second reconcile: %v -> %v", firstStart, again.Status.StartTime)
	}
}

func TestEvalRun_SpecIsImmutable(t *testing.T) {
	needEnvtest(t)
	run := newRun("immutable", "basics")
	create(t, run)

	got := getRun(t, run)
	got.Spec.Model.Name = "a-different-model"
	if err := k8sClient.Update(context.Background(), got); err == nil {
		t.Errorf("expected the API server to reject a spec change")
	}
}

// The API server, not our code, fills in defaults from the CRD schema.
// This checks that the markers in the types produce the defaults we expect,
// including the nested verifier timeout (which needs `default={}` on its parent).
func TestEvalSuite_Defaults(t *testing.T) {
	needEnvtest(t)
	suite := newSuite("defaults")
	create(t, suite)

	var got evalsv1alpha1.EvalSuite
	if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(suite), &got); err != nil {
		t.Fatalf("getting EvalSuite: %v", err)
	}
	if got.Spec.TaskType != evalsv1alpha1.TaskImplement {
		t.Errorf("taskType = %q, want %q", got.Spec.TaskType, evalsv1alpha1.TaskImplement)
	}
	if got.Spec.Verifier.Timeout == nil || got.Spec.Verifier.Timeout.Duration != 60*time.Second {
		t.Errorf("verifier.timeout = %v, want 60s", got.Spec.Verifier.Timeout)
	}
	if got.Spec.Language != evalsv1alpha1.LanguageDafny {
		t.Errorf("language = %q, want %q", got.Spec.Language, evalsv1alpha1.LanguageDafny)
	}
}

func TestReconcile_CreatesShardJobs(t *testing.T) {
	needEnvtest(t)
	createSuite(t, "five", 5)
	run := newRun("creates-jobs", "five")
	run.Spec.ShardSize = 1
	run.Spec.MaxParallelShards = 2
	create(t, run)
	cleanupJobs(t, run)

	reconcileRun(t, run)
	jobs := listJobs(t, run)
	if len(jobs) != 2 {
		t.Fatalf("got %d Jobs, want 2 (MaxParallelShards)", len(jobs))
	}
	got := getRun(t, run)
	for _, job := range jobs {
		if !metav1.IsControlledBy(&job, got) {
			t.Errorf("Job %s has no controller owner reference to the run", job.Name)
		}
		if job.Labels[LabelShard] == "" || job.Labels[LabelAttempt] != "0" {
			t.Errorf("Job %s labels = %v", job.Name, job.Labels)
		}
		if *job.Spec.BackoffLimit != 0 {
			t.Errorf("Job %s backoffLimit = %d, want 0", job.Name, *job.Spec.BackoffLimit)
		}
	}
	want := evalsv1alpha1.ShardCounts{Total: 5, Pending: 3, Running: 2}
	if got.Status.Shards != want {
		t.Errorf("shards = %+v, want %+v", got.Status.Shards, want)
	}
	if got.Status.Phase != evalsv1alpha1.PhaseRunning {
		t.Errorf("phase = %q, want Running", got.Status.Phase)
	}

	// Reconciling again must not create duplicates or exceed the limit.
	reconcileRun(t, run)
	if n := len(listJobs(t, run)); n != 2 {
		t.Errorf("after a second reconcile: %d Jobs, want 2", n)
	}

	// A finished shard frees a slot for the next one.
	finishJob(t, &jobs[0], true)
	reconcileRun(t, run)
	if n := len(listJobs(t, run)); n != 3 {
		t.Errorf("after one shard finished: %d Jobs, want 3", n)
	}
}

func TestReconcile_RetriesFailedShardThenFails(t *testing.T) {
	needEnvtest(t)
	createSuite(t, "one", 2)
	run := newRun("retries", "one")
	run.Spec.ShardSize = 10 // one shard
	run.Spec.MaxRetriesPerShard = ptr.To[int32](1)
	create(t, run)
	cleanupJobs(t, run)

	reconcileRun(t, run)
	jobs := listJobs(t, run)
	if len(jobs) != 1 {
		t.Fatalf("got %d Jobs, want 1", len(jobs))
	}
	finishJob(t, &jobs[0], false)

	reconcileRun(t, run)
	jobs = listJobs(t, run)
	if len(jobs) != 2 {
		t.Fatalf("after a failure: %d Jobs, want 2 (a retry)", len(jobs))
	}
	var retry *batchv1.Job
	for i := range jobs {
		if jobs[i].Labels[LabelAttempt] == "1" {
			retry = &jobs[i]
		}
	}
	if retry == nil {
		t.Fatalf("no Job with attempt 1 among %d Jobs", len(jobs))
	}
	if got := getRun(t, run); got.Status.Phase != evalsv1alpha1.PhaseRunning {
		t.Errorf("phase while retrying = %q, want Running", got.Status.Phase)
	}

	finishJob(t, retry, false)
	reconcileRun(t, run)
	got := getRun(t, run)
	if got.Status.Phase != evalsv1alpha1.PhaseFailed || got.Status.CompletionTime == nil {
		t.Errorf("phase = %q, completionTime = %v; want Failed and set", got.Status.Phase, got.Status.CompletionTime)
	}
	if cond := condition(got, evalsv1alpha1.ConditionFailed); cond == nil || cond.Status != metav1.ConditionTrue {
		t.Errorf("Failed condition = %+v, want True", cond)
	}
	if n := len(listJobs(t, run)); n != 2 {
		t.Errorf("%d Jobs after retries ran out, want 2", n)
	}
}

func TestReconcile_CollectsResults(t *testing.T) {
	needEnvtest(t)
	createSuite(t, "two", 2)
	run := newRun("results", "two")
	run.Spec.ShardSize = 1
	create(t, run)
	cleanupJobs(t, run)

	reconcileRun(t, run)
	jobs := listJobs(t, run)
	if len(jobs) != 2 {
		t.Fatalf("got %d Jobs, want 2", len(jobs))
	}
	finishPod(t, &jobs[0], `{"samples":5,"verified":3,"verifyMillis":[100,200]}`)
	finishJob(t, &jobs[0], true)
	finishPod(t, &jobs[1], `{"samples":5,"verified":1}`)
	finishJob(t, &jobs[1], true)

	reconcileRun(t, run)
	got := getRun(t, run)
	if got.Status.Phase != evalsv1alpha1.PhaseSucceeded {
		t.Errorf("phase = %q, want Succeeded", got.Status.Phase)
	}
	want := evalsv1alpha1.ResultSummary{TotalSamples: 10, VerifiedSamples: 4}
	if got.Status.Results != want {
		t.Errorf("results = %+v, want %+v", got.Status.Results, want)
	}
	if cond := condition(got, evalsv1alpha1.ConditionResultsComplete); cond == nil || cond.Status != metav1.ConditionTrue {
		t.Errorf("ResultsComplete = %+v, want True", cond)
	}
	// The summary is saved on the Job, so it survives the pod going away.
	for _, job := range listJobs(t, run) {
		if job.Annotations[AnnotationSummary] == "" {
			t.Errorf("Job %s has no summary annotation", job.Name)
		}
	}
}

func TestReconcile_MissingSummaryIsReported(t *testing.T) {
	needEnvtest(t)
	createSuite(t, "lost", 1)
	run := newRun("lost-results", "lost")
	create(t, run)
	cleanupJobs(t, run)

	reconcileRun(t, run)
	jobs := listJobs(t, run)
	if len(jobs) != 1 {
		t.Fatalf("got %d Jobs, want 1", len(jobs))
	}
	finishJob(t, &jobs[0], true) // succeeded, but no pod with a summary

	reconcileRun(t, run)
	got := getRun(t, run)
	if got.Status.Phase != evalsv1alpha1.PhaseSucceeded {
		t.Errorf("phase = %q, want Succeeded", got.Status.Phase)
	}
	if cond := condition(got, evalsv1alpha1.ConditionResultsComplete); cond == nil || cond.Status != metav1.ConditionFalse {
		t.Errorf("ResultsComplete = %+v, want False", cond)
	}
}

func TestReconcile_UnsupportedLanguageFailsRun(t *testing.T) {
	needEnvtest(t)
	createSuite(t, "verus", 1)
	var suite evalsv1alpha1.EvalSuite
	if err := k8sClient.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "verus"}, &suite); err != nil {
		t.Fatal(err)
	}
	suite.Spec.Language = evalsv1alpha1.LanguageVerus
	if err := k8sClient.Update(context.Background(), &suite); err != nil {
		t.Fatal(err)
	}
	run := newRun("verus-run", "verus")
	create(t, run)
	cleanupJobs(t, run)

	reconcileRun(t, run)
	got := getRun(t, run)
	if got.Status.Phase != evalsv1alpha1.PhaseFailed {
		t.Errorf("phase = %q, want Failed", got.Status.Phase)
	}
	if n := len(listJobs(t, run)); n != 0 {
		t.Errorf("%d Jobs created for an unsupported language", n)
	}
}
