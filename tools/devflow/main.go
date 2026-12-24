// Command devflow is MineGo's task and worktree tool: the commands every
// agent and the coordinator run to start, hand off, finish and clean up
// tasks without leaving orphan worktrees or branches (docs/WORKFLOW.md).
//
// It needs only Go, git and, for anything touching issues or pull requests,
// the GitHub CLI (gh) logged in. It runs the same on Windows, macOS and
// Linux:
//
//	go run ./tools/devflow <command> [flags]
//
// Read-only commands (doctor, status, prune, check-repo, archcheck, labels)
// change nothing unless given -apply. Commands that change state print what
// they do, refuse anything that could lose work, and never use --force.
package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

const usage = `devflow: MineGo task and worktree tool (docs/WORKFLOW.md)

Usage: go run ./tools/devflow <command> [flags]

Environment and inventory (read-only):
  doctor                      record this machine: OS, CPU, toolchain, gh login
  status [-fetch] [-days N]   worktrees, task branches, issues and PRs, with problems
  prune [-apply]              stale worktree records and remote-tracking refs (dry run first)

Task lifecycle (coordinator):
  ready <issue>               move Backlog -> Ready when every dependency is done
  assign <issue> -agent A -machine M   move Backlog/Ready -> Assigned, or reassign
                              an Assigned task that has not started

Task lifecycle (task owner):
  start <issue> [-slug S] [-agent A] [-machine M] [-adopt PATH] [-resume]
                              create (or adopt) the task branch and worktree, claim it
  submit <issue> [-title RESULT] [-draft] [-dry-run]
                              push commits and create/update a PR (new PRs require
                              -changes TEXT and -verification TEXT or their -file forms)
  handoff <issue> [-note TEXT]  stop writing: checks clean+pushed, removes the worktree
  cleanup -auto               local pilot (report only by default)
  cleanup [<issue>...] [-apply] after merge: remove worktree and branches safely

Checks (CI and local):
  check-repo                  secrets, large files and forbidden files in tracked files
  archcheck                   import rules (Core must not import MyGo or the GUI)
  labels [-apply]             sync GitHub labels from .github/labels.json

Settings: MINEGO_MACHINE (machine ID, e.g. m1), MINEGO_AGENT (agent ID, e.g.
codex), MINEGO_WORKTREES (worktree root; default: <main clone>/../MineGo-worktrees).
`

type command struct {
	run func(args []string) error
}

var commands = map[string]command{
	"doctor":     {runDoctor},
	"status":     {runStatus},
	"prune":      {runPrune},
	"ready":      {runReady},
	"assign":     {runAssign},
	"start":      {runStart},
	"submit":     {runSubmit},
	"handoff":    {runHandoff},
	"cleanup":    {runCleanup},
	"check-repo": {runCheckRepo},
	"archcheck":  {runArchcheck},
	"labels":     {runLabels},
}

// errFindings reports that a check found problems it already printed.
var errFindings = errors.New("problems found")

func main() {
	if len(os.Args) < 2 || os.Args[1] == "-h" || os.Args[1] == "help" || os.Args[1] == "--help" {
		fmt.Print(usage)
		return
	}
	c, ok := commands[os.Args[1]]
	if !ok {
		fmt.Fprintf(os.Stderr, "devflow: unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
	if err := c.run(os.Args[2:]); err != nil {
		if !errors.Is(err, errFindings) {
			fmt.Fprintln(os.Stderr, "devflow:", strings.TrimSpace(err.Error()))
		}
		os.Exit(1)
	}
}

// env returns the value of an environment variable, or def.
func env(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return def
}
