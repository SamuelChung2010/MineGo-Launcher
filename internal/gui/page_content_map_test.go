package gui

import (
	"strings"
	"testing"

	"github.com/SamuelChung2010/MineGo/core/content"
	"github.com/SamuelChung2010/MineGo/internal/gui/fakecore"
	"github.com/egoist/mygo/ui"
)

func TestMapDownloadPage(t *testing.T) {
	_, rec, m, tt := newContentTestHarness(t, fakecore.Options{FailSources: []content.Source{content.Modrinth}})
	for _, typ := range content.ProjectTypes() {
		if got, ok := downloadTabProjectType(string(typ)); !ok || got != typ || m.contentState(typ) == nil {
			t.Fatalf("missing tab for %s", typ)
		}
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	click("下载")
	click("地图")
	st := m.contentState(content.Map)
	waitUntil(t, tt, "maps", func() bool { return tt.HasText("Sample Map 0001") })
	if !tt.HasText("CurseForge") || tt.HasText("Modrinth") || tt.HasText("从本地文件导入") || tt.HasText("部分来源不可用") {
		t.Fatal(tt.Texts())
	}
	clearAndType(t, tt, "搜索名称", "Sample Map")
	click("搜索")
	waitUntil(t, tt, "map query", func() bool { return len(rec.Queries()) >= 2 && !st.loading.Peek() })
	queries := rec.Queries()
	if q := queries[len(queries)-1]; q.Source != content.CurseForge || q.Type != content.Map || q.Text != "Sample Map" {
		t.Fatalf("query: %+v", q)
	}
	openMap := func(number string) content.File {
		waitUntil(t, tt, "map list", func() bool { return tt.HasText("Sample Map " + number) })
		click("示例地图 " + number + " Sample Map " + number)
		waitUntil(t, tt, "map detail", func() bool { return len(st.files.Peek()) > 0 && strings.Contains(st.files.Peek()[0].FileName, number) })
		if _, ok := tt.Find("存档"); ok || tt.HasText("同时安装必需依赖") || len(st.worlds.Peek()) != 0 {
			t.Fatal(tt.Texts())
		}
		return st.files.Peek()[0]
	}
	file := openMap("0001")
	click("下载 " + file.ID)
	requests := rec.InstallReqs()
	if len(requests) != 1 || requests[0].Type != content.Map || requests[0].World != "" || requests[0].InstanceID != "inst-1.21.4" || requests[0].WithDependencies || requests[0].File.ID != file.ID || len(rec.ModpackReqs()) != 0 {
		t.Fatalf("requests: %+v", requests)
	}
	click("返回列表")
	file = openMap("0002")
	click("下载 " + file.ID)
	if len(rec.InstallReqs()) != 1 || !tt.HasText("这个文件可能不兼容") {
		t.Fatal("map version mismatch did not require confirmation")
	}
	click("确认继续安装")
	if len(rec.InstallReqs()) != 2 {
		t.Fatal("confirmation failed")
	}
	click("返回列表")
	file = openMap("0003")
	if btn, ok := tt.AccessByRole(ui.RoleButton, "不可下载 "+file.ID); !ok || !btn.Disabled || !tt.HasText("作者禁止第三方下载") || !tt.HasText("前往项目页") {
		t.Fatal(tt.Texts())
	}
	assertCleanTester(t, tt)
}
