package gui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/SamuelChung2010/MineGo/core/crash"
	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/internal/gui/fakecore"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestCrashHelp(t *testing.T) {
	fc := fakecore.New(fakecore.Options{ManualStep: true})
	t.Cleanup(fc.Close)
	m := NewModel(fc)
	m.LoadSync(context.Background())
	chosen, asked := "", 0
	m.saveFile = func(o mygo.SaveDialogOptions) (string, error) {
		asked++
		if !strings.HasSuffix(o.DefaultPath, ".zip") {
			t.Errorf("default name %q", o.DefaultPath)
		}
		return chosen, nil
	}
	tt := ui.NewTester(m.View, 1040, 900)
	t.Cleanup(tt.Close)

	end := func(id, message string, err *event.ErrorInfo) {
		t.Helper()
		if err := tt.Click("启动游戏"); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, tt, "the launch task", func() bool { return m.lastLaunchTaskID.Peek() != "" })
		if _, ok := tt.Find("导出崩溃报告"); ok {
			t.Error("a new launch still shows the last crash")
		}
		m.Apply([]event.Event{
			{Kind: event.GameStarted, TaskID: id},
			{Kind: event.TaskFinished, TaskID: m.lastLaunchTaskID.Peek()},
			{Kind: event.GameExited, TaskID: id, Message: message, Err: err},
		})
	}
	failed := &event.ErrorInfo{Code: "launch.exited", Message: "failed"}
	export := func(what string, done func() bool) {
		t.Helper()
		if err := tt.Click("导出崩溃报告"); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, tt, what, func() bool { return !m.crash.saving.Peek() && done() })
	}

	fc.SetCrash("g1", crash.Report{Crashed: true, Causes: []crash.Cause{{Kind: crash.MissingDependency, Details: []string{"Extra 需要 sodium"}}}})
	end("g1", "exit status 1", failed)
	waitUntil(t, tt, "the cause", func() bool { return strings.Contains(m.crash.advice.Peek(), "可能缺少前置模组") })
	if text := m.crash.advice.Peek(); !strings.Contains(text, "· Extra 需要 sodium") || !tt.HasText("异常退出") {
		t.Errorf("crash help: %q", tt.Texts())
	}
	export("the cancelled dialog", func() bool { return asked == 1 })
	if len(fc.Exported()) != 0 || m.crash.result.Peek() != "" {
		t.Errorf("cancelling exported %q, said %q", fc.Exported(), m.crash.result.Peek())
	}
	chosen = "/tmp/report.zip"
	export("the export", func() bool { return tt.HasText("报告已保存到 /tmp/report.zip") })
	fc.SetExportErr(errors.New("disk full"))
	export("the failure", func() bool { return tt.HasText("导出失败：disk full") })

	end("g2", "exit status 1", failed)
	waitUntil(t, tt, "the unknown cause", func() bool { return strings.HasPrefix(m.crash.advice.Peek(), "没能判断出原因") })

	// Ended by the player: no crash.
	fc.SetCrash("g3", crash.Report{})
	end("g3", "signal: terminated", failed)
	waitUntil(t, tt, "the ended game", func() bool { return tt.HasText("游戏已被结束") })
	if _, ok := tt.Find("导出崩溃报告"); ok || m.launchState.Peek() != "succeeded" {
		t.Errorf("an ended game shows as a crash: %q", tt.Texts())
	}

	end("g4", "exit status 0", nil)
	tt.Frame()
	if _, ok := tt.Find("导出崩溃报告"); ok {
		t.Error("a normal exit offers a crash report")
	}
	assertCleanTester(t, tt)
}

func TestDescribeCrash(t *testing.T) {
	for _, k := range []crash.Kind{crash.JavaVersion, crash.MissingDependency, crash.ModConflict, crash.OutOfMemory} {
		if text := describeCrash(crash.Report{Crashed: true, Causes: []crash.Cause{{Kind: k}}}); !strings.HasPrefix(text, "可能") {
			t.Errorf("%s: %q", k, text)
		}
	}
}
