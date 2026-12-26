package gui

import (
	"runtime"
	"slices"
	"strings"

	"github.com/SamuelChung2010/MineGo/core"
	"github.com/SamuelChung2010/MineGo/core/account"
	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/task"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const ownershipHint = "需先登录一个拥有 Minecraft: Java 版的微软账户，才能使用离线账户"

func (m *Model) profile() account.Account {
	id := m.selectedProfile.Get()
	for _, a := range m.profiles.Get() {
		if a.ID == id {
			return a
		}
	}
	return account.Account{}
}

// launchAccount returns an owner only when a new binding is required.
// An existing binding may never fall back to another verified account.
func (m *Model) launchAccount() (owner, reason string) {
	const signIn = "请登录拥有 Java 版的微软账户"
	if m.accountMode.Get() == 0 {
		a := m.profile()
		if a.ID == "" {
			return "", signIn
		}
		if !a.Verified {
			return "", "登录已失效，请重新登录"
		}
		return "", ""
	}
	name := strings.TrimSpace(m.offlineName.Get())
	if name == "" {
		return "", "请输入离线玩家名后再启动"
	}
	if account.ValidateOfflineName(name) != nil {
		return "", "离线玩家名需为 3–16 个英文字母、数字或下划线"
	}
	owners := availableOwners(m.profiles.Get())
	if a := m.offlineIdentity(); a.Owner != "" {
		if !a.Verified || !slices.ContainsFunc(owners, func(o account.Account) bool { return o.ID == a.Owner }) {
			return "", "所属账户已失效，请重新登录"
		}
		return "", ""
	}
	switch len(owners) {
	case 0:
		return "", signIn
	case 1:
		return owners[0].ID, ""
	}
	id := m.bindOwner.Get()
	if !slices.ContainsFunc(owners, func(o account.Account) bool { return o.ID == id }) {
		return "", "请选择要绑定的微软账户"
	}
	return id, ""
}

func (m *Model) applyAccounts(list []account.Account, err error) {
	if err != nil {
		m.launchNotice.Set("读取账户失败：" + err.Error())
		list = nil
	}
	first := m.profiles.Peek() == nil
	var offline []account.Account
	profiles := make([]account.Account, 0, len(list))
	for _, a := range list {
		if a.Kind == account.Microsoft {
			profiles = append(profiles, a)
		} else if a.Kind == account.Offline {
			offline = append(offline, a)
		}
	}
	m.profiles.Set(profiles)
	m.offlineProfiles.Set(offline)
	owners := availableOwners(profiles)
	if len(owners) <= 1 || !slices.ContainsFunc(owners, func(a account.Account) bool { return a.ID == m.bindOwner.Peek() }) {
		m.bindOwner.Set("")
	}
	selectedBeforeLoad := m.selectedProfile.Peek()
	selected := selectedBeforeLoad
	if !slices.ContainsFunc(profiles, func(a account.Account) bool { return a.ID == selected }) {
		selected = ""
		for _, a := range profiles {
			if selected == "" || a.Verified {
				selected = a.ID
			}
		}
		m.selectedProfile.Set(selected)
	}
	if len(owners) == 0 {
		m.accountMode.Set(0)
	} else if first && m.baseSettings.MicrosoftID == "" && selectedBeforeLoad == "" {
		m.accountMode.Set(1)
	}
}

func (m *Model) reloadAccounts(post func(func())) {
	if m.api == nil || post == nil {
		return
	}
	m.accountSeq++
	seq := m.accountSeq
	ctx := m.baseContext()
	go func() {
		list, err := m.api.Accounts(ctx)
		post(func() {
			if seq == m.accountSeq && ctx.Err() == nil {
				m.applyAccounts(list, err)
			}
		})
	}()
}

func (m *Model) removeProfile() {
	id := m.selectedProfile.Peek()
	ctx := m.baseContext()
	m.removing.Set(true)
	m.launchNotice.Set("")
	m.accountSeq++
	go func() {
		err := m.api.RemoveAccount(ctx, id)
		m.Post(func() {
			m.removing.Set(false)
			if err != nil {
				m.launchNotice.Set("移除账户失败：" + err.Error())
			}
			m.reloadAccounts(m.getPost())
		})
	}()
}

func (m *Model) microsoftProfile() {
	ui.Show(func() bool { return len(m.profiles.Get()) > 0 }, func() {
		skins, accounts := ui.NewSignal(false), ui.NewSignal(false)
		details := ui.NewSignal(false)
		skinMenu := m.skinControls(skins)
		profileLayout(func() {
			ui.Image(m.skin.avatar.Get).Label("微软账户头像").Style(profileAvatarStyle)
			ui.Box().Style(s.Height(sp32+2), s.Justify(s.Center)).Children(func() {
				ui.Text(func() string { return m.profile().Name }).Style(strongStyle, s.FontSize(fontAction), s.TextAlign(s.Center), s.SingleLine(true)).TooltipTruncated()
			})
		}, func() {
			skinMenu()
			profileTool(iconPencil, "账户详情", func() { details.Set(true) })
			profileMenu(accounts, iconSwap, "切换账户", m.microsoftChoices)
		}, func() {
			ui.Show(func() bool { return !m.profile().Verified }, func() {
				ui.Text("登录已失效").Style(captionStyle)
				ghost("重新登录").Disabled(m.removing).OnClick(m.beginLogin)
			})
		}, func() bool { return skins.Get() || accounts.Get() })
		m.accountDetails(details)
	}, func() {
		ui.Column().Style(profileBodyStyle, pageMotion).Children(func() {
			ui.Icon(iconShield).Style(emptyIconStyle)
			ui.Text(ownershipHint).Style(captionStyle, s.TextAlign(s.Center), s.Width(s.Fill))
			primary("微软登录").Disabled(func() bool { return m.api == nil || m.removing.Get() }).OnClick(m.beginLogin)
		})
	})
}

func (m *Model) microsoftChoices(menu *ui.MenuParts) {
	for _, a := range m.profiles.Peek() {
		menu.RadioItem(m.selectedProfile, a.ID).Label(a.Name).Style(selectItemStyle).Children(func() {
			ui.Text(func() string {
				if m.selectedProfile.Get() == a.ID {
					return "✓"
				}
				return ""
			}).Style(s.Width(optionMarkWidth))
			ui.Text(a.Name)
		})
	}
	profileMenuSeparator(menu)
	menu.Item().Label("添加微软账户").Style(selectItemStyle).Disabled(func() bool {
		return m.api == nil || m.removing.Get()
	}).OnClick(m.beginLogin).Children(func() { ui.Text("添加微软账户") })
}

func (m *Model) accountDetails(open *ui.Signal[bool]) {
	ui.Dialog(open, func(panel ui.Element) {
		panel.Label("正版账户详情").Style(profileDialogStyle)
		a := ui.Untrack(m.profile)
		ui.Text(a.Name).Style(cardTitleStyle)
		ui.Text("Minecraft UUID").Style(captionStyle)
		ui.Text(a.UUID)
		confirm := ui.NewSignal(false)
		ui.Show(confirm, func() {
			ui.Text("确认从本机移除 " + a.Name + "？关联的离线名将需要重新登录此账户。").Style(errorTextStyle)
			ui.Row().Style(lineStyle, s.Justify(s.End)).Children(func() {
				button("取消").OnClick(func() { confirm.Set(false) })
				button("确认移除").Style(errorTextStyle).Disabled(func() bool {
					return m.removing.Get() || m.selectedProfile.Get() != a.ID
				}).OnClick(func() {
					open.Set(false)
					m.removeProfile()
				})
			})
		}, func() {
			ui.Row().Style(lineStyle).Children(func() {
				ghost("移除账户").Style(errorTextStyle).Disabled(func() bool { return m.api == nil || m.removing.Get() || m.binding.Get() }).OnClick(func() { confirm.Set(true) })
				ui.Spacer()
				button("复制 UUID").OnClick(func() { ui.Current().WriteClipboard(a.UUID) })
				button("关闭").OnClick(func() { open.Set(false) })
			})
		})
	})
}

func (m *Model) beginLogin() {
	if m.loginTask != "" || m.api == nil {
		return
	}
	m.launchNotice.Set("")
	m.device.Set(account.DeviceCode{})
	m.loginOpen.Set(true)
	var id task.ID
	id = m.api.LoginMicrosoft(func(code account.DeviceCode) {
		m.Post(func() {
			if m.loginTask == id && m.loginOpen.Peek() {
				m.device.Set(code)
			}
		})
	})
	m.loginTask = id
}

func (m *Model) cancelLogin() {
	if m.loginTask != "" {
		m.api.Cancel(m.loginTask)
		m.loginTask = ""
	}
	m.device.Set(account.DeviceCode{})
}

func (m *Model) loginDialog() {
	ui.Watch(m.loginOpen.Get, func(open, _ bool) {
		if !open {
			m.cancelLogin()
		}
	})
	ui.Dialog(m.loginOpen, func(panel ui.Element) {
		panel.Label("登录微软账户").Style(profileDialogStyle)
		ui.Text("登录微软账户").Style(cardTitleStyle)
		ui.Text("在微软官方页面登录，MineGo 不会看到或保存你的密码").Style(captionStyle)
		ui.Show(func() bool { return m.device.Get().Code != "" }, func() {
			copied := ui.NewSignal(false)
			ui.Row().Style(lineStyle).Children(func() {
				ui.Text(func() string { return m.device.Get().Code }).Style(cardTitleStyle)
				ui.Spacer()
				button(func() string {
					if copied.Get() {
						return "已复制"
					}
					return "复制代码"
				}).OnClick(func() {
					ui.Current().WriteClipboard(m.device.Peek().Code)
					copied.Set(true)
				})
			})
			ui.Text(func() string { return m.device.Get().URL }).Style(captionStyle)
			ui.Text("正在等待微软授权…").Style(mutedStyle)
		}, func() { ui.Text("正在获取设备代码…").Style(captionStyle) })
		ui.Row().Style(lineStyle, s.Justify(s.End)).Children(func() {
			button("取消").OnClick(func() { m.loginOpen.Set(false) })
			primary("打开微软登录页").Disabled(func() bool { return m.device.Get().URL == "" }).OnClick(func() { ui.Current().OpenURL(m.device.Peek().URL) })
		})
	})
}

func (m *Model) loginEvent(ev event.Event) {
	if m.loginTask == "" || ev.TaskID != string(m.loginTask) {
		return
	}
	switch ev.Kind {
	case event.TaskFailed:
		if ev.Err != nil {
			m.launchNotice.Set(accountLoginError(ev.Err.Message, runtime.GOOS == "linux"))
		}
	case core.MicrosoftSignedIn:
		m.accountMode.Set(0)
		m.selectedProfile.Set(ev.Message)
		m.reloadAccounts(m.getPost())
	case event.TaskCancelled, event.TaskFinished:
	default:
		return
	}
	m.loginTask = ""
	m.device.Set(account.DeviceCode{})
	m.loginOpen.Set(false)
}

// availableOwners supplies choices for creation only. A launch needs the
// specific binding returned by Core, even if another profile is verified.
func availableOwners(profiles []account.Account) []account.Account {
	var owners []account.Account
	for _, a := range profiles {
		if a.Kind == account.Microsoft && a.Verified && a.ID != "" {
			owners = append(owners, a)
		}
	}
	return owners
}

func (m *Model) offlineIdentity() account.Account {
	name := strings.TrimSpace(m.offlineName.Get())
	for _, a := range m.offlineProfiles.Get() {
		if a.Name == name {
			return a
		}
	}
	return account.Account{}
}

func (m *Model) ownerHint() string {
	a := m.offlineIdentity()
	if a.Verified {
		return "所属微软账户：" + a.OwnerName
	}
	return "需重新登录 " + a.OwnerName + " 的微软账户"
}

func (m *Model) ownerControls() {
	// A choice for one new name is not consent to bind the next.
	ui.Watch(m.offlineName.Get, func(_, _ string) { m.bindOwner.Set("") })
	ui.Show(func() bool {
		return m.offlineIdentity().Owner == "" && len(availableOwners(m.profiles.Get())) > 1
	}, func() {
		ui.Text("绑定到").Style(captionStyle)
		sel := ui.SelectBase(m.bindOwner)
		sel.Trigger.Label("所属微软账户").Style(ghostStyle, s.MinWidth(0), s.Gap(sp4)).Disabled(m.binding).Children(func() {
			ui.Text(func() string {
				for _, a := range availableOwners(m.profiles.Get()) {
					if a.ID == m.bindOwner.Get() {
						return a.Name
					}
				}
				return "选择账户"
			}).Style(s.SingleLine(true), s.MinWidth(0)).TooltipTruncated()
			ui.Icon(iconChevronDown).Style(square(iconSmall))
		})
		sel.Popup(func(panel ui.Element) {
			panel.Style(selectPopupStyle, s.MinWidth(fieldMinWidth))
			for _, a := range availableOwners(m.profiles.Peek()) {
				sel.Item(a.ID).Label(a.Name).Style(selectItemStyle).Children(func() { ui.Text(a.Name) })
			}
		})
	}, func() {
		ui.Text(func() string {
			if m.offlineIdentity().Owner != "" {
				return m.ownerHint()
			}
			if owners := availableOwners(m.profiles.Get()); len(owners) == 1 {
				return "启动时将绑定到 " + owners[0].Name
			}
			return ""
		}).Style(captionStyle, s.MinWidth(0), s.SingleLine(true)).TooltipTruncated()
	})
}

func (m *Model) removeOffline() {
	a := m.offlineIdentity()
	if !a.Verified {
		return
	}
	ctx := m.baseContext()
	m.removing.Set(true)
	m.launchNotice.Set("")
	m.accountSeq++
	go func() {
		err := m.api.RemoveOffline(ctx, a.Name, a.Owner)
		m.Post(func() {
			m.removing.Set(false)
			if err != nil {
				m.launchNotice.Set("移除离线玩家名失败：" + err.Error())
			} else {
				m.offlineProfiles.Set(slices.DeleteFunc(slices.Clone(m.offlineProfiles.Peek()), func(p account.Account) bool { return p.ID == a.ID }))
			}
			m.reloadAccounts(m.getPost())
		})
	}()
}

// Read the protected binding back through Core before continuing. A slow
// bind must never launch a different player or version selected meanwhile.
func (m *Model) bindOffline(name, owner, instanceID string) {
	ctx, post := m.baseContext(), m.getPost()
	if m.api == nil || post == nil {
		m.launchNotice.Set(account.ErrOwnershipRequired.Error())
		return
	}
	m.binding.Set(true)
	m.launchNotice.Set("")
	m.accountSeq++
	seq := m.accountSeq
	go func() {
		err := m.api.BindOffline(ctx, name, owner)
		list, readErr := m.api.Accounts(ctx)
		post(func() {
			m.binding.Set(false)
			if ctx.Err() != nil {
				return
			}
			if seq == m.accountSeq {
				m.applyAccounts(list, readErr)
			} else {
				m.reloadAccounts(post)
			}
			if err != nil {
				m.launchNotice.Set("绑定失败：" + err.Error())
				return
			}
			if readErr != nil {
				return
			}
			inst, ok := m.selectedInstancePeek()
			if seq != m.accountSeq || !ok || inst.ID != instanceID || m.accountMode.Peek() != 1 || strings.TrimSpace(m.offlineName.Peek()) != name {
				m.launchNotice.Set("账户或版本已变化，请重新启动")
				return
			}
			if a := m.offlineIdentity(); !a.Verified || a.Owner != owner {
				m.launchNotice.Set(account.ErrOwnershipRequired.Error())
				return
			}
			m.startLaunch()
		})
	}()
}

// accountLoginError explains how to restore the system credential store on
// Linux. Core reports ErrCredentials without exposing any token or raw error.
func accountLoginError(message string, linux bool) string {
	if linux && strings.Contains(message, account.ErrCredentials.Error()) {
		return "无法访问系统密钥环。请安装 libsecret，并启动或解锁支持 Secret Service 的密钥环（如 GNOME Keyring 或 KWallet），然后重新登录。MineGo 不会将令牌保存为明文。"
	}
	return message
}
