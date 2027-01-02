package download

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SamuelChung2010/MineGo/core/task"
)

// Options configures one shared Engine. Limits apply across all its Fetch calls.
type Options struct {
	// Concurrency defaults to 8. PerHost defaults to 4. At most
	// 4×Concurrency files are worked on at once: transfers with the disk
	// work around them, and re-checks of files taken over from a cancelled
	// Fetch; the rest wait their turn. Initial local checks have a
	// separate per-Fetch bound outside this limit.
	Concurrency, PerHost int
	// Retries is the number of additional rounds over the ordered sources.
	// Zero tries each source once. Backoff defaults to 250 ms and doubles up to 30 s.
	Retries int
	Backoff time.Duration
	// StallTimeout bounds silence (default 30 s). MinBytesPerSecond, when
	// positive, also bounds sustained low speed over each StallTimeout window.
	StallTimeout      time.Duration
	MinBytesPerSecond int64
	// HashCachePath is an optional JSON file in a trusted cache directory.
	// Without it the cache lives only as long as this engine.
	HashCachePath string
	// Sources, when set, knows which hosts stopped answering. Files then
	// try those last, and one already queued for such a host moves on to
	// its next source instead of waiting for its own timeout.
	Sources SourceHealth
}

// SourceHealth is what the engine asks about hosts; netx.Failover is one. It
// learns by observing the transport of the client given to New.
type SourceHealth interface {
	// Order returns urls with the sources to avoid last.
	Order(urls []string) []string
	// Down reports whether a URL's host is one to avoid.
	Down(host string) bool
}

type engine struct {
	client *http.Client
	opts   Options
	cache  *hashCache
	// slots bounds the files worked on across all Fetch calls (see take).
	// Fetch starts a goroutine for each file; unbounded, thousands of them
	// blocked in file-system calls would each hold an OS thread (about
	// 4,000 for one Minecraft version on Windows, where Go stops the
	// program at 10,000).
	slots  chan struct{}
	mu     sync.Mutex
	active map[string]*flight
}

// New builds a concurrent engine around the supplied non-nil HTTP client.
// Its transport (including proxy policy), redirects, cookies and timeouts
// are preserved. The caller's client is never modified.
func New(client *http.Client, opts Options) Engine {
	if opts.Concurrency <= 0 {
		opts.Concurrency = 8
	}
	if opts.PerHost <= 0 {
		opts.PerHost = 4
	}
	if opts.Backoff <= 0 {
		opts.Backoff = 250 * time.Millisecond
	}
	if opts.StallTimeout <= 0 {
		opts.StallTimeout = 30 * time.Second
	}
	copyClient := *client
	copyClient.Transport = newTransport(client.Transport, opts)
	return &engine{
		client: &copyClient,
		opts:   opts,
		cache:  newCache(opts.HashCachePath),
		slots:  make(chan struct{}, 4*opts.Concurrency),
		active: make(map[string]*flight),
	}
}

type failure struct {
	code  string
	retry bool
	err   error
}

func (e failure) Error() string     { return e.err.Error() }
func (e failure) Unwrap() error     { return e.err }
func (e failure) ErrorCode() string { return e.code }
func (e failure) Retryable() bool   { return e.retry }

type flight struct {
	file      File
	done      chan struct{}
	result    Result
	cancelled bool
}

func (e *engine) claim(f File) (*flight, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if current := e.active[f.Path]; current != nil {
		return current, false
	}
	current := &flight{file: f, done: make(chan struct{}), result: Result{Path: f.Path}}
	e.active[f.Path] = current
	return current, true
}

// take waits for one of the engine's slots unless ctx ends first. An owner
// takes a slot before it downloads its file, or re-checks a file it took
// over. Initial checks use no slots, so they never queue behind transfers.
// A goroutine holds at most one slot and never waits for another flight
// while holding it, so waiting here cannot deadlock.
func (e *engine) take(ctx context.Context) error {
	select {
	case e.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// give returns a slot obtained from take.
func (e *engine) give() { <-e.slots }

func (e *engine) finish(p *flight, ctx context.Context) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p.cancelled = ctx.Err() != nil
	delete(e.active, p.file.Path)
	close(p.done)
}

type job struct {
	file    File
	err     error
	current *flight
	owner   bool
	planned int64
}

// Combine compatible requirements before doing any I/O. A weaker duplicate
// must never silently discard a required flag, digest or executable bit.
func plan(files []File) []job {
	jobs := make([]job, 0, len(files))
	index := make(map[string]int, len(files))
	for _, f := range files {
		i, ok := index[f.Path]
		if !ok {
			index[f.Path] = len(jobs)
			j := job{file: f}
			j.file.URLs = slices.Clone(f.URLs)
			if !filepath.IsAbs(f.Path) || filepath.Clean(f.Path) != f.Path || f.Size < 0 {
				j.err = errors.New("expected a clean absolute path and nonnegative size")
			}
			jobs = append(jobs, j)
			continue
		}
		j := &jobs[i]
		d := &j.file
		d.Required = d.Required || f.Required
		d.Executable = d.Executable || f.Executable
		if f.Size != 0 {
			if f.Size < 0 || d.Size != 0 && d.Size != f.Size {
				j.err = errors.New("conflicting sizes")
			}
			d.Size = f.Size
		}
		for dst, src := range map[*string]string{&d.Hash.SHA1: f.Hash.SHA1, &d.Hash.SHA256: f.Hash.SHA256, &d.Hash.SHA512: f.Hash.SHA512} {
			if src != "" {
				if *dst != "" && !strings.EqualFold(*dst, src) {
					j.err = errors.New("conflicting checksums")
				}
				*dst = src
			}
		}
		for _, u := range f.URLs {
			if !slices.Contains(d.URLs, u) {
				d.URLs = append(d.URLs, u)
			}
		}
	}
	return jobs
}

type progress struct {
	task.Handle
	bytes atomic.Int64
}

// Each transfer has a byte budget from the initial plan. Grow it when a
// restart, rejected payload or unknown length adds actual network work.
type meter struct {
	p         *progress
	remaining int64
}

func (m *meter) add(n int64) {
	if n > m.remaining {
		m.p.AddTotal(0, n-m.remaining)
		m.remaining = n
	}
	m.remaining -= n
	m.p.bytes.Add(n)
	m.p.Add(0, n)
}

const (
	checkWorkers      = 4
	minParallelChecks = 16
)

func (e *engine) Fetch(ctx context.Context, files []File, h task.Handle) (Report, error) {
	return e.fetch(ctx, files, h, checkWorkers)
}

func (e *engine) fetch(ctx context.Context, files []File, h task.Handle, workers int) (Report, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(h.Context(), cancel)
	defer stop()
	if h.Context().Err() != nil {
		cancel()
	}
	jobs := plan(files)
	report := Report{Results: make([]Result, len(jobs))}
	p := &progress{Handle: h}
	serial := workers <= 1 || len(jobs) < minParallelChecks
	checker := fileChecker{hashCache: e.cache}
	// Reserve paths without waiting. Two overlapping batches may each own
	// part of the other's work, so no waiter may block this planning pass.
	for i := range jobs {
		j := &jobs[i]
		r := &report.Results[i]
		r.Path = j.file.Path
		r.Err = j.err
		if r.Err == nil {
			r.Err = ctx.Err()
		}
		if r.Err != nil {
			continue
		}
		j.current, j.owner = e.claim(j.file)
		if serial && j.owner {
			e.checkOwner(ctx, &checker, j, r)
		}
	}
	if !serial {
		e.checkOwners(ctx, jobs, report.Results, workers)
	}

	// Only pending owners have a transfer budget. Waiters account for
	// their bytes in run if they take over a file.
	var present, total int64
	for i := range jobs {
		j := &jobs[i]
		if report.Results[i].Skipped {
			present++
		}
		if !j.owner || j.current == nil {
			continue
		}
		j.planned = plannedBytes(j.file)
		total += j.planned
	}
	h.SetTotal(int64(len(jobs)), total)
	p.Add(present, 0)
	var wg sync.WaitGroup
	for i := range jobs {
		if jobs[i].current == nil {
			continue
		}
		wg.Go(func() { report.Results[i] = e.run(ctx, jobs[i], p) })
	}
	wg.Wait()
	e.cache.flush()
	report.Bytes = p.bytes.Load()
	var errs []error
	for i := range report.Results {
		r := &report.Results[i]
		if r.Err != nil {
			r.Err = fmt.Errorf("download %s: %w", r.Path, r.Err)
			if jobs[i].file.Required {
				errs = append(errs, r.Err)
			}
		}
	}
	return report, errors.Join(append(errs, ctx.Err())...)
}

// Each index goes to one worker. On cancellation the remaining owners
// still need their flights closed, but require no more file I/O.
func (e *engine) checkOwners(ctx context.Context, jobs []job, results []Result, workers int) {
	var next atomic.Int64
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			checker := fileChecker{hashCache: e.cache}
			for {
				i := int(next.Add(1)) - 1
				if i >= len(jobs) {
					return
				}
				if jobs[i].owner {
					e.checkOwner(ctx, &checker, &jobs[i], &results[i])
				}
			}
		})
	}
	wg.Wait()
}

func (e *engine) checkOwner(ctx context.Context, checker *fileChecker, j *job, r *Result) {
	r.Err = ctx.Err()
	if r.Err == nil {
		r.Skipped, r.Err = checker.present(ctx, j.file)
	}
	if r.Skipped || r.Err != nil {
		j.current.result = *r
		e.finish(j.current, ctx)
		j.current = nil
	}
}

func (e *engine) run(ctx context.Context, j job, p *progress) Result {
	f := j.file
	// held tells whether this file holds a slot. A file taken over from
	// another batch is checked and planned with the slot it is downloaded
	// with; no slot is held while waiting on another batch.
	held := false
	for !j.owner {
		other := j.current
		select {
		case <-ctx.Done():
			return Result{Path: f.Path, Err: ctx.Err()}
		case <-other.done:
		}
		same := other.file.Size == f.Size && other.file.Hash == f.Hash && (!f.Executable || other.file.Executable)
		if same && other.result.Err == nil {
			p.Add(1, 0)
			return Result{Path: f.Path, Skipped: true}
		}
		if same && !other.cancelled && slices.Equal(other.file.URLs, f.URLs) {
			return other.result
		}
		// An independent caller may outlive the owner or require extra checks.
		j.current, j.owner = e.claim(f)
		if j.owner {
			err := e.take(ctx)
			held = err == nil
			ok := false
			if held {
				checker := fileChecker{hashCache: e.cache}
				ok, err = checker.present(ctx, f)
			}
			if ok || err != nil {
				if held {
					e.give()
				}
				if ok {
					p.Add(1, 0)
				}
				j.current.result = Result{Path: f.Path, Skipped: ok, Err: err}
				e.finish(j.current, ctx)
				return j.current.result
			}
			j.planned = plannedBytes(f)
			p.AddTotal(0, j.planned)
		}
	}
	defer e.finish(j.current, ctx)
	r := &j.current.result
	if !held {
		if r.Err = e.take(ctx); r.Err != nil {
			return *r
		}
	}
	defer e.give()
	r.Source, r.Err = e.download(ctx, f, &meter{p: p, remaining: j.planned})
	if r.Err == nil {
		p.Add(1, 0)
	}
	return *r
}
