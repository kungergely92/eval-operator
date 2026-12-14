package worker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kungergely92/eval-operator/internal/verify"
	"github.com/kungergely92/eval-operator/internal/verify/dafny"
)

const absProblem = `method Abs(x: int) returns (y: int)
  ensures y >= 0
  ensures y == x || y == -x
{
  // IMPLEMENT
}
`

func TestConfigFromEnv(t *testing.T) {
	env := map[string]string{
		EnvModelEndpoint:     "http://vllm:8000/v1/",
		EnvModelName:         "m",
		EnvProblemIDs:        "a.dfy, b.dfy",
		EnvProblemsDir:       "/problems",
		EnvSamplesPerProblem: "3",
		EnvVerifierTimeout:   "60s",
		EnvResourceLimit:     "1000",
		EnvTaskType:          "CompleteProof",
		EnvMaxTurns:          "3",
	}
	cfg, err := ConfigFromEnv(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ModelEndpoint != "http://vllm:8000/v1" {
		t.Errorf("endpoint = %q, trailing slash not trimmed", cfg.ModelEndpoint)
	}
	if len(cfg.ProblemIDs) != 2 || cfg.ProblemIDs[1] != "b.dfy" {
		t.Errorf("problem IDs = %v", cfg.ProblemIDs)
	}
	if cfg.Samples != 3 || cfg.Temperature != 0.8 {
		t.Errorf("samples=%d temperature=%v, want 3 and 0.8", cfg.Samples, cfg.Temperature)
	}
	if cfg.Limits.Timeout != time.Minute || cfg.Limits.Resources != 1000 {
		t.Errorf("limits = %+v", cfg.Limits)
	}
	if cfg.MaxTurns != 3 {
		t.Errorf("max turns = %d, want 3", cfg.MaxTurns)
	}

	env[EnvMaxTurns] = "21"
	if _, err := ConfigFromEnv(func(k string) string { return env[k] }); err == nil {
		t.Error("expected an error for MAX_TURNS over the limit")
	}
	delete(env, EnvMaxTurns)
	if cfg, err := ConfigFromEnv(func(k string) string { return env[k] }); err != nil || cfg.MaxTurns != 1 {
		t.Errorf("default max turns = %d, %v; want 1", cfg.MaxTurns, err)
	}

	env[EnvTemperature] = "none"
	if cfg, err := ConfigFromEnv(func(k string) string { return env[k] }); err != nil || !cfg.OmitTemperature {
		t.Errorf("MODEL_TEMPERATURE=none: omit = %v, %v; want true", cfg.OmitTemperature, err)
	}
	env[EnvTemperature] = "0.3"
	if cfg, err := ConfigFromEnv(func(k string) string { return env[k] }); err != nil || cfg.OmitTemperature || cfg.Temperature != 0.3 {
		t.Errorf("MODEL_TEMPERATURE=0.3: temperature = %v omit = %v, %v", cfg.Temperature, cfg.OmitTemperature, err)
	}
	env[EnvTemperature] = "hot"
	if _, err := ConfigFromEnv(func(k string) string { return env[k] }); err == nil {
		t.Error("expected an error for a non-numeric temperature")
	}
	delete(env, EnvTemperature)

	if _, err := ConfigFromEnv(func(string) string { return "" }); err == nil {
		t.Error("expected an error for an empty environment")
	}
}

func TestExtractAnswer(t *testing.T) {
	tests := []struct {
		name, response, want string
	}{
		{"fenced body", "Here:\n```dafny\nif x < 0 { y := -x; } else { y := x; }\n```\nDone.", "if x < 0 { y := -x; } else { y := x; }"},
		{"no fence", "  y := if x < 0 then -x else x;  ", "y := if x < 0 then -x else x;"},
		{"whole method repeated", "```dafny\nmethod Abs(x: int) returns (y: int)\n  ensures true\n{\n  y := if x < 0 then -x else x;\n}\n```", "y := if x < 0 then -x else x;"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := extractAnswer(verify.TaskImplement, absProblem, tt.response); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// fakeModel answers with a fixed response per call. With turns set, it
// answers by turn instead: turns[0] first, turns[1] after the first round of
// feedback, and so on (the last one repeats).
type fakeModel struct {
	answer string
	turns  []string
	err    error
	calls  atomic.Int32
}

func (f *fakeModel) Complete(ctx context.Context, messages []Message) (string, error) {
	f.calls.Add(1)
	if f.err != nil || len(f.turns) == 0 {
		return f.answer, f.err
	}
	turn := 0
	for _, m := range messages {
		if m.Role == RoleAssistant {
			turn++
		}
	}
	return f.turns[min(turn, len(f.turns)-1)], nil
}

func newTestConfig(t *testing.T) Config {
	t.Helper()
	dir := t.TempDir()
	problems := filepath.Join(dir, "problems")
	if err := os.MkdirAll(problems, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"abs.dfy", "abs2.dfy"} {
		if err := os.WriteFile(filepath.Join(problems, id), []byte(absProblem), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return Config{
		RunName: "run1", Shard: 2, Attempt: 1,
		ModelName:      "m",
		ProblemIDs:     []string{"abs.dfy", "abs2.dfy"},
		ProblemsDir:    problems,
		Samples:        3,
		Task:           verify.TaskImplement,
		Concurrency:    2,
		ResultsDir:     filepath.Join(dir, "results"),
		TerminationLog: filepath.Join(dir, "termination-log"),
	}
}

func TestRunner_Run(t *testing.T) {
	cfg := newTestConfig(t)
	model := &fakeModel{answer: "```dafny\ny := if x < 0 then -x else x;\n```"}
	fake := &verify.Fake{
		Results: map[string]verify.Result{
			"abs.dfy/sample-0/turn-1": {Verdict: verify.Verified, Duration: 20 * time.Millisecond},
			"abs.dfy/sample-1/turn-1": {Verdict: verify.Verified, Duration: 30 * time.Millisecond},
		},
		Default: verify.Result{Verdict: verify.Failed, Reason: "postcondition", Duration: 10 * time.Millisecond},
	}
	r := &Runner{Config: cfg, Model: model, Language: dafny.Language{}, Verifier: fake, VerifierVersion: "4.11.0"}

	res, err := r.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := model.calls.Load(); got != 6 {
		t.Errorf("model calls = %d, want 6 (2 problems x 3 samples)", got)
	}
	if res.Summary.Samples != 6 || res.Summary.Verified != 2 || res.Summary.Verdicts[verify.Failed] != 4 {
		t.Errorf("summary = %+v", res.Summary)
	}
	// The verifier must see the assembled program, with the problem's spec.
	for _, call := range fake.Calls() {
		if !strings.Contains(call.Source, "ensures y >= 0") || strings.Contains(call.Source, dafny.ImplementMarker) {
			t.Fatalf("verifier got an unassembled program:\n%s", call.Source)
		}
	}

	// The operator reads this file through the pod's termination message.
	data, err := os.ReadFile(cfg.TerminationLog)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := ParseSummary(string(data))
	if err != nil {
		t.Fatal(err)
	}
	if summary.Verified != 2 || summary.Samples != 6 || summary.VerifierVersion != "4.11.0" {
		t.Errorf("termination summary = %+v", summary)
	}

	var full ShardResults
	data, err = os.ReadFile(filepath.Join(cfg.ResultsDir, "run1", "shard-002-attempt-1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &full); err != nil {
		t.Fatal(err)
	}
	if len(full.Samples) != 6 || full.Samples[0].Answer == "" {
		t.Errorf("full results = %d samples, first %+v", len(full.Samples), full.Samples[0])
	}
}

func TestRunner_RejectsCheatingWithoutVerifying(t *testing.T) {
	cfg := newTestConfig(t)
	cfg.Samples = 1
	model := &fakeModel{answer: "y := 0; }\nlemma Cheat() ensures false {"}
	fake := &verify.Fake{}
	res, err := (&Runner{Config: cfg, Model: model, Language: dafny.Language{}, Verifier: fake}).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary.Verdicts[verify.Rejected] != 2 || len(fake.Calls()) != 0 {
		t.Errorf("summary = %+v, verifier calls = %d; want 2 rejected, 0 calls", res.Summary, len(fake.Calls()))
	}
}

func TestRunner_VerifierErrorFailsTheShard(t *testing.T) {
	cfg := newTestConfig(t)
	cfg.Samples = 1
	fake := &verify.Fake{Errors: map[string]error{"abs2.dfy/sample-0/turn-1": verify.ErrTimeout}}
	_, err := (&Runner{Config: cfg, Model: &fakeModel{answer: "y := x;"}, Language: dafny.Language{}, Verifier: fake}).Run(context.Background())
	if !errors.Is(err, verify.ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout", err)
	}
	if _, statErr := os.Stat(cfg.TerminationLog); statErr == nil {
		t.Error("a failed shard must not write a summary")
	}
	attempts := 0
	for _, c := range fake.Calls() {
		if c.ID == "abs2.dfy/sample-0/turn-1" {
			attempts++
		}
	}
	if attempts != verifyAttempts {
		t.Errorf("verifier attempts = %d, want %d", attempts, verifyAttempts)
	}
}

func TestOpenAIClient(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("unexpected request %s auth=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		if n == 1 {
			http.Error(w, "overloaded", http.StatusServiceUnavailable) // transient: retried
			return
		}
		var req chatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Model != "m" || len(req.Messages) != 2 {
			t.Errorf("request = %+v", req)
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"y := x;"}}]}`))
	}))
	defer srv.Close()

	c := &OpenAIClient{Endpoint: srv.URL + "/v1", Model: "m", APIKey: "k", Backoff: time.Millisecond}
	got, err := c.Complete(context.Background(), []Message{{Role: RoleSystem, Content: "sys"}, {Role: RoleUser, Content: "user"}})
	if err != nil || got != "y := x;" {
		t.Fatalf("got %q, %v", got, err)
	}
	if calls.Load() != 2 {
		t.Errorf("calls = %d, want 2 (one retry)", calls.Load())
	}
}

// Temperature 0 must still be sent (it's a real setting, not "unset"), and
// OmitTemperature must leave the field out entirely: some models reject it.
func TestOpenAIClient_Temperature(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body = nil
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer srv.Close()
	msgs := []Message{{Role: RoleUser, Content: "u"}}

	c := &OpenAIClient{Endpoint: srv.URL, Model: "m", Temperature: 0}
	if _, err := c.Complete(context.Background(), msgs); err != nil {
		t.Fatal(err)
	}
	if v, ok := body["temperature"]; !ok || v != 0.0 {
		t.Errorf("temperature 0: request has temperature=%v (present: %v), want 0", v, ok)
	}

	c.OmitTemperature = true
	c.Temperature = 0.8
	if _, err := c.Complete(context.Background(), msgs); err != nil {
		t.Fatal(err)
	}
	if v, ok := body["temperature"]; ok {
		t.Errorf("OmitTemperature: request still has temperature=%v", v)
	}
}

func TestOpenAIClient_PermanentErrorIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "model not found", http.StatusNotFound)
	}))
	defer srv.Close()

	c := &OpenAIClient{Endpoint: srv.URL, Model: "m", Backoff: time.Millisecond}
	if _, err := c.Complete(context.Background(), []Message{{Role: RoleUser, Content: "u"}}); err == nil {
		t.Fatal("expected an error")
	}
	if calls.Load() != 1 {
		t.Errorf("calls = %d, want 1", calls.Load())
	}
}

func TestSummaryEncodeFitsTerminationMessage(t *testing.T) {
	s := Summary{Samples: 10000, Verified: 5000, ResultsFile: strings.Repeat("x", 200)}
	for i := 0; i < MaxDurations; i++ {
		s.VerifyMillis = append(s.VerifyMillis, 123456789)
	}
	data, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > MaxSummaryBytes {
		t.Errorf("encoded summary is %d bytes", len(data))
	}
	back, err := ParseSummary(string(data))
	if err != nil || back.Samples != 10000 || back.Verified != 5000 {
		t.Errorf("round trip = %+v, %v", back, err)
	}
}

const absFeedback = "program.dfy(5,0): Error: a postcondition could not be proved on this return path"

func TestRunner_RepairsAfterFeedback(t *testing.T) {
	cfg := newTestConfig(t)
	cfg.Samples = 1
	cfg.MaxTurns = 3
	model := &fakeModel{turns: []string{
		"```dafny\ny := x;\n```",
		"```dafny\nif x < 0 { y := -x; } else { y := x; }\n```",
	}}
	failed := verify.Result{Verdict: verify.Failed, Reason: "a postcondition could not be proved on this return path",
		Diagnostics: absFeedback, Duration: 10 * time.Millisecond}
	verified := verify.Result{Verdict: verify.Verified, Duration: 20 * time.Millisecond}
	fake := &verify.Fake{Results: map[string]verify.Result{
		"abs.dfy/sample-0/turn-1": failed, "abs.dfy/sample-0/turn-2": verified,
		"abs2.dfy/sample-0/turn-1": failed, "abs2.dfy/sample-0/turn-2": verified,
	}}

	res, err := (&Runner{Config: cfg, Model: model, Language: dafny.Language{}, Verifier: fake}).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := model.calls.Load(); got != 4 {
		t.Errorf("model calls = %d, want 4 (2 samples x 2 turns, none after verifying)", got)
	}
	for _, s := range res.Samples {
		if s.Verdict != verify.Verified || s.Turns != 2 || len(s.Attempts) != 2 || s.Attempts[0].Verdict != verify.Failed {
			t.Fatalf("sample = %+v, want verified at turn 2 after a failed turn 1", s)
		}
		roles := []string{}
		for _, m := range s.Transcript {
			roles = append(roles, m.Role)
		}
		if strings.Join(roles, ",") != "system,user,assistant,user,assistant" {
			t.Errorf("transcript roles = %v", roles)
		}
		feedback := s.Transcript[3].Content
		if !strings.Contains(feedback, absFeedback) || !strings.Contains(feedback, "method body only") {
			t.Errorf("feedback must carry the verifier output and say what to reply with:\n%s", feedback)
		}
	}
	if res.Summary.Turns != 4 || res.Summary.SolvedAtTurn[2] != 2 || res.Summary.SolvedAtTurn[1] != 0 {
		t.Errorf("summary = %+v, want 4 turns and 2 solved at turn 2", res.Summary)
	}

	// The operator's copy of the summary keeps the per-turn counts.
	data, err := os.ReadFile(cfg.TerminationLog)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := ParseSummary(string(data))
	if err != nil || summary.SolvedAtTurn[2] != 2 {
		t.Errorf("termination summary = %+v, %v", summary, err)
	}

	// One session per sample, with the whole conversation.
	sessions := readSessions(t, filepath.Join(cfg.ResultsDir, "run1", "shard-002-attempt-1.sessions.jsonl"))
	if len(sessions) != 2 {
		t.Fatalf("sessions = %d, want 2", len(sessions))
	}
	for _, s := range sessions {
		if s.Verdict != verify.Verified || s.Turns != 2 || len(s.Messages) != 5 || s.ProblemID == "" || s.Model != "m" {
			t.Errorf("session = %+v", s)
		}
	}
}

func TestRunner_StopsWhenTurnsRunOut(t *testing.T) {
	cfg := newTestConfig(t)
	cfg.Samples = 1
	cfg.MaxTurns = 2
	model := &fakeModel{answer: "y := x;"}
	fake := &verify.Fake{Default: verify.Result{Verdict: verify.Failed, Reason: "postcondition"}}

	res, err := (&Runner{Config: cfg, Model: model, Language: dafny.Language{}, Verifier: fake}).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := model.calls.Load(); got != 4 {
		t.Errorf("model calls = %d, want 4 (2 samples x 2 turns)", got)
	}
	for _, s := range res.Samples {
		if s.Verdict != verify.Failed || s.Turns != 2 {
			t.Errorf("sample = %+v, want Failed after 2 turns", s)
		}
		// No feedback after the last answer: nobody would read it.
		if last := s.Transcript[len(s.Transcript)-1]; last.Role != RoleAssistant {
			t.Errorf("transcript ends with a %s message", last.Role)
		}
	}
	if res.Summary.Verified != 0 || len(res.Summary.SolvedAtTurn) != 0 {
		t.Errorf("summary = %+v", res.Summary)
	}
}

func TestRunner_RejectedAnswerGetsFeedback(t *testing.T) {
	cfg := newTestConfig(t)
	cfg.Samples = 1
	cfg.MaxTurns = 2
	model := &fakeModel{turns: []string{
		"y := 0; }\nlemma Cheat() ensures false {", // closes the method early
		"if x < 0 { y := -x; } else { y := x; }",
	}}
	fake := &verify.Fake{Default: verify.Result{Verdict: verify.Verified}}

	res, err := (&Runner{Config: cfg, Model: model, Language: dafny.Language{}, Verifier: fake}).Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range res.Samples {
		if s.Verdict != verify.Verified || s.Attempts[0].Verdict != verify.Rejected {
			t.Fatalf("sample = %+v, want rejected at turn 1 and verified at turn 2", s)
		}
		if !strings.Contains(s.Transcript[3].Content, "rejected") {
			t.Errorf("feedback after a rejection:\n%s", s.Transcript[3].Content)
		}
	}
	// The rejected answers never reached the verifier.
	for _, c := range fake.Calls() {
		if strings.HasSuffix(c.ID, "/turn-1") {
			t.Errorf("verifier was called for a rejected answer: %s", c.ID)
		}
	}
}

func TestBuildRepairPrompt(t *testing.T) {
	huge := strings.Repeat("program.dfy(1,1): Error: x\n", 1000)
	p := buildRepairPrompt(verify.TaskCompleteProof, verify.Result{Verdict: verify.Failed, Diagnostics: huge})
	if len(p) > maxFeedbackBytes+1000 {
		t.Errorf("feedback is %d bytes: verifier output must be truncated", len(p))
	}
	if !strings.Contains(p, "complete program") || strings.Contains(p, "method body") {
		t.Errorf("CompleteProof feedback must ask for the complete program:\n%s", p)
	}

	p = buildRepairPrompt(verify.TaskImplement, verify.Result{Verdict: verify.ResourceLimit, Reason: "Verification out of resource (Abs)"})
	if !strings.Contains(p, "resource budget") || !strings.Contains(p, "Verification out of resource") {
		t.Errorf("resource-limit feedback:\n%s", p)
	}
}

func TestParseSummaryChecksTurnCounts(t *testing.T) {
	if _, err := ParseSummary(`{"samples":4,"verified":3,"solvedAtTurn":{"1":1,"2":1}}`); err == nil {
		t.Error("expected an error when per-turn counts don't add up to verified")
	}
	if s, err := ParseSummary(`{"samples":4,"verified":2,"solvedAtTurn":{"1":1,"2":1}}`); err != nil || s.SolvedAtTurn[2] != 1 {
		t.Errorf("got %+v, %v", s, err)
	}
}

func readSessions(t *testing.T, path string) []Session {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []Session
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var s Session
		if err := json.Unmarshal([]byte(line), &s); err != nil {
			t.Fatalf("bad sessions line %q: %v", line, err)
		}
		out = append(out, s)
	}
	return out
}
