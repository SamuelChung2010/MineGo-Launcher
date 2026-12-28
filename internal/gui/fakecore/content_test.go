package fakecore

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"image/png"
	"io/fs"
	"slices"
	"testing"
	"time"

	"github.com/SamuelChung2010/MineGo/core"
	"github.com/SamuelChung2010/MineGo/core/content"
	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/instance"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/modloader"
	"github.com/SamuelChung2010/MineGo/core/task"
)

// stepToEnd steps task id until it ends and returns its final info.
func stepToEnd(t *testing.T, fc *FakeCore, id task.ID) task.Info {
	t.Helper()
	for n := 0; fc.Step(id); n++ {
		if n > 20 {
			t.Fatalf("task %s did not end", id)
		}
	}
	for _, info := range fc.Tasks() {
		if info.ID == id {
			return info
		}
	}
	t.Fatalf("task %s not listed", id)
	return task.Info{}
}

func wantFailed(t *testing.T, info task.Info, code string) {
	t.Helper()
	if info.State != task.Failed || info.Err == nil || info.Err.Code != code {
		t.Fatalf("task %q = %v %+v, want failed with %s", info.Name, info.State, info.Err, code)
	}
}

func newManual(t *testing.T, opts Options) *FakeCore {
	t.Helper()
	opts.ManualStep = true
	fc := New(opts)
	t.Cleanup(fc.Close)
	return fc
}

func search(t *testing.T, fc *FakeCore, q content.Query) *content.SearchResult {
	t.Helper()
	res, err := fc.SearchContent(context.Background(), q)
	if err != nil {
		t.Fatalf("SearchContent(%+v): %v", q, err)
	}
	return res
}

func slugs(ps []content.Project) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.Slug
	}
	return out
}

func TestLoaderVersions(t *testing.T) {
	fc := newManual(t, Options{})
	ctx := context.Background()
	count := func(k modloader.Kind, game string) int {
		t.Helper()
		vs, err := fc.LoaderVersions(ctx, k, game)
		if err != nil {
			t.Fatalf("LoaderVersions(%s, %s): %v", k, game, err)
		}
		for i, v := range vs {
			if v.Loader != k || v.GameVersion != game || v.Version == "" {
				t.Errorf("LoaderVersions(%s, %s)[%d] = %+v", k, game, i, v)
			}
			if i > 0 && v.Released.After(vs[i-1].Released) {
				t.Errorf("LoaderVersions(%s, %s) not newest first at %d", k, game, i)
			}
		}
		return len(vs)
	}
	for _, c := range []struct {
		k    modloader.Kind
		game string
		some bool
	}{
		{modloader.Fabric, "1.21.4", true}, {modloader.Fabric, "1.14.4", true}, {modloader.Fabric, "25w14a", true},
		{modloader.Fabric, "26.1", true}, {modloader.Fabric, "1.12.2", false},
		{modloader.Quilt, "1.20.1", true}, {modloader.Quilt, "1.16.5", false},
		{modloader.Forge, "1.12.2", true}, {modloader.Forge, "25w14a", false},
		{modloader.NeoForge, "1.21.1", true}, {modloader.NeoForge, "1.19.4", false},
	} {
		if n := count(c.k, c.game); (n > 0) != c.some {
			t.Errorf("LoaderVersions(%s, %s) has %d builds, want some = %v", c.k, c.game, n, c.some)
		}
	}

	forge, _ := fc.LoaderVersions(ctx, modloader.Forge, "1.20.1")
	var rec []string
	for _, v := range forge {
		if v.Recommended {
			rec = append(rec, v.Version)
		}
	}
	if !slices.Equal(rec, []string{"47.3.0"}) {
		t.Errorf("Forge 1.20.1 recommended = %v, want [47.3.0]", rec)
	}
	neoForge, _ := fc.LoaderVersions(ctx, modloader.NeoForge, "1.21.4")
	if i := slices.IndexFunc(neoForge, func(v modloader.Version) bool { return v.Version == "21.4.0-beta" }); i < 0 || neoForge[i].Stable {
		t.Errorf("NeoForge 1.21.4 beta missing or stable: %+v", neoForge)
	}

	for _, k := range []modloader.Kind{modloader.Vanilla, "rift"} {
		if _, err := fc.LoaderVersions(ctx, k, "1.20.1"); err == nil {
			t.Errorf("LoaderVersions(%q) succeeded, want an error", k)
		}
	}
	boom := errors.New("network down")
	fc.SetLoaderVersionsErr(boom)
	if _, err := fc.LoaderVersions(ctx, modloader.Fabric, "1.20.1"); !errors.Is(err, boom) {
		t.Errorf("LoaderVersions with LoaderVersionsErr = %v, want %v", err, boom)
	}
}

func TestInstallGame(t *testing.T) {
	fc := newManual(t, Options{InitialInstances: []instance.Instance{
		{ID: "inst-1.20.1", Name: "原版 1.20.1", VersionID: "1.20.1", Isolated: true},
		{ID: "1.21.1", Name: "占用这个 ID", VersionID: "1.21.4", Isolated: true},
	}})
	ctx := context.Background()

	info := stepToEnd(t, fc, fc.InstallGame(core.InstallRequest{
		GameVersion: "1.20.1", Loader: modloader.Forge, LoaderVersion: "47.3.0", InstanceName: "我的 Forge",
	}))
	if info.State != task.Succeeded || info.Name != "安装 Minecraft 1.20.1 Forge 47.3.0" || info.Stage != "post-process" {
		t.Fatalf("Forge install = %+v", info)
	}
	vl, _ := fc.Versions(ctx)
	if !slices.Contains(vl.Installed, meta.InstalledVersion{ID: "1.20.1-forge-47.3.0", Type: "release", InheritsFrom: "1.20.1", Complete: true}) {
		t.Errorf("installed versions = %+v, want the Forge version", vl.Installed)
	}

	// Vanilla 1.20.1 already has an instance; 1.21.1's ID is taken.
	for _, req := range []core.InstallRequest{
		{GameVersion: "1.20.1"},
		{GameVersion: "1.21.1"},
		{GameVersion: "1.20.1", Loader: modloader.Forge, LoaderVersion: "47.3.0", InstanceName: "又一个"},
	} {
		if info := stepToEnd(t, fc, fc.InstallGame(req)); info.State != task.Succeeded {
			t.Fatalf("InstallGame(%+v) = %+v", req, info)
		}
	}
	insts, _ := fc.Instances(ctx)
	want := []instance.Instance{
		{ID: "inst-1.20.1", Name: "原版 1.20.1", VersionID: "1.20.1", Isolated: true},
		{ID: "1.21.1", Name: "占用这个 ID", VersionID: "1.21.4", Isolated: true},
		{ID: "1.20.1-forge-47.3.0", Name: "我的 Forge", VersionID: "1.20.1-forge-47.3.0", Isolated: true},
		{ID: "1.21.1-2", Name: "1.21.1", VersionID: "1.21.1", Isolated: true},
	}
	if !slices.EqualFunc(insts, want, sameInstance) {
		t.Errorf("instances = %+v\nwant %+v", insts, want)
	}
}

func sameInstance(a, b instance.Instance) bool {
	return a.ID == b.ID && a.Name == b.Name && a.VersionID == b.VersionID && a.Isolated == b.Isolated
}

func TestInstallGameFailures(t *testing.T) {
	fc := newManual(t, Options{FailVersions: map[string]*event.ErrorInfo{
		"1.19.4-fabric-0.16.10": {Code: "download.checksum", Message: "坏了"},
	}})
	for _, c := range []struct {
		req  core.InstallRequest
		code string
	}{
		{core.InstallRequest{GameVersion: "9.9.9"}, "version.not-found"},
		{core.InstallRequest{GameVersion: "1.20.1", Loader: "rift", LoaderVersion: "1"}, "modloader.unknown"},
		{core.InstallRequest{GameVersion: "1.20.1", Loader: modloader.Forge}, "modloader.version-not-found"},
		{core.InstallRequest{GameVersion: "1.12.2", Loader: modloader.Fabric, LoaderVersion: "0.16.10"}, "modloader.version-not-found"},
		{core.InstallRequest{GameVersion: "1.19.4", Loader: modloader.Fabric, LoaderVersion: "0.16.10"}, "download.checksum"},
	} {
		wantFailed(t, stepToEnd(t, fc, fc.InstallGame(c.req)), c.code)
	}
	vl, _ := fc.Versions(context.Background())
	if slices.ContainsFunc(vl.Installed, func(v meta.InstalledVersion) bool { return v.ID == "1.19.4-fabric-0.16.10" }) {
		t.Error("a failed install recorded its version")
	}
}

func TestSearchContent(t *testing.T) {
	fc := newManual(t, Options{})
	// Fabric API is on both platforms: Total counts it twice, the page shows
	// Modrinth's only.
	all := search(t, fc, content.Query{Type: content.Mod})
	if all.Total != len(demoMods) || len(all.Projects) != len(demoMods)-1 || len(all.Failed) != 0 || all.HasMore {
		t.Fatalf("all mods: total %d, %d projects, more %v, failed %v", all.Total, len(all.Projects), all.HasMore, all.Failed)
	}
	if got := slugs(all.Projects[:2]); !slices.Equal(got, []string{"fabric-api", "jei"}) || all.Projects[0].Source != content.Modrinth {
		t.Errorf("first mods by relevance without text = %v (%s), want the most downloaded of Modrinth (fabric-api), then of CurseForge (jei)", got, all.Projects[0].Source)
	}

	for _, c := range []struct {
		q     content.Query
		want  []string // slugs, in order
		total int      // 0 means len(want)
		more  bool
	}{
		{q: content.Query{Type: content.Mod, Text: "钠"}, want: []string{"sodium"}},
		{q: content.Query{Type: content.Mod, Text: "SODIUM"}, want: []string{"sodium", "iris"}},
		// A top-level category matches its children too.
		{q: content.Query{Type: content.Mod, Category: "worldgen"}, want: []string{"terralith", "the-twilight-forest"}},
		{q: content.Query{Type: content.Mod, Category: "dimensions"}, want: []string{"the-twilight-forest"}},
		{q: content.Query{Type: content.Mod, Category: "biomes"}, want: []string{"terralith"}},
		{q: content.Query{Type: content.Mod, Category: "biomes", Source: content.CurseForge}, want: nil},
		{q: content.Query{Type: content.ResourcePack, Category: "resolution", GameVersion: "1.12.2"}, want: []string{"faithful-32x", "sphax-purebdcraft", "john-smith-legacy"}},
		{q: content.Query{Type: content.Mod, GameVersion: "1.12.2", Loader: modloader.Fabric}, want: []string{"jei", "xaeros-minimap"}},
		{q: content.Query{Type: content.Mod, Source: content.CurseForge, Loader: modloader.NeoForge, Sort: content.SortUpdated, Limit: 2}, want: []string{"jei", "waystones"}, total: 7, more: true},
		{q: content.Query{Type: content.Datapack, Category: "adventure"}, want: []string{"dungeons-and-taverns"}},
		{q: content.Query{Type: content.Shader, Text: "光影", Source: content.CurseForge}, want: []string{"sildurs-vibrant-shaders", "chocapic13-shaders"}},
	} {
		res := search(t, fc, c.q)
		total := c.total
		if total == 0 {
			total = len(c.want)
		}
		if got := slugs(res.Projects); !slices.Equal(got, c.want) || res.Total != total || res.HasMore != c.more {
			t.Errorf("SearchContent(%+v) = %v (total %d, more %v), want %v (total %d, more %v)", c.q, got, res.Total, res.HasMore, c.want, total, c.more)
		}
	}

	// An explicit sort orders the merged page, both sources together.
	for _, s := range []content.Sort{content.SortDownloads, content.SortUpdated, content.SortNewest} {
		page := search(t, fc, content.Query{Type: content.Modpack, Sort: s})
		if !slices.IsSortedFunc(page.Projects, byKey(s)) || len(page.Projects) < 10 {
			t.Errorf("%s: page out of order: %v", s, slugs(page.Projects))
		}
	}

	res := search(t, fc, content.Query{Type: content.Mod})
	res.Projects[0].Categories[0] = "changed"
	if again := search(t, fc, content.Query{Type: content.Mod}); again.Projects[0].Categories[0] == "changed" {
		t.Error("SearchContent returned shared slices")
	}

	for _, q := range []content.Query{{Type: "plugin"}, {Type: content.Mod, Source: "hangar"}} {
		if _, err := fc.SearchContent(context.Background(), q); err == nil {
			t.Errorf("SearchContent(%+v) succeeded, want an error", q)
		}
	}
	boom := errors.New("offline")
	fc.SetContentErr(boom)
	if _, err := fc.SearchContent(context.Background(), content.Query{Type: content.Mod}); !errors.Is(err, boom) {
		t.Errorf("SearchContent with ContentErr = %v", err)
	}
}

func TestSearchContentPagingAndFailedSource(t *testing.T) {
	fc := newManual(t, Options{ExtraProjects: 1000, FailSources: []content.Source{content.CurseForge}})
	q := content.Query{Type: content.ResourcePack, Sort: content.SortDownloads}
	first := search(t, fc, q)
	if len(first.Failed) != 1 || first.Failed[0].Source != content.CurseForge || first.Failed[0].Message == "" {
		t.Fatalf("Failed = %+v, want CurseForge with a message", first.Failed)
	}
	mrTotal := 500 // every other generated project
	for _, e := range demoResourcePacks {
		if e.src == content.Modrinth {
			mrTotal++
		}
	}
	if first.Total != mrTotal || len(first.Projects) != content.DefaultLimit || !first.HasMore {
		t.Fatalf("Modrinth resource packs: total %d (want %d), page %d, more %v", first.Total, mrTotal, len(first.Projects), first.HasMore)
	}
	seen := map[string]bool{}
	for off := 0; off < mrTotal; off += content.MaxLimit {
		q.Offset, q.Limit = off, 1000
		page := search(t, fc, q)
		if want, more := min(content.MaxLimit, mrTotal-off), off+content.MaxLimit < mrTotal; len(page.Projects) != want || page.HasMore != more {
			t.Fatalf("page at %d has %d projects (more %v), want %d (more %v)", off, len(page.Projects), page.HasMore, want, more)
		}
		for _, p := range page.Projects {
			if p.Source != content.Modrinth || seen[p.ID] {
				t.Fatalf("page at %d: unexpected %s/%s", off, p.Source, p.ID)
			}
			seen[p.ID] = true
		}
	}
	q.Offset = mrTotal + 10
	if past := search(t, fc, q); len(past.Projects) != 0 || past.Total != mrTotal || past.HasMore {
		t.Errorf("past the end: %d projects, total %d, more %v", len(past.Projects), past.Total, past.HasMore)
	}
	if _, err := fc.SearchContent(context.Background(), content.Query{Type: content.Mod, Source: content.CurseForge}); err == nil {
		t.Error("searching only a failed source succeeded")
	}
}

// byKey orders projects as content.Sort s does: for the slices package.
func byKey(s content.Sort) func(a, b content.Project) int {
	return func(a, b content.Project) int {
		switch s {
		case content.SortUpdated:
			return b.Updated.Compare(a.Updated)
		case content.SortNewest:
			return b.Created.Compare(a.Created)
		}
		return cmp.Compare(b.Downloads, a.Downloads)
	}
}

// pageAll pages through q as a front end does: on HasMore, Offset+Limit at a
// time, leaving out a project already shown (the same Source and ID) and one
// sharing a content.DedupKeys key with a shown project of the other source.
// It returns the shown projects and every project the pages held.
func pageAll(t *testing.T, fc *FakeCore, q content.Query) (shown, raw []content.Project) {
	t.Helper()
	type id struct {
		src content.Source
		id  string
	}
	ids := map[id]bool{}
	owner := map[string]content.Source{} // the source that showed a key
	for pages := 1; ; pages++ {
		if pages > 50 {
			t.Fatal("HasMore never became false")
		}
		page := search(t, fc, q)
		if len(page.Projects) > 2*q.Limit {
			t.Fatalf("page at %d holds %d projects, more than %d from each source", q.Offset, len(page.Projects), q.Limit)
		}
		for _, p := range page.Projects {
			raw = append(raw, p)
			keys := content.DedupKeys(p)
			if ids[id{p.Source, p.ID}] || slices.ContainsFunc(keys, func(k string) bool {
				src, ok := owner[k]
				return ok && src != p.Source
			}) {
				continue
			}
			ids[id{p.Source, p.ID}] = true
			for _, k := range keys {
				owner[k] = p.Source
			}
			shown = append(shown, p)
		}
		if !page.HasMore {
			return shown, raw
		}
		q.Offset += q.Limit
	}
}

func TestSearchContentMergesSources(t *testing.T) {
	fc := newManual(t, Options{})
	// Fabric API is listed on both platforms: a search of both shows it
	// once on a page, as Modrinth's, and Total counts both.
	res := search(t, fc, content.Query{Type: content.Mod, Text: "fabric api"})
	if len(res.Projects) != 1 || res.Projects[0].Slug != "fabric-api" || res.Projects[0].Source != content.Modrinth || res.Total != 2 || res.HasMore {
		t.Fatalf("both sources: %+v (total %d, more %v), want Modrinth's Fabric API only (total 2)", res.Projects, res.Total, res.HasMore)
	}
	if cf := search(t, fc, content.Query{Type: content.Mod, Text: "fabric api", Source: content.CurseForge}); len(cf.Projects) != 1 || cf.Projects[0].Source != content.CurseForge {
		t.Errorf("CurseForge only: %+v, want its Fabric API", cf.Projects)
	}

	// The review's case: by downloads, one per source per page. Fabric API
	// ranks first on Modrinth and second on CurseForge, so CurseForge's
	// listing comes on the second page; the front end leaves it out.
	q := content.Query{Type: content.Mod, Sort: content.SortDownloads, Limit: 1}
	first := search(t, fc, q)
	if got := slugs(first.Projects); !slices.Equal(got, []string{"jei", "fabric-api"}) || first.Projects[1].Source != content.Modrinth {
		t.Errorf("first page by downloads = %v, want jei (CurseForge, 384M) then fabric-api (Modrinth, 121M)", got)
	}
	shown, raw := pageAll(t, fc, q)
	count := func(ps []content.Project) (n int) {
		for _, p := range ps {
			if p.Slug == "fabric-api" {
				n++
			}
		}
		return n
	}
	if count(raw) != 2 || count(shown) != 1 || len(shown) != len(demoMods)-1 {
		t.Errorf("pages held Fabric API %d times, shown %d times; %d mods shown, want 2, 1 and %d", count(raw), count(shown), len(shown), len(demoMods)-1)
	}
	if i := slices.IndexFunc(shown, func(p content.Project) bool { return p.Slug == "fabric-api" }); i < 0 || shown[i].Source != content.Modrinth {
		t.Errorf("Fabric API shown as %+v, want Modrinth's", shown)
	}

	// Two CurseForge projects of one title, with nothing like them on
	// Modrinth, are two projects: both stay, on one page and across pages.
	twins := newManual(t, Options{})
	i := slices.IndexFunc(twins.projects, func(p *fakeProject) bool { return p.Source == content.CurseForge && p.Type == content.Mod })
	for n, slug := range []string{"twinned-lanterns", "twinned-lanterns-forge"} {
		p := *twins.projects[i] // projects are read-only after New: add before searching
		p.ID, p.Slug, p.Title, p.TitleZh, p.Downloads = slug+"-id", slug, "Twinned Lanterns", "", int64(2000-n)
		twins.projects = append(twins.projects, &p)
	}
	tq := content.Query{Type: content.Mod, Text: "twinned lanterns"}
	if got := search(t, twins, tq); !slices.Equal(slugs(got.Projects), []string{"twinned-lanterns", "twinned-lanterns-forge"}) || got.Total != 2 || got.HasMore {
		t.Errorf("one page: %v (total %d, more %v), want both twins", slugs(got.Projects), got.Total, got.HasMore)
	}
	tq.Limit = 1
	if first := search(t, twins, tq); len(first.Projects) != 1 || !first.HasMore {
		t.Errorf("first page with limit 1: %v (more %v), want one twin and more", slugs(first.Projects), first.HasMore)
	}
	if shown, _ := pageAll(t, twins, tq); !slices.Equal(slugs(shown), []string{"twinned-lanterns", "twinned-lanterns-forge"}) {
		t.Errorf("across pages: shown %v, want both twins", slugs(shown))
	}

	// Every page of every explicit sort is in order; across a page boundary
	// the order is only close.
	for _, s := range []content.Sort{content.SortDownloads, content.SortUpdated, content.SortNewest} {
		for _, limit := range []int{1, 5} {
			q := content.Query{Type: content.Mod, Sort: s, Limit: limit}
			for ; ; q.Offset += limit {
				page := search(t, fc, q)
				if !slices.IsSortedFunc(page.Projects, byKey(s)) {
					t.Errorf("%s, limit %d, offset %d: page out of order: %v", s, limit, q.Offset, slugs(page.Projects))
				}
				if !page.HasMore {
					break
				}
			}
			if shown, _ := pageAll(t, fc, content.Query{Type: content.Mod, Sort: s, Limit: limit}); len(shown) != len(demoMods)-1 {
				t.Errorf("%s, limit %d: %d mods shown, want %d", s, limit, len(shown), len(demoMods)-1)
			}
		}
	}
}

// The GUI's lists need enough to scroll and page through without
// Options.ExtraProjects.
func TestDefaultDemoData(t *testing.T) {
	fc := newManual(t, Options{})
	for _, typ := range content.ProjectTypes() {
		res := search(t, fc, content.Query{Type: typ, Limit: content.MaxLimit})
		if len(res.Projects) < 10 || res.HasMore {
			t.Errorf("default %s: %d projects (more %v), want at least 10 on one page", typ, len(res.Projects), res.HasMore)
		}
	}
}

func TestDemoProjectsAreConsistent(t *testing.T) {
	ps := demoProjects(30)
	ids := map[string]bool{}
	for _, p := range ps {
		key := string(p.Source) + "/" + p.ID
		if ids[key] {
			t.Errorf("duplicate project %s", key)
		}
		ids[key] = true
	}
	for _, p := range ps {
		for _, c := range p.Categories {
			if !slices.ContainsFunc(demoCategories(p.Type), func(cat content.Category) bool { return cat.ID == c }) {
				t.Errorf("%s: category %q is not in the %s tree", p.Slug, c, p.Type)
			}
		}
		hasLoaders := p.Type == content.Mod || p.Type == content.Modpack
		if hasLoaders != (len(p.Loaders) > 0) || len(p.GameVersions) == 0 || p.Title == "" || p.TitleZh == "" || p.PageURL == "" {
			t.Errorf("%s: incomplete %+v", p.Slug, p.Project)
		}
		for _, d := range p.deps {
			if !ids[string(p.Source)+"/"+d] {
				t.Errorf("%s: dependency %s is not a demo project", p.Slug, d)
			}
		}
		files := p.files()
		if len(files) < len(p.GameVersions) {
			t.Errorf("%s: %d files for %d game versions", p.Slug, len(files), len(p.GameVersions))
		}
		for i, f := range files {
			if len(f.SHA1) != 40 || (p.Source == content.Modrinth) != (len(f.SHA512) == 128) || f.Size <= 0 || f.FileName == "" {
				t.Errorf("%s: bad file %+v", p.Slug, f)
			}
			if (f.URL == "") != p.noURL {
				t.Errorf("%s: file URL %q, noURL %v", p.Slug, f.URL, p.noURL)
			}
			if i > 0 && f.Published.After(files[i-1].Published) {
				t.Errorf("%s: files not newest first", p.Slug)
			}
		}
		if !p.Updated.Equal(files[0].Published) {
			t.Errorf("%s: updated %v, newest file %v", p.Slug, p.Updated, files[0].Published)
		}
	}
	if demoFailingFileID() == "" {
		t.Error("DemoOptions has no failing file")
	}
}

func TestContentFilesAndCategories(t *testing.T) {
	fc := newManual(t, Options{})
	ctx := context.Background()
	find := func(slug string) *fakeProject {
		for _, p := range fc.projects {
			if p.Slug == slug {
				return p
			}
		}
		t.Fatalf("no demo project %s", slug)
		return nil
	}

	sodium, iris := find("sodium"), find("iris")
	files, err := fc.ContentFiles(ctx, sodium.Source, sodium.Type, sodium.ID, "1.20.1", modloader.Fabric)
	if err != nil || len(files) == 0 {
		t.Fatalf("ContentFiles(sodium, 1.20.1, fabric) = %v, %v", files, err)
	}
	for _, f := range files {
		if !slices.Equal(f.GameVersions, []string{"1.20.1"}) || !slices.Equal(f.Loaders, []modloader.Kind{modloader.Fabric}) {
			t.Errorf("filtered file %+v", f)
		}
	}
	irisFiles, _ := fc.ContentFiles(ctx, iris.Source, iris.Type, iris.ID, "", modloader.Vanilla)
	releases := len(iris.GameVersions) * len(iris.Loaders) // and maybe one beta
	if n := len(irisFiles); n != releases && n != releases+1 ||
		!slices.Contains(irisFiles[0].Dependencies, content.Dependency{Source: content.Modrinth, ProjectID: sodium.ID, Required: true}) {
		t.Errorf("iris files = %+v", irisFiles)
	}
	pack := find("faithful-32x")
	if packFiles, _ := fc.ContentFiles(ctx, pack.Source, pack.Type, pack.ID, "1.12.2", modloader.Forge); len(packFiles) != 1 || len(packFiles[0].Loaders) != 0 {
		t.Errorf("resource pack files for 1.12.2 = %+v", packFiles)
	}
	if _, err := fc.ContentFiles(ctx, content.Modrinth, content.Mod, "nope", "", modloader.Vanilla); err == nil {
		t.Error("ContentFiles of an unknown project succeeded")
	}
	if _, err := fc.ContentFiles(ctx, sodium.Source, content.Shader, sodium.ID, "", modloader.Vanilla); err == nil {
		t.Error("ContentFiles of a mod as a shader succeeded")
	}

	cats, err := fc.ContentCategories(ctx, content.Shader)
	if err != nil || !slices.Equal(cats, demoShaderCategories) {
		t.Errorf("ContentCategories(shader) = %v, %v", cats, err)
	}
	cats[0].Name = "changed"
	if again, _ := fc.ContentCategories(ctx, content.Shader); again[0].Name == "changed" {
		t.Error("ContentCategories returned the table itself")
	}
	if _, err := fc.ContentCategories(ctx, "plugin"); err == nil {
		t.Error("ContentCategories of an unknown type succeeded")
	}
}

// Every type has a two-level tree, as content.Category describes: unique
// IDs, named, each child right after its top-level parent.
func TestDemoCategoryTrees(t *testing.T) {
	for _, pt := range content.ProjectTypes() {
		cats := demoCategories(pt)
		if len(cats) == 0 {
			t.Errorf("%s: no categories", pt)
		}
		seen := map[string]bool{}
		current := ""
		for _, c := range cats {
			if c.ID == "" || c.Name == "" || seen[c.ID] {
				t.Errorf("%s: category %+v lacks an ID or a name, or repeats one", pt, c)
			}
			seen[c.ID] = true
			switch {
			case c.Parent == "":
				current = c.ID
			case c.Parent != current:
				t.Errorf("%s: %q (parent %q) does not follow its parent", pt, c.ID, c.Parent)
			}
		}
	}
	if demoCategories("plugin") != nil {
		t.Error("an unknown type has categories")
	}
}

func TestImage(t *testing.T) {
	fc := newManual(t, Options{})
	ctx := context.Background()
	a, err := fc.Image(ctx, "https://cdn.modrinth.com/data/AAAA/icon.png")
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(a))
	if err != nil || img.Bounds().Dx() != 64 || img.Bounds().Dy() != 64 {
		t.Fatalf("Image is not a 64×64 PNG: %v", err)
	}
	again, _ := fc.Image(ctx, "https://cdn.modrinth.com/data/AAAA/icon.png")
	other, _ := fc.Image(ctx, "https://cdn.modrinth.com/data/BBBB/icon.png")
	if !bytes.Equal(a, again) || bytes.Equal(a, other) {
		t.Error("Image is not a function of its URL")
	}
	if _, err := fc.Image(ctx, ""); err == nil {
		t.Error("Image of an empty URL succeeded")
	}
	fc2 := newManual(t, Options{ImageErr: errors.New("404")})
	if _, err := fc2.Image(ctx, "https://x/icon.png"); err == nil {
		t.Error("Image with ImageErr succeeded")
	}
}

// instantClock fires every timer at once and records the durations asked.
type instantClock struct{ asked chan time.Duration }

type firedTimer struct{ c chan time.Time }

func (t firedTimer) C() <-chan time.Time { return t.c }
func (firedTimer) Stop() bool            { return false }

func (c instantClock) Now() time.Time { return demoEpoch }
func (c instantClock) NewTimer(d time.Duration) event.Timer {
	c.asked <- d
	ch := make(chan time.Time, 1)
	ch <- demoEpoch
	return firedTimer{ch}
}

func TestLatency(t *testing.T) {
	clock := instantClock{asked: make(chan time.Duration, 16)}
	fc := newManual(t, Options{Latency: time.Hour, Clock: clock})
	if _, err := fc.SearchContent(context.Background(), content.Query{Type: content.Mod}); err != nil {
		t.Fatal(err)
	}
	if d := <-clock.asked; d != time.Hour {
		t.Errorf("waited %v, want the latency", d)
	}

	// A done context ends the wait at once, also without a clock.
	slow := newManual(t, Options{Latency: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := slow.LoaderVersions(ctx, modloader.Fabric, "1.21.4"); !errors.Is(err, context.Canceled) {
		t.Errorf("LoaderVersions with a cancelled context = %v", err)
	}
	if _, err := slow.Versions(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Versions with a cancelled context = %v", err)
	}
}

func TestWorldsAndInstallContent(t *testing.T) {
	fc := newManual(t, Options{FailFiles: map[string]*event.ErrorInfo{"bad": {Code: "download.checksum"}}})
	ctx := context.Background()
	worlds, err := fc.Worlds(ctx, "inst-1.21.4")
	if err != nil || len(worlds) == 0 {
		t.Fatalf("Worlds(inst-1.21.4) = %v, %v", worlds, err)
	}
	if _, err := fc.Worlds(ctx, "nope"); err == nil {
		t.Error("Worlds of an unknown instance succeeded")
	}

	file := content.File{ID: "f1", DisplayName: "Sodium 0.6.5 Fabric", FileName: "sodium.jar", URL: "https://cdn.modrinth.com/x/sodium.jar", Size: 1000,
		Dependencies: []content.Dependency{{Source: content.Modrinth, ProjectID: "dep", Required: true}, {Source: content.Modrinth, ProjectID: "opt"}}}
	mod := core.ContentRequest{InstanceID: "inst-1.21.4", Type: content.Mod, File: file, WithDependencies: true}
	info := stepToEnd(t, fc, fc.InstallContent(mod))
	if info.State != task.Succeeded || info.Name != "安装 Sodium 0.6.5 Fabric" || info.Progress.ItemsTotal != 2 {
		t.Fatalf("mod install = %+v", info)
	}

	pack := mod
	pack.Type, pack.World = content.Datapack, worlds[0]
	noURL := mod
	noURL.File.URL = ""
	failing := mod
	failing.File.ID = "bad"
	for _, c := range []struct {
		req  core.ContentRequest
		code string
	}{
		{core.ContentRequest{InstanceID: "nope", Type: content.Mod, File: file}, "instance.not-found"},
		{core.ContentRequest{InstanceID: "inst-1.21.4", Type: content.Modpack, File: file}, "content.bad-type"},
		{core.ContentRequest{InstanceID: "inst-1.21.4", Type: content.Datapack, File: file}, "content.world-required"},
		{core.ContentRequest{InstanceID: "inst-1.21.4", Type: content.Datapack, File: file, World: "nope"}, "content.world-not-found"},
		{noURL, "content.no-download-url"},
		{failing, "download.checksum"},
	} {
		wantFailed(t, stepToEnd(t, fc, fc.InstallContent(c.req)), c.code)
	}
	if info := stepToEnd(t, fc, fc.InstallContent(pack)); info.State != task.Succeeded {
		t.Fatalf("data pack install = %+v", info)
	}
	got := fc.InstallHistory()
	if len(got) != 2 || got[0].File.ID != "f1" || got[1].World != worlds[0] {
		t.Errorf("InstallHistory = %+v", got)
	}
}

func TestLocalContentSharedFolder(t *testing.T) {
	fc := newManual(t, Options{InitialInstances: []instance.Instance{
		{ID: "one", VersionID: "1"},
		{ID: "two", VersionID: "2"},
		{ID: "three", VersionID: "3", Isolated: true},
	}})
	ctx := t.Context()
	req := core.ContentRequest{InstanceID: "one", Type: content.Mod, File: content.File{FileName: "a.jar", URL: "demo"}}
	stepToEnd(t, fc, fc.InstallContent(req))
	if err := fc.SetContentEnabled(ctx, "two", content.Mod, "", "a.jar", false); err != nil {
		t.Fatal(err)
	}
	if files, err := fc.InstalledContent(ctx, "three", content.Mod, ""); err != nil || len(files) != 0 {
		t.Fatalf("isolated files = %+v, %v", files, err)
	}
	stepToEnd(t, fc, fc.InstallContent(req))
	if !errors.Is(fc.SetContentEnabled(ctx, "one", content.Mod, "", "a.jar.disabled", true), fs.ErrExist) {
		t.Fatal("expected conflict")
	}
	if err := fc.DeleteContent(ctx, "one", content.Mod, "", "a.jar"); err != nil {
		t.Fatal(err)
	}
	files, err := fc.InstalledContent(ctx, "two", content.Mod, "")
	if err != nil || len(files) != 1 || files[0].Enabled || files[0].FileName != "a.jar.disabled" {
		t.Fatalf("shared files = %+v, %v", files, err)
	}
}

func TestInstallModpack(t *testing.T) {
	fc := newManual(t, Options{})
	ctx := context.Background()
	res := search(t, fc, content.Query{Type: content.Modpack, Text: "Fabulously"})
	p := res.Projects[0]
	files, _ := fc.ContentFiles(ctx, p.Source, p.Type, p.ID, "1.21.1", modloader.Vanilla)

	info := stepToEnd(t, fc, fc.InstallModpack(core.ModpackRequest{Source: p.Source, ProjectID: p.ID, FileID: files[0].ID}))
	if info.State != task.Succeeded || info.Name != "安装整合包 Fabulously Optimized" {
		t.Fatalf("modpack install = %+v", info)
	}
	for _, path := range []string{`D:\packs\My Pack.mrpack`, "/home/me/My Pack.zip"} {
		local := stepToEnd(t, fc, fc.InstallModpack(core.ModpackRequest{Path: path, InstanceName: "朋友的包"}))
		if local.State != task.Succeeded || local.Name != "安装整合包 朋友的包" {
			t.Fatalf("local modpack install of %s = %+v", path, local)
		}
	}
	insts, _ := fc.Instances(ctx)
	want := []instance.Instance{
		{ID: "fabulously-optimized", Name: "Fabulously Optimized", VersionID: "1.21.1-fabric-0.16.10", Isolated: true},
		{ID: "my-pack", Name: "朋友的包", VersionID: "1.21.1-fabric-0.16.10", Isolated: true},
		{ID: "my-pack-2", Name: "朋友的包", VersionID: "1.21.1-fabric-0.16.10", Isolated: true},
	}
	if got := insts[len(insts)-3:]; !slices.EqualFunc(got, want, sameInstance) {
		t.Errorf("modpack instances = %+v\nwant %+v", got, want)
	}
	vl, _ := fc.Versions(ctx)
	if !slices.ContainsFunc(vl.Installed, func(v meta.InstalledVersion) bool {
		return v.ID == "1.21.1-fabric-0.16.10" && v.InheritsFrom == "1.21.1"
	}) {
		t.Errorf("installed versions = %+v", vl.Installed)
	}

	for _, c := range []struct {
		req  core.ModpackRequest
		code string
	}{
		{core.ModpackRequest{Path: "notes.txt"}, "modpack.bad-file"},
		{core.ModpackRequest{Source: p.Source, ProjectID: "nope", FileID: "x"}, "modpack.not-found"},
		{core.ModpackRequest{Source: p.Source, ProjectID: p.ID, FileID: "nope"}, "modpack.not-found"},
	} {
		wantFailed(t, stepToEnd(t, fc, fc.InstallModpack(c.req)), c.code)
	}
}

func TestMapOnlyCreatesSave(t *testing.T) {
	fc := newManual(t, Options{FailSources: []content.Source{content.Modrinth}})
	res := search(t, fc, content.Query{Type: content.Map})
	if len(res.Projects) == 0 || len(res.Failed) != 0 {
		t.Fatal(res)
	}
	for _, p := range res.Projects {
		if p.Source != content.CurseForge || len(p.Loaders) != 0 {
			t.Fatal(p)
		}
	}
	const id = "inst-1.21.4"
	before, _ := fc.Worlds(t.Context(), id)
	file := content.File{Source: content.CurseForge, FileName: "Peak.zip", URL: "demo"}
	for range 2 {
		info := stepToEnd(t, fc, fc.InstallContent(core.ContentRequest{InstanceID: id, Type: content.Map, File: file}))
		if info.State != task.Succeeded {
			t.Fatal(info)
		}
	}
	after, err := fc.Worlds(t.Context(), id)
	if err != nil || len(after) != len(before)+2 || !slices.Contains(after, "Peak (2)") {
		t.Fatal(after, err)
	}
	if _, err := fc.InstalledContent(t.Context(), id, content.Map, ""); err == nil {
		t.Fatal("maps in local management")
	}
}
