package verify

import (
	"context"
	"sync"
)

// Fake is a Verifier for tests of code that uses a Verifier. It returns canned
// results without running anything, so tests are fast and don't need Dafny,
// and can simulate cases that are hard to produce for real (crashes, timeouts).
type Fake struct {
	// Results maps Request.ID to the result to return.
	Results map[string]Result
	// Errors maps Request.ID to an error to return instead of a result.
	Errors map[string]error
	// Default is returned for IDs found in neither map.
	Default Result

	mu    sync.Mutex
	calls []Request
}

var _ Verifier = (*Fake)(nil)

// Verify implements Verifier.
func (f *Fake) Verify(ctx context.Context, req Request) (Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	f.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if err, ok := f.Errors[req.ID]; ok {
		return Result{}, err
	}
	if res, ok := f.Results[req.ID]; ok {
		return res, nil
	}
	return f.Default, nil
}

// Calls returns a copy of the requests received so far.
func (f *Fake) Calls() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Request(nil), f.calls...)
}
