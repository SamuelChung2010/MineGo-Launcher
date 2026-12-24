package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func mkIssue(num int, state string, labels ...string) *Issue {
	i := &Issue{Number: num, State: state}
	for _, l := range labels {
		i.Labels = append(i.Labels, struct {
			Name string `json:"name"`
		}{Name: l})
	}
	return i
}

// buildFakeGH compiles a small cross-platform fake `gh` binary into dir.
// It persists issue/PR state in FAKE_GH_STATE (JSON) and appends every call
// to FAKE_GH_LOG (one JSON []string per line).
func buildFakeGH(t *testing.T, dir string) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "fakegh.go")
	code := `package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
)

type fakeIssue struct {
	Number int      ` + "`json:\"number\"`" + `
	Title  string   ` + "`json:\"title\"`" + `
	State  string   ` + "`json:\"state\"`" + `
	Labels []string ` + "`json:\"labels\"`" + `
}

type fakePR struct {
	Number            int    ` + "`json:\"number\"`" + `
	State             string ` + "`json:\"state\"`" + ` // open, closed, or uppercase for devflow prsForBranch
	Merged            bool   ` + "`json:\"merged\"`" + `
	Draft             bool   ` + "`json:\"draft\"`" + `
	BaseRefName       string ` + "`json:\"baseRefName\"`" + `
	HeadRefName       string ` + "`json:\"headRefName\"`" + `
	HeadRefOid        string ` + "`json:\"headRefOid\"`" + `
	HeadRepo          string ` + "`json:\"headRepo\"`" + `
	MergedAt          string ` + "`json:\"mergedAt\"`" + `
	Body              string ` + "`json:\"body\"`" + `
	IsCrossRepository bool   ` + "`json:\"isCrossRepository\"`" + `
}

type fakeState struct {
	Issues                map[string]*fakeIssue ` + "`json:\"issues\"`" + `
	PRs                   []fakePR              ` + "`json:\"prs\"`" + `
	Comments              []string              ` + "`json:\"comments\"`" + `
	FailClose             bool                  ` + "`json:\"failClose\"`" + `
	FailComment           bool                  ` + "`json:\"failComment\"`" + `
	FailPRList            bool                  ` + "`json:\"failPRList\"`" + `
	CloseBeforeSecondView bool                  ` + "`json:\"closeBeforeSecondView\"`" + `
	MergeBeforeSecondView bool                  ` + "`json:\"mergeBeforeSecondView\"`" + `
	IssueViewCount        int                   ` + "`json:\"issueViewCount\"`" + `
}

func load(path string) fakeState {
	b, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakegh read state:", err)
		os.Exit(2)
	}
	var s fakeState
	if err := json.Unmarshal(b, &s); err != nil {
		fmt.Fprintln(os.Stderr, "fakegh decode state:", err)
		os.Exit(2)
	}
	if s.Issues == nil {
		s.Issues = map[string]*fakeIssue{}
	}
	return s
}

func save(path string, s fakeState) {
	b, _ := json.Marshal(s)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "fakegh write state:", err)
		os.Exit(2)
	}
}

func logCall(path string, args []string) {
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	b, _ := json.Marshal(args)
	f.Write(append(b, '\n'))
}

func flagVal(args []string, name string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == name {
			return args[i+1]
		}
	}
	return ""
}

func findPR(prs []fakePR, num int) *fakePR {
	for i := range prs {
		if prs[i].Number == num {
			return &prs[i]
		}
	}
	return nil
}

func main() {
	args := os.Args[1:]
	statePath := os.Getenv("FAKE_GH_STATE")
	logCall(os.Getenv("FAKE_GH_LOG"), args)
	s := load(statePath)

	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "fakegh: unexpected args:", args)
		os.Exit(2)
	}

	if args[0] == "api" {
		endpoint := ""
		paginate := slices.Contains(args, "--paginate")
		slurp := slices.Contains(args, "--slurp")
		var fields []string
		for i := 1; i < len(args); i++ {
			switch args[i] {
			case "--jq", "-q", "--method", "-X":
				i++
				continue
			case "-f", "-F":
				if i+1 < len(args) {
					fields = append(fields, args[i+1])
				}
				i++
				continue
			}
			if strings.HasPrefix(args[i], "-") {
				continue
			}
			if endpoint == "" {
				endpoint = args[i]
			}
		}
		if strings.Contains(endpoint, "/pulls?") {
			if s.FailPRList {
				fmt.Fprintln(os.Stderr, "simulated pulls list failure")
				os.Exit(1)
			}
			if slurp {
				_, rawQ, _ := strings.Cut(endpoint, "?")
				q, _ := url.ParseQuery(rawQ)
				stateFilter := strings.ToLower(q.Get("state"))
				headFilter := q.Get("head")
				if _, branch, ok := strings.Cut(headFilter, ":"); ok {
					headFilter = branch
				}
				type restHead struct {
					Ref string ` + "`json:\"ref\"`" + `
					SHA string ` + "`json:\"sha\"`" + `
				}
				type restPR struct {
					Number    int      ` + "`json:\"number\"`" + `
					State     string   ` + "`json:\"state\"`" + `
					Draft     bool     ` + "`json:\"draft\"`" + `
					MergedAt  string   ` + "`json:\"merged_at\"`" + `
					Head      restHead ` + "`json:\"head\"`" + `
					HTMLURL   string   ` + "`json:\"html_url\"`" + `
					UpdatedAt string   ` + "`json:\"updated_at\"`" + `
				}
				rows := []restPR{}
				for _, p := range s.PRs {
					st := strings.ToLower(p.State)
					merged := p.Merged || st == "merged" || p.MergedAt != ""
					restState := st
					if merged {
						restState = "closed"
					}
					if stateFilter != "" && stateFilter != "all" && restState != stateFilter {
						continue
					}
					if headFilter != "" && p.HeadRefName != headFilter {
						continue
					}
					mergedAt := p.MergedAt
					if merged && mergedAt == "" {
						mergedAt = "2026-12-24T04:00:00Z"
					}
					rows = append(rows, restPR{
						Number:   p.Number,
						State:    restState,
						Draft:    p.Draft,
						MergedAt: mergedAt,
						Head:     restHead{Ref: p.HeadRefName, SHA: p.HeadRefOid},
					})
				}
				b, _ := json.Marshal([][]restPR{rows})
				fmt.Println(string(b))
				return
			}
			limit := len(s.PRs)
			if !paginate && limit > 100 {
				limit = 100
			}
			for _, p := range s.PRs[:limit] {
				headRepo := p.HeadRepo
				if headRepo == "" && !p.IsCrossRepository {
					headRepo = "SamuelChung2010/MineGo"
				}
				baseRef := p.BaseRefName
				if baseRef == "" {
					baseRef = "main"
				}
				st := strings.ToLower(p.State)
				fmt.Printf("%d|%s|%s|%s|%s|%s\n", p.Number, st, baseRef, p.HeadRefName, headRepo, p.MergedAt)
			}
			return
		}
		if idx := strings.LastIndex(endpoint, "/pulls/"); idx >= 0 {
			numStr := endpoint[idx+len("/pulls/"):]
			num, err := strconv.Atoi(numStr)
			if err != nil {
				fmt.Fprintln(os.Stderr, "fakegh: bad PR number:", numStr)
				os.Exit(2)
			}
			p := findPR(s.PRs, num)
			if p == nil {
				fmt.Fprintln(os.Stderr, "fakegh: PR not found:", num)
				os.Exit(1)
			}
			headRepo := p.HeadRepo
			if headRepo == "<deleted>" {
				headRepo = ""
			} else if headRepo == "" && !p.IsCrossRepository {
				headRepo = "SamuelChung2010/MineGo"
			}
			baseRef := p.BaseRefName
			if baseRef == "" {
				baseRef = "main"
			}
			fmt.Println(strings.ToLower(p.State))
			fmt.Println(strconv.FormatBool(p.Merged))
			fmt.Println(strconv.FormatBool(p.Draft))
			fmt.Println(baseRef)
			fmt.Println(p.HeadRefName)
			fmt.Println(headRepo)
			fmt.Println(p.MergedAt)
			fmt.Println("---BODY---")
			fmt.Print(p.Body)
			return
		}
		if idx := strings.LastIndex(endpoint, "/issues/"); idx >= 0 {
			rest := endpoint[idx+len("/issues/"):]
			if num, ok := strings.CutSuffix(rest, "/comments"); ok {
				if _, ok := s.Issues[num]; !ok {
					fmt.Fprintln(os.Stderr, "fakegh: issue not found:", num)
					os.Exit(1)
				}
				if s.FailComment {
					fmt.Fprintln(os.Stderr, "simulated comment failure")
					os.Exit(1)
				}
				body := ""
				for _, f := range fields {
					if v, ok := strings.CutPrefix(f, "body="); ok {
						body = v
					}
				}
				s.Comments = append(s.Comments, body)
				save(statePath, s)
				fmt.Println("{}")
				return
			}
			if num, ok := strings.CutSuffix(rest, "/labels"); ok {
				is, ok := s.Issues[num]
				if !ok {
					fmt.Fprintln(os.Stderr, "fakegh: issue not found:", num)
					os.Exit(1)
				}
				var labels []string
				for _, f := range fields {
					if v, ok := strings.CutPrefix(f, "labels[]="); ok {
						labels = append(labels, v)
					}
				}
				is.Labels = labels
				save(statePath, s)
				fmt.Println("[]")
				return
			}
			is, ok := s.Issues[rest]
			if !ok {
				fmt.Fprintln(os.Stderr, "fakegh: issue not found:", rest)
				os.Exit(1)
			}
			type lbl struct{ Name string ` + "`json:\"name\"`" + ` }
			out := struct {
				Number int    ` + "`json:\"number\"`" + `
				Title  string ` + "`json:\"title\"`" + `
				State  string ` + "`json:\"state\"`" + `
				Labels []lbl  ` + "`json:\"labels\"`" + `
			}{Number: is.Number, Title: is.Title, State: strings.ToLower(is.State)}
			for _, l := range is.Labels {
				out.Labels = append(out.Labels, lbl{Name: l})
			}
			b, _ := json.Marshal(out)
			fmt.Println(string(b))
			return
		}
		fmt.Fprintln(os.Stderr, "fakegh: unsupported api endpoint:", endpoint)
		os.Exit(2)
	}

	switch args[0] + " " + args[1] {
	case "issue view":
		num := args[2]
		is, ok := s.Issues[num]
		if !ok {
			fmt.Fprintln(os.Stderr, "fakegh: issue not found:", num)
			os.Exit(1)
		}
		s.IssueViewCount++
		if s.CloseBeforeSecondView && s.IssueViewCount >= 2 {
			is.State = "CLOSED"
			is.Labels = []string{"status:done"}
		}
		if s.MergeBeforeSecondView && s.IssueViewCount >= 2 {
			is.State = "OPEN"
			is.Labels = slices.DeleteFunc(is.Labels, func(l string) bool { return strings.HasPrefix(l, "status:") })
			is.Labels = append(is.Labels, "status:merged")
			for i := range s.PRs {
				if strings.EqualFold(s.PRs[i].State, "open") {
					s.PRs[i].State = "closed"
					s.PRs[i].Merged = true
					s.PRs[i].MergedAt = "2026-12-24T04:01:00Z"
				}
			}
		}
		save(statePath, s)
		if flagVal(args, "--jq") != "" {
			fmt.Println(is.State)
			for _, l := range is.Labels {
				fmt.Println(l)
			}
			return
		}
		type lbl struct{ Name string ` + "`json:\"name\"`" + ` }
		out := struct {
			Number int    ` + "`json:\"number\"`" + `
			Title  string ` + "`json:\"title\"`" + `
			State  string ` + "`json:\"state\"`" + `
			Labels []lbl  ` + "`json:\"labels\"`" + `
		}{Number: is.Number, Title: is.Title, State: is.State}
		for _, l := range is.Labels {
			out.Labels = append(out.Labels, lbl{Name: l})
		}
		b, _ := json.Marshal(out)
		fmt.Println(string(b))

	case "issue edit":
		num := args[2]
		is, ok := s.Issues[num]
		if !ok {
			fmt.Fprintln(os.Stderr, "fakegh: issue not found:", num)
			os.Exit(1)
		}
		for i := 3; i < len(args); i++ {
			switch args[i] {
			case "--add-label":
				i++
				for _, l := range strings.Split(args[i], ",") {
					if l != "" && !slices.Contains(is.Labels, l) {
						is.Labels = append(is.Labels, l)
					}
				}
			case "--remove-label":
				i++
				for _, l := range strings.Split(args[i], ",") {
					is.Labels = slices.DeleteFunc(is.Labels, func(x string) bool { return x == l })
				}
			}
		}
		save(statePath, s)

	case "issue close":
		if s.FailClose {
			fmt.Fprintln(os.Stderr, "simulated close failure")
			os.Exit(1)
		}
		num := args[2]
		is, ok := s.Issues[num]
		if !ok {
			fmt.Fprintln(os.Stderr, "fakegh: issue not found:", num)
			os.Exit(1)
		}
		is.State = "CLOSED"
		save(statePath, s)

	case "issue comment":
		if s.FailComment {
			fmt.Fprintln(os.Stderr, "simulated comment failure")
			os.Exit(1)
		}
		body := flagVal(args, "--body")
		s.Comments = append(s.Comments, body)
		save(statePath, s)

	case "pr list":
		if s.FailPRList {
			fmt.Fprintln(os.Stderr, "simulated pr list failure")
			os.Exit(1)
		}
		stateFilter := flagVal(args, "--state")
		headFilter := flagVal(args, "--head")
		var out []fakePR
		for _, p := range s.PRs {
			if stateFilter != "" && stateFilter != "all" && !strings.EqualFold(p.State, stateFilter) {
				continue
			}
			if headFilter != "" && p.HeadRefName != headFilter {
				continue
			}
			out = append(out, p)
		}
		if out == nil {
			out = []fakePR{}
		}
		b, _ := json.Marshal(out)
		fmt.Println(string(b))

	default:
		fmt.Fprintln(os.Stderr, "fakegh: unsupported command:", args)
		os.Exit(2)
	}
}
`
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	name := "gh"
	if runtime.GOOS == "windows" {
		name = "gh.exe"
	}
	bin := filepath.Join(dir, name)
	cmd := exec.Command("go", "build", "-o", bin, src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake gh: %v\n%s", err, out)
	}
	return bin
}

type fakeIssueState struct {
	Number int      `json:"number"`
	Title  string   `json:"title"`
	State  string   `json:"state"`
	Labels []string `json:"labels"`
}

type fakePRState struct {
	Number            int    `json:"number"`
	State             string `json:"state"`
	Merged            bool   `json:"merged"`
	Draft             bool   `json:"draft"`
	BaseRefName       string `json:"baseRefName"`
	HeadRefName       string `json:"headRefName"`
	HeadRefOid        string `json:"headRefOid"`
	HeadRepo          string `json:"headRepo"`
	MergedAt          string `json:"mergedAt"`
	Body              string `json:"body"`
	IsCrossRepository bool   `json:"isCrossRepository"`
}

type fakeGHState struct {
	Issues                map[string]*fakeIssueState `json:"issues"`
	PRs                   []fakePRState              `json:"prs"`
	Comments              []string                   `json:"comments"`
	FailClose             bool                       `json:"failClose"`
	FailComment           bool                       `json:"failComment"`
	FailPRList            bool                       `json:"failPRList"`
	CloseBeforeSecondView bool                       `json:"closeBeforeSecondView"`
	MergeBeforeSecondView bool                       `json:"mergeBeforeSecondView"`
	IssueViewCount        int                        `json:"issueViewCount"`
}

func readFakeGHState(t *testing.T, path string) fakeGHState {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var s fakeGHState
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func writeFakeGHState(t *testing.T, path string, s fakeGHState) {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFakeGHLog(t *testing.T, path string) [][]string {
	t.Helper()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line == "" {
			continue
		}
		var c []string
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, c)
	}
	return calls
}

func hasGHCall(calls [][]string, verb, sub string) bool {
	for _, c := range calls {
		if len(c) >= 2 && c[0] == verb && c[1] == sub {
			return true
		}
	}
	return false
}

// hasIssueMutationCall reports whether calls contain any issue edit/close
// command, either via gh CLI subcommands or REST API (/labels, PUT/PATCH on /issues/).
func hasIssueMutationCall(calls [][]string) bool {
	if hasGHCall(calls, "issue", "edit") || hasGHCall(calls, "issue", "close") {
		return true
	}
	for _, c := range calls {
		if len(c) < 2 || c[0] != "api" {
			continue
		}
		hasLabels := false
		hasIssues := false
		isWrite := false
		for i := 1; i < len(c); i++ {
			if strings.Contains(c[i], "/labels") {
				hasLabels = true
			}
			if strings.Contains(c[i], "/issues/") {
				hasIssues = true
			}
			if (c[i] == "--method" || c[i] == "-X") && i+1 < len(c) {
				m := strings.ToUpper(c[i+1])
				if m == "PUT" || m == "PATCH" {
					isWrite = true
				}
			}
		}
		if hasLabels || (hasIssues && isWrite) {
			return true
		}
	}
	return false
}

func countGHAPICalls(calls [][]string, substr string) int {
	n := 0
	for _, c := range calls {
		if len(c) >= 2 && c[0] == "api" {
			for _, a := range c[1:] {
				if strings.Contains(a, substr) {
					n++
					break
				}
			}
		}
	}
	return n
}

func hasGHAPIPaginateCall(calls [][]string, substr string) bool {
	for _, c := range calls {
		if len(c) >= 2 && c[0] == "api" && slices.Contains(c, "--paginate") {
			for _, a := range c[1:] {
				if strings.Contains(a, substr) {
					return true
				}
			}
		}
	}
	return false
}

func findBash(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		// Prefer Git for Windows bash over the WindowsApps WSL stub.
		for _, p := range []string{
			filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "bash.exe"),
			filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Git", "bin", "bash.exe"),
		} {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
		if out, err := exec.Command("git", "--exec-path").Output(); err == nil {
			gitRoot := filepath.Dir(filepath.Dir(filepath.Dir(strings.TrimSpace(string(out)))))
			p := filepath.Join(gitRoot, "bin", "bash.exe")
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
		t.Skip("Git Bash not found on Windows")
	}
	p, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}
	return p
}

// extractTaskStatusScript reads the run block straight out of
// .github/workflows/task-status.yml so tests exercise the real workflow script.
func extractTaskStatusScript(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "task-status.yml"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	start := -1
	indent := 0
	for i, line := range lines {
		if strings.TrimSpace(line) == "run: |" {
			start = i + 1
			indent = len(line) - len(strings.TrimLeft(line, " ")) + 2
			break
		}
	}
	if start < 0 {
		t.Fatal("could not find 'run: |' block in task-status.yml")
	}
	var out []string
	for _, line := range lines[start:] {
		if strings.TrimSpace(line) == "" {
			out = append(out, "")
			continue
		}
		if len(line) < indent || strings.TrimLeft(line[:indent], " ") != "" {
			break
		}
		out = append(out, line[indent:])
	}
	return strings.Join(out, "\n") + "\n"
}

type workflowEvent struct {
	repo     string
	headRepo string
	baseRef  string
	branch   string
	action   string
	pr       int
}

func mergedPRState(num int, branch, mergedAt, body string) fakePRState {
	return fakePRState{
		Number:      num,
		State:       "closed",
		Merged:      true,
		BaseRefName: "main",
		HeadRefName: branch,
		MergedAt:    mergedAt,
		Body:        body,
	}
}

func openPRState(num int, branch string, draft bool) fakePRState {
	return fakePRState{
		Number:      num,
		State:       "open",
		Merged:      false,
		Draft:       draft,
		BaseRefName: "main",
		HeadRefName: branch,
	}
}

func runWorkflowScript(t *testing.T, bash, ghDir, script string, ev workflowEvent, state fakeGHState) (fakeGHState, [][]string, string, error) {
	t.Helper()
	stateFile := filepath.Join(t.TempDir(), "state.json")
	logFile := filepath.Join(t.TempDir(), "gh.log")
	writeFakeGHState(t, stateFile, state)

	if ev.repo == "" {
		ev.repo = "SamuelChung2010/MineGo"
	}
	if ev.headRepo == "" && ev.repo != "" {
		ev.headRepo = ev.repo
	}
	if ev.headRepo == "<deleted>" {
		ev.headRepo = ""
	}
	if ev.baseRef == "" {
		ev.baseRef = "main"
	}

	scriptFile := filepath.Join(t.TempDir(), "task-status.sh")
	if err := os.WriteFile(scriptFile, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(bash, scriptFile)
	cmd.Env = append(os.Environ(),
		"PATH="+ghDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FAKE_GH_STATE="+stateFile,
		"FAKE_GH_LOG="+logFile,
		"GH_TOKEN=fake",
		"REPO="+ev.repo,
		"HEAD_REPO="+ev.headRepo,
		"BASE_REF="+ev.baseRef,
		"BRANCH="+ev.branch,
		"ACTION="+ev.action,
		fmt.Sprintf("PR=%d", ev.pr),
	)
	out, err := cmd.CombinedOutput()
	return readFakeGHState(t, stateFile), readFakeGHLog(t, logFile), string(out), err
}

func TestTaskStatusWorkflowNoConcurrency(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "task-status.yml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "concurrency:") {
			t.Fatalf("task-status.yml must not set concurrency (pending merge events could be cancelled): %q", line)
		}
	}
}

func TestTaskStatusWorkflow(t *testing.T) {
	bash := findBash(t)
	ghDir := t.TempDir()
	buildFakeGH(t, ghDir)
	script := extractTaskStatusScript(t)

	t.Run("final merge closes issue as status:done", func(t *testing.T) {
		t.Parallel()
		st, calls, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
			branch: "task/124-merge-autoclose", action: "closed", pr: 129,
		}, fakeGHState{
			Issues: map[string]*fakeIssueState{
				"124": {Number: 124, State: "OPEN", Labels: []string{"status:review", "agent:antigravity"}},
			},
			PRs: []fakePRState{mergedPRState(129, "task/124-merge-autoclose", "2026-12-24T04:00:00Z", "")},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v\n%s", err, out)
		}
		got := st.Issues["124"]
		if got.State != "CLOSED" || !slices.Contains(got.Labels, "status:done") || slices.Contains(got.Labels, "status:review") {
			t.Fatalf("issue after merge = %+v", got)
		}
		if len(st.Comments) != 1 || !strings.Contains(st.Comments[0], "#129") {
			t.Fatalf("comments = %v", st.Comments)
		}
		if !hasGHCall(calls, "issue", "close") {
			t.Fatalf("expected gh issue close, calls=%v", calls)
		}
		if n := countGHAPICalls(calls, "/pulls/129"); n != 1 {
			t.Fatalf("expected single PR metadata request (/pulls/129), got %d: %v", n, calls)
		}
	})

	t.Run("keep-open sets status:merged without closing", func(t *testing.T) {
		t.Parallel()
		st, calls, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
			branch: "task/104-release-beta1", action: "closed", pr: 105,
		}, fakeGHState{
			Issues: map[string]*fakeIssueState{
				"104": {Number: 104, State: "OPEN", Labels: []string{"status:review", "keep-open"}},
			},
			PRs: []fakePRState{mergedPRState(105, "task/104-release-beta1", "2026-12-17T06:41:45Z", "")},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v\n%s", err, out)
		}
		got := st.Issues["104"]
		if got.State != "OPEN" || !slices.Contains(got.Labels, "status:merged") || slices.Contains(got.Labels, "status:done") || slices.Contains(got.Labels, "status:in-progress") {
			t.Fatalf("issue = %+v", got)
		}
		if hasGHCall(calls, "issue", "close") {
			t.Fatalf("must not close keep-open issue, calls=%v", calls)
		}
		if len(st.Comments) != 1 || !strings.Contains(st.Comments[0], "keep-open") || !strings.Contains(st.Comments[0], "status:merged") {
			t.Fatalf("comments = %v", st.Comments)
		}
	})

	t.Run("needs-real-machine respects strict L3 实机 template line", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name      string
			labels    []string
			body      string
			wantState string
			wantLabel string
			wantMsg   string
		}{
			{"L3 unchecked keeps open as merged", []string{"status:review", "needs-real-machine"}, "## 验证\n- [ ] L3 实机：未执行\n", "OPEN", "status:merged", "等待实机验收"},
			{"empty body keeps open as merged", []string{"status:review", "needs-real-machine"}, "", "OPEN", "status:merged", "等待实机验收"},
			{"non-template L3 line ignored", []string{"status:review", "needs-real-machine"}, "- [x] L3 测试计划已编写\n", "OPEN", "status:merged", "等待实机验收"},
			{"unchecked L3 实机 beats checked non-template L3", []string{"status:review", "needs-real-machine"}, "- [ ] L3 实机：待测\n- [x] L3 测试计划已编写\n", "OPEN", "status:merged", "等待实机验收"},
			{"ambiguous duplicate L3 实机 keeps open", []string{"status:review", "needs-real-machine"}, "- [ ] L3 实机：待测\n- [x] L3 实机：已测\n", "OPEN", "status:merged", "等待实机验收"},
			{"keep-open and unchecked L3 mention both", []string{"status:review", "keep-open", "needs-real-machine"}, "- [ ] L3 实机：待测\n", "OPEN", "status:merged", "等待实机验收"},
			{"L3 实机 checked lowercase closes", []string{"status:review", "needs-real-machine"}, "## 验证\n- [x] L3 实机：Windows 11 已验证\n", "CLOSED", "status:done", "status:done"},
			{"L3 实机 checked uppercase with bold and CRLF closes", []string{"status:review", "needs-real-machine"}, "## 验证\r\n- [X] **L3 实机**：macOS arm64\r\n", "CLOSED", "status:done", "status:done"},
			{"consistent multiple L3 实机 checked closes", []string{"status:review", "needs-real-machine"}, "- [x] L3 实机：Windows\n- [x] L3 实机：macOS\n", "CLOSED", "status:done", "status:done"},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				st, calls, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
					branch: "task/120-auto-update", action: "closed", pr: 122,
				}, fakeGHState{
					Issues: map[string]*fakeIssueState{
						"120": {Number: 120, State: "OPEN", Labels: c.labels},
					},
					PRs: []fakePRState{mergedPRState(122, "task/120-auto-update", "2026-12-24T02:58:01Z", c.body)},
				})
				if err != nil {
					t.Fatalf("unexpected error: %v\n%s", err, out)
				}
				got := st.Issues["120"]
				if got.State != c.wantState || !slices.Contains(got.Labels, c.wantLabel) {
					t.Fatalf("issue = %+v, want state=%s label=%s", got, c.wantState, c.wantLabel)
				}
				if c.wantState == "OPEN" && hasGHCall(calls, "issue", "close") {
					t.Fatalf("must not close issue, calls=%v", calls)
				}
				if len(st.Comments) != 1 || !strings.Contains(st.Comments[0], c.wantMsg) {
					t.Fatalf("comments = %v, want substring %q", st.Comments, c.wantMsg)
				}
				if strings.Contains(c.name, "both") && !strings.Contains(st.Comments[0], "keep-open") {
					t.Fatalf("expected comment to mention keep-open too, got %v", st.Comments)
				}
			})
		}
	})

	t.Run("closed without merging changes nothing", func(t *testing.T) {
		t.Parallel()
		st, calls, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
			branch: "task/050-foo", action: "closed", pr: 51,
		}, fakeGHState{
			Issues: map[string]*fakeIssueState{
				"50": {Number: 50, State: "OPEN", Labels: []string{"status:review"}},
			},
			PRs: []fakePRState{{Number: 51, State: "closed", Merged: false, BaseRefName: "main", HeadRefName: "task/050-foo"}},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v\n%s", err, out)
		}
		if hasGHCall(calls, "issue", "edit") || hasGHCall(calls, "issue", "close") || hasGHCall(calls, "issue", "comment") {
			t.Fatalf("expected no mutations: calls=%v state=%+v", calls, st)
		}
	})

	t.Run("ignores fork, deleted fork, non-main base, non-task branch, task/000", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			ev   workflowEvent
		}{
			{"fork PR", workflowEvent{headRepo: "someone/MineGo", branch: "task/050-foo", action: "closed", pr: 51}},
			{"deleted fork", workflowEvent{headRepo: "<deleted>", branch: "task/050-foo", action: "closed", pr: 51}},
			{"non-main base", workflowEvent{baseRef: "release/v1", branch: "task/050-foo", action: "closed", pr: 51}},
			{"non-task branch", workflowEvent{branch: "chore/update", action: "closed", pr: 51}},
			{"task/000", workflowEvent{branch: "task/000-bad", action: "closed", pr: 51}},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				_, calls, out, err := runWorkflowScript(t, bash, ghDir, script, c.ev, fakeGHState{
					Issues: map[string]*fakeIssueState{
						"50": {Number: 50, State: "OPEN", Labels: []string{"status:review"}},
					},
				})
				if err != nil {
					t.Fatalf("unexpected error: %v\n%s", err, out)
				}
				if len(calls) != 0 {
					t.Fatalf("expected no gh calls, got %v", calls)
				}
			})
		}
	})

	t.Run("blocked and cancelled notify coordinator without closing", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name   string
			state  string
			labels []string
			want   string
		}{
			{"open blocked", "OPEN", []string{"status:blocked"}, "status:blocked"},
			{"open blocked beats keep-open", "OPEN", []string{"status:blocked", "keep-open"}, "status:blocked"},
			{"open cancelled", "OPEN", []string{"status:cancelled"}, "status:cancelled"},
			{"closed cancelled", "CLOSED", []string{"status:cancelled"}, "status:cancelled"},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				st, calls, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
					branch: "task/070-x", action: "closed", pr: 71,
				}, fakeGHState{
					Issues: map[string]*fakeIssueState{
						"70": {Number: 70, State: c.state, Labels: c.labels},
					},
					PRs: []fakePRState{mergedPRState(71, "task/070-x", "2026-12-24T04:00:00Z", "")},
				})
				if err != nil {
					t.Fatalf("unexpected error: %v\n%s", err, out)
				}
				got := st.Issues["70"]
				if got.State != c.state || !slices.Equal(got.Labels, c.labels) {
					t.Fatalf("issue mutated unexpectedly: %+v", got)
				}
				if hasGHCall(calls, "issue", "edit") || hasGHCall(calls, "issue", "close") {
					t.Fatalf("unexpected edit/close calls: %v", calls)
				}
				if len(st.Comments) != 1 || !strings.Contains(st.Comments[0], c.want) {
					t.Fatalf("expected coordinator comment mentioning %s, got %v", c.want, st.Comments)
				}
			})
		}
	})

	t.Run("same-second merges keep open as status:merged in both directions", func(t *testing.T) {
		t.Parallel()
		const sameTS = "2026-12-17T07:01:28Z"

		t.Run("higher PR L3 checked and lower PR L3 unchecked", func(t *testing.T) {
			st := fakeGHState{
				Issues: map[string]*fakeIssueState{
					"104": {Number: 104, State: "OPEN", Labels: []string{"status:review", "needs-real-machine"}},
				},
				PRs: []fakePRState{
					mergedPRState(105, "task/104-release-beta1", sameTS, "- [ ] L3 实机：未测\n"),
					mergedPRState(106, "task/104-readme-latest", sameTS, "- [x] L3 实机：已测\n"),
				},
			}
			// Run #106 first, then #105.
			st, calls106, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
				branch: "task/104-readme-latest", action: "closed", pr: 106,
			}, st)
			if err != nil {
				t.Fatalf("PR #106: %v\n%s", err, out)
			}
			if st.Issues["104"].State != "OPEN" || !slices.Contains(st.Issues["104"].Labels, "status:merged") || hasGHCall(calls106, "issue", "close") {
				t.Fatalf("after #106 must stay OPEN/status:merged: issue=%+v calls=%v", st.Issues["104"], calls106)
			}
			if len(st.Comments) != 1 || !strings.Contains(st.Comments[0], "#105") || !strings.Contains(st.Comments[0], "coordinator") {
				t.Fatalf("expected coordinator comment mentioning #105, got %v", st.Comments)
			}

			st, calls105, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
				branch: "task/104-release-beta1", action: "closed", pr: 105,
			}, st)
			if err != nil {
				t.Fatalf("PR #105: %v\n%s", err, out)
			}
			if st.Issues["104"].State != "OPEN" || !slices.Contains(st.Issues["104"].Labels, "status:merged") || hasGHCall(calls105, "issue", "close") {
				t.Fatalf("after #105 must stay OPEN/status:merged: issue=%+v calls=%v", st.Issues["104"], calls105)
			}
			if len(st.Comments) != 2 || !strings.Contains(st.Comments[1], "#106") {
				t.Fatalf("expected coordinator comment mentioning #106, got %v", st.Comments)
			}
		})

		t.Run("lower PR L3 checked and higher PR L3 unchecked", func(t *testing.T) {
			st := fakeGHState{
				Issues: map[string]*fakeIssueState{
					"104": {Number: 104, State: "OPEN", Labels: []string{"status:review", "needs-real-machine"}},
				},
				PRs: []fakePRState{
					mergedPRState(105, "task/104-release-beta1", sameTS, "- [x] L3 实机：已测\n"),
					mergedPRState(106, "task/104-readme-latest", sameTS, "- [ ] L3 实机：未测\n"),
				},
			}
			// Run #105 first, then #106.
			st, calls105, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
				branch: "task/104-release-beta1", action: "closed", pr: 105,
			}, st)
			if err != nil {
				t.Fatalf("PR #105: %v\n%s", err, out)
			}
			if st.Issues["104"].State != "OPEN" || !slices.Contains(st.Issues["104"].Labels, "status:merged") || hasGHCall(calls105, "issue", "close") {
				t.Fatalf("after #105 must stay OPEN/status:merged: issue=%+v calls=%v", st.Issues["104"], calls105)
			}
			if len(st.Comments) != 1 || !strings.Contains(st.Comments[0], "#106") || !strings.Contains(st.Comments[0], "coordinator") {
				t.Fatalf("expected coordinator comment mentioning #106, got %v", st.Comments)
			}

			st, calls106, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
				branch: "task/104-readme-latest", action: "closed", pr: 106,
			}, st)
			if err != nil {
				t.Fatalf("PR #106: %v\n%s", err, out)
			}
			if st.Issues["104"].State != "OPEN" || !slices.Contains(st.Issues["104"].Labels, "status:merged") || hasGHCall(calls106, "issue", "close") {
				t.Fatalf("after #106 must stay OPEN/status:merged: issue=%+v calls=%v", st.Issues["104"], calls106)
			}
			if len(st.Comments) != 2 || !strings.Contains(st.Comments[1], "#105") {
				t.Fatalf("expected coordinator comment mentioning #105, got %v", st.Comments)
			}
		})
	})

	t.Run("stale and out-of-order events", func(t *testing.T) {
		t.Parallel()

		t.Run("replaying earlier #105 merge (L3 checked) does not close #104 after #106 (L3 unchecked)", func(t *testing.T) {
			st, calls, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
				branch: "task/104-release-beta1", action: "closed", pr: 105,
			}, fakeGHState{
				Issues: map[string]*fakeIssueState{
					"104": {Number: 104, State: "OPEN", Labels: []string{"status:merged", "needs-real-machine"}},
				},
				PRs: []fakePRState{
					mergedPRState(105, "task/104-release-beta1", "2026-12-17T06:41:45Z", "- [x] L3 实机：已测\n"),
					mergedPRState(106, "task/104-readme-latest", "2026-12-17T07:01:28Z", "- [ ] L3 实机：未测\n"),
				},
			})
			if err != nil {
				t.Fatalf("unexpected error: %v\n%s", err, out)
			}
			got := st.Issues["104"]
			if got.State != "OPEN" || !slices.Contains(got.Labels, "status:merged") {
				t.Fatalf("superseded PR #105 must not close #104, got %+v", got)
			}
			if hasGHCall(calls, "issue", "edit") || hasGHCall(calls, "issue", "close") || hasGHCall(calls, "issue", "comment") {
				t.Fatalf("superseded PR #105 must not mutate #104, calls=%v", calls)
			}
		})

		t.Run("replaying ready_for_review after PR #106 merged is ignored", func(t *testing.T) {
			st, calls, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
				branch: "task/104-readme-latest", action: "ready_for_review", pr: 106,
			}, fakeGHState{
				Issues: map[string]*fakeIssueState{
					"104": {Number: 104, State: "OPEN", Labels: []string{"status:merged", "needs-real-machine"}},
				},
				PRs: []fakePRState{
					mergedPRState(106, "task/104-readme-latest", "2026-12-17T07:01:28Z", "- [ ] L3 实机：未测\n"),
				},
			})
			if err != nil {
				t.Fatalf("unexpected error: %v\n%s", err, out)
			}
			got := st.Issues["104"]
			if got.State != "OPEN" || !slices.Contains(got.Labels, "status:merged") {
				t.Fatalf("stale ready event changed #104 to %+v", got)
			}
			if hasGHCall(calls, "issue", "edit") {
				t.Fatalf("stale ready event must not edit issue, calls=%v", calls)
			}
		})

		t.Run("ready_for_review interleaved with merge re-reads PR and exits", func(t *testing.T) {
			st, calls, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
				branch: "task/104-readme-latest", action: "ready_for_review", pr: 106,
			}, fakeGHState{
				Issues: map[string]*fakeIssueState{
					"104": {Number: 104, State: "OPEN", Labels: []string{"status:in-progress", "needs-real-machine"}},
				},
				PRs:                   []fakePRState{openPRState(106, "task/104-readme-latest", false)},
				MergeBeforeSecondView: true,
			})
			if err != nil {
				t.Fatalf("unexpected error: %v\n%s", err, out)
			}
			got := st.Issues["104"]
			if got.State != "OPEN" || !slices.Contains(got.Labels, "status:merged") || slices.Contains(got.Labels, "status:review") {
				t.Fatalf("interleaved ready reverted merged issue: %+v", got)
			}
			if hasGHCall(calls, "issue", "edit") {
				t.Fatalf("interleaved ready must not edit issue, calls=%v", calls)
			}
			if n := countGHAPICalls(calls, "/pulls/106"); n != 2 {
				t.Fatalf("expected 2 PR reads (initial + re-read on status:merged), got %d: %v", n, calls)
			}
		})

		t.Run("ready_for_review uses live draft flag instead of event", func(t *testing.T) {
			st, _, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
				branch: "task/085-x", action: "ready_for_review", pr: 86,
			}, fakeGHState{
				Issues: map[string]*fakeIssueState{
					"85": {Number: 85, State: "OPEN", Labels: []string{"status:review"}},
				},
				PRs: []fakePRState{openPRState(86, "task/085-x", true)},
			})
			if err != nil {
				t.Fatalf("unexpected error: %v\n%s", err, out)
			}
			if !slices.Equal(st.Issues["85"].Labels, []string{"status:in-progress"}) {
				t.Fatalf("expected live draft=true -> status:in-progress, got %+v", st.Issues["85"])
			}
		})
	})

	t.Run("pre-write re-read skips mutations if issue closed concurrently", func(t *testing.T) {
		t.Parallel()
		st, calls, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
			branch: "task/088-x", action: "closed", pr: 89,
		}, fakeGHState{
			Issues: map[string]*fakeIssueState{
				"88": {Number: 88, State: "OPEN", Labels: []string{"status:review"}},
			},
			PRs:                   []fakePRState{mergedPRState(89, "task/088-x", "2026-12-24T04:00:00Z", "")},
			CloseBeforeSecondView: true,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v\n%s", err, out)
		}
		if hasGHCall(calls, "issue", "edit") || hasGHCall(calls, "issue", "close") {
			t.Fatalf("must skip edit/close when pre-write re-read sees CLOSED, calls=%v", calls)
		}
		if st.IssueViewCount < 2 {
			t.Fatalf("expected pre-write re-read (at least 2 issue views), got %d", st.IssueViewCount)
		}
	})

	t.Run("paginated PR lookup finds open sibling PR beyond 200 and fails safe on API error", func(t *testing.T) {
		t.Parallel()
		var prs []fakePRState
		for i := 1; i <= 204; i++ {
			prs = append(prs, mergedPRState(i, fmt.Sprintf("task/%03d-other", 1000+i), "2026-12-01T00:00:00Z", ""))
		}
		prs = append(prs, mergedPRState(205, "task/200-first", "2026-12-24T04:00:00Z", ""))
		prs = append(prs, openPRState(206, "task/200-second", false))

		st, calls, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
			branch: "task/200-first", action: "closed", pr: 205,
		}, fakeGHState{
			Issues: map[string]*fakeIssueState{
				"200": {Number: 200, State: "OPEN", Labels: []string{"status:review"}},
			},
			PRs: prs,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v\n%s", err, out)
		}
		if !hasGHAPIPaginateCall(calls, "/pulls?") {
			t.Fatalf("expected gh api --paginate on /pulls?, calls=%v", calls)
		}
		if st.Issues["200"].State != "OPEN" || hasGHCall(calls, "issue", "close") {
			t.Fatalf("must keep open because PR #206 beyond 200 items is open: issue=%+v calls=%v", st.Issues["200"], calls)
		}
		if len(st.Comments) != 1 || !strings.Contains(st.Comments[0], "#206") {
			t.Fatalf("expected comment naming #206, got %v", st.Comments)
		}

		// API failure must fail the job and NOT close the issue.
		st, calls, _, err = runWorkflowScript(t, bash, ghDir, script, workflowEvent{
			branch: "task/200-first", action: "closed", pr: 205,
		}, fakeGHState{
			Issues: map[string]*fakeIssueState{
				"200": {Number: 200, State: "OPEN", Labels: []string{"status:review"}},
			},
			PRs:        []fakePRState{mergedPRState(205, "task/200-first", "2026-12-24T04:00:00Z", "")},
			FailPRList: true,
		})
		if err == nil {
			t.Fatal("expected non-zero exit when pulls API fails")
		}
		if !hasGHAPIPaginateCall(calls, "/pulls?") {
			t.Fatalf("expected gh api --paginate on /pulls? even on failure, calls=%v", calls)
		}
		if st.Issues["200"].State != "OPEN" || hasGHCall(calls, "issue", "close") {
			t.Fatalf("must not close issue on pulls API failure: %+v calls=%v", st.Issues["200"], calls)
		}
	})

	t.Run("late and duplicate events do not revert closed or done issue", func(t *testing.T) {
		t.Parallel()
		for _, ev := range []workflowEvent{
			{branch: "task/080-x", action: "ready_for_review", pr: 81},
			{branch: "task/080-x", action: "converted_to_draft", pr: 81},
			{branch: "task/080-x", action: "opened", pr: 81},
			{branch: "task/080-x", action: "reopened", pr: 81},
			{branch: "task/080-x", action: "closed", pr: 81},
		} {
			pr := openPRState(81, "task/080-x", false)
			if ev.action == "closed" {
				pr = mergedPRState(81, "task/080-x", "2026-12-24T04:00:00Z", "")
			}
			st, calls, out, err := runWorkflowScript(t, bash, ghDir, script, ev, fakeGHState{
				Issues: map[string]*fakeIssueState{
					"80": {Number: 80, State: "CLOSED", Labels: []string{"status:done"}},
				},
				PRs: []fakePRState{pr},
			})
			if err != nil {
				t.Fatalf("%s: unexpected error: %v\n%s", ev.action, err, out)
			}
			if hasGHCall(calls, "issue", "edit") || hasGHCall(calls, "issue", "close") || hasGHCall(calls, "issue", "comment") {
				t.Fatalf("%s: unexpected mutations %v", ev.action, calls)
			}
			if st.Issues["80"].State != "CLOSED" || !slices.Equal(st.Issues["80"].Labels, []string{"status:done"}) {
				t.Fatalf("%s: issue changed to %+v", ev.action, st.Issues["80"])
			}
		}

		// Late ready_for_review when issue is still OPEN but already marked status:done.
		st, calls, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
			branch: "task/080-x", action: "ready_for_review", pr: 81,
		}, fakeGHState{
			Issues: map[string]*fakeIssueState{
				"80": {Number: 80, State: "OPEN", Labels: []string{"status:done"}},
			},
			PRs: []fakePRState{openPRState(81, "task/080-x", false)},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v\n%s", err, out)
		}
		if hasGHCall(calls, "issue", "edit") || !slices.Equal(st.Issues["80"].Labels, []string{"status:done"}) {
			t.Fatalf("late event reverted open status:done: calls=%v issue=%+v", calls, st.Issues["80"])
		}
	})

	t.Run("close failure fails job and rerun finishes cleanly", func(t *testing.T) {
		t.Parallel()
		state := fakeGHState{
			Issues: map[string]*fakeIssueState{
				"90": {Number: 90, State: "OPEN", Labels: []string{"status:review"}},
			},
			PRs:       []fakePRState{mergedPRState(91, "task/090-x", "2026-12-24T04:00:00Z", "")},
			FailClose: true,
		}
		st, calls, _, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
			branch: "task/090-x", action: "closed", pr: 91,
		}, state)
		if err == nil {
			t.Fatal("expected non-zero exit when gh issue close fails")
		}
		if st.Issues["90"].State != "OPEN" || !slices.Contains(st.Issues["90"].Labels, "status:done") {
			t.Fatalf("expected OPEN + status:done after failed close, got %+v", st.Issues["90"])
		}
		if len(st.Comments) != 0 || !hasGHCall(calls, "issue", "edit") {
			t.Fatalf("unexpected state after failed close: comments=%v calls=%v", st.Comments, calls)
		}

		// Re-run once GitHub recovers.
		st.FailClose = false
		st, calls, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
			branch: "task/090-x", action: "closed", pr: 91,
		}, st)
		if err != nil {
			t.Fatalf("rerun failed: %v\n%s", err, out)
		}
		if st.Issues["90"].State != "CLOSED" || !slices.Equal(st.Issues["90"].Labels, []string{"status:done"}) {
			t.Fatalf("issue after rerun = %+v", st.Issues["90"])
		}
		if hasGHCall(calls, "issue", "edit") {
			t.Fatalf("rerun should skip redundant edit when status:done is already set, calls=%v", calls)
		}
		if len(st.Comments) != 1 {
			t.Fatalf("expected exactly 1 comment after rerun, got %v", st.Comments)
		}
	})

	t.Run("normal non-merge lifecycle", func(t *testing.T) {
		t.Parallel()
		st := fakeGHState{
			Issues: map[string]*fakeIssueState{
				"95": {Number: 95, State: "OPEN", Labels: []string{"status:in-progress"}},
			},
			PRs: []fakePRState{openPRState(96, "task/095-x", false)},
		}
		st, _, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
			branch: "task/095-x", action: "ready_for_review", pr: 96,
		}, st)
		if err != nil || !slices.Equal(st.Issues["95"].Labels, []string{"status:review"}) {
			t.Fatalf("ready_for_review: err=%v out=%s labels=%v", err, out, st.Issues["95"].Labels)
		}
		st.PRs = []fakePRState{openPRState(96, "task/095-x", true)}
		st, _, out, err = runWorkflowScript(t, bash, ghDir, script, workflowEvent{
			branch: "task/095-x", action: "converted_to_draft", pr: 96,
		}, st)
		if err != nil || !slices.Equal(st.Issues["95"].Labels, []string{"status:in-progress"}) {
			t.Fatalf("converted_to_draft: err=%v out=%s labels=%v", err, out, st.Issues["95"].Labels)
		}
	})

	t.Run("sample #104 twice merged", func(t *testing.T) {
		t.Parallel()

		t.Run("with keep-open removed before final PR #106", func(t *testing.T) {
			st := fakeGHState{
				Issues: map[string]*fakeIssueState{
					"104": {Number: 104, State: "OPEN", Labels: []string{"status:review", "keep-open"}},
				},
				PRs: []fakePRState{mergedPRState(105, "task/104-release-beta1", "2026-12-17T06:41:45Z", "")},
			}
			// First merge: PR #105 -> status:merged.
			st, _, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
				branch: "task/104-release-beta1", action: "closed", pr: 105,
			}, st)
			if err != nil {
				t.Fatalf("PR #105: %v\n%s", err, out)
			}
			if st.Issues["104"].State != "OPEN" || !slices.Contains(st.Issues["104"].Labels, "status:merged") {
				t.Fatalf("after #105: %+v", st.Issues["104"])
			}

			// Opening follow-up draft PR #106 transitions status:merged -> status:in-progress.
			st.PRs = append(st.PRs, openPRState(106, "task/104-readme-latest", true))
			st, _, out, err = runWorkflowScript(t, bash, ghDir, script, workflowEvent{
				branch: "task/104-readme-latest", action: "opened", pr: 106,
			}, st)
			if err != nil || !slices.Contains(st.Issues["104"].Labels, "status:in-progress") || slices.Contains(st.Issues["104"].Labels, "status:merged") {
				t.Fatalf("PR #106 opened draft: err=%v out=%s issue=%+v", err, out, st.Issues["104"])
			}

			// Coordinator removes keep-open before merging #106.
			st.Issues["104"].Labels = slices.DeleteFunc(st.Issues["104"].Labels, func(l string) bool { return l == "keep-open" })
			st.PRs[1] = openPRState(106, "task/104-readme-latest", false)
			st, _, out, err = runWorkflowScript(t, bash, ghDir, script, workflowEvent{
				branch: "task/104-readme-latest", action: "ready_for_review", pr: 106,
			}, st)
			if err != nil || !slices.Contains(st.Issues["104"].Labels, "status:review") {
				t.Fatalf("PR #106 ready: err=%v out=%s issue=%+v", err, out, st.Issues["104"])
			}

			st.PRs[1] = mergedPRState(106, "task/104-readme-latest", "2026-12-17T07:01:28Z", "")
			st, _, out, err = runWorkflowScript(t, bash, ghDir, script, workflowEvent{
				branch: "task/104-readme-latest", action: "closed", pr: 106,
			}, st)
			if err != nil {
				t.Fatalf("PR #106 merge: %v\n%s", err, out)
			}
			if st.Issues["104"].State != "CLOSED" || !slices.Equal(st.Issues["104"].Labels, []string{"status:done"}) {
				t.Fatalf("after #106: %+v", st.Issues["104"])
			}
		})

		t.Run("follow-up PR ready moves open status:merged directly to status:review", func(t *testing.T) {
			st, _, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
				branch: "task/104-readme-latest", action: "ready_for_review", pr: 106,
			}, fakeGHState{
				Issues: map[string]*fakeIssueState{
					"104": {Number: 104, State: "OPEN", Labels: []string{"status:merged", "keep-open"}},
				},
				PRs: []fakePRState{openPRState(106, "task/104-readme-latest", false)},
			})
			if err != nil {
				t.Fatalf("unexpected error: %v\n%s", err, out)
			}
			if !slices.Contains(st.Issues["104"].Labels, "status:review") || slices.Contains(st.Issues["104"].Labels, "status:merged") {
				t.Fatalf("expected status:review, got %+v", st.Issues["104"])
			}
		})

		t.Run("both #105 and #106 open without keep-open", func(t *testing.T) {
			st := fakeGHState{
				Issues: map[string]*fakeIssueState{
					"104": {Number: 104, State: "OPEN", Labels: []string{"status:review"}},
				},
				PRs: []fakePRState{
					mergedPRState(105, "task/104-release-beta1", "2026-12-17T06:41:45Z", ""),
					openPRState(106, "task/104-readme-latest", false),
				},
			}
			st, calls, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
				branch: "task/104-release-beta1", action: "closed", pr: 105,
			}, st)
			if err != nil {
				t.Fatalf("PR #105: %v\n%s", err, out)
			}
			if st.Issues["104"].State != "OPEN" || slices.Contains(st.Issues["104"].Labels, "status:done") {
				t.Fatalf("must stay open while #106 is open: %+v", st.Issues["104"])
			}
			if hasGHCall(calls, "issue", "close") {
				t.Fatalf("must not close while #106 is open: %v", calls)
			}
			if len(st.Comments) != 1 || !strings.Contains(st.Comments[0], "#106") {
				t.Fatalf("expected comment naming #106, got %v", st.Comments)
			}

			// Now #106 merges (no other open PR).
			st.PRs[1] = mergedPRState(106, "task/104-readme-latest", "2026-12-17T07:01:28Z", "")
			st, _, out, err = runWorkflowScript(t, bash, ghDir, script, workflowEvent{
				branch: "task/104-readme-latest", action: "closed", pr: 106,
			}, st)
			if err != nil {
				t.Fatalf("PR #106: %v\n%s", err, out)
			}
			if st.Issues["104"].State != "CLOSED" || !slices.Equal(st.Issues["104"].Labels, []string{"status:done"}) {
				t.Fatalf("after #106: %+v", st.Issues["104"])
			}
		})

		t.Run("historical closed status:merged #104 is untouched on replay", func(t *testing.T) {
			st, calls, out, err := runWorkflowScript(t, bash, ghDir, script, workflowEvent{
				branch: "task/104-readme-latest", action: "closed", pr: 106,
			}, fakeGHState{
				Issues: map[string]*fakeIssueState{
					"104": {Number: 104, State: "CLOSED", Labels: []string{"status:merged"}},
				},
				PRs: []fakePRState{mergedPRState(106, "task/104-readme-latest", "2026-12-17T07:01:28Z", "")},
			})
			if err != nil {
				t.Fatalf("replay failed: %v\n%s", err, out)
			}
			if hasGHCall(calls, "issue", "edit") || hasGHCall(calls, "issue", "close") {
				t.Fatalf("historical closed issue must not be mutated: %v", calls)
			}
			if st.Issues["104"].State != "CLOSED" || !slices.Equal(st.Issues["104"].Labels, []string{"status:merged"}) {
				t.Fatalf("historical issue changed: %+v", st.Issues["104"])
			}
		})
	})
}

func setupCleanupRepo(t *testing.T, n int, branch string) (mainDir, wtDir, tip string) {
	t.Helper()
	root := t.TempDir()
	originDir := filepath.Join(root, "origin.git")
	mainDir = filepath.Join(root, "main")
	wtDir = filepath.Join(root, "worktrees", fmt.Sprintf("%03d-test", n))

	mustGit := func(dir string, args ...string) string {
		t.Helper()
		out, err := git(dir, args...)
		if err != nil {
			t.Fatalf("git %s: %v", strings.Join(args, " "), err)
		}
		return out
	}
	mustGit(root, "init", "--bare", originDir)
	mustGit(root, "clone", originDir, mainDir)
	mustGit(mainDir, "config", "user.name", "Test")
	mustGit(mainDir, "config", "user.email", "test@example.invalid")
	if err := os.WriteFile(filepath.Join(mainDir, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(mainDir, "add", "README.md")
	mustGit(mainDir, "commit", "-m", "initial")
	mustGit(mainDir, "push", "-u", "origin", "HEAD:main")
	mustGit(mainDir, "worktree", "add", "--no-track", "-b", branch, wtDir, "HEAD")
	if err := os.WriteFile(filepath.Join(wtDir, "work.txt"), []byte("done\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(wtDir, "add", "work.txt")
	mustGit(wtDir, "commit", "-m", "task work")
	tip = mustGit(wtDir, "rev-parse", "HEAD")
	mustGit(mainDir, "worktree", "lock", "--reason", fmt.Sprintf("minego #%d agent=antigravity machine=m1", n), wtDir)
	return mainDir, wtDir, tip
}

func TestLocalCommitInPR(t *testing.T) {
	mainDir, wtDir, prHead := setupCleanupRepo(t, 127, "task/127-local-check")

	// Equal to PR head.
	in, tip, err := localCommitInPR(mainDir, "task/127-local-check", &PR{Number: 132, State: "MERGED", HeadRefOid: prHead})
	if err != nil || !in || tip != prHead {
		t.Fatalf("equal head = (%v, %s, %v), want (true, %s, nil)", in, tip, err, prHead)
	}

	// Missing PR head object -> cannot confirm (error).
	in, _, err = localCommitInPR(mainDir, "task/127-local-check", &PR{Number: 132, State: "MERGED", HeadRefOid: strings.Repeat("a", 40)})
	if err == nil || in {
		t.Fatalf("missing head = (%v, %v), want (false, non-nil err)", in, err)
	}

	// Local extra commit beyond PR head -> in=false, err=nil.
	if err := os.WriteFile(filepath.Join(wtDir, "extra.txt"), []byte("unmerged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := git(wtDir, "add", "extra.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := git(wtDir, "commit", "-m", "extra local commit"); err != nil {
		t.Fatal(err)
	}
	in, extraTip, err := localCommitInPR(mainDir, "task/127-local-check", &PR{Number: 132, State: "MERGED", HeadRefOid: prHead})
	if err != nil || in || extraTip == prHead {
		t.Fatalf("extra commit = (%v, %s, %v), want (false, !=%s, nil)", in, extraTip, err, prHead)
	}
}

func TestCleanupDecoupledFromIssue(t *testing.T) {
	ghDir := t.TempDir()
	buildFakeGH(t, ghDir)
	t.Setenv("PATH", ghDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("MINEGO_MACHINE", "m1")

	t.Run("closed done issue cleans locally without changing issue", func(t *testing.T) {
		mainDir, wtDir, tip := setupCleanupRepo(t, 124, "task/124-merge-autoclose")
		stateFile := filepath.Join(t.TempDir(), "state.json")
		logFile := filepath.Join(t.TempDir(), "gh.log")
		t.Setenv("FAKE_GH_STATE", stateFile)
		t.Setenv("FAKE_GH_LOG", logFile)
		writeFakeGHState(t, stateFile, fakeGHState{
			Issues: map[string]*fakeIssueState{
				"124": {Number: 124, State: "CLOSED", Labels: []string{"status:done"}},
			},
			PRs: []fakePRState{
				{Number: 129, State: "MERGED", HeadRefName: "task/124-merge-autoclose", HeadRefOid: tip},
			},
		})

		ok, err := cleanupOne(mainDir, mainDir, 124, true)
		if err != nil || !ok {
			t.Fatalf("cleanupOne = (%v, %v), want (true, nil)", ok, err)
		}
		if _, err := os.Stat(wtDir); !os.IsNotExist(err) {
			t.Fatalf("worktree %s still exists", wtDir)
		}
		if refExists(mainDir, "refs/heads/task/124-merge-autoclose") {
			t.Fatal("local branch still exists")
		}
		st := readFakeGHState(t, stateFile)
		calls := readFakeGHLog(t, logFile)
		if hasIssueMutationCall(calls) {
			t.Fatalf("cleanup must not edit or close issue, calls=%v", calls)
		}
		if st.Issues["124"].State != "CLOSED" || !slices.Equal(st.Issues["124"].Labels, []string{"status:done"}) {
			t.Fatalf("issue changed: %+v", st.Issues["124"])
		}
		if len(st.Comments) != 1 || !strings.Contains(st.Comments[0], "**Cleanup**") || strings.Contains(st.Comments[0], wtDir) {
			t.Fatalf("unexpected cleanup comment: %v", st.Comments)
		}
	})

	t.Run("comment failure does not fail cleanup", func(t *testing.T) {
		mainDir, wtDir, tip := setupCleanupRepo(t, 125, "task/125-comment-fail")
		stateFile := filepath.Join(t.TempDir(), "state.json")
		logFile := filepath.Join(t.TempDir(), "gh.log")
		t.Setenv("FAKE_GH_STATE", stateFile)
		t.Setenv("FAKE_GH_LOG", logFile)
		writeFakeGHState(t, stateFile, fakeGHState{
			Issues: map[string]*fakeIssueState{
				"125": {Number: 125, State: "CLOSED", Labels: []string{"status:done"}},
			},
			PRs: []fakePRState{
				{Number: 130, State: "MERGED", HeadRefName: "task/125-comment-fail", HeadRefOid: tip},
			},
			FailComment: true,
		})

		ok, err := cleanupOne(mainDir, mainDir, 125, true)
		if err != nil || !ok {
			t.Fatalf("cleanupOne should succeed despite comment failure, got (%v, %v)", ok, err)
		}
		if _, err := os.Stat(wtDir); !os.IsNotExist(err) {
			t.Fatalf("worktree %s still exists", wtDir)
		}
		if refExists(mainDir, "refs/heads/task/125-comment-fail") {
			t.Fatal("local branch still exists")
		}
		calls := readFakeGHLog(t, logFile)
		if hasIssueMutationCall(calls) {
			t.Fatalf("cleanup must not edit or close issue, calls=%v", calls)
		}
	})

	t.Run("cancelled issue with closed unmerged PR still cleans without changing issue", func(t *testing.T) {
		mainDir, wtDir, tip := setupCleanupRepo(t, 126, "task/126-cancelled")
		stateFile := filepath.Join(t.TempDir(), "state.json")
		logFile := filepath.Join(t.TempDir(), "gh.log")
		t.Setenv("FAKE_GH_STATE", stateFile)
		t.Setenv("FAKE_GH_LOG", logFile)
		writeFakeGHState(t, stateFile, fakeGHState{
			Issues: map[string]*fakeIssueState{
				"126": {Number: 126, State: "OPEN", Labels: []string{"status:cancelled"}},
			},
			PRs: []fakePRState{
				{Number: 131, State: "CLOSED", HeadRefName: "task/126-cancelled", HeadRefOid: tip},
			},
		})

		ok, err := cleanupOne(mainDir, mainDir, 126, true)
		if err != nil || !ok {
			t.Fatalf("cleanupOne = (%v, %v), want (true, nil)", ok, err)
		}
		if _, err := os.Stat(wtDir); !os.IsNotExist(err) {
			t.Fatalf("worktree %s still exists", wtDir)
		}
		st := readFakeGHState(t, stateFile)
		calls := readFakeGHLog(t, logFile)
		if hasIssueMutationCall(calls) {
			t.Fatalf("cleanup must not edit or close cancelled issue, calls=%v", calls)
		}
		if st.Issues["126"].State != "OPEN" || !slices.Equal(st.Issues["126"].Labels, []string{"status:cancelled"}) {
			t.Fatalf("cancelled issue mutated: %+v", st.Issues["126"])
		}
	})
}

func TestClassifyIssueBranch(t *testing.T) {
	merged := []PR{{Number: 10, State: "MERGED", HeadRefOid: "abc"}}
	closed := []PR{{Number: 10, State: "CLOSED"}}
	inPR := &localPRCheck{Checked: true, InPR: true, Tip: "abc", PRNumber: 10}
	extraCommits := &localPRCheck{Checked: true, InPR: false, Tip: "def123456789", PRNumber: 10}
	unconfirmed := &localPRCheck{Checked: true, Err: os.ErrNotExist, PRNumber: 10}
	prErr := errors.New("gh failed")

	cases := []struct {
		name      string
		issue     *Issue
		prs       []PR
		prErr     error
		check     *localPRCheck
		local     bool
		delivered bool
		wantKind  string
	}{
		{"closed done merged local", mkIssue(1, "CLOSED", "status:done"), merged, nil, inPR, true, true, kindDeliveredPendingCleanup},
		{"closed legacy merged local", mkIssue(2, "CLOSED", "status:merged"), merged, nil, inPR, true, true, kindDeliveredPendingCleanup},
		{"closed legacy cleanup local", mkIssue(3, "CLOSED", "status:cleanup"), merged, nil, inPR, true, true, kindDeliveredPendingCleanup},
		{"closed done with extra local commits", mkIssue(17, "CLOSED", "status:done"), merged, nil, extraCommits, true, false, "needs manual check"},
		{"closed done with unconfirmed PR head", mkIssue(18, "CLOSED", "status:done"), merged, nil, unconfirmed, true, false, "needs manual check"},
		{"closed done with PR query error", mkIssue(19, "CLOSED", "status:done"), nil, prErr, nil, true, false, "needs manual check"},
		{"open merged with PR query error", mkIssue(20, "OPEN", "status:merged"), nil, prErr, nil, true, false, "needs manual check"},
		{"open merged with keep-open", mkIssue(4, "OPEN", "status:merged", "keep-open"), merged, nil, inPR, true, false, kindWaitingFollowUp},
		{"open merged with needs-real-machine", mkIssue(5, "OPEN", "status:merged", "needs-real-machine"), merged, nil, inPR, true, false, kindWaitingFollowUp},
		{"open merged with both labels", mkIssue(14, "OPEN", "status:merged", "keep-open", "needs-real-machine"), merged, nil, inPR, true, false, kindWaitingFollowUp},
		{"open merged without labels", mkIssue(15, "OPEN", "status:merged"), merged, nil, inPR, true, false, kindWaitingFollowUp},
		{"open legacy cleanup local", mkIssue(16, "OPEN", "status:cleanup"), merged, nil, inPR, true, false, "needs manual check"},
		{"open keep-open merged local", mkIssue(6, "OPEN", "status:in-progress", "keep-open"), merged, nil, inPR, true, false, "needs manual check"},
		{"open blocked merged local", mkIssue(7, "OPEN", "status:blocked"), merged, nil, inPR, true, false, "needs manual check"},
		{"open cancelled merged local", mkIssue(8, "OPEN", "status:cancelled"), merged, nil, inPR, true, false, "needs manual check"},
		{"open review merged local", mkIssue(9, "OPEN", "status:review"), merged, nil, inPR, true, false, "needs manual check"},
		{"closed cancelled merged local", mkIssue(10, "CLOSED", "status:cancelled"), merged, nil, inPR, true, false, "needs manual check"},
		{"closed in-progress merged local", mkIssue(11, "CLOSED", "status:in-progress"), merged, nil, inPR, true, false, "needs manual check"},
		{"closed unmerged local", mkIssue(12, "CLOSED", "status:cancelled"), closed, nil, nil, true, false, "closed issue, live branch"},
		{"open ready with branch", mkIssue(13, "OPEN", "status:ready"), nil, nil, nil, true, false, "work before assignment"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ps := classifyIssueBranch(c.issue, "task/001-x", c.prs, c.prErr, c.local, "m1", c.check)
			if len(ps) != 1 {
				t.Fatalf("got %d problems: %+v", len(ps), ps)
			}
			if ps[0].kind != c.wantKind {
				t.Fatalf("kind = %q, want %q (%+v)", ps[0].kind, c.wantKind, ps[0])
			}
			delivered, manual := splitProblems(ps)
			if (len(delivered) == 1) != c.delivered || (len(manual) == 1) == c.delivered {
				t.Fatalf("splitProblems: delivered=%d manual=%d, want delivered=%v", len(delivered), len(manual), c.delivered)
			}
		})
	}

	// Noise filter drops "not pushed" and "stale branch", keeps "unpushed commits".
	filtered := filterMergedBranchNoise([]problem{
		{kind: "not pushed"},
		{kind: "stale branch"},
		{kind: "unpushed commits", detail: "1 ahead"},
	})
	if len(filtered) != 1 || filtered[0].kind != "unpushed commits" {
		t.Fatalf("filterMergedBranchNoise = %+v", filtered)
	}
}

func TestCombineLocalBranchProblems(t *testing.T) {
	merged := []PR{{Number: 10, State: "MERGED", HeadRefOid: "abc"}}
	inPR := &localPRCheck{Checked: true, InPR: true, Tip: "abc", PRNumber: 10}
	extraCommits := &localPRCheck{Checked: true, InPR: false, Tip: "def123456789", PRNumber: 10}
	unconfirmed := &localPRCheck{Checked: true, Err: os.ErrNotExist, PRNumber: 10}
	bpDeletedRemote := []problem{
		{kind: "not pushed", detail: "task/120-x", fix: "git push -u origin task/120-x"},
		{kind: "stale branch", detail: "task/120-x: last commit 5 days ago", fix: "post progress"},
	}

	hasNotPushed := func(ps []problem) bool {
		return slices.ContainsFunc(ps, func(p problem) bool {
			return p.kind == "not pushed" || strings.Contains(p.fix, "git push -u")
		})
	}

	t.Run("unconfirmed PR head suppresses git push -u and keeps manual check", func(t *testing.T) {
		ps, delivered := combineLocalBranchProblems(
			mkIssue(120, "OPEN", "status:merged", "needs-real-machine"),
			"task/120-x", merged, nil, "m1", unconfirmed, bpDeletedRemote,
		)
		if delivered {
			t.Fatal("must not be delivered")
		}
		if hasNotPushed(ps) {
			t.Fatalf("must suppress git push -u when PR head is unconfirmed: %+v", ps)
		}
		if len(ps) != 1 || ps[0].kind != "needs manual check" || !strings.Contains(ps[0].detail, "cannot confirm") {
			t.Fatalf("unexpected problems: %+v", ps)
		}
	})

	t.Run("PR query error on closed/done suppresses git push -u and keeps manual check", func(t *testing.T) {
		ps, delivered := combineLocalBranchProblems(
			mkIssue(120, "CLOSED", "status:done"),
			"task/120-x", nil, errors.New("network"), "m1", nil, bpDeletedRemote,
		)
		if delivered {
			t.Fatal("must not be delivered")
		}
		if hasNotPushed(ps) {
			t.Fatalf("must suppress git push -u on PR query error: %+v", ps)
		}
		if len(ps) != 1 || ps[0].kind != "needs manual check" || !strings.Contains(ps[0].detail, "failed to query PRs") {
			t.Fatalf("unexpected problems: %+v", ps)
		}
	})

	t.Run("PR query error on open/merged suppresses git push -u and keeps manual check", func(t *testing.T) {
		ps, delivered := combineLocalBranchProblems(
			mkIssue(120, "OPEN", "status:merged"),
			"task/120-x", nil, errors.New("auth"), "m1", nil, bpDeletedRemote[:1],
		)
		if delivered || hasNotPushed(ps) {
			t.Fatalf("unexpected delivered=%v problems=%+v", delivered, ps)
		}
		if len(ps) != 1 || ps[0].kind != "needs manual check" || !strings.Contains(ps[0].detail, "failed to query PRs") {
			t.Fatalf("unexpected problems: %+v", ps)
		}
	})

	t.Run("confirmed extra local commits still reported with push guidance", func(t *testing.T) {
		ps, delivered := combineLocalBranchProblems(
			mkIssue(120, "CLOSED", "status:done"),
			"task/120-x", merged, nil, "m1", extraCommits, bpDeletedRemote[:1],
		)
		if delivered {
			t.Fatal("must not be delivered")
		}
		if !slices.ContainsFunc(ps, func(p problem) bool {
			return p.kind == "needs manual check" && strings.Contains(p.detail, "has local commits not in merged PR")
		}) {
			t.Fatalf("expected extra-commits manual check: %+v", ps)
		}
		if !hasNotPushed(ps) {
			t.Fatalf("expected bp push finding preserved for confirmed extra commits: %+v", ps)
		}
	})

	t.Run("open/merged with confirmed PR head reports waiting follow-up without git push -u", func(t *testing.T) {
		ps, delivered := combineLocalBranchProblems(
			mkIssue(120, "OPEN", "status:merged", "keep-open"),
			"task/120-x", merged, nil, "m1", inPR, bpDeletedRemote,
		)
		if delivered || hasNotPushed(ps) {
			t.Fatalf("unexpected delivered=%v problems=%+v", delivered, ps)
		}
		if len(ps) != 1 || ps[0].kind != kindWaitingFollowUp {
			t.Fatalf("unexpected problems: %+v", ps)
		}
	})
}

func TestLocalBranchProblemsCombined(t *testing.T) {
	ghDir := t.TempDir()
	buildFakeGH(t, ghDir)
	t.Setenv("PATH", ghDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("MINEGO_MACHINE", "m1")

	mainDir, wtDir, prHead := setupCleanupRepo(t, 128, "task/128-status-combined")
	stateFile := filepath.Join(t.TempDir(), "state.json")
	t.Setenv("FAKE_GH_STATE", stateFile)

	// Remote branch does not exist (simulates GitHub deleting branch on merge),
	// so branchState produces "not pushed" with `git push -u`.
	runCheck := func(is *Issue) ([]problem, bool) {
		var bp []problem
		branchState(mainDir, "task/128-status-combined", 2, &bp)
		return localBranchProblems(mainDir, is, "task/128-status-combined", bp)
	}

	t.Run("missing PR head object reports manual check only without git push -u", func(t *testing.T) {
		writeFakeGHState(t, stateFile, fakeGHState{
			PRs: []fakePRState{
				{Number: 140, State: "MERGED", HeadRefName: "task/128-status-combined", HeadRefOid: strings.Repeat("b", 40)},
			},
		})
		ps, delivered := runCheck(mkIssue(128, "OPEN", "status:merged", "needs-real-machine"))
		if delivered {
			t.Fatal("must not be delivered")
		}
		for _, p := range ps {
			if p.kind == "not pushed" || strings.Contains(p.fix, "git push -u") {
				t.Fatalf("must not suggest git push -u: %+v", ps)
			}
		}
		if len(ps) != 1 || ps[0].kind != "needs manual check" || !strings.Contains(ps[0].detail, "cannot confirm") {
			t.Fatalf("unexpected combined problems: %+v", ps)
		}
	})

	t.Run("PR query failure reports manual check only without git push -u", func(t *testing.T) {
		writeFakeGHState(t, stateFile, fakeGHState{FailPRList: true})
		ps, delivered := runCheck(mkIssue(128, "OPEN", "status:merged"))
		if delivered {
			t.Fatal("must not be delivered")
		}
		for _, p := range ps {
			if p.kind == "not pushed" || strings.Contains(p.fix, "git push -u") {
				t.Fatalf("must not suggest git push -u on PR query failure: %+v", ps)
			}
		}
		if len(ps) != 1 || ps[0].kind != "needs manual check" || !strings.Contains(ps[0].detail, "failed to query PRs") {
			t.Fatalf("unexpected combined problems: %+v", ps)
		}
	})

	t.Run("confirmed extra local commit reports extra commits", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(wtDir, "extra.txt"), []byte("more\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := git(wtDir, "add", "extra.txt"); err != nil {
			t.Fatal(err)
		}
		if _, err := git(wtDir, "commit", "-m", "extra work"); err != nil {
			t.Fatal(err)
		}
		writeFakeGHState(t, stateFile, fakeGHState{
			PRs: []fakePRState{
				{Number: 140, State: "MERGED", HeadRefName: "task/128-status-combined", HeadRefOid: prHead},
			},
		})
		ps, delivered := runCheck(mkIssue(128, "CLOSED", "status:done"))
		if delivered {
			t.Fatal("must not be delivered")
		}
		if !slices.ContainsFunc(ps, func(p problem) bool {
			return p.kind == "needs manual check" && strings.Contains(p.detail, "has local commits not in merged PR")
		}) {
			t.Fatalf("expected extra-commits problem: %+v", ps)
		}
	})
}
