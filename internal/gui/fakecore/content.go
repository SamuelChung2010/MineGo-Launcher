package fakecore

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha1"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/png"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/SamuelChung2010/MineGo/core"
	"github.com/SamuelChung2010/MineGo/core/content"
	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/modloader"
	"github.com/SamuelChung2010/MineGo/core/task"
)

// SearchContent searches the demo projects (Options.ExtraProjects adds
// generated ones). Filters, sorting and paging follow content.Query, with the
// demo category trees: each source is paged on its own and the pages merged
// as core merges them, one page at a time, so Total counts a project on both
// sources twice and its other listing can come back on a later page. A
// source in Options.FailSources fails.
func (f *FakeCore) SearchContent(ctx context.Context, q content.Query) (*content.SearchResult, error) {
	if err := f.wait(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	err := f.opts.ContentErr
	failing := slices.Clone(f.opts.FailSources)
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if !slices.Contains(content.ProjectTypes(), q.Type) {
		return nil, fmt.Errorf("未知的资源类型：%q", q.Type)
	}
	sources := content.Sources()
	if q.Source != content.AllSources {
		if !slices.Contains(sources, q.Source) {
			return nil, fmt.Errorf("未知的资源平台：%q", q.Source)
		}
		sources = []content.Source{q.Source}
	}
	res := &content.SearchResult{Projects: []content.Project{}}
	if q.Type == content.Map {
		if q.Source == content.Modrinth {
			return res, nil
		}
		sources = []content.Source{content.CurseForge}
	}
	limit := q.Limit
	if limit <= 0 {
		limit = content.DefaultLimit
	}
	limit = min(limit, content.MaxLimit)
	offset := max(q.Offset, 0)
	var pages [][]*fakeProject // in the order of content.Sources: Modrinth's first
	for _, src := range sources {
		if slices.Contains(failing, src) {
			res.Failed = append(res.Failed, content.SourceError{Source: src, Message: "连接超时（模拟故障）"})
			continue
		}
		var hits []*fakeProject
		for _, p := range f.projects {
			if p.Source == src && p.matches(q) {
				hits = append(hits, p)
			}
		}
		sortProjects(hits, q)
		res.Total += len(hits)
		start := min(offset, len(hits))
		end := min(start+limit, len(hits))
		res.HasMore = res.HasMore || end < len(hits)
		pages = append(pages, hits[start:end])
	}
	if len(pages) == 0 {
		return nil, fmt.Errorf("无法连接 %s（模拟故障）", sources[0].Name())
	}
	for _, p := range mergePages(pages, q.Sort) {
		res.Projects = append(res.Projects, p.clone())
	}
	return res, nil
}

// mergePages merges one page of each source, interleaved for SortRelevance
// and otherwise in the order of s. A project sharing a content.DedupKeys key
// with a kept project of another source is left out, the first page's
// (Modrinth's) winning; projects of one source all stay.
func mergePages(pages [][]*fakeProject, s content.Sort) []*fakeProject {
	owner := map[string]content.Source{} // the source of the kept projects with a key
	keep := func(p *fakeProject) bool {
		keys := content.DedupKeys(p.Project)
		if slices.ContainsFunc(keys, func(k string) bool {
			src, ok := owner[k]
			return ok && src != p.Source
		}) {
			return false
		}
		for _, k := range keys {
			owner[k] = p.Source
		}
		return true
	}
	for _, p := range pages[0] {
		keep(p)
	}
	var out []*fakeProject
	for i := 0; ; i++ {
		more := false
		for n, page := range pages {
			if i >= len(page) {
				continue
			}
			more = true
			p := page[i]
			if n > 0 && !keep(p) {
				continue
			}
			out = append(out, p)
		}
		if !more {
			break
		}
	}
	if s != content.SortRelevance {
		// Stable: on a tie the interleaved order, Modrinth's first, stays.
		slices.SortStableFunc(out, func(a, b *fakeProject) int { return compareBy(s, a, b) })
	}
	return out
}

// compareBy orders a before b when it comes first under s, an explicit sort.
func compareBy(s content.Sort, a, b *fakeProject) int {
	switch s {
	case content.SortUpdated:
		return b.Updated.Compare(a.Updated)
	case content.SortNewest:
		return b.Created.Compare(a.Created)
	}
	return cmp.Compare(b.Downloads, a.Downloads)
}

// ContentCategories returns the demo category tree of t.
func (f *FakeCore) ContentCategories(ctx context.Context, t content.ProjectType) ([]content.Category, error) {
	if err := f.wait(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	err := f.opts.ContentErr
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if !slices.Contains(content.ProjectTypes(), t) {
		return nil, fmt.Errorf("未知的资源类型：%q", t)
	}
	return slices.Clone(demoCategories(t)), nil
}

// ContentFiles lists a demo project's files, newest first: one per game
// version and loader, and for some mods a beta. A file without loaders (a
// resource pack, shader or data pack) matches any loader. A t other than the
// project's type is an error, to catch front ends that mix them up.
func (f *FakeCore) ContentFiles(ctx context.Context, source content.Source, t content.ProjectType, projectID, gameVersion string, loader modloader.Kind) ([]content.File, error) {
	if err := f.wait(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	err := f.opts.ContentErr
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	p := f.findProject(source, projectID)
	if p == nil || p.Type != t {
		return nil, fmt.Errorf("找不到%s %s/%s", t.Name(), source, projectID)
	}
	out := []content.File{}
	for _, file := range p.files() {
		if gameVersion != "" && !slices.Contains(file.GameVersions, gameVersion) {
			continue
		}
		if loader != modloader.Vanilla && len(file.Loaders) > 0 && !slices.Contains(file.Loaders, loader) {
			continue
		}
		out = append(out, file)
	}
	return out, nil
}

// Image returns a 64×64 PNG drawn from url, the same for the same url. It
// fetches nothing.
func (f *FakeCore) Image(ctx context.Context, url string) ([]byte, error) {
	if err := f.wait(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	err := f.opts.ImageErr
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if url == "" {
		return nil, errors.New("图片地址为空")
	}
	return demoIcon(url)
}

// Worlds returns the instance's saves from Options.InitialWorlds (or the
// demo saves); an instance made later has none.
func (f *FakeCore) Worlds(ctx context.Context, instanceID string) ([]string, error) {
	if err := f.wait(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.opts.WorldsErr != nil {
		return nil, f.opts.WorldsErr
	}
	if _, ok := f.instanceLocked(instanceID); !ok {
		return nil, fmt.Errorf("找不到实例：%s", instanceID)
	}
	return slices.Clone(f.worlds[instanceID]), nil
}

// InstallContent starts a simulated install of req.File. It fails its task
// at the first step for what Core checks up front (unknown instance, a
// modpack or unknown type, a data pack without a known world, a file without
// a download URL) and partway for Options.FailFiles. InstallHistory lists
// the installs that succeeded.
func (f *FakeCore) InstallContent(req core.ContentRequest) task.ID {
	return f.startScript("content", "安装 "+cmp.Or(req.File.DisplayName, req.File.FileName), f.contentScript(req))
}

func (f *FakeCore) contentScript(req core.ContentRequest) []scriptStep {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.instanceLocked(req.InstanceID); !ok {
		return failScript("instance.not-found", "找不到实例："+req.InstanceID)
	}
	switch req.Type {
	case content.Map:
		if req.File.Source != content.CurseForge {
			return failScript("content.bad-source", "地图仅支持 CurseForge")
		}
	case content.Mod, content.ResourcePack, content.Shader:
	case content.Datapack:
		if req.World == "" {
			return failScript("content.world-required", "安装数据包需要选择存档")
		}
		if !slices.Contains(f.worlds[req.InstanceID], req.World) {
			return failScript("content.world-not-found", "找不到存档："+req.World)
		}
	case content.Modpack:
		return failScript("content.bad-type", "整合包需要作为新实例安装")
	default:
		return failScript("content.bad-type", fmt.Sprintf("未知的资源类型：%q", req.Type))
	}
	if req.File.URL == "" {
		return failScript("content.no-download-url", "作者不允许第三方下载这个文件，请到项目页面手动下载")
	}
	items := 1
	if req.Type != content.Map && req.WithDependencies {
		for _, d := range req.File.Dependencies {
			if d.Required {
				items++
			}
		}
	}
	rec := req
	rec.File = cloneFile(req.File)
	return downloadScript(items, max(req.File.Size, 1)*int64(items), 0, f.failFiles[req.File.ID], func() {
		f.installed = append(f.installed, rec)
		if rec.Type == content.Map {
			worlds := f.worlds[rec.InstanceID]
			base := strings.TrimSuffix(rec.File.FileName, ".zip")
			name := base
			for i := 2; slices.Contains(worlds, name); i++ {
				name = fmt.Sprintf("%s (%d)", base, i)
			}
			f.worlds[rec.InstanceID] = append(worlds, name)
			return
		}
		f.recordLocalLocked(rec)
	})
}

// InstallHistory returns the requests of the InstallContent tasks that
// succeeded, in order.
func (f *FakeCore) InstallHistory() []core.ContentRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]core.ContentRequest, len(f.installed))
	for i, r := range f.installed {
		r.File = cloneFile(r.File)
		out[i] = r
	}
	return out
}

// InstallModpack starts a simulated install of a demo modpack file, or of a
// local .mrpack or .zip (taken as a Fabric pack for 1.21.1). On success it
// installs the pack's game and loader versions and adds a new instance named
// after the pack.
func (f *FakeCore) InstallModpack(req core.ModpackRequest) task.ID {
	name, script := f.modpackScript(req)
	return f.startScript("modpack", name, script)
}

func (f *FakeCore) modpackScript(req core.ModpackRequest) (string, []scriptStep) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var title, slug, game string
	loader := modloader.Vanilla
	var fail *event.ErrorInfo
	if req.Path != "" {
		base := req.Path[strings.LastIndexAny(req.Path, `/\`)+1:] // a Windows path on any OS
		ext := path.Ext(base)
		if e := strings.ToLower(ext); e != ".mrpack" && e != ".zip" {
			return "安装整合包 " + base, failScript("modpack.bad-file", "不是整合包文件："+base)
		}
		title = strings.TrimSuffix(base, ext)
		slug, game, loader = slugOf(title), "1.21.1", modloader.Fabric
	} else {
		p := f.findProject(req.Source, req.ProjectID)
		if p == nil || p.Type != content.Modpack {
			return "安装整合包", failScript("modpack.not-found", fmt.Sprintf("找不到整合包 %s/%s", req.Source, req.ProjectID))
		}
		name := "安装整合包 " + cmp.Or(req.InstanceName, p.Title)
		files := p.files()
		i := slices.IndexFunc(files, func(file content.File) bool { return file.ID == req.FileID })
		if i < 0 {
			return name, failScript("modpack.not-found", "找不到整合包文件："+req.FileID)
		}
		if files[i].URL == "" {
			return name, failScript("content.no-download-url", "作者不允许第三方下载这个文件，请到项目页面手动下载")
		}
		title, slug, game = p.Title, p.Slug, files[i].GameVersions[0]
		if len(files[i].Loaders) > 0 {
			loader = files[i].Loaders[0]
		}
		fail = f.failFiles[req.FileID]
	}
	name := "安装整合包 " + cmp.Or(req.InstanceName, title)
	versionID := game
	if loader != modloader.Vanilla {
		builds := demoLoaderVersions(loader, game)
		i := slices.IndexFunc(builds, func(v modloader.Version) bool { return v.Stable })
		if i < 0 {
			return name, failScript("modloader.version-not-found", fmt.Sprintf("%s 没有适用于 Minecraft %s 的版本", loader.Name(), game))
		}
		versionID = modloader.VersionID(game, builds[i])
	}
	return name, downloadScript(64, 380<<20, 2, fail, func() {
		f.markVersionLocked(game, "")
		if versionID != game {
			f.markVersionLocked(versionID, game)
		}
		f.newInstanceLocked(slug, cmp.Or(req.InstanceName, title), versionID)
	})
}

// SetContentErr sets or (with nil) clears the error SearchContent,
// ContentCategories and ContentFiles return.
func (f *FakeCore) SetContentErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opts.ContentErr = err
}

func (f *FakeCore) findProject(src content.Source, id string) *fakeProject {
	for _, p := range f.projects {
		if p.Source == src && p.ID == id {
			return p
		}
	}
	return nil
}

func defaultWorlds() map[string][]string {
	return map[string][]string{
		"inst-1.21.4": {"新的世界", "红石实验室", "生存服务器备份"},
		"inst-1.20.1": {"模组生存", "空岛挑战"},
	}
}

func cloneFile(f content.File) content.File {
	f.GameVersions = slices.Clone(f.GameVersions)
	f.Loaders = slices.Clone(f.Loaders)
	f.Dependencies = slices.Clone(f.Dependencies)
	return f
}

// fakeProject is a demo project and what the fake needs besides
// content.Project. Projects never change after New.
type fakeProject struct {
	content.Project
	deps  []string // IDs of required dependencies on the same source
	noURL bool     // the author does not allow third-party downloads
}

// demoSummaryTranslations supplies realistic English original summaries and
// MCIM-style Chinese translations for selected demo projects so GUI tests and
// demo runs exercise both translated and untranslated items.
var demoSummaryTranslations = map[string]struct{ summary, summaryZH string }{
	"sodium": {
		summary:   "A high-performance rendering engine replacement for Minecraft, which greatly improves frame rates and reduces micro-stutter.",
		summaryZH: "适用于 Minecraft 的高性能渲染引擎替换模组，大幅提高帧率并减少微卡顿。",
	},
	"jei": {
		summary:   "View Items and Recipes",
		summaryZH: "查看物品与合成配方",
	},
	"create": {
		summary:   "Building Tools and Aesthetic Technology",
		summaryZH: "用齿轮、传送带与动力装置建造自动化工厂",
	},
	"fabulously-optimized": {
		summary:   "A simple Minecraft modpack focusing on performance and graphics enhancements.",
		summaryZH: "开箱即用的性能优化整合包，玩法与原版一致",
	},
}

func (p *fakeProject) clone() content.Project {
	cp := p.Project
	cp.Categories = slices.Clone(p.Categories)
	cp.Loaders = slices.Clone(p.Loaders)
	cp.GameVersions = slices.Clone(p.GameVersions)
	if tr, ok := demoSummaryTranslations[cp.Slug]; ok {
		cp.Summary = tr.summary
		cp.SummaryZH = tr.summaryZH
	}
	return cp
}

func (p *fakeProject) matches(q content.Query) bool {
	if p.Type != q.Type {
		return false
	}
	if q.GameVersion != "" && !slices.Contains(p.GameVersions, q.GameVersion) {
		return false
	}
	if q.Loader != modloader.Vanilla && (p.Type == content.Mod || p.Type == content.Modpack) && !slices.Contains(p.Loaders, q.Loader) {
		return false
	}
	if q.Category != "" && !inCategory(p.Type, p.Categories, q.Category) {
		return false
	}
	hay := strings.ToLower(strings.Join([]string{p.Title, p.TitleZh, p.Slug, p.Summary, p.Author}, "\n"))
	for _, w := range strings.Fields(strings.ToLower(q.Text)) {
		if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}

// titleMatch reports whether text is in the project's names.
func (p *fakeProject) titleMatch(text string) bool {
	text = strings.ToLower(strings.TrimSpace(text))
	return text != "" && strings.Contains(strings.ToLower(p.Title+"\n"+p.TitleZh+"\n"+p.Slug), text)
}

func sortProjects(ps []*fakeProject, q content.Query) {
	slices.SortStableFunc(ps, func(a, b *fakeProject) int {
		var c int
		switch q.Sort {
		case content.SortUpdated:
			c = b.Updated.Compare(a.Updated)
		case content.SortNewest:
			c = b.Created.Compare(a.Created)
		case content.SortRelevance:
			if am, bm := a.titleMatch(q.Text), b.titleMatch(q.Text); am != bm {
				if am {
					return -1
				}
				return 1
			}
		}
		return cmp.Or(c, cmp.Compare(b.Downloads, a.Downloads), cmp.Compare(a.Title, b.Title), cmp.Compare(a.ID, b.ID))
	})
}

// files are the project's files, newest first.
func (p *fakeProject) files() []content.File {
	h := demoHash(string(p.Source), p.ID)
	major, minor, patch := 1+int(h%4), 4+int(h/4%7), int(h/28%12)
	loaders := p.Loaders
	if len(loaders) == 0 {
		loaders = []modloader.Kind{modloader.Vanilla}
	}
	newest := p.Updated
	var out []content.File
	if p.Type == content.Mod && h%3 == 0 && len(p.GameVersions) > 0 {
		out = append(out, p.file(fmt.Sprintf("%d.%d.%d-beta.1", major, minor, patch+1), p.GameVersions[0], loaders[0], content.Beta, newest))
		newest = newest.Add(-24 * time.Hour)
	}
	for gi, game := range p.GameVersions {
		ver := fmt.Sprintf("%d.%d.%d", major, minor-gi, patch)
		for li, l := range loaders {
			out = append(out, p.file(ver, game, l, content.Release, newest.Add(-time.Duration(gi*40*24+li)*time.Hour)))
		}
	}
	slices.SortStableFunc(out, func(a, b content.File) int { return b.Published.Compare(a.Published) })
	return out
}

func (p *fakeProject) file(ver, game string, loader modloader.Kind, ch content.Channel, published time.Time) content.File {
	id := sourceID(p.Source, 4_000_000, 2_000_000, p.ID, ver, game, string(loader))
	h := demoHash(id)
	ext, size := ".zip", int64(1_000_000+h%60_000_000)
	switch p.Type {
	case content.Mod:
		ext, size = ".jar", int64(60_000+h%6_000_000)
	case content.Modpack:
		size = int64(40_000 + h%2_000_000)
		if p.Source == content.Modrinth {
			ext = ".mrpack"
		}
	case content.Datapack:
		size = int64(50_000 + h%3_000_000)
	case content.Shader:
		size = int64(200_000 + h%2_000_000)
	}
	name, display := p.Slug+"-"+ver, p.Title+" "+ver
	file := content.File{
		Source:        p.Source,
		ProjectID:     p.ID,
		ID:            id,
		VersionNumber: ver + "+" + game,
		GameVersions:  []string{game},
		Size:          size,
		Channel:       ch,
		Published:     published,
	}
	if loader != modloader.Vanilla {
		name += "-" + string(loader)
		display += " " + loader.Name()
		file.Loaders = []modloader.Kind{loader}
	}
	file.FileName = name + "+mc" + game + ext
	file.DisplayName = display
	sum1 := sha1.Sum([]byte(id))
	file.SHA1 = hex.EncodeToString(sum1[:])
	if p.Source == content.Modrinth {
		sum512 := sha512.Sum512([]byte(id))
		file.SHA512 = hex.EncodeToString(sum512[:])
	}
	if !p.noURL {
		if p.Source == content.Modrinth {
			file.URL = "https://cdn.modrinth.com/data/" + p.ID + "/versions/" + id + "/" + file.FileName
		} else {
			file.URL = "https://edge.forgecdn.net/files/" + id[:4] + "/" + strings.TrimLeft(id[4:], "0") + "/" + file.FileName
		}
	}
	for _, d := range p.deps {
		file.Dependencies = append(file.Dependencies, content.Dependency{Source: p.Source, ProjectID: d, Required: true})
	}
	return file
}

func demoHash(parts ...string) uint64 {
	h := fnv.New64a()
	for _, s := range parts {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	return h.Sum64()
}

const base62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// sourceID makes an ID in the source's style from key: eight base62
// characters for Modrinth, a number in [lo, lo+span) for CurseForge.
func sourceID(src content.Source, lo, span uint64, key ...string) string {
	h := demoHash(append([]string{string(src)}, key...)...)
	if src == content.CurseForge {
		return strconv.FormatUint(lo+h%span, 10)
	}
	b := make([]byte, 8)
	for i := range b {
		b[i] = base62[h%62]
		h /= 62
	}
	return string(b)
}

func pageURL(src content.Source, t content.ProjectType, slug string) string {
	if src == content.Modrinth {
		return "https://modrinth.com/" + string(t) + "/" + slug
	}
	class := map[content.ProjectType]string{
		content.Mod:          "mc-mods",
		content.Modpack:      "modpacks",
		content.Datapack:     "data-packs",
		content.ResourcePack: "texture-packs",
		content.Shader:       "shaders",
		content.Map:          "worlds",
	}[t]
	return "https://www.curseforge.com/minecraft/" + class + "/" + slug
}

func iconURL(src content.Source, id string) string {
	if src == content.Modrinth {
		return "https://cdn.modrinth.com/data/" + id + "/icon.png"
	}
	return "https://media.forgecdn.net/avatars/thumbnails/" + id + "/64/64/icon.png"
}

func slugOf(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(title) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	return cmp.Or(strings.TrimSuffix(b.String(), "-"), "modpack")
}

var iconColors = []color.NRGBA{
	{0x2f, 0x80, 0xed, 0xff}, {0x10, 0xb9, 0x81, 0xff}, {0xf5, 0x9e, 0x0b, 0xff}, {0xef, 0x44, 0x44, 0xff},
	{0x8b, 0x5c, 0xf6, 0xff}, {0x06, 0xb6, 0xd4, 0xff}, {0x65, 0xa3, 0x0d, 0xff}, {0xdb, 0x27, 0x77, 0xff},
}

// demoIcon draws a symmetric 5×5 pattern, like an identicon, from key.
func demoIcon(key string) ([]byte, error) {
	h := demoHash(key)
	fg := iconColors[h%uint64(len(iconColors))]
	bg := color.NRGBA{0xf3, 0xf4, 0xf6, 0xff}
	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for y := range 64 {
		for x := range 64 {
			img.SetNRGBA(x, y, bg)
		}
	}
	for row := range 5 {
		for col := range 3 {
			if h>>(8+row*3+col)&1 == 0 {
				continue
			}
			for _, c := range []int{col, 4 - col} {
				for y := 2 + row*12; y < 2+(row+1)*12; y++ {
					for x := 2 + c*12; x < 2+(c+1)*12; x++ {
						img.SetNRGBA(x, y, fg)
					}
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// demoFailingFileID is the newest file of the "Better Leaves" demo resource
// pack, whose install DemoOptions makes fail.
func demoFailingFileID() string {
	for _, p := range demoProjects(0) {
		if p.Slug == "better-leaves" {
			return p.files()[0].ID
		}
	}
	return ""
}
