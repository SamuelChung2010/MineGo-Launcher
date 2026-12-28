// Package launch turns an installed version into a running game: it builds
// the Java command line, starts the process, streams its output as events
// and reports how it ended.
//
// Command building is a pure function of the resolved version, the
// platform, the account, the runtime and the options: no directories are
// created and nothing is read from disk (the evaluated library's Command
// created directories, B14). Its output must match the reference
// implementation argument for argument; the launch commands captured during
// the evaluation (research/verify/results/cmd-go-*.json, T32) become golden
// tests.
//
// The process runner starts javaw.exe on Windows (no console window, T25),
// streams stdout/stderr line by line as game.log events with access tokens
// redacted, detects the output encoding (T27 showed mixed encodings), and
// publishes game.started / game.exited.
//
// Owner: shared types. Command builder: task "launch: command builder";
// runner: task "launch: process runner and logs".
package launch

import (
	"context"

	"github.com/SamuelChung2010/MineGo/core/account"
	"github.com/SamuelChung2010/MineGo/core/java"
	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/platform"
)

// Options are the choices a launch makes beyond the version.
type Options struct {
	// Root is the game root holding versions/, libraries/ and assets/.
	Root string
	// GameDir is the working directory of the game: Root, or the instance's
	// own directory when versions are isolated.
	GameDir string
	// NativesDir is where legacy natives were extracted.
	NativesDir string
	Account    account.Account
	Runtime    java.Runtime
	// MaxMemoryMB and MinMemoryMB set -Xmx and -Xms; zero leaves them out.
	MaxMemoryMB int
	MinMemoryMB int
	// ExtraJVMArgs are appended after the version's JVM arguments.
	ExtraJVMArgs []string
	// Width and Height set a custom resolution when both are positive.
	Width, Height int
	Fullscreen    bool
	// LauncherName and LauncherVersion fill ${launcher_name} and
	// ${launcher_version}.
	LauncherName    string
	LauncherVersion string
}

// Command is a process to start.
type Command struct {
	// Also redact opaque tokens in legacy session arguments and game output.
	accessToken string
	gameWindow  bool // Only Builder creates commands for interactive games.
	// Path is the Java executable (javaw.exe on Windows).
	Path string
	Args []string
	// Dir is the working directory.
	Dir string
	// Env holds extra environment variables, "KEY=value".
	Env []string
}

// Builder builds launch commands.
type Builder interface {
	Build(v *meta.ClientJSON, p platform.Platform, opt Options) (*Command, error)
}

// Process is a started game.
type Process interface {
	PID() int
	// Wait blocks until the game exits and returns its exit error.
	Wait() error
	// Kill ends the game (and its process tree where the OS allows).
	Kill() error
}

// Runner starts game processes. The session ID it publishes events under
// is returned with the process.
type Runner interface {
	Start(ctx context.Context, cmd *Command, name string) (Process, string, error)
}
