package gui

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/SamuelChung2010/MineGo/core"
	"github.com/SamuelChung2010/MineGo/core/content"
	"github.com/SamuelChung2010/MineGo/core/instance"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/modloader"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// modpackInstallReady controls whether the Modpack "安装" button is enabled.
// Core implements InstallModpack since task #54.
const modpackInstallReady = true

type contentFileGroup struct {
	Key   string
	Title string
	Files []content.File
}

// groupContentFiles groups files by their primary game version and supported
// loaders, preserving the newest-first order returned by Core.
func groupContentFiles(files []content.File) []contentFileGroup {
	if len(files) == 0 {
		return nil
	}
	index := make(map[string]int)
	groups := make([]contentFileGroup, 0)
	for _, f := range files {
		gameVer := "其他版本"
		if len(f.GameVersions) > 0 && f.GameVersions[0] != "" {
			gameVer = f.GameVersions[0]
		}
		loaderLabel := formatFileLoaders(f.Loaders)
		title := gameVer
		if loaderLabel != "" {
			title = gameVer + " · " + loaderLabel
		}
		idx, ok := index[title]
		if !ok {
			idx = len(groups)
			index[title] = idx
			groups = append(groups, contentFileGroup{
				Key:   title,
				Title: title,
			})
		}
		groups[idx].Files = append(groups[idx].Files, f)
	}
	return groups
}

func formatFileLoaders(loaders []modloader.Kind) string {
	if len(loaders) == 0 {
		return ""
	}
	names := make([]string, 0, len(loaders))
	for _, l := range loaders {
		if l != modloader.Vanilla {
			names = append(names, l.Name())
		}
	}
	return strings.Join(names, " / ")
}

func countRequiredDependencies(deps []content.Dependency) int {
	n := 0
	for _, d := range deps {
		if d.Required {
			n++
		}
	}
	return n
}

// inferInstanceEnv returns the Minecraft game version and mod loader of an
// instance as Core read them from the installed version's metadata. Only when
// Core could not does it guess from InheritsFrom and the VersionID, which
// says nothing about the loader once the version has been renamed.
func inferInstanceEnv(in instance.Instance, installed []meta.InstalledVersion) (gameVersion string, loader modloader.Kind) {
	for _, iv := range installed {
		if iv.ID != in.VersionID {
			continue
		}
		// A standalone loader profile may not name its game version; Core
		// then reports the version's own ID, and the name may say more.
		if iv.GameVersion != "" && (iv.Loader == "" || iv.GameVersion != iv.ID) {
			return iv.GameVersion, modloader.Kind(iv.Loader)
		}
		if iv.Loader != "" {
			defer func() { loader = modloader.Kind(iv.Loader) }()
		}
		gameVersion = iv.InheritsFrom
		break
	}
	vid := in.VersionID
	lower := strings.ToLower(vid)
	switch {
	case strings.HasPrefix(lower, "cleanroom-") || strings.Contains(lower, "-cleanroom-"):
		return "1.12.2", modloader.Cleanroom
	case strings.Contains(lower, "neoforge"):
		loader = modloader.NeoForge
		if gameVersion == "" {
			if before, _, ok := strings.Cut(lower, "-neoforge"); ok && before != "" {
				gameVersion = vid[:len(before)]
			}
		}
	case strings.Contains(lower, "legacy-fabric"):
		loader = modloader.LegacyFabric
		if before, _, ok := strings.Cut(lower, "-legacy-fabric"); gameVersion == "" && ok && before != "" {
			gameVersion = vid[:len(before)]
		}
	case strings.Contains(lower, "fabric"):
		loader = modloader.Fabric
		if gameVersion == "" {
			if before, _, ok := strings.Cut(lower, "-fabric"); ok && before != "" {
				gameVersion = vid[:len(before)]
			} else if idx := strings.LastIndex(vid, "-"); idx > 0 && idx < len(vid)-1 {
				gameVersion = vid[idx+1:]
			}
		}
	case strings.Contains(lower, "quilt"):
		loader = modloader.Quilt
		if gameVersion == "" {
			if before, _, ok := strings.Cut(lower, "-quilt"); ok && before != "" {
				gameVersion = vid[:len(before)]
			} else if idx := strings.LastIndex(vid, "-"); idx > 0 && idx < len(vid)-1 {
				gameVersion = vid[idx+1:]
			}
		}
	case strings.Contains(lower, "forge"):
		loader = modloader.Forge
		if gameVersion == "" {
			if before, _, ok := strings.Cut(lower, "-forge"); ok && before != "" {
				gameVersion = vid[:len(before)]
			}
		}
	default:
		loader = modloader.Vanilla
		if gameVersion == "" {
			gameVersion = vid
		}
	}
	return gameVersion, loader
}

// checkFileCompatibility reports whether file f is compatible with a target
// instance running gameVersion and loader, and explains why if not.
func checkFileCompatibility(t content.ProjectType, f content.File, gameVersion string, loader modloader.Kind) (bool, string) {
	if t == content.Modpack || gameVersion == "" {
		return true, ""
	}
	var reasons []string
	if len(f.GameVersions) > 0 && !slices.Contains(f.GameVersions, gameVersion) {
		reasons = append(reasons, fmt.Sprintf("文件适用于 %s，你选的是 %s。", formatVersionRange(f.GameVersions), gameVersion))
	}
	if t == content.Mod && loader == modloader.LegacyFabric && len(f.Loaders) == 0 {
		reasons = append(reasons, "文件未标明支持 Legacy Fabric。")
	}
	if t == content.Mod && len(f.Loaders) > 0 {
		if loader == modloader.Vanilla {
			reasons = append(reasons, fmt.Sprintf("你选的是原版，安装这个 Mod 需要 %s。", formatFileLoaders(f.Loaders)))
		} else if !slices.Contains(f.Loaders, loader) && !(loader == modloader.Cleanroom && slices.Contains(f.Loaders, modloader.Forge)) {
			reasons = append(reasons, fmt.Sprintf("你用的是 %s，这个 Mod 只支持 %s。", loader.Name(), formatFileLoaders(f.Loaders)))
		}
	}
	if len(reasons) > 0 {
		return false, strings.Join(reasons, "；")
	}
	return true, ""
}

func (m *Model) targetInstanceEnv(instID string) (string, modloader.Kind, bool) {
	if instID == "" {
		return "", modloader.Vanilla, false
	}
	for _, in := range m.instances.Get() {
		if in.ID == instID {
			gv, ldr := inferInstanceEnv(in, m.installedVersions.Get())
			return gv, ldr, true
		}
	}
	return "", modloader.Vanilla, false
}

func (m *Model) targetInstanceEnvPeek(instID string) (string, modloader.Kind, bool) {
	if instID == "" {
		return "", modloader.Vanilla, false
	}
	for _, in := range m.instances.Peek() {
		if in.ID == instID {
			gv, ldr := inferInstanceEnv(in, m.installedVersions.Peek())
			return gv, ldr, true
		}
	}
	return "", modloader.Vanilla, false
}

// syncContentTargetInstances fills or clears targetInstanceID on every
// community page when the instance list loads or refreshes, so a detail page
// opened before Instances finished loading never ends up with an empty target.
func (m *Model) syncContentTargetInstances(insts []instance.Instance) {
	for t, st := range m.contentPages {
		if t == content.Modpack {
			continue
		}
		cur := st.targetInstanceID.Peek()
		if len(insts) == 0 {
			if cur != "" {
				st.targetInstanceID.Set("")
			}
			if t == content.Datapack {
				st.worlds.Set(nil)
				st.targetWorld.Set("")
				st.worldsErr.Set("")
				st.worldsLoading.Set(false)
			}
			continue
		}
		if cur != "" && hasInstance(insts, cur) {
			continue
		}
		nextID := m.resolveDefaultContentInstanceID("")
		st.targetInstanceID.Set(nextID)
		st.pendingConfirmFile.Set(nil)
		st.pendingConfirmReason.Set("")
		if t == content.Datapack && st.selectedProject.Peek() != nil && nextID != "" {
			m.fetchContentWorlds(t, nextID)
		}
	}
}

func (st *contentPageState) cancelDetailFetches() {
	st.filesMu.Lock()
	st.filesSeq++
	if st.filesCancel != nil {
		st.filesCancel()
		st.filesCancel = nil
	}
	st.filesMu.Unlock()

	st.worldsMu.Lock()
	st.worldsSeq++
	if st.worldsCancel != nil {
		st.worldsCancel()
		st.worldsCancel = nil
	}
	st.worldsMu.Unlock()
}

func (st *contentPageState) beginFilesFetch(parent context.Context) (uint64, context.Context, context.CancelFunc) {
	st.filesMu.Lock()
	defer st.filesMu.Unlock()
	st.filesSeq++
	if st.filesCancel != nil {
		st.filesCancel()
	}
	ctx, cancel := context.WithCancel(parent)
	st.filesCancel = cancel
	return st.filesSeq, ctx, cancel
}

func (st *contentPageState) isStaleFiles(seq uint64) bool {
	st.filesMu.Lock()
	defer st.filesMu.Unlock()
	return seq != st.filesSeq
}

func (st *contentPageState) beginWorldsFetch(parent context.Context) (uint64, context.Context, context.CancelFunc) {
	st.worldsMu.Lock()
	defer st.worldsMu.Unlock()
	st.worldsSeq++
	if st.worldsCancel != nil {
		st.worldsCancel()
	}
	ctx, cancel := context.WithCancel(parent)
	st.worldsCancel = cancel
	return st.worldsSeq, ctx, cancel
}

func (st *contentPageState) isStaleWorlds(seq uint64) bool {
	st.worldsMu.Lock()
	defer st.worldsMu.Unlock()
	return seq != st.worldsSeq
}

func (m *Model) openContentDetail(t content.ProjectType, p content.Project) {
	st := m.contentState(t)
	if st == nil {
		return
	}
	st.cancelDetailFetches()

	cp := p
	st.selectedProject.Set(&cp)
	st.detailNotice.Set("")
	st.pendingConfirmFile.Set(nil)
	st.pendingConfirmReason.Set("")

	if t == content.Modpack {
		st.modpackInstanceName.Set(cmp.Or(p.TitleZh, p.Title))
	} else {
		instID := m.resolveDefaultContentInstanceID(st.targetInstanceID.Peek())
		st.targetInstanceID.Set(instID)
		if t == content.Datapack {
			if instID != "" {
				m.fetchContentWorlds(t, instID)
			} else {
				st.worlds.Set(nil)
				st.targetWorld.Set("")
				st.worldsErr.Set("")
				st.worldsLoading.Set(false)
			}
		}
	}

	m.fetchContentFiles(t, cp)
}

func (m *Model) closeContentDetail(t content.ProjectType) {
	st := m.contentState(t)
	if st == nil {
		return
	}
	st.cancelDetailFetches()
	st.selectedProject.Set(nil)
	st.detailNotice.Set("")
	st.pendingConfirmFile.Set(nil)
	st.pendingConfirmReason.Set("")
}

func (m *Model) resolveDefaultContentInstanceID(current string) string {
	insts := m.instances.Peek()
	if len(insts) == 0 {
		return ""
	}
	if current != "" && hasInstance(insts, current) {
		return current
	}
	if sel := m.selectedInstanceID.Peek(); sel != "" && hasInstance(insts, sel) {
		return sel
	}
	return insts[0].ID
}

func (m *Model) fetchContentFiles(t content.ProjectType, p content.Project) {
	st := m.contentState(t)
	if st == nil {
		return
	}
	seq, reqCtx, cancel := st.beginFilesFetch(m.baseContext())
	st.filesLoading.Set(true)
	st.filesErr.Set("")
	st.files.Set(nil)

	if m.api == nil {
		cancel()
		st.filesLoading.Set(false)
		return
	}

	apply := func(files []content.File, err error) {
		if st.isStaleFiles(seq) {
			return
		}
		st.filesLoading.Set(false)
		if err != nil {
			st.filesErr.Set(describeVersionsError(err))
			st.files.Set(nil)
			return
		}
		st.filesErr.Set("")
		st.files.Set(files)
	}

	game, loader := "", modloader.Vanilla
	if t == content.Mod && st.queryLoader.Peek() == modloader.Cleanroom {
		game, loader = "1.12.2", modloader.Forge
	}
	post := m.getPost()
	if post == nil {
		defer cancel()
		files, err := m.api.ContentFiles(reqCtx, p.Source, p.Type, p.ID, game, loader)
		apply(files, err)
		return
	}

	go func(api core.API, proj content.Project, s uint64, ctx context.Context) {
		defer cancel()
		files, err := api.ContentFiles(ctx, proj.Source, proj.Type, proj.ID, game, loader)
		if ctx.Err() != nil || st.isStaleFiles(s) {
			return
		}
		post(func() {
			apply(files, err)
		})
	}(m.api, p, seq, reqCtx)
}

func (m *Model) fetchContentWorlds(t content.ProjectType, instanceID string) {
	st := m.contentState(t)
	if st == nil {
		return
	}
	seq, reqCtx, cancel := st.beginWorldsFetch(m.baseContext())
	st.worldsLoading.Set(true)
	st.worldsErr.Set("")
	st.worlds.Set(nil)
	st.targetWorld.Set("")

	if m.api == nil || instanceID == "" {
		cancel()
		st.worldsLoading.Set(false)
		return
	}

	apply := func(worlds []string, err error) {
		if st.isStaleWorlds(seq) {
			return
		}
		st.worldsLoading.Set(false)
		if err != nil {
			st.worldsErr.Set(describeVersionsError(err))
			st.worlds.Set(nil)
			st.targetWorld.Set("")
			return
		}
		st.worldsErr.Set("")
		st.worlds.Set(worlds)
		if len(worlds) > 0 {
			st.targetWorld.Set(worlds[0])
		} else {
			st.targetWorld.Set("")
		}
	}

	post := m.getPost()
	if post == nil {
		defer cancel()
		worlds, err := m.api.Worlds(reqCtx, instanceID)
		apply(worlds, err)
		return
	}

	go func(api core.API, instID string, s uint64, ctx context.Context) {
		defer cancel()
		worlds, err := api.Worlds(ctx, instID)
		if ctx.Err() != nil || st.isStaleWorlds(s) {
			return
		}
		post(func() {
			apply(worlds, err)
		})
	}(m.api, instanceID, seq, reqCtx)
}

func (m *Model) installContentFile(t content.ProjectType, f content.File, force bool) {
	st := m.contentState(t)
	if st == nil || m.api == nil {
		return
	}
	if f.URL == "" {
		st.detailNotice.Set("作者不允许第三方下载此文件，请前往项目页手动下载")
		return
	}
	instID := st.targetInstanceID.Peek()
	if instID == "" {
		st.detailNotice.Set("先选一个游戏版本。")
		return
	}
	world := ""
	if t == content.Datapack {
		world = st.targetWorld.Peek()
		if world == "" {
			st.detailNotice.Set("安装数据包前请先选择目标存档")
			return
		}
	}

	if !force {
		if gv, ldr, ok := m.targetInstanceEnvPeek(instID); ok {
			if compat, reason := checkFileCompatibility(t, f, gv, ldr); !compat {
				cp := f
				st.detailNotice.Set("")
				st.pendingConfirmFile.Set(&cp)
				st.pendingConfirmReason.Set(reason)
				return
			}
		}
	}

	withDeps := false
	if t == content.Mod {
		withDeps = st.withDependencies.Peek()
	}

	st.detailNotice.Set("")
	st.pendingConfirmFile.Set(nil)
	st.pendingConfirmReason.Set("")
	m.api.InstallContent(core.ContentRequest{
		InstanceID:       instID,
		Type:             t,
		File:             f,
		World:            world,
		WithDependencies: withDeps,
	})
}

func (m *Model) installModpackFile(t content.ProjectType, p content.Project, f content.File) {
	st := m.contentState(t)
	if st == nil || m.api == nil || !m.modpackInstallEnabled {
		return
	}
	if f.URL == "" {
		st.detailNotice.Set("作者不允许第三方下载此整合包文件，请前往项目页手动下载")
		return
	}
	st.detailNotice.Set("")
	m.api.InstallModpack(core.ModpackRequest{
		Source:       p.Source,
		ProjectID:    p.ID,
		FileID:       f.ID,
		InstanceName: strings.TrimSpace(st.modpackInstanceName.Peek()),
	})
}

// importLocalModpack asks for a local .mrpack or CurseForge zip, then
// installs it as a new instance (core.API InstallModpack with Path). The
// native dialog blocks, so it runs off the UI thread; its result is posted
// back.
func (m *Model) importLocalModpack(t content.ProjectType) {
	st := m.contentState(t)
	post := m.getPost()
	if st == nil || m.api == nil || post == nil || !m.modpackInstallEnabled {
		return
	}
	api, open := m.api, m.openFiles
	st.importNotice.Set("")
	go func() {
		paths, err := open(mygo.OpenDialogOptions{
			Title:   "选择整合包文件",
			Filters: []mygo.FileFilter{{Name: "整合包 (.mrpack, .zip)", Extensions: []string{"mrpack", "zip"}}},
		})
		post(func() {
			if err != nil {
				st.importNotice.Set("无法打开文件选择窗口：" + err.Error())
				return
			}
			if len(paths) == 0 {
				return
			}
			api.InstallModpack(core.ModpackRequest{Path: paths[0]})
		})
	}()
}

func (m *Model) contentDetailPage(t content.ProjectType, p content.Project) {
	st := m.contentState(t)
	proj := p

	primaryName := cmp.Or(proj.TitleZh, proj.Title)
	secondaryName := ""
	if proj.TitleZh != "" && proj.Title != "" && proj.TitleZh != proj.Title {
		secondaryName = proj.Title
	}
	categoryMap := ui.NewMemoFunc(func() map[string]string {
		cats := st.categories.Get()
		mp := make(map[string]string, len(cats))
		for _, c := range cats {
			mp[c.ID] = c.Name
		}
		return mp
	}, nil)

	// Header card.
	ui.Column().Style(contentDetailHeaderStyle).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(sp12)).Children(func() {
			button("←").
				Label("返回列表").
				Style(installBackBtnStyle).
				OnClick(func() {
					m.closeContentDetail(t)
				})

			m.projectIconView(t, proj.IconURL, true)

			ui.Column().Style(s.Grow(1), s.Gap(sp4)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(sp8), s.Wrap(true)).Children(func() {
					ui.Text(primaryName).Style(pageTitleStyle)
					if secondaryName != "" {
						ui.Text(secondaryName).Style(mutedStyle)
					}
					ui.Badge(proj.Source.Name()).Style(badgeMutedStyle)
				})

				ui.Row().Style(contentMetaRowStyle).Children(func() {
					if proj.Author != "" {
						ui.Text("作者：" + proj.Author).Style(captionStyle)
					}
					ui.Text("· " + formatDownloads(proj.Downloads) + " 次下载").Style(captionStyle)
					if upd := formatRelativeTime(m.now(), proj.Updated); upd != "" {
						ui.Text("· 更新于 " + upd).Style(captionStyle)
					}
				})

				if proj.SummaryZH != "" || proj.Summary != "" {
					if proj.SummaryZH == "" {
						ui.Text(proj.Summary).Style(mutedStyle)
					} else {
						showOriginal := ui.NewSignal(false)
						canToggleOriginal := proj.Summary != "" && proj.SummaryZH != proj.Summary
						ui.Column().Style(s.Width(s.Fill), s.Gap(sp4)).Children(func() {
							ui.Text(func() string {
								summary, _ := projectSummaryText(proj, showOriginal.Get())
								return summary
							}).Style(mutedStyle)

							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(sp12), s.Wrap(true)).Children(func() {
								ui.Show(func() bool { return !showOriginal.Get() }, func() {
									ui.Text("简介译文：MCIM").Style(captionStyle)
								})
								if canToggleOriginal {
									ui.Switch(showOriginal, "显示原文").Label("显示原文")
								}
							})
						})
					}
				}

				if len(proj.Categories) > 0 || len(proj.Loaders) > 0 {
					ui.Row().Style(contentMetaRowStyle).Children(func() {
						for _, cid := range proj.Categories {
							catID := cid
							ui.Badge(func() string {
								if name, ok := categoryMap.Get()[catID]; ok {
									return name
								}
								return catID
							}).Style(contentTagBadgeStyle)
						}
						for _, ldr := range proj.Loaders {
							ui.Badge(ldr.Name()).Style(loaderBadge(ldr.Name()))
						}
					})
				}
			})

			if proj.PageURL != "" {
				pageURL := proj.PageURL
				button("打开项目页").
					Label("打开项目页").
					OnClick(func() {
						ui.Current().OpenURL(pageURL)
					})
			}
		})
	})

	// Install target configuration card.
	ui.Column().Style(cardStyle).Children(func() {
		if t == content.Modpack {
			ui.Text("安装设置").Style(cardTitleStyle)
			if !m.modpackInstallEnabled {
				ui.Row().Style(warningBannerStyle).Children(func() {
					ui.Text("暂时只能查看整合包的文件和版本。").Style(warningTextStyle, s.Grow(1))
				})
			} else {
				ui.Column().Style(contentFieldStyle, s.Width(s.Fill)).Children(func() {
					ui.Text("版本名称").Style(contentFieldLabelStyle)
					ui.TextInput(st.modpackInstanceName).
						Placeholder("留空则使用整合包名称").
						Label("整合包版本名称").
						Style(inputStyle, s.Width(s.Fill))
				})
				ui.Text("整合包会单独安装，所需的游戏和加载器会一起下载。").Style(captionStyle)
			}
		} else {
			ui.Text("安装到").Style(cardTitleStyle)

			hasInsts := ui.NewMemo(func() bool { return len(m.instances.Get()) > 0 })

			ui.Show(func() bool { return !hasInsts.Get() }, func() {
				ui.Row().Style(warningBannerStyle).Children(func() {
					ui.Text("还没安装游戏，先去下载一个版本吧。").Style(warningTextStyle, s.Grow(1))
					button("前往安装游戏").OnClick(func() {
						m.downloadTab.Set(DownloadTabGame)
					})
				})
			})

			ui.Show(hasInsts, func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(sp12), s.Wrap(true), s.Align(s.End)).Children(func() {
					// Target instance picker.
					ui.Column().Style(contentFieldStyle, s.Grow(1), s.MinWidth(projectFilterMinWidth)).Children(func() {

						instSel := ui.SelectBase(st.targetInstanceID)
						instSel.Trigger.Label("游戏版本").Style(selectTriggerStyle).Children(func() {
							ui.Text(func() string {
								insts := m.instances.Get()
								if len(insts) == 0 {
									return "还没有版本"
								}
								_, labelByID := instanceOptionLabels(insts)
								if id := st.targetInstanceID.Get(); id != "" {
									if lbl, ok := labelByID[id]; ok {
										return lbl
									}
								}
								return "请选择版本"
							}).Style(s.SingleLine(true))
							ui.Text("▾").Style(mutedStyle, s.NoShrink(true))
						})
						instSel.Popup(func(panel ui.Element) {
							panel.Style(selectPopupStyle)
							insts := m.instances.Peek()
							labels, _ := instanceOptionLabels(insts)
							for i, in := range insts {
								instID := in.ID
								lbl := labels[i]
								instSel.Item(instID).Label(lbl).Style(selectItemStyle).OnClick(func() {
									st.targetInstanceID.Set(instID)
									st.pendingConfirmFile.Set(nil)
									st.pendingConfirmReason.Set("")
									if t == content.Datapack {
										m.fetchContentWorlds(t, instID)
									}
								}).Children(func() {
									ui.Text(func() string {
										if st.targetInstanceID.Get() == instID {
											return "✓"
										}
										return ""
									}).Style(s.Width(optionMarkWidth), s.NoShrink(true))
									ui.Text(lbl)
								})
							}
						})
					})

					// Target world picker for Datapacks.
					if t == content.Datapack {
						ui.Column().Style(contentFieldStyle, s.Grow(1), s.MinWidth(projectFilterMinWidth)).Children(func() {
							ui.Text("存档").Style(contentFieldLabelStyle)
							worldState := ui.NewMemo(func() string {
								if st.worldsLoading.Get() {
									return "loading"
								}
								if st.worldsErr.Get() != "" {
									return "error"
								}
								if len(st.worlds.Get()) == 0 {
									return "empty"
								}
								return "ready"
							})
							ui.DynamicOn(worldState.Get, func(ws string) {
								switch ws {
								case "loading":
									ui.Column().Style(sectionStyle).Children(func() {
										loadingSkeleton("正在读取存档")
										ui.Text("正在读取存档列表…").Style(mutedStyle)
									})
								case "error":
									ui.Row().Style(s.Align(s.Center), s.Gap(sp8)).Children(func() {
										ui.Text(func() string { return "读取存档失败：" + st.worldsErr.Get() }).Style(errorTextStyle, s.Grow(1))
										button("重试").Label("重试读取存档").OnClick(func() {
											m.fetchContentWorlds(t, st.targetInstanceID.Peek())
										})
									})
								case "empty":
									ui.Text("这个版本还没有存档。先进入游戏创建一个世界。").Style(mutedStyle)
								default:
									wSel := ui.SelectBase(st.targetWorld)
									wSel.Trigger.Label("目标存档").Style(selectTriggerStyle).Children(func() {
										ui.Text(func() string {
											if w := st.targetWorld.Get(); w != "" {
												return w
											}
											ws := st.worlds.Get()
											if len(ws) > 0 {
												return ws[0]
											}
											return "请选择存档"
										}).Style(s.SingleLine(true))
										ui.Text("▾").Style(mutedStyle, s.NoShrink(true))
									})
									wSel.Popup(func(panel ui.Element) {
										panel.Style(selectPopupStyle)
										for _, w := range st.worlds.Peek() {
											worldName := w
											wSel.Item(worldName).Label(worldName).Style(selectItemStyle).Children(func() {
												ui.Text(func() string {
													if st.targetWorld.Get() == worldName {
														return "✓"
													}
													return ""
												}).Style(s.Width(optionMarkWidth), s.NoShrink(true))
												ui.Text(worldName)
											})
										}
									})
								}
							})
						})
					}
				})

				ui.Text(func() string {
					gv, ldr, ok := m.targetInstanceEnv(st.targetInstanceID.Get())
					if !ok || gv == "" {
						return ""
					}
					return fmt.Sprintf("Minecraft %s · %s", gv, ldr.Name())
				}).Style(captionStyle)

				if t == content.Map {
					ui.Text("地图将作为新存档出现在「单人游戏」中。所需的模组和资源包需另行安装。").Style(captionStyle)
				}
				if t == content.Mod {
					ui.Checkbox(st.withDependencies, "同时安装必需依赖").Label("同时安装必需依赖")
				}
			})
		}

		// Compatibility confirmation banner when user picks an incompatible file.
		ui.Show(func() bool { return st.pendingConfirmFile.Get() != nil }, func() {
			ui.Column().Style(warningBannerStyle, s.Align(s.Start), s.Gap(sp8)).Children(func() {
				ui.Text("这个文件可能不兼容").Style(warningTextStyle, strongStyle)
				ui.Text(st.pendingConfirmReason).Style(mutedStyle)
				ui.Row().Style(s.Align(s.Center), s.Gap(sp8)).Children(func() {
					primary("仍要安装").
						Label("确认继续安装").
						OnClick(func() {
							if pf := st.pendingConfirmFile.Peek(); pf != nil {
								m.installContentFile(t, *pf, true)
							}
						})
					button("取消").
						Label("取消不兼容安装").
						OnClick(func() {
							st.pendingConfirmFile.Set(nil)
							st.pendingConfirmReason.Set("")
						})
				})
			})
		})

		ui.Show(func() bool { return st.detailNotice.Get() != "" }, func() {
			ui.Row().Style(errorBannerStyle).Children(func() {
				ui.Text(st.detailNotice).Style(errorTextStyle)
			})
		})
	})

	// File version list (grouped by game version & loader).
	filesState := ui.NewMemo(func() string {
		if st.filesLoading.Get() {
			return "loading"
		}
		if st.filesErr.Get() != "" {
			return "error"
		}
		if len(st.files.Get()) == 0 {
			return "empty"
		}
		return "ready"
	})

	groupedFiles := ui.NewMemoFunc(func() []contentFileGroup {
		return groupContentFiles(st.files.Get())
	}, nil)

	canDownload := ui.NewMemo(func() bool {
		if t == content.Modpack {
			return m.modpackInstallEnabled
		}
		if st.targetInstanceID.Get() == "" {
			return false
		}
		if t == content.Datapack && st.targetWorld.Get() == "" {
			return false
		}
		return true
	})

	ui.DynamicOn(filesState.Get, func(fs string) {
		switch fs {
		case "loading":
			ui.Column().Style(contentStateCardStyle).Children(func() {
				loadingSkeleton("正在获取文件列表")
				ui.Text("正在获取文件版本列表…").Style(mutedStyle)
			})
		case "error":
			ui.Column().Style(contentStateCardStyle).Children(func() {
				ui.Text("获取文件列表失败").Style(cardTitleStyle, errorTextStyle)
				ui.Text(st.filesErr).Style(mutedStyle)
				button("重试").Label("重试获取文件").OnClick(func() {
					m.fetchContentFiles(t, proj)
				})
			})
		case "empty":
			emptyState(projectTypeIcon(t), "暂无可下载的文件", "该项目当前没有可用的发布文件。", "返回搜索结果", func() { m.closeContentDetail(t) })
		default:
			groups := groupedFiles.Peek()
			initGV, initLdr, hasInitEnv := m.targetInstanceEnvPeek(st.targetInstanceID.Peek())
			anyInitCompat := false
			if hasInitEnv && t != content.Modpack {
				for _, g := range groups {
					for _, f := range g.Files {
						if ok, _ := checkFileCompatibility(t, f, initGV, initLdr); ok {
							anyInitCompat = true
							break
						}
					}
					if anyInitCompat {
						break
					}
				}
			}

			ui.Column().Style(s.Width(s.Fill), s.Gap(sp12)).Children(func() {
				for gi, g := range groups {
					grp := g
					initExpanded := len(groups) <= 4 || gi < 3
					if anyInitCompat {
						initExpanded = false
						for _, f := range grp.Files {
							if ok, _ := checkFileCompatibility(t, f, initGV, initLdr); ok {
								initExpanded = true
								break
							}
						}
					}
					expanded := ui.NewSignal(initExpanded)

					groupCompat := ui.NewMemo(func() string {
						if t == content.Modpack {
							return ""
						}
						gv, ldr, ok := m.targetInstanceEnv(st.targetInstanceID.Get())
						if !ok || gv == "" {
							return ""
						}
						for _, f := range grp.Files {
							if c, _ := checkFileCompatibility(t, f, gv, ldr); c {
								return "compatible"
							}
						}
						return "incompatible"
					})

					ui.Column().Style(contentFileGroupCardStyle).Children(func() {
						var co *ui.CollapsibleParts
						ui.Row().Style(loaderCardHeaderRowStyle).Children(func() {
							co = ui.CollapsibleBase(expanded)
							co.Trigger.Label(grp.Title).Style(loaderCardTriggerStyle).Children(func() {
								ui.Text(grp.Title).Style(cardTitleStyle, s.Grow(1))
								ui.Show(func() bool { return groupCompat.Get() == "compatible" }, func() {
									ui.Badge("兼容").Style(badgeSuccessStyle)
								})
								ui.Show(func() bool { return groupCompat.Get() == "incompatible" }, func() {
									ui.Badge("不兼容").Style(badgeWarningStyle)
								})
								ui.Badge(fmt.Sprintf("%d 个文件", len(grp.Files))).Style(badgeMutedStyle)
								disclosureIcon(expanded)
							})
						})

						co.Panel(func(panel ui.Element) {
							panel.Style(loaderCardPanelStyle)
							next := staggerRows()
							for _, file := range grp.Files {
								f := file
								reqDeps := countRequiredDependencies(f.Dependencies)
								published := ""
								if !f.Published.IsZero() {
									published = f.Published.Format("2006-01-02")
								}
								metaParts := []string{f.FileName}
								if f.Size > 0 {
									metaParts = append(metaParts, formatBytes(f.Size))
								}
								if published != "" {
									metaParts = append(metaParts, published)
								}

								ui.Row().Style(contentFileRowStyle, next(), s.Wrap(true)).Children(func() {
									ui.Column().Style(s.Grow(1), s.Gap(sp4)).Children(func() {
										ui.Row().Style(s.Align(s.Center), s.Gap(sp8), s.Wrap(true)).Children(func() {
											ui.Text(cmp.Or(f.DisplayName, f.FileName)).Style(strongStyle)
											chStyle := badgeSuccessStyle
											if f.Channel == content.Beta {
												chStyle = badgeWarningStyle
											} else if f.Channel == content.Alpha {
												chStyle = badgeDangerStyle
											}
											ui.Badge(contentChannelName(f.Channel)).Style(chStyle)
											if reqDeps > 0 {
												ui.Badge(fmt.Sprintf("含 %d 个必需依赖", reqDeps)).Style(contentTagBadgeStyle)
											}
										})
										ui.Text(strings.Join(metaParts, " · ")).Style(captionStyle, s.SingleLine(true))
									})

									if f.URL == "" {
										ui.Row().Style(s.Align(s.Center), s.Gap(sp8), s.NoShrink(true)).Children(func() {
											button("作者禁止第三方下载").
												Label("不可下载 " + f.ID).
												Disabled(true)
											if proj.PageURL != "" {
												url := proj.PageURL
												button("前往项目页").OnClick(func() {
													ui.Current().OpenURL(url)
												})
											}
										})
									} else if t == content.Modpack {
										if !m.modpackInstallEnabled {
											button("即将推出").
												Label("即将推出 " + f.ID).
												Style(s.NoShrink(true)).
												Disabled(true)
										} else {
											primary("安装").
												Label("安装 " + f.ID).
												Style(s.NoShrink(true)).
												OnClick(func() {
													m.installModpackFile(t, proj, f)
												})
										}
									} else {
										primary("下载").
											Label("下载 " + f.ID).
											Style(s.NoShrink(true)).
											Disabled(func() bool { return !canDownload.Get() }).
											OnClick(func() {
												m.installContentFile(t, f, false)
											})
									}
								})
							}
						})
					})
				}
			})
		}
	})

	// Bottom MCIM attribution.
	ui.Row().Style(installAttributionStyle).Children(func() {
		ui.Text(contentAttribution(t)).Style(captionStyle)
	})
}

var _ = slices.Equal[[]string]
