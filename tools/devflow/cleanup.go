package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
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
	apply := fs.Bool("apply", false, "remove what is safe to remove (default: report only)")
	if err := parseArgs(fs, args); err != nil {
		return err
	}
	main, err := mainRoot()
	if err != nil {
		return err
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
