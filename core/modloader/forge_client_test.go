package modloader

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/SamuelChung2010/MineGo/core/account"
	"github.com/SamuelChung2010/MineGo/core/java"
	"github.com/SamuelChung2010/MineGo/core/launch"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/platform"
)

// The fixtures retain the original BootstrapLauncher ignore list from version.json.
func TestBootstrapClientClasspath(t *testing.T) {
	for _, tc := range []struct{ game, fixture, id string }{
		{"1.21.1", "neoforge-21.1.269", "1.21.1-neoforge-21.1.269"},
		{"1.20.1", "1.20.1-forge-47.4.29", "custom-forge"},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			raw, err := os.ReadFile("testdata/" + tc.fixture + ".json")
			if err != nil {
				t.Fatal(err)
			}
			data := ForgeTestJar(t, map[string][]byte{"version.json": raw, "install_profile.json": []byte("{}")})
			z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
			if err != nil {
				t.Fatal(err)
			}
			profile, _, err := parseForgeProfile(z, tc.game, tc.id)
			if err != nil {
				t.Fatal(err)
			}
			var child meta.ClientJSON
			if err = json.Unmarshal(profile.childJSON, &child); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(child.Arguments.JVM[0].Value[0], "${version_name}.jar") {
				t.Fatal("installer ignore list rewritten")
			}
			cmd, err := launch.NewBuilder().Build(&child, platform.Platform{OS: platform.MacOS, Arch: platform.ARM64}, launch.Options{Root: "/game", Runtime: java.Runtime{Java: "java"}, Account: account.Account{Name: "Player", UUID: "id"}})
			if err != nil {
				t.Fatal(err)
			}
			cp := slices.Index(cmd.Args, "-cp")
			if cp < 0 || cmd.Args[cp+1] != "/game/versions/"+tc.id+"/"+tc.id+".jar" || !slices.Contains(strings.Split(strings.TrimPrefix(cmd.Args[0], "-DignoreList="), ","), tc.id+".jar") {
				t.Fatalf("classpath not excluded: %q", cmd.Args)
			}
		})
	}
}
