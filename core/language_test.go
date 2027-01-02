package core

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/instance"
	"github.com/SamuelChung2010/MineGo/core/launch"
	"github.com/SamuelChung2010/MineGo/core/meta"
)

// langVersion installs what chineseCode reads: an asset index with the given
// names and a client jar with the given entries.
func langVersion(t *testing.T, root string, assets, jar []string) *meta.ClientJSON {
	t.Helper()
	objects := make(map[string]any)
	for _, name := range assets {
		objects[name] = map[string]any{"hash": strings.Repeat("0", 40), "size": 1}
	}
	index, err := json.Marshal(map[string]any{"objects": objects})
	if err != nil {
		t.Fatal(err)
	}
	putGameFile(t, root, "assets/indexes/idx.json", string(index))
	entries := make(map[string]string)
	for _, name := range jar {
		entries[name] = "x"
	}
	putGameFile(t, root, "versions/v/v.jar", string(zipBytes(t, entries)))
	return &meta.ClientJSON{ID: "v", AssetIndex: &meta.AssetIndex{ID: "idx"}}
}

// The cases are what Mojang serves: every asset index of the 936 versions in
// the manifest of December 2026, and the client jars that share the old ones.
func TestChineseCode(t *testing.T) {
	for _, tc := range []struct {
		name, want  string
		assets, jar []string
	}{
		{"1.13 to 26.x", "zh_cn", []string{"minecraft/lang/zh_cn.json"}, nil},
		{"1.11 and 1.12", "zh_cn", []string{"minecraft/lang/zh_cn.lang", "realms/lang/zh_cn.lang"}, nil},
		{"1.7.10 to 1.10", "zh_CN", []string{"minecraft/lang/zh_CN.lang"}, []string{"assets/minecraft/lang/en_US.lang"}},
		{"1.6 to 1.7.4", "zh_CN", []string{"lang/zh_CN.lang"}, []string{"assets/minecraft/lang/en_US.lang"}},
		{"1.1 to 1.5.2", "zh_CN", []string{"lang/zh_CN.lang"}, []string{"lang/en_US.lang", "lang/zh_CN.lang"}},
		// Its index lists Chinese, but the game has only English.
		{"b1.0 to 1.0", "", []string{"lang/zh_CN.lang"}, []string{"lang/en_US.lang"}},
		{"classic", "", []string{"lang/zh_CN.lang"}, nil},
		{"no Chinese", "", []string{"minecraft/lang/ja_jp.json"}, []string{"assets/minecraft/lang/en_us.json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			got, err := chineseCode(root, langVersion(t, root, tc.assets, tc.jar))
			if err != nil || got != tc.want {
				t.Errorf("chineseCode = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	t.Run("inherited jar", func(t *testing.T) {
		root := t.TempDir()
		v := langVersion(t, root, nil, []string{"lang/zh_CN.lang"})
		v.ID, v.InheritsFrom, v.Jar = "modded", "v", "v"
		if got, err := chineseCode(root, v); err != nil || got != "zh_CN" {
			t.Errorf("chineseCode = %q, %v", got, err)
		}
	})
	t.Run("unknown", func(t *testing.T) {
		root := t.TempDir()
		v := langVersion(t, root, nil, nil)
		putGameFile(t, root, "assets/indexes/idx.json", "{broken")
		if got, err := chineseCode(root, v); err == nil || got != "" {
			t.Errorf("broken index: %q, %v", got, err)
		}
		if got, err := chineseCode(root, &meta.ClientJSON{ID: "v"}); err != nil || got != "" {
			t.Errorf("no index: %q, %v", got, err)
		}
	})
}

func TestDefaultChinese(t *testing.T) {
	const yosbr, defaults = "config/yosbr/options.txt", "config/defaultoptions/options.txt"
	type files map[string]string
	for _, tc := range []struct {
		name         string
		before, want files // want lists what changes; everything else stays
	}{
		{"new instance", nil, files{"options.txt": "lang:zh_cn\n"}},
		{"no language", files{"options.txt": "fov:0.5\nkey_x:1"}, files{"options.txt": "fov:0.5\nkey_x:1\nlang:zh_cn\n"}},
		{"CRLF and code page", files{"options.txt": "a:\xd6\xd0\r\n"}, files{"options.txt": "a:\xd6\xd0\r\nlang:zh_cn\r\n"}},
		{"similar keys", files{"options.txt": "language:x\nmylang:y\n"}, files{"options.txt": "language:x\nmylang:y\nlang:zh_cn\n"}},
		{"English chosen", files{"options.txt": "fov:0.5\nlang:en_us\n"}, nil},
		{"old spelling", files{"options.txt": "lang:zh_CN\n"}, nil},
		{"empty language", files{"options.txt": "lang:\n"}, nil},
		{"BOM", files{"options.txt": "\ufefflang:ja_jp\n"}, nil},
		{"pack language", files{yosbr: "lang:ja_jp\n"}, nil},
		{"pack without language", files{yosbr: "fov:1\n"}, files{yosbr: "fov:1\nlang:zh_cn\n"}},
		{"Default Options", files{defaults: "fov:1\n"}, files{defaults: "fov:1\nlang:zh_cn\n"}},
		// The mods leave an existing options.txt alone.
		{"options and pack", files{"options.txt": "fov:0\n", yosbr: "lang:ja_jp\n"}, files{"options.txt": "fov:0\nlang:zh_cn\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			v := langVersion(t, root, []string{"minecraft/lang/zh_cn.json"}, nil)
			dir := filepath.Join(root, "versions", "v")
			want := files{}
			for name, data := range tc.before {
				putGameFile(t, dir, name, data)
				want[name] = data
			}
			for name, data := range tc.want {
				want[name] = data
			}
			wrote, err := defaultChinese(root, dir, v)
			if err != nil || wrote != (tc.want != nil) {
				t.Fatalf("defaultChinese = %v, %v", wrote, err)
			}
			got := files{}
			err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() || d.Name() == "v.jar" {
					return err
				}
				b, err := os.ReadFile(p)
				rel, _ := filepath.Rel(dir, p)
				got[filepath.ToSlash(rel)] = string(b)
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(want) {
				t.Errorf("files = %q, want %q", got, want)
			}
			for name, data := range want {
				if got[name] != data {
					t.Errorf("%s = %q, want %q", name, got[name], data)
				}
			}
			// A second launch changes nothing.
			if wrote, err := defaultChinese(root, dir, v); err != nil || wrote {
				t.Errorf("second run = %v, %v", wrote, err)
			}
		})
	}
}

func TestDefaultChineseLeavesUnsafeTargets(t *testing.T) {
	setup := func(t *testing.T) (root, outside string, v *meta.ClientJSON) {
		root, outside = t.TempDir(), t.TempDir()
		putGameFile(t, outside, "options.txt", "fov:1\n")
		return root, outside, langVersion(t, root, []string{"minecraft/lang/zh_cn.json"}, nil)
	}
	refuse := func(t *testing.T, root, dir, outside string, v *meta.ClientJSON) {
		t.Helper()
		if wrote, err := defaultChinese(root, dir, v); err == nil || wrote {
			t.Errorf("defaultChinese = %v, %v; want an error", wrote, err)
		}
		checkGameFile(t, outside, "options.txt", "fov:1\n")
		if entries, err := os.ReadDir(outside); err != nil || len(entries) != 1 {
			t.Errorf("outside holds %v, %v", entries, err)
		}
	}
	t.Run("game directory link", func(t *testing.T) {
		root, outside, v := setup(t)
		link := filepath.Join(root, "versions", "linked")
		uninstallLink(t, outside, link)
		refuse(t, root, link, outside, v)
	})
	t.Run("pack directory link", func(t *testing.T) {
		root, outside, v := setup(t)
		putGameFile(t, root, "config/keep", "")
		uninstallLink(t, outside, filepath.Join(root, "config", "yosbr"))
		refuse(t, root, root, outside, v)
		if _, err := os.Lstat(filepath.Join(root, "options.txt")); err == nil {
			t.Error("options.txt was created over the pack's defaults")
		}
	})
	t.Run("options link", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("file links need a privilege on Windows")
		}
		root, outside, v := setup(t)
		uninstallLink(t, filepath.Join(outside, "options.txt"), filepath.Join(root, "options.txt"))
		refuse(t, root, root, outside, v)
	})
	t.Run("directory", func(t *testing.T) {
		root, outside, v := setup(t)
		putGameFile(t, root, "options.txt/keep", "")
		refuse(t, root, root, outside, v)
	})
	t.Run("too large", func(t *testing.T) {
		root, outside, v := setup(t)
		putGameFile(t, root, "options.txt", strings.Repeat("x", maxOptionsBytes+1))
		refuse(t, root, root, outside, v)
	})
	t.Run("read-only", func(t *testing.T) {
		root, outside, v := setup(t)
		name := filepath.Join(root, "options.txt")
		putGameFile(t, root, "options.txt", "fov:0\n")
		if err := os.Chmod(name, 0o444); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(name, 0o644) })
		refuse(t, root, root, outside, v)
		checkGameFile(t, root, "options.txt", "fov:0\n")
	})
	t.Run("mode", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Windows has no permission bits")
		}
		root, _, v := setup(t)
		name := filepath.Join(root, "options.txt")
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if wrote, err := defaultChinese(root, root, v); err != nil || !wrote {
			t.Fatalf("defaultChinese = %v, %v", wrote, err)
		}
		if info, err := os.Stat(name); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v, %v", info.Mode(), err)
		}
	})
}

// startSpy sees the game directory as the game finds it.
type startSpy struct {
	launch.Runner
	options string
}

func (s *startSpy) Start(ctx context.Context, cmd *launch.Command, name string) (launch.Process, string, error) {
	b, _ := os.ReadFile(filepath.Join(cmd.Dir, "options.txt"))
	s.options = string(b)
	return s.Runner.Start(ctx, cmd, name)
}

func TestIntegrationLaunchDefaultsToChinese(t *testing.T) {
	e := newE2E(t)
	e.settings(t)
	spy := &startSpy{Runner: e.s.runner}
	e.s.runner = spy
	in := instance.Instance{ID: "zh", Name: "zh", VersionID: e.w.release.ID, Isolated: true}
	if err := e.s.SaveInstance(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	exits := 0
	play := func() {
		t.Helper()
		if err := e.s.tasks.Wait(t.Context(), e.s.Launch(in.ID)); err != nil {
			t.Fatal(err)
		}
		exits++
		n := 0
		e.rec.waitFor(t, "the game's exit", func(ev event.Event) bool {
			if ev.Kind == event.GameExited {
				n++
			}
			return n == exits
		})
	}
	play()
	if spy.options != "lang:zh_cn\n" {
		t.Errorf("first launch: options.txt = %q", spy.options)
	}
	dir := filepath.Join("versions", e.w.release.ID)
	putGameFile(t, e.root, filepath.Join(dir, "options.txt"), "lang:en_us\n")
	play()
	if spy.options != "lang:en_us\n" {
		t.Errorf("the player's choice became %q", spy.options)
	}
	// What cannot be written does not stop the game.
	if err := os.Remove(filepath.Join(e.root, dir, "options.txt")); err != nil {
		t.Fatal(err)
	}
	putGameFile(t, e.root, filepath.Join(dir, "options.txt", "keep"), "")
	play()
}
