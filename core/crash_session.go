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
	reportFileHead  = 256 << 10
	reportFileTail  = 2 << 20
	crashReportsMax = 5
	// The runner splits lines of 64 KiB, near the middle at the earliest. A
	// secret cut in two is not recognized, so the pieces are left out. The
	// last one can be short and come after lines of the other stream.
	longLine      = 16 << 10
	longLineAfter = 16
	// Clocks and file systems round times differently.
	fileTimeSlack = 2 * time.Second
	// A JVM can still be writing its report when its exit is seen.
	lateFileSlack = 5 * time.Second
)

// gameSessions passes the events of games on to next and remembers the latest
// sessions. The bus drops log lines under load, so the log is kept here.
type gameSessions struct {
	next     event.Publisher
	starting sync.Mutex // held while Launch starts a game and describes it
	mu       sync.Mutex
	list     []*gameSession // oldest first
}

type gameSession struct {
	id, name       string
	log            crash.Log
	skip           int // log lines still to leave out
	started, ended time.Time
	exit           string // game.exited's Message
	exitErr        *event.ErrorInfo
	facts          gameFacts
	described      chan struct{} // closed once facts are set or never will be
	forgotten      bool
	// shared: another session used the game directory, so its files may not
	// be this one's.
	shared    bool
	collected bool

	// What the session left, free of personal data. It is read once, soon
	// after the exit, so that the advice and the zip agree and a later game
	// cannot replace it.
	collect sync.Once
	causes  []crash.Cause
	files   []reportFile
}

// gameFacts is what Launch knows about a session. token stays in memory, to
// remove it from files the game wrote.
type gameFacts struct {
	pid                 int
	root, dir, version  string
	gameVersion, loader string
	java                java.Runtime
	memoryMB            int
	token               string
	before              map[string]fileState // recentFiles before the start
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
			old := g.list[i]
			old.forgotten = true
			select {
			case <-old.described:
			default:
				close(old.described) // Launch will not find it any more
			}
			g.list = slices.Delete(g.list, i, i+1)
		}
		g.list = append(g.list, &gameSession{
			id: e.TaskID, name: e.Name, started: e.Time, described: make(chan struct{}),
			log: crash.Log{Head: sessionLogHead, Tail: sessionLogTail},
		})
		return
	}
	s := g.find(e.TaskID)
	if s == nil || !s.ended.IsZero() {
		return
	}
	switch {
	case e.Kind == event.GameLog && e.Log != nil:
		switch {
		case len(e.Log.Text) >= longLine:
			if s.skip == 0 {
				s.log.Add("…… 这里有过长的一行，已省略 ……")
			}
			s.skip = longLineAfter
		case s.skip > 0:
			s.skip--
		default:
			s.log.Add(e.Log.Text)
		}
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

// start announces a game in dir, before its process can write there: what an
// earlier session left and nobody has read yet is unclear from now on. Call
// done after describe.
func (g *gameSessions) start(dir string) (done func()) {
	g.starting.Lock()
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, o := range g.list {
		if o.facts.dir == dir && !o.collected {
			o.shared = true
		}
	}
	return g.starting.Unlock
}

func (g *gameSessions) describe(id string, f gameFacts) {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.find(id)
	if s == nil {
		return
	}
	for _, o := range g.list {
		if o != s && o.facts.dir == f.dir && (o.ended.IsZero() || o.ended.After(s.started)) {
			s.shared = true
		}
	}
	s.facts = f
	close(s.described)
}

// ended returns a session that is over. Apart from what collect guards, it
// does not change any more.
func (g *gameSessions) ended(ctx context.Context, id string) (*gameSession, error) {
	g.mu.Lock()
	s := g.find(id)
	g.mu.Unlock()
	if s == nil {
		return nil, fmt.Errorf("core: no record of game session %q", id)
	}
	// A game can exit before Launch has described it.
	select {
	case <-s.described:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if s.forgotten {
		return nil, fmt.Errorf("core: no record of game session %q", id)
	}
	if s.ended.IsZero() {
		return nil, fmt.Errorf("core: game session %q is still running", id)
	}
	return s, nil
}

// claim ends the reading of the session's files and reports whether they can
// only be its own.
func (g *gameSessions) claim(s *gameSession) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	s.collected = true
	return !s.shared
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
	g, err := s.sessions.ended(ctx, sessionID)
	if err != nil || !crashed(s.platform, g.exit, g.exitErr) {
		return crash.Report{}, err
	}
	s.collect(g)
	return crash.Report{Crashed: true, Causes: g.causes}, ctx.Err()
}

// collect reads what the session left and removes personal data before
// anything else looks at it: a cause that quotes half a secret would hide it.
func (s *service) collect(g *gameSession) {
	g.collect.Do(func() {
		files := collectReports(g)
		if !s.sessions.claim(g) {
			files = slices.DeleteFunc(files, func(f reportFile) bool { return f.name != jvmReport })
		}
		if output := g.log.String(); output != "" {
			files = append([]reportFile{{name: "game-output.log", text: output}}, files...)
		}
		redact := s.redactor(g).Redact
		var texts []string
		for i := range files {
			files[i].text = redact(files[i].text)
			texts = append(texts, files[i].text)
		}
		g.files = files
		g.causes = crash.Analyze(texts...)
	})
}

func (s *service) ExportCrashReport(ctx context.Context, sessionID, path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("core: report path must be absolute")
	}
	g, err := s.sessions.ended(ctx, sessionID)
	if err != nil {
		return err
	}
	s.collect(g)
	info := reportFile{name: "info.txt", text: s.redactor(g).Redact(s.reportInfo(g))}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, f := range append([]reportFile{info}, g.files...) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if f.failed {
			continue // info.txt says so
		}
		w, err := z.CreateHeader(&zip.FileHeader{Name: f.name, Method: zip.Deflate, Modified: g.ended})
		if err == nil {
			_, err = io.WriteString(w, f.text)
		}
		if err != nil {
			return fmt.Errorf("core: pack %s: %w", f.name, err)
		}
	}
	if err := z.Close(); err != nil {
		return fmt.Errorf("core: pack report: %w", err)
	}
	if err := fsutil.WriteFileAtomic(path, buf.Bytes(), 0o600); err != nil {
		return fmt.Errorf("core: save report: %w", withoutPath(err))
	}
	return nil
}

// withoutPath leaves the reason of a file error and drops the path, which
// has the user's name.
func withoutPath(err error) error {
	var p *fs.PathError
	var l *os.LinkError
	switch {
	case errors.As(err, &p):
		return p.Err
	case errors.As(err, &l):
		return l.Err
	}
	return err
}

// redactor knows the personal data that files of session g can hold.
func (s *service) redactor(g *gameSession) crash.Redactor {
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

// reportFile is a file for the report. Its name is ours: the game's own can
// hold anything.
type reportFile struct {
	name, text string
	failed     bool // it is there but could not be read
}

type fileState struct {
	size int64
	at   time.Time
}

// recentFiles are the files in dir whose times could pass for those of a
// session that starts now.
func recentFiles(gameRoot, gameDir string, now time.Time) map[string]fileState {
	dir, err := openSessionDir(gameRoot, gameDir)
	if err != nil {
		return nil
	}
	defer dir.Close()
	out := make(map[string]fileState)
	for _, f := range append(crashReports(dir, func(info fs.FileInfo) bool { return !info.ModTime().Before(now.Add(-fileTimeSlack)) }), latestLog) {
		if info, err := dir.Lstat(f); err == nil {
			out[f] = fileState{info.Size(), info.ModTime()}
		}
	}
	return out
}

const latestLog = "logs/latest.log"

// jvmReport has the process ID in its name in the game directory, so it is
// certainly the session's.
const jvmReport = "hs_err.log"

// collectReports reads what the session wrote: the JVM's own report, the
// game's crash reports and its log. Older files and links are not its output.
func collectReports(g *gameSession) []reportFile {
	dir, err := openSessionDir(g.facts.root, g.facts.dir)
	if err != nil {
		return []reportFile{{name: latestLog, failed: true}}
	}
	defer dir.Close()
	from, to := g.started.Add(-fileTimeSlack), g.ended.Add(lateFileSlack)
	inTime := func(info fs.FileInfo) bool { return !info.ModTime().Before(from) && !info.ModTime().After(to) }
	var out []reportFile
	read := func(name, as string) {
		text, err := readReport(dir, name, func(info fs.FileInfo) bool {
			was, ok := g.facts.before[name]
			return inTime(info) && !(ok && was == fileState{info.Size(), info.ModTime()})
		})
		if text != "" || err != nil {
			out = append(out, reportFile{name: as, text: text, failed: err != nil})
		}
	}
	read(fmt.Sprintf("hs_err_pid%d.log", g.facts.pid), jvmReport)
	if !hasLink(g.facts.root, g.facts.dir) {
		for i, name := range crashReports(dir, inTime) {
			read(name, fmt.Sprintf("crash-reports/crash-%d.txt", i+1))
		}
		if isDir(dir, "logs") {
			read(latestLog, latestLog)
		}
	}
	return out
}

// isDir reports whether name in dir is a directory and no link to one: a link
// can lead to the files of another instance.
func isDir(dir *os.Root, name string) bool {
	info, err := dir.Lstat(name)
	return err == nil && info.IsDir()
}

// hasLink reports whether gameDir is reached from gameRoot through a link.
func hasLink(gameRoot, gameDir string) bool {
	rel, err := filepath.Rel(gameRoot, gameDir)
	if err != nil {
		return true
	}
	for ; rel != "." && rel != ".."; rel = filepath.Dir(rel) {
		if info, err := os.Lstat(filepath.Join(gameRoot, rel)); err != nil || !info.IsDir() {
			return true
		}
	}
	return false
}

// crashReports lists the newest crash reports that want accepts. It holds no
// more of them than it returns, however many there are.
func crashReports(dir *os.Root, want func(fs.FileInfo) bool) []string {
	const name = "crash-reports"
	if !isDir(dir, name) {
		return nil // most often there are none
	}
	d, err := dir.Open(name)
	if err != nil {
		return nil
	}
	defer d.Close()
	type found struct {
		name string
		at   time.Time
	}
	var newest []found
	for {
		entries, err := d.ReadDir(256)
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), "crash-") || !strings.HasSuffix(e.Name(), ".txt") {
				continue
			}
			if info, err := e.Info(); err == nil && info.Mode().IsRegular() && want(info) {
				newest = append(newest, found{path.Join(name, e.Name()), info.ModTime()})
			}
		}
		slices.SortFunc(newest, func(a, b found) int { return cmp.Or(b.at.Compare(a.at), cmp.Compare(a.name, b.name)) })
		newest = newest[:min(len(newest), crashReportsMax)]
		if err != nil || len(entries) == 0 {
			break
		}
	}
	var names []string
	for _, f := range newest {
		names = append(names, f.name)
	}
	return names
}

// readReport reads a file that want accepts, without its middle when it is
// large. It returns "" when there is no such file.
func readReport(dir *os.Root, name string, want func(fs.FileInfo) bool) (string, error) {
	info, err := dir.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) || err == nil && (!info.Mode().IsRegular() || !want(info)) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	f, err := dir.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	now, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !os.SameFile(info, now) {
		return "", errors.New("replaced while reading")
	}
	// Another name of the file can be outside the game directory.
	if n, err := linkCount(f); err != nil || n != 1 {
		return "", errors.Join(err, errors.New("linked elsewhere"))
	}
	return readEnds(f, now.Size())
}

// readEnds reads r, which had size bytes and may be changing.
func readEnds(r io.ReaderAt, size int64) (string, error) {
	part := func(at, n int64) ([]byte, error) { return io.ReadAll(io.NewSectionReader(r, at, n)) }
	if size <= reportFileHead+reportFileTail {
		data, err := part(0, size)
		return string(data), err
	}
	head, err := part(0, reportFileHead)
	if err != nil {
		return "", err
	}
	tail, err := part(size-reportFileTail, reportFileTail)
	return crash.Shorten(head, tail, size), err
}

// reportInfo is info.txt: what a helper asks first.
func (s *service) reportInfo(g *gameSession) string {
	var b strings.Builder
	line := func(key, format string, args ...any) { fmt.Fprintf(&b, key+"："+format+"\n", args...) }
	rt := g.facts.java
	line("MineGo", "%s", s.launcherVersion)
	line("实例", "%s", g.name)
	line("版本", "%s", g.facts.version)
	line("游戏", "%s", cmp.Or(g.facts.gameVersion, "未知"))
	line("加载器", "%s", cmp.Or(g.facts.loader, "无"))
	line("Java", "%s", strings.Join(strings.Fields(fmt.Sprintf("%s %s %s %s", cmp.Or(rt.Version, fmt.Sprint(rt.Major)), rt.Arch, rt.Vendor, rt.Source)), " "))
	if g.facts.memoryMB > 0 {
		line("最大内存", "%d MB", g.facts.memoryMB)
	}
	line("系统", "%s %s", s.platform, meta.DetectOSVersion())
	line("启动时间", "%s", g.started.Format(time.RFC3339))
	line("退出时间", "%s", g.ended.Format(time.RFC3339))
	line("退出状态", "%s", g.exit)
	switch {
	case !crashed(s.platform, g.exit, g.exitErr):
		line("分析", "没有异常退出")
	case len(g.causes) == 0:
		line("分析", "异常退出，没有找到已知原因")
	}
	for _, c := range g.causes {
		line("可能原因", "%s %s", c.Kind, strings.Join(c.Details, "；"))
	}
	for _, f := range g.files {
		if f.failed {
			line("未能读取", "%s", f.name)
		}
	}
	if g.shared {
		b.WriteString("同一游戏目录里还运行过别的游戏，分不清是谁写的崩溃报告和 latest.log，所以没有收录。\n")
	}
	b.WriteString("\n登录凭据和个人路径已去掉。日志里仍可能有玩家名、服务器地址和聊天内容，分享前请看一眼。\n")
	return b.String()
}

// openSessionDir opens gameDir, which is gameRoot or below it, without following
// a link out of gameRoot.
func openSessionDir(gameRoot, gameDir string) (*os.Root, error) {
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
