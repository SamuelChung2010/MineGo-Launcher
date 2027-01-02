// Command fakejava stands in for a Java runtime in Core's end-to-end tests:
// core/fakeworld_test.go builds it with the go command into a temporary
// runtime directory as bin/java (and bin/javaw on Windows). It is never
// shipped.
//
// It answers what MineGo runs the way a JDK's java does, with the version
// and vendor of the runtime's "release" file (JAVA_VERSION="21.0.8"):
//
//   - "-version": the version banner on stderr, after the system properties
//     when "-XshowSettings:properties" comes first; "--version": the banner
//     on stdout.
//   - "<options> <main class> <arguments>": a game launch. Like java, it
//     looks for the main class on the class path (-cp, or the working
//     directory without it; CLASSPATH is ignored): net.minecraft.client.main.Main
//     must be net/minecraft/client/main/Main.class in a jar or under a
//     directory of the class path. It fails like java ("Error: Could not find
//     or load main class", exit status 1) when the class is not there, and
//     also when an entry of the class path is missing or neither a jar nor a
//     directory: java skips such an entry, but a launch with one has left a
//     library out. Otherwise it records the launch in fakejava-run.json in
//     the working directory: all its arguments ("args"), the main class
//     ("mainClass") and the entries of the class path ("classPath"). Then it
//     prints what a game prints when it starts and when it quits from the
//     main menu ("Setting user: <name>", "Stopping!") and exits with status 0.
//     With -Dfakejava.crash=<dir> it instead copies the files of dir into the
//     working directory, hs_err_pid.log with its process ID in the name,
//     prints output.txt from there and exits with status 1.
package main

import (
	"archive/zip"
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// withValue are the java options that take the next argument as their value.
var withValue = []string{
	"-cp", "-classpath", "--class-path", "-p", "--module-path", "--upgrade-module-path",
	"--add-modules", "--add-opens", "--add-exports", "--add-reads",
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	var opts, classpath, game []string
	mainClass := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			mainClass, game = a, args[i+1:]
			break
		}
		opts = append(opts, a)
		if slices.Contains(withValue, a) && i+1 < len(args) {
			i++
			if a == "-cp" || a == "-classpath" || a == "--class-path" {
				classpath = filepath.SplitList(args[i])
			}
		}
	}
	rt := readRuntime()
	switch {
	case slices.Contains(opts, "-version"):
		if slices.Contains(opts, "-XshowSettings:properties") || slices.Contains(opts, "-XshowSettings:all") {
			rt.properties(os.Stderr)
		}
		rt.banner(os.Stderr, true)
		return 0
	case slices.Contains(opts, "--version"):
		rt.banner(os.Stdout, false)
		return 0
	case mainClass == "":
		fmt.Fprintln(os.Stderr, "Usage: java [options] <mainclass> [args...]")
		return 1
	}
	if classpath == nil {
		classpath = []string{"."} // java's default: the working directory
	}
	if !onClassPath(classpath, mainClass) {
		fmt.Fprintf(os.Stderr, "Error: Could not find or load main class %s\nCaused by: java.lang.ClassNotFoundException: %s\n", mainClass, mainClass)
		return 1
	}
	data, err := json.MarshalIndent(map[string]any{
		"args":      args,
		"mainClass": mainClass,
		"classPath": classpath,
	}, "", "  ")
	if err == nil {
		err = os.WriteFile("fakejava-run.json", data, 0o644)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakejava:", err)
		return 1
	}
	user := ""
	if i := slices.Index(game, "--username"); i >= 0 && i+1 < len(game) {
		user = game[i+1]
	}
	fmt.Printf("[12:00:00] [main/INFO]: Setting user: %s\n", user)
	for _, o := range opts {
		if dir, ok := strings.CutPrefix(o, "-Dfakejava.crash="); ok {
			return crash(dir)
		}
	}
	fmt.Println("[12:00:01] [Render thread/INFO]: Stopping!")
	return 0
}

// crash leaves what a crashing game leaves.
func crash(dir string) int {
	output, err := os.ReadFile(filepath.Join(dir, "output.txt"))
	if err == nil {
		err = os.CopyFS(".", os.DirFS(dir))
	}
	if err == nil {
		err = os.Rename("hs_err_pid.log", fmt.Sprintf("hs_err_pid%d.log", os.Getpid()))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakejava:", err)
	}
	os.Stdout.Write(output)
	return 1
}

// onClassPath reports whether the class file of class is in a jar or under a
// directory of the class path, and every entry of the class path is a jar or
// a directory.
func onClassPath(classpath []string, class string) bool {
	name := strings.ReplaceAll(class, ".", "/") + ".class"
	found := false
	for _, entry := range classpath {
		fi, err := os.Stat(entry)
		if err != nil {
			return false
		}
		if fi.IsDir() {
			if fi, err := os.Stat(filepath.Join(entry, filepath.FromSlash(name))); err == nil && fi.Mode().IsRegular() {
				found = true
			}
			continue
		}
		jar, err := zip.OpenReader(entry)
		if err != nil {
			return false
		}
		if f, err := jar.Open(name); err == nil {
			f.Close()
			found = true
		}
		jar.Close()
	}
	return found
}

// javaRuntime is what the runtime directory around the executable says.
type javaRuntime struct {
	home, version, vendor string
}

// readRuntime reads JAVA_VERSION and IMPLEMENTOR from the release file of the
// runtime directory: the parent of the executable's bin.
func readRuntime() javaRuntime {
	rt := javaRuntime{version: "17.0.1", vendor: "Unknown"}
	exe, err := os.Executable()
	if err != nil {
		return rt
	}
	rt.home = filepath.Dir(filepath.Dir(exe))
	f, err := os.Open(filepath.Join(rt.home, "release"))
	if err != nil {
		return rt
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		key, value, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		if v, err := strconv.Unquote(value); err == nil {
			value = v
		}
		switch key {
		case "JAVA_VERSION":
			rt.version = value
		case "IMPLEMENTOR":
			rt.vendor = value
		}
	}
	return rt
}

// specification is java.specification.version: "1.8" for Java 8, else the
// feature version ("21").
func (rt javaRuntime) specification() string {
	parts := strings.Split(rt.version, ".")
	if parts[0] == "1" && len(parts) > 1 {
		return "1." + parts[1]
	}
	return parts[0]
}

func (rt javaRuntime) properties(w io.Writer) {
	arch := map[string]string{"amd64": "amd64", "arm64": "aarch64", "386": "x86"}[runtime.GOARCH]
	if runtime.GOOS == "darwin" && runtime.GOARCH == "amd64" {
		arch = "x86_64"
	}
	model := "64"
	if runtime.GOARCH == "386" {
		model = "32"
	}
	osName := map[string]string{"windows": "Windows 11", "darwin": "Mac OS X", "linux": "Linux"}[runtime.GOOS]
	fmt.Fprintln(w, "Property settings:")
	for _, p := range [][2]string{
		{"file.encoding", "UTF-8"},
		{"java.home", rt.home},
		{"java.runtime.version", rt.version},
		{"java.specification.version", rt.specification()},
		{"java.vendor", rt.vendor},
		{"java.version", rt.version},
		{"java.vm.name", "OpenJDK " + model + "-Bit Server VM"},
		{"os.arch", arch},
		{"os.name", osName},
		{"sun.arch.data.model", model},
	} {
		fmt.Fprintf(w, "    %s = %s\n", p[0], p[1])
	}
	fmt.Fprintln(w)
}

// banner prints what "java -version" (quoted) or "java --version" prints.
func (rt javaRuntime) banner(w io.Writer, quoted bool) {
	if quoted {
		fmt.Fprintf(w, "openjdk version %q\n", rt.version)
	} else {
		fmt.Fprintf(w, "openjdk %s\n", rt.version)
	}
	fmt.Fprintf(w, "OpenJDK Runtime Environment (build %s)\nOpenJDK 64-Bit Server VM (build %s, mixed mode)\n", rt.version, rt.version)
}
