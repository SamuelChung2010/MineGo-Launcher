package crash

import (
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	hidden = "***"

	slash    = `(?:[/\\]|%2F|%5C)`
	userDirs = slash + `(?:Users|home|Documents(?: |%20|\+)and(?: |%20|\+)Settings)` + slash + `+`
	// Any percent-encoded byte but a slash.
	percentOther = `%(?:[013-46-9a-f][0-9a-f]|2[0-9a-e]|5[0-9abd-f])`
)

var (
	// The account name is the directory below these, in every spelling:
	// C:\Users\me, C:\\Users\\me in JSON, file:///Users/me, /home/me.
	// %2FUsers%2Fme in a URL's query.
	reUserDir = regexp.MustCompile(`(?i)(` + userDirs + `)((?:[^/\\:*?"<>|\r\n%]|` + percentOther + `)+)(` + slash + `)`)
	// The same at the end of a path.
	reUserDirEnd = regexp.MustCompile(`(?i)(` + userDirs + `)((?:[^/\\:*?"<>|\s;,')\]%&]|` + percentOther + `)+)`)
	// Environment and system properties in a JVM's hs_err file.
	rePersonalValue = regexp.MustCompile(`(?im)\b((?:USER|USERNAME|LOGNAME|USERDOMAIN|USERDOMAIN_ROAMINGPROFILE|COMPUTERNAME|HOSTNAME|LOGONSERVER|user\.name)\s*=\s*)[^\r\n]*`)
	// On a command line, up to the next argument: the name can have spaces.
	reUserProperty = regexp.MustCompile(`(?im)(-Duser\.name=).*?( -|\r?$)`)
	// Credentials in headers, settings and JSON, also JSON inside another
	// string. Their values take too many forms to tell where one ends, so the
	// rest of the line goes, or the next line when the value is there.
	reCredential = regexp.MustCompile(`(?i)([\w-]*(?:token|passw(?:or)?d|secret|authorization|ticket|credentials?|cookie|api[-_ ]?key)\\*["']?\s*[:=]\s*)[^\r\n]+`)
	// Microsoft's refresh tokens, Xbox tokens, bearer tokens and JSON web
	// tokens, wherever they are.
	reTokenShape = regexp.MustCompile(`\bM\.[CR]\d+_[^\s"'\\,;&}<\]]+|\bXBL3\.0\s+x=[^\s"'\\]+|\b[Bb]earer\s+[\w.~+/=-]{8,}|\beyJ[\w-]{8,}\.[\w-]+(?:\.[\w-]*)?`)
	// Account IDs on the game's command line, or in Forge's list of it:
	// [--uuid, 1234, --xuid, 5678].
	reAccountArg = regexp.MustCompile(`(?i)(--(?:xuid|clientId|uuid)[\s=,]+)[^\s,\]]+`)
)

// Redactor removes personal data from text that leaves the launcher.
type Redactor struct {
	// Credentials removes tokens and passwords.
	Credentials func(string) string
	// Dirs are personal directories and what to show for them. Longer ones
	// win.
	Dirs map[string]string
	// Names are the user's login name and computer name.
	Names []string
}

// Redact returns text without credentials, personal directories and names.
func (r Redactor) Redact(text string) string {
	if r.Credentials != nil {
		text = r.Credentials(text)
	}
	text = reCredential.ReplaceAllString(text, "${1}"+hidden)
	text = reTokenShape.ReplaceAllString(text, hidden)
	text = reUserProperty.ReplaceAllString(text, "${1}"+hidden+"${2}")
	text = reAccountArg.ReplaceAllString(text, "${1}"+hidden)
	text = rePersonalValue.ReplaceAllString(text, "${1}"+hidden)
	dirs := make([]string, 0, len(r.Dirs))
	for dir := range r.Dirs {
		if len(dir) > 3 { // never "/" or "C:\"
			dirs = append(dirs, dir)
		}
	}
	slices.SortFunc(dirs, func(a, b string) int { return len(b) - len(a) })
	for _, dir := range dirs {
		for _, form := range spellings(filepath.Clean(dir)) {
			text = replaceFold(text, form, r.Dirs[dir], false)
		}
	}
	text = reUserDir.ReplaceAllString(text, "${1}"+hidden+"${3}")
	text = reUserDirEnd.ReplaceAllString(text, "${1}"+hidden)
	for _, name := range r.Names {
		// One or two letters would match everywhere, and the rules above
		// already cover paths and the environment.
		if utf8.RuneCountInString(name) >= 3 || len(name) > 3 {
			text = replaceFold(text, name, hidden, true)
			if escaped := url.PathEscape(name); escaped != name {
				text = replaceFold(text, escaped, hidden, true)
			}
		}
	}
	return text
}

// spellings are the ways a program writes dir: as is, with slashes, escaped
// for JSON and as part of a URL.
func spellings(dir string) []string {
	slashed := strings.ReplaceAll(dir, `\`, "/")
	out := []string{
		dir, strings.ReplaceAll(dir, `\`, `\\`), slashed, strings.ReplaceAll(slashed, " ", "%20"),
		(&url.URL{Path: slashed}).EscapedPath(), url.PathEscape(dir), url.QueryEscape(dir), url.QueryEscape(slashed),
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// replaceFold replaces old regardless of case, for Windows and macOS paths.
// With words, a match inside a longer ASCII word stays.
func replaceFold(text, old, with string, words bool) string {
	if old == "" {
		return text
	}
	re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(old))
	var b strings.Builder
	last := 0
	for _, m := range re.FindAllStringIndex(text, -1) {
		before, _ := utf8.DecodeLastRuneInString(text[:m[0]])
		after, _ := utf8.DecodeRuneInString(text[m[1]:])
		if words && (asciiWord(before) && asciiWord(rune(old[0])) || asciiWord(after) && asciiWord(rune(old[len(old)-1]))) {
			continue
		}
		// A directory must end there: /Users/me is no part of /Users/mei.
		if !words && (unicode.IsLetter(after) || unicode.IsDigit(after)) {
			continue
		}
		b.WriteString(text[last:m[0]])
		b.WriteString(with)
		last = m[1]
	}
	b.WriteString(text[last:])
	return b.String()
}

func asciiWord(r rune) bool {
	return r < utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r))
}
