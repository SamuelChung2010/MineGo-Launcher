package fakecore

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/SamuelChung2010/MineGo/core"
	"github.com/SamuelChung2010/MineGo/core/instance"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/modloader"
	"github.com/SamuelChung2010/MineGo/core/task"
)

// demoEpoch is "now" for the demo data's dates, so that they do not depend on
// the clock.
var demoEpoch = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

func daysAgo(n int) time.Time { return demoEpoch.AddDate(0, 0, -n) }

// The demo builds of each loader, newest first. A trailing "*" marks Forge's
// recommended build; a build whose name has "beta" is not stable. Fabric
// and Quilt builds do not depend on the game version.
var (
	fabricBuilds = []string{"0.16.10", "0.16.9", "0.16.7", "0.16.5", "0.15.11", "0.14.25"}
	quiltBuilds  = []string{"0.28.0-beta.4", "0.27.1", "0.26.4", "0.26.1-beta.1", "0.25.1"}
	forgeBuilds  = map[string][]string{
		"1.21.4": {"54.1.3", "54.1.0*", "54.0.34", "54.0.26"},
		"1.21.1": {"52.1.0*", "52.0.40", "52.0.28"},
		"1.20.1": {"47.3.22", "47.3.12", "47.3.0*", "47.2.0", "47.1.0"},
		"1.19.4": {"45.3.0*", "45.2.0", "45.1.0"},
		"1.12.2": {"14.23.5.2860*", "14.23.5.2859", "14.23.5.2855", "14.23.5.2847"},
	}
	neoForgeBuilds = map[string][]string{
		"1.21.4": {"21.4.147", "21.4.136", "21.4.124", "21.4.0-beta"},
		"1.21.1": {"21.1.115", "21.1.90", "21.1.77", "21.1.1"},
		"1.20.1": {"47.1.106", "47.1.104", "47.1.79"},
	}
)

// LoaderVersions lists demo builds: Fabric for 1.14 and later, Quilt for 1.18
// and later (both also for snapshots), Forge and NeoForge for a few releases.
func (f *FakeCore) LoaderVersions(ctx context.Context, loader modloader.Kind, gameVersion string) ([]modloader.Version, error) {
	if err := f.wait(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	err := f.opts.LoaderVersionsErr
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if !slices.Contains(modloader.Kinds(), loader) {
		return nil, fmt.Errorf("未知的模组加载器：%q", loader)
	}
	if gameVersion == "" {
		return nil, errors.New("没有指定游戏版本")
	}
	return demoLoaderVersions(loader, gameVersion), nil
}

func demoLoaderVersions(loader modloader.Kind, game string) []modloader.Version {
	var builds []string
	switch loader {
	case modloader.Cleanroom:
		if game == "1.12.2" {
			builds = []string{"0.7.21-alpha", "0.7.0-alpha"}
		}
	case modloader.LegacyFabric:
		if game == "1.8.9" || game == "1.12.2" || game == "1.7.10" || game == "1.13.2" {
			builds = []string{"0.20.1"}
		}
	case modloader.Fabric:
		if atLeast(game, 14) {
			builds = fabricBuilds
		}
	case modloader.Quilt:
		if atLeast(game, 18) {
			builds = quiltBuilds
		}
	case modloader.Forge:
		builds = forgeBuilds[game]
	case modloader.NeoForge:
		builds = neoForgeBuilds[game]
	}
	out := make([]modloader.Version, len(builds))
	for i, b := range builds {
		v, recommended := strings.CutSuffix(b, "*")
		out[i] = modloader.Version{
			Loader:      loader,
			GameVersion: game,
			Version:     v,
			Stable:      !strings.Contains(v, "beta") && !strings.Contains(v, "alpha"),
			Recommended: recommended,
			Released:    daysAgo(9 + 37*i),
		}
	}
	return out
}

// atLeast reports whether game is release 1.<minor> or later, a release
// numbered by year (26.1) or a snapshot (25w14a).
func atLeast(game string, minor int) bool {
	if len(game) == 6 && game[2] == 'w' && isDigits(game[:2]) && isDigits(game[3:5]) {
		return true
	}
	major, rest, _ := strings.Cut(game, ".")
	m, err := strconv.Atoi(major)
	if err != nil {
		return false
	}
	if m > 1 {
		return true
	}
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	n, err := strconv.Atoi(rest[:end])
	return err == nil && m == 1 && n >= minor
}

func isDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// InstallGame starts a simulated install of a game version and an optional
// mod loader. It fails its task at the first step for an unknown game
// version, loader or loader build, and partway for FailVersions. On success
// it records the version (and the vanilla one it builds on) as installed and
// keeps or creates an instance of it, as core.InstallRequest describes.
func (f *FakeCore) InstallGame(req core.InstallRequest) task.ID {
	name := "安装 Minecraft " + req.GameVersion
	if req.Loader != modloader.Vanilla {
		name += " " + req.Loader.Name() + " " + req.LoaderVersion
	}
	return f.startScript("install", name, f.installGameScript(req))
}

func (f *FakeCore) installGameScript(req core.InstallRequest) []scriptStep {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.ContainsFunc(f.versions.Available, func(v meta.ManifestVersion) bool { return v.ID == req.GameVersion }) {
		return failScript("version.not-found", "找不到游戏版本："+req.GameVersion)
	}
	versionID := req.GameVersion
	items, bytes, post := 4, int64(120<<20), 1
	if req.Loader != modloader.Vanilla {
		if !slices.Contains(modloader.Kinds(), req.Loader) {
			return failScript("modloader.unknown", fmt.Sprintf("未知的模组加载器：%q", req.Loader))
		}
		build := modloader.Version{Loader: req.Loader, GameVersion: req.GameVersion, Version: req.LoaderVersion}
		if !slices.ContainsFunc(demoLoaderVersions(req.Loader, req.GameVersion), func(v modloader.Version) bool { return v.Version == req.LoaderVersion }) {
			return failScript("modloader.version-not-found",
				fmt.Sprintf("%s 没有适用于 Minecraft %s 的版本 %q", req.Loader.Name(), req.GameVersion, req.LoaderVersion))
		}
		versionID = modloader.VersionID(req.GameVersion, build)
		items, bytes = items+12, bytes+15<<20
		if req.Loader == modloader.Forge || req.Loader == modloader.NeoForge {
			items, bytes, post = items+26, bytes+30<<20, 3
		}
	}
	fail := f.failVersions[versionID]
	if fail == nil {
		fail = f.failVersions[req.GameVersion]
	}
	return downloadScript(items, bytes, post, fail, func() {
		f.markVersionLocked(req.GameVersion, "")
		if versionID != req.GameVersion {
			f.markVersionLocked(versionID, req.GameVersion)
		}
		if !slices.ContainsFunc(f.instances, func(in instance.Instance) bool { return in.VersionID == versionID }) {
			f.newInstanceLocked(versionID, req.InstanceName, versionID)
		}
	})
}

// SetLoaderVersionsErr sets or (with nil) clears the error LoaderVersions
// returns.
func (f *FakeCore) SetLoaderVersionsErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opts.LoaderVersionsErr = err
}
