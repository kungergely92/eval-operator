package plan

import (
	"errors"
	"reflect"
	"testing"
)

func TestShards(t *testing.T) {
	tests := []struct {
		name      string
		problems  []string
		shardSize int
		want      []Shard
		wantErr   error
	}{
		{
			name:      "empty suite gives no shards",
			problems:  nil,
			shardSize: 10,
			want:      nil,
		},
		{
			name:      "exact multiple of shard size",
			problems:  []string{"a", "b", "c", "d"},
			shardSize: 2,
			want: []Shard{
				{Index: 0, Problems: []string{"a", "b"}},
				{Index: 1, Problems: []string{"c", "d"}},
			},
		},
		{
			name:      "remainder goes into the last shard",
			problems:  []string{"a", "b", "c"},
			shardSize: 2,
			want: []Shard{
				{Index: 0, Problems: []string{"a", "b"}},
				{Index: 1, Problems: []string{"c"}},
			},
		},
		{
			name:      "input order does not change the plan",
			problems:  []string{"c", "a", "b"},
			shardSize: 2,
			want: []Shard{
				{Index: 0, Problems: []string{"a", "b"}},
				{Index: 1, Problems: []string{"c"}},
			},
		},
		{
			name:      "shard size larger than the suite",
			problems:  []string{"b", "a"},
			shardSize: 10,
			want: []Shard{
				{Index: 0, Problems: []string{"a", "b"}},
			},
		},
		{
			name:      "zero shard size is rejected",
			problems:  []string{"a"},
			shardSize: 0,
			wantErr:   ErrInvalidShardSize,
		},
		{
			name:      "negative shard size is rejected",
			problems:  []string{"a"},
			shardSize: -1,
			wantErr:   ErrInvalidShardSize,
		},
		{name: "Zero shardsize with invalid problem",
			problems:  nil,
			shardSize: 0,
			wantErr:   ErrInvalidShardSize,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Shards(tt.problems, tt.shardSize)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("error = %v, want %v", err, tt.wantErr)
			}
			// Treat nil and empty as equal: callers only range over the result.
			if len(got) == 0 && len(tt.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Shards() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestShardsDoesNotModifyInput(t *testing.T) {
	in := []string{"b", "a", "c"}
	if _, err := Shards(in, 2); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"b", "a", "c"}
	if !reflect.DeepEqual(in, want) {
		t.Errorf("input was modified: got %v, want %v", in, want)
	}
}

func TestShardsCoverEveryProblemExactlyOnce(t *testing.T) {
	in := make([]string, 0, 103)
	for i := 0; i < 103; i++ {
		in = append(in, string(rune('a'+i%26))+string(rune('a'+i/26)))
	}
	shards, err := Shards(in, 10)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	seen := map[string]int{}
	for i, s := range shards {
		if s.Index != i {
			t.Errorf("shard at position %d has Index %d", i, s.Index)
		}
		if len(s.Problems) == 0 || len(s.Problems) > 10 {
			t.Errorf("shard %d has %d problems, want 1..10", i, len(s.Problems))
		}
		for _, p := range s.Problems {
			seen[p]++
		}
	}
	if len(seen) != len(in) {
		t.Errorf("covered %d distinct problems, want %d", len(seen), len(in))
	}
	for p, n := range seen {
		if n != 1 {
			t.Errorf("problem %q appears in %d shards, want 1", p, n)
		}
	}
}
