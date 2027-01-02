package gui

import (
	"strings"

	"github.com/SamuelChung2010/MineGo/core"
	"github.com/SamuelChung2010/MineGo/core/settings"
	"github.com/SamuelChung2010/MineGo/core/task"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *Model) homePage() {
	m.launchSidebar()
	pageScroll(nil, m.launchFeedback)
}

func (m *Model) launchSidebar() {
	ui.Column().Style(launchSidebarStyle, railMotion).Children(func() {
		ui.RadioGroup(func() {
			for i, option := range []struct {
				name string
				icon *ui.SVG
			}{{"正版", iconShield}, {"离线", iconUser}} {
				ui.RadioBase(m.accountMode, i).Label(option.name).Disabled(func() bool { return i == 1 && len(availableOwners(m.profiles.Get())) == 0 }).Style(accountTabStyle).Children(func() {
					ui.Icon(option.icon).Style(square(iconSmall))
					ui.Text(option.name)
				})
			}
		}).Label("账户类型").Style(tabRowStyle)

		ui.Column().Style(profileStyle).Children(func() {
			ui.Show(func() bool { return m.accountMode.Get() == 1 }, m.offlineProfile, m.microsoftProfile)
		})

		ui.Column().Style(launchActionsStyle).Children(func() {
			reason := ui.NewMemo(func() string {
				_, why := m.launchAccount()
				return why
			})
			ui.Show(func() bool { return m.launchState.Get() == "running" }, func() {
				button("取消启动").Style(s.Width(s.Fill)).OnClick(m.cancelLaunch)
			}, func() {
				// Reserve the line in normal flow so choosing an owner or
				// switching tabs never moves the avatar or launch button.
				ui.Text(func() string {
					if m.launchState.Get() == "playing" {
						return ""
					}
					return reason.Get()
				}).Style(captionStyle, s.Width(s.Fill), s.MinHeight(sp16), s.SingleLine(true), s.TextAlign(s.Center)).TooltipTruncated()
			})
			ui.ButtonBase().Label("启动游戏").Style(primaryLaunchBtnStyle).
				Disabled(func() bool {
					state := m.launchState.Get()
					return state == "running" || state == "playing" || len(m.instances.Get()) == 0 || !m.settingsLoaded.Get() || m.creatingInstance.Get() || m.removing.Get() || m.binding.Get() || reason.Get() != ""
				}).OnClick(m.startLaunch).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(sp8)).Children(func() {
					ui.Icon(iconPlay).Style(square(iconSmall))
					ui.Text(func() string {
						if m.binding.Get() {
							return "正在绑定…"
						}
						switch m.launchState.Get() {
						case "playing":
							return "游戏运行中…"
						case "running":
							return "正在启动…"
						}
						if m.creatingInstance.Get() {
							return "正在添加版本…"
						}
						return "启动游戏"
					}).Style(s.SingleLine(true))
				})
				ui.Show(func() bool { return len(m.instances.Get()) != 0 }, func() {
					ui.Text(m.selectedInstanceDisplayLabel).Style(launchVersionStyle).TooltipTruncated()
				})
			})
			ui.Row().Style(lineStyle).Children(func() {
				m.versionPicker()
				button("管理内容").Style(launchToolStyle).Disabled(func() bool {
					return len(m.instances.Get()) == 0 || m.creatingInstance.Get()
				}).OnClick(func() { m.SetPage(PageInstanceContent) })
			})
		})
	})
}

func (m *Model) versionPicker() {
	askDelete := m.versionDeleteDialog()
	sel := ui.SelectBase(m.selectedInstanceID)
	sel.Trigger.Label("切换版本").Disabled(func() bool {
		return len(m.instances.Get()) == 0 || m.creatingInstance.Get()
	}).Style(buttonStyle, launchToolStyle).Children(func() {
		ui.Text("切换版本")
	})
	sel.Popup(func(panel ui.Element) {
		panel.Style(selectPopupStyle)
		insts := m.instances.Peek()
		labels, _ := instanceOptionLabels(insts)
		for i, in := range insts {
			instID := in.ID
			lbl := labels[i]
			ui.Row().Style(s.Align(s.Center), s.Gap(sp8)).Children(func() {
				// Keep delete outside the option: it must not select or launch it.
				sel.Item(instID).Label(lbl).Style(selectItemStyle, s.Grow(1)).OnClick(func() { m.selectInstance(instID) }).Children(func() {
					ui.Text(func() string {
						if m.selectedInstanceID.Get() == instID {
							return "✓"
						}
						return ""
					}).Style(s.Width(optionMarkWidth), s.NoShrink(true))
					ui.Text(lbl)
				})
				m.versionDeleteButton(in.VersionID, func(id string) {
					sel.Close()
					askDelete(id)
				})
			})
			m.versionDeleteReason(in.VersionID)
		}
	})
}

// Leave the workspace clear until there is something to act on.
func (m *Model) launchFeedback() {
	m.settingsErrorBanner()
	ui.Show(func() bool { return m.launchNotice.Get() != "" }, func() {
		ui.Row().Style(errorBannerStyle).Children(func() { ui.Text(m.launchNotice).Style(errorTextStyle) })
	})
	ui.Show(func() bool { return len(m.instances.Get()) == 0 }, func() {
		ui.Column().Style(contentStateCardStyle).Children(func() {
			ui.Icon(iconCube).Style(emptyIconStyle)
			ui.Text("还没有游戏版本").Style(cardTitleStyle)
			ui.Text(func() string {
				if m.versionsError.Get() != "" {
					return "获取版本列表失败。请在「下载」里刷新列表。"
				}
				return "第一次启动时会自动下载游戏文件。"
			}).Style(captionStyle)
			primary(func() string {
				if rel := m.latestRelease.Get(); rel != "" {
					return "添加 " + rel
				}
				if m.versionsError.Get() != "" {
					return "无法获取最新版本"
				}
				return "正在获取最新版本…"
			}).Label("添加最新正式版").
				Disabled(func() bool { return m.latestRelease.Get() == "" || m.creatingInstance.Get() }).
				OnClick(func() { m.ensureInstanceAsync(m.latestRelease.Peek(), true) })
		})
	})
	ui.Show(func() bool { return m.launchState.Get() != "idle" }, m.launchRecord)
}

func (m *Model) launchRecord() {
	ui.Column().Style(cardStyle).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(sp12)).Children(func() {
			ui.Text("启动记录").Style(cardTitleStyle)
			ui.Spacer()
			ui.Badge(func() string {
				switch m.launchState.Get() {
				case "running":
					return "启动中"
				case "playing":
					return "运行中"
				case "succeeded":
					return "已完成"
				case "failed":
					return "启动失败"
				case "crashed":
					return "异常退出"
				case "cancelled":
					return "已取消"
				default:
					return "未启动"
				}
			}).Style(s.Dynamic(func() s.Attr {
				switch m.launchState.Get() {
				case "running", "playing":
					return badgeAccentStyle
				case "succeeded":
					return badgeSuccessStyle
				case "failed", "crashed":
					return badgeDangerStyle
				default:
					return badgeMutedStyle
				}
			}))
		})

		ui.Text(m.launchStatus)

		ui.Show(func() bool { return m.launchDetail.Get() != "" }, func() {
			ui.Text(m.launchDetail).Style(captionStyle)
		})
		ui.Show(func() bool { return m.crash.session.Get() != "" }, m.crashHelp)
	})
}

func (m *Model) startLaunch() {
	if m.binding.Peek() || m.removing.Peek() || m.creatingInstance.Peek() || m.launchState.Peek() == "running" || m.launchState.Peek() == "playing" {
		return
	}
	owner, reason := m.launchAccount()
	if reason != "" {
		m.launchNotice.Set(reason)
		return
	}
	if m.api != nil && !m.settingsLoaded.Peek() {
		m.launchNotice.Set("正在加载配置，请稍候再启动")
		return
	}
	inst, ok := m.selectedInstancePeek()
	if !ok {
		m.launchNotice.Set("请先安装一个游戏版本。")
		return
	}
	if owner != "" {
		m.bindOffline(strings.TrimSpace(m.offlineName.Peek()), owner, inst.ID)
		return
	}
	seq := m.beginLaunchAttempt()
	if prev := m.lastLaunchTaskID.Peek(); prev != "" {
		delete(m.launchRecords, prev)
	}
	m.launchPending = true
	m.launchHolds++
	m.launchGameID = ""
	m.crash.clear()
	m.launchNotice.Set("")
	m.launchDetail.Set("")
	m.lastLaunchTaskID.Set("")
	m.launchState.Set("running")
	m.launchStatus.Set("正在保存配置并启动：" + inst.Name)

	if m.api == nil {
		m.launchPending = false
		m.launchResolved("")
		return
	}
	st := m.buildSettingsFromSignals()
	setSeq, _, setCancel := m.beginSettingsOp(nil)
	post := m.getPost()
	if post == nil {
		defer setCancel()
		if err := m.writeSettings(setSeq, st); err != nil {
			m.launchPending = false
			m.launchResolved("")
			m.launchState.Set("failed")
			m.launchStatus.Set("启动失败：保存配置失败")
			m.launchNotice.Set("保存配置失败：" + err.Error())
			m.launchDetail.Set(err.Error())
			return
		}
		if !m.isStaleSettings(setSeq) {
			m.baseSettings = st
		}
		id := m.api.Launch(inst.ID)
		m.launchPending = false
		m.launchResolved(string(id))
		m.lastLaunchTaskID.Set(string(id))
		m.syncLaunchFromRecord(string(id))
		return
	}

	go func(api core.API, cfg settings.Settings, instID string, attempt, sSeq uint64) {
		defer setCancel()
		err := m.writeSettings(sSeq, cfg)
		if !m.isLaunchActive(attempt) {
			post(func() { m.launchResolved("") })
			return
		}
		if err != nil {
			post(func() {
				m.launchResolved("")
				if !m.isLaunchActive(attempt) {
					return
				}
				m.launchPending = false
				m.launchState.Set("failed")
				m.launchStatus.Set("启动失败：保存配置失败")
				m.launchNotice.Set("保存配置失败：" + err.Error())
				m.launchDetail.Set(err.Error())
			})
			return
		}
		id := api.Launch(instID)
		if !m.isLaunchActive(attempt) {
			api.Cancel(id)
			post(func() { m.launchResolved(string(id)) })
			return
		}
		post(func() {
			if !m.isLaunchActive(attempt) {
				api.Cancel(id)
				m.launchResolved(string(id))
				return
			}
			if !m.isStaleSettings(sSeq) {
				m.baseSettings = cfg
			}
			m.launchPending = false
			m.launchResolved(string(id))
			m.lastLaunchTaskID.Set(string(id))
			m.syncLaunchFromRecord(string(id))
		})
	}(m.api, st, inst.ID, seq, setSeq)
}

func (m *Model) cancelLaunch() {
	m.markLaunchCancelled()
	// The attempt still resolves its toasts (launchResolved) once Launch
	// returns, or once it knows it made no task.
	m.launchPending = false
	if id := m.lastLaunchTaskID.Peek(); id != "" {
		m.cancelTask(id)
		return
	}
	clear(m.launchRecords)
	m.launchState.Set("cancelled")
	m.launchStatus.Set("启动已取消")
	m.launchDetail.Set("")
}

func (m *Model) cancelTask(id string) {
	if m.api == nil || id == "" {
		return
	}
	m.api.Cancel(task.ID(id))
}
