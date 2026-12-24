package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

type submission struct {
	inReview                                bool
	n                                       int
	root, branch, sha, agent, machine, tree string
}

func checkSubmission(n int) (submission, error) {
	s := submission{n: n, agent: env("MINEGO_AGENT", "")}
	main, err := mainRoot()
	if err != nil {
		return s, err
	}
	s.machine = machineID(main)
	wt, b, err := taskWorktree(main, n)
	if err != nil {
		return s, err
	}
	root, err := git(".", "rev-parse", "--show-toplevel")
	if err != nil {
		return s, err
	}
	if wt == nil || !samePath(root, wt.Path) || samePath(root, main) || !wt.Locked {
		return s, fmt.Errorf("run submit in the locked task worktree for #%d", n)
	}
	s.root, s.branch, s.sha = root, b, wt.HEAD
	s.tree = worktreeRef(b, root, worktreesRoot(main))
	if !regexp.MustCompile(`^(claude|codex|antigravity|minimax|human)$`).MatchString(s.agent) || !regexp.MustCompile(`^m[0-9]+$`).MatchString(s.machine) {
		return s, errors.New("set MINEGO_AGENT and machine ID")
	}
	for key, value := range map[string]string{"issue": strconv.Itoa(n), "agent": s.agent, "machine": s.machine} {
		if branchMeta(main, b, key) != value {
			return s, fmt.Errorf("%s does not match registered branch %s", key, b)
		}
	}
	dirty, err := dirtyFiles(root)
	if err != nil {
		return s, err
	}
	if len(dirty) > 0 {
		return s, errors.New("dirty worktree: commit or move changes before submitting")
	}
	count, err := git(root, "rev-list", "--count", "origin/main.."+s.sha)
	if err != nil {
		return s, err
	}
	if count == "0" {
		return s, errors.New("no new commits relative to origin/main")
	}
	is, err := viewIssue(main, n)
	if err != nil {
		return s, err
	}
	for _, family := range []string{"status:", "agent:", "machine:"} {
		count := 0
		for _, label := range is.labelNames() {
			if strings.HasPrefix(label, family) {
				count++
			}
		}
		if count != 1 {
			return s, fmt.Errorf("#%d needs exactly one %s label", n, family)
		}
	}
	s.inReview = is.has("status:review")
	if is.State != "OPEN" || (!is.has("status:in-progress") && !s.inReview) || !is.has("agent:"+s.agent) || !is.has("machine:"+s.machine) {
		return s, fmt.Errorf("#%d is not active for %s on %s", n, s.agent, s.machine)
	}
	return s, nil
}

func authorText(name, value, file string) (string, error) {
	if file != "" {
		if value != "" {
			return "", fmt.Errorf("choose either -%s or -%s-file", name, name)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("read %s: %w", name, err)
		}
		if !utf8.Valid(data) {
			return "", fmt.Errorf("-%s-file must be UTF-8; save the file as UTF-8 and retry", name)
		}
		value = strings.TrimPrefix(string(data), "\uFEFF")
	}
	if strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("provide -%s or -%s-file (report unexecuted checks and why)", name, name)
	}
	return strings.TrimSpace(value), nil
}

// Refresh only the four task lines. Leave every byte after the task section
// alone, including CRLF, reviewer edits and any repeated field names.
func (s submission) record(body string) (string, error) {
	lines := strings.Split(body, "\n")
	fields := []string{"Refs #", "- **Agent**: ", "- **Machine**: ", "- **Worktree**: "}
	values := []string{strconv.Itoa(s.n), s.agent, s.machine, s.tree}
	seen := map[string]bool{}
	for i, line := range lines {
		if strings.HasPrefix(line, "## ") && strings.TrimSpace(line) != "## 任务" {
			break
		}
		for j, prefix := range fields {
			if strings.HasPrefix(line, prefix) {
				if seen[prefix] {
					return "", fmt.Errorf("duplicate task field %s", prefix)
				}
				seen[prefix] = true
				lines[i] = prefix + values[j]
				if strings.HasSuffix(line, "\r") {
					lines[i] += "\r"
				}
			}
		}
	}
	if len(seen) != len(fields) {
		return "", errors.New("incomplete task header: restore the PR template fields before submitting")
	}
	result := strings.Join(lines, "\n")
	if regexp.MustCompile(fmt.Sprintf(`(?i)(close[sd]?|fix(e[sd])?|resolve[sd]?)\s+#%d([^0-9]|$)`, s.n)).MatchString(result) {
		return "", fmt.Errorf("remove closing keywords for #%d; use Refs", s.n)
	}
	return result, nil
}

func (s submission) newBody(changes, verification string) (string, error) {
	data, err := os.ReadFile(filepath.Join(s.root, ".github", "pull_request_template.md"))
	if err != nil {
		return "", fmt.Errorf("read PR template: %w", err)
	}
	before, rest, ok := strings.Cut(strings.ReplaceAll(string(data), "\r\n", "\n"), "## 改了什么\n")
	_, checks, found := strings.Cut(rest, "## 验证（只勾选实际执行过的）\n")
	if !ok || !found {
		return "", errors.New("unexpected PR template sections")
	}
	// Match task-status.yml's L3 checkbox one line at a time. Appending a
	// second L3 checkbox would make the real-machine result ambiguous.
	if regexp.MustCompile(`(?m)^[[:blank:]]*[-*][[:blank:]]+\[[ xX]\][[:blank:]]+\**L3[[:blank:]]+实机\**([[:space:]]|:|：|$)`).MatchString(verification) {
		_, review, ok := strings.Cut(checks, "## 审查记录")
		if !ok {
			return "", errors.New("missing review section")
		}
		checks = "## 审查记录" + review
	}
	return s.record(before + "## 改了什么\n\n" + changes + "\n\n## 验证（只勾选实际执行过的）\n\n" + verification + "\n\n" + strings.TrimLeft(checks, "\n"))
}

func runSubmit(args []string) error {
	fs := flag.NewFlagSet("submit", flag.ContinueOnError)
	title := fs.String("title", "", "result (default: commit subject or existing PR title)")
	changes := fs.String("changes", "", "author's change summary")
	changesFile := fs.String("changes-file", "", "change summary file")
	verification := fs.String("verification", "", "author's verification results")
	verificationFile := fs.String("verification-file", "", "verification results file")
	draft := fs.Bool("draft", false, "create or keep a draft")
	dry := fs.Bool("dry-run", false, "preview without pushing or writing to GitHub")
	if err := parseArgs(fs, args); err != nil {
		return err
	}
	n, err := issueArg(fs)
	if err != nil {
		return err
	}
	s, err := checkSubmission(n)
	if err != nil {
		return err
	}
	prs, err := prsForBranch(s.root, s.branch)
	if err != nil {
		return err
	}
	var pr PR
	var body string
	switch len(prs) {
	case 0:
		if s.inReview {
			return fmt.Errorf("#%d is in review but has no matching PR", n)
		}
		summary, err := authorText("changes", *changes, *changesFile)
		if err != nil {
			return err
		}
		results, err := authorText("verification", *verification, *verificationFile)
		if err != nil {
			return err
		}
		body, err = s.newBody(summary, results)
		if err != nil {
			return err
		}
		if *title == "" {
			*title, err = git(s.root, "log", "-1", "--format=%s", s.sha)
			if err != nil {
				return err
			}
		}
	case 1:
		pr = prs[0]
		if pr.State != "OPEN" || pr.HeadRefName != s.branch || pr.Number <= 0 {
			return fmt.Errorf("PR #%d is %s or mismatched; refusing submit", pr.Number, pr.State)
		}
		if *title == "" {
			*title = pr.Title
		}
		if *changes != "" || *changesFile != "" || *verification != "" || *verificationFile != "" {
			fmt.Println("existing PR: keeping author text; creation inputs ignored")
		}
		body, err = s.record(pr.Body)
		if err != nil {
			return err
		}
	default:
		return fmt.Errorf("multiple PRs match %s; resolve ambiguity first", s.branch)
	}
	prefix := fmt.Sprintf("#%d: ", n)
	result := strings.TrimSpace(strings.TrimPrefix(*title, prefix))
	if result == "" || strings.ContainsAny(result, "\r\n") {
		return errors.New("provide a single-line -title")
	}
	fields := map[string]any{}
	if prefix+result != pr.Title {
		fields["title"] = prefix + result
	}
	if body != pr.Body {
		fields["body"] = body
	}
	if pr.Number == 0 {
		fields["head"], fields["base"], fields["draft"] = s.branch, "main", *draft
	}
	ready := pr.IsDraft && !*draft
	if *dry {
		fmt.Printf("dry run: push %s to origin/%s; PR #%d (0=create), draft=%t ready=%t\n%s%s\n\n%s\n", s.sha, s.branch, pr.Number, *draft, ready, prefix, result, body)
		return nil
	}
	if _, err := git(s.root, "push", "origin", s.sha+":refs/heads/"+s.branch); err != nil {
		return fmt.Errorf("push failed; PR untouched: %w", err)
	}
	fmt.Printf("pushed %s to origin/%s\n", s.sha, s.branch)
	// A push can take long enough for someone to edit the review record
	// or open a PR. Recheck the fields we depend on before any GitHub write.
	if len(fields) > 0 || ready {
		latest, err := prsForBranch(s.root, s.branch)
		if err != nil {
			return fmt.Errorf("push succeeded; recheck PR before retrying: %w", err)
		}
		if len(latest) != len(prs) || (len(latest) == 1 && !sameSubmitPR(pr, latest[0])) {
			return errors.New("push succeeded; PR changed during push, review it and rerun submit")
		}
	}
	number := pr.Number
	if len(fields) > 0 {
		number, err = writePR(s.root, number, fields)
		if err != nil {
			return fmt.Errorf("push succeeded; PR write failed (rerun submit): %w", err)
		}
	}
	fmt.Printf("PR #%d up to date: %s%s\n", number, prefix, result)
	if ready {
		if _, err := gh(s.root, "pr", "ready", strconv.Itoa(number)); err != nil {
			return fmt.Errorf("push and PR update succeeded; ready failed (rerun submit): %w", err)
		}
		fmt.Printf("PR #%d ready for review\n", number)
	}
	return nil
}

// A new head SHA and timestamp are expected after pushing.
func sameSubmitPR(a, b PR) bool {
	return a.Number == b.Number && a.HeadRefName == b.HeadRefName && a.State == b.State &&
		a.IsDraft == b.IsDraft && a.Title == b.Title && a.Body == b.Body
}
