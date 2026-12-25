package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// maxPerMachine is how many tasks a machine may hold at once (assigned or in
// progress), unless -max says otherwise (docs/WORKFLOW.md §4).
const maxPerMachine = 2

// machineID returns this machine's ID: MINEGO_MACHINE, else the file
// .devflow/machine of the main clone.
func machineID(main string) string {
	if v := env("MINEGO_MACHINE", ""); v != "" {
		return v
	}
	b, err := os.ReadFile(filepath.Join(main, ".devflow", "machine"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func issueArg(fs *flag.FlagSet) (int, error) {
	if fs.NArg() != 1 {
		return 0, errors.New("give exactly one issue number")
	}
	n, err := strconv.Atoi(strings.TrimPrefix(fs.Arg(0), "#"))
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("bad issue number %q", fs.Arg(0))
	}
	return n, nil
}

// parseArgs parses flags placed before or after the positional arguments,
// as `start 12 -slug x` and `start -slug x 12` both read naturally.
func parseArgs(fs *flag.FlagSet, args []string) error {
	var pos []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return err
		}
		args = fs.Args()
		if len(args) > 0 {
			pos = append(pos, args[0])
			args = args[1:]
		}
	}
	return fs.Parse(pos) // leaves them as fs.Args()
}

func now() string { return time.Now().Format("2006-01-02 15:04 MST") }

// runReady moves an issue from Backlog to Ready when its dependencies are
// done.
func runReady(args []string) error {
	fs := flag.NewFlagSet("ready", flag.ExitOnError)
	if err := parseArgs(fs, args); err != nil {
		return err
	}
	n, err := issueArg(fs)
	if err != nil {
		return err
	}
	main, err := mainRoot()
	if err != nil {
		return err
	}
	is, err := viewIssue(main, n)
	if err != nil {
		return err
	}
	if st := is.labelWith("status"); st != "backlog" && st != "blocked" {
		return fmt.Errorf("#%d is status:%s; only Backlog or Blocked tasks become Ready", n, st)
	}
	if is.State != "OPEN" {
		return fmt.Errorf("#%d is closed", n)
	}
	if err := checkDependencies(main, is); err != nil {
		return err
	}
	if err := setStatus(main, is, "ready"); err != nil {
		return err
	}
	fmt.Printf("#%d is Ready.\n", n)
	return nil
}

func checkDependencies(main string, is *Issue) error {
	var open []string
	for _, d := range dependencies(is.Body) {
		dep, err := viewIssue(main, d)
		if err != nil {
			return err
		}
		if !depDone(dep) {
			open = append(open, fmt.Sprintf("#%d (%s, status:%s)", d, dep.State, dep.labelWith("status")))
		}
	}
	if len(open) > 0 {
		return fmt.Errorf("#%d: verify unfinished dependencies: %s", is.Number, strings.Join(open, ", "))
	}
	return nil
}

// An assignment can succeed even if posting its instructions fails. On a
// retry, look only at the latest lifecycle entry, including a prior handoff.
func lastAssignment(main string, n int) (string, error) {
	comments, err := apiList[struct {
		Body        string
		Association string `json:"author_association"`
	}](main, fmt.Sprintf("issues/%d/comments?per_page=100", n))
	if err != nil {
		return "", err
	}
	for _, c := range slices.Backward(comments) {
		switch c.Association {
		case "OWNER", "MEMBER", "COLLABORATOR":
		default:
			continue
		}
		for _, prefix := range []string{"**Assigned**", "**Started**", "**Resumed**", "**Handoff**"} {
			if strings.HasPrefix(c.Body, prefix) {
				return c.Body, nil
			}
		}
	}
	return "", nil
}

// runAssign gives a Backlog or Ready task to an agent on a machine. It also reassigns a
// task that is assigned but not started; a started task moves with handoff.
func runAssign(args []string) error {
	fs := flag.NewFlagSet("assign", flag.ExitOnError)
	agent := fs.String("agent", "", "agent ID: claude, codex, antigravity, minimax, human")
	machine := fs.String("machine", "", "machine ID, e.g. m1")
	limit := fs.Int("max", maxPerMachine, "tasks a machine may hold at once")
	if err := parseArgs(fs, args); err != nil {
		return err
	}
	n, err := issueArg(fs)
	if err != nil {
		return err
	}
	if *agent == "" || *machine == "" {
		return errors.New("assign needs -agent and -machine")
	}
	main, err := mainRoot()
	if err != nil {
		return err
	}
	is, err := viewIssue(main, n)
	if err != nil {
		return err
	}
	if is.State != "OPEN" {
		return fmt.Errorf("#%d is closed", n)
	}
	st := is.labelWith("status")
	switch st {
	case "backlog", "ready", "paused", "assigned":
	case "in-progress":
		return fmt.Errorf("#%d is already started; the owner runs `devflow handoff %d` first", n, n)
	default:
		return fmt.Errorf("#%d is status:%s; resolve blockers before running `devflow ready %d`", n, st, n)
	}
	if err := checkDependencies(main, is); err != nil {
		return err
	}
	same := st == "assigned" && is.has("agent:"+*agent) && is.has("machine:"+*machine)
	prefix := fmt.Sprintf("**Assigned** to `%s` on `%s` ", *agent, *machine)
	resume := st == "paused"
	var last string
	if same {
		last, err = lastAssignment(main, n)
		if err != nil {
			return err
		}
		resume = strings.HasPrefix(last, "**Handoff**") || (strings.HasPrefix(last, prefix) && strings.Contains(last, fmt.Sprintf("start %d -resume", n)))
	}
	if !resume {
		out, err := git(main, "ls-remote", "--heads", "origin", fmt.Sprintf("task/%03d-*", n))
		if err != nil {
			return err
		}
		if strings.TrimSpace(out) != "" {
			return fmt.Errorf("#%d already has a task branch on origin (started); the owner runs `devflow handoff %d` first", n, n)
		}
	}
	if same && strings.HasPrefix(last, prefix) {
		afterTask(main)
		fmt.Printf("#%d already assigned to %s on %s.\n", n, *agent, *machine)
		return nil
	}
	if !same {
		// REST can create unknown labels. Reject typos before changing ownership.
		labels, err := apiList[struct{ Name string }](main, "labels?per_page=100")
		if err != nil {
			return err
		}
		for _, want := range []string{"agent:" + *agent, "machine:" + *machine} {
			if !slices.ContainsFunc(labels, func(l struct{ Name string }) bool { return l.Name == want }) {
				return fmt.Errorf("unknown assignment label %q", want)
			}
		}
		busy, err := listIssues(main, "--state", "open", "--label", "machine:"+*machine)
		if err != nil {
			return err
		}
		held := 0
		for _, b := range busy {
			if b.Number != n && (b.has("status:assigned") || b.has("status:in-progress")) {
				held++
			}
		}
		if held >= *limit {
			return fmt.Errorf("machine %s already holds %d tasks (limit %d); finish one or pass -max", *machine, held, *limit)
		}
		if err := setStatus(main, is, "assigned", "agent:"+*agent, "machine:"+*machine); err != nil {
			return err
		}
	}
	command := fmt.Sprintf("go run ./tools/devflow start %d", n)
	if resume {
		command += " -resume"
	}
	if err := comment(main, n, fmt.Sprintf("%s(%s). Start with:\n\n```\n%s\n```", prefix, now(), command)); err != nil {
		return fmt.Errorf("%w; rerun assign to retry the comment", err)
	}
	afterTask(main)
	fmt.Printf("#%d assigned to %s on %s.\n", n, *agent, *machine)
	return nil
}

// runStart creates or adopts the task's branch and worktree and claims it.
func runStart(args []string) error {
	fs := flag.NewFlagSet("start", flag.ExitOnError)
	slug := fs.String("slug", "work", "short name: lower-case words joined by '-', e.g. download-engine")
	agent := fs.String("agent", env("MINEGO_AGENT", ""), "agent ID (default $MINEGO_AGENT)")
	machine := fs.String("machine", "", "machine ID (default $MINEGO_MACHINE or .devflow/machine)")
	adopt := fs.String("adopt", "", "register this existing worktree (made by an agent tool) instead of creating one")
	resume := fs.Bool("resume", false, "continue the task's pushed branch after a handoff")
	dry := fs.Bool("dry-run", false, "print what would happen")
	if err := parseArgs(fs, args); err != nil {
		return err
	}
	n, err := issueArg(fs)
	if err != nil {
		return err
	}
	main, err := mainRoot()
	if err != nil {
		return err
	}
	if *machine == "" {
		*machine = machineID(main)
	}
	if *machine == "" {
		return errors.New("unknown machine: set MINEGO_MACHINE or write the ID to .devflow/machine (docs/MACHINES.md)")
	}
	is, err := viewIssue(main, n)
	if err != nil {
		return err
	}
	if is.State != "OPEN" {
		return fmt.Errorf("#%d is closed", n)
	}
	st := is.labelWith("status")
	switch {
	case st == "assigned":
	case *resume && st == "paused":
	default:
		return fmt.Errorf("#%d is status:%s; work starts only on status:assigned (or status:paused with -resume)", n, st)
	}
	if a := is.labelWith("agent"); a != "" {
		if *agent == "" {
			*agent = a
		} else if a != *agent {
			return fmt.Errorf("#%d is assigned to agent:%s, not %s", n, a, *agent)
		}
	}
	if *agent == "" {
		return errors.New("unknown agent: pass -agent or set MINEGO_AGENT")
	}
	if m := is.labelWith("machine"); m != "" && m != *machine {
		return fmt.Errorf("#%d is assigned to machine:%s; this is %s", n, m, *machine)
	}

	fmt.Println("fetching origin ...")
	if _, err := git(main, "fetch", "origin", "--prune"); err != nil {
		return err
	}
	wts, err := listWorktrees(main)
	if err != nil {
		return err
	}
	for _, w := range wts {
		if i, _, ok := parseTaskBranch(w.Branch); ok && i == n && (*adopt == "" || !samePath(w.Path, *adopt)) {
			return fmt.Errorf("#%d already has a worktree at %s (branch %s); continue there", n, w.Path, w.Branch)
		}
	}
	var remote string
	rbs, err := remoteBranches(main, fmt.Sprintf("task/%03d-*", n))
	if err != nil {
		return err
	}
	if len(rbs) > 1 {
		return fmt.Errorf("several remote branches for #%d: %v; ask the coordinator", n, rbs)
	}
	if len(rbs) == 1 {
		remote = rbs[0]
	}
	switch {
	case remote != "" && !*resume:
		return fmt.Errorf("origin already has %s: someone started #%d (maybe on another machine); after a handoff use -resume", remote, n)
	case remote == "" && *resume:
		return fmt.Errorf("nothing to resume: origin has no task/%03d-* branch", n)
	}
	branch := ""
	if remote != "" {
		branch = remote
	} else {
		if !validSlug(*slug) {
			return errors.New("give -slug: lower-case letters, digits and '-', at most 40 characters")
		}
		branch = taskBranch(n, *slug)
	}
	lbs, err := localBranches(main, fmt.Sprintf("task/%03d-*", n))
	if err != nil {
		return err
	}
	for _, b := range lbs {
		if *adopt == "" {
			return fmt.Errorf("local branch %s already exists; run `devflow status` and clean it up first", b)
		}
	}
	reason := fmt.Sprintf("minego #%d agent=%s machine=%s", n, *agent, *machine)

	var path string
	var steps [][]string // git commands, each run in main
	if *adopt != "" {
		path, err = filepath.Abs(*adopt)
		if err != nil {
			return err
		}
		var w *Worktree
		for i := range wts {
			if samePath(wts[i].Path, path) {
				w = &wts[i]
			}
		}
		if w == nil {
			return fmt.Errorf("%s is not a worktree of this repository", path)
		}
		if samePath(w.Path, main) {
			return errors.New("the main clone stays on main; adopt a linked worktree")
		}
		slugSet := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "slug" {
				slugSet = true
			}
		})
		if id, _, ok := parseTaskBranch(w.Branch); !slugSet && ok && id == n {
			branch = w.Branch
		}
		switch {
		case w.Detached:
			steps = append(steps, []string{"-C", path, "switch", "--no-track", "-c", branch})
		case w.Branch == branch:
		case w.Branch == "main":
			return errors.New("the adopted worktree is on main; agents never work on main")
		default:
			steps = append(steps, []string{"branch", "-m", w.Branch, branch})
		}
		if *resume {
			return errors.New("-adopt and -resume do not combine: resume creates a fresh worktree")
		}
	} else {
		path = filepath.Join(worktreesRoot(main), fmt.Sprintf("%03d-%s", n, strings.TrimPrefix(branch, fmt.Sprintf("task/%03d-", n))))
		if _, err := os.Stat(path); err == nil {
			return fmt.Errorf("%s already exists; it is not registered as a worktree of #%d. Inspect it, then remove it yourself", path, n)
		}
		if *resume {
			steps = append(steps, []string{"worktree", "add", "-b", branch, path, "origin/" + branch})
		} else {
			steps = append(steps, []string{"worktree", "add", "--no-track", "-b", branch, path, "origin/main"})
		}
	}
	steps = append(steps,
		[]string{"config", "branch." + branch + ".minego-issue", strconv.Itoa(n)},
		[]string{"config", "branch." + branch + ".minego-agent", *agent},
		[]string{"config", "branch." + branch + ".minego-machine", *machine},
		[]string{"worktree", "lock", "--reason", reason, path},
	)
	if *resume {
		steps = append(steps, []string{"-C", path, "branch", "--set-upstream-to", "origin/" + branch})
	} else {
		steps = append(steps, []string{"-C", path, "push", "-u", "origin", branch})
	}
	for _, s := range steps {
		fmt.Println("git", strings.Join(s, " "))
		if *dry {
			continue
		}
		if _, err := git(main, s...); err != nil {
			return err
		}
	}
	if *dry {
		fmt.Println("(dry run: nothing changed)")
		return nil
	}
	head, _ := git(path, "rev-parse", "--short", "HEAD")
	if err := setStatus(main, is, "in-progress", "agent:"+*agent, "machine:"+*machine); err != nil {
		return err
	}
	verb := "Started"
	if *resume {
		verb = "Resumed"
	}
	body := fmt.Sprintf("**%s** (%s)\n\n| | |\n|---|---|\n| Agent | `%s` |\n| Machine | `%s` |\n| Branch | `%s` |\n| Worktree | `%s` |\n| Base | `%s` |\n\nOnly this agent writes to this branch until a handoff (AGENTS.md §3).",
		verb, now(), *agent, *machine, branch, worktreeRef(branch, path, worktreesRoot(main)), head)
	if err := comment(main, n, body); err != nil {
		return err
	}
	if *adopt == "" {
		if err := recordStart(main, path, branch); err != nil {
			fmt.Fprintln(os.Stderr, "automatic cleanup receipt:", err)
		}
	}
	afterTask(main)
	fmt.Printf("\n#%d %s. Work in:\n  %s\nOpen a draft PR after your first commit:\n  gh pr create --draft --title \"#%d: <title>\" --body-file .github/pull_request_template.md\n", n, strings.ToLower(verb), path, n)
	return nil
}

// taskWorktree finds the worktree (and branch) of an issue on this machine.
func taskWorktree(main string, n int) (*Worktree, string, error) {
	wts, err := listWorktrees(main)
	if err != nil {
		return nil, "", err
	}
	for i := range wts {
		if j, _, ok := parseTaskBranch(wts[i].Branch); ok && j == n {
			return &wts[i], wts[i].Branch, nil
		}
	}
	lbs, err := localBranches(main, fmt.Sprintf("task/%03d-*", n))
	if err != nil {
		return nil, "", err
	}
	if len(lbs) == 1 {
		return nil, lbs[0], nil
	}
	if len(lbs) > 1 {
		return nil, "", fmt.Errorf("several local branches for #%d: %v", n, lbs)
	}
	return nil, "", nil
}

// runHandoff stops this machine's work on a task so another owner can
// resume it: the work must be committed and pushed; then the worktree and
// the local branch go, and the issue says where things stand.
func runHandoff(args []string) error {
	fs := flag.NewFlagSet("handoff", flag.ExitOnError)
	note := fs.String("note", "", "what the next owner must know: state, next step, open problems")
	dry := fs.Bool("dry-run", false, "print what would happen")
	if err := parseArgs(fs, args); err != nil {
		return err
	}
	n, err := issueArg(fs)
	if err != nil {
		return err
	}
	if strings.TrimSpace(*note) == "" {
		return errors.New("give -note: the handoff record is what the next owner starts from")
	}
	main, err := mainRoot()
	if err != nil {
		return err
	}
	w, branch, err := taskWorktree(main, n)
	if err != nil {
		return err
	}
	if branch == "" {
		return fmt.Errorf("#%d has no branch on this machine", n)
	}
	if w != nil {
		dirty, err := dirtyFiles(w.Path)
		if err != nil {
			return err
		}
		if len(dirty) > 0 {
			return fmt.Errorf("uncommitted work in %s:\n  %s\ncommit it (e.g. `git commit -m \"wip(#%d): ...\"`) and push, then hand off. devflow never discards work",
				w.Path, strings.Join(dirty, "\n  "), n)
		}
	}
	if _, err := git(main, "fetch", "origin", "--prune"); err != nil {
		return err
	}
	local, err := git(main, "rev-parse", "refs/heads/"+branch)
	if err != nil {
		return err
	}
	remote, err := git(main, "rev-parse", "refs/remotes/origin/"+branch)
	if err != nil || remote != local {
		return fmt.Errorf("%s is not pushed (local %.8s, origin %.8s): `git push` first", branch, local, remote)
	}
	is, err := viewIssue(main, n)
	if err != nil {
		return err
	}
	var steps [][]string
	if w != nil {
		if w.Locked {
			steps = append(steps, []string{"worktree", "unlock", w.Path})
		}
		steps = append(steps, []string{"worktree", "remove", w.Path})
	}
	steps = append(steps, []string{"branch", "-d", branch})
	// Keep the locked worktree available for retry if the issue changed or
	// GitHub rejected the write.
	if !*dry {
		if err := setStatus(main, is, "paused"); err != nil {
			return err
		}
	}
	for _, s := range steps {
		fmt.Println("git", strings.Join(s, " "))
		if *dry {
			continue
		}
		if _, err := git(main, s...); err != nil {
			return err
		}
	}
	if *dry {
		fmt.Println("(dry run: nothing changed)")
		return nil
	}
	body := fmt.Sprintf("**Handoff** (%s) from `%s` on `%s`\n\nBranch `%s` is pushed at `%.10s`; the worktree on `%s` was removed. The next owner continues with `go run ./tools/devflow start %d -resume` after the coordinator assigns it.\n\n%s",
		now(), is.labelWith("agent"), machineID(main), branch, local, machineID(main), n, *note)
	if err := comment(main, n, body); err != nil {
		return err
	}
	fmt.Printf("#%d handed off; it is Paused until the coordinator assigns it again.\n", n)
	return nil
}

// worktreeRef names a task's worktree in issue comments, which are public with
// the repository. A local path can carry the user name wherever the worktree
// lives (a custom MINEGO_WORKTREES, -adopt, any home directory or none), so the
// name never comes from the path: it is the task branch without "task/", which
// is public anyway. devflow names its own worktrees that way under root; any
// other worktree is marked adopted. The path itself goes only to the terminal.
func worktreeRef(branch, path, root string) string {
	id := strings.TrimPrefix(branch, "task/")
	if samePath(path, filepath.Join(root, id)) {
		return id
	}
	return id + " (adopted)"
}
