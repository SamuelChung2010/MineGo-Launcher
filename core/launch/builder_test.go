package launch

import (
	"context"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/SamuelChung2010/MineGo/core/account"
	"github.com/SamuelChung2010/MineGo/core/java"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/platform"
)

// goldenVersions are the seven versions whose launch commands the evaluation
// captured (research/verify/results/cmd-go-*.json, T32). testdata/versions
// holds their version files (and their parents') trimmed to what a command
// needs; testdata/golden holds the expected commands.
var goldenVersions = []string{
	"1.12.2",
	"26.3",
	"fabric-loader-0.20.1-26.3",
	"quilt-loader-0.30.2-26.3",
	"neoforge-26.3.0.119",
	"1.12.2-forge-14.23.5.2864",
	"1.20.1-forge-47.4.29",
}

// windows is the platform of the evaluation's capture.
var windows = platform.Platform{OS: platform.Windows, Arch: platform.X86_64, OSVersion: "10.0.26300"}

// goldenOptions are the options of the evaluation's capture
// (research/verify/python/command_parity.py) for version id under root.
func goldenOptions(root, id string) Options {
	return Options{
		Root:       root,
		NativesDir: root + `\versions\` + id + `\natives`,
		Account: account.Account{
			Kind:        account.Offline,
			Name:        "MineGoTest",
			UUID:        "a2e3c3c3-4a3b-4d2a-9e1b-2c3d4e5f6a7b",
			AccessToken: "offline-token",
		},
		Runtime:         java.Runtime{Java: `C:\Program Files\Java\bin\java.exe`, Javaw: `C:\Program Files\Java\bin\javaw.exe`},
		Width:           854,
		Height:          480,
		LauncherName:    "MineGoVerify",
		LauncherVersion: "0.1",
	}
}

// loadVersion resolves id from testdata/versions the way meta.Repository
// does, inheritance included.
func loadVersion(t *testing.T, id string) *meta.ClientJSON {
	t.Helper()
	load := func(_ context.Context, id string) (map[string]any, error) {
		data, err := os.ReadFile(filepath.Join("testdata", "versions", id, id+".json"))
		if err != nil {
			return nil, err
		}
		var raw map[string]any
		if err := json.Unmarshal(data, &raw); err != nil {
			return nil, err
		}
		return raw, nil
	}
	v, err := meta.ResolveInheritance(context.Background(), id, load)
	if err != nil {
		t.Fatalf("resolve %s: %v", id, err)
	}
	return v
}

func readStrings(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var s []string
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return s
}

func build(t *testing.T, v *meta.ClientJSON, p platform.Platform, opt Options) *Command {
	t.Helper()
	cmd, err := NewBuilder().Build(v, p, opt)
	if err != nil {
		t.Fatalf("Build(%s, %s): %v", v.ID, p, err)
	}
	if !cmd.gameWindow {
		t.Fatal("Build returned a command without game window tracking")
	}
	return cmd
}

// compareArgs reports the first difference between two commands, down to
// the entry of a path list.
func compareArgs(t *testing.T, got, want []string, sep string) {
	t.Helper()
	for i := range max(len(got), len(want)) {
		var g, w string
		if i < len(got) {
			g = got[i]
		}
		if i < len(want) {
			w = want[i]
		}
		if g == w {
			continue
		}
		ge, we := strings.Split(g, sep), strings.Split(w, sep)
		for j := range max(len(ge), len(we)) {
			if j >= len(ge) || j >= len(we) || ge[j] != we[j] {
				t.Fatalf("argument %d differs (%d vs %d arguments); at list entry %d:\n got: %.300q\nwant: %.300q",
					i, len(got), len(want), j, ge[min(j, len(ge)-1)], we[min(j, len(we)-1)])
			}
		}
	}
}

// TestBuildGoldens is T32 for MineGo: the commands of the seven evaluated
// versions match the reference implementation argument for argument.
func TestBuildGoldens(t *testing.T) {
	const root = `C:\Users\Test User\.minego`
	for _, id := range goldenVersions {
		t.Run(id, func(t *testing.T) {
			opt := goldenOptions(root, id)
			cmd := build(t, loadVersion(t, id), windows, opt)
			var want []string
			for _, a := range readStrings(t, filepath.Join("testdata", "golden", id+".json")) {
				a = strings.ReplaceAll(a, "<root>", root)
				want = append(want, strings.ReplaceAll(a, "<java>", opt.Runtime.Javaw))
			}
			compareArgs(t, append([]string{cmd.Path}, cmd.Args...), want, ";")
			if cmd.Dir != root || cmd.Env != nil {
				t.Errorf("Dir %q, Env %q; want the game root and no extra environment", cmd.Dir, cmd.Env)
			}
		})
	}
}

// TestGoldensTraceToResearch checks that each golden is the command the
// evaluation captured, with paths turned into placeholders, with two
// changes: each classpath entry comes once (the capture repeats 1.12.2's
// text2speech jar), and the logging configuration comes right before the
// main class. The reference adds it there only when asked to
// (enableLoggingConfig); MineGo always does, and the capture had it off.
func TestGoldensTraceToResearch(t *testing.T) {
	for _, id := range goldenVersions {
		t.Run(id, func(t *testing.T) {
			captured := readStrings(t, filepath.Join("..", "..", "research", "verify", "results", "cmd-go-"+id+".json"))
			gameDir := slices.Index(captured, "--gameDir")
			if gameDir < 0 {
				t.Fatal("the capture has no --gameDir")
			}
			root := captured[gameDir+1]
			want := []string{"<java>"}
			for _, a := range captured[1:] {
				want = append(want, strings.ReplaceAll(a, root, "<root>"))
			}
			cp := slices.Index(want, "-cp")
			if cp < 0 || cp+1 >= len(want) {
				t.Fatal("the capture has no -cp")
			}
			var once []string
			for _, e := range strings.Split(want[cp+1], ";") {
				if !slices.Contains(once, e) {
					once = append(once, e)
				}
			}
			want[cp+1] = strings.Join(once, ";")

			golden := readStrings(t, filepath.Join("testdata", "golden", id+".json"))
			i := slices.IndexFunc(golden, func(a string) bool { return strings.HasPrefix(a, "-Dlog4j.configurationFile=") })
			if i < 0 || i+1 >= len(golden) {
				t.Fatal("the golden has no logging configuration argument")
			}
			if main := loadVersion(t, id).MainClass; golden[i+1] != main {
				t.Errorf("the logging configuration comes before %q, want the main class %q", golden[i+1], main)
			}
			compareArgs(t, slices.Delete(golden, i, i+1), want, ";")
		})
	}
}

// TestBuildPlatformMatrix builds a legacy-natives version (1.12.2), a
// natives-as-libraries version (26.3) and one with a module path (Forge
// 1.20.1) for Windows, Linux and macOS on x64 and ARM64, on whatever machine
// runs the test.
func TestBuildPlatformMatrix(t *testing.T) {
	legacy, modern, forge := loadVersion(t, "1.12.2"), loadVersion(t, "26.3"), loadVersion(t, "1.20.1-forge-47.4.29")
	nativeNames := map[platform.OS][]string{
		platform.Windows: {"natives-windows"},
		platform.Linux:   {"natives-linux"},
		platform.MacOS:   {"natives-osx", "natives-macos"},
	}
	for _, c := range []struct {
		os     platform.OS
		root   string
		sep    string // classpath separator
		pathOK string // the only path separator allowed in classpath entries
		java   string
		// legacyNative and modernNative must be on the classpath.
		legacyNative, modernNative string
		// osJVM is a JVM argument only this OS gets from 26.3.
		osJVM string
	}{
		{
			os: platform.Windows, root: `C:\mc`, sep: ";", pathOK: `\`, java: `C:\jdk\bin\javaw.exe`,
			legacyNative: `C:\mc\libraries\org\lwjgl\lwjgl\lwjgl-platform\2.9.4-nightly-20150209\lwjgl-platform-2.9.4-nightly-20150209-natives-windows.jar`,
			modernNative: `C:\mc\libraries\org\lwjgl\lwjgl\3.4.3\lwjgl-3.4.3-natives-windows.jar`,
			osJVM:        "-XX:HeapDumpPath=MojangTricksIntelDriversForPerformance_javaw.exe_minecraft.exe.heapdump",
		},
		{
			os: platform.Linux, root: "/home/player/.minego", sep: ":", pathOK: "/", java: "/jdk/bin/java",
			legacyNative: "/home/player/.minego/libraries/org/lwjgl/lwjgl/lwjgl-platform/2.9.4-nightly-20150209/lwjgl-platform-2.9.4-nightly-20150209-natives-linux.jar",
			modernNative: "/home/player/.minego/libraries/org/lwjgl/lwjgl/3.4.3/lwjgl-3.4.3-natives-linux.jar",
		},
		{
			os: platform.MacOS, root: "/Users/player/Library/Application Support/minego", sep: ":", pathOK: "/", java: "/jdk/bin/java",
			legacyNative: "/Users/player/Library/Application Support/minego/libraries/org/lwjgl/lwjgl/lwjgl-platform/2.9.2-nightly-20140822/lwjgl-platform-2.9.2-nightly-20140822-natives-osx.jar",
			modernNative: "/Users/player/Library/Application Support/minego/libraries/org/lwjgl/lwjgl/3.4.3/lwjgl-3.4.3-natives-macos.jar",
			osJVM:        "-XstartOnFirstThread",
		},
	} {
		var byArch [][]string
		for _, arch := range []platform.Arch{platform.X86_64, platform.ARM64} {
			p := platform.Platform{OS: c.os, Arch: arch}
			t.Run(p.String(), func(t *testing.T) {
				opt := goldenOptions(c.root, "")
				opt.NativesDir = ""
				opt.Runtime = java.Runtime{Java: "/jdk/bin/java", Javaw: `C:\jdk\bin\javaw.exe`}

				var all []string
				for _, v := range []*meta.ClientJSON{legacy, modern, forge} {
					cmd := build(t, v, p, opt)
					if cmd.Path != c.java {
						t.Errorf("%s: Path %q, want %q", v.ID, cmd.Path, c.java)
					}
					cp := cmd.Args[slices.Index(cmd.Args, "-cp")+1]
					entries := strings.Split(cp, c.sep)
					for _, e := range entries {
						other := strings.Trim(`\/`, c.pathOK)
						if !strings.HasPrefix(e, c.root+c.pathOK) || strings.ContainsAny(e, other) {
							t.Fatalf("%s: classpath entry %q is not a %s path under the root", v.ID, e, c.os)
						}
						for o, names := range nativeNames {
							for _, n := range names {
								if o != c.os && strings.Contains(e, n) {
									t.Errorf("%s: classpath has %s natives: %s", v.ID, o, e)
								}
							}
						}
					}
					if want := c.root + c.pathOK + "versions" + c.pathOK + v.ID + c.pathOK + v.ID + ".jar"; entries[len(entries)-1] != want {
						t.Errorf("%s: classpath ends with %q, want the version jar %q", v.ID, entries[len(entries)-1], want)
					}
					switch v {
					case legacy:
						if !slices.Contains(entries, c.legacyNative) {
							t.Errorf("1.12.2: classpath lacks %s", c.legacyNative)
						}
						natives := c.root + c.pathOK + strings.Join([]string{"versions", "1.12.2", "natives"}, c.pathOK)
						if !slices.Contains(cmd.Args, "-Djava.library.path="+natives) {
							t.Errorf("1.12.2: no -Djava.library.path=%s", natives)
						}
					case modern:
						if !slices.Contains(entries, c.modernNative) {
							t.Errorf("26.3: classpath lacks %s", c.modernNative)
						}
						for _, a := range []string{"-XstartOnFirstThread", "-XX:HeapDumpPath=MojangTricksIntelDriversForPerformance_javaw.exe_minecraft.exe.heapdump", "-Xss1M"} {
							if got := slices.Contains(cmd.Args, a); got != (a == c.osJVM) {
								t.Errorf("26.3: has %s: %v", a, got)
							}
						}
					case forge:
						modules := cmd.Args[slices.Index(cmd.Args, "-p")+1]
						if n := len(strings.Split(modules, c.sep)); n != 8 {
							t.Errorf("Forge: module path %q splits into %d entries on %q, want 8", modules, n, c.sep)
						}
					}
					all = append(all, cmd.Args...)
				}
				byArch = append(byArch, all)
			})
		}
		// Mojang ships the natives of every architecture of an OS, and LWJGL
		// picks one at run time: the commands do not depend on the arch.
		if len(byArch) == 2 && !slices.Equal(byArch[0], byArch[1]) {
			t.Errorf("%s: x64 and ARM64 commands differ", c.os)
		}
	}
}

// TestBuildTouchesNoFiles is B14: the evaluated library created the game
// directories while building the command. Every path here is missing, so
// Build cannot have needed a file, and it must leave nothing behind.
func TestBuildTouchesNoFiles(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "missing", ".minecraft")
	opt := goldenOptions(root, "")
	opt.NativesDir = ""
	opt.GameDir = filepath.Join(dir, "missing", "instances", "a")
	opt.Runtime = java.Runtime{Java: filepath.Join(dir, "missing", "java"), Javaw: filepath.Join(dir, "missing", "javaw.exe")}
	versions := make([]*meta.ClientJSON, 0, len(goldenVersions))
	for _, id := range goldenVersions {
		versions = append(versions, loadVersion(t, id))
	}
	for _, v := range versions {
		build(t, v, platform.Current(), opt)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("Build left %v in the temporary directory (err %v)", entries, err)
	}

	// And it has no way to: builder.go imports nothing that reaches the file
	// system.
	f, err := parser.ParseFile(token.NewFileSet(), "builder.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	allowed := []string{"fmt", "strconv", "strings", "github.com/SamuelChung2010/MineGo/core/meta", "github.com/SamuelChung2010/MineGo/core/platform"}
	for _, imp := range f.Imports {
		if path, _ := strconv.Unquote(imp.Path.Value); !slices.Contains(allowed, path) {
			t.Errorf("builder.go imports %s; Build must stay a pure function", path)
		}
	}
}

// TestBuildKeepsTokenInArgs checks that the access token reaches the game
// only as the argument the version asks for, and never an error message,
// which tasks publish as events.
func TestBuildKeepsTokenInArgs(t *testing.T) {
	const secret = "eyJhbGciOiJIUzI1NiJ9.do-not-leak"
	for _, c := range []struct{ id, flag string }{{"26.3", "--accessToken"}, {"1.12.2", "--accessToken"}} {
		opt := goldenOptions(`C:\mc`, c.id)
		opt.Account.AccessToken = secret
		cmd := build(t, loadVersion(t, c.id), windows, opt)
		var at []int
		for i, a := range cmd.Args {
			if strings.Contains(a, secret) {
				at = append(at, i)
			}
		}
		if len(at) != 1 || cmd.Args[at[0]] != secret || cmd.Args[at[0]-1] != c.flag {
			t.Errorf("%s: the token is at %v, want once, right after %s", c.id, at, c.flag)
		}
		if strings.Contains(cmd.Path+cmd.Dir+strings.Join(cmd.Env, " "), secret) {
			t.Errorf("%s: the token is outside Args", c.id)
		}
	}

	v := loadVersion(t, "26.3")
	for name, opt := range invalidOptions(t) {
		opt.Account.AccessToken = secret
		if _, err := NewBuilder().Build(v, windows, opt); err == nil || strings.Contains(err.Error(), secret) {
			t.Errorf("%s: error %v; want one without the token", name, err)
		}
	}
}

// invalidOptions are options Build must refuse, by name.
func invalidOptions(t *testing.T) map[string]Options {
	t.Helper()
	valid := goldenOptions(`C:\mc`, "26.3")
	cases := map[string]func(*Options){
		"no root":              func(o *Options) { o.Root = "" },
		"no Java":              func(o *Options) { o.Runtime = java.Runtime{} },
		"no player name":       func(o *Options) { o.Account.Name = "" },
		"no UUID":              func(o *Options) { o.Account.UUID = "" },
		"negative memory":      func(o *Options) { o.MinMemoryMB = -1 },
		"negative max memory":  func(o *Options) { o.MaxMemoryMB = -512 },
		"minimum over maximum": func(o *Options) { o.MinMemoryMB, o.MaxMemoryMB = 4096, 2048 },
	}
	out := make(map[string]Options, len(cases))
	for name, change := range cases {
		o := valid
		change(&o)
		out[name] = o
	}
	return out
}

func TestBuildRejects(t *testing.T) {
	modern := loadVersion(t, "26.3")
	for name, opt := range invalidOptions(t) {
		t.Run(name, func(t *testing.T) {
			_, err := NewBuilder().Build(modern, windows, opt)
			checkError(t, err, ErrInvalidOptions, "launch.invalid_options")
		})
	}

	versions := map[string]func(v *meta.ClientJSON){
		"no id":                func(v *meta.ClientJSON) { v.ID = "" },
		"id with a path":       func(v *meta.ClientJSON) { v.ID = "../26.3" },
		"no main class":        func(v *meta.ClientJSON) { v.MainClass = "" },
		"jar outside versions": func(v *meta.ClientJSON) { v.Jar = `..\..\evil` },
		"logging outside assets": func(v *meta.ClientJSON) {
			v.Logging = map[string]meta.Logging{"client": {Argument: "-Dx=${path}", File: meta.LoggingFile{ID: "../x.xml"}}}
		},
		"asset index with a path":    func(v *meta.ClientJSON) { v.Assets = `..\..\x` },
		"asset index id with a path": func(v *meta.ClientJSON) { v.AssetIndex = &meta.AssetIndex{ID: "../x"} },
	}
	for name, change := range versions {
		t.Run(name, func(t *testing.T) {
			v := *modern
			change(&v)
			_, err := NewBuilder().Build(&v, windows, goldenOptions(`C:\mc`, "26.3"))
			checkError(t, err, ErrInvalidVersion, "launch.invalid_version")
		})
	}
	t.Run("no version", func(t *testing.T) {
		_, err := NewBuilder().Build(nil, windows, goldenOptions(`C:\mc`, "26.3"))
		checkError(t, err, ErrInvalidVersion, "launch.invalid_version")
	})
}

func checkError(t *testing.T, err, want error, code string) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("error %v, want one wrapping %v", err, want)
	}
	var coded interface {
		ErrorCode() string
		Retryable() bool
	}
	if !errors.As(err, &coded) || coded.ErrorCode() != code || coded.Retryable() {
		t.Errorf("error %v: want code %s, not retryable", err, code)
	}
}

// TestBuildOptions covers what the goldens leave at their defaults.
func TestBuildOptions(t *testing.T) {
	const root = `C:\mc`
	modern, legacy := loadVersion(t, "26.3"), loadVersion(t, "1.12.2")

	t.Run("memory, extra JVM arguments and logging come in order", func(t *testing.T) {
		opt := goldenOptions(root, "26.3")
		opt.MinMemoryMB, opt.MaxMemoryMB = 1024, 4096
		opt.ExtraJVMArgs = []string{"-XX:+UseG1GC", "-Dmine=${auth_access_token}"}
		args := build(t, modern, windows, opt).Args
		cp := slices.Index(args, "-cp")
		want := []string{"-Xms1024m", "-Xmx4096m", "-XX:+UseG1GC", "-Dmine=${auth_access_token}",
			`-Dlog4j.configurationFile=C:\mc\assets\log_configs\client-1.21.2.xml`, "net.minecraft.client.main.Main"}
		if got := args[cp+2 : cp+2+len(want)]; !slices.Equal(got, want) {
			t.Errorf("after the classpath: %q, want %q (extra arguments as given)", got, want)
		}
	})

	t.Run("only a maximum", func(t *testing.T) {
		opt := goldenOptions(root, "26.3")
		opt.MaxMemoryMB = 2048
		args := build(t, modern, windows, opt).Args
		if !slices.Contains(args, "-Xmx2048m") || slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "-Xms") }) {
			t.Errorf("args %q: want -Xmx2048m and no -Xms", args)
		}
	})

	t.Run("no custom resolution", func(t *testing.T) {
		for _, size := range [][2]int{{0, 0}, {1280, 0}, {0, 720}} {
			opt := goldenOptions(root, "26.3")
			opt.Width, opt.Height = size[0], size[1]
			for _, v := range []*meta.ClientJSON{modern, legacy} {
				if args := build(t, v, windows, opt).Args; slices.Contains(args, "--width") || slices.Contains(args, "--height") {
					t.Errorf("%s with %v: args %q, want no resolution", v.ID, size, args)
				}
			}
		}
	})

	t.Run("custom resolution and fullscreen", func(t *testing.T) {
		opt := goldenOptions(root, "26.3")
		opt.Width, opt.Height, opt.Fullscreen = 1920, 1080, true
		for _, v := range []*meta.ClientJSON{modern, legacy} {
			args := build(t, v, windows, opt).Args
			if got := args[len(args)-5:]; !slices.Equal(got, []string{"--width", "1920", "--height", "1080", "--fullscreen"}) {
				t.Errorf("%s ends with %q", v.ID, got)
			}
		}
	})

	t.Run("instance directory", func(t *testing.T) {
		opt := goldenOptions(root, "26.3")
		opt.GameDir = `C:\mc\instances\survival`
		cmd := build(t, modern, windows, opt)
		if cmd.Dir != opt.GameDir || cmd.Args[slices.Index(cmd.Args, "--gameDir")+1] != opt.GameDir ||
			cmd.Args[slices.Index(cmd.Args, "--assetsDir")+1] != `C:\mc\assets` {
			t.Errorf("Dir %q, args %q: want the instance as game directory, assets under the root", cmd.Dir, cmd.Args)
		}
	})

	t.Run("default natives directory and java.exe without javaw.exe", func(t *testing.T) {
		opt := goldenOptions(root+`\`, "26.3")
		opt.NativesDir = ""
		opt.Runtime.Javaw = ""
		cmd := build(t, modern, windows, opt)
		if cmd.Path != opt.Runtime.Java || !slices.Contains(cmd.Args, `-Djava.library.path=C:\mc\versions\26.3\natives/java`) {
			t.Errorf("Path %q, args %q", cmd.Path, cmd.Args)
		}
	})

	t.Run("old version fallbacks", func(t *testing.T) {
		v := &meta.ClientJSON{
			ID:                 "1.5.2",
			MainClass:          "net.minecraft.client.Minecraft",
			AssetIndex:         &meta.AssetIndex{ID: "pre-1.6"},
			MinecraftArguments: "${auth_player_name}  ${auth_session} --gameDir ${game_directory} --assetsDir ${game_assets} --assetIndex ${assets_index_name} ${unknown}",
		}
		opt := goldenOptions(root, "1.5.2")
		opt.Account.AccessToken = ""
		args := build(t, v, windows, opt).Args
		want := []string{"-Djava.library.path=" + opt.NativesDir, "-cp", `C:\mc\versions\1.5.2\1.5.2.jar`, "net.minecraft.client.Minecraft",
			"MineGoTest", "0", "--gameDir", root, "--assetsDir", `C:\mc\resources`, "--assetIndex", "pre-1.6", "${unknown}",
			"--width", "854", "--height", "480"}
		if !slices.Equal(args, want) {
			t.Errorf("args %q\nwant %q", args, want)
		}
	})

	t.Run("old asset directories", func(t *testing.T) {
		// Where the installer puts the files of the two old asset indexes:
		// pre-1.6 maps them to resources/, legacy copies them under
		// assets/virtual/. An instance directory changes neither. The
		// installer downloads assetIndex, so its id wins over assets, which a
		// child version can override alone.
		for _, c := range []struct {
			assets, index, gameDir, want, wantIndex string
		}{
			{"pre-1.6", "", "", `C:\mc\resources`, "pre-1.6"},
			{"pre-1.6", "", `C:\mc\instances\old`, `C:\mc\resources`, "pre-1.6"},
			{"legacy", "", "", `C:\mc\assets\virtual\legacy`, "legacy"},
			{"legacy", "", `C:\mc\instances\old`, `C:\mc\assets\virtual\legacy`, "legacy"},
			{"", "pre-1.6", "", `C:\mc\resources`, "pre-1.6"},
			{"legacy", "pre-1.6", "", `C:\mc\resources`, "pre-1.6"},
			{"pre-1.6", "legacy", "", `C:\mc\assets\virtual\legacy`, "legacy"},
		} {
			v := &meta.ClientJSON{ID: "old", MainClass: "net.minecraft.client.Minecraft", Assets: c.assets,
				MinecraftArguments: "${auth_player_name} --gameDir ${game_directory} --assetsDir ${game_assets} --assetIndex ${assets_index_name}"}
			if c.index != "" {
				v.AssetIndex = &meta.AssetIndex{ID: c.index}
			}
			opt := goldenOptions(root, "old")
			opt.GameDir = c.gameDir
			args := build(t, v, windows, opt).Args
			dir, index := args[slices.Index(args, "--assetsDir")+1], args[slices.Index(args, "--assetIndex")+1]
			if dir != c.want || index != c.wantIndex {
				t.Errorf("assets %q, assetIndex %q, game directory %q: --assetsDir %q --assetIndex %q, want %q %q",
					c.assets, c.index, c.gameDir, dir, index, c.want, c.wantIndex)
			}
		}
	})

	t.Run("library path and classpath from the JVM arguments", func(t *testing.T) {
		// A loader can give an old version JVM arguments of its own. The
		// builder adds -Djava.library.path and -cp only where those do not
		// set them: naming ${classpath} elsewhere does not set the classpath,
		// and a second classpath option would replace the loader's.
		const natives = `-Djava.library.path=C:\mc\versions\1.12.2\natives`
		opt := goldenOptions(root, "1.12.2")
		classpath := build(t, legacy, windows, opt).Args[2]
		for _, c := range []struct {
			name string
			jvm  []string
			want []string // the JVM part: everything before the logging configuration
		}{
			{"no classpath", []string{"-Dloader=1"}, []string{"-Dloader=1", natives, "-cp", classpath}},
			{"classpath in a property", []string{"-Dloader.path=${classpath}"},
				[]string{"-Dloader.path=" + classpath, natives, "-cp", classpath}},
			{"--class-path", []string{"--class-path", `C:\loader\game.jar`}, []string{"--class-path", `C:\loader\game.jar`, natives}},
			{"--class-path=", []string{`--class-path=C:\loader\game.jar`}, []string{`--class-path=C:\loader\game.jar`, natives}},
			{"-Djava.class.path=", []string{`-Djava.class.path=C:\loader\game.jar`},
				[]string{`-Djava.class.path=C:\loader\game.jar`, natives}},
			{"-classpath", []string{"-classpath", "${classpath}"}, []string{"-classpath", classpath, natives}},
			{"-cp", []string{"-cp", "${classpath}"}, []string{"-cp", classpath, natives}},
			{"library path only", []string{"-Djava.library.path=${natives_directory}"},
				[]string{natives, "-cp", classpath}},
			{"both", []string{"-Djava.library.path=${natives_directory}", "-cp", "${classpath}"},
				[]string{natives, "-cp", classpath}},
		} {
			t.Run(c.name, func(t *testing.T) {
				v := *legacy
				v.Arguments = &meta.Arguments{JVM: []meta.Argument{{Value: c.jvm}}}
				args := build(t, &v, windows, opt).Args
				end := slices.IndexFunc(args, func(a string) bool { return strings.HasPrefix(a, "-Dlog4j.configurationFile=") })
				if end < 0 || !slices.Equal(args[:end], c.want) {
					t.Errorf("JVM arguments %q\nwant %q", args[:max(end, 0)], c.want)
				}
			})
		}
	})

	t.Run("a jar the version lists twice is on the classpath once", func(t *testing.T) {
		args := build(t, legacy, windows, goldenOptions(root, "1.12.2")).Args
		entries := strings.Split(args[slices.Index(args, "-cp")+1], ";")
		n := 0
		for _, e := range entries {
			if strings.HasSuffix(e, `\text2speech-1.10.3.jar`) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("text2speech-1.10.3.jar is on the classpath %d times, want once", n)
		}
		for i, e := range entries {
			if slices.Contains(entries[:i], e) {
				t.Errorf("%s is on the classpath twice", e)
			}
		}
	})
}

func TestExpand(t *testing.T) {
	vars := map[string]string{"a": "1", "game_directory": `C:\${a}`, "empty": ""}
	for in, want := range map[string]string{
		"":                       "",
		"plain":                  "plain",
		"${a}":                   "1",
		"x${a}y${a}z":            "x1y1z",
		"${game_directory}/mods": `C:\${a}/mods`, // values are not expanded again
		"${empty}-":              "-",
		"${unknown} ${a}":        "${unknown} 1",
		"${a":                    "${a",
		"$a ${}":                 "$a ${}",
	} {
		if got := expand(in, vars); got != want {
			t.Errorf("expand(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestJoinPath(t *testing.T) {
	win, linux := platform.Platform{OS: platform.Windows}, platform.Platform{OS: platform.Linux}
	for _, c := range []struct {
		p    platform.Platform
		base string
		elem []string
		want string
	}{
		{win, `C:\mc`, []string{"libraries", "org/lwjgl/lwjgl.jar"}, `C:\mc\libraries\org\lwjgl\lwjgl.jar`},
		{win, `C:\mc\`, []string{"assets"}, `C:\mc\assets`},
		{win, `C:\`, []string{"assets"}, `C:\assets`},
		{win, `\\server\share\mc`, []string{"assets"}, `\\server\share\mc\assets`},
		{linux, "/home/p/mc/", []string{"libraries", "org/lwjgl/lwjgl.jar"}, "/home/p/mc/libraries/org/lwjgl/lwjgl.jar"},
		{linux, "/", []string{"assets"}, "/assets"},
	} {
		if got := joinPath(c.p, c.base, c.elem...); got != c.want {
			t.Errorf("joinPath(%s, %q, %q) = %q, want %q", c.p.OS, c.base, c.elem, got, c.want)
		}
	}
}

func TestMicrosoftSessionRedaction(t *testing.T) {
	opt := goldenOptions("C:/game", "1.12.2")
	opt.Account.Kind = account.Microsoft
	opt.Account.AccessToken = "opaque-game-private"
	cmd := build(t, loadVersion(t, "1.12.2"), windows, opt)
	cmd.Args = []string{"--session", "token:" + opt.Account.AccessToken + ":uuid"}
	if strings.Contains(RedactCommand(cmd), opt.Account.AccessToken) || strings.Contains(newLineRedactor(extractSecrets(cmd)).redact("echo "+opt.Account.AccessToken), opt.Account.AccessToken) {
		t.Fatal("opaque token leaked")
	}
}
