package modloader

import (
	"slices"
	"testing"
)

func TestVersionID(t *testing.T) {
	for _, tc := range []struct {
		name string
		game string
		v    Version
		want string
	}{
		{"fabric", "1.20.1", Version{Loader: Fabric, Version: "0.16.10"}, "1.20.1-fabric-0.16.10"},
		{"quilt beta", "1.21.4", Version{Loader: Quilt, Version: "0.28.0-beta.1"}, "1.21.4-quilt-0.28.0-beta.1"},
		{"forge", "1.20.1", Version{Loader: Forge, Version: "47.3.0"}, "1.20.1-forge-47.3.0"},
		{"forge maven version", "1.20.1", Version{Loader: Forge, Version: "1.20.1-47.3.0"}, "1.20.1-forge-47.3.0"},
		{"old forge", "1.12.2", Version{Loader: Forge, Version: "14.23.5.2860"}, "1.12.2-forge-14.23.5.2860"},
		{"neoforge", "1.21.1", Version{Loader: NeoForge, Version: "21.1.77"}, "1.21.1-neoforge-21.1.77"},
		{"neoforge year version", "26.1", Version{Loader: NeoForge, Version: "26.1.0.5-beta"}, "26.1-neoforge-26.1.0.5-beta"},
		{"snapshot", "25w14a", Version{Loader: Fabric, Version: "0.16.10"}, "25w14a-fabric-0.16.10"},
		{"vanilla", "1.21.4", Version{}, "1.21.4"},
		{"vanilla ignores a version", "1.21.4", Version{Version: "0.16.10"}, "1.21.4"},
		{"no game", "", Version{Loader: Fabric, Version: "0.16.10"}, ""},
		{"no game vanilla", "", Version{}, ""},
		{"loader without version", "1.20.1", Version{Loader: Forge}, ""},
		{"loader version is only the prefix", "1.20.1", Version{Loader: Forge, Version: "1.20.1-"}, ""},
		// The game version given wins over v.GameVersion.
		{"game argument", "1.20.1", Version{Loader: Fabric, GameVersion: "1.21.4", Version: "0.16.10"}, "1.20.1-fabric-0.16.10"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := VersionID(tc.game, tc.v); got != tc.want {
				t.Errorf("VersionID(%q, %+v) = %q, want %q", tc.game, tc.v, got, tc.want)
			}
		})
	}
}

// A loader install must never land in the vanilla version's directory.
func TestVersionIDNeverNamesVanilla(t *testing.T) {
	for _, k := range Kinds() {
		for _, ver := range []string{"", "1.20.1-", "1.20.1-47.3.0", "0.16.10"} {
			if got := VersionID("1.20.1", Version{Loader: k, Version: ver}); got == "1.20.1" {
				t.Errorf("VersionID(1.20.1, %s %q) = the vanilla ID", k, ver)
			}
		}
	}
}

func TestKinds(t *testing.T) {
	if got, want := Kinds(), []Kind{Fabric, Quilt, Forge, NeoForge, LegacyFabric, Cleanroom}; !slices.Equal(got, want) {
		t.Fatalf("Kinds() = %v, want %v", got, want)
	}
	got := Kinds()
	got[0] = Vanilla
	if Kinds()[0] != Fabric {
		t.Fatal("Kinds() returned a shared slice")
	}
	for _, tc := range []struct {
		k    Kind
		want string
	}{
		{Vanilla, "原版"}, {LegacyFabric, "Legacy Fabric"}, {Fabric, "Fabric"}, {Quilt, "Quilt"}, {Forge, "Forge"}, {NeoForge, "NeoForge"}, {Cleanroom, "Cleanroom"},
		{Kind("liteloader"), "liteloader"},
	} {
		if got := tc.k.Name(); got != tc.want {
			t.Errorf("%q.Name() = %q, want %q", tc.k, got, tc.want)
		}
	}
}
