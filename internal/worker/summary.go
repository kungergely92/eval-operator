package worker

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/kungergely92/eval-operator/internal/verify"
)

// Summary is what the operator needs from a finished shard. The worker writes
// it as JSON to its pod's termination message, and the operator reads it from
// the pod status. That way results reach the operator without the worker
// needing Kubernetes API access, and without the operator reading files.
//
// Kubernetes caps a termination message at 4096 bytes, so the Summary holds
// counts, not per-sample results: those go to ResultsDir.
type Summary struct {
	Samples  int32                    `json:"samples"`
	Verified int32                    `json:"verified"`
	Verdicts map[verify.Verdict]int32 `json:"verdicts,omitempty"`
	// Turns is the number of answers the model gave, across all samples.
	Turns int32 `json:"turns,omitempty"`
	// SolvedAtTurn counts verified samples by the turn that verified them:
	// {1: 40, 2: 9} means 40 verified at the first answer and 9 more after
	// one round of feedback.
	SolvedAtTurn map[int]int32 `json:"solvedAtTurn,omitempty"`
	// VerifyMillis holds the verifier durations of up to MaxDurations samples,
	// for the operator's latency histogram.
	VerifyMillis    []int64 `json:"verifyMillis,omitempty"`
	VerifierVersion string  `json:"verifierVersion,omitempty"`
	ResultsFile     string  `json:"resultsFile,omitempty"`
}

// MaxDurations bounds Summary.VerifyMillis so the summary stays far below
// the 4096-byte termination message limit.
const MaxDurations = 256

// MaxSummaryBytes is the Kubernetes termination message limit.
const MaxSummaryBytes = 4096

// Summarize counts verdicts across samples.
func Summarize(results []SampleResult, verifierVersion string) Summary {
	s := Summary{
		Verdicts:        map[verify.Verdict]int32{},
		SolvedAtTurn:    map[int]int32{},
		VerifierVersion: verifierVersion,
	}
	for _, r := range results {
		s.Samples++
		s.Verdicts[r.Verdict]++
		s.Turns += int32(r.Turns)
		if r.Verdict == verify.Verified {
			s.Verified++
			s.SolvedAtTurn[r.Turns]++
		}
		// One duration per verifier run, for the latency histogram.
		for _, a := range r.Attempts {
			if a.VerifyMillis > 0 && len(s.VerifyMillis) < MaxDurations {
				s.VerifyMillis = append(s.VerifyMillis, a.VerifyMillis)
			}
		}
	}
	return s
}

// Encode returns the summary as JSON that fits in a termination message,
// dropping optional detail if needed.
func (s Summary) Encode() ([]byte, error) {
	for {
		data, err := json.Marshal(s)
		if err != nil {
			return nil, err
		}
		if len(data) <= MaxSummaryBytes {
			return data, nil
		}
		switch {
		case len(s.VerifyMillis) > 0:
			s.VerifyMillis = s.VerifyMillis[:len(s.VerifyMillis)/2]
		case s.ResultsFile != "":
			s.ResultsFile = ""
		default:
			return nil, fmt.Errorf("summary is %d bytes, over the %d-byte limit", len(data), MaxSummaryBytes)
		}
	}
}

// ParseSummary decodes a Summary written by Encode.
func ParseSummary(data string) (Summary, error) {
	var s Summary
	if err := json.Unmarshal([]byte(data), &s); err != nil {
		return Summary{}, fmt.Errorf("parsing worker summary: %w", err)
	}
	if s.Verified > s.Samples || s.Samples < 0 {
		return Summary{}, fmt.Errorf("worker summary is inconsistent: %d verified of %d samples", s.Verified, s.Samples)
	}
	if len(s.SolvedAtTurn) > 0 {
		var solved int32
		for _, n := range s.SolvedAtTurn {
			solved += n
		}
		if solved != s.Verified {
			return Summary{}, fmt.Errorf("worker summary is inconsistent: %d verified, but %d solved across turns", s.Verified, solved)
		}
	}
	return s, nil
}

func writeSummary(path string, s Summary) error {
	data, err := s.Encode()
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("writing summary to %s: %w", path, err)
	}
	return nil
}
