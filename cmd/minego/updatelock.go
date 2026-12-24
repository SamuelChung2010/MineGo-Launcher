package main

import (
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

// updateLockFile, in MineGo's data directory, is locked by the one MineGo
// that may update the app. Two would each replace the installed version, and
// the second would replace the backup that a failed update goes back to.
const updateLockFile = "updater.lock"

const (
	// swapGrace bounds the wait for an update that is replacing the app's
	// files, a few renames once it is unpacked.
	swapGrace = 30 * time.Second
	// cleanGrace bounds the wait for a cancelled download to remove its
	// files; what it leaves goes at the next start (removeStaleUpdates).
	cleanGrace = 2 * time.Second
)

// holdUpdates makes this process the one that updates the app, until it
// quits, and reports whether it is. dataDir is MineGo's data directory.
// Call it before App.Run.
func holdUpdates(dataDir string) bool {
	err := os.MkdirAll(dataDir, 0o755)
	var lock *os.File
	if err == nil {
		lock, err = tryLock(filepath.Join(dataDir, updateLockFile))
	}
	if err != nil {
		log.Printf("minego: not updating: %v", err)
		return false
	}
	if lock == nil {
		log.Print("minego: not updating: another MineGo does")
		return false
	}
	if runtime.GOOS == "darwin" {
		// MyGo replaces the bundle once this process has exited, which may
		// be long after its window closed, when a game runs: keep the lock
		// until then.
		heldLock = lock
		return true
	}
	dir := installDir()
	if mygo.Updater.Enabled() {
		removeStaleUpdates(dir)
	}
	// Before Relaunch starts the new version, which takes the lock.
	mygo.App.OnQuit(func() {
		waitForUpdate(dir, swapGrace, cleanGrace)
		_ = lock.Close()
	})
	return true
}

// heldLock keeps the lock on macOS open, not garbage collected, until exit.
var heldLock *os.File

// installDir is the directory that an update replaces the files of.
func installDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return filepath.Dir(exe)
}

// updateWork returns the directories in which MyGo's updater downloads and
// unpacks updates of the app in dir: ".<name>.update-<random>" beside dir,
// removed once the update is in place, failed or was cancelled. The new
// version is in "app" inside it from when it is unpacked.
func updateWork(dir string) []string {
	if dir == "" {
		return nil
	}
	parent, prefix := filepath.Dir(dir), "."+filepath.Base(dir)+".update-"
	entries, _ := os.ReadDir(parent)
	var work []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), prefix) {
			work = append(work, filepath.Join(parent, e.Name()))
		}
	}
	return work
}

// removeStaleUpdates removes what updates that were cut off left. Only the
// holder of the lock makes such directories, so none is in use.
func removeStaleUpdates(dir string) {
	for _, w := range updateWork(dir) {
		if err := os.RemoveAll(w); err != nil {
			log.Printf("minego: removing an unfinished update: %v", err)
		}
	}
}

// waitForUpdate waits until no update is under way in dir, so that quitting
// does not leave the app half replaced: up to swap once the new version is
// being unpacked or put in place, and only up to clean while it downloads.
func waitForUpdate(dir string, swap, clean time.Duration) {
	start := time.Now()
	for {
		limit, work := clean, updateWork(dir)
		if len(work) == 0 {
			return
		}
		for _, w := range work {
			if _, err := os.Stat(filepath.Join(w, "app")); err == nil {
				limit = swap
			}
		}
		if time.Since(start) >= limit {
			log.Printf("minego: quitting during an update after %v", limit)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}
