package content

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/SamuelChung2010/MineGo/core/download"
	"github.com/SamuelChung2010/MineGo/core/modloader"
	"github.com/SamuelChung2010/MineGo/core/netx"
)

// iconDir is the icon cache's directory under Config.CacheDir.
const iconDir = "content-icons"

// Config configures a Service.
type Config struct {
	// HTTP makes every request. Its User-Agent is the one registered with
	// MCIM (netx.NewClient sets it); Service never sets another. Required.
	HTTP *http.Client
	// Downloads fetches and verifies installed files. Required by Install.
	Downloads download.Engine
	// CacheDir (Core's Paths.Cache) holds the icon cache; "" keeps no
	// icons on disk.
	CacheDir string
	// ModrinthAPI are Modrinth API v2 roots to try in order. Default: MCIM,
	// then the official API.
	ModrinthAPI []string
	// CurseForgeAPI is the CurseForge API v1 root. Default: MCIM.
	CurseForgeAPI string
	// TranslateAPI is MCIM's summary translation API root. Default: derived
	// from CurseForgeAPI / ModrinthAPI (https://mod.mcimirror.top/translate).
	TranslateAPI string
	// Files routes file and icon URLs to mirrors. Default: netx.MCIM.
	Files netx.Mirror
	// MaxIconBytes bounds one icon (default 1 MiB); MaxIconCacheBytes
	// bounds the icon cache on disk (default 64 MiB).
	MaxIconBytes, MaxIconCacheBytes int64
}

// Service searches Modrinth and CurseForge through MCIM and installs their
// files. It is safe for concurrent use.
type Service struct {
	modrinth   *modrinthClient
	curseforge *curseForgeClient
	translator *summaryTranslator
	downloads  download.Engine
	files      netx.Mirror
	icons      *iconCache

	// publishMu serializes publishing finished files into instances, so two
	// installs of this Service never replace each other's file of one name.
	publishMu sync.Mutex

	mu sync.Mutex
	// projects caches the identity of projects that installs look up
	// (dependencies), keyed by source and ID.
	projects map[string]projectInfo
}

// projectInfo is what an install needs to know of a project.
type projectInfo struct {
	Type        ProjectType
	Title       string
	hasDatapack bool // Modrinth v2 may classify a data pack as a mod.
}

// maxCachedProjects bounds Service.projects; it is emptied when full.
const maxCachedProjects = 512

// New returns a Service for cfg.
func New(cfg Config) (*Service, error) {
	if cfg.HTTP == nil {
		return nil, errors.New("content: Config.HTTP is nil")
	}
	if cfg.CacheDir != "" && !filepath.IsAbs(cfg.CacheDir) {
		return nil, fmt.Errorf("content: Config.CacheDir must be absolute, got %q", cfg.CacheDir)
	}
	mrBases := cfg.ModrinthAPI
	if len(mrBases) == 0 {
		mrBases = []string{ModrinthMCIMAPI, ModrinthOfficialAPI}
	}
	cfBase := cfg.CurseForgeAPI
	if cfBase == "" {
		cfBase = CurseForgeMCIMAPI
	}
	files := cfg.Files
	if files == nil {
		files = netx.MCIM
	}
	icons := &iconCache{http: cfg.HTTP, files: files, maxOne: cfg.MaxIconBytes, maxAll: cfg.MaxIconCacheBytes, total: -1}
	if cfg.CacheDir != "" {
		icons.dir = filepath.Join(cfg.CacheDir, iconDir)
	}
	if icons.maxOne <= 0 {
		icons.maxOne = 1 << 20
	}
	if icons.maxAll <= 0 {
		icons.maxAll = 64 << 20
	}
	translateBase := strings.TrimRight(cfg.TranslateAPI, "/")
	if translateBase == "" {
		translateBase = deriveTranslateBase(mrBases, cfBase)
	}
	return &Service{
		modrinth:   &modrinthClient{http: cfg.HTTP, bases: trimBases(mrBases)},
		curseforge: &curseForgeClient{http: cfg.HTTP, base: strings.TrimRight(cfBase, "/")},
		translator: newSummaryTranslator(cfg.HTTP, translateBase),
		downloads:  cfg.Downloads,
		files:      files,
		icons:      icons,
		projects:   make(map[string]projectInfo),
	}, nil
}

func trimBases(bases []string) []string {
	out := make([]string, len(bases))
	for i, b := range bases {
		out[i] = strings.TrimRight(b, "/")
	}
	return out
}

// Search searches one source, or every source when q.Source is "".
//
// Every source gets the same Offset/Limit page (Limit 0 means DefaultLimit;
// at most MaxLimit).
// With every source, the sources run concurrently and their pages are
// merged (see merge and content.Query): a CurseForge project sharing a
// DedupKeys key with a Modrinth one on the page is dropped. Such a page
// holds up to 2×Limit projects; Total is the sum of the sources' totals and
// HasMore is set when any source has more. A source that has
// no counterpart of q.Category is not searched. When one source fails and
// another answers, the result names the failed one in Failed; when every
// searched source fails, Search returns the error.
func (s *Service) Search(ctx context.Context, q Query) (*SearchResult, error) {
	if q.Type == Mod && q.Loader == modloader.Cleanroom {
		q.GameVersion, q.Loader = "1.12.2", modloader.Forge
	}
	if _, ok := categoryTables[q.Type]; !ok {
		return nil, fmt.Errorf("content: unknown project type %q", q.Type)
	}
	if q.Limit <= 0 {
		q.Limit = DefaultLimit
	}
	q.Limit = min(q.Limit, MaxLimit)
	q.Offset = max(q.Offset, 0)
	mrCategories, cfCategories, err := categoryFilter(q.Type, q.Category)
	if err != nil {
		return nil, err
	}
	type job struct {
		source Source
		run    func(context.Context) (*SearchResult, error)
	}
	var jobs []job
	switch q.Source {
	case AllSources, Modrinth, CurseForge:
	default:
		return nil, fmt.Errorf("content: unknown source %q", q.Source)
	}
	if q.Type != Map && (q.Source == AllSources || q.Source == Modrinth) && (q.Category == "" || len(mrCategories) > 0) {
		jobs = append(jobs, job{Modrinth, func(ctx context.Context) (*SearchResult, error) {
			return s.modrinth.search(ctx, q, mrCategories)
		}})
	}
	// CurseForge has no Legacy Fabric filter. Omitting it would return unrelated mods.
	skipCurseForge := q.Type == Mod && q.Loader == modloader.LegacyFabric
	if !skipCurseForge && (q.Source == AllSources || q.Source == CurseForge) && (q.Category == "" || len(cfCategories) > 0) {
		jobs = append(jobs, job{CurseForge, func(ctx context.Context) (*SearchResult, error) {
			return s.curseforge.searchCategories(ctx, q, cfCategories)
		}})
	}
	pages := make([]*SearchResult, len(jobs))
	errs := make([]error, len(jobs))
	var wg sync.WaitGroup
	for i, j := range jobs {
		wg.Go(func() { pages[i], errs[i] = j.run(ctx) })
	}
	wg.Wait()

	res := &SearchResult{Projects: []Project{}}
	var ok []*SearchResult
	for i, j := range jobs {
		if errs[i] != nil {
			res.Failed = append(res.Failed, SourceError{Source: j.source, Message: errs[i].Error()})
			continue
		}
		ok = append(ok, pages[i])
	}
	if len(jobs) > 0 && len(ok) == 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, errors.Join(errs...)
	}
	merge(res, ok, q.Sort)
	s.translator.fill(ctx, res.Projects)
	return res, nil
}

// merge puts the pages of the sources that answered, in source order
// (Modrinth's first), into res: a project of a later page that shares a
// DedupKeys key with one of the first page is left out, and projects of one
// source all stay. The pages are interleaved, then, when there are several,
// put in sort's order (SortRelevance keeps the interleaving).
func merge(res *SearchResult, pages []*SearchResult, sort Sort) {
	first := make(map[string]bool)
	if len(pages) > 0 {
		for _, p := range pages[0].Projects {
			for _, k := range DedupKeys(p) {
				first[k] = true
			}
		}
	}
	for _, p := range pages {
		res.Total += p.Total
		res.HasMore = res.HasMore || p.HasMore
	}
	for i := 0; ; i++ {
		more := false
		for n, page := range pages {
			if i >= len(page.Projects) {
				continue
			}
			more = true
			p := page.Projects[i]
			if n > 0 && slices.ContainsFunc(DedupKeys(p), func(k string) bool { return first[k] }) {
				continue
			}
			res.Projects = append(res.Projects, p)
		}
		if !more {
			break
		}
	}
	// One source's page is already in its order.
	if sort != SortRelevance && len(pages) > 1 {
		slices.SortStableFunc(res.Projects, func(a, b Project) int { return compareProjects(sort, a, b) })
	}
}

func compareProjects(sort Sort, a, b Project) int {
	switch sort {
	case SortDownloads:
		return cmp.Compare(b.Downloads, a.Downloads)
	case SortUpdated:
		return b.Updated.Compare(a.Updated)
	case SortNewest:
		return b.Created.Compare(a.Created)
	}
	return 0
}

// Files lists a project's files for gameVersion and loader ("" = any),
// newest first. The loader only filters mods and modpacks; data packs list
// their data pack files. For CurseForge, browsing without a game version
// reads up to four pages. Select a game version to include older builds.
func (s *Service) Files(ctx context.Context, source Source, t ProjectType, projectID, gameVersion string, loader modloader.Kind) ([]File, error) {
	maxPages := 0
	if gameVersion == "" {
		maxPages = curseForgeBrowsePages
	}
	return s.projectFiles(ctx, source, t, projectID, gameVersion, loader, maxPages)
}

func (s *Service) projectFiles(ctx context.Context, source Source, t ProjectType, projectID, gameVersion string, loader modloader.Kind, maxPages int) ([]File, error) {
	if t == Mod && loader == modloader.Cleanroom {
		gameVersion, loader = "1.12.2", modloader.Forge
	}
	if projectID == "" {
		return nil, errors.New("content: no project ID")
	}
	switch source {
	case Modrinth:
		if t == Map {
			return nil, errors.New("content: maps are only available on CurseForge")
		}
		return s.modrinth.files(ctx, t, projectID, gameVersion, loader)
	case CurseForge:
		if t == Mod && loader == modloader.LegacyFabric {
			return []File{}, nil
		}
		return s.curseforge.files(ctx, t, projectID, gameVersion, loader, maxPages)
	}
	return nil, fmt.Errorf("content: unknown source %q", source)
}

// Image returns the bytes of an icon (http or https URL), from the disk
// cache when it holds them. Front ends show icons through it instead of
// fetching themselves.
func (s *Service) Image(ctx context.Context, url string) ([]byte, error) {
	return s.icons.get(ctx, url)
}

// project looks up a project's type and title, through a small cache.
func (s *Service) project(ctx context.Context, source Source, id string) (projectInfo, error) {
	key := string(source) + "/" + id
	s.mu.Lock()
	info, ok := s.projects[key]
	s.mu.Unlock()
	if ok {
		return info, nil
	}
	switch source {
	case Modrinth:
		p, err := s.modrinth.project(ctx, id)
		if err != nil {
			return projectInfo{}, err
		}
		info = projectInfo{Type: ProjectType(p.ProjectType), Title: p.Title, hasDatapack: slices.Contains(p.Loaders, "datapack")}
	case CurseForge:
		m, err := s.curseforge.mod(ctx, id)
		if err != nil {
			return projectInfo{}, err
		}
		info = projectInfo{Title: m.Name}
		for _, t := range []ProjectType{Mod, ResourcePack, Shader, Datapack, Modpack} {
			if class, _ := curseForgeClass(t); class == m.ClassID {
				info.Type = t
			}
		}
		if info.Type == "" {
			return projectInfo{}, fmt.Errorf("content: CurseForge project %s has unsupported class %d", id, m.ClassID)
		}
	default:
		return projectInfo{}, fmt.Errorf("content: unknown source %q", source)
	}
	if info.Title == "" {
		info.Title = string(source) + " " + id
	}
	s.mu.Lock()
	if len(s.projects) >= maxCachedProjects {
		clear(s.projects)
	}
	s.projects[key] = info
	s.mu.Unlock()
	return info, nil
}
