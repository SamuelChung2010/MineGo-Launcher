package download

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/SamuelChung2010/MineGo/core/netx"
	"github.com/SamuelChung2010/MineGo/core/task"
)

type trip func(*http.Request) (*http.Response, error)

func (f trip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func reply(r *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Request: r}
}

// fixedHealth lists the hosts that are down, whatever happens.
type fixedHealth struct {
	mu   sync.Mutex
	down []string
}

func (h *fixedHealth) Down(host string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Contains(h.down, host)
}
func (h *fixedHealth) Order(urls []string) []string { return urls }

// Every source is asked, even one that first gave way to others.
func TestDownSourcesAreStillTried(t *testing.T) {
	for _, down := range [][]string{{"mirror.test"}, {"mirror.test", "official.test"}} {
		e := New(&http.Client{Transport: trip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "official.test" {
				return reply(r, 404, ""), nil
			}
			return reply(r, 200, "data"), nil
		})}, Options{Sources: &fixedHealth{down: down}})
		path := filepath.Join(t.TempDir(), "f")
		if _, err := e.Fetch(t.Context(), []File{fileAt(path, "data", "https://mirror.test/f", "https://official.test/f")}, task.Nop(t.Context())); err != nil {
			t.Errorf("down %v: %v", down, err)
			continue
		}
		contents(t, path, "data")
	}
}

// Requests queued for the silent node of a mirror give way as well.
func TestQueueForRedirectedNodeGivesWay(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		var hits atomic.Int64
		f := netx.NewFailover(nil)
		e := New(&http.Client{Transport: f.Transport(trip(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Host {
			case "mirror.test":
				resp := reply(r, 302, "")
				resp.Header.Set("Location", "https://node.test"+r.URL.Path)
				return resp, nil
			case "node.test":
				hits.Add(1)
				<-r.Context().Done()
				return nil, context.Cause(r.Context())
			}
			return reply(r, 200, "data"), nil
		}))}, Options{Sources: f})
		var files []File
		for i := range 200 {
			files = append(files, fileAt(filepath.Join(dir, fmt.Sprint(i)), "data", fmt.Sprintf("https://mirror.test/%d", i), fmt.Sprintf("https://official.test/%d", i)))
		}
		start := time.Now()
		if _, err := e.Fetch(t.Context(), files, task.Nop(t.Context())); err != nil {
			t.Fatal(err)
		}
		if took := time.Since(start); took > 70*time.Second || hits.Load() > 8 {
			t.Errorf("took %v with %d requests to the silent node", took, hits.Load())
		}
	})
}

// A StallTimeout shorter than Failover's own patience counts as well.
func TestShortStallIsReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	synctest.Test(t, func(t *testing.T) {
		f := netx.NewFailover(nil)
		e := New(&http.Client{Transport: f.Transport(trip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "official.test" {
				return reply(r, 200, "data"), nil
			}
			<-r.Context().Done()
			return nil, context.Cause(r.Context())
		}))}, Options{Sources: f, StallTimeout: 5 * time.Second})
		if _, err := e.Fetch(t.Context(), []File{fileAt(path, "data", "https://mirror.test/f", "https://official.test/f")}, task.Nop(t.Context())); err != nil {
			t.Fatal(err)
		}
		if !f.Down("mirror.test") || f.Down("official.test") {
			t.Error("the stall was not counted against the mirror")
		}
	})
}
