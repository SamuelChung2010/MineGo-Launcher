package core

import (
	"archive/zip"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/SamuelChung2010/MineGo/core/meta"
)

const (
	optionsFile = "options.txt"
	// A real options.txt is a few KiB and an asset index under 1 MiB.
	maxOptionsBytes    = 1 << 20
	maxLangAssetsBytes = 32 << 20
)

// defaultChinese makes Simplified Chinese the language of a game that has
// none set yet. It adds one line to options.txt and never changes a language
// that the player or a modpack chose. It reports whether it wrote anything.
// Instances can share a game directory, so calls must not overlap.
//
// The mods Your Options Shall Be Respected (YOSBR) and Default Options apply
// a modpack's own options.txt only while the game directory has none. Creating
// one would discard the pack's settings, so the line goes into their copy.
func defaultChinese(gameRoot, gameDir string, v *meta.ClientJSON) (bool, error) {
	dir, err := openGameDir(gameRoot, gameDir)
	if err != nil {
		return false, err
	}
	defer dir.Close()
	for _, name := range []string{optionsFile, "config/yosbr/" + optionsFile, "config/defaultoptions/" + optionsFile} {
		info, err := dir.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		// A linked options.txt is shared with something else on purpose.
		if !info.Mode().IsRegular() {
			return false, fmt.Errorf("%s is not a regular file", name)
		}
		return addLanguage(dir, name, gameRoot, v)
	}
	code, err := chineseCode(gameRoot, v)
	if err != nil || code == "" {
		return false, err
	}
	// O_EXCL: a game that saves its settings first wins.
	f, err := dir.OpenFile(optionsFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return false, err
	}
	_, err = f.WriteString("lang:" + code + "\n")
	err = errors.Join(err, f.Close())
	return err == nil, err
}

// addLanguage appends the setting to an existing file in a single write.
// Replacing the file instead could undo what a running game saves at that
// moment, and would lose the file's owner and access rights.
func addLanguage(dir *os.Root, name, gameRoot string, v *meta.ClientJSON) (bool, error) {
	f, err := dir.Open(name)
	if err != nil {
		return false, err
	}
	data, err := readLimited(f, maxOptionsBytes)
	f.Close()
	if err != nil {
		return false, fmt.Errorf("read %s: %w", name, err)
	}
	if hasLanguage(data) {
		return false, nil
	}
	code, err := chineseCode(gameRoot, v)
	if err != nil || code == "" {
		return false, err
	}
	// Looking up the code takes a moment. Read again just before writing.
	f, err = dir.OpenFile(name, os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		return false, err
	}
	defer f.Close()
	if data, err = readLimited(f, maxOptionsBytes); err != nil {
		return false, fmt.Errorf("read %s: %w", name, err)
	}
	if hasLanguage(data) {
		return false, nil
	}
	_, err = f.WriteString(languageLine(data, code))
	return err == nil, err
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

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = fmt.Errorf("larger than %d bytes", limit)
	}
	return data, err
}

func hasLanguage(data []byte) bool {
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	// Java ends a line at CR, LF or both.
	for line := range bytes.FieldsFuncSeq(data, func(r rune) bool { return r == '\r' || r == '\n' }) {
		if bytes.HasPrefix(line, []byte("lang:")) {
			return true
		}
	}
	return false
}

// languageLine is what to append to data, in data's own line format.
func languageLine(data []byte, code string) string {
	eol := "\n"
	switch {
	case bytes.Contains(data, []byte("\r\n")):
		eol = "\r\n"
	case bytes.IndexByte(data, '\r') >= 0 && bytes.IndexByte(data, '\n') < 0:
		eol = "\r"
	}
	line := "lang:" + code + eol
	if n := len(data); n > 0 && data[n-1] != '\n' && data[n-1] != '\r' {
		line = eol + line
	}
	return line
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

	jar := cmp.Or(v.Jar, v.ID) // as on the class path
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
