package gui

import (
	"github.com/SamuelChung2010/MineGo/internal/version"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	repositoryName = "SamuelChung2010/MineGo-Launcher"
	repositoryURL  = "https://github.com/" + repositoryName
)

func (m *Model) morePage() {
	ui.Text("更多").Style(pageTitleStyle)
	ui.Column().Style(cardStyle, s.Gap(sp24)).Dividers(separator).Children(func() {
		ui.Row().Style(pageHeaderRowStyle).Children(func() {
			listIcon(iconPackage)
			ui.Column().Style(flexStyle, s.Gap(sp4)).Children(func() {
				ui.Row().Style(contentMetaRowStyle).Children(func() {
					ui.Text("MineGo Launcher").Style(cardTitleStyle)
					ui.Badge(version.Launcher).Style(badgeSuccessStyle)
				})
				ui.Text("启动后自动检查新版本。更新说明和安装包在发布页。").Style(captionStyle)
			})
			// Include prereleases, which the updater and GitHub's /latest skip.
			button("发布页").OnClick(func() { ui.Current().OpenURL(repositoryURL + "/releases") })
			primary("检查更新").OnClick(func() {
				if m.checkForUpdates != nil {
					m.checkForUpdates()
				}
			})
		})
		ui.Row().Style(pageHeaderRowStyle).Children(func() {
			listIcon(iconBranch)
			ui.Column().Style(flexStyle, s.Gap(sp4)).Children(func() {
				ui.Text("GitHub 仓库").Style(cardTitleStyle)
				ui.Text(repositoryName).Style(captionStyle)
			})
			button("打开仓库").OnClick(func() { ui.Current().OpenURL(repositoryURL) })
		})
	})
}
