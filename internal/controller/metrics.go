package controller

import (
	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	evalsv1alpha1 "github.com/kungergely92/eval-operator/api/v1alpha1"
)

// Metrics are served on the manager's metrics endpoint (--metrics-bind-address).
//
// Per-run series are labelled by namespace and run, and deleted when the run
// is deleted, so the series count stays bounded by the number of EvalRuns.
var (
	shardsMetric = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "evalrun_shards",
		Help: "Shards of an EvalRun by state.",
	}, []string{"namespace", "run", "state"})

	samplesMetric = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "evalrun_samples",
		Help: "Samples of an EvalRun with a verdict so far, by outcome (verified or total).",
	}, []string{"namespace", "run", "outcome"})

	passRateMetric = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "evalrun_pass_rate",
		Help: "Verified samples / total samples of an EvalRun so far (pass@1).",
	}, []string{"namespace", "run"})

	verifierLatencyMetric = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "eval_verifier_duration_seconds",
		Help:    "Wall-clock time of one verification, as reported by workers.",
		Buckets: []float64{0.25, 0.5, 1, 2, 5, 10, 20, 30, 60, 120, 300},
	}, []string{"namespace"})
)

func init() {
	metrics.Registry.MustRegister(shardsMetric, samplesMetric, passRateMetric, verifierLatencyMetric)
}

func recordRunMetrics(run *evalsv1alpha1.EvalRun) {
	ns, name := run.Namespace, run.Name
	s := run.Status.Shards
	for state, v := range map[string]int32{
		"pending": s.Pending, "running": s.Running, "succeeded": s.Succeeded, "failed": s.Failed,
	} {
		shardsMetric.WithLabelValues(ns, name, state).Set(float64(v))
	}
	res := run.Status.Results
	samplesMetric.WithLabelValues(ns, name, "total").Set(float64(res.TotalSamples))
	samplesMetric.WithLabelValues(ns, name, "verified").Set(float64(res.VerifiedSamples))
	if res.TotalSamples > 0 {
		passRateMetric.WithLabelValues(ns, name).Set(float64(res.VerifiedSamples) / float64(res.TotalSamples))
	}
}

func forgetRunMetrics(namespace, name string) {
	labels := prometheus.Labels{"namespace": namespace, "run": name}
	shardsMetric.DeletePartialMatch(labels)
	samplesMetric.DeletePartialMatch(labels)
	passRateMetric.DeletePartialMatch(labels)
}

func observeVerifierLatency(namespace string, millis []int64) {
	h := verifierLatencyMetric.WithLabelValues(namespace)
	for _, s := range durationsToSeconds(millis) {
		h.Observe(s)
	}
}
