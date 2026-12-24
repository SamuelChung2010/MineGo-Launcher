package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Intercept only the submit fixture's gh subprocess. Other API requests
// (including start and assignment) use the existing TestMain fixture.
func init() {
	dir := os.Getenv("DEVFLOW_SUBMIT_FIXTURE")
	if dir == "" || os.Getenv("DEVFLOW_FAKE_GH") != "1" || len(os.Args) < 3 {
		return
	}
	if os.Args[1] == "api" && os.Args[2] == repoAPI+"issues/12" {
		return
	}
	if err := mockSubmit(dir, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func mockSubmit(dir string, args []string) error {
	path := filepath.Join(dir, "pr")
	data, _ := os.ReadFile(path)
	var pr map[string]any
	if data != nil {
		if err := json.Unmarshal(data, &pr); err != nil {
			return err
		}
	}
	switch strings.Join(args, " ") {
	case "api repos/{owner}/{repo} --jq .full_name":
		fmt.Print("owner/renamed")
		return nil
	case "api " + repoAPI + "pulls?state=all&head={owner}:task%2F012-work&per_page=100 --paginate --slurp":
		if pr == nil {
			fmt.Print("[[]]")
			return nil
		}
		switch os.Getenv("TEST_PR_STATE") {
		case "edited":
			marker := filepath.Join(dir, "read")
			if _, err := os.Stat(marker); err == nil {
				pr["body"] = "review changed"
			} else if err := os.WriteFile(marker, nil, 0600); err != nil {
				return err
			}
		case "closed":
			pr["state"] = "closed"
		case "multiple":
			return json.NewEncoder(os.Stdout).Encode([][]any{{pr}, {pr}})
		}
		return json.NewEncoder(os.Stdout).Encode([][]any{{pr}})
	case "api repos/owner/renamed/pulls -X POST --input -":
		if pr != nil || os.Getenv("TEST_FAIL_CREATE") != "" {
			return fmt.Errorf("create failed")
		}
		pr = map[string]any{"state": "open", "number": 42}
		if err := json.NewDecoder(os.Stdin).Decode(&pr); err != nil {
			return err
		}
		if pr["head"] != "task/012-work" || pr["base"] != "main" {
			return fmt.Errorf("wrong branches")
		}
		pr["head"] = map[string]string{"ref": "task/012-work"}
	case "api repos/owner/renamed/pulls/42 -X PATCH --input -":
		if err := json.NewDecoder(os.Stdin).Decode(&pr); err != nil {
			return err
		}
	case "pr ready 42":
		if pr["draft"] != true {
			return fmt.Errorf("already ready")
		}
		pr["draft"] = false
	default:
		return fmt.Errorf("unexpected gh %v", args)
	}
	data, err := json.Marshal(pr)
	if err != nil {
		return err
	}
	fmt.Print(string(data))
	return os.WriteFile(path, data, 0600)
}

func submitRepo(t *testing.T) string {
	t.Helper()
	template, err := os.ReadFile("../../.github/pull_request_template.md")
	if err != nil {
		t.Fatal(err)
	}
	assignmentRepo(t)
	seedTask(t, "ready", "")
	if err := assign12(); err != nil {
		t.Fatal(err)
	}
	if err := runStart([]string{"12"}); err != nil {
		t.Fatal(err)
	}
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEVFLOW_SUBMIT_FIXTURE", dir)
	t.Chdir(filepath.Join(os.Getenv("MINEGO_WORKTREES"), "012-work"))
	if err := runSubmit([]string{"12"}); err == nil || !strings.Contains(err.Error(), "no new commits") {
		t.Fatal(err)
	}
	if err := os.Mkdir(".github", 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".github/pull_request_template.md", template, 0600); err != nil {
		t.Fatal(err)
	}
	if err := runSubmit([]string{"12"}); err == nil || !strings.Contains(err.Error(), "dirty") {
		t.Fatal(err)
	}
	fixtureGit(t, "add", ".github")
	fixtureGit(t, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "result")
	return filepath.Join(dir, "pr")
}

func TestSubmitRetry(t *testing.T) {
	path := submitRepo(t)
	args := []string{"12", "-changes", "summary", "-verification", "not run: offline"}
	for _, bad := range [][]string{{"12"}, {"13"}, args[:3], {"12", "-changes", "Fixes #12", "-verification", "pending"}} {
		if err := runSubmit(bad); err == nil {
			t.Fatal(bad)
		}
	}
	if err := runSubmit(append(args, "-dry-run")); err != nil {
		t.Fatal(err)
	}
	count := func() string {
		x, err := git(".", "rev-list", "--count", "origin/task/012-work..HEAD")
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	if count() != "1" {
		t.Fatal("unexpected push")
	}
	t.Setenv("TEST_FAIL_CREATE", "1")
	if err := runSubmit(args); err == nil || !strings.Contains(err.Error(), "push succeeded") || count() != "0" {
		t.Fatal(err)
	}
	t.Setenv("TEST_FAIL_CREATE", "")
	if err := runSubmit(args); err != nil {
		t.Fatal(err)
	}
	// task-status.yml moves an open, non-draft PR to review.
	issue := filepath.Join(filepath.Dir(path), "issue")
	raw, err := os.ReadFile(issue)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(issue, []byte(strings.Replace(string(raw), "status:in-progress", "status:review", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runSubmit(args); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var pr struct {
		Title, Body string
		Draft       bool
	}
	if err := json.Unmarshal(data, &pr); err != nil {
		t.Fatal(err)
	}
	if pr.Draft || pr.Title != "#12: result" {
		t.Fatal(pr)
	}
	for _, line := range []string{"Refs #12", "- **Agent**: codex", "- **Machine**: m2", "- **Worktree**: 012-work", "summary", "not run: offline", "- [ ] L3 实机："} {
		if !strings.Contains(pr.Body, "\n"+line) {
			t.Fatal(pr.Body)
		}
	}
	for _, state := range []string{"closed", "multiple"} {
		t.Setenv("TEST_PR_STATE", state)
		if err := runSubmit(args); err == nil || !strings.Contains(strings.ToLower(err.Error()), state) {
			t.Fatal(err)
		}
	}
}

func TestSubmitDraft(t *testing.T) {
	path := submitRepo(t)
	file := path + ".md"
	if err := os.WriteFile(file, []byte("offline checks"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runSubmit([]string{"12", "-draft", "-changes-file", file, "-verification-file", file}); err != nil {
		t.Fatal(err)
	}
	read := func() map[string]any {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var pr map[string]any
		if err := json.Unmarshal(data, &pr); err != nil {
			t.Fatal(err)
		}
		return pr
	}
	pr := read()
	body := pr["body"].(string) + "\r\n- **Agent**: reviewer\r\n- 审核：通过\r\n"
	if pr["draft"] != true || strings.Count(body, "offline checks") != 2 {
		t.Fatal(pr)
	}
	pr["body"] = strings.Replace(body, "Machine**: m2", "Machine**: m1", 1)
	data, err := json.Marshal(pr)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_PR_STATE", "edited")
	if err := runSubmit([]string{"12"}); err == nil || !strings.Contains(err.Error(), "PR changed") {
		t.Fatal(err)
	}
	t.Setenv("TEST_PR_STATE", "")
	if err := runSubmit([]string{"12", "-title", "updated"}); err != nil {
		t.Fatal(err)
	}
	pr = read()
	if pr["draft"] != false || pr["body"] != body || pr["title"] != "#12: updated" {
		t.Fatal(pr)
	}
}

func TestSubmitDraftCIConcurrency(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	// Both events use the same PR ref. A late draft synchronize must not
	// cancel ready_for_review, but newer pushes to a ready PR still should.
	for _, line := range []string{
		"group: ci-${{ github.workflow }}-${{ github.ref }}-${{ github.event.pull_request.draft }}",
		"cancel-in-progress: ${{ github.ref != 'refs/heads/main' }}",
	} {
		if !strings.Contains(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n  "+line+"\n") {
			t.Errorf("missing CI concurrency rule: %s", line)
		}
	}
}

func TestSubmitDivergedRemote(t *testing.T) {
	path := submitRepo(t)
	const ref = "refs/heads/task/012-work"
	// Publish a sibling of the local commit from the same base.
	other, err := git(".", "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit-tree", "HEAD^{tree}", "-p", "HEAD^", "-m", "remote change")
	if err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, "push", "origin", other+":"+ref)
	err = runSubmit([]string{"12", "-changes", "local", "-verification", "offline"})
	if err == nil || !strings.Contains(err.Error(), "push failed") {
		t.Fatalf("expected push refusal, got %v", err)
	}
	remote, err := git(".", "ls-remote", "origin", ref)
	if err != nil || remote != other+"\t"+ref {
		t.Fatalf("unexpected remote %q: %v", remote, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("unexpected PR after rejected push: %v", err)
	}
}

func TestSubmitL3Checkbox(t *testing.T) {
	s := submission{root: "../..", n: 12, agent: "codex", machine: "m2", tree: "012-work"}
	for _, line := range []string{"- [x] L3 实机: Windows", " * [X] **L3 实机**：通过", "- [ ] L3 实机：未执行", "- [x] **L3 实机**"} {
		body, err := s.newBody("summary", line)
		if err != nil || !strings.Contains(body, line) || strings.Count(body, "L3 实机") != 1 {
			t.Fatalf("%q: %v\n%s", line, err, body)
		}
	}
	body, err := s.newBody("summary", "- [x] L3 实机说明")
	if err != nil || !strings.Contains(body, "- [ ] L3 实机：") {
		t.Fatalf("lost template checkbox: %v\n%s", err, body)
	}
}

func TestSubmitAuthorFileEncoding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "input.md")
	for _, tc := range []struct{ input, want string }{
		{"验证", "验证"}, {"\uFEFF验证\r\n", "验证"}, {"\xff\xfeT\x00", ""}, {"\x80", ""}, {"\uFEFF", ""},
	} {
		if err := os.WriteFile(path, []byte(tc.input), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := authorText("verification", "", path)
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%q: got %q, %v", tc.input, got, err)
		}
	}
}
