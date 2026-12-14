package controller

import (
	"context"
	"fmt"
	"strconv"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	evalsv1alpha1 "github.com/kungergely92/eval-operator/api/v1alpha1"
	"github.com/kungergely92/eval-operator/internal/plan"
)

type shardState string

const (
	shardPending   shardState = "Pending"
	shardRunning   shardState = "Running"
	shardSucceeded shardState = "Succeeded"
	shardFailed    shardState = "Failed"
)

// shardStatus is what the operator knows about one shard, rebuilt from its
// Jobs on every reconcile. It is never stored anywhere.
type shardStatus struct {
	state shardState
	// attempts is the number of Jobs created so far. For a Pending shard it
	// is also the attempt number of the next Job.
	attempts int
	// latest is the Job of the latest attempt, nil if there is none.
	latest *batchv1.Job
}

// observeShards works out each shard's state from the run's Jobs (steps 3-4).
//
// A shard's state is the state of its latest attempt. A failed attempt with
// retries left counts as Pending: the next attempt is about to be created.
// Only a shard whose last allowed attempt failed is Failed.
func (r *EvalRunReconciler) observeShards(ctx context.Context, run *evalsv1alpha1.EvalRun, n int) ([]shardStatus, error) {
	states := make([]shardStatus, n)
	for i := range states {
		states[i].state = shardPending
	}

	var jobs batchv1.JobList
	if err := r.List(ctx, &jobs, client.InNamespace(run.Namespace),
		client.MatchingLabels{LabelRun: runLabelValue(run.Name)}); err != nil {
		return nil, err
	}
	for i := range jobs.Items {
		job := &jobs.Items[i]
		if !metav1.IsControlledBy(job, run) {
			continue // a Job of a deleted run with the same name, or not ours
		}
		shard, err := strconv.Atoi(job.Labels[LabelShard])
		if err != nil || shard < 0 || shard >= n {
			continue
		}
		attempt, err := strconv.Atoi(job.Labels[LabelAttempt])
		if err != nil || attempt < 0 {
			continue
		}
		if attempt+1 > states[shard].attempts {
			states[shard] = shardStatus{state: jobState(job), attempts: attempt + 1, latest: job}
		}
	}

	allowed := 1 + maxRetries(run)
	for i := range states {
		if states[i].state == shardFailed && states[i].attempts < allowed {
			states[i].state = shardPending
		}
	}
	return states, nil
}

func maxRetries(run *evalsv1alpha1.EvalRun) int {
	if run.Spec.MaxRetriesPerShard == nil {
		return defaultMaxRetries
	}
	return int(*run.Spec.MaxRetriesPerShard)
}

func maxParallel(run *evalsv1alpha1.EvalRun) int {
	if run.Spec.MaxParallelShards < 1 {
		return defaultMaxParallel
	}
	return int(run.Spec.MaxParallelShards)
}

// jobState maps a Job's conditions to a shard state. A Job with neither a
// true JobComplete nor a true JobFailed condition is still running.
func jobState(job *batchv1.Job) shardState {
	for _, c := range job.Status.Conditions {
		if c.Status != corev1.ConditionTrue {
			continue
		}
		switch c.Type {
		case batchv1.JobComplete:
			return shardSucceeded
		case batchv1.JobFailed:
			return shardFailed
		}
	}
	return shardRunning
}

// startShards creates a Job for each Pending shard, lowest index first,
// without exceeding MaxParallelShards running Jobs (steps 5-6). A Pending
// shard's next attempt number is its attempt count, so first tries and
// retries take the same path.
func (r *EvalRunReconciler) startShards(ctx context.Context, run *evalsv1alpha1.EvalRun,
	suite *evalsv1alpha1.EvalSuite, shards []plan.Shard, states []shardStatus) error {
	running := 0
	for _, s := range states {
		if s.state == shardRunning {
			running++
		}
	}
	budget := maxParallel(run) - running

	for i := range states {
		if budget <= 0 {
			return nil
		}
		if states[i].state != shardPending {
			continue
		}
		attempt := states[i].attempts
		job := buildShardJob(run, suite, i, attempt, shards[i].Problems, jobOptions{resultsPVC: r.ResultsPVC})
		if err := controllerutil.SetControllerReference(run, job, r.Scheme); err != nil {
			return err
		}
		if err := r.Create(ctx, job); err != nil {
			if !apierrors.IsAlreadyExists(err) {
				return fmt.Errorf("creating Job %s: %w", job.Name, err)
			}
			// An earlier reconcile created it; our cache hasn't seen it yet.
		} else {
			log.FromContext(ctx).Info("started shard", "shard", i, "attempt", attempt, "job", job.Name)
		}
		states[i] = shardStatus{state: shardRunning, attempts: attempt + 1, latest: job}
		budget--
	}
	return nil
}

// aggregateStatus writes shard counts, results, phase and conditions (step 7).
func aggregateStatus(run *evalsv1alpha1.EvalRun, states []shardStatus, results runResults) {
	counts := evalsv1alpha1.ShardCounts{Total: int32(len(states))}
	for _, s := range states {
		switch s.state {
		case shardPending:
			counts.Pending++
		case shardRunning:
			counts.Running++
		case shardSucceeded:
			counts.Succeeded++
		case shardFailed:
			counts.Failed++
		}
	}
	run.Status.Shards = counts
	run.Status.Results = results.summary
	run.Status.ResultsURI = results.uri

	if results.missing > 0 {
		setCondition(run, evalsv1alpha1.ConditionResultsComplete, metav1.ConditionFalse, "SummaryMissing",
			fmt.Sprintf("results of %d succeeded shard(s) could not be read; Results undercounts", results.missing))
	} else {
		setCondition(run, evalsv1alpha1.ConditionResultsComplete, metav1.ConditionTrue, "Collected",
			fmt.Sprintf("results of %d/%d shards collected", counts.Succeeded, counts.Total))
	}

	switch {
	case counts.Failed > 0:
		markFinished(run, false, "ShardFailed", fmt.Sprintf("%d shard(s) ran out of retries", counts.Failed))
	case counts.Total > 0 && counts.Succeeded == counts.Total:
		markFinished(run, true, "AllShardsSucceeded",
			fmt.Sprintf("%d/%d shards succeeded; %d/%d samples verified",
				counts.Succeeded, counts.Total, results.summary.VerifiedSamples, results.summary.TotalSamples))
	default:
		if counts.Running == 0 {
			run.Status.Phase = evalsv1alpha1.PhasePending
		} else {
			run.Status.Phase = evalsv1alpha1.PhaseRunning
		}
		setCondition(run, evalsv1alpha1.ConditionProgressing, metav1.ConditionTrue, "ShardsInProgress",
			fmt.Sprintf("%d/%d shards succeeded, %d running", counts.Succeeded, counts.Total, counts.Running))
	}
}
