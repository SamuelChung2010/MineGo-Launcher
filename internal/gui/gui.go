// Package gui is MineGo's interface, drawn with MyGo's native UI
// (github.com/egoist/mygo/ui, locked at v1.0.0-beta.15; ADRs 0001 and 0012).
//
// The GUI owns no game logic: it shows Core's state and sends Core
// commands (core.API). Core's events reach it through Pump, which moves each
// batch (at most ~10 per second, coalesced by the bus) onto the main thread
// with one post, where Model.Apply folds it into signals.
//
// MyGo rules that apply here (MyGo's mygo-maintenance skill, docs/ui/*):
// views run once; state lives in signals; signals are written on the main
// thread only (handlers, ui.Context.Post, mygo.Window.Update); a signal read
// outside a binding reads once. Tests use ui.NewTester and must keep
// tt.Untracked() empty; `go tool mygo vet ./internal/gui` checks the rest.
package gui

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/SamuelChung2010/MineGo/core"
	"github.com/SamuelChung2010/MineGo/core/account"
	"github.com/SamuelChung2010/MineGo/core/content"
	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/instance"
	"github.com/SamuelChung2010/MineGo/core/java"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/modloader"
	"github.com/SamuelChung2010/MineGo/core/netx"
	"github.com/SamuelChung2010/MineGo/core/settings"
	"github.com/SamuelChung2010/MineGo/core/task"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Page IDs used for navigation.
const (
	PageHome            = "home"
	PageInstanceContent = "instance-content"
	PageVersions        = "versions"
	PageDownloads       = "downloads"
	PageSettings        = "settings"
	PageMore            = "more"
)

// Download sub-page IDs (left navigation inside the download page, task #52).
const (
	DownloadTabGame         = "game"
	DownloadTabMod          = string(content.Mod)
	DownloadTabModpack      = string(content.Modpack)
	DownloadTabDatapack     = string(content.Datapack)
	DownloadTabResourcePack = string(content.ResourcePack)
	DownloadTabShader       = string(content.Shader)
	DownloadTabMap          = string(content.Map)
)

type loaderLoadStatus int

const (
	loaderStatusIdle loaderLoadStatus = iota
	loaderStatusLoading
	loaderStatusReady
	loaderStatusError
)

type loaderVersionsState struct {
	Status   loaderLoadStatus
	Versions []modloader.Version
	Err      string
}

// TaskRow is one task as the downloads page shows it.
type TaskRow struct {
	ID          string
	Name        string
	Kind        string // "", "install", "launch"
	Stage       string
	Stages      []string // distinct stages seen so far, in order of first appearance
	State       string   // "running", "succeeded", "failed", "cancelled"
	Bytes       int64
	BytesTotal  int64
	BytesPerSec int64
	Items       int64
	ItemsTotal  int64
	Err         string
	ErrCode     string
}

func appendUniqueStage(stages []string, stage string) []string {
	if stage == "" || slices.Contains(stages, stage) {
		return stages
	}
	next := make([]string, len(stages)+1)
	copy(next, stages)
	next[len(stages)] = stage
	return next
}

// Fraction is the task's progress from 0 to 1, or -1 when unknown.
func (r TaskRow) Fraction() float64 {
	switch {
	case r.BytesTotal > 0:
		return float64(r.Bytes) / float64(r.BytesTotal)
	case r.ItemsTotal > 0:
		return float64(r.Items) / float64(r.ItemsTotal)
	}
	return -1
}

type launchRecord struct {
	state  string
	status string
	detail string
}

type runtimeSnapshot struct {
	hasJavas bool
	javas    []java.Runtime
	hasTasks bool
	tasks    []task.Info
}

type catalogSnapshot struct {
	hasInstances bool
	instances    []instance.Instance
	hasVersions  bool
	versions     *core.VersionList
	versionsErr  string
}

// Model is the GUI's state. Create it on any goroutine; use its signals on the
// main thread.
type Model struct {
	api core.API

	postMu sync.Mutex
	post   func(func())
	// toast shows a toast in the main window (ui.Context.AddToast); nil
	// while no window shows. Only the main thread uses it.
	toast func(ui.Toast) string

	ctxMu   sync.Mutex
	baseCtx context.Context

	// Independent refresh channels:
	// - settingsMu guards Settings load/reload/save.
	// - runtimeMu guards JavaRuntimes & Tasks so saving settings never cancels
	//   or discards a slower initial Java scan or task snapshot.
	// - catalogMu guards Versions & Instances so manual catalog refresh never
	//   cancels settings or runtime loads.
	settingsMu     sync.Mutex
	settingsSeq    uint64
	settingsCancel context.CancelFunc
	// settingsWriteMu orders the saves, which run in the background:
	// settingsWritten is the settings operation whose save came last, and
	// a save from an earlier operation is dropped.
	settingsWriteMu sync.Mutex
	settingsWritten uint64
	// Only the settings page saves the theme (PR #62 review). Other saves,
	// as launching, write themeSaved, the theme last written, or, while a
	// save of the page is pending (themePendingSeq, its settings
	// operation), that save's theme. Guarded by themeMu, which the main
	// thread takes too, so it never waits for a save.
	themeMu         sync.Mutex
	themeSaved      string
	themePending    string
	themePendingSeq uint64

	runtimeMu     sync.Mutex
	runtimeSeq    uint64
	runtimeCancel context.CancelFunc

	catalogMu     sync.Mutex
	catalogSeq    uint64
	catalogCancel context.CancelFunc

	// Launch attempt coordination so cancelling during SaveSettings aborts Launch.
	launchMu        sync.Mutex
	launchSeq       uint64
	launchCancelled bool

	// defaultGameRoot fills an empty GameRoot when the settings load
	// (SetDefaultGameRoot). Set before loading; read on the main thread.
	defaultGameRoot string
	// updater is SetUpdater's; nil never updates.
	updater Updater
	update  updateState
	// versionsTimeout bounds one Versions call, so a hung network shows an
	// error instead of an endless wait. Set before loading.
	versionsTimeout time.Duration

	// Main-thread-only cached full settings so saving preserves unedited fields.
	baseSettings        settings.Settings
	settingsLoadedOnce  bool
	preferredInstanceID string
	// Main-thread-only per-task launch progress records (bounded to active/recent
	// launch tasks only) so events arriving before lastLaunchTaskID is posted are
	// not missed.
	launchPending bool
	launchRecords map[string]launchRecord
	// launchHolds counts launch attempts whose task ID is not known yet,
	// even when cancelled. heldEnded are tasks that ended meanwhile: any of
	// them may be such a launch, which gets no toast (launchResolved).
	// quietTasks are the launches' task IDs. Main thread only.
	launchHolds int
	heldEnded   []TaskRow
	quietTasks  map[string]bool
	// launchGameID is the game session (event TaskID of game.*) that the
	// latest launch started; once set, the game, not the launch task, drives
	// the launch card. Main thread only.
	launchGameID string
	crash        crashState
	// selectSeq counts the user's choices of an instance to launch (main
	// thread only): an instance created for a choice is selected only if no
	// later choice replaced it, and the settings read first bring back the
	// last session's instance only if there was no choice yet.
	selectSeq uint64

	page           *ui.Signal[string]
	tasks          *ui.Store[[]TaskRow]
	settingsLoaded *ui.Signal[bool]
	// settingsError says why the settings could not be read (or that a
	// corrupt file was replaced by defaults); empty when they loaded.
	settingsError *ui.Signal[string]

	// Home page state.
	instances          *ui.Signal[[]instance.Instance]
	selectedInstanceID *ui.Signal[string]
	offlineName        *ui.Signal[string]
	offlineNames       []string // recent valid player names, limited to this session
	launchNotice       *ui.Signal[string]
	// creatingInstance is set while an instance chosen to launch is being
	// created: launching and the instance picker wait for it, so that the
	// previous instance does not start and no pick is replaced.
	creatingInstance *ui.Signal[bool]
	lastLaunchTaskID *ui.Signal[string]
	launchState      *ui.Signal[string] // "idle", "running", "playing", "succeeded", "failed", "cancelled"
	launchStatus     *ui.Signal[string]
	launchDetail     *ui.Signal[string]

	// Versions page state.
	latestRelease       *ui.Signal[string]
	latestSnapshot      *ui.Signal[string]
	availableVersions   *ui.Signal[[]meta.ManifestVersion]
	installedVersions   *ui.Signal[[]meta.InstalledVersion]
	installingByVersion *ui.Signal[map[string]string] // versionID -> taskID
	versionFilter       *ui.Signal[int]               // 0: all, 1: release, 2: snapshot
	versionSearch       *ui.Signal[string]
	versionsError       *ui.Signal[string]
	versionsLoading     *ui.Signal[bool]

	// Settings page state.
	gameRoot            *ui.Signal[string]
	javaMode            *ui.Signal[int] // 0: auto, 1: manual
	javaPath            *ui.Signal[string]
	javaRuntimes        *ui.Signal[[]java.Runtime]
	memoryAuto          *ui.Signal[bool]
	maxMemoryMB         *ui.Signal[float64]
	proxyMode           *ui.Signal[int] // 0: system, 1: none, 2: manual
	proxyURL            *ui.Signal[string]
	themeMode           *ui.Signal[int] // 0: system, 1: light, 2: dark
	settingsNotice      *ui.Signal[string]
	settingsNoticeError *ui.Signal[bool]

	// Task #52: home account mode, download left navigation, and loader install page state.
	accountMode         *ui.Signal[int] // 0: Microsoft, 1: offline
	offlineProfiles     *ui.Signal[[]account.Account]
	bindOwner           *ui.Signal[string]
	binding             *ui.Signal[bool]
	skin                *skinState
	profiles            *ui.Signal[[]account.Account]
	selectedProfile     *ui.Signal[string]
	loginOpen           *ui.Signal[bool]
	device              *ui.Signal[account.DeviceCode]
	loginTask           task.ID
	accountSeq          uint64
	removing            *ui.Signal[bool]
	downloadTab         *ui.Signal[string]
	installTarget       *ui.Signal[string]
	installTargetType   *ui.Signal[string]
	installInstanceName *ui.Signal[string]
	installAutoName     string // main thread only
	installSelectedKind *ui.Signal[modloader.Kind]
	installSelectedVer  *ui.Signal[string]
	installExpanded     map[modloader.Kind]*ui.Signal[bool]
	installLoaderStates map[modloader.Kind]*ui.Signal[loaderVersionsState]
	installMu           sync.Mutex
	installSeq          uint64
	loaderSeq           map[modloader.Kind]uint64
	loaderCancel        map[modloader.Kind]context.CancelFunc

	// Task #53: community content pages state and bounded async icon cache.
	contentPages          map[content.ProjectType]*contentPageState
	modpackInstallEnabled bool
	// openFiles shows the native open dialog (mygo.Dialog.Open); tests
	// replace it.
	openFiles func(mygo.OpenDialogOptions) ([]string, error)
	saveFile  func(mygo.SaveDialogOptions) (string, error) // mygo.Dialog.Save
	nowFn     func() time.Time
	iconMu    sync.Mutex
	iconCache map[string]*iconCacheEntry
	iconOrder []string
	iconSem   chan struct{}
}

// NewModel returns the initial GUI state wired to api. api may be nil in tests
// that only exercise Apply.
func NewModel(api core.API) *Model {
	kinds := modloader.Kinds()
	installExpanded := make(map[modloader.Kind]*ui.Signal[bool], len(kinds))
	installLoaderStates := make(map[modloader.Kind]*ui.Signal[loaderVersionsState], len(kinds))
	for _, k := range kinds {
		installExpanded[k] = ui.NewSignal(false)
		installLoaderStates[k] = ui.NewSignalFunc(loaderVersionsState{}, nil)
	}
	contentPages := make(map[content.ProjectType]*contentPageState, len(content.ProjectTypes()))
	for _, pt := range content.ProjectTypes() {
		contentPages[pt] = newContentPageState(pt)
	}
	return &Model{
		api:             api,
		versionsTimeout: 60 * time.Second,
		baseSettings:    settings.Settings{Schema: settings.SchemaVersion, DownloadSource: "official"},
		launchRecords:   make(map[string]launchRecord),
		quietTasks:      make(map[string]bool),
		page:            ui.NewSignal(PageHome),
		tasks:           ui.NewStore([]TaskRow(nil)),
		settingsLoaded:  ui.NewSignal(api == nil),
		settingsError:   ui.NewSignal(""),

		instances:          ui.NewSignalFunc([]instance.Instance(nil), nil),
		selectedInstanceID: ui.NewSignal(""),
		offlineName:        ui.NewSignal("Steve"),
		launchNotice:       ui.NewSignal(""),
		creatingInstance:   ui.NewSignal(false),
		lastLaunchTaskID:   ui.NewSignal(""),
		launchState:        ui.NewSignal("idle"),
		launchStatus:       ui.NewSignal("尚未启动"),
		launchDetail:       ui.NewSignal(""),

		latestRelease:       ui.NewSignal(""),
		latestSnapshot:      ui.NewSignal(""),
		availableVersions:   ui.NewSignalFunc([]meta.ManifestVersion(nil), nil),
		installedVersions:   ui.NewSignalFunc([]meta.InstalledVersion(nil), nil),
		installingByVersion: ui.NewSignalFunc(map[string]string{}, maps.Equal),
		versionFilter:       ui.NewSignal(0),
		versionSearch:       ui.NewSignal(""),
		versionsError:       ui.NewSignal(""),
		versionsLoading:     ui.NewSignal(false),

		gameRoot:            ui.NewSignal(""),
		javaMode:            ui.NewSignal(0),
		javaPath:            ui.NewSignal(""),
		javaRuntimes:        ui.NewSignalFunc([]java.Runtime(nil), nil),
		memoryAuto:          ui.NewSignal(false),
		maxMemoryMB:         ui.NewSignal(4096.0),
		proxyMode:           ui.NewSignal(0),
		proxyURL:            ui.NewSignal(""),
		themeMode:           ui.NewSignal(0),
		settingsNotice:      ui.NewSignal(""),
		settingsNoticeError: ui.NewSignal(false),

		accountMode:         ui.NewSignal(0),
		offlineProfiles:     ui.NewSignalFunc([]account.Account(nil), nil),
		bindOwner:           ui.NewSignal(""),
		binding:             ui.NewSignal(false),
		skin:                newSkinState(),
		profiles:            ui.NewSignalFunc([]account.Account(nil), nil),
		selectedProfile:     ui.NewSignal(""),
		loginOpen:           ui.NewSignal(false),
		device:              ui.NewSignal(account.DeviceCode{}),
		removing:            ui.NewSignal(false),
		downloadTab:         ui.NewSignal(DownloadTabGame),
		installTarget:       ui.NewSignal(""),
		installTargetType:   ui.NewSignal(""),
		installInstanceName: ui.NewSignal(""),
		installSelectedKind: ui.NewSignal(modloader.Vanilla),
		installSelectedVer:  ui.NewSignal(""),
		installExpanded:     installExpanded,
		installLoaderStates: installLoaderStates,
		loaderSeq:           make(map[modloader.Kind]uint64, len(kinds)),
		loaderCancel:        make(map[modloader.Kind]context.CancelFunc, len(kinds)),

		contentPages:          contentPages,
		modpackInstallEnabled: modpackInstallReady,
		openFiles:             mygo.Dialog.Open,
		saveFile:              mygo.Dialog.Save,
		crash:                 newCrashState(),
		update:                newUpdateState(),
		iconCache:             make(map[string]*iconCacheEntry),
		iconSem:               make(chan struct{}, 6),
	}
}

// SetDefaultGameRoot sets the game directory used when the settings name
// none, as on a first run: the model fills it in and saves it, because
// Install and Launch need an absolute game directory. Call it before
// LoadSync or RefreshAsync.
func (m *Model) SetDefaultGameRoot(dir string) {
	m.defaultGameRoot = dir
}

// SetPage switches the active sidebar page. Must run on the main thread.
func (m *Model) SetPage(page string) {
	m.page.Set(page)
}

// Post queues fn on the window's main thread if the view is mounted.
func (m *Model) Post(fn func()) {
	p := m.getPost()
	if p != nil {
		p(fn)
	}
}

func (m *Model) getPost() func(func()) {
	m.postMu.Lock()
	defer m.postMu.Unlock()
	return m.post
}

func (m *Model) setPost(fn func(func())) {
	m.postMu.Lock()
	m.post = fn
	m.postMu.Unlock()
}

func (m *Model) clearPost() {
	m.postMu.Lock()
	m.post = nil
	m.postMu.Unlock()
}

func (m *Model) setBaseContext(ctx context.Context) {
	if ctx == nil {
		return
	}
	m.ctxMu.Lock()
	m.baseCtx = ctx
	m.ctxMu.Unlock()
}

func (m *Model) baseContext() context.Context {
	m.ctxMu.Lock()
	ctx := m.baseCtx
	m.ctxMu.Unlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func (m *Model) beginSettingsOp(parent context.Context) (uint64, context.Context, context.CancelFunc) {
	if parent == nil {
		parent = m.baseContext()
	}
	m.settingsMu.Lock()
	defer m.settingsMu.Unlock()
	m.settingsSeq++
	if m.settingsCancel != nil {
		m.settingsCancel()
	}
	ctx, cancel := context.WithCancel(parent)
	m.settingsCancel = cancel
	return m.settingsSeq, ctx, cancel
}

func (m *Model) isStaleSettings(seq uint64) bool {
	m.settingsMu.Lock()
	defer m.settingsMu.Unlock()
	return seq != m.settingsSeq
}

// writeSettings saves st for the settings operation seq, unless an operation
// begun after it has saved already: saves run in the background in any
// order, and the settings of the latest operation must win. (The default
// game directory is saved after the settings page is enabled, and must not
// overwrite what the user saved since.)
//
// Its theme is not st's but the saved one, or that of a save of the
// settings page pending that began before it (writeThemeSettings).
func (m *Model) writeSettings(seq uint64, st settings.Settings) error {
	m.settingsWriteMu.Lock()
	defer m.settingsWriteMu.Unlock()
	m.themeMu.Lock()
	st.Theme = m.themeSaved
	if m.themePendingSeq != 0 && m.themePendingSeq < seq {
		// Only a save begun after the page's: one queued before it was
		// asked for without it (PR #62 review).
		st.Theme = m.themePending
	}
	m.themeMu.Unlock()
	return m.writeSettingsLocked(seq, st)
}

// pendThemeSave tells writeSettings that the settings page will save theme
// with the settings operation seq: what is saved meanwhile keeps it.
func (m *Model) pendThemeSave(seq uint64, theme string) {
	m.themeMu.Lock()
	m.themePendingSeq, m.themePending = seq, theme
	m.themeMu.Unlock()
}

// writeThemeSettings is writeSettings for the settings page, which saves
// st's theme, pended with pendThemeSave(seq, …).
func (m *Model) writeThemeSettings(seq uint64, st settings.Settings) error {
	m.settingsWriteMu.Lock()
	defer m.settingsWriteMu.Unlock()
	err := m.writeSettingsLocked(seq, st)
	m.themeMu.Lock()
	if m.themePendingSeq == seq {
		m.themePendingSeq = 0
	}
	m.themeMu.Unlock()
	return err
}

func (m *Model) writeSettingsLocked(seq uint64, st settings.Settings) error {
	if seq < m.settingsWritten {
		return nil
	}
	if err := m.api.SaveSettings(st); err != nil {
		return err
	}
	m.settingsWritten = seq
	m.themeMu.Lock()
	m.themeSaved = st.Theme
	m.themeMu.Unlock()
	return nil
}

// loadedTheme records the theme of the settings read.
func (m *Model) loadedTheme(theme string) {
	m.themeMu.Lock()
	m.themeSaved = theme
	m.themeMu.Unlock()
}

func (m *Model) beginRuntimeRefresh(parent context.Context) (uint64, context.Context, context.CancelFunc) {
	if parent == nil {
		parent = m.baseContext()
	}
	m.runtimeMu.Lock()
	defer m.runtimeMu.Unlock()
	m.runtimeSeq++
	if m.runtimeCancel != nil {
		m.runtimeCancel()
	}
	ctx, cancel := context.WithCancel(parent)
	m.runtimeCancel = cancel
	return m.runtimeSeq, ctx, cancel
}

func (m *Model) isStaleRuntime(seq uint64) bool {
	m.runtimeMu.Lock()
	defer m.runtimeMu.Unlock()
	return seq != m.runtimeSeq
}

func (m *Model) beginCatalogRefresh(parent context.Context) (uint64, context.Context, context.CancelFunc) {
	if parent == nil {
		parent = m.baseContext()
	}
	m.catalogMu.Lock()
	defer m.catalogMu.Unlock()
	m.catalogSeq++
	if m.catalogCancel != nil {
		m.catalogCancel()
	}
	ctx, cancel := context.WithCancel(parent)
	m.catalogCancel = cancel
	return m.catalogSeq, ctx, cancel
}

func (m *Model) isStaleCatalog(seq uint64) bool {
	m.catalogMu.Lock()
	defer m.catalogMu.Unlock()
	return seq != m.catalogSeq
}

func (m *Model) beginLaunchAttempt() uint64 {
	m.launchMu.Lock()
	defer m.launchMu.Unlock()
	m.launchSeq++
	m.launchCancelled = false
	return m.launchSeq
}

func (m *Model) markLaunchCancelled() {
	m.launchMu.Lock()
	defer m.launchMu.Unlock()
	m.launchCancelled = true
}

func (m *Model) isLaunchActive(seq uint64) bool {
	m.launchMu.Lock()
	defer m.launchMu.Unlock()
	return m.launchSeq == seq && !m.launchCancelled
}

// LoadSync synchronously loads settings, instances, versions, Java runtimes and
// tasks from Core. Call before opening a window or on the main thread in tests.
func (m *Model) LoadSync(ctx context.Context) {
	if m.api == nil {
		return
	}
	m.setBaseContext(ctx)
	setSeq, _, setCancel := m.beginSettingsOp(ctx)
	defer setCancel()
	rtSeq, rtCtx, rtCancel := m.beginRuntimeRefresh(ctx)
	defer rtCancel()
	catSeq, catCtx, catCancel := m.beginCatalogRefresh(ctx)
	defer catCancel()

	if st, err := m.api.Settings(); !m.isStaleSettings(setSeq) {
		m.applySettingsResult(st, err, nil)
	}
	m.applyAccounts(m.api.Accounts(ctx))
	rtSnap := m.fetchRuntimeSnapshot(rtCtx)
	if !m.isStaleRuntime(rtSeq) {
		m.applyRuntimeSnapshot(rtSnap)
	}
	catSnap := m.fetchCatalogSnapshot(catCtx)
	if !m.isStaleCatalog(catSeq) {
		m.applyCatalogSnapshot(catSnap)
	}
}

// RefreshAsync loads Settings, Java/Tasks, and Versions/Instances off the main
// thread in three independent channels:
//   - Settings applies immediately without waiting for JavaRuntimes disk scans.
//   - Saving settings never cancels or discards a pending JavaRuntimes/Tasks load.
//   - Manual catalog refreshes never cancel Settings or JavaRuntimes/Tasks loads.
func (m *Model) RefreshAsync(ctx context.Context, post func(func())) {
	if m.api == nil || post == nil {
		return
	}
	m.setBaseContext(ctx)

	m.loadSettingsAsync(ctx, post, nil)
	m.reloadAccounts(post)

	rtSeq, rtCtx, rtCancel := m.beginRuntimeRefresh(ctx)
	go func() {
		defer rtCancel()
		snap := m.fetchRuntimeSnapshot(rtCtx)
		if rtCtx.Err() != nil || m.isStaleRuntime(rtSeq) {
			return
		}
		post(func() {
			if m.isStaleRuntime(rtSeq) {
				return
			}
			m.applyRuntimeSnapshot(snap)
		})
	}()

	catSeq, catCtx, catCancel := m.beginCatalogRefresh(ctx)
	m.versionsLoading.Set(true)
	go func() {
		defer catCancel()
		snap := m.fetchCatalogSnapshot(catCtx)
		if catCtx.Err() != nil || m.isStaleCatalog(catSeq) {
			return
		}
		post(func() {
			if m.isStaleCatalog(catSeq) {
				return
			}
			m.applyCatalogSnapshot(snap)
		})
	}()
}

// refreshVersionsAndInstancesAsync refreshes versions and instances off the
// main thread using the window's base context so closing the window cancels
// in-flight refreshes. Older in-flight catalog refreshes are cancelled and
// discarded, while settings and runtime loads remain unaffected.
func (m *Model) refreshVersionsAndInstancesAsync() {
	if m.api == nil {
		return
	}
	post := m.getPost()
	if post == nil {
		return
	}
	seq, reqCtx, cancel := m.beginCatalogRefresh(m.baseContext())
	m.versionsLoading.Set(true)
	go func() {
		defer cancel()
		snap := m.fetchCatalogSnapshot(reqCtx)
		if reqCtx.Err() != nil || m.isStaleCatalog(seq) {
			return
		}
		post(func() {
			if m.isStaleCatalog(seq) {
				return
			}
			m.applyCatalogSnapshot(snap)
		})
	}()
}

func (m *Model) fetchRuntimeSnapshot(ctx context.Context) runtimeSnapshot {
	var snap runtimeSnapshot
	if javas, err := m.api.JavaRuntimes(ctx); err == nil {
		snap.hasJavas = true
		snap.javas = javas
	}
	snap.hasTasks = true
	snap.tasks = m.api.Tasks()
	return snap
}

func (m *Model) fetchCatalogSnapshot(ctx context.Context) catalogSnapshot {
	var snap catalogSnapshot
	if insts, err := m.api.Instances(ctx); err == nil {
		snap.hasInstances = true
		snap.instances = insts
	}
	// A fallback timeout (PR #27 review): Versions may fetch the manifest.
	vctx, cancel := context.WithTimeout(ctx, m.versionsTimeout)
	defer cancel()
	if vl, err := m.api.Versions(vctx); err == nil {
		snap.hasVersions = true
		snap.versions = vl
	} else if ctx.Err() == nil {
		snap.versionsErr = describeVersionsError(err)
	}
	return snap
}

func (m *Model) applyRuntimeSnapshot(snap runtimeSnapshot) {
	if snap.hasJavas {
		m.javaRuntimes.Set(snap.javas)
	}
	if snap.hasTasks {
		installingIDs := make(map[string]struct{})
		for _, tid := range m.installingByVersion.Peek() {
			installingIDs[tid] = struct{}{}
		}

		lastLaunchID := m.lastLaunchTaskID.Peek()

		rows := make([]TaskRow, 0, len(snap.tasks))
		doneIDs := make(map[string]struct{})
		for _, info := range snap.tasks {
			if info.ParentID != "" {
				continue
			}
			row := taskInfoToRow(info)
			if _, ok := installingIDs[row.ID]; ok {
				row.Kind = taskKindInstall
			} else if row.ID == lastLaunchID && lastLaunchID != "" {
				row.Kind = taskKindLaunch
			}
			rows = append(rows, row)
			if info.State.Done() {
				doneIDs[string(info.ID)] = struct{}{}
			}
		}
		m.tasks.Update(func(cur *[]TaskRow) {
			existing := make(map[string]TaskRow, len(*cur))
			for _, r := range *cur {
				existing[r.ID] = r
			}
			for i := range rows {
				if prev, ok := existing[rows[i].ID]; ok {
					stages := slices.Clone(prev.Stages)
					stages = appendUniqueStage(stages, rows[i].Stage)
					rows[i].Stages = stages
					if prev.Kind != "" {
						rows[i].Kind = prev.Kind
					}
				}
			}
			ui.Reconcile(cur, rows, taskRowKey)
		})
		if len(doneIDs) > 0 {
			m.pruneInstallingTasks(doneIDs)
		}
	}
}

func (m *Model) applyCatalogSnapshot(snap catalogSnapshot) {
	m.versionsLoading.Set(false)
	if snap.hasInstances {
		m.instances.Set(snap.instances)
		m.syncSelectedInstance(snap.instances, m.preferredInstanceID, false)
		m.syncContentTargetInstances(snap.instances)
	}
	if snap.hasVersions && snap.versions != nil {
		m.versionsError.Set("")
		m.latestRelease.Set(snap.versions.LatestRelease)
		m.latestSnapshot.Set(snap.versions.LatestSnapshot)
		m.availableVersions.Set(snap.versions.Available)
		m.installedVersions.Set(snap.versions.Installed)
	} else if snap.versionsErr != "" {
		m.versionsError.Set(snap.versionsErr)
	}
}

func (m *Model) pruneInstallingTasks(doneIDs map[string]struct{}) {
	cur := m.installingByVersion.Peek()
	if len(cur) == 0 {
		return
	}
	var next map[string]string
	for ver, tid := range cur {
		if _, done := doneIDs[tid]; done {
			if next == nil {
				next = maps.Clone(cur)
			}
			delete(next, ver)
		}
	}
	if next != nil {
		m.installingByVersion.Set(next)
	}
}

// loadSettingsAsync reads the settings off the main thread and applies them
// with applySettingsResult; after, when set, runs on the main thread once
// they loaded. A newer settings operation discards the result.
func (m *Model) loadSettingsAsync(parent context.Context, post func(func()), after func()) {
	seq, ctx, cancel := m.beginSettingsOp(parent)
	go func() {
		defer cancel()
		st, err := m.api.Settings()
		if ctx.Err() != nil || m.isStaleSettings(seq) {
			return
		}
		post(func() {
			if m.isStaleSettings(seq) {
				return
			}
			if m.applySettingsResult(st, err, post) && after != nil {
				after()
			}
		})
	}()
}

// loadSettingsSync is loadSettingsAsync for when no window can post yet.
func (m *Model) loadSettingsSync() bool {
	seq, _, cancel := m.beginSettingsOp(nil)
	defer cancel()
	st, err := m.api.Settings()
	if m.isStaleSettings(seq) {
		return false
	}
	return m.applySettingsResult(st, err, nil)
}

// applySettingsResult folds what api.Settings returned into the model, on
// the main thread, and reports whether settings were loaded.
//
// Settings that could not be read change nothing (before a first load,
// launching and saving stay disabled) and settingsError says why; the user
// can retry. Core replaces a corrupt file with defaults, which load, and
// settingsError says so. An empty game directory is filled with the default
// one and saved; with post nil the save runs before this returns.
func (m *Model) applySettingsResult(st settings.Settings, err error, post func(func())) bool {
	if err != nil && st.Schema == 0 {
		m.settingsError.Set("读取设置失败：" + err.Error())
		return false
	}
	switch {
	case err == nil:
		m.settingsError.Set("")
	case errors.Is(err, settings.ErrCorrupt):
		m.settingsError.Set("设置文件已损坏，已恢复默认设置（原文件已备份）：" + err.Error())
	default:
		m.settingsError.Set("读取设置时出现问题：" + err.Error())
	}
	fill := strings.TrimSpace(st.GameRoot) == "" && m.defaultGameRoot != ""
	if fill {
		st.GameRoot = m.defaultGameRoot
	}
	m.applySettingsToSignals(st)
	if fill {
		m.saveDefaultGameRoot(st, post)
	}
	return true
}

// saveDefaultGameRoot saves settings whose empty game directory was filled
// with the default: Install reads the game directory from the saved
// settings. With post nil it saves before returning.
func (m *Model) saveDefaultGameRoot(st settings.Settings, post func(func())) {
	seq, _, cancel := m.beginSettingsOp(nil)
	done := func(err error) {
		if m.isStaleSettings(seq) {
			return
		}
		if err != nil {
			m.settingsError.Set("无法保存默认游戏目录：" + err.Error())
			return
		}
		// The version list reads the game directory: list the new one.
		m.refreshVersionsAndInstancesAsync()
	}
	if post == nil {
		defer cancel()
		done(m.writeSettings(seq, st))
		return
	}
	go func() {
		defer cancel()
		err := m.writeSettings(seq, st)
		post(func() { done(err) })
	}()
}

// retrySettings reads the settings again after reading them failed.
func (m *Model) retrySettings() {
	if m.api == nil {
		return
	}
	m.settingsError.Set("正在重新读取设置…")
	if post := m.getPost(); post != nil {
		m.loadSettingsAsync(nil, post, nil)
		return
	}
	m.loadSettingsSync()
}

func (m *Model) applySettingsToSignals(st settings.Settings) {
	firstLoad := !m.settingsLoadedOnce
	m.settingsLoadedOnce = true
	m.settingsLoaded.Set(true)
	m.baseSettings = st
	if firstLoad && st.MicrosoftID != "" {
		m.selectedProfile.Set(st.MicrosoftID)
		m.accountMode.Set(0)
	}
	m.preferredInstanceID = st.SelectedInstance
	m.gameRoot.Set(st.GameRoot)
	if strings.TrimSpace(st.JavaPath) == "" {
		m.javaMode.Set(0)
		m.javaPath.Set("")
	} else {
		m.javaMode.Set(1)
		m.javaPath.Set(st.JavaPath)
	}
	if st.MaxMemoryMB <= 0 {
		m.memoryAuto.Set(true)
	} else {
		m.memoryAuto.Set(false)
		m.maxMemoryMB.Set(float64(st.MaxMemoryMB))
	}
	switch st.Network.ProxyMode {
	case netx.ProxyNone:
		m.proxyMode.Set(1)
	case netx.ProxyManual:
		m.proxyMode.Set(2)
	default:
		m.proxyMode.Set(0)
	}
	m.proxyURL.Set(st.Network.ProxyURL)
	m.themeMode.Set(themeModeOf(st.Theme))
	m.loadedTheme(st.Theme)
	if st.OfflineName != "" {
		m.offlineName.Set(st.OfflineName)
	}
	// The last session's instance, unless the user chose one since the app
	// started (PR #37 review): the settings may come late, or be read again
	// after a failure.
	if firstLoad && st.SelectedInstance != "" && m.selectSeq == 0 {
		if insts := m.instances.Peek(); len(insts) > 0 {
			m.syncSelectedInstance(insts, st.SelectedInstance, true)
		}
	}
}

func hasInstance(insts []instance.Instance, id string) bool {
	for _, in := range insts {
		if in.ID == id {
			return true
		}
	}
	return false
}

// ensureInstance returns an instance of versionID, creating one when there
// is none: named after the version, with its own game directory (version
// isolation, as Fake Core's instances).
func (m *Model) ensureInstance(ctx context.Context, versionID string) (instance.Instance, error) {
	insts, err := m.api.Instances(ctx)
	if err != nil {
		return instance.Instance{}, err
	}
	taken := make(map[string]bool, len(insts))
	for _, in := range insts {
		if in.VersionID == versionID {
			return in, nil
		}
		taken[in.ID] = true
	}
	id := versionID
	for n := 2; taken[id]; n++ {
		id = fmt.Sprintf("%s-%d", versionID, n)
	}
	in := instance.Instance{ID: id, Name: versionID, VersionID: versionID, Isolated: true}
	if err := m.api.SaveInstance(ctx, in); err != nil {
		return instance.Instance{}, err
	}
	return in, nil
}

// selectInstance is the user's choice of an instance to launch. It replaces
// a choice whose instance is still being created (PR #37 review).
func (m *Model) selectInstance(id string) {
	m.selectSeq++
	m.creatingInstance.Set(false)
	m.selectedInstanceID.Set(id)
}

// ensureInstanceAsync runs ensureInstance off the main thread, then lists
// the instances again. With selectIt it is the user's choice of an instance
// to launch: launching waits until the instance exists, and it is selected
// then, not after the lists are read again, which may be slow or fail (PR
// #37 review), unless a later choice replaced this one. A failure shows on
// the home page.
func (m *Model) ensureInstanceAsync(versionID string, selectIt bool) {
	post := m.getPost()
	if m.api == nil || post == nil || versionID == "" {
		return
	}
	ctx := m.baseContext()
	var seq uint64
	if selectIt {
		m.selectSeq++
		seq = m.selectSeq
		m.creatingInstance.Set(true)
	}
	go func() {
		in, err := m.ensureInstance(ctx, versionID)
		if ctx.Err() != nil {
			return
		}
		post(func() {
			chosen := selectIt && seq == m.selectSeq
			if chosen {
				m.creatingInstance.Set(false)
			}
			if err != nil {
				m.launchNotice.Set("添加版本失败：" + err.Error())
				return
			}
			if chosen {
				if cur := m.instances.Peek(); !hasInstance(cur, in.ID) {
					m.instances.Set(append(slices.Clone(cur), in))
				}
				m.selectedInstanceID.Set(in.ID)
			}
			m.refreshVersionsAndInstancesAsync()
		})
	}()
}

func (m *Model) syncSelectedInstance(insts []instance.Instance, preferredID string, forcePreferred bool) {
	if len(insts) == 0 {
		m.selectedInstanceID.Set("")
		return
	}
	hasID := func(id string) bool {
		for _, in := range insts {
			if in.ID == id {
				return true
			}
		}
		return false
	}
	curID := m.selectedInstanceID.Peek()
	if !forcePreferred && curID != "" && hasID(curID) {
		return
	}
	if preferredID != "" && hasID(preferredID) {
		m.selectedInstanceID.Set(preferredID)
		return
	}
	if curID != "" && hasID(curID) {
		return
	}
	m.selectedInstanceID.Set(insts[0].ID)
}

func taskInfoToRow(info task.Info) TaskRow {
	r := TaskRow{
		ID:          string(info.ID),
		Name:        info.Name,
		Stage:       info.Stage,
		State:       string(info.State),
		Bytes:       info.Progress.Bytes,
		BytesTotal:  info.Progress.BytesTotal,
		BytesPerSec: info.Progress.BytesPerSec,
		Items:       info.Progress.Items,
		ItemsTotal:  info.Progress.ItemsTotal,
	}
	if info.Stage != "" {
		r.Stages = []string{info.Stage}
	}
	if info.Err != nil {
		r.Err = info.Err.Message
		r.ErrCode = info.Err.Code
	}
	return r
}

func taskRowKey(r TaskRow) string { return r.ID }

// Apply folds a batch of Core events into the model. It must run on the
// main thread (inside a post), as it writes signals and stores.
func (m *Model) Apply(batch []event.Event) {
	if len(batch) == 0 {
		return
	}
	for _, ev := range batch {
		m.loginEvent(ev)
	}
	lastLaunchID := m.lastLaunchTaskID.Peek()
	shouldRefreshCatalog := false
	var finishedTaskIDs, succeededTaskIDs map[string]struct{}
	mark := func(set *map[string]struct{}, id string) {
		if *set == nil {
			*set = make(map[string]struct{})
		}
		(*set)[id] = struct{}{}
	}

	installingIDs := make(map[string]struct{})
	for _, tid := range m.installingByVersion.Peek() {
		installingIDs[tid] = struct{}{}
	}

	var ended []TaskRow
	m.tasks.Update(func(rows *[]TaskRow) {
		index := make(map[string]int, len(*rows))
		for i, r := range *rows {
			index[r.ID] = i
		}
		for _, e := range batch {
			// The downloads page lists top-level tasks only. Game events
			// carry a game session's ID, not a task's.
			if e.TaskID == "" || e.ParentID != "" || isGameEvent(e.Kind) {
				continue
			}
			i, ok := index[e.TaskID]
			if !ok {
				*rows = append(*rows, TaskRow{ID: e.TaskID, Name: e.TaskID, State: "running"})
				i = len(*rows) - 1
				index[e.TaskID] = i
			}
			r := &(*rows)[i]
			if r.Kind == "" {
				if _, isInstall := installingIDs[e.TaskID]; isInstall {
					r.Kind = taskKindInstall
				} else if e.TaskID == lastLaunchID && lastLaunchID != "" {
					r.Kind = taskKindLaunch
				}
			}
			if e.Name != "" {
				r.Name = e.Name
			}
			if e.Stage != "" {
				r.Stage = e.Stage
				r.Stages = appendUniqueStage(r.Stages, e.Stage)
			}
			switch e.Kind {
			case event.TaskStarted:
				r.State = "running"
				if e.Progress.BytesTotal > 0 || e.Progress.ItemsTotal > 0 {
					r.Bytes, r.BytesTotal = e.Progress.Bytes, e.Progress.BytesTotal
					r.Items, r.ItemsTotal = e.Progress.Items, e.Progress.ItemsTotal
					r.BytesPerSec = e.Progress.BytesPerSec
				}
			case event.TaskProgress:
				p := e.Progress
				r.Bytes, r.BytesTotal = p.Bytes, p.BytesTotal
				r.Items, r.ItemsTotal = p.Items, p.ItemsTotal
				r.BytesPerSec = p.BytesPerSec
			case event.TaskFinished:
				r.State = "succeeded"
				r.BytesPerSec = 0
				mark(&finishedTaskIDs, e.TaskID)
				mark(&succeededTaskIDs, e.TaskID)
				if e.TaskID != lastLaunchID {
					shouldRefreshCatalog = true
				}
			case event.TaskFailed:
				r.State = "failed"
				r.BytesPerSec = 0
				if e.Err != nil {
					r.Err = e.Err.Message
					r.ErrCode = e.Err.Code
				}
				mark(&finishedTaskIDs, e.TaskID)
			case event.TaskCancelled:
				r.State = "cancelled"
				r.BytesPerSec = 0
				mark(&finishedTaskIDs, e.TaskID)
			}
			if (e.Kind == event.TaskFinished || e.Kind == event.TaskFailed) && r.Kind != taskKindLaunch && e.TaskID != lastLaunchID && !m.quietTasks[e.TaskID] {
				ended = append(ended, *r)
			}
		}
	})
	if m.launchHolds > 0 {
		m.heldEnded = append(m.heldEnded, ended...)
	} else {
		for _, r := range ended {
			m.notifyTaskEnded(r)
		}
	}

	// Record per-task launch progress only for active/pending launch tasks (not
	// install tasks) so launchRecords stays bounded even after many installs.
	for _, e := range batch {
		if isGameEvent(e.Kind) {
			m.applyGameEvent(e)
			continue
		}
		if e.TaskID == "" || e.ParentID != "" {
			continue
		}
		if _, isInstall := installingIDs[e.TaskID]; isInstall {
			continue
		}
		if e.TaskID != lastLaunchID && !m.launchPending {
			if e.Kind == event.TaskFinished || e.Kind == event.TaskFailed || e.Kind == event.TaskCancelled {
				delete(m.launchRecords, e.TaskID)
			}
			continue
		}
		rec := m.launchRecords[e.TaskID]
		switch e.Kind {
		case event.TaskStarted:
			rec.state = "running"
			stage := stageLabel(e.Stage)
			if stage == "" {
				stage = "准备启动"
			}
			rec.status = "正在启动：" + stage
		case event.TaskProgress:
			if e.Stage != "" {
				rec.state = "running"
				rec.status = "正在启动：" + stageLabel(e.Stage)
			}
		case event.TaskFinished:
			rec.state = "succeeded"
			rec.status = "最近一次启动：已完成"
		case event.TaskFailed:
			rec.state = "failed"
			code, msg := "", ""
			if e.Err != nil {
				code, msg = e.Err.Code, e.Err.Message
			}
			rec.status = "启动失败：" + describeFailure(code, msg)
			switch {
			case code != "" && msg != "":
				rec.detail = msg + "（错误码：" + code + "）"
			case msg != "":
				rec.detail = msg
			}
		case event.TaskCancelled:
			rec.state = "cancelled"
			rec.status = "启动已取消"
		default:
			continue
		}
		if e.TaskID == lastLaunchID {
			m.applyLaunchRecord(rec)
			if e.Kind == event.TaskFinished || e.Kind == event.TaskFailed || e.Kind == event.TaskCancelled {
				delete(m.launchRecords, e.TaskID)
			} else {
				m.launchRecords[e.TaskID] = rec
			}
		} else {
			m.launchRecords[e.TaskID] = rec
		}
	}

	// An installed version gets an instance, so the home page can launch it.
	if len(succeededTaskIDs) > 0 {
		for ver, tid := range m.installingByVersion.Peek() {
			if _, ok := succeededTaskIDs[tid]; ok {
				m.ensureInstanceAsync(ver, false)
			}
		}
	}

	if len(finishedTaskIDs) > 0 {
		m.pruneInstallingTasks(finishedTaskIDs)
	}

	if shouldRefreshCatalog {
		m.refreshVersionsAndInstancesAsync()
	}
}

// taskToast draws a toast of notifyTaskEnded.
func taskToast(t ui.ToastParts) {
	look, titleLook := toastStyle, strongStyle
	if t.Type == "error" {
		look, titleLook = toastErrorStyle, s.Of(strongStyle, errorTextStyle)
	}
	t.Root.Style(look).Children(func() {
		ui.Column().Style(s.Grow(1), s.Gap(sp4)).Children(func() {
			ui.Text(t.Title).Style(titleLook)
			if t.Description != "" {
				ui.Text(t.Description).Style(captionStyle)
			}
		})
		if t.Action != "" {
			t.ActionButton().Style(buttonStyle).Children(func() { ui.Text(t.Action) })
		}
	})
}

// launchResolved ends the wait of one launch attempt: id is its task, or
// "" when it made none. Once no attempt waits, the tasks that ended
// meanwhile, except the launches, get their toasts.
func (m *Model) launchResolved(id string) {
	if id != "" {
		m.quietTasks[id] = true
	}
	if m.launchHolds > 0 {
		m.launchHolds--
	}
	if m.launchHolds > 0 {
		return
	}
	held := m.heldEnded
	m.heldEnded = nil
	for _, r := range held {
		if !m.quietTasks[r.ID] {
			m.notifyTaskEnded(r)
		}
	}
}

// notifyTaskEnded tells the user, wherever they are in the window, that a
// download or install task finished or failed (issue #82). Launches have
// their own card on the home page and are not announced here.
func (m *Model) notifyTaskEnded(r TaskRow) {
	// The task manager shows the outcome itself, and a toast there would
	// cover the other tasks' buttons.
	if m.toast == nil || m.page.Peek() == PageDownloads {
		return
	}
	t := ui.Toast{
		ID:       "task-" + r.ID,
		Title:    r.Name + " 已完成",
		Timeout:  6 * time.Second,
		Action:   "查看",
		OnAction: func() { m.SetPage(PageDownloads) },
	}
	if r.State == "failed" {
		t.Title = r.Name + " 失败"
		t.Description = describeFailure(r.ErrCode, r.Err)
		t.Type = "error"
		t.Timeout = 12 * time.Second
	}
	m.toast(t)
}

// applyGameEvent follows the game the latest launch started. Core reports a
// game under its own session ID, not the launch task's, and publishes
// game.started before the launch task finishes: the first game.started
// while a launch is under way is that launch's game. From then on the game,
// not the launch task, drives the launch card.
func (m *Model) applyGameEvent(e event.Event) {
	switch e.Kind {
	case event.GameStarted:
		if m.launchGameID != "" || m.launchState.Peek() != "running" {
			return
		}
		m.launchGameID = e.TaskID
		msg := e.Message
		if msg == "" {
			msg = "游戏运行中"
		}
		m.launchState.Set("playing")
		m.launchStatus.Set(msg)
		m.launchDetail.Set("")
	case event.GameLog:
		if m.launchGameID != "" && e.TaskID == m.launchGameID && e.Log != nil && e.Log.Text != "" {
			m.launchDetail.Set(e.Log.Text)
		}
	case event.GameExited:
		if m.launchGameID == "" || e.TaskID != m.launchGameID {
			return
		}
		if exitedCleanly(e) {
			m.launchState.Set("succeeded")
			m.launchStatus.Set("最近一次启动：游戏已正常退出")
			m.launchDetail.Set(e.Message)
			return
		}
		reason := "游戏异常退出"
		if e.Err != nil {
			if h := errorHint(e.Err.Code); h != "" {
				reason = h
			}
		}
		if e.Message != "" {
			reason += "（" + e.Message + "）"
		}
		// The last log line may have personal paths. Core's advice has none.
		m.launchDetail.Set("")
		m.launchState.Set("crashed")
		m.launchStatus.Set(reason)
		m.explainCrash(e.TaskID)
	}
}

func (m *Model) applyLaunchRecord(rec launchRecord) {
	if m.launchGameID != "" {
		return // the game drives the card now
	}
	if rec.state != "" {
		m.launchState.Set(rec.state)
	}
	if rec.status != "" {
		m.launchStatus.Set(rec.status)
	}
	m.launchDetail.Set(rec.detail)
	if rec.state == "failed" && rec.detail != "" {
		m.launchNotice.Set(rec.detail)
		m.reloadAccounts(m.getPost())
	}
}

func (m *Model) syncLaunchFromRecord(taskID string) {
	if rec, ok := m.launchRecords[taskID]; ok {
		m.applyLaunchRecord(rec)
		if rec.state == "succeeded" || rec.state == "failed" || rec.state == "cancelled" {
			delete(m.launchRecords, taskID)
		}
	}
	// Prune any stale non-current entries once the launch task ID is known.
	for id := range m.launchRecords {
		if id != taskID {
			delete(m.launchRecords, id)
		}
	}
	if taskID == "" {
		return
	}
	needsKind := false
	for _, r := range m.tasks.Peek() {
		if r.ID == taskID && r.Kind == "" {
			needsKind = true
			break
		}
	}
	if needsKind {
		m.tasks.Update(func(rows *[]TaskRow) {
			for i := range *rows {
				if (*rows)[i].ID == taskID && (*rows)[i].Kind == "" {
					(*rows)[i].Kind = taskKindLaunch
					break
				}
			}
		})
	}
}

func (m *Model) selectedInstanceDisplayLabel() string {
	insts := m.instances.Get()
	if len(insts) == 0 {
		return ""
	}
	_, labelByID := instanceOptionLabels(insts)
	if id := m.selectedInstanceID.Get(); id != "" {
		if lbl, ok := labelByID[id]; ok {
			return lbl
		}
	}
	return labelByID[insts[0].ID]
}

// View is the main window's interface. It runs once, as the window opens.
func (m *Model) View() { m.WindowView(nil, nil) }

// WindowView adds a draggable title bar when the host supplies window actions.
func (m *Model) WindowView(minimize, closeWindow func()) {
	c := ui.Current()
	m.setPost(c.Post)
	m.loginDialog()
	m.watchSkin()
	m.toast = c.AddToast
	// Opening the task manager clears the task toasts it now shows.
	ui.Watch(m.page.Get, func(page, _ string) {
		if page == PageDownloads {
			c.CloseToast("")
		}
	})
	// Toasts sit at the bottom right, above the activity bar, so they
	// never cover it.
	ui.ToastViewportBase(func(v ui.Element) {
		v.Style(toastViewportStyle)
	}, taskToast)
	ui.OnCleanup(func() {
		m.cancelLogin()
		m.clearPost()
		m.toast = nil
	})

	// The appearance the user chose (settings page), or the system's.
	// A chosen theme takes the desktop's preferences (text size, contrast,
	// accent) as the followed one does, again as they change.
	type appearance struct {
		mode  int
		prefs ui.Preferences
	}
	ui.Watch(func() appearance {
		return appearance{m.themeMode.Get(), c.Preferences()}
	}, func(a, _ appearance) {
		// Custom themes must explicitly follow accessibility preferences.
		if t := themeFor(a.mode); t != nil {
			c.SetTheme(t.WithPreferences(a.prefs))
			return
		}
		c.SetThemes(launcherTheme(false).WithPreferences(a.prefs), launcherTheme(true).WithPreferences(a.prefs))
	})
	// Change the whole palette in one frame. Otherwise each hover transition
	// briefly mixes the old text color with the new page background.
	ui.Watch(c.Theme, func(_, _ *ui.Theme) { c.DisableAnimations() })

	summary := m.tasks.Select(func(rows *[]TaskRow) taskSummary { return summarizeTasks(*rows) })
	positions := make(map[string]*ui.ScrollState)
	back := PageHome
	ui.Watch(m.page.Get, func(page, previous string) {
		if page == PageDownloads && previous != "" {
			back = previous
		}
	})

	ui.Column().Style(rootStyle).Children(func() {
		// Equal flexible wings keep navigation centered as the window resizes.
		ui.Row().Style(titleBarStyle).Children(func() {
			ui.Row().Style(titleWingStyle, s.Padding(0, sp16)).DragWindow().OnWindowDoubleClick(func() {}).Children(windowTitle)
			ui.RadioGroup(func() {
				for _, tab := range []struct {
					id, label string
					icon      *ui.SVG
				}{
					{PageHome, "启动", iconPlay},
					{PageVersions, "下载", iconDownload},
					{PageSettings, "设置", iconSettings},
					{PageMore, "更多", iconGrid},
				} {
					ui.RadioBase(m.page, tab.id).Label(tab.label).Style(titleTabStyle).Children(func() {
						ui.Icon(tab.icon).Style(square(iconSmall))
						ui.Text(tab.label).Style(s.SingleLine(true))
					})
				}
			}).Label("导航").Style(tabRowStyle)
			ui.Row().Style(titleWingStyle, s.Justify(s.End)).Children(func() {
				ui.Box().Style(flexStyle, s.Height(s.Fill)).DragWindow().OnWindowDoubleClick(func() {})
				if minimize != nil && closeWindow != nil {
					ui.ButtonBase().Label("最小化").Style(windowControlStyle).OnClick(minimize).Children(func() { ui.Text("−") })
					ui.ButtonBase().Label("关闭窗口").Style(closeControlStyle).OnClick(closeWindow).Children(func() { ui.Text("×") })
				}
			})
		})
		ui.Row().Style(workspaceStyle).Children(func() {
			ui.DynamicOn(m.page.Get, func(p string) {
				switch p {
				case PageVersions:
					m.downloadHubPage(positions, summary)
				case PageInstanceContent:
					pageScroll(nil, m.instanceContentPage)
				case PageDownloads:
					pageScroll(nil, func() { m.downloadsPage(summary, func() { m.SetPage(back) }) })
				case PageSettings:
					pageScroll(nil, m.settingsPage)
				case PageMore:
					pageScroll(nil, m.morePage)
				default:
					m.homePage()
				}
			})
		})
		m.activityBar(summary)
	})
}

// Only the incoming content moves. Keep the scroll viewport and its hit
// targets in the final layout from the first frame.
func pageScroll(position *ui.ScrollState, body func()) {
	ui.ScrollView().TrackScroll(position).Style(contentScrollStyle).Children(func() {
		ui.Column().Style(pageContainerStyle, pageMotion).Children(body)
	})
}

// Keep SidebarItem's selection, focus and keyboard navigation. Its stock
// icon is smaller and changes to white when the sidebar has focus.
func navigationItem(selected *ui.Signal[string], id string, icon *ui.SVG, label string) ui.Element {
	chosen := func() bool { return selected.Get() == id }
	return ui.SidebarItem(id, nil, label).Style(navItemStyle).Children(func() {
		ui.Icon(icon).Style(navIconStyle, s.When(chosen, s.TextColor(brandInk)))
		ui.Show(chosen, func() { ui.Box().Style(navIndicatorStyle) })
	})
}

func instanceBaseLabel(in instance.Instance) string {
	if in.VersionID != "" && in.Name == "原版 "+in.VersionID {
		return in.VersionID
	}
	if in.VersionID == "" || strings.Contains(in.Name, in.VersionID) {
		return in.Name
	}
	return fmt.Sprintf("%s (%s)", in.Name, in.VersionID)
}

// instanceOptionLabels produces globally collision-free display labels for all
// instances: unique base labels are reserved first, and colliding entries get
// " [<ID>]" (or " [<ID> #<n>]" if another instance is literally named that).
func instanceOptionLabels(insts []instance.Instance) ([]string, map[string]string) {
	counts := make(map[string]int, len(insts))
	bases := make([]string, len(insts))
	for i, in := range insts {
		b := instanceBaseLabel(in)
		bases[i] = b
		counts[b]++
	}
	used := make(map[string]bool, len(insts))
	labels := make([]string, len(insts))
	labelByID := make(map[string]string, len(insts))

	// First reserve all non-colliding base labels so disambiguated names cannot
	// collide with them.
	for i, in := range insts {
		if counts[bases[i]] == 1 {
			used[bases[i]] = true
			labels[i] = bases[i]
			labelByID[in.ID] = bases[i]
		}
	}
	// Disambiguate colliding entries while ensuring global uniqueness.
	for i, in := range insts {
		if counts[bases[i]] <= 1 {
			continue
		}
		cand := fmt.Sprintf("%s [%s]", bases[i], in.ID)
		for n := 2; used[cand]; n++ {
			cand = fmt.Sprintf("%s [%s #%d]", bases[i], in.ID, n)
		}
		used[cand] = true
		labels[i] = cand
		labelByID[in.ID] = cand
	}
	return labels, labelByID
}

func (m *Model) selectedInstancePeek() (instance.Instance, bool) {
	insts := m.instances.Peek()
	if len(insts) == 0 {
		return instance.Instance{}, false
	}
	id := m.selectedInstanceID.Peek()
	if id != "" {
		for _, in := range insts {
			if in.ID == id {
				return in, true
			}
		}
	}
	return insts[0], true
}

// themeNames are settings.Settings.Theme for each themeMode.
var themeNames = [...]string{"", "light", "dark"}

// themeModeOf returns the themeMode of a saved Theme; unknown values
// follow the system.
func themeModeOf(name string) int {
	for i, n := range themeNames {
		if n == name {
			return i
		}
	}
	return 0
}

// themeFor returns the window theme of a themeMode; nil follows the system.
func themeFor(mode int) *ui.Theme {
	switch mode {
	case 1:
		return launcherTheme(false)
	case 2:
		return launcherTheme(true)
	}
	return nil
}

func (m *Model) buildSettingsFromSignals() settings.Settings {
	st := m.baseSettings
	if st.Schema == 0 {
		st.Schema = settings.SchemaVersion
	}
	st.GameRoot = strings.TrimSpace(m.gameRoot.Peek())
	if m.javaMode.Peek() == 1 {
		st.JavaPath = strings.TrimSpace(m.javaPath.Peek())
	} else {
		st.JavaPath = ""
	}
	if m.memoryAuto.Peek() {
		st.MaxMemoryMB = 0
	} else {
		st.MaxMemoryMB = int(m.maxMemoryMB.Peek())
	}
	switch m.proxyMode.Peek() {
	case 1:
		st.Network.ProxyMode = netx.ProxyNone
	case 2:
		st.Network.ProxyMode = netx.ProxyManual
	default:
		st.Network.ProxyMode = netx.ProxySystem
	}
	st.Network.ProxyURL = strings.TrimSpace(m.proxyURL.Peek())
	if inst, ok := m.selectedInstancePeek(); ok {
		st.SelectedInstance = inst.ID
	}
	st.OfflineName = strings.TrimSpace(m.offlineName.Peek())
	st.MicrosoftID = ""
	if m.accountMode.Peek() == 0 {
		st.MicrosoftID = m.selectedProfile.Peek()
	}
	return st
}

// downloadHubPage renders the PCL-style download workspace with a left
// navigation sidebar ("游戏" and "社区资源") and a scrollable right content pane.
func (m *Model) downloadHubPage(positions map[string]*ui.ScrollState, summary *ui.Memo[taskSummary]) {
	ui.Watch(m.downloadTab.Get, func(tab, _ string) {
		if pt, ok := downloadTabProjectType(tab); ok {
			m.ensureContentPageLoaded(pt)
		}
	})

	ui.Column().Style(sidebarWrapStyle, railMotion).Children(func() {
		ui.Sidebar(m.downloadTab, func() {
			ui.SidebarSection("游戏", nil, func() {
				navigationItem(m.downloadTab, DownloadTabGame, iconCube, "原版游戏").OnClick(func() {
					m.downloadTab.Set(DownloadTabGame)
					m.closeInstallPage()
				})
			})
			ui.SidebarSection("社区资源", nil, func() {
				navigationItem(m.downloadTab, DownloadTabMod, iconPuzzle, "Mod")
				navigationItem(m.downloadTab, DownloadTabModpack, iconPackage, "整合包")
				navigationItem(m.downloadTab, DownloadTabDatapack, iconGrid, "数据包")
				navigationItem(m.downloadTab, DownloadTabResourcePack, iconImage, "资源包")
				navigationItem(m.downloadTab, DownloadTabShader, iconSun, "光影包")
				navigationItem(m.downloadTab, DownloadTabMap, iconLayers, "地图")
			})
		}).Label("下载分类").Style(sidebarListStyle)
		ui.Column().Style(sidebarFooterStyle).Children(func() {
			ui.Show(func() bool {
				st := summary.Get()
				return st.Done+st.Failed+st.Cancelled > 0
			}, func() {
				ghost(func() string {
					if n := summary.Get().Failed; n > 0 {
						return fmt.Sprintf("下载记录 · %d 失败", n)
					}
					return "下载记录"
				}).Label("下载记录").OnClick(func() { m.SetPage(PageDownloads) })
			})
			ui.Show(func() bool { return len(m.instances.Get()) > 0 }, func() {
				ui.Column().Style(s.Gap(sp4), s.Padding(0, sp8, sp8, sp8)).Children(func() {
					ui.Text("当前版本").Style(captionStyle)
					ui.Text(m.selectedInstanceDisplayLabel).Style(strongStyle, s.SingleLine(true))
				})
			})
			ui.Row().Style(accountTileStyle).Children(func() {
				ui.Image(m.skin.avatar.Get).Style(avatarFrameStyle)
				ui.Column().Style(flexStyle, s.Gap(sp4)).Children(func() {
					ui.Text(func() string {
						if m.accountMode.Get() == 0 {
							if a := m.profile(); a.Verified {
								return a.Name
							}
							return "微软账户"
						}
						if name := strings.TrimSpace(m.offlineName.Get()); name != "" {
							return name
						}
						return "未设置玩家名"
					}).Style(strongStyle, s.SingleLine(true))
					ui.Text(func() string {
						if m.accountMode.Get() == 0 {
							if m.profile().Verified {
								return "微软账户"
							}
							return "尚未登录"
						}
						return "离线账户"
					}).Style(captionStyle)
				})
			})
		})
	})

	// Each category has its own list position. Details open at the top
	// and returning restores the list without keeping hidden views alive.
	ui.DynamicOn(m.downloadTab.Get, func(tab string) {
		if positions[tab] == nil {
			positions[tab] = ui.NewScrollState()
		}
		list := positions[tab]
		if pt, ok := downloadTabProjectType(tab); ok {
			m.communityPage(pt, list)
			return
		}
		ui.DynamicOn(m.installTarget.Get, func(ver string) {
			if ver == "" {
				pageScroll(list, m.versionsPage)
				return
			}
			pageScroll(nil, func() { m.installPage(ver) })
		})
	})
}
