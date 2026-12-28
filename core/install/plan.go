package install

import (
	"context"
	"encoding/hex"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/SamuelChung2010/MineGo/core/download"
	"github.com/SamuelChung2010/MineGo/core/internal/fsutil"
	"github.com/SamuelChung2010/MineGo/core/meta"
)

const (
	librariesURL = "https://libraries.minecraft.net/"
	resourcesURL = "https://resources.download.minecraft.net/"
)

type installPlan struct {
	Plan
	paths      map[string]int
	parents    map[string]struct{} // only makePlan enables parent deduplication
	natives    []nativeArchive
	assetIndex *assetPlan
	generated  []meta.LibraryArtifact // local processor outputs, never fetched
}

type nativeArchive struct {
	path    string
	exclude []string
}

func (v *vanilla) makePlan(ctx context.Context, req Request, dir string) (*installPlan, error) {
	if _, err := gamePath(dir, req.VersionID+".json"); err != nil {
		return nil, err
	}
	version, err := v.repo.Resolve(ctx, req.VersionID)
	if err != nil {
		return nil, fmt.Errorf("install: resolve version %q: %w", req.VersionID, err)
	}
	if version == nil || version.ID != req.VersionID {
		return nil, fmt.Errorf("install: metadata did not resolve to version %q", req.VersionID)
	}
	p := &installPlan{
		Plan:    Plan{Version: version},
		paths:   make(map[string]int),
		parents: make(map[string]struct{}),
	}
	client := version.Downloads["client"]
	jarDir, jarID := dir, req.VersionID
	if version.InheritsFrom != "" && version.Jar != "" {
		if !pathSegment(version.Jar) {
			return nil, fmt.Errorf("install: invalid inherited jar ID %q", version.Jar)
		}
		jarID = version.Jar
		jarDir, err = gamePath(req.Root, "versions/"+jarID)
		if err != nil {
			return nil, err
		}
	}
	if err := p.add(jarDir, jarID+".jar", client, v.mirror.Candidates); err != nil {
		return nil, fmt.Errorf("install: plan client jar: %w", err)
	}

	if err := v.planLibraries(ctx, req, p); err != nil {
		return nil, err
	}
	if err := p.verifyGenerated(ctx, req.Root); err != nil {
		return nil, err
	}
	if log, ok := version.Logging["client"]; ok {
		if !pathSegment(log.File.ID) {
			return nil, fmt.Errorf("install: invalid log configuration ID %q", log.File.ID)
		}
		d := meta.Download{URL: log.File.URL, Size: log.File.Size, SHA1: log.File.SHA1}
		if err := p.add(req.Root, "assets/log_configs/"+log.File.ID, d, v.mirror.Candidates); err != nil {
			return nil, fmt.Errorf("install: plan log configuration: %w", err)
		}
	}
	if version.AssetIndex != nil {
		if err := v.planAssets(ctx, req.Root, p, version.AssetIndex); err != nil {
			return nil, fmt.Errorf("install: plan assets: %w", err)
		}
	}
	return p, ctx.Err()
}

func (v *vanilla) planLibraries(ctx context.Context, req Request, p *installPlan) error {
	libraries, err := gamePath(req.Root, "libraries")
	if err != nil {
		return err
	}
	for _, lib := range meta.SelectLibraries(p.Version, req.Platform) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if lib.Artifact != nil && lib.Artifact.URL == "minego:processor" {
			art := *lib.Artifact
			rel, err := meta.MavenPath(lib.Library.Name)
			if err != nil || rel != art.Path || !validSHA1(art.SHA1) || art.Size < 0 || p.Version.InheritsFrom == "" {
				return fmt.Errorf("install: invalid processor library %q", lib.Library.Name)
			}
			p.generated = append(p.generated, art)
		} else if lib.Artifact != nil || lib.Library.Downloads == nil || len(lib.Library.Natives) == 0 {
			if err := p.addLibrary(libraries, lib.Library.URL, lib.Path, lib.Artifact, v.mirror.Candidates); err != nil {
				return fmt.Errorf("install: plan library %q: %w", lib.Library.Name, err)
			}
		}
		if lib.NativeClassifier == "" {
			continue
		}
		if err := p.addLibrary(libraries, lib.Library.URL, lib.NativePath, lib.NativeArtifact, v.mirror.Candidates); err != nil {
			return fmt.Errorf("install: plan native %q: %w", lib.Library.Name, err)
		}
		path, err := gamePath(libraries, lib.NativePath)
		if err != nil {
			return err
		}
		if !slices.Contains(p.NativeJars, path) {
			var exclude []string
			if lib.Library.Extract != nil {
				exclude = lib.Library.Extract.Exclude
			}
			p.natives = append(p.natives, nativeArchive{path: path, exclude: exclude})
			p.NativeJars = append(p.NativeJars, path)
		}
	}
	return ctx.Err()
}

// A repair has no installer to replay. Check the local file before launch
// and direct the user to reinstall the loader if it needs regeneration.
func (p *installPlan) verifyGenerated(ctx context.Context, root string) error {
	for _, art := range p.generated {
		path, err := gamePath(root, "libraries/"+art.Path)
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return fmt.Errorf("install: processor output %q unavailable, reinstall the loader: %w", art.Path, err)
		}
		if !info.Mode().IsRegular() || art.Size > 0 && info.Size() != art.Size {
			return fmt.Errorf("install: invalid processor output %q, reinstall the loader", art.Path)
		}
		hash, err := fsutil.HashFile(ctx, path)
		if err != nil {
			return fmt.Errorf("install: verify processor output %q: %w", art.Path, err)
		}
		if !strings.EqualFold(hash.SHA1, art.SHA1) {
			return fmt.Errorf("install: processor output %q SHA-1 mismatch, reinstall the loader", art.Path)
		}
	}
	return nil
}

func (p *installPlan) addLibrary(base, mavenURL, rel string, artifact *meta.LibraryArtifact, candidates func(string) []string) error {
	var d meta.Download
	if artifact != nil {
		d = meta.Download{URL: artifact.URL, Size: artifact.Size, SHA1: artifact.SHA1}
	}
	if d.URL == "" {
		if mavenURL == "" {
			mavenURL = librariesURL
		}
		d.URL = strings.TrimRight(mavenURL, "/") + "/" + rel
	}
	return p.add(base, rel, d, candidates)
}

func (p *installPlan) add(base, rel string, d meta.Download, candidates func(string) []string) error {
	path, err := planPath(base, rel, p.parents)
	if err != nil {
		return err
	}
	d.SHA1 = strings.ToLower(d.SHA1)
	if d.URL == "" || d.Size < 0 || d.SHA1 != "" && !validSHA1(d.SHA1) {
		return fmt.Errorf("invalid download metadata for %q", rel)
	}
	urls := candidates(d.URL)
	if len(urls) == 0 {
		urls = []string{d.URL}
	}
	if i, ok := p.paths[path]; ok {
		f := &p.Files[i]
		if f.Size != 0 && d.Size != 0 && f.Size != d.Size ||
			f.Hash.SHA1 != "" && d.SHA1 != "" && f.Hash.SHA1 != d.SHA1 {
			return fmt.Errorf("conflicting downloads for %q", path)
		}
		if f.Size == 0 {
			if err := p.addBytes(d.Size); err != nil {
				return err
			}
			f.Size = d.Size
		}
		if f.Hash.SHA1 == "" {
			f.Hash.SHA1 = d.SHA1
		}
		for _, u := range urls {
			if !slices.Contains(f.URLs, u) {
				f.URLs = append(f.URLs, u)
			}
		}
		return nil
	}
	if err := p.addBytes(d.Size); err != nil {
		return err
	}
	p.paths[path] = len(p.Files)
	p.Files = append(p.Files, download.File{Path: path, URLs: slices.Clone(urls), Size: d.Size, Hash: download.Hash{SHA1: d.SHA1}, Required: true})
	return nil
}

func (p *installPlan) addBytes(size int64) error {
	if size > math.MaxInt64-p.Bytes {
		return fmt.Errorf("install: total download size overflows")
	}
	p.Bytes += size
	return nil
}

func pathSegment(name string) bool {
	return name != "." && fs.ValidPath(name) && !strings.ContainsAny(name, "/\\:\x00")
}

func validSHA1(hash string) bool {
	if len(hash) != 40 {
		return false
	}
	var decoded [20]byte
	_, err := hex.Decode(decoded[:], []byte(hash))
	return err == nil
}

// gamePath validates slash paths from metadata, including on hosts where
// a Windows separator or alternate stream would otherwise be a plain name.
// It rejects symlinks below the base before callers read or write the path.
func gamePath(base, rel string) (string, error) {
	return planPath(base, rel, nil)
}

// A nil set requests a full walk. Only the serial plan builder may skip
// previously checked parents, never the target (even for duplicate files).
func planPath(base, rel string, parents map[string]struct{}) (string, error) {
	if rel == "." || !fs.ValidPath(rel) || strings.ContainsAny(rel, "\\:\x00") {
		return "", fmt.Errorf("install: invalid game path %q: %w", rel, fsutil.ErrOutside)
	}
	local, err := filepath.Localize(rel)
	if err != nil {
		return "", fmt.Errorf("install: invalid game path %q: %w", rel, err)
	}
	target, err := fsutil.Within(base, local)
	if err != nil {
		return "", fmt.Errorf("install: game path %q: %w", rel, err)
	}
	if err := inspectGamePath(target, false); err != nil {
		return "", err
	}
	base = filepath.Clean(base)
	for path := filepath.Dir(target); path != base; path = filepath.Dir(path) {
		if _, ok := parents[path]; ok {
			continue
		}
		if err := inspectGamePath(path, true); err != nil {
			return "", err
		}
		if parents != nil {
			parents[path] = struct{}{}
		}
	}
	return target, nil
}

func inspectGamePath(path string, parent bool) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("install: inspect game path %q: %w", path, err)
	}
	mode := info.Mode()
	if err := checkGamePathMode(path, mode, parent); err != nil {
		return err
	}
	if mode&os.ModeIrregular != 0 && !mode.IsDir() {
		return checkIrregularTarget(path, info)
	}
	return nil
}

func checkGamePathMode(path string, mode fs.FileMode, parent bool) error {
	if mode&os.ModeSymlink != 0 {
		return fmt.Errorf("install: symlink in game path %q: %w", path, fsutil.ErrOutside)
	}
	// Go retains ModeDir on cloud directories even with ModeIrregular,
	// but omits it on Windows junctions and other name surrogates.
	if parent && !mode.IsDir() {
		return fmt.Errorf("install: unsafe game path %q: %w", path, fsutil.ErrOutside)
	}
	return nil
}

// An irregular target may be a junction that becomes the base of another
// walk. Allow cloud or compressed files only when following the path still
// identifies the same non-directory.
func checkIrregularTarget(path string, info fs.FileInfo) error {
	target, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("install: resolve game path %q: %w: %w", path, fsutil.ErrOutside, err)
	}
	if target.IsDir() || !os.SameFile(info, target) {
		return fmt.Errorf("install: unsafe game path %q: %w", path, fsutil.ErrOutside)
	}
	return nil
}

// recheckParents must run before publishing the index or fetching files,
// even if no index needs to be written. Check ancestors first so failures
// consistently identify the first unsafe directory.
func (p *installPlan) recheckParents() error {
	for _, path := range slices.Sorted(maps.Keys(p.parents)) {
		if err := inspectGamePath(path, true); err != nil {
			return err
		}
	}
	p.parents = nil
	return nil
}
