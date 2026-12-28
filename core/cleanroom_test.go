package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/SamuelChung2010/MineGo/core/account"
	"github.com/SamuelChung2010/MineGo/core/java"
	"github.com/SamuelChung2010/MineGo/core/launch"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/modloader"
	"github.com/SamuelChung2010/MineGo/core/platform"
	"github.com/SamuelChung2010/MineGo/core/task"
)

func TestIntegrationCleanroomInstallAndRepair(t *testing.T) {
	type nativeTarget struct {
		p      platform.Platform
		native string
	}
	targets := []nativeTarget{
		{platform.Platform{OS: platform.MacOS, Arch: platform.ARM64}, "natives-macos-arm64"},
		{platform.Platform{OS: platform.Windows, Arch: platform.X86_64}, "natives-windows"},
		{platform.Platform{OS: platform.Linux, Arch: platform.X86_64}, "natives-linux"},
	}
	// Reuse the Linux installer fixture for an independent automatic Java retry.
	for i, target := range append(slices.Clone(targets), targets[2]) {
		automatic := i == len(targets)
		name := target.p.String()
		if automatic {
			name = "automatic"
		}
		t.Run(name, func(t *testing.T) {
			e := newE2E(t)
			e.settings(t)
			e.s.platform = target.p
			const base = "1.12.2"
			const version = "0.7.21-alpha"
			const id = base + "-cleanroom-" + version
			const main = "top.outlands.foundation.boot.Foundation"
			ctx := t.Context()
			client := e.w.release.Client
			idx := e.w.add(t, "assets/indexes/test.json", "https://piston-meta.mojang.com/test.json", []byte(`{"objects":{}}`))
			parent := meta.ClientJSON{ID: base, MainClass: "vanilla.Main", Assets: "test", JavaVersion: &meta.JavaVersion{MajorVersion: 8},
				Downloads:  map[string]meta.Download{"client": {SHA1: client.SHA1, Size: client.Size, URL: client.URL}},
				AssetIndex: &meta.AssetIndex{ID: "test", SHA1: idx.SHA1, Size: idx.Size, URL: idx.URL}}
			const universalName = "com.cleanroommc:cleanroom:" + version + ":universal"
			lib := func(name string, data []byte) meta.Library {
				path, err := meta.MavenPath(name)
				if err != nil {
					t.Fatal(err)
				}
				repo := "https://libraries.minecraft.net/"
				if name == universalName {
					repo = "https://repo.cleanroommc.com/releases/"
				}
				f := e.w.add(t, "libraries/"+path, repo+path, data)
				return meta.Library{Name: name, Downloads: &meta.LibraryDownloads{Artifact: &meta.LibraryArtifact{Path: path, URL: f.URL, Size: f.Size, SHA1: f.SHA1}}}
			}
			for _, name := range []string{"org.lwjgl.lwjgl:lwjgl:2.9.4", "org.lwjgl.lwjgl:lwjgl_util:2.9.4", "org.lwjgl.lwjgl:lwjgl-platform:2.9.4", "oshi-project:oshi-core:1.1", "net.java.dev.jna:platform:3.4", "com.ibm.icu:icu4j-core-mojang:51", "old:extra-a:1", "old:extra-b:1"} {
				parent.Libraries = append(parent.Libraries, lib(name, []byte(name)))
			}
			raw, err := json.Marshal(parent)
			if err != nil {
				t.Fatal(err)
			}
			putGameFile(t, e.root, "versions/1.12.2/1.12.2.json", string(raw))

			universal := []byte("test universal")
			u := lib(universalName, universal)
			universalURL := u.Downloads.Artifact.URL
			u.Downloads.Artifact.URL = ""
			const lwjgl = "org.lwjgl:lwjgl:3.4.3"
			child := meta.ClientJSON{MainClass: main, MinecraftArguments: "--version ${version_name}",
				JavaVersion: &meta.JavaVersion{MajorVersion: 25, Component: "java-runtime-epsilon"},
				Libraries:   []meta.Library{u, lib(lwjgl, []byte("LWJGL 3"))}}
			var selected string
			for _, n := range append(slices.Clone(targets), nativeTarget{platform.Platform{OS: platform.MacOS, Arch: platform.X86_64}, "natives-macos"}) {
				a := lib(lwjgl+":"+n.native, zipBytes(t, map[string]string{"test.native": n.native})).Downloads.Artifact
				if n.p == target.p {
					selected = a.Path
				}
				a.Path = ""
				child.Libraries = append(child.Libraries, meta.Library{Name: lwjgl, Natives: map[string]string{string(n.p.OS): n.native},
					Rules:     []meta.Rule{{Action: "allow", OS: &meta.OSRule{Name: string(n.p.OS), Arch: string(n.p.Arch)}}},
					Downloads: &meta.LibraryDownloads{Classifiers: map[string]meta.LibraryArtifact{n.native: *a}}})
			}
			raw, err = json.Marshal(child)
			if err != nil {
				t.Fatal(err)
			}
			jar := zipBytes(t, map[string]string{"install_profile.json": `{"minecraft":"1.12.2"}`, "version.json": string(raw), "maven/" + u.Downloads.Artifact.Path: string(universal)})
			const url = "https://repo.cleanroommc.com/releases/com/cleanroommc/cleanroom/" + version + "/cleanroom-" + version + "-installer.jar"
			e.w.add(t, "installer.jar", url, jar)
			e.w.add(t, "installer.jar.sha1", url+".sha1", []byte(sha1Hex(jar)))

			req := InstallRequest{GameVersion: base, Loader: modloader.Cleanroom, LoaderVersion: version}
			install := func() error { return e.s.tasks.Wait(ctx, e.s.InstallGame(req)) }
			if automatic {
				cfg, err := e.s.Settings()
				if err != nil {
					t.Fatal(err)
				}
				cfg.JavaPath = ""
				if err := e.s.SaveSettings(cfg); err != nil {
					t.Fatal(err)
				}
				provider := &retryCleanroomJava{}
				e.s.javas, err = java.NewManager(java.Config{Platform: target.p, ManagedDir: t.TempDir(), FS: emptyJavaFS{fstest.MapFS{}}, Getenv: func(string) string { return "" }, Providers: []java.Provider{provider}})
				if err != nil {
					t.Fatal(err)
				}
				if err := install(); err == nil || !strings.Contains(err.Error(), "fixture unavailable") {
					t.Fatalf("automatic Java failure: %v", err)
				}
				if instances, err := e.s.Instances(ctx); err != nil || len(instances) != 0 {
					t.Fatalf("after failure: %v %v", instances, err)
				}
				if err := install(); err != nil {
					t.Fatal(err)
				}
				if instances, err := e.s.Instances(ctx); err != nil || len(instances) != 1 || instances[0].VersionID != id || provider.calls != 2 {
					t.Fatalf("after retry (%d calls): %v %v", provider.calls, instances, err)
				}
				return
			}
			const advice = "请在设置中把 Java 改为自动选择，或指定符合要求的 Java。"
			if err := install(); err == nil || !strings.Contains(err.Error(), "Java 25") || !strings.Contains(err.Error(), advice) {
				t.Fatalf("low Java: %v", err)
			}
			if n := e.w.requestsTotal(); n != 0 {
				t.Fatalf("low Java triggered %d requests before rejection", n)
			}
			if instances, err := e.s.Instances(ctx); err != nil || len(instances) != 0 {
				t.Fatalf("after Java failure: %v %v", instances, err)
			}
			cfg, err := e.s.Settings()
			if err != nil {
				t.Fatal(err)
			}
			javaPath := func(major int, arch platform.Arch) string {
				dir := t.TempDir()
				putGameFile(t, dir, "release", fmt.Sprintf("JAVA_VERSION=\"%d.0.1\"\nOS_ARCH=%q\n", major, arch))
				exe := "bin/java" + platform.Current().ExecutableSuffix()
				putGameFile(t, dir, exe, "fixture")
				return filepath.Join(dir, exe)
			}
			if target.p.OS == platform.MacOS {
				cfg.JavaPath = javaPath(25, platform.X86_64)
				if err := e.s.SaveSettings(cfg); err != nil {
					t.Fatal(err)
				}
				if err := install(); err == nil || !strings.Contains(err.Error(), "arm64") || !strings.Contains(err.Error(), advice) {
					t.Fatalf("wrong architecture on install: %v", err)
				}
				if n := e.w.requestsTotal(); n != 0 {
					t.Fatalf("wrong architecture triggered %d requests before rejection", n)
				}
			}
			cfg.JavaPath = javaPath(26, target.p.Arch)
			if err := e.s.SaveSettings(cfg); err != nil {
				t.Fatal(err)
			}
			if err := install(); err != nil {
				t.Fatal(err)
			}
			if instances, err := e.s.Instances(ctx); err != nil || len(instances) != 1 || instances[0].VersionID != id {
				t.Fatalf("after retry: %v %v", instances, err)
			}
			dir := "versions/" + id
			if _, err := os.Stat(filepath.Join(e.root, dir, ".incomplete")); !os.IsNotExist(err) {
				t.Fatalf("incomplete: %v", err)
			}
			checkGameFile(t, e.root, dir+"/natives/test.native", target.native)
			universalPath := "libraries/" + u.Downloads.Artifact.Path
			checkGameFile(t, e.root, universalPath, string(universal))
			if n := e.w.requestsForURL(t, universalURL); n != 0 {
				t.Fatalf("expected embedded universal, got %d requests", n)
			}
			if err := os.Remove(filepath.Join(e.root, universalPath)); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(e.root, "libraries", selected)); err != nil {
				t.Fatal(err)
			}
			var game preparedGame
			repair := e.s.tasks.Start("repair", func(h task.Handle) error {
				var err error
				game, err = e.s.prepare(h, e.root, id, cfg.JavaPath)
				return err
			})
			if err := e.s.tasks.Wait(ctx, repair); err != nil {
				t.Fatal(err)
			}
			checkGameFile(t, e.root, dir+"/natives/test.native", target.native)
			if n := e.w.requestsForURL(t, universalURL); n != 1 {
				t.Fatalf("repair requested %s %d times, want 1", universalURL, n)
			}
			checkGameFile(t, e.root, universalPath, string(universal))
			if _, err := os.Stat(filepath.Join(e.root, "libraries", selected)); err != nil {
				t.Fatal(err)
			}
			want := runtimeRequirement(game.version, target.p)
			if game.platform != target.p || want.Major != 25 || want.Component != "java-runtime-epsilon" || want.Platform != target.p || game.runtime.Major != 26 {
				t.Fatalf("prepared %+v, requirement %+v", game, want)
			}
			newer := *game.version
			newer.JavaVersion = &meta.JavaVersion{MajorVersion: 27}
			if _, err := e.s.gameJava(task.Nop(ctx), &newer, cfg.JavaPath); err == nil || !strings.Contains(err.Error(), "Java 27") || !strings.Contains(err.Error(), advice) {
				t.Fatalf("higher manifest requirement: %v", err)
			}
			opts := launch.Options{Root: "/game", Runtime: game.runtime, Account: account.Account{Name: "Test", UUID: "fixture"}}
			cmd, err := e.s.commands.Build(game.version, game.platform, opts)
			if err != nil {
				t.Fatal(err)
			}
			// Compare the whole command with the original legacy profile. This
			// includes the generated -cp, library path and expanded game args.
			before := *game.version
			before.Arguments = nil
			reference, err := e.s.commands.Build(&before, game.platform, opts)
			if err != nil {
				t.Fatal(err)
			}
			wantArgs := reference.Args
			if target.p.OS == platform.MacOS {
				wantArgs = append([]string{"-XstartOnFirstThread"}, wantArgs...)
			}
			if !slices.Equal(cmd.Args, wantArgs) {
				t.Fatalf("Cleanroom command %q, want %q", cmd.Args, wantArgs)
			}
			cp := slices.Index(cmd.Args, "-cp")
			if cp < 0 || !slices.Contains(cmd.Args, main) {
				t.Fatalf("arguments %q", cmd.Args)
			}
			entries := strings.Split(strings.ReplaceAll(cmd.Args[cp+1], `\`, "/"), target.p.ClasspathSeparator())
			paths := []string{u.Downloads.Artifact.Path, child.Libraries[1].Downloads.Artifact.Path, selected, "versions/1.12.2/1.12.2.jar"}
			if len(entries) != len(paths) {
				t.Fatalf("classpath: %q", entries)
			}
			for i, path := range paths {
				if !strings.HasSuffix(entries[i], "/"+path) {
					t.Errorf("classpath entry %d = %s, want %s", i, entries[i], path)
				}
			}
			if target.p.OS == platform.MacOS {
				bad := javaPath(25, platform.X86_64)
				if _, err := e.s.gameJava(task.Nop(ctx), game.version, bad); err == nil || !strings.Contains(err.Error(), "arm64") || !strings.Contains(err.Error(), advice) {
					t.Fatalf("wrong architecture: %v", err)
				}
				for _, v := range []*meta.ClientJSON{&parent, {ID: "1.12.2-forge", InheritsFrom: base, JavaVersion: parent.JavaVersion}} {
					if req := runtimeRequirement(v, target.p); req.Major != 8 || req.Platform.Arch != platform.X86_64 || !req.Platform.Emulated {
						t.Fatalf("legacy: %+v", req)
					}
				}
			}
			if err := e.s.tasks.Wait(ctx, e.s.DeleteVersion(base)); err == nil || !strings.Contains(err.Error(), id) {
				t.Fatalf("parent deletion: %v", err)
			}
			if err := e.s.tasks.Wait(ctx, e.s.DeleteVersion(id)); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(e.root, "versions", base, base+".jar")); err != nil {
				t.Fatal(err)
			}
		})
	}
}

type emptyJavaFS struct{ fstest.MapFS }

func (emptyJavaFS) EvalSymlinks(path string) (string, error) { return path, nil }

type retryCleanroomJava struct{ calls int }

func (*retryCleanroomJava) Name() string { return "fixture" }
func (*retryCleanroomJava) Supports(_ context.Context, req java.Requirement) (bool, error) {
	return req.Major == 25, nil
}
func (p *retryCleanroomJava) Install(_ context.Context, req java.Requirement, dir string, _ task.Handle) (java.Runtime, error) {
	p.calls++
	if p.calls == 1 {
		return java.Runtime{}, fmt.Errorf("fixture unavailable")
	}
	return java.Runtime{Java: filepath.Join(dir, "bin", "java"), Major: req.Major, Arch: req.Platform.Arch}, nil
}
