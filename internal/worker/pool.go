package worker

import (
	"context"
	"sync"
	"time"

	"github.com/sung1011/gitpulse/internal/ai"
	"github.com/sung1011/gitpulse/internal/git"
	"github.com/sung1011/gitpulse/internal/store"
)

// Job represents a single commit summarization task for a specific repository.
type Job struct {
	RepoRoot string
	Commit   git.Commit
}

// Result represents the outcome of summarizing a single commit.
type Result struct {
	RepoRoot   string
	CommitHash string
	Record     store.Record
	Err        error
}

// Options configures the asynchronous summarization worker pool.
type Options struct {
	RepoRoot     string // default repo root when SubmitForRepo is not used
	Concurrency  int
	MaxDiffChars int
	Excludes     []string
	Language     string
	Summarizer   ai.Summarizer
	Store        *store.Store
}

// Pool runs bounded concurrent AI summarization jobs across one or more repos and caches results into SQLite.
type Pool struct {
	opts    Options
	jobs    chan Job
	results chan Result

	mu       sync.Mutex
	inFlight map[string]struct{}

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewPool starts a worker pool with bounded concurrency.
func NewPool(opts Options) *Pool {
	if opts.Concurrency <= 0 {
		opts.Concurrency = 3
	}
	if opts.MaxDiffChars <= 0 {
		opts.MaxDiffChars = 12000
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &Pool{
		opts:     opts,
		jobs:     make(chan Job, 128),
		results:  make(chan Result, 128),
		inFlight: make(map[string]struct{}),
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

// Submit queues a commit for the default RepoRoot unless it is already in flight.
func (p *Pool) Submit(c git.Commit) bool {
	return p.SubmitForRepo(p.opts.RepoRoot, c)
}

// SubmitForRepo queues a commit for a specific repository unless it is already in flight.
func (p *Pool) SubmitForRepo(repoRoot string, c git.Commit) bool {
	if repoRoot == "" {
		repoRoot = p.opts.RepoRoot
	}
	key := repoRoot + ":" + c.Hash

	p.mu.Lock()
	if _, exists := p.inFlight[key]; exists {
		p.mu.Unlock()
		return false
	}
	p.inFlight[key] = struct{}{}
	p.mu.Unlock()

	select {
	case <-p.ctx.Done():
		p.clearInFlight(key)
		return false
	case p.jobs <- Job{RepoRoot: repoRoot, Commit: c}:
		return true
	default:
		// Channel full; drop non-blockingly so UI stays responsive.
		p.clearInFlight(key)
		return false
	}
}

// Close stops all workers and waits for them to exit.
func (p *Pool) Close() {
	p.cancel()
	p.wg.Wait()
}

func (p *Pool) clearInFlight(key string) {
	p.mu.Lock()
	delete(p.inFlight, key)
	p.mu.Unlock()
}

func (p *Pool) runWorker() {
	defer p.wg.Done()
	for {
		select {
		case <-p.ctx.Done():
			return
		case job := <-p.jobs:
			res := p.process(job)
			p.clearInFlight(job.RepoRoot + ":" + job.Commit.Hash)
			select {
			case <-p.ctx.Done():
				return
			case p.results <- res:
			}
		}
	}
}

func (p *Pool) process(job Job) Result {
	repoRoot := job.RepoRoot
	c := job.Commit

	diff, err := git.GetCommitDiff(repoRoot, c.Hash, p.opts.MaxDiffChars, p.opts.Excludes)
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
