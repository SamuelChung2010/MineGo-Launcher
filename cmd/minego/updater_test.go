package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/SamuelChung2010/MineGo/internal/gui"
)

// testInstall is an installed app that updaters, one for each MineGo
// running from it, replace.
type testInstall struct{ dir, exe string }

func newTestInstall(t *testing.T) testInstall {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "MineGo Launcher")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	in := testInstall{dir, filepath.Join(dir, "minego")}
	if err := os.WriteFile(in.exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	return in
}

// start returns the updater of a MineGo that starts now.
func (in testInstall) start(t *testing.T) *selfUpdater {
	t.Helper()
	info, err := os.Stat(in.exe)
	if err != nil {
		t.Fatal(err)
	}
	u := &selfUpdater{lockPath: filepath.Join(filepath.Dir(in.dir), "data", updateLockFile), exe: in.exe, started: info}
	t.Cleanup(func() {
		if u.held != nil {
			_ = u.held.Close()
		}
	})
	return u
}

// replace puts a new version in place, as MyGo does: by renaming.
func (in testInstall) replace(context.Context) error {
	next := in.exe + ".next"
	if err := os.WriteFile(next, []byte("new version"), 0o755); err != nil {
		return err
	}
	return os.Rename(next, in.exe)
}

// PR #122 review: whether or not a window shows it, an installation that is
// replacing files ends before quitting goes on, and none starts afterwards,
// though the process may live on for a running game.
func TestStopWaitsForInstallation(t *testing.T) {
	in := newTestInstall(t)
	u := in.start(t)
	replacing, finish := make(chan struct{}), make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- u.install(context.Background(), func(ctx context.Context) error {
			close(replacing)
			<-ctx.Done() // stop cancels, too late to stop the replacing
			<-finish
			return in.replace(ctx)
		})
	}()
	<-replacing
	stopped := make(chan struct{})
	go func() {
		u.stop()
		close(stopped)
	}()
	// The installation goes on only once stop has cancelled it, so stop is
	// under way when finish closes.
	select {
	case <-stopped:
		t.Fatal("stop returned while files were being replaced")
	case finish <- struct{}{}:
	}
	<-stopped
	if b, err := os.ReadFile(in.exe); err != nil || string(b) != "new version" {
		t.Errorf("executable after stop = %q, %v; want the new version", b, err)
	}
	if err := <-result; err != nil {
		t.Errorf("install = %v", err)
	}
	if err := u.install(context.Background(), func(context.Context) error {
		t.Error("installed after stop")
		return nil
	}); !errors.Is(err, context.Canceled) {
		t.Errorf("install after stop = %v, want cancelled", err)
	}
}

func TestStopCancelsDownload(t *testing.T) {
	u := newTestInstall(t).start(t)
	downloading, result := make(chan struct{}), make(chan error, 1)
	go func() {
		result <- u.install(context.Background(), func(ctx context.Context) error {
			close(downloading)
			<-ctx.Done()
			return ctx.Err()
		})
	}()
	<-downloading
	u.stop()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Errorf("install = %v, want cancelled", err)
	}
}

// PR #122 review: a second MineGo must not install the version again, which
// would replace the backup of the old one.
func TestOneInstallationForTwoMineGos(t *testing.T) {
	in := newTestInstall(t)
	first, second := in.start(t), in.start(t)
	never := func(context.Context) error {
		t.Error("the second MineGo installed too")
		return nil
	}
	if err := first.install(context.Background(), func(ctx context.Context) error {
		if err := second.install(ctx, never); !errors.Is(err, gui.ErrUpdateBusy) {
			t.Errorf("second install during the first = %v, want busy", err)
		}
		return in.replace(ctx)
	}); err != nil {
		t.Fatal(err)
	}
	if first.held != nil { // macOS: the first one exits
		if runtime.GOOS != "darwin" {
			t.Error("the lock is held after the installation")
		}
		_ = first.held.Close()
		first.held = nil
	}
	if err := second.install(context.Background(), never); !errors.Is(err, gui.ErrUpdateReplaced) {
		t.Errorf("second install after the first = %v, want replaced", err)
	}
	for name, u := range map[string]*selfUpdater{"first": first, "second": second} {
		if _, err := u.Check(context.Background()); !errors.Is(err, gui.ErrUpdateReplaced) {
			t.Errorf("%s check = %v, want replaced", name, err)
		}
	}

	// The new version updates itself in turn, also while they still run.
	if err := in.start(t).install(context.Background(), in.replace); err != nil {
		t.Errorf("install from the new version = %v", err)
	}
}

func TestFailedInstallationCanBeRetried(t *testing.T) {
	in := newTestInstall(t)
	u := in.start(t)
	broken := errors.New("not signed")
	if err := u.install(context.Background(), func(context.Context) error { return broken }); !errors.Is(err, broken) {
		t.Fatalf("install = %v", err)
	}
	if err := u.install(context.Background(), in.replace); err != nil {
		t.Errorf("second try = %v", err)
	}
}

func TestInstallationRemovesStaleUpdates(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("kept on macOS, where MyGo may still use them")
	}
	in := newTestInstall(t)
	parent := filepath.Dir(in.dir)
	stale, other := filepath.Join(parent, ".MineGo Launcher.update-1"), filepath.Join(parent, ".Other.update-1")
	for _, d := range []string{stale, other} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := in.start(t).install(context.Background(), in.replace); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("the unfinished update is still there: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("removed another app's: %v", err)
	}
}
