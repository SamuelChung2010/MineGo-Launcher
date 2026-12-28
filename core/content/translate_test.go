package content

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	mrTranslate = "/translate/modrinth"
	cfTranslate = "/translate/curseforge"
)

func TestSearchFillSummaryZHBothSourcesAndCache(t *testing.T) {
	f := searchFake(t)

	var (
		mu          sync.Mutex
		mrBodies    []mrTranslateRequest
		cfBodies    []cfTranslateRequest
		mrContentCT string
		cfContentCT string
	)
	f.handle(mrTranslate, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("modrinth translate method = %s, want POST", r.Method)
		}
		var req mrTranslateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode modrinth translate request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		mrBodies = append(mrBodies, req)
		mrContentCT = r.Header.Get("Content-Type")
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[
			{"project_id":"AANobbMI","translated":"适用于 Minecraft 的高性能渲染引擎模组","original":"A high-performance...","translated_at":"2026-12-12T00:00:00Z","unknown_extra":123},
			{"project_id":"PtjYWJkn","translated":"   ","original":"A Sodium addon...","translated_at":"2026-12-12T00:00:00Z"},
			{"project_id":"NEWMOD01","translated":"新模组的中文简介","original":"New mod"}
		]`))
	})
	f.handle(cfTranslate, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("curseforge translate method = %s, want POST", r.Method)
		}
		var req cfTranslateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode curseforge translate request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		cfBodies = append(cfBodies, req)
		cfContentCT = r.Header.Get("Content-Type")
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[
			{"modid":238222,"translated":"查看物品与合成配方","original":"View Items and Recipes","translated_at":"2026-12-12T00:00:00Z","extra":"ignored"}
		]`))
	})

	s := f.service("")
	res, err := s.Search(context.Background(), Query{Type: Mod})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Projects) != 3 {
		t.Fatalf("got %d projects, want 3", len(res.Projects))
	}

	// Verify one batch POST per source with exact IDs (CF Sodium was deduped out by merge).
	if f.count(mrTranslate) != 1 || f.count(cfTranslate) != 1 {
		t.Fatalf("translate request counts: mr=%d cf=%d, want 1 each", f.count(mrTranslate), f.count(cfTranslate))
	}
	mu.Lock()
	if mrContentCT != "application/json" || cfContentCT != "application/json" {
		t.Errorf("Content-Type: mr=%q cf=%q", mrContentCT, cfContentCT)
	}
	if len(mrBodies) != 1 || !slices.Equal(mrBodies[0].ProjectIDs, []string{"AANobbMI", "PtjYWJkn"}) {
		t.Errorf("modrinth request bodies = %+v", mrBodies)
	}
	if len(cfBodies) != 1 || !slices.Equal(cfBodies[0].ModIDs, []int64{238222}) {
		t.Errorf("curseforge request bodies = %+v", cfBodies)
	}
	mu.Unlock()

	byKey := map[string]Project{}
	for _, p := range res.Projects {
		byKey[string(p.Source)+":"+p.ID] = p
	}
	if got := byKey["modrinth:AANobbMI"].SummaryZH; got != "适用于 Minecraft 的高性能渲染引擎模组" {
		t.Errorf("Sodium SummaryZH = %q", got)
	}
	if p := byKey["modrinth:PtjYWJkn"]; p.SummaryZH != "" || p.Summary == "" {
		t.Errorf("Sodium Extra should keep original summary and empty SummaryZH: %+v", p)
	}
	if got := byKey["curseforge:238222"].SummaryZH; got != "查看物品与合成配方" {
		t.Errorf("JEI SummaryZH = %q", got)
	}

	// Second identical search hits cache for all IDs (including negative-cached PtjYWJkn): 0 new requests.
	res2, err := s.Search(context.Background(), Query{Type: Mod})
	if err != nil {
		t.Fatal(err)
	}
	if f.count(mrTranslate) != 1 || f.count(cfTranslate) != 1 {
		t.Fatalf("second search should use cache: mr=%d cf=%d", f.count(mrTranslate), f.count(cfTranslate))
	}
	for _, p := range res2.Projects {
		if p.ID == "AANobbMI" && p.SummaryZH != "适用于 Minecraft 的高性能渲染引擎模组" {
			t.Errorf("cached Sodium SummaryZH = %q", p.SummaryZH)
		}
		if p.ID == "238222" && p.SummaryZH != "查看物品与合成配方" {
			t.Errorf("cached JEI SummaryZH = %q", p.SummaryZH)
		}
		if p.ID == "PtjYWJkn" && p.SummaryZH != "" {
			t.Errorf("cached empty SummaryZH = %q", p.SummaryZH)
		}
	}

	// Partial cache hit: search returns one cached ID (AANobbMI) and one new ID (NEWMOD01).
	// Only NEWMOD01 must be requested.
	f.json(mrSearch, `{"hits":[
		{"project_id":"AANobbMI","project_type":"mod","slug":"sodium","author":"jellysquid3","title":"Sodium","description":"Original Sodium","downloads":100,"date_modified":"2026-12-08T17:00:43Z"},
		{"project_id":"NEWMOD01","project_type":"mod","slug":"new-mod","author":"dev","title":"New Mod","description":"Original New Mod","downloads":50,"date_modified":"2026-12-08T17:00:43Z"}
	],"offset":0,"limit":20,"total_hits":2}`)
	res3, err := s.Search(context.Background(), Query{Type: Mod, Source: Modrinth})
	if err != nil {
		t.Fatal(err)
	}
	if f.count(mrTranslate) != 2 {
		t.Fatalf("partial cache hit: mrTranslate count = %d, want 2", f.count(mrTranslate))
	}
	mu.Lock()
	lastMR := mrBodies[len(mrBodies)-1]
	mu.Unlock()
	if !slices.Equal(lastMR.ProjectIDs, []string{"NEWMOD01"}) {
		t.Errorf("partial cache hit requested %v, want [NEWMOD01]", lastMR.ProjectIDs)
	}
	if res3.Projects[0].SummaryZH != "适用于 Minecraft 的高性能渲染引擎模组" || res3.Projects[1].SummaryZH != "新模组的中文简介" {
		t.Errorf("partial cache hit summaries = %q, %q", res3.Projects[0].SummaryZH, res3.Projects[1].SummaryZH)
	}

	// A separate Service instance has its own cache (no package-level cache).
	s2 := f.service("")
	if _, err := s2.Search(context.Background(), Query{Type: Mod, Source: Modrinth}); err != nil {
		t.Fatal(err)
	}
	if f.count(mrTranslate) != 3 {
		t.Errorf("second Service instance did not make its own request: count = %d, want 3", f.count(mrTranslate))
	}
}

func TestSearchTranslateFailuresFallbackToOriginal(t *testing.T) {
	cases := []struct {
		name    string
		timeout time.Duration
		handler func(release <-chan struct{}) http.HandlerFunc
	}{
		{
			name: "http 404",
			handler: func(<-chan struct{}) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusNotFound)
				}
			},
		},
		{
			name: "http 500",
			handler: func(<-chan struct{}) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusInternalServerError)
				}
			},
		},
		{
			name: "invalid json",
			handler: func(<-chan struct{}) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.Write([]byte(`{broken`))
				}
			},
		},
		{
			name: "wrong json shape object",
			handler: func(<-chan struct{}) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.Write([]byte(`{"error":"bad format"}`))
				}
			},
		},
		{
			name: "json null",
			handler: func(<-chan struct{}) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.Write([]byte(`null`))
				}
			},
		},
		{
			name:    "timeout",
			timeout: 40 * time.Millisecond,
			handler: func(release <-chan struct{}) http.HandlerFunc {
				return func(w http.ResponseWriter, r *http.Request) {
					select {
					case <-release:
					case <-r.Context().Done():
					}
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := searchFake(t)
			release := make(chan struct{})
			t.Cleanup(func() { close(release) })
			h := tc.handler(release)
			f.handle(mrTranslate, h)
			f.handle(cfTranslate, h)

			s := f.service("")
			// A timed-out request can reach the server after Search returns.
			// Count attempts at the client before handing them to the transport.
			var mrCalls, cfCalls atomic.Int64
			baseRT := s.translator.http.Transport
			if baseRT == nil {
				baseRT = http.DefaultTransport
			}
			s.translator.http = &http.Client{
				Transport: roundTripFuncTest(func(req *http.Request) (*http.Response, error) {
					switch req.URL.Path {
					case mrTranslate:
						mrCalls.Add(1)
					case cfTranslate:
						cfCalls.Add(1)
					}
					return baseRT.RoundTrip(req)
				}),
			}

			const requestTimeout = 10 * time.Second
			s.translator.timeout = requestTimeout
			if tc.timeout > 0 {
				s.translator.timeout = tc.timeout
			}
			now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
			var clockMu sync.Mutex
			s.translator.now = func() time.Time {
				clockMu.Lock()
				defer clockMu.Unlock()
				return now
			}

			var (
				logMu sync.Mutex
				logs  []string
			)
			s.translator.logf = func(format string, args ...any) {
				logMu.Lock()
				logs = append(logs, format)
				logMu.Unlock()
			}

			start := time.Now()
			res, err := s.Search(context.Background(), Query{Type: Mod})
			elapsed := time.Since(start)
			s.translator.timeout = requestTimeout
			if err != nil {
				t.Fatalf("Search failed on translate error: %v", err)
			}
			if tc.timeout > 0 && elapsed > time.Second {
				t.Errorf("timeout took %v, expected prompt return", elapsed)
			}
			if len(res.Projects) != 3 {
				t.Fatalf("got %d projects, want 3", len(res.Projects))
			}
			for _, p := range res.Projects {
				if p.Summary == "" {
					t.Errorf("%s/%s lost original Summary", p.Source, p.ID)
				}
				if p.SummaryZH != "" {
					t.Errorf("%s/%s got unexpected SummaryZH = %q", p.Source, p.ID, p.SummaryZH)
				}
			}
			logMu.Lock()
			logCount := len(logs)
			logMu.Unlock()
			if logCount == 0 {
				t.Error("expected translation failure to be logged")
			}

			// Immediately after failure (within cooldown), a repeated Search skips
			// translation requests so searches do not stall repeatedly.
			mrBefore, cfBefore := mrCalls.Load(), cfCalls.Load()
			if mrBefore == 0 || cfBefore == 0 {
				t.Fatalf("missing initial translation attempts: mr=%d cf=%d", mrBefore, cfBefore)
			}
			if _, err := s.Search(context.Background(), Query{Type: Mod}); err != nil {
				t.Fatalf("cooldown Search failed: %v", err)
			}
			mrAfter, cfAfter := mrCalls.Load(), cfCalls.Load()
			if mrAfter != mrBefore || cfAfter != cfBefore {
				t.Errorf("cooldown did not skip requests: mr=%d->%d cf=%d->%d", mrBefore, mrAfter, cfBefore, cfAfter)
			}

			// Transient failures must not be cached: after cooldown expires and
			// the server recovers, the next Search fetches translations again.
			clockMu.Lock()
			now = now.Add(s.translator.cooldown + time.Second)
			clockMu.Unlock()
			f.json(mrTranslate, `[{"project_id":"AANobbMI","translated":"钠渲染引擎"}]`)
			f.json(cfTranslate, `[{"modid":238222,"translated":"物品管理器"}]`)
			res2, err := s.Search(context.Background(), Query{Type: Mod})
			if err != nil {
				t.Fatalf("recovery Search failed: %v", err)
			}
			foundMR, foundCF := false, false
			for _, p := range res2.Projects {
				if p.Source == Modrinth && p.ID == "AANobbMI" && p.SummaryZH == "钠渲染引擎" {
					foundMR = true
				}
				if p.Source == CurseForge && p.ID == "238222" && p.SummaryZH == "物品管理器" {
					foundCF = true
				}
			}
			if !foundMR || !foundCF {
				t.Errorf("recovery after %s failed: foundMR=%v foundCF=%v", tc.name, foundMR, foundCF)
			}
		})
	}
}

func TestSearchTranslateSingleSourceAndEmpty(t *testing.T) {
	f := searchFake(t)
	f.json(mrTranslate, `[{"project_id":"AANobbMI","translated":"钠"}]`)
	f.json(cfTranslate, `[{"modid":238222,"translated":"JEI 译文"}]`)

	s := f.service("")
	if _, err := s.Search(context.Background(), Query{Type: Mod, Source: Modrinth}); err != nil {
		t.Fatal(err)
	}
	if f.count(mrTranslate) != 1 || f.count(cfTranslate) != 0 {
		t.Errorf("Modrinth-only search: mr=%d cf=%d, want 1 and 0", f.count(mrTranslate), f.count(cfTranslate))
	}

	if _, err := s.Search(context.Background(), Query{Type: Mod, Source: CurseForge}); err != nil {
		t.Fatal(err)
	}
	if f.count(mrTranslate) != 1 || f.count(cfTranslate) != 1 {
		t.Errorf("CurseForge-only search: mr=%d cf=%d, want 1 and 1", f.count(mrTranslate), f.count(cfTranslate))
	}

	// Empty search result triggers 0 translate requests.
	f.json(mrSearch, `{"hits":[],"offset":0,"limit":20,"total_hits":0}`)
	sEmpty := f.service("")
	if _, err := sEmpty.Search(context.Background(), Query{Type: Mod, Source: Modrinth}); err != nil {
		t.Fatal(err)
	}
	if f.count(mrTranslate) != 1 || f.count(cfTranslate) != 1 {
		t.Errorf("empty search triggered translate requests: mr=%d cf=%d", f.count(mrTranslate), f.count(cfTranslate))
	}
}

func TestSearchTranslateConcurrent(t *testing.T) {
	f := searchFake(t)
	f.json(mrTranslate, `[{"project_id":"AANobbMI","translated":"钠渲染优化"}]`)
	f.json(cfTranslate, `[{"modid":238222,"translated":"查看物品与配方"}]`)

	s := f.service("")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			res, err := s.Search(context.Background(), Query{Type: Mod})
			if err != nil {
				t.Errorf("concurrent Search: %v", err)
				return
			}
			for _, p := range res.Projects {
				if p.Source == Modrinth && p.ID == "AANobbMI" && p.SummaryZH != "钠渲染优化" {
					t.Errorf("concurrent Sodium SummaryZH = %q", p.SummaryZH)
				}
				if p.Source == CurseForge && p.ID == "238222" && p.SummaryZH != "查看物品与配方" {
					t.Errorf("concurrent JEI SummaryZH = %q", p.SummaryZH)
				}
			}
		})
	}
	wg.Wait()
}

func TestProjectSummaryZHJSON(t *testing.T) {
	noZH := Project{Source: Modrinth, ID: "AANobbMI", Summary: "Original"}
	raw, err := json.Marshal(noZH)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "summaryZh") {
		t.Errorf("empty SummaryZH should be omitted, got %s", raw)
	}

	withZH := Project{Source: Modrinth, ID: "AANobbMI", Summary: "Original", SummaryZH: "中文简介"}
	raw, err = json.Marshal(withZH)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"summaryZh":"中文简介"`) {
		t.Errorf("expected summaryZh in JSON, got %s", raw)
	}
	var roundTrip Project
	if err := json.Unmarshal(raw, &roundTrip); err != nil {
		t.Fatal(err)
	}
	if roundTrip.SummaryZH != "中文简介" {
		t.Errorf("round-trip SummaryZH = %q", roundTrip.SummaryZH)
	}
}

func TestTranslateDoesNotOverrideClientUserAgent(t *testing.T) {
	f := searchFake(t)
	var gotUA string
	f.handle(mrTranslate, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		gotUA = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[]`))
	})
	s := f.service("")
	baseRT := s.modrinth.http.Transport
	s.translator.http = &http.Client{
		Transport: roundTripFuncTest(func(req *http.Request) (*http.Response, error) {
			req.Header.Set("User-Agent", "MineGo/0.1.0-test")
			if baseRT == nil {
				return http.DefaultTransport.RoundTrip(req)
			}
			return baseRT.RoundTrip(req)
		}),
	}
	if _, err := s.Search(context.Background(), Query{Type: Mod, Source: Modrinth}); err != nil {
		t.Fatal(err)
	}
	if gotUA != "MineGo/0.1.0-test" {
		t.Errorf("User-Agent = %q, want MineGo/0.1.0-test", gotUA)
	}
}

type roundTripFuncTest func(*http.Request) (*http.Response, error)

func (f roundTripFuncTest) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSearchTranslateEmptyCacheExpires(t *testing.T) {
	f := searchFake(t)
	var (
		mu       sync.Mutex
		mrBodies []mrTranslateRequest
		respBody = `[{"project_id":"AANobbMI","translated":"钠渲染引擎"}]`
	)
	f.handle(mrTranslate, func(w http.ResponseWriter, r *http.Request) {
		var req mrTranslateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		mrBodies = append(mrBodies, req)
		body := respBody
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(body))
	})

	s := f.service("")
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	s.translator.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	// First search: AANobbMI translated, PtjYWJkn missing (cached with emptyTTL).
	res1, err := s.Search(context.Background(), Query{Type: Mod, Source: Modrinth})
	if err != nil {
		t.Fatal(err)
	}
	if res1.Projects[0].SummaryZH != "钠渲染引擎" || res1.Projects[1].SummaryZH != "" {
		t.Fatalf("first search summaries = %q, %q", res1.Projects[0].SummaryZH, res1.Projects[1].SummaryZH)
	}

	// Before emptyTTL expires: 0 requests.
	clockMu.Lock()
	now = now.Add(s.translator.emptyTTL - time.Second)
	clockMu.Unlock()
	if _, err := s.Search(context.Background(), Query{Type: Mod, Source: Modrinth}); err != nil {
		t.Fatal(err)
	}
	if f.count(mrTranslate) != 1 {
		t.Fatalf("before emptyTTL expiry: count = %d, want 1", f.count(mrTranslate))
	}

	// After emptyTTL expires: only PtjYWJkn is re-requested; AANobbMI stays cached.
	mu.Lock()
	respBody = `[{"project_id":"PtjYWJkn","translated":"钠的扩展功能模组"}]`
	mu.Unlock()
	clockMu.Lock()
	now = now.Add(2 * time.Second)
	clockMu.Unlock()

	res3, err := s.Search(context.Background(), Query{Type: Mod, Source: Modrinth})
	if err != nil {
		t.Fatal(err)
	}
	if f.count(mrTranslate) != 2 {
		t.Fatalf("after emptyTTL expiry: count = %d, want 2", f.count(mrTranslate))
	}
	mu.Lock()
	lastReq := mrBodies[len(mrBodies)-1]
	mu.Unlock()
	if !slices.Equal(lastReq.ProjectIDs, []string{"PtjYWJkn"}) {
		t.Errorf("re-requested IDs = %v, want [PtjYWJkn]", lastReq.ProjectIDs)
	}
	if res3.Projects[0].SummaryZH != "钠渲染引擎" || res3.Projects[1].SummaryZH != "钠的扩展功能模组" {
		t.Errorf("after expiry summaries = %q, %q", res3.Projects[0].SummaryZH, res3.Projects[1].SummaryZH)
	}
}

func TestDeriveTranslateBase(t *testing.T) {
	cases := []struct {
		name    string
		mrBases []string
		cfBase  string
		want    string
	}{
		{
			name:    "default MCIM",
			mrBases: []string{ModrinthMCIMAPI, ModrinthOfficialAPI},
			cfBase:  CurseForgeMCIMAPI,
			want:    TranslateMCIMAPI,
		},
		{
			name:    "local httptest MCIM",
			mrBases: []string{"http://127.0.0.1:12345/modrinth/v2"},
			cfBase:  "http://127.0.0.1:12345/curseforge/v1",
			want:    "http://127.0.0.1:12345/translate",
		},
		{
			name:    "official non-MCIM disables translation by default",
			mrBases: []string{ModrinthOfficialAPI},
			cfBase:  "https://api.curseforge.com/v1",
			want:    "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := deriveTranslateBase(tc.mrBases, tc.cfBase); got != tc.want {
				t.Errorf("deriveTranslateBase(%v, %q) = %q, want %q", tc.mrBases, tc.cfBase, got, tc.want)
			}
		})
	}

	// Verify a Service configured with non-MCIM roots sends 0 translate requests.
	f := newFake(t)
	f.file("/v2/search", "modrinth-search.json")
	s, err := New(Config{
		HTTP:          f.srv.Client(),
		ModrinthAPI:   []string{f.srv.URL + "/v2"},
		CurseForgeAPI: f.srv.URL + "/v1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Search(context.Background(), Query{Type: Mod, Source: Modrinth}); err != nil {
		t.Fatal(err)
	}
	if f.count(mrTranslate) != 0 || f.count(cfTranslate) != 0 {
		t.Errorf("non-MCIM roots sent translate requests: mr=%d cf=%d", f.count(mrTranslate), f.count(cfTranslate))
	}
}

func TestSearchTranslateCanceledParentDoesNotTriggerCooldown(t *testing.T) {
	f := searchFake(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })

	entered := make(chan Source, 2)
	block := func(src Source) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			entered <- src
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
	}
	f.handle(mrTranslate, block(Modrinth))
	f.handle(cfTranslate, block(CurseForge))

	s := f.service("")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		<-entered
		<-entered
		cancel()
	}()

	res1, err := s.Search(ctx, Query{Type: Mod})
	if err != nil {
		t.Fatalf("canceled-during-translate Search returned error: %v", err)
	}
	if len(res1.Projects) != 3 {
		t.Fatalf("got %d projects, want 3", len(res1.Projects))
	}

	// Next search with a fresh context must NOT be cooled down.
	f.json(mrTranslate, `[{"project_id":"AANobbMI","translated":"钠渲染引擎"}]`)
	f.json(cfTranslate, `[{"modid":238222,"translated":"物品管理器"}]`)
	res2, err := s.Search(context.Background(), Query{Type: Mod})
	if err != nil {
		t.Fatalf("follow-up Search failed: %v", err)
	}
	if f.count(mrTranslate) != 2 || f.count(cfTranslate) != 2 {
		t.Fatalf("expected immediate retry without cooldown: mr=%d cf=%d", f.count(mrTranslate), f.count(cfTranslate))
	}
	foundMR, foundCF := false, false
	for _, p := range res2.Projects {
		if p.Source == Modrinth && p.ID == "AANobbMI" && p.SummaryZH == "钠渲染引擎" {
			foundMR = true
		}
		if p.Source == CurseForge && p.ID == "238222" && p.SummaryZH == "物品管理器" {
			foundCF = true
		}
	}
	if !foundMR || !foundCF {
		t.Errorf("follow-up search missed translations: foundMR=%v foundCF=%v", foundMR, foundCF)
	}
}
