package core

import (
	"context"
	"debug/macho"
	"errors"
	"fmt"
	"strings"

	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/java"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/modloader"
	"github.com/SamuelChung2010/MineGo/core/platform"
	"github.com/SamuelChung2010/MineGo/core/settings"
	"github.com/SamuelChung2010/MineGo/core/task"
)

// Legacy LWJGL ships Intel macOS natives. Select the same target for library
// rules, Mojang's mac-os runtime manifest and command construction.
func runtimeRequirement(v *meta.ClientJSON, p platform.Platform) java.Requirement {
	var j meta.JavaVersion
	if v.JavaVersion != nil {
		j = *v.JavaVersion
	}
	req := java.RequirementFor(j.MajorVersion, j.Component, p)
	if p.OS == platform.MacOS && p.Arch == platform.ARM64 && req.Major == 8 {
		req.Platform.Arch = platform.X86_64
		req.Platform.Emulated = true
	}
	return req
}

// noRosetta reports that s runs on an Apple silicon Mac without Rosetta 2.
func (s *service) noRosetta(ctx context.Context) bool {
	return s.platform.OS == platform.MacOS && s.platform.Arch == platform.ARM64 &&
		s.rosettaMissing != nil && s.rosettaMissing(ctx)
}

// errNoRosetta is what the player can act on. Without it the game just fails
// to start.
var errNoRosetta = errors.New("这台 Mac 还没有安装 Rosetta 2，运行 Intel 版 Java 需要它（旧版 Minecraft 只能用 Intel 版 Java）。" +
	"请打开“终端”，运行 softwareupdate --install-rosetta，按提示装好后再试一次。")

// checkRosetta refuses a game that needs an Intel Java, per runtimeRequirement,
// where none can run.
func (s *service) checkRosetta(ctx context.Context, p platform.Platform) error {
	if p.Arch == platform.X86_64 && s.noRosetta(ctx) {
		return errNoRosetta
	}
	return nil
}

// checkManualRosetta refuses an Intel Java chosen in the settings. Probing one
// with incomplete metadata means running it, so then its file header decides.
func (s *service) checkManualRosetta(ctx context.Context, path string) error {
	if path == "" || !s.noRosetta(ctx) {
		return nil
	}
	rt, err := s.javas.Probe(ctx, path)
	if err == nil && rt.Arch == platform.X86_64 || err != nil && intelOnly(path) {
		return errNoRosetta
	}
	return nil
}

// checkLaunchRosetta looks at a Java chosen for version id before the game is
// repaired. It stays silent where Rosetta would not make that Java usable, as
// for Cleanroom; the checks for that say which Java to choose.
func (s *service) checkLaunchRosetta(ctx context.Context, root, id, path string) error {
	if path == "" || !s.noRosetta(ctx) {
		return nil
	}
	repo, err := s.versionRepoForRoot(root)
	if err != nil {
		return err
	}
	// What cannot be resolved is reported by the preparation that follows.
	if v, err := repo.Resolve(ctx, id); err != nil || isCleanroom(v) {
		return ctx.Err()
	}
	return s.checkManualRosetta(ctx, path)
}

// intelOnly reports whether path is a macOS program for Intel alone; a
// universal one is not a thin Mach-O file.
func intelOnly(path string) bool {
	f, err := macho.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	return f.Cpu == macho.CpuAmd64
}

// checkInstallRosetta looks ahead at what installing loader on game will run,
// before anything large is downloaded.
func (s *service) checkInstallRosetta(ctx context.Context, cfg settings.Settings, game string, loader modloader.Kind) error {
	// Cleanroom runs 1.12.2 on a native Java.
	if loader == modloader.Cleanroom || !s.noRosetta(ctx) {
		return nil
	}
	repo, err := s.versionRepoForRoot(cfg.GameRoot)
	if err != nil {
		return err
	}
	v, err := repo.Resolve(ctx, game)
	if err != nil {
		return fmt.Errorf("core: resolve %q: %w", game, err)
	}
	return s.checkRosetta(ctx, runtimeRequirement(v, s.platform).Platform)
}

// Java's Fetch sets its own batch total once. Keep the game's totals and
// completed counters on the same top-level task when that batch begins.
type runtimeProgress struct{ task.Handle }

func (h runtimeProgress) SetTotal(items, bytes int64) { h.AddTotal(items, bytes) }

// laterBatch is the Handle of a step that sets its own totals after earlier
// batches of the same task have finished: SetTotal counts on top of what the
// task has already reached, so ItemsTotal−Items stays the files still to
// fetch and the counters never run past their totals.
type laterBatch struct {
	task.Handle
	items, bytes int64
}

func (h laterBatch) SetTotal(items, bytes int64) {
	h.Handle.SetTotal(h.items+items, h.bytes+bytes)
}

// nextBatch returns h for a step that starts a new batch of work after the
// earlier ones on the top-level task h have finished (see laterBatch).
func (s *service) nextBatch(h task.Handle) task.Handle {
	for _, in := range s.tasks.Snapshot() {
		if in.ID == h.ID() {
			p := in.Progress
			return laterBatch{Handle: h, items: p.Items, bytes: p.Bytes}
		}
	}
	return h
}

func (s *service) ensureJava(h task.Handle, req java.Requirement, path string) (java.Runtime, error) {
	ctx := h.Context()
	h.SetStage("java")
	if req.Platform.Emulated && req.Platform.OS == platform.MacOS {
		h.Log(event.Info, "java", "旧版 Minecraft 的 macOS 原生库需要 x86_64 Java 和 Rosetta。")
	}
	if path != "" {
		rt, err := s.javas.Probe(ctx, path)
		if err != nil {
			return java.Runtime{}, fmt.Errorf("configured Java %q: %w", path, err)
		}
		rt.Source = "user"
		return rt, nil
	}
	// Ensure's internal install mutex cannot be cancelled. Admit only one
	// automatic Ensure at a time, without holding the settings or game lock.
	select {
	case s.javaSlot <- struct{}{}:
		defer func() { <-s.javaSlot }()
	case <-ctx.Done():
		return java.Runtime{}, ctx.Err()
	}
	// Component becomes a managed directory name, even for local version JSON.
	if c := req.Component; c == "." || c == ".." || strings.ContainsAny(c, "/\\:") {
		return java.Runtime{}, fmt.Errorf("invalid Java component %q", c)
	}
	rt, err := s.javas.Ensure(ctx, req, runtimeProgress{h})
	if ctx.Err() != nil {
		return java.Runtime{}, ctx.Err()
	}
	if err != nil {
		return java.Runtime{}, fmt.Errorf("prepare Java %d for %s: %w", req.Major, req.Platform, err)
	}
	return rt, nil
}

const manualJavaAdvice = "请在设置中把 Java 改为自动选择，或指定符合要求的 Java。"

// checkManualJava applies only at launch. Installing with an older JDK
// still lets the user choose a different runtime for the new instance.
func checkManualJava(req java.Requirement, rt java.Runtime) error {
	p := req.Platform
	if rt.Major <= 0 || rt.Arch == "" {
		return nil
	}
	// Some versions ship natives for multiple architectures. Allow Java
	// under Windows emulation or Rosetta without relaxing the minimum major.
	compatible := rt.Arch == p.Arch
	switch p.OS {
	case platform.Windows:
		compatible = compatible ||
			(p.Arch == platform.ARM64 && rt.Arch == platform.X86_64) ||
			((p.Arch == platform.X86_64 || p.Arch == platform.ARM64) && rt.Arch == platform.X86)
	case platform.MacOS:
		compatible = compatible || (req.Major > 8 && p.Arch == platform.ARM64 && rt.Arch == platform.X86_64)
	}
	if rt.Major < req.Major || !compatible {
		return fmt.Errorf("此版本需要 %s Java %d 或更高版本，指定的是 %s Java %d。%s", p.Arch, req.Major, rt.Arch, rt.Major, manualJavaAdvice)
	}
	return nil
}
