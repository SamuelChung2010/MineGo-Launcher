package content

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/SamuelChung2010/MineGo/core/internal/fsutil"
)

const disabledSuffix = ".disabled"

// The game scans every directory containing pack.mcmeta under datapacks,
// including ones with a .disabled suffix. Keep disabled folders outside it.
const disabledPacks = ".minego-disabled-datapacks"

// localBase opens the install target, or its parent world for data packs
// so a move between the two folders stays confined to that world.
func localBase(gameRoot, gameDir string, t ProjectType, world string, create bool) (*os.Root, error) {
	if t == Map {
		return nil, errors.New("content: installed map management is not supported")
	}
	if _, err := fsutil.Within(gameRoot, gameDir); err != nil {
		return nil, err
	}
	base, err := resolveRealPath(gameDir)
	if err != nil {
		return nil, fmt.Errorf("content: resolve instance: %w", err)
	}
	// An empty File prevents the install-only datapack .jar shortcut.
	dir, _, err := targetDir(gameDir, base, t, File{}, world)
	if err != nil {
		return nil, err
	}
	if t == Datapack {
		dir = filepath.Dir(dir)
		create = false // Never recreate a missing save.
	}
	rel, err := filepath.Rel(gameRoot, dir)
	if err != nil || !filepath.IsLocal(rel) {
		return nil, fsutil.ErrOutside
	}
	info, err := os.Lstat(gameRoot)
	if err != nil {
		return nil, err
	}
	if info.Mode().Type() != fs.ModeDir {
		return nil, fmt.Errorf("content: invalid game root %q", gameRoot)
	}
	root, err := checkedRoot(info, os.OpenRoot, gameRoot)
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		next, err := childDir(root, part, create)
		root.Close()
		if err != nil {
			return nil, fmt.Errorf("content: open directory %q: %w", part, err)
		}
		root = next
	}
	return root, nil
}

// Lstat reports a Windows junction as ModeIrregular or ModeSymlink.
// Compare the opened directory to the checked entry in case it changed.
func childDir(parent *os.Root, name string, create bool) (*os.Root, error) {
	info, err := parent.Lstat(name)
	if create && errors.Is(err, fs.ErrNotExist) {
		if err := parent.Mkdir(name, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		info, err = parent.Lstat(name)
	}
	if err != nil {
		return nil, err
	}
	if info.Mode().Type() != fs.ModeDir {
		return nil, fmt.Errorf("%q is not a plain directory", name)
	}
	return checkedRoot(info, parent.OpenRoot, name)
}

func checkedRoot(info fs.FileInfo, open func(string) (*os.Root, error), name string) (*os.Root, error) {
	child, err := open(name)
	if err != nil {
		return nil, err
	}
	opened, err := child.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		child.Close()
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("content: directory %q changed", name)
	}
	return child, nil
}

// LocalDirectory returns the checked directory for the desktop file manager,
// creating missing content folders on explicit request.
func LocalDirectory(gameRoot, gameDir string, t ProjectType, world string) (string, error) {
	root, err := localBase(gameRoot, gameDir, t, world, true)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if t == Datapack {
		active, err := childDir(root, "datapacks", true)
		if err != nil {
			return "", err
		}
		defer active.Close()
		return active.Name(), nil
	}
	return root.Name(), nil
}

type localFolders struct {
	world, active, hidden *os.Root
}

func (d localFolders) close() {
	for _, root := range []*os.Root{d.hidden, d.active, d.world} {
		if root != nil {
			root.Close()
		}
	}
}

func openLocalFolders(gameRoot, gameDir string, t ProjectType, world string) (localFolders, error) {
	root, err := localBase(gameRoot, gameDir, t, world, false)
	if err != nil || t != Datapack {
		return localFolders{active: root}, err
	}
	d := localFolders{world: root}
	d.active, err = childDir(root, "datapacks", false)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		d.close()
		return localFolders{}, fmt.Errorf("content: open datapacks: %w", err)
	}
	d.hidden, err = childDir(root, disabledPacks, false)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		d.close()
		return localFolders{}, fmt.Errorf("content: open %q: %w", disabledPacks, err)
	}
	return d, nil
}

// The API identifies an entry by a single name. Fail closed if a manual
// move has left the same name in both folders, including a dangling link.
func (d localFolders) lookup(name string) (*os.Root, fs.FileInfo, error) {
	if !validName(name) || !filepath.IsLocal(name) {
		return nil, nil, fmt.Errorf("content: invalid file name %q", name)
	}
	var found *os.Root
	var info fs.FileInfo
	for _, root := range []*os.Root{d.active, d.hidden} {
		if root == nil {
			continue
		}
		fi, err := root.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if found != nil {
			return nil, nil, fmt.Errorf("content: duplicate data pack name %q: %w", name, fs.ErrExist)
		}
		found, info = root, fi
	}
	if found == nil {
		return nil, nil, fs.ErrNotExist
	}
	return found, info, nil
}

func localEntry(info fs.FileInfo, t ProjectType, name string, hidden bool) (LocalFile, error) {
	base, disabled := strings.CutSuffix(name, disabledSuffix)
	folder := info.Mode().Type() == fs.ModeDir && t != Mod
	if hidden && (!folder || !disabled) {
		return LocalFile{}, fmt.Errorf("content: invalid disabled pack %q", name)
	}
	packFolder := folder && t == Datapack
	if packFolder && !hidden {
		// Old .disabled directories in datapacks are still game-visible.
		base, disabled = name, false
	}
	if !validName(base) || !filepath.IsLocal(base) || (!packFolder && strings.HasSuffix(base, disabledSuffix)) {
		return LocalFile{}, fmt.Errorf("content: invalid file name %q", name)
	}
	ext := strings.ToLower(filepath.Ext(base))
	archive := info.Mode().IsRegular() && (ext == ".zip" || t == Mod && ext == ".jar")
	if folder || archive {
		return LocalFile{FileName: name, IsDir: info.IsDir(), Size: info.Size(), ModTime: info.ModTime(), Enabled: !disabled}, nil
	}
	return LocalFile{}, fmt.Errorf("content: unsupported %s entry %q", t, name)
}

// InstalledContent lists supported direct children in file name order.
// Browsing an empty instance does not create any folders.
func (s *Service) InstalledContent(ctx context.Context, gameRoot, gameDir string, t ProjectType, world string) ([]LocalFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d, err := openLocalFolders(gameRoot, gameDir, t, world)
	if errors.Is(err, fs.ErrNotExist) {
		return []LocalFile{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer d.close()
	var files []LocalFile
	for _, root := range []*os.Root{d.active, d.hidden} {
		if root == nil {
			continue
		}
		entries, err := fs.ReadDir(root.FS(), ".")
		if err != nil {
			return nil, fmt.Errorf("content: list %s: %w", t, err)
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			found, info, err := d.lookup(entry.Name())
			if errors.Is(err, fs.ErrExist) {
				return nil, err
			}
			if err != nil || found != root {
				continue
			}
			file, err := localEntry(info, t, entry.Name(), root == d.hidden)
			if err != nil {
				continue
			}
			readLocalMetadata(root, t, &file)
			files = append(files, file)
		}
	}
	if d.hidden != nil {
		slices.SortFunc(files, func(a, b LocalFile) int { return strings.Compare(a.FileName, b.FileName) })
	}
	return files, nil
}

// SetContentEnabled toggles the .disabled suffix without replacing a sibling.
func (s *Service) SetContentEnabled(ctx context.Context, gameRoot, gameDir string, t ProjectType, world, name string, enabled bool) error {
	return s.changeLocal(ctx, gameRoot, gameDir, t, world, name, func(d localFolders, root *os.Root, file LocalFile) error {
		if file.Enabled == enabled {
			return nil
		}
		dest := strings.TrimSuffix(name, disabledSuffix)
		if !enabled {
			dest = name + disabledSuffix
		}
		if !validName(dest) {
			return fmt.Errorf("content: invalid destination %q", dest)
		}
		if _, _, err := d.lookup(dest); err == nil {
			return fmt.Errorf("content: %q: %w", dest, fs.ErrExist)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if file.IsDir && t == Datapack {
			from, to := "datapacks", disabledPacks
			if enabled {
				from, to = to, from
			}
			target, err := childDir(d.world, to, true)
			if err != nil {
				return err
			}
			defer target.Close()
			if _, err := target.Lstat(dest); err == nil {
				return fs.ErrExist
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return d.world.Rename(filepath.Join(from, name), filepath.Join(to, dest))
		}
		if file.IsDir {
			return root.Rename(name, dest)
		}
		return renameLocalFile(root, name, dest)
	})
}

// Claim the new name exclusively, including against a file created by
// another process after Lstat. On volumes without hard links (e.g. FAT),
// reserve the name with O_EXCL before renaming over our own empty file.
func renameLocalFile(root *os.Root, name, dest string) error {
	if err := root.Link(name, dest); err == nil {
		if err := root.Remove(name); err != nil {
			src, srcErr := root.Lstat(name)
			dst, dstErr := root.Lstat(dest)
			if srcErr == nil && dstErr == nil && os.SameFile(src, dst) {
				return errors.Join(err, root.Remove(dest))
			}
			return err
		}
		return nil
	} else if errors.Is(err, fs.ErrExist) {
		return err
	}
	f, err := root.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	reserved, statErr := f.Stat()
	if err := errors.Join(statErr, f.Close()); err != nil {
		return err
	}
	owns := func() bool {
		info, err := root.Lstat(dest)
		return err == nil && info.Size() == 0 && os.SameFile(info, reserved)
	}
	if !owns() {
		return fs.ErrExist
	}
	if err := root.Rename(name, dest); err != nil {
		if owns() {
			return errors.Join(err, root.Remove(dest))
		}
		return err
	}
	return nil
}

// DeleteContent removes one file or unpacked pack. Root.RemoveAll unlinks
// nested links themselves and never follows them into another directory.
func (s *Service) DeleteContent(ctx context.Context, gameRoot, gameDir string, t ProjectType, world, name string) error {
	return s.changeLocal(ctx, gameRoot, gameDir, t, world, name, func(_ localFolders, root *os.Root, file LocalFile) error {
		if file.IsDir {
			return root.RemoveAll(name)
		}
		return root.Remove(name)
	})
}

func (s *Service) changeLocal(ctx context.Context, gameRoot, gameDir string, t ProjectType, world, name string, change func(localFolders, *os.Root, LocalFile) error) error {
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	d, err := openLocalFolders(gameRoot, gameDir, t, world)
	if err != nil {
		return err
	}
	defer d.close()
	root, info, err := d.lookup(name)
	if err != nil {
		return err
	}
	file, err := localEntry(info, t, name, root == d.hidden)
	if err != nil {
		return err
	}
	if err := change(d, root, file); err != nil {
		return fmt.Errorf("content: %q: %w", name, err)
	}
	return nil
}
