// Package fakecore provides an in-memory implementation of core.API for
// developing and testing the MyGo GUI without touching the filesystem, network
// or real game processes.
package fakecore

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/SamuelChung2010/MineGo/core"
	"github.com/SamuelChung2010/MineGo/core/account"
	"github.com/SamuelChung2010/MineGo/core/content"
	"github.com/SamuelChung2010/MineGo/core/crash"
	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/instance"
	"github.com/SamuelChung2010/MineGo/core/java"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/netx"
	"github.com/SamuelChung2010/MineGo/core/platform"
	"github.com/SamuelChung2010/MineGo/core/settings"
	"github.com/SamuelChung2010/MineGo/core/task"
)

var _ core.API = (*FakeCore)(nil)

// Options configures a FakeCore instance.
type Options struct {
	// ManualStep disables background timers so tests can drive task progress
	// deterministically via Step and StepAll without sleeping.
	ManualStep bool
	// StepInterval is the interval between simulated steps when ManualStep is
	// false. Zero defaults to 250ms.
	StepInterval time.Duration
	// Clock stamps events and paces subscriptions on the internal event.Bus.
	// Nil defaults to event.SystemClock{}.
	Clock event.Clock
	// FailVersions maps version IDs whose Install fails partway through to the
	// reported ErrorInfo.
	FailVersions map[string]*event.ErrorInfo
	// FailInstances maps instance IDs whose Launch fails to the reported
	// ErrorInfo.
	FailInstances map[string]*event.ErrorInfo
	// NoInstanceOnInstall makes Install create no instance, as Core's does;
	// by default a finished install adds "inst-<version>".
	NoInstanceOnInstall bool

	// InitialAccounts defaults to one verified profile. Supply an empty slice to test the gate.
	InitialAccounts  []account.Account
	InitialSettings  *settings.Settings
	InitialVersions  *core.VersionList
	InitialInstances []instance.Instance
	InitialJavas     []java.Runtime

	// Optional error injections for testing UI error handling.
	VersionsErr     error
	InstancesErr    error
	SettingsErr     error
	SaveSettingsErr error

	// Latency delays every method that takes a context, timed on Clock, so
	// front ends show their loading states; a done context ends the wait
	// with its error. Zero means no delay.
	Latency time.Duration
	// ExtraProjects adds that many generated projects to every content type,
	// alternating between the sources, for long-list and paging tests.
	ExtraProjects int
	// FailSources lists the content sources whose searches fail. With
	// content.AllSources the other source still answers and
	// SearchResult.Failed names the failed one, with a message.
	FailSources []content.Source
	// FailFiles maps content file IDs (InstallContent's File.ID,
	// InstallModpack's FileID) whose install fails partway to the reported
	// ErrorInfo. InstallGame fails for FailVersions, keyed by the game
	// version or by the version ID it installs.
	FailFiles map[string]*event.ErrorInfo
	// InitialWorlds maps instance IDs to their saves, most recently played
	// first. Nil gives the default instances a few demo saves.
	InitialWorlds map[string][]string

	LoaderVersionsErr error
	// ContentErr fails SearchContent, ContentCategories and ContentFiles.
	ContentErr error
	ImageErr   error
	WorldsErr  error
}

// DemoOptions returns options suitable for running the desktop GUI with
// realistic simulated progress and latency, including one version and one
// content file configured to simulate a checksum failure.
func DemoOptions() Options {
	return Options{
		StepInterval: 350 * time.Millisecond,
		Latency:      300 * time.Millisecond,
		FailVersions: map[string]*event.ErrorInfo{
			"25w13a": {
				Code:      "download.checksum",
				Message:   "SHA-1 校验失败（模拟故障）",
				Retryable: true,
			},
		},
		FailFiles: map[string]*event.ErrorInfo{
			demoFailingFileID(): {
				Code:      "download.checksum",
				Message:   "SHA-1 校验失败（模拟故障）",
				Retryable: true,
			},
		},
	}
}

type simTaskKind int

const (
	kindInstall simTaskKind = iota
	kindLaunch
	kindScript
)

type simTask struct {
	info       task.Info
	kind       simTaskKind
	targetID   string // versionID for install, instanceID for launch
	step       int
	script     []scriptStep // the steps of a kindScript task
	cancelStop chan struct{}
	stopOnce   sync.Once
}

// scriptStep is one Step of a kindScript task: the task reports stage and
// progress, then fails with err if it is set. After the last step the task
// succeeds and done, if set, runs with f.mu held.
type scriptStep struct {
	stage    string
	progress event.Progress
	err      *event.ErrorInfo
	done     func()
}

func (t *simTask) stopTimer() {
	if t.cancelStop != nil {
		t.stopOnce.Do(func() { close(t.cancelStop) })
	}
}

type trackedSub struct {
	parent *FakeCore
	sub    event.Subscription
	once   sync.Once
}

func (s *trackedSub) C() <-chan []event.Event { return s.sub.C() }

func (s *trackedSub) Close() {
	s.once.Do(func() {
		s.parent.removeSub(s)
		s.sub.Close()
	})
}

// FakeCore is a thread-safe in-memory double for core.API.
type FakeCore struct {
	accounts     []account.Account
	mu           sync.Mutex
	opts         Options
	closed       bool
	nextID       uint64
	bus          event.Bus
	subs         map[*trackedSub]struct{}
	tasks        []*simTask
	taskIndex    map[task.ID]*simTask
	settings     settings.Settings
	versions     core.VersionList
	instances    []instance.Instance
	javas        []java.Runtime
	failVersions map[string]*event.ErrorInfo
	failInsts    map[string]*event.ErrorInfo
	failFiles    map[string]*event.ErrorInfo
	projects     []*fakeProject
	worlds       map[string][]string
	installed    []core.ContentRequest
	localFiles   map[localFolder][]content.LocalFile
	crashes      map[string]crash.Report
	exported     []string
	exportErr    error
	wg           sync.WaitGroup
}

// New constructs a FakeCore with defaults for any unset Options fields.
func New(opts Options) *FakeCore {
	if opts.StepInterval <= 0 {
		opts.StepInterval = 250 * time.Millisecond
	}

	st := defaultSettings()
	if opts.InitialSettings != nil {
		st = *opts.InitialSettings
	}
	if opts.InitialAccounts == nil {
		owner := account.Account{ID: "msa:demo", Name: "Alex", Kind: account.Microsoft, Verified: true}
		opts.InitialAccounts = []account.Account{owner}
		name := st.OfflineName
		if name == "" {
			name = "Steve"
		}
		opts.InitialAccounts = append(opts.InitialAccounts, account.Account{Kind: account.Offline, ID: "offline:" + account.OfflineUUID(name), Name: name, Owner: owner.ID, OwnerName: owner.Name, Verified: true})
	}
	vl := defaultVersionList()
	if opts.InitialVersions != nil {
		vl = cloneVersionList(*opts.InitialVersions)
	}
	insts := defaultInstances()
	if opts.InitialInstances != nil {
		insts = cloneInstances(opts.InitialInstances)
	}
	javas := defaultJavas()
	if opts.InitialJavas != nil {
		javas = slices.Clone(opts.InitialJavas)
	}

	failV := make(map[string]*event.ErrorInfo, len(opts.FailVersions))
	for k, v := range opts.FailVersions {
		if v != nil {
			cp := *v
			failV[k] = &cp
		}
	}
	failI := make(map[string]*event.ErrorInfo, len(opts.FailInstances))
	for k, v := range opts.FailInstances {
		if v != nil {
			cp := *v
			failI[k] = &cp
		}
	}
	failF := make(map[string]*event.ErrorInfo, len(opts.FailFiles))
	for k, v := range opts.FailFiles {
		if v != nil {
			cp := *v
			failF[k] = &cp
		}
	}
	worlds := defaultWorlds()
	if opts.InitialWorlds != nil {
		worlds = make(map[string][]string, len(opts.InitialWorlds))
		for k, v := range opts.InitialWorlds {
			worlds[k] = slices.Clone(v)
		}
	}
	opts.FailSources = slices.Clone(opts.FailSources)

	return &FakeCore{
		opts:      opts,
		bus:       event.NewBus(event.BusOptions{Clock: opts.Clock}),
		subs:      make(map[*trackedSub]struct{}),
		taskIndex: make(map[task.ID]*simTask),
		settings:  st, accounts: slices.Clone(opts.InitialAccounts),
		versions:     vl,
		instances:    insts,
		javas:        javas,
		failVersions: failV,
		failInsts:    failI,
		failFiles:    failF,
		projects:     demoProjects(opts.ExtraProjects),
		worlds:       worlds,
	}
}

// wait waits Options.Latency, or until ctx is done.
func (f *FakeCore) wait(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if f.opts.Latency <= 0 {
		return nil
	}
	clock := f.opts.Clock
	if clock == nil {
		clock = event.SystemClock{}
	}
	t := clock.NewTimer(f.opts.Latency)
	select {
	case <-t.C():
		return nil
	case <-ctx.Done():
		t.Stop()
		return ctx.Err()
	}
}

// Close stops all background task goroutines and closes all subscriptions and
// the underlying event bus.
func (f *FakeCore) Close() {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return
	}
	f.closed = true
	for _, t := range f.tasks {
		t.stopTimer()
	}
	subs := make([]*trackedSub, 0, len(f.subs))
	for s := range f.subs {
		subs = append(subs, s)
	}
	f.mu.Unlock()

	f.wg.Wait()
	for _, s := range subs {
		s.Close()
	}
	f.bus.Close()
}

// Subscribe returns a subscription backed by core/event.NewBus, honoring
// Interval pacing, Filter, MaxLogLines, coalescing, and strict Seq ordering.
func (f *FakeCore) Subscribe(opts event.SubscribeOptions) event.Subscription {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		ch := make(chan []event.Event)
		close(ch)
		return closedSub{ch: ch}
	}
	ts := &trackedSub{
		parent: f,
		sub:    f.bus.Subscribe(opts),
	}
	f.subs[ts] = struct{}{}
	f.mu.Unlock()
	return ts
}

type closedSub struct{ ch <-chan []event.Event }

func (c closedSub) C() <-chan []event.Event { return c.ch }
func (closedSub) Close()                    {}

func (f *FakeCore) removeSub(s *trackedSub) {
	f.mu.Lock()
	delete(f.subs, s)
	f.mu.Unlock()
}

// publishLocked publishes events to the underlying event.Bus in state
// transition order. Caller must hold f.mu.
func (f *FakeCore) publishLocked(events ...event.Event) {
	if len(events) == 0 || f.closed {
		return
	}
	for _, ev := range events {
		f.bus.Publish(ev)
	}
}

// Tasks returns a defensive snapshot of all tasks.
func (f *FakeCore) Tasks() []task.Info {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]task.Info, len(f.tasks))
	for i, t := range f.tasks {
		cp := t.info
		if cp.Err != nil {
			errCp := *cp.Err
			cp.Err = &errCp
		}
		out[i] = cp
	}
	return out
}

// Cancel cancels a running task and emits TaskCancelled.
func (f *FakeCore) Cancel(id task.ID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.taskIndex[id]
	if !ok || t.info.State.Done() {
		return false
	}
	t.info.State = task.Cancelled
	t.info.Ended = time.Now()
	t.info.Progress.BytesPerSec = 0
	t.stopTimer()
	f.publishLocked(event.Event{
		Kind:   event.TaskCancelled,
		TaskID: string(t.info.ID),
		Name:   t.info.Name,
		Stage:  t.info.Stage,
	})
	return true
}

// DeleteVersion simulates removing a version and all of its instances.
func (f *FakeCore) DeleteVersion(id string) task.ID {
	f.mu.Lock()
	var children []string
	found := false
	for _, v := range f.versions.Installed {
		if v.ID == id {
			found = true
		} else if strings.EqualFold(v.InheritsFrom, id) {
			children = append(children, v.ID)
		}
	}
	f.mu.Unlock()
	name := "删除版本 " + id
	if !found {
		return f.startScript("delete", name, failScript("version.missing", "未找到已安装版本 "+id))
	}
	if len(children) > 0 {
		return f.startScript("delete", name, failScript("version.inherited", "以下版本继承了该版本："+strings.Join(children, "、")))
	}
	return f.startScript("delete", name, []scriptStep{
		{stage: "检查版本", progress: event.Progress{Items: 1, ItemsTotal: 2}},
		{stage: "删除文件", progress: event.Progress{Items: 2, ItemsTotal: 2}, done: func() {
			f.versions.Installed = slices.DeleteFunc(f.versions.Installed, func(v meta.InstalledVersion) bool { return v.ID == id })
			f.instances = slices.DeleteFunc(f.instances, func(in instance.Instance) bool { return in.VersionID == id })
		}},
	})
}

// Versions returns a defensive copy of the simulated version list.
func (f *FakeCore) Versions(ctx context.Context) (*core.VersionList, error) {
	if err := f.wait(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.opts.VersionsErr != nil {
		return nil, f.opts.VersionsErr
	}
	cp := cloneVersionList(f.versions)
	return &cp, nil
}

// Install starts a simulated version installation task.
func (f *FakeCore) Install(versionID string) task.ID {
	f.mu.Lock()
	f.nextID++
	id := task.ID(fmt.Sprintf("install-%d", f.nextID))
	st := &simTask{
		info: task.Info{
			ID:      id,
			Name:    "安装 Minecraft " + versionID,
			Stage:   "plan",
			State:   task.Running,
			Started: time.Now(),
			Progress: event.Progress{
				ItemsTotal: 4,
				BytesTotal: 120 * 1024 * 1024,
			},
		},
		kind:     kindInstall,
		targetID: versionID,
	}
	f.tasks = append(f.tasks, st)
	f.taskIndex[id] = st
	f.publishLocked(event.Event{
		Kind:     event.TaskStarted,
		TaskID:   string(id),
		Name:     st.info.Name,
		Stage:    st.info.Stage,
		Progress: st.info.Progress,
	})
	shouldAuto := !f.opts.ManualStep && !f.closed
	if shouldAuto {
		st.cancelStop = make(chan struct{})
		f.wg.Add(1)
	}
	f.mu.Unlock()

	if shouldAuto {
		go f.runAuto(st)
	}
	return id
}

// Accounts returns the simulated profiles.
func (f *FakeCore) Accounts(ctx context.Context) ([]account.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.accounts), ctx.Err()
}

// BindOffline simulates the local binding for GUI tests.
func (f *FakeCore) BindOffline(ctx context.Context, name, owner string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var profile account.Account
	for _, a := range f.accounts {
		if a.Kind == account.Offline && a.Name == name {
			return account.ErrOwnershipRequired
		}
		if a.Kind == account.Microsoft && a.ID == owner && a.Verified {
			profile = a
		}
	}
	if !profile.Verified {
		return account.ErrOwnershipRequired
	}
	f.accounts = append(f.accounts, account.Account{Kind: account.Offline, Name: name, ID: "offline:" + account.OfflineUUID(name), Owner: owner, OwnerName: profile.Name, Verified: true})
	return ctx.Err()
}

// RemoveOffline releases a simulated verified binding.
func (f *FakeCore) RemoveOffline(ctx context.Context, name, owner string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	for i, a := range f.accounts {
		if a.Kind == account.Offline && a.Name == name {
			if !a.Verified || a.Owner != owner {
				return account.ErrOwnershipRequired
			}
			f.accounts = slices.Delete(f.accounts, i, i+1)
			return nil
		}
	}
	return account.ErrNotFound
}

// RemoveAccount forgets a simulated profile.
func (f *FakeCore) RemoveAccount(ctx context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, a := range f.accounts {
		if a.Owner == id {
			f.accounts[i].Verified = false
		}
	}
	f.accounts = slices.DeleteFunc(f.accounts, func(a account.Account) bool { return a.Kind == account.Microsoft && a.ID == id })
	return ctx.Err()
}

// LoginMicrosoft simulates a pending application registration.
func (f *FakeCore) LoginMicrosoft(show func(account.DeviceCode)) task.ID {
	show(account.DeviceCode{Code: "TEST-ONLY", URL: "https://microsoft.com/link"})
	return f.startScript("login", "微软登录", failScript("account.unauthorized", account.ErrAppNotAuthorized.Error()))
}

// SetCrash makes CrashReport answer r for a game session.
func (f *FakeCore) SetCrash(sessionID string, r crash.Report) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.crashes == nil {
		f.crashes = make(map[string]crash.Report)
	}
	f.crashes[sessionID] = r
}

// SetExportErr makes ExportCrashReport fail with err, or succeed when nil.
func (f *FakeCore) SetExportErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.exportErr = err
}

// Exported lists the paths ExportCrashReport was given. It writes no file.
func (f *FakeCore) Exported() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.exported)
}

// CrashReport returns what SetCrash set: a crash without known cause when
// nothing was.
func (f *FakeCore) CrashReport(ctx context.Context, sessionID string) (crash.Report, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.crashes[sessionID]
	if !ok {
		r.Crashed = true
	}
	return r, ctx.Err()
}

// ExportCrashReport records path (see Exported).
func (f *FakeCore) ExportCrashReport(ctx context.Context, sessionID, path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.exportErr != nil {
		return f.exportErr
	}
	f.exported = append(f.exported, path)
	return ctx.Err()
}

// Launch starts a simulated game launch task for instanceID.
func (f *FakeCore) Launch(instanceID string) task.ID {
	f.mu.Lock()
	f.nextID++
	id := task.ID(fmt.Sprintf("launch-%d", f.nextID))
	instName := instanceID
	for _, in := range f.instances {
		if in.ID == instanceID {
			instName = in.Name
			break
		}
	}
	st := &simTask{
		info: task.Info{
			ID:      id,
			Name:    "启动 " + instName,
			Stage:   "plan",
			State:   task.Running,
			Started: time.Now(),
			Progress: event.Progress{
				ItemsTotal: 3,
				BytesTotal: 60 * 1024 * 1024,
			},
		},
		kind:     kindLaunch,
		targetID: instanceID,
	}
	f.tasks = append(f.tasks, st)
	f.taskIndex[id] = st
	f.publishLocked(event.Event{
		Kind:     event.TaskStarted,
		TaskID:   string(id),
		Name:     st.info.Name,
		Stage:    st.info.Stage,
		Progress: st.info.Progress,
	})
	shouldAuto := !f.opts.ManualStep && !f.closed
	if shouldAuto {
		st.cancelStop = make(chan struct{})
		f.wg.Add(1)
	}
	f.mu.Unlock()

	if shouldAuto {
		go f.runAuto(st)
	}
	return id
}

func (f *FakeCore) runAuto(t *simTask) {
	defer f.wg.Done()
	ticker := time.NewTicker(f.opts.StepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-t.cancelStop:
			return
		case <-ticker.C:
			if !f.Step(t.info.ID) {
				return
			}
		}
	}
}

// Step advances a single running task by one deterministic step. It returns
// true if the task was running and advanced.
func (f *FakeCore) Step(id task.ID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.taskIndex[id]
	if !ok || t.info.State.Done() {
		return false
	}
	t.step++
	switch t.kind {
	case kindInstall:
		f.stepInstallLocked(t)
	case kindLaunch:
		f.stepLaunchLocked(t)
	case kindScript:
		f.stepScriptLocked(t)
	}
	return true
}

// startScript starts a kindScript task that runs script, one step per Step.
// The task starts in stage "plan" with the first step's totals.
func (f *FakeCore) startScript(prefix, name string, script []scriptStep) task.ID {
	f.mu.Lock()
	f.nextID++
	id := task.ID(fmt.Sprintf("%s-%d", prefix, f.nextID))
	st := &simTask{
		info: task.Info{
			ID:      id,
			Name:    name,
			Stage:   "plan",
			State:   task.Running,
			Started: time.Now(),
			Progress: event.Progress{
				ItemsTotal: script[0].progress.ItemsTotal,
				BytesTotal: script[0].progress.BytesTotal,
			},
		},
		kind:   kindScript,
		script: script,
	}
	f.tasks = append(f.tasks, st)
	f.taskIndex[id] = st
	f.publishLocked(event.Event{
		Kind:     event.TaskStarted,
		TaskID:   string(id),
		Name:     st.info.Name,
		Stage:    st.info.Stage,
		Progress: st.info.Progress,
	})
	shouldAuto := !f.opts.ManualStep && !f.closed
	if shouldAuto {
		st.cancelStop = make(chan struct{})
		f.wg.Add(1)
	}
	f.mu.Unlock()

	if shouldAuto {
		go f.runAuto(st)
	}
	return id
}

func (f *FakeCore) stepScriptLocked(t *simTask) {
	s := t.script[min(t.step, len(t.script))-1]
	t.info.Stage = s.stage
	if s.err != nil {
		cp := *s.err
		t.info.State = task.Failed
		t.info.Ended = time.Now()
		t.info.Err = &cp
		t.info.Progress.BytesPerSec = 0
		t.stopTimer()
		f.publishLocked(event.Event{
			Kind:   event.TaskFailed,
			TaskID: string(t.info.ID),
			Name:   t.info.Name,
			Stage:  t.info.Stage,
			Err:    &cp,
		})
		return
	}
	t.info.Progress = s.progress
	progress := event.Event{
		Kind:     event.TaskProgress,
		TaskID:   string(t.info.ID),
		Name:     t.info.Name,
		Stage:    t.info.Stage,
		Progress: t.info.Progress,
	}
	if t.step < len(t.script) {
		f.publishLocked(progress)
		return
	}
	if s.done != nil {
		s.done()
	}
	t.info.State = task.Succeeded
	t.info.Ended = time.Now()
	t.stopTimer()
	f.publishLocked(progress, event.Event{
		Kind:     event.TaskFinished,
		TaskID:   string(t.info.ID),
		Name:     t.info.Name,
		Stage:    t.info.Stage,
		Progress: t.info.Progress,
	})
}

// failScript is the script of a task that fails at its first step with the
// given code and message.
func failScript(code, message string) []scriptStep {
	return []scriptStep{{stage: "plan", err: &event.ErrorInfo{Code: code, Message: message}}}
}

// downloadScript is the script of an install that downloads bytesTotal in
// items files: a plan step, three download steps (the second fails with
// fail when it is set), then postSteps post-process steps. The last step
// runs done.
func downloadScript(items int, bytesTotal int64, postSteps int, fail *event.ErrorInfo, done func()) []scriptStep {
	p := func(items, total int, bytes, bytesTotal, speed int64) event.Progress {
		return event.Progress{Items: int64(items), ItemsTotal: int64(total), Bytes: bytes, BytesTotal: bytesTotal, BytesPerSec: speed}
	}
	s := []scriptStep{
		{stage: "plan", progress: p(0, items, 0, bytesTotal, 0)},
		{stage: "download", progress: p(items/4, items, bytesTotal/4, bytesTotal, 8_500_000)},
		{stage: "download", progress: p(items*2/3, items, bytesTotal*2/3, bytesTotal, 11_200_000), err: fail},
		{stage: "download", progress: p(items, items, bytesTotal, bytesTotal, 0)},
	}
	for range postSteps {
		s = append(s, scriptStep{stage: "post-process", progress: p(items, items, bytesTotal, bytesTotal, 0)})
	}
	s[len(s)-1].done = done
	return s
}

// markVersionLocked records versionID as installed and complete; inheritsFrom
// is the vanilla version a loader version builds on.
func (f *FakeCore) markVersionLocked(versionID, inheritsFrom string) {
	vType := "release"
	for _, av := range f.versions.Available {
		if av.ID == versionID || (inheritsFrom != "" && av.ID == inheritsFrom) {
			if av.Type != "" {
				vType = av.Type
			}
			break
		}
	}
	for i := range f.versions.Installed {
		if f.versions.Installed[i].ID == versionID {
			f.versions.Installed[i].Complete = true
			return
		}
	}
	f.versions.Installed = append(f.versions.Installed, meta.InstalledVersion{
		ID:           versionID,
		Type:         vType,
		InheritsFrom: inheritsFrom,
		Complete:     true,
	})
}

// newInstanceLocked adds an isolated instance of versionID whose ID is base,
// or base-2, base-3… when that is taken, and returns its ID.
func (f *FakeCore) newInstanceLocked(base, name, versionID string) string {
	id := base
	for n := 2; slices.ContainsFunc(f.instances, func(in instance.Instance) bool { return in.ID == id }); n++ {
		id = fmt.Sprintf("%s-%d", base, n)
	}
	if name == "" {
		name = versionID
	}
	f.instances = append(f.instances, instance.Instance{ID: id, Name: name, VersionID: versionID, Isolated: true})
	return id
}

func (f *FakeCore) instanceLocked(id string) (instance.Instance, bool) {
	i := slices.IndexFunc(f.instances, func(in instance.Instance) bool { return in.ID == id })
	if i < 0 {
		return instance.Instance{}, false
	}
	return f.instances[i], true
}

// StepAll advances every currently running task by one step and returns the
// number of tasks advanced.
func (f *FakeCore) StepAll() int {
	f.mu.Lock()
	ids := make([]task.ID, 0, len(f.tasks))
	for _, t := range f.tasks {
		if !t.info.State.Done() {
			ids = append(ids, t.info.ID)
		}
	}
	f.mu.Unlock()

	n := 0
	for _, id := range ids {
		if f.Step(id) {
			n++
		}
	}
	return n
}

func (f *FakeCore) stepInstallLocked(t *simTask) {
	const totalBytes = 120 * 1024 * 1024
	switch t.step {
	case 1:
		t.info.Stage = "download"
		t.info.Progress = event.Progress{
			Items:       1,
			ItemsTotal:  4,
			Bytes:       30 * 1024 * 1024,
			BytesTotal:  totalBytes,
			BytesPerSec: 8_500_000,
		}
		f.publishLocked(event.Event{
			Kind:     event.TaskProgress,
			TaskID:   string(t.info.ID),
			Name:     t.info.Name,
			Stage:    t.info.Stage,
			Progress: t.info.Progress,
		})
	case 2:
		if errInfo, fail := f.failVersions[t.targetID]; fail {
			cp := *errInfo
			t.info.Stage = "download"
			t.info.State = task.Failed
			t.info.Ended = time.Now()
			t.info.Err = &cp
			t.info.Progress.BytesPerSec = 0
			t.stopTimer()
			f.publishLocked(event.Event{
				Kind:   event.TaskFailed,
				TaskID: string(t.info.ID),
				Name:   t.info.Name,
				Stage:  t.info.Stage,
				Err:    &cp,
			})
			return
		}
		t.info.Stage = "download"
		t.info.Progress = event.Progress{
			Items:       2,
			ItemsTotal:  4,
			Bytes:       65 * 1024 * 1024,
			BytesTotal:  totalBytes,
			BytesPerSec: 11_200_000,
		}
		f.publishLocked(event.Event{
			Kind:     event.TaskProgress,
			TaskID:   string(t.info.ID),
			Name:     t.info.Name,
			Stage:    t.info.Stage,
			Progress: t.info.Progress,
		})
	case 3:
		t.info.Stage = "download"
		t.info.Progress = event.Progress{
			Items:       3,
			ItemsTotal:  4,
			Bytes:       100 * 1024 * 1024,
			BytesTotal:  totalBytes,
			BytesPerSec: 9_800_000,
		}
		f.publishLocked(event.Event{
			Kind:     event.TaskProgress,
			TaskID:   string(t.info.ID),
			Name:     t.info.Name,
			Stage:    t.info.Stage,
			Progress: t.info.Progress,
		})
	default:
		t.info.Stage = "post-process"
		t.info.Progress = event.Progress{
			Items:       4,
			ItemsTotal:  4,
			Bytes:       totalBytes,
			BytesTotal:  totalBytes,
			BytesPerSec: 0,
		}
		f.markInstalledLocked(t.targetID)
		t.info.State = task.Succeeded
		t.info.Ended = time.Now()
		t.stopTimer()
		f.publishLocked(
			event.Event{
				Kind:     event.TaskProgress,
				TaskID:   string(t.info.ID),
				Name:     t.info.Name,
				Stage:    t.info.Stage,
				Progress: t.info.Progress,
			},
			event.Event{
				Kind:     event.TaskFinished,
				TaskID:   string(t.info.ID),
				Name:     t.info.Name,
				Stage:    t.info.Stage,
				Progress: t.info.Progress,
			},
		)
	}
}

func (f *FakeCore) markInstalledLocked(versionID string) {
	f.markVersionLocked(versionID, "")

	if f.opts.NoInstanceOnInstall {
		return
	}
	instID := "inst-" + versionID
	hasInst := false
	for _, in := range f.instances {
		if in.VersionID == versionID || in.ID == instID {
			hasInst = true
			break
		}
	}
	if !hasInst {
		f.instances = append(f.instances, instance.Instance{
			ID:        instID,
			Name:      "原版 " + versionID,
			VersionID: versionID,
			Isolated:  true,
		})
	}
}

func (f *FakeCore) stepLaunchLocked(t *simTask) {
	const totalBytes = 60 * 1024 * 1024
	switch t.step {
	case 1:
		var found bool
		for _, in := range f.instances {
			if in.ID == t.targetID {
				found = true
				break
			}
		}
		if !found {
			errInfo := &event.ErrorInfo{
				Code:    "instance.not-found",
				Message: "找不到实例：" + t.targetID,
			}
			t.info.Stage = "java"
			t.info.State = task.Failed
			t.info.Ended = time.Now()
			t.info.Err = errInfo
			t.stopTimer()
			f.publishLocked(event.Event{
				Kind:   event.TaskFailed,
				TaskID: string(t.info.ID),
				Name:   t.info.Name,
				Stage:  t.info.Stage,
				Err:    errInfo,
			})
			return
		}
		if errInfo, fail := f.failInsts[t.targetID]; fail {
			cp := *errInfo
			t.info.Stage = "java"
			t.info.State = task.Failed
			t.info.Ended = time.Now()
			t.info.Err = &cp
			t.stopTimer()
			f.publishLocked(event.Event{
				Kind:   event.TaskFailed,
				TaskID: string(t.info.ID),
				Name:   t.info.Name,
				Stage:  t.info.Stage,
				Err:    &cp,
			})
			return
		}
		t.info.Stage = "download"
		t.info.Progress = event.Progress{
			Items:       1,
			ItemsTotal:  3,
			Bytes:       30 * 1024 * 1024,
			BytesTotal:  totalBytes,
			BytesPerSec: 24_000_000,
		}
		f.publishLocked(event.Event{
			Kind:     event.TaskProgress,
			TaskID:   string(t.info.ID),
			Name:     t.info.Name,
			Stage:    t.info.Stage,
			Progress: t.info.Progress,
		})
	case 2:
		t.info.Stage = "launch"
		t.info.Progress = event.Progress{
			Items:       2,
			ItemsTotal:  3,
			Bytes:       totalBytes,
			BytesTotal:  totalBytes,
			BytesPerSec: 0,
		}
		player := f.settings.OfflineName
		if player == "" {
			player = "Steve"
		}
		f.publishLocked(
			event.Event{
				Kind:     event.TaskProgress,
				TaskID:   string(t.info.ID),
				Name:     t.info.Name,
				Stage:    t.info.Stage,
				Progress: t.info.Progress,
			},
			event.Event{
				Kind:    event.GameStarted,
				TaskID:  string(t.info.ID),
				Name:    t.info.Name,
				Stage:   t.info.Stage,
				Message: "游戏已启动（模拟）",
			},
			event.Event{
				Kind:   event.GameLog,
				TaskID: string(t.info.ID),
				Name:   t.info.Name,
				Log: &event.LogLine{
					Level:  event.Info,
					Source: "game",
					Text:   "Setting user: " + player,
				},
			},
		)
	default:
		t.info.Stage = "launch"
		t.info.Progress = event.Progress{
			Items:       3,
			ItemsTotal:  3,
			Bytes:       totalBytes,
			BytesTotal:  totalBytes,
			BytesPerSec: 0,
		}
		t.info.State = task.Succeeded
		t.info.Ended = time.Now()
		t.stopTimer()
		f.publishLocked(
			event.Event{
				Kind:    event.GameExited,
				TaskID:  string(t.info.ID),
				Name:    t.info.Name,
				Stage:   t.info.Stage,
				Message: "正常退出 (exit 0)",
			},
			event.Event{
				Kind:     event.TaskFinished,
				TaskID:   string(t.info.ID),
				Name:     t.info.Name,
				Stage:    t.info.Stage,
				Progress: t.info.Progress,
			},
		)
	}
}

// Instances returns a defensive copy of all instances.
func (f *FakeCore) Instances(ctx context.Context) ([]instance.Instance, error) {
	if err := f.wait(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.opts.InstancesErr != nil {
		return nil, f.opts.InstancesErr
	}
	return cloneInstances(f.instances), nil
}

// SaveInstance updates an existing instance or appends a new one.
func (f *FakeCore) SaveInstance(ctx context.Context, in instance.Instance) error {
	if err := f.wait(ctx); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := in
	cp.JVMArgs = slices.Clone(in.JVMArgs)
	for i := range f.instances {
		if f.instances[i].ID == cp.ID {
			f.instances[i] = cp
			return nil
		}
	}
	f.instances = append(f.instances, cp)
	return nil
}

// JavaRuntimes returns a defensive copy of simulated discovered Java runtimes.
func (f *FakeCore) JavaRuntimes(ctx context.Context) ([]java.Runtime, error) {
	if err := f.wait(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.javas), nil
}

// Settings returns the current settings.
func (f *FakeCore) Settings() (settings.Settings, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.opts.SettingsErr != nil {
		return settings.Settings{}, f.opts.SettingsErr
	}
	return f.settings, nil
}

// SaveSettings validates and saves settings in memory.
func (f *FakeCore) SaveSettings(s settings.Settings) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.opts.SaveSettingsErr != nil {
		return f.opts.SaveSettingsErr
	}
	if s.Network.ProxyMode == netx.ProxyManual {
		rawURL := strings.TrimSpace(s.Network.ProxyURL)
		if rawURL == "" {
			return errors.New("手动代理需要填写代理地址")
		}
		s.Network.ProxyURL = rawURL
		u, err := url.Parse(rawURL)
		if err != nil {
			return fmt.Errorf("代理地址无效：%w", err)
		}
		if u.Host == "" {
			return errors.New("代理地址无效：缺少主机地址")
		}
	}
	if _, err := netx.NewClient(s.Network, nil); err != nil {
		return fmt.Errorf("代理配置无效：%w", err)
	}
	if s.Schema == 0 {
		s.Schema = settings.SchemaVersion
	}
	f.settings = s
	return nil
}

// SetSettingsErr sets or (with nil) clears the error Settings returns.
func (f *FakeCore) SetSettingsErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opts.SettingsErr = err
}

// SetFailVersion configures or clears a simulated install failure for versionID.
func (f *FakeCore) SetFailVersion(versionID string, errInfo *event.ErrorInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if errInfo == nil {
		delete(f.failVersions, versionID)
		return
	}
	cp := *errInfo
	f.failVersions[versionID] = &cp
}

// FailVersionsSnapshot returns a copy of configured failing versions (for tests).
func (f *FakeCore) FailVersionsSnapshot() map[string]*event.ErrorInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.failVersions)
}

func defaultSettings() settings.Settings {
	return settings.Settings{
		Schema:              settings.SchemaVersion,
		GameRoot:            "D:/MineGo/.minecraft",
		DownloadSource:      "official",
		DownloadConcurrency: 8,
		Network: netx.Config{
			ProxyMode: netx.ProxySystem,
		},
		JavaPath:         "",
		MaxMemoryMB:      4096,
		SelectedInstance: "inst-1.21.4",
		OfflineName:      "Steve",
	}
}

func defaultVersionList() core.VersionList {
	return core.VersionList{
		LatestRelease:  "1.21.4",
		LatestSnapshot: "25w14a",
		Available: []meta.ManifestVersion{
			{ID: "1.21.4", Type: "release", ReleaseTime: "2024-12-03T10:12:57+00:00"},
			{ID: "1.21.1", Type: "release", ReleaseTime: "2024-08-08T12:24:45+00:00"},
			{ID: "1.20.1", Type: "release", ReleaseTime: "2023-06-12T13:25:51+00:00"},
			{ID: "1.19.4", Type: "release", ReleaseTime: "2023-03-14T12:56:18+00:00"},
			{ID: "1.12.2", Type: "release", ReleaseTime: "2017-09-18T08:39:46+00:00"},
			{ID: "25w14a", Type: "snapshot", ReleaseTime: "2025-04-01T14:00:00+00:00"},
			{ID: "25w13a", Type: "snapshot", ReleaseTime: "2025-03-25T14:00:00+00:00"},
		},
		Installed: []meta.InstalledVersion{
			{ID: "1.21.4", Type: "release", Complete: true},
			{ID: "1.20.1", Type: "release", Complete: true},
		},
	}
}

func defaultInstances() []instance.Instance {
	return []instance.Instance{
		{
			ID:          "inst-1.21.4",
			Name:        "原版 1.21.4",
			VersionID:   "1.21.4",
			Isolated:    true,
			MaxMemoryMB: 4096,
		},
		{
			ID:          "inst-1.20.1",
			Name:        "原版 1.20.1",
			VersionID:   "1.20.1",
			Isolated:    true,
			MaxMemoryMB: 2048,
		},
	}
}

func defaultJavas() []java.Runtime {
	return []java.Runtime{
		{
			Home:    "C:/Program Files/Java/jdk-21",
			Java:    "C:/Program Files/Java/jdk-21/bin/java.exe",
			Javaw:   "C:/Program Files/Java/jdk-21/bin/javaw.exe",
			Major:   21,
			Version: "21.0.5",
			Arch:    platform.X86_64,
			Vendor:  "Oracle",
			Source:  "discovered",
		},
		{
			Home:    "C:/MineGo/runtime/java-runtime-gamma",
			Java:    "C:/MineGo/runtime/java-runtime-gamma/bin/java.exe",
			Javaw:   "C:/MineGo/runtime/java-runtime-gamma/bin/javaw.exe",
			Major:   17,
			Version: "17.0.12",
			Arch:    platform.X86_64,
			Vendor:  "Mojang",
			Source:  "mojang",
		},
	}
}

func cloneVersionList(v core.VersionList) core.VersionList {
	return core.VersionList{
		LatestRelease:  v.LatestRelease,
		LatestSnapshot: v.LatestSnapshot,
		Available:      slices.Clone(v.Available),
		Installed:      slices.Clone(v.Installed),
	}
}

func cloneInstances(in []instance.Instance) []instance.Instance {
	out := make([]instance.Instance, len(in))
	for i, item := range in {
		item.JVMArgs = slices.Clone(item.JVMArgs)
		out[i] = item
	}
	return out
}
