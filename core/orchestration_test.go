package core

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/instance"
	"github.com/SamuelChung2010/MineGo/core/netx"
	"github.com/SamuelChung2010/MineGo/core/platform"
)

// Hold the first client transfer until its request is cancelled. Subsequent
// requests, including a retry in the same Core, go to the fake Mojang.
type interruptClient struct {
	next              http.RoundTripper
	url               string
	blocked           atomic.Bool
	entered, returned chan struct{}
}

func (c *interruptClient) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.String() == c.url && c.blocked.CompareAndSwap(false, true) {
		close(c.entered)
		defer close(c.returned)
		<-r.Context().Done()
		return nil, r.Context().Err()
	}
	return c.next.RoundTrip(r)
}

func TestIntegrationCancelAndResumeInstall(t *testing.T) {
	e := newE2E(t)
	e.settings(t)
	v := e.w.release
	gate := &interruptClient{next: e.w.client.Transport, url: netx.BMCLAPI.Candidates(v.Client.URL)[0], entered: make(chan struct{}), returned: make(chan struct{})}
	// The engine snapshots its transport at construction.
	e.deps.HTTP = &http.Client{Transport: gate}
	s, err := newService(e.deps)
	if err != nil {
		t.Fatal(err)
	}
	e.s = s
	e.rec = record(t, s)
	id := e.s.Install(v.ID)
	defer e.s.Cancel(id)
	select {
	case <-gate.entered:
	case <-time.After(waitTimeout):
		t.Fatal("client transfer did not start")
	}
	if !e.s.Cancel(id) {
		t.Fatal("install was not running")
	}
	evs := e.rec.waitEnd(t, id)
	if last := evs[len(evs)-1]; last.Kind != event.TaskCancelled {
		t.Fatalf("end: %+v", last)
	}
	if err := e.s.tasks.Wait(t.Context(), id); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	select {
	case <-gate.returned:
	default:
		t.Fatal("install ended before its request returned")
	}
	for _, info := range e.s.Tasks() {
		if !info.State.Done() {
			t.Fatalf("still running: %+v", info)
		}
	}
	marker := filepath.Join(e.root, "versions", v.ID, ".incomplete")
	if _, err := os.Stat(marker); err != nil {
		t.Fatal(err)
	}
	retry := e.s.Install(v.ID)
	if err := e.s.tasks.Wait(t.Context(), retry); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker after resume: %v", err)
	}
	checkFiles(t, e.root, v.files(e.plat))
	p := findTask(t, e.s, retry).Progress
	if p.BytesTotal <= 0 || p.Bytes != p.BytesTotal || p.Items != p.ItemsTotal {
		t.Fatalf("resumed top-level progress: %+v", p)
	}
}

func TestIntegrationLaunchRepairsIsolatedInstance(t *testing.T) {
	e := newE2E(t)
	e.settings(t)
	v := e.w.release
	if err := e.s.tasks.Wait(t.Context(), e.s.Install(v.ID)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(e.root, v.Client.Path)); err != nil {
		t.Fatal(err)
	}
	before := e.w.requestsFor(t, v.Client)
	cfg, err := e.s.Settings()
	if err != nil {
		t.Fatal(err)
	}
	cfg.JavaPath = filepath.Join(t.TempDir(), "missing-java")
	cfg.MaxMemoryMB = 512
	if err := e.s.SaveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	in := instance.Instance{ID: "isolated", Name: "Isolated", VersionID: v.ID, Isolated: true, JavaPath: e.java.Java, MaxMemoryMB: 768, JVMArgs: []string{"-Dminego.test=two words"}}
	if err := e.s.SaveInstance(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if err := e.s.tasks.Wait(t.Context(), e.s.Launch(in.ID)); err != nil {
		t.Fatal(err)
	}
	events := e.rec.waitFor(t, "isolated game exit", func(ev event.Event) bool { return ev.Kind == event.GameExited })
	if exit := events[len(events)-1]; !cleanExit(exit) {
		t.Fatalf("exit: %+v", exit)
	}
	if got := e.w.requestsFor(t, v.Client) - before; got != 1 {
		t.Fatalf("client repair requests: %d", got)
	}
	var run gameRun
	readJSON(t, filepath.Join(e.root, "versions", v.ID, "fakejava-run.json"), &run)
	if !slices.Contains(run.Args, "-Xmx768m") || slices.Contains(run.Args, "-Xmx512m") || !slices.Contains(run.Args, in.JVMArgs[0]) {
		t.Errorf("instance arguments: %q", run.Args)
	}
}

func TestIntegrationLaunchVersionID(t *testing.T) {
	e := newE2E(t)
	e.settings(t)
	if err := e.s.tasks.Wait(t.Context(), e.s.Launch(e.w.release.ID)); err != nil {
		t.Fatal(err)
	}
	events := e.rec.waitFor(t, "version game exit", func(ev event.Event) bool { return ev.Kind == event.GameExited })
	if exit := events[len(events)-1]; !cleanExit(exit) {
		t.Fatalf("exit: %+v", exit)
	}
}

func TestIntegrationManualJavaLaunch(t *testing.T) {
	e := newE2E(t)
	e.settings(t)
	ctx := t.Context()
	cfg, err := e.s.Settings()
	if err != nil {
		t.Fatal(err)
	}
	cfg.JavaPath = newFakeRuntime(t, "1.8.0_412").Java
	if err := e.s.SaveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	id := e.w.release.ID
	if err := e.s.tasks.Wait(ctx, e.s.Install(id)); err != nil {
		t.Fatalf("install with old Java: %v", err)
	}
	reject := func(id, current string) {
		t.Helper()
		err := e.s.tasks.Wait(ctx, e.s.Launch(id))
		for _, part := range []string{string(e.plat.Arch) + " Java 21", current, "自动选择", "指定符合要求的 Java"} {
			if err == nil || !strings.Contains(err.Error(), part) {
				t.Fatalf("launch %s: %v, want %q", id, err, part)
			}
		}
	}
	reject(id, "Java 8")
	// Windows ARM64 accepts all three known Java architectures. Exercise
	// the instance rejection there with a compatible but outdated x86 JDK.
	major := "21"
	if e.plat.OS == platform.Windows && e.plat.Arch == platform.ARM64 {
		major = "17"
	}
	wrong := platform.ARM64
	if e.plat.Arch == wrong {
		wrong = platform.X86
	}
	dir := t.TempDir()
	putGameFile(t, dir, "release", "JAVA_VERSION=\""+major+".0.1\"\nOS_ARCH=\""+string(wrong)+"\"\n")
	exe := "bin/java" + e.plat.ExecutableSuffix()
	putGameFile(t, dir, exe, "fixture")
	in := instance.Instance{ID: "manual", Name: "Manual", VersionID: id, JavaPath: filepath.Join(dir, exe)}
	if err := e.s.SaveInstance(ctx, in); err != nil {
		t.Fatal(err)
	}
	reject(in.ID, string(wrong)+" Java "+major)
	in.JavaPath = newFakeRuntime(t, "25.0.1").Java
	if err := e.s.SaveInstance(ctx, in); err != nil {
		t.Fatal(err)
	}
	if err := e.s.tasks.Wait(ctx, e.s.Launch(in.ID)); err != nil {
		t.Fatal(err)
	}
	events := e.rec.waitFor(t, "higher Java exit", func(ev event.Event) bool { return ev.Kind == event.GameExited })
	if !cleanExit(events[len(events)-1]) {
		t.Fatal("higher Java failed")
	}
}
