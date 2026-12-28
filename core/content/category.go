package content

import (
	"fmt"
	"slices"
)

// categoryDef is one unified category and what it is called on each source.
//
// A search for the category matches any of the Modrinth slugs (of the
// category and its children). CurseForge's API needs every category it is
// given (categoryIds is an AND), so matching IDs are searched separately
// and their results are combined.
type categoryDef struct {
	id, name, parent string
	modrinth         []string
	curseforge       []int
}

func def(id, name, parent string, modrinth []string, curseforge ...int) categoryDef {
	return categoryDef{id: id, name: name, parent: parent, modrinth: modrinth, curseforge: curseforge}
}

func mr(slugs ...string) []string { return slugs }

// categoryTables are the unified Chinese category trees (two levels, after
// PCL's), per project type. Modrinth's data packs use its mod categories;
// CurseForge's IDs are those of each type's class (6 mods, 12 resource
// packs, 6552 shaders, 6945 data packs, 4471 modpacks; checked against
// /v1/categories?gameId=432 on 2026-12-11, see testdata). Read-only package
// data; never mutated.
var categoryTables = map[ProjectType][]categoryDef{
	Map: {
		def("adventure", "冒险", "", nil, 248),
		def("creation", "创造", "", nil, 249),
		def("game", "小游戏", "", nil, 250),
		def("parkour", "跑酷", "", nil, 251),
		def("puzzle", "解谜", "", nil, 252),
		def("survival", "生存", "", nil, 253),
		def("modded", "模组地图", "", nil, 4464),
	},
	Mod: {
		def("worldgen", "世界元素", "", mr("worldgen"), 406),
		def("biomes", "生物群系", "worldgen", nil, 407),
		def("dimensions", "维度", "worldgen", nil, 410),
		def("structures", "天然结构", "worldgen", nil, 409),
		def("ores", "矿物与资源", "worldgen", nil, 408),
		def("technology", "科技", "", mr("technology"), 412, 418),
		def("logistics", "管道与物流", "technology", nil, 415),
		def("automation", "自动化", "technology", nil, 4843),
		def("energy", "能源", "technology", nil, 417),
		def("redstone", "红石", "technology", nil, 4558),
		def("processing", "加工", "technology", nil, 413),
		def("farming", "农业", "technology", nil, 416),
		def("magic", "魔法", "", mr("magic"), 419),
		def("adventure", "冒险", "", mr("adventure"), 422, 10775),
		def("mobs", "生物", "", mr("mobs"), 411),
		def("equipment", "装备与工具", "", mr("equipment"), 434),
		def("decoration", "装饰", "", mr("decoration"), 424),
		def("food", "食物与烹饪", "", mr("food"), 436),
		def("storage", "仓储", "", mr("storage"), 420),
		def("transportation", "交通运输", "", mr("transportation"), 414),
		def("game-mechanics", "游戏机制", "", mr("game-mechanics")),
		def("utility", "实用", "", mr("utility"), 5191, 6821),
		def("optimization", "性能优化", "", mr("optimization"), 6814),
		def("information", "信息显示", "", nil, 423),
		def("server", "服务器", "", mr("management"), 435),
		def("economy", "经济", "server", mr("economy")),
		def("minigame", "小游戏", "server", mr("minigame")),
		def("social", "社交", "server", mr("social")),
		def("library", "支持库", "", mr("library"), 421),
		def("addons", "附属", "", nil, 426, 427, 428, 429, 430, 432, 433, 4485, 4545, 4773, 5232, 5314, 6145, 6484, 6954, 7669, 9049, 10754),
		def("misc", "杂项", "", mr("cursed"), 425, 4671, 4906, 5299, 8937, 9026),
	},
	Datapack: {
		def("worldgen", "世界元素", "", mr("worldgen")),
		def("technology", "科技", "", mr("technology"), 6951),
		def("magic", "魔法", "", mr("magic"), 6952),
		def("adventure", "冒险", "", mr("adventure"), 6948),
		def("fantasy", "奇幻", "", nil, 6949),
		def("mobs", "生物", "", mr("mobs")),
		def("equipment", "装备与工具", "", mr("equipment")),
		def("decoration", "装饰", "", mr("decoration")),
		def("food", "食物与烹饪", "", mr("food")),
		def("storage", "仓储", "", mr("storage")),
		def("transportation", "交通运输", "", mr("transportation")),
		def("game-mechanics", "游戏机制", "", mr("game-mechanics")),
		def("utility", "实用", "", mr("utility"), 6953),
		def("optimization", "性能优化", "", mr("optimization")),
		def("server", "服务器", "", mr("management")),
		def("economy", "经济", "server", mr("economy")),
		def("minigame", "小游戏", "server", mr("minigame")),
		def("social", "社交", "server", mr("social")),
		def("library", "支持库", "", mr("library"), 6950),
		def("mod-support", "模组联动", "", nil, 6946),
		def("misc", "杂项", "", mr("cursed"), 6947, 8938),
	},
	ResourcePack: {
		def("resolution", "分辨率", "", nil),
		def("8x", "8x 及以下", "resolution", mr("8x-")),
		def("16x", "16x", "resolution", mr("16x"), 393),
		def("32x", "32x", "resolution", mr("32x"), 394),
		def("48x", "48x", "resolution", mr("48x")),
		def("64x", "64x", "resolution", mr("64x"), 395),
		def("128x", "128x", "resolution", mr("128x"), 396),
		def("256x", "256x", "resolution", mr("256x"), 397),
		def("512x", "512x 及以上", "resolution", mr("512x+"), 398),
		def("style", "风格", "", nil),
		def("vanilla-like", "原版风格", "style", mr("vanilla-like"), 403),
		def("realistic", "写实", "style", mr("realistic"), 400),
		def("simplistic", "简约", "style", mr("simplistic")),
		def("modern", "现代", "style", nil, 401),
		def("medieval", "中世纪", "style", nil, 402),
		def("steampunk", "蒸汽朋克", "style", nil, 399),
		def("themed", "主题", "style", mr("themed")),
		def("animated", "动态", "style", nil, 404),
		def("cursed", "整活", "style", mr("cursed")),
		def("content", "内容", "", nil),
		def("blocks", "方块", "content", mr("blocks")),
		def("items", "物品", "content", mr("items")),
		def("entities", "实体", "content", mr("entities")),
		def("equipment", "装备", "content", mr("equipment")),
		def("combat", "战斗", "content", mr("combat")),
		def("decoration", "装饰", "content", mr("decoration")),
		def("environment", "环境", "content", mr("environment")),
		def("models", "模型", "content", mr("models")),
		def("gui", "界面", "content", mr("gui")),
		def("fonts", "字体", "content", mr("fonts"), 5244),
		def("audio", "音效", "content", mr("audio")),
		def("locale", "语言", "content", mr("locale")),
		def("core-shaders", "核心着色器", "content", mr("core-shaders")),
		def("tweaks", "微调", "", mr("tweaks")),
		def("utility", "实用", "", mr("utility")),
		def("modded", "模组支持", "", mr("modded"), 4465),
		def("misc", "杂项", "", nil, 405, 5193, 8939),
	},
	Shader: {
		def("style", "风格", "", nil),
		def("vanilla-like", "原版风格", "style", mr("vanilla-like"), 6555),
		def("semi-realistic", "半写实", "style", mr("semi-realistic")),
		def("realistic", "写实", "style", mr("realistic"), 6553),
		def("fantasy", "奇幻", "style", mr("fantasy"), 6554),
		def("cartoon", "卡通", "style", mr("cartoon")),
		def("cursed", "整活", "style", mr("cursed")),
		def("features", "特性", "", nil),
		def("atmosphere", "大气", "features", mr("atmosphere")),
		def("bloom", "泛光", "features", mr("bloom")),
		def("colored-lighting", "彩色光照", "features", mr("colored-lighting")),
		def("foliage", "植被摆动", "features", mr("foliage")),
		def("path-tracing", "路径追踪", "features", mr("path-tracing")),
		def("pbr", "PBR 材质", "features", mr("pbr")),
		def("reflections", "反射", "features", mr("reflections")),
		def("shadows", "阴影", "features", mr("shadows")),
		def("performance", "性能需求", "", nil),
		def("potato", "极低", "performance", mr("potato")),
		def("low", "低", "performance", mr("low")),
		def("medium", "中", "performance", mr("medium")),
		def("high", "高", "performance", mr("high")),
		def("screenshot", "截图级", "performance", mr("screenshot")),
	},
	Modpack: {
		def("technology", "科技", "", mr("technology"), 4472),
		def("magic", "魔法", "", mr("magic"), 4473),
		def("adventure", "冒险", "", mr("adventure"), 4475),
		def("exploration", "探索", "", nil, 4476),
		def("quests", "任务", "", mr("quests"), 4478),
		def("challenging", "硬核", "", mr("challenging"), 4479, 9243),
		def("combat", "战斗", "", mr("combat"), 4483),
		def("multiplayer", "多人", "", mr("multiplayer"), 4484),
		def("lightweight", "轻量", "", mr("lightweight"), 4481),
		def("kitchen-sink", "大型综合", "", mr("kitchen-sink"), 4482),
		def("optimization", "性能优化", "", mr("optimization")),
		def("vanilla-plus", "原版增强", "", nil, 5128),
		def("skyblock", "空岛", "", nil, 4736),
		def("minigame", "小游戏", "", nil, 4477),
		def("sci-fi", "科幻", "", nil, 4474),
		def("map-based", "地图", "", nil, 4480),
		def("horror", "恐怖", "", nil, 7418),
		def("misc", "杂项", "", nil, 4487, 10683),
	},
}

// Categories returns the unified categories of a project type, parents
// before their children. Unknown types have none.
func Categories(t ProjectType) []Category {
	defs := categoryTables[t]
	out := make([]Category, len(defs))
	for i, d := range defs {
		out[i] = Category{ID: d.id, Name: d.name, Parent: d.parent}
	}
	return out
}

// modrinthCategoryIDs maps a Modrinth project's category (and loader) tags
// to unified category IDs, in table order. Unknown tags are dropped.
func modrinthCategoryIDs(t ProjectType, slugs []string) []string {
	var out []string
	for _, d := range categoryTables[t] {
		if slices.ContainsFunc(d.modrinth, func(s string) bool { return slices.Contains(slugs, s) }) {
			out = append(out, d.id)
		}
	}
	return out
}

// curseForgeCategoryIDs maps a CurseForge mod's category IDs to unified
// category IDs, in table order. Unknown IDs are dropped.
func curseForgeCategoryIDs(t ProjectType, ids []int) []string {
	var out []string
	for _, d := range categoryTables[t] {
		if slices.ContainsFunc(d.curseforge, func(id int) bool { return slices.Contains(ids, id) }) {
			out = append(out, d.id)
		}
	}
	return out
}

// categoryFilter returns how to search a unified category on each source:
// the Modrinth slugs any of which may match (the category's and its
// children's), and the CurseForge IDs whose union matches it. An empty
// list for a nonempty category means the source has no matching category.
func categoryFilter(t ProjectType, id string) (modrinth []string, curseforge []int, err error) {
	if id == "" {
		return nil, nil, nil
	}
	defs := categoryTables[t]
	i := slices.IndexFunc(defs, func(d categoryDef) bool { return d.id == id })
	if i < 0 {
		return nil, nil, fmt.Errorf("content: unknown %s category %q", t, id)
	}
	for _, d := range defs {
		if d.id == id || d.parent == id {
			modrinth = append(modrinth, d.modrinth...)
			curseforge = append(curseforge, d.curseforge...)
		}
	}
	return modrinth, curseforge, nil
}
