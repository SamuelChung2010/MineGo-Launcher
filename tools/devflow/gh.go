package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// ghPath finds the GitHub CLI, also where a fresh install has not reached
// the PATH of running shells yet.
func ghPath() (string, error) {
	if p, err := exec.LookPath("gh"); err == nil {
		return p, nil
	}
	if runtime.GOOS == "windows" {
		for _, p := range []string{
			filepath.Join(os.Getenv("ProgramFiles"), "GitHub CLI", "gh.exe"),
			filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "GitHub CLI", "gh.exe"),
		} {
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
		}
	}
	return "", errors.New("GitHub CLI (gh) not found: install it and run `gh auth login` (docs/WORKFLOW.md §1)")
}

func gh(dir string, args ...string) (string, error) {
	p, err := ghPath()
	if err != nil {
		return "", err
	}
	return run(dir, p, args...)
}

// Issue is the part of a GitHub issue devflow reads.
type Issue struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	State  string `json:"state"` // OPEN, CLOSED
	Body   string `json:"body"`
	URL    string `json:"url"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
	UpdatedAt string `json:"updatedAt"`
}

func (i *Issue) labelNames() []string {
	var names []string
	for _, l := range i.Labels {
		names = append(names, l.Name)
	}
	return names
}

func (i *Issue) has(label string) bool { return slices.Contains(i.labelNames(), label) }

// labelWith returns the value of the issue's first label "prefix:value".
func (i *Issue) labelWith(prefix string) string {
	for _, n := range i.labelNames() {
		if v, ok := strings.CutPrefix(n, prefix+":"); ok {
			return v
		}
	}
	return ""
}

const repoAPI = "repos/{owner}/{repo}/"

type restIssue struct {
	Issue
	HTMLURL     string          `json:"html_url"`
	Updated     string          `json:"updated_at"`
	PullRequest json.RawMessage `json:"pull_request"`
}

func (r restIssue) issue() Issue {
	i := r.Issue
	i.State = strings.ToUpper(i.State)
	i.URL, i.UpdatedAt = r.HTMLURL, r.Updated
	return i
}

func viewIssue(dir string, n int) (*Issue, error) {
	out, err := gh(dir, "api", repoAPI+"issues/"+strconv.Itoa(n))
	if err != nil {
		return nil, err
	}
	var r restIssue
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		return nil, fmt.Errorf("issue #%d: %w", n, err)
	}
	if len(r.PullRequest) > 0 || r.Number != n {
		return nil, fmt.Errorf("#%d is not an issue", n)
	}
	i := r.issue()
	return &i, nil
}

func apiList[T any](dir, path string) ([]T, error) {
	out, err := gh(dir, "api", repoAPI+path, "--paginate", "--slurp")
	if err != nil {
		return nil, err
	}
	var pages [][]T
	if err := json.Unmarshal([]byte(out), &pages); err != nil {
		return nil, fmt.Errorf("list %s: %w", path, err)
	}
	return slices.Concat(pages...), nil
}

func listIssues(dir string, args ...string) ([]Issue, error) {
	q := url.Values{"per_page": {"100"}}
	for len(args) > 0 {
		if len(args) < 2 {
			return nil, fmt.Errorf("missing value for %s", args[0])
		}
		switch args[0] {
		case "--state":
			q.Set("state", args[1])
		case "--label":
			q.Add("labels", args[1])
		default:
			return nil, fmt.Errorf("unsupported issue filter %s", args[0])
		}
		args = args[2:]
	}
	rows, err := apiList[restIssue](dir, "issues?"+q.Encode())
	if err != nil {
		return nil, err
	}
	var list []Issue
	for _, r := range rows {
		if len(r.PullRequest) == 0 {
			list = append(list, r.issue())
		}
	}
	return list, nil
}

// PR is the part of a pull request devflow reads.
type PR struct {
	Body        string `json:"body"`
	Number      int    `json:"number"`
	Title       string `json:"title"`
	State       string `json:"state"` // OPEN, CLOSED, MERGED
	IsDraft     bool   `json:"isDraft"`
	HeadRefName string `json:"headRefName"`
	HeadRefOid  string `json:"headRefOid"`
	MergedAt    string `json:"mergedAt"`
	URL         string `json:"url"`
	UpdatedAt   string `json:"updatedAt"`
}

func listPRs(dir, query string) ([]PR, error) {
	rows, err := apiList[struct {
		PR
		HTMLURL string                    `json:"html_url"`
		Updated string                    `json:"updated_at"`
		Merged  string                    `json:"merged_at"`
		Draft   bool                      `json:"draft"`
		Head    struct{ Ref, SHA string } `json:"head"`
	}](dir, "pulls?"+query+"&per_page=100")
	if err != nil {
		return nil, err
	}
	var list []PR
	for _, r := range rows {
		p := r.PR
		p.URL, p.UpdatedAt, p.MergedAt, p.IsDraft = r.HTMLURL, r.Updated, r.Merged, r.Draft
		p.HeadRefName, p.HeadRefOid = r.Head.Ref, r.Head.SHA
		p.State = strings.ToUpper(p.State)
		if p.MergedAt != "" {
			p.State = "MERGED"
		}
		list = append(list, p)
	}
	return list, nil
}

// prsForBranch returns the pull requests whose head is branch, newest first.
func prsForBranch(dir, branch string) ([]PR, error) {
	return listPRs(dir, "state=all&head={owner}:"+url.QueryEscape(branch))
}

func listOpenPRs(dir string) ([]PR, error) { return listPRs(dir, "state=open") }

// setStatus replaces all affected label families in a single PUT.
func setStatus(dir string, i *Issue, status string, add ...string) error {
	// Cleanup may pass only the previous status. Refresh the snapshot and
	// refuse to overwrite a concurrent change of status or owner.
	current, err := viewIssue(dir, i.Number)
	if err != nil {
		return err
	}
	changed := current.labelWith("status") != i.labelWith("status")
	if i.State != "" {
		changed = changed || current.State != i.State ||
			current.labelWith("agent") != i.labelWith("agent") ||
			current.labelWith("machine") != i.labelWith("machine") ||
			!slices.Equal(dependencies(current.Body), dependencies(i.Body))
	}
	if changed {
		return fmt.Errorf("#%d changed; check its assignment and retry", i.Number)
	}
	labels := append([]string{"status:" + status}, add...)
	replace := map[string]bool{}
	for _, l := range labels {
		prefix, _, _ := strings.Cut(l, ":")
		replace[prefix] = true
	}
	for _, l := range current.labelNames() {
		prefix, _, ok := strings.Cut(l, ":")
		if !ok || !replace[prefix] {
			labels = append(labels, l)
		}
	}
	args := []string{"api", repoAPI + "issues/" + strconv.Itoa(i.Number) + "/labels", "--method", "PUT"}
	for _, l := range labels {
		args = append(args, "-f", "labels[]="+l)
	}
	_, err = gh(dir, args...)
	return err
}

func comment(dir string, n int, body string) error {
	_, err := gh(dir, "api", repoAPI+"issues/"+strconv.Itoa(n)+"/comments", "--method", "POST", "-f", "body="+body)
	if err != nil {
		return fmt.Errorf("#%d labels updated but comment failed: %w", n, err)
	}
	return nil
}

var (
	depsSectionRE = regexp.MustCompile(`(?s)###\s*前置依赖[^\n]*\n(.*?)(?:\n###|\z)`)
	// depsLineRE matches the run of issue numbers a line starts with, after an
	// optional list marker: "- #12、#14 说明 #40" yields "#12、#14".
	depsLineRE = regexp.MustCompile(`^\s*(?:[-*+]\s+|\d+[.)]\s+)?((?:#\d+[\s,，、;；]*)+)`)
	issueRefRE = regexp.MustCompile(`#(\d+)`)
)

// dependencies returns the issue numbers listed under "### 前置依赖" in an
// issue body written by the task form. Only numbers at the start of a line
// (or of a list item) count; numbers inside explanations, such as
// "无（见 #3 的讨论）" or "#12（接口见 #40）", are not dependencies.
func dependencies(body string) []int {
	m := depsSectionRE.FindStringSubmatch(body)
	if m == nil {
		return nil
	}
	var deps []int
	for _, line := range strings.Split(m[1], "\n") {
		lead := depsLineRE.FindStringSubmatch(line)
		if lead == nil {
			continue
		}
		for _, r := range issueRefRE.FindAllStringSubmatch(lead[1], -1) {
			if n, err := strconv.Atoi(r[1]); err == nil && !slices.Contains(deps, n) {
				deps = append(deps, n)
			}
		}
	}
	return deps
}

// depDone reports whether a dependency counts as satisfied: its work is on
// main (merged, cleanup pending, or done).
func depDone(i *Issue) bool {
	return !i.has("status:cancelled") && (i.has("status:merged") || i.has("status:cleanup") || i.has("status:done"))
}

// writePR sends Markdown via stdin so it stays out of argv and error logs.
func writePR(dir string, number int, fields map[string]any) (int, error) {
	path, method := "pulls", "POST"
	if number != 0 {
		path += "/" + strconv.Itoa(number)
		method = "PATCH"
	}
	p, err := ghPath()
	if err != nil {
		return 0, err
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return 0, err
	}
	// A renamed origin redirects GETs, but gh cannot replay stdin on a 307.
	repo, err := gh(dir, "api", strings.TrimSuffix(repoAPI, "/"), "--jq", ".full_name")
	if err != nil {
		return 0, fmt.Errorf("resolve repository: %w", err)
	}
	cmd := exec.Command(p, "api", "repos/"+repo+"/"+path, "-X", method, "--input", "-")
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(data)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("%s %s: %w: %s", method, path, err, stderr.String())
	}
	var pr PR
	if err := json.Unmarshal(out, &pr); err != nil {
		return 0, fmt.Errorf("read PR response: %w", err)
	}
	if pr.Number <= 0 || (number != 0 && number != pr.Number) {
		return 0, errors.New("unexpected PR number in response")
	}
	return pr.Number, nil
}
