// Package modloader defines how MineGo installs a mod loader (Fabric, Quilt,
// Forge, NeoForge) on top of a vanilla version.
//
// A Provider plans; it does not install. It never downloads or verifies the
// vanilla game: the evaluated library checked vanilla three times for one
// loader install (audit T26). It turns a game version and a loader version
// into a Result: the version JSON that inherits from vanilla, the extra files
// it needs, and the steps to run afterwards (Forge and NeoForge processors).
// Core's install pipeline then works in one task:
//
//  1. install vanilla GameVersion (core/install), once;
//  2. ask the Provider for its Result;
//  3. create versions/<VersionID>/ and an ".incomplete" marker in it,
//     before anything else is written there;
//  4. write Result.VersionJSON to versions/<VersionID>/<VersionID>.json;
//  5. download Result.Files and the merged version's libraries through the
//     one download engine (core/download), with progress;
//  6. run Result.Processors in order with the Java runtime core/java chose
//     for GameVersion;
//  7. remove the marker, now that every file is present and every
//     processor has succeeded;
//  8. create an instance for VersionID.
//
// A failed or cancelled install keeps the marker, so core/meta lists the
// version as incomplete (meta.InstalledVersion.Complete is false) until an
// install of it succeeds. The pipeline may write the version JSON last
// instead, just before removing the marker, as core/install does for
// vanilla; either way the marker comes first and goes last.
//
// Providers get their HTTP client, mirror (netx.Mirror) and download engine
// injected when they are built, like every Core module.
//
// Owner of the contract: task #49 (shared contract, AGENTS.md §5).
// Implementations: #13 (Fabric, Quilt and the pipeline), #50 (Forge, NeoForge).
package modloader

import (
	"context"
	"strings"
	"time"

	"github.com/SamuelChung2010/MineGo/core/download"
)

// Kind names a mod loader. The zero value is plain vanilla.
type Kind string

// The loaders MineGo knows.
const (
	Vanilla      Kind = ""
	LegacyFabric Kind = "legacy-fabric"
	Fabric       Kind = "fabric"
	Quilt        Kind = "quilt"
	Forge        Kind = "forge"
	NeoForge     Kind = "neoforge"
	Cleanroom    Kind = "cleanroom"
)

// Kinds returns the loaders MineGo installs, in the order front ends show
// them. Vanilla is not among them.
func Kinds() []Kind { return []Kind{Fabric, Quilt, Forge, NeoForge, LegacyFabric, Cleanroom} }

// Name is the loader's display name: "原版" for Vanilla, the kind itself for
// a loader MineGo does not know.
func (k Kind) Name() string {
	switch k {
	case Vanilla:
		return "原版"
	case LegacyFabric:
		return "Legacy Fabric"
	case Fabric:
		return "Fabric"
	case Quilt:
		return "Quilt"
	case Forge:
		return "Forge"
	case Cleanroom:
		return "Cleanroom"
	case NeoForge:
		return "NeoForge"
	}
	return string(k)
}

// Version is one build of a loader for one game version.
type Version struct {
	Loader Kind `json:"loader"`
	// GameVersion is the vanilla version the build runs on, e.g. "1.20.1".
	GameVersion string `json:"gameVersion"`
	// Version is the loader's own version without the game version, e.g.
	// "0.16.10" (Fabric), "47.3.0" (Forge for 1.20.1), "21.1.77" (NeoForge).
	Version string `json:"version"`
	// Stable is false for beta and other pre-release builds.
	Stable bool `json:"stable"`
	// Recommended marks the build the loader recommends for GameVersion
	// (Forge's promoted "recommended" build); at most one per game version.
	Recommended bool `json:"recommended,omitempty"`
	// Released is when the build was published; zero when unknown.
	Released time.Time `json:"released,omitzero"`
}

// VersionID is the ID a loader build is installed under: the game version,
// the loader and the loader's version joined by "-", e.g.
// "1.20.1-fabric-0.16.10" or "1.20.1-forge-47.3.0"; the game version itself
// for Vanilla. A loader version that starts with the game version and "-"
// (as Forge's Maven versions do: "1.20.1-47.3.0") does not repeat it.
//
// VersionID returns "" when game is empty, or when a loader other than
// Vanilla has no version, so a broken request never names the vanilla
// version's directory. It does not check that the result is a valid
// directory name: instance.VersionDir does that before anything is written.
func VersionID(game string, v Version) string {
	if game == "" {
		return ""
	}
	if v.Loader == Vanilla {
		return game
	}
	ver := strings.TrimPrefix(v.Version, game+"-")
	if ver == "" {
		return ""
	}
	return game + "-" + string(v.Loader) + "-" + ver
}

// Provider is one loader's source of versions and install plans. It is safe
// for concurrent use.
type Provider interface {
	// Kind is the loader this provider installs.
	Kind() Kind
	// Versions lists the loader's builds for gameVersion, newest first
	// (natural version order, reuse item A11). A game version the loader
	// does not support gives an empty list and a nil error; errors are for
	// failures such as the network or malformed metadata.
	Versions(ctx context.Context, gameVersion string) ([]Version, error)
	// Plan prepares installing req.LoaderVersion on req.GameVersion. It may
	// download into req.TempDir (an installer jar), extract what an
	// installer carries for its processors into TempDir (Forge's
	// /data/client.lzma, which {BINPATCH} names), and unpack the libraries
	// an installer carries into <Root>/libraries (Forge's maven/ entries).
	// Every path taken from an installer is checked to stay inside the
	// directory it is extracted to. Plan writes nothing else and never
	// fetches vanilla files.
	Plan(ctx context.Context, req PlanRequest) (*Result, error)
}

// PlanRequest names the loader build to install and where.
type PlanRequest struct {
	// Root is the absolute game root (".minecraft") with versions/ and
	// libraries/.
	Root string
	// GameVersion is the vanilla version; the pipeline installs it first.
	GameVersion string
	// LoaderVersion is Version.Version of the build to install.
	LoaderVersion string
	// VersionID is the ID to install under, normally
	// VersionID(GameVersion, Version{...}). Result.VersionJSON carries it as
	// "id".
	VersionID string
	// TempDir is an empty directory for this install only. What Plan puts
	// there lasts until the Processors have run: the pipeline removes it
	// when the task ends, however it ends.
	TempDir string
}

// Result is a loader's install plan; the package comment says how the
// pipeline carries it out.
type Result struct {
	// VersionID is PlanRequest.VersionID.
	VersionID string
	// VersionJSON is the version JSON to write to
	// versions/<VersionID>/<VersionID>.json: its "id" is VersionID and its
	// "inheritsFrom" the game version. It stays raw bytes so fields
	// core/meta does not model survive unchanged.
	//
	// Every library in it carries downloads.artifact (path, url, sha1,
	// size): core/meta and the pipeline read a library's checksum and size
	// only from there. Fabric's profiles give sha1 and size at the top level
	// of a library, Quilt's only a Maven repository; NormalizeLibrary builds
	// the artifact from those, keeping every checksum and size the loader
	// gives.
	VersionJSON []byte
	// Files must be present before Processors run, besides the libraries
	// the merged version JSON lists: for Forge and NeoForge the install
	// profile's libraries (the processor jars and their class paths).
	// Paths are absolute, under <Root>/libraries or TempDir. Fabric and
	// Quilt need none.
	Files []download.File
	// Processors run in order once Files are present. Fabric and Quilt
	// have none.
	Processors []Processor
}

// Processor is one step of a Forge or NeoForge installer with every
// placeholder already resolved: {MINECRAFT_JAR}, {SIDE}, {ROOT},
// {LIBRARY_DIR}, {INSTALLER}, the install profile's data entries and
// [maven:coordinate] references are absolute paths or literal values. A data
// entry naming a file inside the installer (Forge's /data/client.lzma) is
// the path Plan extracted it to under TempDir.
//
// The pipeline runs the Main-Class of Jar's manifest with the class path
// Jar + Classpath and the arguments Args, with no console window, cancellable,
// its output going to the task log. When every Outputs file already exists
// with its SHA-1 the step is skipped; after it ran, a missing or mismatching
// output fails the install.
type Processor struct {
	// Jar is the absolute path of the processor's jar.
	Jar string
	// Classpath holds the absolute paths of the other jars it needs.
	Classpath []string
	// Args are the program arguments.
	Args []string
	// Outputs maps the absolute paths of files the processor writes to
	// their expected SHA-1 in lower-case hex.
	Outputs map[string]string
}
