package gui

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/SamuelChung2010/MineGo/core"
	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/modloader"
	"github.com/SamuelChung2010/MineGo/core/task"
	"github.com/SamuelChung2010/MineGo/internal/gui/fakecore"
	"github.com/egoist/mygo/ui"
)

type recordingInstallAPI struct {
	core.API
	mu       sync.Mutex
	requests []core.InstallRequest

	loaderGate   map[modloader.Kind]chan struct{}
	loaderErrors map[modloader.Kind]error
	loaderEmpty  map[modloader.Kind]bool
	loaderStarts map[modloader.Kind]chan struct{}
}

func (r *recordingInstallAPI) InstallGame(req core.InstallRequest) task.ID {
	r.mu.Lock()
	r.requests = append(r.requests, req)
	r.mu.Unlock()
	return r.API.InstallGame(req)
}

func (r *recordingInstallAPI) Requests() []core.InstallRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]core.InstallRequest, len(r.requests))
	copy(out, r.requests)
	return out
}

func (r *recordingInstallAPI) LoaderVersions(ctx context.Context, loader modloader.Kind, gameVersion string) ([]modloader.Version, error) {
	r.mu.Lock()
	started := r.loaderStarts[loader]
	gate := r.loaderGate[loader]
	err := r.loaderErrors[loader]
	empty := r.loaderEmpty[loader]
	r.mu.Unlock()

	if started != nil {
		select {
		case started <- struct{}{}:
		default:
		}
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err != nil {
		return nil, err
	}
	if empty {
		return nil, nil
	}
	return r.API.LoaderVersions(ctx, loader, gameVersion)
}

func newRecordingHarness(t *testing.T, opts fakecore.Options) (*fakecore.FakeCore, *recordingInstallAPI, *Model, *ui.Tester) {
	t.Helper()
	opts.ManualStep = true
	fc := fakecore.New(opts)
	rec := &recordingInstallAPI{
		API:          fc,
		loaderGate:   make(map[modloader.Kind]chan struct{}),
		loaderErrors: make(map[modloader.Kind]error),
		loaderEmpty:  make(map[modloader.Kind]bool),
		loaderStarts: make(map[modloader.Kind]chan struct{}),
	}
	m := NewModel(rec)
	m.LoadSync(context.Background())

	tt := ui.NewTester(m.View, 1040, 680)
	ctx, cancel := context.WithCancel(context.Background())
	sub := fc.Subscribe(event.SubscribeOptions{Interval: time.Millisecond})
	done := make(chan struct{})
	go func() {
		Pump(ctx, sub, m.Post, m.Apply)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		tt.Close()
		fc.Close()
	})
	return fc, rec, m, tt
}

func TestDownloadLeftNavigationAndCommunityPlaceholders(t *testing.T) {
	_, _, tt := newWiredTestHarness(t, fakecore.Options{})

	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"游戏", "原版游戏", "社区资源", "Mod", "整合包", "数据包", "资源包", "光影包", "地图", "BMCLAPI"} {
		if !tt.HasText(want) {
			t.Errorf("download page missing %q: %q", want, tt.Texts())
		}
	}

	for _, tab := range []string{"Mod", "整合包", "数据包", "资源包", "光影包", "地图"} {
		if err := tt.Click(tab); err != nil {
			t.Fatalf("click community tab %q: %v", tab, err)
		}
		waitUntil(t, tt, "community page "+tab+" loaded", func() bool {
			return tt.HasText("搜索") && tt.HasText("重置条件") && tt.HasText("数据来源：MCIM")
		})
	}

	if err := tt.Click("原版游戏"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("版本列表") || !tt.HasText("BMCLAPI") {
		t.Errorf("returning to game versions failed: %q", tt.Texts())
	}

	assertCleanTester(t, tt)
}

func TestInstallPageLoaderStatesLoadingEmptyErrorRetry(t *testing.T) {
	_, rec, _, tt := newRecordingHarness(t, fakecore.Options{})

	fabricStarted := make(chan struct{}, 1)
	fabricRelease := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-fabricRelease:
		default:
			close(fabricRelease)
		}
	})

	rec.mu.Lock()
	rec.loaderStarts[modloader.Fabric] = fabricStarted
	rec.loaderGate[modloader.Fabric] = fabricRelease
	rec.loaderEmpty[modloader.Quilt] = true
	rec.loaderErrors[modloader.Forge] = errors.New("mirror timeout")
	rec.mu.Unlock()

	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("安装 1.21.4"); err != nil {
		t.Fatal(err)
	}

	select {
	case <-fabricStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Fabric LoaderVersions call")
	}

	// Verify loading (Fabric), empty (Quilt), error (Forge), ready (NeoForge), and BMCLAPI attribution.
	waitUntil(t, tt, "loader states rendered", func() bool {
		return tt.HasText("加载中…") && tt.HasText("无可用版本") && tt.HasText("加载失败") && tt.HasText("可以添加") && tt.HasText("BMCLAPI")
	})

	// Expand Fabric while still loading.
	if err := tt.Click("Fabric"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("正在获取 Fabric 版本列表…") {
		t.Errorf("expanded Fabric loading state missing: %q", tt.Texts())
	}

	// Expand Quilt (empty state).
	if err := tt.Click("Quilt"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("当前游戏版本暂无可用的 Quilt 版本") {
		t.Errorf("expanded Quilt empty state missing: %q", tt.Texts())
	}

	// Expand Forge (error state) and verify error text.
	if err := tt.Click("Forge"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("mirror timeout") {
		t.Errorf("expanded Forge error message missing: %q", tt.Texts())
	}

	// Clear Forge error and click Retry -> Forge versions load.
	rec.mu.Lock()
	delete(rec.loaderErrors, modloader.Forge)
	rec.mu.Unlock()
	if err := tt.Click("重试 Forge"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "Forge versions loaded after retry", func() bool {
		return tt.HasText("54.1.3") && tt.HasText("推荐")
	})

	// Release Fabric -> Fabric versions appear in the expanded panel.
	close(fabricRelease)
	waitUntil(t, tt, "Fabric versions loaded", func() bool {
		return tt.HasText("0.16.10")
	})

	// Back button returns to version list.
	if err := tt.Click("返回版本列表"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("版本列表") {
		t.Errorf("back button did not return to version list: %q", tt.Texts())
	}

	assertCleanTester(t, tt)
}

func TestInstallPageSubmitVanillaAndLoaderInstallGame(t *testing.T) {
	_, rec, m, tt := newRecordingHarness(t, fakecore.Options{})

	// 1. Vanilla install (no loader selected).
	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("安装 1.12.2"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("开始安装"); err != nil {
		t.Fatal(err)
	}
	if m.page.Peek() != PageVersions || !tt.HasText("版本列表") {
		t.Fatalf("expected version list after install, page=%q texts=%q", m.page.Peek(), tt.Texts())
	}
	reqs := rec.Requests()
	if len(reqs) != 1 {
		t.Fatalf("InstallGame calls = %d, want 1", len(reqs))
	}
	wantVanilla := core.InstallRequest{
		GameVersion:   "1.12.2",
		Loader:        modloader.Vanilla,
		LoaderVersion: "",
		InstanceName:  "1.12.2",
	}
	if reqs[0] != wantVanilla {
		t.Errorf("vanilla InstallRequest = %+v, want %+v", reqs[0], wantVanilla)
	}

	// 2. Loader install on an already-installed vanilla version (1.21.4) + custom instance name.
	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("安装 1.21.4"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "loaders ready for 1.21.4", func() bool {
		return tt.HasText("可以添加") && !tt.HasText("加载中…")
	})

	// Select Fabric 0.16.10 -> auto-name updates to 1.21.4-Fabric.
	if err := tt.Click("Fabric"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Fabric 0.16.10"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("已选 0.16.10") || m.installInstanceName.Peek() != "1.21.4-Fabric" {
		t.Errorf("after Fabric pick: name=%q texts=%q", m.installInstanceName.Peek(), tt.Texts())
	}

	// Remove Fabric -> reverts to vanilla and name 1.21.4.
	if err := tt.Click("移除 Fabric"); err != nil {
		t.Fatal(err)
	}
	if m.installSelectedKind.Peek() != modloader.Vanilla || m.installInstanceName.Peek() != "1.21.4" {
		t.Errorf("after removing Fabric: kind=%q name=%q", m.installSelectedKind.Peek(), m.installInstanceName.Peek())
	}

	// Select NeoForge 21.4.147 and customize instance name.
	if err := tt.Click("NeoForge"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("NeoForge 21.4.147"); err != nil {
		t.Fatal(err)
	}
	clearAndType(t, tt, "版本名称", "我的 NeoForge")

	if err := tt.Click("开始安装"); err != nil {
		t.Fatal(err)
	}
	if m.page.Peek() != PageVersions {
		t.Fatalf("expected version list, got %q", m.page.Peek())
	}
	reqs = rec.Requests()
	if len(reqs) != 2 {
		t.Fatalf("InstallGame calls = %d, want 2", len(reqs))
	}
	wantLoader := core.InstallRequest{
		GameVersion:   "1.21.4",
		Loader:        modloader.NeoForge,
		LoaderVersion: "21.4.147",
		InstanceName:  "我的 NeoForge",
	}
	if reqs[1] != wantLoader {
		t.Errorf("loader InstallRequest = %+v, want %+v", reqs[1], wantLoader)
	}

	assertCleanTester(t, tt)
}

func TestInstallPageStaleLoaderFetchDiscarded(t *testing.T) {
	fc := fakecore.New(fakecore.Options{ManualStep: true})
	t.Cleanup(fc.Close)

	firstStarted := make(chan struct{}, 1)
	releaseFirst := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-releaseFirst:
		default:
			close(releaseFirst)
		}
	})

	api := &staleLoaderAPI{
		API:          fc,
		firstStarted: firstStarted,
		releaseFirst: releaseFirst,
	}
	m := NewModel(api)
	m.LoadSync(context.Background())

	tt := ui.NewTester(m.View, 1040, 680)
	t.Cleanup(tt.Close)

	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	// Open 1.21.4 (its Forge fetch blocks).
	if err := tt.Click("安装 1.21.4"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-firstStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for 1.21.4 Forge fetch")
	}

	// Go back and open 1.12.2 (whose Forge build is 14.23.5.2860).
	if err := tt.Click("返回版本列表"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("安装 1.12.2"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "1.12.2 Forge ready", func() bool {
		return m.installLoaderStates[modloader.Forge].Peek().Status == loaderStatusReady
	})

	// Release stale 1.21.4 Forge response and pump frames; 1.12.2 Forge must remain intact.
	close(releaseFirst)
	for range 20 {
		tt.Frame()
		runtime.Gosched()
	}
	got := m.installLoaderStates[modloader.Forge].Peek().Versions
	if len(got) == 0 || got[0].GameVersion != "1.12.2" {
		t.Fatalf("stale 1.21.4 Forge versions overwrote 1.12.2: %+v", got)
	}

	assertCleanTester(t, tt)
}

type staleLoaderAPI struct {
	core.API
	firstStarted chan struct{}
	releaseFirst chan struct{}
}

func (s *staleLoaderAPI) LoaderVersions(ctx context.Context, loader modloader.Kind, gameVersion string) ([]modloader.Version, error) {
	if loader == modloader.Forge && gameVersion == "1.21.4" {
		select {
		case s.firstStarted <- struct{}{}:
		default:
		}
		<-s.releaseFirst
		// Return stale result even if ctx was cancelled (simulating an uninterruptible call).
		return []modloader.Version{{Loader: modloader.Forge, GameVersion: "1.21.4", Version: "54.1.3", Stable: true}}, nil
	}
	return s.API.LoaderVersions(ctx, loader, gameVersion)
}

func TestHomePageAccountModeToggleAndMicrosoftProfile(t *testing.T) {
	_, _, tt := newWiredTestHarness(t, fakecore.Options{})

	// Default mode is Offline: avatar + player name input + enabled launch button.
	if _, ok := tt.Find("默认皮肤头像"); !ok {
		t.Errorf("default skin avatar missing in offline mode: %q", tt.Texts())
	}
	if _, ok := tt.Find("离线玩家名"); !ok {
		t.Errorf("offline player name input missing: %q", tt.Texts())
	}
	if launchDisabled(t, tt) {
		t.Errorf("launch button should be enabled in offline mode")
	}

	// The fixture owner also enables an online launch.
	if err := tt.Click("正版"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("Alex") || tt.HasText("微软登录") || launchDisabled(t, tt) {
		t.Fatalf("missing verified profile: %q", tt.Texts())
	}
	if _, ok := tt.Find("离线玩家名"); ok {
		t.Errorf("offline name input should be hidden in Microsoft mode")
	}

	// Switch back to Offline mode: input, avatar, and launch button restored.
	if err := tt.Click("离线"); err != nil {
		t.Fatal(err)
	}
	if _, ok := tt.Find("默认皮肤头像"); !ok {
		t.Errorf("default skin avatar not restored after switching back to offline")
	}
	if launchDisabled(t, tt) {
		t.Errorf("launch button not re-enabled after switching back to offline")
	}

	assertCleanTester(t, tt)
}

func TestInstallLegacyFabric(t *testing.T) {
	_, rec, _, tt := newRecordingHarness(t, fakecore.Options{})
	for _, label := range []string{"下载", "安装 1.12.2", "Legacy Fabric"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	waitUntil(t, tt, "Legacy Fabric ready", func() bool { return tt.HasText("0.20.1") })
	for _, label := range []string{"Legacy Fabric 0.20.1", "开始安装"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	if reqs := rec.Requests(); len(reqs) != 1 || reqs[0].Loader != modloader.LegacyFabric || reqs[0].LoaderVersion != "0.20.1" || reqs[0].GameVersion != "1.12.2" {
		t.Fatalf("install requests: %+v", reqs)
	}
	assertCleanTester(t, tt)
}

func TestInstallCleanroom(t *testing.T) {
	_, rec, _, tt := newRecordingHarness(t, fakecore.Options{})
	for _, label := range []string{"下载", "安装 1.21.4", "返回版本列表", "安装 1.12.2", "Cleanroom"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		if label == "安装 1.21.4" && tt.HasText("Cleanroom") {
			t.Fatal("Cleanroom shown outside 1.12.2")
		}
	}
	waitUntil(t, tt, "Cleanroom ready", func() bool { return tt.HasText("0.7.21-alpha") })
	for _, label := range []string{"Cleanroom 0.7.21-alpha", "开始安装"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	if reqs := rec.Requests(); len(reqs) != 1 || reqs[0].Loader != modloader.Cleanroom || reqs[0].LoaderVersion != "0.7.21-alpha" || reqs[0].GameVersion != "1.12.2" {
		t.Fatalf("install requests: %+v", reqs)
	}
	assertCleanTester(t, tt)
}
