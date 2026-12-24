package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// runDoctor records this machine's environment for docs/MACHINES.md and
// checks the toolchain against what the repository pins.
func runDoctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	setMachine := fs.String("set-machine", "", "write this machine ID to .devflow/machine (e.g. m2)")
	if err := parseArgs(fs, args); err != nil {
		return err
	}
	main, err := mainRoot()
	if err != nil {
		return err
	}
	if *setMachine != "" {
		if !regexp.MustCompile(`^m\d+$`).MatchString(*setMachine) {
			return fmt.Errorf("machine IDs are m1, m2, ...: got %q", *setMachine)
		}
		dir := filepath.Join(main, ".devflow")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "machine"), []byte(*setMachine+"\n"), 0o644); err != nil {
			return err
		}
	}
	ok := true
	line := func(name, value string, good bool, hint string) {
		mark := "ok  "
		if !good {
			mark, ok = "FAIL", false
		}
		fmt.Printf("[%s] %-14s %s\n", mark, name, value)
		if !good && hint != "" {
			fmt.Printf("       %s\n", hint)
		}
	}
	host, _ := os.Hostname()
	machine := machineID(main)
	line("machine", orDash(machine), machine != "", "set it: go run ./tools/devflow doctor -set-machine m<N> (see docs/MACHINES.md)")
	fmt.Printf("[info] %-14s %s, %s/%s, %d logical CPUs\n", "host", host, runtime.GOOS, runtime.GOARCH, runtime.NumCPU())

	want := pinnedToolchain(main)
	gover, _ := run(main, "go", "env", "GOVERSION")
	line("go", gover+" (go.mod pins "+want+")", want == "" || gover == want, "install "+want+", or let GOTOOLCHAIN=auto fetch it")

	gitv, err := git(main, "--version")
	line("git", strings.TrimPrefix(gitv, "git version "), err == nil && gitAtLeast(gitv, 2, 36), "git 2.36+ is needed (worktree list -z)")
	ac, _ := git(main, "config", "--get", "core.autocrlf")
	fmt.Printf("[info] %-14s core.autocrlf=%s in this clone (.gitattributes forces LF either way)\n", "line endings", orDash(ac))

	if p, err := ghPath(); err != nil {
		line("gh", "missing", false, "install GitHub CLI and run: gh auth login")
	} else {
		v, _ := run(main, p, "--version")
		first, _, _ := strings.Cut(v, "\n")
		_, authErr := run(main, p, "auth", "status")
		line("gh", first, authErr == nil, "run: gh auth login")
	}

	cgo, _ := run(main, "go", "env", "CGO_ENABLED")
	cc, _ := run(main, "go", "env", "CC")
	_, ccErr := exec.LookPath(strings.Fields(cc + " gcc")[0])
	line("race detector", "CGO_ENABLED="+cgo+", CC="+cc, cgo == "1" && ccErr == nil, "go test -race needs cgo and a C compiler (Windows: MSYS2 ucrt64 gcc on PATH)")

	if mv, err := run(main, "go", "tool", "mygo", "version"); err == nil {
		line("mygo CLI", mv, strings.Contains(mv, "1.0.0-beta.15"), "MyGo is locked at v1.0.0-beta.15 (ADR 0001, ADR 0012)")
	} else {
		line("mygo CLI", "go tool mygo failed", false, err.Error())
	}

	if j, err := exec.LookPath("java"); err == nil {
		fmt.Printf("[info] %-14s %s (only real-game tests need Java; MineGo manages its own runtimes)\n", "java", j)
	} else {
		fmt.Printf("[info] %-14s none on PATH\n", "java")
	}
	root := worktreesRoot(main)
	if st, err := os.Stat(root); err == nil && st.IsDir() {
		fmt.Printf("[info] %-14s %s\n", "worktrees", root)
	} else {
		fmt.Printf("[info] %-14s %s (created by the first devflow start)\n", "worktrees", root)
	}
	fmt.Printf("\nRow for docs/MACHINES.md:\n| %s | %s | %s/%s | %d | %s | git %s | <GUI? Minecraft? agents, quotas> |\n",
		orDash(machine), host, runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), gover, strings.TrimPrefix(gitv, "git version "))
	if !ok {
		return errFindings
	}
	return nil
}

// pinnedToolchain returns the toolchain go.mod pins ("go1.27.4"), or "".
func pinnedToolchain(main string) string {
	b, err := os.ReadFile(filepath.Join(main, "go.mod"))
	if err != nil {
		return ""
	}
	m := regexp.MustCompile(`(?m)^toolchain\s+(\S+)`).FindSubmatch(b)
	if m == nil {
		return ""
	}
	return string(m[1])
}

// gitAtLeast reports whether `git --version` output is at least major.minor.
func gitAtLeast(v string, major, minor int) bool {
	m := regexp.MustCompile(`(\d+)\.(\d+)`).FindStringSubmatch(v)
	if m == nil {
		return false
	}
	var a, b int
	fmt.Sscanf(m[1]+" "+m[2], "%d %d", &a, &b)
	return a > major || (a == major && b >= minor)
}
