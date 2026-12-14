// Command worker runs one shard of an EvalRun. The operator starts it as a
// Job and configures it through environment variables; see package worker.
//
// Exit status: 0 when every sample got a verdict (whatever the verdicts
// were), 1 on an infrastructure failure, which makes the operator retry the
// shard as a new attempt.
package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/kungergely92/eval-operator/internal/verify"
	"github.com/kungergely92/eval-operator/internal/verify/dafny"
	"github.com/kungergely92/eval-operator/internal/worker"
)

func main() {
	logger := log.New(os.Stderr, "", log.LstdFlags|log.LUTC)
	if err := run(logger); err != nil {
		logger.Printf("shard failed: %v", err)
		os.Exit(1)
	}
}

func run(logger *log.Logger) error {
	cfg, err := worker.ConfigFromEnv(os.Getenv)
	if err != nil {
		return err
	}

	// SIGTERM arrives when the Job is deleted or the pod is evicted: stop
	// cleanly instead of writing partial results.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	lang, verifier, versionOf, err := toolchain(cfg.Language)
	if err != nil {
		return err
	}
	vctx, cancel := context.WithTimeout(ctx, time.Minute)
	version, err := versionOf(vctx)
	cancel()
	if err != nil {
		return fmt.Errorf("verifier is not usable: %w", err)
	}

	r := &worker.Runner{
		Config: cfg,
		Model: &worker.OpenAIClient{
			Endpoint:        cfg.ModelEndpoint,
			Model:           cfg.ModelName,
			APIKey:          cfg.APIKey,
			Temperature:     cfg.Temperature,
			OmitTemperature: cfg.OmitTemperature,
			MaxTokens:       cfg.MaxTokens,
			HTTP:            &http.Client{Timeout: 10 * time.Minute},
		},
		Language:        lang,
		Verifier:        verifier,
		VerifierVersion: version,
		Log:             logger.Printf,
	}

	logger.Printf("run %s shard %d attempt %d: %d problems x %d samples, task %s, %s",
		cfg.RunName, cfg.Shard, cfg.Attempt, len(cfg.ProblemIDs), cfg.Samples, cfg.Task, version)
	res, err := r.Run(ctx)
	if err != nil {
		return err
	}
	logger.Printf("done: %d/%d samples verified", res.Summary.Verified, res.Summary.Samples)
	return nil
}

// toolchain returns the Language and Verifier for a verification language.
// They come from the same package, so they always agree on the language.
func toolchain(language string) (verify.Language, verify.Verifier, func(context.Context) (string, error), error) {
	switch language {
	case "", "Dafny":
		v := dafny.Verifier{}
		return dafny.Language{}, v, v.Version, nil
	default:
		return nil, nil, nil, fmt.Errorf("unsupported language %q", language)
	}
}
