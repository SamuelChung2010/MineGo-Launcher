// Package core is MineGo Core's front door: the one API that front ends (the
// MyGo GUI in internal/gui, the headless CLI in cmd/minego-cli, tests) use.
//
// Rules for everything under core/ (docs/ARCHITECTURE.md, ADR 0002):
//
//   - No import of github.com/egoist/mygo or of internal/gui. CI checks it
//     (go run ./tools/devflow archcheck).
//   - No package-level mutable state: dependencies (HTTP client, platform,
//     paths, event bus, clock) are injected through Deps.
//   - Long work runs as tasks (package task) and is observed through events
//     (package event); API methods that start work return a task ID at once.
//   - Front ends never touch files, processes or the network for game work:
//     they call API and render events.
//
// The API below is the first version of the GUI/Core seam. It is a shared
// contract: change it only through a task the coordinator approved, and keep
// every fake that implements it (the GUI's test double) compiling with it.
//
// Owner: shared contract. Implementation (wiring of the services): task
// "core: facade wiring and CLI".
package core

import (
	"context"
	"image"
	"net/http"

	"github.com/SamuelChung2010/MineGo/core/account"
	"github.com/SamuelChung2010/MineGo/core/content"
	"github.com/SamuelChung2010/MineGo/core/crash"
	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/instance"
	"github.com/SamuelChung2010/MineGo/core/java"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/modloader"
	"github.com/SamuelChung2010/MineGo/core/netx"
	"github.com/SamuelChung2010/MineGo/core/platform"
	"github.com/SamuelChung2010/MineGo/core/settings"
	"github.com/SamuelChung2010/MineGo/core/task"
)

// MicrosoftSignedIn precedes TaskFinished on successful login. Message holds
// the saved public account ID and TaskID identifies the initiating login.
const MicrosoftSignedIn event.Kind = "account.microsoft-signed-in"

// API is what a front end can ask of Core. Methods are safe for concurrent
// use and never block on long work: Install, InstallGame, InstallContent,
// InstallModpack and Launch start tasks.
type API interface {
	// Subscribe streams Core's events (see package event).
	Subscribe(opts event.SubscribeOptions) event.Subscription
	// Tasks returns the running and recently ended tasks.
	Tasks() []task.Info
	// Cancel cancels a task and its children.
	Cancel(id task.ID) bool

	// Versions lists installable versions (manifest) and installed ones.
	Versions(ctx context.Context) (*VersionList, error)
	// Install starts installing a version (and its Java runtime). It is the
	// vanilla shorthand of InstallGame, except that it creates no instance.
	Install(versionID string) task.ID
	// DeleteVersion removes only versions/<versionID> and the instance and
	// launcher profile records for it. Isolated saves in that directory are lost.
	DeleteVersion(versionID string) task.ID
	// LoaderVersions lists the builds of a mod loader for gameVersion,
	// newest first. It is empty, with no error, when the loader does not
	// support gameVersion; loader must be one of modloader.Kinds().
	LoaderVersions(ctx context.Context, loader modloader.Kind, gameVersion string) ([]modloader.Version, error)
	// InstallGame starts installing a game version with an optional mod
	// loader, then makes sure an instance of it exists (see InstallRequest).
	InstallGame(req InstallRequest) task.ID
	// Accounts lists local identities without returning any secret.
	Accounts(context.Context) ([]account.Account, error)
	// BindOffline links a name to a verified Microsoft profile. Existing owners cannot be replaced.
	BindOffline(ctx context.Context, name, owner string) error
	// RemoveOffline releases a binding while its original owner is verified.
	RemoveOffline(ctx context.Context, name, owner string) error
	// LoginMicrosoft starts a cancellable task. Only show receives the user code.
	LoginMicrosoft(show func(account.DeviceCode)) task.ID
	// RemoveAccount removes a Microsoft profile and its local credentials.
	RemoveAccount(context.Context, string) error
	// SkinProfile reads the active skin and owned capes.
	SkinProfile(context.Context, string) (account.SkinProfile, error)
	// SkinAvatar renders an official texture as a player avatar.
	SkinAvatar(context.Context, string) (*image.RGBA, error)
	// UploadSkin validates and uploads a local classic or slim PNG.
	UploadSkin(context.Context, string, string, string) error
	// ResetSkin restores the default skin.
	ResetSkin(context.Context, string) error
	// SetCape selects an owned cape or hides it when capeID is empty.
	SetCape(context.Context, string, string) error

	// Launch starts an instance: ensure Java, verify files, start the game.
	Launch(instanceID string) task.ID
	// CrashReport explains how a game session ended. sessionID is the TaskID
	// of its game.* events. Core remembers only the latest sessions.
	CrashReport(ctx context.Context, sessionID string) (crash.Report, error)
	// ExportCrashReport writes the session's log, the crash reports it
	// produced and basic facts about the system to a zip at path, without
	// credentials or personal paths. It replaces a file at path, so let the
	// user choose it in a save dialog. Nothing is uploaded.
	ExportCrashReport(ctx context.Context, sessionID, path string) error

	Instances(ctx context.Context) ([]instance.Instance, error)
	SaveInstance(ctx context.Context, in instance.Instance) error
	// Worlds lists an instance's saves, the directory names under its game
	// directory's saves/, most recently played first. A data pack is
	// installed into one of them.
	Worlds(ctx context.Context, instanceID string) ([]string, error)
	// InstalledContent lists mods, shaders, resource packs or data packs.
	// Data packs require a save name from Worlds for all three operations.
	InstalledContent(ctx context.Context, instanceID string, t content.ProjectType, world string) ([]content.LocalFile, error)
	// SetContentEnabled adds or removes .disabled without replacing a sibling.
	SetContentEnabled(ctx context.Context, instanceID string, t content.ProjectType, world, fileName string, enabled bool) error
	// DeleteContent removes one entry by its current single-component name.
	DeleteContent(ctx context.Context, instanceID string, t content.ProjectType, world, fileName string) error
	// ContentDirectory returns the checked directory for enabled content.
	// Call it to open the folder: it creates missing content directories.
	// A data pack requires an existing world, which is never created here.
	ContentDirectory(ctx context.Context, instanceID string, t content.ProjectType, world string) (string, error)

	JavaRuntimes(ctx context.Context) ([]java.Runtime, error)

	Settings() (settings.Settings, error)
	SaveSettings(s settings.Settings) error

	// SearchContent searches mods, modpacks, data packs, resource packs,
	// shaders and maps. AllSources queries only CurseForge for maps.
	// If one platform answers and another fails, SearchResult.Failed
	// names the failed platform.
	SearchContent(ctx context.Context, q content.Query) (*content.SearchResult, error)
	// ContentCategories lists the categories a search of project type t can
	// filter by: each top-level category followed by its children, in the
	// order front ends show them.
	ContentCategories(ctx context.Context, t content.ProjectType) ([]content.Category, error)
	// ContentFiles lists the files of a project, newest first. t is the
	// project's type, as its content.Project gives it: it decides which
	// filters apply. An empty gameVersion and modloader.Vanilla mean any.
	ContentFiles(ctx context.Context, source content.Source, t content.ProjectType, projectID, gameVersion string, loader modloader.Kind) ([]content.File, error)
	// Image returns the bytes of an image such as a project icon. Core
	// fetches it with its own HTTP client, keeps it in a disk cache under
	// Paths.Cache and caps its size: front ends never use the network.
	Image(ctx context.Context, url string) ([]byte, error)
	// InstallContent starts installing a file into an instance. Maps become
	// new saves (see ContentRequest).
	InstallContent(req ContentRequest) task.ID
	// InstallModpack starts installing a modpack as a new instance (see
	// ModpackRequest).
	InstallModpack(req ModpackRequest) task.ID
}

// InstallRequest is what InstallGame installs.
//
// The version is installed under modloader.VersionID(GameVersion, ...) (the
// game version itself for vanilla). When the install succeeds, InstallGame
// keeps an instance that already uses that version; otherwise it creates an
// isolated one with the version ID as its ID (with a "-2", "-3"… suffix when
// that ID is taken) and InstanceName as its name. Isolated instances of one
// version share its game directory, versions/<version ID>/.
type InstallRequest struct {
	// GameVersion is the vanilla version, e.g. "1.20.1".
	GameVersion string `json:"gameVersion"`
	// Loader is the mod loader to add; modloader.Vanilla installs the game
	// alone.
	Loader modloader.Kind `json:"loader,omitempty"`
	// LoaderVersion is a modloader.Version.Version from LoaderVersions;
	// empty for vanilla.
	LoaderVersion string `json:"loaderVersion,omitempty"`
	// InstanceName names a new instance; empty means the version ID.
	InstanceName string `json:"instanceName,omitempty"`
}

// ContentRequest is what InstallContent installs. The file is verified (size
// and every hash it has). Maps are extracted to a fresh folder under saves/
// without installing dependencies. Other files already present by name
// are skipped.
type ContentRequest struct {
	// InstanceID is the instance whose game directory receives the file.
	InstanceID string `json:"instanceId"`
	// Type picks the directory: mods/, resourcepacks/, shaderpacks/, or
	// saves/<World>/datapacks/ for a data pack. Modpacks go through
	// InstallModpack instead.
	Type content.ProjectType `json:"type"`
	// File is the file to install, as ContentFiles gives it.
	File content.File `json:"file"`
	// World is the save (from Worlds) that receives a data pack; empty for
	// other types.
	World string `json:"world,omitempty"`
	// WithDependencies also installs the file's required dependencies: for
	// each, the newest release file that matches the instance's game
	// version and loader.
	WithDependencies bool `json:"withDependencies,omitempty"`
}

// ModpackRequest is what InstallModpack installs: a Modrinth .mrpack or a
// CurseForge modpack, as a new isolated instance with the game version and
// loader the pack names.
type ModpackRequest struct {
	// Source, ProjectID and FileID name the modpack file to download, as
	// ContentFiles gives them.
	Source    content.Source `json:"source,omitempty"`
	ProjectID string         `json:"projectId,omitempty"`
	FileID    string         `json:"fileId,omitempty"`
	// Path, when set, is a local .mrpack or CurseForge modpack zip to
	// install instead; Source, ProjectID and FileID are then ignored.
	Path string `json:"path,omitempty"`
	// InstanceName names the new instance; empty means the modpack's name.
	InstanceName string `json:"instanceName,omitempty"`
}

// VersionList is what the version page shows.
type VersionList struct {
	LatestRelease  string                  `json:"latestRelease"`
	LatestSnapshot string                  `json:"latestSnapshot"`
	Available      []meta.ManifestVersion  `json:"available"`
	Installed      []meta.InstalledVersion `json:"installed"`
}

// Paths are the directories Core works in. All are absolute.
type Paths struct {
	// Data holds MineGo's own files: settings, instances, accounts (without
	// secrets), managed Java runtimes.
	Data string
	// Cache holds re-downloadable data: manifests, the hash cache.
	Cache string
}

// Deps are Core's injected dependencies.
type Deps struct {
	// MicrosoftClientID identifies the launcher's public OAuth application.
	MicrosoftClientID string
	// Secrets stores verified sessions in the OS credential store.
	Secrets  account.SecretStore
	Platform platform.Platform
	// RosettaMissing reports that an Apple silicon Mac cannot run Intel
	// programs (apps pass platform.RosettaMissing). Core asks before
	// installing or starting what needs an Intel Java; nil never objects.
	RosettaMissing func(context.Context) bool
	Paths          Paths
	// HTTP, when nil, is built from the settings' netx.Config and Proxy.
	HTTP *http.Client
	// Proxy resolves the system proxy (the app passes MyGo's netproxy.Proxy
	// through internal/mygoadapter); nil falls back to the environment.
	Proxy netx.ProxyFunc
	// LauncherVersion is the app's version, such as "0.1.0-alpha.1"; empty
	// means "0.0.0-dev". It names MineGo to servers in the default
	// User-Agent, netx.UserAgent ("MineGo/<version>", registered with MCIM,
	// ADR 0009), used unless the settings name another, and fills the
	// game's ${launcher_version}.
	LauncherVersion string
}
