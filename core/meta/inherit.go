// Portions of this file are derived from syaniclauncher/minecraft-lib-golang,
// mcl/clientjson.go lines 52-156 at commit
// bcfeaa3584e414a915d9d3fc7f6a8641aa6fc04e (reuse checklist items A2, B2),
// Copyright (c) 2026, Syanic Launcher, under the BSD 2-Clause License.
// See THIRD_PARTY_NOTICES.md. Changes: non-mutating merge, multi-level
// recursive resolution, cycle detection and depth limit.

package meta

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

// MaxInheritanceDepth bounds the length of an inheritsFrom chain.
const MaxInheritanceDepth = 16

// RawLoader loads the raw JSON document for a single version ID without
// resolving its inheritsFrom chain.
type RawLoader func(ctx context.Context, id string) (map[string]any, error)

// MergeRaw merges a child version JSON document into its parent document
// without mutating either input.
//
// Merge rules match the reference implementation (reuse checklist A2):
//   - "libraries": child libraries come first, followed by parent libraries
//     whose LibraryKey is not already present in the child.
//   - Other top-level lists: child elements followed by parent elements.
//   - Top-level maps (such as "arguments" and "downloads"): only list
//     sub-values are merged, with parent elements first and child elements
//     second (matching Fabric, Quilt, Forge and NeoForge argument ordering);
//     non-list sub-values keep the parent's value.
//   - All other keys: child replaces parent.
func MergeRaw(parent, child map[string]any) map[string]any {
	result := cloneMap(parent)
	if result == nil {
		result = map[string]any{}
	}

	if childLibraries, ok := child["libraries"].([]any); ok {
		owned := make(map[string]bool, len(childLibraries))
		for _, lib := range childLibraries {
			if libMap, ok := lib.(map[string]any); ok {
				if name, ok := libMap["name"].(string); ok {
					owned[LibraryKey(name)] = true
				}
			}
		}
		merged := cloneSlice(childLibraries)
		if parentLibraries, ok := parent["libraries"].([]any); ok {
			for _, lib := range parentLibraries {
				if libMap, ok := lib.(map[string]any); ok {
					name, _ := libMap["name"].(string)
					if owned[LibraryKey(name)] {
						continue
					}
				}
				merged = append(merged, cloneValue(lib))
			}
		}
		result["libraries"] = merged
	}

	for key, value := range child {
		if key == "libraries" {
			continue
		}
		if childList, ok := value.([]any); ok {
			if parentList, ok := result[key].([]any); ok {
				combined := make([]any, 0, len(childList)+len(parentList))
				combined = append(combined, cloneSlice(childList)...)
				combined = append(combined, parentList...)
				result[key] = combined
				continue
			}
		}
		if childMap, ok := value.(map[string]any); ok {
			if parentMap, ok := result[key].(map[string]any); ok {
				for subKey, subValue := range childMap {
					childSubList, ok := subValue.([]any)
					if !ok {
						// Only lists are merged; non-list sub-values keep the
						// parent's value.
						continue
					}
					if parentSubList, ok := parentMap[subKey].([]any); ok {
						combined := make([]any, 0, len(parentSubList)+len(childSubList))
						combined = append(combined, parentSubList...)
						combined = append(combined, cloneSlice(childSubList)...)
						parentMap[subKey] = combined
					} else if _, exists := parentMap[subKey]; !exists {
						parentMap[subKey] = cloneSlice(childSubList)
					}
				}
				continue
			}
		}
		result[key] = cloneValue(value)
	}

	return result
}

// ResolveInheritance loads version id via load and recursively merges every
// inheritsFrom ancestor into it. Cycles return a *CircularInheritanceError
// wrapping ErrCircularInheritance; chains deeper than MaxInheritanceDepth also
// wrap ErrCircularInheritance.
func ResolveInheritance(ctx context.Context, id string, load RawLoader) (*ClientJSON, error) {
	merged, err := resolveRaw(ctx, id, nil, load)
	if err != nil {
		return nil, err
	}
	return decodeClientJSON(merged)
}

func resolveRaw(ctx context.Context, id string, chain []string, load RawLoader) (map[string]any, error) {
	if slices.Contains(chain, id) {
		cycle := make([]string, 0, len(chain)+1)
		cycle = append(cycle, chain...)
		cycle = append(cycle, id)
		return nil, &CircularInheritanceError{Chain: cycle}
	}
	if len(chain) >= MaxInheritanceDepth {
		return nil, fmt.Errorf("meta: inheritance depth limit (%d) exceeded for %q: %w",
			MaxInheritanceDepth, id, ErrCircularInheritance)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	raw, err := load(ctx, id)
	if err != nil {
		return nil, err
	}

	parentID, _ := raw["inheritsFrom"].(string)
	standalone, marked := raw["minegoStandalone"]
	if marked {
		if _, ok := standalone.(bool); !ok || standalone == true && parentID == "" {
			return nil, fmt.Errorf("meta: invalid standalone profile for %q", id)
		}
	}
	if parentID == "" {
		return raw, nil
	}

	nextChain := make([]string, 0, len(chain)+1)
	nextChain = append(nextChain, chain...)
	nextChain = append(nextChain, id)

	parentRaw, err := resolveRaw(ctx, parentID, nextChain, load)
	if err != nil {
		return nil, err
	}
	if standalone == true {
		return standaloneProfile(parentRaw, raw)
	}
	return MergeRaw(parentRaw, raw), nil
}

// A standalone runtime shares the verified client and assets, but owns its
// entire classpath, arguments, Java requirement and optional logging config.
func standaloneProfile(parent, child map[string]any) (map[string]any, error) {
	out := cloneMap(child)
	downloads, _ := out["downloads"].(map[string]any)
	if downloads == nil {
		downloads = make(map[string]any)
		out["downloads"] = downloads
	}
	base, _ := parent["downloads"].(map[string]any)
	downloads["client"] = cloneValue(base["client"])
	out["assetIndex"] = cloneValue(parent["assetIndex"])
	out["assets"] = parent["assets"]

	v, err := decodeClientJSON(out)
	if err != nil {
		return nil, err
	}
	client := v.Downloads["client"]
	if v.Jar != v.InheritsFrom || client.URL == "" || client.SHA1 == "" || client.Size <= 0 ||
		v.Assets == "" || v.AssetIndex == nil || v.AssetIndex.ID == "" || v.AssetIndex.URL == "" ||
		v.AssetIndex.SHA1 == "" || v.AssetIndex.Size <= 0 {
		return nil, fmt.Errorf("meta: missing shared client or assets for %q", v.ID)
	}
	if v.ID == "" || v.MainClass == "" || len(v.Libraries) == 0 || v.JavaVersion == nil ||
		v.JavaVersion.MajorVersion <= 0 || v.MinecraftArguments == "" && v.Arguments == nil {
		return nil, fmt.Errorf("meta: incomplete standalone runtime for %q", v.ID)
	}
	return out, nil
}

func decodeClientJSON(raw map[string]any) (*ClientJSON, error) {
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("meta: encode merged version metadata: %w", err)
	}
	var c ClientJSON
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("meta: parse version metadata: %w", err)
	}
	return &c, nil
}

func cloneMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneValue(v)
	}
	return out
}

func cloneSlice(s []any) []any {
	if s == nil {
		return nil
	}
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = cloneValue(v)
	}
	return out
}

func cloneValue(v any) any {
	switch tv := v.(type) {
	case map[string]any:
		return cloneMap(tv)
	case []any:
		return cloneSlice(tv)
	default:
		return v
	}
}
