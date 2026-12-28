package content

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/SamuelChung2010/MineGo/core/download"
	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/platform"
	"github.com/SamuelChung2010/MineGo/core/task"
)

const (
	maxMapEntries = 100_000
	maxMapBytes   = 4 << 30
)

func (s *Service) installMap(h task.Handle, base string, f File) error {
	if f.Source != CurseForge || !validName(f.FileName) || !strings.EqualFold(filepath.Ext(f.FileName), ".zip") {
		return errors.New("content: 请选择 CurseForge 地图 ZIP 文件")
	}
	df, err := s.verifiedDownload(f)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "minego-map-*")
	if err != nil {
		return fmt.Errorf("content: stage map download: %w", err)
	}
	defer os.RemoveAll(tmp)
	df.Path = filepath.Join(tmp, "map.zip")
	h.SetStage("download")
	if _, err = s.downloads.Fetch(h.Context(), []download.File{df}, h); err != nil {
		return err
	}
	h.SetStage("install")
	z, err := zip.OpenReader(df.Path)
	if err != nil {
		return fmt.Errorf("content: open map ZIP: %w", err)
	}
	defer z.Close()
	name, err := s.unpackMap(h.Context(), base, strings.TrimSuffix(f.FileName, filepath.Ext(f.FileName)), z.File, maxMapEntries, maxMapBytes)
	if err != nil {
		return fmt.Errorf("content: 安装地图失败: %w", err)
	}
	h.Log(event.Info, "content", "地图已安装到 saves/"+name)
	return nil
}

// mapPrefix validates even entries outside the save. The empty prefix means
// level.dat is at the archive root. ZIPs need not contain directory entries.
func mapPrefix(ctx context.Context, files []*zip.File) (string, error) {
	var prefix string
	found := false
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		name := strings.TrimSuffix(f.Name, "/")
		if !fs.ValidPath(name) || !filepath.IsLocal(name) || strings.Count(name, "/") > 64 {
			return "", fmt.Errorf("unsafe map path %q", f.Name)
		}
		for part := range strings.SplitSeq(name, "/") {
			if !validName(part) {
				return "", fmt.Errorf("unsafe map path %q", f.Name)
			}
		}
		switch f.Mode().Type() {
		case fs.ModeDir:
			if f.UncompressedSize64 != 0 {
				return "", fmt.Errorf("nonempty directory entry %q", name)
			}
		case 0:
			if path.Base(name) == "level.dat" {
				if found {
					return "", errors.New("压缩包中有多个 level.dat，请选择只含一张地图的文件")
				}
				prefix, _ = path.Split(name)
				found = true
			}
		default:
			return "", fmt.Errorf("unsupported map entry %q", name)
		}
	}
	if !found {
		return "", errors.New("地图中找不到 level.dat")
	}
	return prefix, nil
}

// Only the download uses the system temp directory. Extract inside a private
// wrapper on the saves volume so a single rename publishes the whole world.
// The wrapper itself never has a level.dat visible to the game's save list.
func (s *Service) unpackMap(ctx context.Context, base, name string, files []*zip.File, maxEntries int, maxBytes int64) (string, error) {
	if len(files) > maxEntries {
		return "", errors.New("地图文件数量超出限制")
	}
	prefix, err := mapPrefix(ctx, files)
	if err != nil {
		return "", err
	}
	if prefix != "" {
		name = path.Base(prefix)
	}
	if !validName(name) || !filepath.IsLocal(name) {
		name = "Map"
	}
	if err := os.MkdirAll(base, 0755); err != nil {
		return "", err
	}
	game, err := os.OpenRoot(base)
	if err != nil {
		return "", err
	}
	defer game.Close()
	saves, err := childDir(game, "saves", true)
	if err != nil {
		return "", err
	}
	defer saves.Close()
	temp := ".minego-map-" + rand.Text()
	if err := saves.Mkdir(temp, 0700); err != nil {
		return "", err
	}
	defer saves.RemoveAll(temp)
	staged := filepath.Join(temp, "world")
	if err := saves.Mkdir(staged, 0755); err != nil {
		return "", err
	}
	root, err := saves.OpenRoot(staged)
	if err != nil {
		return "", err
	}
	err = extractMap(ctx, root, files, prefix, maxBytes)
	root.Close()
	if err != nil {
		return "", err
	}

	return s.publishMap(ctx, saves, staged, name, platform.Current().OS, saves.Rename)
}

// Match fsutil.Rename's Windows backoff, but keep the rename rooted and
// choose a free name under the lock on every attempt, including retries.
func (s *Service) publishMap(ctx context.Context, saves *os.Root, staged, name string, host platform.OS, rename func(string, string) error) (string, error) {
	const (
		accessDenied     = syscall.Errno(5)  // ERROR_ACCESS_DENIED
		sharingViolation = syscall.Errno(32) // ERROR_SHARING_VIOLATION
	)
	deadline := time.Now().Add(1500 * time.Millisecond)
	wait := 2 * time.Millisecond
	for {
		s.publishMu.Lock()
		dest, err := freeMapName(ctx, saves, name)
		if err != nil {
			s.publishMu.Unlock()
			return "", err
		}
		err = rename(staged, dest)
		s.publishMu.Unlock()
		if err == nil {
			return dest, nil
		}
		// Another process may have created a save since the last Lstat.
		if _, statErr := saves.Lstat(dest); statErr == nil {
			continue
		}
		if host != platform.Windows || !(errors.Is(err, accessDenied) || errors.Is(err, sharingViolation)) {
			return "", err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(min(wait, remaining)):
			wait = min(wait*2, 50*time.Millisecond)
		}
	}
}

func freeMapName(ctx context.Context, saves *os.Root, name string) (string, error) {
	for i := 1; ; i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		dest := name
		if i > 1 {
			suffix := fmt.Sprintf(" (%d)", i)
			for len(name)+len(suffix) > 255 {
				_, n := utf8.DecodeLastRuneInString(name)
				name = name[:len(name)-n]
			}
			dest = name + suffix
		}
		if _, err := saves.Lstat(dest); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		return dest, nil
	}
}

func extractMap(ctx context.Context, root *os.Root, files []*zip.File, prefix string, remaining int64) error {
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, ok := strings.CutPrefix(f.Name, prefix)
		if !ok || rel == "" {
			continue
		}
		name := filepath.FromSlash(strings.TrimSuffix(rel, "/"))
		if f.Mode().IsDir() {
			if err := root.MkdirAll(name, 0755); err != nil {
				return err
			}
			continue
		}
		if err := root.MkdirAll(filepath.Dir(name), 0755); err != nil {
			return err
		}
		n, err := writeMapFile(ctx, root, name, f, remaining)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		remaining -= n
	}
	return nil
}

func writeMapFile(ctx context.Context, root *os.Root, name string, f *zip.File, remaining int64) (int64, error) {
	src, err := f.Open()
	if err != nil {
		return 0, err
	}
	defer src.Close()
	dst, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return 0, err
	}
	r := ctxReader{ctx, src}
	n, err := io.Copy(dst, io.LimitReader(r, remaining))
	if err == nil && n == remaining {
		// Probe for EOF and ZIP checksum errors without writing past the limit.
		if extra, readErr := io.CopyN(io.Discard, r, 1); extra != 0 {
			err = errors.New("地图解压大小超出限制")
		} else if !errors.Is(readErr, io.EOF) {
			err = readErr
		}
	}
	return n, errors.Join(err, dst.Close())
}
