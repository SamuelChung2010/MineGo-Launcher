package core

import (
	"archive/zip"
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/SamuelChung2010/MineGo/core/download"
	"github.com/SamuelChung2010/MineGo/core/netx"
	"github.com/SamuelChung2010/MineGo/core/platform"
)

// fakeWorld is everything outside Core that the end-to-end tests need, with
// no network: a fake Mojang and fake Java runtimes (newFakeRuntime).
//
// The fake Mojang is one httptest server that answers for every host. Core
// gets client, which sends each request to the server and keeps the
// original host in the Host header; the server answers with the file
// www/<host>/<path> of a temporary directory. The served metadata therefore
// carries the official URLs (piston-meta.mojang.com, libraries.minecraft.net,
// ...), as Mojang's does, and a module that bypassed the injected client
// would get Mojang's real data, which the tests reject.
type fakeWorld struct {
	www    string
	server *httptest.Server
	client *http.Client
	// release and snapshot are the latest versions of the manifest.
	release, snapshot fakeVersion

	mu              sync.Mutex
	requests        map[string]int // "host/path" → requests answered
	failures        map[string]int // "host/path" → requests still to fail
	statusOverrides map[string]int // "host/path" → forced HTTP status
	downHosts       map[string]bool
}

// fakeVersion is a version the fake Mojang serves.
type fakeVersion struct {
	ID, Type, Released string
	// JSON is the version JSON the manifest points at.
	JSON fakeFile
	// MainClass is the version JSON's mainClass; the client jar holds it.
	MainClass string
	// Client is the client jar.
	Client fakeFile
	// common are the files every platform installs; natives holds the one
	// native library that the rules of each OS allow.
	common  []fakeFile
	natives map[platform.OS]fakeFile
}

// files lists what installing v on p must make present under the game root,
// besides v.JSON.
func (v fakeVersion) files(p platform.Platform) []fakeFile {
	out := append([]fakeFile{v.Client}, v.common...)
	if n, ok := v.natives[p.OS]; ok {
		out = append(out, n)
	}
	return out
}

// fakeFile is a file the fake Mojang serves.
type fakeFile struct {
	// Path is where an install puts it: slash-separated, relative to the
	// game root, as the vanilla launcher lays it out.
	Path string
	URL  string
	SHA1 string
	Size int64
}

const manifestPath = "/mc/game/version_manifest_v2.json"

func newFakeWorld(t testing.TB) *fakeWorld {
	t.Helper()
	w := &fakeWorld{
		www:             t.TempDir(),
		requests:        make(map[string]int),
		failures:        make(map[string]int),
		statusOverrides: make(map[string]int),
		downHosts:       make(map[string]bool),
	}
	w.server = httptest.NewServer(http.HandlerFunc(w.serve))
	t.Cleanup(w.server.Close)
	target, err := url.Parse(w.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	w.client = &http.Client{Transport: routeAll{world: w, target: target, next: w.server.Client().Transport}}

	// Shared by both versions: a library, a native library per OS (modern
	// style: one entry per OS, chosen by rules), two assets and the log
	// configuration.
	var common []fakeFile
	var libraries []any
	addLibrary := func(name, mavenPath string, data []byte, rules []any) fakeFile {
		f := w.add(t, "libraries/"+mavenPath, "https://libraries.minecraft.net/"+mavenPath, data)
		lib := map[string]any{
			"name": name,
			"downloads": map[string]any{"artifact": map[string]any{
				"path": mavenPath, "url": f.URL, "sha1": f.SHA1, "size": f.Size,
			}},
		}
		if rules != nil {
			lib["rules"] = rules
		}
		libraries = append(libraries, lib)
		return f
	}
	common = append(common, addLibrary("com.example.e2e:core-lib:1.0",
		"com/example/e2e/core-lib/1.0/core-lib-1.0.jar",
		zipBytes(t, map[string]string{"com/example/e2e/Lib.class": "fake class"}), nil))
	natives := make(map[platform.OS]fakeFile)
	for osName, classifier := range map[platform.OS]string{
		platform.Windows: "natives-windows",
		platform.Linux:   "natives-linux",
		platform.MacOS:   "natives-macos",
	} {
		natives[osName] = addLibrary("com.example.e2e:native-lib:1.0:"+classifier,
			"com/example/e2e/native-lib/1.0/native-lib-1.0-"+classifier+".jar",
			zipBytes(t, map[string]string{"e2e-native-" + string(osName): "fake native"}),
			[]any{map[string]any{"action": "allow", "os": map[string]any{"name": string(osName)}}})
	}

	objects := make(map[string]any)
	for name, content := range map[string]string{
		"minecraft/sounds/e2e.ogg":  "fake sound",
		"icons/icon_16x16.png":      "fake icon",
		"minecraft/lang/zh_cn.json": "{}",
	} {
		sum := sha1Hex([]byte(content))
		f := w.add(t, "assets/objects/"+sum[:2]+"/"+sum, "https://resources.download.minecraft.net/"+sum[:2]+"/"+sum, []byte(content))
		objects[name] = map[string]any{"hash": sum, "size": f.Size}
		common = append(common, f)
	}
	index := w.addJSON(t, "assets/indexes/e2e-assets.json", "https://piston-meta.mojang.com/v1/packages/%s/e2e-assets.json",
		map[string]any{"objects": objects})
	common = append(common, index)

	logXML := []byte(`<?xml version="1.0" encoding="UTF-8"?><Configuration status="WARN"/>`)
	logging := w.add(t, "assets/log_configs/client-1.12.xml", "https://piston-data.mojang.com/v1/objects/"+sha1Hex(logXML)+"/client-1.12.xml", logXML)
	common = append(common, logging)

	const mainClass = "net.minecraft.client.main.Main"
	newVersion := func(id, typ, released string) fakeVersion {
		jar := zipBytes(t, map[string]string{
			"META-INF/MANIFEST.MF":                             "Manifest-Version: 1.0\n",
			strings.ReplaceAll(mainClass, ".", "/") + ".class": "fake client " + id,
		})
		client := w.add(t, "versions/"+id+"/"+id+".jar", "https://piston-data.mojang.com/v1/objects/"+sha1Hex(jar)+"/client.jar", jar)
		js := w.addJSON(t, "versions/"+id+"/"+id+".json", "https://piston-meta.mojang.com/v1/packages/%s/"+id+".json", map[string]any{
			"id":                     id,
			"type":                   typ,
			"time":                   released,
			"releaseTime":            released,
			"mainClass":              mainClass,
			"minimumLauncherVersion": 21,
			"complianceLevel":        1,
			"javaVersion":            map[string]any{"component": "java-runtime-delta", "majorVersion": 21},
			"assets":                 "e2e-assets",
			"assetIndex": map[string]any{
				"id": "e2e-assets", "sha1": index.SHA1, "size": index.Size, "totalSize": 19, "url": index.URL,
			},
			"downloads": map[string]any{"client": map[string]any{"sha1": client.SHA1, "size": client.Size, "url": client.URL}},
			"libraries": libraries,
			"logging": map[string]any{"client": map[string]any{
				"argument": "-Dlog4j.configurationFile=${path}",
				"file":     map[string]any{"id": "client-1.12.xml", "sha1": logging.SHA1, "size": logging.Size, "url": logging.URL},
				"type":     "log4j2-xml",
			}},
			"arguments": map[string]any{
				"game": []any{
					"--username", "${auth_player_name}", "--version", "${version_name}",
					"--gameDir", "${game_directory}", "--assetsDir", "${assets_root}",
					"--assetIndex", "${assets_index_name}", "--uuid", "${auth_uuid}",
					"--accessToken", "${auth_access_token}", "--userType", "${user_type}",
					"--versionType", "${version_type}",
				},
				"jvm": []any{"-Djava.library.path=${natives_directory}", "-cp", "${classpath}"},
			},
		})
		return fakeVersion{
			ID: id, Type: typ, Released: released, JSON: js, MainClass: mainClass, Client: client,
			common: common, natives: natives,
		}
	}
	w.release = newVersion("e2e-release", "release", "2026-12-01T10:00:00+00:00")
	w.snapshot = newVersion("e2e-snapshot", "snapshot", "2026-12-08T10:00:00+00:00")

	entry := func(v fakeVersion) map[string]any {
		return map[string]any{
			"id": v.ID, "type": v.Type, "url": v.JSON.URL, "time": v.Released,
			"releaseTime": v.Released, "sha1": v.JSON.SHA1, "complianceLevel": 1,
		}
	}
	manifest, err := json.Marshal(map[string]any{
		"latest":   map[string]any{"release": w.release.ID, "snapshot": w.snapshot.ID},
		"versions": []any{entry(w.snapshot), entry(w.release)}, // newest first
	})
	if err != nil {
		t.Fatal(err)
	}
	// Both manifest hosts and names Mojang has used, plus the BMCLAPI mirror host.
	for _, host := range []string{"piston-meta.mojang.com", "launchermeta.mojang.com", "bmclapi2.bangbang93.com"} {
		for _, p := range []string{manifestPath, "/mc/game/version_manifest.json"} {
			w.write(t, host, p, manifest)
		}
	}
	return w
}

// add serves data at rawURL (and its BMCLAPI mirror URL, when applicable) and
// describes it as the file rel of a game root.
func (w *fakeWorld) add(t testing.TB, rel, rawURL string, data []byte) fakeFile {
	t.Helper()
	for _, cand := range netx.BMCLAPI.Candidates(rawURL) {
		u, err := url.Parse(cand)
		if err != nil {
			t.Fatal(err)
		}
		w.write(t, u.Host, u.Path, data)
	}
	return fakeFile{Path: rel, URL: rawURL, SHA1: sha1Hex(data), Size: int64(len(data))}
}

// addJSON is add for a JSON document whose URL holds its SHA-1 (one %s).
func (w *fakeWorld) addJSON(t testing.TB, rel, urlFormat string, v any) fakeFile {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return w.add(t, rel, fmt.Sprintf(urlFormat, sha1Hex(data)), data)
}

func (w *fakeWorld) write(t testing.TB, host, urlPath string, data []byte) {
	t.Helper()
	name := filepath.Join(w.www, host, filepath.FromSlash(path.Clean("/"+urlPath)))
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (w *fakeWorld) serve(rw http.ResponseWriter, r *http.Request) {
	key := r.Host + r.URL.Path
	w.mu.Lock()
	w.requests[key]++
	statusOverride := w.statusOverrides[key]
	fail := w.failures[key] > 0
	if fail {
		w.failures[key]--
	}
	w.mu.Unlock()
	switch {
	case statusOverride != 0:
		http.Error(rw, fmt.Sprintf("injected status %d", statusOverride), statusOverride)
		return
	case fail:
		http.Error(rw, "injected failure", http.StatusServiceUnavailable)
		return
	case r.Method != http.MethodGet && r.Method != http.MethodHead:
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
		return
	case r.Host == "" || strings.ContainsAny(r.Host, `/\:`) || strings.Contains(r.Host, ".."):
		http.Error(rw, "bad host", http.StatusBadRequest)
		return
	}
	name := filepath.Join(w.www, r.Host, filepath.FromSlash(path.Clean("/"+r.URL.Path)))
	if info, err := os.Stat(name); err != nil || info.IsDir() {
		http.NotFound(rw, r)
		return
	}
	// ServeFile answers Range and If-Range requests, so resuming works.
	http.ServeFile(rw, r, name)
}

// failNext makes the next n requests for rawURL fail with 503.
func (w *fakeWorld) failNext(t testing.TB, rawURL string, n int) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.failures[w.key(t, rawURL)] += n
}

// setStatus forces rawURL to respond with the given HTTP status (0 clears it).
func (w *fakeWorld) setStatus(t testing.TB, rawURL string, status int) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	if status == 0 {
		delete(w.statusOverrides, w.key(t, rawURL))
		return
	}
	w.statusOverrides[w.key(t, rawURL)] = status
}

// corruptURL replaces the payload served at rawURL with data, triggering
// checksum verification failure on that specific host/path.
func (w *fakeWorld) corruptURL(t testing.TB, rawURL string, data []byte) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	w.write(t, u.Host, u.Path, data)
}

// setHostDown simulates a completely unreachable host: requests to host are
// counted and immediately fail with a network error.
func (w *fakeWorld) setHostDown(host string, down bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if down {
		w.downHosts[host] = true
		return
	}
	delete(w.downHosts, host)
}

// requestsFor returns how many requests the fake world answered for the
// files' official and mirror URLs.
func (w *fakeWorld) requestsFor(t testing.TB, files ...fakeFile) int {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, f := range files {
		for _, cand := range netx.BMCLAPI.Candidates(f.URL) {
			n += w.requests[w.key(t, cand)]
		}
	}
	return n
}

// requestsForURL returns how many requests the fake world saw for rawURL.
func (w *fakeWorld) requestsForURL(t testing.TB, rawURL string) int {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.requests[w.key(t, rawURL)]
}

// requestsForHost returns how many requests the fake world saw for host.
func (w *fakeWorld) requestsForHost(host string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	prefix := host + "/"
	n := 0
	for k, c := range w.requests {
		if strings.HasPrefix(k, prefix) {
			n += c
		}
	}
	return n
}

// requestsTotal returns how many requests the fake Mojang answered.
func (w *fakeWorld) requestsTotal() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, c := range w.requests {
		n += c
	}
	return n
}

func (w *fakeWorld) key(t testing.TB, rawURL string) string {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Host + u.Path
}

// routeAll sends every request to target, keeping its original host in the
// Host header. Hosts marked down in world fail with a network error.
type routeAll struct {
	world  *fakeWorld
	target *url.URL
	next   http.RoundTripper
}

func (r routeAll) RoundTrip(req *http.Request) (*http.Response, error) {
	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	if r.world != nil {
		r.world.mu.Lock()
		down := r.world.downHosts[host]
		if down {
			r.world.requests[host+req.URL.Path]++
		}
		r.world.mu.Unlock()
		if down {
			return nil, errors.New("fakeWorld: host down: " + host)
		}
	}
	out := req.Clone(req.Context())
	if out.Host == "" {
		out.Host = req.URL.Host
	}
	out.URL.Scheme = r.target.Scheme
	out.URL.Host = r.target.Host
	resp, err := r.next.RoundTrip(out)
	if resp != nil {
		resp.Request = req
	}
	return resp, err
}

// downloads describes files as the download engine takes them, under root.
func downloads(root string, files []fakeFile) []download.File {
	out := make([]download.File, len(files))
	for i, f := range files {
		out[i] = download.File{
			Path:     filepath.Join(root, filepath.FromSlash(f.Path)),
			URLs:     []string{f.URL},
			Size:     f.Size,
			Hash:     download.Hash{SHA1: f.SHA1},
			Required: true,
		}
	}
	return out
}

// checkFiles reports the files that are missing under root or differ from
// what the fake Mojang served.
func checkFiles(t testing.TB, root string, files []fakeFile) {
	t.Helper()
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f.Path)))
		if err != nil {
			t.Errorf("%s: %v", f.Path, err)
			continue
		}
		if got := sha1Hex(data); got != f.SHA1 {
			t.Errorf("%s: SHA-1 %s, want %s", f.Path, got, f.SHA1)
		}
	}
}

// zipBytes returns a zip archive (a jar) of the given files.
func zipBytes(t testing.TB, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		f, err := zw.Create(name)
		if err == nil {
			_, err = io.WriteString(f, content)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha1Hex(data []byte) string {
	sum := sha1.Sum(data)
	return hex.EncodeToString(sum[:])
}

// fakeRuntime is a Java runtime directory around the fake Java program
// (testdata/fakejava): bin/java, and bin/javaw on Windows, plus the
// "release" file that tells the program which version to claim.
type fakeRuntime struct {
	Home, Java, Javaw string
}

// newFakeRuntime builds the fake Java program for this machine with the go
// command and lays out a runtime of the given version around it.
func newFakeRuntime(t testing.TB, version string) fakeRuntime {
	t.Helper()
	gotool, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("building the fake Java needs the go command: %v", err)
	}
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	home := filepath.Join(t.TempDir(), "jdk-"+version)
	rt := fakeRuntime{Home: home, Java: filepath.Join(home, "bin", "java"+exe)}
	build := exec.CommandContext(t.Context(), gotool, "build", "-o", rt.Java, "./testdata/fakejava")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build ./testdata/fakejava: %v\n%s", err, out)
	}
	if exe != "" {
		rt.Javaw = filepath.Join(home, "bin", "javaw"+exe)
		data, err := os.ReadFile(rt.Java)
		if err == nil {
			err = os.WriteFile(rt.Javaw, data, 0o755)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	// As a Temurin release file has them.
	osArch := map[string]string{"amd64": "x86_64", "arm64": "aarch64", "386": "x86"}[runtime.GOARCH]
	osName := map[string]string{"windows": "Windows", "darwin": "Darwin", "linux": "Linux"}[runtime.GOOS]
	release := fmt.Sprintf("IMPLEMENTOR=\"MineGo e2e\"\nJAVA_VERSION=%q\nOS_ARCH=%q\nOS_NAME=%q\n", version, osArch, osName)
	if err := os.WriteFile(filepath.Join(home, "release"), []byte(release), 0o644); err != nil {
		t.Fatal(err)
	}
	return rt
}
