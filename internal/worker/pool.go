package worker

import (
	"context"
	"sync"
	"time"

	"github.com/sung1011/gitpulse/internal/ai"
	"github.com/sung1011/gitpulse/internal/git"
	"github.com/sung1011/gitpulse/internal/store"
)

// Result represents the outcome of summarizing a single commit.
type Result struct {
	CommitHash string
	Record     store.Record
	Err        error
}

// Options configures the asynchronous summarization worker pool.
type Options struct {
	RepoRoot     string
	Concurrency  int
	MaxDiffChars int
	Excludes     []string
	Language     string
	Summarizer   ai.Summarizer
	Store        *store.Store
}

// Pool runs bounded concurrent AI summarization jobs and caches results into SQLite.
type Pool struct {
	opts    Options
	jobs    chan git.Commit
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
		jobs:     make(chan git.Commit, 64),
		results:  make(chan Result, 64),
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

// Submit queues a commit for summarization unless it is already in flight.
func (p *Pool) Submit(c git.Commit) bool {
	p.mu.Lock()
	if _, exists := p.inFlight[c.Hash]; exists {
		p.mu.Unlock()
		return false
	}
	p.inFlight[c.Hash] = struct{}{}
	p.mu.Unlock()

	select {
	case <-p.ctx.Done():
		p.clearInFlight(c.Hash)
		return false
	case p.jobs <- c:
		return true
	default:
		// Channel full; drop non-blockingly so UI stays responsive.
		p.clearInFlight(c.Hash)
		return false
	}
}

// Close stops all workers and waits for them to exit.
func (p *Pool) Close() {
	p.cancel()
	p.wg.Wait()
}

func (p *Pool) clearInFlight(hash string) {
	p.mu.Lock()
	delete(p.inFlight, hash)
	p.mu.Unlock()
}

func (p *Pool) runWorker() {
	defer p.wg.Done()
	for {
		select {
		case <-p.ctx.Done():
			return
		case c := <-p.jobs:
			res := p.process(c)
			p.clearInFlight(c.Hash)
			select {
			case <-p.ctx.Done():
				return
			case p.results <- res:
			}
		}
	}
}

func (p *Pool) process(c git.Commit) Result {
	diff, err := git.GetCommitDiff(p.opts.RepoRoot, c.Hash, p.opts.MaxDiffChars, p.opts.Excludes)
	if err != nil {
		return Result{CommitHash: c.Hash, Err: err}
	}

	sum, err := p.opts.Summarizer.Summarize(p.ctx, ai.SummarizeRequest{
		Commit:   c,
		Diff:     diff,
		Language: p.opts.Language,
	})
	if err != nil {
		return Result{CommitHash: c.Hash, Err: err}
	}

	changeType := sum.Type
	if changeType == "" {
		changeType = ai.InferChangeTypeFromSubject(c.Subject)
	}
	rec := store.Record{
		RepoPath:    p.opts.RepoRoot,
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
			return Result{CommitHash: c.Hash, Record: rec, Err: err}
		}
	}

	return Result{CommitHash: c.Hash, Record: rec}
}
