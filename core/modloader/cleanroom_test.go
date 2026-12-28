package modloader

import (
	"bytes"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SamuelChung2010/MineGo/core/download"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/platform"
)

func cleanroomServer(t *testing.T, handler http.HandlerFunc) *cleanroomProvider {
	t.Helper()
	s := httptest.NewServer(handler)
	t.Cleanup(s.Close)
	p := NewCleanroom(s.Client(), download.New(s.Client(), download.Options{}), platform.Current()).(*cleanroomProvider)
	p.base = s.URL
	return p
}

func TestCleanroomCatalog(t *testing.T) {
	p := cleanroomServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/maven-metadata.xml" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		versions := []string{"0.6.99", "0.7.0-alpha", "0.7.10-alpha", "0.7.2-alpha", "0.7.0-alpha", "1.0.0", "bad", "../1.2.3"}
		fmt.Fprint(w, "<metadata><versioning><versions><version>"+strings.Join(versions, "</version><version>")+"</version></versions></versioning></metadata>")
	})
	for _, game := range []string{"1.12", "1.12.1", "1.13", ""} {
		if got, err := p.Versions(t.Context(), game); err != nil || len(got) != 0 {
			t.Fatalf("versions for %q: %v %v", game, got, err)
		}
	}
	got, err := p.Versions(t.Context(), cleanroomGame)
	if err != nil || len(got) != 4 {
		t.Fatalf("versions: %v %v", got, err)
	}
	for i, v := range []string{"1.0.0", "0.7.10-alpha", "0.7.2-alpha", "0.7.0-alpha"} {
		if got[i] != (Version{GameVersion: cleanroomGame, Loader: Cleanroom, Version: v, Stable: i == 0}) {
			t.Errorf("build %d: %+v", i, got[i])
		}
	}
}

func TestIntegrationCleanroomPlan(t *testing.T) {
	const version = "0.7.21-alpha"
	const coord = "com.cleanroommc:cleanroom:" + version + ":universal"
	rel, _ := meta.MavenPath(coord)
	universal := []byte("verified universal")
	for _, tc := range []string{"ok", "installer", "universal", "missing", "wrong game", "main", "processors", "old Java", "new Java", "classifier", "path", "size", "sha1", "url"} {
		t.Run(tc, func(t *testing.T) {
			game := cleanroomGame
			if tc == "wrong game" {
				game = "1.12.1"
			}
			major := 25
			switch tc {
			case "old Java":
				major = 24
			case "new Java":
				major = 26
			}
			v := meta.ClientJSON{MainClass: cleanroomMain, MinecraftArguments: "--custom", JavaVersion: &meta.JavaVersion{MajorVersion: major, Component: "java-runtime-epsilon"}}
			art := meta.LibraryArtifact{Path: rel, Size: int64(len(universal)), SHA1: fmt.Sprintf("%x", sha1.Sum(universal))}
			v.Libraries = []meta.Library{{Name: coord, Downloads: &meta.LibraryDownloads{Artifact: &art}}}
			for _, n := range []struct{ os, arch, key string }{
				{"windows", "x64", "natives-windows"}, {"linux", "x64", "natives-linux"}, {"osx", "arm64", "natives-macos-arm64"}, {"osx", "x64", "natives-macos"},
			} {
				const name = "org.lwjgl:lwjgl:3.4.3"
				path, _ := meta.MavenPath(name + ":" + n.key)
				a := meta.LibraryArtifact{Size: 10, SHA1: strings.Repeat("a", 40), URL: "https://example.org/" + path}
				key := n.key
				switch tc {
				case "classifier":
					key = "wrong"
				case "path":
					a.Path = "../bad"
				case "size":
					a.Size = 0
				case "sha1":
					a.SHA1 = "invalid"
				case "url":
					a.URL = "file:///bad"
				}
				v.Libraries = append(v.Libraries, meta.Library{Name: name, Natives: map[string]string{n.os: key},
					Rules:     []meta.Rule{{Action: "allow", OS: &meta.OSRule{Name: n.os, Arch: n.arch}}},
					Downloads: &meta.LibraryDownloads{Classifiers: map[string]meta.LibraryArtifact{n.key: a}}})
			}
			if tc == "main" {
				v.MainClass = "vanilla.Main"
			}
			child, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			entries := map[string][]byte{"install_profile.json": fmt.Appendf(nil, `{"minecraft":%q}`, game), "version.json": child, "maven/" + rel: universal}
			if tc == "processors" {
				entries["install_profile.json"] = []byte(`{"minecraft":"1.12.2","processors":[{"jar":"example:tool:1"}]}`)
			}
			if tc == "universal" {
				entries["maven/"+rel] = make([]byte, len(universal))
			}
			if tc == "missing" {
				delete(entries, "maven/"+rel)
			}
			jar := ForgeTestJar(t, entries)
			p := cleanroomServer(t, func(w http.ResponseWriter, r *http.Request) {
				const path = "/" + version + "/cleanroom-" + version + "-installer.jar"
				switch r.URL.Path {
				case path + ".sha1":
					if tc == "installer" {
						fmt.Fprint(w, strings.Repeat("a", 40))
					} else {
						fmt.Fprintf(w, "%x", sha1.Sum(jar))
					}
				case path:
					w.Header().Set("Content-Length", fmt.Sprint(len(jar)))
					if r.Method != "HEAD" {
						w.Write(jar)
					}
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					http.NotFound(w, r)
				}
			})
			req := PlanRequest{Root: t.TempDir(), TempDir: t.TempDir(), GameVersion: cleanroomGame, LoaderVersion: version, VersionID: "child"}
			result, err := p.Plan(t.Context(), req)
			if tc != "ok" && tc != "new Java" {
				if err == nil {
					t.Fatal("accepted invalid installer")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(req.Root, "libraries", rel))
			if err != nil || !bytes.Equal(got, universal) {
				t.Fatalf("universal: %v %v", got, err)
			}
			var c meta.ClientJSON
			if err := json.Unmarshal(result.VersionJSON, &c); err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(result.VersionJSON, []byte(`"minegoStandalone":true`)) || c.Jar != cleanroomGame || c.InheritsFrom != cleanroomGame || len(result.Processors) != 0 || c.JavaVersion.MajorVersion != major {
				t.Fatalf("profile: %s", result.VersionJSON)
			}
			for target, want := range map[platform.Platform]string{
				{OS: platform.Windows, Arch: platform.X86_64}: "natives-windows",
				{OS: platform.MacOS, Arch: platform.ARM64}:    "natives-macos-arm64",
				{OS: platform.Linux, Arch: platform.X86_64}:   "natives-linux",
			} {
				selected := meta.SelectLibraries(&c, target)
				if len(selected) != 2 || selected[1].Artifact != nil || selected[1].NativeClassifier != want || selected[1].NativeArtifact == nil || !strings.HasSuffix(selected[1].NativePath, want+".jar") {
					t.Errorf("%v: %+v", target, selected)
				}
			}
		})
	}
}

func TestCleanroomFirstThreadPreservesArguments(t *testing.T) {
	const input = `{"minecraftArguments":"--game unchanged","arguments":{"game":["--keep"],"extra":true,"jvm":["-Dfirst=1","-XstartOnFirstThread",{"value":["-Dsecond=2","-XstartOnFirstThread"],"rules":[{"action":"allow","os":{"name":"osx"}}]},{"value":"-Dthird=3","extension":true}]}}`
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(input), &fields); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := cleanroomJVM(fields); err != nil {
			t.Fatal(err)
		}
	}
	raw := fields["arguments"]
	if string(fields["minecraftArguments"]) != `"--game unchanged"` || !bytes.Contains(raw, []byte(`"game":["--keep"]`)) ||
		!bytes.Contains(raw, []byte(`"extra":true`)) || !bytes.Contains(raw, []byte(`"extension":true`)) || bytes.Count(raw, []byte("-XstartOnFirstThread")) != 1 {
		t.Fatalf("unexpected profile %s", raw)
	}
	var args meta.Arguments
	if err := json.Unmarshal(raw, &args); err != nil {
		t.Fatal(err)
	}
	for _, os := range []platform.OS{platform.MacOS, platform.Windows, platform.Linux} {
		var got []string
		for _, arg := range args.JVM {
			if meta.ArgumentAllows(arg, platform.Platform{OS: os}, nil) {
				got = append(got, arg.Value...)
			}
		}
		want := "-Dfirst=1 -Dthird=3"
		if os == platform.MacOS {
			want = "-Dfirst=1 -Dsecond=2 -Dthird=3 -XstartOnFirstThread"
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: %q, want %q", os, got, want)
		}
	}
}
