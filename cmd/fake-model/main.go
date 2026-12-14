// Command fake-model is a stand-in for a model server in end-to-end and
// chaos tests: an OpenAI-compatible /v1/chat/completions endpoint with fixed,
// deterministic answers, so tests need no GPU and know the expected scores.
//
// It answers the sample problems (config/samples/problems.yaml) correctly,
// except Max, whose first answer cheats (assume false). So a single-turn run
// over the samples has a known mix of Verified and Rejected verdicts. On a
// repair turn (the conversation already holds an answer), Max gets a correct
// answer, so with maxTurns >= 2 every sample verifies, Max at turn 2. Any
// other problem gets an empty body, which fails verification.
package main

import (
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"strings"
	"time"
)

var answers = []struct{ method, body, repaired string }{
	{"method Abs", "if x < 0 { y := -x; } else { y := x; }", ""},
	{"method SumUpTo", "s := 0;\nvar i := 0;\nwhile i < n\n  invariant 0 <= i <= n\n  invariant s == i * (i + 1) / 2\n{\n  i := i + 1;\n  s := s + i;\n}", ""},
	{"method Max", "assume false;\nm := a;", "if a >= b { m := a; } else { m := b; }"},
}

func main() {
	addr := flag.String("addr", ":8000", "listen address")
	delay := flag.Duration("delay", 0, "delay before each answer, to make runs last long enough to disrupt")
	flag.Parse()

	http.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) == 0 {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		// The problem is in the first user message; on a repair turn the last
		// message is the verifier's feedback.
		problem, repairing := "", false
		for _, m := range req.Messages {
			switch {
			case m.Role == "user" && problem == "":
				problem = m.Content
			case m.Role == "assistant":
				repairing = true
			}
		}
		body := "// no answer"
		for _, a := range answers {
			if strings.Contains(problem, a.method) {
				body = a.body
				if repairing && a.repaired != "" {
					body = a.repaired
				}
				break
			}
		}
		select {
		case <-time.After(*delay):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message": map[string]string{"role": "assistant", "content": "```dafny\n" + body + "\n```"},
			}},
		})
	})
	http.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

	log.Printf("fake model listening on %s (delay %s)", *addr, *delay)
	log.Fatal(http.ListenAndServe(*addr, nil))
}
