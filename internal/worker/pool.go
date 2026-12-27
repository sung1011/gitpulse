package worker

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/sung1011/gitpulse/internal/ai"
	"github.com/sung1011/gitpulse/internal/git"
	"github.com/sung1011/gitpulse/internal/store"
)

// ErrRateLimitPaused indicates the pool automatically paused after repeated HTTP 429 rate limits.
var ErrRateLimitPaused = errors.New("触发限流保护，队列已暂停（稍候按 r/R 恢复）")

// Job represents a single commit summarization task for a specific repository.
type Job struct {
	RepoRoot string
	Commit   git.Commit
}

// Result represents the outcome of summarizing a single commit.
type Result struct {
	RepoRoot    string
	CommitHash  string
	Record      store.Record
	Err         error
	CircuitOpen bool
}

// Options configures the asynchronous summarization worker pool.
type Options struct {
	RepoRoot             string // default repo root when SubmitForRepo is not used
	Concurrency          int
	MaxDiffChars         int
	RequestInterval      time.Duration // minimum spacing between AI calls across all workers
	CircuitBreakCount    int           // consecutive 429s before pausing queue (default 3)
	RateLimitCooldown    time.Duration // global cooldown after a 429 without Retry-After (default 10s)
	Excludes             []string
	Language             string
	Summarizer           ai.Summarizer
	Store                *store.Store
	DiffLoader           func(repoRoot, hash string, maxChars int, excludes []string) (git.CommitDiff, error)
}

// Pool runs bounded concurrent AI summarization jobs across one or more repos
// with an unbounded FIFO queue, request pacing, 429 cooldown/circuit breaking, and JSON caching.
type Pool struct {
	opts    Options
	results chan Result

	mu                    sync.Mutex
	queue                 []Job
	inFlight              map[string]struct{}
	notify                chan struct{}
	pauseCh               chan struct{}
	nextAllowedAt         time.Time
	cooldownUntil         time.Time
	consecutiveRateLimits int
	paused                bool

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewPool starts a worker pool with bounded concurrency and rate-limit protection.
func NewPool(opts Options) *Pool {
	if opts.Concurrency <= 0 {
		opts.Concurrency = 3
	}
	if opts.MaxDiffChars <= 0 {
		opts.MaxDiffChars = 12000
	}
	if opts.CircuitBreakCount <= 0 {
		opts.CircuitBreakCount = 3
	}
	if opts.RateLimitCooldown <= 0 {
		opts.RateLimitCooldown = 10 * time.Second
	}
	if opts.DiffLoader == nil {
		opts.DiffLoader = git.GetCommitDiff
	}

	ctx, cancel := context.WithCancel(context.Background())
	p := &Pool{
		opts:     opts,
		results:  make(chan Result, 256),
		inFlight: make(map[string]struct{}),
		notify:   make(chan struct{}, 1),
		pauseCh:  make(chan struct{}),
		ctx:      ctx,
		cancel:   cancel,
	}

	for i := 0; i < opts.Concurrency; i++ {
		p.wg.Add(1)
		go p.runWorker()
	}
	return p
}

// Results returns the channel where completed summarization results are delivered.
func (p *Pool) Results() <-chan Result {
	return p.results
}

// IsPaused reports whether the pool is currently paused by the rate-limit circuit breaker.
func (p *Pool) IsPaused() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.paused
}

// Resume clears the rate-limit circuit breaker and cooldown so new/pending jobs can run.
func (p *Pool) Resume() {
	p.mu.Lock()
	if p.paused {
		p.pauseCh = make(chan struct{})
	}
	p.paused = false
	p.consecutiveRateLimits = 0
	p.cooldownUntil = time.Time{}
	p.mu.Unlock()
	p.signal()
}

// Submit queues a commit for the default RepoRoot unless it is already queued or running.
func (p *Pool) Submit(c git.Commit) bool {
	return p.SubmitForRepo(p.opts.RepoRoot, c)
}

// SubmitForRepo queues a commit for a specific repository unless it is already in flight or paused.
func (p *Pool) SubmitForRepo(repoRoot string, c git.Commit) bool {
	if repoRoot == "" {
		repoRoot = p.opts.RepoRoot
	}
	select {
	case <-p.ctx.Done():
		return false
	default:
	}

	key := repoRoot + ":" + c.Hash

	p.mu.Lock()
	if p.paused {
		p.mu.Unlock()
		return false
	}
	if _, exists := p.inFlight[key]; exists {
		p.mu.Unlock()
		return false
	}
	p.inFlight[key] = struct{}{}
	p.queue = append(p.queue, Job{RepoRoot: repoRoot, Commit: c})
	p.mu.Unlock()

	p.signal()
	return true
}

// Close stops all workers and waits for them to exit.
func (p *Pool) Close() {
	p.cancel()
	p.wg.Wait()
}

func (p *Pool) signal() {
	select {
	case p.notify <- struct{}{}:
	default:
	}
}

func (p *Pool) dequeue() (Job, bool) {
	for {
		p.mu.Lock()
		if !p.paused && len(p.queue) > 0 {
			job := p.queue[0]
			p.queue = p.queue[1:]
			hasMore := len(p.queue) > 0
			p.mu.Unlock()
			if hasMore {
				p.signal()
			}
			return job, true
		}
		p.mu.Unlock()

		select {
		case <-p.ctx.Done():
			return Job{}, false
		case <-p.notify:
		}
	}
}

func (p *Pool) waitPaceAndCooldown() bool {
	for {
		p.mu.Lock()
		if p.paused {
			p.mu.Unlock()
			return false
		}
		pauseCh := p.pauseCh
		now := time.Now()
		waitUntil := p.nextAllowedAt
		if p.cooldownUntil.After(waitUntil) {
			waitUntil = p.cooldownUntil
		}
		if !waitUntil.After(now) {
			if p.opts.RequestInterval > 0 {
				p.nextAllowedAt = now.Add(p.opts.RequestInterval)
			}
			p.mu.Unlock()
			return true
		}
		sleep := waitUntil.Sub(now)
		p.mu.Unlock()

		timer := time.NewTimer(sleep)
		select {
		case <-p.ctx.Done():
			timer.Stop()
			return false
		case <-pauseCh:
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
}

func (p *Pool) clearInFlight(key string) {
	p.mu.Lock()
	delete(p.inFlight, key)
	p.mu.Unlock()
}

func (p *Pool) emitResult(res Result) {
	select {
	case <-p.ctx.Done():
	case p.results <- res:
	}
}

func (p *Pool) handleRateLimit(rlErr *ai.RateLimitError) (opened bool, drained []Job) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.consecutiveRateLimits++
	cd := rlErr.RetryAfter
	if cd <= 0 {
		cd = p.opts.RateLimitCooldown * time.Duration(p.consecutiveRateLimits)
	}
	if cd > 60*time.Second {
		cd = 60 * time.Second
	}
	target := time.Now().Add(cd)
	if target.After(p.cooldownUntil) {
		p.cooldownUntil = target
	}

	if p.consecutiveRateLimits >= p.opts.CircuitBreakCount && !p.paused {
		p.paused = true
		close(p.pauseCh)
		opened = true
		drained = p.queue
		p.queue = nil
		for _, j := range drained {
			delete(p.inFlight, j.RepoRoot+":"+j.Commit.Hash)
		}
	}
	return opened, drained
}

func (p *Pool) recordSuccess() {
	p.mu.Lock()
	p.consecutiveRateLimits = 0
	p.mu.Unlock()
}

func (p *Pool) runWorker() {
	defer p.wg.Done()
	for {
		job, ok := p.dequeue()
		if !ok {
			return
		}

		if !p.waitPaceAndCooldown() {
			p.clearInFlight(job.RepoRoot + ":" + job.Commit.Hash)
			if p.ctx.Err() != nil {
				return
			}
			p.emitResult(Result{
				RepoRoot:    job.RepoRoot,
				CommitHash:  job.Commit.Hash,
				Err:         ErrRateLimitPaused,
				CircuitOpen: true,
			})
			continue
		}

		res := p.process(job)
		p.clearInFlight(job.RepoRoot + ":" + job.Commit.Hash)

		var rlErr *ai.RateLimitError
		if res.Err != nil && errors.As(res.Err, &rlErr) {
			opened, drained := p.handleRateLimit(rlErr)
			res.CircuitOpen = opened
			p.emitResult(res)
			for _, dj := range drained {
				p.emitResult(Result{
					RepoRoot:    dj.RepoRoot,
					CommitHash:  dj.Commit.Hash,
					Err:         ErrRateLimitPaused,
					CircuitOpen: true,
				})
			}
			continue
		}
		if res.Err == nil {
			p.recordSuccess()
		}

		p.emitResult(res)
	}
}

func (p *Pool) process(job Job) Result {
	repoRoot := job.RepoRoot
	c := job.Commit

	diff, err := p.opts.DiffLoader(repoRoot, c.Hash, p.opts.MaxDiffChars, p.opts.Excludes)
	if err != nil {
		return Result{RepoRoot: repoRoot, CommitHash: c.Hash, Err: err}
	}

	sum, err := p.opts.Summarizer.Summarize(p.ctx, ai.SummarizeRequest{
		Commit:   c,
		Diff:     diff,
		Language: p.opts.Language,
	})
	if err != nil {
		return Result{RepoRoot: repoRoot, CommitHash: c.Hash, Err: err}
	}

	changeType := sum.Type
	if changeType == "" {
		changeType = ai.InferChangeTypeFromSubject(c.Subject)
	}
	rec := store.Record{
		RepoPath:    repoRoot,
		CommitHash:  c.Hash,
		ShortHash:   c.ShortHash,
		Author:      c.Author,
		CommittedAt: c.Date,
		RawMessage:  c.RawMessage(),
		ChangeType:  changeType,
		RiskLevel:   sum.Risk,
		RiskReason:  sum.RiskReason,
		Brief:       sum.Brief,
		Details:     sum.Details,
		FilesStat:   diff.Stat,
		Model:       p.opts.Summarizer.ModelName(),
		CreatedAt:   time.Now(),
	}

	if p.opts.Store != nil {
		if err := p.opts.Store.Upsert(rec); err != nil {
			return Result{RepoRoot: repoRoot, CommitHash: c.Hash, Record: rec, Err: err}
		}
	}

	return Result{RepoRoot: repoRoot, CommitHash: c.Hash, Record: rec}
}
