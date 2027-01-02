package netx

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// failoverQuiet is the silence that counts against a host. Counting it
	// while it lasts leaves no doubt why a request ended: a caller's deadline
	// or cancellation says nothing by itself. It is the 30 s that callers, the
	// download engine and http.Transport wait, less a margin to come first.
	failoverQuiet = 29 * time.Second
	// failoverSilence is how long a response body may stay silent. It equals
	// NewClient's default wait for response headers.
	failoverSilence = 30 * time.Second
	// failoverPause is how long a host that stopped answering goes last.
	// Trying it again costs one silence, so this is long in comparison.
	failoverPause = 10 * time.Minute
	// failoverStrikes is how many requests in a row must go silent before a
	// host goes last. One may be a single bad node behind a mirror.
	failoverStrikes = 2
)

// Failover remembers hosts that stopped answering and moves them behind the
// other sources of a file for a while. A hung mirror thus costs one timeout,
// not one per file. It only reorders: no source is ever refused, so a host
// that is the only one left is still tried.
//
// Transport observes requests, Mirror and Order apply what it learned. Only
// silence counts; an HTTP error is an answer, and costs no waiting. The zero
// value is ready to use.
type Failover struct {
	now func() time.Time // nil is time.Now

	mu    sync.Mutex
	hosts map[string]hostHealth
}

type hostHealth struct {
	strikes int
	last    time.Time // of the latest strike; an old one is forgotten
	until   time.Time
}

// NewFailover returns a Failover that considers every host healthy. A nil
// now uses time.Now.
func NewFailover(now func() time.Time) *Failover { return &Failover{now: now} }

func (f *Failover) time() time.Time {
	if f.now == nil {
		return time.Now()
	}
	return f.now()
}

func hostKey(u *url.URL) string { return strings.ToLower(u.Host) }

// Down reports whether host (with its port, if the URL names one) recently
// stopped answering.
func (f *Failover) Down(host string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.time().Before(f.hosts[strings.ToLower(host)].until)
}

// Order returns urls with those on hosts that are Down last, otherwise in
// their given order.
func (f *Failover) Order(urls []string) []string {
	var up, down []string
	for _, raw := range urls {
		if u, err := url.Parse(raw); err == nil && f.Down(u.Host) {
			down = append(down, raw)
		} else {
			up = append(up, raw)
		}
	}
	return slices.Concat(up, down)
}

func (f *Failover) timedOut(host string, strikes int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.time()
	h := f.hosts[host]
	if now.Sub(h.last) >= failoverPause {
		h.strikes = 0
	}
	h.strikes, h.last = h.strikes+strikes, now
	if h.strikes >= failoverStrikes {
		h = hostHealth{until: now.Add(failoverPause)}
	}
	if f.hosts == nil {
		f.hosts = make(map[string]hostHealth)
	}
	f.hosts[host] = h
}

func (f *Failover) answered(host string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.hosts, host)
}

// Mirror returns m with its candidates in Order.
func (f *Failover) Mirror(m Mirror) Mirror { return failoverMirror{f, m} }

type failoverMirror struct {
	f    *Failover
	next Mirror
}

func (m failoverMirror) Candidates(official string) []string {
	return m.f.Order(m.next.Candidates(official))
}

// Transport returns next with its requests observed. It also ends a response
// whose body stays silent for 30 s, which http.Transport never does; a slow
// but moving body is left alone. A nil next is http.DefaultTransport.
func (f *Failover) Transport(next http.RoundTripper) http.RoundTripper {
	if next == nil {
		next = http.DefaultTransport
	}
	return failoverTransport{f, next}
}

type failoverTransport struct {
	f    *Failover
	next http.RoundTripper
}

// silentError is the cause of a request cancelled because of silence.
type silentError struct{}

func (silentError) Error() string   { return "netx: response stalled" }
func (silentError) Timeout() bool   { return true }
func (silentError) Temporary() bool { return true }

func (t failoverTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	// A redirect belongs to the host that issued it: a mirror hands out its
	// nodes this way, and it is the mirror that the next request can avoid.
	first := r
	for first.Response != nil && first.Response.Request != nil {
		first = first.Response.Request
	}
	host := hostKey(first.URL)
	strikes := 1
	if first == r { // The host itself is silent, not one of its nodes.
		strikes = failoverStrikes
	}
	ctx, cancel := context.WithCancelCause(r.Context())
	quiet := time.AfterFunc(failoverQuiet, func() { t.f.timedOut(host, strikes) })
	resp, err := t.next.RoundTrip(r.WithContext(ctx))
	counted := !quiet.Stop()
	if err != nil {
		if !counted && gaveUp(ctx, err) {
			t.f.timedOut(host, strikes)
		}
		cancel(nil)
		return nil, err
	}
	success := resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent
	if r.Method == http.MethodHead && success || !success && (resp.StatusCode < 300 || resp.StatusCode > 399) {
		// Nothing more to wait for: an error is an answer as well. A redirect
		// is not yet one.
		t.f.answered(host)
	}
	// The next hop's request points at this response's request.
	resp.Request = r
	if resp.Body == nil {
		cancel(nil)
		return resp, nil
	}
	resp.Body = &failoverBody{ReadCloser: resp.Body, f: t.f, host: host, ctx: ctx, cancel: cancel, success: success}
	return resp, nil
}

// gaveUp reports whether a limit shorter than failoverQuiet ended a silent
// request: the dialer's, or the download engine's, which cancels with a
// timeout as the cause. The caller's own deadline is not one.
func gaveUp(ctx context.Context, err error) bool {
	if cause := context.Cause(ctx); cause != nil {
		err = cause
	}
	var ne net.Error
	return !errors.Is(err, context.DeadlineExceeded) && errors.As(err, &ne) && ne.Timeout()
}

type failoverBody struct {
	io.ReadCloser
	f       *Failover
	host    string
	ctx     context.Context
	cancel  context.CancelCauseFunc
	success bool // reading to the end completes a transfer
	counted sync.Once
}

func (b *failoverBody) Read(p []byte) (int, error) {
	count := func() { b.counted.Do(func() { b.f.timedOut(b.host, 1) }) }
	quiet := time.AfterFunc(failoverQuiet, count)
	silent := time.AfterFunc(failoverSilence, func() { b.cancel(silentError{}) })
	n, err := b.ReadCloser.Read(p)
	quiet.Stop()
	silent.Stop()
	if err == io.EOF && b.success {
		b.f.answered(b.host)
	} else if err != nil && err != io.EOF {
		if gaveUp(b.ctx, err) {
			count()
		}
		if errors.Is(context.Cause(b.ctx), silentError{}) {
			err = silentError{}
		}
	}
	return n, err
}

func (b *failoverBody) Close() error {
	defer b.cancel(nil)
	return b.ReadCloser.Close()
}
