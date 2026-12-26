package gui

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/egoist/mygo/ui"
)

type fakeUpdater struct {
	release    *Release
	checkErr   error
	install    func(ctx context.Context, progress func(done, total int64)) error
	undone     string
	relaunched int
}

func (f *fakeUpdater) Check(context.Context) (*Release, error) { return f.release, f.checkErr }
func (f *fakeUpdater) Install(ctx context.Context, progress func(done, total int64)) error {
	return f.install(ctx, progress)
}
func (f *fakeUpdater) Relaunch()          { f.relaunched++ }
func (f *fakeUpdater) RolledBack() string { return f.undone }

// updateTest shows the window of a MineGo with the updater u and lets its
// launch check end.
func updateTest(t *testing.T, u *fakeUpdater, run func(m *Model, tt *ui.Tester)) {
	synctest.Test(t, func(t *testing.T) {
		m := NewModel(nil)
		m.SetUpdater(u)
		tt := ui.NewTester(m.View, 1040, 680)
		m.StartUpdates(m.Post)
		settle(tt)
		run(m, tt)
		assertCleanTester(t, tt)
		tt.Close()
	})
}

// settle runs what was posted, and what goroutines started by it post.
func settle(tt *ui.Tester) {
	for range 3 {
		tt.Frame()
		synctest.Wait()
	}
	tt.Frame()
}

func click(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("%s: %v; texts %q", label, err, tt.Texts())
	}
	settle(tt)
}

func wantText(t *testing.T, tt *ui.Tester, text string) {
	t.Helper()
	if !tt.HasText(text) {
		t.Fatalf("no %q in %q", text, tt.Texts())
	}
}

func TestUpdateFromToastToRelaunch(t *testing.T) {
	half, finish := make(chan struct{}), make(chan struct{})
	u := &fakeUpdater{release: &Release{Version: "9.9.9", Notes: "- 更快"}}
	u.install = func(_ context.Context, progress func(done, total int64)) error {
		progress(50, 100)
		<-half
		progress(100, 100)
		<-finish
		return nil
	}
	updateTest(t, u, func(m *Model, tt *ui.Tester) {
		half, finish = make(chan struct{}), make(chan struct{}) // of this bubble
		wantText(t, tt, "MineGo 9.9.9 可以更新了")
		click(t, tt, "查看")
		wantText(t, tt, "更快")
		click(t, tt, "安装更新")
		wantText(t, tt, "正在下载 9.9.9：50%")
		close(half)
		settle(tt)
		wantText(t, tt, "正在安装 9.9.9…")
		close(finish)
		settle(tt)
		wantText(t, tt, "新版本已安装")
		click(t, tt, "立即重启")
		if u.relaunched != 1 {
			t.Errorf("relaunched %d times, want 1", u.relaunched)
		}
	})
}

func TestUpdateCancelled(t *testing.T) {
	u := &fakeUpdater{release: &Release{Version: "9.9.9"}}
	u.install = func(ctx context.Context, progress func(done, total int64)) error {
		progress(10, 100)
		<-ctx.Done()
		return ctx.Err()
	}
	updateTest(t, u, func(m *Model, tt *ui.Tester) {
		m.SetPage(PageMore)
		settle(tt)
		click(t, tt, "安装更新")
		click(t, tt, "取消")
		wantText(t, tt, "安装更新") // offered again
	})
}

// The launch check is quiet; a check the user asked for explains itself.
func TestUpdateCheckFailure(t *testing.T) {
	u := &fakeUpdater{checkErr: errors.New("mygo: checking for updates: dial tcp")}
	updateTest(t, u, func(m *Model, tt *ui.Tester) {
		m.SetPage(PageMore)
		settle(tt)
		wantText(t, tt, "启动时自动检查新版本。")
		click(t, tt, "检查更新")
		wantText(t, tt, "常见原因是连不上 GitHub")
		if tt.HasText("mygo") {
			t.Errorf("shows the raw error: %q", tt.Texts())
		}
		u.checkErr = nil
		click(t, tt, "检查更新")
		wantText(t, tt, "已是最新版本。")
		u.checkErr = ErrUpdateReplaced
		click(t, tt, "检查更新")
		wantText(t, tt, "立即重启")
	})
}

func TestUpdateUndoneIsTold(t *testing.T) {
	updateTest(t, &fakeUpdater{undone: "9.9.9"}, func(m *Model, tt *ui.Tester) {
		wantText(t, tt, "MineGo 9.9.9 没能启动")
	})
}

func TestUpdateInstallFailure(t *testing.T) {
	u := &fakeUpdater{release: &Release{Version: "9.9.9"}}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{errors.New("mygo: the update is not signed"), "没有通过签名校验的更新不会安装"},
		{ErrUpdateBusy, "另一个 MineGo 正在安装更新"},
		{ErrUpdateReplaced, "新版本已安装"},
	} {
		u.install = func(context.Context, func(done, total int64)) error { return tc.err }
		updateTest(t, u, func(m *Model, tt *ui.Tester) {
			m.SetPage(PageMore)
			settle(tt)
			click(t, tt, "安装更新")
			wantText(t, tt, tc.want)
		})
	}
}

func TestDownloadOnlyUpdate(t *testing.T) {
	u := &fakeUpdater{release: &Release{Version: "9.9.9", DownloadOnly: true}}
	updateTest(t, u, func(m *Model, tt *ui.Tester) {
		m.SetPage(PageMore)
		settle(tt)
		wantText(t, tt, "请到发布页手动安装")
		wantText(t, tt, "下载新版本")
		if tt.HasText("安装更新") {
			t.Fatal("download-only release exposes install button")
		}
		// Even a direct call may not dispatch an installation.
		m.installUpdate(m.Post)
		settle(tt)
		if m.update.phase.Peek() != updateAvailable {
			t.Fatal("download-only release started an installation")
		}
	})
}
