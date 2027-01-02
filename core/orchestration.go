package core

import (
	"archive/zip"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/SamuelChung2010/MineGo/core/account"
	"github.com/SamuelChung2010/MineGo/core/content"
	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/install"
	"github.com/SamuelChung2010/MineGo/core/instance"
	"github.com/SamuelChung2010/MineGo/core/internal/fsutil"
	"github.com/SamuelChung2010/MineGo/core/java"
	"github.com/SamuelChung2010/MineGo/core/launch"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/modloader"
	"github.com/SamuelChung2010/MineGo/core/platform"
	"github.com/SamuelChung2010/MineGo/core/settings"
	"github.com/SamuelChung2010/MineGo/core/task"
)

func (s *service) Install(versionID string) task.ID {
	return s.tasks.Start("安装 Minecraft "+versionID, func(h task.Handle) error {
		cfg, err := s.Settings()
		if err != nil {
			return fmt.Errorf("core: install settings: %w", err)
		}
		_, err = s.prepare(h, cfg.GameRoot, versionID, cfg.JavaPath)
		return err
	})
}

func (s *service) Accounts(ctx context.Context) ([]account.Account, error) {
	return s.accounts.List(ctx)
}

func (s *service) BindOffline(ctx context.Context, name, owner string) error {
	return s.accounts.BindOffline(ctx, name, owner)
}

func (s *service) RemoveOffline(ctx context.Context, name, owner string) error {
	return s.accounts.RemoveOffline(ctx, name, owner)
}

func (s *service) LoginMicrosoft(show func(account.DeviceCode)) task.ID {
	return s.tasks.Start("微软登录", func(h task.Handle) error {
		h.SetStage("microsoft")
		id, err := s.accounts.LoginID(h.Context(), show)
		if err != nil {
			return err
		}
		s.bus.Publish(event.Event{Kind: MicrosoftSignedIn, TaskID: string(h.ID()), Message: id})
		return nil
	})
}

func (s *service) RemoveAccount(ctx context.Context, id string) error {
	return s.accounts.Remove(ctx, id)
}

func (s *service) Launch(id string) task.ID {
	return s.tasks.Start("启动 "+id, func(h task.Handle) error {
		ctx := h.Context()
		cfg, err := s.Settings()
		if err != nil {
			return fmt.Errorf("core: launch settings: %w", err)
		}
		in, err := s.instances.Get(ctx, id)
		if errors.Is(err, instance.ErrNotFound) {
			// Allow an installed version to be launched without creating a profile.
			in = instance.Instance{ID: id, Name: id, VersionID: id}
		} else if err != nil {
			return fmt.Errorf("core: load instance %q: %w", id, err)
		}
		checked, err := s.accounts.Player(ctx, cfg.MicrosoftID, cfg.OfflineName)
		if err != nil {
			return err
		}
		dir, err := instance.GameDir(cfg.GameRoot, in)
		if err != nil {
			return fmt.Errorf("core: game directory for %q: %w", id, err)
		}
		path := in.JavaPath
		if path == "" {
			path = cfg.JavaPath
		}
		memory := in.MaxMemoryMB
		if memory <= 0 {
			memory = cfg.MaxMemoryMB
		}
		// An Intel Java may also be chosen for a version with native libraries.
		if err := s.checkLaunchRosetta(ctx, cfg.GameRoot, in.VersionID, path); err != nil {
			return err
		}
		game, err := s.prepare(h, cfg.GameRoot, in.VersionID, path)
		if err != nil {
			return fmt.Errorf("core: prepare instance %q: %w", id, err)
		}
		if path != "" {
			if err := checkManualJava(runtimeRequirement(game.version, s.platform), game.runtime); err != nil {
				return fmt.Errorf("core: Java for %q: %w", id, err)
			}
			// Again, in case the version could not be resolved before.
			if err := s.checkRosetta(ctx, platform.Platform{OS: s.platform.OS, Arch: game.runtime.Arch}); err != nil {
				return err
			}
		}
		// Preparation can take minutes. Recheck removal and expiry right before launch.
		player, err := s.accounts.Player(ctx, cfg.MicrosoftID, cfg.OfflineName)
		if err != nil {
			return err
		}
		if player.Owner != checked.Owner {
			return errors.New("离线名的所属账户刚刚变了，请重新点启动")
		}
		h.SetStage("launch")
		cmd, err := s.commands.Build(game.version, game.platform, launch.Options{
			Root: cfg.GameRoot, GameDir: dir, Account: player, Runtime: game.runtime,
			MaxMemoryMB: memory, ExtraJVMArgs: in.JVMArgs, LauncherName: "MineGo", LauncherVersion: s.launcherVersion,
		})
		if err != nil {
			return fmt.Errorf("core: build command for %q: %w", id, err)
		}
		// The game is playable in English, so this never stops a launch.
		s.instanceMu.Lock()
		wrote, err := defaultChinese(cfg.GameRoot, dir, game.version)
		s.instanceMu.Unlock()
		if err != nil {
			h.Log(event.Warn, "options", "未能把游戏语言默认设为简体中文："+err.Error())
		} else if wrote {
			h.Log(event.Info, "options", "已把游戏语言默认设为简体中文")
		}
		// Only for a crash report, which can do without.
		gameVersion, loader, _ := content.Game(cfg.GameRoot, in.VersionID)
		defer s.sessions.start(dir)()
		// Start publishes game.started before returning. The runner owns the
		// process, drains both pipes and publishes game.exited after this task ends.
		before := recentFiles(cfg.GameRoot, dir, time.Now())
		proc, session, err := s.runner.Start(ctx, cmd, in.Name)
		if err != nil {
			return fmt.Errorf("core: start instance %q: %w", id, err)
		}
		s.sessions.describe(session, gameFacts{
			pid: proc.PID(), root: cfg.GameRoot, dir: dir, version: in.VersionID,
			gameVersion: gameVersion, loader: string(loader), before: before,
			java: game.runtime, memoryMB: memory, token: player.AccessToken,
		})
		return nil
	})
}

type preparedGame struct {
	version  *meta.ClientJSON
	platform platform.Platform
	runtime  java.Runtime
}

// Pin the exact metadata used by the installer for the rest of this task.
// Normally Resolve runs under the installer's root lock. On Apple Silicon
// we also need it before planning, to choose the architecture of the natives.
type taskVersion struct {
	meta.Repository
	version *meta.ClientJSON
}

func (r *taskVersion) Resolve(ctx context.Context, id string) (*meta.ClientJSON, error) {
	if r.version != nil && r.version.ID == id {
		return r.version, ctx.Err()
	}
	v, err := r.Repository.Resolve(ctx, id)
	if err == nil {
		r.version = v
	}
	return v, err
}

// Both operations run the installer's quick diff. Its shared engine verifies
// cached files, repairs missing ones and joins all transfers before returning.
func (s *service) prepare(h task.Handle, root, id, path string) (preparedGame, error) {
	ctx := h.Context()
	game, err := s.installBase(h, root, id, nil)
	if err != nil {
		return preparedGame{}, err
	}
	game.runtime, err = s.gameJava(h, game.version, path)
	if err != nil {
		return preparedGame{}, fmt.Errorf("core: Java for %q: %w", id, err)
	}
	return game, ctx.Err()
}

func isCleanroom(v *meta.ClientJSON) bool {
	return v.MainClass == "top.outlands.foundation.boot.Foundation" && v.InheritsFrom == "1.12.2"
}

// Manual Java selection normally overrides the manifest. Cleanroom requires
// at least the declared major and the architecture of its native libraries.
func (s *service) gameJava(h task.Handle, v *meta.ClientJSON, path string) (java.Runtime, error) {
	req := runtimeRequirement(v, s.platform)
	if path != "" && isCleanroom(v) {
		return s.manualCleanroomJava(h, req, path)
	}
	return s.ensureJava(h, req, path)
}

func (s *service) manualCleanroomJava(h task.Handle, req java.Requirement, path string) (java.Runtime, error) {
	const advice = manualJavaAdvice
	rt, err := s.ensureJava(h, req, path)
	if err != nil {
		return java.Runtime{}, fmt.Errorf("%w。%s", err, advice)
	}
	if rt.Major < req.Major || rt.Arch != req.Platform.Arch {
		return java.Runtime{}, fmt.Errorf("Cleanroom 需要 %s Java %d 或更高版本，指定的是 %s Java %d。%s", req.Platform.Arch, req.Major, rt.Arch, rt.Major, advice)
	}
	return rt, nil
}

func (s *service) installBase(h task.Handle, root, id string, layer *install.Layer) (preparedGame, error) {
	if _, err := instance.VersionDir(root, id); err != nil {
		return preparedGame{}, fmt.Errorf("core: version directory: %w", err)
	}
	repo, err := s.versionRepoForRoot(root)
	if err != nil {
		return preparedGame{}, fmt.Errorf("core: version repository: %w", err)
	}
	bound := &taskVersion{Repository: repo}
	ctx := context.WithValue(h.Context(), repoContextKey{}, bound)
	p := s.platform
	if p.OS == platform.MacOS && p.Arch == platform.ARM64 {
		h.SetStage("resolve")
		v, err := bound.Resolve(ctx, id)
		if err != nil {
			return preparedGame{}, fmt.Errorf("core: resolve %q: %w", id, err)
		}
		p = runtimeRequirement(v, p).Platform
		// Object before downloading the game, not when it fails to start.
		// installVersion has checked what runs with a layer.
		if layer == nil {
			if err := s.checkRosetta(ctx, p); err != nil {
				return preparedGame{}, err
			}
		}
	}
	if err := s.installer.Install(ctx, install.Request{Root: root, VersionID: id, Platform: p, Layer: layer}, h); err != nil {
		if ctx.Err() != nil {
			return preparedGame{}, ctx.Err()
		}
		return preparedGame{}, fmt.Errorf("core: install %q: %w", id, err)
	}
	return preparedGame{version: bound.version, platform: p}, ctx.Err()
}

func (s *service) installGame(h task.Handle, req InstallRequest) error {
	ctx := h.Context()
	cfg, err := s.Settings()
	if err != nil {
		return fmt.Errorf("core: install settings: %w", err)
	}
	id := modloader.VersionID(req.GameVersion, modloader.Version{Loader: req.Loader, Version: req.LoaderVersion})
	if err := s.installVersion(h, cfg, req.GameVersion, req.Loader, req.LoaderVersion, id); err != nil {
		return err
	}
	return s.ensureInstance(ctx, id, req.InstanceName)
}

// installVersion installs game with loader under the version ID id: the
// game version itself for plain vanilla, otherwise a version inheriting from
// game. A modpack passes its own id; a vanilla modpack gets a child version
// with no loader files.
func (s *service) installVersion(h task.Handle, cfg settings.Settings, game string, loader modloader.Kind, loaderVersion, id string) error {
	if _, err := instance.VersionDir(cfg.GameRoot, id); err != nil {
		return err
	}
	if loader == modloader.Vanilla && loaderVersion != "" {
		return errors.New("core: vanilla has no loader version")
	}
	if loader == modloader.Vanilla && id == game {
		_, err := s.prepare(h, cfg.GameRoot, game, cfg.JavaPath)
		return err
	}
	if err := s.checkInstallRosetta(h.Context(), cfg, game, loader); err != nil {
		return err
	}
	if loader == modloader.Vanilla {
		data, err := json.Marshal(map[string]string{"id": id, "inheritsFrom": game, "type": "release"})
		if err != nil {
			return err
		}
		layer := &install.Layer{VersionID: id, Prepare: func(context.Context, *meta.ClientJSON) (*install.LayerPlan, error) {
			return &install.LayerPlan{VersionJSON: data}, nil
		}}
		_, err = s.installBase(h, cfg.GameRoot, game, layer)
		return err
	}
	provider := s.providers[loader]
	if provider == nil {
		return fmt.Errorf("core: unavailable loader %q", loader)
	}
	// Reject incompatible overrides before downloading the game. The
	// installed profile can require a higher major, so gameJava checks again.
	if loader == modloader.Cleanroom && cfg.JavaPath != "" {
		if _, err := s.manualCleanroomJava(h, java.RequirementFor(25, "", s.platform), cfg.JavaPath); err != nil {
			return err
		}
	}
	req := struct {
		GameVersion, LoaderVersion string
		Loader                     modloader.Kind
	}{game, loaderVersion, loader}
	temp, err := os.MkdirTemp("", "minego-loader-*")
	if err != nil {
		return fmt.Errorf("core: create loader workspace: %w", err)
	}
	defer os.RemoveAll(temp)
	layer := &install.Layer{VersionID: id, TempDir: temp}
	layer.Prepare = func(ctx context.Context, parent *meta.ClientJSON) (*install.LayerPlan, error) {
		h.SetStage("loader-plan")
		// Older Forge installers can have no processor steps. Ensure the
		// launcher profile under the root lock for both installer formats.
		if req.Loader == modloader.Forge || req.Loader == modloader.NeoForge {
			if err := instance.EnsureLauncherProfiles(cfg.GameRoot); err != nil {
				return nil, fmt.Errorf("core: prepare launcher profiles: %w", err)
			}
		}
		result, err := provider.Plan(ctx, modloader.PlanRequest{Root: cfg.GameRoot, GameVersion: req.GameVersion, LoaderVersion: req.LoaderVersion, VersionID: id, TempDir: temp})
		if err != nil {
			return nil, fmt.Errorf("core: plan %s: %w", id, err)
		}
		if result == nil || result.VersionID != id {
			return nil, fmt.Errorf("core: loader returned wrong version for %q", id)
		}
		plan := &install.LayerPlan{VersionJSON: result.VersionJSON, Files: result.Files}
		if loader == modloader.Cleanroom {
			var child meta.ClientJSON
			if err := json.Unmarshal(result.VersionJSON, &child); err != nil {
				return nil, fmt.Errorf("core: decode Cleanroom profile: %w", err)
			}
			target := runtimeRequirement(&child, s.platform).Platform
			plan.Platform = &target
		}
		if len(result.Processors) > 0 {
			plan.Generated = make(map[string]string)
			for _, step := range result.Processors {
				for path, hash := range step.Outputs {
					plan.Generated[path] = hash
				}
			}
			plan.Process = func(ctx context.Context) error {
				req := runtimeRequirement(parent, s.platform)
				canRun := func() error { return s.checkManualRosetta(ctx, cfg.JavaPath) }
				rt, err := s.ensureJava(h, req, cfg.JavaPath)
				if err != nil {
					return cmp.Or(canRun(), err)
				}
				return runLoaderProcessors(h, rt.Java, cfg.GameRoot, temp, req.Platform, result.Processors, canRun)
			}
		}
		return plan, nil
	}
	installed, err := s.installBase(h, cfg.GameRoot, req.GameVersion, layer)
	if err == nil && loader == modloader.Cleanroom {
		// The layer has no processors. Prepare Java after releasing the root
		// lock, before creating the instance. A retry reuses verified files.
		_, err = s.gameJava(h, installed.version, cfg.JavaPath)
	}
	return err
}

func (s *service) ensureInstance(ctx context.Context, id, name string) error {
	s.instanceMu.Lock()
	defer s.instanceMu.Unlock()
	instances, err := s.instances.List(ctx)
	if err != nil {
		return err
	}
	used := make(map[string]bool, len(instances))
	for _, in := range instances {
		if in.VersionID == id {
			return nil
		}
		used[in.ID] = true
	}
	key := id
	for n := 2; used[key]; n++ {
		key = fmt.Sprintf("%s-%d", id, n)
	}
	return s.instances.Save(ctx, instance.Instance{ID: key, Name: cmp.Or(name, id), VersionID: id, Isolated: true})
}

// safeGameTarget rejects links below a trusted root before handing an
// absolute filename to APIs that operate outside an os.Root.
func safeGameTarget(root, path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return fmt.Errorf("core: expected clean absolute processor path %q", path)
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || !filepath.IsLocal(rel) || strings.Contains(rel, ":") {
		return fmt.Errorf("core: invalid install path %q", path)
	}
	for p := filepath.Join(root, rel); p != filepath.Clean(root); p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("core: symlink in install path %q", p)
		}
	}
	return nil
}

type processorLog struct{ h task.Handle }

func (l processorLog) Publish(e event.Event) {
	if e.Kind == event.GameLog && e.Log != nil {
		l.h.Log(e.Log.Level, "loader-processor", e.Log.Text)
	}
}

// runLoaderProcessors runs the steps whose outputs are not in place yet. It asks
// canRun first, and only then: reinstalling a loader may have nothing to run.
func runLoaderProcessors(h task.Handle, javaPath, root, temp string, p platform.Platform, steps []modloader.Processor, canRun func() error) error {
	ctx := h.Context()
	h.SetStage("loader-processors")
	runner := launch.NewRunner(processorLog{h}, launch.RunnerOptions{})
	for _, step := range steps {
		if err := ctx.Err(); err != nil {
			return err
		}
		classpath := append([]string{step.Jar}, step.Classpath...)
		for _, path := range classpath {
			if safeGameTarget(root, path) != nil && safeGameTarget(temp, path) != nil {
				return fmt.Errorf("core: invalid processor input %q", path)
			}
		}
		for path, digest := range step.Outputs {
			if safeGameTarget(root, path) != nil && safeGameTarget(temp, path) != nil {
				return fmt.Errorf("core: invalid processor output %q", path)
			}
			if len(digest) != 40 || strings.Trim(digest, "0123456789abcdefABCDEF") != "" {
				return fmt.Errorf("core: invalid processor SHA-1 for %q", path)
			}
		}
		mismatch, err := processorMismatch(ctx, step.Outputs)
		if err != nil {
			return err
		}
		if len(step.Outputs) > 0 && mismatch == "" {
			continue
		}
		main, err := processorMain(step.Jar)
		if err != nil {
			return fmt.Errorf("core: main class of %q: %w", step.Jar, err)
		}
		if err := canRun(); err != nil {
			return err
		}
		cp := strings.Join(classpath, p.ClasspathSeparator())
		args := append([]string{"-Djava.io.tmpdir=" + temp, "-cp", cp, main}, step.Args...)
		proc, _, err := runner.Start(ctx, &launch.Command{Path: javaPath, Dir: temp, Args: args}, filepath.Base(step.Jar))
		if err != nil {
			return fmt.Errorf("core: start processor: %w", err)
		}
		stop := context.AfterFunc(ctx, func() { _ = proc.Kill() })
		err = proc.Wait()
		stop()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return fmt.Errorf("core: run processor %q: %w", step.Jar, err)
		}
		if len(step.Outputs) > 0 {
			mismatch, err = processorMismatch(ctx, step.Outputs)
			if err != nil {
				return err
			}
			if mismatch != "" {
				return fmt.Errorf("core: processor %q did not produce the expected file %q (missing or SHA-1 mismatch)", step.Jar, mismatch)
			}
		}
	}
	return ctx.Err()
}

func processorMismatch(ctx context.Context, outputs map[string]string) (string, error) {
	for path, want := range outputs {
		digests, err := fsutil.HashFile(ctx, path)
		if errors.Is(err, os.ErrNotExist) {
			return path, nil
		}
		if err != nil {
			return "", err
		}
		if !strings.EqualFold(digests.SHA1, want) {
			return path, nil
		}
	}
	return "", nil
}

func processorMain(path string) (string, error) {
	z, err := zip.OpenReader(path)
	if err != nil {
		return "", err
	}
	defer z.Close()
	f, err := z.Open("META-INF/MANIFEST.MF")
	if err != nil {
		return "", err
	}
	defer f.Close()
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return "", err
	}
	if len(raw) > limit {
		return "", errors.New("oversized processor manifest")
	}
	// Manifest continuation lines start with a single space. Main-Class
	// belongs to the main attributes section, before the first blank line.
	main, _, _ := strings.Cut(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n\n")
	for line := range strings.SplitSeq(strings.ReplaceAll(main, "\n ", ""), "\n") {
		key, value, ok := strings.Cut(line, ": ")
		if ok && strings.EqualFold(key, "Main-Class") && value != "" && !strings.HasPrefix(value, "-") && !strings.ContainsAny(value, " /\\\r\t\x00") {
			return value, nil
		}
	}
	return "", errors.New("manifest has no valid Main-Class")
}

func (s *service) SkinProfile(ctx context.Context, id string) (account.SkinProfile, error) {
	return s.accounts.SkinProfile(ctx, id)
}

func (s *service) SkinAvatar(ctx context.Context, url string) (*image.RGBA, error) {
	return s.accounts.SkinAvatar(ctx, url)
}

func (s *service) UploadSkin(ctx context.Context, id, path, variant string) error {
	return s.accounts.UploadSkin(ctx, id, path, variant)
}

func (s *service) ResetSkin(ctx context.Context, id string) error {
	return s.accounts.ResetSkin(ctx, id)
}

func (s *service) SetCape(ctx context.Context, id, capeID string) error {
	return s.accounts.SetCape(ctx, id, capeID)
}
