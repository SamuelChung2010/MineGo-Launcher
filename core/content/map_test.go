package content

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/SamuelChung2010/MineGo/core/platform"
)

type mapEntry struct {
	name, data string
	mode       fs.FileMode
}

func mapZIP(t *testing.T, entries ...mapEntry) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "Peak.zip")
	out, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(out)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Store}
		h.SetMode(e.mode)
		w, err := z.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(w, e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(z.Close(), out.Close()); err != nil {
		t.Fatal(err)
	}
	return p
}

func mapRequest(t *testing.T, f *fakeMCIM, dir string, entries ...mapEntry) InstallRequest {
	t.Helper()
	file := serveFile(f, "42", "Peak.zip", []byte(mustRead(t, mapZIP(t, entries...))))
	file.Source, file.SHA512 = CurseForge, ""
	file.Dependencies = []Dependency{{Source: CurseForge, ProjectID: "7", Required: true}}
	return InstallRequest{Type: Map, GameDir: dir, File: file, WithDependencies: true}
}

func checkSaves(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, "saves"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if !slices.Equal(got, want) {
		t.Fatalf("saves = %q, want %q", got, want)
	}
}

func TestInstallMap(t *testing.T) {
	for _, prefix := range []string{"", "Island/", "wrap/Island/"} {
		t.Run("root/"+prefix, func(t *testing.T) {
			f := newFake(t)
			dir := t.TempDir()
			entries := []mapEntry{{prefix + "level.dat", "world", 0}, {prefix + "region/", "", fs.ModeDir}, {prefix + "region/r.0.0.mca", "terrain", 0}, {prefix + "data/example.dat", "data", 0}}
			want := "Peak"
			if prefix != "" {
				want = "Island"
				entries = append(entries, mapEntry{"outside/readme", "ignore", 0})
			}
			req := mapRequest(t, f, dir, entries...)
			if err := install(f.service(""), req); err != nil {
				t.Fatal(err)
			}
			checkSaves(t, dir, want)
			if worlds, err := Worlds(dir); err != nil || !slices.Equal(worlds, []string{want}) {
				t.Fatalf("worlds = %v %v", worlds, err)
			}
			root := filepath.Join(dir, "saves", want)
			for _, e := range entries[:4] {
				if e.mode == 0 && mustRead(t, filepath.Join(root, strings.TrimPrefix(e.name, prefix))) != e.data {
					t.Errorf("wrong bytes for %s", e.name)
				}
			}
			if _, err := os.Stat(filepath.Join(root, "outside")); !errors.Is(err, fs.ErrNotExist) || f.count("/curseforge/v1/mods/7") != 0 {
				t.Fatal("installed unrelated files or looked up dependencies")
			}
		})
	}
}

func TestMapConcurrentCollision(t *testing.T) {
	f := newFake(t)
	dir := t.TempDir()
	old := filepath.Join(dir, "saves", "Peak")
	if err := os.MkdirAll(old, 0755); err != nil {
		t.Fatal(err)
	}
	localWrite(t, filepath.Join(old, "level.dat"), "original")
	req := mapRequest(t, f, dir, mapEntry{"level.dat", "new", 0}, mapEntry{"new.dat", "data", 0})
	errs := make(chan error, 2)
	for range 2 {
		s := f.service("")
		go func() { errs <- install(s, req) }()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	checkSaves(t, dir, "Peak", "Peak (2)", "Peak (3)")
	if entries, err := os.ReadDir(old); err != nil || len(entries) != 1 || mustRead(t, filepath.Join(old, "level.dat")) != "original" {
		t.Fatal("original save modified")
	}
	for _, name := range []string{"Peak (2)", "Peak (3)"} {
		if mustRead(t, filepath.Join(dir, "saves", name, "level.dat")) != "new" {
			t.Error(name)
		}
	}
}

func TestPublishMapRetry(t *testing.T) {
	for _, tc := range []struct {
		name     string
		host     platform.OS
		code     syscall.Errno
		wantWait time.Duration
	}{
		{"access denied", platform.Windows, 5, 2 * time.Millisecond},
		{"sharing violation", platform.Windows, 32, 2 * time.Millisecond},
		{"other Windows error", platform.Windows, 3, 0},
		{"Unix IO error", platform.Linux, 5, 0},
		{"Unix broken pipe", platform.MacOS, 32, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				saves := stagedMap(t)
				calls := 0
				rename := func(src, dst string) error {
					calls++
					if calls == 1 {
						return &os.LinkError{Op: "rename", Old: src, New: dst, Err: tc.code}
					}
					return saves.Rename(src, dst)
				}
				start := time.Now()
				dest, err := new(Service).publishMap(t.Context(), saves, "staged", "Peak", tc.host, rename)
				if elapsed := time.Since(start); elapsed != tc.wantWait {
					t.Fatalf("waited %v, want %v", elapsed, tc.wantWait)
				}
				if tc.wantWait == 0 {
					if !errors.Is(err, tc.code) || calls != 1 || dest != "" {
						t.Fatalf("unexpected retry: %q, %v, %d calls", dest, err, calls)
					}
					return
				}
				if err != nil || calls != 2 || dest != "Peak" {
					t.Fatalf("retry: %q, %v, %d calls", dest, err, calls)
				}
				if mustRead(t, filepath.Join(saves.Name(), dest, "level.dat")) != "new" {
					t.Fatal("wrong save contents")
				}
			})
		})
	}
}

func stagedMap(t *testing.T) *os.Root {
	t.Helper()
	dir := t.TempDir()
	localWrite(t, filepath.Join(dir, "staged", "level.dat"), "new")
	saves, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { saves.Close() })
	return saves
}

func TestPublishMapRetryCollision(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		saves := stagedMap(t)
		var attempts []string
		rename := func(src, dst string) error {
			attempts = append(attempts, dst)
			if len(attempts) == 1 {
				return syscall.Errno(32)
			}
			return saves.Rename(src, dst)
		}
		// Simulate another installer winning the name during the first 2 ms wait.
		time.AfterFunc(time.Millisecond, func() {
			if err := saves.Mkdir("Peak", 0755); err != nil {
				t.Error(err)
				return
			}
			if err := saves.WriteFile("Peak/level.dat", []byte("other"), 0644); err != nil {
				t.Error(err)
			}
		})
		dest, err := new(Service).publishMap(t.Context(), saves, "staged", "Peak", platform.Windows, rename)
		if err != nil || dest != "Peak (2)" || !slices.Equal(attempts, []string{"Peak", "Peak (2)"}) {
			t.Fatalf("dest = %q, err = %v, attempts = %q", dest, err, attempts)
		}
		if mustRead(t, filepath.Join(saves.Name(), "Peak", "level.dat")) != "other" ||
			mustRead(t, filepath.Join(saves.Name(), dest, "level.dat")) != "new" {
			t.Fatal("unexpected save contents")
		}
	})
}

func TestPublishMapRetryStops(t *testing.T) {
	for _, cancel := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			saves := stagedMap(t)
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			var wantErr error = syscall.Errno(5)
			wantWait := 1500 * time.Millisecond
			if cancel {
				wantErr, wantWait = context.Canceled, time.Millisecond
				time.AfterFunc(wantWait, stop)
			}
			calls := 0
			start := time.Now()
			dest, err := new(Service).publishMap(ctx, saves, "staged", "Peak", platform.Windows, func(_, _ string) error {
				calls++
				return syscall.Errno(5)
			})
			if dest != "" || !errors.Is(err, wantErr) || time.Since(start) != wantWait || cancel && calls != 1 {
				t.Fatalf("cancel=%v: %q, %v after %v (%d calls)", cancel, dest, err, time.Since(start), calls)
			}
		})
	}
}

func TestMapVerification(t *testing.T) {
	f := newFake(t)
	s := f.service("")
	req := mapRequest(t, f, t.TempDir(), mapEntry{"level.dat", "world", 0})
	file := req.File
	req.File.URL = ""
	if err := install(s, req); !errors.Is(err, ErrNoDistribution) {
		t.Fatalf("missing URL: %v", err)
	}
	for _, change := range []func(*File){
		func(f *File) { f.Source = Modrinth },
		func(f *File) { f.SHA1 = "" },
		func(f *File) { f.SHA1 = strings.Repeat("0", 40) },
		func(f *File) { f.Size++ },
	} {
		req.File = file
		change(&req.File)
		if err := install(s, req); err == nil {
			t.Fatal("unverified map accepted")
		}
		checkSaves(t, req.GameDir)
	}
}

func TestMapUnsafeOrAmbiguousArchive(t *testing.T) {
	for _, tc := range []struct {
		name  string
		entry mapEntry
	}{
		{"missing", mapEntry{"level.dat_old", "", 0}},
		{"multiple", mapEntry{"other/level.dat", "", 0}},
		{"absolute", mapEntry{"/bad", "", 0}},
		{"parent", mapEntry{"world/../escape", "", 0}},
		{"backslash", mapEntry{`world\..\escape`, "", 0}},
		{"drive", mapEntry{"C:/bad", "", 0}},
		{"stream", mapEntry{"world/foo:bar", "", 0}},
		{"symlink", mapEntry{"world/link", "target", fs.ModeSymlink}},
		{"symlink dir", mapEntry{"world/link/", "", fs.ModeSymlink}},
		{"pipe", mapEntry{"world/pipe", "", fs.ModeNamedPipe}},
		{"duplicate", mapEntry{"world/a", "", 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t)
			dir := t.TempDir()
			entries := []mapEntry{{"world/a", "abc", 0}, tc.entry}
			if tc.name != "missing" {
				entries = append(entries, mapEntry{"world/level.dat", "data", 0})
			}
			localWrite(t, filepath.Join(dir, "saves", "keep", "level.dat"), "keep")
			err := install(f.service(""), mapRequest(t, f, dir, entries...))
			if err == nil || (tc.name == "missing" || tc.name == "multiple") && !strings.Contains(err.Error(), "level.dat") {
				t.Fatalf("error = %v", err)
			}
			checkSaves(t, dir, "keep")
		})
	}
}

func TestMapExtractionLimitsAndCleanup(t *testing.T) {
	p := mapZIP(t, mapEntry{"level.dat", "123", 0}, mapEntry{"data/a", "456", 0})
	for _, tc := range []struct {
		name  string
		count int
		size  int64
	}{
		{"entries", 1, 6}, {"bytes", 2, 5}, {"cancel", 2, 6}, {"corrupt", 2, 6}, {"exact", 2, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			z, err := zip.OpenReader(p)
			if err != nil {
				t.Fatal(err)
			}
			defer z.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.name == "cancel" {
				// Cancel on opening the second file, after the first has been written.
				opened := 0
				z.RegisterDecompressor(zip.Store, func(r io.Reader) io.ReadCloser {
					opened++
					if opened == 2 {
						cancel()
					}
					return io.NopCloser(r)
				})
			}
			if tc.name == "corrupt" {
				z.File[1].UncompressedSize64 = 1
			}
			_, err = (&Service{}).unpackMap(ctx, dir, "Peak", z.File, tc.count, tc.size)
			if tc.name == "exact" {
				if err != nil {
					t.Fatal(err)
				}
				checkSaves(t, dir, "Peak")
				return
			}
			if err == nil || tc.name == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatalf("error = %v", err)
			}
			checkSaves(t, dir)
		})
	}
}

func TestMapRefusesLinkedSaves(t *testing.T) {
	dir, out := t.TempDir(), t.TempDir()
	if err := os.Symlink(out, filepath.Join(dir, "saves")); err != nil {
		t.Skip(err)
	}
	f := newFake(t)
	if err := install(f.service(""), mapRequest(t, f, dir, mapEntry{"level.dat", "world", 0})); err == nil {
		t.Fatal("followed linked saves")
	}
	if entries, err := os.ReadDir(out); err != nil || len(entries) != 0 {
		t.Fatalf("outside: %v %v", entries, err)
	}
}
