package fakecore

import (
	"context"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/SamuelChung2010/MineGo/core"
	"github.com/SamuelChung2010/MineGo/core/content"
)

type localFolder struct {
	version, world string
	typ            content.ProjectType
}

func (f *FakeCore) folderLocked(id string, t content.ProjectType, world string) (localFolder, error) {
	in, ok := f.instanceLocked(id)
	if !ok {
		return localFolder{}, fmt.Errorf("找不到实例：%s", id)
	}
	key := localFolder{typ: t}
	if in.Isolated {
		key.version = in.VersionID
	}
	switch t {
	case content.Map:
		return key, fmt.Errorf("暂不支持管理已安装的地图")
	case content.Datapack:
		if world == "" || !slices.Contains(f.worlds[id], world) {
			return key, fmt.Errorf("请选择有效的世界")
		}
		key.world = world
	case content.Mod, content.ResourcePack, content.Shader:
	default:
		return key, fmt.Errorf("未知的资源类型：%s", t)
	}
	return key, nil
}

func (f *FakeCore) recordLocalLocked(req core.ContentRequest) {
	typ := req.Type
	if typ == content.Datapack && strings.HasSuffix(strings.ToLower(req.File.FileName), ".jar") {
		typ = content.Mod
	}
	key, err := f.folderLocked(req.InstanceID, typ, req.World)
	if err != nil {
		return
	}
	if f.localFiles == nil {
		f.localFiles = make(map[localFolder][]content.LocalFile)
	}
	if localIndex(f.localFiles[key], req.File.FileName) >= 0 {
		return
	}
	f.localFiles[key] = append(f.localFiles[key], content.LocalFile{
		FileName: req.File.FileName, Name: req.File.DisplayName, Version: req.File.VersionNumber,
		Size: req.File.Size, ModTime: time.Now(), Enabled: true,
	})
}

func localIndex(files []content.LocalFile, name string) int {
	return slices.IndexFunc(files, func(f content.LocalFile) bool { return f.FileName == name })
}

// InstalledContent returns the current simulated files, including disabled ones.
func (f *FakeCore) InstalledContent(ctx context.Context, id string, t content.ProjectType, world string) ([]content.LocalFile, error) {
	if err := f.wait(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.opts.ContentErr != nil {
		return nil, f.opts.ContentErr
	}
	key, err := f.folderLocked(id, t, world)
	if err != nil {
		return nil, err
	}
	return slices.Clone(f.localFiles[key]), nil
}

// ContentDirectory returns a placeholder for the simulated content folder.
func (f *FakeCore) ContentDirectory(ctx context.Context, id string, t content.ProjectType, world string) (string, error) {
	if err := f.wait(ctx); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.folderLocked(id, t, world); err != nil {
		return "", err
	}
	return "/fake-content", nil
}

// SetContentEnabled renames a simulated file in its instance or shared folder.
func (f *FakeCore) SetContentEnabled(ctx context.Context, id string, t content.ProjectType, world, name string, enabled bool) error {
	if err := f.wait(ctx); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key, err := f.folderLocked(id, t, world)
	if err != nil {
		return err
	}
	files := f.localFiles[key]
	i := localIndex(files, name)
	if i < 0 {
		return fs.ErrNotExist
	}
	if files[i].Enabled == enabled {
		return nil
	}
	dest := strings.TrimSuffix(name, ".disabled")
	if !enabled {
		dest = name + ".disabled"
	}
	if localIndex(files, dest) >= 0 {
		return fs.ErrExist
	}
	files[i].FileName, files[i].Enabled = dest, enabled
	return nil
}

// DeleteContent removes one simulated file, leaving install history intact.
func (f *FakeCore) DeleteContent(ctx context.Context, id string, t content.ProjectType, world, name string) error {
	if err := f.wait(ctx); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key, err := f.folderLocked(id, t, world)
	if err != nil {
		return err
	}
	files := f.localFiles[key]
	i := localIndex(files, name)
	if i < 0 {
		return fs.ErrNotExist
	}
	f.localFiles[key] = slices.Delete(files, i, i+1)
	return nil
}
