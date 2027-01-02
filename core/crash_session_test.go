package core

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SamuelChung2010/MineGo/core/crash"
	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/instance"
	"github.com/SamuelChung2010/MineGo/core/platform"
)

func readZip(t *testing.T, name string) map[string]string {
	t.Helper()
	z, err := zip.OpenReader(name)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	out := make(map[string]string)
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(b)
	}
	return out
}

// A game crashes: the report names the cause, and the zip holds this launch's
// files without anything personal.
func TestIntegrationCrashReport(t *testing.T) {
	e := newE2E(t)
	e.settings(t)
	home := filepath.Join(t.TempDir(), "private-person")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("USER", "private-person")
	t.Setenv("USERNAME", "private-person")

	in := instance.Instance{ID: "crash", Name: "Crash", VersionID: e.w.release.ID, Isolated: true}
	dir := filepath.Join(e.root, "versions", in.VersionID)
	crashDir := t.TempDir()
	personal := home + "/x private-person [--uuid, privateUUID, --xuid, privateXUID] C:\\Users\\private-person\\y --accessToken leakedToken123 \"refresh_token\":\"leakedToken123\" {\\\"refresh_token\\\":\\\"leakedToken123\\\"}"
	putGameFile(t, crashDir, "output.txt", "java.lang.OutOfMemoryError: Java heap space "+personal+"\n")
	putGameFile(t, crashDir, "logs/latest.log", "Mod ID: 'lib', Requested by: '"+"private-person"+"', Expected range: '1', Actual version: '[MISSING]'\n")
	putGameFile(t, crashDir, "crash-reports/crash-private-person-client.txt", "new report "+personal)
	putGameFile(t, crashDir, "hs_err_pid.log", "USERNAME=private-person\njava_command: "+personal)
	// Not from this launch.
	old := time.Now().Add(-time.Hour)
	for _, name := range []string{"crash-reports/crash-old-client.txt", "hs_err_pid1.log"} {
		putGameFile(t, dir, name, "old")
		if err := os.Chtimes(filepath.Join(dir, name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	in.JVMArgs = []string{"-Dfakejava.crash=" + crashDir}
	if err := e.s.SaveInstance(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if err := e.s.tasks.Wait(t.Context(), e.s.Launch(in.ID)); err != nil {
		t.Fatal(err)
	}
	evs := e.rec.waitFor(t, "the crash", func(ev event.Event) bool { return ev.Kind == event.GameExited })
	session := evs[len(evs)-1].TaskID

	r, err := e.s.CrashReport(t.Context(), session)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Crashed || len(r.Causes) != 2 || r.Causes[0].Kind != crash.MissingDependency || r.Causes[1].Kind != crash.OutOfMemory {
		t.Errorf("report = %+v", r)
	}
	if len(r.Causes) > 0 && !slices.Equal(r.Causes[0].Details, []string{"*** 需要 lib（1）"}) {
		t.Errorf("details = %q", r.Causes[0].Details)
	}

	out := filepath.Join(t.TempDir(), "报告.zip")
	if err := e.s.ExportCrashReport(t.Context(), session, out); err != nil {
		t.Fatal(err)
	}
	files := readZip(t, out)
	var names []string
	for name, text := range files {
		names = append(names, name)
		for _, private := range []string{"private-person", "leakedToken123", "privateUUID", "privateXUID", e.root} {
			if strings.Contains(name+text, private) {
				t.Errorf("%s has %q: %q", name, private, text)
			}
		}
	}
	slices.Sort(names)
	if want := []string{"crash-reports/crash-1.txt", "game-output.log", "hs_err.log", "info.txt", "logs/latest.log"}; !slices.Equal(names, want) {
		t.Errorf("files = %q, want %q", names, want)
	}
	for _, want := range []string{"游戏：" + in.VersionID, "加载器：无", "21.0.8", "退出状态：exit status 1", "missing-dependency"} {
		if !strings.Contains(files["info.txt"], want) {
			t.Errorf("info.txt has no %q: %s", want, files["info.txt"])
		}
	}

	// Nobody can write there, and the reason does not name the user.
	err = e.s.ExportCrashReport(t.Context(), session, filepath.Join(home, "missing", "x.zip"))
	if err == nil || strings.Contains(err.Error(), "private-person") {
		t.Errorf("a failed export says %v", err)
	}
	if err := e.s.ExportCrashReport(t.Context(), session, "relative.zip"); err == nil {
		t.Error("a relative path was accepted")
	}
	if _, err := e.s.CrashReport(t.Context(), "g99"); err == nil {
		t.Error("an unknown session has a report")
	}
}

func TestCollectReportsIsSafe(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	now := time.Now()
	g := &gameSession{started: now.Add(-time.Minute), ended: now.Add(time.Minute), facts: gameFacts{pid: 7, root: root, dir: root}}
	putGameFile(t, outside, "crash-secret.txt", "outside")
	uninstallLink(t, outside, filepath.Join(root, "crash-reports"))
	if got := collectReports(g); len(got) != 0 {
		t.Errorf("followed a link out of the game directory: %+v", got)
	}
	if err := os.Remove(filepath.Join(root, "crash-reports")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "crash-secret.txt"), filepath.Join(root, "logs", "latest.log")); err == nil {
		if got := collectReports(g); len(got) != 0 {
			t.Errorf("read a linked log: %+v", got)
		}
		if err := os.Remove(filepath.Join(root, "logs", "latest.log")); err != nil {
			t.Fatal(err)
		}
	}

	// Another name of a file elsewhere.
	if err := os.Link(filepath.Join(outside, "crash-secret.txt"), filepath.Join(root, "logs", "latest.log")); err == nil {
		if got := collectReports(g); len(got) != 1 || !got[0].failed || got[0].text != "" {
			t.Errorf("read a file linked elsewhere: %+v", got)
		}
		if err := os.Remove(filepath.Join(root, "logs", "latest.log")); err != nil {
			t.Fatal(err)
		}
	}

	// The game before this one wrote it just before this one started.
	putGameFile(t, root, "logs/latest.log", "previous game")
	g.facts.before = recentFiles(root, root, now)
	if got := collectReports(g); len(got) != 0 {
		t.Errorf("took the previous game's log: %+v", got)
	}
	putGameFile(t, root, "logs/latest.log", "previous game, still writing")
	if got := collectReports(g); len(got) != 0 {
		t.Errorf("took the log of a game that still runs: %+v", got)
	}
	// This game began its own, as games do.
	if err := os.Rename(filepath.Join(root, "logs", "latest.log"), filepath.Join(root, "logs", "old.log")); err != nil {
		t.Fatal(err)
	}
	putGameFile(t, root, "logs/latest.log", "own")
	if got := collectReports(g); len(got) != 1 || got[0].text != "own" {
		t.Errorf("missed the game's own log: %+v", got)
	}
	g.facts.before = nil
	// Another instance's log, inside the same root.
	putGameFile(t, root, "versions/other/logs/latest.log", "another instance")
	if err := os.RemoveAll(filepath.Join(root, "logs")); err != nil {
		t.Fatal(err)
	}
	uninstallLink(t, filepath.Join(root, "versions", "other", "logs"), filepath.Join(root, "logs"))
	if got := collectReports(g); len(got) != 0 {
		t.Errorf("followed a link to another instance's log: %+v", got)
	}
	if err := os.Remove(filepath.Join(root, "logs")); err != nil {
		t.Fatal(err)
	}
	uninstallLink(t, filepath.Join(root, "versions", "other"), filepath.Join(root, "versions", "alias"))
	linked := &gameSession{started: g.started, ended: g.ended, facts: gameFacts{root: root, dir: filepath.Join(root, "versions", "alias")}}
	if got := collectReports(linked); slices.ContainsFunc(got, func(f reportFile) bool { return f.text != "" }) {
		t.Errorf("took the log of an instance that is a link: %+v", got)
	}

	putGameFile(t, root, "logs/latest.log", strings.Repeat("0123456789abcde\n", 1<<19)) // 8 MiB
	for i := range 9 {
		name := fmt.Sprintf("crash-reports/crash-%d-client.txt", i)
		putGameFile(t, root, name, fmt.Sprint(i))
		at := now.Add(time.Duration(i) * time.Second)
		if err := os.Chtimes(filepath.Join(root, name), at, at); err != nil {
			t.Fatal(err)
		}
	}
	putGameFile(t, root, "crash-reports/notes.txt", "mine")
	got := collectReports(g)
	if len(got) != crashReportsMax+1 || got[0].text != "8" {
		t.Fatalf("%d files, first %q", len(got), got[0].name)
	}
	log := got[len(got)-1]
	if log.name != "logs/latest.log" || log.failed || len(log.text) > reportFileHead+reportFileTail+100 || !strings.Contains(log.text, "中间省略") {
		t.Errorf("%s: %d bytes, %v", log.name, len(log.text), log.failed)
	}
}

func TestCrashed(t *testing.T) {
	failed := &event.ErrorInfo{Code: "launch.exited"}
	for _, tc := range []struct {
		os      platform.OS
		message string
		err     *event.ErrorInfo
		want    bool
	}{
		{platform.MacOS, "exit status 0", nil, false},
		{platform.MacOS, "exit status 1", failed, true},
		{platform.MacOS, "signal: killed", &event.ErrorInfo{Code: "launch.killed"}, false},
		{platform.MacOS, "signal: terminated", &event.ErrorInfo{Code: "launch.signaled"}, false},
		{platform.MacOS, "exit status 143", failed, false}, // Java after SIGTERM
		{platform.Linux, "signal: aborted (core dumped)", &event.ErrorInfo{Code: "launch.signaled"}, true},
		{platform.Windows, "exit status 143", failed, true},
		{platform.Windows, "exit status 0xc000013a", failed, false},
		{platform.Windows, "exit status 0xc0000005", failed, true},
	} {
		if got := crashed(platform.Platform{OS: tc.os}, tc.message, tc.err); got != tc.want {
			t.Errorf("crashed(%s, %q) = %v", tc.os, tc.message, got)
		}
	}
}

func TestGameSessionsAreBounded(t *testing.T) {
	g := &gameSessions{next: event.Discard}
	start := func(id string) { g.Publish(event.Event{Kind: event.GameStarted, TaskID: id, Time: time.Now()}) }
	start("running")
	for i := range 20 {
		id := fmt.Sprint(i)
		start(id)
		g.describe(id, gameFacts{})
		for range 2000 {
			g.Publish(event.Event{Kind: event.GameLog, TaskID: id, Log: &event.LogLine{Text: strings.Repeat("x", 4000)}})
		}
		g.Publish(event.Event{Kind: event.GameExited, TaskID: id, Time: time.Now()})
		if len(g.list) > sessionsKept {
			t.Fatalf("%d sessions kept", len(g.list))
		}
	}
	if g.find("running") == nil {
		t.Error("a running game was forgotten before finished ones")
	}
	if s, err := g.ended(t.Context(), "19"); err != nil || len(s.log.String()) > sessionLogHead+sessionLogTail+100 {
		t.Errorf("last session: %v", err)
	}
	if _, err := g.ended(t.Context(), "3"); err == nil {
		t.Error("an old session is still there")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := g.ended(ctx, "running"); err == nil {
		t.Error("a running game has ended")
	}
}

// A session forgotten before Launch described it must not hold up its reader.
func TestForgottenSessionEndsTheWait(t *testing.T) {
	g := &gameSessions{next: event.Discard}
	start := func(id string) { g.Publish(event.Event{Kind: event.GameStarted, TaskID: id, Time: time.Now()}) }
	start("first")
	g.Publish(event.Event{Kind: event.GameExited, TaskID: "first", Time: time.Now()})
	first := g.find("first")
	for i := range sessionsKept {
		start(fmt.Sprint(i))
	}
	select {
	case <-first.described:
	case <-t.Context().Done():
	}
	g.describe("first", gameFacts{root: "x"})
	if _, err := g.ended(t.Context(), "first"); err == nil || !first.forgotten {
		t.Error("a forgotten session is still there")
	}
}

func TestSessionsShareADirectory(t *testing.T) {
	g := &gameSessions{next: event.Discard}
	at := time.Now()
	publish := func(k event.Kind, id string) {
		at = at.Add(time.Second)
		g.Publish(event.Event{Kind: k, TaskID: id, Time: at})
	}
	begin := func(id, dir string) *gameSession {
		defer g.start(dir)()
		publish(event.GameStarted, id)
		g.describe(id, gameFacts{root: dir, dir: dir})
		return g.find(id)
	}
	a := begin("a", "one")
	b := begin("b", "two")
	if !g.claim(b) {
		t.Error("another directory counts as shared")
	}
	c := begin("c", "one")
	if g.claim(a) || g.claim(c) {
		t.Error("two running games in one directory are not seen")
	}
	publish(event.GameExited, "a")
	publish(event.GameExited, "b")
	publish(event.GameExited, "c")
	d := begin("d", "one")
	publish(event.GameExited, "d")
	// The next game is about to start while d's files are being read.
	g.start("one")()
	e := begin("e", "one")
	if g.claim(d) || !g.claim(e) {
		t.Error("only the game whose files can be overwritten is unclear")
	}
	// e ends after f is announced, before f's process starts.
	done := g.start("one")
	publish(event.GameExited, "e")
	publish(event.GameStarted, "f")
	g.describe("f", gameFacts{root: "one", dir: "one"})
	done()
	if g.claim(g.find("f")) {
		t.Error("a game that ended during the start is not seen")
	}
	// More running games than are remembered.
	for i := range sessionsKept + 1 {
		begin(fmt.Sprint(i), fmt.Sprint(i))
	}
	if g.claim(begin("last", "0")) {
		t.Error("a forgotten running game is not seen")
	}
}

// Files that may be another game's are dropped after they were read.
func TestCollectDropsUnclearFiles(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	s := &service{sessions: &gameSessions{next: event.Discard}}
	for _, shared := range []bool{false, true} {
		putGameFile(t, root, "logs/latest.log", "whose log?")
		putGameFile(t, root, "hs_err_pid7.log", "ours")
		g := &gameSession{
			started: now.Add(-time.Minute), ended: now.Add(time.Minute), shared: shared,
			facts: gameFacts{pid: 7, root: root, dir: root},
		}
		s.collect(g)
		if want := map[bool]int{false: 2, true: 1}[shared]; len(g.files) != want || g.files[0].text != "ours" {
			t.Errorf("shared %v: %+v", shared, g.files)
		}
	}
}

// The runner splits very long lines, even inside a secret.
func TestPiecesOfLongLinesAreLeftOut(t *testing.T) {
	g := &gameSessions{next: event.Discard}
	g.Publish(event.Event{Kind: event.GameStarted, TaskID: "a", Time: time.Now()})
	log := func(text string) {
		g.Publish(event.Event{Kind: event.GameLog, TaskID: "a", Log: &event.LogLine{Text: text}})
	}
	log("before")
	log(strings.Repeat("x", 64<<10) + `{\"refresh_token`)
	log("from the other stream")
	log(`\":\"opaqueValue\"}`)
	for range longLineAfter {
		log("more")
	}
	log("after")
	text := g.find("a").log.String()
	if strings.Contains(text, "opaqueValue") || strings.Contains(text, "xxx") || !strings.Contains(text, "before\n") || !strings.Contains(text, "after\n") || !strings.Contains(text, "省略") {
		t.Errorf("log = %.300q", text)
	}
}

// The log shrinks or grows between looking at its size and reading it.
func TestReadEndsOfAChangingFile(t *testing.T) {
	const large = reportFileHead + reportFileTail + 1000
	for _, n := range []int{0, 10, reportFileHead + 5, large, 2 * large} {
		text, err := readEnds(strings.NewReader(strings.Repeat("0123456789abcde\n", n/16+1)[:n]), large)
		if err != nil || len(text) > large+100 {
			t.Errorf("%d bytes left: %d read, %v", n, len(text), err)
		}
	}
}
