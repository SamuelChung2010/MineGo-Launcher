// Command minego-cli is MineGo's headless front end: the Core the desktop app
// uses (core.New), driven from a terminal or a script.
//
//	minego-cli [flags] versions             installable and installed versions
//	minego-cli [flags] java                 Java runtimes on this machine
//	minego-cli [flags] install <version>    install a version
//	minego-cli [flags] launch <instance>    start an instance or version, show the game's output
//
// Flags may come before or after the command:
//
//	--data DIR    MineGo's data directory (default <user config dir>/MineGo)
//	--cache DIR   MineGo's cache directory (default <user cache dir>/MineGo)
//	--root DIR    game directory (.minecraft) to use, saved in the settings
//	--name NAME   bound offline player name for launch, saved in the settings
//
// Results go to stdout; what Core reports while it works (task progress and
// logs, the game's output) goes to stderr. The exit status is 0 on success,
// 1 when the command fails or is cancelled, 2 for a usage error; launch
// succeeds only when every game it started exited with code 0. Ctrl+C
// cancels the running command; a second Ctrl+C ends the program at once.
//
// Core takes the game directory and the offline player from the settings,
// as in the desktop app, so --root and --name change the saved settings.
// Network access goes through the system proxy, as in the desktop app.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/SamuelChung2010/MineGo/core"
	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/platform"
	"github.com/SamuelChung2010/MineGo/core/task"
	"github.com/SamuelChung2010/MineGo/internal/mygoadapter"
	"github.com/SamuelChung2010/MineGo/internal/version"
)

const usage = `Usage: minego-cli [flags] <command>

Commands:
  versions             list installable and installed versions
  java                 list the Java runtimes on this machine
  install <version>    install a version
  launch <instance>    start an instance or version and show the game's output

Flags, before or after the command:
  --data DIR    MineGo's data directory (default <user config dir>/MineGo)
  --cache DIR   MineGo's cache directory (default <user cache dir>/MineGo)
  --root DIR    game directory (.minecraft) to use, saved in the settings
  --name NAME   bound offline player name for launch, saved in the settings

Results go to stdout, progress and logs to stderr. Ctrl+C cancels.
`

// Exit statuses.
const (
	exitOK     = 0
	exitFailed = 1
	exitUsage  = 2
)

// errReported is a failure that was already printed.
var errReported = errors.New("failure already reported")

// cli is one run of minego-cli; tests replace its fields.
type cli struct {
	stdout, stderr io.Writer
	// newCore builds Core: core.New.
	newCore func(core.Deps) (core.API, error)
	// configDir and cacheDir are os.UserConfigDir and os.UserCacheDir.
	configDir, cacheDir func() (string, error)
}

func main() {
	// The first Ctrl+C cancels ctx, which every command stops on. Then the
	// default handling comes back, whatever the command is still doing, so
	// that a second Ctrl+C ends the program at once.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	context.AfterFunc(ctx, stop)
	c := &cli{
		stdout:    os.Stdout,
		stderr:    os.Stderr,
		newCore:   core.New,
		configDir: os.UserConfigDir,
		cacheDir:  os.UserCacheDir,
	}
	code := c.run(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}

// run runs the command in args and returns the exit status.
func (c *cli) run(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("minego-cli", flag.ContinueOnError)
	fs.SetOutput(c.stderr)
	fs.Usage = func() { fmt.Fprint(fs.Output(), usage) }
	data := fs.String("data", "", "")
	cache := fs.String("cache", "", "")
	root := fs.String("root", "", "")
	name := fs.String("name", "", "")
	words, err := parse(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	if err != nil {
		return exitUsage // the flag package printed the error and the usage
	}
	if len(words) == 0 {
		fs.Usage()
		return exitUsage
	}
	cmd, operands := words[0], words[1:]
	operand, known := map[string]string{"versions": "", "java": "", "install": "version", "launch": "instance"}[cmd]
	switch {
	case !known:
		return c.usageError("unknown command %q", cmd)
	case operand == "" && len(operands) > 0:
		return c.usageError("%s takes no arguments", cmd)
	case operand != "" && len(operands) != 1:
		return c.usageError("%s takes one argument: the %s", cmd, operand)
	case *name != "" && cmd != "launch":
		return c.usageError("--name is for launch")
	}

	paths, err := c.paths(*data, *cache)
	if err != nil {
		return c.fail(err)
	}
	if *root != "" {
		// Core wants absolute paths; a relative game directory breaks
		// launches (audit T16).
		if *root, err = filepath.Abs(*root); err != nil {
			return c.fail(fmt.Errorf("--root: %w", err))
		}
	}
	api, err := c.newCore(core.Deps{
		Platform: platform.Current(), RosettaMissing: platform.RosettaMissing,
		Paths: paths, Proxy: mygoadapter.SystemProxy, LauncherVersion: version.Launcher,
		MicrosoftClientID: version.MicrosoftClientID, Secrets: mygoadapter.Secrets(),
	})
	if err != nil {
		return c.fail(err)
	}
	if err := saveChoices(api, *root, *name); err != nil {
		return c.fail(err)
	}
	switch cmd {
	case "versions":
		err = c.versions(ctx, api)
	case "java":
		err = c.java(ctx, api)
	case "install":
		err = c.watch(ctx, api, func() task.ID { return api.Install(operands[0]) }, false)
	case "launch":
		err = c.watch(ctx, api, func() task.ID { return api.Launch(operands[0]) }, true)
	}
	if err != nil {
		return c.fail(err)
	}
	return exitOK
}

// parse parses flags wherever they are among args, as in "launch x --name
// Steve", and returns the other arguments. "--" ends the flags.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var words []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if n := len(args) - len(rest); n > 0 && args[n-1] == "--" {
			return append(words, rest...), nil
		}
		if len(rest) == 0 {
			return words, nil
		}
		words = append(words, rest[0])
		args = rest[1:]
	}
}

func (c *cli) usageError(format string, args ...any) int {
	fmt.Fprintf(c.stderr, "minego-cli: %s\nRun 'minego-cli -h' for usage.\n", fmt.Sprintf(format, args...))
	return exitUsage
}

func (c *cli) fail(err error) int {
	if !errors.Is(err, errReported) {
		fmt.Fprintf(c.stderr, "minego-cli: %v\n", err)
	}
	return exitFailed
}

// paths returns Core's directories: the flags made absolute, or MineGo's
// directories in the user's config and cache directories.
func (c *cli) paths(data, cache string) (core.Paths, error) {
	var p core.Paths
	for _, d := range []struct {
		flag, dir string
		base      func() (string, error)
		out       *string
	}{
		{"--data", data, c.configDir, &p.Data},
		{"--cache", cache, c.cacheDir, &p.Cache},
	} {
		dir := d.dir
		if dir == "" {
			base, err := d.base()
			if err != nil {
				return p, fmt.Errorf("no default for %s: %w", d.flag, err)
			}
			dir = filepath.Join(base, "MineGo")
		}
		abs, err := filepath.Abs(dir)
		if err != nil {
			return p, fmt.Errorf("%s: %w", d.flag, err)
		}
		*d.out = abs
	}
	return p, nil
}

// saveChoices saves --root and --name in the settings: Core takes the game
// directory and the offline player from there.
func saveChoices(api core.API, root, name string) error {
	if root == "" && name == "" {
		return nil
	}
	s, err := api.Settings()
	if err == nil {
		if root != "" {
			s.GameRoot = root
		}
		if name != "" {
			s.OfflineName = name
			s.MicrosoftID = ""
		}
		err = api.SaveSettings(s)
	}
	if err != nil {
		var flags []string
		if root != "" {
			flags = append(flags, "--root")
		}
		if name != "" {
			flags = append(flags, "--name")
		}
		return fmt.Errorf("saving %s in the settings: %w", strings.Join(flags, " and "), err)
	}
	return nil
}

func (c *cli) versions(ctx context.Context, api core.API) error {
	list, err := api.Versions(ctx)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(c.stdout, 0, 8, 2, ' ', 0)
	fmt.Fprintf(w, "Latest release:\t%s\nLatest snapshot:\t%s\n", list.LatestRelease, list.LatestSnapshot)
	fmt.Fprintf(w, "\nInstalled (%d):\n", len(list.Installed))
	for _, v := range list.Installed {
		line := "  " + v.ID + "\t" + v.Type
		var notes []string
		if v.InheritsFrom != "" {
			notes = append(notes, "inherits "+v.InheritsFrom)
		}
		if !v.Complete {
			notes = append(notes, "incomplete")
		}
		if len(notes) > 0 {
			line += "\t" + strings.Join(notes, ", ")
		}
		fmt.Fprintln(w, line)
	}
	fmt.Fprintf(w, "\nAvailable (%d):\n", len(list.Available))
	for _, v := range list.Available {
		day, _, _ := strings.Cut(v.ReleaseTime, "T")
		fmt.Fprintf(w, "  %s\t%s\t%s\n", v.ID, v.Type, day)
	}
	return w.Flush()
}

func (c *cli) java(ctx context.Context, api core.API) error {
	runtimes, err := api.JavaRuntimes(ctx)
	if err != nil {
		return err
	}
	if len(runtimes) == 0 {
		fmt.Fprintln(c.stdout, "No Java runtime found.")
		return nil
	}
	w := tabwriter.NewWriter(c.stdout, 0, 8, 2, ' ', 0)
	fmt.Fprintln(w, "VERSION\tARCH\tVENDOR\tSOURCE\tPATH")
	for _, rt := range runtimes {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", rt.Version, rt.Arch, rt.Vendor, rt.Source, rt.Java)
	}
	return w.Flush()
}

// watch starts a task and prints Core's events until the task ends; with
// game set, it then waits until the games started meanwhile have exited.
// It fails when the task fails or a game does not exit cleanly. The first
// interrupt cancels the task.
func (c *cli) watch(ctx context.Context, api core.API, start func() task.ID, game bool) error {
	// Subscribe first, so that no event of the task is missed.
	sub := api.Subscribe(event.SubscribeOptions{Interval: 200 * time.Millisecond})
	defer sub.Close()
	id := start()
	p := &printer{w: c.stderr, shown: make(map[string]event.Event)}
	running := make(map[string]bool) // game sessions that have not exited
	ended, failed := false, false
	interrupt := ctx.Done()
	for !ended || game && len(running) > 0 {
		select {
		case <-interrupt:
			interrupt = nil
			// After a launch, the task may have ended while the game runs
			// on: then only the second Ctrl+C helps, so say so.
			fmt.Fprintln(c.stderr, "Interrupted: cancelling. Press Ctrl+C again to quit.")
			api.Cancel(id)
		case batch, ok := <-sub.C():
			if !ok {
				return errors.New("core stopped sending events")
			}
			for _, ev := range batch {
				p.print(ev)
				switch ev.Kind {
				case event.TaskFinished, event.TaskFailed, event.TaskCancelled:
					if ev.TaskID == string(id) {
						ended = true
						failed = failed || ev.Kind != event.TaskFinished
					}
				case event.GameStarted:
					running[ev.TaskID] = true
				case event.GameExited:
					delete(running, ev.TaskID)
					failed = failed || !exitedCleanly(ev)
				}
			}
		}
	}
	if failed {
		return errReported // the printer showed why
	}
	return nil
}

// exitCode finds the exit code in the Message of a game.exited event, which
// holds the game's exit status (docs/TESTING.md §7): "exit status 1", as
// os.ProcessState.String() writes it, or "exit 0", as in "正常退出 (exit 0)"
// of the GUI's fake Core. A game ended by a signal ("signal: killed") has
// none.
var exitCode = regexp.MustCompile(`\bexit (?:status )?(-?\d+)\b`)

// exitedCleanly reports whether a game.exited event says the game exited
// with code 0 and carries no Err. A non-zero code, a missing code or an Err
// makes it a failure, so that a script running minego-cli learns of the
// failure from any of them.
func exitedCleanly(ev event.Event) bool {
	m := exitCode.FindStringSubmatch(ev.Message)
	if ev.Err != nil || m == nil {
		return false
	}
	code, err := strconv.Atoi(m[1])
	return err == nil && code == 0
}

// printer writes Core's events as lines of text.
type printer struct {
	w io.Writer
	// shown is the last progress event printed for each task.
	shown map[string]event.Event
}

func (p *printer) print(ev event.Event) {
	tag := "[" + ev.TaskID + "]"
	switch ev.Kind {
	case event.TaskStarted:
		fmt.Fprintf(p.w, "%s %s\n", tag, ev.Name)
	case event.TaskProgress:
		// At most one line a second for a task, and one for each new stage.
		if last, ok := p.shown[ev.TaskID]; ok && ev.Stage == last.Stage && ev.Time.Sub(last.Time) < time.Second {
			return
		}
		p.shown[ev.TaskID] = ev
		fmt.Fprintf(p.w, "%s %s\n", tag, progress(ev.Stage, ev.Progress))
	case event.TaskLog:
		if ev.Log != nil {
			fmt.Fprintf(p.w, "%s %s %s: %s\n", tag, level(ev.Log.Level), ev.Log.Source, ev.Log.Text)
		}
	case event.GameLog:
		if ev.Log != nil {
			fmt.Fprintln(p.w, ev.Log.Text)
		}
	case event.TaskFinished:
		fmt.Fprintf(p.w, "%s done: %s\n", tag, ev.Name)
	case event.TaskFailed:
		fmt.Fprintf(p.w, "%s failed: %s: %s\n", tag, ev.Name, errorText(ev.Err))
	case event.TaskCancelled:
		fmt.Fprintf(p.w, "%s cancelled: %s\n", tag, ev.Name)
	case event.GameStarted:
		fmt.Fprintf(p.w, "[game %s] started\n", ev.TaskID)
	case event.GameExited:
		msg := ev.Message
		if ev.Err != nil {
			msg += ": " + errorText(ev.Err)
		}
		fmt.Fprintf(p.w, "[game %s] exited: %s\n", ev.TaskID, msg)
	}
	if ev.Dropped > 0 {
		fmt.Fprintf(p.w, "%s (%d log lines not shown)\n", tag, ev.Dropped)
	}
}

func progress(stage string, p event.Progress) string {
	var parts []string
	if stage != "" {
		parts = append(parts, stage)
	}
	if p.ItemsTotal > 0 {
		parts = append(parts, fmt.Sprintf("%d/%d items", p.Items, p.ItemsTotal))
	}
	switch {
	case p.BytesTotal > 0:
		parts = append(parts, size(p.Bytes)+" of "+size(p.BytesTotal))
	case p.Bytes > 0:
		parts = append(parts, size(p.Bytes))
	}
	if p.BytesPerSec > 0 {
		parts = append(parts, size(p.BytesPerSec)+"/s")
	}
	if len(parts) == 0 {
		return "working"
	}
	return strings.Join(parts, ", ")
}

func size(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.2f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func level(l event.Level) string {
	switch {
	case l >= event.Error:
		return "error"
	case l >= event.Warn:
		return "warn"
	case l >= event.Info:
		return "info"
	}
	return "debug"
}

func errorText(e *event.ErrorInfo) string {
	if e == nil {
		return "unknown error"
	}
	return e.Message + " (" + e.Code + ")"
}
