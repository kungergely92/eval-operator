// Package plan splits an eval suite into shards.
//
// It is pure logic with no Kubernetes dependencies, so it's cheap to test
// exhaustively, and the controller stays focused on talking to the API server.
package plan

import (
	"errors"
	"slices"
)

// ErrInvalidShardSize is returned when shardSize is less than 1.
var ErrInvalidShardSize = errors.New("shard size must be at least 1")

// Shard is one unit of work: a fixed list of problems handled by one Job.
type Shard struct {
	Index    int
	Problems []string
}

// Shards splits problems into consecutive shards of at most shardSize problems.
//
// The result MUST be deterministic for the same set of problems, whatever
// order they arrive in. The operator recomputes the plan on every reconcile,
// including after a crash or a leader change, and "shard 3" must always mean
// the same problems. Otherwise a retried shard can cover different problems
// than the original one, and results get double-counted or silently skipped.
// (Go map iteration order is random, and ConfigMap data is a map.)
//
// It must not modify the caller's slice. shards_test.go describes the contract.
func Shards(problems []string, shardSize int) ([]Shard, error) {
	var shards []Shard

	if shardSize < 1 {
		return nil, ErrInvalidShardSize
	}

	sorted := slices.Clone(problems)

	slices.Sort(sorted)
	for start := 0; start < len(sorted); start += shardSize {
		var shard Shard
		end := min(start+shardSize, len(sorted))
		shard.Problems = sorted[start:end]
		shard.Index = len(shards)
		shards = append(shards, shard)
	}
	return shards, nil
}
