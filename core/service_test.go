package core

import (
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SamuelChung2010/MineGo/core/account"
	"github.com/SamuelChung2010/MineGo/core/content"
	"github.com/SamuelChung2010/MineGo/core/download"
	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/instance"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/modloader"
	"github.com/SamuelChung2010/MineGo/core/netx"
	"github.com/SamuelChung2010/MineGo/core/platform"
	"github.com/SamuelChung2010/MineGo/core/settings"
	"github.com/SamuelChung2010/MineGo/core/task"
)

// waitTimeout only turns a hang into a failure; nothing waits for it to pass.
const waitTimeout = 30 * time.Second

// testDeps are fake dependencies: temporary directories and an HTTP client
// that refuses every request, so a unit test can never reach the network.
func testDeps(t testing.TB) Deps {
	dir := t.TempDir()
	return Deps{
		Platform: platform.Platform{OS: platform.Linux, Arch: platform.X86_64},
		Paths:    Paths{Data: filepath.Join(dir, "data"), Cache: filepath.Join(dir, "cache")},
		HTTP:     &http.Client{Transport: noNetwork{}},
	}
}

type noNetwork struct{}

func (noNetwork) RoundTrip(r *http.Request) (*http.Response, error) {
	return nil, errors.New("unit tests have no network: " + r.URL.String())
}

func newTestService(t testing.TB) *service {
	t.Helper()
	s, err := newService(testDeps(t))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestContentDirectory(t *testing.T) {
	s := newTestService(t)
	cfg := settings.Defaults()
	cfg.GameRoot = t.TempDir()
	if err := s.SaveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	for _, isolated := range []bool{false, true} {
		in := instance.Instance{ID: "shared", Name: "Shared", VersionID: "1.21.4", Isolated: isolated}
		base := cfg.GameRoot
		if isolated {
			in.ID, in.Name = "isolated", "Isolated"
			base = filepath.Join(base, "versions", in.VersionID)
		}
		t.Run(in.ID, func(t *testing.T) {
			ctx := t.Context()
			if err := s.SaveInstance(ctx, in); err != nil {
				t.Fatal(err)
			}
			const world = "Test World"
			save := filepath.Join(base, "saves", world)
			if err := os.MkdirAll(save, 0o755); err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				typ         content.ProjectType
				world, path string
			}{
				{content.Mod, "", filepath.Join(base, "mods")},
				{content.ResourcePack, "", filepath.Join(base, "resourcepacks")},
				{content.Shader, "", filepath.Join(base, "shaderpacks")},
				{content.Datapack, world, filepath.Join(save, "datapacks")},
			} {
				if files, err := s.InstalledContent(ctx, in.ID, tc.typ, tc.world); err != nil || len(files) != 0 {
					t.Fatalf("InstalledContent(%s) = %v, %v", tc.typ, files, err)
				}
				if _, err := os.Stat(tc.path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("before opening %q: %v", tc.path, err)
				}
				for range 2 {
					got, err := s.ContentDirectory(ctx, in.ID, tc.typ, tc.world)
					if got != tc.path || err != nil {
						t.Fatalf("ContentDirectory(%s) = %q, %v, want %q", tc.typ, got, err, tc.path)
					}
					if info, err := os.Stat(got); err != nil || !info.IsDir() {
						t.Fatalf("expected directory at %q: %v", got, err)
					}
				}
			}
			for _, world := range []string{"", "missing"} {
				if got, err := s.ContentDirectory(ctx, in.ID, content.Datapack, world); err == nil || got != "" {
					t.Errorf("ContentDirectory(datapack, %q) = %q, %v, want error", world, got, err)
				}
			}
			if _, err := os.Stat(filepath.Join(base, "saves", "missing")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("before opening missing world: %v", err)
			}
		})
	}
}

// recorder keeps every event a subscription delivers, so a test can wait for
// an event without sleeping.
type recorder struct {
	mu      sync.Mutex
	events  []event.Event
	changed chan struct{} // receives after each batch
}

// record subscribes to api until the test ends.
func record(t testing.TB, api API) *recorder {
	t.Helper()
	sub := api.Subscribe(event.SubscribeOptions{Interval: time.Millisecond})
	r := &recorder{changed: make(chan struct{}, 1)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for batch := range sub.C() {
			r.mu.Lock()
			r.events = append(r.events, batch...)
			r.mu.Unlock()
			select {
			case r.changed <- struct{}{}:
			default:
			}
		}
	}()
	t.Cleanup(func() {
		sub.Close()
		<-done
	})
	return r
}

// waitFor returns the events recorded up to and including the first one that
// ok accepts.
func (r *recorder) waitFor(t testing.TB, what string, ok func(event.Event) bool) []event.Event {
	t.Helper()
	timeout := time.NewTimer(waitTimeout)
	defer timeout.Stop()
	for {
		r.mu.Lock()
		for i, ev := range r.events {
			if ok(ev) {
				evs := slices.Clone(r.events[:i+1])
				r.mu.Unlock()
				return evs
			}
		}
		r.mu.Unlock()
		select {
		case <-r.changed:
		case <-timeout.C:
			t.Fatalf("no event for %s within %v", what, waitTimeout)
		}
	}
}

// waitEnd waits for the end of task id and returns the events of the task
// and its subtasks, its terminal event last.
func (r *recorder) waitEnd(t testing.TB, id task.ID) []event.Event {
	t.Helper()
	evs := r.waitFor(t, "the end of task "+string(id), func(ev event.Event) bool {
		return ev.TaskID == string(id) && terminal(ev.Kind)
	})
	return slices.DeleteFunc(evs, func(ev event.Event) bool {
		return ev.TaskID != string(id) && !strings.HasPrefix(ev.TaskID, string(id)+".")
	})
}

func terminal(k event.Kind) bool {
	return k == event.TaskFinished || k == event.TaskFailed || k == event.TaskCancelled
}

func findTask(t testing.TB, api API, id task.ID) task.Info {
	t.Helper()
	for _, info := range api.Tasks() {
		if info.ID == id {
			return info
		}
	}
	t.Fatalf("Tasks() does not list %s", id)
	return task.Info{}
}

func TestNewChecksDeps(t *testing.T) {
	good := testDeps(t)
	if _, err := New(good); err != nil {
		t.Fatalf("New with complete deps: %v", err)
	}
	for name, change := range map[string]func(*Deps){
		"no platform":    func(d *Deps) { d.Platform = platform.Platform{} },
		"no arch":        func(d *Deps) { d.Platform.Arch = "" },
		"no data dir":    func(d *Deps) { d.Paths.Data = "" },
		"relative data":  func(d *Deps) { d.Paths.Data = "data" },
		"relative cache": func(d *Deps) { d.Paths.Cache = filepath.Join("..", "cache") },
	} {
		d := good
		change(&d)
		if api, err := New(d); err == nil || api != nil {
			t.Errorf("%s: New returned (%v, %v), want an error", name, api, err)
		}
	}
}

// Without an injected client, Core builds one that follows deps.Proxy, the
// system proxy the app passes in (audit T09: the evaluated library ignored
// proxies). The download engine New wires uses that client.
func TestNewDownloadsThroughInjectedProxy(t *testing.T) {
	var seen []string
	var mu sync.Mutex
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.String()) // a forward proxy sees the absolute URL
		mu.Unlock()
		io.WriteString(w, "via proxy")
	}))
	defer proxy.Close()
	proxyURL, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}

	deps := testDeps(t)
	deps.HTTP = nil
	deps.Proxy = func(*http.Request) (*url.URL, error) { return proxyURL, nil }
	s, err := newService(deps)
	if err != nil {
		t.Fatal(err)
	}
	const source = "http://files.minego.invalid/a.txt"
	dst := filepath.Join(t.TempDir(), "a.txt")
	ctx := t.Context()
	if _, err := s.downloads.Fetch(ctx, []download.File{{Path: dst, URLs: []string{source}, Size: 9, Required: true}}, task.Nop(ctx)); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "via proxy" {
		t.Fatalf("downloaded %q, %v", got, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(seen, []string{source}) {
		t.Fatalf("the proxy saw %q, want one request for %s", seen, source)
	}
}

// The version repository New wires uses the same client, so the manifest
// request goes through deps.Proxy too. The manifest URL is https, so the
// client asks the proxy for a tunnel; the test proxy refuses it, which keeps
// the test off the network and makes Versions fail.
// A renamed version keeps its loader: Versions reads it from the metadata.
func TestVersionsIdentifiesRenamedLoaders(t *testing.T) {
	s, root, deps := uninstallFixture(t)
	putGameFile(t, root, "versions/1.20.1/1.20.1.json", `{"id":"1.20.1"}`)
	for id, lib := range map[string]string{
		"a": "net.fabricmc:fabric-loader:0.16.10", "b": "net.minecraftforge:fmlloader:1.20.1-47.3.0",
		"c": "net.neoforged:forge:1.20.1-47.1.106", "d": "org.quiltmc:quilt-loader:0.26.0",
		"e": "net.legacyfabric:intermediary:1.8.9", "f": "com.cleanroommc:cleanroom:0.7.21-alpha",
	} {
		putGameFile(t, root, "versions/"+id+"/"+id+".json", `{"inheritsFrom":"1.20.1","libraries":[{"name":"`+lib+`"}]}`)
	}
	putGameFile(t, root, "versions/loop/loop.json", `{"inheritsFrom":"loop"}`)
	putGameFile(t, deps.Paths.Cache, "meta/version_manifest_v2.json", `{"versions":[]}`)
	list, err := s.Versions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, v := range list.Installed {
		got[v.ID] = v.GameVersion + " " + v.Loader
	}
	want := map[string]string{
		"1.20.1": "1.20.1 ", "a": "1.20.1 fabric", "b": "1.20.1 forge", "c": "1.20.1 neoforge", "d": "1.20.1 quilt",
		"e": "1.20.1 " + string(modloader.LegacyFabric), "f": "1.12.2 cleanroom", "loop": " ",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("installed versions: %v, want %v", got, want)
	}
}

func TestVersionsThroughInjectedProxy(t *testing.T) {
	var seen []string
	var mu sync.Mutex
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.Host)
		mu.Unlock()
		http.Error(w, "no tunnels in unit tests", http.StatusForbidden)
	}))
	defer proxy.Close()
	proxyURL, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := url.Parse(meta.DefaultManifestURL)
	if err != nil {
		t.Fatal(err)
	}

	deps := testDeps(t)
	deps.HTTP = nil
	deps.Proxy = func(*http.Request) (*url.URL, error) { return proxyURL, nil }
	s, err := newService(deps)
	if err != nil {
		t.Fatal(err)
	}
	if list, err := s.Versions(t.Context()); err == nil {
		t.Fatalf("Versions returned %+v through a proxy that refuses tunnels, want an error", list)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"CONNECT bmclapi2.bangbang93.com:443", "CONNECT " + manifest.Host + ":443"}; !slices.Equal(seen, want) {
		t.Fatalf("the proxy saw %q, want %q", seen, want)
	}
}

// The download engine's hash cache lives in Paths.Cache, so a new Core does
// not hash unchanged files again (audit T26). A file changed in place without
// a new size or modification time is the cache's known blind spot; here it
// shows that the second Core took the hash from the saved cache: hashing the
// file would have found a mismatch and tried to download it, which the test
// client refuses.
func TestNewKeepsHashCacheAcrossStarts(t *testing.T) {
	deps := testDeps(t)
	ctx := t.Context()
	dst := filepath.Join(t.TempDir(), "lib.jar")
	content := []byte("library content")
	if err := os.WriteFile(dst, content, 0o644); err != nil {
		t.Fatal(err)
	}
	files := []download.File{{
		Path:     dst,
		URLs:     []string{"https://libraries.minecraft.net/lib.jar"},
		Size:     int64(len(content)),
		Hash:     download.Hash{SHA1: sha1Hex(content)},
		Required: true,
	}}
	fetch := func() download.Report {
		t.Helper()
		s, err := newService(deps)
		if err != nil {
			t.Fatal(err)
		}
		report, err := s.downloads.Fetch(ctx, files, task.Nop(ctx))
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	if r := fetch(); !r.Results[0].Skipped {
		t.Fatalf("first start: %+v, want the verified file skipped", r.Results[0])
	}
	if _, err := os.Stat(filepath.Join(deps.Paths.Cache, hashCacheFile)); err != nil {
		t.Fatalf("no hash cache in Paths.Cache: %v", err)
	}

	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("LIBRARY CONTENT"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(dst, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if r := fetch(); !r.Results[0].Skipped {
		t.Fatalf("second start: %+v, want the file skipped on the saved hash", r.Results[0])
	}
}

func TestSubscribeTasksAndCancel(t *testing.T) {
	s := newTestService(t)
	var api API = s
	rec := record(t, api)
	// No API method runs long before tasks #7 and #15, so the test starts a
	// task on the manager New wired, as those methods will.
	id := s.tasks.Start("wait for cancel", func(h task.Handle) error {
		h.SetTotal(1, 10)
		<-h.Context().Done()
		return h.Context().Err()
	})
	rec.waitFor(t, "the totals of "+string(id), func(ev event.Event) bool {
		return ev.TaskID == string(id) && ev.Kind == event.TaskProgress && ev.Progress.ItemsTotal == 1
	})
	if info := findTask(t, api, id); info.State != task.Running || info.Progress.BytesTotal != 10 {
		t.Fatalf("running task: %+v", info)
	}

	if !api.Cancel(id) {
		t.Fatal("Cancel of a running task returned false")
	}
	evs := rec.waitEnd(t, id)
	if evs[0].Kind != event.TaskStarted || evs[0].Name != "wait for cancel" {
		t.Errorf("first event %+v, want TaskStarted with the name", evs[0])
	}
	if end := evs[len(evs)-1]; end.Kind != event.TaskCancelled {
		t.Fatalf("task ended with %s, want %s", end.Kind, event.TaskCancelled)
	}
	if info := findTask(t, api, id); info.State != task.Cancelled {
		t.Errorf("cancelled task: %+v", info)
	}
	if api.Cancel(id) {
		t.Error("Cancel of an ended task returned true")
	}
	if api.Cancel("t999") {
		t.Error("Cancel of an unknown task returned true")
	}
}

func TestSettingsAndInstancesPersistAcrossStarts(t *testing.T) {
	deps := testDeps(t)
	ctx := t.Context()
	root := filepath.Join(t.TempDir(), ".minecraft")

	api, err := New(deps)
	if err != nil {
		t.Fatal(err)
	}

	got, err := api.Settings()
	if err != nil {
		t.Fatalf("initial Settings: %v", err)
	}
	got.GameRoot = root
	got.OfflineName = "Steve"
	got.MaxMemoryMB = 4096
	if err := api.SaveSettings(got); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	in := instance.Instance{
		ID:        "inst-1.21.4",
		Name:      "Vanilla 1.21.4",
		VersionID: "1.21.4",
		Isolated:  true,
		JVMArgs:   []string{"-XX:+UseG1GC"},
	}
	if err := api.SaveInstance(ctx, in); err != nil {
		t.Fatalf("SaveInstance: %v", err)
	}

	again, err := New(deps)
	if err != nil {
		t.Fatal(err)
	}
	loadedSettings, err := again.Settings()
	if err != nil {
		t.Fatalf("reloaded Settings: %v", err)
	}
	if loadedSettings.GameRoot != root || loadedSettings.OfflineName != "Steve" || loadedSettings.MaxMemoryMB != 4096 {
		t.Errorf("reloaded Settings = %+v", loadedSettings)
	}
	instances, err := again.Instances(ctx)
	if err != nil {
		t.Fatalf("reloaded Instances: %v", err)
	}
	if len(instances) != 1 || instances[0].ID != in.ID || !instances[0].Isolated || !slices.Equal(instances[0].JVMArgs, in.JVMArgs) {
		t.Errorf("reloaded Instances = %+v", instances)
	}
}

// Reproduces PR #27 review suggestion 1: SaveSettings changing GameRoot on an
// existing Core must update the version repository so Versions sees installed
// versions under the new root, while reusing the disk-cached manifest without
// another HTTP request.
func TestSaveSettingsUpdatesVersionRepoGameRoot(t *testing.T) {
	w := newFakeWorld(t)
	deps := testDeps(t)
	deps.HTTP = w.client

	s, err := newService(deps)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()

	root := filepath.Join(t.TempDir(), ".minecraft")
	verDir := filepath.Join(root, "versions", w.release.ID)
	if err := os.MkdirAll(verDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(verDir, w.release.ID+".json"), []byte(`{"id":"`+w.release.ID+`","type":"release"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// Before SaveSettings, GameRoot is empty so Installed is empty.
	beforeReq := w.requestsTotal()
	list, err := s.Versions(ctx)
	if err != nil {
		t.Fatalf("Versions before SaveSettings: %v", err)
	}
	if len(list.Installed) != 0 {
		t.Fatalf("Installed before SaveSettings = %+v, want empty", list.Installed)
	}
	if got := w.requestsTotal() - beforeReq; got != 1 {
		t.Fatalf("initial Versions made %d requests, want 1", got)
	}

	// SaveSettings with GameRoot on the same service updates Versions.
	cfg, err := s.Settings()
	if err != nil {
		t.Fatal(err)
	}
	cfg.GameRoot = root
	if err := s.SaveSettings(cfg); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	beforeReq = w.requestsTotal()
	list, err = s.Versions(ctx)
	if err != nil {
		t.Fatalf("Versions after SaveSettings: %v", err)
	}
	if got := w.requestsTotal() - beforeReq; got != 0 {
		t.Errorf("Versions after GameRoot change made %d requests, want 0 (disk manifest cache)", got)
	}
	if !slices.ContainsFunc(list.Installed, func(iv meta.InstalledVersion) bool {
		return iv.ID == w.release.ID && iv.Complete
	}) {
		t.Errorf("Installed after SaveSettings = %+v, want %s complete", list.Installed, w.release.ID)
	}
}

func TestNewSurfacesCorruptSettingsOnce(t *testing.T) {
	deps := testDeps(t)
	if err := os.MkdirAll(deps.Paths.Data, 0o755); err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(deps.Paths.Data, settingsFile)
	if err := os.WriteFile(settingsPath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}

	api, err := New(deps)
	if err != nil {
		t.Fatalf("New with corrupt settings: %v", err)
	}
	if _, err := os.Stat(settingsPath + ".bak"); err != nil {
		t.Fatalf("corrupt settings backup missing: %v", err)
	}

	got, err := api.Settings()
	if !errors.Is(err, settings.ErrCorrupt) {
		t.Fatalf("first Settings() err = %v, want settings.ErrCorrupt", err)
	}
	if got != settings.Defaults() {
		t.Errorf("first Settings() = %+v, want Defaults", got)
	}

	got2, err := api.Settings()
	if err != nil {
		t.Fatalf("second Settings() err = %v, want nil", err)
	}
	if got2 != settings.Defaults() {
		t.Errorf("second Settings() = %+v, want Defaults", got2)
	}
}

func TestNewRecoversFromInvalidSavedProxyConfig(t *testing.T) {
	deps := testDeps(t)
	deps.HTTP = nil
	deps.Proxy = nil
	if err := os.MkdirAll(deps.Paths.Data, 0o755); err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(deps.Paths.Data, settingsFile)
	raw := []byte(`{"schema": 1, "network": {"proxyMode": "manual"}}`)
	if err := os.WriteFile(settingsPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	api, err := New(deps)
	if err != nil {
		t.Fatalf("New with invalid saved proxy config: %v", err)
	}
	bak, err := os.ReadFile(settingsPath + ".bak")
	if err != nil || string(bak) != string(raw) {
		t.Fatalf("backup = %q, err=%v; want %q", bak, err, raw)
	}
	got, err := api.Settings()
	if !errors.Is(err, settings.ErrCorrupt) {
		t.Fatalf("first Settings() err = %v, want settings.ErrCorrupt", err)
	}
	if got != settings.Defaults() {
		t.Errorf("first Settings() = %+v, want Defaults", got)
	}
	got2, err := api.Settings()
	if err != nil || got2 != settings.Defaults() {
		t.Errorf("second Settings() = (%+v, %v), want (Defaults, nil)", got2, err)
	}
}

func TestNewLoadsSettingsFromReadOnlyDir(t *testing.T) {
	deps := testDeps(t)
	if err := os.MkdirAll(deps.Paths.Data, 0o755); err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(deps.Paths.Data, settingsFile)
	if err := os.WriteFile(settingsPath, []byte(`{"schema": 1, "offlineName": "ReadOnly"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(deps.Paths.Data, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(deps.Paths.Data, 0o755) })

	if f, err := os.CreateTemp(deps.Paths.Data, "probe-*"); err == nil {
		name := f.Name()
		_ = f.Close()
		_ = os.Remove(name)
		t.Skip("filesystem does not enforce read-only directory permissions")
	}

	api, err := New(deps)
	if err != nil {
		t.Fatalf("New with read-only data dir: %v", err)
	}
	got, err := api.Settings()
	if err != nil {
		t.Fatalf("Settings from read-only data dir: %v", err)
	}
	if got.OfflineName != "ReadOnly" {
		t.Errorf("OfflineName = %q, want ReadOnly", got.OfflineName)
	}
}

type gatingTransport struct {
	next        http.RoundTripper
	gateURL     string
	gated       atomic.Bool
	released    atomic.Bool
	entered     chan struct{}
	release     chan struct{}
	bypassedErr atomic.Bool
}

func (g *gatingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.String() == g.gateURL {
		if g.gated.CompareAndSwap(false, true) {
			close(g.entered)
			<-g.release
		} else if !g.released.Load() {
			g.bypassedErr.Store(true)
		}
	} else if g.gated.Load() && !g.released.Load() {
		g.bypassedErr.Store(true)
	}
	return g.next.RoundTrip(r)
}

// Regression test for PR #34 re-review: switching GameRoot A -> B -> A while
// an install for A is in flight must keep A's per-root install lock so a
// second install on A waits instead of racing on .incomplete.
func TestInstallKeepsRootLockAcrossGameRootSwitch(t *testing.T) {
	w := newFakeWorld(t)
	gate := &gatingTransport{
		next:    w.client.Transport,
		gateURL: netx.BMCLAPI.Candidates(w.release.JSON.URL)[0],
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	deps := testDeps(t)
	deps.HTTP = &http.Client{Transport: gate}

	s, err := newService(deps)
	if err != nil {
		t.Fatal(err)
	}
	rec := record(t, s)
	ctx := t.Context()

	rootA := filepath.Join(t.TempDir(), "root-a")
	rootB := filepath.Join(t.TempDir(), "root-b")

	javaPath := newFakeRuntime(t, "21.0.8").Java
	setRoot := func(root string) {
		t.Helper()
		cfg, err := s.Settings()
		if err != nil {
			t.Fatal(err)
		}
		cfg.GameRoot = root
		cfg.JavaPath = javaPath
		if err := s.SaveSettings(cfg); err != nil {
			t.Fatal(err)
		}
	}

	setRoot(rootA)
	id1 := s.Install(w.release.ID)

	// Wait until install #1 holds rootA's lock, created .incomplete, and is
	// paused fetching the version JSON.
	select {
	case <-gate.entered:
	case <-time.After(waitTimeout):
		t.Fatal("timed out waiting for install #1 to reach version JSON fetch")
	}

	// Switch GameRoot A -> B -> A while install #1 is paused.
	setRoot(rootB)
	setRoot(rootA)

	// Start install #2 for the same version on rootA and wait until it enters
	// Install (Stage == "plan", right before lockRoot).
	id2 := s.Install(w.release.ID)
	rec.waitFor(t, "install #2 entering plan stage", func(ev event.Event) bool {
		return ev.TaskID == string(id2) && ev.Kind == event.TaskProgress && ev.Stage == "plan"
	})

	// Release install #1 and wait for both installs to finish.
	gate.released.Store(true)
	close(gate.release)

	end1 := rec.waitEnd(t, id1)
	end2 := rec.waitEnd(t, id2)
	if last := end1[len(end1)-1]; last.Kind != event.TaskFinished {
		t.Fatalf("install #1 ended with %s: %+v", last.Kind, last.Err)
	}
	if last := end2[len(end2)-1]; last.Kind != event.TaskFinished {
		t.Fatalf("install #2 ended with %s: %+v", last.Kind, last.Err)
	}
	if err := s.tasks.Wait(ctx, id1); err != nil {
		t.Fatalf("install #1 Wait: %v", err)
	}
	if err := s.tasks.Wait(ctx, id2); err != nil {
		t.Fatalf("install #2 Wait: %v", err)
	}
	if gate.bypassedErr.Load() {
		t.Fatal("install #2 sent HTTP requests while install #1 still held rootA's lock")
	}

	list, err := s.Versions(ctx)
	if err != nil {
		t.Fatalf("Versions: %v", err)
	}
	if !slices.ContainsFunc(list.Installed, func(iv meta.InstalledVersion) bool {
		return iv.ID == w.release.ID && iv.Complete
	}) {
		t.Errorf("Installed = %+v, want %s complete", list.Installed, w.release.ID)
	}
}

// Regression test for PR #34 re-review: when a second install targeting rootA
// is queued on rootA's lock and SaveSettings switches GameRoot to rootB before
// the first install finishes, the queued install must still resolve metadata
// from rootA's bound repository instead of reading rootB's local version JSON.
func TestQueuedInstallUsesBoundRootRepoAfterGameRootSwitch(t *testing.T) {
	w := newFakeWorld(t)
	gate := &gatingTransport{
		next:    w.client.Transport,
		gateURL: netx.BMCLAPI.Candidates(w.release.JSON.URL)[0],
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	deps := testDeps(t)
	deps.HTTP = &http.Client{Transport: gate}

	s, err := newService(deps)
	if err != nil {
		t.Fatal(err)
	}
	rec := record(t, s)
	ctx := t.Context()

	rootA := filepath.Join(t.TempDir(), "root-a")
	rootB := filepath.Join(t.TempDir(), "root-b")

	// Pre-populate rootB with a same-ID version JSON that has a distinct
	// mainClass. If the queued rootA install mistakenly resolves through rootB's
	// repository, rootA's written version JSON will get rootB's mainClass.
	resp, err := w.client.Get(w.release.JSON.URL)
	if err != nil {
		t.Fatal(err)
	}
	rawJSON, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	const wrongMainClass = "com.example.wrong.RootBMain"
	if !strings.Contains(string(rawJSON), w.release.MainClass) {
		t.Fatalf("release JSON does not contain expected mainClass %q", w.release.MainClass)
	}
	rootBJSON := strings.Replace(string(rawJSON), w.release.MainClass, wrongMainClass, 1)
	rootBVerDir := filepath.Join(rootB, "versions", w.release.ID)
	if err := os.MkdirAll(rootBVerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootBVerDir, w.release.ID+".json"), []byte(rootBJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	javaPath := newFakeRuntime(t, "21.0.8").Java
	setRoot := func(root string) {
		t.Helper()
		cfg, err := s.Settings()
		if err != nil {
			t.Fatal(err)
		}
		cfg.GameRoot = root
		cfg.JavaPath = javaPath
		if err := s.SaveSettings(cfg); err != nil {
			t.Fatal(err)
		}
	}

	setRoot(rootA)
	id1 := s.Install(w.release.ID)
	select {
	case <-gate.entered:
	case <-time.After(waitTimeout):
		t.Fatal("timed out waiting for install #1 to reach version JSON fetch")
	}

	// Queue install #2 for rootA and wait until it enters plan (bound to rootA,
	// queued behind install #1 on rootA's lock).
	id2 := s.Install(w.release.ID)
	rec.waitFor(t, "install #2 entering plan stage", func(ev event.Event) bool {
		return ev.TaskID == string(id2) && ev.Kind == event.TaskProgress && ev.Stage == "plan"
	})

	// Switch GameRoot to rootB before releasing install #1.
	setRoot(rootB)

	gate.released.Store(true)
	close(gate.release)

	end1 := rec.waitEnd(t, id1)
	end2 := rec.waitEnd(t, id2)
	if last := end1[len(end1)-1]; last.Kind != event.TaskFinished {
		t.Fatalf("install #1 ended with %s: %+v", last.Kind, last.Err)
	}
	if last := end2[len(end2)-1]; last.Kind != event.TaskFinished {
		t.Fatalf("install #2 ended with %s: %+v", last.Kind, last.Err)
	}
	if err := s.tasks.Wait(ctx, id1); err != nil {
		t.Fatalf("install #1 Wait: %v", err)
	}
	if err := s.tasks.Wait(ctx, id2); err != nil {
		t.Fatalf("install #2 Wait: %v", err)
	}
	if gate.bypassedErr.Load() {
		t.Fatal("install #2 sent HTTP requests while install #1 still held rootA's lock")
	}

	var written meta.ClientJSON
	readJSON(t, filepath.Join(rootA, "versions", w.release.ID, w.release.ID+".json"), &written)
	if written.MainClass != w.release.MainClass {
		t.Fatalf("rootA version JSON mainClass = %q, want %q (must not read from rootB)", written.MainClass, w.release.MainClass)
	}
}

func TestNewAppliesSavedProxyConfig(t *testing.T) {
	var seen []string
	var mu sync.Mutex
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.String())
		mu.Unlock()
		io.WriteString(w, "via saved manual proxy")
	}))
	defer proxy.Close()

	deps := testDeps(t)
	deps.HTTP = nil
	deps.Proxy = nil

	first, err := New(deps)
	if err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Network = netx.Config{
		ProxyMode: netx.ProxyManual,
		ProxyURL:  proxy.URL,
	}
	if err := first.SaveSettings(cfg); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	second, err := newService(deps)
	if err != nil {
		t.Fatal(err)
	}
	const source = "http://files.minego.invalid/saved-proxy.txt"
	dst := filepath.Join(t.TempDir(), "saved-proxy.txt")
	ctx := t.Context()
	if _, err := second.downloads.Fetch(ctx, []download.File{{Path: dst, URLs: []string{source}, Size: 22, Required: true}}, task.Nop(ctx)); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(seen, []string{source}) {
		t.Fatalf("saved manual proxy saw %q, want [%s]", seen, source)
	}
}

// Launch reports validation failures through both the event stream and Wait.
func TestLaunchReportsInvalidPlayer(t *testing.T) {
	s := newTestService(t)
	rec := record(t, s)
	id := s.Launch("inst-1.20.1")
	end := rec.waitEnd(t, id)
	last := end[len(end)-1]
	if last.Kind != event.TaskFailed || last.Err == nil || !strings.Contains(last.Err.Message, "offline player") {
		t.Fatalf("launch ended with %+v", last)
	}
	if info := findTask(t, s, id); info.State != task.Failed || info.Err == nil || info.Err.Message != last.Err.Message {
		t.Errorf("Tasks() shows %+v", info)
	}
	if err := s.tasks.Wait(t.Context(), id); !errors.Is(err, account.ErrInvalidName) {
		t.Errorf("Wait: %v, want invalid player name", err)
	}
}

func TestMapsAreSearchableButNotManaged(t *testing.T) {
	s := newTestService(t)
	cfg := settings.Defaults()
	cfg.GameRoot = t.TempDir()
	if err := s.SaveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	const id = "maps"
	if err := s.SaveInstance(ctx, instance.Instance{ID: id, Name: id, VersionID: "1.21"}); err != nil {
		t.Fatal(err)
	}
	if cats, err := s.ContentCategories(ctx, content.Map); err != nil || len(cats) != 7 {
		t.Fatalf("map categories: %v %v", cats, err)
	}
	_, listErr := s.InstalledContent(ctx, id, content.Map, "")
	_, dirErr := s.ContentDirectory(ctx, id, content.Map, "")
	for _, err := range []error{listErr, dirErr, s.SetContentEnabled(ctx, id, content.Map, "", "map.zip", false), s.DeleteContent(ctx, id, content.Map, "", "map.zip")} {
		if err == nil || !strings.Contains(err.Error(), "map management") {
			t.Errorf("expected map management error, got %v", err)
		}
	}
}
