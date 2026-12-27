package content

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/SamuelChung2010/MineGo/core/modloader"
	"github.com/SamuelChung2010/MineGo/core/netx"
)

const (
	mrSearch = "/modrinth/v2/search"
	cfSearch = "/curseforge/v1/mods/search"
)

func searchFake(t *testing.T) *fakeMCIM {
	f := newFake(t)
	f.file(mrSearch, "modrinth-search.json")
	f.file(cfSearch, "curseforge-search.json")
	return f
}

func wantQuery(t *testing.T, got url.Values, want map[string]string) {
	t.Helper()
	for k, v := range want {
		if got.Get(k) != v {
			t.Errorf("query %s = %q, want %q", k, got.Get(k), v)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("unexpected query parameter %s=%q", k, got.Get(k))
		}
	}
}

func TestSearchModrinth(t *testing.T) {
	f := searchFake(t)
	s := f.service("")
	res, err := s.Search(context.Background(), Query{
		Type: Mod, Text: "sodium", GameVersion: "1.21.1", Loader: modloader.Fabric,
		Source: Modrinth, Category: "server", Sort: SortDownloads, Offset: 20, Limit: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if f.count(cfSearch) != 0 {
		t.Error("CurseForge searched for a Modrinth-only search")
	}
	wantQuery(t, f.queries(mrSearch)[0], map[string]string{
		"query":  "sodium",
		"facets": `[["project_type:mod"],["versions:1.21.1"],["categories:fabric"],["categories:management","categories:economy","categories:minigame","categories:social"]]`,
		"index":  "downloads", "offset": "20", "limit": "10",
	})
	if res.Total != 113 || len(res.Projects) != 2 || len(res.Failed) != 0 {
		t.Fatalf("result = total %d, %d projects, failed %v", res.Total, len(res.Projects), res.Failed)
	}
	p := res.Projects[0]
	if p.Source != Modrinth || p.ID != "AANobbMI" || p.Slug != "sodium" || p.Type != Mod || p.Title != "Sodium" ||
		p.PageURL != "https://modrinth.com/mod/sodium" || p.IconURL == "" || p.Author == "" || p.Downloads == 0 || p.Updated.IsZero() {
		t.Errorf("project = %+v", p)
	}
	if !slices.Equal(p.Loaders, []modloader.Kind{modloader.Fabric, modloader.NeoForge, modloader.Quilt}) ||
		!slices.Equal(p.Categories, []string{"optimization"}) || p.GameVersions[0] != "26.4" || p.GameVersions[len(p.GameVersions)-1] != "1.16.3" {
		t.Errorf("project loaders %v, categories %v, versions %v", p.Loaders, p.Categories, p.GameVersions)
	}
}

func TestSearchCurseForge(t *testing.T) {
	f := searchFake(t)
	s := f.service("")
	res, err := s.Search(context.Background(), Query{
		Type: Mod, Text: "jei", GameVersion: "1.20.1", Loader: modloader.Forge,
		Source: CurseForge, Category: "information", Sort: SortUpdated, Offset: 9990, Limit: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	wantQuery(t, f.queries(cfSearch)[0], map[string]string{
		"gameId": "432", "classId": "6", "searchFilter": "jei", "gameVersion": "1.20.1", "modLoaderType": "1",
		"categoryId": "423", "sortField": "3", "sortOrder": "desc", "index": "9990", "pageSize": "10",
	})
	if res.Total != 573 || len(res.Projects) != 2 {
		t.Fatalf("result = total %d, %d projects", res.Total, len(res.Projects))
	}
	p := res.Projects[1]
	if p.Source != CurseForge || p.ID != "238222" || p.Slug != "jei" || p.Author != "mezz" || p.Downloads != 656209967 ||
		p.PageURL != "https://www.curseforge.com/minecraft/mc-mods/jei" || !strings.Contains(p.IconURL, "/thumbnails/") {
		t.Errorf("project = %+v", p)
	}
	if !slices.Equal(p.Categories, []string{"information", "library"}) ||
		!slices.Equal(p.Loaders, []modloader.Kind{modloader.NeoForge, modloader.Fabric, modloader.Forge}) ||
		!slices.Equal(p.GameVersions, []string{"26.4", "1.20.1"}) {
		t.Errorf("project categories %v, loaders %v, versions %v", p.Categories, p.Loaders, p.GameVersions)
	}
	if res.Projects[0].Downloads != 45123000 {
		t.Errorf("float download count = %d", res.Projects[0].Downloads)
	}

	// Past CurseForge's 10,000 results there is nothing to ask for.
	res, err = s.Search(context.Background(), Query{Type: Mod, Source: CurseForge, Offset: 10000})
	if err != nil || len(res.Projects) != 0 || f.count(cfSearch) != 1 {
		t.Errorf("offset 10000: %v, %v, %d requests", res, err, f.count(cfSearch))
	}
}

func TestSearchAllSourcesMergesAndDedupes(t *testing.T) {
	f := searchFake(t)
	res, err := f.service("").Search(context.Background(), Query{Type: Mod, Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range res.Projects {
		got = append(got, string(p.Source)+":"+p.Slug)
	}
	// CurseForge's Sodium is Modrinth's Sodium: Modrinth's is kept.
	if want := []string{"modrinth:sodium", "modrinth:sodium-extra", "curseforge:jei"}; !slices.Equal(got, want) {
		t.Errorf("projects = %q, want %q", got, want)
	}
	if res.Total != 113+573 || !res.HasMore || len(res.Failed) != 0 {
		t.Errorf("total %d, more %v, failed %v", res.Total, res.HasMore, res.Failed)
	}
	for _, p := range res.Projects {
		if p.Created.IsZero() {
			t.Errorf("%s:%s has no Created", p.Source, p.Slug)
		}
	}
	if f.queries(mrSearch)[0].Get("limit") != "50" || f.queries(cfSearch)[0].Get("pageSize") != "50" {
		t.Errorf("limit not capped at MaxLimit: %v %v", f.queries(mrSearch), f.queries(cfSearch))
	}
}

// merge drops only a later source's projects that share a key with the first
// source's, keeps every project of one source, and orders by Sort.
func TestMerge(t *testing.T) {
	pages := func() []*SearchResult {
		return []*SearchResult{
			{Total: 2, Projects: []Project{
				{Source: Modrinth, ID: "a", Title: "Sodium", Slug: "sodium", Downloads: 10, Created: time.Unix(3, 0)},
				{Source: Modrinth, ID: "b", Title: "Sodium!", Slug: "sodium-2", Downloads: 30, Created: time.Unix(1, 0)},
			}},
			{Total: 5, HasMore: true, Projects: []Project{
				{Source: CurseForge, ID: "1", Title: "Other", Slug: "SODIUM", Downloads: 99},
				{Source: CurseForge, ID: "2", Title: "JEI", Slug: "jei", Downloads: 20, Created: time.Unix(4, 0)},
				{Source: CurseForge, ID: "3", Title: "JEI", Slug: "jei-2", Downloads: 5, Created: time.Unix(2, 0)},
			}},
		}
	}
	for sort, want := range map[Sort][]string{
		SortRelevance: {"a", "b", "2", "3"},
		SortDownloads: {"b", "2", "a", "3"},
		SortNewest:    {"2", "a", "3", "b"},
	} {
		res := &SearchResult{}
		merge(res, pages(), sort)
		var got []string
		for _, p := range res.Projects {
			got = append(got, p.ID)
		}
		if !slices.Equal(got, want) || res.Total != 7 || !res.HasMore {
			t.Errorf("sort %q: %q total %d more %v, want %q", sort, got, res.Total, res.HasMore, want)
		}
	}
}

func TestSearchOneSourceFails(t *testing.T) {
	f := searchFake(t)
	f.status(cfSearch, http.StatusBadGateway)
	res, err := f.service("").Search(context.Background(), Query{Type: Mod})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Projects) != 2 || res.Total != 113 || len(res.Failed) != 1 || res.Failed[0].Source != CurseForge || !strings.Contains(res.Failed[0].Message, "502") {
		t.Errorf("result = %d projects, total %d, failed %+v", len(res.Projects), res.Total, res.Failed)
	}

	f.status(mrSearch, http.StatusInternalServerError)
	if _, err := f.service("").Search(context.Background(), Query{Type: Mod}); err == nil {
		t.Error("every source failed: no error")
	}
	// Searching CurseForge alone fails with its error.
	if _, err := f.service("").Search(context.Background(), Query{Type: Mod, Source: CurseForge}); err == nil {
		t.Error("CurseForge failed: no error")
	}
}

func TestSearchModrinthFallsBackToOfficial(t *testing.T) {
	f := newFake(t)
	f.status(mrSearch, http.StatusNotFound) // MCIM has not cached it yet
	f.file("/official/v2/search", "modrinth-search.json")
	s := f.service("")
	s.modrinth.bases = append(s.modrinth.bases, f.srv.URL+"/official/v2")
	res, err := s.Search(context.Background(), Query{Type: Mod, Source: Modrinth})
	if err != nil || len(res.Projects) != 2 {
		t.Fatalf("Search = %v, %v", res, err)
	}
	if f.count(mrSearch) != 1 || f.count("/official/v2/search") != 1 {
		t.Errorf("requests: mirror %d, official %d", f.count(mrSearch), f.count("/official/v2/search"))
	}
}

func TestSearchSkipsSourcesWithoutTheCategory(t *testing.T) {
	f := searchFake(t)
	s := f.service("")
	if _, err := s.Search(context.Background(), Query{Type: Mod, Category: "information"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Search(context.Background(), Query{Type: Mod, Category: "game-mechanics"}); err != nil {
		t.Fatal(err)
	}
	if f.count(mrSearch) != 1 || f.count(cfSearch) != 1 {
		t.Errorf("requests: Modrinth %d, CurseForge %d; want 1 each", f.count(mrSearch), f.count(cfSearch))
	}
	if q := f.queries(mrSearch)[0].Get("facets"); q != `[["project_type:mod"],["categories:game-mechanics"]]` {
		t.Errorf("facets = %s", q)
	}
}

func TestSearchLoaderOnlyFiltersMods(t *testing.T) {
	f := searchFake(t)
	res, err := f.service("").Search(context.Background(), Query{Type: ResourcePack, Loader: modloader.Fabric})
	if err != nil {
		t.Fatal(err)
	}
	if q := f.queries(mrSearch)[0].Get("facets"); q != `[["project_type:resourcepack"]]` {
		t.Errorf("facets = %s", q)
	}
	if q := f.queries(cfSearch)[0]; q.Has("modLoaderType") || q.Get("classId") != "12" {
		t.Errorf("CurseForge query = %v", q)
	}
	for _, p := range res.Projects {
		if len(p.Loaders) != 0 || p.Type != ResourcePack {
			t.Errorf("%s: type %s, loaders %v", p.Slug, p.Type, p.Loaders)
		}
	}
}

func TestSearchRejectsBadQueries(t *testing.T) {
	s := searchFake(t).service("")
	for _, q := range []Query{{Type: "plugin"}, {Type: Mod, Source: "hangar"}, {Type: Mod, Category: "nope"}} {
		if _, err := s.Search(context.Background(), q); err == nil {
			t.Errorf("Search(%+v): no error", q)
		}
	}
}

func TestFilesModrinth(t *testing.T) {
	f := newFake(t)
	f.file("/modrinth/v2/project/AANobbMI/version", "modrinth-versions.json")
	f.json("/modrinth/v2/versions", `[{"id":"PINNED01","project_id":"PINPROJ1","files":[]}]`)
	files, err := f.service("").Files(context.Background(), Modrinth, Mod, "AANobbMI", "1.21.1", modloader.Fabric)
	if err != nil {
		t.Fatal(err)
	}
	wantQuery(t, f.queries("/modrinth/v2/project/AANobbMI/version")[0], map[string]string{
		"loaders": `["fabric"]`, "game_versions": `["1.21.1"]`, "include_changelog": "false",
	})
	if got := f.queries("/modrinth/v2/versions"); len(got) != 1 || got[0].Get("ids") != `["PINNED01"]` {
		t.Errorf("version lookups = %v", got)
	}
	if len(files) != 2 {
		t.Fatalf("%d files, want 2 (a version without files is skipped)", len(files))
	}
	beta, rel := files[0], files[1]
	if beta.ID != "NEWBETA1" || beta.Channel != Beta || beta.SHA1 != "ddd" || beta.FileName != "sodium-fabric-0.6.1-beta.1+mc1.21.1.jar" {
		t.Errorf("newest file = %+v", beta)
	}
	wantDeps := []Dependency{{Modrinth, "P7dR8mSH", true}, {Modrinth, "YL57xq9U", false}, {Modrinth, "PINPROJ1", true}}
	if !slices.Equal(beta.Dependencies, wantDeps) {
		t.Errorf("dependencies = %+v, want %+v", beta.Dependencies, wantDeps)
	}
	if rel.ID != "OLDREL01" || rel.Channel != Release || rel.FileName != "sodium-fabric-0.6.0+mc1.21.1.jar" || rel.Size != 1000 ||
		rel.SHA512 != "aaa2" || !slices.Equal(rel.Loaders, []modloader.Kind{modloader.Fabric, modloader.Quilt}) || rel.ProjectID != "AANobbMI" {
		t.Errorf("primary file not chosen: %+v", rel)
	}

	// A data pack lists its data pack files, whatever the loader.
	f.json("/modrinth/v2/project/DP/version", `[]`)
	if _, err := f.service("").Files(context.Background(), Modrinth, Datapack, "DP", "", modloader.Fabric); err != nil {
		t.Fatal(err)
	}
	wantQuery(t, f.queries("/modrinth/v2/project/DP/version")[0], map[string]string{"loaders": `["datapack"]`, "include_changelog": "false"})
}

func TestMissingModrinthDependencyVersion(t *testing.T) {
	f := newFake(t)
	release := serveFile(f, "P", "good.jar", []byte("good"))
	beta := serveFile(f, "P", "beta.jar", []byte("beta"))
	bad := strings.Replace(modrinthVersion(beta, "beta", "2025-01-01T00:00:00Z", "PIN"), `"project_id":"PIN"`, `"version_id":"PIN"`, 1)
	f.json("/modrinth/v2/project/P/version", "["+bad+","+modrinthVersion(release, "release", "2024-01-01T00:00:00Z")+"]")
	f.json("/modrinth/v2/version/beta.jar", bad)
	f.status("/modrinth/v2/versions", http.StatusServiceUnavailable)
	s := f.service("")
	files, err := s.Files(t.Context(), Modrinth, Mod, "P", "1.21.1", modloader.Fabric)
	if err != nil || len(files) != 2 || files[0].ID != beta.ID || files[1].ID != release.ID {
		t.Fatalf("listing both builds during pin lookup failure: %v, %v", files, err)
	}
	req := InstallRequest{GameDir: t.TempDir(), Type: Mod, Loader: modloader.Fabric, File: files[1], WithDependencies: true}
	if err := install(s, req); err != nil || f.count("/files/good.jar") != 1 {
		t.Fatalf("installing unaffected release: %v", err)
	}
	root := serveFile(f, "ROOT", "root.jar", []byte("root"))
	root.Dependencies = []Dependency{{Modrinth, "P", true}}
	f.json("/modrinth/v2/project/P", `{"project_type":"mod","title":"P"}`)
	req.GameDir, req.File = t.TempDir(), root
	if err := install(s, req); err != nil || f.count("/files/good.jar") != 2 || f.count("/modrinth/v2/version/beta.jar") != 0 {
		t.Fatalf("selecting the healthy release as a required dependency: %v", err)
	}
	// Preserve the unresolved dependency when a caller serializes the selection.
	data, err := json.Marshal(files[0])
	if err != nil {
		t.Fatal(err)
	}
	req.File = File{}
	if err := json.Unmarshal(data, &req.File); err != nil {
		t.Fatal(err)
	}
	f.json("/modrinth/v2/versions", "[]")
	err = install(s, req)
	if err == nil || !strings.Contains(err.Error(), "PIN") || !strings.Contains(err.Error(), beta.ID) || f.count("/files/beta.jar") != 0 {
		t.Fatalf("installing unresolved build: %v", err)
	}
	dep := serveFile(f, "D", "dep.jar", []byte("dep"))
	f.json("/modrinth/v2/versions", `[{"id":"PIN","project_id":"D"}]`)
	f.json("/modrinth/v2/project/D", `{"project_type":"mod","title":"Dep"}`)
	f.json("/modrinth/v2/project/D/version", "["+modrinthVersion(dep, "release", "2024-01-01T00:00:00Z")+"]")
	if err := install(s, req); err != nil || f.count("/files/beta.jar") != 1 || f.count("/files/dep.jar") != 1 {
		t.Fatalf("retrying after pin becomes available: %v", err)
	}
}

func TestCurseForgeFilesReadLaterRelease(t *testing.T) {
	f := newFake(t)
	const path = "/curseforge/v1/mods/100/files"
	f.handle(path, func(w http.ResponseWriter, r *http.Request) {
		start, err := strconv.Atoi(r.URL.Query().Get("index"))
		if err != nil || (start != 0 && start != 50) {
			http.Error(w, "bad offset", 400)
			return
		}
		var rows []cfFile
		for i := start; i < min(start+50, 51); i++ {
			channel := 2
			if i == 50 {
				channel = 1
			}
			rows = append(rows, cfFile{ID: i + 1, ModID: 100, IsAvailable: true, ReleaseType: channel, FileDate: time.Unix(int64(i), 0).UTC()})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": rows, "pagination": map[string]int{"index": start, "totalCount": 51}})
	})
	files, err := f.service("").Files(t.Context(), CurseForge, Mod, "100", "1.21.1", modloader.Forge)
	if err != nil || len(files) != 51 || files[0].ID != "51" || files[0].Channel != Release {
		t.Fatalf("got %d files, expected later release first: %v", len(files), err)
	}
	queries := f.queries(path)
	if len(queries) != 2 || queries[1].Get("index") != "50" || queries[1].Get("modLoaderType") != "1" || queries[1].Get("gameVersion") != "1.21.1" {
		t.Fatalf("unexpected pages: %v", queries)
	}
}

func TestCurseForgeCategoryUnionPages(t *testing.T) {
	f := newFake(t)
	// The first 50 projects have both tags. The two unique projects after
	// them must be visible on the next page, with the download order intact.
	f.handle(cfSearch, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		start, _ := strconv.Atoi(q.Get("index"))
		limit, _ := strconv.Atoi(q.Get("pageSize"))
		cat := q.Get("categoryId")
		total := 0
		if cat == "393" || cat == "394" {
			total = 51
		}
		var rows []cfMod
		for i := start; i < min(start+limit, total); i++ {
			id := i + 1
			if i == 50 && cat == "394" {
				id = 52
			}
			rows = append(rows, cfMod{ID: id, DownloadCount: float64(100 - id)})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": rows, "pagination": map[string]int{"index": start, "totalCount": total}})
	})
	s := f.service("")
	q := Query{Type: ResourcePack, Source: CurseForge, Category: "resolution", Sort: SortDownloads, Limit: 50}
	page, err := s.Search(t.Context(), q)
	if err != nil || len(page.Projects) != 50 || !page.HasMore {
		t.Fatalf("first page: %+v, %v", page, err)
	}
	for i, p := range page.Projects {
		if p.ID != strconv.Itoa(i+1) {
			t.Fatalf("project %d = %s", i, p.ID)
		}
	}
	q.Offset = 50
	page, err = s.Search(t.Context(), q)
	if err != nil || len(page.Projects) != 2 || page.Projects[0].ID != "51" || page.Projects[1].ID != "52" || page.Total != 52 || page.HasMore {
		t.Fatalf("last page: %+v, %v", page, err)
	}
}

func TestCurseForgeCategoryRequestsOverlap(t *testing.T) {
	f := newFake(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan struct{}, 6)
	proceed := make(chan struct{})
	f.handle(cfSearch, func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		select {
		case <-proceed:
			w.Write([]byte(`{"data":[],"pagination":{"totalCount":0}}`))
		case <-r.Context().Done():
		}
	})
	s := f.service("")
	done := make(chan error, 1)
	go func() {
		_, err := s.Search(ctx, Query{Type: ResourcePack, Source: CurseForge, Category: "resolution"})
		done <- err
	}()
	for range curseForgeCategoryWorkers {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("first category requests did not overlap")
		}
	}
	close(proceed)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestCurseForgeUnfilteredBrowseBudget(t *testing.T) {
	f := newFake(t)
	const path = "/curseforge/v1/mods/100/files"
	const total = 201
	f.handle(path, func(w http.ResponseWriter, r *http.Request) {
		start, _ := strconv.Atoi(r.URL.Query().Get("index"))
		size, _ := strconv.Atoi(r.URL.Query().Get("pageSize"))
		var rows []cfFile
		for i := start; i < min(start+size, total); i++ {
			channel := 2
			if i == total-1 {
				channel = 1
			}
			rows = append(rows, cfFile{ID: i + 1, ModID: 100, IsAvailable: true, ReleaseType: channel})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": rows, "pagination": map[string]int{"index": start, "totalCount": total}})
	})
	s := f.service("")
	files, err := s.Files(t.Context(), CurseForge, Mod, "100", "", modloader.Fabric)
	if err != nil || len(files) != 200 || f.count(path) != 4 {
		t.Fatalf("browse returned %d files in %d requests: %v", len(files), f.count(path), err)
	}
	file, _, err := s.dependencyRelease(t.Context(), InstallRequest{Loader: modloader.Fabric}, Dependency{CurseForge, "100", true}, projectInfo{Type: Mod}, false)
	if err != nil || file.ID != "201" || f.count(path) != 9 {
		t.Fatalf("dependency release = %s, requests = %d, err = %v", file.ID, f.count(path), err)
	}
}

func TestFilesCurseForge(t *testing.T) {
	f := newFake(t)
	f.file("/curseforge/v1/mods/238222/files", "curseforge-files.json")
	s := f.service("")
	files, err := s.Files(context.Background(), CurseForge, Mod, "238222", "1.20.1", modloader.Forge)
	if err != nil {
		t.Fatal(err)
	}
	wantQuery(t, f.queries("/curseforge/v1/mods/238222/files")[0], map[string]string{
		"gameVersion": "1.20.1", "modLoaderType": "1", "index": "0", "pageSize": "50",
	})
	var ids []string
	for _, x := range files {
		ids = append(ids, x.ID)
	}
	if !slices.Equal(ids, []string{"9882487", "9827054", "9000002"}) { // unavailable 9000001 dropped
		t.Fatalf("files = %q", ids)
	}
	x := files[0]
	if x.ProjectID != "238222" || x.Channel != Release || x.SHA1 != "b937806f542099faf1b8df9b88ab425158a55183" || x.SHA512 != "" ||
		x.Size != 6629966 || !strings.HasPrefix(x.URL, "https://edge.forgecdn.net/") ||
		!slices.Equal(x.GameVersions, []string{"1.20.1"}) || !slices.Equal(x.Loaders, []modloader.Kind{modloader.Forge}) {
		t.Errorf("file = %+v", x)
	}
	if want := []Dependency{{CurseForge, "1689768", true}, {CurseForge, "1700987", false}}; !slices.Equal(x.Dependencies, want) {
		t.Errorf("dependencies = %+v", x.Dependencies)
	}
	if files[1].Channel != Beta || files[1].SHA1 != "e0a97aaf1b4c8a3abd011ebac10e82c8c1f7e3ce" || files[2].Channel != Alpha || files[2].URL != "" {
		t.Errorf("older files = %+v", files[1:])
	}
	if _, err := s.Files(context.Background(), CurseForge, Mod, "../1", "", ""); err == nil {
		t.Error("non-numeric CurseForge ID: no error")
	}
	if _, err := s.Files(context.Background(), "hangar", Mod, "1", "", ""); err == nil {
		t.Error("unknown source: no error")
	}
}

// pngBytes is a tiny body that sniffs as image/png.
var pngBytes = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 92)...)

type testMirror func(string) []string

func (m testMirror) Candidates(u string) []string { return m(u) }

func TestImageCacheOnDisk(t *testing.T) {
	f := newFake(t)
	f.handle("/icon.png", func(w http.ResponseWriter, _ *http.Request) { w.Write(pngBytes) })
	cache := t.TempDir()
	u := f.srv.URL + "/icon.png"
	for i := range 2 {
		// A new Service (a restarted app) still finds the icon on disk.
		b, err := f.service(cache).Image(context.Background(), u)
		if err != nil || !bytes.Equal(b, pngBytes) {
			t.Fatalf("Image #%d = %d bytes, %v", i, len(b), err)
		}
	}
	if f.count("/icon.png") != 1 {
		t.Errorf("icon fetched %d times, want 1", f.count("/icon.png"))
	}
}

func TestImageCacheEnforcesMaxOneOnDiskHit(t *testing.T) {
	f := newFake(t)
	f.handle("/icon.png", func(w http.ResponseWriter, _ *http.Request) { w.Write(pngBytes) })
	cache := t.TempDir()
	u := f.srv.URL + "/icon.png"

	if b, err := f.service(cache).Image(context.Background(), u); err != nil || !bytes.Equal(b, pngBytes) {
		t.Fatalf("initial Image = %d bytes, %v", len(b), err)
	}
	s2, err := New(Config{
		HTTP:         f.srv.Client(),
		CacheDir:     cache,
		Files:        netx.Official,
		MaxIconBytes: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	if b, err := s2.Image(context.Background(), u); err == nil || !strings.Contains(err.Error(), "larger than 4 bytes") {
		t.Fatalf("cached Image with smaller limit = %d bytes, %v; want size limit error", len(b), err)
	}
	if f.count("/icon.png") != 1 {
		t.Errorf("icon fetched %d times, want 1", f.count("/icon.png"))
	}
}

func TestImageRejects(t *testing.T) {
	f := newFake(t)
	f.handle("/big.png", func(w http.ResponseWriter, _ *http.Request) { w.Write(bytes.Repeat(pngBytes, 3)) })
	f.handle("/page.html", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<html><body>not an icon</body></html>"))
	})
	s := f.service(t.TempDir())
	s.icons.maxOne = int64(len(pngBytes)) * 2
	for _, u := range []string{f.srv.URL + "/big.png", f.srv.URL + "/page.html", f.srv.URL + "/missing.png", "file:///etc/passwd", "ftp://example.com/a.png", "/relative.png"} {
		if b, err := s.Image(context.Background(), u); err == nil {
			t.Errorf("Image(%s) = %d bytes, want an error", u, len(b))
		}
	}
	entries, _ := os.ReadDir(filepath.Join(s.icons.dir))
	if len(entries) != 0 {
		t.Errorf("rejected icons cached: %d files", len(entries))
	}
}

func TestImageTriesMirrorCandidates(t *testing.T) {
	f := newFake(t)
	f.handle("/mirror/icon.png", func(w http.ResponseWriter, _ *http.Request) { w.Write(pngBytes) })
	s := f.service("")
	s.icons.files = testMirror(func(u string) []string { return []string{u, f.srv.URL + "/mirror/icon.png"} })
	if b, err := s.Image(context.Background(), f.srv.URL+"/down/icon.png"); err != nil || !bytes.Equal(b, pngBytes) {
		t.Fatalf("Image = %d bytes, %v", len(b), err)
	}
}

func TestImageCacheEvictsLeastRecentlyUsed(t *testing.T) {
	f := newFake(t)
	f.handle("/icon.png", func(w http.ResponseWriter, _ *http.Request) { w.Write(pngBytes) })
	s := f.service(t.TempDir())
	size := int64(len(pngBytes))
	s.icons.maxAll = 3 * size
	path := func(n int) string {
		sum := sha256.Sum256([]byte(iconURL(f, n)))
		return filepath.Join(s.icons.dir, hex.EncodeToString(sum[:]))
	}
	old := time.Now().Add(-time.Hour)
	for n := range 3 {
		if _, err := s.Image(context.Background(), iconURL(f, n)); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path(n), old.Add(time.Duration(n)*time.Minute), old.Add(time.Duration(n)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Image(context.Background(), iconURL(f, 3)); err != nil { // over 3×size: evict to 3/4 of it
		t.Fatal(err)
	}
	for n, want := range []bool{false, false, true, true} {
		if _, err := os.Stat(path(n)); (err == nil) != want {
			t.Errorf("icon %d cached = %v, want %v", n, err == nil, want)
		}
	}
}

func iconURL(f *fakeMCIM, n int) string { return f.srv.URL + "/icon.png?n=" + string(rune('0'+n)) }

func TestLegacyFabricFilters(t *testing.T) {
	f := searchFake(t)
	const path = "/modrinth/v2/project/demo/version"
	f.json(path, "[]")
	s := f.service("")
	if _, err := s.Search(t.Context(), Query{Type: Mod, Loader: modloader.LegacyFabric}); err != nil {
		t.Fatal(err)
	}
	if f.count(cfSearch) != 0 || f.queries(mrSearch)[0].Get("facets") != `[["project_type:mod"],["categories:legacy-fabric"]]` {
		t.Fatal("incorrect Legacy Fabric search")
	}
	if _, err := s.Files(t.Context(), Modrinth, Mod, "demo", "1.8.9", modloader.LegacyFabric); err != nil {
		t.Fatal(err)
	}
	if f.queries(path)[0].Get("loaders") != `["legacy-fabric"]` {
		t.Fatal("incorrect file filter")
	}
	if files, err := s.Files(t.Context(), CurseForge, Mod, "123", "1.8.9", modloader.LegacyFabric); err != nil || len(files) != 0 {
		t.Fatalf("CurseForge: %v %v", files, err)
	}
	for _, tag := range []string{"legacy-fabric", "fabric", "unknown"} {
		file := File{Channel: Release, Loaders: loaderKinds([]string{tag})}
		if compatibleDependencyFile(Mod, file, modloader.LegacyFabric) != (tag == "legacy-fabric") {
			t.Errorf("unexpected compatibility for %s", tag)
		}
	}
}

func TestCleanroomModFilters(t *testing.T) {
	f := searchFake(t)
	const mr = "/modrinth/v2/project/demo/version"
	const cf = "/curseforge/v1/mods/123/files"
	f.json(mr, "[]")
	f.json(cf, `{"data":[]}`)
	s := f.service("")
	if _, err := s.Search(t.Context(), Query{Type: Mod, Loader: modloader.Cleanroom}); err != nil {
		t.Fatal(err)
	}
	if got := f.queries(mrSearch)[0].Get("facets"); got != `[["project_type:mod"],["versions:1.12.2"],["categories:forge"]]` {
		t.Fatal(got)
	}
	for source, id := range map[Source]string{Modrinth: "demo", CurseForge: "123"} {
		if _, err := s.Files(t.Context(), source, Mod, id, "", modloader.Cleanroom); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.queries(mr)[0]; got.Get("game_versions") != `["1.12.2"]` || got.Get("loaders") != `["forge"]` {
		t.Fatal(got)
	}
	for _, path := range []string{cfSearch, cf} {
		if got := f.queries(path)[0]; got.Get("gameVersion") != "1.12.2" || got.Get("modLoaderType") != "1" {
			t.Fatal(got)
		}
	}
	for _, loader := range []modloader.Kind{modloader.Forge, modloader.NeoForge, modloader.Fabric} {
		file := File{Channel: Release, Loaders: []modloader.Kind{loader}}
		if compatibleDependencyFile(Mod, file, modloader.Cleanroom) != (loader == modloader.Forge) {
			t.Errorf("wrong compatibility for %s", loader)
		}
	}
}
