package launch

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/SamuelChung2010/MineGo/core/event"
)

func TestCenteredOrigin(t *testing.T) {
	for _, tc := range []struct {
		name                                          string
		left, top, right, bottom, width, height, x, y int32
	}{
		{"ordinary", 0, 0, 1920, 1080, 800, 600, 560, 240},
		{"bottom taskbar", 0, 0, 2880, 1704, 1740, 1038, 570, 333},
		{"top taskbar", 0, 48, 1920, 1080, 800, 600, 560, 264},
		{"secondary", -1920, -200, 0, 840, 800, 601, -1360, 19},
		{"oversize", -800, 20, 0, 620, 1200, 900, -800, 20},
		{"too tall", 0, 30, 1200, 730, 600, 800, 300, 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x, y := centeredOrigin(tc.left, tc.top, tc.right, tc.bottom, tc.width, tc.height)
			if x != tc.x || y != tc.y {
				t.Fatalf("got (%d,%d), want (%d,%d)", x, y, tc.x, tc.y)
			}
		})
	}
}

func TestWindowWatchLifecycle(t *testing.T) {
	for _, mode := range []string{"timeout", "early exit", "move failed", "moved"} {
		t.Run(mode, func(t *testing.T) {
			pub := newRecordingPublisher()
			r := NewRunner(pub, RunnerOptions{}).(*runner)
			joined := make(chan struct{})
			attempts := 0
			var logs []string
			r.logf = func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }
			r.watchWindow = func(ctx context.Context, _ *processTree) error {
				defer close(joined)
				if mode == "moved" || mode == "move failed" {
					// Exercise the attempt even if the helper has already exited.
					ctx = t.Context()
				}
				if mode == "timeout" {
					expired, cancel := context.WithDeadline(context.Background(), time.Time{})
					defer cancel()
					ctx = expired
				}
				return waitForWindow(ctx, func() (bool, error) {
					attempts++
					switch mode {
					case "move failed":
						return false, errors.New("move failed")
					case "moved":
						return true, nil
					default:
						return false, nil
					}
				})
			}
			proc, id, err := r.Start(t.Context(), &Command{gameWindow: true, Path: testExe(t), Env: []string{helperEnvKey + "=1", helperModeKey + "=small-utf8"}}, "game")
			if err != nil {
				t.Fatal(err)
			}
			if err := proc.Wait(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-joined:
			default:
				t.Fatal("watcher still active after Wait")
			}
			events := pub.snapshot()
			if len(events) < 2 || events[0].Kind != event.GameStarted || events[len(events)-1].Kind != event.GameExited || events[len(events)-1].Err != nil {
				t.Fatalf("bad lifecycle: %+v", events)
			}
			gameLogs := 0
			for _, e := range events {
				if e.TaskID != id {
					t.Fatalf("unexpected session %q", e.TaskID)
				}
				if e.Kind == event.GameLog {
					gameLogs++
					if e.Log == nil || e.Log.Level != event.Info || e.Log.Text != "a🙂b" {
						t.Fatalf("unexpected game log: %+v", e.Log)
					}
				}
			}
			if gameLogs != 1 {
				t.Fatalf("game logs=%d, want only helper output", gameLogs)
			}
			want := 0
			if mode == "timeout" || mode == "move failed" {
				want = 1
			}
			if len(logs) != want {
				t.Fatalf("warnings=%v want %d", logs, want)
			}
			if want == 1 {
				reason := mode
				if mode == "timeout" {
					reason = context.DeadlineExceeded.Error()
				}
				if !strings.Contains(logs[0], reason) {
					t.Fatalf("missing failure reason: %s", logs[0])
				}
			}
			if (mode == "moved" || mode == "move failed") && attempts != 1 {
				t.Fatalf("attempts=%d", attempts)
			}
		})
	}
}

func TestKillDuringWindowWatchShutdown(t *testing.T) {
	pub := newRecordingPublisher()
	r := NewRunner(pub, RunnerOptions{}).(*runner)
	stopping, release := make(chan struct{}), make(chan struct{})
	r.watchWindow = func(ctx context.Context, _ *processTree) error {
		<-ctx.Done()
		close(stopping)
		<-release
		return ctx.Err()
	}
	proc, _, err := r.Start(t.Context(), &Command{
		gameWindow: true,
		Path:       testExe(t),
		Env:        []string{helperEnvKey + "=1", helperModeKey + "=multiline", helperExitKey + "=42"},
	}, "game")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopping:
	case <-time.After(15 * time.Second):
		close(release)
		t.Fatal("watcher not canceled on exit")
	}
	err = proc.Kill()
	close(release)
	if err != nil {
		t.Error(err)
	}
	if proc.Wait() == nil {
		t.Fatal("expected nonzero exit")
	}
	events := pub.snapshot()
	last := events[len(events)-1]
	if last.Kind != event.GameExited || last.Err == nil || last.Err.Code != "launch.exited" {
		t.Fatalf("natural exit misreported: %+v", last)
	}
}

func TestUnmarkedCommandSkipsWindowWatch(t *testing.T) {
	r := NewRunner(newRecordingPublisher(), RunnerOptions{}).(*runner)
	r.watchWindow = func(context.Context, *processTree) error { t.Error("started window watch for a processor"); return nil }
	proc, _, err := r.Start(t.Context(), &Command{
		Path: testExe(t), Env: []string{helperEnvKey + "=1", helperModeKey + "=small-utf8"},
	}, "processor")
	if err != nil {
		t.Fatal(err)
	}
	if err := proc.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestGameWindow(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		visible, owned, tool bool
		title                string
		want                 bool
	}{
		{"normal", true, false, false, "Minecraft 1.21.1", true},
		{"hidden", false, false, false, "Minecraft", false},
		{"owned", true, true, false, "Minecraft", false},
		{"tool", true, false, true, "Minecraft", false},
		{"loader", true, false, false, "Loading Minecraft", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isGameWindow(tc.visible, tc.owned, tc.tool, tc.title); got != tc.want {
				t.Fatalf("isGameWindow = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestSkipCentering(t *testing.T) {
	for _, tc := range []struct {
		name                                            string
		caption, maximized, minimized, fullscreen, want bool
	}{
		{"normal", true, false, false, false, false},
		{"no caption", false, false, false, false, true},
		{"maximized", true, true, false, false, true},
		{"minimized", true, false, true, false, true},
		{"covers screen", true, false, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := skipCentering(tc.caption, tc.maximized, tc.minimized, tc.fullscreen); got != tc.want {
				t.Fatalf("skipCentering = %t, want %t", got, tc.want)
			}
		})
	}
}
