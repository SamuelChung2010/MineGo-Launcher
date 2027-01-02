package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SamuelChung2010/MineGo/core/account"
	"github.com/SamuelChung2010/MineGo/core/download"
	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/install"
	"github.com/SamuelChung2010/MineGo/core/instance"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/netx"
	"github.com/SamuelChung2010/MineGo/core/platform"
	"github.com/SamuelChung2010/MineGo/core/task"
)

// TestIntegrationEndToEnd takes a Core built by New through a player's first
// session, against the fake Mojang and a fake Java runtime, with no network
// (L2): download, settings, versions, Java, install, launch.
//
// A step runs once the modules it needs are wired into New. Until then it
// skips and says which task it waits for; a step that needs an earlier one
// skips when that one did not pass. A module task that wires its module
// makes its step pass (docs/TESTING.md §7).
func TestIntegrationEndToEnd(t *testing.T) {
	e := newE2E(t)
	e.step(t, "download", nil, e.download)
	e.step(t, "settings", nil, e.settings)
	e.step(t, "versions", nil, e.versions)
	e.step(t, "java", nil, e.javaRuntimes)
	// The install writes to the game root the settings step chose.
	e.step(t, "install", []string{"settings"}, e.install)
	e.step(t, "launch", []string{"install"}, e.launch)
}

// e2e is one run of TestIntegrationEndToEnd.
type e2e struct {
	w    *fakeWorld
	java fakeRuntime
	plat platform.Platform
	deps Deps
	s    *service
	rec  *recorder
	// root is the game root that the settings step chooses.
	root string
	// player is the offline name that the settings step chooses.
	player string

	current string
	// why holds, for each step run, "" when it passed, else why it did not.
	why map[string]string
}

func newE2E(t *testing.T) *e2e {
	dir := t.TempDir()
	e := &e2e{
		w:      newFakeWorld(t),
		java:   newFakeRuntime(t, "21.0.8"),
		plat:   platform.Current(),
		root:   filepath.Join(dir, ".minecraft"),
		player: "E2EPlayer",
		why:    make(map[string]string),
	}
	e.deps = Deps{
		MicrosoftClientID: "fixture", Secrets: fixtureSecrets{},
		Platform: e.plat,
		Paths:    Paths{Data: filepath.Join(dir, "data"), Cache: filepath.Join(dir, "cache")},
		HTTP:     e.w.client,
	}
	// Java discovery reads JAVA_HOME (package java).
	t.Setenv("JAVA_HOME", e.java.Home)
	s, err := newService(e.deps)
	if err != nil {
		t.Fatal(err)
	}
	e.s = s
	seedOwner(t, e)
	e.rec = record(t, s)
	return e
}

// step runs fn as the subtest name, unless a step it needs did not pass.
func (e *e2e) step(t *testing.T, name string, needs []string, fn func(*testing.T)) {
	e.current = name
	e.why[name] = "failed"
	t.Run(name, func(t *testing.T) {
		for _, n := range needs {
			if why := e.why[n]; why != "" {
				e.why[name] = why
				t.Skipf("needs the %s step, which %s", n, why)
			}
		}
		fn(t)
		if !t.Failed() {
			e.why[name] = ""
		}
	})
}

// skipUnwired skips the current step when err says that a module it needs
// is not wired into New yet.
func (e *e2e) skipUnwired(t *testing.T, err error) {
	t.Helper()
	if ni := (*notImplementedError)(nil); errors.As(err, &ni) {
		e.why[e.current] = "waits for " + ni.needs
		t.Skip(e.why[e.current])
	}
}

// runTask waits for task id to end, skips the step when the task failed
// because its module is not wired yet, and returns the events of the task
// and its subtasks, its terminal event last.
func (e *e2e) runTask(t *testing.T, id task.ID) []event.Event {
	t.Helper()
	evs := e.rec.waitEnd(t, id)
	e.skipUnwired(t, e.s.tasks.Wait(t.Context(), id))
	return evs
}

// download: until the installer is wired (tasks #7 and #15), the download
// engine that New wired fetches the files of a version in a task, as the
// installer will. One server error is retried (download Retries), progress
// adds up, and a new Core, as after a restart, finds every file in place
// without a request.
func (e *e2e) download(t *testing.T) {
	root := t.TempDir()
	files := e.w.release.files(e.plat)
	var total int64
	for _, f := range files {
		total += f.Size
	}
	e.w.failNext(t, e.w.release.Client.URL, 1)
	before := e.w.requestsTotal()

	reports := make(chan download.Report, 1)
	id := e.s.tasks.Start("下载 "+e.w.release.ID, func(h task.Handle) error {
		r, err := e.s.downloads.Fetch(h.Context(), downloads(root, files), h)
		reports <- r
		return err
	})
	evs := e.runTask(t, id)
	end := evs[len(evs)-1]
	if end.Kind != event.TaskFinished {
		t.Fatalf("the download ended with %s: %+v", end.Kind, end.Err)
	}
	for _, r := range (<-reports).Results {
		if r.Skipped || r.Err != nil {
			t.Errorf("%s: skipped %v, error %v; want it downloaded", r.Path, r.Skipped, r.Err)
		}
	}
	checkFiles(t, root, files)
	if got := e.w.requestsFor(t, e.w.release.Client); got != 2 {
		t.Errorf("client jar: %d requests, want 2 (a server error, then the retry)", got)
	}
	if got := e.w.requestsTotal() - before; got != len(files)+1 {
		t.Errorf("%d requests for %d files, want one each and the retry", got, len(files))
	}
	n := int64(len(files))
	if p := end.Progress; p.Items != n || p.ItemsTotal != n || p.Bytes != total || p.BytesTotal != total {
		t.Errorf("final progress %+v, want %d of %d files and %d of %d bytes", p, n, n, total, total)
	}
	var last event.Progress
	for _, ev := range evs {
		if ev.Kind == event.TaskProgress {
			if ev.Progress.Items < last.Items || ev.Progress.Bytes < last.Bytes {
				t.Errorf("progress went back from %+v to %+v", last, ev.Progress)
			}
			last = ev.Progress
		}
	}

	again, err := newService(e.deps)
	if err != nil {
		t.Fatal(err)
	}
	before = e.w.requestsTotal()
	ctx := t.Context()
	report, err := again.downloads.Fetch(ctx, downloads(root, files), task.Nop(ctx))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range report.Results {
		if !r.Skipped {
			t.Errorf("after a restart %s was not skipped: %+v", r.Path, r)
		}
	}
	if got := e.w.requestsTotal() - before; got != 0 {
		t.Errorf("after a restart: %d requests, want none", got)
	}
}

// settings: the choices the later steps need are saved under Paths.Data, so
// a new Core reads them back.
func (e *e2e) settings(t *testing.T) {
	s, err := e.s.Settings()
	e.skipUnwired(t, err)
	if err != nil {
		t.Fatal(err)
	}
	s.GameRoot = e.root
	s.OfflineName = e.player
	s.JavaPath = e.java.Java
	err = e.s.SaveSettings(s)
	e.skipUnwired(t, err)
	if err != nil {
		t.Fatal(err)
	}
	again, err := newService(e.deps)
	if err != nil {
		t.Fatal(err)
	}
	got, err := again.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if got.GameRoot != e.root || got.OfflineName != e.player || got.JavaPath != e.java.Java {
		t.Errorf("a new Core reads root %q, name %q, Java %q; want %q, %q, %q",
			got.GameRoot, got.OfflineName, got.JavaPath, e.root, e.player, e.java.Java)
	}
}

// versions: the version list comes from the fake Mojang's manifest, fetched
// once through the injected client. The manifest is cached under Paths.Cache,
// so a new Core, as after a restart, lists the same versions without a
// request.
func (e *e2e) versions(t *testing.T) {
	before := e.w.requestsTotal()
	list, err := e.s.Versions(t.Context())
	e.skipUnwired(t, err)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.w.requestsTotal() - before; got != 1 {
		t.Errorf("%d requests for the version list, want 1 (the manifest)", got)
	}
	e.checkVersions(t, list)

	again, err := newService(e.deps)
	if err != nil {
		t.Fatal(err)
	}
	before = e.w.requestsTotal()
	if list, err = again.Versions(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := e.w.requestsTotal() - before; got != 0 {
		t.Errorf("after a restart: %d requests for the version list, want none (the cached manifest)", got)
	}
	e.checkVersions(t, list)
}

// checkVersions checks a version list taken before the install step.
func (e *e2e) checkVersions(t *testing.T, list *VersionList) {
	t.Helper()
	if list.LatestRelease != e.w.release.ID || list.LatestSnapshot != e.w.snapshot.ID {
		t.Errorf("latest release %q and snapshot %q, want %q and %q",
			list.LatestRelease, list.LatestSnapshot, e.w.release.ID, e.w.snapshot.ID)
	}
	var ids []string
	for _, v := range list.Available {
		ids = append(ids, v.ID)
	}
	if want := []string{e.w.snapshot.ID, e.w.release.ID}; !slices.Equal(ids, want) {
		t.Errorf("available %q, want %q (the manifest, newest first)", ids, want)
	}
	for _, v := range list.Installed {
		if v.ID == e.w.release.ID {
			t.Errorf("%s is listed as installed before the install step", v.ID)
		}
	}
}

// java: discovery finds the fake runtime in JAVA_HOME.
func (e *e2e) javaRuntimes(t *testing.T) {
	runtimes, err := e.s.JavaRuntimes(t.Context())
	e.skipUnwired(t, err)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.Stat(e.java.Java)
	if err != nil {
		t.Fatal(err)
	}
	for _, rt := range runtimes {
		if info, err := os.Stat(rt.Java); err != nil || !os.SameFile(info, want) {
			continue
		}
		if rt.Major != 21 || rt.Version != "21.0.8" || rt.Arch != e.plat.Arch {
			t.Errorf("the runtime in JAVA_HOME is listed as %+v, want Java 21.0.8 for %s", rt, e.plat.Arch)
		}
		return
	}
	t.Errorf("JavaRuntimes does not list the runtime in JAVA_HOME (%s): %+v", e.java.Home, runtimes)
}

// install: Install puts the release and every file it needs on this
// platform under the game root, reporting progress; installing it again
// downloads nothing.
func (e *e2e) install(t *testing.T) {
	v := e.w.release
	files := v.files(e.plat)
	evs := e.runTask(t, e.s.Install(v.ID))
	if end := evs[len(evs)-1]; end.Kind != event.TaskFinished {
		t.Fatalf("the install ended with %s: %+v", end.Kind, end.Err)
	}
	checkFiles(t, e.root, files)
	checkFileCounts(t, evs)
	var js meta.ClientJSON
	readJSON(t, filepath.Join(e.root, filepath.FromSlash(v.JSON.Path)), &js)
	if js.ID != v.ID {
		t.Errorf("the installed version JSON has ID %q, want %q", js.ID, v.ID)
	}
	if !slices.ContainsFunc(evs, func(ev event.Event) bool {
		return ev.Kind == event.TaskProgress && ev.Progress.BytesTotal > 0
	}) {
		t.Error("the install reported no byte total")
	}
	list, err := e.s.Versions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(list.Installed, func(iv meta.InstalledVersion) bool { return iv.ID == v.ID && iv.Complete }) {
		t.Errorf("Versions lists %+v as installed, want %s complete", list.Installed, v.ID)
	}

	before := e.w.requestsFor(t, files...)
	evs = e.runTask(t, e.s.Install(v.ID))
	if end := evs[len(evs)-1]; end.Kind != event.TaskFinished {
		t.Fatalf("installing again ended with %s: %+v", end.Kind, end.Err)
	}
	if got := e.w.requestsFor(t, files...) - before; got != 0 {
		t.Errorf("installing again made %d file requests, want none", got)
	}
}

// launch: an instance of the release starts the fake Java from the settings
// with the offline player; the game's output arrives as events of its
// session, which ends with a clean exit: game.exited with exit code 0 and no
// Err (docs/TESTING.md §7). The fake Java exits with status 1 when the main
// class is not on the class path or an entry of the class path is missing;
// checkGameRun then makes sure that the game ran the release's main class
// with the release's client jar on the class path.
func (e *e2e) launch(t *testing.T) {
	in := instance.Instance{ID: "e2e", Name: "E2E", VersionID: e.w.release.ID}
	err := e.s.SaveInstance(t.Context(), in)
	e.skipUnwired(t, err)
	if err != nil {
		t.Fatal(err)
	}
	evs := e.runTask(t, e.s.Launch(in.ID))
	if end := evs[len(evs)-1]; end.Kind != event.TaskFinished {
		t.Fatalf("the launch ended with %s: %+v", end.Kind, end.Err)
	}
	// The only game session of the test is the one this launch started.
	evs = e.rec.waitFor(t, "the game's start", func(ev event.Event) bool { return ev.Kind == event.GameStarted })
	session := evs[len(evs)-1].TaskID
	evs = e.rec.waitFor(t, "the game's exit", func(ev event.Event) bool {
		return ev.Kind == event.GameExited && ev.TaskID == session
	})
	var lines []string
	for _, ev := range evs {
		if ev.Kind == event.GameLog && ev.TaskID == session && ev.Log != nil {
			lines = append(lines, ev.Log.Text)
		}
	}
	if exit := evs[len(evs)-1]; !cleanExit(exit) {
		t.Errorf("game %s exited with %q, error %+v; want exit code 0 and no error\nits log: %q", session, exit.Message, exit.Err, lines)
	}
	for _, want := range []string{"Setting user: " + e.player, "Stopping!"} {
		if !slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, want) }) {
			t.Errorf("the log of game %s %q has no %q", session, lines, want)
		}
	}
	var run gameRun
	readJSON(t, filepath.Join(e.root, "fakejava-run.json"), &run)
	for _, problem := range checkGameRun(run, e.w.release, e.root) {
		t.Error(problem)
	}
	if i := slices.Index(run.Args, "--username"); i < 0 || i+1 >= len(run.Args) || run.Args[i+1] != e.player {
		t.Errorf("the game ran with %q, want --username %s", run.Args, e.player)
	}
}

// exitCode finds the exit code in the Message of a game.exited event: "exit
// status N" or "exit N" (docs/TESTING.md §7). cmd/minego-cli reads it the
// same way.
var exitCode = regexp.MustCompile(`\bexit (?:status )?(-?\d+)\b`)

// cleanExit reports whether a game.exited event says the game exited with
// code 0 and carries no Err.
func cleanExit(ev event.Event) bool {
	m := exitCode.FindStringSubmatch(ev.Message)
	if ev.Err != nil || m == nil {
		return false
	}
	code, err := strconv.Atoi(m[1])
	return err == nil && code == 0
}

// gameRun is what the fake Java records about a launch in fakejava-run.json.
type gameRun struct {
	Args      []string `json:"args"`
	MainClass string   `json:"mainClass"`
	ClassPath []string `json:"classPath"`
}

// checkGameRun returns what is wrong with a game run of version v from the
// game root: the main class must be v's, and v's client jar must be on the
// class path. The fake Java alone cannot tell: a launch of a library's class,
// without the client jar, finds its main class too. A relative class path
// entry is taken from root, the fake Java's working directory.
func checkGameRun(run gameRun, v fakeVersion, root string) []string {
	var problems []string
	if run.MainClass != v.MainClass {
		problems = append(problems, fmt.Sprintf("the game ran the main class %q, want the version's %q", run.MainClass, v.MainClass))
	}
	client, err := os.Stat(filepath.Join(root, filepath.FromSlash(v.Client.Path)))
	if err != nil {
		return append(problems, fmt.Sprintf("the version's client jar: %v", err))
	}
	if !slices.ContainsFunc(run.ClassPath, func(entry string) bool {
		if !filepath.IsAbs(entry) {
			entry = filepath.Join(root, entry)
		}
		fi, err := os.Stat(entry)
		return err == nil && os.SameFile(fi, client)
	}) {
		problems = append(problems, fmt.Sprintf("the class path %q lacks the version's client jar %s", run.ClassPath, v.Client.Path))
	}
	return problems
}

// checkGameRun rejects the launches that the fake Java accepts though they
// did not run the version's game: a library's class as the main class, and
// a class path without the client jar (Codex's second review of PR #25).
func TestCheckGameRun(t *testing.T) {
	v := newFakeWorld(t).release
	root := t.TempDir()
	install := func(f fakeFile) string {
		t.Helper()
		name := filepath.Join(root, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		return name
	}
	client := install(v.Client)
	i := slices.IndexFunc(v.common, func(f fakeFile) bool { return strings.HasSuffix(f.Path, "/core-lib-1.0.jar") })
	if i < 0 {
		t.Fatal("the fake world has no core-lib")
	}
	lib := install(v.common[i])
	relClient := filepath.FromSlash(v.Client.Path)

	for _, tc := range []struct {
		name string
		run  gameRun
		want []string // in the problems, one each
	}{
		{"the version's game", gameRun{MainClass: v.MainClass, ClassPath: []string{lib, client}}, nil},
		{"relative class path", gameRun{MainClass: v.MainClass, ClassPath: []string{relClient}}, nil},
		{"a library's class", gameRun{MainClass: "com.example.e2e.Lib", ClassPath: []string{lib, client}},
			[]string{`main class "com.example.e2e.Lib"`}},
		{"no client jar", gameRun{MainClass: v.MainClass, ClassPath: []string{lib}},
			[]string{"lacks the version's client jar"}},
		{"a library's class without the client jar", gameRun{MainClass: "com.example.e2e.Lib", ClassPath: []string{lib}},
			[]string{`main class "com.example.e2e.Lib"`, "lacks the version's client jar"}},
	} {
		problems := checkGameRun(tc.run, v, root)
		if len(problems) != len(tc.want) {
			t.Errorf("%s: problems %q, want %d", tc.name, problems, len(tc.want))
			continue
		}
		for j, want := range tc.want {
			if !strings.Contains(problems[j], want) {
				t.Errorf("%s: problem %q lacks %q", tc.name, problems[j], want)
			}
		}
	}
}

// The launch step's exit rule: exit code 0, written "exit status 0" or
// "exit 0", and no Err.
func TestCleanExit(t *testing.T) {
	for _, tc := range []struct {
		exit event.Event
		want bool
	}{
		{event.Event{Message: "exit status 0"}, true},
		{event.Event{Message: "正常退出 (exit 0)"}, true},
		{event.Event{Message: "exit status 1"}, false},
		{event.Event{Message: "signal: killed"}, false},
		{event.Event{}, false},
		{event.Event{Message: "exit status 0", Err: &event.ErrorInfo{Code: "game.crashed"}}, false},
	} {
		if got := cleanExit(tc.exit); got != tc.want {
			t.Errorf("cleanExit(Message %q, Err %v) = %v, want %v", tc.exit.Message, tc.exit.Err, got, tc.want)
		}
	}
}

func readJSON(t testing.TB, name string, v any) {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

// The fake Java answers like a JDK's java, so that Java discovery and the
// game launch can be tested with it (tasks #5 and #9).
func TestIntegrationFakeJava(t *testing.T) {
	rt := newFakeRuntime(t, "1.8.0_412")
	dir := t.TempDir()
	java := func(args ...string) (stdout, stderr string, code int) {
		t.Helper()
		var out, errOut bytes.Buffer
		cmd := exec.CommandContext(t.Context(), rt.Java, args...)
		cmd.Dir, cmd.Stdout, cmd.Stderr = dir, &out, &errOut
		err := cmd.Run()
		if ee := (*exec.ExitError)(nil); errors.As(err, &ee) {
			return out.String(), errOut.String(), ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return out.String(), errOut.String(), 0
	}

	_, stderr, code := java("-XshowSettings:properties", "-version")
	for _, want := range []string{
		`openjdk version "1.8.0_412"`, "java.version = 1.8.0_412", "java.specification.version = 1.8",
		"java.vendor = MineGo e2e", "java.home = ",
	} {
		if code != 0 || !strings.Contains(stderr, want) {
			t.Errorf("-version: status %d, stderr lacks %q:\n%s", code, want, stderr)
		}
	}
	// The same directory, though maybe spelled differently (short names on
	// Windows, symbolic links on macOS).
	_, home, _ := strings.Cut(stderr, "java.home = ")
	home, _, _ = strings.Cut(home, "\n")
	want, err := os.Stat(rt.Home)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.Stat(strings.TrimSpace(home)); err != nil || !os.SameFile(got, want) {
		t.Errorf("java.home %q, want %s", home, rt.Home)
	}

	// The main class in a jar, and in a directory of classes.
	const mainClass = "net.minecraft.client.main.Main"
	classFile := "net/minecraft/client/main/Main.class"
	lib := filepath.Join(dir, "lib.jar")
	other := filepath.Join(dir, "other.jar")
	classes := filepath.Join(dir, "classes")
	notJar := filepath.Join(dir, "lib.txt")
	err = os.WriteFile(lib, zipBytes(t, map[string]string{classFile: "fake class"}), 0o644)
	if err == nil {
		err = os.WriteFile(other, zipBytes(t, map[string]string{"com/example/e2e/Lib.class": "fake class"}), 0o644)
	}
	if err == nil {
		err = os.MkdirAll(filepath.Join(classes, filepath.Dir(filepath.FromSlash(classFile))), 0o755)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(classes, filepath.FromSlash(classFile)), []byte("fake class"), 0o644)
	}
	if err == nil {
		err = os.WriteFile(notJar, []byte("not a jar"), 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
	cp := func(entries ...string) string { return strings.Join(entries, string(os.PathListSeparator)) }

	game := []string{"-Xmx2G", "-cp", cp(other, lib), mainClass, "--username", "Steve", "--version", "e2e"}
	stdout, stderr, code := java(game...)
	if code != 0 || !strings.Contains(stdout, "Setting user: Steve") || !strings.Contains(stdout, "Stopping!") {
		t.Errorf("game: status %d, stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	var run gameRun
	readJSON(t, filepath.Join(dir, "fakejava-run.json"), &run)
	if !slices.Equal(run.Args, game) || run.MainClass != mainClass || !slices.Equal(run.ClassPath, []string{other, lib}) {
		t.Errorf("recorded %+v, want arguments %q, main class %s, class path %q", run, game, mainClass, []string{other, lib})
	}
	if _, stderr, code := java("-classpath", classes, mainClass); code != 0 {
		t.Errorf("main class in a directory: status %d, stderr:\n%s", code, stderr)
	}
	readJSON(t, filepath.Join(dir, "fakejava-run.json"), &run)
	if run.MainClass != mainClass || !slices.Equal(run.ClassPath, []string{classes}) {
		t.Errorf("recorded %+v, want main class %s, class path %q", run, mainClass, []string{classes})
	}

	// Launches that java would refuse, or whose class path names a missing
	// file. (A launch of the wrong game that java would run is for
	// checkGameRun to reject.)
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"no class path", []string{mainClass}}, // the working directory has no classes
		{"main class not on the class path", []string{"-cp", other, mainClass}},
		{"wrong main class", []string{"-cp", lib, "net.minecraft.client.Main"}},
		{"missing class path entry", []string{"-cp", cp(lib, filepath.Join(dir, "missing.jar")), mainClass}},
		{"class path entry not a jar", []string{"-cp", cp(lib, notJar), mainClass}},
	} {
		class := tc.args[len(tc.args)-1]
		_, stderr, code := java(tc.args...)
		if code != 1 || !strings.Contains(stderr, "Error: Could not find or load main class "+class) {
			t.Errorf("%s: status %d, stderr:\n%s\nwant status 1 and java's error", tc.name, code, stderr)
		}
	}
}

// The fake Mojang serves what its metadata advertises, in the shape package
// meta reads.
func TestIntegrationFakeMojang(t *testing.T) {
	w := newFakeWorld(t)
	get := func(f fakeFile) []byte {
		t.Helper()
		resp, err := w.client.Get(f.URL)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %s, %v", f.URL, resp.Status, err)
		}
		if sum := sha1Hex(data); (f.SHA1 != "" && sum != f.SHA1) || (f.Size != 0 && int64(len(data)) != f.Size) {
			t.Errorf("%s: %d bytes with SHA-1 %s, want %d bytes with %s", f.URL, len(data), sum, f.Size, f.SHA1)
		}
		return data
	}

	for _, host := range []string{"piston-meta.mojang.com", "launchermeta.mojang.com"} {
		var m meta.VersionManifest
		if err := json.Unmarshal(get(fakeFile{URL: "https://" + host + manifestPath}), &m); err != nil {
			t.Fatal(err)
		}
		if m.Latest.Release != w.release.ID || m.Latest.Snapshot != w.snapshot.ID || len(m.Versions) != 2 {
			t.Errorf("%s manifest: %+v", host, m)
		}
	}
	for _, v := range []fakeVersion{w.release, w.snapshot} {
		var js meta.ClientJSON
		if err := json.Unmarshal(get(v.JSON), &js); err != nil {
			t.Fatalf("%s: %v", v.ID, err)
		}
		if js.ID != v.ID || js.MainClass != v.MainClass || js.Downloads["client"].SHA1 != v.Client.SHA1 || js.AssetIndex == nil ||
			js.JavaVersion == nil || js.JavaVersion.MajorVersion != 21 || js.Arguments == nil || len(js.Libraries) != 4 {
			t.Errorf("%s: version JSON %+v", v.ID, js)
		}
		for _, osName := range []platform.OS{platform.Windows, platform.Linux, platform.MacOS} {
			files := v.files(platform.Platform{OS: osName, Arch: platform.X86_64})
			if len(files) != 8 {
				t.Errorf("%s on %s: %d files, want 8", v.ID, osName, len(files))
			}
			for _, f := range files {
				get(f)
			}
		}
	}
	resp, err := w.client.Get("https://piston-data.mojang.com/missing")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("a missing file: %s, want 404", resp.Status)
	}
}

// TestIntegrationBMCLAPIMirrorAndFallback verifies that Core prefers BMCLAPI
// for metadata and game files and falls back to official Mojang endpoints on
// HTTP errors (404/500), checksum mismatches, or complete mirror outages.
func TestIntegrationBMCLAPIMirrorAndFallback(t *testing.T) {
	const bmclHost = "bmclapi2.bangbang93.com"
	officialHosts := []string{
		"launchermeta.mojang.com",
		"piston-meta.mojang.com",
		"piston-data.mojang.com",
		"libraries.minecraft.net",
		"resources.download.minecraft.net",
	}

	t.Run("mirror_healthy", func(t *testing.T) {
		e := newE2E(t)
		e.settings(t)
		v := e.w.release
		ctx := t.Context()

		if _, err := e.s.Versions(ctx); err != nil {
			t.Fatalf("Versions: %v", err)
		}
		evs := e.runTask(t, e.s.Install(v.ID))
		if end := evs[len(evs)-1]; end.Kind != event.TaskFinished {
			t.Fatalf("Install ended with %s: %+v", end.Kind, end.Err)
		}
		checkFiles(t, e.root, v.files(e.plat))

		if got := e.w.requestsForHost(bmclHost); got == 0 {
			t.Fatalf("expected requests to %s, got 0", bmclHost)
		}
		for _, h := range officialHosts {
			if got := e.w.requestsForHost(h); got != 0 {
				t.Errorf("healthy mirror: official host %s received %d requests, want 0", h, got)
			}
		}

		// Verify Result.Source for every planned file points to BMCLAPI.
		freshRoot := filepath.Join(t.TempDir(), ".minecraft")
		plan, err := e.s.installer.Plan(ctx, install.Request{
			VersionID: v.ID,
			Root:      freshRoot,
			Platform:  e.plat,
		})
		if err != nil {
			t.Fatalf("Plan: %v", err)
		}
		report, err := e.s.downloads.Fetch(ctx, plan.Files, task.Nop(ctx))
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		for _, r := range report.Results {
			if r.Skipped || r.Err != nil {
				t.Errorf("%s: skipped=%v err=%v", r.Path, r.Skipped, r.Err)
				continue
			}
			if !strings.HasPrefix(r.Source, netx.DefaultBMCLAPIBase+"/") {
				t.Errorf("%s: Source = %q, want prefix %q", r.Path, r.Source, netx.DefaultBMCLAPIBase+"/")
			}
		}

		// Changing GameRoot via SaveSettings must keep using BMCLAPI.
		cfg, err := e.s.Settings()
		if err != nil {
			t.Fatal(err)
		}
		cfg.GameRoot = freshRoot
		if err := e.s.SaveSettings(cfg); err != nil {
			t.Fatal(err)
		}
		// Force a fresh manifest fetch by removing the disk cache and rebuilding via SaveSettings.
		_ = os.RemoveAll(filepath.Join(e.deps.Paths.Cache, "meta"))
		cfg.GameRoot = filepath.Join(t.TempDir(), ".minecraft-2")
		if err := e.s.SaveSettings(cfg); err != nil {
			t.Fatal(err)
		}
		beforeBMCL := e.w.requestsForHost(bmclHost)
		if _, err := e.s.Versions(ctx); err != nil {
			t.Fatalf("Versions after GameRoot change: %v", err)
		}
		if e.w.requestsForHost(bmclHost) <= beforeBMCL {
			t.Errorf("Versions after GameRoot change did not hit %s", bmclHost)
		}
		if got := e.w.requestsForHost("launchermeta.mojang.com"); got != 0 {
			t.Errorf("Versions after GameRoot change hit official host %d times", got)
		}
	})

	t.Run("mirror_partial_failures_fallback", func(t *testing.T) {
		e := newE2E(t)
		e.settings(t)
		v := e.w.release
		ctx := t.Context()

		// Inject 404 on version JSON mirror, 500 on a library mirror, and
		// corrupt payload (SHA-1 mismatch) on client jar + an asset object mirror.
		mirrorJSON := netx.BMCLAPI.Candidates(v.JSON.URL)[0]
		e.w.setStatus(t, mirrorJSON, http.StatusNotFound)

		var libFile, assetFile fakeFile
		for _, f := range v.files(e.plat) {
			if libFile.URL == "" && strings.HasPrefix(f.Path, "libraries/") {
				libFile = f
			}
			if assetFile.URL == "" && strings.HasPrefix(f.Path, "assets/objects/") {
				assetFile = f
			}
		}
		if libFile.URL == "" || assetFile.URL == "" {
			t.Fatalf("missing test library or asset in fakeWorld")
		}
		mirrorLib := netx.BMCLAPI.Candidates(libFile.URL)[0]
		mirrorAsset := netx.BMCLAPI.Candidates(assetFile.URL)[0]
		mirrorClient := netx.BMCLAPI.Candidates(v.Client.URL)[0]

		e.w.setStatus(t, mirrorLib, http.StatusInternalServerError)
		e.w.corruptURL(t, mirrorAsset, []byte("corrupted-asset-bytes"))
		e.w.corruptURL(t, mirrorClient, []byte("corrupted-client-jar"))

		evs := e.runTask(t, e.s.Install(v.ID))
		if end := evs[len(evs)-1]; end.Kind != event.TaskFinished {
			t.Fatalf("Install with partial mirror failures ended with %s: %+v", end.Kind, end.Err)
		}
		checkFiles(t, e.root, v.files(e.plat))

		// Verify Result.Source directly: broken mirror files fell back to
		// official URLs while healthy files still came from BMCLAPI.
		freshRoot := filepath.Join(t.TempDir(), ".minecraft")
		plan, err := e.s.installer.Plan(ctx, install.Request{
			VersionID: v.ID,
			Root:      freshRoot,
			Platform:  e.plat,
		})
		if err != nil {
			t.Fatalf("Plan: %v", err)
		}
		report, err := e.s.downloads.Fetch(ctx, plan.Files, task.Nop(ctx))
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		expectOfficial := map[string]string{
			filepath.Join(freshRoot, filepath.FromSlash(libFile.Path)):   libFile.URL,
			filepath.Join(freshRoot, filepath.FromSlash(assetFile.Path)): assetFile.URL,
			filepath.Join(freshRoot, filepath.FromSlash(v.Client.Path)):  v.Client.URL,
		}
		sawMirror := 0
		sawOfficial := 0
		for _, r := range report.Results {
			if r.Skipped || r.Err != nil {
				t.Errorf("%s: skipped=%v err=%v", r.Path, r.Skipped, r.Err)
				continue
			}
			if wantURL, fallback := expectOfficial[r.Path]; fallback {
				if r.Source != wantURL {
					t.Errorf("%s: fallback Source = %q, want official %q", r.Path, r.Source, wantURL)
				}
				sawOfficial++
			} else {
				if !strings.HasPrefix(r.Source, netx.DefaultBMCLAPIBase+"/") {
					t.Errorf("%s: healthy Source = %q, want BMCLAPI", r.Path, r.Source)
				}
				sawMirror++
			}
		}
		if sawOfficial != len(expectOfficial) || sawMirror == 0 {
			t.Errorf("sawOfficial=%d (want %d), sawMirror=%d (want >0)", sawOfficial, len(expectOfficial), sawMirror)
		}
	})

	t.Run("mirror_completely_down_fallback", func(t *testing.T) {
		e := newE2E(t)
		e.settings(t)
		v := e.w.release
		ctx := t.Context()

		e.w.setHostDown(bmclHost, true)

		if _, err := e.s.Versions(ctx); err != nil {
			t.Fatalf("Versions with mirror down: %v", err)
		}
		evs := e.runTask(t, e.s.Install(v.ID))
		if end := evs[len(evs)-1]; end.Kind != event.TaskFinished {
			t.Fatalf("Install with mirror down ended with %s: %+v", end.Kind, end.Err)
		}
		checkFiles(t, e.root, v.files(e.plat))

		if got := e.w.requestsForHost(bmclHost); got == 0 {
			t.Errorf("expected mirror attempts to %s even while down, got 0", bmclHost)
		}

		freshRoot := filepath.Join(t.TempDir(), ".minecraft")
		plan, err := e.s.installer.Plan(ctx, install.Request{
			VersionID: v.ID,
			Root:      freshRoot,
			Platform:  e.plat,
		})
		if err != nil {
			t.Fatalf("Plan: %v", err)
		}
		report, err := e.s.downloads.Fetch(ctx, plan.Files, task.Nop(ctx))
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		for _, r := range report.Results {
			if r.Skipped || r.Err != nil {
				t.Errorf("%s: skipped=%v err=%v", r.Path, r.Skipped, r.Err)
				continue
			}
			if strings.HasPrefix(r.Source, netx.DefaultBMCLAPIBase+"/") {
				t.Errorf("%s: Source = %q while mirror is down", r.Path, r.Source)
			}
		}
	})
}

// The default build must satisfy the real ownership check, even with fake Java.
type fixtureSecrets map[string]string

func (s fixtureSecrets) Get(k string) (string, error) { return s[k], nil }
func (s fixtureSecrets) Set(k, v string) error        { s[k] = v; return nil }
func (s fixtureSecrets) Delete(k string) error        { delete(s, k); return nil }

func seedOwner(t *testing.T, e *e2e) {
	t.Helper()
	a := seedAccount(t, e, "00000000-0000-4000-8000-000000000001", "Alex")
	if err := e.s.BindOffline(t.Context(), e.player, a.ID); err != nil {
		t.Fatal(err)
	}
}

// seedAccount signs in a made-up Microsoft account.
func seedAccount(t *testing.T, e *e2e, uuid, name string) account.Account {
	t.Helper()
	a := account.Account{Kind: account.Microsoft, ID: "msa:" + uuid, UUID: uuid, Name: name, Verified: true, ExpiresAt: time.Now().Add(time.Hour)}
	st, err := account.NewFileStore(filepath.Join(e.deps.Paths.Data, accountsFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Save(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{"Profile": a, "Refresh": "fixture-private-refresh", "Access": "fixture-private-access"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.deps.Secrets.Set("fixture/"+a.ID, string(raw)); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestLaunchAfterOwnerRemoval(t *testing.T) {
	e := newE2E(t)
	e.settings(t)
	list, err := e.s.Accounts(t.Context())
	if err != nil || len(list) != 2 || !list[0].Verified {
		t.Fatal("missing owner")
	}
	if err := e.s.RemoveAccount(t.Context(), list[0].ID); err != nil {
		t.Fatal(err)
	}
	id := e.s.Launch(e.w.release.ID)
	if err := e.s.tasks.Wait(t.Context(), id); !errors.Is(err, account.ErrOwnershipRequired) {
		t.Fatalf("launch: %v", err)
	}
	if e.w.requestsTotal() != 0 {
		t.Fatal("download began before ownership check")
	}
}

// Another MineGo gives the name to another account while the game downloads.
func TestLaunchAfterOwnerChange(t *testing.T) {
	e := newE2E(t)
	e.settings(t)
	list, err := e.s.Accounts(t.Context())
	if err != nil || len(list) != 2 {
		t.Fatal("missing owner")
	}
	before := list[0].ID
	after := seedAccount(t, e, "00000000-0000-4000-8000-000000000002", "Other").ID
	other, err := newService(e.deps)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	e.w.server.Config.Handler = http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		once.Do(func() {
			if err := errors.Join(other.RemoveOffline(t.Context(), e.player, before), other.BindOffline(t.Context(), e.player, after)); err != nil {
				t.Error(err)
			}
		})
		e.w.serve(rw, r)
	})
	err = e.s.tasks.Wait(t.Context(), e.s.Launch(e.w.release.ID))
	if err == nil || !strings.Contains(err.Error(), "请重新点启动") {
		t.Fatalf("launch: %v", err)
	}
	// Started again, it plays with the new owner.
	if err := e.s.tasks.Wait(t.Context(), e.s.Launch(e.w.release.ID)); err != nil {
		t.Fatal(err)
	}
	e.rec.waitFor(t, "the game's exit", func(ev event.Event) bool { return ev.Kind == event.GameExited })
}

func TestMicrosoftLaunchDoesNotPublishSecrets(t *testing.T) {
	e := newE2E(t)
	e.settings(t)
	cfg, err := e.s.Settings()
	if err != nil {
		t.Fatal(err)
	}
	list, err := e.s.Accounts(t.Context())
	if err != nil || len(list) != 2 {
		t.Fatal("missing owner")
	}
	cfg.MicrosoftID = list[0].ID
	if err := e.s.SaveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	id := e.s.Launch(e.w.release.ID)
	if err := e.s.tasks.Wait(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	events := e.rec.waitFor(t, "game exit", func(ev event.Event) bool { return ev.Kind == event.GameExited })
	logs, err := json.Marshal([]any{events, e.s.Tasks(), list})
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{settingsFile, accountsFile} {
		data, err := os.ReadFile(filepath.Join(e.deps.Paths.Data, file))
		if err != nil {
			t.Fatal(err)
		}
		logs = append(logs, data...)
	}
	if bytes.Contains(logs, []byte("fixture-private")) {
		t.Fatal("credential in events, game logs, tasks, settings or accounts")
	}
}

// Simulate the entire pre-approval flow, including a server echoing secrets
// in its diagnostic body. Only the device callback may see the user code.
type registrationTransport struct{}

func (registrationTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	status := http.StatusOK
	var body string
	switch r.URL.Path {
	case "/consumers/oauth2/v2.0/devicecode":
		body = `{"user_code":"SHOW-ONLY","device_code":"private-poll","verification_uri":"https://microsoft.com/link","expires_in":900,"interval":1}`
	case "/consumers/oauth2/v2.0/token":
		body = `{"access_token":"private-ms","refresh_token":"private-refresh"}`
	case "/user/authenticate":
		body = `{"Token":"private-xbl"}`
	case "/xsts/authorize":
		body = `{"Token":"private-xsts","DisplayClaims":{"xui":[{"uhs":"42"}]}}`
	case "/authentication/login_with_xbox":
		status = http.StatusForbidden
		body = `{"errorMessage":"Invalid app registration private-ms private-refresh private-xbl private-xsts"}`
	default:
		return nil, errors.New("unexpected login request")
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
}

func TestIntegrationRegistrationDenialRedactsEvents(t *testing.T) {
	deps := testDeps(t)
	deps.MicrosoftClientID = "test-app"
	secrets := fixtureSecrets{}
	deps.Secrets = secrets
	deps.HTTP = &http.Client{Transport: registrationTransport{}}
	svc, err := newService(deps)
	if err != nil {
		t.Fatal(err)
	}
	rec := record(t, svc)
	var shown account.DeviceCode
	id := svc.LoginMicrosoft(func(code account.DeviceCode) { shown = code })
	if err := svc.tasks.Wait(t.Context(), id); !errors.Is(err, account.ErrAppNotAuthorized) {
		t.Fatalf("login: %v", err)
	}
	if shown.Code != "SHOW-ONLY" || len(secrets) != 0 {
		t.Fatal("device code missing or denied credentials retained")
	}
	raw, err := json.Marshal([]any{rec.waitEnd(t, id), svc.Tasks()})
	if err != nil || bytes.Contains(raw, []byte("private-")) || bytes.Contains(raw, []byte("SHOW-ONLY")) || !bytes.Contains(raw, []byte("应用尚未获得 Minecraft API 授权")) {
		t.Fatal("unsafe or missing task error")
	}
}
