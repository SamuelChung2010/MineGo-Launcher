package netx

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type tripFunc func(*http.Request) (*http.Response, error)

func (f tripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// silentBody sends its text and then nothing until the request ends.
type silentBody struct {
	ctx  context.Context
	text string
}

func (b *silentBody) Read(p []byte) (int, error) {
	if b.text != "" {
		n := copy(p, b.text)
		b.text = b.text[n:]
		return n, nil
	}
	<-b.ctx.Done()
	return 0, context.Cause(b.ctx)
}
func (b *silentBody) Close() error { return nil }

func respond(r *http.Request, status int, body io.ReadCloser) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: body, Request: r}
}

func fetch(ctx context.Context, c *http.Client, u string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, err = io.ReadAll(resp.Body)
	return err
}

func TestFailover(t *testing.T) {
	const mirror, official = "https://mirror.test/a", "https://official.test/a"
	candidates := []string{mirror, official}
	demoted := []string{official, mirror}
	headers := func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, context.Cause(r.Context())
	}
	body := func(r *http.Request) (*http.Response, error) {
		return respond(r, 200, &silentBody{ctx: r.Context(), text: "{"}), nil
	}
	ok := func(r *http.Request) (*http.Response, error) {
		return respond(r, 200, io.NopCloser(strings.NewReader("{}"))), nil
	}
	status := func(r *http.Request) (*http.Response, error) {
		return respond(r, 502, io.NopCloser(strings.NewReader("bad"))), nil
	}
	node := func(next tripFunc) tripFunc {
		return func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "mirror.test" {
				return next(r)
			}
			resp := respond(r, 302, http.NoBody)
			resp.Header.Set("Location", "https://node.test/a")
			return resp, nil
		}
	}
	for _, tc := range []struct {
		name  string
		steps []tripFunc
		down  bool
	}{
		{"no answer", []tripFunc{headers}, true},
		{"one stalled body", []tripFunc{body}, false},
		{"two stalled bodies", []tripFunc{body, body}, true},
		{"success in between", []tripFunc{body, ok, body}, false},
		{"error in between", []tripFunc{body, status, body}, false},
		{"long ago", []tripFunc{body, nil, body}, false},
		{"bad node, error, bad node", []tripFunc{node(headers), status, node(headers)}, false},
		{"error status", []tripFunc{status, status, status}, false},
		{"one bad node", []tripFunc{node(headers)}, false},
		{"two bad nodes", []tripFunc{node(headers), node(body)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := NewFailover(nil)
				for _, step := range tc.steps {
					if step == nil { // Nothing happens for a long time.
						time.Sleep(failoverPause)
						continue
					}
					ctx, cancel := context.WithTimeout(t.Context(), 31*time.Second)
					_ = fetch(ctx, &http.Client{Transport: f.Transport(step)}, mirror)
					cancel()
				}
				want := candidates
				if tc.down {
					want = demoted
				}
				if got := f.Order(candidates); !slices.Equal(got, want) {
					t.Fatalf("order %v, want %v", got, want)
				}
				if f.Down("node.test") || f.Down("official.test") {
					t.Error("blamed another host")
				}
				time.Sleep(failoverPause)
				if got := f.Order(candidates); !slices.Equal(got, candidates) {
					t.Errorf("order after the pause: %v", got)
				}
			})
		})
	}
}

func TestFailoverStalledBodyEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := NewFailover(nil)
		c := &http.Client{Transport: f.Transport(tripFunc(func(r *http.Request) (*http.Response, error) {
			return respond(r, 200, &silentBody{ctx: r.Context(), text: "{"}), nil
		}))}
		start := time.Now()
		err := fetch(t.Context(), c, "https://mirror.test/a")
		var timeout interface{ Timeout() bool }
		if !errors.As(err, &timeout) || !timeout.Timeout() || time.Since(start) != failoverSilence {
			t.Fatalf("stalled body: %v after %v", err, time.Since(start))
		}
	})
}

// A cancelled task says nothing about the host it was talking to.
func TestFailoverIgnoresCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := NewFailover(nil)
		c := &http.Client{Transport: f.Transport(tripFunc(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, context.Cause(r.Context())
		}))}
		for range 3 {
			ctx, cancel := context.WithCancel(t.Context())
			time.AfterFunc(time.Second, cancel)
			if err := fetch(ctx, c, "https://mirror.test/a"); err == nil {
				t.Fatal("no error")
			}
		}
		if f.Down("mirror.test") {
			t.Fatal("cancellation counted as silence")
		}
	})
}

func TestFailoverMirror(t *testing.T) {
	f := NewFailover(nil)
	m := f.Mirror(NewBMCLAPI("https://mirror.test"))
	const official = "https://libraries.minecraft.net/a.jar"
	const mirrored = "https://mirror.test/maven/a.jar"
	if got := m.Candidates(official); !slices.Equal(got, []string{mirrored, official}) {
		t.Fatalf("healthy: %v", got)
	}
	f.timedOut("mirror.test", failoverStrikes)
	if got := m.Candidates(official); !slices.Equal(got, []string{official, mirrored}) {
		t.Fatalf("down: %v", got)
	}
}

// tricklingBody sends a byte every second for ever.
type tricklingBody struct{ ctx context.Context }

func (b tricklingBody) Read(p []byte) (int, error) {
	select {
	case <-time.After(time.Second):
		p[0] = '.'
		return 1, nil
	case <-b.ctx.Done():
		return 0, context.Cause(b.ctx)
	}
}
func (tricklingBody) Close() error { return nil }

// A caller's deadline counts against a silent host only, not a slow one.
func TestFailoverCallerDeadline(t *testing.T) {
	silent := func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, context.Cause(r.Context())
	}
	moving := func(r *http.Request) (*http.Response, error) {
		return respond(r, 200, tricklingBody{r.Context()}), nil
	}
	paused := func(r *http.Request) (*http.Response, error) {
		time.Sleep(time.Second / 2)
		return respond(r, 200, &silentBody{ctx: r.Context(), text: "{"}), nil
	}
	for _, tc := range []struct {
		name     string
		trip     tripFunc
		deadline time.Duration
		down     bool
	}{
		{"moving data", moving, 29 * time.Second, false},
		{"impatient caller", silent, 28 * time.Second, false},
		{"body paused for less than 30 s", paused, 30 * time.Second, false},
		{"silent host", silent, 30 * time.Second, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var f Failover // The zero value works.
				for range 3 {
					ctx, cancel := context.WithTimeout(t.Context(), tc.deadline)
					if err := fetch(ctx, &http.Client{Transport: f.Transport(tc.trip)}, "https://mirror.test/a"); err == nil {
						t.Fatal("no error")
					}
					cancel()
				}
				if got := f.Down("mirror.test"); got != tc.down {
					t.Errorf("down = %t, want %t", got, tc.down)
				}
			})
		})
	}
}

// A HEAD request is complete with its headers, however late they are.
func TestFailoverHead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := NewFailover(nil)
		stall := f.Transport(tripFunc(func(r *http.Request) (*http.Response, error) {
			return respond(r, 200, &silentBody{ctx: r.Context()}), nil
		}))
		late := f.Transport(tripFunc(func(r *http.Request) (*http.Response, error) {
			time.Sleep(failoverSilence - time.Second/2)
			return respond(r, 200, http.NoBody), nil
		}))
		_ = fetch(t.Context(), &http.Client{Transport: stall}, "https://mirror.test/a")
		resp, err := (&http.Client{Transport: late}).Head("https://mirror.test/a")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if f.Down("mirror.test") {
			t.Error("a late HEAD response left the host down")
		}
		_ = fetch(t.Context(), &http.Client{Transport: stall}, "https://mirror.test/a")
		if f.Down("mirror.test") {
			t.Error("the HEAD response did not end the run of timeouts")
		}
	})
}

// http.Transport's own timeout matches context.DeadlineExceeded although the
// caller set no deadline. It counts, however short it is.
func TestFailoverHeaderTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := NewFailover(nil)
		client, server := net.Pipe()
		defer server.Close()
		go io.Copy(io.Discard, server)
		next := &http.Transport{
			ResponseHeaderTimeout: 10 * time.Second,
			DialContext:           func(context.Context, string, string) (net.Conn, error) { return client, nil },
		}
		start := time.Now()
		err := fetch(t.Context(), &http.Client{Transport: f.Transport(next)}, "http://mirror.test/a")
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 10*time.Second {
			t.Fatalf("%v after %v", err, time.Since(start))
		}
		if !f.Down("mirror.test") {
			t.Error("the header timeout was not counted")
		}
	})
}

// A request that is merely late must not divert others while it runs.
func TestFailoverLateAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := NewFailover(nil)
		c := &http.Client{Transport: f.Transport(tripFunc(func(r *http.Request) (*http.Response, error) {
			time.Sleep(failoverSilence - time.Second/2)
			return respond(r, 200, io.NopCloser(strings.NewReader("{}"))), nil
		}))}
		done := make(chan error, 1)
		go func() { done <- fetch(t.Context(), c, "https://mirror.test/a") }()
		time.Sleep(failoverSilence - time.Second/4*3)
		if f.Down("mirror.test") {
			t.Error("counted before the request ended")
		}
		if err := <-done; err != nil || f.Down("mirror.test") {
			t.Errorf("late answer: %v, down %t", err, f.Down("mirror.test"))
		}
	})
}
