package content

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SamuelChung2010/MineGo/core/modloader"
)

// CurseForgeMCIMAPI is MCIM's mirror of CurseForge's API v1. There is no
// official fallback: the official API needs an API key MineGo does not have
// (Issue #51, ADR of #49).
const CurseForgeMCIMAPI = "https://mod.mcimirror.top/curseforge/v1"

const (
	// curseForgeGameID is Minecraft on CurseForge.
	curseForgeGameID = 432
	// curseForgeMaxPage is CurseForge's largest page; index+pageSize may not
	// pass curseForgeMaxResults.
	curseForgeMaxPage    = 50
	curseForgeMaxResults = 10000
	// Unfiltered version browsing reads at most 200 upstream rows.
	curseForgeBrowsePages     = 4
	curseForgeCategoryWorkers = 4
)

// ErrNoDistribution is returned for a CurseForge file whose author does not
// allow third-party downloads: CurseForge gives no download URL, and MineGo
// does not build one. The user has to download it on the CurseForge website.
var ErrNoDistribution = errors.New("content: the author does not allow downloads outside CurseForge")

// curseForgeClass is the CurseForge class (classId) of each project type.
func curseForgeClass(t ProjectType) (int, bool) {
	switch t {
	case Map:
		return 17, true
	case Mod:
		return 6, true
	case ResourcePack:
		return 12, true
	case Modpack:
		return 4471, true
	case Shader:
		return 6552, true
	case Datapack:
		return 6945, true
	}
	return 0, false
}

// curseForgeLoader is CurseForge's modLoaderType of a loader.
func curseForgeLoader(k modloader.Kind) (int, bool) {
	switch k {
	case modloader.Forge:
		return 1, true
	case modloader.Fabric:
		return 4, true
	case modloader.Quilt:
		return 5, true
	case modloader.NeoForge:
		return 6, true
	}
	return 0, false
}

// curseForgeClient talks to CurseForge's API v1 through MCIM.
type curseForgeClient struct {
	http *http.Client
	base string
}

type cfSearchResponse struct {
	Data       []cfMod `json:"data"`
	Pagination struct {
		TotalCount int `json:"totalCount"`
	} `json:"pagination"`
}

type cfModResponse struct {
	Data cfMod `json:"data"`
}

type cfFilesResponse struct {
	Data       []cfFile `json:"data"`
	Pagination *struct {
		Index      int `json:"index"`
		TotalCount int `json:"totalCount"`
	} `json:"pagination"`
}

type cfMod struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	Slug    string `json:"slug"`
	Summary string `json:"summary"`
	Links   struct {
		WebsiteURL string `json:"websiteUrl"`
	} `json:"links"`
	// DownloadCount is a JSON number CurseForge has sent as a float.
	DownloadCount float64 `json:"downloadCount"`
	Categories    []struct {
		ID int `json:"id"`
	} `json:"categories"`
	ClassID int `json:"classId"`
	Authors []struct {
		Name string `json:"name"`
	} `json:"authors"`
	Logo *struct {
		ThumbnailURL string `json:"thumbnailUrl"`
		URL          string `json:"url"`
	} `json:"logo"`
	LatestFilesIndexes []struct {
		GameVersion string `json:"gameVersion"`
		ModLoader   *int   `json:"modLoader"`
	} `json:"latestFilesIndexes"`
	DateModified time.Time `json:"dateModified"`
	DateCreated  time.Time `json:"dateCreated"`
}

type cfFile struct {
	ID          int    `json:"id"`
	ModID       int    `json:"modId"`
	IsAvailable bool   `json:"isAvailable"`
	DisplayName string `json:"displayName"`
	FileName    string `json:"fileName"`
	ReleaseType int    `json:"releaseType"`
	Hashes      []struct {
		Value string `json:"value"`
		Algo  int    `json:"algo"`
	} `json:"hashes"`
	FileDate     time.Time `json:"fileDate"`
	FileLength   int64     `json:"fileLength"`
	DownloadURL  string    `json:"downloadUrl"`
	GameVersions []string  `json:"gameVersions"`
	Dependencies []struct {
		ModID        int `json:"modId"`
		RelationType int `json:"relationType"`
	} `json:"dependencies"`
}

// search runs one CurseForge search. category is a native category ID, or 0 for none.
func (c *curseForgeClient) search(ctx context.Context, q Query, category int) (*SearchResult, error) {
	class, ok := curseForgeClass(q.Type)
	if !ok {
		return nil, fmt.Errorf("content: CurseForge has no project type %q", q.Type)
	}
	if q.Offset >= curseForgeMaxResults {
		return &SearchResult{}, nil
	}
	v := url.Values{}
	v.Set("gameId", strconv.Itoa(curseForgeGameID))
	v.Set("classId", strconv.Itoa(class))
	if q.Text != "" {
		v.Set("searchFilter", q.Text)
	}
	if q.GameVersion != "" {
		v.Set("gameVersion", q.GameVersion)
	}
	if lt, ok := curseForgeLoader(q.Loader); ok && loaderApplies(q.Type) {
		v.Set("modLoaderType", strconv.Itoa(lt))
	}
	if category != 0 {
		v.Set("categoryId", strconv.Itoa(category))
	}
	v.Set("sortField", strconv.Itoa(curseForgeSortField(q.Sort)))
	v.Set("sortOrder", "desc")
	v.Set("index", strconv.Itoa(q.Offset))
	v.Set("pageSize", strconv.Itoa(min(q.Limit, curseForgeMaxPage, curseForgeMaxResults-q.Offset)))

	var resp cfSearchResponse
	if err := getJSON(ctx, c.http, c.base+"/mods/search?"+v.Encode(), &resp); err != nil {
		return nil, err
	}
	res := &SearchResult{
		Total:    resp.Pagination.TotalCount,
		HasMore:  q.Offset+len(resp.Data) < min(resp.Pagination.TotalCount, curseForgeMaxResults),
		Projects: make([]Project, 0, len(resp.Data)),
	}
	for _, m := range resp.Data {
		res.Projects = append(res.Projects, m.project(q.Type))
	}
	return res, nil
}

// searchCategories paginates the union of the category searches. Offsets
// count distinct project IDs, not raw hits. Only one upstream page per
// category is buffered; one extra distinct hit determines HasMore.
func (c *curseForgeClient) searchCategories(ctx context.Context, q Query, categories []int) (*SearchResult, error) {
	if len(categories) == 0 {
		return c.search(ctx, q, 0)
	}
	if len(categories) == 1 {
		return c.search(ctx, q, categories[0])
	}
	if q.Offset >= curseForgeMaxResults {
		return &SearchResult{}, nil
	}
	type stream struct {
		buffer   []Project
		consumed int
		done     bool
	}
	streams := make([]stream, len(categories))
	loadPage := func(ctx context.Context, i int) (int, error) {
		s := &streams[i]
		query := q
		query.Offset, query.Limit = s.consumed, curseForgeMaxPage
		page, err := c.search(ctx, query, categories[i])
		if err != nil {
			return 0, err
		}
		s.buffer, s.done = page.Projects, !page.HasMore
		if len(s.buffer) == 0 && !s.done {
			return 0, fmt.Errorf("content: empty CurseForge category page at %d before end of list", s.consumed)
		}
		return page.Total, nil
	}

	// The merge needs the first hit and total of every category. Fetch those
	// pages with bounded concurrency, retaining category order for ties.
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	workers := min(curseForgeCategoryWorkers, len(categories))
	totals := make([]int, workers)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			for i := w; i < len(streams) && ctx.Err() == nil; i += workers {
				total, err := loadPage(ctx, i)
				if err != nil {
					cancel(err)
					return
				}
				totals[w] += total
			}
		})
	}
	wg.Wait()
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	res := &SearchResult{}
	for _, total := range totals {
		res.Total += total // upper bound until the union is exhausted
	}
	for len(seen) < curseForgeMaxResults {
		best := -1
		for i := range streams {
			s := &streams[i]
			if len(s.buffer) == 0 && !s.done {
				if _, err := loadPage(ctx, i); err != nil {
					return nil, err
				}
			}
			if len(s.buffer) == 0 {
				continue
			}
			if best == -1 {
				best = i
				continue
			}
			other := &streams[best]
			order := compareProjects(q.Sort, s.buffer[0], other.buffer[0])
			// Relevance scores are not exposed. Interleave by upstream rank
			// in that case, and use rank to break ties for explicit sorts.
			if order < 0 || order == 0 && s.consumed < other.consumed {
				best = i
			}
		}
		if best == -1 {
			break
		}
		s := &streams[best]
		p := s.buffer[0]
		s.buffer = s.buffer[1:]
		s.consumed++
		if seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		if len(seen) <= q.Offset {
			continue
		}
		if len(res.Projects) == q.Limit {
			res.HasMore = true
			return res, nil
		}
		res.Projects = append(res.Projects, p)
	}
	res.Total = len(seen)
	return res, nil
}

// curseForgeSortField is CurseForge's ModsSearchSortField of a sort order.
// Relevance has no field of its own; popularity is the closest.
func curseForgeSortField(s Sort) int {
	switch s {
	case SortDownloads:
		return 6 // TotalDownloads
	case SortUpdated:
		return 3 // LastUpdated
	case SortNewest:
		return 11 // ReleasedDate
	}
	return 2 // Popularity
}

func (m cfMod) project(t ProjectType) Project {
	p := Project{
		Source:    CurseForge,
		ID:        strconv.Itoa(m.ID),
		Slug:      m.Slug,
		Type:      t,
		Title:     m.Name,
		Summary:   m.Summary,
		PageURL:   m.Links.WebsiteURL,
		Downloads: int64(m.DownloadCount),
		Updated:   m.DateModified,
		Created:   m.DateCreated,
	}
	if len(m.Authors) > 0 {
		p.Author = m.Authors[0].Name
	}
	if m.Logo != nil {
		p.IconURL = m.Logo.ThumbnailURL
		if p.IconURL == "" {
			p.IconURL = m.Logo.URL
		}
	}
	ids := make([]int, len(m.Categories))
	for i, c := range m.Categories {
		ids[i] = c.ID
	}
	p.Categories = curseForgeCategoryIDs(t, ids)
	for _, x := range m.LatestFilesIndexes {
		if x.GameVersion != "" && !slices.Contains(p.GameVersions, x.GameVersion) {
			p.GameVersions = append(p.GameVersions, x.GameVersion)
		}
		if x.ModLoader == nil || !loaderApplies(t) {
			continue
		}
		for _, k := range []modloader.Kind{modloader.Forge, modloader.Fabric, modloader.Quilt, modloader.NeoForge} {
			if lt, _ := curseForgeLoader(k); lt == *x.ModLoader && !slices.Contains(p.Loaders, k) {
				p.Loaders = append(p.Loaders, k)
			}
		}
	}
	p.GameVersions = newestFirst(p.GameVersions)
	return p
}

// mod returns one mod (for its class, i.e. its project type).
func (c *curseForgeClient) mod(ctx context.Context, id string) (cfMod, error) {
	if _, err := strconv.Atoi(id); err != nil {
		return cfMod{}, fmt.Errorf("content: CurseForge mod ID %q is not a number", id)
	}
	var resp cfModResponse
	if err := getJSON(ctx, c.http, c.base+"/mods/"+id, &resp); err != nil {
		return cfMod{}, err
	}
	return resp.Data, nil
}

// files lists a mod's files, newest first, for gameVersion
// and loader ("" = any).
func (c *curseForgeClient) files(ctx context.Context, t ProjectType, modID, gameVersion string, loader modloader.Kind, maxPages int) ([]File, error) {
	if _, err := strconv.Atoi(modID); err != nil {
		return nil, fmt.Errorf("content: CurseForge mod ID %q is not a number", modID)
	}
	v := url.Values{}
	if gameVersion != "" {
		v.Set("gameVersion", gameVersion)
	}
	if lt, ok := curseForgeLoader(loader); ok && loaderApplies(t) {
		v.Set("modLoaderType", strconv.Itoa(lt))
	}
	files := []File{}
	for offset, page := 0, 0; offset < curseForgeMaxResults && (maxPages == 0 || page < maxPages); page++ {
		v.Set("index", strconv.Itoa(offset))
		limit := min(curseForgeMaxPage, curseForgeMaxResults-offset)
		v.Set("pageSize", strconv.Itoa(limit))
		var resp cfFilesResponse
		if err := getJSON(ctx, c.http, c.base+"/mods/"+modID+"/files?"+v.Encode(), &resp); err != nil {
			return nil, err
		}
		if resp.Pagination != nil && resp.Pagination.Index != offset {
			return nil, fmt.Errorf("content: CurseForge files page starts at %d, want %d", resp.Pagination.Index, offset)
		}
		for _, f := range resp.Data {
			if f.IsAvailable {
				files = append(files, f.file())
			}
		}
		offset += len(resp.Data)
		if resp.Pagination != nil && offset >= resp.Pagination.TotalCount || resp.Pagination == nil && len(resp.Data) < limit {
			break
		}
		if len(resp.Data) == 0 {
			return nil, fmt.Errorf("content: empty CurseForge files page at %d before end of list", offset)
		}
	}
	slices.SortStableFunc(files, func(a, b File) int { return b.Published.Compare(a.Published) })
	return files, nil
}

func (f cfFile) file() File {
	out := File{
		Source:      CurseForge,
		ProjectID:   strconv.Itoa(f.ModID),
		ID:          strconv.Itoa(f.ID),
		DisplayName: f.DisplayName,
		FileName:    f.FileName,
		URL:         f.DownloadURL,
		Size:        f.FileLength,
		Published:   f.FileDate,
	}
	switch f.ReleaseType {
	case 1:
		out.Channel = Release
	case 2:
		out.Channel = Beta
	case 3:
		out.Channel = Alpha
	}
	for _, h := range f.Hashes {
		if h.Algo == 1 { // SHA-1; 2 is MD5, which MineGo does not use
			out.SHA1 = strings.ToLower(h.Value)
		}
	}
	// gameVersions mixes game versions ("1.20.1") with tags ("Forge",
	// "Client", "Server").
	for _, g := range f.GameVersions {
		switch k := modloader.Kind(strings.ToLower(g)); k {
		case modloader.Forge, modloader.Fabric, modloader.Quilt, modloader.NeoForge:
			out.Loaders = append(out.Loaders, k)
		default:
			if g != "" && g[0] >= '0' && g[0] <= '9' {
				out.GameVersions = append(out.GameVersions, g)
			}
		}
	}
	for _, d := range f.Dependencies {
		var required bool
		switch d.RelationType {
		case 3: // RequiredDependency
			required = true
		case 2: // OptionalDependency
		default: // embedded library, tool, incompatible, include
			continue
		}
		id := strconv.Itoa(d.ModID)
		if !slices.ContainsFunc(out.Dependencies, func(x Dependency) bool { return x.ProjectID == id }) {
			out.Dependencies = append(out.Dependencies, Dependency{Source: CurseForge, ProjectID: id, Required: required})
		}
	}
	return out
}
