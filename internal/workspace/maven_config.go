package workspace

import (
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// MavenConfigFile represents options parsed from .mvn/maven.config.
type MavenConfigFile struct {
	RawArgs          []string
	ActiveProfiles   []string
	InactiveProfiles []string
	Properties       map[string]string
	UserSettings     string
	Toolchains       string
	Threads          string
	UpdateSnapshots  bool
}

// MavenProfile describes a Maven <profile> declared in pom.xml and its activation status.
type MavenProfile struct {
	ID               string
	Active           bool
	ActiveByDefault  bool
	ActivationReason string
	Properties       map[string]string
	Dependencies     []JavaDependency
	Modules          []string
	rawBuild         mavenRawBuild
}

// MavenProfileActivationContext supplies host, project, JDK, property, and CLI inputs
// for evaluating Maven profile activation rules.
type MavenProfileActivationContext struct {
	ProjectDir       string
	JDKVersion       string
	OSName           string
	OSFamily         string
	OSArch           string
	OSVersion        string
	Properties       map[string]string
	ExplicitProfiles []string
}

// DefaultMavenProfileActivationContext builds a context populated from the current host and projectDir.
func DefaultMavenProfileActivationContext(projectDir, jdkVersion string, explicitProfiles string) MavenProfileActivationContext {
	osName, osFamily := currentMavenOS()
	ctx := MavenProfileActivationContext{
		ProjectDir: projectDir,
		JDKVersion: strings.TrimSpace(jdkVersion),
		OSName:     osName,
		OSFamily:   osFamily,
		OSArch:     runtime.GOARCH,
		Properties: make(map[string]string),
	}
	for _, entry := range strings.Split(explicitProfiles, ",") {
		entry = strings.TrimSpace(entry)
		if entry != "" {
			ctx.ExplicitProfiles = append(ctx.ExplicitProfiles, entry)
		}
	}
	return ctx
}

func currentMavenOS() (name, family string) {
	switch runtime.GOOS {
	case "darwin":
		return "mac os x", "mac"
	case "windows":
		return "windows", "windows"
	case "linux":
		return "linux", "unix"
	default:
		return runtime.GOOS, "unix"
	}
}

// ParseMavenConfig parses the contents of a .mvn/maven.config file into structured Maven options.
// Supports both Maven 3 (single-line / multi-line whitespace-delimited) and Maven 3.9+/4 (one option per line) formats.
func ParseMavenConfig(text string) MavenConfigFile {
	cfg := MavenConfigFile{
		Properties: make(map[string]string),
	}
	tokens := tokenizeMavenConfig(text)
	cfg.RawArgs = tokens
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		switch {
		case tok == "-U" || tok == "--update-snapshots":
			cfg.UpdateSnapshots = true
		case tok == "-P" || tok == "--activate-profiles":
			if i+1 < len(tokens) {
				i++
				addMavenProfileTokens(&cfg, tokens[i])
			}
		case strings.HasPrefix(tok, "-P") && len(tok) > 2:
			addMavenProfileTokens(&cfg, strings.TrimPrefix(tok[2:], "="))
		case strings.HasPrefix(tok, "--activate-profiles="):
			addMavenProfileTokens(&cfg, strings.TrimPrefix(tok, "--activate-profiles="))
		case strings.HasPrefix(tok, "-D") && len(tok) > 2:
			kv := tok[2:]
			if k, v, ok := strings.Cut(kv, "="); ok {
				cfg.Properties[strings.TrimSpace(k)] = v
			} else {
				cfg.Properties[strings.TrimSpace(kv)] = "true"
			}
		case tok == "-s" || tok == "--settings":
			if i+1 < len(tokens) {
				i++
				cfg.UserSettings = tokens[i]
			}
		case strings.HasPrefix(tok, "--settings="):
			cfg.UserSettings = strings.TrimPrefix(tok, "--settings=")
		case tok == "-t" || tok == "--toolchains":
			if i+1 < len(tokens) {
				i++
				cfg.Toolchains = tokens[i]
			}
		case strings.HasPrefix(tok, "--toolchains="):
			cfg.Toolchains = strings.TrimPrefix(tok, "--toolchains=")
		case tok == "-T" || tok == "--threads":
			if i+1 < len(tokens) {
				i++
				cfg.Threads = tokens[i]
			}
		case strings.HasPrefix(tok, "-T") && len(tok) > 2:
			cfg.Threads = strings.TrimPrefix(tok[2:], "=")
		case strings.HasPrefix(tok, "--threads="):
			cfg.Threads = strings.TrimPrefix(tok, "--threads=")
		}
	}
	return cfg
}

func addMavenProfileTokens(cfg *MavenConfigFile, spec string) {
	for _, raw := range strings.Split(spec, ",") {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if strings.HasPrefix(p, "!") || strings.HasPrefix(p, "-") {
			id := strings.TrimSpace(p[1:])
			if id != "" && !slices.Contains(cfg.InactiveProfiles, id) {
				cfg.InactiveProfiles = append(cfg.InactiveProfiles, id)
			}
		} else {
			id := strings.TrimPrefix(p, "+")
			if id != "" && !slices.Contains(cfg.ActiveProfiles, id) {
				cfg.ActiveProfiles = append(cfg.ActiveProfiles, id)
			}
		}
	}
}

func tokenizeMavenConfig(text string) []string {
	var tokens []string
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var cur strings.Builder
		inSingle, inDouble := false, false
		flush := func() {
			if cur.Len() > 0 {
				tokens = append(tokens, cur.String())
				cur.Reset()
			}
		}
		for i := 0; i < len(line); i++ {
			ch := line[i]
			switch {
			case inSingle:
				if ch == '\'' {
					inSingle = false
				} else {
					cur.WriteByte(ch)
				}
			case inDouble:
				if ch == '"' {
					inDouble = false
				} else if ch == '\\' && i+1 < len(line) {
					i++
					cur.WriteByte(line[i])
				} else {
					cur.WriteByte(ch)
				}
			case ch == '\'':
				inSingle = true
			case ch == '"':
				inDouble = true
			case ch == ' ' || ch == '\t':
				flush()
			default:
				cur.WriteByte(ch)
			}
		}
		flush()
	}
	return tokens
}

const (
	maxMavenConfigBytes   = 1 << 20 // 1 MiB safety cap for .mvn/maven.config
	maxMavenSettingsBytes = 2 << 20 // 2 MiB safety cap for settings.xml
)

func readBoundedMavenFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, os.ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, os.ErrInvalid
	}
	return data, nil
}

// ReadMavenConfig reads and parses .mvn/maven.config from projectDir if present.
// Reading is confined within projectDir via os.OpenRoot and capped in size so
// symlinks escaping projectDir or oversized files are rejected safely.
func ReadMavenConfig(projectDir string) (MavenConfigFile, bool) {
	projectDir = strings.TrimSpace(projectDir)
	if projectDir == "" {
		return MavenConfigFile{Properties: map[string]string{}}, false
	}
	root, err := os.OpenRoot(projectDir)
	if err != nil {
		return MavenConfigFile{Properties: map[string]string{}}, false
	}
	defer root.Close()
	f, err := root.Open(".mvn/maven.config")
	if err != nil {
		return MavenConfigFile{Properties: map[string]string{}}, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxMavenConfigBytes {
		return MavenConfigFile{Properties: map[string]string{}}, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxMavenConfigBytes+1))
	if err != nil || int64(len(data)) > maxMavenConfigBytes {
		return MavenConfigFile{Properties: map[string]string{}}, false
	}
	return ParseMavenConfig(string(data)), true
}

// ParseMavenSettingsLocalRepository extracts <localRepository> from a Maven settings.xml file.
func ParseMavenSettingsLocalRepository(settingsPath string) string {
	settingsPath = strings.TrimSpace(settingsPath)
	if settingsPath == "" {
		return ""
	}
	data, err := readBoundedMavenFile(settingsPath, maxMavenSettingsBytes)
	if err != nil {
		return ""
	}
	var doc struct {
		LocalRepository string `xml:"localRepository"`
	}
	if xml.Unmarshal(data, &doc) != nil {
		return ""
	}
	return strings.TrimSpace(doc.LocalRepository)
}

// ResolveTrustedUserMavenLocalRepository resolves the Maven local repository
// path strictly from user/IDE-level configuration ONLY, completely ignoring
// repository-controlled `.mvn/maven.config` overrides and rejecting relative
// paths. Used for security-sensitive operations such as JDT.LS `-javaagent`
// resolution so a repository cannot hijack the trusted repository root.
func ResolveTrustedUserMavenLocalRepository(settings MavenExecutionSettings) (path string, source string) {
	expandAbsOnly := func(raw string) string {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.ContainsRune(raw, 0) {
			return ""
		}
		if raw == "~" || strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, "~\\") {
			home, err := os.UserHomeDir()
			if err != nil || strings.TrimSpace(home) == "" {
				return ""
			}
			raw = filepath.Join(home, strings.TrimLeft(raw[1:], "/\\"))
		}
		if !filepath.IsAbs(raw) {
			return ""
		}
		return filepath.Clean(raw)
	}

	if explicit := expandAbsOnly(settings.LocalRepository); explicit != "" {
		return explicit, "Maven settings"
	}

	userSettingsPath := expandAbsOnly(settings.UserSettings)
	if userSettingsPath == "" {
		if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
			userSettingsPath = filepath.Join(home, ".m2", "settings.xml")
		}
	}
	if userSettingsPath != "" {
		if repo := expandAbsOnly(ParseMavenSettingsLocalRepository(userSettingsPath)); repo != "" {
			return repo, filepath.Base(userSettingsPath)
		}
	}

	mavenHome := expandAbsOnly(settings.Home)
	if mavenHome == "" {
		for _, candidate := range collectEnvValues("MAVEN_HOME", nil, os.Environ(), LoginShellEnv()) {
			if c := expandAbsOnly(candidate); c != "" && dirExists(c) {
				mavenHome = c
				break
			}
		}
	}
	if mavenHome == "" {
		for _, candidate := range collectEnvValues("M2_HOME", nil, os.Environ(), LoginShellEnv()) {
			if c := expandAbsOnly(candidate); c != "" && dirExists(c) {
				mavenHome = c
				break
			}
		}
	}
	if mavenHome == "" {
		if resolved, err := ResolveMaven(MavenResolveOptions{}); err == nil && resolved.Home != "" {
			mavenHome = expandAbsOnly(resolved.Home)
		}
	}
	if mavenHome != "" {
		globalSettings := filepath.Join(mavenHome, "conf", "settings.xml")
		if repo := expandAbsOnly(ParseMavenSettingsLocalRepository(globalSettings)); repo != "" {
			return repo, "conf/settings.xml"
		}
	}

	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".m2", "repository"), "Default (~/.m2/repository)"
	}
	return "", ""
}

// ResolveEffectiveMavenLocalRepository resolves the effective Maven local repository path
// and a human-readable source description following Maven's precedence chain:
// 1. Explicit IDE LocalRepository setting
// 2. .mvn/maven.config (-Dmaven.repo.local=...)
// 3. Configured UserSettings settings.xml (or ~/.m2/settings.xml)
// 4. Global Maven Home conf/settings.xml (settings.Home or M2_HOME)
// 5. Default ~/.m2/repository
func ResolveEffectiveMavenLocalRepository(projectRoot string, settings MavenExecutionSettings) (path string, source string) {
	expand := func(raw string) string {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return ""
		}
		if raw == "~" || strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, "~\\") {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				raw = filepath.Join(home, strings.TrimLeft(raw[1:], "/\\"))
			}
		} else if !filepath.IsAbs(raw) && projectRoot != "" {
			raw = filepath.Join(projectRoot, raw)
		}
		return filepath.Clean(raw)
	}

	if explicit := expand(settings.LocalRepository); explicit != "" {
		return explicit, "Maven settings"
	}

	var configSettingsPath string
	if cfg, ok := ReadMavenConfig(projectRoot); ok {
		if repo := expand(cfg.Properties["maven.repo.local"]); repo != "" {
			return repo, ".mvn/maven.config"
		}
		configSettingsPath = expand(cfg.UserSettings)
	}

	userSettingsPath := expand(settings.UserSettings)
	if userSettingsPath == "" {
		userSettingsPath = configSettingsPath
	}
	if userSettingsPath == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			userSettingsPath = filepath.Join(home, ".m2", "settings.xml")
		}
	}
	if userSettingsPath != "" {
		if repo := expand(ParseMavenSettingsLocalRepository(userSettingsPath)); repo != "" {
			return repo, filepath.Base(userSettingsPath)
		}
	}

	mavenHome := expand(settings.Home)
	if mavenHome == "" {
		for _, candidate := range collectEnvValues("MAVEN_HOME", nil, os.Environ(), LoginShellEnv()) {
			if c := expand(candidate); c != "" && dirExists(c) {
				mavenHome = c
				break
			}
		}
	}
	if mavenHome == "" {
		for _, candidate := range collectEnvValues("M2_HOME", nil, os.Environ(), LoginShellEnv()) {
			if c := expand(candidate); c != "" && dirExists(c) {
				mavenHome = c
				break
			}
		}
	}
	if mavenHome == "" {
		if resolved, err := ResolveMaven(MavenResolveOptions{ProjectRoot: projectRoot}); err == nil && resolved.Home != "" {
			mavenHome = resolved.Home
		}
	}
	if mavenHome != "" {
		globalSettings := filepath.Join(mavenHome, "conf", "settings.xml")
		if repo := expand(ParseMavenSettingsLocalRepository(globalSettings)); repo != "" {
			return repo, "conf/settings.xml"
		}
	}

	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".m2", "repository"), "Default (~/.m2/repository)"
	}
	return "", ""
}

// --- XML structures for Maven POM properties & profiles ---

type mavenPropertyEntry struct {
	XMLName xml.Name
	Value   string `xml:",chardata"`
}

type mavenPropertiesXML struct {
	Entries []mavenPropertyEntry `xml:",any"`
}

func (p mavenPropertiesXML) toMap() map[string]string {
	out := make(map[string]string, len(p.Entries))
	for _, entry := range p.Entries {
		name := strings.TrimSpace(entry.XMLName.Local)
		if name != "" {
			out[name] = strings.TrimSpace(entry.Value)
		}
	}
	return out
}

type mavenProfileXML struct {
	ID         string `xml:"id"`
	Activation struct {
		ActiveByDefault bool   `xml:"activeByDefault"`
		JDK             string `xml:"jdk"`
		OS              struct {
			Name    string `xml:"name"`
			Family  string `xml:"family"`
			Arch    string `xml:"arch"`
			Version string `xml:"version"`
		} `xml:"os"`
		Property struct {
			Name  string `xml:"name"`
			Value string `xml:"value"`
		} `xml:"property"`
		File struct {
			Exists  string `xml:"exists"`
			Missing string `xml:"missing"`
		} `xml:"file"`
	} `xml:"activation"`
	Properties mavenPropertiesXML `xml:"properties"`
	Modules    struct {
		Module []string `xml:"module"`
	} `xml:"modules"`
	Build        mavenBuildXML `xml:"build"`
	Dependencies struct {
		Dependency []mavenDependencyXML `xml:"dependency"`
	} `xml:"dependencies"`
}

type mavenResourceXML struct {
	Directory string `xml:"directory"`
}

type mavenResourcesXML struct {
	Resource []mavenResourceXML `xml:"resource"`
}

type mavenTestResourcesXML struct {
	TestResource []mavenResourceXML `xml:"testResource"`
}

type mavenBuildXML struct {
	Directory           string                 `xml:"directory"`
	SourceDirectory     string                 `xml:"sourceDirectory"`
	TestSourceDirectory string                 `xml:"testSourceDirectory"`
	Resources           *mavenResourcesXML     `xml:"resources"`
	TestResources       *mavenTestResourcesXML `xml:"testResources"`
	Plugins             struct {
		Plugin []mavenPluginXML `xml:"plugin"`
	} `xml:"plugins"`
	PluginManagement struct {
		Plugins struct {
			Plugin []mavenPluginXML `xml:"plugin"`
		} `xml:"plugins"`
	} `xml:"pluginManagement"`
}

type mavenRawBuild struct {
	Directory           string
	SourceDirectory     string
	TestSourceDirectory string
	HasResources        bool
	Resources           []string
	HasTestResources    bool
	TestResources       []string
}

func (b mavenBuildXML) rawBuild() mavenRawBuild {
	raw := mavenRawBuild{
		Directory:           strings.TrimSpace(b.Directory),
		SourceDirectory:     strings.TrimSpace(b.SourceDirectory),
		TestSourceDirectory: strings.TrimSpace(b.TestSourceDirectory),
	}
	if b.Resources != nil {
		raw.HasResources = true
		for _, res := range b.Resources.Resource {
			if dir := strings.TrimSpace(res.Directory); dir != "" {
				raw.Resources = append(raw.Resources, dir)
			}
		}
	}
	if b.TestResources != nil {
		raw.HasTestResources = true
		for _, res := range b.TestResources.TestResource {
			if dir := strings.TrimSpace(res.Directory); dir != "" {
				raw.TestResources = append(raw.TestResources, dir)
			}
		}
	}
	return raw
}

func mergeMavenRawBuild(base, override mavenRawBuild) mavenRawBuild {
	out := mavenRawBuild{
		Directory:           base.Directory,
		SourceDirectory:     base.SourceDirectory,
		TestSourceDirectory: base.TestSourceDirectory,
		HasResources:        base.HasResources,
		Resources:           slices.Clone(base.Resources),
		HasTestResources:    base.HasTestResources,
		TestResources:       slices.Clone(base.TestResources),
	}
	if dir := strings.TrimSpace(override.Directory); dir != "" {
		out.Directory = dir
	}
	if dir := strings.TrimSpace(override.SourceDirectory); dir != "" {
		out.SourceDirectory = dir
	}
	if dir := strings.TrimSpace(override.TestSourceDirectory); dir != "" {
		out.TestSourceDirectory = dir
	}
	if override.HasResources {
		out.HasResources = true
		out.Resources = slices.Clone(override.Resources)
	}
	if override.HasTestResources {
		out.HasTestResources = true
		out.TestResources = slices.Clone(override.TestResources)
	}
	return out
}

func applyMavenProfileRawBuilds(base mavenRawBuild, overrides []mavenRawBuild) mavenRawBuild {
	out := mavenRawBuild{
		Directory:           base.Directory,
		SourceDirectory:     base.SourceDirectory,
		TestSourceDirectory: base.TestSourceDirectory,
		HasResources:        base.HasResources,
		Resources:           slices.Clone(base.Resources),
		HasTestResources:    base.HasTestResources,
		TestResources:       slices.Clone(base.TestResources),
	}
	var anyResources, anyTestResources bool
	var profResources, profTestResources []string
	for _, ov := range overrides {
		if dir := strings.TrimSpace(ov.Directory); dir != "" {
			out.Directory = dir
		}
		if dir := strings.TrimSpace(ov.SourceDirectory); dir != "" {
			out.SourceDirectory = dir
		}
		if dir := strings.TrimSpace(ov.TestSourceDirectory); dir != "" {
			out.TestSourceDirectory = dir
		}
		if ov.HasResources {
			anyResources = true
			for _, dir := range ov.Resources {
				if dir != "" && !slices.Contains(profResources, dir) {
					profResources = append(profResources, dir)
				}
			}
		}
		if ov.HasTestResources {
			anyTestResources = true
			for _, dir := range ov.TestResources {
				if dir != "" && !slices.Contains(profTestResources, dir) {
					profTestResources = append(profTestResources, dir)
				}
			}
		}
	}
	if anyResources {
		out.HasResources = true
		if base.HasResources && len(base.Resources) > 0 {
			merged := make([]string, 0, len(base.Resources)+len(profResources))
			for _, dir := range base.Resources {
				if dir != "" && !slices.Contains(merged, dir) {
					merged = append(merged, dir)
				}
			}
			for _, dir := range profResources {
				if dir != "" && !slices.Contains(merged, dir) {
					merged = append(merged, dir)
				}
			}
			out.Resources = merged
		} else {
			out.Resources = profResources
		}
	}
	if anyTestResources {
		out.HasTestResources = true
		if base.HasTestResources && len(base.TestResources) > 0 {
			merged := make([]string, 0, len(base.TestResources)+len(profTestResources))
			for _, dir := range base.TestResources {
				if dir != "" && !slices.Contains(merged, dir) {
					merged = append(merged, dir)
				}
			}
			for _, dir := range profTestResources {
				if dir != "" && !slices.Contains(merged, dir) {
					merged = append(merged, dir)
				}
			}
			out.TestResources = merged
		} else {
			out.TestResources = profTestResources
		}
	}
	return out
}

type mavenDependencyXML struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
	Classifier string `xml:"classifier"`
	Scope      string `xml:"scope"`
	Optional   string `xml:"optional"`
	SystemPath string `xml:"systemPath"`
}

func evaluateMavenProfiles(rawProfiles []mavenProfileXML, ctx MavenProfileActivationContext, baseProps map[string]string) []MavenProfile {
	if len(rawProfiles) == 0 {
		return nil
	}
	props := make(map[string]string, len(baseProps)+len(ctx.Properties))
	for k, v := range baseProps {
		props[k] = v
	}
	for k, v := range ctx.Properties {
		props[k] = v
	}
	explicitOn := make(map[string]bool)
	explicitOff := make(map[string]bool)
	for _, token := range ctx.ExplicitProfiles {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		if strings.HasPrefix(token, "!") || strings.HasPrefix(token, "-") {
			if id := strings.TrimSpace(token[1:]); id != "" {
				explicitOff[id] = true
				delete(explicitOn, id)
			}
		} else {
			if id := strings.TrimSpace(strings.TrimPrefix(token, "+")); id != "" {
				explicitOn[id] = true
				delete(explicitOff, id)
			}
		}
	}

	profiles := make([]MavenProfile, 0, len(rawProfiles))
	anyNonDefaultActive := false
	for _, rp := range rawProfiles {
		id := strings.TrimSpace(rp.ID)
		if id == "" {
			continue
		}
		profileProps := rp.Properties.toMap()
		var mods []string
		for _, m := range rp.Modules.Module {
			if m = strings.TrimSpace(m); m != "" {
				mods = append(mods, m)
			}
		}
		mergedForDeps := make(map[string]string, len(props)+len(profileProps))
		for k, v := range props {
			mergedForDeps[k] = v
		}
		for k, v := range profileProps {
			mergedForDeps[k] = v
		}
		deps := extractMavenDependencyList(rp.Dependencies.Dependency, mergedForDeps, ctx.ProjectDir)

		p := MavenProfile{
			ID:              id,
			ActiveByDefault: rp.Activation.ActiveByDefault,
			Properties:      profileProps,
			Dependencies:    deps,
			Modules:         mods,
			rawBuild:        rp.Build.rawBuild(),
		}

		if explicitOff[id] {
			p.Active = false
			p.ActivationReason = "Deactivated explicitly"
		} else if explicitOn[id] {
			p.Active = true
			p.ActivationReason = "Explicitly activated (-P)"
			anyNonDefaultActive = true
		} else if reason, ok := matchMavenProfileActivation(rp, ctx, props); ok {
			p.Active = true
			p.ActivationReason = reason
			anyNonDefaultActive = true
		}
		profiles = append(profiles, p)
	}

	// Maven rule: activeByDefault profiles activate only when no other profile is active.
	if !anyNonDefaultActive {
		for i := range profiles {
			if profiles[i].ActiveByDefault && !explicitOff[profiles[i].ID] {
				profiles[i].Active = true
				profiles[i].ActivationReason = "activeByDefault"
			}
		}
	}
	return profiles
}

func matchMavenProfileActivation(rp mavenProfileXML, ctx MavenProfileActivationContext, props map[string]string) (string, bool) {
	act := rp.Activation
	var reasons []string
	hasCondition := false

	// 1. Property activation
	if propName := strings.TrimSpace(act.Property.Name); propName != "" {
		hasCondition = true
		wantNegated := strings.HasPrefix(propName, "!")
		cleanName := strings.TrimPrefix(propName, "!")
		actual, exists := props[cleanName]
		wantVal := strings.TrimSpace(act.Property.Value)
		matched := false
		if wantNegated {
			matched = !exists
		} else if wantVal == "" {
			matched = exists
		} else if strings.HasPrefix(wantVal, "!") {
			matched = !exists || actual != strings.TrimPrefix(wantVal, "!")
		} else {
			matched = exists && actual == wantVal
		}
		if !matched {
			return "", false
		}
		reasons = append(reasons, "property "+propName)
	}

	// 2. File existence/missing activation
	if existsPath := strings.TrimSpace(act.File.Exists); existsPath != "" {
		hasCondition = true
		resolved := resolveMavenActivationPath(ctx.ProjectDir, interpolateMavenProps(existsPath, props, ctx.ProjectDir))
		if _, err := os.Stat(resolved); err != nil {
			return "", false
		}
		reasons = append(reasons, "file exists "+existsPath)
	}
	if missingPath := strings.TrimSpace(act.File.Missing); missingPath != "" {
		hasCondition = true
		resolved := resolveMavenActivationPath(ctx.ProjectDir, interpolateMavenProps(missingPath, props, ctx.ProjectDir))
		if _, err := os.Stat(resolved); err == nil {
			return "", false
		}
		reasons = append(reasons, "file missing "+missingPath)
	}

	// 3. JDK version activation
	if jdkSpec := strings.TrimSpace(act.JDK); jdkSpec != "" {
		hasCondition = true
		if !matchMavenJDKVersion(jdkSpec, ctx.JDKVersion) {
			return "", false
		}
		reasons = append(reasons, "jdk "+jdkSpec)
	}

	// 4. OS activation (name, family, arch, version)
	if strings.TrimSpace(act.OS.Name) != "" || strings.TrimSpace(act.OS.Family) != "" ||
		strings.TrimSpace(act.OS.Arch) != "" || strings.TrimSpace(act.OS.Version) != "" {
		hasCondition = true
		if !matchMavenOSField(act.OS.Name, ctx.OSName) ||
			!matchMavenOSFamily(act.OS.Family, ctx.OSFamily) ||
			!matchMavenOSField(act.OS.Arch, ctx.OSArch) ||
			!matchMavenOSField(act.OS.Version, ctx.OSVersion) {
			return "", false
		}
		reasons = append(reasons, "os")
	}

	if !hasCondition {
		return "", false
	}
	return "Matched " + strings.Join(reasons, ", "), true
}

func resolveMavenActivationPath(projectDir, target string) string {
	if filepath.IsAbs(target) || projectDir == "" {
		return filepath.Clean(target)
	}
	return filepath.Join(projectDir, filepath.FromSlash(target))
}

func matchMavenOSField(spec, actual string) bool {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return true
	}
	negated := strings.HasPrefix(spec, "!")
	if negated {
		spec = strings.TrimSpace(spec[1:])
	}
	eq := strings.EqualFold(spec, strings.TrimSpace(actual))
	if negated {
		return !eq
	}
	return eq
}

func matchMavenOSFamily(spec, actualFamily string) bool {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return true
	}
	negated := strings.HasPrefix(spec, "!")
	if negated {
		spec = strings.TrimSpace(spec[1:])
	}
	specLower := strings.ToLower(spec)
	actualLower := strings.ToLower(strings.TrimSpace(actualFamily))
	matched := specLower == actualLower ||
		(specLower == "unix" && actualLower == "mac") ||
		(specLower == "macos" && actualLower == "mac")
	if negated {
		return !matched
	}
	return matched
}

// matchMavenJDKVersion evaluates Maven's <jdk> profile activation spec:
// supports prefix matching ("17", "1.8"), negation ("!1.8"), and ranges ("[17,)", "[11,21)", "(1.8,17]").
func matchMavenJDKVersion(spec, actual string) bool {
	spec = strings.TrimSpace(spec)
	actual = strings.TrimSpace(actual)
	if spec == "" || actual == "" {
		return false
	}
	if strings.HasPrefix(spec, "!") {
		return !matchMavenJDKVersion(strings.TrimPrefix(spec, "!"), actual)
	}
	if (strings.HasPrefix(spec, "[") || strings.HasPrefix(spec, "(")) &&
		(strings.HasSuffix(spec, "]") || strings.HasSuffix(spec, ")")) {
		incMin := spec[0] == '['
		incMax := spec[len(spec)-1] == ']'
		inner := spec[1 : len(spec)-1]
		lowStr, highStr, hasComma := strings.Cut(inner, ",")
		if !hasComma {
			return compareMavenVersions(actual, strings.TrimSpace(lowStr)) == 0
		}
		lowStr = strings.TrimSpace(lowStr)
		highStr = strings.TrimSpace(highStr)
		if lowStr != "" {
			c := compareMavenVersions(actual, lowStr)
			if c < 0 || (c == 0 && !incMin) {
				return false
			}
		}
		if highStr != "" {
			c := compareMavenVersions(actual, highStr)
			if c > 0 || (c == 0 && !incMax) {
				return false
			}
		}
		return true
	}
	// Exact or prefix match (e.g. "21" matches "21.0.5", "1.8" matches "1.8.0_392").
	return actual == spec || strings.HasPrefix(actual, spec+".") || strings.HasPrefix(actual, spec+"_")
}

func compareMavenVersions(a, b string) int {
	pa := parseVersionSegments(a)
	pb := parseVersionSegments(b)
	n := max(len(pa), len(pb))
	for i := 0; i < n; i++ {
		var va, vb int
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va < vb {
			return -1
		}
		if va > vb {
			return 1
		}
	}
	return 0
}

func parseVersionSegments(v string) []int {
	v = strings.TrimSpace(v)
	// Strip qualifier after - or _
	if idx := strings.IndexAny(v, "-_"); idx >= 0 {
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			break
		}
		out = append(out, n)
	}
	// Normalize legacy 1.8 -> [8] when compared with 11/17/21? Keep numeric segments exact
	// unless one starts with "1." and the other is >= 9.
	if len(out) >= 2 && out[0] == 1 && out[1] >= 5 && out[1] <= 8 {
		return out[1:]
	}
	return out
}

const (
	maxMavenInterpolationDepth = 16
	maxMavenInterpolations     = 64
	maxMavenInterpolatedBytes  = 8192
)

func interpolateMavenProps(s string, props map[string]string, projectDir string) string {
	if !strings.Contains(s, "${") {
		return s
	}
	maxLen := max(maxMavenInterpolatedBytes, len(s)+1024)
	expansions := 0
	visiting := make(map[string]bool)
	var expand func(input string, depth int) string
	expand = func(input string, depth int) string {
		if depth >= maxMavenInterpolationDepth || !strings.Contains(input, "${") {
			return input
		}
		var b strings.Builder
		b.Grow(len(input))
		pos := 0
		for pos < len(input) {
			idx := strings.Index(input[pos:], "${")
			if idx < 0 {
				b.WriteString(input[pos:])
				break
			}
			b.WriteString(input[pos : pos+idx])
			closeIdx := strings.IndexByte(input[pos+idx+2:], '}')
			if closeIdx < 0 {
				b.WriteString(input[pos+idx:])
				break
			}
			token := input[pos+idx : pos+idx+2+closeIdx+1]
			key := strings.TrimSpace(input[pos+idx+2 : pos+idx+2+closeIdx])
			pos += idx + 2 + closeIdx + 1

			if key == "" || visiting[key] || expansions >= maxMavenInterpolations {
				b.WriteString(token)
				continue
			}
			val, ok := props[key]
			if !ok && (key == "project.basedir" || key == "basedir") && projectDir != "" {
				val, ok = projectDir, true
			}
			if !ok {
				b.WriteString(token)
				continue
			}
			expansions++
			visiting[key] = true
			resolved := expand(val, depth+1)
			delete(visiting, key)
			if b.Len()+len(resolved) > maxLen {
				b.WriteString(token)
				continue
			}
			b.WriteString(resolved)
		}
		return b.String()
	}
	return expand(s, 0)
}
