package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/kungergely92/eval-operator/internal/verify"
)

// verifyAttempts bounds retries of verifier infrastructure errors (crashes,
// wall-clock timeouts) for one sample. After that the shard fails, and the
// operator retries it as a new attempt.
const verifyAttempts = 3

// maxAnswerBytes caps each answer kept in the full results.
const maxAnswerBytes = 64 << 10

// maxMessageBytes caps each message kept in a transcript.
const maxMessageBytes = 64 << 10

// Attempt is one answer in a sample's session and what became of it.
type Attempt struct {
	Turn        int            `json:"turn"` // 1 for the first answer
	Answer      string         `json:"answer"`
	Verdict     verify.Verdict `json:"verdict"`
	Reason      string         `json:"reason,omitempty"`
	Diagnostics string         `json:"diagnostics,omitempty"`
	ModelMillis int64          `json:"modelMillis"`
	// VerifyMillis is 0 when the answer was decided without running the
	// verifier (e.g. rejected for changing the code).
	VerifyMillis int64 `json:"verifyMillis"`
}

// SampleResult is the outcome of one sample of one problem: a session of up
// to MaxTurns answers, each after feedback on the one before.
type SampleResult struct {
	ProblemID string `json:"problemID"`
	Sample    int    `json:"sample"`

	// Verdict, Reason, Diagnostics and Answer are those of the last attempt,
	// which decides the sample: Verified if any answer verified (the session
	// stops there), otherwise the verdict of the final answer.
	Verdict     verify.Verdict `json:"verdict"`
	Reason      string         `json:"reason,omitempty"`
	Diagnostics string         `json:"diagnostics,omitempty"`
	Answer      string         `json:"answer"`

	// Turns is how many answers the model gave.
	Turns int `json:"turns"`
	// ModelMillis and VerifyMillis are totals over all turns.
	ModelMillis  int64 `json:"modelMillis"`
	VerifyMillis int64 `json:"verifyMillis"`

	// Attempts records every answer, in order.
	Attempts []Attempt `json:"attempts"`
	// Transcript is the whole conversation as the model saw it: system
	// prompt, problem, each answer and each round of verifier feedback.
	Transcript []Message `json:"transcript"`
}

// ShardResults is the full record of one shard attempt, written to ResultsDir.
type ShardResults struct {
	Run             string         `json:"run"`
	Shard           int            `json:"shard"`
	Attempt         int            `json:"attempt"`
	Model           string         `json:"model"`
	Task            verify.Task    `json:"task"`
	Language        string         `json:"language,omitempty"`
	MaxTurns        int            `json:"maxTurns"`
	VerifierVersion string         `json:"verifierVersion,omitempty"`
	Started         time.Time      `json:"started"`
	Finished        time.Time      `json:"finished"`
	Samples         []SampleResult `json:"samples"`
	Summary         Summary        `json:"summary"`
}

// Runner runs one shard.
type Runner struct {
	Config Config
	Model  Completer
	// Language and Verifier must be for the same verification language.
	Language verify.Language
	Verifier verify.Verifier
	// VerifierVersion is recorded in the results (optional).
	VerifierVersion string
	// Log receives progress messages (optional).
	Log func(format string, args ...any)
}

func (r *Runner) logf(format string, args ...any) {
	if r.Log != nil {
		r.Log(format, args...)
	}
}

type job struct {
	problemID string
	problem   string
	sample    int
}

// Run processes every sample of every problem in the shard. It returns an
// error only for infrastructure failures (model unreachable, verifier
// crashing, problems unreadable); a wrong answer is a normal result.
//
// On success it writes the full results to ResultsDir (if set) and the
// Summary to the termination log.
func (r *Runner) Run(ctx context.Context) (*ShardResults, error) {
	cfg := r.Config
	started := time.Now().UTC()
	if r.Language == nil || r.Verifier == nil {
		return nil, fmt.Errorf("runner needs a Language and a Verifier")
	}

	var jobs []job
	for _, id := range cfg.ProblemIDs {
		// Problem IDs come from ConfigMap keys, which can't contain "/", but
		// don't trust that blindly: never read outside the problems dir.
		if filepath.Base(id) != id {
			return nil, fmt.Errorf("invalid problem ID %q", id)
		}
		data, err := os.ReadFile(filepath.Join(cfg.ProblemsDir, id))
		if err != nil {
			return nil, fmt.Errorf("reading problem %s: %w", id, err)
		}
		for s := 0; s < cfg.Samples; s++ {
			jobs = append(jobs, job{problemID: id, problem: string(data), sample: s})
		}
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	results := make([]SampleResult, len(jobs))
	var (
		wg       sync.WaitGroup
		errOnce  sync.Once
		firstErr error
	)
	sem := make(chan struct{}, cfg.Concurrency)
	for i, j := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()

			res, err := r.runSample(ctx, j)
			if err != nil {
				errOnce.Do(func() {
					firstErr = fmt.Errorf("%s sample %d: %w", j.problemID, j.sample, err)
					cancel()
				})
				return
			}
			results[i] = res
			r.logf("%s sample %d: %s after %d turn(s) %s", j.problemID, j.sample, res.Verdict, res.Turns, res.Reason)
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	out := &ShardResults{
		Run:             cfg.RunName,
		Shard:           cfg.Shard,
		Attempt:         cfg.Attempt,
		Model:           cfg.ModelName,
		Task:            cfg.Task,
		Language:        cfg.Language,
		MaxTurns:        max(cfg.MaxTurns, 1),
		VerifierVersion: r.VerifierVersion,
		Started:         started,
		Finished:        time.Now().UTC(),
		Samples:         results,
	}
	out.Summary = Summarize(results, r.VerifierVersion)

	if cfg.ResultsDir != "" {
		path, err := writeResults(cfg.ResultsDir, out)
		if err != nil {
			return nil, err
		}
		out.Summary.ResultsFile = path
		if _, err := writeSessions(cfg.ResultsDir, out); err != nil {
			return nil, err
		}
	}
	if err := writeSummary(cfg.TerminationLog, out.Summary); err != nil {
		return nil, err
	}
	return out, nil
}

// runSample runs one sample as a session: ask the model, check its answer,
// and while the answer doesn't verify and turns are left, send the verifier's
// feedback back and ask again. It returns an error only for infrastructure
// failures; a session that never verifies is a normal result.
func (r *Runner) runSample(ctx context.Context, j job) (SampleResult, error) {
	cfg := r.Config
	res := SampleResult{ProblemID: j.problemID, Sample: j.sample}
	messages := []Message{
		{Role: RoleSystem, Content: systemPrompt},
		{Role: RoleUser, Content: buildPrompt(cfg.Task, j.problem)},
	}

	turns := max(cfg.MaxTurns, 1)
	for turn := 1; turn <= turns; turn++ {
		att, response, err := r.attempt(ctx, j, turn, messages)
		if err != nil {
			return res, err
		}
		messages = append(messages, Message{Role: RoleAssistant, Content: truncateText(response, maxMessageBytes)})
		res.Attempts = append(res.Attempts, att)
		res.ModelMillis += att.ModelMillis
		res.VerifyMillis += att.VerifyMillis

		if att.Verdict == verify.Verified || turn == turns {
			break
		}
		feedback := buildRepairPrompt(cfg.Task, verify.Result{
			Verdict: att.Verdict, Reason: att.Reason, Diagnostics: att.Diagnostics,
		})
		messages = append(messages, Message{Role: RoleUser, Content: feedback})
	}

	last := res.Attempts[len(res.Attempts)-1]
	res.Verdict, res.Reason, res.Diagnostics, res.Answer = last.Verdict, last.Reason, last.Diagnostics, last.Answer
	res.Turns = len(res.Attempts)
	res.Transcript = messages
	return res, nil
}

// attempt gets one answer from the model and decides it. It also returns the
// model's full response, which goes into the transcript as it was written.
func (r *Runner) attempt(ctx context.Context, j job, turn int, messages []Message) (Attempt, string, error) {
	att := Attempt{Turn: turn}

	modelStart := time.Now()
	response, err := r.Model.Complete(ctx, messages)
	att.ModelMillis = time.Since(modelStart).Milliseconds()
	if err != nil {
		return att, "", fmt.Errorf("asking the model (turn %d): %w", turn, err)
	}
	answer := extractAnswer(r.Config.Task, j.problem, response)
	att.Answer = truncateText(answer, maxAnswerBytes)

	src, decided, err := verify.Assemble(r.Language, r.Config.Task, j.problem, answer)
	if err != nil {
		return att, response, fmt.Errorf("problem is unusable: %w", err)
	}
	if decided != nil {
		att.Verdict, att.Reason = decided.Verdict, decided.Reason
		return att, response, nil
	}

	req := verify.Request{
		ID:     fmt.Sprintf("%s/sample-%d/turn-%d", j.problemID, j.sample, turn),
		Source: src,
		Limits: r.Config.Limits,
	}
	out, err := r.verify(ctx, req)
	if err != nil {
		return att, response, err
	}
	att.Verdict, att.Reason, att.Diagnostics = out.Verdict, out.Reason, out.Diagnostics
	att.VerifyMillis = out.Duration.Milliseconds()
	return att, response, nil
}

// verify runs the verifier, retrying infrastructure errors a bounded number
// of times. A verdict, whatever it is, is never retried.
func (r *Runner) verify(ctx context.Context, req verify.Request) (verify.Result, error) {
	var verr error
	for attempt := 0; attempt < verifyAttempts; attempt++ {
		out, err := r.Verifier.Verify(ctx, req)
		if err == nil {
			return out, nil
		}
		if ctx.Err() != nil {
			return verify.Result{}, ctx.Err()
		}
		verr = err
		r.logf("%s: verifier error (attempt %d/%d): %v", req.ID, attempt+1, verifyAttempts, err)
	}
	return verify.Result{}, fmt.Errorf("verifier failed %d times: %w", verifyAttempts, verr)
}

// Session is one sample's conversation as a self-contained record: one per
// line of a shard's sessions file (JSON Lines). The records whose Verdict is
// Verified are fine-tuning data as they are. Everything needed to filter and
// split them is on the record: split by ProblemID, never by session, so the
// same problem can't end up in both training and test data.
type Session struct {
	Run             string         `json:"run"`
	Shard           int            `json:"shard"`
	Attempt         int            `json:"attempt"`
	Model           string         `json:"model"`
	Task            verify.Task    `json:"task"`
	Language        string         `json:"language,omitempty"`
	VerifierVersion string         `json:"verifierVersion,omitempty"`
	ProblemID       string         `json:"problemID"`
	Sample          int            `json:"sample"`
	Verdict         verify.Verdict `json:"verdict"`
	Turns           int            `json:"turns"`
	Messages        []Message      `json:"messages"`
}

// writeResults writes the full results of a shard attempt.
func writeResults(dir string, res *ShardResults) (string, error) {
	data, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return "", err
	}
	name := fmt.Sprintf("shard-%03d-attempt-%d.json", res.Shard, res.Attempt)
	return writeFileAtomic(filepath.Join(dir, res.Run), name, data)
}

// writeSessions writes one Session per sample, as JSON Lines.
func writeSessions(dir string, res *ShardResults) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, s := range res.Samples {
		if err := enc.Encode(Session{
			Run: res.Run, Shard: res.Shard, Attempt: res.Attempt,
			Model: res.Model, Task: res.Task, Language: res.Language, VerifierVersion: res.VerifierVersion,
			ProblemID: s.ProblemID, Sample: s.Sample, Verdict: s.Verdict, Turns: s.Turns,
			Messages: s.Transcript,
		}); err != nil {
			return "", err
		}
	}
	name := fmt.Sprintf("shard-%03d-attempt-%d.sessions.jsonl", res.Shard, res.Attempt)
	return writeFileAtomic(filepath.Join(dir, res.Run), name, buf.Bytes())
}

// writeFileAtomic writes a file atomically (temp file + rename), so a reader
// never sees half a file, even if the pod is killed mid-write.
func writeFileAtomic(dir, name string, data []byte) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("creating results dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, name+".tmp-*")
	if err != nil {
		return "", fmt.Errorf("writing %s: %w", name, err)
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		os.Remove(tmp.Name())
		return "", fmt.Errorf("writing %s: %w", name, err)
	}
	final := filepath.Join(dir, name)
	if err := os.Rename(tmp.Name(), final); err != nil {
		os.Remove(tmp.Name())
		return "", fmt.Errorf("writing %s: %w", name, err)
	}
	return final, nil
}
