package controller

import (
	"context"
	"fmt"
	"strconv"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	evalsv1alpha1 "github.com/kungergely92/eval-operator/api/v1alpha1"
	"github.com/kungergely92/eval-operator/internal/worker"
)

// AnnotationSummary holds a succeeded shard Job's worker Summary (JSON).
//
// How results reach the operator: the worker writes its Summary to its pod's
// termination message. The first time the operator sees the Job succeed, it
// copies the message onto the Job as this annotation. From then on the Job
// itself carries its result, so it survives the pod being deleted, and every
// later reconcile reads it from the Job (served from the cache) without
// touching pods. Full per-sample results go to the results volume, if any.
const AnnotationSummary = "evals.kungergely92.dev/summary"

type runResults struct {
	summary evalsv1alpha1.ResultSummary
	uri     string
	// missing counts succeeded shards whose summary couldn't be read.
	missing int
}

// collectResults sums the summaries of all succeeded shards.
func (r *EvalRunReconciler) collectResults(ctx context.Context, run *evalsv1alpha1.EvalRun, states []shardStatus) (runResults, error) {
	var res runResults
	if r.ResultsPVC != "" {
		res.uri = fmt.Sprintf("pvc://%s/%s/", r.ResultsPVC, run.Name)
	}
	for i, s := range states {
		if s.state != shardSucceeded || s.latest == nil {
			continue
		}
		summary, ok, err := r.shardSummary(ctx, run, i, s.latest)
		if err != nil {
			return res, err
		}
		if !ok {
			res.missing++
			continue
		}
		res.summary.TotalSamples += summary.Samples
		res.summary.VerifiedSamples += summary.Verified
	}
	return res, nil
}

// shardSummary returns the Summary of a succeeded Job: from its annotation,
// or else from its pod's termination message, which it then saves on the Job.
func (r *EvalRunReconciler) shardSummary(ctx context.Context, run *evalsv1alpha1.EvalRun, shard int,
	job *batchv1.Job) (worker.Summary, bool, error) {
	logger := log.FromContext(ctx).WithValues("job", job.Name)

	if raw, ok := job.Annotations[AnnotationSummary]; ok {
		s, err := worker.ParseSummary(raw)
		if err != nil {
			logger.Error(err, "bad summary annotation")
			return worker.Summary{}, false, nil
		}
		return s, true, nil
	}

	var pods corev1.PodList
	if err := r.List(ctx, &pods, client.InNamespace(job.Namespace), client.MatchingLabels{
		LabelRun:     job.Labels[LabelRun],
		LabelShard:   strconv.Itoa(shard),
		LabelAttempt: job.Labels[LabelAttempt],
	}); err != nil {
		return worker.Summary{}, false, err
	}
	raw, found := terminationMessage(pods.Items)
	if !found {
		logger.Info("succeeded shard has no readable summary")
		return worker.Summary{}, false, nil
	}
	s, err := worker.ParseSummary(raw)
	if err != nil {
		logger.Error(err, "worker wrote an unreadable summary")
		return worker.Summary{}, false, nil
	}

	// Save it on the Job. Patch, not Update: only this annotation changes.
	patch := client.MergeFrom(job.DeepCopy())
	if job.Annotations == nil {
		job.Annotations = map[string]string{}
	}
	job.Annotations[AnnotationSummary] = raw
	if err := r.Patch(ctx, job, patch); err != nil {
		return worker.Summary{}, false, fmt.Errorf("saving summary on Job %s: %w", job.Name, err)
	}
	// Observed once per Job: later reconciles take the annotation path.
	observeVerifierLatency(run.Namespace, s.VerifyMillis)
	return s, true, nil
}

// terminationMessage returns the termination message of the worker container
// that exited successfully, if any pod has one.
func terminationMessage(pods []corev1.Pod) (string, bool) {
	for _, pod := range pods {
		for _, cs := range pod.Status.ContainerStatuses {
			t := cs.State.Terminated
			if cs.Name == workerContainer && t != nil && t.ExitCode == 0 && t.Message != "" {
				return t.Message, true
			}
		}
	}
	return "", false
}

// durationsToSeconds converts worker milliseconds for the latency histogram.
func durationsToSeconds(ms []int64) []float64 {
	out := make([]float64, len(ms))
	for i, m := range ms {
		out[i] = (time.Duration(m) * time.Millisecond).Seconds()
	}
	return out
}
