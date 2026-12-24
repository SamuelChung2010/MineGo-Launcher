package gui

import (
	"slices"
	"testing"

	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/internal/gui/fakecore"
	"github.com/SamuelChung2010/MineGo/internal/version"
	"github.com/egoist/mygo/ui"
)

func TestWindowControlsAndTaskEmptyAction(t *testing.T) {
	m := NewModel(nil)
	var minimized, closed int
	tt := ui.NewTester(func() { m.WindowView(func() { minimized++ }, func() { closed++ }) }, 960, 620)
	t.Cleanup(tt.Close)
	if _, ok := tt.AccessByRole(ui.RoleButton, "MineGo"); !ok {
		t.Fatal("title lettering lost its accessible name")
	}
	for _, size := range [][2]float32{{960, 620}, {780, 520}, {1280, 720}} {
		tt.Resize(size[0], size[1])
		left, ok := tt.Find("最小化")
		right, ok2 := tt.Find("关闭窗口")
		if !ok || !ok2 || left.X+left.W > right.X || right.X+right.W > size[0] || right.Y != left.Y || right.H <= 0 {
			t.Fatalf("window controls at %v: %+v %+v", size, left, right)
		}
	}
	for range 2 {
		if err := tt.Click("MineGo"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(pageDuration / 4)
		if !tt.Animating() {
			t.Fatal("the dot did not animate on click")
		}
	}
	m.SetPage(PageDownloads)
	tt.Frame()
	for _, label := range []string{"最小化", "前往版本列表", "设置", "下载", "启动", "关闭窗口"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		if label == "前往版本列表" && !tt.HasText("可安装版本") {
			t.Fatal("empty task action did not open the version list")
		}
	}
	if minimized != 1 || closed != 1 || !tt.HasText("还没有游戏版本") || tt.HasText("任务管理") {
		t.Fatalf("minimize=%d close=%d texts=%q", minimized, closed, tt.Texts())
	}
	tt.Advance(pageDuration + staggerCount*rowDelay)
	if tt.Animating() {
		t.Error("idle launcher still animating after navigation")
	}
	assertCleanTester(t, tt)
}

func openActivity(t *testing.T, tt *ui.Tester) {
	t.Helper()
	waitUntil(t, tt, "active download in bottom bar", func() bool {
		_, ok := tt.Find("查看任务详情")
		return ok
	})
	if err := tt.Click("查看任务详情"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("任务管理") {
		t.Fatalf("expected task details, got %q", tt.Texts())
	}
}

func TestLaunchSidebarAndBottomActivity(t *testing.T) {
	_, m, tt := newWiredTestHarness(t, fakecore.Options{})
	find := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %s in %q", label, tt.Texts())
		}
		return r
	}
	absent := func(label string) {
		t.Helper()
		if _, ok := tt.Find(label); ok {
			t.Fatalf("unexpected %s in %q", label, tt.Texts())
		}
	}
	for _, label := range []string{"任务", "查看任务详情", "尚未启动", "我的版本", "最近玩过", "自动选择 Java"} {
		absent(label)
	}
	for _, size := range [][2]float32{{960, 620}, {1280, 720}, {780, 520}} {
		tt.Resize(size[0], size[1])
		avatar, play, pick, manage := find("默认皮肤头像"), find("启动游戏"), find("切换版本"), find("管理内容")
		if avatar.Center().X != play.Center().X || avatar.Y < find("离线").Y || avatar.Y+avatar.H >= play.Y ||
			pick.Y != manage.Y || pick.Y < play.Y+play.H || manage.X+manage.W > size[0]/3 || pick.Y+pick.H > size[1] {
			t.Fatalf("launch controls outside sidebar at %v: %+v %+v %+v %+v", size, avatar, play, pick, manage)
		}
	}
	m.Apply([]event.Event{{Kind: event.TaskStarted, TaskID: "a", Name: "测试安装"}})
	tt.Frame()
	find("总下载进度")
	m.Apply([]event.Event{
		{Kind: event.TaskProgress, TaskID: "a", Progress: event.Progress{Bytes: 25, BytesTotal: 100, BytesPerSec: 1024 * 1024}},
		{Kind: event.TaskStarted, TaskID: "b", Progress: event.Progress{Bytes: 125, BytesTotal: 200, BytesPerSec: 1024 * 1024}},
	})
	tt.Advance(progressDuration + pageDuration)
	bar := find("查看任务详情")
	if bar.Y+bar.H != 520 || bar.Y < find("管理内容").Y+find("管理内容").H || !tt.HasText("2 项进行中") || !tt.HasText("50.0 %") || !tt.HasText("2.0 MB/s") {
		t.Fatalf("unexpected activity bar %+v: %q", bar, tt.Texts())
	}
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	openActivity(t, tt)
	absent("查看任务详情")
	if err := tt.Click("返回上一页"); err != nil || !tt.HasText("保存设置") {
		t.Fatalf("return to settings: %v, %q", err, tt.Texts())
	}
	m.Apply([]event.Event{{Kind: event.TaskCancelled, TaskID: "b"}})
	tt.Frame()
	if !tt.HasText("25.0 %") || !tt.HasText("测试安装") {
		t.Fatalf("remaining task: %q", tt.Texts())
	}
	m.Apply([]event.Event{{Kind: event.TaskFinished, TaskID: "a"}})
	tt.Frame()
	absent("查看任务详情")
	for _, label := range []string{"下载", "下载记录", "清理已完成", "返回上一页"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	absent("下载记录")
	assertCleanTester(t, tt)
}

func TestMoreFollowsSettingsAndLinksToReleases(t *testing.T) {
	m := NewModel(nil)
	checks := 0
	m.SetCheckForUpdates(func() { checks++ })
	tt := ui.NewTester(func() { m.WindowView(func() {}, func() {}) }, 780, 520)
	t.Cleanup(tt.Close)
	for _, label := range []string{"设置", "更多"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	settings, ok := tt.Find("设置")
	more, found := tt.Find("更多")
	closeButton, _ := tt.Find("最小化")
	if !ok || !found || more.Y != settings.Y || settings.X+settings.W > more.X || more.X+more.W > closeButton.X {
		t.Fatalf("title bar order: settings=%+v more=%+v minimize=%+v", settings, more, closeButton)
	}
	if !tt.HasExactText(version.Launcher) || !tt.HasText("GitHub 仓库") {
		t.Fatalf("missing version or repository: %q", tt.Texts())
	}
	for _, label := range []string{"打开仓库", "发布页", "检查更新"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	if checks != 1 {
		t.Errorf("检查更新 checked %d times, want 1", checks)
	}
	const repo = "https://github.com/SamuelChung2010/MineGo-Launcher"
	if got := tt.OpenedURLs(); !slices.Equal(got, []string{repo, repo + "/releases"}) {
		t.Fatalf("opened %q", got)
	}
	assertCleanTester(t, tt)
}
