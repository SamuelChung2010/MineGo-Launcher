package core

import (
	"archive/zip"
	"bytes"
	"cmp"
	"crypto/rand"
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
		if _, err := dir.Lstat(name); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		return addLanguage(dir, name, gameRoot, v)
	}
	code, err := chineseCode(gameRoot, v)
	if err != nil || code == "" {
		return false, err
	}
	err = createOptions(dir, "lang:"+code+"\n")
	return err == nil, err
}

// createOptions publishes a complete options.txt. Unlike a rename, a link
// never replaces the file of a game that saved its settings first. A file
// system without links keeps the game's own default.
func createOptions(dir *os.Root, text string) error {
	tmp := ".minego-options-" + rand.Text() + ".tmp"
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	if err = errors.Join(err, f.Close()); err == nil {
		err = dir.Link(tmp, optionsFile)
	}
	return errors.Join(err, dir.Remove(tmp))
}

// addLanguage appends the setting to an existing file in a single write.
// Replacing the file instead could undo what a running game saves at that
// moment, and would lose the file's owner and access rights. A game takes no
// part in locking, so one that first sets a language between the last read and
// the write gets ours instead and keeps the rest.
func addLanguage(dir *os.Root, name, gameRoot string, v *meta.ClientJSON) (bool, error) {
	f, err := openOptions(dir, name, os.O_RDONLY)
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
	f, err = openOptions(dir, name, os.O_RDWR|os.O_APPEND)
	if err != nil {
		return false, err
	}
	wrote, err := appendLanguage(dir, name, f, code)
	err = errors.Join(err, f.Close())
	return wrote && err == nil, err
}

func appendLanguage(dir *os.Root, name string, f *os.File, code string) (bool, error) {
	// A hard link's other name can be outside the game directory.
	if n, err := linkCount(f); err != nil || n != 1 {
		return false, errors.Join(err, fmt.Errorf("%s is linked elsewhere", name))
	}
	data, err := readLimited(f, maxOptionsBytes)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", name, err)
	}
	if hasLanguage(data) {
		return false, nil
	}
	line := languageLine(data, code)
	if n, err := f.WriteString(line); err != nil {
		return false, errors.Join(err, undoAppend(dir, name, f, data, line[:n]))
	}
	return true, nil
}

// undoAppend removes what a failed write, on a full disk, left of a line: half
// a setting would look like the player's choice. Only f's own file holding
// exactly was and added is cut back, never what someone saved since.
func undoAppend(dir *os.Root, name string, f *os.File, was []byte, added string) (err error) {
	if added == "" {
		return nil
	}
	g, err := openOptions(dir, name, os.O_RDWR) // Windows cannot truncate in append mode
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, g.Close()) }()
	before, err := f.Stat()
	if err != nil {
		return err
	}
	now, err := g.Stat()
	if err != nil {
		return err
	}
	links, err := linkCount(g)
	if err != nil {
		return err
	}
	changed := fmt.Errorf("%s changed, half a line may be left in it", name)
	if !os.SameFile(before, now) || links != 1 {
		return changed
	}
	data, err := readLimited(g, 2*maxOptionsBytes)
	if err != nil {
		return err
	}
	if string(data) != string(was)+added {
		return changed
	}
	return g.Truncate(int64(len(was)))
}

// openOptions opens name itself, never what a link at name leads to: os.Root
// follows links that stay inside the directory.
func openOptions(dir *os.Root, name string, flag int) (*os.File, error) {
	info, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", name)
	}
	f, err := dir.OpenFile(name, flag, 0)
	if err != nil {
		return nil, err
	}
	now, err := f.Stat()
	if err != nil || !os.SameFile(info, now) {
		return nil, errors.Join(err, fmt.Errorf("%s was replaced", name), f.Close())
	}
	return f, nil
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
