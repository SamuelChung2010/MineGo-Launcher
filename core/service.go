package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/SamuelChung2010/MineGo/core/account"
	"github.com/SamuelChung2010/MineGo/core/content"
	"github.com/SamuelChung2010/MineGo/core/download"
	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/install"
	"github.com/SamuelChung2010/MineGo/core/instance"
	"github.com/SamuelChung2010/MineGo/core/internal/fsutil"
	"github.com/SamuelChung2010/MineGo/core/java"
	"github.com/SamuelChung2010/MineGo/core/launch"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/modloader"
	"github.com/SamuelChung2010/MineGo/core/modpack"
	"github.com/SamuelChung2010/MineGo/core/netx"
	"github.com/SamuelChung2010/MineGo/core/platform"
	"github.com/SamuelChung2010/MineGo/core/settings"
	"github.com/SamuelChung2010/MineGo/core/task"
)

// ErrNotImplemented is retained for callers checking older Core implementations.
var ErrNotImplemented = errors.New("not implemented")

// CodeNotImplemented is the event.ErrorInfo code of a task that failed with
// ErrNotImplemented.
const CodeNotImplemented = "core.not-implemented"

const (
	// downloadRetries is how many extra rounds the download engine makes over
	// a file's sources: with only the official source, one network hiccup
	// must not fail a required file (review of task #2, PR #23).
	downloadRetries = 2
	// hashCacheFile, under Paths.Cache, keeps the download engine's
	// size+mtime → hash cache across starts, so unchanged files are not
	// hashed again on every launch (audit T26).
	hashCacheFile = "download-hashes.json"
	// Store filenames under Paths.Data.
	settingsFile  = "settings.json"
	instancesFile = "instances.json"
	accountsFile  = "accounts.json"
)

// New builds Core from deps.
//
// New creates no directories and starts no goroutines. It loads settings
// and the hash cache and retries interrupted version trash cleanup.
func New(deps Deps) (API, error) {
	s, err := newService(deps)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// service implements API. The bus, task manager, download engine and stores
// are set by newService and are safe for concurrent use. mu protects versions,
// gameRoot and pendingSettingsErr so SaveSettings can replace the version
// repository when GameRoot changes (PR #27 review).
type service struct {
	bus      event.Bus
	tasks    task.Manager
	activity rootActivity
	// downloads is the one engine every file goes through (install, Java
	// runtimes): its concurrency limits and hash cache are process-wide.
	downloads download.Engine
	// javas discovers local and MineGo-managed Java runtimes and installs
	// Mojang's official runtimes through downloads and client.
	javas      *java.DefaultManager
	javaSlot   chan struct{}
	installer  install.Installer
	providers  map[modloader.Kind]modloader.Provider
	instanceMu sync.Mutex
	settings   settings.Store
	instances  instance.Store
	accounts   *account.Manager
	platform   platform.Platform
	// rosettaMissing is Deps.RosettaMissing and may be nil.
	rosettaMissing func(context.Context) bool
	// commands builds launch commands from a resolved version, the platform
	// and the launch options. It is a pure function and touches no files.
	commands launch.Builder
	// runner starts game processes and streams their output as events on bus.
	runner launch.Runner
	// sessions remembers what the latest games printed (crash_session.go).
	sessions *gameSessions
	// launcherVersion is Deps.LauncherVersion, "0.0.0-dev" when empty.
	launcherVersion string
	// contents searches, lists and installs community content (task #51).
	contents *content.Service
	// packDownloads fetches modpack files into Paths.Cache: like content
	// installs, without the persistent hash cache.
	packDownloads download.Engine

	cacheDir string
	client   *http.Client
	mirror   netx.Mirror // BMCLAPI, behind the official source while it hangs
	clock    event.Clock

	// purge is purgeVersion; cleanup tracks the startup purge in the
	// background. Tests replace the one and wait for the other.
	purge   func(versions *os.Root, trash string) error
	cleanup sync.WaitGroup

	mu sync.RWMutex
	// versions fetches Mojang's version manifest with client and caches it
	// under Paths.Cache (meta/), so a restart or GameRoot change within the
	// manifest's TTL makes no request. Replaced when SaveSettings changes
	// GameRoot; installer stays a single instance reading through
	// dynamicVersionRepo so its per-root lock table is preserved.
	versions meta.Repository
	gameRoot string
	// pendingSettingsErr holds a settings.ErrCorrupt encountered during
	// newService so the first Settings() call can surface it to the caller
	// while Core continues with defaults.
	pendingSettingsErr error
}

func newService(deps Deps) (*service, error) {
	if err := deps.check(); err != nil {
		return nil, err
	}
	settingsStore, err := settings.NewFileStore(filepath.Join(deps.Paths.Data, settingsFile))
	if err != nil {
		return nil, fmt.Errorf("core: settings store: %w", err)
	}
	instanceStore, err := instance.NewFileStore(filepath.Join(deps.Paths.Data, instancesFile))
	if err != nil {
		return nil, fmt.Errorf("core: instance store: %w", err)
	}
	accountStore, err := account.NewFileStore(filepath.Join(deps.Paths.Data, accountsFile))
	if err != nil {
		return nil, fmt.Errorf("core: account store: %w", err)
	}
	cfg, pendingErr := settingsStore.Load()
	if pendingErr != nil && !errors.Is(pendingErr, settings.ErrCorrupt) {
		return nil, fmt.Errorf("core: load settings: %w", pendingErr)
	}

	// Modules that fetch (meta, java, the download engine) all use client.
	// It names MineGo with the app's version unless the settings name a
	// User-Agent (ADR 0009).
	version := cmp.Or(deps.LauncherVersion, "0.0.0-dev")
	client := deps.HTTP
	if client == nil {
		network := cfg.Network
		if network.UserAgent == "" {
			network.UserAgent = netx.UserAgent(version)
		}
		c, err := netx.NewClient(network, deps.Proxy)
		if err != nil {
			return nil, fmt.Errorf("core: HTTP client: %w", err)
		}
		client = c
	}
	clock := event.SystemClock{}
	// One memory of silent hosts for metadata and downloads alike: what the
	// version list learns about a hung mirror, the game files need not.
	failover := netx.NewFailover(clock.Now)
	observed := *client
	observed.Transport = failover.Transport(client.Transport)
	client = &observed
	mirror := failover.Mirror(netx.BMCLAPI)
	versions, err := meta.NewRepository(meta.RepoConfig{
		Root:     cfg.GameRoot,
		CacheDir: deps.Paths.Cache,
		HTTP:     client,
		Mirror:   mirror,
		Now:      clock.Now,
	})
	if err != nil {
		return nil, fmt.Errorf("core: version repository: %w", err)
	}
	downloads := download.New(client, download.Options{
		Retries:       downloadRetries,
		HashCachePath: filepath.Join(deps.Paths.Cache, hashCacheFile),
		Sources:       failover,
	})
	javaCache := filepath.Join(deps.Paths.Cache, "java")
	mojangJava, err := java.NewMojangProvider(java.MojangConfig{
		HTTP:      client,
		Downloads: downloads,
		Mirror:    mirror,
		CacheDir:  javaCache,
		Now:       clock.Now,
	})
	if err != nil {
		return nil, fmt.Errorf("core: Mojang Java provider: %w", err)
	}
	javas, err := java.NewManager(java.Config{
		Platform:   deps.Platform,
		ManagedDir: filepath.Join(deps.Paths.Data, "runtimes"),
		CacheDir:   javaCache,
		Providers:  []java.Provider{mojangJava},
	})
	if err != nil {
		return nil, fmt.Errorf("core: Java manager: %w", err)
	}
	// Community content goes through MCIM with client, whose User-Agent is the
	// one registered there (ADR 0009); icons are cached under Paths.Cache.
	// Content installs download into a fresh staging directory each time, so
	// they use their own engine without the persistent hash cache: its entries
	// would only name staging paths that are already deleted.
	contentDownloads := download.New(client, download.Options{Retries: downloadRetries})
	contents, err := content.New(content.Config{HTTP: client, Downloads: contentDownloads, CacheDir: deps.Paths.Cache})
	if err != nil {
		return nil, fmt.Errorf("core: content service: %w", err)
	}
	bus := event.NewBus(event.BusOptions{Clock: clock})
	sessions := &gameSessions{next: bus}
	svc := &service{
		contents:      contents,
		packDownloads: contentDownloads,
		bus:           bus,
		tasks:         versionTasks{task.NewManager(bus, task.Options{Clock: clock})},
		downloads:     downloads,
		providers: map[modloader.Kind]modloader.Provider{
			modloader.LegacyFabric: modloader.NewLegacyFabric(client, mirror),
			modloader.Fabric:       modloader.NewFabric(client, mirror),
			modloader.Quilt:        modloader.NewQuilt(client, mirror),
			modloader.Forge:        modloader.NewForge(client, mirror, downloads, deps.Platform),
			modloader.NeoForge:     modloader.NewNeoForge(client, mirror, downloads, deps.Platform),
			modloader.Cleanroom:    modloader.NewCleanroom(client, downloads, deps.Platform),
		},
		javas:              javas,
		javaSlot:           make(chan struct{}, 1),
		settings:           settingsStore,
		instances:          instanceStore,
		accounts:           account.NewManager(accountStore, deps.Secrets, client, deps.MicrosoftClientID, clock.Now),
		platform:           deps.Platform,
		rosettaMissing:     deps.RosettaMissing,
		commands:           launch.NewBuilder(),
		runner:             versionRunner{launch.NewRunner(sessions, launch.RunnerOptions{Clock: clock})},
		sessions:           sessions,
		launcherVersion:    version,
		cacheDir:           deps.Paths.Cache,
		client:             client,
		mirror:             mirror,
		purge:              purgeVersion,
		clock:              clock,
		versions:           versions,
		gameRoot:           cfg.GameRoot,
		pendingSettingsErr: pendingErr,
	}
	svc.installer = versionInstaller{install.New(dynamicVersionRepo{s: svc}, downloads, client, mirror), &svc.activity}
	if pendingErr == nil {
		svc.cleanupVersionTrash(cfg.GameRoot)
	}
	return svc, nil
}

// check reports what New cannot work without.
func (d Deps) check() error {
	if d.Platform.OS == "" || d.Platform.Arch == "" {
		return errors.New("core: Deps.Platform is not set")
	}
	for _, p := range []struct{ name, dir string }{
		{"Data", d.Paths.Data},
		{"Cache", d.Paths.Cache},
	} {
		if !filepath.IsAbs(p.dir) {
			return fmt.Errorf("core: Deps.Paths.%s must be an absolute directory, got %q", p.name, p.dir)
		}
	}
	return nil
}

func (s *service) Subscribe(opts event.SubscribeOptions) event.Subscription {
	return s.bus.Subscribe(opts)
}

func (s *service) Tasks() []task.Info { return s.tasks.Snapshot() }

func (s *service) Cancel(id task.ID) bool { return s.tasks.Cancel(id) }

func (s *service) versionRepo() meta.Repository {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.versions
}

func (s *service) Versions(ctx context.Context) (*VersionList, error) {
	s.mu.RLock()
	root, repo := s.gameRoot, s.versions
	s.mu.RUnlock()
	m, err := repo.Manifest(ctx)
	if err != nil {
		return nil, err
	}
	installed, err := repo.Installed(ctx)
	if err != nil {
		return nil, err
	}
	for i := range installed {
		// The same answer InstallContent acts on. A damaged profile only
		// leaves its own entry unidentified.
		if game, loader, err := content.Game(root, installed[i].ID); err == nil {
			installed[i].GameVersion, installed[i].Loader = game, string(loader)
		}
	}
	return &VersionList{
		LatestRelease:  m.Latest.Release,
		LatestSnapshot: m.Latest.Snapshot,
		Available:      m.Versions,
		Installed:      installed,
	}, nil
}

// repoContextKey binds an install task's context to the meta.Repository for
// its target GameRoot, so switching GameRoot while a task is queued on the
// shared installer lock cannot make it resolve metadata from another root.
type repoContextKey struct{}

// dynamicVersionRepo delegates every meta.Repository call to the repository
// bound to ctx (when set by Install), or otherwise to the service's current
// version repository. This lets install.Installer stay a single instance with
// one shared per-root lock table across GameRoot changes.
type dynamicVersionRepo struct {
	s *service
}

func (d dynamicVersionRepo) repoFor(ctx context.Context) meta.Repository {
	if r, ok := ctx.Value(repoContextKey{}).(meta.Repository); ok && r != nil {
		return r
	}
	return d.s.versionRepo()
}

func (d dynamicVersionRepo) Manifest(ctx context.Context) (*meta.VersionManifest, error) {
	return d.repoFor(ctx).Manifest(ctx)
}

func (d dynamicVersionRepo) Installed(ctx context.Context) ([]meta.InstalledVersion, error) {
	return d.repoFor(ctx).Installed(ctx)
}

func (d dynamicVersionRepo) Resolve(ctx context.Context, id string) (*meta.ClientJSON, error) {
	return d.repoFor(ctx).Resolve(ctx, id)
}

func (s *service) versionRepoForRoot(root string) (meta.Repository, error) {
	clean := root
	if clean != "" {
		clean = filepath.Clean(clean)
	}
	s.mu.RLock()
	if clean == s.gameRoot && s.versions != nil {
		repo := s.versions
		s.mu.RUnlock()
		return repo, nil
	}
	s.mu.RUnlock()
	return meta.NewRepository(meta.RepoConfig{
		Root:     clean,
		CacheDir: s.cacheDir,
		HTTP:     s.client,
		Mirror:   s.mirror,
		Now:      s.clock.Now,
	})
}

func (s *service) Instances(ctx context.Context) ([]instance.Instance, error) {
	return s.instances.List(ctx)
}

func (s *service) SaveInstance(ctx context.Context, in instance.Instance) error {
	s.instanceMu.Lock()
	defer s.instanceMu.Unlock()
	return s.instances.Save(ctx, in)
}

func (s *service) JavaRuntimes(ctx context.Context) ([]java.Runtime, error) {
	return s.javas.Discover(ctx)
}

func (s *service) Settings() (settings.Settings, error) {
	s.mu.Lock()
	pending := s.pendingSettingsErr
	s.pendingSettingsErr = nil
	s.mu.Unlock()

	cfg, err := s.settings.Load()
	if err != nil {
		return cfg, err
	}
	return cfg, pending
}

func (s *service) SaveSettings(cfg settings.Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.settings.Save(cfg); err != nil {
		return err
	}
	s.pendingSettingsErr = nil

	newRoot := cfg.GameRoot
	if newRoot != "" {
		newRoot = filepath.Clean(newRoot)
	}
	if newRoot != s.gameRoot {
		repo, err := meta.NewRepository(meta.RepoConfig{
			Root:     newRoot,
			CacheDir: s.cacheDir,
			HTTP:     s.client,
			Mirror:   s.mirror,
			Now:      s.clock.Now,
		})
		if err != nil {
			return fmt.Errorf("core: version repository: %w", err)
		}
		s.versions = repo
		s.gameRoot = newRoot
	}
	return nil
}

func (s *service) LoaderVersions(ctx context.Context, kind modloader.Kind, game string) ([]modloader.Version, error) {
	p := s.providers[kind]
	if p == nil {
		return nil, fmt.Errorf("core: unavailable loader %q", kind)
	}
	return p.Versions(ctx, game)
}

func (s *service) InstallGame(req InstallRequest) task.ID {
	name := "安装 Minecraft " + req.GameVersion
	if req.Loader != modloader.Vanilla {
		name += " " + req.Loader.Name() + " " + req.LoaderVersion
	}
	return s.tasks.Start(name, func(h task.Handle) error { return s.installGame(h, req) })
}

// Community content (task #51, package content).

func (s *service) Worlds(ctx context.Context, instanceID string) ([]string, error) {
	_, _, dir, err := s.instanceDir(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	return content.Worlds(dir)
}

func (s *service) InstalledContent(ctx context.Context, id string, t content.ProjectType, world string) ([]content.LocalFile, error) {
	root, _, dir, err := s.instanceDir(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.contents.InstalledContent(ctx, root, dir, t, world)
}

func (s *service) SetContentEnabled(ctx context.Context, id string, t content.ProjectType, world, name string, enabled bool) error {
	root, _, dir, err := s.instanceDir(ctx, id)
	if err != nil {
		return err
	}
	return s.contents.SetContentEnabled(ctx, root, dir, t, world, name, enabled)
}

func (s *service) DeleteContent(ctx context.Context, id string, t content.ProjectType, world, name string) error {
	root, _, dir, err := s.instanceDir(ctx, id)
	if err != nil {
		return err
	}
	return s.contents.DeleteContent(ctx, root, dir, t, world, name)
}

func (s *service) ContentDirectory(ctx context.Context, id string, t content.ProjectType, world string) (string, error) {
	root, _, dir, err := s.instanceDir(ctx, id)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	path, err := content.LocalDirectory(root, dir, t, world)
	if err != nil {
		return "", fmt.Errorf("core: content directory for %q: %w", id, err)
	}
	return path, nil
}

func (s *service) SearchContent(ctx context.Context, q content.Query) (*content.SearchResult, error) {
	return s.contents.Search(ctx, q)
}

func (s *service) ContentCategories(_ context.Context, t content.ProjectType) ([]content.Category, error) {
	if !slices.Contains(content.ProjectTypes(), t) {
		return nil, fmt.Errorf("core: unknown project type %q", t)
	}
	return content.Categories(t), nil
}

func (s *service) ContentFiles(ctx context.Context, source content.Source, t content.ProjectType, projectID, gameVersion string, loader modloader.Kind) ([]content.File, error) {
	return s.contents.Files(ctx, source, t, projectID, gameVersion, loader)
}

func (s *service) Image(ctx context.Context, url string) ([]byte, error) {
	return s.contents.Image(ctx, url)
}

func (s *service) InstallContent(req ContentRequest) task.ID {
	return s.tasks.Start("安装 "+cmp.Or(req.File.DisplayName, req.File.FileName), func(h task.Handle) error {
		root, in, dir, err := s.instanceDir(h.Context(), req.InstanceID)
		if err != nil {
			return err
		}
		if err := s.activity.install(h, root, in.VersionID); err != nil {
			return err
		}
		gameVersion, loader, err := content.Game(root, in.VersionID)
		if err != nil {
			return fmt.Errorf("core: instance %q: %w", req.InstanceID, err)
		}
		return s.contents.Install(h, content.InstallRequest{
			GameDir: dir, GameVersion: gameVersion, Loader: loader,
			Type: req.Type, File: req.File, World: req.World, WithDependencies: req.WithDependencies,
		})
	})
}

// instanceDir loads an instance (an installed version without a profile
// counts as one, as in Launch) and its game directory under the game root.
func (s *service) instanceDir(ctx context.Context, id string) (root string, in instance.Instance, dir string, err error) {
	cfg, err := s.Settings()
	if err != nil {
		return "", in, "", fmt.Errorf("core: settings: %w", err)
	}
	in, err = s.instances.Get(ctx, id)
	if errors.Is(err, instance.ErrNotFound) {
		if err := versionInstalled(cfg.GameRoot, id); err != nil {
			return "", in, "", fmt.Errorf("core: instance %q: %w", id, err)
		}
		in = instance.Instance{ID: id, Name: id, VersionID: id}
	} else if err != nil {
		return "", in, "", fmt.Errorf("core: load instance %q: %w", id, err)
	}
	dir, err = instance.GameDir(cfg.GameRoot, in)
	if err != nil {
		return "", in, "", fmt.Errorf("core: game directory for %q: %w", id, err)
	}
	return cfg.GameRoot, in, dir, nil
}

// versionInstalled checks that an installed version without a saved instance
// profile actually exists on disk under <gameRoot>/versions/<id>/<id>.json.
func versionInstalled(gameRoot, id string) error {
	verDir, err := instance.VersionDir(gameRoot, id)
	if err != nil {
		return err
	}
	info, err := os.Stat(filepath.Join(verDir, id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return instance.ErrNotFound
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return instance.ErrNotFound
	}
	return nil
}

func (s *service) InstallModpack(req ModpackRequest) task.ID {
	label := cmp.Or(req.InstanceName, strings.TrimSuffix(filepath.Base(req.Path), filepath.Ext(req.Path)), req.ProjectID)
	return s.tasks.Start("安装整合包 "+label, func(h task.Handle) error { return s.installModpack(h, req) })
}

// modpackMarker, in a modpack's version directory, holds the SHA-1 of the
// pack file while its install is unfinished: from when the directory is
// reserved until the instance is saved. Installing the same file again
// after a cancel or a failure resumes in that directory.
const modpackMarker = ".minego-modpack"

// installModpack installs a modpack (package modpack says how): a local
// file, or one it first downloads from a content source.
func (s *service) installModpack(h task.Handle, req ModpackRequest) error {
	ctx := h.Context()
	cfg, err := s.Settings()
	if err != nil {
		return fmt.Errorf("core: modpack settings: %w", err)
	}
	path := req.Path
	if path == "" {
		if path, err = s.fetchModpack(h, req); err != nil {
			return err
		}
	}
	h.SetStage("modpack-read")
	pack, err := modpack.Open(path)
	if err != nil {
		return err
	}
	digest, err := fsutil.HashFile(ctx, path)
	if err != nil {
		return fmt.Errorf("core: hash modpack: %w", err)
	}
	// installVersion checks too, but only after the pack's own files.
	if err := s.checkInstallRosetta(ctx, cfg, pack.GameVersion, pack.Loader); err != nil {
		return err
	}
	if len(pack.CurseForgeFiles) > 0 {
		h.SetStage("modpack-resolve")
		files, err := modpack.CurseForgeAPI{HTTP: s.client, Base: content.CurseForgeMCIMAPI}.Resolve(ctx, pack.CurseForgeFiles)
		if err != nil {
			return err
		}
		pack.Files = append(pack.Files, files...)
	}
	name := cmp.Or(req.InstanceName, pack.Name, "modpack")
	if err := s.activity.install(h, cfg.GameRoot, ""); err != nil {
		return err
	}
	id, dir, release, err := s.reserveModpack(ctx, cfg.GameRoot, name, pack, digest.SHA1)
	if err != nil {
		return err
	}
	defer release()
	// The pack must not replace the installer's own files in its directory.
	reserved := []string{".incomplete", modpackMarker, modpack.LockFile, id + ".json", id + ".jar"}

	h.SetStage("modpack-files")
	files := make([]download.File, 0, len(pack.Files))
	for _, f := range pack.Files {
		first, _, _ := strings.Cut(f.Path, "/")
		for _, r := range reserved {
			if strings.EqualFold(first, r) {
				return fmt.Errorf("%w: %q is the installer's own file", modpack.ErrUnsafePath, f.Path)
			}
		}
		target, err := modpack.Target(cfg.GameRoot, "versions/"+id+"/"+f.Path)
		if err != nil {
			return err
		}
		files = append(files, download.File{Path: target, URLs: contentURLs(f.URLs), Size: f.Size, Hash: download.Hash{SHA1: f.SHA1, SHA512: f.SHA512}, Required: true})
	}
	if len(files) > 0 {
		if _, err := s.downloads.Fetch(ctx, files, s.nextBatch(h)); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("core: download modpack files: %w", err)
		}
	}
	h.SetStage("modpack-overrides")
	if _, err := modpack.Target(cfg.GameRoot, "versions/"+id); err != nil {
		return err
	}
	if _, err := modpack.ExtractOverrides(ctx, path, dir, pack.Overrides, reserved); err != nil {
		return err
	}
	if err := s.installVersion(s.nextBatch(h), cfg, pack.GameVersion, pack.Loader, pack.LoaderVersion, id); err != nil {
		return err
	}
	if err := s.saveModpackInstance(ctx, id, name); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, modpackMarker)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("core: finish modpack: %w", err)
	}
	if req.Path == "" {
		// The downloaded pack was kept only to resume an unfinished install.
		_ = os.Remove(path)
	}
	return nil
}

func (s *service) saveModpackInstance(ctx context.Context, id, name string) error {
	s.instanceMu.Lock()
	defer s.instanceMu.Unlock()
	if _, err := s.instances.Get(ctx, id); err == nil {
		return nil
	} else if !errors.Is(err, instance.ErrNotFound) {
		return err
	}
	return s.instances.Save(ctx, instance.Instance{ID: id, Name: name, VersionID: id, Isolated: true})
}

// contentURLs adds MCIM's mirror of each community-content download to the
// official one, which comes first (netx.MCIM).
func contentURLs(urls []string) []string {
	var out []string
	for _, u := range urls {
		for _, c := range netx.MCIM.Candidates(u) {
			if !slices.Contains(out, c) {
				out = append(out, c)
			}
		}
	}
	return out
}

// fetchModpack downloads the modpack file req names from its content
// source into Paths.Cache/modpacks/, verified by its size and hashes, and
// returns its path. The file stays there until the install succeeds, so
// installing it again after a failure resumes without downloading it again.
func (s *service) fetchModpack(h task.Handle, req ModpackRequest) (string, error) {
	ctx := h.Context()
	h.SetStage("modpack-download")
	if req.ProjectID == "" || req.FileID == "" {
		return "", errors.New("core: a modpack request needs a Path, or a Source, ProjectID and FileID")
	}
	list, err := s.contents.Files(ctx, req.Source, content.Modpack, req.ProjectID, "", modloader.Vanilla)
	if err != nil {
		return "", fmt.Errorf("core: modpack files: %w", err)
	}
	i := slices.IndexFunc(list, func(f content.File) bool { return f.ID == req.FileID })
	if i < 0 {
		return "", fmt.Errorf("core: modpack file %s/%s not found", req.ProjectID, req.FileID)
	}
	f := list[i]
	if f.URL == "" {
		return "", fmt.Errorf("core: the author of %s does not allow third-party downloads", cmp.Or(f.FileName, f.ID))
	}
	if f.SHA1 == "" && f.SHA512 == "" {
		return "", fmt.Errorf("core: modpack file %s has no hash", f.ID)
	}
	if strings.Contains(f.FileName, "/") {
		return "", fmt.Errorf("%w: %q", modpack.ErrUnsafePath, f.FileName)
	}
	dir := filepath.Join(s.cacheDir, "modpacks")
	target, err := modpack.Target(dir, modpack.VersionName(string(req.Source)+"-"+req.FileID)+"/"+f.FileName)
	if err != nil {
		return "", err
	}
	file := download.File{Path: target, URLs: contentURLs([]string{f.URL}), Size: f.Size, Hash: download.Hash{SHA1: f.SHA1, SHA512: f.SHA512}, Required: true}
	if _, err := s.packDownloads.Fetch(ctx, []download.File{file}, h); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("core: download modpack: %w", err)
	}
	return target, nil
}

// claimModpackDir decides whether dir, an existing directory checked by
// the caller, can hold the install of the pack file with digest, and if so
// takes its install lock. It returns a nil release when dir belongs to
// something else (a version, another pack, a file in its place), so the
// caller tries the next name; it touches nothing in such a directory.
//
//   - An empty directory, or one holding only the lock file, is free (or
//     being set up by another install): it is claimed under the lock, the
//     marker written before anything else, so other installers see its
//     owner as soon as the directory holds anything more. While another
//     install holds its lock, claiming fails as busy.
//   - A directory whose marker holds digest is an unfinished install of the
//     same file: it is resumed under the lock, or fails as busy.
func claimModpackDir(id, dir, digest string) (string, string, func(), error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return "", "", nil, err
	}
	if !info.IsDir() {
		return "", "", nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", "", nil, err
	}
	free := len(entries) == 0 || len(entries) == 1 && entries[0].Name() == modpack.LockFile
	readMarker := func() (string, error) {
		return modpack.ReadMarker(dir, modpackMarker, int64(len(digest)+1))
	}
	if !free {
		marker, err := readMarker()
		if err != nil || marker != digest {
			return "", "", nil, err
		}
	}
	release, ok, err := modpack.LockDir(dir)
	if err != nil {
		return "", "", nil, err
	}
	if !ok && free {
		return "", "", nil, fmt.Errorf("core: %q is being set up by another modpack install; try again when it ends", id)
	}
	if !ok {
		return "", "", nil, fmt.Errorf("core: modpack %q is already being installed", id)
	}
	marker, err := readMarker()
	switch {
	case err != nil:
		release()
		return "", "", nil, err
	case marker == digest:
		return id, dir, release, nil
	case marker == "" && free:
		// The marker first: from now on the directory names its owner.
		if err := fsutil.WriteFileAtomic(filepath.Join(dir, modpackMarker), []byte(digest), 0o644); err != nil {
			release()
			return "", "", nil, err
		}
		if err := fsutil.WriteFileAtomic(filepath.Join(dir, ".incomplete"), nil, 0o644); err != nil {
			release()
			return "", "", nil, err
		}
		return id, dir, release, nil
	}
	release()
	return "", "", nil, nil
}

// reserveModpack picks the version ID and directory of a pack and takes
// the directory's install lock (modpack.LockDir), held until release is
// called, so one install at a time writes there, across services and
// processes. The ID is modpack.VersionName(name), with a "-2", "-3"…
// suffix while it is taken: by an existing version directory, an instance,
// or the pack's own game or loader version, compared without case as
// Windows and macOS compare names. An existing directory whose
// modpackMarker holds digest is an unfinished install of the same file and
// is reused; while another install holds its lock, reserveModpack fails.
// An empty directory is claimed (see claimModpackDir) and gets the marker
// and an ".incomplete" marker, so it lists as incomplete until the install
// succeeds; a directory that belongs to anything else is left untouched. Every directory from the
// game root down, and the marker itself, is checked not to be a link
// before anything is read or written.
func (s *service) reserveModpack(ctx context.Context, root, name string, pack *modpack.Pack, digest string) (string, string, func(), error) {
	s.instanceMu.Lock()
	defer s.instanceMu.Unlock()
	list, err := s.instances.List(ctx)
	if err != nil {
		return "", "", nil, err
	}
	used := map[string]bool{
		strings.ToLower(pack.GameVersion): true,
		strings.ToLower(modloader.VersionID(pack.GameVersion, modloader.Version{Loader: pack.Loader, Version: pack.LoaderVersion})): true,
	}
	for _, in := range list {
		used[strings.ToLower(in.ID)], used[strings.ToLower(in.VersionID)] = true, true
	}
	versions, err := modpack.Target(root, "versions")
	if err != nil {
		return "", "", nil, err
	}
	if err := os.MkdirAll(versions, 0o755); err != nil {
		return "", "", nil, fmt.Errorf("core: create versions directory: %w", err)
	}
	base := modpack.VersionName(name)
	for n := 1; n < 1000; n++ {
		id := base
		if n > 1 {
			id = fmt.Sprintf("%s-%d", base, n)
		}
		if used[strings.ToLower(id)] {
			continue
		}
		if _, err := instance.VersionDir(root, id); err != nil {
			return "", "", nil, err
		}
		dir, err := modpack.Target(root, "versions/"+id)
		if err != nil {
			return "", "", nil, err
		}
		if err := os.Mkdir(dir, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
			return "", "", nil, fmt.Errorf("core: create modpack version: %w", err)
		}
		if _, err := modpack.Target(root, "versions/"+id); err != nil {
			return "", "", nil, err
		}
		id, dir, release, err := claimModpackDir(id, dir, digest)
		if err != nil || release != nil {
			return id, dir, release, err
		}
	}
	return "", "", nil, fmt.Errorf("core: no free version name for modpack %q", name)
}

// notImplementedError is the error of an API method whose module is not
// wired yet. It names the method and what it waits for.
type notImplementedError struct {
	method, needs string
}

func (e *notImplementedError) Error() string {
	return fmt.Sprintf("core: %s is not implemented yet: it needs %s", e.method, e.needs)
}

func (e *notImplementedError) Unwrap() error { return ErrNotImplemented }

// ErrorCode gives a failed task its ErrorInfo code (see task.NewManager).
func (e *notImplementedError) ErrorCode() string { return CodeNotImplemented }
