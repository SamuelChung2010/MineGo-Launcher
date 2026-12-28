package fakecore

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/SamuelChung2010/MineGo/core/content"
	"github.com/SamuelChung2010/MineGo/core/modloader"
)

// The demo projects are real, well-known projects so that the GUI looks
// believable; their IDs, numbers, dates and files are made up, and the
// summaries are MineGo's own words. Nothing here is fetched.

const (
	mr  = content.Modrinth
	cf  = content.CurseForge
	fab = modloader.Fabric
	qui = modloader.Quilt
	frg = modloader.Forge
	neo = modloader.NeoForge
)

// Game version lists, newest first. Never modified.
var (
	gvNew  = []string{"1.21.4", "1.21.1", "1.20.1"}
	gvWide = []string{"1.21.4", "1.21.1", "1.20.1", "1.19.4"}
	gvAll  = []string{"1.21.4", "1.21.1", "1.20.1", "1.19.4", "1.12.2"}
)

func ss(s ...string) []string                 { return s }
func ls(k ...modloader.Kind) []modloader.Kind { return k }

// demoEntry is one row of the demo tables.
type demoEntry struct {
	src       content.Source
	slug      string
	title     string
	titleZh   string
	author    string
	summary   string
	cats      []string         // unified category IDs
	loaders   []modloader.Kind // mods and modpacks only
	games     []string         // newest first
	downloads int64
	updated   int      // days before demoEpoch
	deps      []string // slugs of required dependencies on the same source
}

var demoMods = []demoEntry{
	{mr, "sodium", "Sodium", "钠", "CaffeineMC", "全新的渲染引擎，大幅提高帧率并减少卡顿", ss("optimization"), ls(fab, neo, qui), gvWide, 98_400_000, 6, nil},
	{mr, "fabric-api", "Fabric API", "Fabric API", "FabricMC", "大多数 Fabric 模组都需要的核心支持库", ss("library"), ls(fab), gvWide, 121_000_000, 3, nil},
	{mr, "iris", "Iris Shaders", "鸢尾花光影", "coderbot", "与 Sodium 兼容的光影加载器，支持 OptiFine 格式的光影包", ss("utility", "decoration"), ls(fab, neo, qui), gvWide, 72_300_000, 9, ss("sodium")},
	{mr, "lithium", "Lithium", "锂", "CaffeineMC", "优化游戏逻辑与服务器性能，不改变原版机制", ss("optimization"), ls(fab, neo, qui), gvWide, 61_800_000, 14, nil},
	{mr, "modmenu", "Mod Menu", "模组菜单", "Prospector", "在游戏内查看、搜索与配置已安装的模组", ss("utility"), ls(fab, qui), gvWide, 52_100_000, 21, ss("fabric-api")},
	{mr, "cloth-config", "Cloth Config API", "Cloth Config API", "shedaniel", "供其他模组生成配置界面的支持库", ss("library"), ls(fab, frg, neo, qui), gvWide, 70_400_000, 30, nil},
	{mr, "terralith", "Terralith", "Terralith 地形", "Stardust Labs", "近百种新生物群系，全部用原版方块打造", ss("worldgen", "biomes"), ls(fab, frg, neo, qui), gvNew, 15_200_000, 45, nil},
	{mr, "farmers-delight", "Farmer's Delight", "农夫乐事", "vectorwing", "扩充农耕与烹饪：新作物、厨具与上百种料理", ss("food"), ls(frg, neo, fab), gvNew, 40_700_000, 18, nil},
	{cf, "jei", "Just Enough Items (JEI)", "物品管理器", "mezz", "查看物品与合成配方，也能显示各模组机器的配方", ss("utility"), ls(frg, neo, fab), gvAll, 384_000_000, 4, nil},
	{cf, "create", "Create", "机械动力", "simibubi", "用齿轮、传送带与动力装置建造自动化工厂", ss("technology", "automation"), ls(frg, neo), ss("1.21.1", "1.20.1", "1.19.4"), 112_000_000, 11, nil},
	{cf, "applied-energistics-2", "Applied Energistics 2", "应用能源 2", "TeamAE2", "把物品数字化存入 ME 网络，并自动合成", ss("storage", "technology"), ls(frg, neo), ss("1.21.1", "1.20.1", "1.19.4", "1.12.2"), 93_500_000, 27, nil},
	{cf, "the-twilight-forest", "The Twilight Forest", "暮色森林", "Benimatic", "进入充满 Boss 与地下城的奇幻维度", ss("dimensions", "adventure"), ls(frg, neo), ss("1.21.1", "1.20.1", "1.19.4", "1.12.2"), 51_600_000, 35, nil},
	{cf, "waystones", "Waystones", "传送石碑", "BlayTheNinth", "在激活过的石碑之间传送", ss("transportation"), ls(frg, neo, fab), gvWide, 81_200_000, 8, ss("balm")},
	{cf, "balm", "Balm", "Balm", "BlayTheNinth", "BlayTheNinth 各模组共用的跨加载器支持库", ss("library"), ls(frg, neo, fab), gvWide, 74_900_000, 8, nil},
	{cf, "xaeros-minimap", "Xaero's Minimap", "Xaero 的小地图", "xaero96", "原版风格的小地图、路径点与实体雷达", ss("information"), ls(frg, neo, fab), gvAll, 90_300_000, 12, nil},
	// Listed on both platforms: a search of both shows Modrinth's only.
	{cf, "fabric-api", "Fabric API", "Fabric API", "modmuss50", "大多数 Fabric 模组都需要的核心支持库", ss("library"), ls(fab), gvWide, 160_000_000, 3, nil},
}

var demoModpacks = []demoEntry{
	{mr, "fabulously-optimized", "Fabulously Optimized", "极致优化", "robotkoer", "开箱即用的性能优化整合包，玩法与原版一致", ss("optimization", "lightweight"), ls(fab), gvNew, 12_600_000, 5, nil},
	{mr, "simply-optimized", "Simply Optimized", "简单优化", "JustAlittleWolf", "只装性能优化模组的轻量整合包", ss("optimization", "lightweight"), ls(fab, qui), gvNew, 4_100_000, 16, nil},
	{mr, "cobblemon-modpack", "Cobblemon Official Modpack", "Cobblemon 官方整合包", "Cobblemon", "收集、培养生物并与它们一起对战", ss("adventure", "multiplayer"), ls(fab), ss("1.21.1", "1.20.1"), 6_900_000, 24, nil},
	{cf, "all-the-mods-9", "All the Mods 9", "ATM9", "ATMTeam", "四百多个模组的大型综合整合包，终局目标是建造 ATM 之星", ss("kitchen-sink", "quests"), ls(frg), ss("1.20.1"), 9_300_000, 13, nil},
	{cf, "rlcraft", "RLCraft", "RLCraft 硬核生存", "Shivaxi", "极度硬核的生存冒险：口渴、体温、巨龙与地狱般的难度", ss("hardcore", "adventure"), ls(frg), ss("1.12.2"), 22_400_000, 120, nil},
	{cf, "better-mc-fabric", "Better MC [FABRIC] - BMC4", "更好的 MC [Fabric]", "SharkieFPS", "增强原版的冒险、探索与生物群系", ss("adventure", "exploration"), ls(fab), ss("1.21.1", "1.20.1"), 7_800_000, 19, nil},
	{cf, "prominence-2", "Prominence II RPG", "Prominence II 角色扮演", "LunaPixelStudios", "以职业、任务与 Boss 战为核心的 RPG 整合包", ss("adventure", "magic", "quests"), ls(fab), ss("1.20.1"), 5_500_000, 33, nil},
	{cf, "skyfactory-4", "SkyFactory 4", "天空工厂 4", "Darkosto", "从一棵树开始的空岛科技整合包", ss("skyblock", "technology"), ls(frg), ss("1.12.2"), 11_900_000, 400, nil},
	{cf, "all-the-mods-10", "All the Mods 10", "ATM10", "ATMTeam", "NeoForge 上的大型综合整合包，终局目标依旧是 ATM 之星", ss("kitchen-sink", "quests"), ls(neo), ss("1.21.1"), 6_200_000, 2, nil},
	{cf, "better-mc-forge", "Better MC [FORGE] - BMC4", "更好的 MC [Forge]", "SharkieFPS", "增强原版的冒险、探索与生物群系（Forge 版）", ss("adventure", "exploration"), ls(frg), ss("1.20.1"), 10_400_000, 9, nil},
}

var demoDatapacks = []demoEntry{
	{mr, "incendium", "Incendium", "下界重塑", "Stardust Labs", "全面改造下界的生物群系、结构与战利品", ss("worldgen"), nil, gvNew, 3_400_000, 26, nil},
	{mr, "nullscape", "Nullscape", "末地重塑", "Stardust Labs", "为末地带来壮观的新地形", ss("worldgen"), nil, gvNew, 2_100_000, 31, nil},
	{mr, "tectonic", "Tectonic", "构造地形", "Apollo", "更宏大的山脉、峡谷与海岸", ss("worldgen"), nil, gvNew, 4_700_000, 7, nil},
	{mr, "dungeons-and-taverns", "Dungeons and Taverns", "地牢与酒馆", "nholy", "在世界中加入新的地牢、酒馆与村庄变体", ss("worldgen", "adventure"), nil, gvNew, 3_000_000, 15, nil},
	{mr, "structory", "Structory", "Structory 结构", "Stardust Labs", "在世界各处加入与地形融为一体的废墟与小型建筑", ss("worldgen", "structures"), nil, gvNew, 2_600_000, 22, nil},
	{mr, "structory-towers", "Structory: Towers", "Structory：高塔", "Stardust Labs", "在世界中加入多种风格的高塔", ss("structures"), nil, gvNew, 1_200_000, 40, nil},
	{cf, "blazeandcaves-advancements-pack", "BlazeandCave's Advancements Pack", "BlazeandCave 进度包", "BlazeandCave", "新增上千个进度，记录你的每一项成就", nil, nil, gvAll, 890_000, 48, nil},
	{cf, "william-wythers-overhauled-overworld", "William Wythers' Overhauled Overworld", "威廉·威瑟斯的主世界大修", "William_Wythers", "重塑主世界的生物群系、地形与树木", ss("worldgen", "biomes"), nil, gvNew, 2_900_000, 28, nil},
	{cf, "hopo-better-mineshafts", "Hopo Better Mineshafts", "更好的废弃矿井", "Hopo", "让废弃矿井更丰富、也更危险", ss("structures"), nil, gvWide, 1_500_000, 55, nil},
	{cf, "hopo-better-ruined-portals", "Hopo Better Ruined Portals", "更好的废弃传送门", "Hopo", "为废弃传送门加入更多样式与战利品", ss("structures"), nil, gvWide, 1_100_000, 63, nil},
}

var demoResourcePacks = []demoEntry{
	{mr, "faithful-32x", "Faithful 32x", "Faithful 32x", "Faithful Resource Pack", "保持原版风格的 32x 高清材质", ss("vanilla-like", "32x"), nil, gvAll, 9_200_000, 10, nil},
	{mr, "default-dark-mode", "Default Dark Mode", "默认深色模式", "nebulr", "把游戏界面换成深色主题", ss("gui"), nil, gvWide, 2_900_000, 12, nil},
	{mr, "better-leaves", "Better Leaves", "更好的树叶", "Motschen", "更茂密、更立体的树叶", ss("tweaks", "16x"), nil, gvWide, 2_400_000, 17, nil},
	{mr, "xalis-enchanted-books", "Xali's Enchanted Books", "Xali 的附魔书", "Xali", "按附魔种类区分附魔书的外观", ss("tweaks"), nil, gvNew, 1_900_000, 37, nil},
	{mr, "faithful-64x", "Faithful 64x", "Faithful 64x", "Faithful Resource Pack", "Faithful 32x 的 64x 版本，细节更丰富", ss("vanilla-like", "64x"), nil, gvWide, 3_100_000, 10, nil},
	{cf, "fresh-animations", "Fresh Animations", "新鲜动画", "FreshLX", "为生物加入流畅自然的动画", ss("animated", "vanilla-like"), nil, gvNew, 8_100_000, 6, nil},
	{cf, "bare-bones", "Bare Bones", "极简骨架", "RobotPants", "简洁扁平、色彩明快的材质", ss("simplistic", "16x"), nil, gvWide, 3_800_000, 52, nil},
	{cf, "sphax-purebdcraft", "Sphax PureBDCraft", "Sphax 漫画风", "BDcraft", "漫画风格的高分辨率材质", ss("64x", "128x"), nil, gvAll, 6_600_000, 60, nil},
	{cf, "john-smith-legacy", "John Smith Legacy", "约翰·史密斯传承", "JSL Team", "中世纪风格的 32x 材质", ss("medieval", "32x"), nil, gvAll, 4_200_000, 75, nil},
	{cf, "mizunos-16-craft", "Mizuno's 16 Craft", "Mizuno 的 16 Craft", "Mizuno", "柔和细腻的 16x 材质，配有全新的界面与天空", ss("themed", "16x"), nil, gvWide, 3_500_000, 47, nil},
}

var demoShaders = []demoEntry{
	{mr, "complementary-reimagined", "Complementary Shaders - Reimagined", "互补光影：重构", "EminGT", "兼顾原版风格与画面表现的光影", ss("vanilla-like", "medium", "atmosphere", "shadows"), nil, gvAll, 14_800_000, 8, nil},
	{mr, "complementary-unbound", "Complementary Shaders - Unbound", "互补光影：无界", "EminGT", "更绚丽的光照与天空效果", ss("realistic", "high", "atmosphere", "colored-lighting"), nil, gvAll, 9_700_000, 8, nil},
	{mr, "bsl-shaders", "BSL Shaders", "BSL 光影", "capttatsu", "明亮通透、可高度自定义的经典光影", ss("realistic", "medium", "bloom", "shadows"), nil, gvAll, 12_100_000, 46, nil},
	{mr, "makeup-ultra-fast-shaders", "MakeUp - Ultra Fast", "MakeUp 超快光影", "XavierFST", "低配电脑也能流畅运行的光影", ss("vanilla-like", "low", "shadows"), nil, gvAll, 5_300_000, 20, nil},
	{mr, "photon-shader", "Photon Shader", "Photon 光影", "SixthSurge", "注重真实光照与大气散射的光影", ss("realistic", "high", "atmosphere", "reflections", "pbr"), nil, gvWide, 3_900_000, 29, nil},
	{mr, "rethinking-voxels", "Rethinking Voxels", "体素重想", "gri573", "基于体素的彩色光照与阴影", ss("fantasy", "high", "colored-lighting"), nil, gvWide, 1_700_000, 34, nil},
	{mr, "solas-shader", "Solas Shader", "Solas 光影", "Septonious", "梦幻的天空与体积云", ss("fantasy", "medium", "atmosphere", "bloom"), nil, gvWide, 2_600_000, 41, nil},
	{mr, "bliss-shader", "Bliss Shader", "Bliss 光影", "X0nk", "电影般的色调与体积光", ss("realistic", "high", "atmosphere", "bloom"), nil, gvWide, 4_400_000, 13, nil},
	{cf, "sildurs-vibrant-shaders", "Sildur's Vibrant Shaders", "Sildur 鲜艳光影", "Sildurs", "色彩鲜艳、支持版本齐全的老牌光影", ss("realistic"), nil, gvAll, 7_400_000, 90, nil},
	{cf, "chocapic13-shaders", "Chocapic13's Shaders", "Chocapic13 光影", "Chocapic13", "性能与画质兼顾的老牌光影", ss("realistic"), nil, gvAll, 6_100_000, 150, nil},
}

// demoNoIcon lists the demo projects without an icon; demoNoURL those whose
// files have no download URL.
var (
	demoNoIcon = []string{"cobblemon-modpack", "blazeandcaves-advancements-pack"}
	demoNoURL  = []string{"chocapic13-shaders"}
)

// sampleLoaders are the loaders of generated mods and modpacks, in turn.
var sampleLoaders = [][]modloader.Kind{{fab}, {frg, neo}, {fab, qui}, {neo}}

// demoProjects builds the demo projects of every type, each followed by
// extra generated ones.
func demoProjects(extra int) []*fakeProject {
	tables := []struct {
		t       content.ProjectType
		entries []demoEntry
	}{
		{content.Mod, demoMods},
		{content.Modpack, demoModpacks},
		{content.Datapack, demoDatapacks},
		{content.ResourcePack, demoResourcePacks},
		{content.Shader, demoShaders},
		{content.Map, nil},
	}
	var out []*fakeProject
	for ti, tb := range tables {
		for _, e := range tb.entries {
			out = append(out, e.project(tb.t))
		}
		count := extra
		if tb.t == content.Map {
			count += 14
		} // Two samples per category.
		for i := range count {
			out = append(out, generatedProject(tb.t, ti, i))
		}
	}
	return out
}

func (e demoEntry) project(t content.ProjectType) *fakeProject {
	id := sourceID(e.src, 200_000, 900_000, e.slug)
	p := &fakeProject{
		Project: content.Project{
			Source:       e.src,
			ID:           id,
			Slug:         e.slug,
			Type:         t,
			Title:        e.title,
			TitleZh:      e.titleZh,
			Summary:      e.summary,
			Author:       e.author,
			PageURL:      pageURL(e.src, t, e.slug),
			Categories:   e.cats,
			Loaders:      e.loaders,
			GameVersions: e.games,
			Downloads:    e.downloads,
			Updated:      daysAgo(e.updated),
			Created:      daysAgo(e.updated + 200 + int(demoHash(e.slug)%1500)),
		},
		noURL: slices.Contains(demoNoURL, e.slug),
	}
	if !slices.Contains(demoNoIcon, e.slug) {
		p.IconURL = iconURL(e.src, id)
	}
	for _, d := range e.deps {
		p.deps = append(p.deps, sourceID(e.src, 200_000, 900_000, d))
	}
	return p
}

// generatedProject is the i-th generated project of type t, the ti-th type.
func generatedProject(t content.ProjectType, ti, i int) *fakeProject {
	src := []content.Source{mr, cf}[i%2]
	if t == content.Map {
		src = cf
	}
	slug := fmt.Sprintf("sample-%s-%04d", t, i+1)
	id := strconv.Itoa(2_000_000 + ti*1_000_000 + i) // unique, unlike a hash
	if src == mr {
		id = sourceID(src, 0, 0, slug)
	}
	tree := demoCategories(t)
	cats := []string{tree[i/2%len(tree)].ID}
	var loaders []modloader.Kind
	if t == content.Mod || t == content.Modpack {
		loaders = sampleLoaders[i%len(sampleLoaders)]
	}
	zh := t.Name()
	if t == content.Mod {
		zh = " Mod"
	}
	g := i % 3
	p := &fakeProject{
		Project: content.Project{
			Source:       src,
			ID:           id,
			Slug:         slug,
			Type:         t,
			Title:        fmt.Sprintf("Sample %s %04d", typeTitle(t), i+1),
			TitleZh:      fmt.Sprintf("示例%s %04d", zh, i+1),
			Summary:      "用于测试长列表与分页的生成项目",
			Author:       "MineGo",
			PageURL:      pageURL(src, t, slug),
			Categories:   cats,
			Loaders:      loaders,
			GameVersions: gvAll[g : g+3 : g+3],
			Downloads:    int64(max(100, 2_000_000-1_500*i)),
			Updated:      daysAgo(1 + i*7%400),
			Created:      daysAgo(400 + i%900),
		},
	}
	if t == content.Map && i == 2 {
		p.noURL = true
	}
	if i%7 != 6 {
		p.IconURL = iconURL(src, id)
	}
	return p
}

func typeTitle(t content.ProjectType) string {
	switch t {
	case content.Modpack:
		return "Modpack"
	case content.Datapack:
		return "Data Pack"
	case content.ResourcePack:
		return "Resource Pack"
	case content.Shader:
		return "Shader"
	case content.Map:
		return "Map"
	}
	return "Mod"
}
