package workspace

import (
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

const maxBuildModelBytes = 2 << 20

// StandardMavenLifecycles lists all 9 standard Maven lifecycle phases shown in the Maven tool window.
var StandardMavenLifecycles = []string{"clean", "validate", "compile", "test", "package", "verify", "install", "site", "deploy"}

// JavaDependency represents a declared Maven or Gradle dependency.
type JavaDependency struct {
	GroupID    string
	ArtifactID string
	Version    string
	Classifier string
	Scope      string
	Optional   bool
	SystemPath string
}

// Coordinate returns the standard group:artifact[:classifier][:version] notation.
func (d JavaDependency) Coordinate() string {
	coord := d.ArtifactID
	if d.GroupID != "" {
		coord = d.GroupID + ":" + d.ArtifactID
	}
	if d.Classifier != "" {
		coord += ":" + d.Classifier
	}
	if d.Version != "" {
		coord += ":" + d.Version
	}
	return coord
}

// MavenPlugin describes a Maven build plugin and its runnable goals.
type MavenPlugin struct {
	GroupID    string
	ArtifactID string
	Version    string
	Prefix     string
	Goals      []string
}

// Coordinates returns groupId:artifactId[:version] for the plugin.
func (p MavenPlugin) Coordinates() string {
	coord := p.ArtifactID
	if p.GroupID != "" {
		coord = p.GroupID + ":" + p.ArtifactID
	}
	if p.Version != "" {
		coord += ":" + p.Version
	}
	return coord
}

// MavenBuildDirectories holds the effective build directories resolved for a Maven module
// after merging parent POM, module POM, and active profile properties and <build> overrides.
// All paths are clean, slash-separated, project-root-relative paths confined within the repository root.
type MavenBuildDirectories struct {
	SourceDirs          []string
	TestSourceDirs      []string
	ResourceDirs        []string
	TestResourceDirs    []string
	OutputDir           string
	CustomSourceDir     bool
	CustomTestSourceDir bool
	ExplicitResources   bool
	ExplicitTestRes     bool
	CustomOutputDir     bool
	resolved            bool
}

// MavenModule describes a Maven module declared by a project POM.
type MavenModule struct {
	Name         string
	Path         string
	GroupID      string
	ArtifactID   string
	Version      string
	Packaging    string
	Lifecycles   []string
	Plugins      []MavenPlugin
	Profiles     []MavenProfile
	Dependencies []JavaDependency
	BuildDirs    MavenBuildDirectories
	Submodules   []MavenModule
}

// MavenProjectModel holds the read-only Maven project structure parsed from pom.xml files.
type MavenProjectModel struct {
	RootName           string
	POMPath            string
	ProjectDir         string
	GroupID            string
	ArtifactID         string
	Version            string
	Packaging          string
	SourceEncoding     string
	TargetJavaVersion  string
	TargetJavaMajor    int
	EffectiveLocalRepo string
	HasWrapper         bool
	Properties         map[string]string
	Profiles           []MavenProfile
	ActiveProfiles     []string
	Lifecycles         []string
	Plugins            []MavenPlugin
	Modules            []MavenModule
	Dependencies       []JavaDependency
	BuildDirs          MavenBuildDirectories
}

// GradleSubproject describes a subproject declared in settings.gradle(.kts).
type GradleSubproject struct {
	Name string
	Path string
}

// GradleTask describes a runnable Gradle task.
type GradleTask struct {
	Name        string
	Group       string
	Description string
}

// GradleTaskGroup groups Gradle tasks under a category such as build, verification, or application.
type GradleTaskGroup struct {
	Name  string
	Tasks []GradleTask
}

// GradleProjectModel holds the read-only Gradle project structure parsed from Gradle build scripts.
type GradleProjectModel struct {
	RootName             string
	BuildFile            string
	SettingsFile         string
	HasWrapper           bool
	IsolatedProjects     bool
	HasWarPlugin         bool
	AnnotationProcessors bool
	WarOutputDir         string
	GeneratedSourceDirs  []string
	MainClass            string
	TargetJavaVersion    string
	TargetJavaMajor      int
	Subprojects          []GradleSubproject
	TaskGroups           []GradleTaskGroup
	Dependencies         []JavaDependency
}

// JavaClasspathLayout holds resolved source directories, output directories, and classpath entries.
type JavaClasspathLayout struct {
	BuildSystem         string // "gradle", "maven", or "java"
	SourceEncoding      string
	MainSourceDirs      []string
	TestSourceDirs      []string
	GeneratedSourceDirs []string
	MainOutputDir       string
	TestOutputDir       string
	ModuleOutputDirs    []string
	ResourceDirs        []string
	TestResources       []string
	MainClasspath       []string
	TestClasspath       []string
	ResolvedMainCls     string
}

type mavenPluginExecutionXML struct {
	Goals struct {
		Goal []string `xml:"goal"`
	} `xml:"goals"`
}

type mavenPluginXML struct {
	GroupID       string `xml:"groupId"`
	ArtifactID    string `xml:"artifactId"`
	Version       string `xml:"version"`
	Configuration struct {
		Release string `xml:"release"`
		Source  string `xml:"source"`
		Target  string `xml:"target"`
	} `xml:"configuration"`
	Executions struct {
		Execution []mavenPluginExecutionXML `xml:"execution"`
	} `xml:"executions"`
}

type mavenPOMXML struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
	Packaging  string `xml:"packaging"`
	Name       string `xml:"name"`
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
	Build        mavenBuildXML `xml:"build"`
	Dependencies struct {
		Dependency []mavenDependencyXML `xml:"dependency"`
	} `xml:"dependencies"`
	Profiles struct {
		Profile []mavenProfileXML `xml:"profile"`
	} `xml:"profiles"`
}

func readBoundedRootFile(root *os.Root, rel string) ([]byte, error) {
	file, err := root.Open(filepath.ToSlash(rel))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, maxBuildModelBytes))
}

func rootFileExists(root *os.Root, rel string) bool {
	info, err := root.Stat(filepath.ToSlash(rel))
	return err == nil && !info.IsDir()
}

func rootDirExists(root *os.Root, rel string) bool {
	info, err := root.Stat(filepath.ToSlash(rel))
	return err == nil && info.IsDir()
}

// HasMavenProject reports whether the project root contains a pom.xml file.
func (f *Folder) HasMavenProject() bool {
	root, err := f.project.open()
	if err != nil {
		return false
	}
	defer root.Close()
	return rootFileExists(root, "pom.xml")
}

// HasGradleProject reports whether the project root contains a Gradle build or settings file.
func (f *Folder) HasGradleProject() bool {
	root, err := f.project.open()
	if err != nil {
		return false
	}
	defer root.Close()
	for _, name := range []string{"build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts"} {
		if rootFileExists(root, name) {
			return true
		}
	}
	return false
}

// InspectMavenProject parses the project's pom.xml, .mvn/maven.config, profiles, and local module POMs read-only.
func (f *Folder) InspectMavenProject() (*MavenProjectModel, error) {
	ctx := DefaultMavenProfileActivationContext(f.Path, "", "")
	return f.InspectMavenProjectWithOptions(ctx, MavenExecutionSettings{})
}

// InspectMavenProjectWithOptions parses the project's pom.xml with explicit profile activation
// context and Maven settings (including .mvn/maven.config integration).
func (f *Folder) InspectMavenProjectWithOptions(actCtx MavenProfileActivationContext, settings MavenExecutionSettings) (*MavenProjectModel, error) {
	root, err := f.project.open()
	if err != nil {
		return nil, err
	}
	defer root.Close()

	data, err := readBoundedRootFile(root, "pom.xml")
	if err != nil {
		return nil, err
	}
	pom, err := parseMavenPOM(data)
	if err != nil {
		return nil, err
	}

	if actCtx.ProjectDir == "" {
		actCtx.ProjectDir = f.Path
	}
	if actCtx.Properties == nil {
		actCtx.Properties = make(map[string]string)
	}
	if actCtx.OSName == "" || actCtx.OSFamily == "" {
		name, family := currentMavenOS()
		if actCtx.OSName == "" {
			actCtx.OSName = name
		}
		if actCtx.OSFamily == "" {
			actCtx.OSFamily = family
		}
	}
	if actCtx.OSArch == "" {
		actCtx.OSArch = runtime.GOARCH
	}

	// Merge .mvn/maven.config properties and profile flags ahead of caller/UI overrides
	// so explicit UI profile selections take precedence over .mvn/maven.config entries.
	var orderedProfiles []string
	if mvnCfg, ok := ReadMavenConfig(f.Path); ok {
		for k, v := range mvnCfg.Properties {
			if _, exists := actCtx.Properties[k]; !exists {
				actCtx.Properties[k] = v
			}
		}
		for _, p := range mvnCfg.ActiveProfiles {
			if p = strings.TrimSpace(p); p != "" {
				orderedProfiles = append(orderedProfiles, p)
			}
		}
		for _, p := range mvnCfg.InactiveProfiles {
			if p = strings.TrimSpace(p); p != "" {
				orderedProfiles = append(orderedProfiles, "!"+p)
			}
		}
	}
	for _, p := range actCtx.ExplicitProfiles {
		if p = strings.TrimSpace(p); p != "" {
			orderedProfiles = append(orderedProfiles, p)
		}
	}
	if strings.TrimSpace(settings.ActiveProfiles) != "" {
		for _, p := range strings.Split(settings.ActiveProfiles, ",") {
			if p = strings.TrimSpace(p); p != "" {
				orderedProfiles = append(orderedProfiles, p)
			}
		}
	}
	actCtx.ExplicitProfiles = orderedProfiles

	seenProfileIdx := make(map[string]int)
	var discoveredProfiles []MavenProfile
	var discoveredActive []string
	recordProfiles := func(profs []MavenProfile) {
		for _, p := range profs {
			if idx, exists := seenProfileIdx[p.ID]; !exists {
				seenProfileIdx[p.ID] = len(discoveredProfiles)
				discoveredProfiles = append(discoveredProfiles, p)
				if p.Active && !slices.Contains(discoveredActive, p.ID) {
					discoveredActive = append(discoveredActive, p.ID)
				}
			} else if p.Active {
				if !discoveredProfiles[idx].Active {
					discoveredProfiles[idx].Active = true
					if discoveredProfiles[idx].ActivationReason == "" {
						discoveredProfiles[idx].ActivationReason = p.ActivationReason
					}
				}
				if !slices.Contains(discoveredActive, p.ID) {
					discoveredActive = append(discoveredActive, p.ID)
				}
			}
		}
	}

	rootParentState := resolveLocalMavenParentState(root, f.Path, "", pom, actCtx, nil, 0, recordProfiles)

	rootBaseProps := cloneStringMap(rootParentState.baseProps)
	for k, v := range pom.Properties.toMap() {
		rootBaseProps[k] = v
	}
	evalProps := composeMavenProps(rootParentState.baseProps, pom.Properties.toMap(), rootParentState.activeProfileProps, nil, actCtx.Properties, f.Path)

	groupID := interpolateMavenProps(strings.TrimSpace(pom.GroupID), evalProps, f.Path)
	if groupID == "" {
		groupID = interpolateMavenProps(strings.TrimSpace(pom.Parent.GroupID), evalProps, f.Path)
	}
	if groupID == "" {
		groupID = rootParentState.groupID
	}
	version := interpolateMavenProps(strings.TrimSpace(pom.Version), evalProps, f.Path)
	if version == "" {
		version = interpolateMavenProps(strings.TrimSpace(pom.Parent.Version), evalProps, f.Path)
	}
	if version == "" {
		version = rootParentState.version
	}
	artifactID := interpolateMavenProps(strings.TrimSpace(pom.ArtifactID), evalProps, f.Path)
	evalProps["project.groupId"] = groupID
	evalProps["project.artifactId"] = artifactID
	evalProps["project.version"] = version
	evalProps["project.basedir"] = f.Path
	evalProps["basedir"] = f.Path

	profiles := evaluateMavenProfiles(pom.Profiles.Profile, actCtx, evalProps)
	recordProfiles(profiles)

	rootActiveProfileProps := cloneStringMap(rootParentState.activeProfileProps)
	var rootLocalProfileBuilds []mavenRawBuild
	var profileDeps []JavaDependency
	var profileModules []string
	for _, prof := range profiles {
		if !prof.Active {
			continue
		}
		for k, v := range prof.Properties {
			rootActiveProfileProps[k] = v
		}
		rootLocalProfileBuilds = append(rootLocalProfileBuilds, prof.rawBuild)
		profileDeps = append(profileDeps, prof.Dependencies...)
		profileModules = append(profileModules, prof.Modules...)
	}

	props := composeMavenProps(rootParentState.baseProps, pom.Properties.toMap(), rootActiveProfileProps, nil, actCtx.Properties, f.Path)
	props["project.groupId"] = groupID
	props["project.artifactId"] = artifactID
	props["project.version"] = version
	props["project.basedir"] = f.Path
	props["basedir"] = f.Path

	rootBaseBuild := mergeMavenRawBuild(rootParentState.baseBuild, pom.Build.rawBuild())
	rootEffectiveBuild := applyMavenProfileRawBuilds(rootBaseBuild, rootLocalProfileBuilds)
	rootBuildDirs := resolveMavenBuildDirectories(root, f.Path, "", rootEffectiveBuild, props)

	sourceEncoding := strings.TrimSpace(interpolateMavenProps(props["project.build.sourceEncoding"], props, f.Path))
	if sourceEncoding == "" {
		sourceEncoding = "UTF-8"
	}
	effectiveRepo, _ := ResolveEffectiveMavenLocalRepository(f.Path, settings)
	targetJavaVer, targetJavaMajor := resolveMavenTargetJavaVersion(pom, props, f.Path, effectiveRepo)

	rootName := interpolateMavenProps(strings.TrimSpace(pom.Name), props, f.Path)
	if rootName == "" {
		rootName = artifactID
	}
	if rootName == "" {
		rootName = filepath.Base(f.Path)
	}
	packaging := strings.TrimSpace(pom.Packaging)
	if packaging == "" {
		packaging = "jar"
	}

	deps := append(extractMavenDependencies(pom, props, f.Path), profileDeps...)
	plugins := extractMavenPlugins(pom, props, f.Path, packaging)
	model := &MavenProjectModel{
		RootName:           rootName,
		POMPath:            "pom.xml",
		ProjectDir:         f.Path,
		GroupID:            groupID,
		ArtifactID:         artifactID,
		Version:            version,
		Packaging:          packaging,
		SourceEncoding:     sourceEncoding,
		TargetJavaVersion:  targetJavaVer,
		TargetJavaMajor:    targetJavaMajor,
		EffectiveLocalRepo: effectiveRepo,
		HasWrapper:         rootFileExists(root, "mvnw") || rootFileExists(root, "mvnw.cmd"),
		Properties:         props,
		Profiles:           discoveredProfiles,
		ActiveProfiles:     discoveredActive,
		Lifecycles:         slices.Clone(StandardMavenLifecycles),
		Plugins:            plugins,
		Dependencies:       deps,
		BuildDirs:          rootBuildDirs,
	}

	rootInherit := mavenInheritedState{
		pomRelPath:         "pom.xml",
		baseProps:          rootBaseProps,
		activeProfileProps: rootActiveProfileProps,
		baseBuild:          rootEffectiveBuild,
		groupID:            groupID,
		artifactID:         artifactID,
		version:            version,
	}

	allModuleNames := append(slices.Clone(pom.Modules.Module), profileModules...)
	seenModules := make(map[string]bool)
	var loadModules func(parentRel string, modNames []string, parentProps map[string]string, parentState mavenInheritedState, depth int) []MavenModule
	loadModules = func(parentRel string, modNames []string, parentProps map[string]string, parentState mavenInheritedState, depth int) []MavenModule {
		if depth > 6 {
			return nil
		}
		var out []MavenModule
		for _, mod := range modNames {
			mod = strings.TrimSpace(interpolateMavenProps(mod, parentProps, f.Path))
			if mod == "" {
				continue
			}
			joined := mod
			if parentRel != "" && parentRel != "." {
				joined = filepath.Join(filepath.FromSlash(parentRel), mod)
			}
			clean := filepath.Clean(joined)
			if !filepath.IsLocal(clean) || seenModules[clean] {
				continue
			}
			seenModules[clean] = true
			modRel := filepath.ToSlash(clean)
			modDir := filepath.Join(f.Path, clean)
			entry := MavenModule{
				Name:       filepath.Base(clean),
				Path:       modRel,
				GroupID:    parentState.groupID,
				Version:    parentState.version,
				Packaging:  "jar",
				Lifecycles: slices.Clone(StandardMavenLifecycles),
			}
			if subData, subErr := readBoundedRootFile(root, filepath.Join(clean, "pom.xml")); subErr == nil {
				if subPOM, parseErr := parseMavenPOM(subData); parseErr == nil {
					inherited := resolveSubmoduleParentState(root, f.Path, modRel, subPOM, actCtx, parentState, recordProfiles)
					subPOMProps := subPOM.Properties.toMap()
					subBaseProps := cloneStringMap(inherited.baseProps)
					for k, v := range subPOMProps {
						subBaseProps[k] = v
					}
					subEvalProps := composeMavenProps(inherited.baseProps, subPOMProps, inherited.activeProfileProps, nil, actCtx.Properties, modDir)

					if subPOM.ArtifactID != "" {
						entry.ArtifactID = interpolateMavenProps(strings.TrimSpace(subPOM.ArtifactID), subEvalProps, modDir)
						entry.Name = entry.ArtifactID
					}
					if subPOM.Name != "" {
						entry.Name = interpolateMavenProps(strings.TrimSpace(subPOM.Name), subEvalProps, modDir)
					}
					if subPOM.GroupID != "" {
						entry.GroupID = interpolateMavenProps(strings.TrimSpace(subPOM.GroupID), subEvalProps, modDir)
					} else if subPOM.Parent.GroupID != "" {
						entry.GroupID = interpolateMavenProps(strings.TrimSpace(subPOM.Parent.GroupID), subEvalProps, modDir)
					} else if inherited.groupID != "" {
						entry.GroupID = inherited.groupID
					}
					if subPOM.Version != "" {
						entry.Version = interpolateMavenProps(strings.TrimSpace(subPOM.Version), subEvalProps, modDir)
					} else if subPOM.Parent.Version != "" {
						entry.Version = interpolateMavenProps(strings.TrimSpace(subPOM.Parent.Version), subEvalProps, modDir)
					} else if inherited.version != "" {
						entry.Version = inherited.version
					}
					if subPOM.Packaging != "" {
						entry.Packaging = strings.TrimSpace(subPOM.Packaging)
					}
					subEvalProps["project.groupId"] = entry.GroupID
					subEvalProps["project.artifactId"] = entry.ArtifactID
					subEvalProps["project.version"] = entry.Version
					subEvalProps["project.basedir"] = modDir
					subEvalProps["basedir"] = modDir

					subActCtx := actCtx
					subActCtx.ProjectDir = modDir
					subProfiles := evaluateMavenProfiles(subPOM.Profiles.Profile, subActCtx, subEvalProps)
					entry.Profiles = subProfiles
					recordProfiles(subProfiles)

					subActiveProfileProps := cloneStringMap(inherited.activeProfileProps)
					var subLocalProfileBuilds []mavenRawBuild
					var subProfileDeps []JavaDependency
					var subProfileModules []string
					for _, sp := range subProfiles {
						if sp.Active {
							for k, v := range sp.Properties {
								subActiveProfileProps[k] = v
							}
							subLocalProfileBuilds = append(subLocalProfileBuilds, sp.rawBuild)
							subProfileDeps = append(subProfileDeps, sp.Dependencies...)
							subProfileModules = append(subProfileModules, sp.Modules...)
						}
					}

					subProps := composeMavenProps(inherited.baseProps, subPOMProps, subActiveProfileProps, nil, actCtx.Properties, modDir)
					subProps["project.groupId"] = entry.GroupID
					subProps["project.artifactId"] = entry.ArtifactID
					subProps["project.version"] = entry.Version
					subProps["project.basedir"] = modDir
					subProps["basedir"] = modDir

					subBaseBuild := mergeMavenRawBuild(inherited.baseBuild, subPOM.Build.rawBuild())
					subEffectiveBuild := applyMavenProfileRawBuilds(subBaseBuild, subLocalProfileBuilds)
					entry.BuildDirs = resolveMavenBuildDirectories(root, f.Path, modRel, subEffectiveBuild, subProps)
					entry.Dependencies = append(extractMavenDependencies(subPOM, subProps, modDir), subProfileDeps...)
					entry.Plugins = extractMavenPlugins(subPOM, subProps, modDir, entry.Packaging)

					subInherit := mavenInheritedState{
						pomRelPath:         modRel + "/pom.xml",
						baseProps:          subBaseProps,
						activeProfileProps: subActiveProfileProps,
						baseBuild:          subEffectiveBuild,
						groupID:            entry.GroupID,
						artifactID:         entry.ArtifactID,
						version:            entry.Version,
					}
					nestedNames := append(slices.Clone(subPOM.Modules.Module), subProfileModules...)
					if len(nestedNames) > 0 {
						entry.Submodules = loadModules(modRel, nestedNames, subProps, subInherit, depth+1)
					}
				}
			} else {
				entry.Plugins = defaultMavenLifecyclePlugins(entry.Packaging)
				entry.BuildDirs = resolveMavenBuildDirectories(root, f.Path, modRel, mavenRawBuild{}, parentProps)
			}
			out = append(out, entry)
		}
		return out
	}
	model.Modules = loadModules("", allModuleNames, props, rootInherit, 0)
	model.Profiles = discoveredProfiles
	model.ActiveProfiles = discoveredActive
	return model, nil
}

type mavenInheritedState struct {
	pomRelPath         string
	baseProps          map[string]string
	activeProfileProps map[string]string
	baseBuild          mavenRawBuild
	groupID            string
	artifactID         string
	version            string
}

func cloneStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return make(map[string]string)
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func composeMavenProps(parentBase, curBase, parentActiveProf, curActiveProf, cliProps map[string]string, modDir string) map[string]string {
	out := make(map[string]string, len(parentBase)+len(curBase)+len(parentActiveProf)+len(curActiveProf)+len(cliProps)+6)
	for k, v := range parentBase {
		out[k] = v
	}
	for k, v := range curBase {
		out[k] = v
	}
	for k, v := range parentActiveProf {
		out[k] = v
	}
	for k, v := range curActiveProf {
		out[k] = v
	}
	for k, v := range cliProps {
		out[k] = v
	}
	if modDir != "" {
		out["project.basedir"] = modDir
		out["basedir"] = modDir
	}
	return out
}

func resolveLocalParentPOMRelPath(root *os.Root, curRelDir string, pom mavenPOMXML) (string, bool) {
	if pom.Parent.ArtifactID == "" && pom.Parent.GroupID == "" && pom.Parent.RelativePath == nil {
		return "", false
	}
	var relSpec string
	if pom.Parent.RelativePath == nil {
		if curRelDir != "" && curRelDir != "." {
			relSpec = "../pom.xml"
		}
	} else {
		relSpec = strings.TrimSpace(*pom.Parent.RelativePath)
	}
	if relSpec == "" || strings.Contains(relSpec, "${") || strings.ContainsRune(relSpec, 0) {
		return "", false
	}
	baseDir := curRelDir
	if baseDir == "" {
		baseDir = "."
	}
	joined := filepath.Clean(filepath.Join(filepath.FromSlash(baseDir), filepath.FromSlash(strings.ReplaceAll(relSpec, `\`, "/"))))
	if !filepath.IsLocal(joined) {
		return "", false
	}
	candidate := filepath.ToSlash(joined)
	if rootDirExists(root, candidate) {
		candidate = filepath.ToSlash(filepath.Join(joined, "pom.xml"))
	}
	if !rootFileExists(root, candidate) {
		return "", false
	}
	return candidate, true
}

func mavenParentGAVMatches(wantGroup, wantArtifact, gotGroup, gotArtifact string) bool {
	wantArtifact = strings.TrimSpace(wantArtifact)
	gotArtifact = strings.TrimSpace(gotArtifact)
	if wantArtifact != "" && gotArtifact != wantArtifact {
		return false
	}
	wantGroup = strings.TrimSpace(wantGroup)
	gotGroup = strings.TrimSpace(gotGroup)
	if wantGroup != "" && gotGroup != "" && gotGroup != wantGroup {
		return false
	}
	return true
}

func resolveSubmoduleParentState(root *os.Root, repoRoot, modRel string, subPOM mavenPOMXML, actCtx MavenProfileActivationContext,
	enclosing mavenInheritedState, recordProfiles func([]MavenProfile)) mavenInheritedState {
	// If the submodule omits <parent>, keep inheriting from the enclosing aggregator for compatibility.
	if subPOM.Parent.ArtifactID == "" && subPOM.Parent.GroupID == "" && subPOM.Parent.RelativePath == nil {
		return enclosing
	}
	wantGroup := strings.TrimSpace(subPOM.Parent.GroupID)
	wantArtifact := strings.TrimSpace(subPOM.Parent.ArtifactID)
	enclosingMatches := enclosing.artifactID != "" && mavenParentGAVMatches(wantGroup, wantArtifact, enclosing.groupID, enclosing.artifactID)
	// Explicit empty <relativePath/> skips local parent file lookup unless the enclosing reactor POM matches its GAV.
	if subPOM.Parent.RelativePath != nil && strings.TrimSpace(*subPOM.Parent.RelativePath) == "" {
		if enclosingMatches {
			return enclosing
		}
		return mavenInheritedState{}
	}
	if target, ok := resolveLocalParentPOMRelPath(root, modRel, subPOM); ok {
		if target == enclosing.pomRelPath {
			if enclosingMatches {
				return enclosing
			}
			return mavenInheritedState{}
		}
		visited := map[string]bool{modRel + "/pom.xml": true}
		return loadLocalMavenParentState(root, repoRoot, target, wantGroup, wantArtifact, actCtx, visited, 0, recordProfiles)
	}
	if enclosingMatches {
		return enclosing
	}
	return mavenInheritedState{}
}

func resolveLocalMavenParentState(root *os.Root, repoRoot, curRelDir string, pom mavenPOMXML, actCtx MavenProfileActivationContext,
	visited map[string]bool, depth int, recordProfiles func([]MavenProfile)) mavenInheritedState {
	target, ok := resolveLocalParentPOMRelPath(root, curRelDir, pom)
	if !ok {
		return mavenInheritedState{}
	}
	if visited == nil {
		visited = make(map[string]bool)
	}
	curPOM := "pom.xml"
	if curRelDir != "" && curRelDir != "." {
		curPOM = curRelDir + "/pom.xml"
	}
	visited[curPOM] = true
	return loadLocalMavenParentState(root, repoRoot, target, pom.Parent.GroupID, pom.Parent.ArtifactID, actCtx, visited, depth, recordProfiles)
}

func loadLocalMavenParentState(root *os.Root, repoRoot, pomRelPath, wantGroup, wantArtifact string, actCtx MavenProfileActivationContext,
	visited map[string]bool, depth int, recordProfiles func([]MavenProfile)) mavenInheritedState {
	if depth >= 4 || visited[pomRelPath] {
		return mavenInheritedState{}
	}
	visited[pomRelPath] = true
	data, err := readBoundedRootFile(root, pomRelPath)
	if err != nil {
		return mavenInheritedState{}
	}
	pom, err := parseMavenPOM(data)
	if err != nil {
		return mavenInheritedState{}
	}
	dirRel := filepath.ToSlash(filepath.Dir(filepath.FromSlash(pomRelPath)))
	if dirRel == "." {
		dirRel = ""
	}
	dirAbs := repoRoot
	if dirRel != "" {
		dirAbs = filepath.Join(repoRoot, filepath.FromSlash(dirRel))
	}

	// Quick artifactId check when uninterpolated so mismatched external-parent POMs stop before recursing.
	rawArtifact := strings.TrimSpace(pom.ArtifactID)
	if wantArtifact = strings.TrimSpace(wantArtifact); wantArtifact != "" && rawArtifact != "" && !strings.Contains(rawArtifact, "${") && rawArtifact != wantArtifact {
		return mavenInheritedState{}
	}

	var grandParentProfiles []MavenProfile
	grandParent := resolveLocalMavenParentState(root, repoRoot, dirRel, pom, actCtx, visited, depth+1, func(profs []MavenProfile) {
		grandParentProfiles = append(grandParentProfiles, profs...)
	})
	pomProps := pom.Properties.toMap()
	baseProps := cloneStringMap(grandParent.baseProps)
	for k, v := range pomProps {
		baseProps[k] = v
	}
	evalProps := composeMavenProps(grandParent.baseProps, pomProps, grandParent.activeProfileProps, nil, actCtx.Properties, dirAbs)

	groupID := interpolateMavenProps(strings.TrimSpace(pom.GroupID), evalProps, dirAbs)
	if groupID == "" {
		groupID = interpolateMavenProps(strings.TrimSpace(pom.Parent.GroupID), evalProps, dirAbs)
	}
	if groupID == "" {
		groupID = grandParent.groupID
	}
	version := interpolateMavenProps(strings.TrimSpace(pom.Version), evalProps, dirAbs)
	if version == "" {
		version = interpolateMavenProps(strings.TrimSpace(pom.Parent.Version), evalProps, dirAbs)
	}
	if version == "" {
		version = grandParent.version
	}
	artifactID := interpolateMavenProps(rawArtifact, evalProps, dirAbs)
	if !mavenParentGAVMatches(wantGroup, wantArtifact, groupID, artifactID) {
		return mavenInheritedState{}
	}

	evalProps["project.groupId"] = groupID
	evalProps["project.artifactId"] = artifactID
	evalProps["project.version"] = version

	pActCtx := actCtx
	pActCtx.ProjectDir = dirAbs
	profs := evaluateMavenProfiles(pom.Profiles.Profile, pActCtx, evalProps)
	if recordProfiles != nil {
		if len(grandParentProfiles) > 0 {
			recordProfiles(grandParentProfiles)
		}
		recordProfiles(profs)
	}
	activeProfProps := cloneStringMap(grandParent.activeProfileProps)
	var localProfBuilds []mavenRawBuild
	for _, prof := range profs {
		if !prof.Active {
			continue
		}
		for k, v := range prof.Properties {
			activeProfProps[k] = v
		}
		localProfBuilds = append(localProfBuilds, prof.rawBuild)
	}

	effectiveBaseBuild := applyMavenProfileRawBuilds(mergeMavenRawBuild(grandParent.baseBuild, pom.Build.rawBuild()), localProfBuilds)

	return mavenInheritedState{
		pomRelPath:         pomRelPath,
		baseProps:          baseProps,
		activeProfileProps: activeProfProps,
		baseBuild:          effectiveBaseBuild,
		groupID:            groupID,
		artifactID:         artifactID,
		version:            version,
	}
}

func isWindowsDriveOrUNCPath(p string) bool {
	if strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//") {
		return true
	}
	return len(p) >= 2 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':'
}

func resolveConfinedMavenDir(root *os.Root, repoRoot, modRel, rawDir string, props map[string]string, modAbsDir string) (string, bool) {
	rawDir = strings.TrimSpace(rawDir)
	if rawDir == "" {
		return "", false
	}
	expanded := strings.TrimSpace(interpolateMavenProps(rawDir, props, modAbsDir))
	if expanded == "" || strings.Contains(expanded, "${") || strings.ContainsRune(expanded, 0) {
		return "", false
	}
	var cleanRel string
	if filepath.IsAbs(expanded) {
		rel, err := filepath.Rel(repoRoot, filepath.Clean(expanded))
		if err != nil || !filepath.IsLocal(rel) {
			return "", false
		}
		cleanRel = filepath.ToSlash(filepath.Clean(rel))
	} else if isWindowsDriveOrUNCPath(expanded) || strings.HasPrefix(expanded, "/") || strings.HasPrefix(expanded, `\`) {
		return "", false
	} else {
		slash := strings.ReplaceAll(expanded, `\`, "/")
		joined := slash
		if modRel != "" && modRel != "." {
			joined = modRel + "/" + slash
		}
		clean := filepath.Clean(filepath.FromSlash(joined))
		if !filepath.IsLocal(clean) {
			return "", false
		}
		cleanRel = filepath.ToSlash(clean)
	}
	cleanRel = strings.Trim(cleanRel, "/")
	if cleanRel == "" || cleanRel == "." {
		return "", false
	}
	if !rootDirExists(root, cleanRel) {
		return "", false
	}
	return cleanRel, true
}

func resolveMavenBuildDirectories(root *os.Root, repoRoot, modRel string, raw mavenRawBuild, props map[string]string) MavenBuildDirectories {
	modAbsDir := repoRoot
	if modRel != "" && modRel != "." {
		modAbsDir = filepath.Join(repoRoot, filepath.FromSlash(modRel))
	}
	evalProps := cloneStringMap(props)
	evalProps["project.basedir"] = modAbsDir
	evalProps["basedir"] = modAbsDir

	bd := MavenBuildDirectories{resolved: true}
	outRaw := strings.TrimSpace(raw.Directory)
	if outRaw != "" {
		bd.CustomOutputDir = true
	} else {
		outRaw = "target"
	}
	if outRel, ok := resolveConfinedMavenDir(root, repoRoot, modRel, outRaw, evalProps, modAbsDir); ok &&
		outRel != modRel && !(modRel != "" && strings.HasPrefix(modRel, outRel+"/")) {
		bd.OutputDir = outRel
		if _, exists := evalProps["project.build.directory"]; !exists {
			evalProps["project.build.directory"] = filepath.Join(repoRoot, filepath.FromSlash(outRel))
		}
	} else if _, exists := evalProps["project.build.directory"]; !exists {
		evalProps["project.build.directory"] = filepath.Join(modAbsDir, "target")
	}

	srcRaw := strings.TrimSpace(raw.SourceDirectory)
	if srcRaw != "" {
		bd.CustomSourceDir = true
	} else {
		srcRaw = "src/main/java"
	}
	if rel, ok := resolveConfinedMavenDir(root, repoRoot, modRel, srcRaw, evalProps, modAbsDir); ok {
		bd.SourceDirs = []string{rel}
	}

	testSrcRaw := strings.TrimSpace(raw.TestSourceDirectory)
	if testSrcRaw != "" {
		bd.CustomTestSourceDir = true
	} else {
		testSrcRaw = "src/test/java"
	}
	if rel, ok := resolveConfinedMavenDir(root, repoRoot, modRel, testSrcRaw, evalProps, modAbsDir); ok {
		bd.TestSourceDirs = []string{rel}
	}

	if raw.HasResources {
		bd.ExplicitResources = true
		for _, resRaw := range raw.Resources {
			if rel, ok := resolveConfinedMavenDir(root, repoRoot, modRel, resRaw, evalProps, modAbsDir); ok && !slices.Contains(bd.ResourceDirs, rel) {
				bd.ResourceDirs = append(bd.ResourceDirs, rel)
			}
		}
	} else {
		if rel, ok := resolveConfinedMavenDir(root, repoRoot, modRel, "src/main/resources", evalProps, modAbsDir); ok {
			bd.ResourceDirs = []string{rel}
		}
	}

	if raw.HasTestResources {
		bd.ExplicitTestRes = true
		for _, resRaw := range raw.TestResources {
			if rel, ok := resolveConfinedMavenDir(root, repoRoot, modRel, resRaw, evalProps, modAbsDir); ok && !slices.Contains(bd.TestResourceDirs, rel) {
				bd.TestResourceDirs = append(bd.TestResourceDirs, rel)
			}
		}
	} else {
		if rel, ok := resolveConfinedMavenDir(root, repoRoot, modRel, "src/test/resources", evalProps, modAbsDir); ok {
			bd.TestResourceDirs = []string{rel}
		}
	}

	return bd
}

// InspectMavenPOMFile parses a standalone pom.xml file (which may be outside or inside the workspace)
// into a MavenProjectModel for linked Maven projects.
func InspectMavenPOMFile(pomPath string, actCtx MavenProfileActivationContext, settings MavenExecutionSettings) (*MavenProjectModel, error) {
	pomPath = filepath.Clean(strings.TrimSpace(pomPath))
	if pomPath == "" {
		return nil, fs.ErrInvalid
	}
	dir := filepath.Dir(pomPath)
	folder, err := OpenFolder(dir)
	if err != nil {
		return nil, err
	}
	model, err := folder.InspectMavenProjectWithOptions(actCtx, settings)
	if err != nil {
		return nil, err
	}
	model.POMPath = pomPath
	model.ProjectDir = dir
	return model, nil
}

func extractMavenPlugins(pom mavenPOMXML, props map[string]string, projectDir, packaging string) []MavenPlugin {
	byKey := make(map[string]MavenPlugin)
	var order []string

	// Seed standard default Maven lifecycle plugins so Plugins node is immediately useful.
	for _, p := range defaultMavenLifecyclePlugins(packaging) {
		key := p.GroupID + ":" + p.ArtifactID
		byKey[key] = p
		order = append(order, key)
	}

	// Build a lookup of managed plugin versions from <pluginManagement>.
	managedVersions := make(map[string]string)
	for _, raw := range pom.Build.PluginManagement.Plugins.Plugin {
		group := interpolateMavenProps(strings.TrimSpace(raw.GroupID), props, projectDir)
		if group == "" {
			group = "org.apache.maven.plugins"
		}
		artifact := interpolateMavenProps(strings.TrimSpace(raw.ArtifactID), props, projectDir)
		ver := interpolateMavenProps(strings.TrimSpace(raw.Version), props, projectDir)
		if artifact != "" && ver != "" {
			managedVersions[group+":"+artifact] = ver
		}
	}

	addRaw := func(raw mavenPluginXML) {
		artifact := interpolateMavenProps(strings.TrimSpace(raw.ArtifactID), props, projectDir)
		if artifact == "" {
			return
		}
		group := interpolateMavenProps(strings.TrimSpace(raw.GroupID), props, projectDir)
		if group == "" {
			group = "org.apache.maven.plugins"
		}
		ver := interpolateMavenProps(strings.TrimSpace(raw.Version), props, projectDir)
		key := group + ":" + artifact
		if ver == "" {
			ver = managedVersions[key]
		}
		prefix := mavenPluginPrefix(artifact)
		existing, exists := byKey[key]
		if !exists {
			existing = MavenPlugin{
				GroupID:    group,
				ArtifactID: artifact,
				Version:    ver,
				Prefix:     prefix,
				Goals:      wellKnownMavenPluginGoals(artifact),
			}
			order = append(order, key)
		} else {
			if ver != "" {
				existing.Version = ver
			}
		}
		for _, exec := range raw.Executions.Execution {
			for _, g := range exec.Goals.Goal {
				g = strings.TrimSpace(g)
				if g != "" && !slices.Contains(existing.Goals, g) {
					existing.Goals = append(existing.Goals, g)
				}
			}
		}
		if len(existing.Goals) == 0 {
			existing.Goals = []string{"help"}
		}
		byKey[key] = existing
	}

	for _, raw := range pom.Build.Plugins.Plugin {
		addRaw(raw)
	}

	out := make([]MavenPlugin, 0, len(order))
	for _, key := range order {
		out = append(out, byKey[key])
	}
	slices.SortStableFunc(out, func(a, b MavenPlugin) int {
		return strings.Compare(strings.ToLower(a.Prefix), strings.ToLower(b.Prefix))
	})
	return out
}

func mavenPluginPrefix(artifactID string) string {
	s := strings.TrimSpace(artifactID)
	if strings.HasPrefix(s, "maven-") && strings.HasSuffix(s, "-plugin") && len(s) > len("maven--plugin") {
		return s[len("maven-") : len(s)-len("-plugin")]
	}
	if strings.HasSuffix(s, "-maven-plugin") && len(s) > len("-maven-plugin") {
		return s[:len(s)-len("-maven-plugin")]
	}
	if strings.HasSuffix(s, "-plugin") && len(s) > len("-plugin") {
		return s[:len(s)-len("-plugin")]
	}
	return s
}

func defaultMavenLifecyclePlugins(packaging string) []MavenPlugin {
	plugins := []MavenPlugin{
		{GroupID: "org.apache.maven.plugins", ArtifactID: "maven-clean-plugin", Prefix: "clean", Goals: []string{"clean", "help"}},
		{GroupID: "org.apache.maven.plugins", ArtifactID: "maven-deploy-plugin", Prefix: "deploy", Goals: []string{"deploy", "deploy-file", "help"}},
		{GroupID: "org.apache.maven.plugins", ArtifactID: "maven-install-plugin", Prefix: "install", Goals: []string{"install", "install-file", "help"}},
		{GroupID: "org.apache.maven.plugins", ArtifactID: "maven-site-plugin", Prefix: "site", Goals: []string{"site", "deploy", "run", "help"}},
	}
	if !strings.EqualFold(packaging, "pom") {
		plugins = append(plugins,
			MavenPlugin{GroupID: "org.apache.maven.plugins", ArtifactID: "maven-compiler-plugin", Prefix: "compiler", Goals: []string{"compile", "testCompile", "help"}},
			MavenPlugin{GroupID: "org.apache.maven.plugins", ArtifactID: "maven-resources-plugin", Prefix: "resources", Goals: []string{"resources", "testResources", "copy-resources", "help"}},
			MavenPlugin{GroupID: "org.apache.maven.plugins", ArtifactID: "maven-surefire-plugin", Prefix: "surefire", Goals: []string{"test", "help"}},
		)
		if strings.EqualFold(packaging, "war") {
			plugins = append(plugins, MavenPlugin{GroupID: "org.apache.maven.plugins", ArtifactID: "maven-war-plugin", Prefix: "war", Goals: []string{"war", "exploded", "inplace", "help"}})
		} else {
			plugins = append(plugins, MavenPlugin{GroupID: "org.apache.maven.plugins", ArtifactID: "maven-jar-plugin", Prefix: "jar", Goals: []string{"jar", "test-jar", "help"}})
		}
	}
	return plugins
}

func wellKnownMavenPluginGoals(artifactID string) []string {
	switch strings.ToLower(strings.TrimSpace(artifactID)) {
	case "spring-boot-maven-plugin":
		return []string{"run", "repackage", "build-image", "build-info", "start", "stop", "help"}
	case "maven-compiler-plugin":
		return []string{"compile", "testCompile", "help"}
	case "maven-surefire-plugin":
		return []string{"test", "help"}
	case "maven-failsafe-plugin":
		return []string{"integration-test", "verify", "help"}
	case "maven-clean-plugin":
		return []string{"clean", "help"}
	case "maven-resources-plugin":
		return []string{"resources", "testResources", "copy-resources", "help"}
	case "maven-jar-plugin":
		return []string{"jar", "test-jar", "help"}
	case "maven-war-plugin":
		return []string{"war", "exploded", "inplace", "help"}
	case "maven-install-plugin":
		return []string{"install", "install-file", "help"}
	case "maven-deploy-plugin":
		return []string{"deploy", "deploy-file", "help"}
	case "maven-site-plugin":
		return []string{"site", "deploy", "run", "help"}
	case "maven-dependency-plugin":
		return []string{"tree", "analyze", "sources", "copy-dependencies", "resolve", "help"}
	case "maven-source-plugin":
		return []string{"jar", "jar-no-fork", "help"}
	case "maven-javadoc-plugin":
		return []string{"javadoc", "jar", "help"}
	case "flatten-maven-plugin":
		return []string{"flatten", "clean", "help"}
	default:
		return []string{"help"}
	}
}

func parseMavenPOM(data []byte) (mavenPOMXML, error) {
	var pom mavenPOMXML
	if err := xml.Unmarshal(data, &pom); err != nil {
		return mavenPOMXML{}, err
	}
	return pom, nil
}

func validMavenCoordSegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." {
		return false
	}
	if strings.ContainsAny(seg, "/\\\x00:") || strings.Contains(seg, "${") || strings.Contains(seg, "}") {
		return false
	}
	return filepath.IsLocal(seg)
}

func mavenParentRepoRelPath(group, artifact, version string) (string, bool) {
	if !validMavenCoordSegment(artifact) || !validMavenCoordSegment(version) {
		return "", false
	}
	if group == "" || strings.ContainsAny(group, "/\\\x00:") || strings.Contains(group, "${") {
		return "", false
	}
	groupParts := strings.Split(group, ".")
	if len(groupParts) == 0 {
		return "", false
	}
	for _, seg := range groupParts {
		if !validMavenCoordSegment(seg) {
			return "", false
		}
	}
	pomFile := artifact + "-" + version + ".pom"
	if !validMavenCoordSegment(pomFile) {
		return "", false
	}
	parts := make([]string, 0, len(groupParts)+3)
	parts = append(parts, groupParts...)
	parts = append(parts, artifact, version, pomFile)
	return strings.Join(parts, "/"), true
}

func resolveMavenTargetJavaVersion(pom mavenPOMXML, props map[string]string, projectDir, localRepo string) (string, int) {
	resolveCandidate := func(raw string, p map[string]string) (string, int) {
		val := strings.TrimSpace(interpolateMavenProps(strings.TrimSpace(raw), p, projectDir))
		if val == "" || strings.Contains(val, "${") {
			return "", 0
		}
		if major := parseJavaMajorVersion(val); major >= 5 && major <= 99 {
			return val, major
		}
		return "", 0
	}

	resolveCompilerPlugins := func(target mavenPOMXML, p map[string]string) (string, int) {
		for _, list := range [][]mavenPluginXML{target.Build.Plugins.Plugin, target.Build.PluginManagement.Plugins.Plugin} {
			for _, pl := range list {
				if !strings.EqualFold(strings.TrimSpace(pl.ArtifactID), "maven-compiler-plugin") {
					continue
				}
				for _, raw := range []string{pl.Configuration.Release, pl.Configuration.Source, pl.Configuration.Target} {
					if val, major := resolveCandidate(raw, p); major > 0 {
						return val, major
					}
				}
			}
		}
		return "", 0
	}

	resolveStandardProps := func(p map[string]string) (string, int) {
		for _, key := range []string{"maven.compiler.release", "java.version", "maven.compiler.source", "maven.compiler.target"} {
			if val, major := resolveCandidate(p[key], p); major > 0 {
				return val, major
			}
		}
		return "", 0
	}

	// 1. Explicit maven-compiler-plugin configuration (<release>, <source>, <target>).
	if val, major := resolveCompilerPlugins(pom, props); major > 0 {
		return val, major
	}

	// 2. Standard POM properties.
	if val, major := resolveStandardProps(props); major > 0 {
		return val, major
	}

	// 3. Parent POM traversal (bounded, max 2 hops):
	//    - First tries bounded <relativePath> confined within projectDir via os.OpenRoot.
	//    - Falls back to validated GAV coordinates confined within localRepo via os.OpenRoot.
	//    - Accumulates inherited properties across hops (child > parent > grandparent) and checks
	//      both maven-compiler-plugin and standard properties.
	mergedProps := make(map[string]string, len(props)+8)
	for k, v := range props {
		mergedProps[k] = v
	}

	var projRoot *os.Root
	if strings.TrimSpace(projectDir) != "" {
		if r, err := os.OpenRoot(projectDir); err == nil {
			projRoot = r
			defer projRoot.Close()
		}
	}
	var repoRoot *os.Root
	if strings.TrimSpace(localRepo) != "" {
		if r, err := os.OpenRoot(localRepo); err == nil {
			repoRoot = r
			defer repoRoot.Close()
		}
	}

	pomChain := []mavenPOMXML{pom}
	curParent := pom.Parent
	curPOMRelDir := "."
	curPOMInProject := projRoot != nil

	for depth := 0; depth < 2; depth++ {
		var data []byte
		var readErr error
		loadedLocal := false

		// 3a. Bounded <relativePath> inside projectDir (omitted defaults to ../pom.xml; empty <relativePath/> skips local lookup).
		if curPOMInProject && projRoot != nil {
			var relSpec string
			if curParent.RelativePath == nil {
				if curPOMRelDir != "." {
					relSpec = "../pom.xml"
				}
			} else {
				relSpec = strings.TrimSpace(interpolateMavenProps(strings.TrimSpace(*curParent.RelativePath), mergedProps, projectDir))
			}
			if relSpec != "" && !strings.Contains(relSpec, "${") && !strings.ContainsRune(relSpec, 0) {
				joined := filepath.Clean(filepath.Join(filepath.FromSlash(curPOMRelDir), filepath.FromSlash(relSpec)))
				if filepath.IsLocal(joined) {
					candidate := filepath.ToSlash(joined)
					if rootDirExists(projRoot, candidate) {
						candidate = filepath.ToSlash(filepath.Join(joined, "pom.xml"))
					}
					if localData, err := readBoundedRootFile(projRoot, candidate); err == nil {
						data = localData
						loadedLocal = true
						curPOMRelDir = filepath.ToSlash(filepath.Dir(filepath.FromSlash(candidate)))
					}
				}
			}
		}

		// 3b. Local Maven repository fallback via os.OpenRoot with strict GAV coordinate validation.
		if !loadedLocal {
			if repoRoot == nil {
				break
			}
			group := strings.TrimSpace(interpolateMavenProps(strings.TrimSpace(curParent.GroupID), mergedProps, projectDir))
			artifact := strings.TrimSpace(interpolateMavenProps(strings.TrimSpace(curParent.ArtifactID), mergedProps, projectDir))
			version := strings.TrimSpace(interpolateMavenProps(strings.TrimSpace(curParent.Version), mergedProps, projectDir))
			relPath, ok := mavenParentRepoRelPath(group, artifact, version)
			if !ok {
				break
			}
			data, readErr = readBoundedRootFile(repoRoot, relPath)
			if readErr != nil {
				break
			}
			curPOMInProject = false
		}

		parentPOM, parseErr := parseMavenPOM(data)
		if parseErr != nil {
			break
		}
		for k, v := range parentPOM.Properties.toMap() {
			if _, exists := mergedProps[k]; !exists {
				mergedProps[k] = v
			}
		}
		pomChain = append(pomChain, parentPOM)

		for _, candidatePOM := range pomChain {
			if val, major := resolveCompilerPlugins(candidatePOM, mergedProps); major > 0 {
				return val, major
			}
		}
		if val, major := resolveStandardProps(mergedProps); major > 0 {
			return val, major
		}
		curParent = parentPOM.Parent
	}

	return "", 0
}

func extractMavenDependencies(pom mavenPOMXML, props map[string]string, projectDir string) []JavaDependency {
	return extractMavenDependencyList(pom.Dependencies.Dependency, props, projectDir)
}

func extractMavenDependencyList(raw []mavenDependencyXML, props map[string]string, projectDir string) []JavaDependency {
	deps := make([]JavaDependency, 0, len(raw))
	for _, dep := range raw {
		group := interpolateMavenProps(strings.TrimSpace(dep.GroupID), props, projectDir)
		artifact := interpolateMavenProps(strings.TrimSpace(dep.ArtifactID), props, projectDir)
		if group == "" && artifact == "" {
			continue
		}
		scope := strings.TrimSpace(dep.Scope)
		if scope == "" {
			scope = "compile"
		}
		sysPath := interpolateMavenProps(strings.TrimSpace(dep.SystemPath), props, projectDir)
		deps = append(deps, JavaDependency{
			GroupID:    group,
			ArtifactID: artifact,
			Version:    interpolateMavenProps(strings.TrimSpace(dep.Version), props, projectDir),
			Classifier: interpolateMavenProps(strings.TrimSpace(dep.Classifier), props, projectDir),
			Scope:      scope,
			Optional:   strings.EqualFold(strings.TrimSpace(dep.Optional), "true"),
			SystemPath: sysPath,
		})
	}
	return deps
}

var (
	gradleRootNamePattern   = regexp.MustCompile(`rootProject\.name[ \t]*=[ \t]*["']([^"']+)["']`)
	gradleIncludePattern    = regexp.MustCompile(`(?m)^[ \t]*include[ \t]*\(?([^)\r\n]+)\)?`)
	gradleStringLiteral     = regexp.MustCompile(`["']([^"']+)["']`)
	gradleDepLinePattern    = regexp.MustCompile(`(?m)^[ \t]*(implementation|api|compileOnly|runtimeOnly|testImplementation|testRuntimeOnly|testCompileOnly|annotationProcessor|kapt|ksp|providedCompile|providedRuntime)[ \t]*\(?[ \t]*["']([^"':]+):([^"':]+)(?::([^"']+))?["'][ \t]*\)?`)
	gradleMainClassPattern  = regexp.MustCompile(`mainClass(?:Name)?(?:\.set)?[ \t]*(?:=|\()[ \t]*["']([^"']+)["']`)
	gradleCustomTaskPattern = regexp.MustCompile(`(?m)^[ \t]*(?:tasks\.register(?:[ \t]*<[^>]+>)?[ \t]*\([ \t]*["']([A-Za-z0-9_-]+)["']|task[ \t]+([A-Za-z0-9_-]+)\b)`)
	gradleWarPluginPattern  = regexp.MustCompile(`(?m)(?:id\s*\(?\s*["']war["']\s*\)?|apply\s+plugin\s*:\s*["']war["']|\bwar\s*\{)`)
	gradleToolchainPattern  = regexp.MustCompile(`JavaLanguageVersion\.of\s*\(\s*["']?([0-9]+(?:\.[0-9]+)?)["']?\s*\)`)
	gradleCompatPattern     = regexp.MustCompile(`(?m)^\s*(?:sourceCompatibility|targetCompatibility)(?:\s*=\s*|\s+)(?:JavaVersion\.VERSION_([0-9_]+)|["']?([0-9]+(?:\.[0-9]+)?)["']?)`)
	gradleJvmTargetPattern  = regexp.MustCompile(`jvmTarget(?:\.set)?(?:\s*(?:=|\()\s*|\s+)(?:JvmTarget\.JVM_([0-9_]+)|["']([0-9]+(?:\.[0-9]+)?)["'])`)
)

func stripGradleComments(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	inSingle := false
	inDouble := false
	inBlock := false
	for i := 0; i < len(text); i++ {
		ch := text[i]
		if inBlock {
			if ch == '*' && i+1 < len(text) && text[i+1] == '/' {
				inBlock = false
				i++
			} else if ch == '\n' {
				b.WriteByte('\n')
			}
			continue
		}
		if inSingle {
			b.WriteByte(ch)
			if ch == '\\' && i+1 < len(text) {
				i++
				b.WriteByte(text[i])
			} else if ch == '\'' || ch == '\n' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			b.WriteByte(ch)
			if ch == '\\' && i+1 < len(text) {
				i++
				b.WriteByte(text[i])
			} else if ch == '"' || ch == '\n' {
				inDouble = false
			}
			continue
		}
		if ch == '/' && i+1 < len(text) {
			if text[i+1] == '/' {
				for i < len(text) && text[i] != '\n' {
					i++
				}
				if i < len(text) && text[i] == '\n' {
					b.WriteByte('\n')
				}
				continue
			}
			if text[i+1] == '*' {
				inBlock = true
				i++
				continue
			}
		}
		if ch == '\'' {
			inSingle = true
		} else if ch == '"' {
			inDouble = true
		}
		b.WriteByte(ch)
	}
	return b.String()
}

func parseGradleTargetJavaVersion(text string) (string, int) {
	cleaned := stripGradleComments(text)
	normalize := func(raw string) (string, int) {
		val := strings.ReplaceAll(strings.TrimSpace(raw), "_", ".")
		if major := parseJavaMajorVersion(val); major >= 5 && major <= 99 {
			return val, major
		}
		return "", 0
	}
	if m := gradleToolchainPattern.FindStringSubmatch(cleaned); len(m) > 1 {
		if val, major := normalize(m[1]); major > 0 {
			return val, major
		}
	}
	if m := gradleCompatPattern.FindStringSubmatch(cleaned); len(m) > 2 {
		raw := m[1]
		if raw == "" {
			raw = m[2]
		}
		if val, major := normalize(raw); major > 0 {
			return val, major
		}
	}
	if m := gradleJvmTargetPattern.FindStringSubmatch(cleaned); len(m) > 2 {
		raw := m[1]
		if raw == "" {
			raw = m[2]
		}
		if val, major := normalize(raw); major > 0 {
			return val, major
		}
	}
	return "", 0
}

// InspectGradleProject parses Gradle settings and build scripts read-only without executing Groovy/Kotlin.
func (f *Folder) InspectGradleProject() (*GradleProjectModel, error) {
	root, err := f.project.open()
	if err != nil {
		return nil, err
	}
	defer root.Close()

	var settingsFile, buildFile string
	for _, name := range []string{"settings.gradle.kts", "settings.gradle"} {
		if rootFileExists(root, name) {
			settingsFile = name
			break
		}
	}
	for _, name := range []string{"build.gradle.kts", "build.gradle"} {
		if rootFileExists(root, name) {
			buildFile = name
			break
		}
	}
	if settingsFile == "" && buildFile == "" {
		return nil, fs.ErrNotExist
	}

	model := &GradleProjectModel{
		RootName:         filepath.Base(f.Path),
		BuildFile:        buildFile,
		SettingsFile:     settingsFile,
		HasWrapper:       rootFileExists(root, "gradlew") || rootFileExists(root, "gradlew.bat"),
		IsolatedProjects: gradlePropertiesIsolatedProjects(root),
	}

	if settingsFile != "" {
		if data, readErr := readBoundedRootFile(root, settingsFile); readErr == nil {
			text := string(data)
			if match := gradleRootNamePattern.FindStringSubmatch(text); match != nil {
				model.RootName = strings.TrimSpace(match[1])
			}
			seenSub := make(map[string]bool)
			for _, lineMatch := range gradleIncludePattern.FindAllStringSubmatch(text, -1) {
				for _, lit := range gradleStringLiteral.FindAllStringSubmatch(lineMatch[1], -1) {
					raw := strings.TrimPrefix(strings.TrimSpace(lit[1]), ":")
					if raw == "" || seenSub[raw] {
						continue
					}
					seenSub[raw] = true
					rel := filepath.ToSlash(filepath.Clean(strings.ReplaceAll(raw, ":", "/")))
					if filepath.IsLocal(rel) {
						model.Subprojects = append(model.Subprojects, GradleSubproject{
							Name: ":" + raw,
							Path: rel,
						})
					}
				}
			}
		}
	}

	var customTasks []GradleTask
	if buildFile != "" {
		if data, readErr := readBoundedRootFile(root, buildFile); readErr == nil {
			text := string(data)
			if match := gradleMainClassPattern.FindStringSubmatch(text); match != nil {
				model.MainClass = strings.TrimSpace(match[1])
			}
			if javaVer, javaMajor := parseGradleTargetJavaVersion(text); javaMajor > 0 {
				model.TargetJavaVersion = javaVer
				model.TargetJavaMajor = javaMajor
			}
			if gradleWarPluginPattern.MatchString(text) {
				model.HasWarPlugin = true
				model.WarOutputDir = "build/libs"
			}
			for _, m := range gradleDepLinePattern.FindAllStringSubmatch(text, -1) {
				if m[1] == "annotationProcessor" || m[1] == "kapt" || m[1] == "ksp" {
					model.AnnotationProcessors = true
				}
				model.Dependencies = append(model.Dependencies, JavaDependency{
					Scope:      m[1],
					GroupID:    m[2],
					ArtifactID: m[3],
					Version:    m[4],
				})
			}
			standardNames := map[string]bool{
				"assemble": true, "build": true, "classes": true, "clean": true, "jar": true,
				"check": true, "test": true, "run": true, "war": true,
			}
			seenCustom := make(map[string]bool)
			for _, m := range gradleCustomTaskPattern.FindAllStringSubmatch(text, -1) {
				name := m[1]
				if name == "" {
					name = m[2]
				}
				if name == "" || standardNames[name] || seenCustom[name] {
					continue
				}
				seenCustom[name] = true
				customTasks = append(customTasks, GradleTask{Name: name, Group: "other"})
			}
		}
	}

	// Detect annotation-generated source directories (Gradle annotationProcessor / kapt / ksp).
	for _, genRel := range []string{
		"build/generated/sources/annotationProcessor/java/main",
		"build/generated/source/kapt/main",
		"build/generated/ksp/main/java",
	} {
		if rootDirExists(root, genRel) {
			model.GeneratedSourceDirs = append(model.GeneratedSourceDirs, genRel)
			model.AnnotationProcessors = true
		}
	}

	buildTasks := []GradleTask{
		{Name: "assemble", Group: "build", Description: "Assembles the outputs of this project."},
		{Name: "build", Group: "build", Description: "Assembles and tests this project."},
		{Name: "classes", Group: "build", Description: "Assembles main classes."},
		{Name: "clean", Group: "build", Description: "Deletes the build directory."},
		{Name: "jar", Group: "build", Description: "Assembles a jar archive containing the main classes."},
	}
	if model.HasWarPlugin {
		buildTasks = append(buildTasks, GradleTask{
			Name:        "war",
			Group:       "build",
			Description: "Generates a war archive with all the compiled classes, web-app content and libraries.",
		})
	}
	model.TaskGroups = []GradleTaskGroup{
		{
			Name:  "build",
			Tasks: buildTasks,
		},
		{
			Name: "verification",
			Tasks: []GradleTask{
				{Name: "check", Group: "verification", Description: "Runs all checks."},
				{Name: "test", Group: "verification", Description: "Runs the unit tests."},
			},
		},
		{
			Name: "application",
			Tasks: []GradleTask{
				{Name: "run", Group: "application", Description: "Runs this project as a JVM application."},
			},
		},
	}
	if len(customTasks) > 0 {
		model.TaskGroups = append(model.TaskGroups, GradleTaskGroup{Name: "other", Tasks: customTasks})
	}
	return model, nil
}

// ResolveJavaProjectClasspath inspects the project layout (Gradle, Maven, or plain Java)
// and resolves source roots, output directories, resources, and local JAR dependencies.
func (f *Folder) ResolveJavaProjectClasspath(opts JavaBuildOptions) (JavaClasspathLayout, error) {
	workingDirectory, err := f.taskDirectory(defaultJavaDir(opts.Directory))
	if err != nil {
		return JavaClasspathLayout{}, err
	}
	root, err := f.project.open()
	if err != nil {
		return JavaClasspathLayout{}, err
	}
	defer root.Close()

	baseRel := filepath.Clean(defaultJavaDir(opts.Directory))
	relJoin := func(parts ...string) string {
		all := append([]string{baseRel}, parts...)
		return filepath.ToSlash(filepath.Clean(filepath.Join(all...)))
	}

	layout := JavaClasspathLayout{BuildSystem: "java"}
	var deps []JavaDependency
	addUnique := func(dst *[]string, entry string) {
		if entry == "" || slices.Contains(*dst, entry) {
			return
		}
		*dst = append(*dst, entry)
	}
	if gradleModel, gErr := f.InspectGradleProject(); gErr == nil {
		layout.BuildSystem = "gradle"
		layout.MainOutputDir = filepath.Join(workingDirectory, "build", "classes", "java", "main")
		layout.TestOutputDir = filepath.Join(workingDirectory, "build", "classes", "java", "test")
		layout.ResolvedMainCls = gradleModel.MainClass
		deps = gradleModel.Dependencies
		for _, genRel := range gradleModel.GeneratedSourceDirs {
			genAbs := filepath.Join(workingDirectory, filepath.FromSlash(genRel))
			addUnique(&layout.GeneratedSourceDirs, genAbs)
		}
		for _, sub := range gradleModel.Subprojects {
			subClasses := filepath.Join(f.Path, filepath.FromSlash(sub.Path), "build", "classes", "java", "main")
			if info, statErr := os.Stat(subClasses); statErr == nil && info.IsDir() {
				addUnique(&layout.ModuleOutputDirs, subClasses)
				addUnique(&layout.MainClasspath, subClasses)
				addUnique(&layout.TestClasspath, subClasses)
			}
		}
	} else if mavenModel, mErr := f.InspectMavenProject(); mErr == nil {
		layout.BuildSystem = "maven"
		layout.SourceEncoding = mavenModel.SourceEncoding
		layout.MainOutputDir = filepath.Join(workingDirectory, "target", "classes")
		layout.TestOutputDir = filepath.Join(workingDirectory, "target", "test-classes")
		deps = append(deps, mavenModel.Dependencies...)
		if rootDirExists(root, relJoin("target", "generated-sources", "annotations")) {
			addUnique(&layout.GeneratedSourceDirs, filepath.Join(workingDirectory, "target", "generated-sources", "annotations"))
		}
		// Include multi-module Maven POM output directories, resources, and module dependencies.
		for _, mod := range mavenModel.Modules {
			modAbs := filepath.Join(f.Path, filepath.FromSlash(mod.Path))
			modClasses := filepath.Join(modAbs, "target", "classes")
			modRes := filepath.Join(modAbs, "src", "main", "resources")
			if info, statErr := os.Stat(modClasses); statErr == nil && info.IsDir() {
				addUnique(&layout.ModuleOutputDirs, modClasses)
				addUnique(&layout.MainClasspath, modClasses)
				addUnique(&layout.TestClasspath, modClasses)
			} else {
				// Record expected multi-module target/classes path even before first compile if module has sources.
				if modSrcInfo, srcErr := os.Stat(filepath.Join(modAbs, "src", "main", "java")); srcErr == nil && modSrcInfo.IsDir() {
					addUnique(&layout.ModuleOutputDirs, modClasses)
					addUnique(&layout.MainClasspath, modClasses)
					addUnique(&layout.TestClasspath, modClasses)
				}
			}
			if info, statErr := os.Stat(modRes); statErr == nil && info.IsDir() {
				addUnique(&layout.ResourceDirs, modRes)
			}
			deps = append(deps, mod.Dependencies...)
		}
	} else {
		layout.MainOutputDir = filepath.Join(workingDirectory, "out", "production")
		layout.TestOutputDir = filepath.Join(workingDirectory, "out", "test")
	}

	if strings.TrimSpace(opts.SourceEncoding) != "" {
		layout.SourceEncoding = strings.TrimSpace(opts.SourceEncoding)
	}

	if strings.TrimSpace(opts.OutputDir) != "" {
		outDir, pathErr := resolveJavaOutputDir(workingDirectory, opts.OutputDir)
		if pathErr != nil {
			return JavaClasspathLayout{}, pathErr
		}
		layout.MainOutputDir = outDir
	}
	if strings.TrimSpace(opts.TestOutputDir) != "" {
		testOut, pathErr := resolveJavaOutputDir(workingDirectory, opts.TestOutputDir)
		if pathErr != nil {
			return JavaClasspathLayout{}, pathErr
		}
		layout.TestOutputDir = testOut
	}

	if rootDirExists(root, relJoin("src", "main", "java")) {
		layout.MainSourceDirs = append(layout.MainSourceDirs, filepath.Join(workingDirectory, "src", "main", "java"))
	} else if rootDirExists(root, relJoin("src")) {
		layout.MainSourceDirs = append(layout.MainSourceDirs, filepath.Join(workingDirectory, "src"))
	}
	for _, genDir := range layout.GeneratedSourceDirs {
		addUnique(&layout.MainSourceDirs, genDir)
	}
	if rootDirExists(root, relJoin("src", "test", "java")) {
		layout.TestSourceDirs = append(layout.TestSourceDirs, filepath.Join(workingDirectory, "src", "test", "java"))
	}
	if rootDirExists(root, relJoin("src", "main", "resources")) {
		layout.ResourceDirs = append(layout.ResourceDirs, filepath.Join(workingDirectory, "src", "main", "resources"))
	}
	if rootDirExists(root, relJoin("src", "test", "resources")) {
		layout.TestResources = append(layout.TestResources, filepath.Join(workingDirectory, "src", "test", "resources"))
	}

	// Include local libs/*.jar if present.
	for _, libFolder := range []string{"libs", "lib"} {
		if entries, readErr := os.ReadDir(filepath.Join(workingDirectory, libFolder)); readErr == nil {
			for _, entry := range entries {
				if !entry.IsDir() && strings.HasSuffix(strings.ToLower(entry.Name()), ".jar") {
					jar := filepath.Join(workingDirectory, libFolder, entry.Name())
					addUnique(&layout.MainClasspath, jar)
					addUnique(&layout.TestClasspath, jar)
				}
			}
		}
	}

	// Include declared dependencies found in local Maven repository, Gradle cache, or system-scope JARs.
	userHome, _ := os.UserHomeDir()
	m2Repo := strings.TrimSpace(opts.MavenLocalRepository)
	if m2Repo == "" {
		m2Repo, _ = ResolveEffectiveMavenLocalRepository(f.Path, MavenExecutionSettings{})
	}
	if m2Repo == "" && userHome != "" {
		m2Repo = filepath.Join(userHome, ".m2", "repository")
	}
	gradleCache := strings.TrimSpace(opts.GradleUserHome)
	if gradleCache == "" {
		gradleCache = os.Getenv("GRADLE_USER_HOME")
	}
	if gradleCache == "" && userHome != "" {
		gradleCache = filepath.Join(userHome, ".gradle")
	}
	for _, dep := range deps {
		var jar string
		if strings.EqualFold(dep.Scope, "system") && strings.TrimSpace(dep.SystemPath) != "" {
			cand := strings.TrimSpace(dep.SystemPath)
			if !filepath.IsAbs(cand) {
				cand = filepath.Join(workingDirectory, cand)
			}
			cand = filepath.Clean(cand)
			if info, statErr := os.Stat(cand); statErr == nil && !info.IsDir() {
				jar = cand
			}
		}
		if jar == "" {
			jar = locateLocalDependencyJar(dep, m2Repo, gradleCache)
		}
		if jar == "" {
			continue
		}
		isTestScope := strings.HasPrefix(strings.ToLower(dep.Scope), "test")
		if !isTestScope {
			addUnique(&layout.MainClasspath, jar)
		}
		addUnique(&layout.TestClasspath, jar)
	}

	for _, extra := range opts.ExtraClasspath {
		extra = strings.TrimSpace(extra)
		if extra == "" {
			continue
		}
		if !filepath.IsAbs(extra) {
			extra = filepath.Join(workingDirectory, extra)
		}
		addUnique(&layout.MainClasspath, filepath.Clean(extra))
		addUnique(&layout.TestClasspath, filepath.Clean(extra))
	}

	return layout, nil
}

func locateLocalDependencyJar(dep JavaDependency, m2Repo, gradleUserHome string) string {
	if dep.GroupID == "" || dep.ArtifactID == "" || dep.Version == "" {
		return ""
	}
	if m2Repo != "" {
		groupParts := strings.Split(dep.GroupID, ".")
		parts := append([]string{m2Repo}, groupParts...)
		parts = append(parts, dep.ArtifactID, dep.Version, dep.ArtifactID+"-"+dep.Version+".jar")
		candidate := filepath.Join(parts...)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	if gradleUserHome != "" {
		base := filepath.Join(gradleUserHome, "caches", "modules-2", "files-2.1", dep.GroupID, dep.ArtifactID, dep.Version)
		if hashes, err := os.ReadDir(base); err == nil {
			jarName := dep.ArtifactID + "-" + dep.Version + ".jar"
			for _, h := range hashes {
				if !h.IsDir() {
					continue
				}
				candidate := filepath.Join(base, h.Name(), jarName)
				if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
					return candidate
				}
			}
		}
	}
	return ""
}

func resolveJavaOutputDir(workingDirectory, configured string) (string, error) {
	if strings.ContainsRune(configured, 0) {
		return "", fs.ErrInvalid
	}
	if filepath.IsAbs(configured) {
		return filepath.Clean(configured), nil
	}
	clean := filepath.Clean(configured)
	if !filepath.IsLocal(clean) {
		return "", errors.New("output directory must stay inside the project")
	}
	return filepath.Join(workingDirectory, clean), nil
}

func defaultJavaDir(dir string) string {
	if strings.TrimSpace(dir) == "" {
		return "."
	}
	return dir
}
