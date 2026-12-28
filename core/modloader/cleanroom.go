package modloader

import (
	"archive/zip"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/SamuelChung2010/MineGo/core/download"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/netx"
	"github.com/SamuelChung2010/MineGo/core/platform"
	"github.com/SamuelChung2010/MineGo/core/task"
)

const (
	cleanroomRepo  = "https://repo.cleanroommc.com/releases"
	cleanroomMaven = cleanroomRepo + "/com/cleanroommc/cleanroom"
	cleanroomGame  = "1.12.2"
	cleanroomMain  = "top.outlands.foundation.boot.Foundation"
)

type cleanroomProvider struct {
	forgeProvider
	base string
}

// NewCleanroom builds a provider for standalone Cleanroom client profiles.
func NewCleanroom(client *http.Client, engine download.Engine, p platform.Platform) Provider {
	return &cleanroomProvider{forgeProvider{forgeCatalog{client: client, mirror: netx.Official}, engine, p}, cleanroomMaven}
}

func (*cleanroomProvider) Kind() Kind { return Cleanroom }

func cleanroomBuild(version string) bool {
	build, suffix, tagged := strings.Cut(version, "-")
	parts := strings.Split(build, ".")
	if len(parts) != 3 || tagged && !validBuildID(suffix) {
		return false
	}
	for _, part := range parts {
		if part == "" || digitRun(part) != part {
			return false
		}
	}
	return compareBuildRuns(build, "0.7.0") >= 0
}

func (p *cleanroomProvider) Versions(ctx context.Context, game string) ([]Version, error) {
	if game != cleanroomGame {
		return nil, nil
	}
	data, err := forgeMetadata(ctx, p.client, p.base+"/maven-metadata.xml", 4<<20)
	if err != nil {
		return nil, fmt.Errorf("Cleanroom catalog: %w", err)
	}
	var doc struct {
		XMLName  xml.Name `xml:"metadata"`
		Versions []string `xml:"versioning>versions>version"`
	}
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("Cleanroom metadata: %w", err)
	}
	var builds []Version
	for _, v := range doc.Versions {
		if cleanroomBuild(v) {
			builds = append(builds, Version{Loader: Cleanroom, GameVersion: game, Version: v, Stable: releaseBuild(v)})
		}
	}
	slices.SortFunc(builds, func(a, b Version) int { return compareBuild(b.Version, a.Version) })
	return slices.Compact(builds), nil
}

func (p *cleanroomProvider) Plan(ctx context.Context, req PlanRequest) (*Result, error) {
	v := req.LoaderVersion
	if req.GameVersion != cleanroomGame || !cleanroomBuild(v) || !validBuildID(req.VersionID) || req.VersionID == cleanroomGame ||
		!filepath.IsAbs(req.Root) || !filepath.IsAbs(req.TempDir) {
		return nil, fmt.Errorf("invalid Cleanroom install request for %q / %q", req.GameVersion, v)
	}
	installer, err := forgePath(req.TempDir, "installer.jar")
	if err != nil {
		return nil, err
	}
	file, err := p.mavenFile(ctx, p.base+"/"+v+"/cleanroom-"+v+"-installer.jar", installer, 0, "")
	if err != nil {
		return nil, fmt.Errorf("Cleanroom installer metadata: %w", err)
	}
	if _, err := p.engine.Fetch(ctx, []download.File{file}, task.Nop(ctx)); err != nil {
		return nil, fmt.Errorf("fetch Cleanroom installer: %w", err)
	}
	z, err := zip.OpenReader(installer)
	if err != nil {
		return nil, fmt.Errorf("open Cleanroom installer: %w", err)
	}
	defer z.Close()
	profile, child, err := parseForgeProfile(&z.Reader, cleanroomGame, req.VersionID)
	if err != nil {
		return nil, err
	}
	if profile.Minecraft != cleanroomGame || child.Jar != cleanroomGame || child.MainClass != cleanroomMain || len(profile.Processors) != 0 {
		return nil, fmt.Errorf("unexpected Cleanroom client profile for %s", v)
	}
	if child.JavaVersion == nil || child.JavaVersion.MajorVersion < 25 {
		return nil, fmt.Errorf("Cleanroom %s must declare Java 25 or newer", v)
	}
	universal := "com.cleanroommc:cleanroom:" + v + ":universal"
	rel, err := meta.MavenPath(universal)
	if err != nil {
		return nil, err
	}
	if _, err = fs.Stat(&z.Reader, "maven/"+rel); err != nil {
		return nil, fmt.Errorf("missing Cleanroom universal: %w", err)
	}
	found := false
	for _, lib := range child.Libraries {
		if lib.Name == universal {
			found = true
			if lib.Downloads == nil || lib.Downloads.Artifact == nil || lib.Downloads.Artifact.Size <= 0 || !validForgeSHA1(lib.Downloads.Artifact.SHA1) {
				return nil, fmt.Errorf("invalid Cleanroom universal metadata")
			}
		}
	}
	if !found {
		return nil, fmt.Errorf("missing Cleanroom runtime library %s", universal)
	}
	profile.standalone = true
	raw, files, err := p.planLibraries(ctx, &z.Reader, profile, child, req.Root)
	if err != nil {
		return nil, fmt.Errorf("plan Cleanroom libraries: %w", err)
	}
	return &Result{VersionID: req.VersionID, VersionJSON: raw, Files: files}, nil
}

// These rows have no main jar. Validate every platform's metadata before
// preserving the original rules for SelectLibraries on install and launch.
func validateCleanroomNatives(lib meta.Library) error {
	if len(lib.Natives) == 0 || len(lib.Downloads.Classifiers) == 0 {
		return fmt.Errorf("missing native mapping")
	}
	for os, classifier := range lib.Natives {
		if _, ok := lib.Downloads.Classifiers[classifier]; os == "" || !ok {
			return fmt.Errorf("missing classifier %q for %q", classifier, os)
		}
	}
	for classifier, art := range lib.Downloads.Classifiers {
		path, err := meta.MavenPath(lib.Name + ":" + classifier)
		if err != nil {
			return err
		}
		if art.Path != "" && art.Path != path || art.Size <= 0 || !validForgeSHA1(art.SHA1) {
			return fmt.Errorf("invalid metadata for %q", classifier)
		}
		u, err := url.Parse(art.URL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !strings.HasSuffix(u.Path, "/"+path) {
			return fmt.Errorf("invalid native URL for %q", classifier)
		}
	}
	return nil
}

// Cleanroom declares FirstThreadOnMacOS in its MultiMC patch but omits
// it from version.json. SDL needs Cocoa on the first thread. Keep the rule
// in the profile so it is evaluated for the launch target, not the installer.
func cleanroomJVM(fields map[string]json.RawMessage) error {
	const flag = "-XstartOnFirstThread"
	args := make(map[string]json.RawMessage)
	if raw := fields["arguments"]; raw != nil && string(raw) != "null" {
		if err := json.Unmarshal(raw, &args); err != nil {
			return err
		}
	}
	var jvm []json.RawMessage
	if raw := args["jvm"]; raw != nil {
		if err := json.Unmarshal(raw, &jvm); err != nil {
			return err
		}
	}
	// Normalize an upstream copy even if it is unconditional or grouped
	// with other values. Leave unrelated arguments and extensions untouched.
	out := jvm[:0]
	for _, raw := range jvm {
		var arg meta.Argument
		if err := json.Unmarshal(raw, &arg); err != nil {
			return err
		}
		if slices.Contains(arg.Value, flag) {
			arg.Value = slices.DeleteFunc(arg.Value, func(v string) bool { return v == flag })
			if len(arg.Value) == 0 {
				continue
			}
			var err error
			raw, err = json.Marshal(arg)
			if err != nil {
				return err
			}
		}
		out = append(out, raw)
	}
	rule, err := json.Marshal(meta.Argument{Value: []string{flag}, Rules: []meta.Rule{{Action: "allow", OS: &meta.OSRule{Name: string(platform.MacOS)}}}})
	if err != nil {
		return err
	}
	args["jvm"], err = json.Marshal(append(out, rule))
	if err != nil {
		return err
	}
	fields["arguments"], err = json.Marshal(args)
	return err
}
