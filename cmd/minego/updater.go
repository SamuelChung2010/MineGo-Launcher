package main

import (
	"log"

	"github.com/SamuelChung2010/MineGo/core"
	"github.com/SamuelChung2010/MineGo/core/netx"
	"github.com/SamuelChung2010/MineGo/internal/mygoadapter"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
)

// useUpdater adds MyGo's updater (ADR 0013): it checks GitHub's latest
// release shortly after launch and once a day, offers a newer version in a
// window of its own, and installs only what is signed with the key of
// updates.publicKey in mygo.json. Builds without that key, such as go run,
// never check in the background. dataDir is MineGo's data directory.
//
// Only one MineGo at a time updates the app (holdUpdates). useUpdater
// returns what the "检查更新" button does: in another one, it says so.
// Call it before App.Run.
func useUpdater(api core.API, dataDir string) (check func()) {
	mygo.App.WhenReady(func() {
		if v := mygo.Updater.RolledBack(); v != "" {
			log.Printf("minego: version %s did not start and was undone", v)
			showMessage(rolledBackMessage(v))
		}
	})
	if !holdUpdates(dataDir) {
		return func() { showMessage(otherUpdatesMessage) }
	}
	// The network settings of downloads apply to updates too. Like Core,
	// this reads them once: a change takes effect at the next launch.
	if cfg, err := api.Settings(); err != nil {
		log.Printf("minego: updates use the system proxy: %v", err)
	} else if client, err := netx.NewClient(cfg.Network, mygoadapter.SystemProxy); err != nil {
		log.Printf("minego: updates use the system proxy: %v", err)
	} else {
		updater.SetHTTPClient(client)
	}
	mygo.Use(updater.New(updaterOptions()))
	return updater.CheckForUpdates
}

// showMessage shows a message dialog without waiting for the answer.
func showMessage(opts mygo.MessageOptions) {
	go func() { _, _ = mygo.Dialog.Message(opts) }()
}

// otherUpdatesMessage answers a check for updates in a MineGo that does not
// hold the lock of holdUpdates.
var otherUpdatesMessage = mygo.MessageOptions{
	Title:   "MineGo Launcher",
	Message: "另一个 MineGo 正在负责更新",
	Detail:  "请在那个窗口里检查更新。如果没有别的窗口，请退出正在运行的游戏，再重新打开 MineGo。",
	Buttons: []string{"好"},
}

func updaterOptions() updater.Options {
	return updater.Options{
		Language: "zh-Hans", // the only language of the interface
		Strings: map[string]updater.Strings{
			"zh-Hans": {
				// Relaunching closes the window, which cancels downloads and
				// leaves games running (see quit in watch.go).
				ReadyMessage: "%[1]s %[2]s 已安装，下次打开时生效。现在重新启动会取消正在进行的下载，不会关闭正在运行的游戏。",
			},
		},
		ErrorDetail: func(err error) string {
			log.Printf("minego: update: %v", err)
			return "常见原因是连不上 GitHub。可以在“设置”中配置代理并重启 MineGo，或到“更多 → 发布页”查看。没有通过签名校验的更新不会安装，当前版本不受影响。"
		},
	}
}

// rolledBackMessage tells that version, installed by an update, did not
// start and that the version before it is back.
func rolledBackMessage(version string) mygo.MessageOptions {
	return mygo.MessageOptions{
		Title:   "MineGo Launcher",
		Message: "已恢复到 " + mygo.App.Version(),
		Detail:  "新版本 " + version + " 在打开窗口前就退出了，MineGo 已自动换回原来的版本，不会再提示安装它。",
		Buttons: []string{"好"},
	}
}
