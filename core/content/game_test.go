package content

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/SamuelChung2010/MineGo/core/modloader"
)

func TestGame(t *testing.T) {
	root := t.TempDir()
	for id, body := range map[string]string{
		"Cleanroom-0.7.21-alpha": `{"libraries":[{"name":"com.cleanroommc:cleanroom:0.7.21-alpha:universal"}]}`,

		"1.20.1":        `{"id":"1.20.1","libraries":[{"name":"org.ow2.asm:asm:9.6"}]}`,
		"fabric":        `{"inheritsFrom":"1.20.1","libraries":[{"name":"net.fabricmc:intermediary:1.20.1"},{"name":"net.fabricmc:fabric-loader:0.16.10"}]}`,
		"cleanroom":     `{"inheritsFrom":"1.12.2","libraries":[{"name":"net.minecraftforge:forge:1.12.2"},{"name":"com.cleanroommc:cleanroom:0.7.21-alpha:universal"}]}`,
		"legacy":        `{"inheritsFrom":"1.8.9","libraries":[{"name":"net.fabricmc:fabric-loader:0.20.1"},{"name":"net.legacyfabric:intermediary:1.8.9"}]}`,
		"quilt":         `{"inheritsFrom":"1.20.1","libraries":[{"name":"net.fabricmc:fabric-loader:0.16.10"},{"name":"org.quiltmc:quilt-loader:0.26.0"}]}`,
		"forge":         `{"inheritsFrom":"1.20.1","libraries":[{"name":"net.minecraftforge:fmlloader:1.20.1-47.3.0"}]}`,
		"neoforge":      `{"inheritsFrom":"1.20.1","libraries":[{"name":"net.minecraftforge:fmlloader:1.20.1-47.1.106"},{"name":"net.neoforged:forge:1.20.1-47.1.106"}]}`,
		"optifine":      `{"inheritsFrom":"forge","libraries":[{"name":"optifine:OptiFine:1.20.1_HD_U_I6"}]}`,
		"merged":        `{"clientVersion":"1.19.2","libraries":[{"name":"net.minecraftforge:forge:1.19.2-43.4.0"}]}`,
		"orphan":        `{"inheritsFrom":"1.18.2","libraries":[{"name":"net.fabricmc:fabric-loader:0.16.10"}]}`,
		"loop":          `{"inheritsFrom":"loop"}`,
		"bad":           `{`,
		"escape-parent": `{"inheritsFrom":"../../x"}`,
	} {
		dir := filepath.Join(root, "versions", id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, id+".json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		id, game string
		loader   modloader.Kind
	}{
		{"1.20.1", "1.20.1", modloader.Vanilla},
		{"fabric", "1.20.1", modloader.Fabric},
		{"cleanroom", "1.12.2", modloader.Cleanroom},
		{"Cleanroom-0.7.21-alpha", "1.12.2", modloader.Cleanroom},
		{"legacy", "1.8.9", modloader.LegacyFabric},
		{"quilt", "1.20.1", modloader.Quilt},
		{"forge", "1.20.1", modloader.Forge},
		{"neoforge", "1.20.1", modloader.NeoForge},
		{"optifine", "1.20.1", modloader.Forge},
		{"merged", "1.19.2", modloader.Forge},
		{"orphan", "1.18.2", modloader.Fabric},
	} {
		game, loader, err := Game(root, c.id)
		if err != nil || game != c.game || loader != c.loader {
			t.Errorf("Game(%s) = %q, %q, %v; want %q, %q", c.id, game, loader, err, c.game, c.loader)
		}
	}
	for _, id := range []string{"missing", "loop", "bad", "escape-parent", "../x", ""} {
		if game, _, err := Game(root, id); err == nil {
			t.Errorf("Game(%q) = %q, no error", id, game)
		}
	}
	if _, _, err := Game("relative", "1.20.1"); err == nil {
		t.Error("relative root: no error")
	}
}
