package download

import (
	"container/list"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

type largeFileKey struct{}

// yieldKey marks a request whose file has another source to try.
type yieldKey struct{}

// Limit each actual HTTP hop, including redirects. Hold the slot until
// the response body closes, and never charge queue time as a network stall.
type transport struct {
	next       http.RoundTripper
	opts       Options
	mu         sync.Mutex
	hosts      map[string]*hostQueue
	order      list.List
	busy, turn int
}

type hostQueue struct {
	name    string
	pos     *list.Element
	busy    int
	waiting [2]list.List
}

func newTransport(next http.RoundTripper, opts Options) *transport {
	if next == nil {
		next = http.DefaultTransport
	}
	return &transport{next: next, opts: opts, hosts: make(map[string]*hostQueue)}
}

// Alternate small and large files and rotate hosts. Scan hosts rather than
// thousands of waiting assets when one origin is at its limit.
func (t *transport) dispatch() {
	for t.busy < t.opts.Concurrency {
		if !t.start(t.turn) && !t.start(1-t.turn) {
			return
		}
	}
}

func (t *transport) start(class int) bool {
	for el := t.order.Front(); el != nil; el = el.Next() {
		host := el.Value.(*hostQueue)
		q := &host.waiting[class]
		if host.busy >= t.opts.PerHost || q.Len() == 0 {
			continue
		}
		host.busy++
		t.busy++
		t.turn = 1 - class
		t.order.MoveToBack(el)
		close(q.Remove(q.Front()).(chan struct{}))
		return true
	}
	return false
}

func (t *transport) acquire(ctx context.Context, name string) (*hostQueue, error) {
	class := 0
	if large, _ := ctx.Value(largeFileKey{}).(bool); large {
		class = 1
	}
	ready := make(chan struct{})
	t.mu.Lock()
	host := t.hosts[name]
	if host == nil {
		host = &hostQueue{name: name}
		host.pos = t.order.PushBack(host)
		t.hosts[name] = host
	}
	q := &host.waiting[class]
	el := q.PushBack(ready)
	t.dispatch()
	t.mu.Unlock()
	select {
	case <-ready:
		return host, nil
	case <-ctx.Done():
		t.mu.Lock()
		select {
		case <-ready:
			t.releaseLocked(host)
		default:
			q.Remove(el)
			t.prune(host)
		}
		t.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (t *transport) prune(host *hostQueue) {
	if host.busy == 0 && host.waiting[0].Len() == 0 && host.waiting[1].Len() == 0 {
		delete(t.hosts, host.name)
		t.order.Remove(host.pos)
	}
}

func (t *transport) releaseLocked(host *hostQueue) {
	t.busy--
	host.busy--
	t.prune(host)
	t.dispatch()
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	host, err := t.acquire(req.Context(), strings.ToLower(strings.TrimSuffix(req.URL.Hostname(), ".")))
	if err != nil {
		return nil, err
	}
	// The host may have gone silent while this request was queued for it.
	if yield, _ := req.Context().Value(yieldKey{}).(bool); yield && t.opts.Sources != nil && t.opts.Sources.Down(req.URL.Host) {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.releaseLocked(host)
		return nil, failure{"download.stall", true, errors.New("source stopped responding")}
	}
	// A timeout as the cause lets Sources tell a stall from a cancelled task.
	ctx, cancelCause := context.WithCancelCause(req.Context())
	cancel := func() { cancelCause(nil) }
	stall := func() { cancelCause(context.DeadlineExceeded) }
	done := sync.OnceFunc(func() {
		cancel()
		t.mu.Lock()
		defer t.mu.Unlock()
		t.releaseLocked(host)
	})
	timer := time.AfterFunc(t.opts.StallTimeout, stall)
	resp, err := t.next.RoundTrip(req.WithContext(ctx))
	if !timer.Stop() {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		done()
		return nil, stallError()
	}
	if err != nil {
		done()
		return nil, err
	}
	// Custom transports may omit Request. Keep the actual hop available for
	// validating a resumed response after redirects.
	resp.Request = req
	if resp.Body == nil {
		if resp.ContentLength > 0 {
			done()
			return nil, io.ErrUnexpectedEOF
		}
		resp.Body = http.NoBody
	}
	resp.Body = &watchedBody{ReadCloser: resp.Body, opts: t.opts, stall: stall, cancel: cancel, done: done}
	return resp, nil
}

func stallError() error { return failure{"download.stall", true, errors.New("download stalled")} }

// Time only blocking network reads. Restoring a large prefix, hashing and
// waiting for disk writes must not make a healthy source look stalled.
type watchedBody struct {
	io.ReadCloser
	opts    Options
	stall   func()
	cancel  func()
	done    func()
	elapsed time.Duration
	bytes   int64
}

func (b *watchedBody) Read(p []byte) (int, error) {
	start := time.Now()
	timer := time.AfterFunc(b.opts.StallTimeout, b.stall)
	n, err := b.ReadCloser.Read(p)
	if !timer.Stop() {
		return n, stallError()
	}
	if b.opts.MinBytesPerSecond > 0 {
		b.elapsed += time.Since(start)
		b.bytes += int64(n)
		if b.elapsed >= b.opts.StallTimeout {
			if float64(b.bytes)/b.elapsed.Seconds() < float64(b.opts.MinBytesPerSecond) {
				b.cancel()
				return n, failure{"download.slow", true, errors.New("below minimum download speed")}
			}
			b.elapsed, b.bytes = 0, 0
		}
	}
	return n, err
}

func (b *watchedBody) Close() error {
	defer b.done()
	return b.ReadCloser.Close()
}
