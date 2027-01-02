// Package crash explains why a game ended abnormally and packs what someone
// needs to help: it finds known causes in the game's own output and removes
// credentials and personal paths from everything that leaves the launcher.
//
// Everything here is a pure function of its input and uses the standard
// library alone. Core (core/crash_session.go) remembers the sessions, reads
// the files and writes the report; front ends put the causes into words.
//
// The analysis reports only what the output states. It never guesses: a crash
// that matches nothing has no causes.
package crash

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Kind is a known cause of a crash.
type Kind string

// Known causes.
const (
	// MissingDependency: a mod needs another mod that is absent or has the
	// wrong version.
	MissingDependency Kind = "missing-dependency"
	// ModConflict: a mod is installed twice, or cannot run with another mod,
	// the loader or this version of the game.
	ModConflict Kind = "mod-conflict"
	// OutOfMemory: Java ran out of memory or could not reserve it.
	OutOfMemory Kind = "out-of-memory"
	// JavaVersion: the game or a mod needs another Java version.
	JavaVersion Kind = "java-version"
)

// Report says how a game session ended.
type Report struct {
	// Crashed is false when the game exited normally or was ended by the
	// player or the system.
	Crashed bool `json:"crashed"`
	// Causes are the causes found, most likely first. Empty means that the
	// cause of a crash is unknown.
	Causes []Cause `json:"causes,omitempty"`
}

// Cause is one likely cause.
type Cause struct {
	Kind Kind `json:"kind"`
	// Details name the mods or the Java version, one short line each, free
	// of personal data.
	Details []string `json:"details,omitempty"`
}

const (
	maxDetails     = 8
	maxDetailRunes = 160
)

var (
	// UnsupportedClassVersionError. Class file version 65 is Java 21.
	reClassVersion = regexp.MustCompile(`class file version (\d+)(?:\.\d+)?\).{0,80}?up to (\d+)`)
	// Minecraft before 1.13 with a mod loader on Java 9 or later.
	reOldGameNewJava = regexp.MustCompile(`AppClassLoader cannot be cast to (?:class )?java\.net\.URLClassLoader`)

	// As an exception is printed, not where someone writes about it.
	reOutOfMemory = regexp.MustCompile(`(?:^\s*|CDATA\[|Caused by: |Exception: |Exception in thread "[^"]*" )java\.lang\.OutOfMemoryError|insufficient memory for the Java Runtime Environment to continue|Could not reserve enough space for`)

	// Fabric Loader and older Quilt: "Mod 'A' (a) 1.0 requires version 2 or
	// later of mod 'B' (b), which is missing!"
	reFabricNeeds  = regexp.MustCompile(`[Mm]od '([^']*)' \([^)]*\) \S+ (?:requires|depends on) (.{1,120}?) of (?:mod )?(?:'([^']*)' \(([^)]*)\)|([^\s,]+)), (which is missing|but only the wrong version)`)
	reFabricBreaks = regexp.MustCompile(`[Mm]od '([^']*)' \([^)]*\) \S+ is incompatible with .{1,120}? of (?:mod )?(?:'([^']*)' \([^)]*\)|([^\s,]+)),`)

	// Forge and NeoForge.
	reForgeNeeds     = regexp.MustCompile(`Mod ID: '([^']*)', Requested by: '([^']*)', Expected range: '([^']*)', Actual version: '([^']*)'`)
	reForgeDuplicate = regexp.MustCompile(`Mod ID: '([^']*)' from mod files: (.+)`)
	// Forge up to 1.12.2.
	reOldForgeNeeds = regexp.MustCompile(`MissingModsException: Mod \S+ \(([^)]*)\) requires \[?(.+?)\]?$`)

	reSplitPackage = regexp.MustCompile(`ResolutionException: Modules (\S+) and (\S+) export package`)

	// "version 21 or later", "[21,)"
	reAtLeast = regexp.MustCompile(`^(?:version (\d+) or later|\[(\d+),\s*\))$`)
)

// Analyze finds the known causes that the texts, the game's log and crash
// reports, state. Details quote and shorten the texts, so redact the texts
// (Redactor) first.
func Analyze(texts ...string) []Cause {
	found := make(map[Kind][]string)
	add := func(k Kind, detail string) {
		detail = shorten(detail)
		if _, ok := found[k]; !ok {
			found[k] = nil
		}
		if detail != "" && len(found[k]) < maxDetails && !slices.Contains(found[k], detail) {
			found[k] = append(found[k], detail)
		}
	}
	for _, text := range texts {
		// Fabric prints warnings in the same words as errors. Only the lines
		// below an error's heading stopped the game.
		fatal := false
		for line := range strings.Lines(text) {
			line = strings.TrimRight(line, "\r\n")
			// The game prints its log as XML to the launcher.
			line, _, _ = strings.Cut(line, "]]>")
			if strings.Contains(line, "[CHAT]") {
				continue
			}
			switch {
			case strings.Contains(line, "Incompatible mod"), strings.Contains(line, "mods are incompatible"):
				fatal = true
			case strings.Contains(line, "Warnings were found"):
				fatal = false
			}
			analyzeLine(line, fatal, add)
		}
	}
	var causes []Cause
	// The first three stop the game at once; memory can also run out while
	// something else fails.
	for _, k := range []Kind{JavaVersion, MissingDependency, ModConflict, OutOfMemory} {
		if details, ok := found[k]; ok {
			causes = append(causes, Cause{Kind: k, Details: details})
		}
	}
	return causes
}

func analyzeLine(line string, fatal bool, add func(Kind, string)) {
	if strings.Contains(line, "class file version") {
		if m := reClassVersion.FindStringSubmatch(line); m != nil {
			add(JavaVersion, "需要 Java "+javaOfClass(m[1])+"，当前是 Java "+javaOfClass(m[2]))
		}
	}
	if reOldGameNewJava.MatchString(line) {
		add(JavaVersion, "需要 Java 8，当前的 Java 太新")
	}
	if reOutOfMemory.MatchString(line) {
		add(OutOfMemory, "")
	}
	if fatal && strings.Contains(line, "od '") {
		if m := reFabricNeeds.FindStringSubmatch(line); m != nil {
			needs(add, m[1], cmp.Or(m[4], m[5]), cmp.Or(m[3], m[5]), m[2])
		}
		if m := reFabricBreaks.FindStringSubmatch(line); m != nil {
			add(ModConflict, m[1]+" 与 "+cmp.Or(m[2], m[3])+" 不兼容")
		}
	}
	if strings.Contains(line, "Mod ID: '") {
		if m := reForgeNeeds.FindStringSubmatch(line); m != nil {
			needs(add, m[2], m[1], m[1], m[3])
		}
		if m := reForgeDuplicate.FindStringSubmatch(line); m != nil {
			add(ModConflict, m[1]+" 重复："+m[2])
		}
	}
	if m := reOldForgeNeeds.FindStringSubmatch(line); m != nil {
		add(MissingDependency, m[1]+" 需要 "+m[2])
	}
	if m := reSplitPackage.FindStringSubmatch(line); m != nil {
		add(ModConflict, m[1]+" 与 "+m[2]+" 包含相同的内容")
	}
}

// needs files mod's requirement of name (with the given ID) in the version
// range want. Loaders treat Java, the game and themselves as mods, too.
func needs(add func(Kind, string), mod, id, name, want string) {
	switch strings.ToLower(id) {
	case "java":
		name = "Java（" + want + "）"
		if m := reAtLeast.FindStringSubmatch(want); m != nil {
			name = "Java " + cmp.Or(m[1], m[2]) + " 或更新版本"
		}
		add(JavaVersion, mod+" 需要 "+name)
	case "minecraft", "forge", "neoforge", "fabricloader", "fabric-loader", "quilt_loader":
		add(ModConflict, mod+" 需要 "+name+"（"+want+"）")
	default:
		add(MissingDependency, mod+" 需要 "+name+"（"+want+"）")
	}
}

func javaOfClass(version string) string {
	n, err := strconv.Atoi(version)
	if err != nil || n < 45 {
		return "?"
	}
	return strconv.Itoa(n - 44)
}

func shorten(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxDetailRunes {
		return string(r[:maxDetailRunes]) + "…"
	}
	return s
}
