package gui

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/SamuelChung2010/MineGo/core/crash"
	s "github.com/egoist/mygo/style"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// crashState is the help the launch card offers after a crash. Main thread
// only.
type crashState struct {
	// session is the crashed game's session; empty hides the help.
	session *ui.Signal[string]
	advice  *ui.Signal[string]
	saving  *ui.Signal[bool]
	result  *ui.Signal[string]
}

func newCrashState() crashState {
	return crashState{
		session: ui.NewSignal(""), advice: ui.NewSignal(""),
		saving: ui.NewSignal(false), result: ui.NewSignal(""),
	}
}

func (c crashState) clear() {
	c.session.Set("")
	c.advice.Set("")
	c.saving.Set(false)
	c.result.Set("")
}

// crashTexts are what may have happened and what to do next. They say "可能":
// Core found the words in a log, which does not prove the cause.
var crashTexts = map[crash.Kind][2]string{
	crash.JavaVersion:       {"可能是 Java 版本不对", "到「设置」把 Java 改成“自动选择”，再启动一次。"},
	crash.MissingDependency: {"可能缺少前置模组，或者它的版本不对", "到「下载」搜索并安装下面的模组，选和游戏、加载器一致的版本。"},
	crash.ModConflict:       {"可能有模组重复、互相冲突，或不支持当前版本", "到「管理内容」禁用其中一个，或换成合适的版本，再启动一次。"},
	crash.OutOfMemory:       {"可能是内存不足", "先关掉其他占内存的程序，再到「设置」调整最大内存。"},
}

// describeCrash puts a report into words.
func describeCrash(r crash.Report) string {
	var parts []string
	for _, c := range r.Causes {
		text, ok := crashTexts[c.Kind]
		if !ok {
			continue
		}
		part := text[0] + "。" + text[1]
		for _, d := range c.Details {
			part += "\n· " + d
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return "没能判断出原因。可以导出报告，发给能帮忙的人看。"
	}
	return strings.Join(parts, "\n\n")
}

// explainCrash asks Core why the game of session id ended, off the main
// thread: Core reads the game's crash reports.
func (m *Model) explainCrash(id string) {
	m.crash.clear()
	if m.api == nil {
		return
	}
	m.crash.session.Set(id)
	m.crash.advice.Set("正在查找可能的原因…")
	show := func(r crash.Report, err error) {
		if m.crash.session.Peek() != id {
			return // another launch began
		}
		switch {
		case err != nil:
			m.crash.advice.Set("没能分析这次退出：" + err.Error())
		case !r.Crashed:
			m.crash.clear()
			m.launchState.Set("succeeded")
			m.launchStatus.Set("最近一次启动：游戏已被结束")
		default:
			m.crash.advice.Set(describeCrash(r))
		}
	}
	ctx, cancel := context.WithTimeout(m.baseContext(), 30*time.Second)
	post := m.getPost()
	if post == nil {
		defer cancel()
		show(m.api.CrashReport(ctx, id))
		return
	}
	go func() {
		defer cancel()
		r, err := m.api.CrashReport(ctx, id)
		post(func() { show(r, err) })
	}()
}

// exportCrash asks where to save the report and has Core write it there.
func (m *Model) exportCrash() {
	id, post := m.crash.session.Peek(), m.getPost()
	if id == "" || post == nil || m.crash.saving.Peek() {
		return
	}
	m.crash.saving.Set(true)
	m.crash.result.Set("")
	ctx, save := m.baseContext(), m.saveFile
	go func() {
		path, err := save(mygo.SaveDialogOptions{
			Title:             "保存崩溃报告",
			DefaultPath:       "MineGo崩溃报告-" + time.Now().Format("20060102-150405") + ".zip",
			Filters:           []mygo.FileFilter{{Name: "ZIP 压缩包", Extensions: []string{"zip"}}},
			CreateDirectories: true,
		})
		result := ""
		switch {
		case err != nil:
			result = "无法打开保存窗口：" + err.Error()
		case path != "":
			result = "报告已保存：" + filepath.Base(path)
			if err := m.api.ExportCrashReport(ctx, id, path); err != nil {
				result = "导出失败：" + err.Error()
			}
		}
		post(func() {
			if m.crash.session.Peek() == id {
				m.crash.saving.Set(false)
				m.crash.result.Set(result)
			}
		})
	}()
}

// crashHelp is the part of the launch card below a crash's status.
func (m *Model) crashHelp() {
	ui.Column().Style(s.Width(s.Fill), s.Gap(sp12)).Children(func() {
		ui.Text(m.crash.advice)
		ui.Row().Style(lineStyle, s.Gap(sp12)).Children(func() {
			button(func() string {
				if m.crash.saving.Get() {
					return "正在导出…"
				}
				return "导出崩溃报告"
			}).Label("导出崩溃报告").Style(s.NoShrink(true)).Disabled(m.crash.saving.Get).OnClick(m.exportCrash)
			ui.Text("只保存到你选的位置，不会上传。登录凭据和个人路径会去掉，日志里仍可能有玩家名、服务器地址和聊天内容，发给别人前请看一眼。").Style(captionStyle, s.Grow(1), s.Basis(0))
		})
		ui.Show(func() bool { return m.crash.result.Get() != "" }, func() {
			ui.Text(m.crash.result).Style(captionStyle)
		})
	})
}
