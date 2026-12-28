package gui

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type taskSummary struct {
	Name           string // label when a single task is running
	Running        int
	Done           int
	Failed         int
	Cancelled      int
	HasProgress    bool
	Progress       float64
	BytesPerSec    int64
	RemainingFiles int64
}

type stepState int

const (
	stepQueued stepState = iota
	stepActive
	stepDone
	stepFailed
	stepCancelled
)

type stepDisplay struct {
	State  stepState
	Status string
}

// The bottom bar lives outside page lifetimes. Progress events update its
// bindings without recreating the button or interrupting keyboard focus.
func (m *Model) activityBar(summary *ui.Memo[taskSummary]) {
	ui.Show(func() bool { return m.page.Get() != PageDownloads && summary.Get().Running > 0 }, func() {
		ui.ButtonBase().Label("查看任务详情").Style(activityStyle).OnClick(func() {
			m.SetPage(PageDownloads)
		}).Children(func() {
			ui.Icon(iconDownload).Style(square(iconSmall), successTextStyle)
			ui.Text(func() string {
				st := summary.Get()
				if st.Running > 1 {
					return fmt.Sprintf("%d 项进行中", st.Running)
				}
				return st.Name
			}).Style(flexStyle, strongStyle, s.SingleLine(true))
			ui.Text(func() string { return formatSummarySpeed(summary.Get().BytesPerSec) }).Style(captionStyle)
			ui.Box().Style(activityTrackStyle).Children(func() {
				animatedProgress(func() float64 { return summary.Get().Progress }, "总下载进度")
			})
			ui.Text(func() string {
				st := summary.Get()
				if !st.HasProgress {
					return "进行中"
				}
				return formatTotalProgress(st)
			}).Style(activityValueStyle)
			ui.Icon(iconChevronRight).Style(square(iconSmall), mutedStyle)
		})
	})
}

func (m *Model) downloadsPage(summary *ui.Memo[taskSummary], back func()) {
	headerSubtitle := ui.NewMemo(func() string {
		st := summary.Get()
		return fmt.Sprintf("进行中 %d · 已完成 %d · 失败 %d", st.Running, st.Done, st.Failed)
	})

	hasDone := m.tasks.Select(func(rows *[]TaskRow) bool {
		for _, r := range *rows {
			if r.State != "running" {
				return true
			}
		}
		return false
	})

	isEmpty := m.tasks.Select(func(rows *[]TaskRow) bool {
		return len(*rows) == 0
	})

	// Page header.
	ui.Row().Style(pageHeaderRowStyle).Children(func() {
		ui.ButtonBase().Label("返回上一页").Style(ghostStyle).OnClick(back).Children(func() {
			ui.Icon(iconArrowLeft).Style(square(iconSmall))
		})
		ui.Column().Style(s.Grow(1), s.Gap(sp4)).Children(func() {
			ui.Text("任务管理").Style(pageTitleStyle)
			ui.Text(headerSubtitle).Style(mutedStyle)
		})
		button("清理已完成").
			Disabled(func() bool { return !hasDone.Get() }).
			OnClick(m.clearFinishedTasks)
	})

	ui.Box().Style(taskMetricsStyle).Children(func() {
		taskMetric("总进度", func() string { return formatTotalProgress(summary.Get()) })
		taskMetric("下载速度", func() string { return formatSummarySpeed(summary.Get().BytesPerSec) })
		taskMetric("剩余文件", func() string { return fmt.Sprint(summary.Get().RemainingFiles) })
		taskMetric("进行中任务", func() string { return fmt.Sprint(summary.Get().Running) })
	})

	// Two cards fit once both have room for their title, controls and footer.
	// A basis just under half leaves space for the gap and caps each row at
	// two cards. Grow gives a lone card the entire row, even after clearing.
	next := staggerRows()
	ui.Row().Style(taskManagerBodyStyle).Children(func() {
		// Empty state card.
		ui.Show(isEmpty, func() {
			emptyState(iconTasks, "没有任务", "下载和启动进度都会显示在这里。", "前往版本列表", func() { m.page.Set(PageVersions) })
		})

		// Task cards kept alive across progress updates via ForStore.
		ui.ForStore(m.tasks, taskRowKey, func(row *ui.Store[TaskRow]) {
			taskID := row.Peek().ID
			isRunning := row.Select(func(r *TaskRow) bool { return r.State == "running" })
			isFailed := row.Select(func(r *TaskRow) bool { return r.State == "failed" && r.Err != "" })
			rawKind := row.Select(func(r *TaskRow) string { return r.Kind })
			taskKind := ui.NewMemo(func() string {
				if k := rawKind.Get(); k != "" {
					return k
				}
				return m.lookupTaskKind(taskID)
			})
			seenStages := row.SelectFunc(func(r *TaskRow) []string {
				return taskSeenStages(*r)
			}, slices.Equal)
			stepStageIDs := ui.NewMemoFunc(func() []string {
				return mergeExpectedStages(seenStages.Get(), taskKind.Get())
			}, slices.Equal)
			hasSteps := ui.NewMemo(func() bool {
				return len(stepStageIDs.Get()) > 0
			})
			detailText := row.Select(func(r *TaskRow) string {
				return progressDetail(*r)
			})
			speedText := row.Select(func(r *TaskRow) string {
				if r.State == "running" && r.BytesPerSec > 0 {
					return formatSpeed(r.BytesPerSec)
				}
				return ""
			})
			showFooter := ui.NewMemo(func() bool {
				return detailText.Get() != "" || speedText.Get() != ""
			})

			state := row.Select(func(r *TaskRow) string { return r.State })
			flash := completionFlash(state.Get)
			ui.Column().Style(taskCardStyle, next(), flash).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(sp8)).Children(func() {
					ui.Text(row.Select(func(r *TaskRow) string { return r.Name })).Style(cardTitleStyle, flexStyle)

					ui.DynamicOn(state.Get, func(st string) {
						switch st {
						case "succeeded":
							ui.Badge("✓ 已完成").Style(badgeSuccessStyle, doneMotion)
						case "failed":
							ui.Badge("✗ 失败").Style(badgeDangerStyle)
						case "cancelled":
							ui.Badge("已取消").Style(badgeMutedStyle)
						default:
							ui.Badge("进行中").Style(badgeAccentStyle)
						}
					})

					ui.Show(isRunning, func() {
						ghost("取消").Label("取消 " + taskID).OnClick(func() {
							m.cancelTask(taskID)
						})
					})
				})

				ui.Show(func() bool { return isRunning.Get() || state.Get() == "succeeded" }, func() {
					progress := row.Select(func(r *TaskRow) float64 {
						if r.State == "succeeded" {
							return 1
						}
						return r.Fraction()
					})
					animatedProgress(progress.Get, "任务进度 "+taskID)
				})

				ui.Show(hasSteps, func() {
					ui.Column().Style(taskStepListStyle).Children(func() {
						ui.For(stepStageIDs, func(st string) string { return st }, func(stageID string) {
							stepInfo := ui.NewMemo(func() stepDisplay {
								r := row.Get()
								return computeStepDisplay(r, stepStageIDs.Get(), stageID)
							})
							ui.Row().Style(taskStepRowStyle).Children(func() {
								ui.Text(func() string {
									return stepInfo.Get().Status
								}).Style(s.Dynamic(func() s.Attr {
									switch stepInfo.Get().State {
									case stepDone:
										return taskStepDoneStyle
									case stepActive:
										return taskStepActiveStyle
									case stepFailed:
										return taskStepFailedStyle
									default:
										return taskStepQueuedStyle
									}
								}))
								ui.Text(stageLabel(stageID)).Style(s.Dynamic(func() s.Attr {
									switch stepInfo.Get().State {
									case stepQueued, stepCancelled:
										return taskStepLabelMutedStyle
									case stepActive:
										return taskStepLabelActiveStyle
									default:
										return taskStepLabelStyle
									}
								}))
							})
						})
					})
				})

				ui.Show(showFooter, func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(sp8)).Children(func() {
						ui.Text(detailText).Style(captionStyle, s.Grow(1))
						ui.Text(speedText).Style(captionStyle, s.NoShrink(true))
					})
				})

				ui.Show(isFailed, func() {
					ui.Column().Style(errorBannerStyle, s.Gap(sp4)).Children(func() {
						hint := row.Select(func(r *TaskRow) string { return errorHint(r.ErrCode) })
						ui.Show(func() bool { return hint.Get() != "" }, func() {
							ui.Text(hint).Style(errorTextStyle, strongStyle)
						})
						ui.Text(row.Select(func(r *TaskRow) string {
							if r.ErrCode != "" {
								return fmt.Sprintf("失败原因：%s（%s）", r.Err, r.ErrCode)
							}
							return "失败原因：" + r.Err
						})).Style(errorTextStyle)
					})
				})
			})
		})
	})
}

func taskMetric(title string, value func() string) {
	ui.Column().Style(taskMetricBlockStyle).Children(func() {
		ui.Text(title).Style(taskMetricTitleStyle)
		ui.Text(value).Style(taskMetricValueStyle)
	})
}

func (m *Model) lookupTaskKind(taskID string) string {
	for _, tid := range m.installingByVersion.Get() {
		if tid == taskID {
			return taskKindInstall
		}
	}
	if m.lastLaunchTaskID.Get() == taskID && taskID != "" {
		return taskKindLaunch
	}
	return ""
}

func (m *Model) clearFinishedTasks() {
	m.tasks.Update(func(rows *[]TaskRow) {
		kept := make([]TaskRow, 0, len(*rows))
		for _, r := range *rows {
			if r.State == "running" {
				kept = append(kept, r)
			}
		}
		*rows = kept
	})
}

func summarizeTasks(rows []TaskRow) taskSummary {
	var out taskSummary
	out.Progress = -1

	allHaveBytes := true
	var sumBytes, sumBytesTotal int64
	var sumFrac float64
	knownFracCount := 0

	for _, r := range rows {
		switch r.State {
		case "running":
			out.Running++
			out.Name = r.Name
			if r.BytesPerSec > 0 {
				out.BytesPerSec += r.BytesPerSec
			}
			if r.ItemsTotal > r.Items {
				out.RemainingFiles += r.ItemsTotal - r.Items
			}
			if r.BytesTotal > 0 {
				sumBytes += clampInt64(r.Bytes, 0, r.BytesTotal)
				sumBytesTotal += r.BytesTotal
			} else {
				allHaveBytes = false
			}
			if f := r.Fraction(); f >= 0 {
				sumFrac += clamp01(f)
				knownFracCount++
			}
		case "succeeded":
			out.Done++
		case "failed":
			out.Failed++
		case "cancelled":
			out.Cancelled++
		}
	}

	if out.Running == 0 {
		return out
	}
	if allHaveBytes && sumBytesTotal > 0 {
		out.HasProgress = true
		out.Progress = clamp01(float64(sumBytes) / float64(sumBytesTotal))
		return out
	}
	if knownFracCount > 0 {
		out.HasProgress = true
		out.Progress = clamp01(sumFrac / float64(out.Running))
	}
	return out
}

func formatTotalProgress(st taskSummary) string {
	if !st.HasProgress || st.Progress < 0 {
		return "—"
	}
	return fmt.Sprintf("%.1f %%", clamp01(st.Progress)*100)
}

func formatSummarySpeed(bps int64) string {
	if bps <= 0 {
		return "0 B/s"
	}
	return formatSpeed(bps)
}

func taskSeenStages(r TaskRow) []string {
	if r.Stage == "" || slices.Contains(r.Stages, r.Stage) {
		return r.Stages
	}
	return appendUniqueStage(r.Stages, r.Stage)
}

var canonicalStageOrder = map[string]int{
	"resolve":      0,
	"plan":         1,
	"download":     2,
	"post-process": 3,
	"java":         4,
	"java-runtime": 5,
	"launch":       6,
}

func mergeExpectedStages(seen []string, kind string) []string {
	expected := expectedTaskStages[kind]
	if len(expected) == 0 {
		return seen
	}
	expectedSet := make(map[string]bool, len(expected))
	for _, st := range expected {
		expectedSet[st] = true
	}
	var leading []string
	after := make(map[string][]string)
	lastExpected := ""
	for _, st := range seen {
		if expectedSet[st] {
			lastExpected = st
			continue
		}
		if ord, ok := canonicalStageOrder[st]; ok {
			anchor := ""
			for _, exp := range expected {
				if expOrd, ok := canonicalStageOrder[exp]; ok && expOrd < ord {
					anchor = exp
				}
			}
			if anchor == "" {
				leading = append(leading, st)
			} else {
				after[anchor] = append(after[anchor], st)
			}
			continue
		}
		if lastExpected == "" {
			leading = append(leading, st)
		} else {
			after[lastExpected] = append(after[lastExpected], st)
		}
	}
	out := make([]string, 0, len(expected)+len(seen))
	out = append(out, leading...)
	for _, st := range expected {
		out = append(out, st)
		if extras := after[st]; len(extras) > 0 {
			out = append(out, extras...)
		}
	}
	return out
}

func computeStepDisplay(r TaskRow, stages []string, stageID string) stepDisplay {
	if r.State == "succeeded" {
		return stepDisplay{State: stepDone, Status: "✓"}
	}
	if stageID == r.Stage && r.Stage != "" {
		switch r.State {
		case "failed":
			return stepDisplay{State: stepFailed, Status: "✗"}
		case "cancelled":
			return stepDisplay{State: stepCancelled, Status: "已取消"}
		default:
			if f := r.Fraction(); f >= 0 {
				return stepDisplay{State: stepActive, Status: fmt.Sprintf("%.0f%%", clamp01(f)*100)}
			}
			return stepDisplay{State: stepActive, Status: "…"}
		}
	}
	if slices.Contains(r.Stages, stageID) {
		return stepDisplay{State: stepDone, Status: "✓"}
	}
	if r.State != "failed" && r.State != "cancelled" && r.Stage != "" {
		curIdx := slices.Index(stages, r.Stage)
		idx := slices.Index(stages, stageID)
		if curIdx >= 0 && idx >= 0 && idx < curIdx {
			return stepDisplay{State: stepDone, Status: "✓"}
		}
	}
	return stepDisplay{State: stepQueued, Status: "•"}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func clampInt64(v, lo, hi int64) int64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func progressDetail(r TaskRow) string {
	switch {
	case r.BytesTotal > 0 && r.ItemsTotal > 0:
		return fmt.Sprintf("%s / %s（%d / %d 项）", formatBytes(r.Bytes), formatBytes(r.BytesTotal), r.Items, r.ItemsTotal)
	case r.BytesTotal > 0:
		return fmt.Sprintf("%s / %s", formatBytes(r.Bytes), formatBytes(r.BytesTotal))
	case r.ItemsTotal > 0:
		return fmt.Sprintf("%d / %d 项", r.Items, r.ItemsTotal)
	case r.State == "running":
		return "等待进度更新"
	default:
		return ""
	}
}

func formatBytes(b int64) string {
	const (
		kb = 1024.0
		mb = kb * 1024
		gb = mb * 1024
	)
	v := float64(b)
	switch {
	case v >= gb:
		return fmt.Sprintf("%.2f GB", v/gb)
	case v >= mb:
		return fmt.Sprintf("%.1f MB", v/mb)
	case v >= kb:
		return fmt.Sprintf("%.1f KB", v/kb)
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func formatSpeed(bps int64) string {
	if bps <= 0 {
		return ""
	}
	return formatBytes(bps) + "/s"
}
