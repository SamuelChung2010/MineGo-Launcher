package modloader

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/SamuelChung2010/MineGo/core/download"
	"github.com/SamuelChung2010/MineGo/core/meta"
)

func (p *forgeProvider) planLibraries(ctx context.Context, z *zip.Reader, profile *forgeProfile, child *meta.ClientJSON, root string) ([]byte, []download.File, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(profile.childJSON, &fields); err != nil {
		return nil, nil, err
	}
	var rows []map[string]json.RawMessage
	if raw := fields["libraries"]; raw != nil {
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, nil, err
		}
	}
	if len(rows) != len(child.Libraries) {
		return nil, nil, fmt.Errorf("inconsistent child library metadata")
	}
	// Only processor tools belong in Result.Files. The pipeline reads the
	// runtime libraries directly from VersionJSON, after inheritance.
	var files []download.File
	for _, lib := range profile.Libraries {
		if len(lib.Rules) > 0 && !meta.RulesAllow(lib.Rules, p.platform, nil) {
			continue
		}
		_, file, err := p.planLibrary(ctx, z, profile, lib, root, nil)
		if err != nil {
			return nil, nil, err
		}
		if file != nil {
			files = append(files, *file)
		}
	}
	if profile.standalone {
		fields["minegoStandalone"] = json.RawMessage("true")
		if err := cleanroomJVM(fields); err != nil {
			return nil, nil, fmt.Errorf("Cleanroom JVM arguments: %w", err)
		}
	}
	for i, lib := range child.Libraries {
		if profile.standalone && lib.Downloads != nil && lib.Downloads.Artifact == nil {
			if err := validateCleanroomNatives(lib); err != nil {
				return nil, nil, fmt.Errorf("native library %s: %w", lib.Name, err)
			}
			continue
		}
		art, _, err := p.planLibrary(ctx, z, profile, lib, root, profile.outputs)
		if err != nil {
			return nil, nil, err
		}
		if err = setForgeArtifact(rows[i], art); err != nil {
			return nil, nil, err
		}
	}
	if rows != nil {
		raw, err := json.Marshal(rows)
		if err != nil {
			return nil, nil, err
		}
		fields["libraries"] = raw
	}
	raw, err := json.Marshal(fields)
	return raw, files, err
}

// Merge just the four artifact fields. Preserve native classifiers and
// installer extensions within the library, downloads, and artifact objects.
func setForgeArtifact(row map[string]json.RawMessage, art meta.LibraryArtifact) error {
	downloads := map[string]json.RawMessage{}
	if b := row["downloads"]; b != nil && string(b) != "null" {
		if err := json.Unmarshal(b, &downloads); err != nil {
			return err
		}
	}
	fields := map[string]json.RawMessage{}
	if b := downloads["artifact"]; b != nil && string(b) != "null" {
		if err := json.Unmarshal(b, &fields); err != nil {
			return err
		}
	}
	fields["path"], _ = json.Marshal(art.Path)
	fields["url"], _ = json.Marshal(art.URL)
	fields["sha1"], _ = json.Marshal(art.SHA1)
	fields["size"], _ = json.Marshal(art.Size)
	b, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	downloads["artifact"] = b
	row["downloads"], err = json.Marshal(downloads)
	return err
}

func (p *forgeProvider) planLibrary(ctx context.Context, z *zip.Reader, profile *forgeProfile, lib meta.Library, root string, outputs map[string]string) (meta.LibraryArtifact, *download.File, error) {
	var art meta.LibraryArtifact
	if err := ctx.Err(); err != nil {
		return art, nil, err
	}
	rel, err := meta.MavenPath(lib.Name)
	if err != nil {
		return art, nil, err
	}
	target, err := forgePath(root, "libraries/"+rel)
	if err != nil {
		return art, nil, err
	}
	if lib.Downloads != nil && lib.Downloads.Artifact != nil {
		art = *lib.Downloads.Artifact
		if art.Path != "" && art.Path != rel {
			return art, nil, fmt.Errorf("library path %q does not match %s", art.Path, lib.Name)
		}
	}
	art.Path = rel
	if art.Size < 0 || art.SHA1 != "" && !validForgeSHA1(art.SHA1) {
		return art, nil, fmt.Errorf("invalid metadata for %s", lib.Name)
	}
	entry := "maven/" + rel
	if lib.Name == profile.Install.Path && profile.Install.FilePath != "" {
		entry = profile.Install.FilePath
	}
	_, err = fs.Stat(z, entry)
	embedded := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return art, nil, err
	}
	if art.URL == "" {
		if !embedded && lib.Downloads != nil {
			hash, generated := outputs[target]
			if !generated {
				return art, nil, fmt.Errorf("missing embedded library %s", lib.Name)
			}
			if art.SHA1 != "" && !strings.EqualFold(art.SHA1, hash) {
				return art, nil, fmt.Errorf("conflicting processor SHA-1 for %s", lib.Name)
			}
			// Persist the local origin so a later repair never invents a Maven URL.
			art.URL, art.SHA1 = "minego:processor", hash
			return art, nil, nil
		}
		base := lib.URL
		// Embedded Forge/NeoForge libraries have no URL in modern installers.
		// Their source of truth is the checked installer. Supply a Maven URL
		// and its extracted digest so the pipeline can verify the local file.
		if base == "" {
			switch {
			case profile.standalone && strings.HasPrefix(rel, "com/cleanroommc/"):
				base = cleanroomRepo
			case strings.HasPrefix(rel, "net/minecraftforge/"):
				base = "https://maven.minecraftforge.net"
			case strings.HasPrefix(rel, "net/neoforged/"):
				base = "https://maven.neoforged.net/releases"
			default:
				base = mojangLibraries
			}
		}
		art.URL = strings.TrimRight(base, "/") + "/" + rel
	}
	u, err := url.Parse(art.URL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && u.Scheme != "http" {
		return art, nil, fmt.Errorf("invalid Maven URL for %s", lib.Name)
	}
	// Some legacy profiles still name the HTTP form of the Maven repository.
	u.Scheme = "https"
	art.URL = u.String()
	if embedded {
		err = extractForgeEntry(ctx, z, entry, target, &art)
		return art, nil, err
	}
	f, err := p.libraryFile(ctx, art.URL, target, art.Size, art.SHA1)
	if err != nil {
		return art, nil, err
	}
	art.Size, art.SHA1 = f.Size, f.Hash.SHA1
	return art, &f, nil
}

func (p *forgeProvider) mappingFile(root, game string, profile *forgeProfile, proc forgeProcessor) (download.File, error) {
	i := slices.Index(proc.Args, "--output")
	if i < 0 || i+1 >= len(proc.Args) {
		return download.File{}, fmt.Errorf("missing mapping output")
	}
	raw := proc.Args[i+1]
	if strings.HasPrefix(raw, "{") && strings.HasSuffix(raw, "}") {
		raw = profile.Data[raw[1:len(raw)-1]].Client
	}
	if !strings.HasPrefix(raw, "[") || !strings.HasSuffix(raw, "]") {
		return download.File{}, fmt.Errorf("invalid mappings coordinate %q", raw)
	}
	target, err := forgeLibrary(root, raw[1:len(raw)-1])
	if err != nil {
		return download.File{}, err
	}
	version, err := forgePath(root, "versions/"+game+"/"+game+".json")
	if err != nil {
		return download.File{}, err
	}
	b, err := os.ReadFile(version)
	if err != nil {
		return download.File{}, fmt.Errorf("read installed parent metadata: %w", err)
	}
	var parent meta.ClientJSON
	if err = json.Unmarshal(b, &parent); err != nil {
		return download.File{}, fmt.Errorf("decode parent metadata: %w", err)
	}
	m := parent.Downloads["client_mappings"]
	if parent.ID != game || m.URL == "" || m.Size <= 0 || !validForgeSHA1(m.SHA1) {
		return download.File{}, fmt.Errorf("missing verified client mappings for %s", game)
	}
	return download.File{Path: target, URLs: p.mirror.Candidates(m.URL), Hash: download.Hash{SHA1: strings.ToLower(m.SHA1)}, Size: m.Size, Required: true}, nil
}
