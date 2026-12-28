package install

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/task"
)

func TestLayerGeneratedLibrary(t *testing.T) {
	f := newFixture(t, true, nil)
	const id = "forge-child"
	const name = "net.minecraftforge:forge:1.21.1-52.1.22:client"
	rel, err := meta.MavenPath(name)
	if err != nil {
		t.Fatal(err)
	}
	path := f.local("libraries/" + rel)
	data := []byte("patched")
	art := &meta.LibraryArtifact{URL: "minego:processor", Path: rel, Size: int64(len(data)), SHA1: digest(data)}
	raw := fixtureJSON(t, map[string]any{"id": id, "inheritsFrom": f.req.VersionID, "libraries": []meta.Library{{Name: name, Downloads: &meta.LibraryDownloads{Artifact: art}}}})
	outputs := map[string]string{}
	var write bool
	f.req.Layer = &Layer{VersionID: id, Prepare: func(context.Context, *meta.ClientJSON) (*LayerPlan, error) {
		return &LayerPlan{VersionJSON: raw, Generated: outputs, Process: func(context.Context) error {
			if !write {
				return nil
			}
			if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				return err
			}
			return os.WriteFile(path, data, 0644)
		}}, nil
	}}
	marker := f.local("versions/" + id + "/.incomplete")
	if err := f.install(t); err == nil || !strings.Contains(err.Error(), "undeclared processor output") {
		t.Fatalf("undeclared: %v", err)
	}
	outputs[path] = art.SHA1
	if err := f.install(t); err == nil || !strings.Contains(err.Error(), rel) {
		t.Fatalf("missing after processing: %v", err)
	}
	assertFile(t, marker, []byte(pendingLayer))
	write = true
	if err := f.install(t); err != nil {
		t.Fatal(err)
	}
	assertAbsent(t, marker)
	req := Request{Root: f.req.Root, Platform: f.req.Platform, VersionID: id}
	for _, verify := range []bool{true, false} {
		req.Verify = verify
		if err := f.inst.Install(t.Context(), req, task.Nop(t.Context())); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(path, []byte("corrupt"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.inst.Plan(t.Context(), req); err == nil || !strings.Contains(err.Error(), "SHA-1 mismatch") {
		t.Fatalf("damaged: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := f.inst.Install(t.Context(), req, task.Nop(t.Context())); err == nil || !strings.Contains(err.Error(), "reinstall") {
		t.Fatalf("missing before launch: %v", err)
	}
	if err := f.install(t); err != nil {
		t.Fatal(err)
	}
	assertFile(t, path, data)
}
