// Package content defines MineGo's community content: mods, modpacks, data
// packs, resource packs and shaders on both platforms and maps on CurseForge,
// searched and downloaded through MCIM, the Modrinth and CurseForge mirror (ADR 0009).
//
// This file is the shared contract (task #49, AGENTS.md §5): the types front
// ends see through core.API. The Modrinth and CurseForge clients, search
// merging, the category tree and its mapping to each source's own categories
// (category.go), icons and installs into an instance are task #51; modpack
// installs are task #54.
package content

import (
	"strings"
	"time"
	"unicode"

	"github.com/SamuelChung2010/MineGo/core/modloader"
)

// Source is a content platform.
type Source string

// The platforms. AllSources, in a Query, searches every platform.
const (
	AllSources Source = ""
	Modrinth   Source = "modrinth"
	CurseForge Source = "curseforge"
)

// Sources returns the platforms MineGo searches, in the order front ends show
// them.
func Sources() []Source { return []Source{Modrinth, CurseForge} }

// Name is the source's display name: "全部" for AllSources.
func (s Source) Name() string {
	switch s {
	case AllSources:
		return "全部"
	case Modrinth:
		return "Modrinth"
	case CurseForge:
		return "CurseForge"
	}
	return string(s)
}

// ProjectType is what a project is. Map is exclusive to CurseForge.
type ProjectType string

// The project types.
const (
	Mod          ProjectType = "mod"
	Modpack      ProjectType = "modpack"
	Datapack     ProjectType = "datapack"
	ResourcePack ProjectType = "resourcepack"
	Shader       ProjectType = "shader"
	Map          ProjectType = "map"
)

// ProjectTypes returns every project type, in the order front ends show them.
func ProjectTypes() []ProjectType {
	return []ProjectType{Mod, Modpack, Datapack, ResourcePack, Shader, Map}
}

// Name is the type's display name.
func (t ProjectType) Name() string {
	switch t {
	case Mod:
		return "Mod"
	case Modpack:
		return "整合包"
	case Datapack:
		return "数据包"
	case ResourcePack:
		return "资源包"
	case Shader:
		return "光影包"
	case Map:
		return "地图"
	}
	return string(t)
}

// Sort orders search results.
type Sort string

// The orders. SortRelevance, the zero value, puts the best matches first;
// with no search text, the most popular. SortDownloads puts the most
// downloaded first, SortUpdated the latest Project.Updated and SortNewest
// the latest Project.Created.
const (
	SortRelevance Sort = ""
	SortDownloads Sort = "downloads"
	SortUpdated   Sort = "updated"
	SortNewest    Sort = "newest"
)

// Page sizes of a Query.
const (
	DefaultLimit = 20
	// MaxLimit is CurseForge's largest page.
	MaxLimit = 50
)

// Query is a search.
type Query struct {
	Type ProjectType `json:"type"`
	// Text matches names and summaries; empty lists projects by Sort.
	Text string `json:"text,omitempty"`
	// GameVersion keeps projects that support it; empty means any.
	GameVersion string `json:"gameVersion,omitempty"`
	// Loader keeps mods and modpacks for that loader; Vanilla means any.
	Loader modloader.Kind `json:"loader,omitempty"`
	// Source limits the search to one platform. AllSources searches both and
	// merges their pages into one: a project listed on both platforms (see
	// DedupKeys) appears once, as Modrinth's, and projects of one platform
	// all stay, however alike their names. The page is in Sort's order; for
	// SortRelevance, which each source scores its own way, the two pages are
	// interleaved, Modrinth's first.
	Source Source `json:"source,omitempty"`
	// Category is a category ID from core.API's ContentCategories(Type);
	// empty means any. A top-level category also matches its children.
	Category string `json:"category,omitempty"`
	Sort     Sort   `json:"sort,omitempty"`
	// Offset and Limit page through the matches of each source searched,
	// so with AllSources a page holds up to Limit projects from each. Limit
	// 0 means DefaultLimit, and it is at most MaxLimit. The next page is at
	// Offset+Limit, however many projects this one held; front ends ask for
	// it while SearchResult.HasMore. Each page is merged on its own, with no
	// state kept between searches: across a page boundary the order is only
	// close to Sort's, and a front end leaves out a project it has already
	// shown (see DedupKeys). CurseForge serves only the first 10,000 results
	// of a search.
	Offset int `json:"offset,omitempty"`
	Limit  int `json:"limit,omitempty"`
}

// Project is one search result.
type Project struct {
	Source Source `json:"source"`
	// ID is the source's project ID: Modrinth's base62 ID, CurseForge's
	// number in decimal.
	ID   string      `json:"id"`
	Slug string      `json:"slug"`
	Type ProjectType `json:"type"`
	// Title is the project's own name; TitleZh its Chinese name when MineGo
	// knows one.
	Title   string `json:"title"`
	TitleZh string `json:"titleZh,omitempty"`
	Summary string `json:"summary"`
	// SummaryZH is the Chinese translation of Summary from MCIM when
	// available; empty otherwise.
	SummaryZH string `json:"summaryZh,omitempty"`
	Author    string `json:"author"`
	// IconURL is fetched through core.API's Image; empty when the project
	// has no icon.
	IconURL string `json:"iconUrl,omitempty"`
	// PageURL is the project's page on its source.
	PageURL string `json:"pageUrl"`
	// Categories are category IDs from ContentCategories(Type); a source's
	// own category with no counterpart there is dropped.
	Categories []string `json:"categories,omitempty"`
	// Loaders are the mod loaders of a mod or modpack; empty for other
	// types.
	Loaders []modloader.Kind `json:"loaders,omitempty"`
	// GameVersions are the game versions the project supports, newest
	// first.
	GameVersions []string `json:"gameVersions,omitempty"`
	Downloads    int64    `json:"downloads"`
	// Updated is when the project last changed, Created when it was first
	// published; Created is zero when the source does not say.
	Updated time.Time `json:"updated"`
	Created time.Time `json:"created,omitzero"`
}

// DedupKeys returns the keys that tell whether projects of different sources
// are one project listed on both platforms: they are when they share a key.
// The keys come from the title and the slug, each folded to lower-case
// letters and digits; one that folds to nothing gives no key. Projects of
// the same source are one project only when their IDs are equal, however
// alike their names.
//
// A search of AllSources keeps a project listed on both once on a page, as
// Modrinth's. Each page is merged on its own, so a project can come back on
// a later page, as the same listing or the other platform's: a front end
// paging through a search remembers the Source and ID of each project it
// has shown, and which source showed each key, and leaves out a project it
// has shown or one sharing a key with a shown project of the other source.
func DedupKeys(p Project) []string {
	var keys []string
	for _, f := range [...]struct{ kind, s string }{{"title:", p.Title}, {"slug:", p.Slug}} {
		var b strings.Builder
		for _, r := range f.s {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				b.WriteRune(unicode.ToLower(r))
			}
		}
		if b.Len() > 0 {
			keys = append(keys, f.kind+b.String())
		}
	}
	return keys
}

// SearchResult is one page of a search.
type SearchResult struct {
	Projects []Project `json:"projects"`
	// Total estimates how many projects match, for showing a count: with
	// AllSources it is the sum over the sources that answered, so a project
	// on both counts twice. Front ends page on HasMore, never on Total.
	Total int `json:"total"`
	// HasMore reports that a source that answered has matches after this
	// page: front ends stop asking for pages when it is false.
	HasMore bool `json:"hasMore"`
	// Failed lists the sources that could not be searched, and why;
	// Projects, Total and HasMore then come from the other source only. A
	// search fails as a whole, with an error, only when every source it
	// asked failed.
	Failed []SourceError `json:"failed,omitempty"`
}

// SourceError is a source that failed while others answered a search.
type SourceError struct {
	Source Source `json:"source"`
	// Message says what went wrong, for front ends to show next to the
	// source's name.
	Message string `json:"message"`
}

// Category is one entry of a project type's two-level category tree, as
// core.API's ContentCategories lists it.
type Category struct {
	// ID is stable and unique within a project type: "worldgen", say, and
	// "biomes" under it.
	ID string `json:"id"`
	// Name is the Chinese display name.
	Name string `json:"name"`
	// Parent is the ID of the top-level category this one belongs to;
	// empty for a top-level category.
	Parent string `json:"parent,omitempty"`
}

// Channel is a file's release channel.
type Channel string

// The channels.
const (
	Release Channel = "release"
	Beta    Channel = "beta"
	Alpha   Channel = "alpha"
)

// LocalFile is an installed file or unpacked pack. FileName includes the
// .disabled suffix when disabled. Size and ModTime come from the directory
// entry. Metadata and encoded icon bytes are optional.
type LocalFile struct {
	FileName string    `json:"fileName"`
	IsDir    bool      `json:"isDir"`
	Size     int64     `json:"size"`
	ModTime  time.Time `json:"modTime"`
	Enabled  bool      `json:"enabled"`
	Name     string    `json:"name,omitempty"`
	Version  string    `json:"version,omitempty"`
	Author   string    `json:"author,omitempty"`
	Icon     []byte    `json:"icon,omitempty"`
}

// File is one downloadable file of a project: a Modrinth version's primary
// file or a CurseForge file.
type File struct {
	Source    Source `json:"source"`
	ProjectID string `json:"projectId"`
	// ID is the source's file ID: the Modrinth version ID, the CurseForge
	// file ID in decimal.
	ID            string `json:"id"`
	DisplayName   string `json:"displayName"`
	VersionNumber string `json:"versionNumber,omitempty"`
	// FileName is the name the file is saved under.
	FileName string `json:"fileName"`
	// URL is empty when the author does not allow third-party downloads
	// (some CurseForge files); such a file cannot be installed.
	URL  string `json:"url,omitempty"`
	Size int64  `json:"size"`
	// SHA1 and SHA512 are lower-case hex. Either may be empty: CurseForge
	// gives no SHA-512.
	SHA1         string           `json:"sha1,omitempty"`
	SHA512       string           `json:"sha512,omitempty"`
	GameVersions []string         `json:"gameVersions,omitempty"`
	Loaders      []modloader.Kind `json:"loaders,omitempty"`
	Channel      Channel          `json:"channel"`
	Published    time.Time        `json:"published"`
	Dependencies []Dependency     `json:"dependencies,omitempty"`
}

// Dependency is a project that a file needs or works with. Incompatible and
// embedded projects are not listed.
type Dependency struct {
	Source    Source `json:"source"`
	ProjectID string `json:"projectId"`
	// Required is false for an optional dependency.
	Required bool `json:"required"`
}
