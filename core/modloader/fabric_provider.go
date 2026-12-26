package modloader

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/SamuelChung2010/MineGo/core/netx"
)

// NewFabric returns a Fabric Meta v2 provider.
func NewFabric(client *http.Client, mirror netx.Mirror) Provider { return fabricMeta(client, mirror) }

// NewLegacyFabric uses Legacy Fabric Meta v2 for older Minecraft versions.
func NewLegacyFabric(client *http.Client, mirror netx.Mirror) Provider {
	return loaderMeta{client, mirror, "https://meta.legacyfabric.net/v2/versions/loader", LegacyFabric}
}

// NewQuilt returns a Quilt Meta v3 provider.
func NewQuilt(client *http.Client, mirror netx.Mirror) Provider { return quiltMeta(client, mirror) }

func (m loaderMeta) Kind() Kind { return m.kind }

func (m loaderMeta) Versions(ctx context.Context, game string) ([]Version, error) {
	rows, err := m.compatible(ctx, game)
	if errors.Is(err, loaderHTTPStatus(http.StatusNotFound)) {
		return []Version{}, nil
	}
	if err != nil {
		return nil, err
	}
	versions := make([]Version, len(rows))
	slices.SortStableFunc(rows, func(a, b metaRelease) int { return compareLoaderBuild(b.Version, a.Version) })
	for i, row := range rows {
		if m.kind == Quilt {
			number, _, _ := strings.Cut(row.Version, "+")
			row.Stable = !strings.Contains(number, "-")
		}
		versions[i] = Version{Loader: m.kind, GameVersion: game, Version: row.Version, Stable: row.Stable}
	}
	return versions, nil
}

func (m loaderMeta) Plan(ctx context.Context, req PlanRequest) (*Result, error) {
	if !validMetaSegment(req.VersionID) || req.VersionID == req.GameVersion {
		return nil, fmt.Errorf("modloader: invalid child version ID %q", req.VersionID)
	}
	data, err := m.profile(ctx, req.GameVersion, req.LoaderVersion)
	if err != nil {
		return nil, err
	}
	libs, err := m.profileLibraries(ctx, data)
	if err != nil {
		return nil, err
	}
	// Edit only id and downloads.artifact. Preserve other upstream fields,
	// including digests, unknown library extensions and launcher arguments.
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	var entries []map[string]json.RawMessage
	if err := json.Unmarshal(doc["libraries"], &entries); err != nil {
		return nil, err
	}
	for i, lib := range libs {
		var downloads map[string]json.RawMessage
		if raw := entries[i]["downloads"]; raw != nil {
			if err := json.Unmarshal(raw, &downloads); err != nil {
				return nil, err
			}
		}
		if downloads == nil {
			downloads = make(map[string]json.RawMessage)
		}
		artifact, err := json.Marshal(lib.Downloads.Artifact)
		if err != nil {
			return nil, err
		}
		downloads["artifact"] = artifact
		entries[i]["downloads"], err = json.Marshal(downloads)
		if err != nil {
			return nil, err
		}
	}
	doc["libraries"], err = json.Marshal(entries)
	if err != nil {
		return nil, err
	}
	doc["id"], _ = json.Marshal(req.VersionID)
	data, err = json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return &Result{VersionID: req.VersionID, VersionJSON: data}, nil
}

// Newest numeric version first at the call site, with a final release after
// its prereleases in ascending order. Digit runs need not fit an integer.
func compareLoaderBuild(a, b string) int {
	a, _, _ = strings.Cut(a, "+")
	b, _, _ = strings.Cut(b, "+")
	baseA, preA, hasA := strings.Cut(a, "-")
	baseB, preB, hasB := strings.Cut(b, "-")
	if order := compareBuildParts(baseA, baseB); order != 0 {
		return order
	}
	if hasA != hasB {
		if hasA {
			return -1
		}
		return 1
	}
	return compareBuildParts(preA, preB)
}
func compareBuildParts(a, b string) int {
	for len(a) > 0 && len(b) > 0 {
		if a[0] >= '0' && a[0] <= '9' && b[0] >= '0' && b[0] <= '9' {
			numbers := func(s string) (string, string) {
				i := 0
				for i < len(s) && s[i] >= '0' && s[i] <= '9' {
					i++
				}
				return strings.TrimLeft(s[:i], "0"), s[i:]
			}
			var x, y string
			x, a = numbers(a)
			y, b = numbers(b)
			if n := cmp.Compare(len(x), len(y)); n != 0 {
				return n
			}
			if n := strings.Compare(x, y); n != 0 {
				return n
			}
		} else {
			if n := cmp.Compare(a[0], b[0]); n != 0 {
				return n
			}
			a, b = a[1:], b[1:]
		}
	}
	return cmp.Compare(len(a), len(b))
}
