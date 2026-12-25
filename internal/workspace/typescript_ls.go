package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/toolpath"
)

// TypeScriptSettings stores TypeScript language-server and compiler preferences.
type TypeScriptSettings struct {
	Enabled            bool   `json:"enabled"`
	PackagePath        string `json:"packagePath"`
	ServerPath         string `json:"serverPath"`
	TSConfigPath       string `json:"tsconfigPath"`
	ShowProjectErrors  bool   `json:"showProjectErrors"`
	AutoImports        bool   `json:"autoImports"`
	InlayHints         bool   `json:"inlayHints"`
	RecompileOnChanges bool   `json:"recompileOnChanges"`
	Options            string `json:"options"`
	VueServerVersion   string `json:"vueServerVersion,omitempty"`
	VueServerPath      string `json:"vueServerPath,omitempty"`
	Version            string `json:"version,omitempty"`
	TSServerMaxMemory  int    `json:"tsserverMaxMemory,omitempty"`
	TSServerLog        string `json:"tsserverLog,omitempty"`
}

// TypeScriptCandidate describes a discovered TypeScript package or server binary on disk.
type TypeScriptCandidate struct {
	Path   string
	Kind   string // "package", "language-server", "tsserver", "tsc"
	Source string // "custom", "project", "global"
}

// TypeScriptProjectHints holds non-executing metadata read from tsconfig.json and package.json.
type TypeScriptProjectHints struct {
	HasTSConfig          bool
	TSConfigPaths        []string
	ProjectTypeScriptDir string
	PackageJSONVersion   string
}

// TypeScriptServerInfo reports validated TypeScript package/server metadata.
type TypeScriptServerInfo struct {
	PackagePath string
	ServerPath  string
	ServerKind  string
	Version     string
	RawOutput   string
}

func DefaultTypeScriptSettings() TypeScriptSettings {
	return TypeScriptSettings{
		Enabled:           true,
		ShowProjectErrors: true,
		AutoImports:       true,
		InlayHints:        true,
		Version:           "bundled",
		TSServerLog:       "off",
	}
}

func NormalizeTypeScriptSettings(s TypeScriptSettings) TypeScriptSettings {
	s.PackagePath = strings.TrimSpace(s.PackagePath)
	s.ServerPath = strings.TrimSpace(s.ServerPath)
	s.TSConfigPath = strings.TrimSpace(s.TSConfigPath)
	s.Options = strings.TrimSpace(s.Options)
	s.VueServerVersion = strings.TrimSpace(s.VueServerVersion)
	s.VueServerPath = strings.TrimSpace(s.VueServerPath)
	s.Version = strings.TrimSpace(s.Version)
	if s.Version == "" {
		if s.PackagePath != "" {
			s.Version = s.PackagePath
		} else {
			s.Version = "bundled"
		}
	}
	if s.TSServerMaxMemory < 0 {
		s.TSServerMaxMemory = 0
	}
	switch strings.TrimSpace(s.TSServerLog) {
	case "off", "terse", "normal", "requestTime", "verbose":
		s.TSServerLog = strings.TrimSpace(s.TSServerLog)
	default:
		s.TSServerLog = "off"
	}
	return s
}

func jsBinName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".cmd"
	}
	return base
}

func isTypeScriptPackageDir(dir string) bool {
	if dir == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(dir, "package.json"))
	if err != nil || info.IsDir() {
		return false
	}
	for _, probe := range []string{
		filepath.Join(dir, "lib", "tsserver.js"),
		filepath.Join(dir, "bin", "tsc"),
		filepath.Join(dir, "bin", "tsserver"),
	} {
		if _, err := os.Stat(probe); err == nil {
			return true
		}
	}
	return false
}

// DiscoverTypeScriptInstallations locates local and global TypeScript packages and server executables
// without executing any binaries.
func DiscoverTypeScriptInstallations(projectRoot, customPackagePath, customServerPath string) []TypeScriptCandidate {
	var candidates []TypeScriptCandidate
	seen := make(map[string]struct{})
	add := func(path, kind, source string) {
		path = expandUserPath(strings.TrimSpace(path))
		if path == "" {
			return
		}
		if toolpath.IsThirdPartyIDEToolPath(path, "") {
			return
		}
		if kind == "package" {
			if !isTypeScriptPackageDir(path) {
				return
			}
		} else if !isExecutableFile(path) {
			return
		}
		key := kind + ":" + canonicalPathKey(path)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		candidates = append(candidates, TypeScriptCandidate{Path: filepath.Clean(path), Kind: kind, Source: source})
	}

	resolveRelative := func(p string) string {
		p = expandUserPath(strings.TrimSpace(p))
		if p != "" && !filepath.IsAbs(p) && projectRoot != "" {
			return filepath.Join(projectRoot, p)
		}
		return p
	}

	if customPackagePath != "" {
		add(resolveRelative(customPackagePath), "package", "custom")
	}
	if customServerPath != "" {
		resolved := resolveRelative(customServerPath)
		kind := classifyTypeScriptExecutable(resolved)
		add(resolved, kind, "custom")
	}
	if projectRoot != "" {
		add(filepath.Join(projectRoot, "node_modules", "typescript"), "package", "project")
		add(filepath.Join(projectRoot, "node_modules", ".bin", jsBinName("typescript-language-server")), "language-server", "project")
		add(filepath.Join(projectRoot, "node_modules", ".bin", jsBinName("tsserver")), "tsserver", "project")
		add(filepath.Join(projectRoot, "node_modules", ".bin", jsBinName("tsc")), "tsc", "project")
	}
	for _, item := range []struct {
		name, kind string
	}{
		{"typescript-language-server", "language-server"},
		{"tsserver", "tsserver"},
		{"tsc", "tsc"},
	} {
		if path, err := toolpath.LookPathIsolated(item.name, ""); err == nil {
			add(path, item.kind, "global")
		}
	}
	for _, dir := range []string{
		"/opt/homebrew/lib/node_modules/typescript",
		"/usr/local/lib/node_modules/typescript",
	} {
		add(dir, "package", "global")
	}
	return candidates
}

func classifyTypeScriptExecutable(path string) string {
	lower := strings.ToLower(filepath.Base(path))
	switch {
	case strings.Contains(lower, "language-server"):
		return "language-server"
	case strings.Contains(lower, "tsserver"):
		return "tsserver"
	default:
		return "tsc"
	}
}

// ReadTypeScriptProjectHints reads tsconfig*.json and package.json through the project root without executing anything.
func (f *Folder) ReadTypeScriptProjectHints() TypeScriptProjectHints {
	var hints TypeScriptProjectHints
	for _, candidate := range []string{
		"tsconfig.json",
		"tsconfig.app.json",
		"tsconfig.build.json",
		"tsconfig.node.json",
		"jsconfig.json",
	} {
		if rootEntryExists(f, candidate) {
			hints.TSConfigPaths = append(hints.TSConfigPaths, candidate)
		}
	}
	hints.HasTSConfig = slices.Contains(hints.TSConfigPaths, "tsconfig.json") || len(hints.TSConfigPaths) > 0
	if f != nil {
		tsDir := filepath.Join(f.Path, "node_modules", "typescript")
		if isTypeScriptPackageDir(tsDir) {
			hints.ProjectTypeScriptDir = tsDir
		}
	}
	if data, ok := readRootRegularFile(f, "package.json", maxToolchainConfigBytes); ok {
		var pkg struct {
			Dependencies    map[string]string `json:"dependencies"`
			DevDependencies map[string]string `json:"devDependencies"`
		}
		if json.Unmarshal(data, &pkg) == nil {
			if v := strings.TrimSpace(pkg.DevDependencies["typescript"]); v != "" {
				hints.PackageJSONVersion = v
			} else if v := strings.TrimSpace(pkg.Dependencies["typescript"]); v != "" {
				hints.PackageJSONVersion = v
			}
		}
	}
	return hints
}

var tsVersionPattern = regexp.MustCompile(`(?i)(?:Version\s+|v)?([0-9]+\.[0-9]+\.[0-9]+(?:-[^\s]+)?)`)

// ParseTypeScriptVersionOutput extracts a semantic version from `tsc --version` or `typescript-language-server --version`.
func ParseTypeScriptVersionOutput(output string) string {
	if match := tsVersionPattern.FindStringSubmatch(output); len(match) >= 2 {
		return match[1]
	}
	return ""
}

func readPackageJSONVersion(packageDir string) string {
	if packageDir == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(packageDir, "package.json"))
	if err != nil || len(data) > maxToolchainConfigBytes {
		return ""
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(data, &pkg) != nil {
		return ""
	}
	return strings.TrimSpace(pkg.Version)
}

// ProbeTypeScriptService validates the configured or discovered TypeScript package/server for a trusted project.
// It strictly enforces RequireTrust before invoking any external binary.
func (f *Folder) ProbeTypeScriptService(ctx context.Context, settings TypeScriptSettings) (TypeScriptServerInfo, error) {
	if f == nil {
		return TypeScriptServerInfo{}, ErrRestricted
	}
	if err := f.RequireTrust(); err != nil {
		return TypeScriptServerInfo{}, err
	}
	settings = NormalizeTypeScriptSettings(settings)

	var packagePath string
	if settings.PackagePath != "" {
		p := expandUserPath(settings.PackagePath)
		if !filepath.IsAbs(p) {
			p = filepath.Join(f.Path, p)
		}
		if isTypeScriptPackageDir(p) {
			packagePath = filepath.Clean(p)
		} else {
			return TypeScriptServerInfo{}, fmt.Errorf("TypeScript package directory is invalid: %s", p)
		}
	} else {
		projectPkg := filepath.Join(f.Path, "node_modules", "typescript")
		if isTypeScriptPackageDir(projectPkg) {
			packagePath = projectPkg
		}
	}

	var serverPath, serverKind string
	if settings.ServerPath != "" {
		resolved, err := resolveToolExecutable(f.Path, settings.ServerPath, nil)
		if err != nil {
			return TypeScriptServerInfo{}, fmt.Errorf("TypeScript server executable not found: %w", err)
		}
		serverPath = resolved
		serverKind = classifyTypeScriptExecutable(resolved)
	} else {
		// Prefer project typescript-language-server, package bin/tsc, project tsserver, then global binaries.
		for _, candidate := range DiscoverTypeScriptInstallations(f.Path, packagePath, "") {
			if candidate.Kind == "package" {
				if packagePath == "" {
					packagePath = candidate.Path
				}
				continue
			}
			if serverPath == "" {
				serverPath = candidate.Path
				serverKind = candidate.Kind
			}
		}
		if serverPath == "" && packagePath != "" {
			for _, item := range []struct {
				rel, kind string
			}{
				{filepath.Join("bin", jsBinName("tsserver")), "tsserver"},
				{filepath.Join("bin", "tsserver"), "tsserver"},
				{filepath.Join("bin", jsBinName("tsc")), "tsc"},
				{filepath.Join("bin", "tsc"), "tsc"},
			} {
				p := filepath.Join(packagePath, item.rel)
				if isExecutableFile(p) {
					serverPath = p
					serverKind = item.kind
					break
				}
			}
		}
	}

	if serverPath == "" {
		return TypeScriptServerInfo{}, fmt.Errorf("TypeScript language server or tsc executable not found")
	}

	out, err := runToolCommand(ctx, f.Path, serverPath, "--version")
	if err != nil {
		return TypeScriptServerInfo{}, fmt.Errorf("failed to run TypeScript tool %s: %w", serverPath, err)
	}
	version := ParseTypeScriptVersionOutput(out)
	if version == "" && packagePath != "" {
		version = readPackageJSONVersion(packagePath)
	}
	if version == "" {
		return TypeScriptServerInfo{}, fmt.Errorf("could not parse TypeScript version from %s", serverPath)
	}
	return TypeScriptServerInfo{
		PackagePath: packagePath,
		ServerPath:  serverPath,
		ServerKind:  serverKind,
		Version:     version,
		RawOutput:   strings.TrimSpace(out),
	}, nil
}
