package gui

import (
	"context"
	"errors"
	"fmt"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// Updater finds and installs new versions of MineGo (ADR 0013); cmd/minego
// implements it. Its methods may block and are called off the main thread,
// except Relaunch and RolledBack.
type Updater interface {
	// Check returns the version newer than the running one, or nil. It fails
	// with ErrUpdateReplaced when a newer one is installed already.
	Check(ctx context.Context) (*Release, error)
	// Install downloads, verifies and installs the version Check found last;
	// it runs from the next start on.
	Install(ctx context.Context, progress func(done, total int64)) error
	// Relaunch closes MineGo and starts the installed version.
	Relaunch()
	// RolledBack returns, once, the version that was undone because it did
	// not start, or "".
	RolledBack() string
}

// Release is a new version of MineGo.
type Release struct {
	Version      string
	Notes        string // Markdown
	DownloadOnly bool   // The platform offers manual installation only.
}

// Errors of Updater that the page explains in words of their own.
var (
	ErrUpdatesDisabled = errors.New("this build does not update itself")
	ErrUpdateBusy      = errors.New("another MineGo is installing an update")
	ErrUpdateReplaced  = errors.New("a new version is installed already")
)

type updatePhase int

const (
	updateIdle updatePhase = iota
	updateChecking
	updateCurrent
	updateAvailable
	updateInstalling
	updateInstalled
	updateFailed
)

// updateState is what the "更多" page shows of updates. Main thread only.
type updateState struct {
	phase   *ui.Signal[updatePhase]
	release *ui.Signal[Release]
	// progress is the installed share from 0 to 1, or -1 when unknown.
	progress *ui.Signal[float64]
	failure  *ui.Signal[string]
	cancel   context.CancelFunc
}

func newUpdateState() updateState {
	return updateState{
		phase:    ui.NewSignal(updateIdle),
		release:  ui.NewSignal(Release{}),
		progress: ui.NewSignal(-1.0),
		failure:  ui.NewSignal(""),
	}
}

// SetUpdater sets what finds and installs new versions. Call it before the
// window opens.
func (m *Model) SetUpdater(u Updater) { m.updater = u }

// StartUpdates tells of an update that was undone and looks for a new
// version, quietly unless there is one. Call it on the main thread once the
// window opened; post runs a function there (mygo.Window.Update).
func (m *Model) StartUpdates(post func(func())) {
	if m.updater == nil {
		return
	}
	// Posted, so that the view, which has the toasts, is there.
	post(func() {
		if v := m.updater.RolledBack(); v != "" {
			m.showToast(ui.Toast{
				ID: "update-undone", Type: "error", Timeout: 20 * time.Second,
				Title:       "MineGo " + v + " 没能启动",
				Description: "它在打开窗口前就退出了，已自动换回原来的版本。",
			})
		}
		m.checkForUpdate(post, false)
	})
}

func (m *Model) showToast(t ui.Toast) {
	if m.toast != nil {
		m.toast(t)
	}
}

// checkForUpdate looks for a new version. Unless the user asked, it says
// nothing when there is none or the check fails.
func (m *Model) checkForUpdate(post func(func()), asked bool) {
	st := &m.update
	switch st.phase.Peek() {
	case updateChecking, updateInstalling, updateInstalled:
		return
	}
	if m.updater == nil {
		return
	}
	ctx, up := m.baseContext(), m.updater
	st.phase.Set(updateChecking)
	go func() {
		r, err := up.Check(ctx)
		post(func() {
			switch {
			case errors.Is(err, ErrUpdateReplaced):
				st.phase.Set(updateInstalled)
			case err != nil && asked:
				st.fail(err)
			case err != nil:
				st.phase.Set(updateIdle)
			case r == nil:
				st.phase.Set(updateCurrent)
			default:
				st.release.Set(*r)
				st.phase.Set(updateAvailable)
				if !asked && m.page.Peek() != PageMore {
					m.showToast(ui.Toast{
						ID: "update", Timeout: 12 * time.Second,
						Title:    "MineGo " + r.Version + " 可以更新了",
						Action:   "查看",
						OnAction: func() { m.SetPage(PageMore) },
					})
				}
			}
		})
	}()
}

// installUpdate installs the version that is offered.
func (m *Model) installUpdate(post func(func())) {
	st := &m.update
	if st.phase.Peek() != updateAvailable || st.release.Peek().DownloadOnly {
		return
	}
	ctx, cancel := context.WithCancel(m.baseContext())
	st.cancel = cancel
	st.progress.Set(-1)
	st.phase.Set(updateInstalling)
	up, percent := m.updater, int64(-1)
	go func() {
		defer cancel()
		err := up.Install(ctx, func(done, total int64) {
			if total <= 0 || done*100/total == percent {
				return
			}
			percent = done * 100 / total
			fraction := float64(done) / float64(total)
			if done >= total {
				fraction = -1 // verifying and replacing: no share is known
			}
			post(func() { st.progress.Set(fraction) })
		})
		cancelled := ctx.Err() != nil // before the deferred cancel
		post(func() {
			switch {
			case err == nil || errors.Is(err, ErrUpdateReplaced):
				st.phase.Set(updateInstalled)
			case cancelled:
				st.phase.Set(updateAvailable)
			default:
				st.fail(err)
			}
		})
	}()
}

func (st *updateState) fail(err error) {
	st.failure.Set(describeUpdateError(err))
	st.phase.Set(updateFailed)
}

func describeUpdateError(err error) string {
	switch {
	case errors.Is(err, ErrUpdatesDisabled):
		return "这个安装位置或构建不能自动更新，请到发布页下载安装包。"
	case errors.Is(err, ErrUpdateBusy):
		return "另一个 MineGo 正在安装更新，请等它完成后重新打开 MineGo。"
	}
	return "更新没有完成，当前版本不受影响。常见原因是连不上 GitHub，可以在“设置”中配置代理并重启 MineGo。没有通过签名校验的更新不会安装。"
}

func (m *Model) updateCaption() string {
	st := &m.update
	switch st.phase.Get() {
	case updateChecking:
		return "正在检查更新…"
	case updateCurrent:
		return "已是最新版本。"
	case updateAvailable:
		if st.release.Get().DownloadOnly {
			return "新版本 " + st.release.Get().Version + " 可以下载，请到发布页手动安装。"
		}
		return "新版本 " + st.release.Get().Version + " 可以安装。"
	case updateInstalling:
		if p := st.progress.Get(); p >= 0 {
			return fmt.Sprintf("正在下载 %s：%.0f%%", st.release.Get().Version, p*100)
		}
		return "正在安装 " + st.release.Get().Version + "…"
	case updateInstalled:
		return "新版本已安装，下次打开时生效。现在重启会取消正在进行的下载，不会关闭正在运行的游戏。"
	case updateFailed:
		return st.failure.Get()
	}
	return "启动时自动检查新版本。"
}

// updateButton is the action that fits the phase.
func (m *Model) updateButton() {
	st, post := &m.update, ui.Current().Post
	ui.DynamicOn(st.phase.Get, func(phase updatePhase) {
		switch phase {
		case updateAvailable:
			ui.DynamicOn(func() bool { return st.release.Get().DownloadOnly }, func(downloadOnly bool) {
				if downloadOnly {
					primary("下载新版本").OnClick(func() { ui.Current().OpenURL(repositoryURL + "/releases/latest") })
				} else {
					primary("安装更新").OnClick(func() { m.installUpdate(post) })
				}
			})
		case updateInstalling:
			// Too late once the new version is being put in place.
			button("取消").Disabled(func() bool { return st.progress.Get() < 0 }).OnClick(func() { st.cancel() })
		case updateInstalled:
			primary("立即重启").OnClick(func() { m.updater.Relaunch() })
		default:
			primary("检查更新").Disabled(func() bool { return st.phase.Get() == updateChecking }).
				OnClick(func() { m.checkForUpdate(post, true) })
		}
	})
}

// updateDetails shows the notes of the version offered and the download.
func (m *Model) updateDetails() {
	st := &m.update
	ui.Show(func() bool { return st.phase.Get() == updateInstalling }, func() {
		animatedProgress(st.progress.Get, "更新进度")
	})
	ui.Show(func() bool {
		p := st.phase.Get()
		return (p == updateAvailable || p == updateInstalling) && st.release.Get().Notes != ""
	}, func() {
		ui.Column().Style(successBannerStyle, s.Align(s.Stretch)).Children(func() {
			markdown.View(func() string { return st.release.Get().Notes }, nil)
		})
	})
}
