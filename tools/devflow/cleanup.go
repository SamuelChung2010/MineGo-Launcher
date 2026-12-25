package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// cleanupFacts is what decides whether a task's worktree and branches may
// go. Squash merges rewrite history: the merged commit on main is not a
// descendant of the task branch, so "is the branch merged into main?"
// (git branch -d) cannot answer. The pull request can: when it is merged
// and the local branch holds nothing beyond the PR's head, nothing is lost.
type cleanupFacts struct {
	PRState string // "MERGED", "OPEN", "CLOSED", or "" when there is no PR
	// LocalTip is the local branch's commit, "" when there is no local
	// branch. LocalInPR reports LocalTip == PR head or an ancestor of it.
	LocalTip  string
	LocalInPR bool
	// Cancelled is true when the issue is status:cancelled: a closed,
	// unmerged PR then keeps the commits (refs/pull/N/head) and the branch
	// may go too.
	Cancelled bool
	Dirty     []string // uncommitted or untracked files of the worktree
	InUse     bool     // the worktree is this process's working directory
	// ForeignLock is a lock reason that is not this task's devflow lock.
	ForeignLock string
}

// decideCleanup returns why cleanup must not run; none means it may.
func decideCleanup(f cleanupFacts) []string {
	var why []string
	switch {
	case f.PRState == "MERGED":
	case f.PRState == "CLOSED" && f.Cancelled:
	case f.PRState == "":
		why = append(why, "no pull request: nothing records the work (open one, or keep the branch)")
	default:
		why = append(why, "pull request is "+strings.ToLower(f.PRState)+", not merged")
	}
	if f.LocalTip != "" && !f.LocalInPR {
		why = append(why, fmt.Sprintf("local branch has commits the pull request does not (%.8s): push them and merge a follow-up, or ask the coordinator", f.LocalTip))
	}
	if len(f.Dirty) > 0 {
		why = append(why, fmt.Sprintf("worktree has %d uncommitted/untracked files: %s", len(f.Dirty), strings.Join(f.Dirty, "; ")))
	}
	if f.InUse {
		why = append(why, "worktree is the current directory: run cleanup from the main clone")
	}
	if f.ForeignLock != "" {
		why = append(why, "worktree is locked by someone else: "+f.ForeignLock)
	}
	return why
}

// runCleanup removes the worktrees and branches of merged (or cancelled)
// tasks of this machine. Without -apply it only reports.
func runCleanup(args []string) error {
	fs := flag.NewFlagSet("cleanup", flag.ExitOnError)
	auto := fs.Bool("auto", false, "check local cleanup eligibility and honor the pilot switch")
	apply := fs.Bool("apply", false, "remove what is safe to remove (default: report only)")
	if err := parseArgs(fs, args); err != nil {
		return err
	}
	main, err := mainRoot()
	if err != nil {
		return err
	}
	if *auto {
		if *apply || fs.NArg() != 0 {
			return fmt.Errorf("use cleanup -auto without issues or -apply")
		}
		return autoCleanup(main)
	}
	if _, err := git(main, "fetch", "origin", "--prune"); err != nil {
		return err
	}
	var issues []int
	for _, a := range fs.Args() {
		n, err := strconv.Atoi(strings.TrimPrefix(a, "#"))
		if err != nil {
			return fmt.Errorf("bad issue number %q", a)
		}
		issues = append(issues, n)
	}
	if len(issues) == 0 { // every task branch of this clone
		lbs, err := localBranches(main, "task/")
		if err != nil {
			return err
		}
		wts, err := listWorktrees(main)
		if err != nil {
			return err
		}
		seen := map[int]bool{}
		for _, b := range lbs {
			if n, _, ok := parseTaskBranch(b); ok && !seen[n] {
				seen[n] = true
				issues = append(issues, n)
			}
		}
		for _, w := range wts {
			if n, _, ok := parseTaskBranch(w.Branch); ok && !seen[n] {
				seen[n] = true
				issues = append(issues, n)
			}
		}
	}
	if len(issues) == 0 {
		fmt.Println("No task branches or worktrees on this machine.")
		return nil
	}
	wd, _ := os.Getwd()
	blocked := 0
	for _, n := range issues {
		ok, err := cleanupOne(main, wd, n, *apply)
		if err != nil {
			return fmt.Errorf("#%d: %w", n, err)
		}
		if !ok {
			blocked++
		}
	}
	if !*apply {
		fmt.Println("\n(report only: run with -apply to remove what is marked SAFE)")
	}
	if blocked > 0 && *apply {
		return errFindings
	}
	return nil
}

func cleanupOne(main, wd string, n int, apply bool) (bool, error) {
	w, branch, err := taskWorktree(main, n)
	if err != nil {
		return false, err
	}
	if branch == "" {
		fmt.Printf("#%d: nothing on this machine\n", n)
		return true, nil
	}
	is, err := viewIssue(main, n)
	if err != nil {
		return false, err
	}
	prs, err := prsForBranch(main, branch)
	if err != nil {
		return false, err
	}
	f := cleanupFacts{Cancelled: is.has("status:cancelled")}
	var pr *PR
	if len(prs) > 0 {
		pr = &prs[0]
		for i := range prs { // a merged PR wins over later closed ones
			if prs[i].State == "MERGED" {
				pr = &prs[i]
				break
			}
		}
		f.PRState = pr.State
	}
	if refExists(main, "refs/heads/"+branch) {
		f.LocalTip, _ = git(main, "rev-parse", "refs/heads/"+branch)
		if pr != nil {
			f.LocalInPR = f.LocalTip == pr.HeadRefOid
			if !f.LocalInPR {
				// The PR head may be unknown locally; fetch it by number.
				_, _ = git(main, "fetch", "origin", fmt.Sprintf("refs/pull/%d/head", pr.Number))
				f.LocalInPR, _ = gitOK(main, "merge-base", "--is-ancestor", f.LocalTip, pr.HeadRefOid)
			}
		}
	}
	if w != nil {
		f.Dirty, err = dirtyFiles(w.Path)
		if err != nil {
			return false, err
		}
		f.InUse = samePath(wd, w.Path) || strings.HasPrefix(strings.ToLower(wd), strings.ToLower(w.Path)+string(os.PathSeparator))
		if w.Locked && !strings.HasPrefix(w.Reason, fmt.Sprintf("minego #%d ", n)) {
			f.ForeignLock = w.Reason
		}
	}
	why := decideCleanup(f)
	where := "no worktree"
	if w != nil {
		where = w.Path
	}
	if len(why) > 0 {
		fmt.Printf("#%d %s (%s): KEEP\n  - %s\n", n, branch, where, strings.Join(why, "\n  - "))
		return false, nil
	}
	fmt.Printf("#%d %s (%s): SAFE to remove (PR #%d %s)\n", n, branch, where, pr.Number, strings.ToLower(pr.State))
	if !apply {
		return true, nil
	}
	var steps [][]string
	if w != nil {
		if w.Locked {
			steps = append(steps, []string{"worktree", "unlock", w.Path})
		}
		steps = append(steps, []string{"worktree", "remove", w.Path})
	}
	if f.LocalTip != "" {
		// -D, not -d: after a squash merge the branch is not an ancestor of
		// main, and decideCleanup established it is contained in the PR.
		steps = append(steps, []string{"branch", "-D", branch})
	}
	if refExists(main, "refs/remotes/origin/"+branch) {
		tip, _ := git(main, "rev-parse", "refs/remotes/origin/"+branch)
		in := tip == pr.HeadRefOid
		if !in {
			in, _ = gitOK(main, "merge-base", "--is-ancestor", tip, pr.HeadRefOid)
		}
		if in {
			steps = append(steps, []string{"push", "origin", "--delete", branch})
		} else {
			fmt.Printf("  keeping origin/%s: it has commits the PR does not\n", branch)
		}
	}
	for _, s := range steps {
		fmt.Println("  git", strings.Join(s, " "))
		if _, err := git(main, s...); err != nil {
			return false, err
		}
	}
	removed := fmt.Sprintf("branch `%s` (no worktree on this machine)", branch)
	if w != nil {
		removed = fmt.Sprintf("worktree `%s` and branch `%s`", worktreeRef(branch, w.Path, worktreesRoot(main)), branch)
	}
	body := fmt.Sprintf("**Cleanup** (%s) on `%s`: PR #%d %s; removed %s.", now(), machineID(main), pr.Number, strings.ToLower(pr.State), removed)
	if err := comment(main, n, body); err != nil {
		// Commenting is best-effort: the local cleanup itself already succeeded.
		fmt.Fprintf(os.Stderr, "  warning: cleanup succeeded, but posting comment on #%d failed: %v\n", n, err)
	}
	fmt.Printf("  #%d cleaned up locally (Issue #%d left %s/%s).\n", n, n, strings.ToLower(is.State), orDash(is.labelWith("status")))
	return true, nil
}

// Only a successful, non-adopting start can attest to creation. Keep the
// receipt in the linked Git directory so it expires with the registration.
func recordStart(main, path, branch string) error {
	if path != standardPath(main, branch) {
		return nil
	}
	dir, err := git(path, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "minego-created"), []byte(branch), 0600)
}

func standardPath(main, branch string) string {
	return filepath.Join(filepath.Dir(main), "MineGo-worktrees", strings.TrimPrefix(branch, "task/"))
}

func afterTask(main string) {
	if err := autoCleanup(main); err != nil {
		fmt.Fprintln(os.Stderr, "automatic cleanup:", err)
	}
}

type autoPR struct {
	Number int
	State  string
	Merged string `json:"merged_at"`
	Head   struct {
		Ref, SHA string
		Repo     struct{ ID int64 }
	}
	Base struct {
		Ref  string
		Repo struct{ ID int64 }
	}
}

func checkRemote(main string, n int, w Worktree) (int, error) {
	is, err := viewIssue(main, n)
	if err != nil {
		return 0, err
	}
	if is.State != "CLOSED" || !is.has("status:done") {
		return 0, fmt.Errorf("issue is not closed and done")
	}
	for _, l := range is.labelNames() {
		if strings.HasPrefix(l, "status:") && l != "status:done" {
			return 0, fmt.Errorf("conflicting issue status")
		}
	}
	prs, err := apiList[autoPR](main, "pulls?state=all&head={owner}:"+url.QueryEscape(w.Branch)+"&per_page=100")
	if err != nil {
		return 0, err
	}
	var pr autoPR
	for _, p := range prs {
		if p.Merged != "" {
			pr = p
			break
		}
	}
	if pr.Number <= 0 || pr.State != "closed" || pr.Base.Ref != "main" || pr.Head.Ref != w.Branch || pr.Head.Repo.ID == 0 || pr.Head.Repo.ID != pr.Base.Repo.ID {
		return pr.Number, fmt.Errorf("no confirmed merge to main from this repository")
	}
	if pr.Head.SHA != w.HEAD || w.HEAD == "" {
		return pr.Number, fmt.Errorf("local tip differs from merged PR head")
	}
	merged, err := time.Parse(time.RFC3339, pr.Merged)
	if err != nil || time.Since(merged) <= 24*time.Hour {
		return pr.Number, fmt.Errorf("merge age not confirmed over 24h")
	}
	open, err := listOpenPRs(main)
	if err != nil {
		return pr.Number, err
	}
	for _, p := range open {
		id, _, ok := parseTaskBranch(p.HeadRefName)
		if p.HeadRefName == "" || (ok && id == n) {
			return pr.Number, fmt.Errorf("open or unidentified PR #%d", p.Number)
		}
	}
	return pr.Number, nil
}

// Never follow a symlink or Windows junction, including in parent paths.
func plainDir(path string) error {
	for {
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return fmt.Errorf("unsafe directory %s", path)
		}
		parent := filepath.Dir(path)
		if parent == path {
			return nil
		}
		path = parent
	}
}

func absent(path string) (bool, error) {
	_, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return true, nil
	}
	return false, err
}

func checkFiles(path, admin string) error {
	if err := plainDir(path); err != nil {
		return err
	}
	dir, err := git(path, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	if !samePath(dir, admin) {
		return fmt.Errorf("wrong Git directory")
	}
	// Git can exit successfully after skipping unreadable directories.
	cmd := exec.Command("git", "--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false", "status", "--porcelain=v1", "--untracked-files=all", "--ignored", "--ignore-submodules=none")
	cmd.Dir = path
	var warnings bytes.Buffer
	cmd.Stderr = &warnings
	status, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("git status: %w: %s", err, warnings.String())
	}
	if warnings.Len() != 0 {
		return fmt.Errorf("git status stderr: %s", strings.TrimSpace(warnings.String()))
	}
	if len(status) != 0 {
		return fmt.Errorf("changed, untracked or ignored files")
	}
	// status can hide modifications under assume-unchanged or sparse checkout.
	files, err := git(path, "ls-files", "-v", "-z")
	if err != nil {
		return err
	}
	for _, f := range strings.Split(files, "\x00") {
		if f != "" && !strings.HasPrefix(f, "H ") {
			return fmt.Errorf("nonstandard index flags")
		}
	}
	return nil
}

type candidate struct {
	Worktree
	admin   string
	missing bool
	pr      int
}

func inspect(main string, n int, w Worktree) (candidate, error) {
	c := candidate{Worktree: w}
	if w.Path != standardPath(main, w.Branch) || samePath(main, w.Path) || !w.Locked {
		return c, fmt.Errorf("nonstandard path or missing lock")
	}
	if err := plainDir(filepath.Dir(w.Path)); err != nil {
		return c, err
	}
	missing, err := absent(w.Path)
	if err != nil {
		return c, err
	}
	c.missing = missing
	if !missing {
		if info, err := os.Lstat(filepath.Join(w.Path, ".git")); err != nil || !info.Mode().IsRegular() {
			return c, fmt.Errorf("missing or indirect .git file")
		}
		if err := plainDir(w.Path); err != nil {
			return c, err
		}
	}
	root := filepath.Join(main, ".git", "worktrees")
	if err := plainDir(root); err != nil {
		return c, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return c, err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		b, err := os.ReadFile(filepath.Join(dir, "gitdir"))
		if err == nil && samePath(strings.TrimRight(string(b), "\r\n"), filepath.Join(w.Path, ".git")) {
			if c.admin != "" {
				return c, fmt.Errorf("ambiguous registration")
			}
			c.admin = dir
		}
	}
	if c.admin == "" {
		return c, fmt.Errorf("unknown registration")
	}
	b, err := os.ReadFile(filepath.Join(c.admin, "minego-created"))
	if err != nil || string(b) != w.Branch {
		return c, fmt.Errorf("no standard start receipt (legacy or adopted)")
	}
	machine := machineID(main)
	agent := branchMeta(main, w.Branch, "agent")
	if agent == "" || machine == "" || branchMeta(main, w.Branch, "machine") != machine || branchMeta(main, w.Branch, "issue") != strconv.Itoa(n) || w.Reason != fmt.Sprintf("minego #%d agent=%s machine=%s", n, agent, machine) {
		return c, fmt.Errorf("ownership or lock mismatch")
	}
	wd, err := os.Getwd()
	if err != nil {
		return c, err
	}
	rel, err := filepath.Rel(w.Path, wd)
	if err == nil && filepath.IsLocal(rel) {
		return c, fmt.Errorf("current directory inside worktree")
	}
	c.pr, err = checkRemote(main, n, w)
	if err != nil {
		return c, err
	}
	return c, c.checkLocal(main)
}

func (c candidate) checkLocal(main string) error {
	for _, name := range []string{"MERGE_HEAD", "AUTO_MERGE", "CHERRY_PICK_HEAD", "REVERT_HEAD", "REBASE_HEAD", "BISECT_START", "rebase-merge", "rebase-apply", "sequencer", "index.lock", "HEAD.lock", "MERGE_AUTOSTASH", "SQUASH_MSG", "BISECT_LOG", "rebase-merge.lock"} {
		if gone, err := absent(filepath.Join(c.admin, name)); err != nil || !gone {
			return fmt.Errorf("Git operation or inaccessible marker: %s", name)
		}
	}
	tip, err := git(main, "rev-parse", "--verify", "refs/heads/"+c.Branch)
	if err != nil {
		return err
	}
	if tip != c.HEAD {
		return fmt.Errorf("branch changed")
	}
	if c.missing {
		// A missing checkout can still have unique staged changes in its index.
		if gone, err := absent(filepath.Join(c.admin, "index")); err != nil || gone {
			return fmt.Errorf("missing or inaccessible index")
		}
		staged, err := git(main, "--git-dir="+c.admin, "--work-tree="+main, "diff-index", "--cached", "--name-only", c.HEAD, "--")
		if err != nil {
			return err
		}
		if staged != "" {
			return fmt.Errorf("missing checkout has staged changes")
		}
		if gone, err := absent(c.Path); err != nil || !gone {
			return fmt.Errorf("missing directory changed")
		}
		return nil
	}
	return checkFiles(c.Path, c.admin)
}

// Git's move updates the registration along with the directory. Keep the
// original lock reason so failed moves and interrupted removals can roll back.
func (c candidate) remove(main string, runGit func(string, ...string) (string, error)) (err error) {
	original := c.Path
	if !c.missing {
		tmp, e := os.MkdirTemp(filepath.Dir(original), ".cleanup-")
		if e != nil {
			return e
		}
		defer os.Remove(tmp) // empty directory only
		c.Path = filepath.Join(tmp, "tree")
	}
	if _, err = runGit(main, "worktree", "unlock", original); err != nil {
		return err
	}
	defer func() {
		if err == nil {
			return
		}
		// remove may discard the registration even when it fails to unlink
		// files. Never move that partial tree back over a fresh checkout.
		gone, checkErr := absent(c.admin)
		if checkErr != nil {
			err = fmt.Errorf("%w; cannot verify registration: %w; inspect %s and %s manually", err, checkErr, original, c.Path)
			return
		}
		if gone {
			note := fmt.Sprintf("manual intervention required; inspect %s", c.Path)
			if missing, e := absent(c.Path); e == nil && missing {
				note = "manual intervention required; no residual directory"
			}
			if free, e := absent(original); e != nil || !free {
				err = fmt.Errorf("%w; cannot safely rebuild at %s; %s", err, original, note)
				return
			}
			// Deliberately omit the start receipt: subsequent scans must skip
			// this worktree until a human reconciles any leftovers.
			if _, e := runGit(main, "worktree", "add", "--lock", "--reason", c.Reason, original, c.Branch); e != nil {
				err = fmt.Errorf("%w; locked rebuild failed: %w; %s", err, e, note)
			} else {
				err = fmt.Errorf("%w; rebuilt and locked %s on %s; %s", err, original, c.Branch, note)
			}
			return
		}
		path := original
		if c.Path != original {
			if gone, e := absent(c.Path); e != nil || !gone {
				path = c.Path
				if free, e := absent(original); e == nil && free {
					if _, e = runGit(main, "worktree", "move", c.Path, original); e == nil {
						path = original
					} else {
						err = errors.Join(err, e)
					}
				} else {
					err = errors.Join(err, fmt.Errorf("cannot restore to occupied path %s", original))
				}
			}
		}
		_, e := runGit(main, "worktree", "lock", "--reason", c.Reason, path)
		if e != nil || path != original {
			err = fmt.Errorf("%w; rollback incomplete; manual intervention required at %s and %s", errors.Join(err, e), original, c.Path)
		} else {
			err = fmt.Errorf("%w; original registration and lock restored at %s", err, original)
		}
	}()
	if !c.missing {
		if _, err = runGit(main, "worktree", "move", original, c.Path); err != nil {
			return err
		}
	}
	if err = c.checkLocal(main); err != nil {
		return err
	}
	_, err = runGit(main, "worktree", "remove", c.Path)
	return err
}

func uniqueTree(main string, n int, w Worktree) error {
	trees, err := listWorktrees(main)
	if err != nil {
		return err
	}
	count := 0
	for _, other := range trees {
		if id, _, ok := parseTaskBranch(other.Branch); ok && id == n {
			if other != w {
				return fmt.Errorf("changed or multiple worktrees")
			}
			count++
		}
	}
	if count != 1 {
		return fmt.Errorf("registration changed")
	}
	return nil
}

func autoCleanup(main string) error {
	return autoCleanupWithGit(main, git)
}

func autoCleanupWithGit(main string, runGit func(string, ...string) (string, error)) error {
	dir := filepath.Join(main, ".devflow")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := plainDir(dir); err != nil {
		return err
	}
	logPath := filepath.Join(dir, "cleanup.log")
	if info, e := os.Lstat(logPath); !os.IsNotExist(e) && (e != nil || !info.Mode().IsRegular()) {
		return fmt.Errorf("unsafe cleanup log")
	}
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	enabled := func() bool {
		path := filepath.Join(dir, "cleanup-auto")
		info, e := os.Lstat(path)
		if e != nil || !info.Mode().IsRegular() {
			return false
		}
		tracked, e := git(main, "ls-files", "--", ".devflow/cleanup-auto")
		if e != nil || tracked != "" {
			return false
		}
		b, err := os.ReadFile(path)
		return runtime.GOOS == "windows" && err == nil && strings.TrimSpace(string(b)) == "on"
	}
	trees, err := listWorktrees(main)
	if err != nil {
		return err
	}
	used := false
	for _, w := range trees {
		n, _, ok := parseTaskBranch(w.Branch)
		if !ok {
			continue
		}
		start := time.Now()
		c, err := inspect(main, n, w)
		report := func(result string) error {
			line := fmt.Sprintf("%s #%d PR=%d commit=%s missing=%t elapsed=%s %s\n", time.Now().UTC().Format(time.RFC3339), n, c.pr, w.HEAD, c.missing, time.Since(start), strings.ReplaceAll(result, "\n", " "))
			fmt.Print(line)
			_, e := log.WriteString(line)
			return e
		}
		if err == nil {
			err = uniqueTree(main, n, w)
		}
		switch {
		case err != nil:
			err = report("KEEP " + err.Error())
		case !enabled():
			err = report("KEEP report only")
		case used:
			err = report("KEEP pilot limit")
		default:
			if err = report("rechecking"); err != nil {
				return err
			}
			again, e := inspect(main, n, w)
			if e == nil {
				e = uniqueTree(main, n, w)
			}
			if e != nil {
				err = report("KEEP recheck: " + e.Error())
			} else if again != c || !enabled() {
				err = report("KEEP eligibility changed")
			} else if e = c.remove(main, runGit); e != nil {
				return report("REMOVAL FAILED: " + e.Error())
			} else {
				used = true
				// Compare and delete atomically. A concurrent commit must survive.
				if _, e = git(main, "update-ref", "--no-deref", "-d", "refs/heads/"+w.Branch, w.HEAD); e != nil {
					err = report("removed worktree, retained branch: " + e.Error())
				} else if _, e = git(main, "config", "--local", "--remove-section", "branch."+w.Branch); e != nil {
					err = report("removed local worktree and branch; branch config cleanup failed: " + e.Error())
				} else {
					err = report("removed local worktree and branch")
				}
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}
