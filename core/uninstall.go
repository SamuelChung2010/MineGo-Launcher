package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/SamuelChung2010/MineGo/core/install"
	"github.com/SamuelChung2010/MineGo/core/instance"
	"github.com/SamuelChung2010/MineGo/core/internal/fsutil"
	"github.com/SamuelChung2010/MineGo/core/launch"
	"github.com/SamuelChung2010/MineGo/core/task"
)

// The installer's private lock serializes installs. This outer root lock
// excludes deletion for the whole operation, including Java preparation,
// publishing the instance and the gap between repair and starting Java.
// Concurrent installs still queue inside the installer as before.
type rootActivity struct {
	mu     sync.Mutex
	active map[*rootUse]bool
}

type rootUse struct {
	owner             *rootActivity
	root              string
	dir               os.FileInfo
	version           string
	deleting, running bool
}

func (a *rootActivity) acquire(root, id string, deleting bool) (*rootUse, error) {
	dir, _ := os.Stat(root) // The first install may create the directory.
	u := &rootUse{owner: a, root: filepath.Clean(root), dir: dir, version: id, deleting: deleting}
	a.mu.Lock()
	defer a.mu.Unlock()
	for other := range a.active {
		if !strings.EqualFold(other.root, u.root) && !os.SameFile(other.dir, dir) {
			continue
		}
		switch {
		case other.deleting:
			return nil, errors.New("正在删除游戏版本，请稍后重试")
		case deleting && !other.running:
			return nil, errors.New("游戏目录正在安装或修复，请稍后重试")
		case deleting && strings.EqualFold(other.version, id):
			return nil, fmt.Errorf("版本 %s 正在运行，请先退出游戏", id)
		}
	}
	if a.active == nil {
		a.active = make(map[*rootUse]bool)
	}
	a.active[u] = true
	return u, nil
}

func (u *rootUse) release() {
	u.owner.mu.Lock()
	defer u.owner.mu.Unlock()
	delete(u.owner.active, u)
}

// Carry the actual install target through to Runner.Start. Neither an
// instance's display name nor its working directory identifies the version.
type versionTasks struct{ task.Manager }
type versionTask struct {
	task.Handle
	ctx context.Context
	use *rootUse
}
type versionTaskKey struct{}

func (h *versionTask) Context() context.Context { return h.ctx }

func (m versionTasks) Start(name string, fn task.Func) task.ID {
	return m.Manager.Start(name, func(h task.Handle) error {
		v := &versionTask{Handle: h}
		v.ctx = context.WithValue(h.Context(), versionTaskKey{}, v)
		defer func() {
			if v.use != nil {
				v.use.release()
			}
		}()
		return fn(v)
	})
}

func (a *rootActivity) install(h task.Handle, root, id string) error {
	// A step's Handle may wrap the task's (nextBatch); its context still
	// names the task.
	v, ok := h.Context().Value(versionTaskKey{}).(*versionTask)
	if !ok {
		return errors.New("core: missing version task")
	}
	if v.use != nil { // A modpack reserves the root before installing its base.
		if v.use.root != filepath.Clean(root) {
			return errors.New("core: install root changed")
		}
		return nil
	}
	var err error
	v.use, err = a.acquire(root, id, false)
	return err
}

type versionInstaller struct {
	install.Installer
	activity *rootActivity
}

func (i versionInstaller) Install(ctx context.Context, req install.Request, h task.Handle) error {
	if err := i.activity.install(h, req.Root, req.VersionID); err != nil {
		return err
	}
	return i.Installer.Install(ctx, req, h)
}

type versionRunner struct{ launch.Runner }

func (r versionRunner) Start(ctx context.Context, cmd *launch.Command, name string) (launch.Process, string, error) {
	v, ok := ctx.Value(versionTaskKey{}).(*versionTask)
	if !ok || v.use == nil || v.use.version == "" {
		return nil, "", errors.New("core: missing launch target")
	}
	proc, session, err := r.Runner.Start(ctx, cmd, name)
	if err != nil {
		return nil, "", err
	}
	// Transfer ownership to the process before the task can finish.
	u := v.use
	v.use = nil
	u.owner.mu.Lock()
	u.running = true
	u.owner.mu.Unlock()
	go func() {
		_ = proc.Wait()
		u.release()
	}()
	return proc, session, nil
}

const trashPrefix = ".minego-trash-"

func (s *service) DeleteVersion(id string) task.ID {
	// Pin the root at confirmation time, not when the worker is scheduled.
	s.mu.RLock()
	root, repo := s.gameRoot, s.versions
	s.mu.RUnlock()
	return s.tasks.Start("删除版本 "+id, func(h task.Handle) error {
		h.SetTotal(3, 0)
		h.SetStage("检查版本")
		if _, err := instance.VersionDir(root, id); err != nil {
			return fmt.Errorf("版本目录无效: %w", err)
		}
		if strings.Contains(id, ":") || strings.TrimRight(id, " .") != id || strings.HasPrefix(id, trashPrefix) {
			return fmt.Errorf("版本名无效: %q", id)
		}
		use, err := s.activity.acquire(root, id, true)
		if err != nil {
			return err
		}
		defer use.release()
		versions, err := openVersions(root)
		if err != nil {
			return fmt.Errorf("无法安全打开版本目录: %w", err)
		}
		defer versions.Close()
		target, err := plainDir(versions, id)
		if err != nil {
			return err
		}
		installed, err := repo.Installed(h.Context())
		if err != nil {
			return fmt.Errorf("检查版本继承关系失败: %w", err)
		}
		found := false
		var children []string
		for _, v := range installed {
			if v.ID == id {
				found = true
			} else if strings.EqualFold(v.InheritsFrom, id) {
				children = append(children, v.ID)
			}
		}
		if !found {
			return fmt.Errorf("未找到已安装版本 %q", id)
		}
		if len(children) != 0 {
			return fmt.Errorf("以下版本继承了 %s，请先删除它们：%s", id, strings.Join(children, "、"))
		}
		h.Add(1, 0)
		h.SetStage("移除版本和实例记录")
		trash := trashPrefix + id + "-" + strconv.FormatInt(s.clock.Now().UnixNano(), 10)
		if err := s.detachVersion(h.Context(), root, versions, target, id, trash); err != nil {
			return fmt.Errorf("移除版本 %s 失败: %w", id, err)
		}
		h.Add(1, 0)
		h.SetStage("删除文件")
		if err := s.purge(versions, trash); err != nil {
			return fmt.Errorf("版本已移除，残留文件将在下次启动时重试清理: %w", err)
		}
		h.Add(1, 0)
		return nil
	})
}

// Pin versions itself before doing any rename or recursive removal. Opening
// relative to gameRoot confines resolution even if a link is swapped in.
func openVersions(root string) (*os.Root, error) {
	if !filepath.IsAbs(root) {
		return nil, errors.New("游戏目录必须是绝对路径")
	}
	game, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer game.Close()
	return openPlainDir(game, "versions")
}

func plainDir(parent *os.Root, name string) (os.FileInfo, error) {
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, fmt.Errorf("检查目录 %q: %w", name, err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("拒绝操作链接、junction 或非目录 %q", name)
	}
	return info, nil
}

func openPlainDir(parent *os.Root, name string) (*os.Root, error) {
	info, err := plainDir(parent, name)
	if err != nil {
		return nil, err
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	actual, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, actual) {
		dir.Close()
		return nil, fmt.Errorf("目录 %q 已改变", name)
	}
	return dir, nil
}

// Keep the directory intact until both stores have been updated. After
// rename, cancellation must not strand records pointing at a missing version.
func (s *service) detachVersion(ctx context.Context, root string, versions *os.Root, target os.FileInfo, id, trash string) (err error) {
	s.instanceMu.Lock()
	defer s.instanceMu.Unlock()
	list, err := s.instances.List(ctx)
	if err != nil {
		return err
	}
	profiles := filepath.Join(root, instance.LauncherProfilesFile)
	updated, err := pruneProfiles(profiles, id)
	if err != nil {
		return fmt.Errorf("读取 launcher_profiles.json: %w", err)
	}
	if _, err := versions.Lstat(trash); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("无法保留临时目录 %q", trash)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := versions.Rename(id, trash); err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	var removed []instance.Instance
	defer func() {
		if err != nil {
			err = errors.Join(err, versions.Rename(trash, id))
			for _, in := range removed {
				err = errors.Join(err, s.instances.Save(ctx, in))
			}
		}
	}()
	moved, err := plainDir(versions, trash)
	if err != nil || !os.SameFile(target, moved) {
		return errors.New("版本目录已改变，拒绝删除")
	}
	for _, in := range list {
		if in.VersionID == id {
			if err := s.instances.Delete(ctx, in.ID); err != nil {
				return fmt.Errorf("删除实例 %s: %w", in.ID, err)
			}
			removed = append(removed, in)
		}
	}
	// A name alone never authorizes startup cleanup. Keep the marker
	// until all contents are gone, even if a file is locked on Windows.
	marker := filepath.Join(trash, trash)
	file, err := versions.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, versions.Remove(marker))
		}
	}()
	if err := file.Close(); err != nil {
		return err
	}
	if updated != nil {
		return fsutil.WriteFileAtomic(profiles, updated, 0o600)
	}
	return nil
}

func purgeVersion(versions *os.Root, trash string) error {
	dir, err := openPlainDir(versions, trash)
	if err != nil {
		return err
	}
	defer dir.Close()
	marker, err := dir.Lstat(trash)
	if err != nil || !marker.Mode().IsRegular() || marker.Size() != 0 {
		return errors.New("无有效清理标记")
	}
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() != trash {
			if err := dir.RemoveAll(e.Name()); err != nil {
				return err
			}
		}
	}
	if err := dir.Remove(trash); err != nil {
		return err
	}
	dir.Close()
	return versions.Remove(trash)
}

// cleanupVersionTrash finishes deletions that an earlier run left behind. Only
// the listing holds up startup: a leftover can be a modpack of many thousand
// files, so purging runs in the background. The names are fixed up front and
// so never include what DeleteVersion moves aside in this run. Quitting
// halfway is fine, as the marker goes last and the next start continues.
func (s *service) cleanupVersionTrash(root string) {
	versions, err := openVersions(root)
	if err != nil {
		return
	}
	entries, _ := fs.ReadDir(versions.FS(), ".")
	var trash []string
	for _, entry := range entries {
		name := entry.Name()
		suffix, ok := strings.CutPrefix(name, trashPrefix)
		if !ok || !entry.IsDir() {
			continue
		}
		i := strings.LastIndexByte(suffix, '-')
		if i <= 0 {
			continue
		}
		if stamp, err := strconv.ParseInt(suffix[i+1:], 10, 64); err == nil && stamp > 0 {
			trash = append(trash, name)
		}
	}
	if len(trash) == 0 {
		versions.Close()
		return
	}
	s.cleanup.Go(func() {
		defer versions.Close()
		for _, name := range trash {
			_ = s.purge(versions, name)
		}
	})
}

// pruneProfiles returns nil if nothing matched. Splice out whole members
// rather than re-encoding the document: launchers may keep arbitrary fields,
// number formats, key order, indentation and line endings here.
func pruneProfiles(path, id string) ([]byte, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("配置文件不是普通文件")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') || !json.Valid(data) {
		return nil, errors.New("无效的 JSON 对象")
	}
	for dec.More() {
		key, _ := dec.Token()
		if key != "profiles" {
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return nil, err
			}
			continue
		}
		if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
			return nil, errors.New("profiles 必须是对象")
		}
		start := dec.InputOffset()
		var kept []byte
		changed := false
		for dec.More() {
			before := dec.InputOffset()
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			var profile struct{ LastVersionID string }
			if err := dec.Decode(&profile); err != nil {
				return nil, err
			}
			if profile.LastVersionID == id {
				changed = true
				continue
			}
			member := data[before:dec.InputOffset()]
			if len(kept) == 0 && before != start {
				member = member[bytes.IndexByte(member, ',')+1:]
			}
			kept = append(kept, member...)
		}
		if changed {
			return bytes.Join([][]byte{data[:start], kept, data[dec.InputOffset():]}, nil), nil
		}
		break
	}
	return nil, nil
}
