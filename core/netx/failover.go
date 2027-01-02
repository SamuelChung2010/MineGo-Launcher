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
	// failoverSilence is how long a response body may stay silent. It equals
	// NewClient's default wait for response headers.
	failoverSilence = 30 * time.Second
	// failoverPause is how long a host that stopped answering goes last.
	// Trying it again costs one silence, so this is long in comparison.
	failoverPause = 10 * time.Minute
	// failoverStrikes is how many transfers in a row must time out before a
	// host goes last. One may be a single bad node behind a mirror.
	failoverStrikes = 2
	// failoverQuiet is the silence that counts when a caller's own deadline
	// ends a request. It is below the 30 s deadlines of the metadata
	// requests; a deadline that cuts off moving data blames nobody.
	failoverQuiet = 20 * time.Second
)

// Failover remembers hosts that stopped answering and moves them behind the
// other sources of a file for a while. A hung mirror thus costs one timeout,
// not one per file. It only reorders: no source is ever refused, so a host
// that is the only one left is still tried.
//
// Transport observes requests, Mirror and Order apply what it learned. Only
// timeouts count; an HTTP error is an answer, and costs no waiting. The zero
// value is ready to use.
type Failover struct {
	now func() time.Time // nil is time.Now

	mu    sync.Mutex
	hosts map[string]hostHealth
}

type hostHealth struct {
	strikes int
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
	h := f.hosts[host]
	h.strikes += strikes
	if h.strikes >= failoverStrikes {
		h = hostHealth{until: f.time().Add(failoverPause)}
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
	ctx, cancel := context.WithCancelCause(r.Context())
	start := time.Now()
	resp, err := t.next.RoundTrip(r.WithContext(ctx))
	if err != nil {
		if timedOut(ctx, err, time.Since(start)) {
			strikes := 1
			if first == r { // The host itself is silent, not one of its nodes.
				strikes = failoverStrikes
			}
			t.f.timedOut(host, strikes)
		}
		cancel(nil)
		return nil, err
	}
	// The next hop's request points at this response's request.
	resp.Request = r
	if resp.Body == nil {
		cancel(nil)
		return resp, nil
	}
	resp.Body = &failoverBody{ReadCloser: resp.Body, f: t.f, host: host, ctx: ctx, cancel: cancel,
		complete: resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent}
	return resp, nil
}

// timedOut reports whether err came from the host's silence, which lasted for
// quiet when the request ended, and not from a caller that gave up.
func timedOut(ctx context.Context, err error, quiet time.Duration) bool {
	var ne net.Error
	switch cause := context.Cause(ctx); {
	case cause == nil:
		return errors.As(err, &ne) && ne.Timeout()
	case errors.Is(cause, silentError{}):
		return true
	default:
		return errors.Is(cause, context.DeadlineExceeded) && quiet >= failoverQuiet
	}
}

type failoverBody struct {
	io.ReadCloser
	f        *Failover
	host     string
	ctx      context.Context
	cancel   context.CancelCauseFunc
	complete bool // reading to the end is a successful transfer
	reported bool
}

func (b *failoverBody) Read(p []byte) (int, error) {
	start := time.Now()
	timer := time.AfterFunc(failoverSilence, func() { b.cancel(silentError{}) })
	n, err := b.ReadCloser.Read(p)
	timer.Stop()
	if err == nil || b.reported {
		return n, err
	}
	b.reported = true
	switch {
	case err == io.EOF:
		if b.complete {
			b.f.answered(b.host)
		}
	case timedOut(b.ctx, err, time.Since(start)):
		b.f.timedOut(b.host, 1)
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
