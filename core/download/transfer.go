package download

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/SamuelChung2010/MineGo/core/internal/fsutil"
)

// Preserve errors.Is/As without sending signed URLs or proxy credentials
// from the HTTP stack to a task's ErrorInfo.
type requestError struct{ err error }

func (e requestError) Unwrap() error { return e.err }
func (e requestError) Error() string {
	var dns *net.DNSError
	var ne net.Error
	switch {
	case errors.Is(e.err, context.Canceled):
		return "request cancelled"
	case errors.As(e.err, &dns):
		return "DNS lookup failed"
	case errors.As(e.err, &ne) && ne.Timeout():
		return "request timed out"
	case errors.Is(e.err, io.ErrUnexpectedEOF):
		return "unexpected EOF"
	default:
		return "HTTP transfer failed"
	}
}
func networkError(err error) error {
	var f failure
	if errors.As(err, &f) {
		return f
	}
	return failure{"download.network", true, requestError{err}}
}

func sourceName(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "(invalid URL)"
	}
	return u.Scheme + "://" + u.Host + u.EscapedPath()
}

func sourceHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}

func sourceHosts(urls []string) []string {
	hosts := make([]string, len(urls))
	for i, raw := range urls {
		hosts[i] = sourceHost(raw)
	}
	return hosts
}

func (e *engine) download(ctx context.Context, f File, m *meter) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(f.URLs) == 0 {
		return "", errors.New("no download sources")
	}
	if err := os.MkdirAll(filepath.Dir(f.Path), 0755); err != nil {
		return "", err
	}
	ctx = context.WithValue(ctx, largeFileKey{}, f.Size >= 1<<20)
	sources := f.URLs
	delay := min(e.opts.Backoff, 30*time.Second)
	var errs []error
	for round := 0; len(sources) > 0; round++ {
		var retry []string
		if e.opts.Sources != nil {
			sources = e.opts.Sources.Order(sources)
		}
		// A source that gives way is tried after the others, in this round.
		queue, first := slices.Clone(sources), len(sources)
		for i := 0; i < len(queue); i++ {
			raw := queue[i]
			if err := ctx.Err(); err != nil {
				return "", err
			}
			c := loadPartial(f, raw)
			ctx := ctx
			if i < first {
				ctx = context.WithValue(ctx, yieldKey{}, &yield{sourceHost(raw), sourceHosts(queue[i+1 : first])})
			}
			restart, err := e.attempt(ctx, f, raw, c, m)
			if restart && ctx.Err() == nil {
				// A rejected suffix must not strand an otherwise usable source.
				discard(f.Path)
				_, freshErr := e.attempt(ctx, f, raw, checkpoint{}, m)
				if freshErr == nil {
					err = nil
				} else {
					err = errors.Join(err, freshErr)
				}
			}
			if err == nil {
				discard(f.Path)
				return raw, nil
			}
			if errors.Is(err, errYield) && ctx.Err() == nil {
				queue = append(queue, raw)
				continue
			}
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			errs = append(errs, fmt.Errorf("source %s (round %d): %w", sourceName(raw), round+1, err))
			var transient interface{ Retryable() bool }
			if errors.As(err, &transient) && transient.Retryable() {
				retry = append(retry, raw)
			}
		}
		if round >= e.opts.Retries || len(retry) == 0 {
			break
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(delay):
		}
		delay = min(2*delay, 30*time.Second)
		sources = retry
	}
	return "", errors.Join(errs...)
}

func sizeError(want, got int64) error {
	return failure{"download.size", true, fmt.Errorf("size mismatch: expected %d bytes, got %d", want, got)}
}

// The boolean requests one clean GET when the server or prefix cannot
// satisfy a resume. A 200 after Range is already that clean response.
func (e *engine) attempt(ctx context.Context, f File, raw string, c checkpoint, m *meter) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil || req.URL.Host == "" || (req.URL.Scheme != "https" && req.URL.Scheme != "http") {
		return false, errors.New("invalid HTTP source")
	}
	req.Header.Set("Accept-Encoding", "identity")
	if c.Offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", c.Offset))
		req.Header.Set("If-Range", c.Validator)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return false, networkError(err)
	}
	defer resp.Body.Close()
	if enc := resp.Header.Get("Content-Encoding"); enc != "" && !strings.EqualFold(enc, "identity") {
		return false, errors.New("unexpected content encoding")
	}
	switch resp.StatusCode {
	case http.StatusOK:
		if resp.Header.Get("Content-Range") != "" {
			return false, errors.New("unexpected Content-Range on full response")
		}
		c = checkpoint{
			Source:    sha256.Sum256([]byte(raw)),
			Final:     sha256.Sum256([]byte(resp.Request.URL.String())),
			Validator: validator(resp.Header),
			Total:     max(0, resp.ContentLength),
		}
		if f.Size > 0 && resp.ContentLength >= 0 && resp.ContentLength != f.Size {
			return false, sizeError(f.Size, resp.ContentLength)
		}
	case http.StatusPartialContent:
		total, err := c.validate(resp, f.Size)
		if err != nil {
			return c.Offset > 0, failure{"download.range", true, err}
		}
		c.Total = total
	default:
		code := resp.StatusCode
		return code == http.StatusRequestedRangeNotSatisfiable && c.Offset > 0, failure{"download.http", code == 408 || code == 429 || code >= 500, fmt.Errorf("HTTP %d", code)}
	}
	if f.Size > 0 {
		c.Total = f.Size
	}
	if extra := c.Total - c.Offset - m.remaining; extra > 0 {
		m.p.AddTotal(0, extra)
		m.remaining += extra
	}
	return e.receive(ctx, f, resp.Body, c, m)
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func (e *engine) receive(ctx context.Context, f File, body io.Reader, c checkpoint, m *meter) (bool, error) {
	tmp, err := os.CreateTemp(filepath.Dir(f.Path), ".minego-download-*")
	if err != nil {
		return false, err
	}
	name := tmp.Name()
	defer os.Remove(name)
	defer tmp.Close()
	hashes := fsutil.NewHasher()
	dst := io.MultiWriter(tmp, hashes)
	resumed := c.Offset > 0
	if resumed {
		prefix, err := os.Open(partialPath(f.Path))
		if err != nil {
			return true, err
		}
		_, err = io.CopyN(dst, contextReader{ctx, prefix}, c.Offset)
		prefix.Close()
		if err != nil {
			return true, fmt.Errorf("restore partial file: %w", err)
		}
		if hashes.Sum().SHA256 != c.PrefixSHA256 {
			return true, errors.New("partial file checksum mismatch")
		}
	}
	buf := make([]byte, 32<<10)
	for {
		n, readErr := body.Read(buf)
		if n > 0 {
			m.add(int64(n))
			c.Offset += int64(n)
			if c.Total > 0 && c.Offset > c.Total {
				return resumed, sizeError(c.Total, c.Offset)
			}
			if _, err := dst.Write(buf[:n]); err != nil {
				return false, err
			}
		}
		if readErr != nil {
			if readErr == io.EOF && (c.Total == 0 || c.Offset == c.Total) {
				break
			}
			if tmp.Close() == nil {
				c.PrefixSHA256 = hashes.Sum().SHA256
				c.save(f.Path, name)
			}
			if readErr == io.EOF {
				return false, sizeError(c.Total, c.Offset)
			}
			return false, networkError(readErr)
		}
	}
	sum := Hash(hashes.Sum())
	if err := verify(f.Hash, sum); err != nil {
		return resumed, err
	}
	mode := os.FileMode(0644)
	if f.Executable {
		mode = 0755
	}
	if err := tmp.Sync(); err != nil {
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	if err := os.Chmod(name, mode); err != nil {
		return false, err
	}
	info, err := os.Stat(name)
	if err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := fsutil.ReplaceVerified(name, f.Path); err != nil {
		return false, err
	}
	// The temporary name is gone. Windows can resolve file identity lazily
	// by name, so pin identity on the first lookup at the published path.
	e.cache.remember(f.Path, cacheEntry{Size: info.Size(), Modified: info.ModTime().UnixNano(), Hash: sum})
	return false, nil
}
