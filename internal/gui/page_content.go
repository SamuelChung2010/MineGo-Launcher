package gui

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/SamuelChung2010/MineGo/core"
	"github.com/SamuelChung2010/MineGo/core/content"
	"github.com/SamuelChung2010/MineGo/core/modloader"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	_ "golang.org/x/image/webp" // register WebP decoder for ui.DecodeBitmapScaled / ui.DecodeImage (Modrinth/CurseForge icons)
)

const maxIconCacheEntries = 400

type iconLoadState int

const (
	iconIdle iconLoadState = iota
	iconLoading
	iconLoaded
	iconFailed
)

type iconCacheEntry struct {
	src   *ui.Signal[ui.ImageSource]
	state iconLoadState
}

type projectIdentity struct {
	Source content.Source
	ID     string
}

// contentDedupFilter deduplicates paged search results across pages:
//   - A project already shown (same Source and ID) is dropped.
//   - A project sharing any content.DedupKeys key with an already-shown project
//     from a DIFFERENT source is dropped.
//   - Two projects from the same source with distinct IDs are both kept, even
//     if they share a DedupKey.
//   - Dropped projects are not recorded.
type contentDedupFilter struct {
	seenIDs  map[projectIdentity]bool
	keyOwner map[string]content.Source
}

func (f *contentDedupFilter) reset() {
	f.seenIDs = make(map[projectIdentity]bool)
	f.keyOwner = make(map[string]content.Source)
}

func (f *contentDedupFilter) filter(in []content.Project) []content.Project {
	if f.seenIDs == nil {
		f.reset()
	}
	out := make([]content.Project, 0, len(in))
	for _, p := range in {
		id := projectIdentity{Source: p.Source, ID: p.ID}
		if f.seenIDs[id] {
			continue
		}
		keys := content.DedupKeys(p)
		dupOther := false
		for _, k := range keys {
			if owner, ok := f.keyOwner[k]; ok && owner != p.Source {
				dupOther = true
				break
			}
		}
		if dupOther {
			continue
		}
		f.seenIDs[id] = true
		for _, k := range keys {
			f.keyOwner[k] = p.Source
		}
		out = append(out, p)
	}
	return out
}

type contentPageState struct {
	projectType content.ProjectType

	// Search form signals.
	queryText        *ui.Signal[string]
	queryGameVersion *ui.Signal[string]
	queryLoader      *ui.Signal[modloader.Kind]
	querySource      *ui.Signal[content.Source]
	queryCategory    *ui.Signal[string]
	querySort        *ui.Signal[content.Sort]

	// Categories tree.
	categories *ui.Signal[[]content.Category]

	// Search & paging signals.
	loading       *ui.Signal[bool]
	loadingMore   *ui.Signal[bool]
	searchErr     *ui.Signal[string]
	loadMoreErr   *ui.Signal[string]
	projects      *ui.Signal[[]content.Project]
	total         *ui.Signal[int]
	hasMore       *ui.Signal[bool]
	failedSources *ui.Signal[[]content.SourceError]

	// Paging, dedup & cancellation state.
	mu                sync.Mutex
	initialized       bool
	categoriesLoaded  bool
	categoriesLoading bool
	searchSeq         uint64
	searchCancel      context.CancelFunc
	pageLimit         int
	activeQuery       content.Query
	nextOffset        int
	dedup             contentDedupFilter

	// Detail view state.
	selectedProject      *ui.Signal[*content.Project]
	filesLoading         *ui.Signal[bool]
	filesErr             *ui.Signal[string]
	files                *ui.Signal[[]content.File]
	filesMu              sync.Mutex
	filesSeq             uint64
	filesCancel          context.CancelFunc
	targetInstanceID     *ui.Signal[string]
	targetWorld          *ui.Signal[string]
	worlds               *ui.Signal[[]string]
	worldsLoading        *ui.Signal[bool]
	worldsErr            *ui.Signal[string]
	worldsMu             sync.Mutex
	worldsSeq            uint64
	worldsCancel         context.CancelFunc
	withDependencies     *ui.Signal[bool]
	modpackInstanceName  *ui.Signal[string]
	detailNotice         *ui.Signal[string]
	importNotice         *ui.Signal[string]
	pendingConfirmFile   *ui.Signal[*content.File]
	pendingConfirmReason *ui.Signal[string]
}

func newContentPageState(t content.ProjectType) *contentPageState {
	return &contentPageState{
		projectType: t,

		queryText:        ui.NewSignal(""),
		queryGameVersion: ui.NewSignal(""),
		queryLoader:      ui.NewSignal(modloader.Vanilla),
		querySource:      ui.NewSignal(content.AllSources),
		queryCategory:    ui.NewSignal(""),
		querySort:        ui.NewSignal(content.SortRelevance),

		categories: ui.NewSignalFunc([]content.Category(nil), nil),

		loading:       ui.NewSignal(false),
		loadingMore:   ui.NewSignal(false),
		searchErr:     ui.NewSignal(""),
		loadMoreErr:   ui.NewSignal(""),
		projects:      ui.NewSignalFunc([]content.Project(nil), nil),
		total:         ui.NewSignal(0),
		hasMore:       ui.NewSignal(false),
		failedSources: ui.NewSignalFunc([]content.SourceError(nil), nil),

		pageLimit: content.DefaultLimit,

		selectedProject:      ui.NewSignalFunc[*content.Project](nil, nil),
		filesLoading:         ui.NewSignal(false),
		filesErr:             ui.NewSignal(""),
		files:                ui.NewSignalFunc([]content.File(nil), nil),
		targetInstanceID:     ui.NewSignal(""),
		targetWorld:          ui.NewSignal(""),
		worlds:               ui.NewSignalFunc([]string(nil), slices.Equal),
		worldsLoading:        ui.NewSignal(false),
		worldsErr:            ui.NewSignal(""),
		withDependencies:     ui.NewSignal(true),
		modpackInstanceName:  ui.NewSignal(""),
		detailNotice:         ui.NewSignal(""),
		importNotice:         ui.NewSignal(""),
		pendingConfirmFile:   ui.NewSignalFunc[*content.File](nil, nil),
		pendingConfirmReason: ui.NewSignal(""),
	}
}

func downloadTabProjectType(tab string) (content.ProjectType, bool) {
	switch tab {
	case DownloadTabMod:
		return content.Mod, true
	case DownloadTabModpack:
		return content.Modpack, true
	case DownloadTabDatapack:
		return content.Datapack, true
	case DownloadTabResourcePack:
		return content.ResourcePack, true
	case DownloadTabMap:
		return content.Map, true
	case DownloadTabShader:
		return content.Shader, true
	default:
		return "", false
	}
}

func (m *Model) now() time.Time {
	if m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

func (m *Model) contentState(t content.ProjectType) *contentPageState {
	return m.contentPages[t]
}

// ensureContentPageLoaded loads the category tree and triggers the initial
// default (popular) search the first time a community tab is opened.
func (m *Model) ensureContentPageLoaded(t content.ProjectType) {
	st := m.contentState(t)
	if st == nil {
		return
	}
	st.mu.Lock()
	needCats := !st.categoriesLoaded && !st.categoriesLoading
	needInit := !st.initialized
	if needInit {
		st.initialized = true
	}
	st.mu.Unlock()

	if needCats {
		m.fetchContentCategories(t)
	}
	if needInit {
		m.searchContent(t)
	}
}

func (m *Model) fetchContentCategories(t content.ProjectType) {
	st := m.contentState(t)
	if st == nil || m.api == nil {
		return
	}
	st.mu.Lock()
	if st.categoriesLoaded || st.categoriesLoading {
		st.mu.Unlock()
		return
	}
	st.categoriesLoading = true
	st.mu.Unlock()

	ctx := m.baseContext()
	post := m.getPost()
	if post == nil {
		cats, err := m.api.ContentCategories(ctx, t)
		st.mu.Lock()
		st.categoriesLoading = false
		if err == nil {
			st.categoriesLoaded = true
		}
		st.mu.Unlock()
		if err == nil {
			st.categories.Set(cats)
		}
		return
	}

	go func(api core.API) {
		cats, err := api.ContentCategories(ctx, t)
		if ctx.Err() != nil {
			st.mu.Lock()
			st.categoriesLoading = false
			st.mu.Unlock()
			return
		}
		post(func() {
			st.mu.Lock()
			st.categoriesLoading = false
			if err == nil {
				st.categoriesLoaded = true
			}
			st.mu.Unlock()
			if err == nil {
				st.categories.Set(cats)
			}
		})
	}(m.api)
}

func (st *contentPageState) beginSearch(parent context.Context) (uint64, context.Context, context.CancelFunc) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.searchSeq++
	if st.searchCancel != nil {
		st.searchCancel()
	}
	ctx, cancel := context.WithCancel(parent)
	st.searchCancel = cancel
	return st.searchSeq, ctx, cancel
}

func (st *contentPageState) isStaleSearch(seq uint64) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return seq != st.searchSeq
}

func (st *contentPageState) effectiveLimit() int {
	st.mu.Lock()
	lim := st.pageLimit
	st.mu.Unlock()
	if lim <= 0 {
		return content.DefaultLimit
	}
	return lim
}

func (m *Model) buildContentQuery(t content.ProjectType, st *contentPageState) content.Query {
	q := content.Query{
		Type:        t,
		Text:        strings.TrimSpace(st.queryText.Peek()),
		GameVersion: strings.TrimSpace(st.queryGameVersion.Peek()),
		Source:      st.querySource.Peek(),
		Category:    st.queryCategory.Peek(),
		Sort:        st.querySort.Peek(),
		Offset:      0,
		Limit:       st.effectiveLimit(),
	}
	if t == content.Map {
		q.Source = content.CurseForge
	}
	if t == content.Mod {
		q.Loader = st.queryLoader.Peek()
		if q.Loader == modloader.Cleanroom {
			q.GameVersion, q.Loader = "1.12.2", modloader.Forge
		}
	}
	return q
}

func (m *Model) searchContent(t content.ProjectType) {
	st := m.contentState(t)
	if st == nil {
		return
	}
	if !st.categoriesLoaded {
		m.fetchContentCategories(t)
	}
	if t == content.Mod && st.queryLoader.Peek() == modloader.Cleanroom {
		st.queryGameVersion.Set("1.12.2")
	}
	seq, reqCtx, cancel := st.beginSearch(m.baseContext())
	q := m.buildContentQuery(t, st)

	st.mu.Lock()
	st.initialized = true
	st.activeQuery = q
	st.nextOffset = 0
	st.dedup.reset()
	st.mu.Unlock()

	st.loading.Set(true)
	st.loadingMore.Set(false)
	st.searchErr.Set("")
	st.loadMoreErr.Set("")
	st.failedSources.Set(nil)

	if m.api == nil {
		cancel()
		st.loading.Set(false)
		st.projects.Set(nil)
		st.total.Set(0)
		st.hasMore.Set(false)
		return
	}

	applyFirstPage := func(res *content.SearchResult, err error) {
		if st.isStaleSearch(seq) {
			return
		}
		st.loading.Set(false)
		if err != nil {
			st.searchErr.Set(describeVersionsError(err))
			st.projects.Set(nil)
			st.total.Set(0)
			st.hasMore.Set(false)
			st.failedSources.Set(nil)
			return
		}
		st.mu.Lock()
		st.dedup.reset()
		kept := st.dedup.filter(res.Projects)
		st.nextOffset = q.Limit
		st.mu.Unlock()

		st.searchErr.Set("")
		st.projects.Set(kept)
		st.total.Set(res.Total)
		st.hasMore.Set(res.HasMore)
		st.failedSources.Set(slices.Clone(res.Failed))
	}

	post := m.getPost()
	if post == nil {
		defer cancel()
		res, err := m.api.SearchContent(reqCtx, q)
		applyFirstPage(res, err)
		return
	}

	go func(api core.API, query content.Query, s uint64, ctx context.Context) {
		defer cancel()
		res, err := api.SearchContent(ctx, query)
		if ctx.Err() != nil || st.isStaleSearch(s) {
			return
		}
		post(func() {
			applyFirstPage(res, err)
		})
	}(m.api, q, seq, reqCtx)
}

func (m *Model) resetContentSearch(t content.ProjectType) {
	st := m.contentState(t)
	if st == nil {
		return
	}
	st.queryText.Set("")
	st.queryGameVersion.Set("")
	st.queryLoader.Set(modloader.Vanilla)
	st.querySource.Set(content.AllSources)
	st.queryCategory.Set("")
	st.querySort.Set(content.SortRelevance)
	m.searchContent(t)
}

func (m *Model) loadMoreContent(t content.ProjectType) {
	st := m.contentState(t)
	if st == nil || m.api == nil {
		return
	}
	if st.loading.Peek() || st.loadingMore.Peek() || !st.hasMore.Peek() {
		return
	}

	st.mu.Lock()
	seq := st.searchSeq
	q := st.activeQuery
	q.Offset = st.nextOffset
	if q.Limit <= 0 {
		q.Limit = content.DefaultLimit
	}
	st.mu.Unlock()

	st.loadingMore.Set(true)
	st.loadMoreErr.Set("")

	applyNextPage := func(res *content.SearchResult, err error) {
		if st.isStaleSearch(seq) {
			return
		}
		st.loadingMore.Set(false)
		if err != nil {
			st.loadMoreErr.Set(describeVersionsError(err))
			return
		}
		st.mu.Lock()
		kept := st.dedup.filter(res.Projects)
		st.nextOffset += q.Limit
		st.mu.Unlock()

		cur := st.projects.Peek()
		next := make([]content.Project, len(cur)+len(kept))
		copy(next, cur)
		copy(next[len(cur):], kept)

		st.projects.Set(next)
		st.total.Set(res.Total)
		st.hasMore.Set(res.HasMore)
		if len(res.Failed) > 0 {
			st.failedSources.Set(slices.Clone(res.Failed))
		}
	}

	reqCtx, cancel := context.WithCancel(m.baseContext())
	post := m.getPost()
	if post == nil {
		defer cancel()
		res, err := m.api.SearchContent(reqCtx, q)
		applyNextPage(res, err)
		return
	}

	go func(api core.API, query content.Query, s uint64, ctx context.Context) {
		defer cancel()
		res, err := api.SearchContent(ctx, query)
		if ctx.Err() != nil || st.isStaleSearch(s) {
			return
		}
		post(func() {
			applyNextPage(res, err)
		})
	}(m.api, q, seq, reqCtx)
}

// projectIconSignal returns the reactive ImageSource for url, starting an
// asynchronous fetch through core.API.Image if needed. Never writes an existing
// signal synchronously so it is safe to call inside view/row builders.
func (m *Model) projectIconSignal(url string) *ui.Signal[ui.ImageSource] {
	if url == "" || m.api == nil {
		return nil
	}
	m.iconMu.Lock()
	entry, ok := m.iconCache[url]
	if !ok {
		if len(m.iconOrder) >= maxIconCacheEntries {
			evict := m.iconOrder[0]
			m.iconOrder = m.iconOrder[1:]
			delete(m.iconCache, evict)
		}
		entry = &iconCacheEntry{
			src:   ui.NewSignalFunc[ui.ImageSource](nil, nil),
			state: iconIdle,
		}
		m.iconCache[url] = entry
		m.iconOrder = append(m.iconOrder, url)
	}
	shouldFetch := entry.state == iconIdle
	if shouldFetch {
		entry.state = iconLoading
	}
	m.iconMu.Unlock()

	if shouldFetch {
		post := m.getPost()
		if post != nil {
			ctx := m.baseContext()
			go func(api core.API, iconURL string, ent *iconCacheEntry) {
				select {
				case m.iconSem <- struct{}{}:
				case <-ctx.Done():
					m.iconMu.Lock()
					if ent.state == iconLoading {
						ent.state = iconIdle
					}
					m.iconMu.Unlock()
					return
				}
				defer func() { <-m.iconSem }()

				data, err := api.Image(ctx, iconURL)
				if ctx.Err() != nil {
					m.iconMu.Lock()
					if ent.state == iconLoading {
						ent.state = iconIdle
					}
					m.iconMu.Unlock()
					return
				}
				var decoded ui.ImageSource
				if err == nil && len(data) > 0 {
					if bmp, decErr := ui.DecodeBitmapScaled(data, 128); decErr == nil {
						decoded = bmp
					} else if img, imgErr := ui.DecodeImage(data); imgErr == nil {
						decoded = img
					} else {
						err = decErr
					}
				}
				if err != nil || decoded == nil {
					m.iconMu.Lock()
					ent.state = iconFailed
					m.iconMu.Unlock()
					return
				}
				m.iconMu.Lock()
				ent.state = iconLoaded
				m.iconMu.Unlock()
				post(func() {
					ent.src.Set(decoded)
				})
			}(m.api, url, entry)
		} else {
			m.iconMu.Lock()
			entry.state = iconIdle
			m.iconMu.Unlock()
		}
	}
	return entry.src
}

func (m *Model) projectIconView(t content.ProjectType, iconURL string, detail bool) {
	frameStyle := contentIconFrameStyle
	iconSize := float32(sp24)
	if detail {
		frameStyle = contentDetailIconFrameStyle
		iconSize = iconMedium
	}
	iconSig := m.projectIconSignal(iconURL)

	ui.Box().Style(frameStyle).Children(func() {
		if iconSig == nil {
			ui.Icon(projectTypeIcon(t)).Style(s.Width(iconSize), s.Height(iconSize), mutedStyle)
			return
		}
		ui.Show(func() bool { return iconSig.Get() != nil }, func() {
			ui.Image(iconSig).Fit(ui.Cover).Style(s.Width(s.Fill), s.Height(s.Fill))
		}, func() {
			ui.Icon(projectTypeIcon(t)).Style(s.Width(iconSize), s.Height(iconSize), mutedStyle)
		})
	})
}

func (m *Model) communityPage(t content.ProjectType, list *ui.ScrollState) {
	st := m.contentState(t)
	if st == nil {
		return
	}
	ui.DynamicOn(func() string {
		p := st.selectedProject.Get()
		if p == nil {
			return ""
		}
		return string(p.Source) + "/" + p.ID
	}, func(key string) {
		if key != "" {
			if p := st.selectedProject.Peek(); p != nil {
				pageScroll(nil, func() { m.contentDetailPage(t, *p) })
				return
			}
		}
		pageScroll(list, func() { m.contentListPage(t) })
	})
}

func (m *Model) contentListPage(t content.ProjectType) {
	st := m.contentState(t)

	versionSuggestions := ui.NewMemoFunc(func() []string {
		avail := m.availableVersions.Get()
		out := make([]string, 0, len(avail))
		for _, v := range avail {
			if v.Type == "release" {
				out = append(out, v.ID)
			}
		}
		if len(out) == 0 {
			return []string{"1.21.4", "1.21.1", "1.20.1", "1.19.4", "1.12.2"}
		}
		return out
	}, slices.Equal)

	categoryMap := ui.NewMemoFunc(func() map[string]string {
		cats := st.categories.Get()
		mp := make(map[string]string, len(cats))
		for _, c := range cats {
			mp[c.ID] = c.Name
		}
		return mp
	}, nil)

	// Header.
	ui.Row().Style(pageHeaderRowStyle).Children(func() {
		ui.Text(t.Name()).Style(pageTitleStyle)
		ui.Spacer()
		if t == content.Modpack && m.modpackInstallEnabled {
			button("从本地文件导入").Label("从本地文件导入整合包").OnClick(func() { m.importLocalModpack(t) })
		}
		ui.Text(func() string {
			if st.loading.Get() {
				return "搜索中…"
			}
			tot := st.total.Get()
			shown := len(st.projects.Get())
			if shown == 0 {
				return ""
			}
			if tot > shown {
				return fmt.Sprintf("已显示 %d 项，共约 %d 项", shown, tot)
			}
			return fmt.Sprintf("共 %d 项", shown)
		}).Style(captionStyle)
	})

	ui.Show(func() bool { return st.importNotice.Get() != "" }, func() {
		ui.Row().Style(errorBannerStyle).Children(func() {
			ui.Text(st.importNotice).Style(errorTextStyle)
		})
	})

	// Search form card.
	ui.Column().Style(cardStyle).Children(func() {
		// Row 1: Name + Game Version (editable + dropdown).
		ui.Row().Style(s.Width(s.Fill), s.Gap(sp8), s.Wrap(true), s.Align(s.End)).Children(func() {
			ui.Column().Style(contentFieldStyle, s.Grow(2), s.MinWidth(searchMinWidth)).Children(func() {
				ui.SearchField(st.queryText).
					Placeholder("搜索名称或作者").
					OnSubmit(func() { m.searchContent(t) }).
					Label("搜索名称").Style(searchStyle)
			})

			ui.Column().Style(contentFieldStyle, s.Grow(1), s.MinWidth(fieldMinWidth)).Children(func() {
				ui.Row().Style(contentVersionRowStyle).Children(func() {
					ui.Autocomplete(st.queryGameVersion, versionSuggestions).
						Placeholder("游戏版本").
						OnSubmit(func() { m.searchContent(t) }).
						Label("筛选游戏版本").Style(flexStyle, searchStyle)

					verSel := ui.SelectBase(st.queryGameVersion)
					verSel.Trigger.Label("选择游戏版本").Style(contentVersionDropBtnStyle).Children(func() {
						ui.Text("▾").Style(mutedStyle)
					})
					verSel.Popup(func(panel ui.Element) {
						panel.Style(selectPopupStyle)
						ui.ScrollView().Style(contentSelectPopupScrollStyle).Children(func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(sp4)).Children(func() {
								verSel.Item("").Label("全部版本").Style(selectItemStyle).Children(func() {
									ui.Text(func() string {
										if st.queryGameVersion.Get() == "" {
											return "✓"
										}
										return ""
									}).Style(s.Width(optionMarkWidth), s.NoShrink(true))
									ui.Text("全部版本")
								})
								for _, v := range versionSuggestions.Peek() {
									ver := v
									verSel.Item(ver).Label(ver).Style(selectItemStyle).Children(func() {
										ui.Text(func() string {
											if st.queryGameVersion.Get() == ver {
												return "✓"
											}
											return ""
										}).Style(s.Width(optionMarkWidth), s.NoShrink(true))
										ui.Text(ver)
									})
								}
							})
						})
					})
				})
			})
			ui.Row().Style(s.Gap(sp4), s.Align(s.Center)).Children(func() {
				primary("搜索").Style(s.MinHeight(searchHeight), s.Padding(sp8, sp16)).OnClick(func() { m.searchContent(t) })
				ghost("重置条件").Style(s.MinHeight(searchHeight), mutedStyle).OnClick(func() { m.resetContentSearch(t) })
			})
		})

		// Row 2: Source + Category + Sort + (Mod only) Loader.
		ui.Row().Style(s.Width(s.Fill), s.Gap(sp12), s.Wrap(true), s.Align(s.End)).Children(func() {
			// Source select.
			ui.Column().Style(contentFieldStyle, s.Grow(1)).Children(func() {
				ui.Text("来源").Style(contentFieldLabelStyle)
				if t == content.Map {
					ui.Text(content.CurseForge.Name()).Style(filterStyle)
					return
				}
				srcSel := ui.SelectBase(st.querySource)
				srcSel.Trigger.Label("来源").Style(filterStyle).Children(func() {
					ui.Text(func() string { return st.querySource.Get().Name() }).Style(s.SingleLine(true))
					ui.Text("▾").Style(mutedStyle, s.NoShrink(true))
				})
				srcSel.Popup(func(panel ui.Element) {
					panel.Style(selectPopupStyle)
					opts := []content.Source{content.AllSources, content.Modrinth, content.CurseForge}
					for _, src := range opts {
						val := src
						name := val.Name()
						srcSel.Item(val).Label(name).Style(selectItemStyle).Children(func() {
							ui.Text(func() string {
								if st.querySource.Get() == val {
									return "✓"
								}
								return ""
							}).Style(s.Width(optionMarkWidth), s.NoShrink(true))
							ui.Text(name)
						})
					}
				})
			})

			// Two-level category select.
			ui.Column().Style(contentFieldStyle, s.Grow(1), s.MinWidth(categoryMinWidth)).Children(func() {
				ui.Text("分类").Style(contentFieldLabelStyle)
				catSel := ui.SelectBase(st.queryCategory)
				catSel.Trigger.Label("分类").Style(filterStyle).Children(func() {
					ui.Text(func() string {
						id := st.queryCategory.Get()
						if id == "" {
							return "全部"
						}
						if name, ok := categoryMap.Get()[id]; ok {
							return name
						}
						return id
					}).Style(s.SingleLine(true))
					ui.Text("▾").Style(mutedStyle, s.NoShrink(true))
				})
				catSel.Popup(func(panel ui.Element) {
					panel.Style(selectPopupStyle)
					ui.ScrollView().Style(contentSelectPopupScrollStyle).Children(func() {
						ui.Column().Style(s.Width(s.Fill), s.Gap(sp4)).Children(func() {
							catSel.Item("").Label("全部分类").Style(selectItemStyle).Children(func() {
								ui.Text(func() string {
									if st.queryCategory.Get() == "" {
										return "✓"
									}
									return ""
								}).Style(s.Width(optionMarkWidth), s.NoShrink(true))
								ui.Text("全部")
							})
							for _, c := range st.categories.Peek() {
								cat := c
								itemStyle := selectItemStyle
								display := cat.Name
								if cat.Parent != "" {
									itemStyle = contentCategoryChildItemStyle
									display = "└ " + cat.Name
								}
								catSel.Item(cat.ID).Label(cat.Name).Style(itemStyle).Children(func() {
									ui.Text(func() string {
										if st.queryCategory.Get() == cat.ID {
											return "✓"
										}
										return ""
									}).Style(s.Width(optionMarkWidth), s.NoShrink(true))
									if cat.Parent == "" {
										ui.Text(display).Style(strongStyle)
									} else {
										ui.Text(display)
									}
								})
							}
						})
					})
				})
			})

			// Sort select.
			ui.Column().Style(contentFieldStyle, s.Grow(1)).Children(func() {
				ui.Text("排序").Style(contentFieldLabelStyle)
				sortSel := ui.SelectBase(st.querySort)
				sortSel.Trigger.Label("排序").Style(filterStyle).Children(func() {
					ui.Text(func() string { return contentSortName(st.querySort.Get()) }).Style(s.SingleLine(true))
					ui.Text("▾").Style(mutedStyle, s.NoShrink(true))
				})
				sortSel.Popup(func(panel ui.Element) {
					panel.Style(selectPopupStyle)
					sorts := []content.Sort{content.SortRelevance, content.SortDownloads, content.SortUpdated, content.SortNewest}
					for _, so := range sorts {
						val := so
						name := contentSortName(val)
						sortSel.Item(val).Label(name).Style(selectItemStyle).Children(func() {
							ui.Text(func() string {
								if st.querySort.Get() == val {
									return "✓"
								}
								return ""
							}).Style(s.Width(optionMarkWidth), s.NoShrink(true))
							ui.Text(name)
						})
					}
				})
			})

			// Loader select: Mod page only.
			if t == content.Mod {
				ui.Column().Style(contentFieldStyle, s.Grow(1)).Children(func() {
					ui.Text("加载器").Style(contentFieldLabelStyle)
					ldrSel := ui.SelectBase(st.queryLoader)
					ldrSel.Trigger.Label("加载器").Style(filterStyle).Children(func() {
						ui.Text(func() string {
							k := st.queryLoader.Get()
							if k == modloader.Vanilla {
								return "全部"
							}
							if k == modloader.Cleanroom {
								return "Cleanroom (1.12.2)"
							}
							return k.Name()
						}).Style(s.SingleLine(true))
						ui.Text("▾").Style(mutedStyle, s.NoShrink(true))
					})
					ldrSel.Popup(func(panel ui.Element) {
						panel.Style(selectPopupStyle)
						ldrSel.Item(modloader.Vanilla).Label("全部加载器").Style(selectItemStyle).Children(func() {
							ui.Text(func() string {
								if st.queryLoader.Get() == modloader.Vanilla {
									return "✓"
								}
								return ""
							}).Style(s.Width(optionMarkWidth), s.NoShrink(true))
							ui.Text("全部")
						})
						for _, k := range modloader.Kinds() {
							kind := k
							name := kind.Name()
							ldrSel.Item(kind).Label(name).Style(selectItemStyle).Children(func() {
								ui.Text(func() string {
									if st.queryLoader.Get() == kind {
										return "✓"
									}
									return ""
								}).Style(s.Width(optionMarkWidth), s.NoShrink(true))
								ui.Text(name)
							})
						}
					})
				})
			}
		})

	})

	// Partial failure warning banner (when AllSources had one source fail).
	ui.Show(func() bool { return len(st.failedSources.Get()) > 0 }, func() {
		ui.Row().Style(warningBannerStyle).Children(func() {
			ui.Text(func() string {
				return formatSourceErrors(st.failedSources.Get())
			}).Style(warningTextStyle, s.Grow(1))
		})
	})

	// Results state: loading / error / empty / list.
	viewState := ui.NewMemo(func() string {
		if st.loading.Get() {
			return "loading"
		}
		if st.searchErr.Get() != "" {
			return "error"
		}
		if len(st.projects.Get()) == 0 {
			return "empty"
		}
		return "list"
	})

	ui.DynamicOn(viewState.Get, func(vs string) {
		switch vs {
		case "loading":
			ui.Column().Style(sectionStyle).Children(func() {
				loadingSkeleton("正在搜索")
				ui.Text("正在搜索 " + t.Name() + "…").Style(mutedStyle)
			})
		case "error":
			ui.Column().Style(contentStateCardStyle).Children(func() {
				ui.Text("搜索失败").Style(cardTitleStyle, errorTextStyle)
				ui.Text(st.searchErr).Style(mutedStyle)
				button("重试").Label("重试搜索").OnClick(func() {
					m.searchContent(t)
				})
			})
		case "empty":
			ui.Column().Style(contentStateCardStyle).Children(func() {
				ui.Icon(projectTypeIcon(t)).Style(emptyIconStyle)
				ui.Text("没有匹配的结果").Style(cardTitleStyle)
				ui.Text("换个关键词，或清空筛选条件再试。").Style(mutedStyle)
				primary("重置条件").Label("空结果重置条件").OnClick(func() {
					m.resetContentSearch(t)
				})
			})
		default:
			// Virtualize rows in the page scroll view. Only regroup the
			// projects when another whole card fits, never on every pixel.
			panel := ui.Column().Style(s.Width(s.Fill))
			width := panel.Size()
			columns := ui.NewMemo(func() int { return max(1, int((width.Get().Width+sp12)/(projectMinWidth+sp12))) })
			next := staggerRows()
			panel.Children(func() {
				ui.DynamicOn(columns.Get, func(cols int) {
					rows := ui.NewMemoFunc(func() [][]content.Project {
						return slices.Collect(slices.Chunk(st.projects.Get(), cols))
					}, nil)
					ui.List(rows, func(row []content.Project) string {
						return projectListKey(row[0]) + "|" + projectListKey(row[len(row)-1])
					}, func(row []content.Project, _ ui.ListRow) {
						ui.Box().Style(s.Width(s.Fill), s.Columns(s.Repeat(cols, s.Fr(1))), s.Gap(sp12)).Children(func() {
							for _, p := range row {
								m.contentProjectRow(t, categoryMap, p, next())
							}
						})
					}).MadeWhileShown(func([]content.Project) bool { return true }).
						EstimatedRowHeight(projectRowHeight).Style(s.Gap(sp12)).Label(t.Name() + "列表")
				})
			})

			// Load-more footer + scroll-to-bottom sentinel.
			ui.Show(st.loadingMore, func() {
				ui.Row().Style(contentLoadMoreRowStyle).Children(func() {
					ui.Spinner().Label("正在加载更多")
					ui.Text("正在加载更多…").Style(mutedStyle)
				})
			})

			ui.Show(func() bool { return !st.loadingMore.Get() && st.loadMoreErr.Get() != "" }, func() {
				ui.Row().Style(errorBannerStyle, s.Align(s.Center), s.Gap(sp12)).Children(func() {
					ui.Text(func() string { return "加载更多失败：" + st.loadMoreErr.Get() }).Style(errorTextStyle, s.Grow(1))
					button("重试").Label("重试加载更多").OnClick(func() {
						m.loadMoreContent(t)
					})
				})
			})

			ui.Show(func() bool {
				return !st.loadingMore.Get() && st.loadMoreErr.Get() == "" && st.hasMore.Get()
			}, func() {
				var sentinel ui.Element
				ui.Row().Ref(&sentinel).Style(contentLoadMoreRowStyle).Children(func() {
					button("加载更多").Label("加载更多").OnClick(func() {
						m.loadMoreContent(t)
					})
				})
				inView := sentinel.InView(ui.InViewOptions{})
				ui.Watch(inView.Get, func(visible, _ bool) {
					if visible && st.loadMoreErr.Peek() == "" {
						m.loadMoreContent(t)
					}
				})
			})

			ui.Show(func() bool {
				return !st.loadingMore.Get() && !st.hasMore.Get() && len(st.projects.Get()) > 0
			}, func() {
				ui.Row().Style(contentLoadMoreRowStyle).Children(func() {
					ui.Text("已显示全部结果").Style(captionStyle)
				})
			})
		}
	})

	// Bottom MCIM attribution.
	ui.Row().Style(installAttributionStyle).Children(func() {
		ui.Text(contentAttribution(t)).Style(captionStyle)
	})
}

func (m *Model) contentProjectRow(t content.ProjectType, categoryMap *ui.Memo[map[string]string], p content.Project, entrance s.Attr) {
	proj := p
	primaryName := cmp.Or(proj.TitleZh, proj.Title)
	secondaryName := ""
	if proj.TitleZh != "" && proj.Title != "" && proj.TitleZh != proj.Title {
		secondaryName = proj.Title
	}
	verRange := formatVersionRange(proj.GameVersions)
	downloadsText := formatDownloads(proj.Downloads) + " 次下载"
	updatedText := formatRelativeTime(m.now(), proj.Updated)

	ui.ButtonBase().Label(projectRowLabel(proj)).
		Style(contentRowCardStyle, s.Direction(s.Vertical), s.Justify(s.Start), entrance).
		OnClick(func() { m.openContentDetail(t, proj) }).Children(func() {
		ui.Row().Style(pageHeaderRowStyle).Children(func() {
			m.projectIconView(t, proj.IconURL, false)
			ui.Column().Style(flexStyle, s.Gap(sp4)).Children(func() {
				ui.Text(primaryName).Style(cardTitleStyle, s.SingleLine(true))
				if secondaryName != "" {
					ui.Text(secondaryName).Style(captionStyle, s.SingleLine(true))
				}
				if proj.Author != "" {
					ui.Text(proj.Author).Style(captionStyle, s.SingleLine(true))
				}
			})
			ui.Badge(proj.Source.Name()).Style(badgeMutedStyle)
		})
		summary, translated := projectSummaryText(proj, false)
		if summary != "" {
			ui.Text(summary).Style(mutedStyle, s.MaxLines(2), s.Width(s.Fill))
		}
		ui.Spacer()
		ui.Row().Style(contentMetaRowStyle).Children(func() {
			for _, ldr := range proj.Loaders {
				ui.Badge(ldr.Name()).Style(loaderBadge(ldr.Name()))
			}
			for _, cid := range proj.Categories[:min(len(proj.Categories), 3)] {
				ui.Badge(func() string { return cmp.Or(categoryMap.Get()[cid], cid) }).Style(contentTagBadgeStyle)
			}
			if verRange != "" {
				ui.Text(verRange).Style(captionStyle)
			}
		})
		ui.Row().Style(contentMetaRowStyle).Children(func() {
			ui.Icon(iconDownload).Style(square(fontSection), mutedStyle)
			ui.Text(downloadsText).Style(captionStyle)
			if updatedText != "" {
				ui.Text("更新于 " + updatedText).Style(captionStyle)
			}
			if translated {
				ui.Text("简介译文：MCIM").Style(captionStyle)
			}
		})
	})
}

func projectListKey(p content.Project) string {
	return string(p.Source) + "/" + p.ID
}

// projectSummaryText returns the summary to display and whether it is the MCIM
// Chinese translation.
func projectSummaryText(p content.Project, showOriginal bool) (string, bool) {
	if !showOriginal && p.SummaryZH != "" {
		return p.SummaryZH, true
	}
	if p.Summary != "" {
		return p.Summary, false
	}
	if p.SummaryZH != "" {
		return p.SummaryZH, true
	}
	return "", false
}

func projectRowLabel(p content.Project) string {
	if p.TitleZh != "" && p.Title != "" && p.TitleZh != p.Title {
		return p.TitleZh + " " + p.Title
	}
	return cmp.Or(p.TitleZh, p.Title, p.ID)
}

func projectTypeIcon(t content.ProjectType) *ui.SVG {
	switch t {
	case content.Modpack:
		return iconPackage
	case content.Datapack:
		return iconGrid
	case content.ResourcePack:
		return iconImage
	case content.Map:
		return iconLayers
	case content.Shader:
		return iconSun
	default:
		return iconPuzzle
	}
}

func contentSortName(so content.Sort) string {
	switch so {
	case content.SortDownloads:
		return "最多下载"
	case content.SortUpdated:
		return "最近更新"
	case content.SortNewest:
		return "最新发布"
	default:
		return "热门 / 相关度"
	}
}

func contentChannelName(ch content.Channel) string {
	switch ch {
	case content.Beta:
		return "测试版"
	case content.Alpha:
		return "Alpha"
	default:
		return "正式版"
	}
}

func formatDownloads(n int64) string {
	switch {
	case n >= 100_000_000:
		return fmt.Sprintf("%.2f 亿", float64(n)/1e8)
	case n >= 10_000_000:
		return fmt.Sprintf("%.0f 万", float64(n)/1e4)
	case n >= 10_000:
		return fmt.Sprintf("%.1f 万", float64(n)/1e4)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func formatRelativeTime(now, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := now.Sub(t)
	if d < 0 {
		return t.Format("2006-01-02")
	}
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%d 个月前", int(d.Hours()/(24*30)))
	default:
		return fmt.Sprintf("%d 年前", int(d.Hours()/(24*365)))
	}
}

func formatVersionRange(versions []string) string {
	if len(versions) == 0 {
		return ""
	}
	if len(versions) == 1 {
		return versions[0]
	}
	return versions[len(versions)-1] + " – " + versions[0]
}

func formatSourceErrors(errs []content.SourceError) string {
	if len(errs) == 0 {
		return ""
	}
	parts := make([]string, 0, len(errs))
	for _, se := range errs {
		if se.Message != "" {
			parts = append(parts, fmt.Sprintf("%s（%s）", se.Source.Name(), se.Message))
		} else {
			parts = append(parts, se.Source.Name())
		}
	}
	return "部分来源不可用：" + strings.Join(parts, "、") + "，当前仅显示其余来源结果"
}

func contentAttribution(t content.ProjectType) string {
	if t == content.Map {
		return "数据来源：MCIM（CurseForge 镜像）"
	}
	return communitySourceAttribution
}
