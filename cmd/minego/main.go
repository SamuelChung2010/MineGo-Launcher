// Command minego is MineGo Launcher, the desktop app.
//
// It runs the GUI (internal/gui) on MineGo Core (core.New), with the same
// directories as minego-cli: MineGo's data in the user's config directory
// and its cache in the user's cache directory. Until the settings name a
// game directory, the game goes in ".minecraft" in the data directory.
//
// Closing the window cancels the downloads that are running. A game that
// is running keeps running: the process exits once every game has exited,
// because on Windows Core runs games in a job object that ends them when
// this process ends. Lifecycle events go to the standard logger (stderr).
//
// Build and run with the MyGo CLI that go.mod pins:
//
//	go tool mygo dev     # development build, restarts on change
//	go tool mygo build   # packaged app in build/<os>-<arch>/
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/SamuelChung2010/MineGo/core"
	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/platform"
	"github.com/SamuelChung2010/MineGo/internal/gui"
	"github.com/SamuelChung2010/MineGo/internal/mygoadapter"
	"github.com/SamuelChung2010/MineGo/internal/version"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// cancelGrace bounds how long quitting waits for cancelled tasks to end.
const cancelGrace = 10 * time.Second

func main() {
	api, gameRoot, closeCore, err := openCore(os.UserConfigDir, os.UserCacheDir)
	if err != nil {
		log.Printf("minego: %v", err)
		showError(err)
		os.Exit(1)
	}
	defer closeCore()
	// Subscribe before anything starts, so that no game goes unseen.
	w := watch(api, log.Default())

	m := gui.NewModel(api)
	m.SetDefaultGameRoot(gameRoot)
	updates := newSelfUpdater(api, filepath.Dir(gameRoot)) // gameRoot is in the data directory
	m.SetUpdater(updates)
	// Nothing may touch the installed files after this returns: the process
	// may live on for a game, or end at once.
	mygo.App.OnQuit(updates.stop)
	mygo.App.WhenReady(func() {
		var win *mygo.Window
		win = mygo.NewWindow(mygo.WindowOptions{
			Title:     "MineGo Launcher",
			Width:     960,
			Height:    620,
			MinWidth:  780,
			MinHeight: 520,
			// Use the system frame and resize handles, with just the two
			// launcher controls. Omit StateKey to open centered every time.
			TitleBarStyle:     mygo.TitleBarHidden,
			HideWindowButtons: true,
			DisableMaximize:   true,
			DisableFullScreen: true,
			Content: ui.View(func() {
				m.WindowView(func() { win.Minimize() }, func() { win.Close() })
			}),
		})

		ctx, cancel := context.WithCancel(context.Background())
		sub := api.Subscribe(event.SubscribeOptions{Interval: 100 * time.Millisecond})
		go gui.Pump(ctx, sub, win.Update, m.Apply)
		watchMainThread(ctx)
		m.RefreshAsync(ctx, win.Update)
		m.StartUpdates(win.Update)
		win.OnClosed(func() {
			cancel()
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Printf("minego: %v", err)
	}
	// The window is gone; stop the downloads, keep the games.
	w.quit(api, cancelGrace)
}

// openCore returns the Core the app runs on, the default game directory
// and what closes the Core.
// configDir and cacheDir are os.UserConfigDir and os.UserCacheDir.
func openCore(configDir, cacheDir func() (string, error)) (core.API, string, func(), error) {
	var paths core.Paths
	for _, d := range []struct {
		base func() (string, error)
		out  *string
	}{{configDir, &paths.Data}, {cacheDir, &paths.Cache}} {
		base, err := d.base()
		if err != nil {
			return nil, "", nil, fmt.Errorf("finding MineGo's directories: %w", err)
		}
		if *d.out, err = filepath.Abs(filepath.Join(base, "MineGo")); err != nil {
			return nil, "", nil, fmt.Errorf("finding MineGo's directories: %w", err)
		}
	}
	api, err := core.New(core.Deps{
		Platform: platform.Current(), RosettaMissing: platform.RosettaMissing,
		Paths: paths, Proxy: mygoadapter.SystemProxy, LauncherVersion: version.Launcher,
		MicrosoftClientID: version.MicrosoftClientID, Secrets: mygoadapter.Secrets(),
	})
	if err != nil {
		return nil, "", nil, fmt.Errorf("starting MineGo Core: %w", err)
	}
	return api, filepath.Join(paths.Data, ".minecraft"), func() {}, nil
}

// showError shows why the launcher cannot start, until the window closes.
func showError(err error) {
	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{
			Title:  "MineGo Launcher",
			Width:  560,
			Height: 240,
			Content: ui.View(func() {
				ui.Column().Style(s.Padding(24), s.Gap(12)).Children(func() {
					ui.Text("MineGo 无法启动").Style(s.FontSize(18), s.FontWeight(s.Semibold))
					ui.Text(err.Error())
				})
			}),
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Printf("minego: %v", err)
	}
}
