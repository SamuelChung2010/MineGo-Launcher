package main

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/SamuelChung2010/MineGo/core"
	"github.com/SamuelChung2010/MineGo/core/netx"
	"github.com/SamuelChung2010/MineGo/internal/gui"
	"github.com/SamuelChung2010/MineGo/internal/mygoadapter"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
)

// updateLockFile, in MineGo's data directory, is locked by the MineGo that
// is replacing the installed version.
const updateLockFile = "updater.lock"

// startedPath and startedFile are the executable as this process started from it. Taken
// before main, the latter differs from the file once another version is installed.
var startedPath, startedFile = statExecutable()

func statExecutable() (string, os.FileInfo) {
	path, err := os.Executable()
	if err != nil {
		return "", nil
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", nil
	}
	return path, info
}

// selfUpdater is the gui.Updater of the app, on mygo.Updater (ADR 0013). It
// installs only what is signed with the key of updates.publicKey in
// mygo.json; builds without that key, such as go run, never update.
//
// An installation has the app's files to itself: it holds updateLockFile,
// starts only when the installed version is still the running one, and stop
// waits for it to end. So no version is installed twice, which would replace
// the backup that MyGo goes back to when the new version does not start.
type selfUpdater struct {
	lockPath string
	// exe and started are startedPath and startedFile.
	exe     string
	started os.FileInfo
	// staged is set on macOS: MyGo leaves a new version to a helper process,
	// which puts it in place once this process has exited.
	staged bool

	mu        sync.Mutex
	stopped   bool
	cancel    context.CancelFunc // of the installation that runs, if any
	running   sync.WaitGroup
	installed bool
	found     *mygo.Update
	// held is the lock of a staged version (install).
	held *os.File
}

// newSelfUpdater returns the updater of the app; dataDir is MineGo's data
// directory.
func newSelfUpdater(api core.API, dataDir string) *selfUpdater {
	// The network settings of downloads apply to updates too. Like Core,
	// this reads them once: a change takes effect at the next launch.
	if cfg, err := api.Settings(); err != nil {
		log.Printf("minego: updates use the system proxy: %v", err)
	} else if client, err := netx.NewClient(cfg.Network, mygoadapter.SystemProxy); err != nil {
		log.Printf("minego: updates use the system proxy: %v", err)
	} else {
		updater.SetHTTPClient(client)
	}
	return &selfUpdater{lockPath: filepath.Join(dataDir, updateLockFile), exe: startedPath, started: startedFile, staged: runtime.GOOS == "darwin"}
}

func (u *selfUpdater) Check(ctx context.Context) (*gui.Release, error) {
	if u.replaced() {
		return nil, gui.ErrUpdateReplaced
	}
	up, err := mygo.Updater.Check(ctx)
	if errors.Is(err, mygo.ErrUpdatesDisabled) {
		return nil, gui.ErrUpdatesDisabled
	}
	if err != nil {
		log.Printf("minego: %v", err)
		return nil, err
	}
	if up == nil {
		return nil, nil
	}
	u.mu.Lock()
	u.found = up
	u.mu.Unlock()
	return &gui.Release{Version: up.Version, Notes: up.Notes, DownloadOnly: runtime.GOOS == "linux"}, nil
}

func (u *selfUpdater) Install(ctx context.Context, progress func(done, total int64)) error {
	// Linux replacement is not enabled until both installation types pass
	// real-desktop acceptance (#140). Checking and signed artifacts remain.
	if runtime.GOOS == "linux" {
		return gui.ErrUpdatesDisabled
	}
	u.mu.Lock()
	up := u.found
	u.mu.Unlock()
	if up == nil {
		return errors.New("no update was found")
	}
	err := u.install(ctx, func(ctx context.Context) error { return up.Install(ctx, progress) })
	if err != nil {
		log.Printf("minego: installing %s: %v", up.Version, err)
	}
	return err
}

func (u *selfUpdater) Relaunch()          { mygo.App.Relaunch() }
func (u *selfUpdater) RolledBack() string { return mygo.Updater.RolledBack() }

// replaced reports whether another version was installed, or on macOS
// staged by this process, since this process started.
func (u *selfUpdater) replaced() bool {
	u.mu.Lock()
	installed := u.installed
	u.mu.Unlock()
	if installed || u.started == nil {
		return installed
	}
	now, err := os.Stat(u.exe)
	return err != nil || !os.SameFile(u.started, now) || now.Size() != u.started.Size() || !now.ModTime().Equal(u.started.ModTime())
}

// install runs do, which replaces the installed version, alone and unless
// stop was called.
func (u *selfUpdater) install(ctx context.Context, do func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	u.mu.Lock()
	if u.stopped || u.cancel != nil {
		u.mu.Unlock()
		return context.Canceled
	}
	u.cancel = cancel
	u.running.Add(1)
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		u.cancel = nil
		u.mu.Unlock()
		u.running.Done()
	}()

	if err := os.MkdirAll(filepath.Dir(u.lockPath), 0o755); err != nil {
		return err
	}
	lock, err := tryLock(u.lockPath)
	if err != nil {
		return err
	}
	if lock == nil {
		return gui.ErrUpdateBusy
	}
	if u.replaced() {
		_ = lock.Close()
		return gui.ErrUpdateReplaced
	}
	unshare := func() {}
	if u.staged {
		// The helper starts within do and takes over the lock: it is free
		// once both this process and the helper have ended, with the new
		// version in place.
		if unshare, err = shareLock(lock); err != nil {
			_ = lock.Close()
			return err
		}
	} else {
		removeStaleUpdates(filepath.Dir(u.exe))
	}
	err = do(ctx)
	unshare()
	if err != nil {
		_ = lock.Close()
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.installed = true
	if u.staged {
		u.held = lock
		return nil
	}
	_ = lock.Close()
	return nil
}

// stop refuses further installations, cancels the one that runs and waits
// for it to end: a download stops, and files being replaced all are.
func (u *selfUpdater) stop() {
	u.mu.Lock()
	u.stopped = true
	if u.cancel != nil {
		u.cancel()
	}
	u.mu.Unlock()
	u.running.Wait()
}

// removeStaleUpdates removes what installations into dir that were cut off,
// as by a crash, left beside it: MyGo unpacks updates in
// ".<name>.update-<random>". Only the holder of the lock makes them.
func removeStaleUpdates(dir string) {
	parent, prefix := filepath.Dir(dir), "."+filepath.Base(dir)+".update-"
	entries, _ := os.ReadDir(parent)
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), prefix) {
			if err := os.RemoveAll(filepath.Join(parent, e.Name())); err != nil {
				log.Printf("minego: removing an unfinished update: %v", err)
			}
		}
	}
}
