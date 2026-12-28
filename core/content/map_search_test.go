package content

import (
	"slices"
	"testing"

	"github.com/SamuelChung2010/MineGo/core/modloader"
)

func TestMapSearch(t *testing.T) {
	f := newFake(t)
	f.json(cfSearch, `{"data":[{"id":42,"name":"Peak","classId":17,"categories":[{"id":251}]}],"pagination":{"totalCount":1}}`)
	s := f.service("")
	for i, source := range []Source{AllSources, CurseForge} {
		q := Query{Type: Map, Source: source, Text: "Peak", Loader: modloader.Fabric}
		if i == 1 {
			q.Category = "parkour"
		}
		r, err := s.Search(t.Context(), q)
		if err != nil || len(r.Failed) != 0 || len(r.Projects) != 1 {
			t.Fatalf("%v: %+v, %v", q, r, err)
		}
		p := r.Projects[0]
		if p.Source != CurseForge || p.Type != Map || p.Type.Name() != "地图" || !slices.Equal(p.Categories, []string{"parkour"}) {
			t.Fatalf("project = %+v", p)
		}
		v := f.queries(cfSearch)[i]
		if v.Get("classId") != "17" || v.Has("modLoaderType") || (i == 1 && v.Get("categoryId") != "251") {
			t.Fatalf("query = %v", v)
		}
	}
	if r, err := s.Search(t.Context(), Query{Type: Map, Source: Modrinth}); err != nil || len(r.Projects)+len(r.Failed) != 0 {
		t.Fatalf("Modrinth maps: %+v %v", r, err)
	}
	if _, err := s.Files(t.Context(), Modrinth, Map, "42", "", modloader.Vanilla); err == nil {
		t.Error("accepted Modrinth map")
	}
	if f.count(cfSearch) != 2 || f.count(mrSearch)+f.count("/translate/modrinth")+f.count("/modrinth/v2/project/42/version") != 0 {
		t.Fatal("unexpected source requests")
	}
}

func TestMapIsNotADependency(t *testing.T) {
	f := newFake(t)
	f.json("/curseforge/v1/mods/42", `{"data":{"classId":17,"name":"Peak"}}`)
	if _, err := f.service("").project(t.Context(), CurseForge, "42"); err == nil {
		t.Fatal("map classified as an installable dependency")
	}
}
