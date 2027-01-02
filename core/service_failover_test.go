package core

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/SamuelChung2010/MineGo/core/download"
	"github.com/SamuelChung2010/MineGo/core/netx"
	"github.com/SamuelChung2010/MineGo/core/task"
)

// hungMirror answers official hosts at once. The mirror never answers, or
// with body set sends headers and then nothing.
type hungMirror struct {
	body bool
	hits atomic.Int64
}

type hungBody struct{ ctx context.Context }

func (b hungBody) Read([]byte) (int, error) { <-b.ctx.Done(); return 0, context.Cause(b.ctx) }
func (hungBody) Close() error               { return nil }

func (m *hungMirror) RoundTrip(r *http.Request) (*http.Response, error) {
	resp := &http.Response{StatusCode: 200, Header: http.Header{}, ContentLength: -1, Request: r}
	if strings.HasPrefix(netx.DefaultBMCLAPIBase, "https://"+r.URL.Host) {
		m.hits.Add(1)
		if !m.body {
			<-r.Context().Done()
			return nil, context.Cause(r.Context())
		}
		resp.Body = hungBody{r.Context()}
		return resp, nil
	}
	data := []byte("data")
	if strings.HasSuffix(r.URL.Path, "manifest_v2.json") {
		data = []byte(`{"versions":[{"id":"1.20.1"}]}`)
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	return resp, nil
}

// A hung mirror costs a few timeouts, not one for each file of the game.
func TestHungMirrorFallsBack(t *testing.T) {
	for _, body := range []bool{false, true} {
		t.Run(fmt.Sprintf("body=%t", body), func(t *testing.T) {
			dir := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				hung := &hungMirror{body: body}
				deps := testDeps(t)
				deps.HTTP = &http.Client{Transport: hung}
				s, err := newService(deps)
				if err != nil {
					t.Fatal(err)
				}
				var files []download.File
				for i := range 400 {
					official := fmt.Sprintf("https://resources.download.minecraft.net/%d", i)
					files = append(files, download.File{Path: filepath.Join(dir, fmt.Sprint(i)), URLs: s.mirror.Candidates(official), Size: 4, Required: true})
				}
				start := time.Now()
				if _, err := s.downloads.Fetch(t.Context(), files, task.Nop(t.Context())); err != nil {
					t.Fatal(err)
				}
				if took := time.Since(start); took > 2*time.Minute {
					t.Errorf("400 files took %v", took)
				}
				if n := hung.hits.Load(); n > 8 {
					t.Errorf("%d requests to the hung mirror", n)
				}
				// The version list profits from what the downloads learned.
				start, before := time.Now(), hung.hits.Load()
				list, err := s.Versions(t.Context())
				if err != nil || len(list.Available) != 1 {
					t.Fatalf("versions: %+v, %v", list, err)
				}
				if took := time.Since(start); took > time.Second || hung.hits.Load() != before {
					t.Errorf("versions took %v and asked the hung mirror", took)
				}
			})
		})
	}
}

// Without any download first, a mirror that stalls inside the manifest used
// to block the version list for good.
func TestHungMirrorManifest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		deps := testDeps(t)
		deps.HTTP = &http.Client{Transport: &hungMirror{body: true}}
		s, err := newService(deps)
		if err != nil {
			t.Fatal(err)
		}
		if list, err := s.Versions(t.Context()); err != nil || len(list.Available) != 1 {
			t.Fatalf("versions: %+v, %v", list, err)
		}
	})
}
