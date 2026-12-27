// Portions of this file are derived from syaniclauncher/minecraft-lib-golang,
// mcl/command.go lines 24-232 at commit
// bcfeaa3584e414a915d9d3fc7f6a8641aa6fc04e (reuse checklist items A3, B14),
// Copyright (c) 2026, Syanic Launcher, under the BSD 2-Clause License.
// See THIRD_PARTY_NOTICES.md. Changes: Build is pure and creates, reads and
// checks no files (B14); the platform, the classpath separator and the path
// separator come from platform.Platform instead of runtime.GOOS; libraries are
// selected by meta.SelectLibraries; placeholders are expanded in one pass; the
// Java executable, the account and the launcher name are options without
// hidden defaults; the logging configuration is always passed; memory, extra
// JVM arguments and fullscreen are added; the library path and the classpath
// are added where the version's JVM arguments do not set them; each classpath
// entry comes once; the asset index is assetIndex.id where the version has
// one, as the installer downloads it, before assets; ${game_assets} follows
// the installer's layout of the old asset indexes instead of always naming
// assets/virtual/legacy.

package launch

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/SamuelChung2010/MineGo/core/meta"
	"github.com/SamuelChung2010/MineGo/core/platform"
)

// buildError is a failure of Build. It carries a code for task failures
// (task.Manager reads ErrorCode and Retryable through errors.As).
type buildError struct {
	code string
	msg  string
}

func (e *buildError) Error() string { return e.msg }

// ErrorCode returns the code a failed launch task reports.
func (e *buildError) ErrorCode() string { return e.code }

// Retryable reports false: the same version and options fail again.
func (e *buildError) Retryable() bool { return false }

// Errors wrapped by Build. Their messages, like every error of Build, never
// contain the access token.
var (
	// ErrInvalidVersion means the version cannot be launched as it is: it
	// has no main class, or names a file (its jar, its logging
	// configuration, its asset index) with something that is not a plain
	// file name.
	ErrInvalidVersion error = &buildError{code: "launch.invalid_version", msg: "launch: invalid version"}
	// ErrInvalidOptions means the options are incomplete or contradict each
	// other: no game root, no Java, no player, or bad memory sizes.
	ErrInvalidOptions error = &buildError{code: "launch.invalid_options", msg: "launch: invalid launch options"}
)

// Values the reference implementation passes where MineGo has nothing
// better (research/verify/results, T32).
const (
	// userType is ${user_type}; offline and Microsoft accounts both use it.
	userType = "msa"
	// userProperties is ${user_properties}, which only legacy versions read.
	userProperties = "{}"
	// clientID is ${clientid}, the launcher installation's telemetry ID.
	clientID = "0"
	// noValue stands for a missing access token or Xbox user ID.
	noValue = "0"
	// defaultWidth and defaultHeight fill ${resolution_width} and
	// ${resolution_height} without a custom resolution; versions only use
	// them behind the has_custom_resolution feature.
	defaultWidth  = "854"
	defaultHeight = "480"
)

// resourcesIndex is the asset index whose files go to <Root>/resources: the
// only one of Mojang's indexes with map_to_resources.
const resourcesIndex = "pre-1.6"

// NewBuilder returns the Builder of the launch package.
//
// Its Build is a pure function of the version, the platform and the options:
// it creates, reads and checks no files, so it can compute the command of
// any platform on any machine. Making sure the files it names exist is the
// installer's job (package install) before the launch.
func NewBuilder() Builder { return builder{} }

type builder struct{}

// Build implements Builder. v must be resolved: inheritsFrom merged, as
// meta.Repository.Resolve returns it.
//
// The command runs opt.Runtime.Javaw on Windows (Java when Javaw is empty)
// and opt.Runtime.Java elsewhere, in opt.GameDir (opt.Root when empty). Its
// Args do not repeat Path. They are, in order:
//
//  1. the version's JVM arguments whose rules allow p, then
//     -Djava.library.path=<natives> and -cp <classpath> unless those
//     arguments set them (versions before 1.13 have none);
//  2. -Xms and -Xmx, then opt.ExtraJVMArgs as given, so they can override
//     the version's own arguments;
//  3. the version's logging configuration,
//     <Root>/assets/log_configs/<file id>, which carries Mojang's Log4Shell
//     fix for old versions;
//  4. the main class;
//  5. the version's game arguments (minecraftArguments, split on spaces, for
//     versions before 1.13), then --width and --height for those old
//     versions, then --fullscreen.
//
// The has_custom_resolution feature is on when opt.Width and opt.Height are
// both positive; the demo and quick play features are off. Libraries come in
// the version's order, each followed by its legacy native jar, and the
// version jar <Root>/versions/<jar>/<jar>.jar ends the classpath; a path the
// version file repeats comes once, at its first place. Without
// opt.NativesDir, ${natives_directory} is <Root>/versions/<id>/natives.
// The asset index, ${assets_index_name}, is v.AssetIndex.ID, the index the
// installer downloads; without it v.Assets, then v.ID. ${game_assets} is
// <Root>/resources for the pre-1.6 asset index and
// <Root>/assets/virtual/<index> for the others. All paths use p's separator,
// whatever machine runs Build.
//
// For the seven versions of the evaluation the result matches the reference
// implementation argument for argument (testdata/golden, T32), with the
// logging configuration added at the place where the reference puts it and
// each classpath entry once.
func (builder) Build(v *meta.ClientJSON, p platform.Platform, opt Options) (*Command, error) {
	if v == nil {
		return nil, fmt.Errorf("launch: no version to build a command for: %w", ErrInvalidVersion)
	}
	if !isFileName(v.ID) {
		return nil, fmt.Errorf("launch: version id %q is not a file name: %w", v.ID, ErrInvalidVersion)
	}
	if v.MainClass == "" {
		return nil, fmt.Errorf("launch: version %s has no main class: %w", v.ID, ErrInvalidVersion)
	}
	jar := v.Jar
	if jar == "" {
		jar = v.ID
	}
	if !isFileName(jar) {
		return nil, fmt.Errorf("launch: version %s names jar %q, which is not a file name: %w", v.ID, jar, ErrInvalidVersion)
	}
	logging, hasLogging := v.Logging["client"]
	hasLogging = hasLogging && logging.Argument != "" && logging.File.ID != ""
	if hasLogging && !isFileName(logging.File.ID) {
		return nil, fmt.Errorf("launch: version %s names logging configuration %q, which is not a file name: %w",
			v.ID, logging.File.ID, ErrInvalidVersion)
	}
	// The installer downloads assetIndex, so its id names the index; a
	// child version can override assets alone and leave the parent's
	// assetIndex in place.
	var assetIndex string
	if v.AssetIndex != nil {
		assetIndex = v.AssetIndex.ID
	}
	if assetIndex == "" {
		assetIndex = v.Assets
	}
	if assetIndex == "" {
		assetIndex = v.ID
	}
	if !isFileName(assetIndex) {
		return nil, fmt.Errorf("launch: version %s names asset index %q, which is not a file name: %w",
			v.ID, assetIndex, ErrInvalidVersion)
	}

	if opt.Root == "" {
		return nil, fmt.Errorf("launch: no game root: %w", ErrInvalidOptions)
	}
	java := opt.Runtime.Java
	if p.OS == platform.Windows && opt.Runtime.Javaw != "" {
		java = opt.Runtime.Javaw
	}
	if java == "" {
		return nil, fmt.Errorf("launch: the Java runtime has no executable: %w", ErrInvalidOptions)
	}
	if opt.Account.Name == "" || opt.Account.UUID == "" {
		return nil, fmt.Errorf("launch: the account has no player name or UUID: %w", ErrInvalidOptions)
	}
	if opt.MinMemoryMB < 0 || opt.MaxMemoryMB < 0 {
		return nil, fmt.Errorf("launch: memory sizes %d and %d MB: negative: %w", opt.MinMemoryMB, opt.MaxMemoryMB, ErrInvalidOptions)
	}
	if opt.MaxMemoryMB > 0 && opt.MinMemoryMB > opt.MaxMemoryMB {
		return nil, fmt.Errorf("launch: minimum memory %d MB is above the maximum %d MB: %w",
			opt.MinMemoryMB, opt.MaxMemoryMB, ErrInvalidOptions)
	}

	gameDir := opt.GameDir
	if gameDir == "" {
		gameDir = opt.Root
	}
	natives := opt.NativesDir
	if natives == "" {
		natives = joinPath(p, opt.Root, "versions", v.ID, "natives")
	}
	libraries := joinPath(p, opt.Root, "libraries")
	classpath := strings.Join(classpathEntries(v, p, opt.Root, libraries, jar), p.ClasspathSeparator())

	customResolution := opt.Width > 0 && opt.Height > 0
	features := meta.Features{meta.FeatureCustomResolution: customResolution}
	width, height := defaultWidth, defaultHeight
	if customResolution {
		width, height = strconv.Itoa(opt.Width), strconv.Itoa(opt.Height)
	}
	token := opt.Account.AccessToken
	if token == "" {
		token = noValue
	}
	xuid := opt.Account.XUID
	if xuid == "" {
		xuid = noValue
	}
	// ${game_assets} is the asset directory of versions before 1.7.3, which
	// use one of two old asset indexes. The installer puts their files where
	// the index says: pre-1.6 maps them to resources/ (map_to_resources),
	// legacy copies them to assets/virtual/legacy (virtual). Build reads no
	// index file, so it goes by the index name.
	gameAssets := joinPath(p, opt.Root, "assets", "virtual", assetIndex)
	if assetIndex == resourcesIndex {
		gameAssets = joinPath(p, opt.Root, "resources")
	}
	vars := map[string]string{
		"natives_directory":   natives,
		"launcher_name":       opt.LauncherName,
		"launcher_version":    opt.LauncherVersion,
		"classpath":           classpath,
		"classpath_separator": p.ClasspathSeparator(),
		"library_directory":   libraries,
		"auth_player_name":    opt.Account.Name,
		"auth_uuid":           opt.Account.UUID,
		"auth_access_token":   token,
		"auth_session":        token,
		"auth_xuid":           xuid,
		"clientid":            clientID,
		"user_type":           userType,
		"user_properties":     userProperties,
		"version_name":        v.ID,
		"version_type":        v.Type,
		"game_directory":      gameDir,
		"assets_root":         joinPath(p, opt.Root, "assets"),
		"assets_index_name":   assetIndex,
		"game_assets":         gameAssets,
		"resolution_width":    width,
		"resolution_height":   height,
	}

	args := make([]string, 0, 64)
	var jvm []meta.Argument
	if v.Arguments != nil {
		jvm = v.Arguments.JVM
	}
	args = appendArguments(args, jvm, p, features, vars)
	// Versions before 1.13 have no JVM arguments, and a loader can give such
	// a version some without these two. Add each one the version's JVM
	// arguments do not set: without a classpath the main class is not found,
	// and a second classpath option would replace the version's own.
	if !setsLibraryPath(args) {
		args = append(args, "-Djava.library.path="+natives)
	}
	if !setsClasspath(args) {
		args = append(args, "-cp", classpath)
	}
	if opt.MinMemoryMB > 0 {
		args = append(args, "-Xms"+strconv.Itoa(opt.MinMemoryMB)+"m")
	}
	if opt.MaxMemoryMB > 0 {
		args = append(args, "-Xmx"+strconv.Itoa(opt.MaxMemoryMB)+"m")
	}
	args = append(args, opt.ExtraJVMArgs...)
	if hasLogging {
		path := joinPath(p, opt.Root, "assets", "log_configs", logging.File.ID)
		args = append(args, strings.ReplaceAll(logging.Argument, "${path}", path))
	}

	args = append(args, v.MainClass)
	switch {
	case v.MinecraftArguments != "":
		for _, a := range strings.Fields(v.MinecraftArguments) {
			args = append(args, expand(a, vars))
		}
		// Old versions have no resolution in their argument string.
		if customResolution {
			args = append(args, "--width", width, "--height", height)
		}
	case v.Arguments != nil:
		args = appendArguments(args, v.Arguments.Game, p, features, vars)
	}
	if opt.Fullscreen {
		args = append(args, "--fullscreen")
	}

	return &Command{gameWindow: true, accessToken: opt.Account.AccessToken, Path: java, Args: args, Dir: gameDir}, nil
}

// classpathEntries returns the classpath of v on p: every library that
// applies to p, each followed by its legacy native jar, then the version jar.
// Each path comes once, at its first place: a version file can list a jar
// twice (1.12.2 lists text2speech as a library and again as the one that
// brings its natives).
func classpathEntries(v *meta.ClientJSON, p platform.Platform, root, libraries, jar string) []string {
	selected := meta.SelectLibraries(v, p)
	entries := make([]string, 0, len(selected)+1)
	seen := make(map[string]bool, len(selected)+1)
	add := func(path string) {
		if !seen[path] {
			seen[path] = true
			entries = append(entries, path)
		}
	}
	for _, lib := range selected {
		if lib.Path == "" {
			// No artifact path and no valid Maven coordinate: there is no
			// file to put on the classpath (the reference skips it too).
			continue
		}
		add(joinPath(p, libraries, lib.Path))
		if lib.NativeClassifier != "" && lib.NativePath != "" {
			add(joinPath(p, libraries, lib.NativePath))
		}
	}
	add(joinPath(p, root, "versions", jar, jar+".jar"))
	return entries
}

// appendArguments appends the values of the arguments whose rules allow p
// and features, with their placeholders expanded.
func appendArguments(dst []string, args []meta.Argument, p platform.Platform, features meta.Features, vars map[string]string) []string {
	for _, a := range args {
		if !meta.ArgumentAllows(a, p, features) {
			continue
		}
		for _, value := range a.Value {
			dst = append(dst, expand(value, vars))
		}
	}
	return dst
}

// setsClasspath reports whether JVM arguments set the classpath, in any of
// the java launcher's spellings: -cp, -classpath or --class-path followed
// by the path, --class-path=path, or the -Djava.class.path= property those
// options set (the last one given wins). Naming ${classpath} is not enough:
// a loader can pass it in a system property such as -Dloader.path.
func setsClasspath(args []string) bool {
	for _, a := range args {
		if a == "-cp" || a == "-classpath" || a == "--class-path" ||
			strings.HasPrefix(a, "--class-path=") || strings.HasPrefix(a, "-Djava.class.path=") {
			return true
		}
	}
	return false
}

// setsLibraryPath reports whether JVM arguments set java.library.path.
func setsLibraryPath(args []string) bool {
	for _, a := range args {
		if strings.HasPrefix(a, "-Djava.library.path=") {
			return true
		}
	}
	return false
}

// expand replaces each ${name} of s that vars knows, in one pass: a value
// is never expanded again, even when it contains "${" (a game directory
// could). Unknown placeholders stay as they are, as in the reference.
func expand(s string, vars map[string]string) string {
	if !strings.Contains(s, "${") {
		return s
	}
	var b strings.Builder
	for {
		start := strings.Index(s, "${")
		if start < 0 {
			break
		}
		length := strings.IndexByte(s[start+2:], '}')
		if length < 0 {
			break
		}
		end := start + 2 + length + 1 // just after the '}'
		b.WriteString(s[:start])
		if value, ok := vars[s[start+2:end-1]]; ok {
			b.WriteString(value)
		} else {
			b.WriteString(s[start:end])
		}
		s = s[end:]
	}
	b.WriteString(s)
	return b.String()
}

// joinPath joins slash-separated relative paths onto base with the path
// separator of p. It does not use path/filepath, whose separator is the one
// of the machine running Build, not necessarily p's. Callers pass relative
// paths that meta validated or that are fixed names.
func joinPath(p platform.Platform, base string, elem ...string) string {
	sep := "/"
	if p.OS == platform.Windows {
		sep = `\`
		base = strings.TrimRight(base, `\/`)
	} else {
		base = strings.TrimRight(base, "/")
	}
	var b strings.Builder
	b.WriteString(base)
	for _, e := range elem {
		b.WriteString(sep)
		if p.OS == platform.Windows {
			e = strings.ReplaceAll(e, "/", `\`)
		}
		b.WriteString(e)
	}
	return b.String()
}

// isFileName reports whether s can name one directory entry on every
// platform: version ids, jar names and logging configurations come from
// version files and become parts of paths.
func isFileName(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\:\x00")
}
