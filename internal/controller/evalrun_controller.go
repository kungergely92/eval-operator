package controller

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	evalsv1alpha1 "github.com/kungergely92/eval-operator/api/v1alpha1"
	"github.com/kungergely92/eval-operator/internal/plan"
)

const (
	// LabelRun is set on every Job (and worker pod) this operator creates, so
	// a run's Jobs can be listed with a label selector (served from the
	// informer cache). Its value is runLabelValue(run name).
	LabelRun = "evals.kungergely92.dev/run"
	// LabelShard records which shard a Job belongs to.
	LabelShard = "evals.kungergely92.dev/shard"
	// LabelAttempt records which attempt of its shard a Job is (0, 1, 2, ...).
	LabelAttempt = "evals.kungergely92.dev/attempt"

	// suiteRetryInterval is how long to wait before checking again for a
	// missing EvalSuite or problems ConfigMap. EvalSuite changes also trigger
	// a reconcile directly (see SetupWithManager); this is the safety net.
	suiteRetryInterval = 30 * time.Second

	// defaultMaxRetries and defaultMaxParallel match the CRD defaults. The API
	// server normally fills them in; these cover objects that skipped
	// defaulting (e.g. built in unit tests).
	defaultMaxRetries  = 2
	defaultMaxParallel = 4

	// suiteRefIndex indexes EvalRuns by spec.suiteRef.name, so the runs that
	// use a suite can be found without listing every run.
	suiteRefIndex = "spec.suiteRef.name"
)

// EvalRunReconciler reconciles EvalRun objects.
type EvalRunReconciler struct {
	client.Client
	Scheme *runtime.Scheme

	// ResultsPVC optionally names a PersistentVolumeClaim (in each run's
	// namespace) that workers write their full per-sample results to.
	// Empty: only the summaries in the EvalRun status are kept.
	ResultsPVC string
}

// +kubebuilder:rbac:groups=evals.kungergely92.dev,resources=evalruns,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=evals.kungergely92.dev,resources=evalruns/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=evals.kungergely92.dev,resources=evalruns/finalizers,verbs=update
// +kubebuilder:rbac:groups=evals.kungergely92.dev,resources=evalsuites,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=configmaps,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;delete;patch
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch

// Reconcile moves an EvalRun one step closer to completion.
//
// Ground rules for everything in here:
//   - Rebuild all state from the cluster on every call. Never remember anything
//     between calls: the operator can crash or lose leadership at any point.
//   - Every step must be safe to repeat. A reconcile can run twice for the same
//     event, or stop halfway through and start again from the top.
func (r *EvalRunReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var run evalsv1alpha1.EvalRun
	if err := r.Get(ctx, req.NamespacedName, &run); err != nil {
		if apierrors.IsNotFound(err) {
			// Deleted. The Jobs carry controller owner references, so
			// Kubernetes garbage-collects them; only the metrics are ours.
			forgetRunMetrics(req.Namespace, req.Name)
		}
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if isTerminal(run.Status.Phase) {
		return ctrl.Result{}, nil
	}

	// Change the status in memory and write it once at the end, as a patch
	// against what we read.
	original := run.DeepCopy()
	if run.Status.StartTime == nil {
		now := metav1.Now()
		run.Status.StartTime = &now
	}
	if run.Status.Phase == "" {
		run.Status.Phase = evalsv1alpha1.PhasePending
	}
	run.Status.ObservedGeneration = run.Generation

	// Steps 1-2: the suite, its problems, and the shard plan.
	suite, problemIDs, err := r.loadInputs(ctx, &run)
	var notReady *notReadyError
	if errors.As(err, &notReady) {
		setCondition(&run, evalsv1alpha1.ConditionSuiteResolved, metav1.ConditionFalse, notReady.reason, notReady.message)
		return ctrl.Result{RequeueAfter: suiteRetryInterval}, r.patchStatus(ctx, original, &run)
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	setCondition(&run, evalsv1alpha1.ConditionSuiteResolved, metav1.ConditionTrue,
		"Found", fmt.Sprintf("EvalSuite %q has %d problems", suite.Name, len(problemIDs)))

	if lang := suite.Spec.Language; lang != "" && lang != evalsv1alpha1.LanguageDafny {
		markFinished(&run, false, "UnsupportedLanguage",
			fmt.Sprintf("the worker can only verify Dafny, not %s", lang))
		return ctrl.Result{}, r.patchStatus(ctx, original, &run)
	}
	shards, err := plan.Shards(problemIDs, int(run.Spec.ShardSize))
	if err != nil {
		// A bad spec: retrying can't fix it, so fail the run instead of
		// returning the error (which would retry with backoff forever).
		markFinished(&run, false, "InvalidShardSize", err.Error())
		return ctrl.Result{}, r.patchStatus(ctx, original, &run)
	}

	// Steps 3-4: where is each shard, according to its Jobs?
	states, err := r.observeShards(ctx, &run, len(shards))
	if err != nil {
		return ctrl.Result{}, err
	}

	// Steps 5-6: start Jobs for pending shards, first tries and retries alike.
	if err := r.startShards(ctx, &run, suite, shards, states); err != nil {
		return ctrl.Result{}, err
	}

	// Step 7: results, counts, phase.
	results, err := r.collectResults(ctx, &run, states)
	if err != nil {
		return ctrl.Result{}, err
	}
	aggregateStatus(&run, states, results)
	recordRunMetrics(&run)
	logger.V(1).Info("reconciled", "phase", run.Status.Phase, "shards", run.Status.Shards, "results", run.Status.Results)

	return ctrl.Result{}, r.patchStatus(ctx, original, &run)
}

// notReadyError means the run's inputs don't exist (yet). It's reported in
// the SuiteResolved condition and checked again later; it is not a failure.
type notReadyError struct{ reason, message string }

func (e *notReadyError) Error() string { return e.message }

// loadInputs fetches the run's suite and the problem IDs from its ConfigMap.
func (r *EvalRunReconciler) loadInputs(ctx context.Context, run *evalsv1alpha1.EvalRun) (*evalsv1alpha1.EvalSuite, []string, error) {
	var suite evalsv1alpha1.EvalSuite
	suiteKey := types.NamespacedName{Namespace: run.Namespace, Name: run.Spec.SuiteRef.Name}
	if err := r.Get(ctx, suiteKey, &suite); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil, &notReadyError{"SuiteNotFound", fmt.Sprintf("EvalSuite %q not found", suiteKey.Name)}
		}
		return nil, nil, err
	}

	var cm corev1.ConfigMap
	cmKey := types.NamespacedName{Namespace: run.Namespace, Name: suite.Spec.ProblemsConfigMap}
	if err := r.Get(ctx, cmKey, &cm); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil, &notReadyError{"ProblemsConfigMapNotFound", fmt.Sprintf("ConfigMap %q not found", cmKey.Name)}
		}
		return nil, nil, err
	}
	problemIDs := slices.Collect(maps.Keys(cm.Data))
	if len(problemIDs) == 0 {
		return nil, nil, &notReadyError{"NoProblems", fmt.Sprintf("ConfigMap %q has no problems", cmKey.Name)}
	}
	return &suite, problemIDs, nil
}

// patchStatus writes the status changes made since original was read.
//
// A merge patch sends only the changed fields. The optimistic lock makes it
// fail with a Conflict if someone else wrote in between. Returning that error
// requeues the request with backoff, and the next reconcile starts from fresh
// state instead of overwriting a newer write.
func (r *EvalRunReconciler) patchStatus(ctx context.Context, original, run *evalsv1alpha1.EvalRun) error {
	return r.Status().Patch(ctx, run, client.MergeFromWithOptions(original, client.MergeFromWithOptimisticLock{}))
}

func setCondition(run *evalsv1alpha1.EvalRun, condType string, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&run.Status.Conditions, metav1.Condition{
		Type:               condType,
		Status:             status,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: run.Generation,
	})
}

// markFinished moves the run to a terminal phase.
func markFinished(run *evalsv1alpha1.EvalRun, succeeded bool, reason, message string) {
	if succeeded {
		run.Status.Phase = evalsv1alpha1.PhaseSucceeded
		setCondition(run, evalsv1alpha1.ConditionComplete, metav1.ConditionTrue, reason, message)
		setCondition(run, evalsv1alpha1.ConditionProgressing, metav1.ConditionFalse, "Finished", "run succeeded")
	} else {
		run.Status.Phase = evalsv1alpha1.PhaseFailed
		setCondition(run, evalsv1alpha1.ConditionFailed, metav1.ConditionTrue, reason, message)
		setCondition(run, evalsv1alpha1.ConditionProgressing, metav1.ConditionFalse, "Finished", "run failed")
	}
	if run.Status.CompletionTime == nil {
		now := metav1.Now()
		run.Status.CompletionTime = &now
	}
}

func isTerminal(phase evalsv1alpha1.EvalRunPhase) bool {
	return phase == evalsv1alpha1.PhaseSucceeded || phase == evalsv1alpha1.PhaseFailed
}

// SetupWithManager registers the controller with the Manager.
func (r *EvalRunReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &evalsv1alpha1.EvalRun{}, suiteRefIndex,
		func(obj client.Object) []string {
			return []string{obj.(*evalsv1alpha1.EvalRun).Spec.SuiteRef.Name}
		}); err != nil {
		return err
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&evalsv1alpha1.EvalRun{}).
		// Any change to a Job owned by an EvalRun (through a controller owner
		// reference) triggers a reconcile of that EvalRun. No polling needed
		// to notice that a shard finished.
		Owns(&batchv1.Job{}).
		// A suite that appears (or changes) wakes up the runs waiting for it.
		Watches(&evalsv1alpha1.EvalSuite{}, handler.EnqueueRequestsFromMapFunc(r.runsForSuite)).
		Named("evalrun").
		Complete(r)
}

// runsForSuite returns a reconcile request for every EvalRun that uses suite.
func (r *EvalRunReconciler) runsForSuite(ctx context.Context, suite client.Object) []reconcile.Request {
	var runs evalsv1alpha1.EvalRunList
	if err := r.List(ctx, &runs, client.InNamespace(suite.GetNamespace()),
		client.MatchingFields{suiteRefIndex: suite.GetName()}); err != nil {
		log.FromContext(ctx).Error(err, "listing EvalRuns for suite", "suite", suite.GetName())
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(runs.Items))
	for _, run := range runs.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&run)})
	}
	return reqs
}
