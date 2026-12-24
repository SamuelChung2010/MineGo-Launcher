package version

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mygo build puts the version's section of CHANGELOG.md in the update window
// and fails without one, but only when it signs a release.
func TestChangelogHasLauncherVersion(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "CHANGELOG.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains("\n"+strings.ReplaceAll(string(data), "\r\n", "\n"), "\n## "+Launcher+"\n") {
		t.Errorf("CHANGELOG.md has no \"## %s\" section", Launcher)
	}
}

func TestLauncherMatchesMygoJSON(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "mygo.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("mygo.json: %v", err)
	}
	if cfg.Version != Launcher {
		t.Errorf("version.Launcher = %q but mygo.json has version %q: change them together", Launcher, cfg.Version)
	}
}
