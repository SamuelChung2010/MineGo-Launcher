package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeAuto(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

// A standalone gh fixture keeps real git operations offline, including L3.
func autoRepo(t *testing.T) (string, string) {
	t.Helper()
	assignmentRepo(t)
	main, err := mainRoot()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MINEGO_WORKTREES", "")
	writeAuto(t, "held.txt", "committed")
	writeAuto(t, "other.txt", "committed")
	fixtureGit(t, "add", "held.txt", "other.txt")
	fixtureGit(t, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "fixture files")
	fixtureGit(t, "push", "origin", "main")
	seedTask(t, "ready", "")
	if err := assign12(); err != nil {
		t.Fatal(err)
	}
	if err := runStart([]string{"12"}); err != nil {
		t.Fatal(err)
	}
	path := standardPath(main, "task/012-work")
	tip, err := git(path, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_AUTO_TIP", tip)
	bin := t.TempDir()
	src := filepath.Join(bin, "fake.go")
	writeAuto(t, src, `package main
import("os";"fmt";"strings";"time")
func main(){
 mode:=os.Getenv("TEST_AUTO")
 path:=os.Args[2]
 switch{
 case strings.HasSuffix(path,"issues/11"):os.Exit(1)
 case strings.Contains(path,"issues/"):
 n:=strings.Split(path,"issues/")[1]
 state,label:="closed","done"
 if mode=="active"{state="open"}
 if mode=="pending"{label="merged"}
 fmt.Printf("{\"number\":%s,\"state\":%q,\"labels\":[{\"name\":\"status:%s\"}]}",n,state,label)
 case strings.Contains(path,"state=open"):
 if mode=="other"{fmt.Print("[[{\"number\":77,\"head\":{\"ref\":\"task/012-other\"}}]]")}else{fmt.Print("[[]]")}
 case strings.Contains(path,"state=all"):
 ref:="task/012-work"
 if strings.Contains(path,"013-work"){ref="task/013-work"}
 sha,base,date:=os.Getenv("TEST_AUTO_TIP"),"main","2020-01-01T00:00:00Z"
 switch mode{case "tip":sha="different";case "base":base="next";case "recent":date=time.Now().Add(-23*time.Hour).UTC().Format(time.RFC3339);case "unmerged":date=""}
 fmt.Printf("[[{\"number\":44,\"state\":\"closed\",\"merged_at\":%q,\"head\":{\"ref\":%q,\"sha\":%q,\"repo\":{\"id\":1}},\"base\":{\"ref\":%q,\"repo\":{\"id\":1}}}]]",date,ref,sha,base)
 default:os.Exit(2)
 }
}`)
	name := "gh"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", filepath.Join(bin, name), src).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TEST_AUTO", "")
	return main, path
}

func tree12(t *testing.T, main string) Worktree {
	t.Helper()
	w, _, err := taskWorktree(main, 12)
	if err != nil || w == nil || !w.Locked || w.Reason != "minego #12 agent=codex machine=m2" || !refExists(main, "refs/heads/task/012-work") {
		t.Fatalf("expected locked task: %+v %v", w, err)
	}
	return *w
}

func TestAutoGuards(t *testing.T) {
	main, path := autoRepo(t)
	w := tree12(t, main)
	c, err := inspect(main, 12, w)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"active", "pending", "tip", "base", "recent", "unmerged", "other"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("TEST_AUTO", mode)
			if _, err := inspect(main, 12, w); err == nil {
				t.Fatal("accepted", mode)
			}
			tree12(t, main)
		})
	}
	t.Run("working directory", func(t *testing.T) {
		t.Chdir(path)
		if _, e := inspect(main, 12, w); e == nil {
			t.Fatal("current directory accepted")
		}
	})
	fixtureGit(t, "-C", path, "update-index", "--assume-unchanged", "held.txt")
	if e := checkFiles(path, c.admin); e == nil {
		t.Fatal("assume-unchanged accepted")
	}
	fixtureGit(t, "-C", path, "update-index", "--no-assume-unchanged", "held.txt")
	for _, change := range []func(*Worktree){
		func(x *Worktree) { x.Path = main }, func(x *Worktree) { x.Path = t.TempDir() }, func(x *Worktree) { x.Locked = false }, func(x *Worktree) { x.Reason = "foreign" },
	} {
		x := w
		change(&x)
		if _, err := inspect(main, 12, x); err == nil {
			t.Fatal(x)
		}
	}
	// A junction must be refused even when it resolves to a clean tree.
	link := filepath.Join(t.TempDir(), "alias")
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", link, path).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	} else if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if plainDir(link) == nil {
		t.Fatal("accepted redirected directory")
	}
	receipt := filepath.Join(c.admin, "minego-created")
	writeAuto(t, receipt, "")
	if _, err := inspect(main, 12, w); err == nil {
		t.Fatal("adopted")
	}
	writeAuto(t, receipt, w.Branch)
	for _, name := range []string{"MERGE_HEAD", "rebase-apply", "index.lock", "BISECT_START"} {
		f := filepath.Join(c.admin, name)
		writeAuto(t, f, "")
		if err := c.checkLocal(main); err == nil {
			t.Fatal(name)
		}
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
	writeAuto(t, filepath.Join(main, ".git", "info", "exclude"), "ignored\n")
	for _, file := range []string{"ignored", "untracked", "tracked"} {
		f := filepath.Join(path, file)
		writeAuto(t, f, "one")
		if file == "tracked" {
			fixtureGit(t, "-C", path, "add", file)
		}
		if err := c.checkLocal(main); err == nil {
			t.Fatal(file)
		}
		if file == "tracked" {
			fixtureGit(t, "-C", path, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", "tracked")
			writeAuto(t, f, "two")
			if err := checkFiles(path, c.admin); err == nil {
				t.Fatal("unstaged")
			}
			if _, err := inspect(main, 12, tree12(t, main)); err == nil {
				t.Fatal("extra local commit")
			}
		} else if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAutoRollback(t *testing.T) {
	main, path := autoRepo(t)
	c, err := inspect(main, 12, tree12(t, main))
	if err != nil {
		t.Fatal(err)
	}
	for _, fail := range []string{"move", "remove"} {
		called := false
		err := c.remove(main, func(dir string, args ...string) (string, error) {
			if args[1] == fail {
				called = true
				return "", fmt.Errorf("injected %s failure", fail)
			}
			return git(dir, args...)
		})
		if err == nil || !called || tree12(t, main).Path != path {
			t.Fatalf("%s: %v", fail, err)
		}
		if err := c.checkLocal(main); err != nil {
			t.Fatal(err)
		}
	}
}

func runPilot(t *testing.T) {
	t.Helper()
	if err := runCleanup([]string{"-auto"}); err != nil {
		t.Fatal(err)
	}
}

func TestAutoPilot(t *testing.T) {
	main, path := autoRepo(t)
	runPilot(t)
	tree12(t, main)
	writeAuto(t, filepath.Join(main, ".devflow", "cleanup-auto"), "off")
	runPilot(t)
	tree12(t, main)
	writeAuto(t, filepath.Join(main, ".devflow", "cleanup-auto"), "on")
	addPilotTree(t, main, 11)
	addPilotTree(t, main, 13)
	verifyPilot(t, main, path)
}

func addPilotTree(t *testing.T, main string, n int) {
	t.Helper()
	b := taskBranch(n, "work")
	p := standardPath(main, b)
	fixtureGit(t, "worktree", "add", "-b", b, p, "HEAD")
	fixtureGit(t, "worktree", "lock", "--reason", fmt.Sprintf("minego #%d agent=codex machine=m2", n), p)
	for k, v := range map[string]string{"issue": fmt.Sprint(n), "agent": "codex", "machine": "m2"} {
		if err := setBranchMeta(main, b, k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := recordStart(main, p, b); err != nil {
		t.Fatal(err)
	}
}

func verifyPilot(t *testing.T, main, path string) {
	t.Helper()
	runPilot(t)
	if runtime.GOOS != "windows" {
		tree12(t, main)
		return
	}
	if gone, _ := absent(path); !gone || refExists(main, "refs/heads/task/012-work") || !refExists(main, "refs/heads/task/013-work") || !refExists(main, "refs/heads/task/011-work") {
		t.Fatal("pilot limit or isolation")
	}
	if branchMeta(main, "task/012-work", "issue") != "" {
		t.Fatal("stale branch config")
	}
	if out, err := git(main, "ls-remote", "origin", "refs/heads/task/012-work"); err != nil || out == "" {
		t.Fatal("remote changed", err)
	}
	p := standardPath(main, "task/013-work")
	writeAuto(t, filepath.Join(p, "staged"), "local")
	fixtureGit(t, "-C", p, "add", "staged")
	if err := os.Rename(p, p+"-held"); err != nil {
		t.Fatal(err)
	}
	runPilot(t)
	if !refExists(main, "refs/heads/task/013-work") {
		t.Fatal("lost staged changes")
	}
	if err := os.Rename(p+"-held", p); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, "-C", p, "restore", "--staged", "staged")
	if err := os.Rename(p, p+"-offline"); err != nil {
		t.Fatal(err)
	}
	runPilot(t)
	runPilot(t)
	trees, err := listWorktrees(main)
	if err != nil || len(trees) != 2 || refExists(main, "refs/heads/task/013-work") {
		t.Fatalf("missing registration: %+v %v", trees, err)
	}
}

func TestAutoWindowsTerminal(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows terminal probe")
	}
	main, path := autoRepo(t)
	writeAuto(t, filepath.Join(main, ".devflow", "cleanup-auto"), "on")
	cmd := exec.Command("cmd.exe", "/d", "/q")
	cmd.Dir = path
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if _, err := fmt.Fprintln(in, "echo READY"); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(out)
	for lines.Scan() {
		if strings.Contains(lines.Text(), "READY") {
			break
		}
	}
	if !strings.Contains(lines.Text(), "READY") {
		t.Fatal("terminal did not start")
	}
	runPilot(t)
	_, err = fmt.Fprintln(in, "exit")
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	tree12(t, main)
	runPilot(t)
	if gone, _ := absent(path); !gone || refExists(main, "refs/heads/task/012-work") {
		t.Fatal("not reclaimed after terminal closed")
	}
}

// Hold a tracked file open after the rename, so Git itself fails during
// deletion. Git for Windows removes the registration even on that error.
func TestAutoRemoveFailure(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("uses Windows delete sharing and the Windows pilot")
	}
	main, path := autoRepo(t)
	addPilotTree(t, main, 13)
	before := tree12(t, main)
	other := standardPath(main, "task/013-work")
	writeAuto(t, filepath.Join(main, ".devflow", "cleanup-auto"), "on")
	var residual string
	err := autoCleanupWithGit(main, func(dir string, args ...string) (string, error) {
		if args[1] == "remove" {
			residual = args[2]
			f, e := os.Open(filepath.Join(residual, "held.txt"))
			if e != nil {
				t.Fatal(e)
			}
			defer f.Close()
		}
		return git(dir, args...)
	})
	if err != nil {
		t.Fatal(err)
	}
	if residual == "" || residual == path || tree12(t, main) != before {
		t.Fatal("lost checkout, registration, lock or tip")
	}
	for _, p := range []string{filepath.Join(path, "held.txt"), filepath.Join(path, "other.txt"), filepath.Join(residual, "held.txt")} {
		if b, e := os.ReadFile(p); e != nil || string(b) != "committed" {
			t.Fatalf("%s: %q %v", p, b, e)
		}
	}
	if files, e := dirtyFiles(path); e != nil || len(files) > 0 {
		t.Fatalf("rebuilt checkout: %v %v", files, e)
	}
	logPath := filepath.Join(main, ".devflow", "cleanup.log")
	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"REMOVAL FAILED", "rebuilt and locked", "manual intervention required", residual} {
		if !strings.Contains(string(log), want) {
			t.Fatalf("missing %q: %s", want, log)
		}
	}
	if strings.Contains(string(log), "#13 ") {
		t.Fatal("continued after failed removal")
	}
	w, _, err := taskWorktree(main, 13)
	if err != nil || w == nil || !w.Locked || w.Path != other {
		t.Fatalf("next task changed: %+v %v", w, err)
	}
	runPilot(t)
	if tree12(t, main) != before {
		t.Fatal("retried restored task")
	}
	log, err = os.ReadFile(logPath)
	if err != nil || !strings.Contains(string(log), "KEEP no standard start receipt") || strings.Count(string(log), "#12 PR=44 ") != 2 {
		t.Fatalf("retry: %v %s", err, log)
	}
}

func TestAutoUnreadableDirectory(t *testing.T) {
	main, path := autoRepo(t)
	c, err := inspect(main, 12, tree12(t, main))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(path, "unreadable")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	writeAuto(t, filepath.Join(dir, "private"), "keep")
	if runtime.GOOS == "windows" {
		u, e := user.Current()
		if e != nil {
			t.Fatal(e)
		}
		sid := "*" + u.Uid
		if out, e := exec.Command("icacls", dir, "/deny", sid+":(RD)").CombinedOutput(); e != nil {
			t.Skipf("cannot deny directory listing: %v %s", e, out)
		}
		defer func() {
			if out, e := exec.Command("icacls", dir, "/remove:d", sid).CombinedOutput(); e != nil {
				t.Errorf("restore temp directory ACL: %v %s", e, out)
			}
		}()
	} else {
		if e := os.Chmod(dir, 0); e != nil {
			t.Skipf("cannot disable directory listing: %v", e)
		}
		defer os.Chmod(dir, 0700)
	}
	if _, e := os.ReadDir(dir); e == nil {
		t.Skip("current user can still read the directory")
	}
	if err := checkFiles(path, c.admin); err == nil || !strings.Contains(err.Error(), "git status stderr:") {
		t.Fatalf("expected warning despite zero exit: %v", err)
	} else {
		t.Log(err)
	}
	writeAuto(t, filepath.Join(main, ".devflow", "cleanup-auto"), "on")
	runPilot(t)
	tree12(t, main)
}

func TestAutoAdoptAndHooks(t *testing.T) {
	assignmentRepo(t)
	main, err := mainRoot()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MINEGO_WORKTREES", "")
	seedTask(t, "ready", "")
	if err := assign12(); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(main, ".devflow", "cleanup.log")
	if err := os.Remove(log); err != nil {
		t.Fatalf("assign did not run cleanup: %v", err)
	}
	path := standardPath(main, "task/012-work")
	fixtureGit(t, "worktree", "add", "--detach", path)
	if err := runStart([]string{"12", "-adopt", path}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(log)
	if err != nil || !strings.Contains(string(data), "#12 ") || !strings.Contains(string(data), "no standard start receipt") {
		t.Fatalf("start scan: %s %v", data, err)
	}
}
