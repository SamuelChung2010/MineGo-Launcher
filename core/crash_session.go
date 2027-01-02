package core

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/SamuelChung2010/MineGo/core/content"
	"github.com/SamuelChung2010/MineGo/core/crash"
	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/internal/fsutil"
	"github.com/SamuelChung2010/MineGo/core/java"
	"github.com/SamuelChung2010/MineGo/core/launch"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/platform"
)

// What Core remembers of games and puts into a report is bounded.
const (
	sessionsKept    = 3
	sessionLogHead  = 256 << 10
	sessionLogTail  = 2 << 20
	reportFileHead  = 1 << 20
	reportFileTail  = 3 << 20
	crashReportsMax = 5
	// Clocks and file systems round times differently.
	fileTimeSlack = 2 * time.Second
	// A JVM can still be writing its report when its exit is seen.
	lateFileSlack = 5 * time.Second
)

// gameSessions passes the events of games on to next and remembers the latest
// sessions. The bus drops log lines under load, so the log is kept here.
type gameSessions struct {
	next event.Publisher
	mu   sync.Mutex
	list []*gameSession // oldest first
}

type gameSession struct {
	id, name       string
	log            crash.Log
	started, ended time.Time
	exit           string // game.exited's Message
	exitErr        *event.ErrorInfo
	facts          gameFacts
	described      chan struct{} // closed once facts are set
}

// gameFacts is what Launch knows about a session. token stays in memory, to
// remove it from files the game wrote.
type gameFacts struct {
	pid                int
	root, dir, version string
	java               java.Runtime
	memoryMB           int
	token              string
}

// Publish implements event.Publisher.
func (g *gameSessions) Publish(e event.Event) {
	g.record(e)
	g.next.Publish(e)
}

func (g *gameSessions) record(e event.Event) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if e.Kind == event.GameStarted {
		if len(g.list) >= sessionsKept {
			// A finished game first; its report had its chance.
			i := max(0, slices.IndexFunc(g.list, func(s *gameSession) bool { return !s.ended.IsZero() }))
			g.list = slices.Delete(g.list, i, i+1)
		}
		g.list = append(g.list, &gameSession{
			id: e.TaskID, name: e.Name, started: e.Time, described: make(chan struct{}),
			log: crash.Log{Head: sessionLogHead, Tail: sessionLogTail},
		})
		return
	}
	s := g.find(e.TaskID)
	if s == nil {
		return
	}
	switch {
	case e.Kind == event.GameLog && e.Log != nil:
		s.log.Add(e.Log.Text)
	case e.Kind == event.GameExited:
		s.ended, s.exit, s.exitErr = e.Time, e.Message, e.Err
	}
}

func (g *gameSessions) find(id string) *gameSession {
	for _, s := range g.list {
		if s.id == id {
			return s
		}
	}
	return nil
}

func (g *gameSessions) describe(id string, f gameFacts) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if s := g.find(id); s != nil {
		s.facts = f
		close(s.described)
	}
}

// ended returns a copy of a session that is over, and its log.
func (g *gameSessions) ended(ctx context.Context, id string) (gameSession, string, error) {
	g.mu.Lock()
	s := g.find(id)
	g.mu.Unlock()
	if s == nil {
		return gameSession{}, "", fmt.Errorf("core: no record of game session %q", id)
	}
	// A game can exit before Launch has described it.
	select {
	case <-s.described:
	case <-ctx.Done():
		return gameSession{}, "", ctx.Err()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if s.ended.IsZero() {
		return gameSession{}, "", fmt.Errorf("core: game session %q is still running", id)
	}
	return *s, s.log.String(), nil
}

// crashed reports whether the game failed by itself. Signals that ask a
// process to end, and the exit codes Java gives them, are not crashes.
func crashed(p platform.Platform, message string, err *event.ErrorInfo) bool {
	if err == nil || err.Code == "launch.killed" {
		return false
	}
	ended := []string{"signal: killed", "signal: terminated", "signal: interrupt", "signal: hangup",
		"exit status 129", "exit status 130", "exit status 137", "exit status 143"}
	if p.OS == platform.Windows {
		ended = []string{"exit status 0xc000013a", "exit status 3221225786"} // Ctrl+C, closed console
	}
	return !slices.Contains(ended, message)
}

func (s *service) CrashReport(ctx context.Context, sessionID string) (crash.Report, error) {
	g, output, err := s.sessions.ended(ctx, sessionID)
	if err != nil || !crashed(s.platform, g.exit, g.exitErr) {
		return crash.Report{}, err
	}
	return s.analyze(g, output, collectReports(g)), ctx.Err()
}

func (s *service) analyze(g gameSession, output string, files []reportFile) crash.Report {
	if !crashed(s.platform, g.exit, g.exitErr) {
		return crash.Report{}
	}
	texts := []string{output}
	for _, f := range files {
		texts = append(texts, f.text)
	}
	r := crash.Report{Crashed: true, Causes: crash.Analyze(texts...)}
	redact := s.redactor(g).Redact
	for _, c := range r.Causes {
		for i, d := range c.Details {
			c.Details[i] = redact(d)
		}
	}
	return r
}

func (s *service) ExportCrashReport(ctx context.Context, sessionID, path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("core: report path must be absolute, got %q", path)
	}
	g, output, err := s.sessions.ended(ctx, sessionID)
	if err != nil {
		return err
	}
	files := collectReports(g)
	entries := []reportFile{{name: "info.txt", text: s.reportInfo(g, s.analyze(g, output, files), files)}}
	if output != "" {
		entries = append(entries, reportFile{name: "game-output.log", text: output})
	}
	entries = append(entries, files...)
	redact := s.redactor(g).Redact
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, f := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if f.err != nil {
			continue // info.txt says so
		}
		w, err := z.CreateHeader(&zip.FileHeader{Name: f.name, Method: zip.Deflate, Modified: g.ended})
		if err == nil {
			_, err = io.WriteString(w, redact(f.text))
		}
		if err != nil {
			return fmt.Errorf("core: pack %s: %w", f.name, err)
		}
	}
	if err := z.Close(); err != nil {
		return fmt.Errorf("core: pack report: %w", err)
	}
	if err := fsutil.WriteFileAtomic(path, buf.Bytes(), 0o600); err != nil {
		return fmt.Errorf("core: save report: %w", err)
	}
	return nil
}

// redactor knows the personal data that files of session g can hold.
func (s *service) redactor(g gameSession) crash.Redactor {
	r := crash.Redactor{
		Credentials: func(text string) string { return launch.Redact(text, secrets(g.facts.token)...) },
		Dirs:        map[string]string{g.facts.root: "<game>"},
	}
	if home, err := os.UserHomeDir(); err == nil {
		r.Dirs[home] = "<home>"
		r.Names = append(r.Names, filepath.Base(home))
	}
	host, _ := os.Hostname()
	short, _, _ := strings.Cut(host, ".")
	r.Names = append(r.Names, os.Getenv("USER"), os.Getenv("USERNAME"), host, short)
	return r
}

// secrets leaves out the placeholder tokens of offline players, which are
// ordinary words and numbers in a log.
func secrets(token string) []string {
	if len(token) < 8 {
		return nil
	}
	return []string{token}
}

// reportFile is a file for the report, named as in the zip.
type reportFile struct {
	name, text string
	err        error // why it could not be read
}

// collectReports reads what the session wrote: its log, crash reports and the
// JVM's own report. Older files and links are not its output.
func collectReports(g gameSession) []reportFile {
	dir, err := openGameDir(g.facts.root, g.facts.dir)
	if err != nil {
		return []reportFile{{name: "logs/latest.log", err: err}}
	}
	defer dir.Close()
	from, to := g.started.Add(-fileTimeSlack), g.ended.Add(lateFileSlack)
	var out []reportFile
	read := func(name string) {
		text, ok, err := readReport(dir, name, from, to)
		if ok || err != nil {
			out = append(out, reportFile{name: name, text: text, err: err})
		}
	}
	read(fmt.Sprintf("hs_err_pid%d.log", g.facts.pid))
	for _, name := range crashReportNames(dir, from, to) {
		read(name)
	}
	read("logs/latest.log")
	return out
}

// crashReportNames lists the session's newest crash reports.
func crashReportNames(dir *os.Root, from, to time.Time) []string {
	entries, err := fs.ReadDir(dir.FS(), "crash-reports")
	if err != nil {
		return nil // most often there are none
	}
	type found struct {
		name string
		at   time.Time
	}
	var all []found
	for _, e := range entries {
		info, err := e.Info()
		if err == nil && ofSession(info, from, to) && strings.HasPrefix(e.Name(), "crash-") && strings.HasSuffix(e.Name(), ".txt") {
			all = append(all, found{path.Join("crash-reports", e.Name()), info.ModTime()})
		}
	}
	slices.SortFunc(all, func(a, b found) int { return cmp.Or(b.at.Compare(a.at), cmp.Compare(a.name, b.name)) })
	var names []string
	for _, f := range all[:min(len(all), crashReportsMax)] {
		names = append(names, f.name)
	}
	return names
}

func ofSession(info fs.FileInfo, from, to time.Time) bool {
	return info.Mode().IsRegular() && !info.ModTime().Before(from) && !info.ModTime().After(to)
}

// readReport reads a file that the session wrote, without its middle when it
// is large. ok is false when there is no such file.
func readReport(dir *os.Root, name string, from, to time.Time) (text string, ok bool, err error) {
	info, err := dir.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !ofSession(info, from, to) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	f, err := dir.Open(name)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	if now, err := f.Stat(); err != nil || !os.SameFile(info, now) {
		return "", false, errors.Join(err, errors.New("file changed while reading"))
	}
	head, err := io.ReadAll(io.LimitReader(f, reportFileHead+reportFileTail))
	if err != nil {
		return "", false, err
	}
	size := info.Size()
	if size <= int64(len(head)) {
		return string(head), true, nil
	}
	tail := make([]byte, reportFileTail)
	n, err := f.ReadAt(tail, size-reportFileTail)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", false, err
	}
	return crash.Shorten(head[:reportFileHead], tail[:n], size), true, nil
}

// reportInfo is info.txt: what a helper asks first.
func (s *service) reportInfo(g gameSession, r crash.Report, files []reportFile) string {
	var b strings.Builder
	line := func(key, format string, args ...any) { fmt.Fprintf(&b, key+"："+format+"\n", args...) }
	gameVersion, loader, err := content.Game(g.facts.root, g.facts.version)
	if err != nil {
		gameVersion = "未知"
	}
	rt := g.facts.java
	line("MineGo", "%s", s.launcherVersion)
	line("实例", "%s", g.name)
	line("版本", "%s", g.facts.version)
	line("游戏", "%s", gameVersion)
	line("加载器", "%s", cmp.Or(string(loader), "无"))
	line("Java", "%s", strings.Join(strings.Fields(fmt.Sprintf("%s %s %s %s", cmp.Or(rt.Version, fmt.Sprint(rt.Major)), rt.Arch, rt.Vendor, rt.Source)), " "))
	if g.facts.memoryMB > 0 {
		line("最大内存", "%d MB", g.facts.memoryMB)
	}
	line("系统", "%s %s", s.platform, meta.DetectOSVersion())
	line("启动时间", "%s", g.started.Format(time.RFC3339))
	line("退出时间", "%s", g.ended.Format(time.RFC3339))
	line("退出状态", "%s", g.exit)
	switch {
	case !r.Crashed:
		line("分析", "没有异常退出")
	case len(r.Causes) == 0:
		line("分析", "异常退出，没有找到已知原因")
	}
	for _, c := range r.Causes {
		line("可能原因", "%s %s", c.Kind, strings.Join(c.Details, "；"))
	}
	for _, f := range files {
		if f.err != nil {
			line("未能读取", "%s：%v", f.name, f.err)
		}
	}
	b.WriteString("\n登录凭据和个人路径已去掉。日志里仍可能有玩家名、服务器地址和聊天内容，分享前请看一眼。\n")
	return b.String()
}

// openGameDir opens gameDir, which is gameRoot or below it, without following
// a link out of gameRoot.
func openGameDir(gameRoot, gameDir string) (*os.Root, error) {
	rel, err := filepath.Rel(gameRoot, gameDir)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(gameRoot)
	if err != nil || rel == "." {
		return root, err
	}
	defer root.Close()
	return root.OpenRoot(rel)
}
