package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// FolderRole classifies a project directory in Project Structure › Modules › Sources.
type FolderRole string

const (
	FolderRoleNone          FolderRole = ""
	FolderRoleSource        FolderRole = "source"
	FolderRoleTest          FolderRole = "test"
	FolderRoleResources     FolderRole = "resources"
	FolderRoleTestResources FolderRole = "testResources"
	FolderRoleExcluded      FolderRole = "excluded"
)

// ProjectStructureConfig persists per-project Project Structure settings
// covering Project, Modules, Dependencies, Libraries, Facets, and Artifacts.
type ProjectStructureConfig struct {
	DisplayName    string                           `json:"displayName,omitempty"`
	ProjectSDK     string                           `json:"projectSdk,omitempty"`
	LanguageLevel  string                           `json:"languageLevel,omitempty"`
	CompilerOutput string                           `json:"compilerOutput,omitempty"`
	SourceRoots    []string                         `json:"sourceRoots,omitempty"`
	TestRoots      []string                         `json:"testRoots,omitempty"`
	ResourceRoots  []string                         `json:"resourceRoots,omitempty"`
	TestResources  []string                         `json:"testResourceRoots,omitempty"`
	ExcludedRoots  []string                         `json:"excludedRoots,omitempty"`
	UnmarkedRoots  []string                         `json:"unmarkedRoots,omitempty"`
	ContentRoots   []string                         `json:"contentRoots,omitempty"`
	ExcludeFiles   string                           `json:"excludeFiles,omitempty"`
	Dependencies   []string                         `json:"dependencies,omitempty"`
	Modules        map[string]ModuleStructureConfig `json:"modules,omitempty"`
	Libraries      []ProjectLibraryConfig           `json:"libraries,omitempty"`
	Facets         []FacetConfig                    `json:"facets,omitempty"`
	Artifacts      []ArtifactConfig                 `json:"artifacts,omitempty"`
}

// ModuleStructureConfig stores per-module overrides keyed by relative module path ("." for root).
type ModuleStructureConfig struct {
	SDK            string `json:"sdk,omitempty"`
	LanguageLevel  string `json:"languageLevel,omitempty"`
	OutputPath     string `json:"outputPath,omitempty"`
	TestOutputPath string `json:"testOutputPath,omitempty"`
	WorkingDir     string `json:"workingDir,omitempty"`
}

// ProjectLibraryConfig represents a user-configured project library.
type ProjectLibraryConfig struct {
	Name     string   `json:"name"`
	Scope    string   `json:"scope,omitempty"` // compile, test, runtime, provided
	Classes  []string `json:"classes,omitempty"`
	Sources  []string `json:"sources,omitempty"`
	Javadocs []string `json:"javadocs,omitempty"`
}

// FacetConfig represents a configured framework facet (Web, Spring, JPA).
type FacetConfig struct {
	Kind                 string `json:"kind"` // web, spring, jpa
	Name                 string `json:"name"`
	Module               string `json:"module,omitempty"`
	DeploymentDescriptor string `json:"deploymentDescriptor,omitempty"`
	WebResourceDir       string `json:"webResourceDir,omitempty"`
}

// ArtifactConfig represents a packaging artifact (jar, war, warExploded).
type ArtifactConfig struct {
	Name             string   `json:"name"`
	Kind             string   `json:"kind"` // jar, war, warExploded
	Module           string   `json:"module,omitempty"`
	OutputDirectory  string   `json:"outputDirectory,omitempty"`
	MainClass        string   `json:"mainClass,omitempty"`
	IncludeLibraries []string `json:"includeLibraries,omitempty"`
}

// CustomSDK represents a user-added SDK stored globally.
type CustomSDK struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	Home    string `json:"home"`
	Binary  string `json:"binary,omitempty"`
}

// DetectedSDK describes an installed or user-added SDK on this machine.
type DetectedSDK struct {
	Key        string
	Kind       string
	KindLabel  string
	Name       string
	Version    string
	Home       string
	Binary     string
	Added      bool
	Classpaths []string
}

// ModuleDependency describes a parsed dependency of a module.
type ModuleDependency struct {
	Name     string
	Version  string
	Scope    string // Compile, Test, Runtime, Provided
	Group    string // Go Modules, npm, Cargo, Maven, Gradle, Python
	Location string
	Indirect bool
}

// ProjectModule describes a detected project module/subproject.
type ProjectModule struct {
	Key          string // "." for root, or slash-separated relative path
	Name         string
	Kind         string
	KindID       string // go, js, python, rust, maven, gradle, cmake, swift, dotnet, php, ruby, dart, zig, generic
	Manifest     string
	LanguageVer  string
	RootPath     string
	Dependencies []ModuleDependency
}

// ProjectFolder describes a directory inside a project root for Modules › Sources.
type ProjectFolder struct {
	RelPath string
	Name    string
	Depth   int
}

// DetectedFacet describes an auto-detected framework facet in the workspace.
type DetectedFacet struct {
	Kind   string
	Module string
	Detail string
}

// ProjectStructureSnapshot holds the scanned read-only project discovery data.
type ProjectStructureSnapshot struct {
	Root            string
	Modules         []ProjectModule
	Folders         []ProjectFolder
	DetectedRoles   map[string]FolderRole
	Libraries       []ModuleDependency
	DetectedFacets  []DetectedFacet
	SDKs            []DetectedSDK
	DetectedLangVer string
}

// NormalizeProjectStructureConfig returns a normalized copy of cfg.
func NormalizeProjectStructureConfig(cfg ProjectStructureConfig) ProjectStructureConfig {
	cfg.DisplayName = strings.TrimSpace(cfg.DisplayName)
	cfg.ProjectSDK = strings.TrimSpace(cfg.ProjectSDK)
	cfg.LanguageLevel = strings.TrimSpace(cfg.LanguageLevel)
	cfg.CompilerOutput = strings.TrimSpace(cfg.CompilerOutput)
	cfg.ExcludeFiles = strings.TrimSpace(cfg.ExcludeFiles)
	cfg.SourceRoots = normalizeRelFolders(cfg.SourceRoots)
	cfg.TestRoots = normalizeRelFolders(cfg.TestRoots)
	cfg.ResourceRoots = normalizeRelFolders(cfg.ResourceRoots)
	cfg.TestResources = normalizeRelFolders(cfg.TestResources)
	cfg.ExcludedRoots = normalizeRelFolders(cfg.ExcludedRoots)
	cfg.UnmarkedRoots = normalizeRelFolders(cfg.UnmarkedRoots)
	cfg.ContentRoots = normalizeCleanPaths(cfg.ContentRoots)
	cfg.Dependencies = normalizeCleanPaths(cfg.Dependencies)
	if len(cfg.Modules) > 0 {
		next := make(map[string]ModuleStructureConfig, len(cfg.Modules))
		for k, v := range cfg.Modules {
			k = strings.TrimSpace(k)
			if k == "" {
				k = "."
			}
			v.SDK = strings.TrimSpace(v.SDK)
			v.LanguageLevel = strings.TrimSpace(v.LanguageLevel)
			v.OutputPath = strings.TrimSpace(v.OutputPath)
			v.TestOutputPath = strings.TrimSpace(v.TestOutputPath)
			v.WorkingDir = strings.TrimSpace(v.WorkingDir)
			if v != (ModuleStructureConfig{}) {
				next[k] = v
			}
		}
		if len(next) > 0 {
			cfg.Modules = next
		} else {
			cfg.Modules = nil
		}
	} else {
		cfg.Modules = nil
	}
	if len(cfg.Libraries) > 0 {
		libs := make([]ProjectLibraryConfig, 0, len(cfg.Libraries))
		for _, lib := range cfg.Libraries {
			lib.Name = strings.TrimSpace(lib.Name)
			if lib.Name == "" {
				lib.Name = "Library"
			}
			switch strings.ToLower(strings.TrimSpace(lib.Scope)) {
			case "test", "runtime", "provided":
				lib.Scope = strings.ToLower(strings.TrimSpace(lib.Scope))
			default:
				lib.Scope = "compile"
			}
			lib.Classes = normalizeCleanPaths(lib.Classes)
			lib.Sources = normalizeCleanPaths(lib.Sources)
			lib.Javadocs = normalizeCleanPaths(lib.Javadocs)
			libs = append(libs, lib)
		}
		cfg.Libraries = libs
	} else {
		cfg.Libraries = nil
	}
	if len(cfg.Facets) > 0 {
		facets := make([]FacetConfig, 0, len(cfg.Facets))
		for _, f := range cfg.Facets {
			f.Kind = strings.ToLower(strings.TrimSpace(f.Kind))
			if f.Kind == "" {
				f.Kind = "web"
			}
			f.Name = strings.TrimSpace(f.Name)
			if f.Name == "" {
				f.Name = strings.ToUpper(f.Kind[:1]) + f.Kind[1:]
			}
			f.Module = strings.TrimSpace(f.Module)
			if f.Module == "" {
				f.Module = "."
			}
			f.DeploymentDescriptor = strings.TrimSpace(f.DeploymentDescriptor)
			f.WebResourceDir = strings.TrimSpace(f.WebResourceDir)
			facets = append(facets, f)
		}
		cfg.Facets = facets
	} else {
		cfg.Facets = nil
	}
	if len(cfg.Artifacts) > 0 {
		artifacts := make([]ArtifactConfig, 0, len(cfg.Artifacts))
		for _, a := range cfg.Artifacts {
			a.Name = strings.TrimSpace(a.Name)
			if a.Name == "" {
				a.Name = "app:jar"
			}
			switch strings.TrimSpace(a.Kind) {
			case "war", "warExploded":
			default:
				a.Kind = "jar"
			}
			a.Module = strings.TrimSpace(a.Module)
			if a.Module == "" {
				a.Module = "."
			}
			a.OutputDirectory = strings.TrimSpace(a.OutputDirectory)
			a.MainClass = strings.TrimSpace(a.MainClass)
			a.IncludeLibraries = normalizeCleanPaths(a.IncludeLibraries)
			artifacts = append(artifacts, a)
		}
		cfg.Artifacts = artifacts
	} else {
		cfg.Artifacts = nil
	}
	return cfg
}

// CloneProjectStructureConfig deep-copies cfg.
func CloneProjectStructureConfig(cfg ProjectStructureConfig) ProjectStructureConfig {
	cfg = NormalizeProjectStructureConfig(cfg)
	cfg.SourceRoots = slices.Clone(cfg.SourceRoots)
	cfg.TestRoots = slices.Clone(cfg.TestRoots)
	cfg.ResourceRoots = slices.Clone(cfg.ResourceRoots)
	cfg.TestResources = slices.Clone(cfg.TestResources)
	cfg.ExcludedRoots = slices.Clone(cfg.ExcludedRoots)
	cfg.UnmarkedRoots = slices.Clone(cfg.UnmarkedRoots)
	cfg.ContentRoots = slices.Clone(cfg.ContentRoots)
	cfg.Dependencies = slices.Clone(cfg.Dependencies)
	if cfg.Modules != nil {
		m := make(map[string]ModuleStructureConfig, len(cfg.Modules))
		for k, v := range cfg.Modules {
			m[k] = v
		}
		cfg.Modules = m
	}
	if cfg.Libraries != nil {
		libs := make([]ProjectLibraryConfig, len(cfg.Libraries))
		for i, l := range cfg.Libraries {
			l.Classes = slices.Clone(l.Classes)
			l.Sources = slices.Clone(l.Sources)
			l.Javadocs = slices.Clone(l.Javadocs)
			libs[i] = l
		}
		cfg.Libraries = libs
	}
	if cfg.Facets != nil {
		cfg.Facets = slices.Clone(cfg.Facets)
	}
	if cfg.Artifacts != nil {
		arts := make([]ArtifactConfig, len(cfg.Artifacts))
		for i, a := range cfg.Artifacts {
			a.IncludeLibraries = slices.Clone(a.IncludeLibraries)
			arts[i] = a
		}
		cfg.Artifacts = arts
	}
	return cfg
}

// EqualProjectStructureConfig reports whether two configs are semantically equal.
func EqualProjectStructureConfig(a, b ProjectStructureConfig) bool {
	return reflect.DeepEqual(NormalizeProjectStructureConfig(a), NormalizeProjectStructureConfig(b))
}

func normalizeRelFolders(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		clean := strings.Trim(filepath.ToSlash(strings.TrimSpace(raw)), "/")
		if clean == "" || clean == "." || seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	slices.Sort(out)
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeCleanPaths(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		s := strings.TrimSpace(raw)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// EffectiveFolderRole computes the effective role of relPath given cfg and auto-detected roles.
func EffectiveFolderRole(cfg ProjectStructureConfig, detected map[string]FolderRole, relPath string) FolderRole {
	rel := strings.Trim(filepath.ToSlash(strings.TrimSpace(relPath)), "/")
	if rel == "" {
		return FolderRoleNone
	}
	if slices.Contains(cfg.SourceRoots, rel) {
		return FolderRoleSource
	}
	if slices.Contains(cfg.TestRoots, rel) {
		return FolderRoleTest
	}
	if slices.Contains(cfg.ResourceRoots, rel) {
		return FolderRoleResources
	}
	if slices.Contains(cfg.TestResources, rel) {
		return FolderRoleTestResources
	}
	if slices.Contains(cfg.ExcludedRoots, rel) {
		return FolderRoleExcluded
	}
	if slices.Contains(cfg.UnmarkedRoots, rel) {
		return FolderRoleNone
	}
	if role, ok := detected[rel]; ok {
		return role
	}
	return FolderRoleNone
}

// MarkProjectFolder sets or clears the FolderRole for relPath on cfg.
func MarkProjectFolder(cfg ProjectStructureConfig, detected map[string]FolderRole, relPath string, role FolderRole) ProjectStructureConfig {
	rel := strings.Trim(filepath.ToSlash(strings.TrimSpace(relPath)), "/")
	if rel == "" {
		return cfg
	}
	cfg = CloneProjectStructureConfig(cfg)
	remove := func(list []string) []string {
		return slices.DeleteFunc(list, func(s string) bool { return s == rel })
	}
	cfg.SourceRoots = remove(cfg.SourceRoots)
	cfg.TestRoots = remove(cfg.TestRoots)
	cfg.ResourceRoots = remove(cfg.ResourceRoots)
	cfg.TestResources = remove(cfg.TestResources)
	cfg.ExcludedRoots = remove(cfg.ExcludedRoots)
	cfg.UnmarkedRoots = remove(cfg.UnmarkedRoots)

	switch role {
	case FolderRoleSource:
		cfg.SourceRoots = append(cfg.SourceRoots, rel)
	case FolderRoleTest:
		cfg.TestRoots = append(cfg.TestRoots, rel)
	case FolderRoleResources:
		cfg.ResourceRoots = append(cfg.ResourceRoots, rel)
	case FolderRoleTestResources:
		cfg.TestResources = append(cfg.TestResources, rel)
	case FolderRoleExcluded:
		cfg.ExcludedRoots = append(cfg.ExcludedRoots, rel)
	case FolderRoleNone:
		if det, ok := detected[rel]; ok && det != FolderRoleNone {
			cfg.UnmarkedRoots = append(cfg.UnmarkedRoots, rel)
		}
	}
	return NormalizeProjectStructureConfig(cfg)
}

// RestoreDetectedProjectFolders clears manual folder markings so auto-detected roles apply.
func RestoreDetectedProjectFolders(cfg ProjectStructureConfig) ProjectStructureConfig {
	cfg = CloneProjectStructureConfig(cfg)
	cfg.SourceRoots = nil
	cfg.TestRoots = nil
	cfg.ResourceRoots = nil
	cfg.TestResources = nil
	cfg.ExcludedRoots = nil
	cfg.UnmarkedRoots = nil
	return NormalizeProjectStructureConfig(cfg)
}

// ScanProjectStructure inspects the workspace root and host SDKs.
// Intended to run off the UI goroutine.
func ScanProjectStructure(ctx context.Context, root string, customSDKs []CustomSDK) ProjectStructureSnapshot {
	snap := ProjectStructureSnapshot{
		Root:          root,
		DetectedRoles: map[string]FolderRole{},
	}
	if root != "" {
		snap.Modules = DetectProjectModules(root)
		snap.Folders = ListProjectFolders(root, 2, 120)
		snap.DetectedRoles = DetectDefaultFolderRoles(root, snap.Folders)
		snap.Libraries = DetectResolvedLibraries(root, snap.Modules)
		snap.DetectedFacets = DetectFrameworkFacets(root, snap.Modules)
		for _, m := range snap.Modules {
			if m.LanguageVer != "" {
				snap.DetectedLangVer = m.LanguageVer
				break
			}
		}
	}
	snap.SDKs = DetectInstalledSDKs(ctx, root, customSDKs)
	return snap
}

// ListProjectFolders enumerates project directories up to maxDepth (excluding .git).
func ListProjectFolders(root string, maxDepth, limit int) []ProjectFolder {
	if root == "" {
		return nil
	}
	var folders []ProjectFolder
	var walk func(dir, relPrefix string, depth int)
	walk = func(dir, relPrefix string, depth int) {
		if depth > maxDepth || len(folders) >= limit {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if len(folders) >= limit {
				return
			}
			if !e.IsDir() {
				continue
			}
			name := e.Name()
			if name == ".git" || name == ".hg" || name == ".svn" || name == ".DS_Store" {
				continue
			}
			rel := name
			if relPrefix != "" {
				rel = relPrefix + "/" + name
			}
			folders = append(folders, ProjectFolder{
				RelPath: rel,
				Name:    name,
				Depth:   depth,
			})
			// Do not recurse into heavy vendored/build output folders.
			if isHeavyExcludedDirName(name) {
				continue
			}
			walk(filepath.Join(dir, name), rel, depth+1)
		}
	}
	walk(root, "", 0)
	return folders
}

func isHeavyExcludedDirName(name string) bool {
	switch strings.ToLower(name) {
	case "node_modules", "vendor", "target", "dist", "build", "out", ".venv", "venv", "__pycache__", ".idea", ".gradle", ".next", ".nuxt", "bin", "obj":
		return true
	}
	return false
}

// DetectDefaultFolderRoles assigns IntelliJ-style default roles to common folders.
func DetectDefaultFolderRoles(root string, folders []ProjectFolder) map[string]FolderRole {
	roles := make(map[string]FolderRole)
	for _, f := range folders {
		lower := strings.ToLower(f.RelPath)
		base := strings.ToLower(f.Name)
		switch {
		case lower == "src/main/java" || lower == "src/main/kotlin" || lower == "src/main/scala" || lower == "src/main/go":
			roles[f.RelPath] = FolderRoleSource
		case lower == "src/test/java" || lower == "src/test/kotlin" || lower == "src/test/scala":
			roles[f.RelPath] = FolderRoleTest
		case lower == "src/main/resources":
			roles[f.RelPath] = FolderRoleResources
		case lower == "src/test/resources":
			roles[f.RelPath] = FolderRoleTestResources
		case f.Depth == 0 && (base == "src" || base == "cmd" || base == "internal" || base == "pkg" || base == "lib" || base == "app"):
			roles[f.RelPath] = FolderRoleSource
		case f.Depth == 0 && (base == "test" || base == "tests" || base == "__tests__" || base == "spec"):
			roles[f.RelPath] = FolderRoleTest
		case f.Depth == 0 && (base == "resources" || base == "assets" || base == "locales" || base == "static"):
			roles[f.RelPath] = FolderRoleResources
		case f.Depth == 0 && (base == "node_modules" || base == "dist" || base == "build" || base == "target" || base == "out" || base == ".venv" || base == "venv" || base == "__pycache__"):
			roles[f.RelPath] = FolderRoleExcluded
		}
	}
	return roles
}

// DetectProjectModules scans root and nested sub-modules (depth <= 2) for build manifests.
func DetectProjectModules(root string) []ProjectModule {
	if root == "" {
		return nil
	}
	var modules []ProjectModule
	seen := make(map[string]bool)

	scanDir := func(dir, relKey string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		fileSet := make(map[string]string, len(entries))
		for _, e := range entries {
			if !e.IsDir() {
				fileSet[strings.ToLower(e.Name())] = e.Name()
			}
		}
		modName := filepath.Base(dir)
		if relKey != "." {
			modName = filepath.Base(relKey)
		}
		add := func(m ProjectModule) {
			k := m.Key + "::" + m.Manifest
			if seen[k] {
				return
			}
			seen[k] = true
			modules = append(modules, m)
		}

		if orig, ok := fileSet["go.mod"]; ok {
			name, goVer, deps := parseGoMod(filepath.Join(dir, orig), root)
			if name == "" {
				name = modName
			}
			add(ProjectModule{
				Key: relKey, Name: name, Kind: "Go Module", KindID: "go",
				Manifest: orig, LanguageVer: goVer, RootPath: dir, Dependencies: deps,
			})
		}
		if orig, ok := fileSet["package.json"]; ok {
			name, deps := parsePackageJSON(filepath.Join(dir, orig), dir)
			if name == "" {
				name = modName
			}
			add(ProjectModule{
				Key: relKey, Name: name, Kind: "JavaScript / TypeScript", KindID: "js",
				Manifest: orig, RootPath: dir, Dependencies: deps,
			})
		}
		if orig, ok := fileSet["cargo.toml"]; ok {
			name, deps := parseCargoToml(filepath.Join(dir, orig))
			if name == "" {
				name = modName
			}
			add(ProjectModule{
				Key: relKey, Name: name, Kind: "Rust Crate", KindID: "rust",
				Manifest: orig, RootPath: dir, Dependencies: deps,
			})
		}
		if orig, ok := fileSet["pom.xml"]; ok {
			name, javaVer, deps := parsePomXML(filepath.Join(dir, orig))
			if name == "" {
				name = modName
			}
			add(ProjectModule{
				Key: relKey, Name: name, Kind: "Maven Project", KindID: "maven",
				Manifest: orig, LanguageVer: javaVer, RootPath: dir, Dependencies: deps,
			})
		}
		if orig, ok := fileSet["build.gradle.kts"]; ok {
			deps := parseGradleDeps(filepath.Join(dir, orig))
			add(ProjectModule{
				Key: relKey, Name: modName, Kind: "Gradle Kotlin DSL", KindID: "gradle",
				Manifest: orig, RootPath: dir, Dependencies: deps,
			})
		} else if orig, ok := fileSet["build.gradle"]; ok {
			deps := parseGradleDeps(filepath.Join(dir, orig))
			add(ProjectModule{
				Key: relKey, Name: modName, Kind: "Gradle Project", KindID: "gradle",
				Manifest: orig, RootPath: dir, Dependencies: deps,
			})
		}
		if orig, ok := fileSet["pyproject.toml"]; ok {
			name, pyVer, deps := parsePyprojectToml(filepath.Join(dir, orig))
			if name == "" {
				name = modName
			}
			add(ProjectModule{
				Key: relKey, Name: name, Kind: "Python (pyproject.toml)", KindID: "python",
				Manifest: orig, LanguageVer: pyVer, RootPath: dir, Dependencies: deps,
			})
		} else if orig, ok := fileSet["requirements.txt"]; ok {
			deps := parseRequirementsTxt(filepath.Join(dir, orig))
			add(ProjectModule{
				Key: relKey, Name: modName, Kind: "Python (requirements.txt)", KindID: "python",
				Manifest: orig, RootPath: dir, Dependencies: deps,
			})
		}
		if orig, ok := fileSet["cmakelists.txt"]; ok {
			add(ProjectModule{Key: relKey, Name: modName, Kind: "CMake Project", KindID: "cmake", Manifest: orig, RootPath: dir})
		}
		if orig, ok := fileSet["package.swift"]; ok {
			add(ProjectModule{Key: relKey, Name: modName, Kind: "Swift Package", KindID: "swift", Manifest: orig, RootPath: dir})
		}
		if orig, ok := fileSet["build.zig"]; ok {
			add(ProjectModule{Key: relKey, Name: modName, Kind: "Zig Package", KindID: "zig", Manifest: orig, RootPath: dir})
		}
		if orig, ok := fileSet["composer.json"]; ok {
			add(ProjectModule{Key: relKey, Name: modName, Kind: "PHP Composer", KindID: "php", Manifest: orig, RootPath: dir})
		}
		if orig, ok := fileSet["gemfile"]; ok {
			add(ProjectModule{Key: relKey, Name: modName, Kind: "Ruby Bundler", KindID: "ruby", Manifest: orig, RootPath: dir})
		}
		if orig, ok := fileSet["pubspec.yaml"]; ok {
			add(ProjectModule{Key: relKey, Name: modName, Kind: "Dart / Flutter", KindID: "dart", Manifest: orig, RootPath: dir})
		}
		for lower, orig := range fileSet {
			if strings.HasSuffix(lower, ".csproj") || strings.HasSuffix(lower, ".fsproj") || strings.HasSuffix(lower, ".sln") {
				add(ProjectModule{
					Key:      relKey,
					Name:     strings.TrimSuffix(orig, filepath.Ext(orig)),
					Kind:     ".NET Project",
					KindID:   "dotnet",
					Manifest: orig,
					RootPath: dir,
				})
			}
		}
	}

	scanDir(root, ".")
	// Also scan immediate and depth-2 subdirectories for sub-modules (e.g. docs/research/probe, services/*, packages/*).
	for _, f := range ListProjectFolders(root, 2, 100) {
		if isHeavyExcludedDirName(f.Name) {
			continue
		}
		scanDir(filepath.Join(root, filepath.FromSlash(f.RelPath)), f.RelPath)
	}

	if len(modules) == 0 {
		modules = append(modules, ProjectModule{
			Key:      ".",
			Name:     filepath.Base(root),
			Kind:     "Project Root",
			KindID:   "generic",
			RootPath: root,
		})
	}
	return modules
}

func goModCacheDir() string {
	if v := strings.TrimSpace(os.Getenv("GOMODCACHE")); v != "" {
		return v
	}
	if gopath := strings.TrimSpace(os.Getenv("GOPATH")); gopath != "" {
		parts := filepath.SplitList(gopath)
		if len(parts) > 0 && parts[0] != "" {
			return filepath.Join(parts[0], "pkg", "mod")
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, "go", "pkg", "mod")
	}
	return ""
}

func escapeGoModPath(path string) string {
	var b strings.Builder
	for _, r := range path {
		if r >= 'A' && r <= 'Z' {
			b.WriteByte('!')
			b.WriteRune(r + ('a' - 'A'))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func parseGoMod(path, root string) (modName, goVer string, deps []ModuleDependency) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", nil
	}
	modCache := goModCacheDir()
	inRequire := false
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "module ") {
			modName = strings.TrimSpace(strings.TrimPrefix(line, "module "))
			continue
		}
		if strings.HasPrefix(line, "go ") {
			v := strings.TrimSpace(strings.TrimPrefix(line, "go "))
			if v != "" {
				goVer = "Go " + v
			}
			continue
		}
		if strings.HasPrefix(line, "require (") {
			inRequire = true
			continue
		}
		if inRequire && line == ")" {
			inRequire = false
			continue
		}
		if inRequire || strings.HasPrefix(line, "require ") {
			entry := strings.TrimSpace(strings.TrimPrefix(line, "require "))
			indirect := strings.Contains(entry, "// indirect")
			if idx := strings.Index(entry, "//"); idx >= 0 {
				entry = strings.TrimSpace(entry[:idx])
			}
			fields := strings.Fields(entry)
			if len(fields) >= 2 {
				loc := ""
				if modCache != "" {
					cand := filepath.Join(modCache, filepath.FromSlash(escapeGoModPath(fields[0]))+"@"+fields[1])
					if _, err := os.Stat(cand); err == nil {
						loc = cand
					}
				}
				scope := "Compile"
				if indirect {
					scope = "Runtime"
				}
				deps = append(deps, ModuleDependency{
					Name:     fields[0],
					Version:  fields[1],
					Scope:    scope,
					Group:    "Go Modules",
					Location: loc,
					Indirect: indirect,
				})
			}
		}
	}
	return modName, goVer, deps
}

func parsePackageJSON(path, dir string) (string, []ModuleDependency) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", nil
	}
	var pkg struct {
		Name            string            `json:"name"`
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if json.Unmarshal(data, &pkg) != nil {
		return "", nil
	}
	var deps []ModuleDependency
	add := func(m map[string]string, scope string) {
		for name, ver := range m {
			loc := ""
			cand := filepath.Join(dir, "node_modules", filepath.FromSlash(name))
			if _, err := os.Stat(cand); err == nil {
				loc = cand
			}
			deps = append(deps, ModuleDependency{
				Name:     name,
				Version:  ver,
				Scope:    scope,
				Group:    "npm",
				Location: loc,
			})
		}
	}
	add(pkg.Dependencies, "Compile")
	add(pkg.DevDependencies, "Test")
	slices.SortFunc(deps, func(a, b ModuleDependency) int { return strings.Compare(a.Name, b.Name) })
	return pkg.Name, deps
}

func parseCargoToml(path string) (string, []ModuleDependency) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", nil
	}
	var name string
	var deps []ModuleDependency
	section := ""
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if section == "package" && k == "name" && name == "" {
			name = v
			continue
		}
		if section == "dependencies" || section == "dev-dependencies" {
			scope := "Compile"
			if section == "dev-dependencies" {
				scope = "Test"
			}
			ver := v
			if strings.HasPrefix(ver, "{") {
				if idx := strings.Index(ver, "version"); idx >= 0 {
					sub := ver[idx:]
					if _, rhs, ok := strings.Cut(sub, "="); ok {
						rhs = strings.TrimSpace(rhs)
						if q1 := strings.IndexAny(rhs, `"'`); q1 >= 0 {
							rhs = rhs[q1+1:]
							if q2 := strings.IndexAny(rhs, `"'`); q2 >= 0 {
								ver = rhs[:q2]
							}
						}
					}
				}
			}
			deps = append(deps, ModuleDependency{
				Name:    k,
				Version: ver,
				Scope:   scope,
				Group:   "Cargo",
			})
		}
	}
	return name, deps
}

func parsePomXML(path string) (string, string, []ModuleDependency) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", nil
	}
	var pom struct {
		ArtifactID string             `xml:"artifactId"`
		Properties mavenPropertiesXML `xml:"properties"`
		Build      struct {
			Plugins []struct {
				ArtifactID    string `xml:"artifactId"`
				Configuration struct {
					Release string `xml:"release"`
					Source  string `xml:"source"`
					Target  string `xml:"target"`
				} `xml:"configuration"`
			} `xml:"plugins>plugin"`
			PluginManagement []struct {
				ArtifactID    string `xml:"artifactId"`
				Configuration struct {
					Release string `xml:"release"`
					Source  string `xml:"source"`
					Target  string `xml:"target"`
				} `xml:"configuration"`
			} `xml:"pluginManagement>plugins>plugin"`
		} `xml:"build"`
		Dependencies []struct {
			GroupID    string `xml:"groupId"`
			ArtifactID string `xml:"artifactId"`
			Version    string `xml:"version"`
			Scope      string `xml:"scope"`
		} `xml:"dependencies>dependency"`
	}
	if xml.Unmarshal(data, &pom) != nil {
		return "", "", nil
	}
	props := pom.Properties.toMap()
	pomDir := filepath.Dir(path)
	resolveVer := func(raw string) string {
		val := strings.TrimSpace(interpolateMavenProps(strings.TrimSpace(raw), props, pomDir))
		if val == "" || strings.Contains(val, "${") {
			return ""
		}
		return val
	}
	var pluginVer string
	for _, pl := range pom.Build.Plugins {
		if strings.EqualFold(strings.TrimSpace(pl.ArtifactID), "maven-compiler-plugin") {
			pluginVer = firstNonEmpty(
				resolveVer(pl.Configuration.Release),
				resolveVer(pl.Configuration.Source),
				resolveVer(pl.Configuration.Target),
			)
			if pluginVer != "" {
				break
			}
		}
	}
	if pluginVer == "" {
		for _, pl := range pom.Build.PluginManagement {
			if strings.EqualFold(strings.TrimSpace(pl.ArtifactID), "maven-compiler-plugin") {
				pluginVer = firstNonEmpty(
					resolveVer(pl.Configuration.Release),
					resolveVer(pl.Configuration.Source),
					resolveVer(pl.Configuration.Target),
				)
				if pluginVer != "" {
					break
				}
			}
		}
	}
	javaVer := firstNonEmpty(
		pluginVer,
		resolveVer(props["maven.compiler.release"]),
		resolveVer(props["java.version"]),
		resolveVer(props["maven.compiler.source"]),
		resolveVer(props["maven.compiler.target"]),
	)
	if javaVer != "" {
		javaVer = "Java " + javaVer
	}
	var deps []ModuleDependency
	for _, d := range pom.Dependencies {
		if d.ArtifactID == "" {
			continue
		}
		name := d.ArtifactID
		if d.GroupID != "" {
			name = d.GroupID + ":" + d.ArtifactID
		}
		scope := "Compile"
		switch strings.ToLower(strings.TrimSpace(d.Scope)) {
		case "test":
			scope = "Test"
		case "runtime":
			scope = "Runtime"
		case "provided":
			scope = "Provided"
		}
		deps = append(deps, ModuleDependency{
			Name:    name,
			Version: d.Version,
			Scope:   scope,
			Group:   "Maven",
		})
	}
	return pom.ArtifactID, javaVer, deps
}

var gradleDepRe = regexp.MustCompile(`(implementation|api|testImplementation|runtimeOnly|compileOnly)\s*\(?\s*["']([^"':]+:[^"':]+)(?::([^"']+))?["']`)

func parseGradleDeps(path string) []ModuleDependency {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var deps []ModuleDependency
	for _, m := range gradleDepRe.FindAllStringSubmatch(string(data), -1) {
		scope := "Compile"
		switch m[1] {
		case "testImplementation":
			scope = "Test"
		case "runtimeOnly":
			scope = "Runtime"
		case "compileOnly":
			scope = "Provided"
		}
		deps = append(deps, ModuleDependency{
			Name:    m[2],
			Version: m[3],
			Scope:   scope,
			Group:   "Gradle",
		})
	}
	return deps
}

func parsePyprojectToml(path string) (string, string, []ModuleDependency) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", nil
	}
	var name, pyVer string
	var deps []ModuleDependency
	inDeps := false
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "name") && strings.Contains(line, "=") && name == "" {
			if _, rhs, ok := strings.Cut(line, "="); ok {
				name = strings.Trim(strings.TrimSpace(rhs), `"'`)
			}
		}
		if strings.HasPrefix(line, "requires-python") && strings.Contains(line, "=") && pyVer == "" {
			if _, rhs, ok := strings.Cut(line, "="); ok {
				pyVer = "Python " + strings.Trim(strings.TrimSpace(rhs), `"'`)
			}
		}
		if strings.HasPrefix(line, "dependencies") && strings.Contains(line, "[") {
			inDeps = true
			if strings.Contains(line, "]") {
				inDeps = false
			}
			continue
		}
		if inDeps {
			if strings.Contains(line, "]") {
				inDeps = false
				continue
			}
			item := strings.Trim(strings.TrimRight(line, ","), ` "'`)
			if item != "" && !strings.HasPrefix(item, "#") {
				n, v := splitPythonReq(item)
				deps = append(deps, ModuleDependency{Name: n, Version: v, Scope: "Compile", Group: "Python"})
			}
		}
	}
	return name, pyVer, deps
}

func parseRequirementsTxt(path string) []ModuleDependency {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var deps []ModuleDependency
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "-") {
			continue
		}
		n, v := splitPythonReq(line)
		deps = append(deps, ModuleDependency{Name: n, Version: v, Scope: "Compile", Group: "Python"})
	}
	return deps
}

func splitPythonReq(spec string) (string, string) {
	for _, op := range []string{"==", ">=", "<=", "~=", "!=", ">", "<"} {
		if idx := strings.Index(spec, op); idx > 0 {
			return strings.TrimSpace(spec[:idx]), strings.TrimSpace(spec[idx:])
		}
	}
	return spec, ""
}

// DetectResolvedLibraries aggregates unique external libraries across all detected modules.
func DetectResolvedLibraries(root string, modules []ProjectModule) []ModuleDependency {
	seen := make(map[string]bool)
	var out []ModuleDependency
	for _, m := range modules {
		for _, d := range m.Dependencies {
			key := d.Group + "::" + d.Name + "::" + d.Version
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, d)
		}
	}
	slices.SortFunc(out, func(a, b ModuleDependency) int {
		if c := strings.Compare(a.Group, b.Group); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// DetectFrameworkFacets auto-detects framework facets from workspace manifests and dependencies.
func DetectFrameworkFacets(root string, modules []ProjectModule) []DetectedFacet {
	var facets []DetectedFacet
	seen := make(map[string]bool)
	add := func(kind, mod, detail string) {
		key := kind + "::" + mod
		if seen[key] {
			return
		}
		seen[key] = true
		facets = append(facets, DetectedFacet{Kind: kind, Module: mod, Detail: detail})
	}
	for _, m := range modules {
		for _, d := range m.Dependencies {
			low := strings.ToLower(d.Name)
			switch {
			case strings.Contains(low, "spring"):
				add("Spring", m.Key, "Spring dependency in "+m.Manifest)
			case strings.Contains(low, "hibernate") || strings.Contains(low, "jakarta.persistence") || strings.Contains(low, "javax.persistence"):
				add("JPA", m.Key, "Persistence dependency in "+m.Manifest)
			case low == "react" || low == "vue" || low == "svelte" || low == "next" || low == "vite":
				add("Web", m.Key, d.Name+" in "+m.Manifest)
			case low == "django" || low == "fastapi" || low == "flask":
				add("Web", m.Key, d.Name+" in "+m.Manifest)
			case strings.Contains(low, "gin-gonic") || strings.Contains(low, "labstack/echo") || strings.Contains(low, "gofiber"):
				add("Web", m.Key, d.Name+" in "+m.Manifest)
			}
		}
		if m.KindID == "maven" {
			if data, err := os.ReadFile(filepath.Join(m.RootPath, m.Manifest)); err == nil && strings.Contains(string(data), "<packaging>war</packaging>") {
				add("Web", m.Key, "Maven WAR packaging")
			}
		}
	}
	return facets
}

// SupportedSDKKinds returns the SDK kinds available for adding custom SDKs.
func SupportedSDKKinds() []struct {
	Kind  string
	Label string
} {
	return []struct {
		Kind  string
		Label string
	}{
		{"go", "Go SDK"},
		{"jdk", "JDK"},
		{"python", "Python"},
		{"node", "Node.js"},
		{"rust", "Rust"},
		{"swift", "Swift"},
		{"dotnet", ".NET"},
		{"php", "PHP"},
		{"ruby", "Ruby"},
		{"zig", "Zig"},
		{"maven", "Maven"},
		{"gradle", "Gradle"},
	}
}

func sdkKindLabel(kind string) string {
	for _, item := range SupportedSDKKinds() {
		if item.Kind == kind {
			return item.Label
		}
	}
	if kind == "" {
		return "SDK"
	}
	return strings.ToUpper(kind[:1]) + kind[1:]
}

// DetectInstalledSDKs discovers installed SDKs on this host plus any user-added custom SDKs.
func DetectInstalledSDKs(ctx context.Context, root string, custom []CustomSDK) []DetectedSDK {
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	var sdks []DetectedSDK
	seen := make(map[string]bool)
	add := func(sdk DetectedSDK) {
		sdk.Home = filepath.Clean(strings.TrimSpace(sdk.Home))
		if sdk.Home == "" || sdk.Home == "." {
			return
		}
		sdk.Key = sdk.Kind + ":" + sdk.Home
		if seen[sdk.Key] {
			return
		}
		seen[sdk.Key] = true
		if sdk.KindLabel == "" {
			sdk.KindLabel = sdkKindLabel(sdk.Kind)
		}
		sdks = append(sdks, sdk)
	}

	// 1. User-added custom SDKs first so Added flag is preserved.
	for _, c := range custom {
		home := strings.TrimSpace(c.Home)
		if home == "" {
			continue
		}
		name := strings.TrimSpace(c.Name)
		if name == "" {
			name = sdkKindLabel(c.Kind)
		}
		add(DetectedSDK{
			Kind:       c.Kind,
			KindLabel:  sdkKindLabel(c.Kind),
			Name:       name,
			Version:    c.Version,
			Home:       home,
			Binary:     c.Binary,
			Added:      true,
			Classpaths: detectSDKClasspaths(c.Kind, home),
		})
	}

	// 2. Go SDK
	if goBin, err := exec.LookPath("go"); err == nil {
		goRoot := strings.TrimSpace(runShortCmd(probeCtx, goBin, "env", "GOROOT"))
		goVer := parseGoVersion(runShortCmd(probeCtx, goBin, "version"))
		if goRoot == "" {
			goRoot = filepath.Dir(filepath.Dir(goBin))
		}
		name := "Go"
		if goVer != "" {
			name = "Go " + goVer
		}
		add(DetectedSDK{
			Kind:       "go",
			KindLabel:  "Go SDK",
			Name:       name,
			Version:    goVer,
			Home:       goRoot,
			Binary:     goBin,
			Classpaths: detectSDKClasspaths("go", goRoot),
		})
	}

	// 3. Java JDKs (reusing workspace.DiscoverJavaSDKs)
	for _, jdk := range DiscoverJavaSDKs(DefaultJavaSDKDiscoveryOptions()) {
		name := jdk.Name
		if name == "" {
			name = "JDK"
			if jdk.Version != "" {
				name = "JDK " + jdk.Version
			}
		}
		add(DetectedSDK{
			Kind:       "jdk",
			KindLabel:  "JDK",
			Name:       name,
			Version:    jdk.Version,
			Home:       jdk.Home,
			Binary:     jdk.JavaExecutable,
			Classpaths: detectSDKClasspaths("jdk", jdk.Home),
		})
	}

	// 4. Python interpreters (reusing workspace.DiscoverPythonInterpreters — filesystem only, fast!)
	pyList := DiscoverPythonInterpreters(PythonDiscoveryOptions{ProjectRoot: root})
	for i, py := range pyList {
		if i >= 6 {
			break
		}
		home := filepath.Dir(filepath.Dir(py.Path))
		name := py.Name
		if name == "" {
			name = "Python"
			if py.Version != "" {
				name = "Python " + py.Version
			}
		}
		add(DetectedSDK{
			Kind:       "python",
			KindLabel:  "Python",
			Name:       name,
			Version:    py.Version,
			Home:       home,
			Binary:     py.Path,
			Classpaths: detectSDKClasspaths("python", home),
		})
	}

	// 5. Node.js / JS runtimes
	jsList := DiscoverJSRuntimes(probeCtx, JSDiscoveryOptions{})
	for i, js := range jsList {
		if i >= 4 {
			break
		}
		home := filepath.Dir(filepath.Dir(js.Path))
		label := "Node.js"
		if js.Kind != "" && js.Kind != "node" {
			label = strings.ToUpper(js.Kind[:1]) + js.Kind[1:]
		}
		name := label
		if js.Version != "" {
			name = label + " " + js.Version
		}
		add(DetectedSDK{
			Kind:       "node",
			KindLabel:  "Node.js",
			Name:       name,
			Version:    js.Version,
			Home:       home,
			Binary:     js.Path,
			Classpaths: detectSDKClasspaths("node", home),
		})
	}

	// 6. Rust, Swift, .NET, PHP, Ruby, Zig, Maven, Gradle on PATH
	extraProbes := []struct {
		kind  string
		bin   string
		args  []string
		label string
	}{
		{"rust", "rustc", []string{"--version"}, "Rust"},
		{"swift", "swift", []string{"--version"}, "Swift"},
		{"dotnet", "dotnet", []string{"--version"}, ".NET"},
		{"php", "php", []string{"-v"}, "PHP"},
		{"ruby", "ruby", []string{"-v"}, "Ruby"},
		{"zig", "zig", []string{"version"}, "Zig"},
		{"gradle", "gradle", []string{"-version"}, "Gradle"},
	}
	for _, p := range extraProbes {
		binPath, err := exec.LookPath(p.bin)
		if err != nil && p.kind == "gradle" {
			if resolved := ResolveGradleExecutable(nil); resolved != "" {
				binPath, err = resolved, nil
			}
		}
		if err != nil {
			continue
		}
		out := runShortCmd(probeCtx, binPath, p.args...)
		ver := extractSDKVersion(p.kind, out)
		home := filepath.Dir(filepath.Dir(binPath))
		name := p.label
		if ver != "" {
			name = p.label + " " + ver
		}
		add(DetectedSDK{
			Kind:       p.kind,
			KindLabel:  p.label,
			Name:       name,
			Version:    ver,
			Home:       home,
			Binary:     binPath,
			Classpaths: detectSDKClasspaths(p.kind, home),
		})
	}
	if resolved, err := DetectMaven(probeCtx, MavenResolveOptions{ProbeVersion: true}); err == nil {
		home := resolved.Home
		if home == "" {
			home = filepath.Dir(filepath.Dir(resolved.Executable))
		}
		name := "Maven"
		if resolved.Version != "" {
			name = "Maven " + resolved.Version
		}
		add(DetectedSDK{
			Kind:       "maven",
			KindLabel:  "Maven",
			Name:       name,
			Version:    resolved.Version,
			Home:       home,
			Binary:     resolved.Executable,
			Classpaths: detectSDKClasspaths("maven", home),
		})
	}

	return sdks
}

// ValidateCustomSDK checks whether dir is a valid SDK home directory for kind.
func ValidateCustomSDK(ctx context.Context, kind, dir string) (DetectedSDK, error) {
	dir = filepath.Clean(strings.TrimSpace(dir))
	if dir == "" {
		return DetectedSDK{}, errors.New("SDK directory is required")
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return DetectedSDK{}, fmt.Errorf("directory does not exist: %s", dir)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	exe := func(name string) string {
		if runtime.GOOS == "windows" {
			return name + ".exe"
		}
		return name
	}

	var candidates []string
	var verArgs []string
	switch kind {
	case "go":
		candidates = []string{filepath.Join(dir, "bin", exe("go")), filepath.Join(dir, exe("go"))}
		verArgs = []string{"version"}
	case "jdk":
		candidates = []string{
			filepath.Join(dir, "bin", exe("java")),
			filepath.Join(dir, "Contents", "Home", "bin", exe("java")),
		}
		verArgs = []string{"-version"}
	case "python":
		candidates = []string{
			filepath.Join(dir, "bin", exe("python3")),
			filepath.Join(dir, "bin", exe("python")),
			filepath.Join(dir, "Scripts", exe("python")),
			filepath.Join(dir, exe("python3")),
			filepath.Join(dir, exe("python")),
		}
		verArgs = []string{"--version"}
	case "node":
		candidates = []string{filepath.Join(dir, "bin", exe("node")), filepath.Join(dir, exe("node"))}
		verArgs = []string{"-v"}
	case "rust":
		candidates = []string{filepath.Join(dir, "bin", exe("rustc")), filepath.Join(dir, exe("rustc"))}
		verArgs = []string{"--version"}
	case "swift":
		candidates = []string{filepath.Join(dir, "bin", exe("swift")), filepath.Join(dir, "usr", "bin", exe("swift"))}
		verArgs = []string{"--version"}
	case "dotnet":
		candidates = []string{filepath.Join(dir, exe("dotnet")), filepath.Join(dir, "bin", exe("dotnet"))}
		verArgs = []string{"--version"}
	case "php":
		candidates = []string{filepath.Join(dir, "bin", exe("php")), filepath.Join(dir, exe("php"))}
		verArgs = []string{"-v"}
	case "ruby":
		candidates = []string{filepath.Join(dir, "bin", exe("ruby")), filepath.Join(dir, exe("ruby"))}
		verArgs = []string{"-v"}
	case "zig":
		candidates = []string{filepath.Join(dir, exe("zig")), filepath.Join(dir, "bin", exe("zig"))}
		verArgs = []string{"version"}
	case "maven":
		candidates = []string{filepath.Join(dir, "bin", "mvn"), filepath.Join(dir, "bin", "mvn.cmd")}
		verArgs = []string{"-version"}
	case "gradle":
		candidates = []string{filepath.Join(dir, "bin", "gradle"), filepath.Join(dir, "bin", "gradle.bat")}
		verArgs = []string{"-version"}
	default:
		return DetectedSDK{}, fmt.Errorf("unsupported SDK kind: %s", kind)
	}

	binPath := ""
	for _, cand := range candidates {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			binPath = cand
			if kind == "jdk" && strings.Contains(cand, filepath.Join("Contents", "Home")) {
				dir = filepath.Join(dir, "Contents", "Home")
			}
			break
		}
	}
	if binPath == "" {
		return DetectedSDK{}, fmt.Errorf("selected directory is not a valid %s home: %s", sdkKindLabel(kind), dir)
	}
	out := runShortCmd(probeCtx, binPath, verArgs...)
	ver := extractSDKVersion(kind, out)
	label := sdkKindLabel(kind)
	name := label
	if ver != "" {
		name = label + " " + ver
	}
	return DetectedSDK{
		Key:        kind + ":" + dir,
		Kind:       kind,
		KindLabel:  label,
		Name:       name,
		Version:    ver,
		Home:       dir,
		Binary:     binPath,
		Added:      true,
		Classpaths: detectSDKClasspaths(kind, dir),
	}, nil
}

func detectSDKClasspaths(kind, home string) []string {
	var candidates []string
	switch kind {
	case "go":
		candidates = []string{filepath.Join(home, "src"), filepath.Join(home, "pkg")}
	case "jdk":
		candidates = []string{filepath.Join(home, "jmods"), filepath.Join(home, "lib"), filepath.Join(home, "lib", "src.zip")}
	case "python":
		candidates = []string{filepath.Join(home, "lib"), filepath.Join(home, "Lib", "site-packages")}
	case "node":
		candidates = []string{filepath.Join(home, "lib", "node_modules"), filepath.Join(home, "include", "node")}
	case "rust":
		candidates = []string{filepath.Join(home, "lib", "rustlib")}
	default:
		candidates = []string{filepath.Join(home, "lib")}
	}
	var existing []string
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			existing = append(existing, p)
		}
	}
	return existing
}

func runShortCmd(ctx context.Context, bin string, args ...string) string {
	cmd := procutil.CommandContext(ctx, bin, args...)
	cmd.Env = EnrichSubprocessEnv(os.Environ(), nil, SubprocessEnvOptions{})
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	_ = cmd.Run()
	return strings.TrimSpace(buf.String())
}

var goVerRe = regexp.MustCompile(`go([0-9]+\.[0-9]+(?:\.[0-9]+)?)`)
var swiftVerRe = regexp.MustCompile(`Swift version ([0-9]+\.[0-9]+(?:\.[0-9]+)?)`)
var genericVerRe = regexp.MustCompile(`([0-9]+\.[0-9]+(?:\.[0-9]+)?)`)

func parseGoVersion(out string) string {
	if m := goVerRe.FindStringSubmatch(out); len(m) >= 2 {
		return m[1]
	}
	return ""
}

func extractSDKVersion(kind, out string) string {
	switch kind {
	case "go":
		if gv := parseGoVersion(out); gv != "" {
			return gv
		}
	case "swift":
		if m := swiftVerRe.FindStringSubmatch(out); len(m) >= 2 {
			return m[1]
		}
	}
	return extractVersionToken(out)
}

func extractVersionToken(out string) string {
	firstLine := strings.SplitN(strings.TrimSpace(out), "\n", 2)[0]
	if m := genericVerRe.FindStringSubmatch(firstLine); len(m) >= 2 {
		return m[1]
	}
	return ""
}
