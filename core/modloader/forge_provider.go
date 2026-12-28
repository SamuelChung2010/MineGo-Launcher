package modloader

import (
	"archive/zip"
	"context"
	"fmt"
	"net/http"
	"path/filepath"

	"github.com/SamuelChung2010/MineGo/core/download"
	"github.com/SamuelChung2010/MineGo/core/netx"
	"github.com/SamuelChung2010/MineGo/core/platform"
	"github.com/SamuelChung2010/MineGo/core/task"
)

type forgeProvider struct {
	forgeCatalog
	engine   download.Engine
	platform platform.Platform
}

// NewForge builds the Forge provider using Core's shared network and download services.
func NewForge(client *http.Client, mirror netx.Mirror, engine download.Engine, p platform.Platform) Provider {
	return &forgeProvider{forgeCatalog{client, mirror, false}, engine, p}
}

// NewNeoForge builds the NeoForge provider for the selected platform.
func NewNeoForge(client *http.Client, mirror netx.Mirror, engine download.Engine, p platform.Platform) Provider {
	return &forgeProvider{forgeCatalog{client, mirror, true}, engine, p}
}

func (p *forgeProvider) Kind() Kind {
	if p.neo {
		return NeoForge
	}
	return Forge
}

func (p *forgeProvider) Versions(ctx context.Context, game string) ([]Version, error) {
	builds, err := p.versions(ctx, game)
	if err != nil {
		return nil, err
	}
	versions := make([]Version, 0, len(builds))
	for _, b := range builds {
		versions = append(versions, Version{Loader: p.Kind(), GameVersion: game, Version: b.version, Stable: b.stable, Recommended: b.recommended, Released: b.released})
	}
	return versions, nil
}

func (p *forgeProvider) Plan(ctx context.Context, req PlanRequest) (*Result, error) {
	if req.Root == "" || req.TempDir == "" || !validBuildID(req.VersionID) || req.VersionID == req.GameVersion {
		return nil, fmt.Errorf("invalid Forge install directories or version ID")
	}
	root, err := filepath.Abs(req.Root)
	if err != nil {
		return nil, err
	}
	temp, err := filepath.Abs(req.TempDir)
	if err != nil {
		return nil, err
	}
	installer, err := forgePath(temp, "installer.jar")
	if err != nil {
		return nil, err
	}
	if err = p.fetchInstaller(ctx, p.engine, req.GameVersion, req.LoaderVersion, installer, task.Nop(ctx)); err != nil {
		return nil, err
	}
	z, err := zip.OpenReader(installer)
	if err != nil {
		return nil, fmt.Errorf("open installer: %w", err)
	}
	defer z.Close()
	profile, child, err := parseForgeProfile(&z.Reader, req.GameVersion, req.VersionID)
	if err != nil {
		return nil, err
	}
	result := &Result{VersionID: req.VersionID}
	result.Processors, err = planForgeProcessors(ctx, profile, &z.Reader, root, installer, temp, req.GameVersion)
	if err != nil {
		return nil, err
	}
	for _, step := range result.Processors {
		for path, hash := range step.Outputs {
			if profile.outputs == nil {
				profile.outputs = make(map[string]string)
			}
			if old, ok := profile.outputs[path]; ok && old != hash {
				return nil, fmt.Errorf("conflicting processor outputs for %q", path)
			}
			profile.outputs[path] = hash
		}
	}
	result.VersionJSON, result.Files, err = p.planLibraries(ctx, &z.Reader, profile, child, root)
	if err != nil {
		return nil, err
	}
	for _, proc := range profile.Processors {
		if !proc.client() || !proc.downloadsMappings() {
			continue
		}
		file, err := p.mappingFile(root, req.GameVersion, profile, proc)
		if err != nil {
			return nil, err
		}
		result.Files = append(result.Files, file)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return result, nil
}
