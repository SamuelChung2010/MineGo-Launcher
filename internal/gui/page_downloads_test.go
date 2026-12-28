package gui

import (
	"math"
	"slices"
	"testing"

	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/internal/gui/fakecore"
	"github.com/egoist/mygo/ui"
)

func TestSummarizeTasks(t *testing.T) {
	cases := []struct {
		name          string
		rows          []TaskRow
		wantRunning   int
		wantDone      int
		wantFailed    int
		wantHasProg   bool
		wantProg      float64
		wantProgText  string
		wantSpeedText string
		wantRemaining int64
	}{
		{
			name:          "empty",
			rows:          nil,
			wantHasProg:   false,
			wantProg:      -1,
			wantProgText:  "—",
			wantSpeedText: "0 B/s",
			wantRemaining: 0,
		},
		{
			name: "only finished tasks",
			rows: []TaskRow{
				{ID: "t1", State: "succeeded", Bytes: 100, BytesTotal: 100, BytesPerSec: 1024, Items: 10, ItemsTotal: 10},
				{ID: "t2", State: "failed", Bytes: 50, BytesTotal: 100, Items: 2, ItemsTotal: 10},
				{ID: "t3", State: "cancelled", Bytes: 10, BytesTotal: 100, Items: 1, ItemsTotal: 10},
			},
			wantDone:      1,
			wantFailed:    1,
			wantHasProg:   false,
			wantProg:      -1,
			wantProgText:  "—",
			wantSpeedText: "0 B/s",
			wantRemaining: 0,
		},
		{
			name: "single running unknown progress",
			rows: []TaskRow{
				{ID: "t1", State: "running", Stage: "plan"},
			},
			wantRunning:   1,
			wantHasProg:   false,
			wantProg:      -1,
			wantProgText:  "—",
			wantSpeedText: "0 B/s",
			wantRemaining: 0,
		},
		{
			name: "single running with bytes",
			rows: []TaskRow{
				{ID: "t1", State: "running", Bytes: 739, BytesTotal: 1000, BytesPerSec: 5 * 1024 * 1024, Items: 30, ItemsTotal: 100},
			},
			wantRunning:   1,
			wantHasProg:   true,
			wantProg:      0.739,
			wantProgText:  "73.9 %",
			wantSpeedText: "5.0 MB/s",
			wantRemaining: 70,
		},
		{
			name: "two running both with bytes uses byte weighting",
			rows: []TaskRow{
				{ID: "t1", State: "running", Bytes: 100, BytesTotal: 200, BytesPerSec: 2 * 1024 * 1024, Items: 1, ItemsTotal: 4},
				{ID: "t2", State: "running", Bytes: 100, BytesTotal: 800, BytesPerSec: 3 * 1024 * 1024, Items: 2, ItemsTotal: 10},
			},
			wantRunning:   2,
			wantHasProg:   true,
			wantProg:      0.2,
			wantProgText:  "20.0 %",
			wantSpeedText: "5.0 MB/s",
			wantRemaining: 11,
		},
		{
			name: "two running mixed bytes and items uses average",
			rows: []TaskRow{
				{ID: "t1", State: "running", Bytes: 50, BytesTotal: 100, BytesPerSec: 1024 * 1024, Items: 5, ItemsTotal: 10},
				{ID: "t2", State: "running", Items: 1, ItemsTotal: 4},
			},
			wantRunning:   2,
			wantHasProg:   true,
			wantProg:      0.375,
			wantProgText:  "37.5 %",
			wantSpeedText: "1.0 MB/s",
			wantRemaining: 8,
		},
		{
			name: "two running one unknown progress one known uses average",
			rows: []TaskRow{
				{ID: "t1", State: "running", Bytes: 60, BytesTotal: 100, Items: 3, ItemsTotal: 5},
				{ID: "t2", State: "running", Stage: "plan"},
			},
			wantRunning:   2,
			wantHasProg:   true,
			wantProg:      0.3,
			wantProgText:  "30.0 %",
			wantSpeedText: "0 B/s",
			wantRemaining: 2,
		},
		{
			name: "running mixed with finished excludes finished",
			rows: []TaskRow{
				{ID: "t1", State: "succeeded", Bytes: 1000, BytesTotal: 1000, BytesPerSec: 999999, Items: 1, ItemsTotal: 100},
				{ID: "t2", State: "running", Bytes: 25, BytesTotal: 100, BytesPerSec: 2048, Items: 1, ItemsTotal: 4},
			},
			wantRunning:   1,
			wantDone:      1,
			wantHasProg:   true,
			wantProg:      0.25,
			wantProgText:  "25.0 %",
			wantSpeedText: "2.0 KB/s",
			wantRemaining: 3,
		},
		{
			name: "clamps overflow bytes and items and negative speed",
			rows: []TaskRow{
				{ID: "t1", State: "running", Bytes: 150, BytesTotal: 100, BytesPerSec: -50, Items: 12, ItemsTotal: 10},
			},
			wantRunning:   1,
			wantHasProg:   true,
			wantProg:      1.0,
			wantProgText:  "100.0 %",
			wantSpeedText: "0 B/s",
			wantRemaining: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := summarizeTasks(tc.rows)
			if got.Running != tc.wantRunning || got.Done != tc.wantDone || got.Failed != tc.wantFailed {
				t.Errorf("counts = (run=%d done=%d fail=%d), want (%d %d %d)",
					got.Running, got.Done, got.Failed, tc.wantRunning, tc.wantDone, tc.wantFailed)
			}
			if got.HasProgress != tc.wantHasProg {
				t.Errorf("HasProgress = %v, want %v", got.HasProgress, tc.wantHasProg)
			}
			if tc.wantHasProg && math.Abs(got.Progress-tc.wantProg) > 1e-9 {
				t.Errorf("Progress = %v, want %v", got.Progress, tc.wantProg)
			}
			if txt := formatTotalProgress(got); txt != tc.wantProgText {
				t.Errorf("formatTotalProgress = %q, want %q", txt, tc.wantProgText)
			}
			if spd := formatSummarySpeed(got.BytesPerSec); spd != tc.wantSpeedText {
				t.Errorf("formatSummarySpeed = %q, want %q", spd, tc.wantSpeedText)
			}
			if got.RemainingFiles != tc.wantRemaining {
				t.Errorf("RemainingFiles = %d, want %d", got.RemainingFiles, tc.wantRemaining)
			}
		})
	}
}

func TestMergeExpectedStages(t *testing.T) {
	cases := []struct {
		name string
		seen []string
		kind string
		want []string
	}{
		{
			name: "install starts at plan",
			seen: []string{"plan"},
			kind: taskKindInstall,
			want: []string{"plan", "download", "post-process"},
		},
		{
			name: "install on Apple Silicon with resolve first",
			seen: []string{"resolve", "plan"},
			kind: taskKindInstall,
			want: []string{"resolve", "plan", "download", "post-process"},
		},
		{
			name: "install with coalesced post-process keeps java after post-process",
			seen: []string{"resolve", "plan", "download", "java", "java-runtime"},
			kind: taskKindInstall,
			want: []string{"resolve", "plan", "download", "post-process", "java", "java-runtime"},
		},
		{
			name: "launch with optional resolve and java-runtime",
			seen: []string{"resolve", "plan", "download", "post-process", "java", "java-runtime"},
			kind: taskKindLaunch,
			want: []string{"resolve", "plan", "download", "post-process", "java", "java-runtime", "launch"},
		},
		{
			name: "fast cached launch coalesced to launch keeps canonical order",
			seen: []string{"launch"},
			kind: taskKindLaunch,
			want: []string{"plan", "download", "post-process", "java", "launch"},
		},
		{
			name: "unknown kind lists only seen stages",
			seen: []string{"assets", "verify"},
			kind: "",
			want: []string{"assets", "verify"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := mergeExpectedStages(tc.seen, tc.kind)
			if !slices.Equal(got, tc.want) {
				t.Errorf("mergeExpectedStages(%v, %q) = %v, want %v", tc.seen, tc.kind, got, tc.want)
			}
		})
	}
}

func TestComputeStepDisplay(t *testing.T) {
	installStages := []string{"plan", "download", "post-process"}
	cases := []struct {
		name    string
		row     TaskRow
		stages  []string
		stageID string
		want    stepDisplay
	}{
		{
			name:    "active stage without progress shows ellipsis",
			row:     TaskRow{State: "running", Stage: "plan", Stages: []string{"plan"}},
			stages:  installStages,
			stageID: "plan",
			want:    stepDisplay{State: stepActive, Status: "…"},
		},
		{
			name:    "queued stage shows ellipsis",
			row:     TaskRow{State: "running", Stage: "plan", Stages: []string{"plan"}},
			stages:  installStages,
			stageID: "download",
			want:    stepDisplay{State: stepQueued, Status: "•"},
		},
		{
			name:    "seen prior stage shows check",
			row:     TaskRow{State: "running", Stage: "download", Stages: []string{"plan", "download"}, Bytes: 40, BytesTotal: 100},
			stages:  installStages,
			stageID: "plan",
			want:    stepDisplay{State: stepDone, Status: "✓"},
		},
		{
			name:    "active stage with progress shows percent",
			row:     TaskRow{State: "running", Stage: "download", Stages: []string{"plan", "download"}, Bytes: 40, BytesTotal: 100},
			stages:  installStages,
			stageID: "download",
			want:    stepDisplay{State: stepActive, Status: "40%"},
		},
		{
			name:    "succeeded marks all steps check",
			row:     TaskRow{State: "succeeded", Stage: "post-process", Stages: []string{"plan", "download", "post-process"}},
			stages:  installStages,
			stageID: "post-process",
			want:    stepDisplay{State: stepDone, Status: "✓"},
		},
		{
			name:    "failed marks current stage cross",
			row:     TaskRow{State: "failed", Stage: "download", Stages: []string{"plan", "download"}},
			stages:  installStages,
			stageID: "download",
			want:    stepDisplay{State: stepFailed, Status: "✗"},
		},
		{
			name:    "cancelled marks current stage cancelled",
			row:     TaskRow{State: "cancelled", Stage: "download", Stages: []string{"plan", "download"}},
			stages:  installStages,
			stageID: "download",
			want:    stepDisplay{State: stepCancelled, Status: "已取消"},
		},
		{
			name:    "coalesced prior expected stage shows check",
			row:     TaskRow{State: "running", Stage: "launch", Stages: []string{"plan", "launch"}},
			stages:  []string{"plan", "download", "post-process", "java", "launch"},
			stageID: "java",
			want:    stepDisplay{State: stepDone, Status: "✓"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := computeStepDisplay(tc.row, tc.stages, tc.stageID)
			if got != tc.want {
				t.Errorf("computeStepDisplay(%q) = %+v, want %+v", tc.stageID, got, tc.want)
			}
		})
	}
}

func TestTaskManagerEmptyState(t *testing.T) {
	m := NewModel(nil)
	tt := ui.NewTester(m.View, 1040, 680)
	t.Cleanup(tt.Close)

	m.SetPage(PageDownloads)
	tt.Frame()
	for _, want := range []string{"任务管理", "总进度", "—", "下载速度", "0 B/s", "剩余文件", "0", "没有任务", "前往版本列表"} {
		if !tt.HasText(want) {
			t.Errorf("missing %q on empty task manager page: %q", want, tt.Texts())
		}
	}
	if a, ok := tt.AccessByRole(ui.RoleButton, "清理已完成"); !ok || !a.Disabled {
		t.Errorf("expected 清理已完成 button disabled when empty, got ok=%v info=%+v", ok, a)
	}
	assertCleanTester(t, tt)
}

func TestTaskManagerInstallLifecycleAndSteps(t *testing.T) {
	m := NewModel(nil)
	tt := ui.NewTester(m.View, 1040, 680)
	t.Cleanup(tt.Close)

	m.SetPage(PageDownloads)
	tt.Frame()

	// Register t1 as an install task via installingByVersion (no name parsing).
	m.installingByVersion.Set(map[string]string{"1.21.4": "t1"})
	m.Apply([]event.Event{
		{Kind: event.TaskStarted, TaskID: "t1", Name: "安装 Minecraft 1.21.4", Stage: "plan"},
	})
	tt.Frame()

	// All 3 expected install steps should be listed; plan active (no total yet -> …), download & post-process queued (•).
	for _, want := range []string{"安装 Minecraft 1.21.4", "生成安装计划", "下载游戏文件", "整理游戏文件", "…", "•", "—", "0 B/s"} {
		if !tt.HasText(want) {
			t.Errorf("plan stage missing %q: %q", want, tt.Texts())
		}
	}
	if tt.HasText("✓") {
		t.Errorf("unexpected ✓ during plan stage: %q", tt.Texts())
	}

	// Transition to download stage with progress.
	m.Apply([]event.Event{
		{
			Kind:   event.TaskProgress,
			TaskID: "t1",
			Stage:  "download",
			Progress: event.Progress{
				Bytes:       40 * 1024 * 1024,
				BytesTotal:  100 * 1024 * 1024,
				BytesPerSec: 8 * 1024 * 1024,
				Items:       20,
				ItemsTotal:  100,
			},
		},
	})
	tt.Frame()

	for _, want := range []string{"✓", "40%", "40.0 %", "8.0 MB/s", "80"} {
		if !tt.HasText(want) {
			t.Errorf("download stage missing %q: %q", want, tt.Texts())
		}
	}

	// Transition to post-process stage.
	m.Apply([]event.Event{
		{
			Kind:   event.TaskProgress,
			TaskID: "t1",
			Stage:  "post-process",
			Progress: event.Progress{
				Bytes:      100 * 1024 * 1024,
				BytesTotal: 100 * 1024 * 1024,
				Items:      100,
				ItemsTotal: 100,
			},
		},
	})
	tt.Frame()
	if !tt.HasText("100%") || !tt.HasText("100.0 %") {
		t.Errorf("post-process stage missing 100%%: %q", tt.Texts())
	}

	// Finish task: all steps ✓, summary resets to — / 0 B/s / 0, 清理已完成 enabled.
	m.Apply([]event.Event{
		{Kind: event.TaskFinished, TaskID: "t1", Stage: "post-process"},
	})
	tt.Frame()
	for _, want := range []string{"完成", "✓", "—", "0 B/s"} {
		if !tt.HasText(want) {
			t.Errorf("finished stage missing %q: %q", want, tt.Texts())
		}
	}
	if tt.HasText("…") || tt.HasText("•") {
		t.Errorf("unexpected pending step after task finished: %q", tt.Texts())
	}
	if err := tt.Click("清理已完成"); err != nil {
		t.Fatalf("click 清理已完成: %v", err)
	}
	if !tt.HasText("没有任务") {
		t.Errorf("expected empty state after clearing finished tasks: %q", tt.Texts())
	}
	assertCleanTester(t, tt)
}

func TestTaskManagerLaunchStepsAndOptionalStages(t *testing.T) {
	m := NewModel(nil)
	tt := ui.NewTester(m.View, 1040, 680)
	t.Cleanup(tt.Close)

	m.SetPage(PageDownloads)
	tt.Frame()

	m.lastLaunchTaskID.Set("launch-1")
	m.Apply([]event.Event{
		{Kind: event.TaskStarted, TaskID: "launch-1", Name: "启动 1.21.4", Stage: "plan"},
	})
	tt.Frame()

	// Normal 5 launch steps appear; optional stages resolve and java-runtime do not yet.
	for _, want := range []string{"生成安装计划", "下载游戏文件", "整理游戏文件", "准备 Java 运行时", "启动游戏进程"} {
		if !tt.HasText(want) {
			t.Errorf("launch card missing expected step %q: %q", want, tt.Texts())
		}
	}
	if tt.HasText("解析版本信息") || tt.HasText("下载 Java 运行时") {
		t.Errorf("optional stages should not appear before reported: %q", tt.Texts())
	}

	// Emit optional java-runtime stage -> now it appears.
	m.Apply([]event.Event{
		{Kind: event.TaskProgress, TaskID: "launch-1", Stage: "java"},
		{Kind: event.TaskProgress, TaskID: "launch-1", Stage: "java-runtime", Progress: event.Progress{Bytes: 50, BytesTotal: 100}},
	})
	tt.Frame()
	if !tt.HasText("下载 Java 运行时") || !tt.HasText("50%") {
		t.Errorf("optional java-runtime stage not shown: %q", tt.Texts())
	}
	assertCleanTester(t, tt)
}

func TestTaskManagerFailureAndCancel(t *testing.T) {
	fc, m, tt := newWiredTestHarness(t, fakecore.Options{
		FailVersions: map[string]*event.ErrorInfo{
			"25w13a": {Code: "download.checksum", Message: "SHA-1 校验失败", Retryable: true},
		},
	})

	// Start a failing install and verify failure step shows ✗ + error banner + retained expected steps.
	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("快照"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("安装 25w13a"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("开始安装"); err != nil {
		t.Fatal(err)
	}
	openActivity(t, tt)
	for fc.StepAll() > 0 {
	}
	waitUntil(t, tt, "25w13a failed on task manager page", func() bool {
		return tt.HasText("✗") && tt.HasText("文件校验失败，请重试") && tt.HasText("失败原因：SHA-1 校验失败（download.checksum）")
	})
	// Even after installingByVersion was pruned on failure, expected post-process step remains listed as queued •.
	if !tt.HasText("整理游戏文件") || !tt.HasText("•") {
		t.Errorf("expected remaining install step after failure: %q", tt.Texts())
	}

	// Start a second install and cancel it from the task card.
	if err := tt.Click("下载"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("安装 25w14a"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("开始安装"); err != nil {
		t.Fatal(err)
	}
	openActivity(t, tt)
	cancelID := m.installingByVersion.Peek()["25w14a"]
	if cancelID == "" {
		t.Fatal("missing installing task ID for 25w14a")
	}
	waitUntil(t, tt, "25w14a running", func() bool {
		return tt.HasText("安装 Minecraft 25w14a")
	})
	fc.StepAll()
	fc.StepAll()
	waitUntil(t, tt, "25w14a downloading", func() bool {
		return tt.HasText("25%")
	})
	if err := tt.Click("取消 " + cancelID); err != nil {
		t.Fatalf("click cancel: %v", err)
	}
	waitUntil(t, tt, "25w14a cancelled and summary reset", func() bool {
		return tt.HasText("已取消") && tt.HasText("—") && tt.HasText("0 B/s")
	})

	assertCleanTester(t, tt)
}

func TestTaskManagerParallelTasksSummary(t *testing.T) {
	m := NewModel(nil)
	tt := ui.NewTester(m.View, 1040, 680)
	t.Cleanup(tt.Close)

	m.SetPage(PageDownloads)
	tt.Frame()

	m.installingByVersion.Set(map[string]string{
		"1.20.4": "t1",
		"1.21.4": "t2",
	})
	m.Apply([]event.Event{
		{
			Kind:   event.TaskStarted,
			TaskID: "t1",
			Name:   "安装 Minecraft 1.20.4",
			Stage:  "download",
			Progress: event.Progress{
				Bytes:       100 * 1024 * 1024,
				BytesTotal:  200 * 1024 * 1024,
				BytesPerSec: 4 * 1024 * 1024,
				Items:       10,
				ItemsTotal:  50,
			},
		},
		{
			Kind:   event.TaskStarted,
			TaskID: "t2",
			Name:   "安装 Minecraft 1.21.4",
			Stage:  "download",
			Progress: event.Progress{
				Bytes:       100 * 1024 * 1024,
				BytesTotal:  800 * 1024 * 1024,
				BytesPerSec: 6 * 1024 * 1024,
				Items:       5,
				ItemsTotal:  25,
			},
		},
	})
	tt.Frame()

	// Combined: (100+100)/(200+800) = 20.0 %, speed = 10.0 MB/s, remaining = (50-10)+(25-5) = 60.
	for _, want := range []string{"20.0 %", "10.0 MB/s", "60"} {
		if !tt.HasText(want) {
			t.Errorf("parallel summary missing %q: %q", want, tt.Texts())
		}
	}

	// Finish t1 -> summary should reflect only t2 (100/800 = 12.5 %, 6.0 MB/s, 20 remaining).
	m.Apply([]event.Event{
		{Kind: event.TaskFinished, TaskID: "t1", Stage: "post-process"},
	})
	tt.Frame()
	for _, want := range []string{"12.5 %", "6.0 MB/s", "20"} {
		if !tt.HasText(want) {
			t.Errorf("after t1 finished, summary missing %q: %q", want, tt.Texts())
		}
	}

	// Finish t2 -> summary resets to — / 0 B/s / 0.
	m.Apply([]event.Event{
		{Kind: event.TaskFinished, TaskID: "t2", Stage: "post-process"},
	})
	tt.Frame()
	for _, want := range []string{"—", "0 B/s"} {
		if !tt.HasText(want) {
			t.Errorf("after all finished, summary missing %q: %q", want, tt.Texts())
		}
	}

	assertCleanTester(t, tt)
}

func TestTaskManagerResponsiveLayout(t *testing.T) {
	m := NewModel(nil)
	tt := ui.NewTester(m.View, 1280, 720)
	t.Cleanup(tt.Close)
	m.SetPage(PageDownloads)
	tt.Frame()
	m.Apply([]event.Event{
		{Kind: event.TaskStarted, TaskID: "a", Name: "安装 Minecraft 1.21.4", Stage: "download"},
		{Kind: event.TaskStarted, TaskID: "b", Name: "安装 Minecraft 1.20.4", Stage: "download"},
	})
	tt.Frame()

	find := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok || r.W <= 0 || r.H <= 0 {
			t.Fatalf("missing or empty %q: %+v", label, r)
		}
		return r
	}
	for _, width := range []float32{1280, 800, 1280} {
		tt.Resize(width, 720)
		first := find("总进度")
		prev := first
		for _, label := range []string{"下载速度", "剩余文件", "进行中任务"} {
			r := find(label)
			if r.Y != first.Y || r.X < prev.X+prev.W || r.X+r.W > width {
				t.Fatalf("width %.0f: %q not in summary row: %+v after %+v", width, label, r, prev)
			}
			prev = r
		}
		a, b := find("任务进度 a"), find("任务进度 b")
		if a.W != b.W || a.Y <= first.Y || b.Y <= first.Y {
			t.Fatalf("width %.0f: expected equal cards below summary: %+v %+v", width, a, b)
		}
		if width == 800 {
			if a.X != b.X || a.Y == b.Y || a.X+a.W < width-48 {
				t.Fatalf("expected stacked full-width cards: %+v %+v", a, b)
			}
		} else if a.Y != b.Y || min(a.X, b.X)+a.W >= max(a.X, b.X) || max(a.X, b.X)+a.W < width-48 {
			t.Fatalf("expected two columns filling the workspace: %+v %+v", a, b)
		}
	}

	m.Apply([]event.Event{{Kind: event.TaskFinished, TaskID: "a"}})
	tt.Frame()
	if err := tt.Click("清理已完成"); err != nil {
		t.Fatal(err)
	}
	if b := find("任务进度 b"); b.W < 900 {
		t.Errorf("single remaining card did not expand: %+v", b)
	}
	assertCleanTester(t, tt)
}

func TestTaskManagerNarrowWindowLayout(t *testing.T) {
	m := NewModel(nil)
	tt := ui.NewTester(m.View, 780, 520)
	t.Cleanup(tt.Close)

	m.SetPage(PageDownloads)
	tt.Frame()
	m.installingByVersion.Set(map[string]string{"1.21.4": "t1"})
	m.Apply([]event.Event{
		{
			Kind:   event.TaskStarted,
			TaskID: "t1",
			Name:   "安装 Minecraft 1.21.4",
			Stage:  "download",
			Progress: event.Progress{
				Bytes:       50 * 1024 * 1024,
				BytesTotal:  100 * 1024 * 1024,
				BytesPerSec: 5 * 1024 * 1024,
				Items:       5,
				ItemsTotal:  10,
			},
		},
	})
	tt.Frame()

	for _, want := range []string{"总进度", "50.0 %", "安装 Minecraft 1.21.4", "下载游戏文件"} {
		if !tt.HasText(want) {
			t.Errorf("narrow window missing %q: %q", want, tt.Texts())
		}
	}
	assertCleanTester(t, tt)
}

// Issue #82: a download or install that ends shows a toast wherever the
// user is, failures with their reason; 查看 opens the task manager.
// Launches have their own card and show none.
func TestTaskEndToasts(t *testing.T) {
	m := NewModel(nil)
	tt := ui.NewTester(m.View, 1040, 680)
	t.Cleanup(tt.Close)
	m.SetPage(PageHome)
	tt.Frame()

	m.Apply([]event.Event{
		{Kind: event.TaskStarted, TaskID: "t1", Name: "安装 Minecraft 26.4"},
		{Kind: event.TaskFinished, TaskID: "t1"},
	})
	tt.Frame()
	if !tt.HasText("安装 Minecraft 26.4 已完成") {
		t.Fatalf("no toast for a finished install: %q", tt.Texts())
	}
	if err := tt.Click("查看"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if m.page.Peek() != PageDownloads {
		t.Errorf("查看 opened %q, want the task manager", m.page.Peek())
	}

	m.SetPage(PageHome)
	m.Apply([]event.Event{
		{Kind: event.TaskStarted, TaskID: "t2", Name: "安装 钠"},
		{Kind: event.TaskFailed, TaskID: "t2", Err: &event.ErrorInfo{Code: "x.unknown", Message: "连接被重置"}},
	})
	tt.Frame()
	if !tt.HasText("安装 钠 失败") || !tt.HasText("连接被重置") {
		t.Errorf("no failure toast with its reason: %q", tt.Texts())
	}

	m.lastLaunchTaskID.Set("t3")
	m.Apply([]event.Event{
		{Kind: event.TaskStarted, TaskID: "t3", Name: "启动 26.4"},
		{Kind: event.TaskFinished, TaskID: "t3"},
		{Kind: event.TaskStarted, TaskID: "t4", Name: "安装 光影"},
		{Kind: event.TaskCancelled, TaskID: "t4"},
	})
	tt.Frame()
	if tt.HasText("启动 26.4 已完成") || tt.HasText("安装 光影 已完成") || tt.HasText("安装 光影 失败") {
		t.Errorf("toast for a launch or a cancelled task: %q", tt.Texts())
	}
	assertCleanTester(t, tt)
}

// PR #83 review: while a launch waits for its task ID, an ended task may or
// may not be that launch. Its toast waits until the ID is known: the launch
// gets none, a modpack that ended meanwhile gets its own, in either order,
// and also when the user cancels the launch before its ID arrives.
func TestTaskEndToastsWhileLaunchPending(t *testing.T) {
	for _, c := range []struct {
		name                string
		launchFirst, cancel bool
	}{{"launch first", true, false}, {"modpack first", false, false}, {"cancelled launch", true, true}} {
		m := NewModel(nil)
		tt := ui.NewTester(m.View, 1040, 680)
		m.SetPage(PageHome)
		tt.Frame()

		m.launchPending = true
		m.launchHolds = 1
		launch := []event.Event{
			{Kind: event.TaskStarted, TaskID: "t5", Name: "启动 26.4"},
			{Kind: event.TaskFailed, TaskID: "t5", Err: &event.ErrorInfo{Message: "Java 不可用"}},
		}
		pack := []event.Event{
			{Kind: event.TaskStarted, TaskID: "t6", Name: "安装整合包 测试"},
			{Kind: event.TaskFinished, TaskID: "t6"},
		}
		if c.launchFirst {
			m.Apply(launch)
			m.Apply(pack)
		} else {
			m.Apply(pack)
			m.Apply(launch)
		}
		if c.cancel {
			m.cancelLaunch()
		}
		tt.Frame()
		if tt.HasText("安装整合包 测试 已完成") || tt.HasText("启动 26.4 失败") {
			t.Errorf("%s: toast before the launch ID was known: %q", c.name, tt.Texts())
		}
		m.launchResolved("t5")
		if !c.cancel {
			m.lastLaunchTaskID.Set("t5")
		}
		tt.Frame()
		if !tt.HasText("安装整合包 测试 已完成") {
			t.Errorf("%s: the modpack's toast was lost: %q", c.name, tt.Texts())
		}
		if tt.HasText("启动 26.4 失败") {
			t.Errorf("%s: toast for the launch", c.name)
		}
		assertCleanTester(t, tt)
		tt.Close()
	}
}

// PR #83 review: toasts never cover the task manager's buttons. Opening it
// closes them, and a task ending there shows none.
func TestTaskEndToastsLeaveTaskManagerUsable(t *testing.T) {
	m := NewModel(nil)
	tt := ui.NewTester(m.View, 1040, 680)
	t.Cleanup(tt.Close)
	m.SetPage(PageHome)
	tt.Frame()
	m.Apply([]event.Event{
		{Kind: event.TaskStarted, TaskID: "a", Name: "安装 A"},
		{Kind: event.TaskStarted, TaskID: "b", Name: "安装 B"},
		{Kind: event.TaskFailed, TaskID: "b", Err: &event.ErrorInfo{Message: "坏了"}},
	})
	tt.Frame()
	if !tt.HasText("安装 B 失败") {
		t.Fatalf("no failure toast: %q", tt.Texts())
	}
	m.SetPage(PageDownloads)
	tt.Frame()
	if tt.HasText("安装 B 失败") {
		t.Errorf("toast still shows in the task manager: %q", tt.Texts())
	}
	m.Apply([]event.Event{
		{Kind: event.TaskStarted, TaskID: "c", Name: "安装 C"},
		{Kind: event.TaskFailed, TaskID: "c", Err: &event.ErrorInfo{Message: "也坏了"}},
	})
	tt.Frame()
	if tt.HasText("安装 C 失败") {
		t.Errorf("toast in the task manager: %q", tt.Texts())
	}
	if err := tt.Click("取消 a"); err != nil {
		t.Errorf("cancel of another task: %v", err)
	}
	assertCleanTester(t, tt)
}

func TestStoppedTaskStepHistory(t *testing.T) {
	stages := []string{"plan", "download", "post-process", "java"}
	for _, state := range []string{"failed", "cancelled"} {
		row := TaskRow{State: state, Stage: "java"}
		for _, stage := range stages[:3] {
			if got := computeStepDisplay(row, stages, stage); got != (stepDisplay{State: stepQueued, Status: "•"}) {
				t.Errorf("%s unseen %s: %+v", state, stage, got)
			}
		}
		row.Stages = []string{"plan", "java"}
		if got := computeStepDisplay(row, stages, "plan"); got != (stepDisplay{State: stepDone, Status: "✓"}) {
			t.Errorf("%s recorded plan: %+v", state, got)
		}
	}
}
