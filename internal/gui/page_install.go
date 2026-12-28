package gui

import (
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/SamuelChung2010/MineGo/core"
	"github.com/SamuelChung2010/MineGo/core/modloader"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Model) openInstallPage(gameVersion, versionType string) {
	if gameVersion == "" {
		return
	}
	m.cancelLoaderFetches()

	m.installTarget.Set(gameVersion)
	m.installTargetType.Set(versionType)
	m.installAutoName = gameVersion
	m.installInstanceName.Set(gameVersion)
	m.installSelectedKind.Set(modloader.Vanilla)
	m.installSelectedVer.Set("")

	for _, kind := range modloader.Kinds() {
		m.installExpanded[kind].Set(false)
		m.fetchLoaderVersions(gameVersion, kind)
	}
}

func (m *Model) closeInstallPage() {
	m.cancelLoaderFetches()
	m.installTarget.Set("")
	m.installTargetType.Set("")
}

func (m *Model) cancelLoaderFetches() {
	m.installMu.Lock()
	m.installSeq++
	for k, cancel := range m.loaderCancel {
		if cancel != nil {
			cancel()
		}
		delete(m.loaderCancel, k)
	}
	m.installMu.Unlock()
}

func (m *Model) beginLoaderFetch(kind modloader.Kind) (uint64, uint64, context.Context, context.CancelFunc) {
	m.installMu.Lock()
	defer m.installMu.Unlock()
	pSeq := m.installSeq
	m.loaderSeq[kind]++
	lSeq := m.loaderSeq[kind]
	if prev := m.loaderCancel[kind]; prev != nil {
		prev()
	}
	reqCtx, cancel := context.WithCancel(m.baseContext())
	m.loaderCancel[kind] = cancel
	return pSeq, lSeq, reqCtx, cancel
}

func (m *Model) isStaleLoaderFetch(pSeq uint64, kind modloader.Kind, lSeq uint64) bool {
	m.installMu.Lock()
	defer m.installMu.Unlock()
	return pSeq != m.installSeq || lSeq != m.loaderSeq[kind]
}

func (m *Model) fetchLoaderVersions(gameVersion string, kind modloader.Kind) {
	stateSig := m.installLoaderStates[kind]
	if stateSig == nil {
		return
	}
	pSeq, lSeq, reqCtx, cancel := m.beginLoaderFetch(kind)
	if m.api == nil {
		cancel()
		stateSig.Set(loaderVersionsState{Status: loaderStatusReady})
		return
	}
	stateSig.Set(loaderVersionsState{Status: loaderStatusLoading})

	post := m.getPost()
	if post == nil {
		defer cancel()
		vers, err := m.api.LoaderVersions(reqCtx, kind, gameVersion)
		if m.isStaleLoaderFetch(pSeq, kind, lSeq) {
			return
		}
		if err != nil {
			stateSig.Set(loaderVersionsState{Status: loaderStatusError, Err: describeVersionsError(err)})
			return
		}
		stateSig.Set(loaderVersionsState{Status: loaderStatusReady, Versions: vers})
		return
	}

	go func(api core.API, ver string, k modloader.Kind, pageSeq, loaderSeq uint64, ctx context.Context) {
		defer cancel()
		vers, err := api.LoaderVersions(ctx, k, ver)
		if ctx.Err() != nil || m.isStaleLoaderFetch(pageSeq, k, loaderSeq) {
			return
		}
		next := loaderVersionsState{Status: loaderStatusReady, Versions: vers}
		if err != nil {
			next = loaderVersionsState{Status: loaderStatusError, Err: describeVersionsError(err)}
		}
		post(func() {
			if m.isStaleLoaderFetch(pageSeq, k, loaderSeq) {
				return
			}
			stateSig.Set(next)
		})
	}(m.api, gameVersion, kind, pSeq, lSeq, reqCtx)
}

func (m *Model) selectLoaderVersion(kind modloader.Kind, ver string) {
	m.installSelectedKind.Set(kind)
	m.installSelectedVer.Set(ver)

	gameVer := m.installTarget.Peek()
	nextAuto := gameVer + "-" + kind.Name()
	if cur := strings.TrimSpace(m.installInstanceName.Peek()); cur == "" || cur == m.installAutoName {
		m.installInstanceName.Set(nextAuto)
	}
	m.installAutoName = nextAuto

	if exp := m.installExpanded[kind]; exp != nil {
		exp.Set(false)
	}
}

func (m *Model) clearLoaderSelection() {
	m.installSelectedKind.Set(modloader.Vanilla)
	m.installSelectedVer.Set("")

	gameVer := m.installTarget.Peek()
	if cur := strings.TrimSpace(m.installInstanceName.Peek()); cur == "" || cur == m.installAutoName {
		m.installInstanceName.Set(gameVer)
	}
	m.installAutoName = gameVer
}

func (m *Model) submitGameInstall() {
	if m.api == nil {
		return
	}
	gameVer := m.installTarget.Peek()
	if gameVer == "" {
		return
	}
	loader := m.installSelectedKind.Peek()
	loaderVer := m.installSelectedVer.Peek()
	if loader == modloader.Vanilla {
		loaderVer = ""
	}
	req := core.InstallRequest{
		GameVersion:   gameVer,
		Loader:        loader,
		LoaderVersion: loaderVer,
		InstanceName:  strings.TrimSpace(m.installInstanceName.Peek()),
	}
	id := m.api.InstallGame(req)
	versionID := modloader.VersionID(gameVer, modloader.Version{
		Loader:      loader,
		GameVersion: gameVer,
		Version:     loaderVer,
	})
	if versionID == "" {
		versionID = gameVer
	}
	next := maps.Clone(m.installingByVersion.Peek())
	if next == nil {
		next = make(map[string]string)
	}
	next[versionID] = string(id)
	m.installingByVersion.Set(next)
	m.closeInstallPage()
}

func (m *Model) installPage(gameVersion string) {
	// Top card: back button, block icon, editable instance name.
	ui.Column().Style(installHeaderCardStyle).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(sp12)).Children(func() {
			button("←").
				Label("返回版本列表").
				Style(installBackBtnStyle).
				OnClick(func() {
					m.closeInstallPage()
				})

			ui.Image(func() ui.ImageSource {
				if m.installTargetType.Get() == "snapshot" {
					return iconBlockSnapshot
				}
				return iconBlockRelease
			}).Style(installBlockIconStyle)

			ui.TextInput(m.installInstanceName).
				Placeholder("版本名称，留空使用默认名称").
				Label("版本名称").Style(inputStyle, flexStyle)
		})

		ui.Text(func() string {
			k := m.installSelectedKind.Get()
			v := m.installSelectedVer.Get()
			if k == modloader.Vanilla || v == "" {
				return fmt.Sprintf("Minecraft %s · 原版", gameVersion)
			}
			return fmt.Sprintf("Minecraft %s · %s %s", gameVersion, k.Name(), v)
		}).Style(captionStyle)
	})

	// One expandable card per supported mod loader.
	for _, k := range modloader.Kinds() {
		if k == modloader.Cleanroom && gameVersion != "1.12.2" {
			continue
		}
		m.installLoaderCard(gameVersion, k)
	}

	// Bottom centered install button.
	ui.Row().Style(installActionRowStyle).Children(func() {
		primary("开始安装").
			Label("开始安装").
			Style(primaryLaunchBtnStyle).
			OnClick(m.submitGameInstall)
	})

	// BMCLAPI download source attribution.
	ui.Row().Style(installAttributionStyle).Children(func() {
		ui.Text(downloadSourceAttribution).Style(captionStyle)
	})
}

func (m *Model) installLoaderCard(gameVersion string, kind modloader.Kind) {
	expanded := m.installExpanded[kind]
	stateSig := m.installLoaderStates[kind]

	isSelected := ui.NewMemo(func() bool {
		return m.installSelectedKind.Get() == kind && m.installSelectedVer.Get() != ""
	})

	versionsMemo := ui.NewMemoFunc(func() []modloader.Version {
		return stateSig.Get().Versions
	}, nil)

	ui.Column().Style(loaderCardStyle).Children(func() {
		var co *ui.CollapsibleParts

		ui.Row().Style(loaderCardHeaderRowStyle).Children(func() {
			co = ui.CollapsibleBase(expanded)
			co.Trigger.Label(kind.Name()).Style(loaderCardTriggerStyle).Children(func() {
				ui.Badge(kind.Name()).Style(loaderBadge(kind.Name()), loaderCardNameStyle)

				ui.Text(func() string {
					if isSelected.Get() {
						return "已选 " + m.installSelectedVer.Get()
					}
					st := stateSig.Get()
					switch st.Status {
					case loaderStatusLoading:
						return "加载中…"
					case loaderStatusError:
						return "加载失败"
					case loaderStatusReady:
						if len(st.Versions) == 0 {
							return "无可用版本"
						}
						return "可以添加"
					default:
						return "加载中…"
					}
				}).Style(s.Grow(1), s.Dynamic(func() s.Attr {
					if isSelected.Get() {
						return s.Of(successTextStyle, strongStyle)
					}
					if stateSig.Get().Status == loaderStatusError {
						return errorTextStyle
					}
					return mutedStyle
				}))

				disclosureIcon(expanded)
			})

			ui.Show(func() bool { return stateSig.Get().Status == loaderStatusError }, func() {
				button("重试").
					Label("重试 " + kind.Name()).
					OnClick(func() {
						m.fetchLoaderVersions(gameVersion, kind)
					})
			})

			ui.Show(isSelected, func() {
				button("移除").
					Label("移除 " + kind.Name()).
					OnClick(func() {
						m.clearLoaderSelection()
					})
			})
		})

		co.Panel(func(panel ui.Element) {
			panel.Style(loaderCardPanelStyle)
			ui.DynamicOn(func() loaderLoadStatus { return stateSig.Get().Status }, func(status loaderLoadStatus) {
				switch status {
				case loaderStatusLoading, loaderStatusIdle:
					loadingSkeleton("获取 " + kind.Name() + " 版本列表")
					ui.Text("正在获取 " + kind.Name() + " 版本列表…").Style(mutedStyle)
				case loaderStatusError:
					ui.Row().Style(errorBannerStyle, s.Align(s.Center), s.Gap(sp12)).Children(func() {
						ui.Text(func() string {
							msg := stateSig.Get().Err
							if msg == "" {
								return "获取 " + kind.Name() + " 版本列表失败"
							}
							return "获取 " + kind.Name() + " 版本列表失败：" + msg
						}).Style(errorTextStyle, s.Grow(1))
						button("重试").
							Label("重试加载 " + kind.Name()).
							OnClick(func() {
								m.fetchLoaderVersions(gameVersion, kind)
							})
					})
				case loaderStatusReady:
					ui.Show(func() bool { return len(versionsMemo.Get()) == 0 }, func() {
						emptyState(iconLayers, "当前游戏版本暂无可用的 "+kind.Name()+" 版本", "可选择其他加载器或直接安装原版。", "重新获取", func() { m.fetchLoaderVersions(gameVersion, kind) })
					})
					ui.Show(func() bool { return len(versionsMemo.Get()) > 0 }, func() {
						ui.ScrollView().Style(loaderVersionScrollStyle).Children(func() {
							ui.Column().Style(s.Width(s.Fill)).Children(func() {
								next := staggerRows()
								ui.For(versionsMemo, func(v modloader.Version) string { return v.Version }, func(v modloader.Version) {
									ver := v.Version
									recommended := v.Recommended
									stable := v.Stable
									released := ""
									if !v.Released.IsZero() {
										released = v.Released.Format("2006-01-02")
									}
									rowSelected := ui.NewMemo(func() bool {
										return m.installSelectedKind.Get() == kind && m.installSelectedVer.Get() == ver
									})

									ui.Row().
										Role(ui.RoleButton).
										Focusable().
										Label(kind.Name()+" "+ver).
										Style(next(), s.Dynamic(func() s.Attr {
											if rowSelected.Get() {
												return loaderVersionRowSelectedStyle
											}
											return loaderVersionRowStyle
										})).
										OnClick(func() {
											if m.installSelectedKind.Peek() == kind && m.installSelectedVer.Peek() == ver {
												m.clearLoaderSelection()
												return
											}
											m.selectLoaderVersion(kind, ver)
										}).
										Children(func() {
											ui.Text(ver).Style(strongStyle)
											if recommended {
												ui.Badge("推荐").Style(badgeSuccessStyle)
											}
											if !stable {
												ui.Badge("测试版").Style(badgeWarningStyle)
											}
											ui.Spacer()
											if released != "" {
												ui.Text(released).Style(captionStyle)
											}
											ui.Show(rowSelected, func() {
												ui.Badge("已选").Style(badgeAccentStyle)
											})
										})
								})
							})
						})
					})
				}
			})
		})
	})
}
