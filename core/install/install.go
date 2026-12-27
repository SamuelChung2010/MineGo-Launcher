// Package install installs Minecraft versions: plan, diff, fetch, then
// post-process (evaluation report §10.1 principle 4; reuse checklist B4, B5,
// C5).
//
//  1. Plan: from the resolved version JSON and the target platform, list
//     every file (client jar, libraries, natives, asset index and objects,
//     logging config) with its size and hash. Totals are known up front.
//  2. Diff: drop files already present and verified (fast check by size and
//     the hash cache; deep verification on request).
//  3. Fetch: hand the rest to the download engine in one call.
//  4. Post-process: extract legacy natives (A6), copy legacy/virtual assets
//     (C10), write the version JSON last, remove the ".incomplete" marker.
//
// Install does not install Java (the evaluated library forced Temurin,
// B5); the caller asks package java for a runtime separately. Required files
// failing make Install fail (the evaluated library swallowed library HTTP
// errors, B4). Loader installers (Fabric, Forge, ...) produce Plans for the
// same pipeline instead of installing twice (T26).
//
// Owner: task "install: vanilla plan and executor".
package install

import (
	"context"

	"github.com/SamuelChung2010/MineGo/core/download"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/platform"
	"github.com/SamuelChung2010/MineGo/core/task"
)

// Request names what to install and where.
type Request struct {
	// VersionID is the version to install, e.g. "1.20.1" or
	// "fabric-loader-0.16.10-1.20.1".
	VersionID string
	// Root is the absolute game root (the ".minecraft" directory), holding
	// versions/, libraries/ and assets/.
	Root     string
	Platform platform.Platform
	// Verify forces a deep check (hash every file) instead of the fast one.
	Verify bool
	// Layer extends an Install under the same root lock after vanilla is
	// complete. Plan alone describes the vanilla files available to Prepare.
	Layer *Layer
}

// Layer prepares a child version using the installed parent's verified files.
// TempDir is a private, caller-owned directory valid until Install returns.
type Layer struct {
	VersionID, TempDir string
	Prepare            func(context.Context, *meta.ClientJSON) (*LayerPlan, error)
}

// LayerPlan supplies the original inheriting profile and extra processor
// dependencies. Generated lists files produced by Process instead of Fetch.
type LayerPlan struct {
	// Platform selects the child runtime's libraries. Nil uses the parent target.
	Platform    *platform.Platform
	VersionJSON []byte
	Files       []download.File
	Generated   map[string]string
	Process     func(context.Context) error
}

// Plan is everything an install will make present.
type Plan struct {
	Version *meta.ClientJSON
	// Files are absolute paths under Root, each with sources and hashes.
	Files []download.File
	// NativeJars are legacy natives to extract into the natives directory
	// after the fetch (versions up to 1.18.2).
	NativeJars []string
	// Bytes is the total size of Files, for progress before any transfer.
	Bytes int64
}

// Installer installs versions.
type Installer interface {
	Plan(ctx context.Context, req Request) (*Plan, error)
	// Install makes the version launchable. It is idempotent and resumable:
	// after a cancel or a failure, calling it again finishes the work.
	Install(ctx context.Context, req Request, h task.Handle) error
}
