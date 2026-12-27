package content

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/SamuelChung2010/MineGo/core/internal/fsutil"
	"github.com/SamuelChung2010/MineGo/core/modloader"
)

// maxInherits bounds an inheritsFrom chain.
const maxInherits = 8

// Game reports the game version and mod loader of installed version
// versionID under the game root, from the version JSONs on disk alone: the
// loader is found from the libraries along the inheritsFrom chain, and the
// game version is the chain's root (its "clientVersion" when a launcher
// merged a loader into it). A parent that is not installed ends the chain
// and names the game version. Installs use them to pick dependency files.
func Game(root, versionID string) (gameVersion string, loader modloader.Kind, err error) {
	if !filepath.IsAbs(root) {
		return "", "", fmt.Errorf("content: game root must be absolute, got %q", root)
	}
	id := versionID
	for range maxInherits {
		if !validName(id) {
			return "", "", fmt.Errorf("content: invalid version ID %q", id)
		}
		path, err := fsutil.Within(root, filepath.Join("versions", id, id+".json"))
		if err != nil {
			return "", "", fmt.Errorf("content: version %q: %w", id, err)
		}
		b, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) && id != versionID {
			return id, loader, nil
		}
		if err != nil {
			return "", "", fmt.Errorf("content: read version %s: %w", id, err)
		}
		var v struct {
			InheritsFrom  string `json:"inheritsFrom"`
			ClientVersion string `json:"clientVersion"`
			Libraries     []struct {
				Name string `json:"name"`
			} `json:"libraries"`
		}
		if err := json.Unmarshal(b, &v); err != nil {
			return "", "", fmt.Errorf("content: decode version %s: %w", id, err)
		}
		for _, l := range v.Libraries {
			k := libraryLoader(l.Name)
			// Standalone Cleanroom profiles may have no parent or clientVersion.
			if k == modloader.Cleanroom {
				return "1.12.2", k, nil
			}
			// NeoForge 1.20.1, Legacy Fabric and Quilt also carry Forge and Fabric
			// libraries, so they win over those.
			if loader == modloader.Vanilla || k == modloader.NeoForge || k == modloader.Quilt || (loader == modloader.Fabric && k == modloader.LegacyFabric) {
				loader = cmp.Or(k, loader)
			}
		}
		if v.InheritsFrom == "" {
			if v.ClientVersion != "" {
				return v.ClientVersion, loader, nil
			}
			return id, loader, nil
		}
		id = v.InheritsFrom
	}
	return "", "", fmt.Errorf("content: version %s inherits more than %d levels deep", versionID, maxInherits)
}

// libraryLoader is the mod loader a library (Maven name) belongs to, if any.
func libraryLoader(name string) modloader.Kind {
	switch {
	case strings.HasPrefix(name, "com.cleanroommc:cleanroom:"):
		return modloader.Cleanroom
	case strings.HasPrefix(name, "net.legacyfabric:intermediary:"):
		return modloader.LegacyFabric
	case strings.HasPrefix(name, "net.fabricmc:fabric-loader:"):
		return modloader.Fabric
	case strings.HasPrefix(name, "org.quiltmc:quilt-loader:"):
		return modloader.Quilt
	case strings.HasPrefix(name, "net.neoforged:neoforge:"), strings.HasPrefix(name, "net.neoforged:forge:"),
		strings.HasPrefix(name, "net.neoforged.fancymodloader:"):
		return modloader.NeoForge
	case strings.HasPrefix(name, "net.minecraftforge:forge:"), strings.HasPrefix(name, "net.minecraftforge:fmlloader:"),
		strings.HasPrefix(name, "net.minecraftforge:minecraftforge:"):
		return modloader.Forge
	}
	return modloader.Vanilla
}
