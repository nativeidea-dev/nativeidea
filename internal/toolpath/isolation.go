// Package toolpath provides cycle-free path containment and third-party IDE
// directory isolation checks shared across toolchain, workspace, LSP, and DAP packages.
package toolpath

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// nativeIDEAAppDirNames lists NativeIDEA's own standard application directory
// names across desktop platforms (NSGo bundle ID and display name).
var nativeIDEAAppDirNames = map[string]struct{}{
	"local.nativeidea.workbench": {},
	"nativeidea":                 {},
}

// nonIDERuntimeManagerDirs lists well-known language/package/runtime version
// managers and SDK toolchains that may live under OS app-data or Program Files
// directories (e.g. ~/.local/share/mise, ~/Library/Application Support/fnm,
// AppData\Local\Programs\Python, AppData\Local\Android) and are legitimate
// system tool sources rather than third-party IDEs.
var nonIDERuntimeManagerDirs = map[string]struct{}{
	"anaconda":    {},
	"android":     {},
	"asdf":        {},
	"brew":        {},
	"bundler":     {},
	"cabal":       {},
	"cargo":       {},
	"chocolatey":  {},
	"cmake":       {},
	"composer":    {},
	"conda":       {},
	"coursier":    {},
	"dart":        {},
	"dotnet":      {},
	"flutter":     {},
	"fnm":         {},
	"gem":         {},
	"ghcup":       {},
	"git":         {},
	"go":          {},
	"homebrew":    {},
	"java":        {},
	"julia":       {},
	"llvm":        {},
	"mamba":       {},
	"micromamba":  {},
	"miniconda":   {},
	"mise":        {},
	"nix":         {},
	"nodejs":      {},
	"npm":         {},
	"nvm":         {},
	"ocaml":       {},
	"opam":        {},
	"pip":         {},
	"pipx":        {},
	"pnpm":        {},
	"poetry":      {},
	"pub":         {},
	"pyenv":       {},
	"pypoetry":    {},
	"python":      {},
	"rbenv":       {},
	"rtx":         {},
	"rustup":      {},
	"rvm":         {},
	"scoop":       {},
	"sdkman":      {},
	"stack":       {},
	"swift":       {},
	"uv":          {},
	"virtualenvs": {},
	"volta":       {},
	"yarn":        {},
	"zig":         {},
}

// thirdPartyIDEToolSubdirs identifies managed tool/LSP/debugger/extension
// subtrees inside another IDE's application data directory.
var thirdPartyIDEToolSubdirs = map[string]struct{}{
	"bundled-tools":            {},
	"dap":                      {},
	"debug-adapters":           {},
	"debuggers":                {},
	"extensions":               {},
	"globalstorage":            {},
	"language-server-runtimes": {},
	"language-servers":         {},
	"languages":                {},
	"languageservers":          {},
	"lsp":                      {},
	"mason":                    {},
	"plugins":                  {},
	"servers":                  {},
	"tools":                    {},
}

// knownThirdPartyIDEDotDirs maps third-party editor dot-directories in a user's
// home directory to the subdirectories holding their managed extensions/tools.
var knownThirdPartyIDEDotDirs = map[string]map[string]struct{}{
	".antigravity":        {"extensions": {}, "tools": {}, "lsp": {}, "dap": {}, "servers": {}, "plugins": {}},
	".antigravity-server": {"extensions": {}, "tools": {}, "lsp": {}, "dap": {}, "servers": {}, "plugins": {}},
	".cursor":             {"extensions": {}, "tools": {}, "lsp": {}, "dap": {}, "servers": {}},
	".cursor-server":      {"extensions": {}, "tools": {}, "lsp": {}, "dap": {}, "servers": {}},
	".jetbrains":          {"extensions": {}, "tools": {}, "lsp": {}, "dap": {}, "servers": {}, "plugins": {}, "debuggers": {}, "bundled-tools": {}},
	".kiro":               {"extensions": {}, "tools": {}, "lsp": {}, "dap": {}, "servers": {}},
	".trae":               {"extensions": {}, "tools": {}, "lsp": {}, "dap": {}, "servers": {}},
	".vscode":             {"extensions": {}, "tools": {}, "lsp": {}, "dap": {}, "servers": {}},
	".vscode-insiders":    {"extensions": {}, "tools": {}, "lsp": {}, "dap": {}, "servers": {}},
	".vscode-oss":         {"extensions": {}, "tools": {}, "lsp": {}, "dap": {}, "servers": {}},
	".vscode-server":      {"extensions": {}, "tools": {}, "lsp": {}, "dap": {}, "servers": {}},
	".windsurf":           {"extensions": {}, "tools": {}, "lsp": {}, "dap": {}, "servers": {}},
	".zed":                {"extensions": {}, "languages": {}, "tools": {}, "lsp": {}, "dap": {}},
}

// IsThirdPartyIDEToolPath reports whether candidate resides inside another IDE's
// managed tool, language-server, debugger, or extension directory (including via
// symlink ancestor or target). Paths strictly inside managedToolsDir
// (NativeIDEA's own managed tools root) always return false.
func IsThirdPartyIDEToolPath(candidate, managedToolsDir string) bool {
	trimmed := strings.TrimSpace(candidate)
	if trimmed == "" {
		return false
	}
	if managedToolsDir != "" && IsPathWithinDir(managedToolsDir, trimmed) {
		return false
	}
	if isThirdPartyIDEToolPathLexical(trimmed) {
		return true
	}
	if resolved, err := EvalSymlinksPrefix(trimmed); err == nil && resolved != "" {
		if managedToolsDir != "" && IsPathWithinDir(managedToolsDir, resolved) {
			return false
		}
		if isThirdPartyIDEToolPathLexical(resolved) {
			return true
		}
	}
	return false
}

func isThirdPartyIDEToolPathLexical(rawPath string) bool {
	normalized := strings.ReplaceAll(strings.TrimSpace(rawPath), "\\", "/")
	if normalized == "" {
		return false
	}
	parts := splitLowerPathSegments(normalized)
	if len(parts) < 2 {
		return false
	}

	// 1. Known third-party editor dot-directories (e.g. ~/.vscode/extensions/...,
	//    ~/.jetbrains/..., ~/.antigravity-server/...).
	for i := 0; i < len(parts)-1; i++ {
		if subdirs, ok := knownThirdPartyIDEDotDirs[parts[i]]; ok {
			if _, match := subdirs[parts[i+1]]; match {
				return true
			}
		}
	}

	// 2. macOS third-party IDE .app bundles:
	//    - Contents/<tool-subdir>/... (e.g. IntelliJ IDEA.app/Contents/plugins/...)
	//    - Contents/Resources/app/extensions/... (e.g. Visual Studio Code.app, Cursor.app)
	for i := 0; i < len(parts)-2; i++ {
		if strings.HasSuffix(parts[i], ".app") && !strings.HasPrefix(parts[i], "nativeidea") &&
			parts[i+1] == "contents" {
			if _, match := thirdPartyIDEToolSubdirs[parts[i+2]]; match {
				return true
			}
			if hasSegmentSequence(parts[i+2:], "resources", "app", "extensions") {
				return true
			}
		}
	}

	// 3. Windows Program Files IDE installations.
	for i := 0; i < len(parts)-2; i++ {
		if parts[i] != "program files" && parts[i] != "program files (x86)" {
			continue
		}
		appDir := parts[i+1]
		if _, isNativeIDEA := nativeIDEAAppDirNames[appDir]; isNativeIDEA || strings.HasPrefix(appDir, "nativeidea") {
			continue
		}
		tail := parts[i+2:]
		if hasSegmentSequence(tail, "resources", "app", "extensions") {
			return true
		}
		if _, isRuntimeMgr := nonIDERuntimeManagerDirs[appDir]; isRuntimeMgr {
			continue
		}
		for _, seg := range tail {
			switch seg {
			case "plugins", "lsp", "dap", "debuggers", "debug-adapters", "language-server-runtimes", "language-servers":
				return true
			}
		}
	}

	// 4. Linux system IDE installations under /opt/<ide>/... and /usr/share/<ide>/resources/app/extensions/...
	if len(parts) >= 4 && parts[0] == "opt" {
		appDir := parts[1]
		if _, isNativeIDEA := nativeIDEAAppDirNames[appDir]; !isNativeIDEA && !strings.HasPrefix(appDir, "nativeidea") {
			if _, isRuntimeMgr := nonIDERuntimeManagerDirs[appDir]; !isRuntimeMgr && appDir != "local" {
				tail := parts[2:]
				if hasSegmentSequence(tail, "resources", "app", "extensions") {
					return true
				}
				for _, seg := range tail {
					switch seg {
					case "plugins", "lsp", "dap", "debuggers", "debug-adapters", "language-server-runtimes", "language-servers":
						return true
					}
				}
			}
		}
	}
	if len(parts) >= 6 && parts[0] == "usr" && parts[1] == "share" {
		appDir := parts[2]
		if _, isNativeIDEA := nativeIDEAAppDirNames[appDir]; !isNativeIDEA && !strings.HasPrefix(appDir, "nativeidea") {
			if hasSegmentSequence(parts[3:], "resources", "app", "extensions") {
				return true
			}
		}
	}

	// 5. Sibling application directories under standard OS per-app roots.
	if matchXDGEnvRoot(parts) {
		return true
	}

	for i := 0; i < len(parts); i++ {
		appIdx := -1
		isWinLocal := false
		switch {
		case i+1 < len(parts) && parts[i] == "library" && (parts[i+1] == "application support" || parts[i+1] == "caches"):
			appIdx = i + 2
		case i+1 < len(parts) && parts[i] == "appdata" && parts[i+1] == "roaming":
			appIdx = i + 2
		case i+1 < len(parts) && parts[i] == "appdata" && parts[i+1] == "local":
			appIdx = i + 2
			isWinLocal = true
		case i+1 < len(parts) && parts[i] == ".local" && parts[i+1] == "share" && isAnchoredHomePrefix(parts[:i]):
			appIdx = i + 2
		case (parts[i] == ".config" || parts[i] == ".cache") && isAnchoredHomePrefix(parts[:i]):
			appIdx = i + 1
		}
		if appIdx < 0 || appIdx >= len(parts) {
			continue
		}
		if isWinLocal && parts[appIdx] == "programs" {
			appIdx++
			if appIdx >= len(parts) {
				continue
			}
		}
		if matchesThirdPartyAppSubdir(parts[appIdx], parts[appIdx+1:]) {
			return true
		}
	}

	return false
}

func matchesThirdPartyAppSubdir(appDir string, tail []string) bool {
	if appDir == "" || len(tail) == 0 {
		return false
	}
	if _, isNativeIDEA := nativeIDEAAppDirNames[appDir]; isNativeIDEA {
		return false
	}
	if hasSegmentSequence(tail, "resources", "app", "extensions") {
		return true
	}
	if _, isRuntimeMgr := nonIDERuntimeManagerDirs[appDir]; isRuntimeMgr {
		return false
	}
	for _, seg := range tail {
		if _, isToolSubdir := thirdPartyIDEToolSubdirs[seg]; isToolSubdir {
			return true
		}
	}
	return false
}

func isAnchoredHomePrefix(prefix []string) bool {
	if len(prefix) == 0 {
		return false
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		homeParts := splitLowerPathSegments(strings.ReplaceAll(home, "\\", "/"))
		if slicesEqualString(prefix, homeParts) {
			return true
		}
	}
	p := prefix
	if len(p) > 0 && len(p[0]) == 2 && p[0][1] == ':' {
		p = p[1:]
	}
	if len(p) == 1 && p[0] == "root" {
		return true
	}
	if len(p) == 2 && (p[0] == "home" || p[0] == "users") {
		return true
	}
	return false
}

func matchXDGEnvRoot(parts []string) bool {
	for _, envKey := range []string{"XDG_DATA_HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME"} {
		val := strings.TrimSpace(os.Getenv(envKey))
		if val == "" || !filepath.IsAbs(val) {
			continue
		}
		xdgParts := splitLowerPathSegments(strings.ReplaceAll(val, "\\", "/"))
		if len(xdgParts) == 0 || len(parts) <= len(xdgParts)+1 {
			continue
		}
		if slicesEqualString(parts[:len(xdgParts)], xdgParts) {
			if matchesThirdPartyAppSubdir(parts[len(xdgParts)], parts[len(xdgParts)+1:]) {
				return true
			}
		}
	}
	return false
}

func hasSegmentSequence(parts []string, seq ...string) bool {
	if len(seq) == 0 || len(parts) < len(seq) {
		return false
	}
	for i := 0; i <= len(parts)-len(seq); i++ {
		if slicesEqualString(parts[i:i+len(seq)], seq) {
			return true
		}
	}
	return false
}

func slicesEqualString(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func splitLowerPathSegments(slashPath string) []string {
	raw := strings.Split(slashPath, "/")
	out := make([]string, 0, len(raw))
	for _, seg := range raw {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." {
			continue
		}
		out = append(out, strings.ToLower(seg))
	}
	return out
}

// EvalSymlinksPrefix walks upward from path to the nearest existing ancestor,
// resolves all symlinks on that existing prefix via filepath.EvalSymlinks, and
// cleanly re-appends any non-existent trailing path components.
// Fails closed by returning an error if no existing ancestor can be resolved.
func EvalSymlinksPrefix(path string) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", errors.New("empty path")
	}
	absPath, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return "", err
	}
	cur := absPath
	var tail []string
	for {
		_, lstatErr := os.Lstat(cur)
		if lstatErr == nil {
			realCur, evalErr := filepath.EvalSymlinks(cur)
			if evalErr != nil {
				return "", evalErr
			}
			for i := len(tail) - 1; i >= 0; i-- {
				realCur = filepath.Join(realCur, tail[i])
			}
			return filepath.Clean(realCur), nil
		}
		if !errors.Is(lstatErr, os.ErrNotExist) {
			return "", lstatErr
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", lstatErr
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

// IsPathWithinDir reports whether target is contained within baseDir after
// resolving symlinks on the nearest existing ancestor of both paths.
// Fails closed (returns false) if either path cannot be resolved.
func IsPathWithinDir(baseDir, target string) bool {
	return IsPathWithinDirForOS(baseDir, target, runtime.GOOS)
}

// IsPathWithinDirForOS is the OS-parameterized form of IsPathWithinDir.
func IsPathWithinDirForOS(baseDir, target, goos string) bool {
	if strings.TrimSpace(baseDir) == "" || strings.TrimSpace(target) == "" {
		return false
	}
	realBase, errBase := EvalSymlinksPrefix(baseDir)
	realTarget, errTarget := EvalSymlinksPrefix(target)
	if errBase != nil || errTarget != nil {
		return false
	}
	return IsSubpathForOS(realBase, realTarget, goos)
}

// IsSubpathForOS reports whether target is equal to or strictly inside base
// under the specified OS's case-sensitivity conventions.
func IsSubpathForOS(base, target, goos string) bool {
	b := filepath.Clean(base)
	t := filepath.Clean(target)
	if goos == "darwin" || goos == "windows" {
		b = strings.ToLower(b)
		t = strings.ToLower(t)
	}
	rel, err := filepath.Rel(b, t)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// LookPathIsolated resolves binaryName on the OS PATH while strictly rejecting
// relative PATH entries (enforcing Go's exec.ErrDot protection) and filtering
// third-party IDE managed tool, LSP, debugger, or extension directories BEFORE
// probing any executable inside them.
func LookPathIsolated(binaryName, managedToolsDir string) (string, error) {
	binaryName = strings.TrimSpace(binaryName)
	if binaryName == "" {
		return "", exec.ErrNotFound
	}
	if strings.ContainsAny(binaryName, `/\`) {
		if !filepath.IsAbs(binaryName) {
			return "", exec.ErrNotFound
		}
		clean := filepath.Clean(binaryName)
		if IsThirdPartyIDEToolPath(filepath.Dir(clean), managedToolsDir) || IsThirdPartyIDEToolPath(clean, managedToolsDir) {
			return "", exec.ErrNotFound
		}
		if isExecutableFile(clean) {
			return clean, nil
		}
		return "", exec.ErrNotFound
	}
	return lookPathExcludingThirdParty(binaryName, os.Getenv("PATH"), managedToolsDir)
}

func lookPathExcludingThirdParty(binaryName, pathEnv, managedToolsDir string) (string, error) {
	if strings.TrimSpace(binaryName) == "" || strings.ContainsAny(binaryName, `/\`) {
		return "", exec.ErrNotFound
	}
	names := []string{binaryName}
	if runtime.GOOS == "windows" {
		if filepath.Ext(binaryName) == "" {
			pathExt := os.Getenv("PATHEXT")
			if pathExt == "" {
				pathExt = ".COM;.EXE;.BAT;.CMD"
			}
			names = nil
			for _, ext := range strings.Split(pathExt, ";") {
				ext = strings.TrimSpace(ext)
				if ext == "" {
					continue
				}
				if !strings.HasPrefix(ext, ".") {
					ext = "." + ext
				}
				names = append(names, binaryName+strings.ToLower(ext))
				if upper := binaryName + strings.ToUpper(ext); upper != names[len(names)-1] {
					names = append(names, upper)
				}
			}
		}
	}
	for _, dir := range filepath.SplitList(pathEnv) {
		dir = strings.TrimSpace(dir)
		// Strictly skip empty and relative PATH entries (including ".") to uphold
		// Go's exec.ErrDot protection and never return a relative ./<binary> path.
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		cleanDir := filepath.Clean(dir)
		if IsThirdPartyIDEToolPath(cleanDir, managedToolsDir) {
			continue
		}
		for _, name := range names {
			cand := filepath.Clean(filepath.Join(cleanDir, name))
			if !filepath.IsAbs(cand) {
				continue
			}
			if isExecutableFile(cand) && !IsThirdPartyIDEToolPath(cand, managedToolsDir) {
				return cand, nil
			}
		}
	}
	return "", exec.ErrNotFound
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode()&0o111 != 0
}

// CleanPathEnv returns a sanitized PATH value with empty entries, relative
// entries (such as "."), and third-party IDE managed tool/extension directories
// removed while preserving managedToolsDir and legitimate system/runtime paths.
func CleanPathEnv(pathEnv, managedToolsDir string) string {
	if strings.TrimSpace(pathEnv) == "" {
		return ""
	}
	entries := filepath.SplitList(pathEnv)
	cleaned := make([]string, 0, len(entries))
	for _, dir := range entries {
		dir = strings.TrimSpace(dir)
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		cleanDir := filepath.Clean(dir)
		if IsThirdPartyIDEToolPath(cleanDir, managedToolsDir) {
			continue
		}
		cleaned = append(cleaned, cleanDir)
	}
	return strings.Join(cleaned, string(os.PathListSeparator))
}

// CleanEnvSlice returns a copy of env with its PATH entry sanitized via
// CleanPathEnv so spawned runtimes, package managers, and wrapper scripts
// never execute binaries from third-party IDE or legacy brand directories.
func CleanEnvSlice(env []string, managedToolsDir string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		k, v, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(k, "PATH") {
			out = append(out, k+"="+CleanPathEnv(v, managedToolsDir))
			continue
		}
		out = append(out, entry)
	}
	return out
}

// MergeAndCleanEnv merges baseEnv (e.g. os.Environ()) with overrides (later
// entries override earlier entries for matching keys, case-insensitively for
// PATH and on Windows) and sanitizes the resulting PATH via CleanPathEnv.
func MergeAndCleanEnv(baseEnv, overrides []string, managedToolsDir string) []string {
	merged := make([]string, 0, len(baseEnv)+len(overrides))
	keyIdx := make(map[string]int, len(baseEnv)+len(overrides))
	normKey := func(k string) string {
		if runtime.GOOS == "windows" || strings.EqualFold(k, "PATH") {
			return strings.ToUpper(k)
		}
		return k
	}
	add := func(entries []string) {
		for _, entry := range entries {
			k, v, ok := strings.Cut(entry, "=")
			if !ok || k == "" {
				continue
			}
			nk := normKey(k)
			if strings.EqualFold(k, "PATH") {
				entry = k + "=" + CleanPathEnv(v, managedToolsDir)
			}
			if idx, exists := keyIdx[nk]; exists {
				merged[idx] = entry
			} else {
				keyIdx[nk] = len(merged)
				merged = append(merged, entry)
			}
		}
	}
	add(baseEnv)
	add(overrides)
	return merged
}
