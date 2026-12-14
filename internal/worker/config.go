// Package worker runs one shard of an EvalRun: for every problem and sample it
// asks the model for an answer, verifies it, and reports the results.
//
// The operator starts one worker per shard attempt (a Job) and passes the
// shard through environment variables (see ConfigFromEnv). The worker has no
// Kubernetes API access: it reads problems from a mounted ConfigMap and
// reports back through its pod's termination message (see Summary).
package worker

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/kungergely92/eval-operator/internal/verify"
)

// Environment variable names: the contract between operator and worker.
// The operator sets them in buildShardJob; keep the two in sync.
const (
	EnvModelEndpoint     = "MODEL_ENDPOINT"
	EnvModelName         = "MODEL_NAME"
	EnvModelAPIKey       = "MODEL_API_KEY"
	EnvRunName           = "RUN_NAME"
	EnvShard             = "SHARD"
	EnvAttempt           = "ATTEMPT"
	EnvProblemIDs        = "PROBLEM_IDS"
	EnvProblemsDir       = "PROBLEMS_DIR"
	EnvSamplesPerProblem = "SAMPLES_PER_PROBLEM"
	EnvMaxTurns          = "MAX_TURNS"
	EnvTaskType          = "TASK_TYPE"
	EnvLanguage          = "LANGUAGE"
	EnvVerifierTimeout   = "VERIFIER_TIMEOUT"
	EnvResourceLimit     = "VERIFIER_RESOURCE_LIMIT"
	EnvResultsDir        = "RESULTS_DIR"
	EnvConcurrency       = "WORKER_CONCURRENCY"
	EnvTemperature       = "MODEL_TEMPERATURE"
	EnvMaxTokens         = "MODEL_MAX_TOKENS"
	EnvTerminationLog    = "TERMINATION_LOG"
)

// maxTurnsLimit matches the CRD's maximum for spec.maxTurns.
const maxTurnsLimit = 20

// Config is everything one shard run needs.
type Config struct {
	ModelEndpoint string
	ModelName     string
	APIKey        string

	RunName string
	Shard   int
	Attempt int

	ProblemIDs  []string
	ProblemsDir string
	Samples     int
	// MaxTurns is how many answers the model may give per sample: after each
	// one that doesn't verify, it gets the verifier's feedback and tries again.
	MaxTurns int
	Task     verify.Task
	// Language is the verification language, e.g. "Dafny".
	Language string
	Limits   verify.Limits

	// ResultsDir receives the full per-sample results. Empty: don't write them.
	ResultsDir string
	// Concurrency is how many samples are processed at once.
	Concurrency int
	// Temperature for sampling. With one sample per problem the default is 0,
	// so a pass@1 run is as repeatable as the model server allows.
	Temperature float64
	// OmitTemperature sends no temperature at all (MODEL_TEMPERATURE=none),
	// for models that reject the parameter. The API's default then applies.
	OmitTemperature bool
	MaxTokens       int
	// TerminationLog is where the Summary is written for the operator.
	TerminationLog string
}

// ConfigFromEnv reads a Config from environment variables.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	cfg := Config{
		ModelEndpoint:  strings.TrimRight(getenv(EnvModelEndpoint), "/"),
		ModelName:      getenv(EnvModelName),
		APIKey:         getenv(EnvModelAPIKey),
		RunName:        getenv(EnvRunName),
		ProblemsDir:    getenv(EnvProblemsDir),
		Task:           verify.Task(getenv(EnvTaskType)),
		Language:       getenv(EnvLanguage),
		ResultsDir:     getenv(EnvResultsDir),
		TerminationLog: getenv(EnvTerminationLog),
	}
	var errs []string
	need := func(name, v string) {
		if v == "" {
			errs = append(errs, name+" is required")
		}
	}
	need(EnvModelEndpoint, cfg.ModelEndpoint)
	need(EnvModelName, cfg.ModelName)
	need(EnvProblemsDir, cfg.ProblemsDir)

	for _, id := range strings.Split(getenv(EnvProblemIDs), ",") {
		if id = strings.TrimSpace(id); id != "" {
			cfg.ProblemIDs = append(cfg.ProblemIDs, id)
		}
	}
	if len(cfg.ProblemIDs) == 0 {
		errs = append(errs, EnvProblemIDs+" is required")
	}

	intVar := func(name string, def int, dst *int) {
		v := getenv(name)
		if v == "" {
			*dst = def
			return
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			errs = append(errs, fmt.Sprintf("%s=%q is not a non-negative integer", name, v))
			return
		}
		*dst = n
	}
	intVar(EnvShard, 0, &cfg.Shard)
	intVar(EnvAttempt, 0, &cfg.Attempt)
	intVar(EnvSamplesPerProblem, 1, &cfg.Samples)
	intVar(EnvMaxTurns, 1, &cfg.MaxTurns)
	intVar(EnvConcurrency, 2, &cfg.Concurrency)
	intVar(EnvMaxTokens, 4096, &cfg.MaxTokens)
	if cfg.Samples < 1 {
		cfg.Samples = 1
	}
	if cfg.Concurrency < 1 {
		cfg.Concurrency = 1
	}
	if cfg.MaxTurns < 1 {
		cfg.MaxTurns = 1
	}
	if cfg.MaxTurns > maxTurnsLimit {
		errs = append(errs, fmt.Sprintf("%s=%d is over the limit of %d", EnvMaxTurns, cfg.MaxTurns, maxTurnsLimit))
	}

	if v := getenv(EnvVerifierTimeout); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s=%q: %v", EnvVerifierTimeout, v, err))
		}
		cfg.Limits.Timeout = d
	}
	if v := getenv(EnvResourceLimit); v != "" {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s=%q: %v", EnvResourceLimit, v, err))
		}
		cfg.Limits.Resources = n
	}

	if cfg.Samples > 1 {
		cfg.Temperature = 0.8
	}
	if v := getenv(EnvTemperature); v == "none" {
		cfg.OmitTemperature = true
	} else if v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f < 0 {
			errs = append(errs, fmt.Sprintf("%s=%q is not a non-negative number", EnvTemperature, v))
		}
		cfg.Temperature = f
	}
	if cfg.Language == "" {
		cfg.Language = "Dafny"
	}
	if cfg.TerminationLog == "" {
		cfg.TerminationLog = "/dev/termination-log"
	}

	if len(errs) > 0 {
		return Config{}, fmt.Errorf("invalid worker configuration: %s", strings.Join(errs, "; "))
	}
	return cfg, nil
}
