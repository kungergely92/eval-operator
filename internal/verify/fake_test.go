package verify

import (
	"context"
	"errors"
	"testing"
)

func TestFake(t *testing.T) {
	boom := errors.New("boom")
	f := &Fake{
		Results: map[string]Result{"a": {Verdict: Verified}},
		Errors:  map[string]error{"b": boom},
		Default: Result{Verdict: Failed},
	}
	ctx := context.Background()

	if res, err := f.Verify(ctx, Request{ID: "a"}); err != nil || res.Verdict != Verified {
		t.Errorf("a: got %v, %v", res, err)
	}
	if _, err := f.Verify(ctx, Request{ID: "b"}); !errors.Is(err, boom) {
		t.Errorf("b: err = %v, want boom", err)
	}
	if res, err := f.Verify(ctx, Request{ID: "c"}); err != nil || res.Verdict != Failed {
		t.Errorf("c: got %v, %v", res, err)
	}
	if n := len(f.Calls()); n != 3 {
		t.Errorf("recorded %d calls, want 3", n)
	}
}
