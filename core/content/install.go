package content

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/SamuelChung2010/MineGo/core/download"
	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/internal/fsutil"
	"github.com/SamuelChung2010/MineGo/core/modloader"
	"github.com/SamuelChung2010/MineGo/core/task"
)

// maxDependencies bounds the dependencies one install resolves, against
// dependency loops and runaway trees.
const maxDependencies = 64

// InstallRequest is one file to install into an instance. Core fills it
// from the API's ContentRequest and the instance.
type InstallRequest struct {
	// GameDir is the instance's game directory (absolute).
	GameDir string
	// GameVersion and Loader choose dependency files.
	GameVersion string
	Loader      modloader.Kind
	// Type is the project type of File; it decides the target folder.
	Type ProjectType
	File File
	// World is the save folder a data pack goes into.
	World string
	// WithDependencies also installs required dependencies: for each, the
	// newest compatible release file for GameVersion and Loader.
	WithDependencies bool
}

// planned is one file and the folder it goes into, plus the verified
// link-resolved path relative to the instance root.
type planned struct {
	file   File
	dir    string
	relDir string
}

// Install downloads req.File (and its required dependencies) into the
// instance: mods into mods/, resource packs into resourcepacks/, shaders into
// shaderpacks/, data packs into saves/<World>/datapacks/ (a data pack
// project's .jar build is a mod and goes into mods/). Every file is verified
// against its size and SHA-1/SHA-512 before it appears under its name, and a
// file whose name is already there is not downloaded again. Dependencies are
// resolved before anything is downloaded: one that cannot be fails the
// install. Maps instead become new saves without dependency resolution.
// Modpacks are not installed here.
func (s *Service) Install(h task.Handle, req InstallRequest) error {
	if s.downloads == nil {
		return errors.New("content: Service has no download engine")
	}
	if !filepath.IsAbs(req.GameDir) {
		return fmt.Errorf("content: game directory must be absolute, got %q", req.GameDir)
	}
	ctx := h.Context()
	h.SetStage("prepare")
	realBase, err := resolveRealPath(req.GameDir)
	if err != nil {
		return fmt.Errorf("content: resolve instance directory %q: %w", req.GameDir, err)
	}
	if req.Type == Map {
		return s.installMap(h, realBase, req.File)
	}
	dir, relDir, err := targetDir(req.GameDir, realBase, req.Type, req.File, req.World)
	if err != nil {
		return err
	}
	plan := []planned{{req.File, dir, relDir}}
	if req.WithDependencies {
		h.SetStage("dependencies")
		deps, err := s.dependencies(h, req, realBase)
		if err != nil {
			return err
		}
		plan = append(plan, deps...)
	}
	var items []stagedItem
	for _, p := range plan {
		df, rel, exists, err := s.prepareDownload(realBase, p)
		if err != nil {
			return err
		}
		if exists {
			h.Log(event.Info, "content", "已存在，跳过："+p.file.FileName)
			continue
		}
		p.relDir = rel
		items = append(items, stagedItem{plan: p, df: df})
	}
	if len(items) == 0 {
		return nil
	}
	if err := os.MkdirAll(realBase, 0o755); err != nil {
		return fmt.Errorf("content: create instance directory %q: %w", req.GameDir, err)
	}
	baseRoot, err := os.OpenRoot(realBase)
	if err != nil {
		return fmt.Errorf("content: open instance directory %q: %w", req.GameDir, err)
	}
	defer baseRoot.Close()

	stageDir, err := os.MkdirTemp("", "minego-content-*")
	if err != nil {
		return fmt.Errorf("content: create staging directory: %w", err)
	}
	defer os.RemoveAll(stageDir)

	items, err = mergeSameTarget(items)
	if err != nil {
		return err
	}
	files := make([]download.File, len(items))
	for i := range items {
		items[i].df.Path = filepath.Join(stageDir, strconv.Itoa(i))
		files[i] = items[i].df
	}
	h.SetStage("download")
	if _, err := s.downloads.Fetch(ctx, files, h); err != nil {
		return err
	}
	h.SetStage("install")
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.publishMu.Lock()
		skipped, err := commitStagedFile(ctx, baseRoot, item.df.Path, item.plan.dir, item.plan.relDir, item.plan.file.FileName)
		s.publishMu.Unlock()
		if err != nil {
			return err
		}
		if skipped {
			h.Log(event.Info, "content", "已存在，跳过："+item.plan.file.FileName)
		}
	}
	return nil
}

// stagedItem is one file to download into staging and then publish.
type stagedItem struct {
	plan planned
	df   download.File
}

// mergeSameTarget keeps one item per final destination (directory and file
// name). Names are compared without case, as on Windows and macOS volumes;
// on a case-sensitive volume two names differing only in case are treated
// the same way, which no real mod relies on. Two items for one destination
// must be the same file: their known sizes and same-algorithm hashes agree
// and at least one hash matches. The kept item carries every expectation of
// both, so the download verifies all of them. Otherwise the install fails
// rather than silently keeping whichever is published first.
func mergeSameTarget(items []stagedItem) ([]stagedItem, error) {
	out := items[:0:0]
	byTarget := map[string]int{}
	for _, it := range items {
		key := strings.ToLower(filepath.Join(it.plan.relDir, it.plan.file.FileName))
		i, ok := byTarget[key]
		if !ok {
			byTarget[key] = len(out)
			out = append(out, it)
			continue
		}
		merged, ok := mergeExpectations(out[i].df, it.df)
		if !ok {
			return nil, fmt.Errorf("content: %s and %s both install %s with different contents",
				cmp.Or(out[i].plan.file.DisplayName, out[i].plan.file.FileName),
				cmp.Or(it.plan.file.DisplayName, it.plan.file.FileName),
				filepath.Join(it.plan.dir, it.plan.file.FileName))
		}
		out[i].df = merged
	}
	return out, nil
}

// mergeExpectations combines what two download descriptions expect of the
// same file. ok is false when they contradict each other or share no hash.
func mergeExpectations(a, b download.File) (download.File, bool) {
	if a.Size > 0 && b.Size > 0 && a.Size != b.Size {
		return a, false
	}
	a.Size = max(a.Size, b.Size)
	match := false
	for _, h := range []struct{ x, y *string }{
		{&a.Hash.SHA1, &b.Hash.SHA1},
		{&a.Hash.SHA256, &b.Hash.SHA256},
		{&a.Hash.SHA512, &b.Hash.SHA512},
	} {
		switch {
		case *h.y == "":
		case *h.x == "":
			*h.x = *h.y
		case !strings.EqualFold(*h.x, *h.y):
			return a, false
		default:
			match = true
		}
	}
	return a, match
}

// dependencies resolves the required dependencies of req.File, breadth
// first, without repeating a project (or the file's own).
func (s *Service) dependencies(h task.Handle, req InstallRequest, realBase string) ([]planned, error) {
	ctx := h.Context()
	seen := map[string]bool{string(req.File.Source) + "/" + req.File.ProjectID: true}
	type pending struct {
		Dependency
		fromDatapack bool
	}
	var queue []pending
	enqueue := func(t ProjectType, f File) error {
		fromDatapack := t == Datapack && !strings.EqualFold(filepath.Ext(f.FileName), ".jar")
		deps := f.Dependencies
		if f.Source == Modrinth && slices.ContainsFunc(deps, func(d Dependency) bool { return d.Required && d.ProjectID == "" }) {
			var err error
			deps, err = s.modrinth.resolveFileDependencies(ctx, f)
			if err != nil {
				return err
			}
		}
		for _, dep := range deps {
			queue = append(queue, pending{dep, fromDatapack})
		}
		return nil
	}
	if err := enqueue(req.Type, req.File); err != nil {
		return nil, err
	}
	var out []planned
	var missing []string
	attempted := 0
	for len(queue) > 0 {
		d := queue[0]
		queue = queue[1:]
		key := string(d.Source) + "/" + d.ProjectID
		if !d.Required || seen[key] {
			continue
		}
		seen[key] = true
		if attempted >= maxDependencies {
			return nil, fmt.Errorf("content: more than %d dependencies", maxDependencies)
		}
		attempted++
		info, err := s.project(ctx, d.Source, d.ProjectID)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			missing = append(missing, fmt.Sprintf("%s %s（%v）", d.Source.Name(), d.ProjectID, err))
			continue
		}
		f, typ, err := s.dependencyRelease(ctx, req, d.Dependency, info, d.fromDatapack)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			missing = append(missing, fmt.Sprintf("%s（%v）", info.Title, err))
			continue
		}
		dir, relDir, err := targetDir(req.GameDir, realBase, typ, f, req.World)
		if err != nil {
			missing = append(missing, fmt.Sprintf("%s（%v）", info.Title, err))
			continue
		}
		out = append(out, planned{f, dir, relDir})
		if err := enqueue(typ, f); err != nil {
			return nil, err
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("content: required dependencies cannot be installed: %s", strings.Join(missing, "；"))
	}
	return out, nil
}

// A data pack can require another data pack even if Modrinth also lists it
// as a mod. Try its data pack builds for the selected world first.
func (s *Service) dependencyRelease(ctx context.Context, req InstallRequest, dep Dependency, info projectInfo, fromDatapack bool) (File, ProjectType, error) {
	types := []ProjectType{info.Type}
	if fromDatapack && info.Type == Mod && info.hasDatapack {
		types = []ProjectType{Datapack, Mod}
	}
	for _, typ := range types {
		if typ == Mod && req.Loader == modloader.Vanilla {
			if len(types) == 1 {
				return File{}, "", errors.New("需要模组加载器")
			}
			break
		}
		files, err := s.projectFiles(ctx, dep.Source, typ, dep.ProjectID, req.GameVersion, req.Loader, 0)
		if err != nil {
			return File{}, "", err
		}
		for _, f := range files {
			if compatibleDependencyFile(typ, f, req.Loader) {
				return f, typ, nil
			}
		}
	}
	return File{}, "", fmt.Errorf("没有适用于 %s 的正式版", describe(req.GameVersion, req.Loader))
}

func compatibleDependencyFile(typ ProjectType, f File, loader modloader.Kind) bool {
	if f.Channel != Release {
		return false
	}
	switch typ {
	case Datapack:
		if strings.EqualFold(filepath.Ext(f.FileName), ".jar") {
			return loader != modloader.Vanilla && slices.Contains(f.Loaders, loader)
		}
		return true
	case Mod:
		if loader == modloader.Cleanroom {
			loader = modloader.Forge
		}
		if loader == modloader.Vanilla {
			return false
		}
		if (loader == modloader.LegacyFabric || len(f.Loaders) > 0) && !slices.Contains(f.Loaders, loader) {
			return false
		}
		return true
	default:
		return true
	}
}

func describe(gameVersion string, loader modloader.Kind) string {
	s := cmp.Or(gameVersion, "当前版本")
	if loader != modloader.Vanilla {
		s += " " + string(loader)
	}
	return s
}

// targetDir is the folder a file of type t goes into under gameDir, along with
// its verified link-resolved path relative to realBase.
func targetDir(gameDir, realBase string, t ProjectType, f File, world string) (string, string, error) {
	if !filepath.IsAbs(gameDir) {
		return "", "", fmt.Errorf("content: game directory must be absolute, got %q", gameDir)
	}
	var sub string
	switch t {
	case Mod:
		sub = "mods"
	case ResourcePack:
		sub = "resourcepacks"
	case Shader:
		sub = "shaderpacks"
	case Datapack:
		if strings.EqualFold(filepath.Ext(f.FileName), ".jar") {
			sub = "mods" // the project's mod build
			break
		}
		if world == "" {
			return "", "", errors.New("content: a data pack needs a world (save) to go into")
		}
		if !validName(world) {
			return "", "", fmt.Errorf("content: invalid world name %q", world)
		}
		saves, err := fsutil.Within(gameDir, "saves")
		if err != nil {
			return "", "", err
		}
		worldDir, err := fsutil.Within(saves, world)
		if err != nil {
			return "", "", fmt.Errorf("content: world %q: %w", world, err)
		}
		if fi, err := os.Stat(worldDir); err != nil || !fi.IsDir() {
			return "", "", fmt.Errorf("content: world %q does not exist", world)
		}
		dir := filepath.Join(worldDir, "datapacks")
		relDir, err := checkRealWithin(realBase, dir)
		if err != nil {
			return "", "", err
		}
		return dir, relDir, nil
	case Modpack:
		return "", "", errors.New("content: modpacks are installed as new instances, not into one")
	default:
		return "", "", fmt.Errorf("content: cannot install project type %q", t)
	}
	dir, err := fsutil.Within(gameDir, sub)
	if err != nil {
		return "", "", err
	}
	relDir, err := checkRealWithin(realBase, dir)
	if err != nil {
		return "", "", err
	}
	return dir, relDir, nil
}

// checkRealWithin verifies that dir still resolves inside realBase after
// following symlinks and Windows directory junctions along existing path
// components, and returns the resolved path relative to realBase.
func checkRealWithin(realBase, dir string) (string, error) {
	realDir, err := resolveRealPath(dir)
	if err != nil {
		return "", fmt.Errorf("content: resolve target directory %q: %w", dir, err)
	}
	if _, err := fsutil.Within(realBase, realDir); err != nil {
		return "", fmt.Errorf("content: target directory %q resolves outside instance directory: %w", dir, err)
	}
	rel, err := filepath.Rel(realBase, realDir)
	if err != nil {
		return "", fmt.Errorf("content: target directory %q resolves outside instance directory: %w", dir, fsutil.ErrOutside)
	}
	return rel, nil
}

// resolveRealPath resolves symlinks and Windows directory junctions along p,
// including when trailing path components do not exist yet.
func resolveRealPath(p string) (string, error) {
	cur := filepath.Clean(p)
	var missing []string
	for {
		_, err := os.Lstat(cur)
		if err == nil {
			resolved, err := evalAllLinks(cur)
			if err != nil {
				return "", err
			}
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return filepath.Clean(resolved), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		missing = append(missing, filepath.Base(cur))
		cur = parent
	}
}

const maxLinkHops = 64

// evalAllLinks resolves symlinks and Windows directory junctions along
// existing path p. On Windows, filepath.EvalSymlinks does not follow NTFS
// directory junctions, whereas os.Readlink resolves both.
func evalAllLinks(p string) (string, error) {
	cur := filepath.Clean(p)
	for range maxLinkHops {
		resolved, err := filepath.EvalSymlinks(cur)
		if err != nil {
			return "", err
		}
		next, changed, err := followOneLink(resolved)
		if err != nil {
			return "", err
		}
		if !changed {
			return resolved, nil
		}
		cur = next
	}
	return "", fmt.Errorf("too many links resolving %q", p)
}

func followOneLink(p string) (string, bool, error) {
	var prefixes []string
	for cur := filepath.Clean(p); ; {
		prefixes = append(prefixes, cur)
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	for i := len(prefixes) - 1; i >= 0; i-- {
		prefix := prefixes[i]
		target, err := os.Readlink(prefix)
		if err != nil {
			continue
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(prefix), target)
		}
		if i == 0 {
			return filepath.Clean(target), true, nil
		}
		rest, err := filepath.Rel(prefix, p)
		if err != nil {
			return "", false, err
		}
		return filepath.Clean(filepath.Join(target, rest)), true, nil
	}
	return p, false, nil
}

// prepareDownload validates p and describes its download. exists is true when
// a regular file of that name is already present in the resolved target dir.
func (s *Service) prepareDownload(realBase string, p planned) (df download.File, relDir string, exists bool, err error) {
	f := p.file
	if !validName(f.FileName) {
		return df, "", false, fmt.Errorf("content: invalid file name %q", f.FileName)
	}
	relDir, err = checkRealWithin(realBase, p.dir)
	if err != nil {
		return df, "", false, err
	}
	realTarget, err := fsutil.Within(filepath.Join(realBase, relDir), f.FileName)
	if err != nil {
		return df, "", false, fmt.Errorf("content: file %q: %w", f.FileName, err)
	}
	if info, err := os.Lstat(realTarget); err == nil {
		if !info.Mode().IsRegular() {
			return df, "", false, fmt.Errorf("content: existing destination %q is not a regular file", filepath.Join(p.dir, f.FileName))
		}
		return df, relDir, true, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return df, "", false, fmt.Errorf("content: %w", err)
	}
	df, err = s.verifiedDownload(f)
	return df, relDir, false, err
}

func (s *Service) verifiedDownload(f File) (download.File, error) {
	if f.URL == "" {
		return download.File{}, fmt.Errorf("%w: %s", ErrNoDistribution, f.FileName)
	}
	if f.SHA1 == "" && f.SHA512 == "" {
		return download.File{}, fmt.Errorf("content: %s has no SHA-1 or SHA-512 to verify it with", f.FileName)
	}
	return download.File{
		URLs:     s.files.Candidates(f.URL),
		Size:     f.Size,
		Hash:     download.Hash{SHA1: strings.ToLower(f.SHA1), SHA512: strings.ToLower(f.SHA512)},
		Required: true,
	}, nil
}

// commitStagedFile writes a verified staged file into baseRoot/relDir/fileName
// through a unique temporary file, confined to baseRoot. Publishing never
// replaces a file that appeared meanwhile (another install of the same
// name): that counts as already present, like a file found before the
// download. Callers hold Service.publishMu. Cancelling ctx stops the copy and
// leaves nothing behind.
func commitStagedFile(ctx context.Context, baseRoot *os.Root, stagePath, displayDir, relDir, fileName string) (skipped bool, err error) {
	if err := baseRoot.MkdirAll(relDir, 0o755); err != nil {
		return false, wrapRootErr(displayDir, err)
	}
	dirRoot, err := baseRoot.OpenRoot(relDir)
	if err != nil {
		return false, wrapRootErr(displayDir, err)
	}
	defer dirRoot.Close()

	if info, err := dirRoot.Lstat(fileName); err == nil {
		if !info.Mode().IsRegular() {
			return false, fmt.Errorf("content: existing destination %q is not a regular file", filepath.Join(displayDir, fileName))
		}
		return true, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("content: %w", err)
	}

	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return false, fmt.Errorf("content: temp name: %w", err)
	}
	tmpName := ".minego-content-" + hex.EncodeToString(suffix[:]) + ".tmp"

	src, err := os.Open(stagePath)
	if err != nil {
		return false, fmt.Errorf("content: open staged file: %w", err)
	}
	defer src.Close()

	dst, err := dirRoot.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return false, wrapRootErr(displayDir, err)
	}
	keep := false
	defer func() {
		if !keep {
			_ = dirRoot.Remove(tmpName)
		}
	}()
	if _, err := io.Copy(dst, ctxReader{ctx, src}); err != nil {
		_ = dst.Close()
		return false, fmt.Errorf("content: write %s: %w", fileName, err)
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		return false, fmt.Errorf("content: sync %s: %w", fileName, err)
	}
	if err := dst.Close(); err != nil {
		return false, fmt.Errorf("content: close %s: %w", fileName, err)
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	// Link fails when fileName exists, so a concurrent install's file is
	// never overwritten. Where hard links are unsupported (FAT, exFAT), fall
	// back to checking again and renaming.
	if err := dirRoot.Link(tmpName, fileName); err == nil {
		return false, nil // the deferred Remove drops the temporary name
	} else if errors.Is(err, fs.ErrExist) {
		return existingFile(dirRoot, displayDir, fileName)
	}
	// No hard links on this volume (FAT, exFAT): check and rename. The
	// caller holds Service.publishMu, so no other install of this launcher
	// publishes in between; the final name only ever holds a complete file.
	if _, err := dirRoot.Lstat(fileName); err == nil {
		return existingFile(dirRoot, displayDir, fileName)
	}
	if err := dirRoot.Rename(tmpName, fileName); err != nil {
		return false, wrapRootErr(displayDir, err)
	}
	keep = true
	return false, nil
}

func wrapRootErr(dir string, err error) error {
	if strings.Contains(err.Error(), "path escapes from parent") {
		return fmt.Errorf("content: target directory %q resolves outside instance directory: %w", dir, errors.Join(fsutil.ErrOutside, err))
	}
	return fmt.Errorf("content: target directory %q: %w", dir, err)
}

// validName reports whether name is one plain file or folder name, valid on
// every platform: no separators, no "." or "..", no characters Windows
// forbids, no trailing dot or space.
func validName(name string) bool {
	if name == "" || name == "." || name == ".." || len(name) > 255 {
		return false
	}
	if strings.ContainsAny(name, `/\:*?"<>|`) || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// Worlds lists the saves of a game directory, most recently played first:
// the folders under saves/ that hold a level.dat. A game directory without
// saves has none.
func Worlds(gameDir string) ([]string, error) {
	if !filepath.IsAbs(gameDir) {
		return nil, fmt.Errorf("content: game directory must be absolute, got %q", gameDir)
	}
	saves := filepath.Join(gameDir, "saves")
	entries, err := os.ReadDir(saves)
	if errors.Is(err, fs.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("content: list worlds: %w", err)
	}
	type world struct {
		name   string
		played time.Time
	}
	var worlds []world
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		info, err := os.Stat(filepath.Join(saves, e.Name(), "level.dat"))
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		worlds = append(worlds, world{e.Name(), info.ModTime()})
	}
	slices.SortFunc(worlds, func(a, b world) int { return cmp.Or(b.played.Compare(a.played), strings.Compare(a.name, b.name)) })
	names := make([]string, len(worlds))
	for i, w := range worlds {
		names[i] = w.name
	}
	return names, nil
}

// ctxReader stops reading once ctx is done.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// existingFile is the outcome when fileName appeared while publishing: a
// regular file is kept as it is; anything else is an error.
func existingFile(dirRoot *os.Root, displayDir, fileName string) (bool, error) {
	info, err := dirRoot.Lstat(fileName)
	if err != nil {
		return false, fmt.Errorf("content: %w", err)
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("content: existing destination %q is not a regular file", filepath.Join(displayDir, fileName))
	}
	return true, nil
}
