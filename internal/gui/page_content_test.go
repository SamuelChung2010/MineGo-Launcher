package gui

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SamuelChung2010/MineGo/core"
	"github.com/SamuelChung2010/MineGo/core/content"
	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/instance"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/modloader"
	"github.com/SamuelChung2010/MineGo/core/platform"
	"github.com/SamuelChung2010/MineGo/core/task"
	"github.com/SamuelChung2010/MineGo/internal/gui/fakecore"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type recordingContentAPI struct {
	core.API
	mu sync.Mutex

	searchQueries  []content.Query
	installReqs    []core.ContentRequest
	modpackReqs    []core.ModpackRequest
	imageURLs      []string
	searchGate     chan struct{}
	searchStarted  chan struct{}
	searchErr      error
	searchOverride func(ctx context.Context, q content.Query) (*content.SearchResult, error)
}

func (r *recordingContentAPI) SearchContent(ctx context.Context, q content.Query) (*content.SearchResult, error) {
	r.mu.Lock()
	r.searchQueries = append(r.searchQueries, q)
	started := r.searchStarted
	gate := r.searchGate
	err := r.searchErr
	override := r.searchOverride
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
	if override != nil {
		return override(ctx, q)
	}
	return r.API.SearchContent(ctx, q)
}

func (r *recordingContentAPI) Image(ctx context.Context, url string) ([]byte, error) {
	r.mu.Lock()
	r.imageURLs = append(r.imageURLs, url)
	r.mu.Unlock()
	return r.API.Image(ctx, url)
}

func (r *recordingContentAPI) InstallContent(req core.ContentRequest) task.ID {
	r.mu.Lock()
	r.installReqs = append(r.installReqs, req)
	r.mu.Unlock()
	return r.API.InstallContent(req)
}

func (r *recordingContentAPI) InstallModpack(req core.ModpackRequest) task.ID {
	r.mu.Lock()
	r.modpackReqs = append(r.modpackReqs, req)
	r.mu.Unlock()
	return r.API.InstallModpack(req)
}

func (r *recordingContentAPI) Queries() []content.Query {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.searchQueries)
}

func (r *recordingContentAPI) InstallReqs() []core.ContentRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.installReqs)
}

func (r *recordingContentAPI) ModpackReqs() []core.ModpackRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.modpackReqs)
}

func (r *recordingContentAPI) ImageURLs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.imageURLs)
}

func newContentTestHarness(t *testing.T, opts fakecore.Options) (*fakecore.FakeCore, *recordingContentAPI, *Model, *ui.Tester) {
	t.Helper()
	opts.ManualStep = true
	fc := fakecore.New(opts)
	rec := &recordingContentAPI{API: fc}
	m := NewModel(rec)
	m.nowFn = func() time.Time { return time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC) }
	m.LoadSync(context.Background())

	tt := ui.NewTester(m.View, 1080, 720)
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

func TestContentHelpersPure(t *testing.T) {
	// formatDownloads
	for _, tc := range []struct {
		n    int64
		want string
	}{
		{0, "0"},
		{9999, "9999"},
		{12345, "1.2 万"},
		{4_700_000, "470.0 万"},
		{98_400_000, "9840 万"},
		{121_000_000, "1.21 亿"},
	} {
		if got := formatDownloads(tc.n); got != tc.want {
			t.Errorf("formatDownloads(%d) = %q, want %q", tc.n, got, tc.want)
		}
	}

	// formatRelativeTime
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		t    time.Time
		want string
	}{
		{time.Time{}, ""},
		{now.Add(-20 * time.Second), "刚刚"},
		{now.Add(-15 * time.Minute), "15 分钟前"},
		{now.Add(-5 * time.Hour), "5 小时前"},
		{now.Add(-6 * 24 * time.Hour), "6 天前"},
		{now.Add(-75 * 24 * time.Hour), "2 个月前"},
		{now.Add(-400 * 24 * time.Hour), "1 年前"},
	} {
		if got := formatRelativeTime(now, tc.t); got != tc.want {
			t.Errorf("formatRelativeTime(%v) = %q, want %q", tc.t, got, tc.want)
		}
	}

	// formatVersionRange
	if got := formatVersionRange(nil); got != "" {
		t.Errorf("empty range = %q", got)
	}
	if got := formatVersionRange([]string{"1.21.4"}); got != "1.21.4" {
		t.Errorf("single range = %q", got)
	}
	if got := formatVersionRange([]string{"1.21.4", "1.21.1", "1.20.1"}); got != "1.20.1 – 1.21.4" {
		t.Errorf("multi range = %q", got)
	}

	// contentDedupFilter: cross-source dedup drops duplicate from other source,
	// while same-source distinct IDs with identical titles both stay.
	var f contentDedupFilter
	p1 := f.filter([]content.Project{
		{Source: content.Modrinth, ID: "mr-1", Slug: "fabric-api", Title: "Fabric API"},
		{Source: content.CurseForge, ID: "cf-twin-1", Slug: "twinned", Title: "Twinned Lanterns"},
	})
	if len(p1) != 2 {
		t.Fatalf("page 1 kept %d, want 2", len(p1))
	}
	p2 := f.filter([]content.Project{
		{Source: content.Modrinth, ID: "mr-1", Slug: "fabric-api", Title: "Fabric API"},                 // exact dup -> drop
		{Source: content.CurseForge, ID: "cf-1", Slug: "fabric-api", Title: "Fabric API"},               // other source same key -> drop
		{Source: content.CurseForge, ID: "cf-twin-2", Slug: "twinned-forge", Title: "Twinned Lanterns"}, // same source distinct ID -> keep!
	})
	if len(p2) != 1 || p2[0].ID != "cf-twin-2" {
		t.Fatalf("page 2 kept %+v, want only cf-twin-2", p2)
	}

	// groupContentFiles
	groups := groupContentFiles([]content.File{
		{ID: "f1", GameVersions: []string{"1.21.4"}, Loaders: []modloader.Kind{modloader.Fabric}},
		{ID: "f2", GameVersions: []string{"1.21.4"}, Loaders: []modloader.Kind{modloader.Fabric}},
		{ID: "f3", GameVersions: []string{"1.21.4"}, Loaders: []modloader.Kind{modloader.NeoForge}},
		{ID: "f4", GameVersions: []string{"1.20.1"}},
	})
	if len(groups) != 3 || groups[0].Title != "1.21.4 · Fabric" || len(groups[0].Files) != 2 || groups[2].Title != "1.20.1" {
		t.Fatalf("unexpected file groups: %+v", groups)
	}

	// inferInstanceEnv
	installed := []meta.InstalledVersion{
		{ID: "1.21.4-fabric-0.16.10", InheritsFrom: "1.21.4"},
		{ID: "1.20.1-forge-47.3.0", InheritsFrom: "1.20.1"},
		// Renamed versions: only Core's metadata tells what they are.
		{ID: "生存", InheritsFrom: "1.21.4", GameVersion: "1.21.4", Loader: "fabric"},
		{ID: "my forge notes", GameVersion: "1.21.4"},
		{ID: "1.19.2-forge-43.4.0", GameVersion: "1.19.2-forge-43.4.0", Loader: "forge"},
	}
	for _, tc := range []struct {
		vid      string
		wantGame string
		wantLdr  modloader.Kind
	}{
		{"1.21.4", "1.21.4", modloader.Vanilla},
		{"生存", "1.21.4", modloader.Fabric},
		{"my forge notes", "1.21.4", modloader.Vanilla},
		{"1.19.2-forge-43.4.0", "1.19.2", modloader.Forge},
		{"1.21.4-fabric-0.16.10", "1.21.4", modloader.Fabric},
		{"1.20.1-forge-47.3.0", "1.20.1", modloader.Forge},
		{"1.12.2-cleanroom-0.7.21-alpha", "1.12.2", modloader.Cleanroom},
		{"Cleanroom-0.7.21-alpha", "1.12.2", modloader.Cleanroom},
		{"custom-Cleanroom-0.7.21-alpha", "1.12.2", modloader.Cleanroom},
		{"1.8.9-legacy-fabric-0.20.1", "1.8.9", modloader.LegacyFabric},
		{"1.21.1-neoforge-21.1.77", "1.21.1", modloader.NeoForge},
		{"1.20.1-quilt-0.27.0", "1.20.1", modloader.Quilt},
	} {
		gv, ldr := inferInstanceEnv(instance.Instance{ID: "x", VersionID: tc.vid}, installed)
		if gv != tc.wantGame || ldr != tc.wantLdr {
			t.Errorf("inferInstanceEnv(%q) = (%q, %q), want (%q, %q)", tc.vid, gv, ldr, tc.wantGame, tc.wantLdr)
		}
	}

	// checkFileCompatibility
	fabricMod := content.File{GameVersions: []string{"1.21.4"}, Loaders: []modloader.Kind{modloader.Fabric}}
	if ok, _ := checkFileCompatibility(content.Mod, fabricMod, "1.21.4", modloader.Fabric); !ok {
		t.Errorf("expected Fabric 1.21.4 mod to be compatible with Fabric 1.21.4")
	}
	if ok, reason := checkFileCompatibility(content.Mod, fabricMod, "1.21.4", modloader.Vanilla); ok || !strings.Contains(reason, "原版") {
		t.Errorf("expected vanilla mismatch, got ok=%v reason=%q", ok, reason)
	}
	if ok, reason := checkFileCompatibility(content.Mod, fabricMod, "1.20.1", modloader.Forge); ok || !strings.Contains(reason, "1.20.1") || !strings.Contains(reason, "Forge") {
		t.Errorf("expected version+loader mismatch, got ok=%v reason=%q", ok, reason)
	}
	rp := content.File{GameVersions: []string{"1.21.4"}}
	if ok, _ := checkFileCompatibility(content.ResourcePack, rp, "1.21.4", modloader.Vanilla); !ok {
		t.Errorf("expected 1.21.4 resource pack to be compatible with vanilla 1.21.4")
	}
	if ok, _ := checkFileCompatibility(content.ResourcePack, rp, "1.20.1", modloader.Vanilla); ok {
		t.Errorf("expected 1.21.4 resource pack to be incompatible with 1.20.1")
	}
}

func TestCommunityPagesDefaultPopularAndMCIMAttribution(t *testing.T) {
	_, _, _, tt := newContentTestHarness(t, fakecore.Options{})

	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		tab         string
		wantProject string
		wantLoader  bool
	}{
		{"Mod", "Sodium", true},
		{"整合包", "Fabulously Optimized", false},
		{"数据包", "Incendium", false},
		{"资源包", "Faithful 32x", false},
		{"光影包", "Complementary Shaders", false},
		{"地图", "Sample Map 0001", false},
	}

	for _, tc := range cases {
		if err := tt.Click(tc.tab); err != nil {
			t.Fatalf("click %q: %v", tc.tab, err)
		}
		waitUntil(t, tt, tc.tab+" default results", func() bool {
			return tt.HasText(tc.wantProject) && tt.HasText("数据来源：MCIM")
		})
		_, hasLoader := tt.Find("加载器")
		if hasLoader != tc.wantLoader {
			t.Errorf("%s: hasLoader=%v, want %v", tc.tab, hasLoader, tc.wantLoader)
		}
	}

	assertCleanTester(t, tt)
}

func TestCommunitySearchFiltersAndReset(t *testing.T) {
	_, rec, _, tt := newContentTestHarness(t, fakecore.Options{})

	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Mod"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "initial mod search", func() bool {
		return tt.HasText("Sodium")
	})

	// Fill name, game version, source, two-level child category, sort, and loader.
	clearAndType(t, tt, "搜索名称", "terralith")
	clearAndType(t, tt, "筛选游戏版本", "1.21.1")

	if err := tt.Click("来源"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Modrinth"); err != nil {
		t.Fatal(err)
	}

	if err := tt.Click("分类"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("生物群系"); err != nil {
		t.Fatal(err)
	}

	if err := tt.Click("排序"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("最多下载"); err != nil {
		t.Fatal(err)
	}

	if err := tt.Click("加载器"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Fabric"); err != nil {
		t.Fatal(err)
	}

	beforeCount := len(rec.Queries())
	if err := tt.Click("搜索"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "filtered search sent", func() bool {
		return len(rec.Queries()) > beforeCount && tt.HasText("Terralith")
	})

	qs := rec.Queries()
	last := qs[len(qs)-1]
	want := content.Query{
		Type:        content.Mod,
		Text:        "terralith",
		GameVersion: "1.21.1",
		Loader:      modloader.Fabric,
		Source:      content.Modrinth,
		Category:    "biomes",
		Sort:        content.SortDownloads,
		Offset:      0,
		Limit:       content.DefaultLimit,
	}
	if last != want {
		t.Errorf("SearchContent query = %+v, want %+v", last, want)
	}

	// Reset filters.
	beforeReset := len(rec.Queries())
	if err := tt.Click("重置条件"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "reset search sent", func() bool {
		return len(rec.Queries()) > beforeReset && tt.HasText("物品管理器")
	})
	afterReset := rec.Queries()[len(rec.Queries())-1]
	wantReset := content.Query{
		Type:   content.Mod,
		Offset: 0,
		Limit:  content.DefaultLimit,
	}
	if afterReset != wantReset {
		t.Errorf("after reset query = %+v, want %+v", afterReset, wantReset)
	}

	assertCleanTester(t, tt)
}

func TestCommunityPagingAndCrossPageDedup(t *testing.T) {
	_, rec, m, tt := newContentTestHarness(t, fakecore.Options{})
	// Use Limit=1 so Fabric API (on Modrinth page 1 and CurseForge page 2) exercises
	// Offset += Limit and cross-page DedupKeys deduplication.
	m.contentState(content.Mod).pageLimit = 1

	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Mod"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "first mod page", func() bool {
		return len(m.contentState(content.Mod).projects.Peek()) > 0 && !m.contentState(content.Mod).loading.Peek()
	})

	// Switch sort to SortDownloads and search.
	if err := tt.Click("排序"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("最多下载"); err != nil {
		t.Fatal(err)
	}
	before := len(rec.Queries())
	if err := tt.Click("搜索"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "sorted pages loaded", func() bool {
		qs := rec.Queries()
		return len(qs) > before && !m.contentState(content.Mod).loading.Peek() && !m.contentState(content.Mod).loadingMore.Peek()
	})

	// Scroll to bottom and click "加载更多" (or let bottom sentinel load it),
	// verifying Offset increments by Limit (1).
	if m.contentState(content.Mod).hasMore.Peek() {
		beforeMore := len(rec.Queries())
		for i := 0; i < 5; i++ {
			tt.Scroll(ui.Point{X: 700, Y: 400}, 0, 600)
			if len(rec.Queries()) > beforeMore {
				break
			}
			if err := tt.Click("加载更多"); err == nil {
				break
			}
		}
		waitUntil(t, tt, "extra page loaded", func() bool {
			return len(rec.Queries()) > beforeMore && !m.contentState(content.Mod).loadingMore.Peek()
		})
	}

	// Verify queries for SortDownloads paged with Offset = 0, 1, 2... (Offset += Limit).
	var sortedOffsets []int
	for _, q := range rec.Queries()[before:] {
		if q.Sort == content.SortDownloads {
			if q.Limit != 1 {
				t.Errorf("expected Limit=1, got %d", q.Limit)
			}
			sortedOffsets = append(sortedOffsets, q.Offset)
		}
	}
	if len(sortedOffsets) < 2 || sortedOffsets[0] != 0 || sortedOffsets[1] != 1 {
		t.Fatalf("SortDownloads offsets = %v, want [0, 1, ...]", sortedOffsets)
	}

	// Verify JEI is first, Fabric API appears exactly once (Modrinth's), and
	// CurseForge's Fabric API from Offset=1 was dropped by content.DedupKeys.
	all := m.contentState(content.Mod).projects.Peek()
	if len(all) < 3 || all[0].Slug != "jei" {
		t.Fatalf("unexpected projects: %+v", all)
	}
	fabricCount := 0
	for _, p := range all {
		if p.Slug == "fabric-api" {
			fabricCount++
			if p.Source != content.Modrinth {
				t.Errorf("kept wrong Fabric API source: %s", p.Source)
			}
		}
	}
	if fabricCount != 1 {
		t.Errorf("Fabric API appeared %d times across pages, want 1", fabricCount)
	}

	assertCleanTester(t, tt)
}

func TestCommunityLoadingEmptyErrorRetryAndPartialFailure(t *testing.T) {
	_, rec, _, tt := newContentTestHarness(t, fakecore.Options{
		FailSources: []content.Source{content.CurseForge},
	})

	started := make(chan struct{}, 1)
	gate := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	})

	rec.mu.Lock()
	rec.searchStarted = started
	rec.searchGate = gate
	rec.searchErr = errors.New("mcim unavailable")
	rec.mu.Unlock()

	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Mod"); err != nil {
		t.Fatal(err)
	}

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SearchContent")
	}

	// 1. Loading state.
	waitUntil(t, tt, "loading state visible", func() bool {
		return tt.HasText("正在搜索 Mod…")
	})

	// 2. Release gate -> Error state.
	close(gate)
	waitUntil(t, tt, "error state visible", func() bool {
		return tt.HasText("搜索失败") && tt.HasText("mcim unavailable")
	})

	// 3. Clear error & Retry -> Partial failure warning banner (CurseForge failed, Modrinth answered).
	rec.mu.Lock()
	rec.searchErr = nil
	rec.searchGate = nil
	rec.searchStarted = nil
	rec.mu.Unlock()

	if err := tt.Click("重试搜索"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "partial failure and results", func() bool {
		return tt.HasText("部分来源不可用") && tt.HasText("CurseForge") && tt.HasText("Sodium")
	})

	// 4. Empty state (query with no matches).
	clearAndType(t, tt, "搜索名称", "definitely-nonexistent-mod-xyz")
	if err := tt.Click("搜索"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "empty state visible", func() bool {
		return tt.HasText("没有匹配的结果")
	})

	assertCleanTester(t, tt)
}

func TestCommunityVirtualized1000Projects(t *testing.T) {
	_, _, m, tt := newContentTestHarness(t, fakecore.Options{ExtraProjects: 1000})

	// Load all 1000+ generated projects into the list signal to test virtualization
	// with 1000 rows directly (same check as TestVersionListMakesRowsNearView).
	st := m.contentState(content.Mod)
	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Mod"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "initial mod load", func() bool {
		return !st.loading.Peek() && len(st.projects.Peek()) > 0
	})

	many := make([]content.Project, 1000)
	for i := range many {
		many[i] = content.Project{
			Source:       content.Modrinth,
			ID:           "virt-" + string(rune('a'+i%26)) + "-" + formatDownloads(int64(i)),
			Slug:         "virt-mod",
			Type:         content.Mod,
			Title:        "VirtMod",
			TitleZh:      "虚拟化测试模组",
			Summary:      "用于验证长列表虚拟化的测试项",
			GameVersions: []string{"1.21.4"},
			Loaders:      []modloader.Kind{modloader.Fabric},
			Downloads:    int64(1000 - i),
		}
		many[i].ID = "virt-id-" + pad4(i)
		many[i].Title = "VirtMod-" + pad4(i)
		many[i].TitleZh = "虚拟模组-" + pad4(i)
	}
	m.Post(func() {
		st.projects.Set(many)
		st.hasMore.Set(false)
		st.total.Set(len(many))
	})
	waitUntil(t, tt, "first virtualized row visible", func() bool {
		_, ok := tt.Find("虚拟模组-0000 VirtMod-0000")
		return ok
	})

	if _, ok := tt.Find("虚拟模组-0999 VirtMod-0999"); ok {
		t.Fatal("last of 1000 projects was built while scrolled at the top")
	}

	foundLast := false
	for i := 0; i < 100 && !foundLast; i++ {
		tt.Scroll(ui.Point{X: 700, Y: 400}, 0, 2000)
		_, foundLast = tt.Find("虚拟模组-0999 VirtMod-0999")
	}
	if !foundLast {
		t.Fatal("last of 1000 projects was not shown after scrolling to the bottom")
	}

	assertCleanTester(t, tt)
}

func pad4(n int) string {
	b := []byte{'0', '0', '0', '0'}
	for i := 3; i >= 0 && n > 0; i-- {
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b)
}

func TestCommunityDetailInstallModDatapackModpackAndNoURL(t *testing.T) {
	fc, rec, m, tt := newContentTestHarness(t, fakecore.Options{})

	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}

	// 1. Mod detail -> InstallContent with WithDependencies=true -> stays on detail.
	if err := tt.Click("Mod"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "mod list ready", func() bool {
		return tt.HasText("鸢尾花光影")
	})
	if err := tt.Click("鸢尾花光影 Iris Shaders"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "iris files loaded", func() bool {
		return tt.HasText("1.21.4 · Fabric") && tt.HasText("数据来源：MCIM") && tt.HasText("同时安装必需依赖")
	})

	irisFiles := m.contentState(content.Mod).files.Peek()
	if len(irisFiles) == 0 {
		t.Fatal("expected Iris files")
	}
	// Default target instance is vanilla 1.21.4, so clicking download on a Fabric mod
	// prompts for compatibility confirmation instead of installing silently.
	if err := tt.Click("下载 " + irisFiles[0].ID); err != nil {
		t.Fatal(err)
	}
	if len(rec.InstallReqs()) != 0 {
		t.Fatalf("incompatible mod installed without confirmation: %+v", rec.InstallReqs())
	}
	if !tt.HasText("这个文件可能不兼容") || !tt.HasText("原版") {
		t.Fatalf("expected compatibility warning banner, got %q", tt.Texts())
	}
	// Cancel confirmation -> banner disappears, still no install.
	if err := tt.Click("取消不兼容安装"); err != nil {
		t.Fatal(err)
	}
	if tt.HasText("这个文件可能不兼容") || len(rec.InstallReqs()) != 0 {
		t.Fatalf("confirmation not dismissed cleanly")
	}
	// Click download again and confirm -> installs without navigating.
	if err := tt.Click("下载 " + irisFiles[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("确认继续安装"); err != nil {
		t.Fatal(err)
	}
	if m.page.Peek() != PageVersions || !tt.HasText("同时安装必需依赖") {
		t.Fatalf("expected to remain on detail after confirming install, page=%q", m.page.Peek())
	}
	reqs := rec.InstallReqs()
	if len(reqs) != 1 || reqs[0].Type != content.Mod || !reqs[0].WithDependencies || reqs[0].File.ID != irisFiles[0].ID {
		t.Fatalf("InstallContent req = %+v", reqs)
	}
	// Verify task appears on Tasks page.
	openActivity(t, tt)
	waitUntil(t, tt, "mod install task visible", func() bool {
		return tt.HasText("安装 ")
	})
	fc.StepAll()

	// 2. Datapack detail -> loads Worlds -> InstallContent with selected World.
	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("数据包"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "datapack list ready", func() bool {
		return tt.HasText("下界重塑")
	})
	if err := tt.Click("下界重塑 Incendium"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "datapack files and worlds loaded", func() bool {
		return tt.HasText("新的世界") && len(m.contentState(content.Datapack).files.Peek()) > 0
	})
	dpFiles := m.contentState(content.Datapack).files.Peek()
	if err := tt.Click("下载 " + dpFiles[0].ID); err != nil {
		t.Fatal(err)
	}
	if m.page.Peek() != PageVersions {
		t.Fatalf("expected to remain on detail for datapack, page=%q", m.page.Peek())
	}
	reqs = rec.InstallReqs()
	if len(reqs) != 2 || reqs[1].Type != content.Datapack || reqs[1].World != "新的世界" {
		t.Fatalf("datapack InstallContent req = %+v", reqs)
	}

	// 3. Modpack detail -> an enabled "安装" button (task #54), and the list
	// page offers a local import.
	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("整合包"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "modpack list ready", func() bool {
		return tt.HasText("极致优化")
	})
	if b, ok := tt.AccessByRole(ui.RoleButton, "从本地文件导入整合包"); !ok || b.Disabled {
		t.Errorf("expected local import button, got ok=%v info=%+v", ok, b)
	}
	// A picker error is shown on the list page and starts nothing; a cancel
	// is silent; a picked file is installed by its path.
	m.openFiles = func(mygo.OpenDialogOptions) ([]string, error) { return nil, errors.New("no dialog") }
	if err := tt.Click("从本地文件导入整合包"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "import error shown", func() bool { return tt.HasText("无法打开文件选择窗口：no dialog") })
	m.openFiles = func(mygo.OpenDialogOptions) ([]string, error) { return nil, nil }
	if err := tt.Click("从本地文件导入整合包"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "import error cleared on retry", func() bool { return !tt.HasText("无法打开文件选择窗口：no dialog") })
	if len(rec.ModpackReqs()) != 0 || m.page.Peek() == PageDownloads {
		t.Fatalf("cancel or error started an install: %+v", rec.ModpackReqs())
	}
	m.openFiles = func(mygo.OpenDialogOptions) ([]string, error) { return []string{"/packs/fo.mrpack"}, nil }
	if err := tt.Click("从本地文件导入整合包"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "local modpack import started", func() bool { return len(rec.ModpackReqs()) == 1 })
	if r := rec.ModpackReqs()[0]; r.Path != "/packs/fo.mrpack" || r.Source != "" {
		t.Fatalf("local import request %+v", r)
	}
	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("整合包"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("极致优化 Fabulously Optimized"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "modpack files loaded", func() bool {
		return len(m.contentState(content.Modpack).files.Peek()) > 0
	})
	mpFiles := m.contentState(content.Modpack).files.Peek()
	if mpBtn, ok := tt.AccessByRole(ui.RoleButton, "安装 "+mpFiles[0].ID); !ok || mpBtn.Disabled {
		t.Errorf("expected enabled modpack install button, got ok=%v info=%+v", ok, mpBtn)
	}
	if len(rec.ModpackReqs()) != 1 {
		t.Fatalf("unexpected InstallModpack call without a click: %+v", rec.ModpackReqs())
	}

	// 4. Shader with no download URL (chocapic13-shaders) -> disabled button.
	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("光影包"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "shader list ready", func() bool {
		return tt.HasText("Chocapic13 光影")
	})
	if err := tt.Click("Chocapic13 光影 Chocapic13's Shaders"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "shader no-url files loaded", func() bool {
		return tt.HasText("作者禁止第三方下载")
	})
	shFiles := m.contentState(content.Shader).files.Peek()
	if len(shFiles) == 0 {
		t.Fatal("expected shader files")
	}
	info, ok := tt.AccessByRole(ui.RoleButton, "不可下载 "+shFiles[0].ID)
	if !ok || !info.Disabled {
		t.Errorf("expected disabled no-url download button, got ok=%v info=%+v", ok, info)
	}

	// Back button returns to list.
	if err := tt.Click("返回列表"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("光影包") || !tt.HasText("重置条件") {
		t.Errorf("back button did not return to shader list: %q", tt.Texts())
	}

	assertCleanTester(t, tt)
}

func TestCommunityAsyncIconLoadAndPlaceholder(t *testing.T) {
	_, rec, m, tt := newContentTestHarness(t, fakecore.Options{})

	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Mod"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "icons fetched asynchronously", func() bool {
		return len(rec.ImageURLs()) > 0
	})
	// Wait for at least one icon signal to receive a decoded bitmap.
	waitUntil(t, tt, "at least one icon decoded", func() bool {
		m.iconMu.Lock()
		defer m.iconMu.Unlock()
		for _, ent := range m.iconCache {
			if ent.src.Peek() != nil {
				return true
			}
		}
		return false
	})

	assertCleanTester(t, tt)
}

// minimal1x1WebP is a valid 1×1 lossless VP8L WebP image (34 bytes).
var minimal1x1WebP = []byte{
	'R', 'I', 'F', 'F', 0x1a, 0x00, 0x00, 0x00,
	'W', 'E', 'B', 'P', 'V', 'P', '8', 'L',
	0x0d, 0x00, 0x00, 0x00, 0x2f, 0x00, 0x00, 0x00,
	0x10, 0x07, 0x10, 0x11, 0x11, 0x88, 0x88, 0xfe,
	0x07, 0x00,
}

type webpImageAPI struct {
	core.API
}

func (w *webpImageAPI) Image(_ context.Context, _ string) ([]byte, error) {
	return slices.Clone(minimal1x1WebP), nil
}

func TestCommunityWebPIconDecoding(t *testing.T) {
	fc := fakecore.New(fakecore.Options{ManualStep: true})
	t.Cleanup(fc.Close)

	m := NewModel(&webpImageAPI{API: fc})
	m.LoadSync(context.Background())

	tt := ui.NewTester(m.View, 1080, 720)
	t.Cleanup(tt.Close)

	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Mod"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "WebP icon decoded", func() bool {
		m.iconMu.Lock()
		defer m.iconMu.Unlock()
		for _, ent := range m.iconCache {
			if ent.src.Peek() != nil {
				return true
			}
		}
		return false
	})

	assertCleanTester(t, tt)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCommunityPagesWiredToRealCore(t *testing.T) {
	tmp := t.TempDir()
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			u := req.URL.String()
			switch {
			case strings.Contains(u, "/modrinth/v2/search") || strings.Contains(u, "api.modrinth.com/v2/search"):
				body := `{"hits":[{"project_id":"AANobbMI","project_type":"mod","slug":"sodium","author":"jellysquid3","title":"Sodium","description":"High-performance rendering engine","categories":["fabric","optimization"],"versions":["1.21.4","1.21.1"],"downloads":262699935,"icon_url":"https://cdn.modrinth.com/data/AANobbMI/icon.webp","date_created":"2021-01-03T00:53:34Z","date_modified":"2026-12-08T17:00:43Z"}],"offset":0,"limit":20,"total_hits":1}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			case strings.Contains(u, "/curseforge/v1/mods/search"):
				body := `{"data":[],"pagination":{"index":0,"pageSize":20,"resultCount":0,"totalCount":0}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			case strings.HasSuffix(u, ".webp"):
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"image/webp"}},
					Body:       io.NopCloser(bytes.NewReader(minimal1x1WebP)),
				}, nil
			default:
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader("not found")),
				}, nil
			}
		}),
	}

	api, err := core.New(core.Deps{
		Platform: platform.Current(),
		Paths: core.Paths{
			Data:  filepath.Join(tmp, "data"),
			Cache: filepath.Join(tmp, "cache"),
		},
		HTTP:            client,
		LauncherVersion: "0.1.0-test",
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}

	m := NewModel(api)
	m.nowFn = func() time.Time { return time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC) }

	tt := ui.NewTester(m.View, 1080, 720)
	t.Cleanup(tt.Close)

	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Mod"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "real core search results and categories loaded", func() bool {
		return tt.HasText("Sodium") && tt.HasText("性能优化") && tt.HasText("数据来源：MCIM")
	})
	waitUntil(t, tt, "real core WebP icon decoded", func() bool {
		m.iconMu.Lock()
		defer m.iconMu.Unlock()
		ent := m.iconCache["https://cdn.modrinth.com/data/AANobbMI/icon.webp"]
		return ent != nil && ent.src.Peek() != nil
	})

	assertCleanTester(t, tt)
}

func TestCommunityDetailCompatibleModAndEnabledModpack(t *testing.T) {
	_, rec, m, tt := newContentTestHarness(t, fakecore.Options{
		InitialInstances: []instance.Instance{
			{ID: "inst-fabric-1.21.4", Name: "Fabric 1.21.4", VersionID: "1.21.4-fabric-0.16.10", Isolated: true},
		},
	})
	m.modpackInstallEnabled = true

	// 1. Compatible Fabric 1.21.4 instance installs Iris Fabric 1.21.4 in 1 click without warning.
	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Mod"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "mod list ready", func() bool {
		return tt.HasText("鸢尾花光影")
	})
	if err := tt.Click("鸢尾花光影 Iris Shaders"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "compatible badge shown", func() bool {
		return tt.HasText("Minecraft 1.21.4 · Fabric") && tt.HasText("兼容") && len(m.contentState(content.Mod).files.Peek()) > 0
	})
	// Pick the first compatible Fabric 1.21.4 file.
	var compatFile content.File
	for _, f := range m.contentState(content.Mod).files.Peek() {
		if ok, _ := checkFileCompatibility(content.Mod, f, "1.21.4", modloader.Fabric); ok {
			compatFile = f
			break
		}
	}
	if compatFile.ID == "" {
		t.Fatal("no compatible Iris file found")
	}
	if err := tt.Click("下载 " + compatFile.ID); err != nil {
		t.Fatal(err)
	}
	if m.page.Peek() != PageVersions || len(rec.InstallReqs()) != 1 {
		t.Fatalf("compatible mod did not install directly: page=%q reqs=%+v", m.page.Peek(), rec.InstallReqs())
	}

	// 2. Enabled modpack path invokes InstallModpack with custom instance name.
	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("整合包"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "modpack list ready", func() bool {
		return tt.HasText("极致优化")
	})
	if err := tt.Click("极致优化 Fabulously Optimized"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "modpack files ready", func() bool {
		return len(m.contentState(content.Modpack).files.Peek()) > 0 && tt.HasText("版本名称")
	})
	clearAndType(t, tt, "整合包版本名称", "我的优化包")
	mpFiles := m.contentState(content.Modpack).files.Peek()
	if err := tt.Click("安装 " + mpFiles[0].ID); err != nil {
		t.Fatal(err)
	}
	if m.page.Peek() != PageVersions {
		t.Fatalf("expected to remain on detail for modpack, page=%q", m.page.Peek())
	}
	mpReqs := rec.ModpackReqs()
	if len(mpReqs) != 1 || mpReqs[0].FileID != mpFiles[0].ID || mpReqs[0].InstanceName != "我的优化包" {
		t.Fatalf("InstallModpack req = %+v", mpReqs)
	}

	assertCleanTester(t, tt)
}

func TestCommunityDetailTargetInstanceSyncsWhenInstancesLoadLate(t *testing.T) {
	_, _, m, tt := newContentTestHarness(t, fakecore.Options{
		InitialInstances: []instance.Instance{},
	})

	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Mod"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "mod list ready", func() bool {
		return tt.HasText("鸢尾花光影")
	})
	if err := tt.Click("鸢尾花光影 Iris Shaders"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "files ready with empty instances", func() bool {
		return len(m.contentState(content.Mod).files.Peek()) > 0 && tt.HasText("还没安装游戏")
	})
	if got := m.contentState(content.Mod).targetInstanceID.Peek(); got != "" {
		t.Fatalf("targetInstanceID = %q, want empty before instances load", got)
	}

	// Simulate instances finishing load after detail page is already open.
	m.Post(func() {
		m.applyCatalogSnapshot(catalogSnapshot{
			hasInstances: true,
			instances: []instance.Instance{
				{ID: "inst-late", Name: "后加载实例", VersionID: "1.21.4-fabric-0.16.10", Isolated: true},
			},
		})
	})
	waitUntil(t, tt, "target instance auto-populated", func() bool {
		return m.contentState(content.Mod).targetInstanceID.Peek() == "inst-late" && tt.HasText("后加载实例")
	})

	// If targetInstanceID is explicitly empty while instances exist, trigger must show "请选择版本"
	// and disable download buttons rather than displaying the first instance's name.
	m.Post(func() {
		m.contentState(content.Mod).targetInstanceID.Set("")
	})
	waitUntil(t, tt, "empty target displays placeholder", func() bool {
		return tt.HasText("请选择版本")
	})
	files := m.contentState(content.Mod).files.Peek()
	if btn, ok := tt.AccessByRole(ui.RoleButton, "下载 "+files[0].ID); !ok || !btn.Disabled {
		t.Errorf("expected disabled download button when targetInstanceID is empty, got ok=%v info=%+v", ok, btn)
	}

	assertCleanTester(t, tt)
}

func TestCommunitySummaryTranslationListAndDetailToggle(t *testing.T) {
	_, _, _, tt := newContentTestHarness(t, fakecore.Options{})

	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Mod"); err != nil {
		t.Fatal(err)
	}

	// List shows MCIM Chinese translation for Sodium (Modrinth) and JEI (CurseForge)
	// along with "简介译文：MCIM", while hiding their English originals.
	const (
		sodiumZH = "适用于 Minecraft 的高性能渲染引擎替换模组，大幅提高帧率并减少微卡顿。"
		sodiumEN = "A high-performance rendering engine replacement for Minecraft, which greatly improves frame rates and reduces micro-stutter."
		jeiZH    = "查看物品与合成配方"
		jeiEN    = "View Items and Recipes"
	)
	waitUntil(t, tt, "translated summaries visible in list", func() bool {
		return tt.HasText(sodiumZH) && tt.HasText(jeiZH) && tt.HasText("简介译文：MCIM")
	})
	if tt.HasText(sodiumEN) || tt.HasText(jeiEN) {
		t.Fatalf("list showed original English summary instead of SummaryZH")
	}

	// Open Sodium detail page: shows Chinese summary + attribution + "显示原文" switch.
	if err := tt.Click("钠 Sodium"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "sodium detail shows translated summary", func() bool {
		return tt.HasText(sodiumZH) && tt.HasText("简介译文：MCIM")
	})
	if tt.HasText(sodiumEN) {
		t.Fatalf("detail showed original English summary before toggling")
	}

	// Toggle "显示原文" on -> shows original English summary and hides MCIM translation caption.
	if err := tt.Click("显示原文"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "detail switched to original summary", func() bool {
		return tt.HasText(sodiumEN) && !tt.HasText(sodiumZH) && !tt.HasText("简介译文：MCIM")
	})

	// Toggle "显示原文" off -> returns to Chinese translation and attribution.
	if err := tt.Click("显示原文"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "detail switched back to translated summary", func() bool {
		return tt.HasText(sodiumZH) && !tt.HasText(sodiumEN) && tt.HasText("简介译文：MCIM")
	})

	// Return to list and open an untranslated mod (Iris Shaders): no attribution, no toggle.
	if err := tt.Click("返回列表"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "back on mod list", func() bool {
		return tt.HasText("鸢尾花光影")
	})
	if err := tt.Click("鸢尾花光影 Iris Shaders"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "iris detail loaded", func() bool {
		return tt.HasText("与 Sodium 兼容的光影加载器")
	})
	if tt.HasText("简介译文：MCIM") {
		t.Errorf("untranslated project detail unexpectedly showed MCIM translation attribution")
	}
	if _, ok := tt.Find("显示原文"); ok {
		t.Errorf("untranslated project detail unexpectedly showed 显示原文 switch")
	}

	assertCleanTester(t, tt)
}

func TestCommunityPagesWiredToRealCoreWithSummaryTranslation(t *testing.T) {
	tmp := t.TempDir()
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			u := req.URL.String()
			switch {
			case strings.Contains(u, "/modrinth/v2/search") || strings.Contains(u, "api.modrinth.com/v2/search"):
				body := `{"hits":[{"project_id":"AANobbMI","project_type":"mod","slug":"sodium","author":"jellysquid3","title":"Sodium","description":"High-performance rendering engine","categories":["fabric","optimization"],"versions":["1.21.4"],"downloads":262699935,"date_created":"2021-01-03T00:53:34Z","date_modified":"2026-12-08T17:00:43Z"}],"offset":0,"limit":20,"total_hits":1}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			case strings.Contains(u, "/curseforge/v1/mods/search"):
				body := `{"data":[{"id":238222,"gameId":432,"name":"Just Enough Items (JEI)","slug":"jei","links":{"websiteUrl":"https://www.curseforge.com/minecraft/mc-mods/jei"},"summary":"View Items and Recipes","downloadCount":656209967,"categories":[{"id":423,"name":"Map and Information"}],"classId":6,"authors":[{"id":1,"name":"mezz"}],"latestFilesIndexes":[{"gameVersion":"1.21.4","fileId":1,"filename":"jei.jar","releaseType":1,"modLoader":4}],"dateCreated":"2015-11-28T21:24:50Z","dateModified":"2026-12-09T15:04:03Z","allowModDistribution":true}],"pagination":{"index":0,"pageSize":20,"resultCount":1,"totalCount":1}}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			case strings.Contains(u, "/translate/modrinth"):
				body := `[{"project_id":"AANobbMI","translated":"高性能 Minecraft 渲染引擎","original":"High-performance rendering engine"}]`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			case strings.Contains(u, "/translate/curseforge"):
				body := `[{"modid":238222,"translated":"查看物品与合成配方（JEI）","original":"View Items and Recipes"}]`
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			default:
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader("not found")),
				}, nil
			}
		}),
	}

	api, err := core.New(core.Deps{
		Platform: platform.Current(),
		Paths: core.Paths{
			Data:  filepath.Join(tmp, "data"),
			Cache: filepath.Join(tmp, "cache"),
		},
		HTTP:            client,
		LauncherVersion: "0.1.0-test",
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}

	m := NewModel(api)
	m.nowFn = func() time.Time { return time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC) }

	tt := ui.NewTester(m.View, 1080, 720)
	t.Cleanup(tt.Close)

	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Mod"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "real core translated summaries visible in list", func() bool {
		return tt.HasText("高性能 Minecraft 渲染引擎") &&
			tt.HasText("查看物品与合成配方（JEI）") &&
			tt.HasText("简介译文：MCIM")
	})

	if err := tt.Click("Just Enough Items (JEI)"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "JEI detail shows Chinese summary", func() bool {
		return tt.HasText("查看物品与合成配方（JEI）") && tt.HasText("简介译文：MCIM")
	})
	if err := tt.Click("显示原文"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, "JEI detail toggled to original English summary", func() bool {
		return tt.HasText("View Items and Recipes") && !tt.HasText("查看物品与合成配方（JEI）") && !tt.HasText("简介译文：MCIM")
	})

	assertCleanTester(t, tt)
}

func TestCleanroomSearchVersion(t *testing.T) {
	for _, order := range []string{"loader first", "version first"} {
		t.Run(order, func(t *testing.T) {
			_, rec, m, tt := newContentTestHarness(t, fakecore.Options{})
			press := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			press("下载")
			press("Mod")
			waitUntil(t, tt, "initial mod search", func() bool { return tt.HasText("Sodium") })
			selectLoader := func() {
				press("加载器")
				press("Cleanroom")
			}
			if order == "loader first" {
				selectLoader()
			}
			clearAndType(t, tt, "筛选游戏版本", "1.21.1")
			if order == "version first" {
				selectLoader()
			}
			before := len(rec.Queries())
			press("搜索")
			waitUntil(t, tt, "Cleanroom search", func() bool { return len(rec.Queries()) > before })
			q := rec.Queries()[before]
			st := m.contentState(content.Mod)
			if got := st.queryGameVersion.Peek(); got != "1.12.2" || got != q.GameVersion || q.Loader != modloader.Forge || st.queryLoader.Peek() != modloader.Cleanroom {
				t.Fatalf("version field %q, loader %q, query %+v", got, st.queryLoader.Peek(), q)
			}
			assertCleanTester(t, tt)
		})
	}
}

func TestCleanroomModQuery(t *testing.T) {
	m := NewModel(nil)
	st := m.contentState(content.Mod)
	st.queryLoader.Set(modloader.Cleanroom)
	if q := m.buildContentQuery(content.Mod, st); q.GameVersion != "1.12.2" || q.Loader != modloader.Forge {
		t.Fatalf("query: %+v", q)
	}
	for _, kind := range []modloader.Kind{modloader.Forge, modloader.Fabric, modloader.NeoForge} {
		file := content.File{Loaders: []modloader.Kind{kind}, GameVersions: []string{"1.12.2"}}
		if ok, _ := checkFileCompatibility(content.Mod, file, "1.12.2", modloader.Cleanroom); ok != (kind == modloader.Forge) {
			t.Errorf("compatibility with %s", kind)
		}
	}
}
