package worker

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sung1011/gitpulse/internal/ai"
	"github.com/sung1011/gitpulse/internal/git"
)

type fakeSummarizer struct {
	mu           sync.Mutex
	calls        int
	timestamps   []time.Time
	failWith     error
	failCount    int
	summaryBrief string
}

func (f *fakeSummarizer) ModelName() string { return "fake-model" }

func (f *fakeSummarizer) Summarize(ctx context.Context, req ai.SummarizeRequest) (ai.Summary, error) {
	f.mu.Lock()
	f.calls++
	f.timestamps = append(f.timestamps, time.Now())
	shouldFail := f.failWith != nil && (f.failCount == 0 || f.calls <= f.failCount)
	err := f.failWith
	brief := f.summaryBrief
	f.mu.Unlock()

	if shouldFail {
		return ai.Summary{}, err
	}
	if brief == "" {
		brief = "ok " + req.Commit.ShortHash
	}
	return ai.Summary{Type: "feat", Risk: "low", Brief: brief}, nil
}

func (f *fakeSummarizer) SummarizeCatchUp(ctx context.Context, req ai.CatchUpRequest) (string, error) {
	return "catchup", nil
}

func (f *fakeSummarizer) AskCommit(ctx context.Context, req ai.AskCommitRequest) (string, error) {
	return "answer: " + req.Question, nil
}

func fakeDiffLoader(repoRoot, hash string, maxChars int, excludes []string) (git.CommitDiff, error) {
	return git.CommitDiff{Stat: "a.go | 1 +", Diff: "+line"}, nil
}

func TestPoolUnboundedQueueAndDeduplication(t *testing.T) {
	var seen atomic.Int32
	sum := &fakeSummarizer{}
	pool := NewPool(Options{
		RepoRoot:        "/tmp/r",
		Concurrency:     4,
		RequestInterval: 0,
		Summarizer:      sum,
		DiffLoader:      fakeDiffLoader,
	})
	defer pool.Close()

	// Submit 160 unique jobs (> old 128 channel cap) plus duplicates.
	const total = 160
	for i := 0; i < total; i++ {
		c := git.Commit{Hash: fmt.Sprintf("hash-%03d", i), ShortHash: fmt.Sprintf("h%03d", i), Subject: "feat: test"}
		if !pool.SubmitForRepo("/tmp/r", c) {
			t.Fatalf("expected submit %d to succeed", i)
		}
		// Immediate duplicate should be rejected while in-flight/queued.
		_ = pool.SubmitForRepo("/tmp/r", c)
	}

	got := make(map[string]bool)
	timeout := time.After(5 * time.Second)
	for len(got) < total {
		select {
		case res := <-pool.Results():
			if res.Err != nil {
				t.Fatalf("unexpected error for %s: %v", res.CommitHash, res.Err)
			}
			got[res.CommitHash] = true
			seen.Add(1)
		case <-timeout:
			t.Fatalf("timed out waiting for %d results, got %d", total, len(got))
		}
	}
}

func TestPoolRequestPacing(t *testing.T) {
	sum := &fakeSummarizer{}
	const interval = 25 * time.Millisecond
	pool := NewPool(Options{
		RepoRoot:        "/tmp/r",
		Concurrency:     3,
		RequestInterval: interval,
		Summarizer:      sum,
		DiffLoader:      fakeDiffLoader,
	})
	defer pool.Close()

	for i := 0; i < 4; i++ {
		pool.SubmitForRepo("/tmp/r", git.Commit{Hash: fmt.Sprintf("p-%d", i), ShortHash: fmt.Sprintf("p%d", i)})
	}
	for i := 0; i < 4; i++ {
		select {
		case res := <-pool.Results():
			if res.Err != nil {
				t.Fatalf("unexpected err: %v", res.Err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for paced results")
		}
	}

	sum.mu.Lock()
	defer sum.mu.Unlock()
	if len(sum.timestamps) != 4 {
		t.Fatalf("expected 4 timestamps, got %d", len(sum.timestamps))
	}
	elapsed := sum.timestamps[3].Sub(sum.timestamps[0])
	if elapsed < 2*interval {
		t.Fatalf("expected total elapsed >= %v due to pacing, got %v", 2*interval, elapsed)
	}
}

func TestPoolCircuitBreakerAndResume(t *testing.T) {
	sum := &fakeSummarizer{
		failWith: &ai.RateLimitError{StatusCode: 429, RetryAfter: 5 * time.Millisecond, Message: "rpm exceeded"},
	}
	pool := NewPool(Options{
		RepoRoot:          "/tmp/r",
		Concurrency:       1,
		CircuitBreakCount: 2,
		RateLimitCooldown: 5 * time.Millisecond,
		Summarizer:        sum,
		DiffLoader:        fakeDiffLoader,
	})
	defer pool.Close()

	for i := 0; i < 4; i++ {
		pool.SubmitForRepo("/tmp/r", git.Commit{Hash: fmt.Sprintf("rl-%d", i), ShortHash: fmt.Sprintf("rl%d", i)})
	}

	sawCircuitOpen := false
	sawDrainedPause := false
	for i := 0; i < 4; i++ {
		select {
		case res := <-pool.Results():
			if res.CircuitOpen {
				sawCircuitOpen = true
			}
			if errors.Is(res.Err, ErrRateLimitPaused) {
				sawDrainedPause = true
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for circuit breaker result %d", i)
		}
	}

	if !pool.IsPaused() || !sawCircuitOpen || !sawDrainedPause {
		t.Fatalf("expected circuit breaker paused=%v open=%v drained=%v", pool.IsPaused(), sawCircuitOpen, sawDrainedPause)
	}

	// Submissions while paused are rejected until Resume().
	if pool.SubmitForRepo("/tmp/r", git.Commit{Hash: "blocked"}) {
		t.Fatal("expected SubmitForRepo to return false while paused")
	}

	// Clear error, resume, and verify subsequent submit succeeds.
	sum.mu.Lock()
	sum.failWith = nil
	sum.mu.Unlock()
	pool.Resume()

	if !pool.SubmitForRepo("/tmp/r", git.Commit{Hash: "recovered", ShortHash: "rec1"}) {
		t.Fatal("expected SubmitForRepo to succeed after Resume")
	}
	select {
	case res := <-pool.Results():
		if res.Err != nil || res.CommitHash != "recovered" {
			t.Fatalf("expected recovered result, got %+v", res)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for recovered result")
	}
}
