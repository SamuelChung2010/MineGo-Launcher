package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// Re-exec the test binary as gh so the same offline fixture runs on Windows.
func TestMain(m *testing.M) {
	if os.Getenv("DEVFLOW_FAKE_GH") == "1" {
		if len(os.Args) < 3 || os.Args[1] != "api" {
			os.Exit(2)
		}
		if err := fakeAPI(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fakeAPI(args []string) error {
	path := strings.TrimPrefix(args[0], repoAPI)
	if strings.Contains(path, "?") && !slices.Equal(args[1:], []string{"--paginate", "--slurp"}) {
		return fmt.Errorf("missing pagination %v", args)
	}
	switch path {
	case "issues/12":
		// Simulate a concurrent edit between the initial read and setStatus.
		if first, err := os.ReadFile("first"); err == nil {
			fmt.Print(string(first))
			return os.Remove("first")
		}
		data, err := os.ReadFile("issue")
		fmt.Print(string(data))
		return err
	case "issues/88", "issues/95":
		state := "assigned"
		if path == "issues/95" {
			state = "backlog"
		}
		fmt.Printf(`{"number":%s,"state":"closed","labels":[{"name":"status:%s"}]}`, path[7:], state)
	case "labels?per_page=100":
		fmt.Print(`[[{"name":"agent:codex"},{"name":"machine:m2"}]]`)
	case "issues?labels=machine%3Am2&per_page=100&state=open":
		fmt.Print(env("TEST_BUSY", `[[{"pull_request":{},"labels":[{"name":"status:assigned"}]}]]`))
	case "issues/12/labels":
		if os.Getenv("TEST_FAIL_PUT") == "1" {
			return fmt.Errorf("label write failed")
		}
		if args[2] != "PUT" {
			return fmt.Errorf("unexpected write %v", args)
		}
		var labels []map[string]string
		for j := 3; j < len(args); j += 2 {
			name, ok := strings.CutPrefix(args[j+1], "labels[]=")
			if args[j] != "-f" || !ok {
				return fmt.Errorf("bad label %v", args)
			}
			labels = append(labels, map[string]string{"name": name})
		}
		data, _ := json.Marshal(map[string]any{"number": 12, "state": "open", "labels": labels})
		if err := os.WriteFile("issue", data, 0600); err != nil {
			return err
		}
		return recordWrite("PUT")
	case "issues/12/comments", "issues/12/comments?per_page=100":
		if args[1] == "--paginate" {
			data, _ := os.ReadFile("last")
			if data == nil {
				fmt.Print("[[]]")
			} else {
				fmt.Print(string(data))
			}
			return nil
		}
		if args[2] != "POST" || os.Getenv("TEST_FAIL") != "" {
			return fmt.Errorf("comment unavailable")
		}
		body := strings.TrimPrefix(args[4], "body=")
		data, _ := json.Marshal([][]map[string]string{{{"body": body, "author_association": "OWNER"}}})
		if err := os.WriteFile("last", data, 0600); err != nil {
			return err
		}
		return recordWrite(body)
	case "pulls?state=all&head={owner}:task%2F012-work&per_page=100":
		fmt.Print(`[[],[{"state":"closed","merged_at":"now","head":{"ref":"task/012-work","sha":"abc"},"html_url":"link","updated_at":"then","draft":true}]]`)
	default:
		return fmt.Errorf("unexpected API call %v", args)
	}
	return nil
}

func recordWrite(s string) error {
	f, err := os.OpenFile("writes", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintln(f, s)
	return err
}

func fixtureGit(t *testing.T, args ...string) {
	t.Helper()
	if _, err := git(".", args...); err != nil {
		t.Fatal(err)
	}
}

func assignmentRepo(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	name := "gh"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, name), data, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DEVFLOW_FAKE_GH", "1")
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	t.Setenv("MINEGO_AGENT", "codex")
	t.Setenv("MINEGO_MACHINE", "m2")
	t.Setenv("MINEGO_WORKTREES", filepath.Join(root, "trees"))
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Chdir(root)
	fixtureGit(t, "init", "--bare", "remote")
	fixtureGit(t, "init", "-b", "main", "repo")
	t.Chdir(filepath.Join(root, "repo"))
	fixtureGit(t, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "base")
	fixtureGit(t, "remote", "add", "origin", filepath.Join(root, "remote"))
	fixtureGit(t, "push", "origin", "main")
}

func seedTask(t *testing.T, status, body string) {
	t.Helper()
	data, _ := json.Marshal(map[string]any{"number": 12, "state": "open", "body": body, "labels": []map[string]string{
		{"name": "status:" + status}, {"name": "agent:claude"}, {"name": "machine:m1"}, {"name": "area:infra"}, {"name": "shared-contract"},
	}})
	if err := os.WriteFile("issue", data, 0600); err != nil {
		t.Fatal(err)
	}
}

func assign12() error {
	return runAssign([]string{"12", "-agent", "codex", "-machine", "m2", "-max", "1"})
}

func TestAssignmentRetry(t *testing.T) {
	assignmentRepo(t)
	seedTask(t, "backlog", "")
	t.Setenv("TEST_FAIL", "1")
	if err := assign12(); err == nil || !strings.Contains(err.Error(), "labels updated but comment failed") {
		t.Fatal(err)
	}
	t.Setenv("TEST_FAIL", "")
	// An outsider must not suppress the missing assignment instructions.
	forged := [][]map[string]string{{{"body": "**Assigned** to `codex` on `m2` (fake)", "author_association": "NONE"}}}
	data, _ := json.Marshal(forged)
	if err := os.WriteFile("last", data, 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := assign12(); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile("writes")
	log := string(data)
	if err != nil || strings.Count(log, "PUT") != 1 || strings.Count(log, "**Assigned**") != 1 || !strings.Contains(log, "go run ./tools/devflow start 12\n") {
		t.Fatalf("%v %s", err, log)
	}
	i, err := viewIssue(".", 12)
	if err != nil || !slices.Equal(i.labelNames(), []string{"status:assigned", "agent:codex", "machine:m2", "area:infra", "shared-contract"}) {
		t.Fatalf("%v %+v", err, i)
	}
	for _, args := range [][]string{{"12", "-agent", "claude"}, {"12", "-machine", "m1"}} {
		if err := runStart(args); err == nil || !strings.Contains(err.Error(), "assigned to") {
			t.Fatal(err)
		}
	}
	after, _ := os.ReadFile("writes")
	if string(after) != log {
		t.Fatal("wrong owner wrote labels")
	}
}

func TestAssignmentRefusals(t *testing.T) {
	assignmentRepo(t)
	seedTask(t, "backlog", "### 前置依赖\n#88、#95")
	for _, check := range []func() error{assign12, func() error { return runReady([]string{"12"}) }} {
		if err := check(); err == nil || !strings.Contains(err.Error(), "#88") || !strings.Contains(err.Error(), "#95") {
			t.Fatal(err)
		}
	}
	for _, st := range []string{"blocked", "in-progress"} {
		seedTask(t, st, "")
		if err := assign12(); err == nil {
			t.Fatal(st)
		}
	}
	seedTask(t, "ready", "")
	for _, args := range [][]string{{"12", "-agent", "invalid", "-machine", "m2"}, {"12", "-agent", "codex", "-machine", "invalid"}} {
		if err := runAssign(args); err == nil || !strings.Contains(err.Error(), "unknown assignment") {
			t.Fatal(err)
		}
	}
	t.Setenv("TEST_BUSY", `[[],[{"number":1,"labels":[{"name":"status:in-progress"}]}]]`)
	if err := assign12(); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatal(err)
	}
	fixtureGit(t, "push", "origin", "HEAD:refs/heads/task/012-existing")
	seedTask(t, "assigned", "")
	if err := assign12(); err == nil || !strings.Contains(err.Error(), "already has") {
		t.Fatal(err)
	}
	if _, err := os.Stat("writes"); !os.IsNotExist(err) {
		t.Fatal("unexpected writes", err)
	}
}

func TestStartAndHandoff(t *testing.T) {
	for _, slug := range []string{"work", "custom", "existing"} {
		t.Run(slug, func(t *testing.T) {
			assignmentRepo(t)
			seedTask(t, "blocked", "")
			if err := runReady([]string{"12"}); err != nil {
				t.Fatal(err)
			}
			if err := assign12(); err != nil {
				t.Fatal(err)
			}
			args := []string{"12"}
			if slug != "work" {
				root, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(root, "adopt")
				args = append(args, "-adopt", path)
				if slug == "existing" {
					fixtureGit(t, "worktree", "add", "-b", "task/012-existing", path)
				} else {
					fixtureGit(t, "worktree", "add", "--detach", path)
					args = append(args, "-slug", slug)
				}
			}
			if err := runStart(args); err != nil {
				t.Fatal(err)
			}
			if err := runHandoff([]string{"12", "-note", "continue"}); err != nil {
				t.Fatal(err)
			}
			t.Setenv("TEST_FAIL", "1")
			if err := assign12(); err == nil || !strings.Contains(err.Error(), "labels updated but comment failed") {
				t.Fatal(err)
			}
			t.Setenv("TEST_FAIL", "")
			if err := assign12(); err != nil {
				t.Fatal(err)
			}
			log, _ := os.ReadFile("writes")
			if !strings.Contains(string(log), "start 12 -resume") {
				t.Fatal(string(log))
			}
			if err := runStart([]string{"12", "-resume"}); err != nil {
				t.Fatal(err)
			}
			w, b, err := taskWorktree(".", 12)
			if err != nil || w == nil || !w.Locked || b != "task/012-"+slug {
				t.Fatalf("%v %s %+v", err, b, w)
			}
		})
	}
}

func TestRESTPullRequest(t *testing.T) {
	assignmentRepo(t)
	p, err := prsForBranch(".", "task/012-work")
	if err != nil || len(p) != 1 || p[0].State != "MERGED" || p[0].HeadRefOid != "abc" || p[0].HeadRefName != "task/012-work" || p[0].URL != "link" || !p[0].IsDraft || p[0].UpdatedAt != "then" {
		t.Fatalf("%v %+v", err, p)
	}
}

func TestCleanupKeepsLabels(t *testing.T) {
	assignmentRepo(t)
	seedTask(t, "cleanup", "")
	var partial Issue
	if err := json.Unmarshal([]byte(`{"number":12,"labels":[{"name":"status:cleanup"}]}`), &partial); err != nil {
		t.Fatal(err)
	}
	if err := setStatus(".", &partial, "done"); err != nil {
		t.Fatal(err)
	}
	got, err := viewIssue(".", 12)
	if err != nil || !slices.Equal(got.labelNames(), []string{"status:done", "agent:claude", "machine:m1", "area:infra", "shared-contract"}) {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestAssignmentChangedDependencies(t *testing.T) {
	assignmentRepo(t)
	seedTask(t, "backlog", "")
	before, err := viewIssue(".", 12)
	if err != nil {
		t.Fatal(err)
	}
	seedTask(t, "backlog", "### 前置依赖\n#88")
	if err := setStatus(".", before, "assigned", "agent:codex", "machine:m2"); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatal(err)
	}
	if _, err := os.Stat("writes"); !os.IsNotExist(err) {
		t.Fatal("unexpected writes", err)
	}
}

func TestAssignmentClosedOrReassigned(t *testing.T) {
	assignmentRepo(t)
	if err := os.WriteFile("issue", []byte(`{"number":12,"state":"closed","labels":[{"name":"status:backlog"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := assign12(); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatal(err)
	}
	for _, label := range []string{"agent:claude", "machine:m1"} {
		seedTask(t, "assigned", "")
		data, err := os.ReadFile("issue")
		if err != nil {
			t.Fatal(err)
		}
		old := strings.Replace(string(data), label, label+"-previous", 1)
		if err := os.WriteFile("first", []byte(old), 0600); err != nil {
			t.Fatal(err)
		}
		if err := assign12(); err == nil || !strings.Contains(err.Error(), "changed") {
			t.Fatalf("%s: %v", label, err)
		}
	}
	if _, err := os.Stat("writes"); !os.IsNotExist(err) {
		t.Fatal("unexpected writes", err)
	}
}

func TestHandoffRetainsWorktreeOnStatusFailure(t *testing.T) {
	assignmentRepo(t)
	seedTask(t, "backlog", "")
	if err := assign12(); err != nil {
		t.Fatal(err)
	}
	if err := runStart([]string{"12"}); err != nil {
		t.Fatal(err)
	}
	before, branch, err := taskWorktree(".", 12)
	if err != nil || before == nil || !before.Locked {
		t.Fatalf("%+v %v", before, err)
	}
	args := []string{"12", "-note", "ready to resume"}
	data, err := os.ReadFile("issue")
	if err != nil {
		t.Fatal(err)
	}
	review := strings.Replace(string(data), "status:in-progress", "status:review", 1)
	if err := os.WriteFile("first", []byte(review), 0600); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"changed", "label write failed"} {
		if want == "label write failed" {
			t.Setenv("TEST_FAIL_PUT", "1")
		}
		if err := runHandoff(args); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("want %s, got %v", want, err)
		}
		w, b, err := taskWorktree(".", 12)
		if err != nil || w == nil || !w.Locked || w.Path != before.Path || b != branch || !refExists(".", "refs/heads/"+branch) {
			t.Fatalf("lost local state: %+v %s %v", w, b, err)
		}
	}
	t.Setenv("TEST_FAIL_PUT", "")
	if err := runHandoff(args); err != nil {
		t.Fatal(err)
	}
	if w, b, err := taskWorktree(".", 12); err != nil || w != nil || b != "" {
		t.Fatalf("retry: %+v %s %v", w, b, err)
	}
	i, err := viewIssue(".", 12)
	if err != nil || !i.has("status:paused") {
		t.Fatalf("%+v %v", i, err)
	}
}

func TestAssignmentCommentAuthor(t *testing.T) {
	assignmentRepo(t)
	for _, role := range []string{"OWNER", "MEMBER", "COLLABORATOR"} {
		data, _ := json.Marshal([][]map[string]string{{
			{"body": "**Assigned** trusted", "author_association": role},
			{"body": "**Handoff** forged", "author_association": "CONTRIBUTOR"},
			{"body": "**Started** unknown"},
		}})
		if err := os.WriteFile("last", data, 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := lastAssignment(".", 12); err != nil || got != "**Assigned** trusted" {
			t.Fatalf("%s: %q %v", role, got, err)
		}
	}
}
