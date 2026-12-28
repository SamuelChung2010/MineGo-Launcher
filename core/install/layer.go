package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/SamuelChung2010/MineGo/core/download"
	"github.com/SamuelChung2010/MineGo/core/internal/fsutil"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/task"
)

func linkLayerClient(ctx context.Context, root, dir, base string, child *meta.ClientJSON) error {
	if child.Jar == base {
		return nil
	}
	if child.Jar != "" && child.Jar != child.ID {
		return fmt.Errorf("install: unexpected client jar %q", child.Jar)
	}
	src := filepath.Join(root, "versions", base, base+".jar")
	dst := filepath.Join(dir, child.ID+".jar")
	if _, err := gamePath(dir, child.ID+".jar"); err != nil {
		return err
	}
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	old, err := os.Stat(dst)
	if err == nil && os.SameFile(info, old) {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	stage, err := os.MkdirTemp(dir, ".client-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	tmp := filepath.Join(stage, "client.jar")
	if err := os.Link(src, tmp); err != nil {
		// Volumes such as exFAT do not support hard links. Copy the already
		// verified parent without another transfer or hash of the vanilla jar.
		return copyObject(ctx, src, dst)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fsutil.Rename(tmp, dst)
}

const pendingLayer = "loader\n"

// installLayer runs under the same root lock as the completed vanilla plan.
func (v *vanilla) installLayer(ctx context.Context, req Request, parent *installPlan, h task.Handle) error {
	layer := req.Layer
	childReq := Request{Root: req.Root, Platform: req.Platform, VersionID: layer.VersionID}
	dir, err := versionDir(childReq)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	marker, err := gamePath(dir, ".incomplete")
	if err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(marker, []byte(pendingLayer), 0644); err != nil {
		return err
	}
	plan, err := layer.Prepare(ctx, parent.Version)
	if err != nil {
		return err
	}
	if plan == nil {
		return errors.New("install: empty layer plan")
	}
	if plan.Platform != nil {
		childReq.Platform = *plan.Platform
	}
	var child meta.ClientJSON
	if err := json.Unmarshal(plan.VersionJSON, &child); err != nil {
		return fmt.Errorf("install: parse layer profile: %w", err)
	}
	if child.ID != layer.VersionID || child.InheritsFrom != parent.Version.ID {
		return fmt.Errorf("install: invalid inheritance for %q", layer.VersionID)
	}
	path, err := gamePath(dir, child.ID+".json")
	if err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(path, plan.VersionJSON, 0644); err != nil {
		return err
	}
	merged, err := v.repo.Resolve(ctx, child.ID)
	if err != nil {
		return err
	}
	if merged == nil || merged.ID != child.ID {
		return fmt.Errorf("install: failed to resolve layer %q", child.ID)
	}
	p := &installPlan{Plan: Plan{Version: merged}, paths: make(map[string]int)}
	if err := v.planLibraries(ctx, childReq, p); err != nil {
		return err
	}
	for _, art := range p.generated {
		path, err := gamePath(req.Root, "libraries/"+art.Path)
		if err != nil {
			return err
		}
		if plan.Process == nil || !strings.EqualFold(plan.Generated[path], art.SHA1) {
			return fmt.Errorf("install: undeclared processor output %q", art.Path)
		}
	}
	files := make([]download.File, 0, len(p.Files)+len(plan.Files))
	for _, f := range plan.Files {
		// Providers may only add inputs under libraries/ or their private temp.
		if !isLayerInput(req.Root, layer.TempDir, f.Path) {
			return fmt.Errorf("install: invalid layer input %q", f.Path)
		}
		f.Required = true
		files = append(files, f)
	}
	files = append(files, p.Files...)
	pending := files[:0]
	for _, f := range files {
		if i, ok := parent.paths[f.Path]; ok {
			verified := parent.Files[i]
			covered, err := verifiedByParent(verified, f)
			if err != nil {
				return err
			}
			if covered {
				continue
			}
		}
		if hash, ok := plan.Generated[f.Path]; ok {
			if plan.Process == nil || !validSHA1(hash) || f.Hash.SHA1 != "" && !strings.EqualFold(hash, f.Hash.SHA1) {
				return fmt.Errorf("install: conflicting processor output for %q", f.Path)
			}
			continue
		}
		pending = append(pending, f)
	}
	h.SetStage("loader-libraries")
	if _, err := v.engine.Fetch(ctx, pending, layerProgress{h}); err != nil {
		return fmt.Errorf("install: fetch layer %q: %w", child.ID, err)
	}
	if plan.Process != nil {
		if err := plan.Process(ctx); err != nil {
			return err
		}
	}
	if err := p.verifyGenerated(ctx, req.Root); err != nil {
		return err
	}
	if err := linkLayerClient(ctx, req.Root, dir, parent.Version.ID, &child); err != nil {
		return err
	}
	if err := p.finish(ctx, req.Root, dir); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Remove(marker)
}

func verifiedByParent(parent, child download.File) (bool, error) {
	covered := true
	if child.Size > 0 && child.Size != parent.Size {
		if parent.Size > 0 {
			return false, fmt.Errorf("install: conflicting sizes for %q", child.Path)
		}
		covered = false
	}
	for _, pair := range [][2]string{{parent.Hash.SHA1, child.Hash.SHA1}, {parent.Hash.SHA256, child.Hash.SHA256}, {parent.Hash.SHA512, child.Hash.SHA512}} {
		if pair[1] == "" || strings.EqualFold(pair[0], pair[1]) {
			continue
		}
		if pair[0] != "" {
			return false, fmt.Errorf("install: conflicting digests for %q", child.Path)
		}
		covered = false
	}
	return covered, nil
}

type layerProgress struct{ task.Handle }

func (h layerProgress) SetTotal(items, bytes int64) { h.AddTotal(items, bytes) }

func isLayerInput(root, temp, path string) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return false
	}
	rel, err := filepath.Rel(root, path)
	if err == nil && strings.HasPrefix(filepath.ToSlash(rel), "libraries/") {
		_, err = gamePath(root, filepath.ToSlash(rel))
		return err == nil
	}
	if temp == "" {
		return false
	}
	rel, err = filepath.Rel(temp, path)
	if err != nil {
		return false
	}
	_, err = gamePath(temp, filepath.ToSlash(rel))
	return err == nil
}
