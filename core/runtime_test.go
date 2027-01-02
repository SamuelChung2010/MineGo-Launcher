package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/instance"
	"github.com/SamuelChung2010/MineGo/core/java"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/modloader"
	"github.com/SamuelChung2010/MineGo/core/netx"
	"github.com/SamuelChung2010/MineGo/core/platform"
	"github.com/SamuelChung2010/MineGo/core/settings"
	"github.com/SamuelChung2010/MineGo/core/task"
)

func TestRuntimeRequirement(t *testing.T) {
	for _, os := range []platform.OS{platform.MacOS, platform.Windows, platform.Linux} {
		for _, arch := range []platform.Arch{platform.X86_64, platform.ARM64} {
			p := platform.Platform{OS: os, Arch: arch}
			want := p
			if os == platform.MacOS && arch == platform.ARM64 {
				want.Arch = platform.X86_64
				want.Emulated = true
			}
			for _, v := range []*meta.JavaVersion{nil, {MajorVersion: 8, Component: "jre-legacy"}} {
				got := runtimeRequirement(&meta.ClientJSON{JavaVersion: v}, p)
				if got.Platform != want || got.Major != 8 || got.Component != "jre-legacy" {
					t.Errorf("legacy on %v: %+v", p, got)
				}
			}
			got := runtimeRequirement(&meta.ClientJSON{JavaVersion: &meta.JavaVersion{MajorVersion: 21, Component: "java-runtime-delta"}}, p)
			if got.Platform != p || got.Major != 21 || got.Component != "java-runtime-delta" {
				t.Errorf("modern on %v: %+v", p, got)
			}
		}
	}
}

// Simulate another automatic Ensure holding the slot. Both public entry
// points must return from cancellation while that installation is still busy.
func TestIntegrationCancelQueuedJava(t *testing.T) {
	e := newE2E(t)
	cfg := settings.Defaults()
	cfg.GameRoot = e.root
	cfg.OfflineName = e.player
	if err := e.s.SaveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	e.s.javaSlot <- struct{}{}
	defer func() { <-e.s.javaSlot }()
	for _, op := range []struct {
		name  string
		start func(string) task.ID
	}{
		{"install", e.s.Install}, {"launch", e.s.Launch},
	} {
		t.Run(op.name, func(t *testing.T) {
			id := op.start(e.w.release.ID)
			defer e.s.Cancel(id)
			e.rec.waitFor(t, "top-level Java stage", func(ev event.Event) bool {
				return ev.TaskID == string(id) && ev.Kind == event.TaskProgress && ev.Stage == "java"
			})
			if !e.s.Cancel(id) {
				t.Fatal("task ended before cancellation")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := e.s.tasks.Wait(ctx, id); !errors.Is(err, context.Canceled) {
				t.Fatalf("waiting for Java: %v", err)
			}
			if info := findTask(t, e.s, id); info.State != task.Cancelled {
				t.Fatalf("task: %+v", info)
			}
		})
	}
}

func TestRuntimeProgressAccumulates(t *testing.T) {
	s := newTestService(t)
	id := s.tasks.Start("game and Java", func(h task.Handle) error {
		h.SetTotal(2, 100)
		h.Add(2, 100)
		j := runtimeProgress{h}
		j.SetTotal(1, 50)
		j.Add(1, 50)
		return nil
	})
	if err := s.tasks.Wait(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	p := findTask(t, s, id).Progress
	if p.Items != 3 || p.ItemsTotal != 3 || p.Bytes != 150 || p.BytesTotal != 150 {
		t.Fatalf("top-level progress: %+v", p)
	}
}

func TestManualJavaRequirement(t *testing.T) {
	win64 := platform.Platform{OS: platform.Windows, Arch: platform.X86_64}
	winARM := platform.Platform{OS: platform.Windows, Arch: platform.ARM64}
	macARM := platform.Platform{OS: platform.MacOS, Arch: platform.ARM64}
	linuxARM := platform.Platform{OS: platform.Linux, Arch: platform.ARM64}
	linux64 := platform.Platform{OS: platform.Linux, Arch: platform.X86_64}
	for _, tc := range []struct {
		name            string
		host            platform.Platform
		required, major int
		arch            platform.Arch
		reject          bool
	}{
		{"legacy Intel", macARM, 8, 8, platform.X86_64, false},
		{"legacy ARM", macARM, 8, 8, platform.ARM64, true},
		{"higher", macARM, 8, 17, platform.X86_64, false},
		{"legacy ARM higher", macARM, 8, 17, platform.ARM64, true},
		{"unknown major", macARM, 8, 0, platform.ARM64, false},
		{"unknown arch", macARM, 8, 8, "", false},
		{"Windows x64 emulation", winARM, 8, 8, platform.X86_64, false},
		{"emulation still needs Java 8", winARM, 8, 7, platform.X86_64, true},
		{"Windows ARM64 x64", winARM, 17, 17, platform.X86_64, false},
		{"Windows ARM64 x86", winARM, 17, 17, platform.X86, false},
		{"Windows x64 x86", win64, 17, 17, platform.X86, false},
		{"Windows x64 ARM64", win64, 17, 17, platform.ARM64, true},
		{"Windows ARM64 old x64", winARM, 17, 8, platform.X86_64, true},
		{"Windows ARM64 old x86", winARM, 17, 8, platform.X86, true},
		{"Windows x64 old x86", win64, 17, 8, platform.X86, true},
		{"macOS Intel", macARM, 17, 17, platform.X86_64, false},
		{"macOS native", macARM, 17, 17, platform.ARM64, false},
		{"macOS old Intel", macARM, 17, 8, platform.X86_64, true},
		{"macOS x86", macARM, 17, 17, platform.X86, true},
		{"Linux ARM", linuxARM, 8, 8, platform.X86_64, true},
		{"Linux ARM64 x64", linuxARM, 17, 17, platform.X86_64, true},
		{"Linux x64 ARM64", linux64, 17, 17, platform.ARM64, true},
		{"Linux x64 x86", linux64, 17, 17, platform.X86, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := &meta.ClientJSON{JavaVersion: &meta.JavaVersion{MajorVersion: tc.required}}
			err := checkManualJava(runtimeRequirement(v, tc.host), java.Runtime{Major: tc.major, Arch: tc.arch})
			if (err != nil) != tc.reject {
				t.Errorf("checkManualJava: %v, want rejection %t", err, tc.reject)
			}
		})
	}
}

// Without Rosetta 2 an Apple silicon Mac is told what to install, before
// anything is downloaded. Nothing else is held up.
func TestIntegrationRosettaMissing(t *testing.T) {
	e := newE2E(t)
	e.settings(t)
	missing := true
	e.s.rosettaMissing = func(context.Context) bool { return missing }
	e.s.platform = platform.Platform{OS: platform.MacOS, Arch: platform.ARM64}
	putGameFile(t, e.root, "versions/1.12.2/1.12.2.json", `{"id":"1.12.2","mainClass":"Main","javaVersion":{"majorVersion":8}}`)
	const hint = "softwareupdate --install-rosetta"
	check := func(name string, id task.ID, refused bool) {
		t.Helper()
		err := e.s.tasks.Wait(t.Context(), id)
		if got := err != nil && strings.Contains(err.Error(), hint); got != refused {
			t.Errorf("%s: %v, want refusal %t", name, err, refused)
		}
	}
	forge := InstallRequest{GameVersion: "1.12.2", Loader: modloader.Forge, LoaderVersion: "14.23.5.2864"}
	before := e.w.requestsTotal()
	check("install", e.s.Install("1.12.2"), true)
	check("install Forge", e.s.InstallGame(forge), true)
	check("launch", e.s.Launch("1.12.2"), true)
	if n := e.w.requestsTotal() - before; n != 0 {
		t.Errorf("%d requests before the refusal", n)
	}
	cleanroom := forge
	cleanroom.Loader, cleanroom.LoaderVersion = modloader.Cleanroom, "0.7.21-alpha"
	check("install Cleanroom", e.s.InstallGame(cleanroom), false)

	// A current version is native, unless the player picks an Intel Java.
	dir := t.TempDir()
	putGameFile(t, dir, "release", "JAVA_VERSION=\"21.0.1\"\nOS_ARCH=\"x86_64\"\n")
	putGameFile(t, dir, "bin/java", "fixture")
	in := instance.Instance{ID: "intel", Name: "Intel", VersionID: e.w.release.ID, JavaPath: filepath.Join(dir, "bin/java")}
	if err := e.s.SaveInstance(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	// The early check cannot tell while the version list is unavailable.
	e.w.failNext(t, meta.DefaultManifestURL, 1)
	e.w.failNext(t, netx.BMCLAPI.Candidates(meta.DefaultManifestURL)[0], 1)
	check("launch after a failed lookup", e.s.Launch(in.ID), true)
	before = e.w.requestsTotal()
	check("launch with Intel Java", e.s.Launch(in.ID), true)
	// A Java without metadata is judged by its file, as it cannot be run.
	putGameFile(t, dir, "bare/bin/java", "\xcf\xfa\xed\xfe\x07\x00\x00\x01\x03\x00\x00\x00\x02\x00\x00\x00"+strings.Repeat("\x00", 16))
	bare := in
	bare.ID, bare.JavaPath = "bare", filepath.Join(dir, "bare/bin/java")
	if err := e.s.SaveInstance(t.Context(), bare); err != nil {
		t.Fatal(err)
	}
	check("launch with bare Intel Java", e.s.Launch(bare.ID), true)
	if n := e.w.requestsTotal() - before; n > 2 { // The manifest and version JSON.
		t.Errorf("%d requests before refusing to launch", n)
	}
	// Forge's installer may run programs on the chosen Java.
	cfg, err := e.s.Settings()
	if err != nil {
		t.Fatal(err)
	}
	cfg.JavaPath = in.JavaPath
	if err := e.s.SaveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	plan := &modloader.Result{VersionJSON: []byte(`{"id":"` + e.w.release.ID + `-forge-1","inheritsFrom":"` + e.w.release.ID + `"}`)}
	e.s.providers[modloader.Forge] = fixedPlan{plan}
	modern := InstallRequest{GameVersion: e.w.release.ID, Loader: modloader.Forge, LoaderVersion: "1"}
	if err := e.s.tasks.Wait(t.Context(), e.s.InstallGame(modern)); err != nil {
		t.Errorf("install Forge that runs nothing: %v", err)
	}
	// Reinstalling finds the outputs of its programs in place.
	ready, jar := filepath.Join(e.root, "libraries/ready"), filepath.Join(e.root, "libraries/run.jar")
	putGameFile(t, e.root, "libraries/ready", "ready")
	putGameFile(t, e.root, "libraries/run.jar", string(zipBytes(t, map[string]string{"META-INF/MANIFEST.MF": "Main-Class: test.Main\r\n\r\n"})))
	plan.Processors = []modloader.Processor{{Jar: jar, Outputs: map[string]string{ready: sha1Hex([]byte("ready"))}}}
	if err := e.s.tasks.Wait(t.Context(), e.s.InstallGame(modern)); err != nil {
		t.Errorf("reinstall Forge: %v", err)
	}
	marker := filepath.Join(e.root, "versions", e.w.release.ID+"-forge-1", ".incomplete")
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("marker after reinstalling: %v", err)
	}
	plan.Processors = append(plan.Processors, modloader.Processor{Jar: jar})
	check("install Forge with Intel Java", e.s.InstallGame(modern), true)
	before = e.w.requestsTotal()
	cfg.JavaPath = ""
	if err := e.s.SaveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	pack := writeFile(t, filepath.Join(dir, "old.mrpack"), mrpack(t, "Old", "1.12.2", nil, []any{mrEntry("mods/a.jar", "https://cdn.modrinth.com/a.jar", []byte("a"), "required")}, nil))
	check("install modpack", e.s.InstallModpack(ModpackRequest{Path: pack}), true)
	if n := e.w.requestsTotal() - before; n != 0 {
		t.Errorf("%d requests before the refusal", n)
	}
	missing = false
	check("with Rosetta", e.s.Launch("1.12.2"), false)
	missing, e.s.platform.Arch = true, platform.X86_64
	check("Intel Mac", e.s.Launch("1.12.2"), false)
}

type fixedPlan struct{ result *modloader.Result }

func (fixedPlan) Kind() modloader.Kind { return modloader.Forge }
func (fixedPlan) Versions(context.Context, string) ([]modloader.Version, error) {
	return nil, nil
}
func (p fixedPlan) Plan(_ context.Context, req modloader.PlanRequest) (*modloader.Result, error) {
	r := *p.result
	r.VersionID = req.VersionID
	return &r, nil
}

// The checks pass, rather than fail with another message, wherever the game
// can run.
func TestRosettaChecksPass(t *testing.T) {
	s, root, _ := uninstallFixture(t)
	putGameFile(t, root, "versions/1.12.2/1.12.2.json", `{"id":"1.12.2","javaVersion":{"majorVersion":8}}`)
	putGameFile(t, root, "versions/1.21/1.21.json", `{"id":"1.21","javaVersion":{"majorVersion":21}}`)
	putGameFile(t, root, "versions/room/room.json", `{"id":"room","inheritsFrom":"1.12.2","mainClass":"top.outlands.foundation.boot.Foundation","javaVersion":{"majorVersion":25}}`)
	mac := platform.Platform{OS: platform.MacOS, Arch: platform.ARM64}
	intelMac := platform.Platform{OS: platform.MacOS, Arch: platform.X86_64}
	winARM := platform.Platform{OS: platform.Windows, Arch: platform.ARM64}
	java := func(arch platform.Arch) string {
		dir := t.TempDir()
		putGameFile(t, dir, "release", "JAVA_VERSION=\"25.0.1\"\nOS_ARCH=\""+string(arch)+"\"\n")
		putGameFile(t, dir, "bin/java", "fixture")
		return filepath.Join(dir, "bin/java")
	}
	intel, native := java(platform.X86_64), java(platform.ARM64)
	for _, tc := range []struct {
		name          string
		host          platform.Platform
		missing       bool
		game, version string
		loader        modloader.Kind
		path          string
		refused       bool
	}{
		{"old game", mac, true, "1.12.2", "1.12.2", modloader.Forge, "", true},
		{"old game with Rosetta", mac, false, "1.12.2", "1.12.2", modloader.Forge, intel, false},
		{"old game on Intel", intelMac, true, "1.12.2", "1.12.2", modloader.Forge, intel, false},
		{"old game on Windows ARM", winARM, true, "1.12.2", "1.12.2", modloader.Forge, intel, false},
		{"Cleanroom", mac, true, "1.12.2", "room", modloader.Cleanroom, native, false},
		{"Cleanroom with Intel Java", mac, true, "1.12.2", "room", modloader.Cleanroom, intel, false},
		{"new game", mac, true, "1.21", "1.21", modloader.Fabric, "", false},
		{"new game with native Java", mac, true, "1.21", "1.21", modloader.Fabric, native, false},
		{"new game with Intel Java", mac, true, "1.21", "1.21", modloader.Fabric, intel, true},
	} {
		s.platform, s.rosettaMissing = tc.host, func(context.Context) bool { return tc.missing }
		err := errors.Join(
			s.checkInstallRosetta(t.Context(), settings.Settings{GameRoot: root}, tc.game, tc.loader),
			s.checkLaunchRosetta(t.Context(), root, tc.version, tc.path))
		if tc.refused != errors.Is(err, errNoRosetta) || !tc.refused && err != nil {
			t.Errorf("%s: %v, want refusal %t", tc.name, err, tc.refused)
		}
	}
}
