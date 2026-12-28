package fakecore

import (
	"slices"

	"github.com/SamuelChung2010/MineGo/core/content"
)

// The demo category trees. They look like the real ones, which task #51
// keeps in core/content (category.go) with IDs of the same style, but the
// GUI must not depend on these exact entries. Data packs share the mods'
// tree. Never modified.
var (
	demoModCategories = []content.Category{
		{ID: "worldgen", Name: "世界生成"},
		{ID: "biomes", Name: "生物群系", Parent: "worldgen"},
		{ID: "dimensions", Name: "维度", Parent: "worldgen"},
		{ID: "ores", Name: "矿物与资源", Parent: "worldgen"},
		{ID: "structures", Name: "天然结构", Parent: "worldgen"},
		{ID: "technology", Name: "科技"},
		{ID: "logistics", Name: "管道与物流", Parent: "technology"},
		{ID: "automation", Name: "自动化", Parent: "technology"},
		{ID: "energy", Name: "能源", Parent: "technology"},
		{ID: "redstone", Name: "红石", Parent: "technology"},
		{ID: "processing", Name: "机器加工", Parent: "technology"},
		{ID: "magic", Name: "魔法"},
		{ID: "adventure", Name: "冒险与 RPG"},
		{ID: "mobs", Name: "生物"},
		{ID: "equipment", Name: "装备与武器"},
		{ID: "food", Name: "食物与农业"},
		{ID: "storage", Name: "仓储"},
		{ID: "transportation", Name: "交通与移动"},
		{ID: "decoration", Name: "装饰"},
		{ID: "game-mechanics", Name: "游戏机制"},
		{ID: "utility", Name: "实用与便利"},
		{ID: "information", Name: "地图与信息"},
		{ID: "optimization", Name: "性能优化"},
		{ID: "server", Name: "服务器"},
		{ID: "library", Name: "支持库"},
		{ID: "addons", Name: "附属模组"},
		{ID: "misc", Name: "其他"},
	}
	demoModpackCategories = []content.Category{
		{ID: "technology", Name: "科技"},
		{ID: "magic", Name: "魔法"},
		{ID: "adventure", Name: "冒险与 RPG"},
		{ID: "exploration", Name: "探索"},
		{ID: "quests", Name: "任务"},
		{ID: "hardcore", Name: "硬核挑战"},
		{ID: "combat", Name: "战斗"},
		{ID: "multiplayer", Name: "多人"},
		{ID: "lightweight", Name: "轻量"},
		{ID: "kitchen-sink", Name: "大型综合"},
		{ID: "skyblock", Name: "空岛"},
		{ID: "vanilla-plus", Name: "原版增强"},
		{ID: "optimization", Name: "性能优化"},
		{ID: "misc", Name: "其他"},
	}
	demoResourcePackCategories = []content.Category{
		{ID: "style", Name: "风格"},
		{ID: "vanilla-like", Name: "原版风格", Parent: "style"},
		{ID: "realistic", Name: "写实", Parent: "style"},
		{ID: "simplistic", Name: "简约", Parent: "style"},
		{ID: "medieval", Name: "中世纪", Parent: "style"},
		{ID: "themed", Name: "主题", Parent: "style"},
		{ID: "resolution", Name: "分辨率"},
		{ID: "16x", Name: "16x 及以下", Parent: "resolution"},
		{ID: "32x", Name: "32x", Parent: "resolution"},
		{ID: "64x", Name: "64x", Parent: "resolution"},
		{ID: "128x", Name: "128x 及以上", Parent: "resolution"},
		{ID: "animated", Name: "动态"},
		{ID: "modded", Name: "模组支持"},
		{ID: "gui", Name: "界面"},
		{ID: "tweaks", Name: "原版微调"},
		{ID: "misc", Name: "其他"},
	}
	demoShaderCategories = []content.Category{
		{ID: "style", Name: "风格"},
		{ID: "realistic", Name: "写实", Parent: "style"},
		{ID: "fantasy", Name: "奇幻", Parent: "style"},
		{ID: "vanilla-like", Name: "原版风格", Parent: "style"},
		{ID: "cartoon", Name: "卡通", Parent: "style"},
		{ID: "performance", Name: "性能需求"},
		{ID: "low", Name: "低", Parent: "performance"},
		{ID: "medium", Name: "中", Parent: "performance"},
		{ID: "high", Name: "高", Parent: "performance"},
		{ID: "features", Name: "特性"},
		{ID: "atmosphere", Name: "大气效果", Parent: "features"},
		{ID: "bloom", Name: "泛光", Parent: "features"},
		{ID: "colored-lighting", Name: "彩色光照", Parent: "features"},
		{ID: "pbr", Name: "PBR 材质", Parent: "features"},
		{ID: "reflections", Name: "反射", Parent: "features"},
		{ID: "shadows", Name: "阴影", Parent: "features"},
	}
)

// demoCategories returns the demo tree of project type t (the table itself:
// copy it before handing it out), or nil for an unknown type.
func demoCategories(t content.ProjectType) []content.Category {
	switch t {
	case content.Mod, content.Datapack:
		return demoModCategories
	case content.Modpack:
		return demoModpackCategories
	case content.ResourcePack:
		return demoResourcePackCategories
	case content.Map:
		return content.Categories(t)
	case content.Shader:
		return demoShaderCategories
	}
	return nil
}

// inCategory reports whether a project of type t with categories cats is in
// category id: it has id or, for a top-level id, one of id's children.
func inCategory(t content.ProjectType, cats []string, id string) bool {
	tree := demoCategories(t)
	return slices.ContainsFunc(cats, func(c string) bool {
		if c == id {
			return true
		}
		i := slices.IndexFunc(tree, func(cat content.Category) bool { return cat.ID == c })
		return i >= 0 && tree[i].Parent == id
	})
}
