package core

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/install"
	"github.com/SamuelChung2010/MineGo/core/instance"
	"github.com/SamuelChung2010/MineGo/core/launch"
	"github.com/SamuelChung2010/MineGo/core/task"
)

type heldGame struct {
	launch.Process
	exit chan struct{}
}

func (g heldGame) Wait() error { <-g.exit; return nil }
func (g heldGame) Start(context.Context, *launch.Command, string) (launch.Process, string, error) {
	return g, "session", nil
}

type heldRepair struct {
	install.Installer
	entered, resume chan struct{}
}

func (r heldRepair) Install(ctx context.Context, _ install.Request, _ task.Handle) error {
	close(r.entered)
	select {
	case <-r.resume:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestVersionLockFollowsRepairAndGame(t *testing.T) {
	s, root, _ := uninstallFixture(t)
	putGameFile(t, root, "versions/base/base.json", "{}")
	repair := heldRepair{entered: make(chan struct{}), resume: make(chan struct{})}
	game := heldGame{exit: make(chan struct{})}
	defer close(game.exit)
	id := s.tasks.Start("launch", func(h task.Handle) error {
		i := versionInstaller{repair, &s.activity}
		if err := i.Install(h.Context(), install.Request{Root: root, VersionID: "base"}, h); err != nil {
			return err
		}
		_, _, err := (versionRunner{game}).Start(h.Context(), &launch.Command{Dir: root}, "custom name")
		return err
	})
	defer s.Cancel(id)
	select {
	case <-repair.entered:
	case <-time.After(waitTimeout):
		t.Fatal("repair did not start")
	}
	checkBusy := func(reason string) {
		t.Helper()
		if err := s.tasks.Wait(t.Context(), s.DeleteVersion("base")); err == nil || !strings.Contains(err.Error(), reason) {
			t.Fatalf("want refusal %s, got %v", reason, err)
		}
		checkGameFile(t, root, "versions/base/base.json", "{}")
	}
	checkBusy("修复")
	close(repair.resume)
	if err := s.tasks.Wait(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	checkBusy("正在运行")
	other, err := s.activity.acquire(root, "different", true)
	if err != nil {
		t.Fatal(err)
	}
	defer other.release()
	if _, err := s.activity.acquire(root, "different", false); err == nil {
		t.Fatal("install acquired root while deleting")
	}
}

func uninstallFixture(t *testing.T) (*service, string, Deps) {
	t.Helper()
	deps := testDeps(t)
	s, err := newService(deps)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := s.Settings()
	if err != nil {
		t.Fatal(err)
	}
	cfg.GameRoot = t.TempDir()
	if err := s.SaveSettings(cfg); err != nil {
		t.Fatal(err)
	}
	return s, cfg.GameRoot, deps
}

func putGameFile(t *testing.T, root, name, data string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func checkGameFile(t *testing.T, root, name, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(root, name))
	if err != nil || string(got) != want {
		t.Fatalf("%s = %q, %v; want %q", name, got, err, want)
	}
}

func TestDeleteVersion(t *testing.T) {
	for _, id := range []string{"vanilla", "isolated", "my-pack"} {
		t.Run(id, func(t *testing.T) {
			s, root, _ := uninstallFixture(t)
			ctx := t.Context()
			json := "{}"
			if id == "my-pack" {
				json = `{"inheritsFrom":"base"}`
			}
			putGameFile(t, root, "versions/"+id+"/"+id+".json", json)
			for _, name := range []string{"mods/a.jar", "saves/world/level.dat", "options.txt"} {
				putGameFile(t, root, "versions/"+id+"/"+name, "isolated")
			}
			keep := []string{"versions/base/base.json", "libraries/x.jar", "assets/a", "runtime/java", "mods/b.jar", "options.txt", "saves/world/level.dat"}
			for _, name := range keep {
				putGameFile(t, root, name, "{}")
			}
			for _, in := range []instance.Instance{
				{ID: "first", VersionID: id, Isolated: id != "vanilla"},
				{ID: "second", VersionID: id}, {ID: "keep", VersionID: "base"},
			} {
				if err := s.SaveInstance(ctx, in); err != nil {
					t.Fatal(err)
				}
			}
			head, tail := "{\r\n\t\"a\":1e7,\"profiles\":{", "},\"version\":3}\r\n"
			saved := ` "keep" : { "custom": [1e+3,"<tag>"], "lastVersionId": "base" }`
			remove := `{"lastVersionId":"` + id + `"}`
			putGameFile(t, root, instance.LauncherProfilesFile, head+`"a":`+remove+","+saved+`,"b":`+remove+tail)
			tid := s.DeleteVersion(id)
			if err := s.tasks.Wait(ctx, tid); err != nil {
				t.Fatal(err)
			}
			if info := findTask(t, s, tid); info.Progress.Items != 3 || info.State != task.Succeeded {
				t.Fatal(info)
			}
			for _, name := range keep {
				checkGameFile(t, root, name, "{}")
			}
			checkGameFile(t, root, instance.LauncherProfilesFile, head+saved+tail)
			dirs, err := os.ReadDir(filepath.Join(root, "versions"))
			if err != nil || len(dirs) != 1 || dirs[0].Name() != "base" {
				t.Fatalf("remaining: %v, %v", dirs, err)
			}
			list, err := s.Instances(ctx)
			if err != nil || len(list) != 1 || list[0].ID != "keep" {
				t.Fatalf("instances: %v, %v", list, err)
			}
		})
	}
}

func TestDeleteVersionRefusesParentsAndInvalidTargets(t *testing.T) {
	s, root, _ := uninstallFixture(t)
	for _, child := range []string{"fabric", "quilt"} {
		putGameFile(t, root, "versions/"+child+"/"+child+".json", `{"inheritsFrom":"base"}`)
	}
	putGameFile(t, root, "versions/base/base.json", "{}")
	putGameFile(t, root, "versions/unknown/notes", "preserve")
	putGameFile(t, root, "saves/world", "preserve")
	putGameFile(t, root, instance.LauncherProfilesFile, `{"profiles":{"p":{"lastVersionId":"base"}}}`)
	if err := s.SaveInstance(t.Context(), instance.Instance{ID: "test", VersionID: "base"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"base", "", ".", "..", "../saves", `..\saves`, "base.", "base:stream", "unknown", "BASE"} {
		err := s.tasks.Wait(t.Context(), s.DeleteVersion(id))
		if err == nil || (id == "base" && (!strings.Contains(err.Error(), "fabric") || !strings.Contains(err.Error(), "quilt"))) {
			t.Fatalf("delete %q returned %v", id, err)
		}
	}
	checkGameFile(t, root, "versions/base/base.json", "{}")
	checkGameFile(t, root, "versions/unknown/notes", "preserve")
	checkGameFile(t, root, "saves/world", "preserve")
	checkGameFile(t, root, instance.LauncherProfilesFile, `{"profiles":{"p":{"lastVersionId":"base"}}}`)
	if _, err := s.instances.Get(t.Context(), "test"); err != nil {
		t.Fatal(err)
	}
}

func uninstallLink(t *testing.T, target, link string) {
	t.Helper()
	if os.PathSeparator == '\\' {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("junction: %v: %s", err, out)
		}
	} else if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteVersionLinks(t *testing.T) {
	for _, link := range []string{"versions", "versions/base", "versions/base/mods"} {
		t.Run(link, func(t *testing.T) {
			s, root, _ := uninstallFixture(t)
			outside := t.TempDir()
			name := "base.json"
			if link == "versions" {
				name = "base/base.json"
			}
			putGameFile(t, outside, name, "{}")
			if err := os.MkdirAll(filepath.Dir(filepath.Join(root, link)), 0o755); err != nil {
				t.Fatal(err)
			}
			if link == "versions/base/mods" {
				putGameFile(t, root, "versions/base/base.json", "{}")
			}
			uninstallLink(t, outside, filepath.Join(root, link))
			err := s.tasks.Wait(t.Context(), s.DeleteVersion("base"))
			if link == "versions/base/mods" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "链接") {
				t.Fatalf("link refusal: %v", err)
			}
			checkGameFile(t, outside, name, "{}")
		})
	}
}

func TestDeleteVersionInterruptedCleanup(t *testing.T) {
	s, root, deps := uninstallFixture(t)
	putGameFile(t, root, "versions/old-pack/old-pack.json", "{}")
	putGameFile(t, root, "versions/old-pack/saves/data", "old")
	putGameFile(t, root, "versions/.minego-trash-user-123/notes", "preserve")
	versions, err := openVersions(root)
	if err != nil {
		t.Fatal(err)
	}
	defer versions.Close()
	info, err := versions.Lstat("old-pack")
	if err != nil {
		t.Fatal(err)
	}
	const trash = ".minego-trash-old-pack-123"
	if err := s.detachVersion(t.Context(), root, versions, info, "old-pack", trash); err != nil {
		t.Fatal(err)
	}
	// Simulate interruption after removal of only the JSON.
	if err := versions.Remove(filepath.Join(trash, "old-pack.json")); err != nil {
		t.Fatal(err)
	}
	if list, err := s.versions.Installed(t.Context()); err != nil || len(list) != 0 {
		t.Fatalf("installed: %v %v", list, err)
	}
	next, err := newService(deps)
	if err != nil {
		t.Fatal(err)
	}
	next.cleanup.Wait()
	if _, err := versions.Stat(trash); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("trash: %v", err)
	}
	checkGameFile(t, root, "versions/.minego-trash-user-123/notes", "preserve")
}

// Startup must not wait for a leftover to be deleted, however large it is.
func TestVersionTrashIsPurgedInBackground(t *testing.T) {
	s, root, _ := uninstallFixture(t)
	const trash = ".minego-trash-pack-123"
	putGameFile(t, root, "versions/"+trash+"/"+trash, "")
	putGameFile(t, root, "versions/"+trash+"/saves/data", "old")
	release := make(chan struct{})
	s.purge = func(versions *os.Root, name string) error {
		<-release
		return purgeVersion(versions, name)
	}
	s.cleanupVersionTrash(root) // Deadlocks here if it purges by itself.
	checkGameFile(t, root, "versions/"+trash+"/saves/data", "old")
	close(release)
	s.cleanup.Wait()
	if _, err := os.Stat(filepath.Join(root, "versions", trash)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("trash: %v", err)
	}
}

type failSecondDelete struct{ instance.Store }

func (f failSecondDelete) Delete(ctx context.Context, id string) error {
	if id == "b" {
		return errors.New("locked")
	}
	return f.Store.Delete(ctx, id)
}

func TestDeleteVersionRestoresOnRecordError(t *testing.T) {
	s, root, _ := uninstallFixture(t)
	putGameFile(t, root, "versions/base/base.json", "{}")
	for _, id := range []string{"a", "b"} {
		if err := s.SaveInstance(t.Context(), instance.Instance{ID: id, VersionID: "base"}); err != nil {
			t.Fatal(err)
		}
	}
	s.instances = failSecondDelete{s.instances}
	if err := s.tasks.Wait(t.Context(), s.DeleteVersion("base")); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("delete: %v", err)
	}
	checkGameFile(t, root, "versions/base/base.json", "{}")
	if list, err := s.Instances(t.Context()); err != nil || len(list) != 2 {
		t.Fatalf("instances: %v, %v", list, err)
	}
}

// Exercise the real installer, stores, local catalog, task events and
// launcher together. All downloads go to fake Mojang, Java is a test binary.
func TestIntegrationDeleteModpackAndLaunchParent(t *testing.T) {
	e := newE2E(t)
	e.settings(t)
	game := e.w.release.ID
	data := mrpack(t, "isolated-pack", game, nil, []any{}, map[string]string{
		"overrides/options.txt": "pack settings",
	})
	path := writeFile(t, filepath.Join(t.TempDir(), "local.mrpack"), data)
	if err := waitTask(t, e, e.s, ModpackRequest{Path: path}); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	list, err := e.s.Instances(ctx)
	if err != nil || len(list) != 1 || !list[0].Isolated {
		t.Fatalf("pack instance: %v, %v", list, err)
	}
	id := list[0].VersionID
	checkGameFile(t, e.root, "versions/"+id+"/options.txt", "pack settings")
	if err := e.s.tasks.Wait(ctx, e.s.DeleteVersion(game)); err == nil || !strings.Contains(err.Error(), id) {
		t.Fatalf("expected parent refusal naming %q: %v", id, err)
	}
	events := e.runTask(t, e.s.DeleteVersion(id))
	if end := events[len(events)-1]; end.Kind != event.TaskFinished {
		t.Fatalf("uninstall: %+v", end)
	}
	if list, err := e.s.Instances(ctx); err != nil || len(list) != 0 {
		t.Fatalf("remaining instances: %v, %v", list, err)
	}
	versions, err := e.s.Versions(ctx)
	if err != nil || len(versions.Installed) != 1 || versions.Installed[0].ID != game {
		t.Fatalf("catalog: %+v, %v", versions, err)
	}
	checkFiles(t, e.root, e.w.release.files(e.plat))
	e.launch(t)
}
