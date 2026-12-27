package modloader

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/SamuelChung2010/MineGo/core/netx"
)

// The metadata services publish launcher profiles directly for compatible
// game/loader pairs. Keep the original bytes, including Maven integrity
// fields and extension keys that the vanilla ClientJSON type doesn't model.
type loaderMeta struct {
	client *http.Client
	mirror netx.Mirror
	base   string
	kind   Kind
}

func fabricMeta(client *http.Client, mirror netx.Mirror) loaderMeta {
	return loaderMeta{client, mirror, "https://meta.fabricmc.net/v2/versions/loader", Fabric}
}

type metaRelease struct {
	Version string
	Stable  bool
}

func validMetaSegment(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\:\x00")
}

func (m loaderMeta) compatible(ctx context.Context, game string) ([]metaRelease, error) {
	if !validMetaSegment(game) {
		return nil, fmt.Errorf("modloader: invalid game version %q", game)
	}
	// Vanilla 1.3 through 1.5.2 bundles asm-all 4.1. Legacy Fabric's
	// loader aborts on duplicate ASM classes even though Meta lists builds.
	if m.kind == LegacyFabric && compareBuildParts(game, "1.3") >= 0 && compareBuildParts(game, "1.5.2") <= 0 {
		return []metaRelease{}, nil
	}
	return fetchMeta(ctx, m, "/"+url.PathEscape(game), func(data []byte) ([]metaRelease, error) {
		var rows []struct{ Loader metaRelease }
		if err := json.Unmarshal(data, &rows); err != nil {
			return nil, err
		}
		if rows == nil {
			return nil, errors.New("expected a loader list")
		}
		versions := make([]metaRelease, 0, len(rows))
		for _, row := range rows {
			if !validMetaSegment(row.Loader.Version) {
				return nil, fmt.Errorf("invalid loader version %q", row.Loader.Version)
			}
			versions = append(versions, row.Loader)
		}
		return versions, nil
	})
}

func (m loaderMeta) profile(ctx context.Context, game, loader string) ([]byte, error) {
	if !validMetaSegment(game) || !validMetaSegment(loader) {
		return nil, fmt.Errorf("modloader: invalid game/loader pair %q/%q", game, loader)
	}
	path := "/" + url.PathEscape(game) + "/" + url.PathEscape(loader) + "/profile/json"
	return fetchMeta(ctx, m, path, func(data []byte) ([]byte, error) {
		var header struct {
			ID, InheritsFrom, MainClass string
			Libraries                   []struct{ Name string }
		}
		if err := json.Unmarshal(data, &header); err != nil {
			return nil, err
		}
		prefix := m.kind
		if m.kind == LegacyFabric {
			// Legacy Fabric publishes Fabric loader IDs with its own intermediary.
			prefix = Fabric
			found := false
			for _, lib := range header.Libraries {
				if lib.Name == "net.legacyfabric:intermediary:"+game {
					found = true
					break
				}
			}
			if !found {
				return nil, fmt.Errorf("modloader: missing Legacy Fabric intermediary for %s", game)
			}
		}
		if header.ID != string(prefix)+"-loader-"+loader+"-"+game || header.InheritsFrom != game || header.MainClass == "" || len(header.Libraries) == 0 {
			return nil, fmt.Errorf("unexpected launcher profile %q (parent %q)", header.ID, header.InheritsFrom)
		}
		return data, nil
	})
}

func fetchMeta[T any](ctx context.Context, m loaderMeta, path string, decode func([]byte) (T, error)) (T, error) {
	return loaderRequest(ctx, m, http.MethodGet, m.base+path, func(resp *http.Response) (T, error) {
		var zero T
		// Compatibility lists include the launch metadata of every release.
		data, err := loaderResponseBody(resp, 16<<20)
		if err != nil {
			return zero, err
		}
		return decode(data)
	})
}

func loaderRequest[T any](ctx context.Context, m loaderMeta, method, official string, read func(*http.Response) (T, error)) (T, error) {
	var zero T
	if m.client == nil {
		return zero, errors.New("modloader: missing metadata HTTP client")
	}
	urls := []string{official}
	if m.mirror != nil {
		if candidates := m.mirror.Candidates(official); len(candidates) > 0 {
			urls = candidates
		}
	}
	var last error
	for _, candidate := range urls {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		value, err := readLoaderResponse(ctx, m.client, method, candidate, read)
		if err == nil {
			return value, nil
		}
		last = fmt.Errorf("modloader: read %s: %w", candidate, err)
	}
	return zero, last
}

func readLoaderResponse[T any](ctx context.Context, client *http.Client, method, endpoint string, read func(*http.Response) (T, error)) (T, error) {
	var zero T
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, endpoint, nil)
	if err != nil {
		return zero, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return zero, err
	}
	defer resp.Body.Close()
	// Fabric Meta reports an unknown game as HTTP 400 with an empty JSON
	// array. Other 400 responses remain errors.
	if resp.StatusCode == http.StatusBadRequest && method == http.MethodGet {
		data, err := loaderResponseBody(resp, 1024)
		if err == nil && bytes.Equal(bytes.TrimSpace(data), []byte("[]")) {
			return zero, loaderHTTPStatus(http.StatusNotFound)
		}
	}
	if resp.StatusCode != http.StatusOK {
		return zero, loaderHTTPStatus(resp.StatusCode)
	}
	return read(resp)
}

type loaderHTTPStatus int

func (s loaderHTTPStatus) Error() string { return fmt.Sprintf("HTTP %d", int(s)) }

func loaderResponseBody(resp *http.Response, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("loader metadata exceeds %d bytes", limit)
	}
	return data, err
}
