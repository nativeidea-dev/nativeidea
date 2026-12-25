package toolchain

import (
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
// managers that may live under OS app-data directories (e.g. ~/.local/share/mise,
// ~/Library/Application Support/fnm) and are legitimate system tool sources.
var nonIDERuntimeManagerDirs = map[string]struct{}{
	"anaconda":    {},
	"asdf":        {},
	"brew":        {},
	"bundler":     {},
	"cabal":       {},
	"cargo":       {},
	"chocolatey":  {},
	"composer":    {},
	"conda":       {},
	"coursier":    {},
	"dart":        {},
	"dotnet":      {},
	"flutter":     {},
	"fnm":         {},
	"gem":         {},
	"ghcup":       {},
	"go":          {},
	"homebrew":    {},
	"julia":       {},
	"mamba":       {},
	"micromamba":  {},
	"miniconda":   {},
	"mise":        {},
	"nix":         {},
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
	"debug-adapters":           {},
	"debuggers":                {},
	"extensions":               {},
	"globalstorage":            {},
	"language-server-runtimes": {},
	"language-servers":         {},
	"languages":                {},
	"languageservers":          {},
	"lsp":                      {},
	"plugins":                  {},
	"servers":                  {},
	"tools":                    {},
}

// knownThirdPartyIDEDotDirs maps third-party editor dot-directories in a user's
// home directory to the subdirectories holding their managed extensions/tools.
var knownThirdPartyIDEDotDirs = map[string]map[string]struct{}{
	".antigravity":     {"extensions": {}, "tools": {}, "lsp": {}, "servers": {}},
	".cursor":          {"extensions": {}, "tools": {}, "lsp": {}, "servers": {}},
	".cursor-server":   {"extensions": {}, "tools": {}, "lsp": {}, "servers": {}},
	".kiro":            {"extensions": {}, "tools": {}, "lsp": {}, "servers": {}},
	".trae":            {"extensions": {}, "tools": {}, "lsp": {}, "servers": {}},
	".vscode":          {"extensions": {}, "tools": {}, "lsp": {}, "servers": {}},
	".vscode-insiders": {"extensions": {}, "tools": {}, "lsp": {}, "servers": {}},
	".vscode-oss":      {"extensions": {}, "tools": {}, "lsp": {}, "servers": {}},
	".vscode-server":   {"extensions": {}, "tools": {}, "lsp": {}, "servers": {}},
	".windsurf":        {"extensions": {}, "tools": {}, "lsp": {}, "servers": {}},
	".zed":             {"extensions": {}, "languages": {}, "tools": {}, "lsp": {}},
}

// IsThirdPartyIDEToolPath reports whether candidate resides inside another IDE's
// managed tool, language-server, debugger, or extension directory (including via
// symlink target). Paths strictly inside managedToolsDir (NativeIDEA's own
// managed tools root) always return false.
func IsThirdPartyIDEToolPath(candidate, managedToolsDir string) bool {
	trimmed := strings.TrimSpace(candidate)
	if trimmed == "" {
		return false
	}
	if managedToolsDir != "" && isPathWithinDir(managedToolsDir, trimmed) {
		return false
	}
	if isThirdPartyIDEToolPathLexical(trimmed) {
		return true
	}
	if resolved, err := filepath.EvalSymlinks(trimmed); err == nil && resolved != "" {
		if managedToolsDir != "" && isPathWithinDir(managedToolsDir, resolved) {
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

	// 1. Known third-party editor dot-directories (e.g. ~/.vscode/extensions/...).
	for i := 0; i < len(parts)-1; i++ {
		if subdirs, ok := knownThirdPartyIDEDotDirs[parts[i]]; ok {
			if _, match := subdirs[parts[i+1]]; match {
				return true
			}
		}
	}

	// 2. macOS third-party IDE .app bundles (Contents/plugins/... or Contents/tools/...).
	for i := 0; i < len(parts)-2; i++ {
		if strings.HasSuffix(parts[i], ".app") && !strings.HasPrefix(parts[i], "nativeidea") &&
			parts[i+1] == "contents" {
			if _, match := thirdPartyIDEToolSubdirs[parts[i+2]]; match {
				return true
			}
		}
	}

	// 3. Sibling application directories under standard OS per-app roots:
	//    - macOS:   Library/Application Support/<app>/<tool-subtree>/...
	//               Library/Caches/<app>/<tool-subtree>/...
	//    - Windows: AppData/Roaming/<app>/<tool-subtree>/...
	//               AppData/Local/<app>/<tool-subtree>/...
	//    - Linux:   .local/share/<app>/<tool-subtree>/...
	//               .config/<app>/<tool-subtree>/...
	//               .cache/<app>/<tool-subtree>/...
	for i := 0; i < len(parts); i++ {
		appIdx := -1
		switch {
		case i+1 < len(parts) && parts[i] == "library" && (parts[i+1] == "application support" || parts[i+1] == "caches"):
			appIdx = i + 2
		case parts[i] == "application support":
			appIdx = i + 1
		case i+1 < len(parts) && parts[i] == "appdata" && (parts[i+1] == "roaming" || parts[i+1] == "local"):
			appIdx = i + 2
		case i+1 < len(parts) && parts[i] == ".local" && parts[i+1] == "share":
			appIdx = i + 2
		case parts[i] == ".config" || parts[i] == ".cache":
			appIdx = i + 1
		}
		if appIdx < 0 || appIdx >= len(parts) {
			continue
		}
		appDir := parts[appIdx]
		if _, isNativeIDEA := nativeIDEAAppDirNames[appDir]; isNativeIDEA {
			continue
		}
		if _, isRuntimeMgr := nonIDERuntimeManagerDirs[appDir]; isRuntimeMgr {
			continue
		}
		for j := appIdx + 1; j < len(parts); j++ {
			if _, isToolSubdir := thirdPartyIDEToolSubdirs[parts[j]]; isToolSubdir {
				return true
			}
		}
	}

	return false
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

// isPathWithinDir reports whether target is lexically inside baseDir (and, when
// both paths exist on disk, whether their symlink-resolved real paths stay inside
// baseDir as well).
func isPathWithinDir(baseDir, target string) bool {
	if strings.TrimSpace(baseDir) == "" || strings.TrimSpace(target) == "" {
		return false
	}
	absBase, err := filepath.Abs(filepath.Clean(baseDir))
	if err != nil {
		return false
	}
	absTarget, err := filepath.Abs(filepath.Clean(target))
	if err != nil {
		return false
	}
	if !isSubpath(absBase, absTarget) {
		return false
	}
	realBase, errBase := filepath.EvalSymlinks(absBase)
	realTarget, errTarget := filepath.EvalSymlinks(absTarget)
	if errBase == nil && errTarget == nil {
		return isSubpath(realBase, realTarget)
	}
	return true
}

func isSubpath(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// LookPathIsolated resolves binaryName on the OS PATH while strictly ignoring
// any executable located inside a third-party IDE's managed tool, LSP, debugger,
// or extension directory.
func LookPathIsolated(binaryName, managedToolsDir string) (string, error) {
	if strings.TrimSpace(binaryName) == "" {
		return "", exec.ErrNotFound
	}
	if path, err := exec.LookPath(binaryName); err == nil && path != "" {
		if !IsThirdPartyIDEToolPath(path, managedToolsDir) {
			return path, nil
		}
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
		if dir == "" {
			continue
		}
		if IsThirdPartyIDEToolPath(dir, managedToolsDir) {
			continue
		}
		for _, name := range names {
			cand := filepath.Join(dir, name)
			if isExecutableFile(cand) && !IsThirdPartyIDEToolPath(cand, managedToolsDir) {
				return cand, nil
			}
		}
	}
	return "", exec.ErrNotFound
}
