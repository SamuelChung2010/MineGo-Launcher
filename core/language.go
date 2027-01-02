package core

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"

	"github.com/SamuelChung2010/MineGo/core/meta"
)

const (
	optionsFile = "options.txt"
	// A real options.txt is a few KiB and an asset index under 1 MiB.
	maxOptionsBytes    = 1 << 20
	maxLangAssetsBytes = 32 << 20
)

// packDefaults are where the mods Your Options Shall Be Respected (YOSBR) and
// Default Options keep a modpack's own options.txt. Both apply it only while
// the game directory has none, so creating one would discard the pack's
// settings.
var packDefaults = [...]string{"config/yosbr/" + optionsFile, "config/defaultoptions/" + optionsFile}

// defaultChinese makes Simplified Chinese the language of a game that has
// none set yet. It adds one line to options.txt and never changes a language
// that the player or a modpack chose. It reports whether it wrote anything.
func defaultChinese(gameRoot, gameDir string, v *meta.ClientJSON) (bool, error) {
	dir, err := openGameDir(gameRoot, gameDir)
	if err != nil {
		return false, err
	}
	defer dir.Close()
	name := optionsFile
	old, err := readOptions(dir, name)
	for _, p := range packDefaults {
		if !errors.Is(err, fs.ErrNotExist) {
			break
		}
		if old, err = readOptions(dir, p); err == nil {
			name = p
		}
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if hasLanguage(old.data) {
		return false, nil
	}
	code, err := chineseCode(gameRoot, v)
	if err != nil || code == "" {
		return false, err
	}
	if err := replaceOptions(dir, name, addLanguage(old.data, code), old.mode); err != nil {
		return false, err
	}
	return true, nil
}

// openGameDir opens gameDir, which is gameRoot or below it, without following
// a link out of gameRoot.
func openGameDir(gameRoot, gameDir string) (*os.Root, error) {
	rel, err := filepath.Rel(gameRoot, gameDir)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(gameRoot)
	if err != nil || rel == "." {
		return root, err
	}
	defer root.Close()
	return root.OpenRoot(rel)
}

type options struct {
	data []byte
	mode fs.FileMode // 0 when there is no file yet
}

func readOptions(dir *os.Root, name string) (options, error) {
	info, err := dir.Lstat(name)
	if err != nil {
		return options{}, err
	}
	// A linked options.txt is shared on purpose; replacing it would cut the link.
	if !info.Mode().IsRegular() {
		return options{}, fmt.Errorf("%s is not a regular file", name)
	}
	f, err := dir.Open(name)
	if err != nil {
		return options{}, err
	}
	defer f.Close()
	data, err := readLimited(f, maxOptionsBytes)
	if err != nil {
		return options{}, fmt.Errorf("read %s: %w", name, err)
	}
	return options{data: data, mode: info.Mode().Perm()}, nil
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = fmt.Errorf("larger than %d bytes", limit)
	}
	return data, err
}

func hasLanguage(data []byte) bool {
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	for line := range bytes.Lines(data) {
		if bytes.HasPrefix(line, []byte("lang:")) {
			return true
		}
	}
	return false
}

// addLanguage appends the setting and keeps every existing byte: old versions
// write options.txt in the system's code page.
func addLanguage(data []byte, code string) []byte {
	eol := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		eol = "\r\n"
	}
	out := bytes.Clone(data)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, eol...)
	}
	return append(out, "lang:"+code+eol...)
}

func replaceOptions(dir *os.Root, name string, data []byte, mode fs.FileMode) (err error) {
	if mode == 0 {
		mode = 0o644
	} else if mode&0o200 == 0 {
		return fmt.Errorf("%s is read-only", name)
	}
	tmp := path.Join(path.Dir(name), ".minego-options-"+rand.Text()+".tmp")
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = dir.Remove(tmp)
		}
	}()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return dir.Rename(tmp, name)
}

// chineseCode is the game's own name for Simplified Chinese, "" when v has no
// such language or that cannot be told. It looks at the installed files, not
// at the version number, so snapshots, modded and future versions need no
// rule of their own:
//
//   - 1.11 and later index minecraft/lang/zh_cn.json (.lang before 1.13)
//   - 1.7.10 to 1.10.2 index minecraft/lang/zh_CN.lang
//   - 1.6 to 1.7.4 index lang/zh_CN.lang. That index is shared with versions
//     older than language support, so the client jar decides.
//   - 1.1 to 1.5.2 hold lang/zh_CN.lang in the client jar
func chineseCode(gameRoot string, v *meta.ClientJSON) (string, error) {
	if v == nil || v.AssetIndex == nil {
		return "", nil
	}
	f, err := os.Open(filepath.Join(gameRoot, "assets", "indexes", v.AssetIndex.ID+".json"))
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := readLimited(f, maxLangAssetsBytes)
	if err != nil {
		return "", fmt.Errorf("read asset index: %w", err)
	}
	var index struct {
		Objects map[string]struct{} `json:"objects"`
	}
	if err := json.Unmarshal(data, &index); err != nil {
		return "", fmt.Errorf("decode asset index: %w", err)
	}
	has := func(name string) bool { _, ok := index.Objects[name]; return ok }
	switch {
	case has("minecraft/lang/zh_cn.json"), has("minecraft/lang/zh_cn.lang"):
		return "zh_cn", nil
	case has("minecraft/lang/zh_CN.lang"):
		return "zh_CN", nil
	}

	jar := v.ID
	if v.InheritsFrom != "" && v.Jar != "" {
		jar = v.Jar
	}
	z, err := zip.OpenReader(filepath.Join(gameRoot, "versions", jar, jar+".jar"))
	if err != nil {
		return "", fmt.Errorf("read client jar: %w", err)
	}
	defer z.Close()
	for _, f := range z.File {
		if f.Name == "lang/zh_CN.lang" || f.Name == "assets/minecraft/lang/en_US.lang" && has("lang/zh_CN.lang") {
			return "zh_CN", nil
		}
	}
	return "", nil
}
