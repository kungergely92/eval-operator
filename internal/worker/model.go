package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Message is one message of a chat conversation, in the OpenAI format that
// vLLM and most model servers accept. A session's transcript is a list of
// these, so it can be used as fine-tuning data as it is.
type Message struct {
	Role    string `json:"role"` // "system", "user" or "assistant"
	Content string `json:"content"`
}

// Chat roles.
const (
	RoleSystem    = "system"
	RoleUser      = "user"
	RoleAssistant = "assistant"
)

// Completer asks the model for the next answer in a conversation.
type Completer interface {
	Complete(ctx context.Context, messages []Message) (string, error)
}

// OpenAIClient talks to an OpenAI-compatible /chat/completions endpoint, as
// served by vLLM.
type OpenAIClient struct {
	Endpoint    string // base URL, e.g. http://vllm:8000/v1
	Model       string
	APIKey      string
	Temperature float64
	// OmitTemperature leaves temperature out of requests, for models that
	// reject it.
	OmitTemperature bool
	MaxTokens       int
	HTTP            *http.Client

	// MaxAttempts bounds retries of transient failures (network errors, 429,
	// 5xx). 0 means 5.
	MaxAttempts int
	// Backoff is the first retry delay; it doubles each time. 0 means 1s.
	Backoff time.Duration
}

type chatRequest struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Temperature *float64  `json:"temperature,omitempty"`
	MaxTokens   int       `json:"max_tokens,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message Message `json:"message"`
	} `json:"choices"`
}

// permanentError is a model API failure that retrying won't fix.
type permanentError struct{ err error }

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

// Complete implements Completer.
func (c *OpenAIClient) Complete(ctx context.Context, messages []Message) (string, error) {
	req := chatRequest{Model: c.Model, Messages: messages, MaxTokens: c.MaxTokens}
	if !c.OmitTemperature {
		// A pointer, so that 0 is still sent: omitempty would drop it.
		req.Temperature = &c.Temperature
	}
	body, err := json.Marshal(req)
	if err != nil {
		return "", err
	}

	attempts := c.MaxAttempts
	if attempts <= 0 {
		attempts = 5
	}
	delay := c.Backoff
	if delay <= 0 {
		delay = time.Second
	}

	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(delay):
			}
			delay *= 2
		}
		answer, err := c.once(ctx, body)
		if err == nil {
			return answer, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var perm permanentError
		if errors.As(err, &perm) {
			return "", err
		}
		lastErr = err
	}
	return "", fmt.Errorf("model request failed after %d attempts: %w", attempts, lastErr)
}

func (c *OpenAIClient) once(ctx context.Context, body []byte) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", permanentError{err}
	}
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}

	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err // network error: transient
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}

	switch {
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return "", fmt.Errorf("model API: %s: %s", resp.Status, truncateText(string(data), 300))
	case resp.StatusCode != http.StatusOK:
		// 400/401/404...: wrong model name, endpoint or key. Retrying won't help.
		return "", permanentError{fmt.Errorf("model API: %s: %s", resp.Status, truncateText(string(data), 300))}
	}

	var parsed chatResponse
	if err := json.Unmarshal(data, &parsed); err != nil {
		return "", permanentError{fmt.Errorf("model API: decoding response: %w", err)}
	}
	if len(parsed.Choices) == 0 {
		return "", permanentError{errors.New("model API: response has no choices")}
	}
	return parsed.Choices[0].Message.Content, nil
}

func truncateText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
