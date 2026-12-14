package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	evalsv1alpha1 "github.com/kungergely92/eval-operator/api/v1alpha1"
	"github.com/kungergely92/eval-operator/internal/worker"
)

const (
	// maxNameLen is the limit for label values, and so for Job names: the Job
	// controller copies the Job name into a label on its pods.
	maxNameLen = 63

	workerContainer   = "worker"
	problemsMountPath = "/problems"
	resultsMountPath  = "/results"
	tmpMountPath      = "/tmp"

	// workerUID is the non-root user the worker image runs as.
	workerUID = 65532

	// defaultVerifierTimeout matches the CRD default for verifier.timeout.
	defaultVerifierTimeout = 60 * time.Second
)

// defaultWorkerResources are used when the run doesn't set workerResources.
// The verifier runs with --cores 1 per sample and the worker runs two samples
// at a time; Z3 can use a lot of memory on hard proofs.
func defaultWorkerResources() corev1.ResourceRequirements {
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("1"),
			corev1.ResourceMemory: resource.MustParse("1Gi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("2"),
			corev1.ResourceMemory: resource.MustParse("4Gi"),
		},
	}
}

type jobOptions struct {
	// resultsPVC: see EvalRunReconciler.ResultsPVC.
	resultsPVC string
}

// buildShardJob returns the Job for one attempt of one shard. It only builds
// the object; the caller sets the owner reference and creates it.
func buildShardJob(run *evalsv1alpha1.EvalRun, suite *evalsv1alpha1.EvalSuite,
	shard, attempt int, problems []string, opts jobOptions) *batchv1.Job {
	labels := map[string]string{
		LabelRun:     runLabelValue(run.Name),
		LabelShard:   strconv.Itoa(shard),
		LabelAttempt: strconv.Itoa(attempt),
	}

	verifierTimeout := defaultVerifierTimeout
	if t := suite.Spec.Verifier.Timeout; t != nil && t.Duration > 0 {
		verifierTimeout = t.Duration
	}
	samples := max(int(run.Spec.SamplesPerProblem), 1)
	turns := max(int(run.Spec.MaxTurns), 1)

	// The worker contract: everything a worker needs, as env vars. The
	// names are defined in package worker, which reads them.
	env := []corev1.EnvVar{
		{Name: worker.EnvModelEndpoint, Value: run.Spec.Model.Endpoint},
		{Name: worker.EnvModelName, Value: run.Spec.Model.Name},
		{Name: worker.EnvRunName, Value: run.Name},
		{Name: worker.EnvShard, Value: strconv.Itoa(shard)},
		{Name: worker.EnvAttempt, Value: strconv.Itoa(attempt)},
		{Name: worker.EnvProblemIDs, Value: strings.Join(problems, ",")},
		{Name: worker.EnvProblemsDir, Value: problemsMountPath},
		{Name: worker.EnvSamplesPerProblem, Value: strconv.Itoa(samples)},
		{Name: worker.EnvMaxTurns, Value: strconv.Itoa(turns)},
		{Name: worker.EnvTaskType, Value: string(suite.Spec.TaskType)},
		{Name: worker.EnvLanguage, Value: string(suite.Spec.Language)},
		{Name: worker.EnvVerifierTimeout, Value: verifierTimeout.String()},
		// The root filesystem is read-only: Dafny (.NET) and Z3 need a
		// writable home and temp dir, and .NET must not extract bundles to /.
		{Name: "HOME", Value: tmpMountPath},
		{Name: "TMPDIR", Value: tmpMountPath},
		{Name: "DOTNET_BUNDLE_EXTRACT_BASE_DIR", Value: tmpMountPath + "/.net"},
		{Name: "DOTNET_CLI_TELEMETRY_OPTOUT", Value: "1"},
	}
	if rl := suite.Spec.Verifier.ResourceLimit; rl != nil {
		env = append(env, corev1.EnvVar{Name: worker.EnvResourceLimit, Value: strconv.FormatInt(*rl, 10)})
	}
	if t := run.Spec.Model.Temperature; t != nil {
		env = append(env, corev1.EnvVar{Name: worker.EnvTemperature, Value: *t})
	}
	if run.Spec.Model.APIKeySecretRef != nil {
		// ValueFrom: the kubelet reads the Secret when the pod starts, so the
		// key itself never appears in the Job spec.
		env = append(env, corev1.EnvVar{
			Name:      worker.EnvModelAPIKey,
			ValueFrom: &corev1.EnvVarSource{SecretKeyRef: run.Spec.Model.APIKeySecretRef},
		})
	}

	mounts := []corev1.VolumeMount{
		{Name: "problems", MountPath: problemsMountPath, ReadOnly: true},
		{Name: "tmp", MountPath: tmpMountPath},
	}
	volumes := []corev1.Volume{
		{Name: "problems", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: suite.Spec.ProblemsConfigMap},
		}}},
		{Name: "tmp", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{
			SizeLimit: ptr.To(resource.MustParse("2Gi")),
		}}},
	}
	if opts.resultsPVC != "" {
		env = append(env, corev1.EnvVar{Name: worker.EnvResultsDir, Value: resultsMountPath})
		mounts = append(mounts, corev1.VolumeMount{Name: "results", MountPath: resultsMountPath})
		volumes = append(volumes, corev1.Volume{Name: "results", VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: opts.resultsPVC},
		}})
	}

	resources := defaultWorkerResources()
	if run.Spec.WorkerResources != nil {
		resources = *run.Spec.WorkerResources
	}

	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      shardJobName(run.Name, shard, attempt),
			Namespace: run.Namespace,
			Labels:    labels,
		},
		Spec: batchv1.JobSpec{
			// The operator does the retrying (one new Job per attempt), so
			// the Job itself must not retry its pod.
			BackoffLimit: ptr.To[int32](0),
			// A backstop against hangs the worker doesn't catch itself. Hitting
			// it fails the attempt, and the operator retries the shard.
			ActiveDeadlineSeconds: ptr.To(int64(jobDeadline(len(problems)*samples*turns, verifierTimeout).Seconds())),
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyNever,
					// The worker never talks to the Kubernetes API.
					AutomountServiceAccountToken: ptr.To(false),
					EnableServiceLinks:           ptr.To(false),
					SecurityContext: &corev1.PodSecurityContext{
						RunAsNonRoot:   ptr.To(true),
						RunAsUser:      ptr.To[int64](workerUID),
						RunAsGroup:     ptr.To[int64](workerUID),
						FSGroup:        ptr.To[int64](workerUID),
						SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
					},
					Containers: []corev1.Container{{
						Name:      workerContainer,
						Image:     run.Spec.WorkerImage,
						Env:       env,
						Resources: resources,
						// The worker writes its Summary here; on a crash the
						// log tail is used instead, which helps debugging.
						TerminationMessagePath:   corev1.TerminationMessagePathDefault,
						TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
						VolumeMounts:             mounts,
						SecurityContext: &corev1.SecurityContext{
							AllowPrivilegeEscalation: ptr.To(false),
							ReadOnlyRootFilesystem:   ptr.To(true),
							Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
						},
					}},
					Volumes: volumes,
				},
			},
		},
	}
}

// jobDeadline is a generous upper bound on one shard attempt: every turn of
// every sample hitting the verifier timeout on every retry, plus time for the
// model, at the worker's default concurrency of two. answers is the most
// answers the shard can produce: problems x samples x turns.
func jobDeadline(answers int, verifierTimeout time.Duration) time.Duration {
	perAnswer := 3*verifierTimeout + 5*time.Minute
	return 10*time.Minute + time.Duration((answers+1)/2)*perAnswer
}

// shardJobName returns the Job name for a shard attempt.
//
// Names are deterministic on purpose. That makes Job creation idempotent: if
// a reconcile crashes after creating a Job but before writing status, the
// next reconcile tries to create the same name, gets AlreadyExists, and moves
// on. Random names would create a duplicate Job on every crash.
//
// The Job controller copies the name into a pod label, so it must fit in 63
// characters. Long run names are truncated and get a hash of the full name,
// which keeps names of different runs apart.
func shardJobName(runName string, shard, attempt int) string {
	tail := fmt.Sprintf("-s%03d-a%d", shard, attempt)
	if len(runName)+len(tail) <= maxNameLen {
		return runName + tail
	}
	return shorten(runName, maxNameLen-len(tail)) + tail
}

// runLabelValue returns the value of LabelRun for a run. Run names can be
// up to 253 characters, label values only 63.
func runLabelValue(runName string) string {
	if len(runName) <= maxNameLen {
		return runName
	}
	return shorten(runName, maxNameLen)
}

// shorten returns name if it fits in n characters, and otherwise a prefix of
// it plus a hash of the whole name, n characters long in total.
func shorten(name string, n int) string {
	if len(name) <= n {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	hash := hex.EncodeToString(sum[:])[:8]
	prefix := strings.TrimRight(name[:n-len(hash)-1], "-.")
	return prefix + "-" + hash
}
