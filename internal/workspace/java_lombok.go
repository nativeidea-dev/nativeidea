package workspace

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/toolpath"
)

const (
	lombokGroupID                  = "org.projectlombok"
	lombokArtifactID               = "lombok"
	maxLombokJARBytes        int64 = 64 << 20 // 64 MiB safety ceiling
	maxLombokManifestBytes         = 256 << 10
	maxLombokModulesVisited        = 256
	maxLombokVersionCatalogs       = 64
)

// LombokJARSource identifies which trusted location supplied a resolved lombok.jar.
type LombokJARSource string

const (
	LombokJARSourceNone    LombokJARSource = ""
	LombokJARSourceMaven   LombokJARSource = "maven-repo"
	LombokJARSourceGradle  LombokJARSource = "gradle-cache"
	LombokJARSourceManaged LombokJARSource = "ide-managed"
)

// LombokDetection summarizes whether a Java project declares Project Lombok
// and which version (if determinable statically) it requests.
type LombokDetection struct {
	Detected bool
	Version  string // Resolved concrete version (e.g. "1.18.34"), empty if BOM/unversioned
	Source   string // Project-relative descriptor or "classpath"
}

// LombokDetectionOptions provides optional read-only inputs for Lombok detection.
type LombokDetectionOptions struct {
	Context        context.Context
	MavenLocalRepo string
}

// LombokResolutionOptions configures trusted JAR resolution for JDT.LS.
type LombokResolutionOptions struct {
	Context         context.Context
	Trusted         bool
	MavenLocalRepo  string // User/IDE-level local Maven repo (never from .mvn/maven.config)
	GradleUserHome  string // User/IDE-level absolute Gradle user home (never relative to projectDir)
	ManagedToolsDir string // NativeIDEA's own managed tools root (for isolation)
	ManagedJARPath  string // Candidate JAR from NativeIDEA's managed toolchain
}

// LombokResolution is the complete outcome of detecting Lombok in a project and
// resolving a validated lombok.jar suitable for Eclipse JDT.LS `-javaagent`.
type LombokResolution struct {
	Detection     LombokDetection
	Trusted       bool
	Injected      bool
	JARPath       string
	JARVersion    string
	JARSource     LombokJARSource
	ExactMatch    bool
	NeedsDownload bool
	StatusDetail  string
}

// DetectProjectLombok inspects Maven POMs (including parent/multi-module POMs,
// dependencyManagement, annotationProcessorPaths, and profiles), Gradle build
// scripts (build.gradle, build.gradle.kts, subprojects, gradle.properties, and
// gradle/libs.versions.toml), and project classpath JAR markers read-only to
// determine whether the project uses Project Lombok.
func DetectProjectLombok(projectDir string, opts ...LombokDetectionOptions) LombokDetection {
	projectDir = strings.TrimSpace(projectDir)
	if projectDir == "" {
		return LombokDetection{}
	}
	var opt LombokDetectionOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	ctx := opt.Context
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return LombokDetection{}
	}
	root, err := os.OpenRoot(projectDir)
	if err != nil {
		return LombokDetection{}
	}
	defer root.Close()

	var best LombokDetection
	merge := func(cand LombokDetection) {
		if !cand.Detected {
			return
		}
		if !best.Detected {
			best = cand
			return
		}
		if best.Version == "" && cand.Version != "" {
			best = cand
			return
		}
		if best.Version != "" && cand.Version != "" && compareLombokVersion(cand.Version, best.Version) > 0 {
			best = cand
		}
	}

	// 1. Maven project detection (root pom.xml + parent chain + reactor modules).
	if ctx.Err() == nil && rootFileExists(root, "pom.xml") {
		merge(detectMavenLombok(ctx, root, projectDir, opt.MavenLocalRepo))
	}

	// 2. Gradle project detection (root + subprojects + version catalogs).
	if ctx.Err() == nil && hasGradleFilesInRoot(root) {
		merge(detectGradleLombok(ctx, root))
	}

	// 3. Fallback: local libs/ or lib/ classpath marker (detection + version hint ONLY;
	//    project-local JARs are NEVER injected directly as JVM agents!).
	if ctx.Err() == nil && !best.Detected {
		merge(detectClasspathLombok(root))
	}

	return best
}

// ResolveProjectLombok detects Lombok usage in projectDir and, ONLY when
// opts.Trusted is true, resolves and strictly validates a lombok.jar from
// trusted roots in priority order:
//  1. Matching lombok-<version>.jar in local Maven repo or Gradle cache
//  2. Highest-semver valid lombok-*.jar in local Maven repo or Gradle cache
//  3. NativeIDEA's own managed toolchain JAR (strictly under ManagedToolsDir)
//
// Untrusted projects NEVER inject `-javaagent`. Repository-controlled
// `.mvn/maven.config` overrides, relative Gradle homes, project-local JARs, and
// third-party IDE directories are strictly rejected.
func ResolveProjectLombok(projectDir string, opts LombokResolutionOptions) LombokResolution {
	ctx := opts.Context
	if ctx == nil {
		ctx = context.Background()
	}
	detectRepo := ""
	if opts.Trusted {
		detectRepo = strings.TrimSpace(opts.MavenLocalRepo)
		if detectRepo != "" && !filepath.IsAbs(detectRepo) {
			detectRepo = ""
		}
	}
	detection := DetectProjectLombok(projectDir, LombokDetectionOptions{
		Context:        ctx,
		MavenLocalRepo: detectRepo,
	})
	res := LombokResolution{
		Detection: detection,
		Trusted:   opts.Trusted,
	}
	if !detection.Detected {
		return res
	}
	if !opts.Trusted {
		res.StatusDetail = "restricted mode"
		return res
	}
	if ctx.Err() != nil {
		return res
	}

	managedDir := strings.TrimSpace(opts.ManagedToolsDir)

	m2Repo := strings.TrimSpace(opts.MavenLocalRepo)
	if m2Repo == "" {
		m2Repo, _ = ResolveTrustedUserMavenLocalRepository(MavenExecutionSettings{})
	}
	if !isTrustedLombokCacheRoot(m2Repo, projectDir, managedDir) {
		m2Repo = ""
	}

	gradleHome := strings.TrimSpace(opts.GradleUserHome)
	if gradleHome == "" {
		gradleHome = ResolveTrustedUserGradleUserHome(GradleExecutionSettings{})
	}
	if !isTrustedLombokCacheRoot(gradleHome, projectDir, managedDir) {
		gradleHome = ""
	}

	// Priority 1: Exact matching version in local Maven repo or Gradle cache.
	if ver := strings.TrimSpace(detection.Version); ver != "" && validMavenCoordSegment(ver) {
		if cand := findExactMavenLombokJAR(m2Repo, ver, managedDir, projectDir); cand != "" {
			res.Injected = true
			res.JARPath = cand
			res.JARVersion = ver
			res.JARSource = LombokJARSourceMaven
			res.ExactMatch = true
			return res
		}
		if cand := findExactGradleLombokJAR(gradleHome, ver, managedDir, projectDir); cand != "" {
			res.Injected = true
			res.JARPath = cand
			res.JARVersion = ver
			res.JARSource = LombokJARSourceGradle
			res.ExactMatch = true
			return res
		}
	}

	// Priority 2: Highest semver valid lombok-*.jar already present in local Maven/Gradle caches.
	type cacheCandidate struct {
		version string
		path    string
		root    string
		source  LombokJARSource
	}
	var candidates []cacheCandidate
	if m2Repo != "" {
		for _, c := range scanMavenLombokJARs(m2Repo) {
			candidates = append(candidates, cacheCandidate{
				version: c.version,
				path:    c.path,
				root:    m2Repo,
				source:  LombokJARSourceMaven,
			})
		}
	}
	if gradleHome != "" {
		for _, c := range scanGradleLombokJARs(gradleHome) {
			candidates = append(candidates, cacheCandidate{
				version: c.version,
				path:    c.path,
				root:    gradleHome,
				source:  LombokJARSourceGradle,
			})
		}
	}
	slices.SortStableFunc(candidates, func(a, b cacheCandidate) int {
		if cmp := compareLombokVersion(b.version, a.version); cmp != 0 {
			return cmp
		}
		if a.source != b.source {
			if a.source == LombokJARSourceMaven {
				return -1
			}
			return 1
		}
		return strings.Compare(a.path, b.path)
	})
	for _, c := range candidates {
		if err := ValidateLombokAgentJARForProject(c.path, c.root, managedDir, projectDir); err == nil {
			res.Injected = true
			res.JARPath = c.path
			res.JARVersion = c.version
			res.JARSource = c.source
			res.ExactMatch = detection.Version != "" && c.version == detection.Version
			return res
		}
	}

	// Priority 3: NativeIDEA's own managed toolchain JAR.
	if managedJAR := strings.TrimSpace(opts.ManagedJARPath); managedJAR != "" && managedDir != "" {
		if err := ValidateLombokAgentJARForProject(managedJAR, managedDir, managedDir, projectDir); err == nil {
			ver := extractLombokJARVersion(managedJAR)
			res.Injected = true
			res.JARPath = filepath.Clean(managedJAR)
			res.JARVersion = ver
			res.JARSource = LombokJARSourceManaged
			res.ExactMatch = detection.Version != "" && ver == detection.Version
			return res
		}
	}

	res.NeedsDownload = true
	res.StatusDetail = "lombok.jar not found locally"
	return res
}

func isTrustedLombokCacheRoot(rootDir, projectDir, managedDir string) bool {
	rootDir = strings.TrimSpace(rootDir)
	if rootDir == "" || !filepath.IsAbs(rootDir) || strings.ContainsAny(rootDir, "\x00\r\n") {
		return false
	}
	if toolpath.IsThirdPartyIDEToolPath(rootDir, managedDir) {
		return false
	}
	if strings.TrimSpace(projectDir) != "" && toolpath.IsPathWithinDir(projectDir, rootDir) {
		return false
	}
	return true
}

// ValidateLombokAgentJAR verifies that jarPath is a real regular file strictly
// confined inside a non-empty trustedRoot (never escaping via symlink and never
// residing in a third-party IDE directory), contains no JVM `-javaagent` option
// separator (`=`) or control characters, and is a valid ZIP/JAR whose
// META-INF/MANIFEST.MF declares a Lombok JVM agent class (`Premain-Class` /
// `Agent-Class` under `lombok.*`) whose corresponding `.class` file exists in
// the archive.
func ValidateLombokAgentJAR(jarPath, trustedRoot, managedToolsDir string) error {
	return ValidateLombokAgentJARForProject(jarPath, trustedRoot, managedToolsDir, "")
}

// ValidateLombokAgentJARForProject runs all checks of ValidateLombokAgentJAR and
// additionally rejects any JAR whose lexical or symlink-resolved path resides
// inside projectDir (defense-in-depth against repository-controlled JVM agents).
func ValidateLombokAgentJARForProject(jarPath, trustedRoot, managedToolsDir, projectDir string) error {
	trimmed := strings.TrimSpace(jarPath)
	if trimmed == "" {
		return errors.New("empty lombok jar path")
	}
	if strings.ContainsAny(trimmed, "\x00\r\n=") {
		return errors.New("lombok jar path contains disallowed characters")
	}
	if !filepath.IsAbs(trimmed) {
		return fmt.Errorf("lombok jar path must be absolute: %q", trimmed)
	}
	trustedRoot = strings.TrimSpace(trustedRoot)
	if trustedRoot == "" {
		return errors.New("lombok trusted root must not be empty")
	}
	if !filepath.IsAbs(trustedRoot) {
		return fmt.Errorf("lombok trusted root must be absolute: %q", trustedRoot)
	}
	if toolpath.IsThirdPartyIDEToolPath(trimmed, managedToolsDir) {
		return fmt.Errorf("lombok jar path resides in third-party IDE directory: %q", trimmed)
	}
	if !toolpath.IsPathWithinDir(trustedRoot, trimmed) {
		return fmt.Errorf("lombok jar path escapes trusted root: %q", trimmed)
	}
	if projectDir = strings.TrimSpace(projectDir); projectDir != "" {
		if toolpath.IsPathWithinDir(projectDir, trimmed) {
			return fmt.Errorf("lombok jar path resides inside project directory: %q", trimmed)
		}
	}

	realPath, err := filepath.EvalSymlinks(trimmed)
	if err != nil {
		return fmt.Errorf("resolve lombok jar path: %w", err)
	}
	realPath = filepath.Clean(realPath)
	if strings.ContainsAny(realPath, "\x00\r\n=") {
		return errors.New("resolved lombok jar path contains disallowed characters")
	}
	if toolpath.IsThirdPartyIDEToolPath(realPath, managedToolsDir) {
		return fmt.Errorf("resolved lombok jar path resides in third-party IDE directory: %q", realPath)
	}
	if !toolpath.IsPathWithinDir(trustedRoot, realPath) {
		return fmt.Errorf("resolved lombok jar symlink escapes trusted root: %q", realPath)
	}
	if projectDir != "" {
		if toolpath.IsPathWithinDir(projectDir, realPath) {
			return fmt.Errorf("resolved lombok jar path resides inside project directory: %q", realPath)
		}
	}

	info, err := os.Stat(realPath)
	if err != nil {
		return fmt.Errorf("stat lombok jar: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("lombok jar is not a regular file: %q", realPath)
	}
	if info.Size() <= 0 || info.Size() > maxLombokJARBytes {
		return fmt.Errorf("lombok jar size out of bounds (%d bytes)", info.Size())
	}

	zr, err := zip.OpenReader(realPath)
	if err != nil {
		return fmt.Errorf("lombok jar is not a valid zip archive: %w", err)
	}
	defer zr.Close()

	var manifestFile *zip.File
	entries := make(map[string]struct{}, len(zr.File))
	for _, f := range zr.File {
		name := strings.TrimPrefix(filepath.ToSlash(f.Name), "./")
		entries[name] = struct{}{}
		if strings.EqualFold(name, "META-INF/MANIFEST.MF") && !f.FileInfo().IsDir() {
			manifestFile = f
		}
	}
	if manifestFile == nil {
		return errors.New("lombok jar missing META-INF/MANIFEST.MF")
	}

	rc, err := manifestFile.Open()
	if err != nil {
		return fmt.Errorf("open META-INF/MANIFEST.MF: %w", err)
	}
	rawManifest, readErr := io.ReadAll(io.LimitReader(rc, maxLombokManifestBytes+1))
	_ = rc.Close()
	if readErr != nil {
		return fmt.Errorf("read META-INF/MANIFEST.MF: %w", readErr)
	}
	if len(rawManifest) > maxLombokManifestBytes {
		return errors.New("META-INF/MANIFEST.MF exceeds safety size limit")
	}

	headers := parseJARManifestHeaders(string(rawManifest))
	premain := strings.TrimSpace(headers["premain-class"])
	agent := strings.TrimSpace(headers["agent-class"])
	if premain == "" && agent == "" {
		return errors.New("jar manifest missing Premain-Class and Agent-Class")
	}

	// Every declared agent entry point MUST belong to Lombok and its class file
	// MUST exist inside the archive.
	var checked int
	for _, cls := range []string{premain, agent} {
		if cls == "" {
			continue
		}
		if !isValidLombokAgentClassName(cls) {
			return fmt.Errorf("jar manifest agent class %q is not a Lombok agent", cls)
		}
		classEntry := strings.ReplaceAll(cls, ".", "/") + ".class"
		if _, ok := entries[classEntry]; !ok {
			return fmt.Errorf("jar missing declared Lombok agent class %q", classEntry)
		}
		checked++
	}
	if checked == 0 {
		return errors.New("no valid Lombok agent class declared in manifest")
	}
	return nil
}

func isValidLombokAgentClassName(cls string) bool {
	if !strings.HasPrefix(cls, "lombok.") || len(cls) <= len("lombok.") {
		return false
	}
	for _, r := range cls {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '$') {
			return false
		}
	}
	return !strings.HasSuffix(cls, ".") && !strings.Contains(cls, "..")
}

// parseJARManifestHeaders parses JAR META-INF/MANIFEST.MF main-section headers
// with standard RFC/JAR continuation line unfolding (lines starting with ' ').
func parseJARManifestHeaders(raw string) map[string]string {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")

	var unfolded []string
	for _, line := range lines {
		if line == "" {
			// Blank line ends the main manifest section.
			if len(unfolded) > 0 {
				break
			}
			continue
		}
		if strings.HasPrefix(line, " ") && len(unfolded) > 0 {
			unfolded[len(unfolded)-1] += line[1:]
		} else {
			unfolded = append(unfolded, line)
		}
	}

	headers := make(map[string]string, len(unfolded))
	for _, entry := range unfolded {
		k, v, ok := strings.Cut(entry, ":")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		if key != "" {
			headers[key] = strings.TrimSpace(v)
		}
	}
	return headers
}

// --- Maven Lombok detection ---

type lombokMavenPOMXML struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
	Parent     struct {
		GroupID      string  `xml:"groupId"`
		ArtifactID   string  `xml:"artifactId"`
		Version      string  `xml:"version"`
		RelativePath *string `xml:"relativePath"`
	} `xml:"parent"`
	Properties mavenPropertiesXML `xml:"properties"`
	Modules    struct {
		Module []string `xml:"module"`
	} `xml:"modules"`
	DependencyManagement struct {
		Dependencies struct {
			Dependency []mavenDependencyXML `xml:"dependency"`
		} `xml:"dependencies"`
	} `xml:"dependencyManagement"`
	Dependencies struct {
		Dependency []mavenDependencyXML `xml:"dependency"`
	} `xml:"dependencies"`
	Build    lombokMavenBuildXML `xml:"build"`
	Profiles struct {
		Profile []lombokMavenProfileXML `xml:"profile"`
	} `xml:"profiles"`
}

type lombokMavenProfileXML struct {
	ID         string             `xml:"id"`
	Properties mavenPropertiesXML `xml:"properties"`
	Modules    struct {
		Module []string `xml:"module"`
	} `xml:"modules"`
	DependencyManagement struct {
		Dependencies struct {
			Dependency []mavenDependencyXML `xml:"dependency"`
		} `xml:"dependencies"`
	} `xml:"dependencyManagement"`
	Dependencies struct {
		Dependency []mavenDependencyXML `xml:"dependency"`
	} `xml:"dependencies"`
	Build lombokMavenBuildXML `xml:"build"`
}

type lombokMavenBuildXML struct {
	Plugins struct {
		Plugin []lombokMavenPluginXML `xml:"plugin"`
	} `xml:"plugins"`
	PluginManagement struct {
		Plugins struct {
			Plugin []lombokMavenPluginXML `xml:"plugin"`
		} `xml:"plugins"`
	} `xml:"pluginManagement"`
}

type lombokMavenPluginXML struct {
	GroupID       string `xml:"groupId"`
	ArtifactID    string `xml:"artifactId"`
	Version       string `xml:"version"`
	Configuration struct {
		AnnotationProcessorPaths struct {
			Path                    []lombokMavenCoordXML `xml:"path"`
			AnnotationProcessorPath []lombokMavenCoordXML `xml:"annotationProcessorPath"`
			Dependency              []lombokMavenCoordXML `xml:"dependency"`
		} `xml:"annotationProcessorPaths"`
	} `xml:"configuration"`
}

type lombokMavenCoordXML struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
}

func parseLombokMavenPOM(data []byte) (lombokMavenPOMXML, error) {
	var pom lombokMavenPOMXML
	if err := xml.Unmarshal(data, &pom); err != nil {
		return lombokMavenPOMXML{}, err
	}
	return pom, nil
}

type mavenLombokInherited struct {
	props             map[string]string
	managedVersion    string
	managedRawVersion string
	detected          bool
	detectedSource    string
}

func detectMavenLombok(ctx context.Context, root *os.Root, projectDir, localRepo string) LombokDetection {
	if ctx.Err() != nil {
		return LombokDetection{}
	}
	var cliProps map[string]string
	if data, err := readBoundedRootFile(root, ".mvn/maven.config"); err == nil {
		cfg := ParseMavenConfig(string(data))
		if len(cfg.Properties) > 0 {
			cliProps = cfg.Properties
		}
	}

	var repoRoot *os.Root
	if strings.TrimSpace(localRepo) != "" {
		if r, err := os.OpenRoot(localRepo); err == nil {
			repoRoot = r
			defer repoRoot.Close()
		}
	}

	var best LombokDetection
	record := func(detected bool, ver, source string) {
		if !detected {
			return
		}
		ver = cleanResolvedLombokVersion(ver)
		if !best.Detected {
			best = LombokDetection{Detected: true, Version: ver, Source: source}
			return
		}
		if best.Version == "" && ver != "" {
			best = LombokDetection{Detected: true, Version: ver, Source: source}
			return
		}
		if best.Version != "" && ver != "" && compareLombokVersion(ver, best.Version) > 0 {
			best = LombokDetection{Detected: true, Version: ver, Source: source}
		}
	}

	visited := make(map[string]bool)
	var inspectPOM func(pomRel string, enclosing mavenLombokInherited, depth int)
	inspectPOM = func(pomRel string, enclosing mavenLombokInherited, depth int) {
		if depth > 6 || ctx.Err() != nil || len(visited) >= maxLombokModulesVisited {
			return
		}
		pomRel = filepath.ToSlash(filepath.Clean(pomRel))
		if visited[pomRel] {
			return
		}
		visited[pomRel] = true

		data, err := readBoundedRootFile(root, pomRel)
		if err != nil {
			return
		}
		pom, err := parseLombokMavenPOM(data)
		if err != nil {
			return
		}
		pomDirRel := filepath.ToSlash(filepath.Dir(filepath.FromSlash(pomRel)))
		if pomDirRel == "." {
			pomDirRel = ""
		}
		modAbsDir := projectDir
		if pomDirRel != "" {
			modAbsDir = filepath.Join(projectDir, filepath.FromSlash(pomDirRel))
		}

		// Resolve parent chain (local relativePath confined in root, or local Maven repo).
		parentInh := resolveLombokParentChain(ctx, root, repoRoot, projectDir, pomDirRel, pom, enclosing, 0)

		props := cloneStringMap(parentInh.props)
		for k, v := range pom.Properties.toMap() {
			props[k] = v
		}
		for _, prof := range pom.Profiles.Profile {
			for k, v := range prof.Properties.toMap() {
				if _, exists := props[k]; !exists {
					props[k] = v
				}
			}
		}
		for k, v := range cliProps {
			props[k] = v
		}
		if v := strings.TrimSpace(pom.Version); v != "" {
			props["project.version"] = v
		} else if v := strings.TrimSpace(pom.Parent.Version); v != "" {
			props["project.version"] = v
		}

		managedVer := parentInh.managedVersion
		if managedVer == "" && parentInh.managedRawVersion != "" {
			managedVer = resolveLombokMavenProp(parentInh.managedRawVersion, props, modAbsDir)
		}
		managedRawVer := parentInh.managedRawVersion
		localDetected := false
		localVer := ""

		noteMatch := func(rawVer string, isManagement bool) {
			resolved := resolveLombokMavenProp(rawVer, props, modAbsDir)
			if isManagement {
				if trimmedRaw := strings.TrimSpace(rawVer); trimmedRaw != "" && managedRawVer == "" {
					managedRawVer = trimmedRaw
				}
				if resolved != "" && (managedVer == "" || compareLombokVersion(resolved, managedVer) > 0) {
					managedVer = resolved
				}
			}
			localDetected = true
			if resolved != "" && (localVer == "" || compareLombokVersion(resolved, localVer) > 0) {
				localVer = resolved
			}
		}

		checkDeps := func(deps []mavenDependencyXML, isManagement bool) {
			for _, dep := range deps {
				g := resolveLombokMavenProp(dep.GroupID, props, modAbsDir)
				a := resolveLombokMavenProp(dep.ArtifactID, props, modAbsDir)
				if strings.EqualFold(g, lombokGroupID) && strings.EqualFold(a, lombokArtifactID) {
					noteMatch(dep.Version, isManagement)
				}
			}
		}

		checkBuild := func(b lombokMavenBuildXML) {
			for _, list := range [][]lombokMavenPluginXML{b.Plugins.Plugin, b.PluginManagement.Plugins.Plugin} {
				for _, pl := range list {
					ap := pl.Configuration.AnnotationProcessorPaths
					allPaths := make([]lombokMavenCoordXML, 0, len(ap.Path)+len(ap.AnnotationProcessorPath)+len(ap.Dependency))
					allPaths = append(allPaths, ap.Path...)
					allPaths = append(allPaths, ap.AnnotationProcessorPath...)
					allPaths = append(allPaths, ap.Dependency...)
					for _, item := range allPaths {
						g := resolveLombokMavenProp(item.GroupID, props, modAbsDir)
						a := resolveLombokMavenProp(item.ArtifactID, props, modAbsDir)
						if strings.EqualFold(g, lombokGroupID) && strings.EqualFold(a, lombokArtifactID) {
							noteMatch(item.Version, false)
						}
					}
				}
			}
		}

		checkDeps(pom.DependencyManagement.Dependencies.Dependency, true)
		checkDeps(pom.Dependencies.Dependency, false)
		checkBuild(pom.Build)
		for _, prof := range pom.Profiles.Profile {
			checkDeps(prof.DependencyManagement.Dependencies.Dependency, true)
			checkDeps(prof.Dependencies.Dependency, false)
			checkBuild(prof.Build)
		}

		if localDetected {
			if localVer == "" {
				localVer = managedVer
			}
			record(true, localVer, pomRel)
		} else if parentInh.detected {
			record(true, parentInh.managedVersion, parentInh.detectedSource)
		}

		childInh := mavenLombokInherited{
			props:             props,
			managedVersion:    managedVer,
			managedRawVersion: managedRawVer,
			detected:          parentInh.detected || localDetected,
			detectedSource:    parentInh.detectedSource,
		}
		if childInh.detectedSource == "" && localDetected {
			childInh.detectedSource = pomRel
		}

		var modNames []string
		modNames = append(modNames, pom.Modules.Module...)
		for _, prof := range pom.Profiles.Profile {
			modNames = append(modNames, prof.Modules.Module...)
		}
		for _, mod := range modNames {
			mod = strings.TrimSpace(interpolateMavenProps(mod, props, modAbsDir))
			if mod == "" || strings.Contains(mod, "${") || strings.ContainsRune(mod, 0) {
				continue
			}
			joined := mod
			if pomDirRel != "" {
				joined = filepath.Join(filepath.FromSlash(pomDirRel), filepath.FromSlash(mod))
			}
			clean := filepath.Clean(joined)
			if !filepath.IsLocal(clean) {
				continue
			}
			subPOM := filepath.ToSlash(filepath.Join(clean, "pom.xml"))
			inspectPOM(subPOM, childInh, depth+1)
		}
	}

	inspectPOM("pom.xml", mavenLombokInherited{props: map[string]string{}}, 0)
	return best
}

func resolveLombokParentChain(ctx context.Context, root, repoRoot *os.Root, projectDir, curRelDir string, pom lombokMavenPOMXML, enclosing mavenLombokInherited, depth int) mavenLombokInherited {
	if depth >= 3 || ctx.Err() != nil {
		return enclosing
	}
	if pom.Parent.ArtifactID == "" && pom.Parent.GroupID == "" && pom.Parent.RelativePath == nil {
		return enclosing
	}

	var parentData []byte
	var parentDirRel string
	var parentSource string
	inProject := false

	// 1. Bounded <relativePath> inside project root (ONLY when root != nil, i.e.,
	//    still resolving project-local POMs, never for local-repo parent POMs).
	var relSpec string
	if pom.Parent.RelativePath == nil {
		if curRelDir != "" && curRelDir != "." {
			relSpec = "../pom.xml"
		}
	} else {
		relSpec = strings.TrimSpace(*pom.Parent.RelativePath)
	}
	if root != nil && relSpec != "" && !strings.Contains(relSpec, "${") && !strings.ContainsRune(relSpec, 0) {
		baseDir := curRelDir
		if baseDir == "" {
			baseDir = "."
		}
		joined := filepath.Clean(filepath.Join(filepath.FromSlash(baseDir), filepath.FromSlash(strings.ReplaceAll(relSpec, `\`, "/"))))
		if filepath.IsLocal(joined) {
			cand := filepath.ToSlash(joined)
			if rootDirExists(root, cand) {
				cand = filepath.ToSlash(filepath.Join(joined, "pom.xml"))
			}
			if data, err := readBoundedRootFile(root, cand); err == nil {
				parentData = data
				parentSource = cand
				parentDirRel = filepath.ToSlash(filepath.Dir(filepath.FromSlash(cand)))
				if parentDirRel == "." {
					parentDirRel = ""
				}
				inProject = true
			}
		}
	}

	// 2. Fallback to local Maven repo parent POM (e.g. spring-boot-starter-parent BOM).
	if len(parentData) == 0 && repoRoot != nil {
		g := strings.TrimSpace(pom.Parent.GroupID)
		a := strings.TrimSpace(pom.Parent.ArtifactID)
		v := strings.TrimSpace(pom.Parent.Version)
		if relPath, ok := mavenParentRepoRelPath(g, a, v); ok {
			if data, err := readBoundedRootFile(repoRoot, relPath); err == nil {
				parentData = data
				parentSource = "parent:" + g + ":" + a
			}
		}
	}

	if len(parentData) == 0 {
		return enclosing
	}
	parentPOM, err := parseLombokMavenPOM(parentData)
	if err != nil {
		return enclosing
	}

	var grandParent mavenLombokInherited
	if inProject {
		grandParent = resolveLombokParentChain(ctx, root, repoRoot, projectDir, parentDirRel, parentPOM, enclosing, depth+1)
	} else {
		grandParent = resolveLombokParentChain(ctx, nil, repoRoot, projectDir, "", parentPOM, enclosing, depth+1)
	}

	props := cloneStringMap(grandParent.props)
	for k, v := range parentPOM.Properties.toMap() {
		props[k] = v
	}
	managedVer := grandParent.managedVersion
	managedRawVer := grandParent.managedRawVersion
	if managedVer == "" && managedRawVer != "" {
		managedVer = resolveLombokMavenProp(managedRawVer, props, projectDir)
	}
	for _, dep := range parentPOM.DependencyManagement.Dependencies.Dependency {
		g := resolveLombokMavenProp(dep.GroupID, props, projectDir)
		a := resolveLombokMavenProp(dep.ArtifactID, props, projectDir)
		if strings.EqualFold(g, lombokGroupID) && strings.EqualFold(a, lombokArtifactID) {
			if rawV := strings.TrimSpace(dep.Version); rawV != "" {
				managedRawVer = rawV
			}
			if resolved := resolveLombokMavenProp(dep.Version, props, projectDir); resolved != "" {
				managedVer = resolved
			}
		}
	}
	detected := grandParent.detected
	detectedSource := grandParent.detectedSource
	if inProject {
		for _, dep := range parentPOM.Dependencies.Dependency {
			g := resolveLombokMavenProp(dep.GroupID, props, projectDir)
			a := resolveLombokMavenProp(dep.ArtifactID, props, projectDir)
			if strings.EqualFold(g, lombokGroupID) && strings.EqualFold(a, lombokArtifactID) {
				detected = true
				if detectedSource == "" {
					detectedSource = parentSource
				}
				if resolved := resolveLombokMavenProp(dep.Version, props, projectDir); resolved != "" && managedVer == "" {
					managedVer = resolved
				}
			}
		}
	}

	return mavenLombokInherited{
		props:             props,
		managedVersion:    managedVer,
		managedRawVersion: managedRawVer,
		detected:          detected,
		detectedSource:    detectedSource,
	}
}

func resolveLombokMavenProp(raw string, props map[string]string, baseDir string) string {
	val := strings.TrimSpace(raw)
	for range 8 {
		next := strings.TrimSpace(interpolateMavenProps(val, props, baseDir))
		if next == val {
			break
		}
		val = next
	}
	return cleanResolvedLombokVersion(val)
}

func cleanResolvedLombokVersion(ver string) string {
	ver = strings.TrimSpace(ver)
	if ver == "" || strings.Contains(ver, "${") || strings.Contains(ver, "$") || strings.ContainsAny(ver, " \t\r\n/\\:") {
		return ""
	}
	return ver
}

// --- Gradle Lombok detection ---

var (
	gradleLombokCoordRe    = regexp.MustCompile(`["']org\.projectlombok:lombok(?::([^"'\s]+))?["']`)
	gradleLombokMapRe      = regexp.MustCompile(`group\s*[:=]\s*["']org\.projectlombok["']\s*,\s*name\s*[:=]\s*["']lombok["'](?:\s*,\s*version\s*[:=]\s*["']([^"'\s]+)["'])?`)
	gradleFreefairPluginRe = regexp.MustCompile(`(?:id\s*\(?\s*["']io\.freefair\.lombok["']\s*\)?|apply\s+plugin\s*:\s*["']io\.freefair\.lombok["'])`)
	gradleVarAssignRe      = regexp.MustCompile(`(?m)^\s*(?:(?:val|var|def)\s+|ext\.)?([A-Za-z_][A-Za-z0-9_]*)\s*=\s*["']([^"'\r\n]+)["']`)
	gradleExtraAssignRe    = regexp.MustCompile(`extra\s*\[\s*["']([A-Za-z_][A-Za-z0-9_.-]*)["']\s*\]\s*=\s*["']([^"'\r\n]+)["']`)
	gradleVarInterpRe      = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_.-]*)\}|\$([A-Za-z_][A-Za-z0-9_]*)`)
	tomlKeyValueRe         = regexp.MustCompile(`^([A-Za-z0-9_.-]+)\s*=\s*(.+)$`)
	tomlQuotedStringRe     = regexp.MustCompile(`^["']([^"']+)["']$`)
	tomlFieldRe            = regexp.MustCompile(`([A-Za-z0-9_.-]+)\s*=\s*["']([^"']+)["']`)
)

func hasGradleFilesInRoot(root *os.Root) bool {
	for _, name := range []string{
		"build.gradle", "build.gradle.kts",
		"settings.gradle", "settings.gradle.kts",
		"gradle/libs.versions.toml",
	} {
		if rootFileExists(root, name) {
			return true
		}
	}
	return len(listGradleVersionCatalogs(root)) > 0
}

func listGradleVersionCatalogs(root *os.Root) []string {
	if root == nil {
		return nil
	}
	dir, err := root.Open("gradle")
	if err != nil {
		return nil
	}
	entries, readErr := dir.ReadDir(maxLombokVersionCatalogs)
	_ = dir.Close()
	if readErr != nil {
		return nil
	}
	var catalogs []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(strings.ToLower(name), ".versions.toml") {
			rel := "gradle/" + name
			if rootFileExists(root, rel) {
				catalogs = append(catalogs, rel)
			}
		}
	}
	slices.SortFunc(catalogs, func(a, b string) int {
		if a == "gradle/libs.versions.toml" && b != a {
			return -1
		}
		if b == "gradle/libs.versions.toml" && a != b {
			return 1
		}
		return strings.Compare(a, b)
	})
	return catalogs
}

func detectGradleLombok(ctx context.Context, root *os.Root) LombokDetection {
	if ctx.Err() != nil {
		return LombokDetection{}
	}
	var best LombokDetection
	record := func(ver, source string) {
		ver = cleanResolvedLombokVersion(ver)
		if !best.Detected {
			best = LombokDetection{Detected: true, Version: ver, Source: source}
			return
		}
		if best.Version == "" && ver != "" {
			best = LombokDetection{Detected: true, Version: ver, Source: source}
			return
		}
		if best.Version != "" && ver != "" && compareLombokVersion(ver, best.Version) > 0 {
			best = LombokDetection{Detected: true, Version: ver, Source: source}
		}
	}

	// Collect properties from root gradle.properties.
	rootVars := parseGradlePropertiesMap(root, "gradle.properties")

	// 1. Check all bounded gradle/*.versions.toml version catalogs (libs.versions.toml first).
	for _, catRel := range listGradleVersionCatalogs(root) {
		if ctx.Err() != nil {
			return best
		}
		if data, err := readBoundedRootFile(root, catRel); err == nil {
			if detected, ver := parseGradleVersionCatalogLombok(string(data)); detected {
				record(ver, catRel)
			}
		}
	}

	// 2. Collect root + subproject dirs from settings.gradle(.kts), bounded by maxLombokModulesVisited.
	dirs := []string{""}
	seenDirs := map[string]bool{"": true}
	for _, settingsName := range []string{"settings.gradle.kts", "settings.gradle"} {
		data, err := readBoundedRootFile(root, settingsName)
		if err != nil {
			continue
		}
		text := stripGradleComments(string(data))
		for _, lineMatch := range gradleIncludePattern.FindAllStringSubmatch(text, -1) {
			if ctx.Err() != nil || len(dirs) >= maxLombokModulesVisited {
				break
			}
			for _, lit := range gradleStringLiteral.FindAllStringSubmatch(lineMatch[1], -1) {
				if len(dirs) >= maxLombokModulesVisited {
					break
				}
				raw := strings.TrimPrefix(strings.TrimSpace(lit[1]), ":")
				if raw == "" {
					continue
				}
				rel := filepath.ToSlash(filepath.Clean(strings.ReplaceAll(raw, ":", "/")))
				if filepath.IsLocal(rel) && !seenDirs[rel] {
					seenDirs[rel] = true
					dirs = append(dirs, rel)
				}
			}
		}
		break
	}

	// 3. Inspect build.gradle / build.gradle.kts in root and each subproject.
	for _, dir := range dirs {
		if ctx.Err() != nil {
			return best
		}
		vars := cloneStringMap(rootVars)
		if dir != "" {
			for k, v := range parseGradlePropertiesMap(root, dir+"/gradle.properties") {
				vars[k] = v
			}
		}
		for _, buildName := range []string{"build.gradle.kts", "build.gradle"} {
			rel := buildName
			if dir != "" {
				rel = dir + "/" + buildName
			}
			data, err := readBoundedRootFile(root, rel)
			if err != nil {
				continue
			}
			cleaned := stripGradleComments(string(data))
			localVars := cloneStringMap(vars)
			for _, m := range gradleVarAssignRe.FindAllStringSubmatch(cleaned, -1) {
				localVars[m[1]] = m[2]
			}
			for _, m := range gradleExtraAssignRe.FindAllStringSubmatch(cleaned, -1) {
				localVars[m[1]] = m[2]
			}

			for _, m := range gradleLombokCoordRe.FindAllStringSubmatch(cleaned, -1) {
				ver := interpolateGradleVars(m[1], localVars)
				record(ver, rel)
			}
			for _, m := range gradleLombokMapRe.FindAllStringSubmatch(cleaned, -1) {
				ver := interpolateGradleVars(m[1], localVars)
				record(ver, rel)
			}
			if gradleFreefairPluginRe.MatchString(cleaned) {
				record("", rel)
			}
		}
	}

	return best
}

func parseGradlePropertiesMap(root *os.Root, rel string) map[string]string {
	out := make(map[string]string)
	data, err := readBoundedRootFile(root, rel)
	if err != nil {
		return out
	}
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			k, v, ok = strings.Cut(line, ":")
		}
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		if key != "" {
			out[key] = strings.TrimSpace(v)
		}
	}
	return out
}

func interpolateGradleVars(raw string, vars map[string]string) string {
	val := strings.TrimSpace(raw)
	if val == "" {
		return ""
	}
	for range 4 {
		next := gradleVarInterpRe.ReplaceAllStringFunc(val, func(tok string) string {
			m := gradleVarInterpRe.FindStringSubmatch(tok)
			key := m[1]
			if key == "" {
				key = m[2]
			}
			if rep, ok := vars[key]; ok {
				return rep
			}
			return tok
		})
		if next == val {
			break
		}
		val = next
	}
	return cleanResolvedLombokVersion(val)
}

func parseGradleVersionCatalogLombok(content string) (detected bool, version string) {
	versions := make(map[string]string)
	var libraryLines []string
	var pluginLines []string

	section := ""
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(stripTOMLLineComment(strings.TrimSuffix(rawLine, "\r")))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		switch section {
		case "versions":
			if m := tomlKeyValueRe.FindStringSubmatch(line); len(m) == 3 {
				key := strings.TrimSpace(m[1])
				val := strings.TrimSpace(m[2])
				if q := tomlQuotedStringRe.FindStringSubmatch(val); len(q) == 2 {
					versions[key] = q[1]
				} else if strings.HasPrefix(val, "{") {
					fields := parseTOMLInlineTable(val)
					for _, fk := range []string{"strictly", "require", "prefer"} {
						if fv := fields[fk]; fv != "" {
							versions[key] = fv
							break
						}
					}
				}
			}
		case "libraries":
			libraryLines = append(libraryLines, line)
		case "plugins":
			pluginLines = append(pluginLines, line)
		}
	}

	for _, line := range libraryLines {
		m := tomlKeyValueRe.FindStringSubmatch(line)
		if len(m) != 3 {
			continue
		}
		rhs := strings.TrimSpace(m[2])
		if q := tomlQuotedStringRe.FindStringSubmatch(rhs); len(q) == 2 {
			parts := strings.Split(q[1], ":")
			if len(parts) >= 2 && strings.EqualFold(parts[0], lombokGroupID) && strings.EqualFold(parts[1], lombokArtifactID) {
				detected = true
				if len(parts) >= 3 {
					if v := cleanResolvedLombokVersion(parts[2]); v != "" {
						version = v
					}
				}
			}
			continue
		}
		if strings.HasPrefix(rhs, "{") {
			fields := parseTOMLInlineTable(rhs)
			isLombok := false
			if mod := fields["module"]; mod != "" {
				parts := strings.Split(mod, ":")
				if len(parts) >= 2 && strings.EqualFold(parts[0], lombokGroupID) && strings.EqualFold(parts[1], lombokArtifactID) {
					isLombok = true
					if len(parts) >= 3 && version == "" {
						version = cleanResolvedLombokVersion(parts[2])
					}
				}
			} else if strings.EqualFold(fields["group"], lombokGroupID) && strings.EqualFold(fields["name"], lombokArtifactID) {
				isLombok = true
			}
			if isLombok {
				detected = true
				if ref := fields["version.ref"]; ref != "" {
					if v := cleanResolvedLombokVersion(versions[ref]); v != "" {
						version = v
					}
				} else if v := cleanResolvedLombokVersion(fields["version"]); v != "" {
					version = v
				}
			}
		}
	}

	if !detected {
		for _, line := range pluginLines {
			m := tomlKeyValueRe.FindStringSubmatch(line)
			if len(m) != 3 {
				continue
			}
			rhs := strings.TrimSpace(m[2])
			if strings.Contains(rhs, "io.freefair.lombok") {
				detected = true
				break
			}
		}
	}

	return detected, version
}

func stripTOMLLineComment(line string) string {
	inSingle, inDouble := false, false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\\':
			if inDouble && i+1 < len(line) {
				i++
			}
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble {
				return line[:i]
			}
		}
	}
	return line
}

func parseTOMLInlineTable(raw string) map[string]string {
	out := make(map[string]string)
	for _, m := range tomlFieldRe.FindAllStringSubmatch(raw, -1) {
		out[strings.TrimSpace(m[1])] = strings.TrimSpace(m[2])
	}
	return out
}

func detectClasspathLombok(root *os.Root) LombokDetection {
	var best LombokDetection
	for _, dir := range []string{"libs", "lib"} {
		f, err := root.Open(dir)
		if err != nil {
			continue
		}
		entries, readErr := f.ReadDir(256)
		_ = f.Close()
		if readErr != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			lower := strings.ToLower(name)
			if !strings.HasSuffix(lower, ".jar") {
				continue
			}
			if lower == "lombok.jar" || strings.HasPrefix(lower, "lombok-") {
				ver := extractLombokJARVersion(name)
				if !best.Detected || (ver != "" && (best.Version == "" || compareLombokVersion(ver, best.Version) > 0)) {
					best = LombokDetection{
						Detected: true,
						Version:  ver,
						Source:   "classpath",
					}
				}
			}
		}
	}
	return best
}

// --- Local Maven & Gradle cache JAR scanners ---

type lombokJAREntry struct {
	version string
	path    string
}

func findExactMavenLombokJAR(m2Repo, version, managedToolsDir, projectDir string) string {
	if m2Repo == "" || !validMavenCoordSegment(version) {
		return ""
	}
	cand := filepath.Join(m2Repo, "org", "projectlombok", "lombok", version, "lombok-"+version+".jar")
	if err := ValidateLombokAgentJARForProject(cand, m2Repo, managedToolsDir, projectDir); err == nil {
		return filepath.Clean(cand)
	}
	return ""
}

func findExactGradleLombokJAR(gradleHome, version, managedToolsDir, projectDir string) string {
	if gradleHome == "" || !validMavenCoordSegment(version) {
		return ""
	}
	verDir := filepath.Join(gradleHome, "caches", "modules-2", "files-2.1", lombokGroupID, lombokArtifactID, version)
	hashes, err := os.ReadDir(verDir)
	if err != nil {
		return ""
	}
	jarName := "lombok-" + version + ".jar"
	for _, h := range hashes {
		if !h.IsDir() {
			continue
		}
		cand := filepath.Join(verDir, h.Name(), jarName)
		if err := ValidateLombokAgentJARForProject(cand, gradleHome, managedToolsDir, projectDir); err == nil {
			return filepath.Clean(cand)
		}
	}
	return ""
}

func scanMavenLombokJARs(m2Repo string) []lombokJAREntry {
	base := filepath.Join(m2Repo, "org", "projectlombok", "lombok")
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	var out []lombokJAREntry
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		ver := e.Name()
		if !validMavenCoordSegment(ver) {
			continue
		}
		cand := filepath.Join(base, ver, "lombok-"+ver+".jar")
		if _, statErr := os.Lstat(cand); statErr == nil {
			out = append(out, lombokJAREntry{version: ver, path: filepath.Clean(cand)})
		}
	}
	return out
}

func scanGradleLombokJARs(gradleHome string) []lombokJAREntry {
	base := filepath.Join(gradleHome, "caches", "modules-2", "files-2.1", lombokGroupID, lombokArtifactID)
	versions, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	var out []lombokJAREntry
	for _, v := range versions {
		if !v.IsDir() {
			continue
		}
		ver := v.Name()
		if !validMavenCoordSegment(ver) {
			continue
		}
		verDir := filepath.Join(base, ver)
		hashes, readErr := os.ReadDir(verDir)
		if readErr != nil {
			continue
		}
		jarName := "lombok-" + ver + ".jar"
		for _, h := range hashes {
			if !h.IsDir() {
				continue
			}
			cand := filepath.Join(verDir, h.Name(), jarName)
			if _, statErr := os.Lstat(cand); statErr == nil {
				out = append(out, lombokJAREntry{version: ver, path: filepath.Clean(cand)})
			}
		}
	}
	return out
}

func extractLombokJARVersion(path string) string {
	base := filepath.Base(strings.ReplaceAll(strings.TrimSpace(path), "\\", "/"))
	lower := strings.ToLower(base)
	if !strings.HasPrefix(lower, "lombok-") || !strings.HasSuffix(lower, ".jar") {
		return ""
	}
	ver := base[len("lombok-") : len(base)-len(".jar")]
	return cleanResolvedLombokVersion(ver)
}

// compareLombokVersion compares two Lombok version strings in semver order
// (e.g. "1.18.34" > "1.18.30" > "1.18.8", and stable > prerelease/SNAPSHOT).
func compareLombokVersion(a, b string) int {
	aCore, aPre, aHasPre := strings.Cut(strings.TrimPrefix(strings.TrimSpace(a), "v"), "-")
	bCore, bPre, bHasPre := strings.Cut(strings.TrimPrefix(strings.TrimSpace(b), "v"), "-")

	aParts := strings.Split(aCore, ".")
	bParts := strings.Split(bCore, ".")
	n := max(len(aParts), len(bParts))
	for i := range n {
		var ap, bp string
		if i < len(aParts) {
			ap = aParts[i]
		}
		if i < len(bParts) {
			bp = bParts[i]
		}
		ai, aErr := strconv.Atoi(ap)
		bi, bErr := strconv.Atoi(bp)
		switch {
		case aErr == nil && bErr == nil:
			if ai != bi {
				if ai < bi {
					return -1
				}
				return 1
			}
		case ap != bp:
			return strings.Compare(ap, bp)
		}
	}
	if aHasPre != bHasPre {
		if aHasPre {
			return -1
		}
		return 1
	}
	return strings.Compare(aPre, bPre)
}
