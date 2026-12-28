package install

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/SamuelChung2010/MineGo/core/download"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/platform"
	"github.com/SamuelChung2010/MineGo/core/task"
)

type layerBatches struct {
	download.Engine
	batches [][]download.File
}

func (r *layerBatches) Fetch(ctx context.Context, files []download.File, h task.Handle) (download.Report, error) {
	r.batches = append(r.batches, append([]download.File(nil), files...))
	return r.Engine.Fetch(ctx, files, h)
}

func TestLayerFailureResumeAndRepair(t *testing.T) {
	body := []byte("loader library")
	f := newFixture(t, true, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/extra.jar" {
			return false
		}
		w.Write(body)
		return true
	})
	installer := f.inst.(*vanilla)
	rec := &layerBatches{Engine: installer.engine}
	installer.engine = rec
	id := f.req.VersionID + "-loader-1"
	rel := "org/example/extra/1/extra-1.jar"
	dir := f.local("versions/" + id)
	raw := fixtureJSON(t, map[string]any{"id": id, "inheritsFrom": f.req.VersionID, "customKey": "keep me", "libraries": []meta.Library{{Name: "org.example:extra:1", Downloads: &meta.LibraryDownloads{Artifact: &meta.LibraryArtifact{Path: rel, URL: "https://maven.example/extra.jar", SHA1: digest(body), Size: int64(len(body))}}}}})
	marker := filepath.Join(dir, ".incomplete")
	fail := true
	stop := errors.New("processor failed")
	f.req.Layer = &Layer{VersionID: id, TempDir: t.TempDir(), Prepare: func(_ context.Context, parent *meta.ClientJSON) (*LayerPlan, error) {
		if parent.ID != f.req.VersionID {
			t.Fatalf("parent %s", parent.ID)
		}
		assertFile(t, marker, []byte(pendingLayer))
		assertFile(t, f.local("versions/"+parent.ID+"/"+parent.ID+".jar"), []byte("client jar"))
		return &LayerPlan{VersionJSON: raw, Process: func(context.Context) error {
			assertFile(t, marker, []byte(pendingLayer))
			assertFile(t, f.local("libraries/"+rel), body)
			if fail {
				return stop
			}
			return nil
		}}, nil
	}}
	if err := f.install(t); !errors.Is(err, stop) {
		t.Fatalf("processor failure: %v", err)
	}
	if len(rec.batches) != 2 || len(rec.batches[1]) != 1 || rec.batches[1][0].Path != f.local("libraries/"+rel) {
		t.Fatalf("unexpected download batches: %+v", rec.batches)
	}
	assertFile(t, marker, []byte(pendingLayer))
	childReq := Request{Root: f.req.Root, VersionID: id, Platform: f.req.Platform}
	if err := installer.Install(t.Context(), childReq, task.Nop(t.Context())); err == nil {
		t.Fatal("repair cleared incomplete processors")
	}
	assertFile(t, marker, []byte(pendingLayer))
	fail = false
	if err := f.install(t); err != nil {
		t.Fatal(err)
	}
	assertAbsent(t, marker)
	assertFile(t, filepath.Join(dir, "natives", "lwjgl.dll"), []byte("lwjgl.dll"))
	if err := os.Remove(f.local("libraries/" + rel)); err != nil {
		t.Fatal(err)
	}
	if err := installer.Install(t.Context(), childReq, task.Nop(t.Context())); err != nil {
		t.Fatal(err)
	}
	assertFile(t, f.local("libraries/"+rel), body)
	assertFile(t, filepath.Join(dir, id+".json"), raw)
}

func TestLayerPlatform(t *testing.T) {
	for _, tc := range []struct {
		name   string
		target *platform.Platform
	}{
		{"default", nil}, {"override", &platform.Platform{OS: platform.MacOS, Arch: platform.ARM64}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, true, nil)
			f.req.Layer = &Layer{VersionID: "child", Prepare: func(context.Context, *meta.ClientJSON) (*LayerPlan, error) {
				return &LayerPlan{Platform: tc.target, VersionJSON: []byte(`{"id":"child","inheritsFrom":"1.12.2"}`)}, nil
			}}
			if err := f.install(t); err != nil {
				t.Fatal(err)
			}
			assertFile(t, f.local("versions/1.12.2/natives/lwjgl.dll"), []byte("lwjgl.dll"))
			path := f.local("versions/child/natives/lwjgl.dll")
			if tc.target == nil {
				assertFile(t, path, []byte("lwjgl.dll"))
			} else {
				assertAbsent(t, path)
			}
		})
	}
}
