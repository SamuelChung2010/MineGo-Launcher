// Package version holds MineGo Launcher's version for both commands
// (cmd/minego and cmd/minego-cli), which pass it to Core as
// core.Deps.LauncherVersion: it names MineGo to servers in the User-Agent
// registered with MCIM, "MineGo/<version>" (ADR 0009).
package version

// MicrosoftClientID is MineGo's public Azure application ID. Builds may
// override it with -X github.com/SamuelChung2010/MineGo/internal/version.MicrosoftClientID=...
var MicrosoftClientID = "92b5e2aa-887e-480f-9f4c-d519d1f518ae"

// Launcher is the app's version. It must equal "version" in mygo.json, which
// names the installer; a test checks that they match, so change both together.
const Launcher = "0.4.0"
