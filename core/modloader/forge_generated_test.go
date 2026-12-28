package modloader_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SamuelChung2010/MineGo/core/download"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/modloader"
	"github.com/SamuelChung2010/MineGo/core/netx"
	"github.com/SamuelChung2010/MineGo/core/platform"
)

// Trimmed from the 52.1.22 installer: the runtime client and the client
// binarypatcher declaration. Only the test installer can be fetched.
func TestForgeGeneratedClient(t *testing.T) {
	read := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("testdata", "forge-52.1.22", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	profile, version := read("install_profile"), read("version")
	const hash = "1a83ce5acc826f5d71c7f7ce29a3908df7251049"
	for _, tc := range []struct{ name, profile, version, wantErr string }{
		{"patched", profile, version, ""},
		{"digest from processor", profile, strings.Replace(version, hash, "", 1), ""},
		{"unrelated output", strings.Replace(profile, `"{PATCHED}":`, `"{MC_OFF}":`, 1), version, "missing embedded library"},
		{"server only", strings.Replace(profile, `"jar":`, `"sides":["server"],"jar":`, 1), version, "missing embedded library"},
		{"no output", "{}", version, "missing embedded library"},
		{"conflicting checksum", profile, strings.Replace(version, hash, strings.Repeat("a", 40), 1), "conflicting processor SHA-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			jar := modloader.ForgeTestJar(t, map[string][]byte{"install_profile.json": []byte(tc.profile), "version.json": []byte(tc.version), "data/client.lzma": []byte("patch")})
			client := &http.Client{Transport: forgeInstallerTransport{jar}}
			provider := modloader.NewForge(client, netx.Official, download.New(client, download.Options{}), platform.Current())
			root := t.TempDir()
			result, err := provider.Plan(t.Context(), modloader.PlanRequest{Root: root, TempDir: t.TempDir(), GameVersion: "1.21.1", LoaderVersion: "52.1.22", VersionID: "child"})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var v meta.ClientJSON
			if err = json.Unmarshal(result.VersionJSON, &v); err != nil {
				t.Fatal(err)
			}
			art := v.Libraries[0].Downloads.Artifact
			target := filepath.Join(root, "libraries", art.Path)
			if len(result.Files) != 0 || len(result.Processors) != 1 || result.Processors[0].Outputs[target] != hash || art.SHA1 != hash || art.Size != 28056424 || art.URL != "minego:processor" {
				t.Fatalf("unexpected generated library: %+v, files %v, steps %v", art, result.Files, result.Processors)
			}
		})
	}
}
