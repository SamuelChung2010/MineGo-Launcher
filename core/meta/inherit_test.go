package meta

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
)

func mustRawJSON(t *testing.T, src string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(src), &m); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	return m
}

func TestResolveInheritanceMultiLevel(t *testing.T) {
	// 3-level chain: custom-modpack -> fabric-loader -> 26.3
	docs := map[string]map[string]any{
		"26.3": mustRawJSON(t, `{
			"id": "26.3",
			"type": "release",
			"mainClass": "net.minecraft.client.main.Main",
			"assets": "34",
			"downloads": {
				"client": {"sha1": "base-sha", "size": 100, "url": "https://example.invalid/base.jar"}
			},
			"libraries": [
				{"name": "org.ow2.asm:asm:9.6"},
				{"name": "com.google.guava:guava:33.0"},
				{"name": "org.slf4j:slf4j-api:2.0.17"}
			],
			"arguments": {
				"jvm": ["-cp", "${classpath}"],
				"game": ["--username", "${auth_player_name}"]
			}
		}`),
		"fabric-loader": mustRawJSON(t, `{
			"id": "fabric-loader",
			"inheritsFrom": "26.3",
			"type": "release",
			"mainClass": "net.fabricmc.loader.impl.launch.knot.KnotClient",
			"downloads": {
				"client": {"sha1": "ignored-child-sha", "size": 1, "url": "https://example.invalid/ignored.jar"}
			},
			"libraries": [
				{"name": "org.ow2.asm:asm:9.10.1"},
				{"name": "net.fabricmc:fabric-loader:0.20.1"}
			],
			"arguments": {
				"jvm": ["-DFabricMcEmu=net.minecraft.client.main.Main"]
			}
		}`),
		"custom-pack": mustRawJSON(t, `{
			"id": "custom-pack",
			"inheritsFrom": "fabric-loader",
			"type": "release",
			"libraries": [
				{"name": "org.ow2.asm:asm:9.11"},
				{"name": "com.example:pack-helper:1.0"}
			],
			"arguments": {
				"jvm": ["-Dpack=1"],
				"game": ["--packFlag"]
			}
		}`),
	}

	load := func(_ context.Context, id string) (map[string]any, error) {
		doc, ok := docs[id]
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrVersionNotFound, id)
		}
		return doc, nil
	}

	resolved, err := ResolveInheritance(context.Background(), "custom-pack", load)
	if err != nil {
		t.Fatalf("ResolveInheritance: %v", err)
	}

	if resolved.ID != "custom-pack" {
		t.Errorf("ID = %q, want custom-pack", resolved.ID)
	}
	if resolved.MainClass != "net.fabricmc.loader.impl.launch.knot.KnotClient" {
		t.Errorf("MainClass = %q, want fabric MainClass", resolved.MainClass)
	}
	if resolved.Assets != "34" {
		t.Errorf("Assets = %q, want 34", resolved.Assets)
	}
	// Parent downloads are preserved (A2 semantics).
	if resolved.Downloads["client"].SHA1 != "base-sha" {
		t.Errorf("Downloads[client].SHA1 = %q, want base-sha", resolved.Downloads["client"].SHA1)
	}

	// Libraries: child first, then middle (minus asm), then base (minus asm).
	wantLibs := []string{
		"org.ow2.asm:asm:9.11",
		"com.example:pack-helper:1.0",
		"net.fabricmc:fabric-loader:0.20.1",
		"com.google.guava:guava:33.0",
		"org.slf4j:slf4j-api:2.0.17",
	}
	gotLibs := make([]string, len(resolved.Libraries))
	for i, l := range resolved.Libraries {
		gotLibs[i] = l.Name
	}
	if !slices.Equal(gotLibs, wantLibs) {
		t.Errorf("libraries = %v, want %v", gotLibs, wantLibs)
	}

	// Arguments: base first, then middle, then child.
	var gotJVM []string
	for _, a := range resolved.Arguments.JVM {
		gotJVM = append(gotJVM, a.Value...)
	}
	wantJVM := []string{"-cp", "${classpath}", "-DFabricMcEmu=net.minecraft.client.main.Main", "-Dpack=1"}
	if !slices.Equal(gotJVM, wantJVM) {
		t.Errorf("jvm args = %v, want %v", gotJVM, wantJVM)
	}

	var gotGame []string
	for _, a := range resolved.Arguments.Game {
		gotGame = append(gotGame, a.Value...)
	}
	wantGame := []string{"--username", "${auth_player_name}", "--packFlag"}
	if !slices.Equal(gotGame, wantGame) {
		t.Errorf("game args = %v, want %v", gotGame, wantGame)
	}

	// Ensure original base doc was not mutated by MergeRaw.
	if baseLibs := docs["26.3"]["libraries"].([]any); len(baseLibs) != 3 {
		t.Errorf("base doc libraries mutated: len=%d", len(baseLibs))
	}
}

func TestResolveInheritanceLoaderShapes(t *testing.T) {
	// Forge 1.12.2 shape: replaces legacy minecraftArguments and overrides log4j.
	docs := map[string]map[string]any{
		"1.12.2": mustRawJSON(t, `{
			"id": "1.12.2",
			"type": "release",
			"mainClass": "net.minecraft.client.main.Main",
			"minecraftArguments": "--username ${auth_player_name} --version ${version_name}",
			"libraries": [
				{"name": "org.apache.logging.log4j:log4j-api:2.8.1"},
				{"name": "com.mojang:patchy:1.3.9"}
			]
		}`),
		"1.12.2-forge": mustRawJSON(t, `{
			"id": "1.12.2-forge",
			"inheritsFrom": "1.12.2",
			"type": "release",
			"mainClass": "net.minecraft.launchwrapper.Launch",
			"minecraftArguments": "--username ${auth_player_name} --tweakClass net.minecraftforge.fml.common.launcher.FMLTweaker",
			"libraries": [
				{"name": "net.minecraftforge:forge:1.12.2-14.23.5.2864"},
				{"name": "org.apache.logging.log4j:log4j-api:2.15.0"}
			]
		}`),
	}

	resolved, err := ResolveInheritance(context.Background(), "1.12.2-forge", func(_ context.Context, id string) (map[string]any, error) {
		return docs[id], nil
	})
	if err != nil {
		t.Fatalf("ResolveInheritance: %v", err)
	}
	if resolved.MainClass != "net.minecraft.launchwrapper.Launch" {
		t.Errorf("MainClass = %q", resolved.MainClass)
	}
	if resolved.MinecraftArguments != "--username ${auth_player_name} --tweakClass net.minecraftforge.fml.common.launcher.FMLTweaker" {
		t.Errorf("MinecraftArguments = %q", resolved.MinecraftArguments)
	}
	wantLibs := []string{
		"net.minecraftforge:forge:1.12.2-14.23.5.2864",
		"org.apache.logging.log4j:log4j-api:2.15.0",
		"com.mojang:patchy:1.3.9",
	}
	gotLibs := make([]string, len(resolved.Libraries))
	for i, l := range resolved.Libraries {
		gotLibs[i] = l.Name
	}
	if !slices.Equal(gotLibs, wantLibs) {
		t.Errorf("libraries = %v, want %v", gotLibs, wantLibs)
	}
}

func TestResolveInheritanceCycleDetection(t *testing.T) {
	tests := []struct {
		name      string
		start     string
		graph     map[string]string
		wantChain []string
	}{
		{
			name:      "self cycle",
			start:     "a",
			graph:     map[string]string{"a": "a"},
			wantChain: []string{"a", "a"},
		},
		{
			name:      "two node cycle",
			start:     "a",
			graph:     map[string]string{"a": "b", "b": "a"},
			wantChain: []string{"a", "b", "a"},
		},
		{
			name:      "three node cycle",
			start:     "a",
			graph:     map[string]string{"a": "b", "b": "c", "c": "a"},
			wantChain: []string{"a", "b", "c", "a"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			load := func(_ context.Context, id string) (map[string]any, error) {
				return map[string]any{"id": id, "inheritsFrom": tc.graph[id]}, nil
			}
			_, err := ResolveInheritance(context.Background(), tc.start, load)
			if !errors.Is(err, ErrCircularInheritance) {
				t.Fatalf("err = %v, want ErrCircularInheritance", err)
			}
			var ce *CircularInheritanceError
			if !errors.As(err, &ce) {
				t.Fatalf("expected *CircularInheritanceError, got %T", err)
			}
			if !slices.Equal(ce.Chain, tc.wantChain) {
				t.Errorf("chain = %v, want %v", ce.Chain, tc.wantChain)
			}
			var coded interface{ ErrorCode() string }
			if !errors.As(err, &coded) || coded.ErrorCode() != "meta.circular_inheritance" {
				t.Errorf("ErrorCode = %v, want meta.circular_inheritance", coded)
			}
		})
	}
}

func TestResolveInheritanceDepthLimit(t *testing.T) {
	load := func(_ context.Context, id string) (map[string]any, error) {
		var n int
		_, _ = fmt.Sscanf(id, "v%d", &n)
		return map[string]any{"id": id, "inheritsFrom": fmt.Sprintf("v%d", n+1)}, nil
	}
	_, err := ResolveInheritance(context.Background(), "v0", load)
	if !errors.Is(err, ErrCircularInheritance) {
		t.Fatalf("expected ErrCircularInheritance on depth limit, got %v", err)
	}
}

func TestStandaloneRuntime(t *testing.T) {
	parent := mustRawJSON(t, `{"id":"base","mainClass":"vanilla","javaVersion":{"majorVersion":8},
	"libraries":[{"name":"legacy:lwjgl:2"}],"logging":{"client":{}},
	"assets":"index","assetIndex":{"id":"index","sha1":"hash","url":"index.json","size":30},
	"downloads":{"client":{"url":"base.jar","sha1":"hash","size":20},"server":{"url":"server.jar"}}}`)
	child := mustRawJSON(t, `{"id":"child","inheritsFrom":"base","jar":"base","minegoStandalone":true,
	"mainClass":"custom","javaVersion":{"majorVersion":26},"minecraftArguments":"--custom",
	"libraries":[{"name":"current:lwjgl:3"}],"downloads":{"client":{"url":"other.jar"}}}`)
	resolve := func() (*ClientJSON, error) {
		return ResolveInheritance(t.Context(), "child", func(_ context.Context, id string) (map[string]any, error) {
			if id == "base" {
				return parent, nil
			}
			return child, nil
		})
	}
	v, err := resolve()
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Libraries) != 1 || v.Libraries[0].Name != "current:lwjgl:3" || v.JavaVersion.MajorVersion != 26 ||
		v.Logging != nil || v.Assets != "index" || len(v.Downloads) != 1 || v.Downloads["client"].URL != "base.jar" ||
		child["downloads"].(map[string]any)["client"].(map[string]any)["url"] != "other.jar" {
		t.Fatalf("standalone runtime: %+v", v)
	}
	for _, tc := range []struct {
		doc  map[string]any
		keys []string
	}{
		{parent, []string{"assets", "assetIndex", "downloads"}},
		{child, []string{"inheritsFrom", "jar", "mainClass", "javaVersion", "libraries", "minecraftArguments"}},
	} {
		for _, key := range tc.keys {
			old := tc.doc[key]
			delete(tc.doc, key)
			if _, err := resolve(); err == nil {
				t.Errorf("accepted missing %s.%s", tc.doc["id"], key)
			}
			tc.doc[key] = old
		}
	}
}
