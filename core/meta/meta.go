// Package meta models Minecraft's version metadata and answers questions
// about it: the version manifest, version JSON files, rules, inheritance,
// asset indexes and Maven coordinates.
//
// Everything here is deterministic. Rules and natives take a
// platform.Platform instead of reading the running OS (reuse checklist B1),
// and inheritance resolves every level with cycle detection (B2). Remote
// JSON is verified against the SHA-1 the manifest gives (B13).
//
// The data types (types.go) are migrated, verified code (reuse checklist A1:
// T24-T29 parsed every tested version and launched it). Changing their JSON
// shape needs the coordinator: install, launch and modloader all read them.
//
// Owner: types are a shared contract. Rules, inheritance, Repository and the
// remaining A/B items: task "meta: rules, inheritance and repository".
package meta

import "context"

// Repository gives access to version metadata, local and remote.
type Repository interface {
	// Manifest returns Mojang's version manifest (through the mirror, cached).
	Manifest(ctx context.Context) (*VersionManifest, error)
	// Installed lists the versions present under the game root's versions
	// directory, including loader versions (Fabric, Forge, ...).
	Installed(ctx context.Context) ([]InstalledVersion, error)
	// Resolve returns the version's JSON with every inheritsFrom level
	// merged into it, fetching and verifying missing parents.
	Resolve(ctx context.Context, id string) (*ClientJSON, error)
}

// InstalledVersion is a version found on disk.
type InstalledVersion struct {
	ID           string `json:"id"`
	Type         string `json:"type"`
	InheritsFrom string `json:"inheritsFrom,omitempty"`
	// Complete is false while an ".incomplete" marker exists: an install was
	// interrupted and must be resumed before launching (T15).
	Complete bool `json:"complete"`
	// GameVersion and Loader (a modloader.Kind, "" for vanilla) are read from
	// the version's metadata, so they survive a renamed directory. Repository
	// leaves them empty; core.API.Versions fills them in. An empty GameVersion
	// means neither is known.
	GameVersion string `json:"gameVersion,omitempty"`
	Loader      string `json:"loader,omitempty"`
}
