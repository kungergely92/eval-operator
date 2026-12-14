package controller

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	evalsv1alpha1 "github.com/kungergely92/eval-operator/api/v1alpha1"
	"github.com/kungergely92/eval-operator/internal/worker"
)

func TestShardJobName(t *testing.T) {
	if got := shardJobName("short-run", 3, 1); got != "short-run-s003-a1" {
		t.Errorf("short name = %q", got)
	}

	long := strings.Repeat("a-very-long-run-name-", 10) // 210 characters
	other := long[:len(long)-1] + "X"                   // differs only at the end
	n1, n2 := shardJobName(long, 7, 2), shardJobName(other, 7, 2)
	for _, n := range []string{n1, n2} {
		if errs := validation.IsDNS1123Label(n); len(errs) > 0 {
			t.Errorf("%q is not a valid label value: %v", n, errs)
		}
		if !strings.HasSuffix(n, "-s007-a2") {
			t.Errorf("%q lost its shard/attempt suffix", n)
		}
	}
	if n1 == n2 {
		t.Errorf("two long names that differ after the cut got the same Job name %q", n1)
	}
	if shardJobName(long, 7, 2) != n1 {
		t.Errorf("job names are not deterministic")
	}
}

func TestRunLabelValue(t *testing.T) {
	long := strings.Repeat("x", 200)
	v := runLabelValue(long)
	if errs := validation.IsValidLabelValue(v); len(errs) > 0 {
		t.Errorf("%q: %v", v, errs)
	}
	if runLabelValue("short") != "short" {
		t.Errorf("short names must be used as they are")
	}
}

func TestBuildShardJob(t *testing.T) {
	run := newRun("r", "s")
	run.Spec.SamplesPerProblem = 3
	run.Spec.MaxTurns = 4
	run.Spec.Model.APIKeySecretRef = &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: "key"}, Key: "token",
	}
	run.Spec.Model.Temperature = ptr.To("none")
	suite := newSuite("s")
	suite.Spec.TaskType = evalsv1alpha1.TaskCompleteProof
	suite.Spec.Verifier.ResourceLimit = ptr.To[int64](5000)

	job := buildShardJob(run, suite, 4, 1, []string{"a.dfy", "b.dfy"}, jobOptions{resultsPVC: "results"})
	pod := job.Spec.Template.Spec
	c := pod.Containers[0]

	env := map[string]corev1.EnvVar{}
	for _, e := range c.Env {
		env[e.Name] = e
	}
	for name, want := range map[string]string{
		worker.EnvProblemIDs:        "a.dfy,b.dfy",
		worker.EnvShard:             "4",
		worker.EnvAttempt:           "1",
		worker.EnvSamplesPerProblem: "3",
		worker.EnvMaxTurns:          "4",
		worker.EnvTaskType:          "CompleteProof",
		worker.EnvResourceLimit:     "5000",
		worker.EnvVerifierTimeout:   "1m0s",
		worker.EnvResultsDir:        resultsMountPath,
		worker.EnvTemperature:       "none",
	} {
		if env[name].Value != want {
			t.Errorf("env %s = %q, want %q", name, env[name].Value, want)
		}
	}
	if key := env[worker.EnvModelAPIKey]; key.Value != "" || key.ValueFrom == nil {
		t.Errorf("API key must come from the Secret, not be inlined: %+v", key)
	}

	// Hardening.
	sc := c.SecurityContext
	if !*sc.ReadOnlyRootFilesystem || *sc.AllowPrivilegeEscalation || len(sc.Capabilities.Drop) == 0 {
		t.Errorf("container security context too loose: %+v", sc)
	}
	if !*pod.SecurityContext.RunAsNonRoot || *pod.AutomountServiceAccountToken {
		t.Errorf("pod security context too loose: %+v", pod.SecurityContext)
	}
	if c.Resources.Limits.Memory().IsZero() {
		t.Errorf("worker has no memory limit")
	}
	if job.Spec.ActiveDeadlineSeconds == nil || *job.Spec.ActiveDeadlineSeconds <= 0 {
		t.Errorf("Job has no deadline")
	}
	// More turns means more answers to verify, so a longer deadline.
	single := run.DeepCopy()
	single.Spec.MaxTurns = 1
	singleJob := buildShardJob(single, suite, 4, 1, []string{"a.dfy", "b.dfy"}, jobOptions{})
	if *job.Spec.ActiveDeadlineSeconds <= *singleJob.Spec.ActiveDeadlineSeconds {
		t.Errorf("deadline with 4 turns (%ds) should exceed the single-turn one (%ds)",
			*job.Spec.ActiveDeadlineSeconds, *singleJob.Spec.ActiveDeadlineSeconds)
	}
	if c.TerminationMessagePolicy != corev1.TerminationMessageFallbackToLogsOnError {
		t.Errorf("termination message policy = %q", c.TerminationMessagePolicy)
	}
	// Unset temperature: no env var, so the worker picks its default.
	plainJob := buildShardJob(newRun("r", "s"), suite, 0, 0, []string{"a.dfy"}, jobOptions{})
	for _, e := range plainJob.Spec.Template.Spec.Containers[0].Env {
		if e.Name == worker.EnvTemperature {
			t.Errorf("unexpected %s=%q without spec.model.temperature", e.Name, e.Value)
		}
	}
}

func TestRunsForSuite(t *testing.T) {
	runA, runB, other := newRun("a", "suite1"), newRun("b", "suite1"), newRun("c", "suite2")
	c := fake.NewClientBuilder().WithScheme(testScheme).
		WithObjects(runA, runB, other).
		WithIndex(&evalsv1alpha1.EvalRun{}, suiteRefIndex, func(o client.Object) []string {
			return []string{o.(*evalsv1alpha1.EvalRun).Spec.SuiteRef.Name}
		}).Build()
	r := &EvalRunReconciler{Client: c, Scheme: testScheme}

	suite := &evalsv1alpha1.EvalSuite{ObjectMeta: metav1.ObjectMeta{Name: "suite1", Namespace: "default"}}
	reqs := r.runsForSuite(context.Background(), suite)
	got := map[string]bool{}
	for _, req := range reqs {
		got[req.Name] = true
	}
	if len(reqs) != 2 || !got["a"] || !got["b"] {
		t.Errorf("requests = %v, want runs a and b", reqs)
	}
}
