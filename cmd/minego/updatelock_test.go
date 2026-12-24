package main

import (
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func TestOneProcessUpdates(t *testing.T) {
	path := filepath.Join(t.TempDir(), updateLockFile)
	first, err := tryLock(path)
	if err != nil || first == nil {
		t.Fatalf("first lock = %v, %v", first, err)
	}
	// Locks belong to open files, so a second one here stands for another process.
	if second, err := tryLock(path); err != nil || second != nil {
		t.Fatalf("second lock = %v, %v; want none while the first is held", second, err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := tryLock(path)
	if err != nil || again == nil {
		t.Fatalf("lock after the first closed = %v, %v", again, err)
	}
	_ = again.Close()
}

// updateDirs makes an app directory and, beside it, a directory of MyGo's
// updater.
func updateDirs(t *testing.T) (app, work string) {
	t.Helper()
	parent := t.TempDir()
	app, work = filepath.Join(parent, "MineGo Launcher"), filepath.Join(parent, ".MineGo Launcher.update-123")
	for _, d := range []string{app, work} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return app, work
}

func TestRemoveStaleUpdates(t *testing.T) {
	app, work := updateDirs(t)
	other := filepath.Join(filepath.Dir(app), ".Other.update-1")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	removeStaleUpdates(app)
	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Errorf("the unfinished update is still there: %v", err)
	}
	for _, d := range []string{app, other} {
		if _, err := os.Stat(d); err != nil {
			t.Errorf("removed too much: %v", err)
		}
	}
}

// PR #122 review: quitting while an update replaces the app's files must let
// it finish.
func TestQuitWaitsForUpdateInPlace(t *testing.T) {
	app, work := updateDirs(t)
	if err := os.Mkdir(filepath.Join(work, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		go func() {
			time.Sleep(10 * time.Second)
			_ = os.RemoveAll(work)
		}()
		waitForUpdate(app, 30*time.Second, 2*time.Second)
		if d := time.Since(start); d < 10*time.Second || d > 11*time.Second {
			t.Errorf("waited %v, want until the update was done after 10s", d)
		}
	})
}

func TestQuitDoesNotWaitLong(t *testing.T) {
	for _, tc := range []struct {
		name     string
		unpacked bool
		want     time.Duration
	}{
		{"downloading", false, 2 * time.Second},
		{"stuck", true, 30 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, work := updateDirs(t)
			if tc.unpacked {
				if err := os.Mkdir(filepath.Join(work, "app"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				waitForUpdate(app, 30*time.Second, 2*time.Second)
				if d := time.Since(start); d < tc.want || d > tc.want+time.Second {
					t.Errorf("waited %v, want %v", d, tc.want)
				}
			})
		})
	}
}
