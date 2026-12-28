package modloader

import (
	"archive/zip"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/SamuelChung2010/MineGo/core/internal/fsutil"
	"github.com/SamuelChung2010/MineGo/core/meta"
)

type forgeProfile struct {
	Minecraft, JSON string
	Libraries       []meta.Library
	Processors      []forgeProcessor
	Data            map[string]struct{ Client string }
	// Earlier Forge installers embed the child JSON and universal jar directly.
	Install     struct{ Minecraft, Path, FilePath string }
	VersionInfo json.RawMessage
	childJSON   []byte
	outputs     map[string]string // resolved client processor outputs by absolute path
	standalone  bool              // set by the Cleanroom provider after validation
}

type forgeProcessor struct {
	Jar                    string
	Classpath, Args, Sides []string
	Outputs                map[string]string
}

func forgeEntry(z *zip.Reader, name string, limit int64) ([]byte, error) {
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:") {
		return nil, fmt.Errorf("invalid installer entry %q", name)
	}
	f, err := z.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("installer entry %q exceeds %d bytes", name, limit)
	}
	return b, nil
}

func parseForgeProfile(z *zip.Reader, game, id string) (*forgeProfile, *meta.ClientJSON, error) {
	if !validBuildID(game) || !validBuildID(id) {
		return nil, nil, fmt.Errorf("invalid version ID")
	}
	b, err := forgeEntry(z, "install_profile.json", 8<<20)
	if err != nil {
		return nil, nil, fmt.Errorf("read install_profile.json: %w", err)
	}
	var profile forgeProfile
	if err = json.Unmarshal(b, &profile); err != nil {
		return nil, nil, fmt.Errorf("decode install_profile.json: %w", err)
	}
	for _, parent := range []string{profile.Minecraft, profile.Install.Minecraft} {
		if parent != "" && parent != game {
			return nil, nil, fmt.Errorf("installer targets %q, requested %q", parent, game)
		}
	}
	raw := profile.VersionInfo
	if len(raw) == 0 {
		name := strings.TrimPrefix(profile.JSON, "/")
		if name == "" {
			name = "version.json"
		}
		raw, err = forgeEntry(z, name, 8<<20)
		if err != nil {
			return nil, nil, fmt.Errorf("read child metadata: %w", err)
		}
	}
	var child meta.ClientJSON
	if err = json.Unmarshal(raw, &child); err != nil {
		return nil, nil, fmt.Errorf("decode child metadata: %w", err)
	}
	if child.MainClass == "" || child.InheritsFrom != "" && child.InheritsFrom != game {
		return nil, nil, fmt.Errorf("invalid child metadata for %s", game)
	}
	child.ID, child.InheritsFrom = id, game
	// Keep installer-specific fields, including unknown nested library and JVM
	// metadata. Only the two identifiers belong to the launcher.
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(raw, &fields); err != nil {
		return nil, nil, err
	}
	fields["id"], _ = json.Marshal(id)
	fields["inheritsFrom"], _ = json.Marshal(game)
	// BootstrapLauncher filters by file name. Leave jar unset here so
	// linkLayerClient gives the vanilla client the name in the ignore list.
	if child.Jar == "" && !ignoresVersionJar(&child) {
		child.Jar = game
		fields["jar"], _ = json.Marshal(game)
	}
	profile.childJSON, err = json.Marshal(fields)
	return &profile, &child, err
}

func ignoresVersionJar(child *meta.ClientJSON) bool {
	if child.MainClass != "cpw.mods.bootstraplauncher.BootstrapLauncher" || child.Arguments == nil {
		return false
	}
	for _, arg := range child.Arguments.JVM {
		for _, value := range arg.Value {
			if list, ok := strings.CutPrefix(value, "-DignoreList="); ok && slices.Contains(strings.Split(list, ","), "${version_name}.jar") {
				return true
			}
		}
	}
	return false
}

// forgePath checks portable archive and Maven paths, including existing links.
func forgePath(base, rel string) (string, error) {
	base = filepath.Clean(base)
	if !fs.ValidPath(rel) || rel == "." || strings.ContainsAny(rel, "\\:\x00") {
		return "", fmt.Errorf("invalid relative path %q", rel)
	}
	local, err := filepath.Localize(rel)
	if err != nil {
		return "", err
	}
	target, err := fsutil.Within(base, local)
	if err != nil {
		return "", err
	}
	for cur := target; cur != base; cur = filepath.Dir(cur) {
		info, err := os.Lstat(cur)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("symlink in installer path %q", cur)
		}
	}
	return target, nil
}

func forgeLibrary(root, coord string) (string, error) {
	rel, err := meta.MavenPath(coord)
	if err != nil {
		return "", err
	}
	return forgePath(root, "libraries/"+rel)
}

func validForgeSHA1(s string) bool {
	_, err := hex.DecodeString(s)
	return len(s) == sha1.Size*2 && err == nil
}

// extractForgeEntry uses the already verified installer as the source of
// embedded files. If the profile supplies an artifact digest, verify it too.
func extractForgeEntry(ctx context.Context, z *zip.Reader, entry, target string, artifact *meta.LibraryArtifact) error {
	b, err := forgeEntry(z, entry, 256<<20)
	if err != nil {
		return err
	}
	if artifact != nil {
		if artifact.Size > 0 && int64(len(b)) != artifact.Size {
			return fmt.Errorf("embedded %q size mismatch", entry)
		}
		hash := fmt.Sprintf("%x", sha1.Sum(b))
		if artifact.SHA1 != "" && !strings.EqualFold(hash, artifact.SHA1) {
			return fmt.Errorf("embedded %q SHA-1 mismatch", entry)
		}
		artifact.Size, artifact.SHA1 = int64(len(b)), hash
		// A running game may hold the existing library open without delete
		// sharing on Windows. Reuse it when it matches the verified entry.
		existing, err := fsutil.HashFile(ctx, target)
		if err == nil && existing.SHA1 == hash {
			return nil
		}
		if err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("check embedded library %q: %w", target, err)
		}
	}
	if err = os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(target, b, 0644)
}
