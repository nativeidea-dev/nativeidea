package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// DependencyBuildSystem identifies the JVM build tool analyzed by Dependency Analyzer.
type DependencyBuildSystem string

const (
	DependencyBuildSystemMaven  DependencyBuildSystem = "maven"
	DependencyBuildSystemGradle DependencyBuildSystem = "gradle"
)

// DependencyResolutionSource describes how a dependency graph was produced.
type DependencyResolutionSource string

const (
	DependencySourceMavenCLI     DependencyResolutionSource = "maven-cli"
	DependencySourceMavenPOM     DependencyResolutionSource = "maven-pom"
	DependencySourceGradleCLI    DependencyResolutionSource = "gradle-cli"
	DependencySourceGradleScript DependencyResolutionSource = "gradle-script"
)

const (
	defaultDependencyCLITimeout = 3 * time.Minute
	maxDependencyCLIOutputBytes = 32 << 20 // 32 MiB stdout cap
	maxDependencyCLIErrBytes    = 64 << 10 // 64 KiB stderr summary cap
)

// DependencyNode represents one edge/occurrence in a module's dependency tree.
type DependencyNode struct {
	ID              string
	ModuleID        string
	ModuleName      string
	BuildFile       string
	GroupID         string
	ArtifactID      string
	Version         string
	ResolvedVersion string
	Classifier      string
	Packaging       string
	Scope           string
	NormalizedScope string
	Optional        bool
	Omitted         bool
	OmittedReason   string // "conflict", "duplicate", "cycle", or ""
	Conflict        bool
	ConflictWinner  string
	ManagedFrom     string
	Direct          bool
	Depth           int
	ParentID        string
	Children        []string
	BuildFileLine   int
}

// Key returns the canonical group:artifact key (or artifact alone for project references).
func (n DependencyNode) Key() string {
	if n.GroupID == "" {
		return n.ArtifactID
	}
	return n.GroupID + ":" + n.ArtifactID
}

// EffectiveVersion returns the resolved winning version when present, otherwise the requested version.
func (n DependencyNode) EffectiveVersion() string {
	if n.ResolvedVersion != "" {
		return n.ResolvedVersion
	}
	return n.Version
}

// Coordinate returns group:artifact[:classifier][:version] using the effective version.
func (n DependencyNode) Coordinate() string {
	coord := n.Key()
	if n.Classifier != "" {
		coord += ":" + n.Classifier
	}
	if v := n.EffectiveVersion(); v != "" {
		coord += ":" + v
	}
	return coord
}

// RequestedCoordinate returns group:artifact[:classifier][:requestedVersion].
func (n DependencyNode) RequestedCoordinate() string {
	coord := n.Key()
	if n.Classifier != "" {
		coord += ":" + n.Classifier
	}
	if n.Version != "" {
		coord += ":" + n.Version
	}
	return coord
}

// DependencyModule represents one Maven module or Gradle subproject in the analysis result.
type DependencyModule struct {
	ID          string
	Name        string
	Path        string
	BuildFile   string
	BuildSystem DependencyBuildSystem
	Coordinate  string
	RootNodeIDs []string
}

// DependencyArtifactSummary aggregates all occurrences of a group:artifact across modules.
type DependencyArtifactSummary struct {
	Key               string
	GroupID           string
	ArtifactID        string
	ResolvedVersion   string
	RequestedVersions []string
	Scopes            []string
	RawScopes         []string
	ModuleIDs         []string
	HasConflict       bool
	HasDirect         bool
	OmittedCount      int
	OccurrenceIDs     []string
}

// Coordinate returns group:artifact[:resolvedVersion].
func (a DependencyArtifactSummary) Coordinate() string {
	if a.ResolvedVersion == "" {
		return a.Key
	}
	return a.Key + ":" + a.ResolvedVersion
}

// DependencyUsageChain traces one occurrence of a dependency back to its introducing module.
type DependencyUsageChain struct {
	ID               string
	ModuleID         string
	ModuleName       string
	BuildFile        string
	BuildFileLine    int
	DirectNodeID     string
	DirectGroupID    string
	DirectArtifactID string
	DirectCoordinate string
	TargetNodeID     string
	RequestedVersion string
	ResolvedVersion  string
	Scope            string
	NormalizedScope  string
	Conflict         bool
	Omitted          bool
	OmittedReason    string
	// Path is ordered from the selected target node upward through each parent to the direct dependency.
	Path []DependencyNode
}

// DependencyAnalysisResult holds the unified Maven or Gradle dependency graph.
type DependencyAnalysisResult struct {
	BuildSystem     DependencyBuildSystem
	Source          DependencyResolutionSource
	FallbackReason  string
	Modules         []DependencyModule
	Nodes           []DependencyNode
	NodeByID        map[string]int
	Artifacts       []DependencyArtifactSummary
	AvailableScopes []string
	ConflictCount   int
	BuildFiles      []string
	GeneratedAt     time.Time
}

// AnalyzeDependenciesOptions configures Maven or Gradle dependency analysis.
type AnalyzeDependenciesOptions struct {
	BuildSystem     DependencyBuildSystem
	MavenSettings   MavenExecutionSettings
	GradleSettings  GradleExecutionSettings
	JDKHome         string
	OutputEncoding  string
	SkipCLI         bool
	LinkedMavenPOMs []string
	// CLITimeout overrides the default CLI timeout when > 0.
	CLITimeout time.Duration
	// MaxCLIOutputBytes overrides the default stdout capture limit when > 0.
	MaxCLIOutputBytes int
}

// Node finds a dependency node by its ID.
func (r *DependencyAnalysisResult) Node(id string) (DependencyNode, bool) {
	if r == nil || id == "" {
		return DependencyNode{}, false
	}
	if idx, ok := r.NodeByID[id]; ok && idx >= 0 && idx < len(r.Nodes) {
		return r.Nodes[idx], true
	}
	return DependencyNode{}, false
}

// Module finds a module by its ID.
func (r *DependencyAnalysisResult) Module(id string) (DependencyModule, bool) {
	if r == nil || id == "" {
		return DependencyModule{}, false
	}
	for _, m := range r.Modules {
		if m.ID == id {
			return m, true
		}
	}
	return DependencyModule{}, false
}

// UsagesForArtifact builds reverse usage chains for every occurrence of artifactKey
// matching the optional moduleID and normalizedScope filters.
func (r *DependencyAnalysisResult) UsagesForArtifact(artifactKey, moduleID, normalizedScope string) []DependencyUsageChain {
	if r == nil || artifactKey == "" {
		return nil
	}
	var chains []DependencyUsageChain
	for _, node := range r.Nodes {
		if node.Key() != artifactKey {
			continue
		}
		if moduleID != "" && node.ModuleID != moduleID {
			continue
		}
		if normalizedScope != "" && node.NormalizedScope != normalizedScope {
			continue
		}
		if chain, ok := r.usageChainForNode(node); ok {
			chains = append(chains, chain)
		}
	}
	slices.SortStableFunc(chains, func(a, b DependencyUsageChain) int {
		if a.Conflict != b.Conflict {
			if a.Conflict {
				return -1
			}
			return 1
		}
		if c := strings.Compare(strings.ToLower(a.ModuleName), strings.ToLower(b.ModuleName)); c != 0 {
			return c
		}
		if len(a.Path) != len(b.Path) {
			return len(a.Path) - len(b.Path)
		}
		return strings.Compare(a.ID, b.ID)
	})
	return chains
}

// UsageForNode builds the reverse usage chain for a specific node ID.
func (r *DependencyAnalysisResult) UsageForNode(nodeID string) (DependencyUsageChain, bool) {
	node, ok := r.Node(nodeID)
	if !ok {
		return DependencyUsageChain{}, false
	}
	return r.usageChainForNode(node)
}

func (r *DependencyAnalysisResult) usageChainForNode(target DependencyNode) (DependencyUsageChain, bool) {
	var path []DependencyNode
	seen := make(map[string]bool)
	cur := target
	for {
		if seen[cur.ID] {
			break
		}
		seen[cur.ID] = true
		path = append(path, cur)
		if cur.ParentID == "" {
			break
		}
		parent, ok := r.Node(cur.ParentID)
		if !ok {
			break
		}
		cur = parent
	}
	direct := path[len(path)-1]
	mod, _ := r.Module(target.ModuleID)
	buildFile := direct.BuildFile
	if buildFile == "" {
		buildFile = mod.BuildFile
	}
	line := direct.BuildFileLine
	if line == 0 {
		line = target.BuildFileLine
	}
	return DependencyUsageChain{
		ID:               "usage:" + target.ID,
		ModuleID:         target.ModuleID,
		ModuleName:       target.ModuleName,
		BuildFile:        buildFile,
		BuildFileLine:    line,
		DirectNodeID:     direct.ID,
		DirectGroupID:    direct.GroupID,
		DirectArtifactID: direct.ArtifactID,
		DirectCoordinate: direct.Coordinate(),
		TargetNodeID:     target.ID,
		RequestedVersion: target.Version,
		ResolvedVersion:  target.EffectiveVersion(),
		Scope:            target.Scope,
		NormalizedScope:  target.NormalizedScope,
		Conflict:         target.Conflict,
		Omitted:          target.Omitted,
		OmittedReason:    target.OmittedReason,
		Path:             path,
	}, true
}

// AnalyzeDependencies resolves the project's Maven or Gradle dependency graph.
// It prefers CLI resolution (mvn dependency:tree -Dverbose or ./gradlew dependencies)
// when the project is trusted and the tool is available, falling back to read-only
// POM / Gradle build-script parsing when untrusted, offline, or when the CLI fails.
func (f *Folder) AnalyzeDependencies(ctx context.Context, opts AnalyzeDependenciesOptions) (*DependencyAnalysisResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	buildSystem := opts.BuildSystem
	if buildSystem == "" {
		switch {
		case f.HasMavenProject():
			buildSystem = DependencyBuildSystemMaven
		case f.HasGradleProject():
			buildSystem = DependencyBuildSystemGradle
		default:
			return nil, fs.ErrNotExist
		}
	}

	switch buildSystem {
	case DependencyBuildSystemMaven:
		return f.analyzeMavenDependencies(ctx, opts)
	case DependencyBuildSystemGradle:
		return f.analyzeGradleDependencies(ctx, opts)
	default:
		return nil, fs.ErrInvalid
	}
}

// readJavaVersionFromReleaseOnly reads JAVA_VERSION purely from the JDK's release
// file without executing `java -version`, keeping Restricted Mode and SkipCLI
// strictly free of external subprocesses.
func readJavaVersionFromReleaseOnly(home string) string {
	home = strings.TrimSpace(home)
	if home == "" || strings.ContainsRune(home, 0) {
		return ""
	}
	expanded, err := expandJavaHomePath(home)
	if err != nil {
		return ""
	}
	home = filepath.Clean(expanded)
	if version, _ := readJavaReleaseFile(filepath.Join(home, "release")); version != "" {
		return version
	}
	if version, _ := readJavaReleaseFile(filepath.Join(home, "Contents", "Home", "release")); version != "" {
		return version
	}
	return ""
}

func (f *Folder) analyzeMavenDependencies(ctx context.Context, opts AnalyzeDependenciesOptions) (*DependencyAnalysisResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	trustErr := f.RequireTrust()
	jdkVersion := ""
	if opts.JDKHome != "" {
		if !opts.SkipCLI && trustErr == nil {
			if sdk, err := ValidateJavaSDK(opts.JDKHome); err == nil {
				jdkVersion = sdk.Version
			}
		} else {
			jdkVersion = readJavaVersionFromReleaseOnly(opts.JDKHome)
		}
	}
	actCtx := DefaultMavenProfileActivationContext(f.Path, jdkVersion, opts.MavenSettings.ActiveProfiles)
	model, modelErr := f.InspectMavenProjectWithOptions(actCtx, opts.MavenSettings)

	var fallbackReason string
	if !opts.SkipCLI {
		if trustErr != nil {
			fallbackReason = trustErr.Error()
		} else {
			res, cliErr := f.analyzeMavenViaCLI(ctx, opts, model)
			if cliErr == nil && res != nil && len(res.Modules) > 0 {
				f.enrichBuildFileLines(res)
				finalizeDependencyAnalysis(res)
				return res, nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if cliErr != nil {
				fallbackReason = cliErr.Error()
			}
		}
	}

	var linked []*MavenProjectModel
	rootPOM := filepath.Clean(filepath.Join(f.Path, "pom.xml"))
	for _, pomPath := range opts.LinkedMavenPOMs {
		clean := filepath.Clean(strings.TrimSpace(pomPath))
		if clean == "" || clean == rootPOM {
			continue
		}
		extCtx := DefaultMavenProfileActivationContext(filepath.Dir(clean), jdkVersion, opts.MavenSettings.ActiveProfiles)
		if extModel, extErr := InspectMavenPOMFile(clean, extCtx, opts.MavenSettings); extErr == nil && extModel != nil {
			linked = append(linked, extModel)
		}
	}

	if modelErr != nil && len(linked) == 0 {
		return nil, modelErr
	}
	res := f.buildMavenPOMFallback(model, linked, fallbackReason)
	f.enrichBuildFileLines(res)
	finalizeDependencyAnalysis(res)
	return res, nil
}

func dependencyCLICaps(opts AnalyzeDependenciesOptions) (time.Duration, int) {
	timeout := opts.CLITimeout
	if timeout <= 0 {
		timeout = defaultDependencyCLITimeout
	}
	limit := opts.MaxCLIOutputBytes
	if limit <= 0 {
		limit = maxDependencyCLIOutputBytes
	}
	return timeout, limit
}

func withDependencyCLITimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= timeout {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, timeout)
}

func summarizeStderr(stderr string) string {
	for _, raw := range strings.Split(stripANSI(stderr), "\n") {
		line := strings.TrimSpace(raw)
		if line != "" {
			if len(line) > 200 {
				return line[:200] + "…"
			}
			return line
		}
	}
	return ""
}

func (f *Folder) analyzeMavenViaCLI(ctx context.Context, opts AnalyzeDependenciesOptions, model *MavenProjectModel) (*DependencyAnalysisResult, error) {
	if err := f.RequireTrust(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	timeout, maxOut := dependencyCLICaps(opts)
	cliCtx, cliCancel := withDependencyCLITimeout(ctx, timeout)
	defer cliCancel()

	settings := opts.MavenSettings
	// Force single-threaded reactor so `[INFO]` dependency tree output never interleaves across modules.
	settings.Threads = ""
	if strings.TrimSpace(settings.RunnerJRE) == "" && strings.TrimSpace(opts.JDKHome) != "" {
		settings.RunnerJRE = opts.JDKHome
	}

	var stdoutBuf, stderrBuf strings.Builder
	outputExceeded := false
	args := []string{"dependency:tree", "-Dverbose", "-B"}
	err := f.RunMaven(cliCtx, settings, "mvn", args, ".", nil, opts.OutputEncoding, func(ev GoEvent) {
		if ev.Action != "output" || ev.Output == "" {
			return
		}
		if ev.Stream == GoStderr {
			if stderrBuf.Len() < maxDependencyCLIErrBytes {
				remain := maxDependencyCLIErrBytes - stderrBuf.Len()
				chunk := ev.Output
				if len(chunk) > remain {
					chunk = chunk[:remain]
				}
				stderrBuf.WriteString(chunk)
			}
			return
		}
		if stdoutBuf.Len()+len(ev.Output) > maxOut {
			if !outputExceeded {
				outputExceeded = true
				cliCancel()
			}
			return
		}
		stdoutBuf.WriteString(ev.Output)
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if outputExceeded {
		return nil, fmt.Errorf("maven dependency:tree output exceeded %d byte limit", maxOut)
	}
	if errors.Is(cliCtx.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("maven dependency:tree timed out after %s", timeout)
	}
	parsed := ParseMavenDependencyTreeOutput(stdoutBuf.String(), model)
	if len(parsed.Modules) == 0 {
		if err != nil {
			if detail := summarizeStderr(stderrBuf.String()); detail != "" {
				return nil, fmt.Errorf("%w: %s", err, detail)
			}
			return nil, err
		}
		return nil, errors.New("maven dependency:tree returned no dependency graph")
	}
	parsed.Source = DependencySourceMavenCLI
	return parsed, nil
}

func (f *Folder) analyzeGradleDependencies(ctx context.Context, opts AnalyzeDependenciesOptions) (*DependencyAnalysisResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	model, modelErr := f.InspectGradleProject()

	var fallbackReason string
	if !opts.SkipCLI {
		if trustErr := f.RequireTrust(); trustErr != nil {
			fallbackReason = trustErr.Error()
		} else {
			res, cliErr := f.analyzeGradleViaCLI(ctx, opts, model)
			if cliErr == nil && res != nil && len(res.Modules) > 0 {
				f.enrichBuildFileLines(res)
				finalizeDependencyAnalysis(res)
				return res, nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if cliErr != nil {
				fallbackReason = cliErr.Error()
			}
		}
	}

	if modelErr != nil {
		return nil, modelErr
	}
	res := f.buildGradleScriptFallback(model, fallbackReason)
	f.enrichBuildFileLines(res)
	finalizeDependencyAnalysis(res)
	return res, nil
}

func (f *Folder) analyzeGradleViaCLI(ctx context.Context, opts AnalyzeDependenciesOptions, model *GradleProjectModel) (*DependencyAnalysisResult, error) {
	if err := f.RequireTrust(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	timeout, maxOut := dependencyCLICaps(opts)
	cliCtx, cliCancel := withDependencyCLITimeout(ctx, timeout)
	defer cliCancel()

	settings := opts.GradleSettings
	if strings.TrimSpace(settings.JVM) == "" && strings.TrimSpace(opts.JDKHome) != "" {
		settings.JVM = opts.JDKHome
	}
	tasks := []string{"dependencies"}
	if model != nil {
		for _, sub := range model.Subprojects {
			name := strings.TrimRight(strings.TrimSpace(sub.Name), ":")
			if name == "" {
				continue
			}
			if !strings.HasPrefix(name, ":") {
				name = ":" + name
			}
			tasks = append(tasks, name+":dependencies")
		}
	}
	args := append(tasks, "--console=plain")
	var stdoutBuf, stderrBuf strings.Builder
	outputExceeded := false
	err := f.RunGradle(cliCtx, settings, "gradle", args, ".", nil, opts.OutputEncoding, func(ev GoEvent) {
		if ev.Action != "output" || ev.Output == "" {
			return
		}
		if ev.Stream == GoStderr {
			if stderrBuf.Len() < maxDependencyCLIErrBytes {
				remain := maxDependencyCLIErrBytes - stderrBuf.Len()
				chunk := ev.Output
				if len(chunk) > remain {
					chunk = chunk[:remain]
				}
				stderrBuf.WriteString(chunk)
			}
			return
		}
		if stdoutBuf.Len()+len(ev.Output) > maxOut {
			if !outputExceeded {
				outputExceeded = true
				cliCancel()
			}
			return
		}
		stdoutBuf.WriteString(ev.Output)
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if outputExceeded {
		return nil, fmt.Errorf("gradle dependencies output exceeded %d byte limit", maxOut)
	}
	if errors.Is(cliCtx.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("gradle dependencies timed out after %s", timeout)
	}
	parsed := ParseGradleDependenciesOutput(stdoutBuf.String(), model)
	if len(parsed.Modules) == 0 {
		if err != nil {
			if detail := summarizeStderr(stderrBuf.String()); detail != "" {
				return nil, fmt.Errorf("%w: %s", err, detail)
			}
			return nil, err
		}
		return nil, errors.New("gradle dependencies returned no dependency graph")
	}
	parsed.Source = DependencySourceGradleCLI
	return parsed, nil
}

var (
	depAnsiEscapePattern   = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)
	mavenTreeHeaderRegex   = regexp.MustCompile(`---\s+[^:]*dependency[^:]*:[^:]+:tree\b.*@\s+(.+?)\s+---`)
	gradleTaskHeaderRe     = regexp.MustCompile(`^>\s+Task\s+(:?[^:\s]+(?::[^:\s]+)*):dependencies\b|^>\s+Task\s+:dependencies\b`)
	gradleRootProjectHdrRe = regexp.MustCompile(`^Root project\s+'([^']*)'`)
	gradleSubprojectHdrRe  = regexp.MustCompile(`^Project\s+'([^']+)'`)
	gradleConfigHdrRe      = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_.-]*)(?:\s+-\s+(.*))?$`)
	gradleMapDepPattern    = regexp.MustCompile(`(?m)^[ \t]*(implementation|api|compileOnly|runtimeOnly|testImplementation|testRuntimeOnly|testCompileOnly|annotationProcessor|kapt|ksp|providedCompile|providedRuntime)\b[^\r\n]*\bgroup[ \t]*[:=][ \t]*["']([^"']+)["'][^\r\n]*\bname[ \t]*[:=][ \t]*["']([^"']+)["'](?:[^\r\n]*\bversion[ \t]*[:=][ \t]*["']([^"']+)["'])?`)
	validDepCoordPartRe    = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

func stripANSI(s string) string {
	return depAnsiEscapePattern.ReplaceAllString(s, "")
}

// ValidateDependencyCoordinatePart reports whether part is a safe Maven/Gradle groupId or artifactId token.
func ValidateDependencyCoordinatePart(part string) bool {
	return validDepCoordPartRe.MatchString(part)
}

// NormalizeDependencyScope maps Maven scopes and Gradle configurations to unified scope buckets.
func NormalizeDependencyScope(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "", "compile", "api", "implementation", "compileclasspath", "compileelements", "apielements":
		return "compile"
	case "runtime", "runtimeonly", "runtimeclasspath", "runtimeelements":
		return "runtime"
	case "test", "testcompile", "testruntime", "testimplementation", "testruntimeonly", "testcompileonly", "testcompileclasspath", "testruntimeclasspath":
		return "test"
	case "provided", "compileonly", "providedcompile", "providedruntime", "annotationprocessor", "kapt", "ksp":
		return "provided"
	case "system":
		return "system"
	}
	switch {
	case strings.Contains(s, "test"):
		return "test"
	case strings.Contains(s, "runtime"):
		return "runtime"
	case strings.Contains(s, "compile") || strings.Contains(s, "api") || strings.Contains(s, "implementation"):
		return "compile"
	case strings.Contains(s, "annotation") || strings.Contains(s, "provided") || strings.Contains(s, "kapt") || strings.Contains(s, "ksp"):
		return "provided"
	default:
		return s
	}
}

// ParseMavenDependencyTreeOutput parses `mvn dependency:tree -Dverbose` output into a unified analysis result.
func ParseMavenDependencyTreeOutput(output string, model *MavenProjectModel) *DependencyAnalysisResult {
	res := &DependencyAnalysisResult{
		BuildSystem: DependencyBuildSystemMaven,
		Source:      DependencySourceMavenCLI,
		NodeByID:    make(map[string]int),
		GeneratedAt: time.Now(),
	}

	type mavenModInfo struct {
		id, name, path, buildFile string
	}
	knownByKey := make(map[string]mavenModInfo)
	if model != nil {
		rootInfo := mavenModInfo{
			id:        ".",
			name:      depFirstNonEmpty(model.RootName, model.ArtifactID, "root"),
			path:      "",
			buildFile: "pom.xml",
		}
		if model.ArtifactID != "" {
			knownByKey[strings.ToLower(model.ArtifactID)] = rootInfo
		}
		if model.RootName != "" {
			knownByKey[strings.ToLower(model.RootName)] = rootInfo
		}
		var walk func(mods []MavenModule)
		walk = func(mods []MavenModule) {
			for _, m := range mods {
				info := mavenModInfo{
					id:        m.Path,
					name:      depFirstNonEmpty(m.Name, m.ArtifactID, filepath.Base(m.Path)),
					path:      m.Path,
					buildFile: filepath.ToSlash(filepath.Join(m.Path, "pom.xml")),
				}
				if m.ArtifactID != "" {
					knownByKey[strings.ToLower(m.ArtifactID)] = info
				}
				if m.Name != "" {
					knownByKey[strings.ToLower(m.Name)] = info
				}
				knownByKey[strings.ToLower(filepath.Base(m.Path))] = info
				walk(m.Submodules)
			}
		}
		walk(model.Modules)
	}

	currentModIdx := -1
	pendingHeaderName := ""
	var stack []string
	nodeSeq := 0

	ensureModule := func(modCoord, headerName string) int {
		parts := strings.Split(modCoord, ":")
		artifact := headerName
		if len(parts) >= 2 && parts[1] != "" {
			artifact = parts[1]
		}
		info, ok := knownByKey[strings.ToLower(strings.TrimSpace(artifact))]
		if !ok && headerName != "" {
			info, ok = knownByKey[strings.ToLower(strings.TrimSpace(headerName))]
		}
		if !ok {
			id := strings.TrimSpace(artifact)
			if id == "" {
				id = "module-" + strconv.Itoa(len(res.Modules))
			}
			buildFile := "pom.xml"
			if len(res.Modules) > 0 {
				buildFile = id + "/pom.xml"
			}
			info = mavenModInfo{
				id:        id,
				name:      depFirstNonEmpty(headerName, artifact, id),
				path:      "",
				buildFile: buildFile,
			}
		}
		for i, existing := range res.Modules {
			if existing.ID == info.id {
				if existing.Coordinate == "" {
					res.Modules[i].Coordinate = modCoord
				}
				return i
			}
		}
		res.Modules = append(res.Modules, DependencyModule{
			ID:          info.id,
			Name:        info.name,
			Path:        info.path,
			BuildFile:   info.buildFile,
			BuildSystem: DependencyBuildSystemMaven,
			Coordinate:  modCoord,
		})
		return len(res.Modules) - 1
	}

	for _, rawLine := range strings.Split(stripANSI(output), "\n") {
		line := strings.TrimRight(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		body := line
		if idx := strings.Index(line, "[INFO]"); idx >= 0 {
			body = line[idx+len("[INFO]"):]
			if strings.HasPrefix(body, " ") {
				body = body[1:]
			}
		} else if strings.HasPrefix(trimmed, "[WARNING]") || strings.HasPrefix(trimmed, "[ERROR]") {
			continue
		}

		if m := mavenTreeHeaderRegex.FindStringSubmatch(body); len(m) > 1 {
			pendingHeaderName = strings.TrimSpace(m[1])
			currentModIdx = -1
			stack = nil
			continue
		}

		depth, payload, isBranch := parseMavenTreeLinePrefix(body)
		if isBranch {
			if currentModIdx < 0 {
				currentModIdx = ensureModule("", pendingHeaderName)
			}
			mod := &res.Modules[currentModIdx]
			node, ok := parseMavenDependencyPayload(payload)
			if !ok {
				continue
			}
			nodeSeq++
			node.ID = fmt.Sprintf("mvn:%s:%d", mod.ID, nodeSeq)
			node.ModuleID = mod.ID
			node.ModuleName = mod.Name
			node.BuildFile = mod.BuildFile
			node.Depth = depth
			node.Direct = depth == 0

			if depth == 0 {
				mod.RootNodeIDs = append(mod.RootNodeIDs, node.ID)
			} else if depth-1 < len(stack) {
				parentID := stack[depth-1]
				node.ParentID = parentID
				if pIdx, exists := res.NodeByID[parentID]; exists {
					res.Nodes[pIdx].Children = append(res.Nodes[pIdx].Children, node.ID)
				}
			}

			if depth < len(stack) {
				stack = stack[:depth]
			}
			stack = append(stack, node.ID)

			res.NodeByID[node.ID] = len(res.Nodes)
			res.Nodes = append(res.Nodes, node)
			continue
		}

		cleanBody := strings.TrimSpace(body)
		if looksLikeMavenRootCoordinate(cleanBody) {
			currentModIdx = ensureModule(cleanBody, pendingHeaderName)
			pendingHeaderName = ""
			stack = nil
		}
	}

	finalizeDependencyAnalysis(res)
	return res
}

func parseMavenTreeLinePrefix(body string) (depth int, payload string, ok bool) {
	i := 0
	for i < len(body) {
		switch {
		case strings.HasPrefix(body[i:], "+- "), strings.HasPrefix(body[i:], `\- `):
			return depth, strings.TrimSpace(body[i+3:]), true
		case strings.HasPrefix(body[i:], "├── "):
			return depth, strings.TrimSpace(body[i+len("├── "):]), true
		case strings.HasPrefix(body[i:], "└── "):
			return depth, strings.TrimSpace(body[i+len("└── "):]), true
		case strings.HasPrefix(body[i:], "│   "):
			depth++
			i += len("│   ")
		case strings.HasPrefix(body[i:], "|   "):
			depth++
			i += 4
		case strings.HasPrefix(body[i:], "│  "):
			depth++
			i += len("│  ")
		case strings.HasPrefix(body[i:], "|  "), strings.HasPrefix(body[i:], "   "):
			depth++
			i += 3
		default:
			return 0, "", false
		}
	}
	return 0, "", false
}

func looksLikeMavenRootCoordinate(s string) bool {
	if s == "" || strings.ContainsAny(s, " \t()/\\") {
		return false
	}
	parts := strings.Split(s, ":")
	if len(parts) < 4 || len(parts) > 5 {
		return false
	}
	return parts[0] != "" && parts[1] != "" && parts[2] != "" && parts[3] != ""
}

func parseMavenDependencyPayload(payload string) (DependencyNode, bool) {
	s := strings.TrimSpace(payload)
	if s == "" {
		return DependencyNode{}, false
	}

	var node DependencyNode
	var noteGroups []string

	// Omitted entries in `mvn dependency:tree -Dverbose` are wrapped in outer parentheses:
	//   (org.slf4j:slf4j-api:jar:1.7.36:compile - omitted for conflict with 2.0.9)
	//   (org.slf4j:slf4j-api:jar:1.7.36:compile - omitted for conflict with 2.0.9; version managed from 1.7.30)
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") && matchingOuterParen(s) {
		inner := strings.TrimSpace(s[1 : len(s)-1])
		if coordPart, notePart, hasNote := strings.Cut(inner, " - "); hasNote {
			s = strings.TrimSpace(coordPart)
			noteGroups = append(noteGroups, strings.TrimSpace(notePart))
		} else {
			s = inner
		}
		node.Omitted = true
	}

	// Extract all trailing parenthetical groups, e.g.:
	//   org.example:foo:jar:2.0:compile (optional) (version managed from 1.0)
	for strings.HasSuffix(s, ")") {
		openIdx := lastBalancedParenOpen(s)
		if openIdx <= 0 || s[openIdx-1] != ' ' {
			break
		}
		note := strings.TrimSpace(s[openIdx+1 : len(s)-1])
		if note != "" {
			noteGroups = append(noteGroups, note)
		}
		s = strings.TrimSpace(s[:openIdx])
	}

	parts := strings.Split(s, ":")
	switch len(parts) {
	case 4:
		node.GroupID = parts[0]
		node.ArtifactID = parts[1]
		node.Packaging = parts[2]
		node.Version = parts[3]
		node.Scope = "compile"
	case 5:
		node.GroupID = parts[0]
		node.ArtifactID = parts[1]
		node.Packaging = parts[2]
		node.Version = parts[3]
		node.Scope = parts[4]
	case 6:
		node.GroupID = parts[0]
		node.ArtifactID = parts[1]
		node.Packaging = parts[2]
		node.Classifier = parts[3]
		node.Version = parts[4]
		node.Scope = parts[5]
	default:
		return DependencyNode{}, false
	}
	if node.GroupID == "" || node.ArtifactID == "" {
		return DependencyNode{}, false
	}
	if node.Scope == "" {
		node.Scope = "compile"
	}
	node.NormalizedScope = NormalizeDependencyScope(node.Scope)
	node.ResolvedVersion = node.Version

	var conflictWinner string
	var managedFrom string
	for _, group := range noteGroups {
		for _, segment := range strings.Split(group, ";") {
			seg := strings.TrimSpace(segment)
			lower := strings.ToLower(seg)
			switch {
			case lower == "optional":
				node.Optional = true
			case strings.Contains(lower, "omitted for conflict with "):
				idx := strings.Index(lower, "omitted for conflict with ")
				winner := strings.TrimSpace(seg[idx+len("omitted for conflict with "):])
				winner = strings.TrimRight(winner, ")")
				node.Omitted = true
				node.OmittedReason = "conflict"
				node.Conflict = true
				if winner != "" {
					conflictWinner = winner
				}
			case strings.Contains(lower, "omitted for duplicate"):
				node.Omitted = true
				if node.OmittedReason == "" {
					node.OmittedReason = "duplicate"
				}
			case strings.Contains(lower, "omitted for cycle"):
				node.Omitted = true
				if node.OmittedReason == "" {
					node.OmittedReason = "cycle"
				}
			case strings.Contains(lower, "version managed from "):
				idx := strings.Index(lower, "version managed from ")
				from := strings.TrimSpace(seg[idx+len("version managed from "):])
				from = strings.TrimRight(from, ")")
				if from != "" {
					managedFrom = from
				}
			}
		}
	}

	if managedFrom != "" {
		node.ManagedFrom = managedFrom
		if managedFrom != node.Version {
			node.Conflict = true
			if node.ConflictWinner == "" {
				node.ConflictWinner = node.Version
			}
		}
	}
	// `omitted for conflict with <winner>` always takes precedence over `version managed from`.
	if conflictWinner != "" {
		node.Conflict = true
		node.ConflictWinner = conflictWinner
		node.ResolvedVersion = conflictWinner
	}

	return node, true
}

func matchingOuterParen(s string) bool {
	if len(s) < 2 || s[0] != '(' || s[len(s)-1] != ')' {
		return false
	}
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 && i < len(s)-1 {
				return false
			}
		}
	}
	return depth == 0
}

func lastBalancedParenOpen(s string) int {
	if !strings.HasSuffix(s, ")") {
		return -1
	}
	depth := 0
	for i := len(s) - 1; i >= 0; i-- {
		switch s[i] {
		case ')':
			depth++
		case '(':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// ParseGradleDependenciesOutput parses `./gradlew dependencies` output into a unified analysis result.
func ParseGradleDependenciesOutput(output string, model *GradleProjectModel) *DependencyAnalysisResult {
	res := &DependencyAnalysisResult{
		BuildSystem: DependencyBuildSystemGradle,
		Source:      DependencySourceGradleCLI,
		NodeByID:    make(map[string]int),
		GeneratedAt: time.Now(),
	}

	type gradleModInfo struct {
		id, name, path, buildFile string
	}
	rootBuildFile := "build.gradle"
	rootName := "root"
	if model != nil {
		if model.BuildFile != "" {
			rootBuildFile = model.BuildFile
		}
		if model.RootName != "" {
			rootName = model.RootName
		}
	}
	knownByKey := map[string]gradleModInfo{
		":":                       {id: ".", name: rootName, path: "", buildFile: rootBuildFile},
		".":                       {id: ".", name: rootName, path: "", buildFile: rootBuildFile},
		strings.ToLower(rootName): {id: ".", name: rootName, path: "", buildFile: rootBuildFile},
	}
	if model != nil {
		for _, sub := range model.Subprojects {
			bf := filepath.ToSlash(filepath.Join(sub.Path, "build.gradle"))
			if strings.HasSuffix(rootBuildFile, ".kts") {
				bf = filepath.ToSlash(filepath.Join(sub.Path, "build.gradle.kts"))
			}
			info := gradleModInfo{
				id:        sub.Name,
				name:      sub.Name,
				path:      sub.Path,
				buildFile: bf,
			}
			knownByKey[strings.ToLower(sub.Name)] = info
			knownByKey[strings.ToLower(strings.TrimPrefix(sub.Name, ":"))] = info
			knownByKey[strings.ToLower(sub.Path)] = info
		}
	}

	currentModIdx := -1
	currentConfig := ""
	ignoringConfig := false
	var stack []string
	nodeSeq := 0

	ensureModule := func(rawName string, isRoot bool) int {
		var info gradleModInfo
		if isRoot || rawName == "" || rawName == ":" || rawName == "." {
			info = knownByKey["."]
			if isRoot && strings.TrimSpace(rawName) != "" && (info.name == "root" || info.name == "") {
				info.name = strings.TrimSpace(rawName)
			}
		} else {
			key := strings.ToLower(strings.TrimSpace(rawName))
			var ok bool
			info, ok = knownByKey[key]
			if !ok {
				clean := strings.Trim(strings.TrimSpace(rawName), ":")
				rel := filepath.ToSlash(strings.ReplaceAll(clean, ":", "/"))
				bf := filepath.ToSlash(filepath.Join(rel, "build.gradle"))
				if strings.HasSuffix(rootBuildFile, ".kts") {
					bf = filepath.ToSlash(filepath.Join(rel, "build.gradle.kts"))
				}
				info = gradleModInfo{
					id:        ":" + clean,
					name:      ":" + clean,
					path:      rel,
					buildFile: bf,
				}
			}
		}
		for i, existing := range res.Modules {
			if existing.ID == info.id {
				return i
			}
		}
		res.Modules = append(res.Modules, DependencyModule{
			ID:          info.id,
			Name:        info.name,
			Path:        info.path,
			BuildFile:   info.buildFile,
			BuildSystem: DependencyBuildSystemGradle,
		})
		return len(res.Modules) - 1
	}

	for _, rawLine := range strings.Split(stripANSI(output), "\n") {
		line := strings.TrimRight(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			stack = nil
			continue
		}
		if strings.HasPrefix(trimmed, "---") || strings.HasPrefix(trimmed, "(*) -") || strings.HasPrefix(trimmed, "(c) -") || strings.HasPrefix(trimmed, "(n) -") {
			continue
		}
		if trimmed == "No dependencies" {
			stack = nil
			continue
		}

		if m := gradleTaskHeaderRe.FindStringSubmatch(trimmed); m != nil {
			sub := strings.TrimSpace(m[1])
			if sub == "" {
				currentModIdx = ensureModule(":", true)
			} else {
				currentModIdx = ensureModule(sub, false)
			}
			currentConfig = ""
			ignoringConfig = false
			stack = nil
			continue
		}

		if m := gradleRootProjectHdrRe.FindStringSubmatch(trimmed); m != nil {
			currentModIdx = ensureModule(m[1], true)
			currentConfig = ""
			ignoringConfig = false
			stack = nil
			continue
		}

		if m := gradleSubprojectHdrRe.FindStringSubmatch(trimmed); len(m) > 1 {
			currentModIdx = ensureModule(m[1], false)
			currentConfig = ""
			ignoringConfig = false
			stack = nil
			continue
		}

		depth, payload, isBranch := parseGradleTreeLinePrefix(line)
		if isBranch {
			if ignoringConfig {
				continue
			}
			if currentModIdx < 0 {
				currentModIdx = ensureModule(":", true)
			}
			if currentConfig == "" {
				currentConfig = "compileClasspath"
			}
			mod := &res.Modules[currentModIdx]
			node, ok := parseGradleDependencyPayload(payload, currentConfig)
			if !ok {
				continue
			}
			nodeSeq++
			node.ID = fmt.Sprintf("gradle:%s:%s:%d", mod.ID, currentConfig, nodeSeq)
			node.ModuleID = mod.ID
			node.ModuleName = mod.Name
			node.BuildFile = mod.BuildFile
			node.Depth = depth
			node.Direct = depth == 0

			if depth == 0 {
				mod.RootNodeIDs = append(mod.RootNodeIDs, node.ID)
			} else if depth-1 < len(stack) {
				parentID := stack[depth-1]
				node.ParentID = parentID
				if pIdx, exists := res.NodeByID[parentID]; exists {
					res.Nodes[pIdx].Children = append(res.Nodes[pIdx].Children, node.ID)
				}
			}

			if depth < len(stack) {
				stack = stack[:depth]
			}
			stack = append(stack, node.ID)

			res.NodeByID[node.ID] = len(res.Nodes)
			res.Nodes = append(res.Nodes, node)
			continue
		}

		// Configuration header line: e.g. "compileClasspath - Compile classpath..." or "checkstyle - ..." or standalone "shadow".
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") &&
			!strings.HasPrefix(trimmed, "BUILD ") && !strings.HasPrefix(trimmed, "A web-based") &&
			!strings.HasPrefix(trimmed, "To see a list") && !strings.HasPrefix(trimmed, "Deprecated") &&
			!strings.HasPrefix(trimmed, "FAILURE:") && !strings.HasPrefix(trimmed, "Starting ") {
			if m := gradleConfigHdrRe.FindStringSubmatch(trimmed); len(m) > 1 {
				cfg := m[1]
				hasDesc := strings.Contains(trimmed, " - ")
				singleIdent := trimmed == cfg
				if hasDesc || singleIdent {
					if currentModIdx < 0 {
						currentModIdx = ensureModule(":", true)
					}
					stack = nil
					if isGradleConfigurationName(cfg) {
						currentConfig = cfg
						ignoringConfig = false
					} else {
						currentConfig = ""
						ignoringConfig = true
					}
				}
			}
		}
	}

	finalizeDependencyAnalysis(res)
	return res
}

func isGradleConfigurationName(name string) bool {
	if name == "" || strings.Contains(name, ":") {
		return false
	}
	lower := strings.ToLower(name)
	for _, token := range []string{
		"classpath", "compile", "runtime", "implementation", "api", "annotation", "kapt", "ksp", "test", "provided", "archives", "default",
	} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

func parseGradleTreeLinePrefix(line string) (depth int, payload string, ok bool) {
	i := 0
	for i < len(line) {
		switch {
		case strings.HasPrefix(line[i:], "+--- "), strings.HasPrefix(line[i:], `\--- `):
			return depth, strings.TrimSpace(line[i+5:]), true
		case strings.HasPrefix(line[i:], "├── "):
			return depth, strings.TrimSpace(line[i+len("├── "):]), true
		case strings.HasPrefix(line[i:], "└── "):
			return depth, strings.TrimSpace(line[i+len("└── "):]), true
		case strings.HasPrefix(line[i:], "|    "), strings.HasPrefix(line[i:], "     "):
			depth++
			i += 5
		case strings.HasPrefix(line[i:], "│    "):
			depth++
			i += len("│    ")
		case strings.HasPrefix(line[i:], "│   "):
			depth++
			i += len("│   ")
		default:
			return 0, "", false
		}
	}
	return 0, "", false
}

func parseGradleDependencyPayload(payload, config string) (DependencyNode, bool) {
	s := strings.TrimSpace(payload)
	if s == "" {
		return DependencyNode{}, false
	}

	node := DependencyNode{
		Scope:           config,
		NormalizedScope: NormalizeDependencyScope(config),
		Packaging:       "jar",
	}

	for {
		trimmed := strings.TrimSpace(s)
		switch {
		case strings.HasSuffix(trimmed, "(*)"):
			s = strings.TrimSpace(strings.TrimSuffix(trimmed, "(*)"))
			node.Omitted = true
			if node.OmittedReason == "" {
				node.OmittedReason = "duplicate"
			}
		case strings.HasSuffix(trimmed, "(c)"):
			s = strings.TrimSpace(strings.TrimSuffix(trimmed, "(c)"))
		case strings.HasSuffix(trimmed, "(n)"):
			s = strings.TrimSpace(strings.TrimSuffix(trimmed, "(n)"))
		case strings.HasSuffix(trimmed, "FAILED"):
			s = strings.TrimSpace(strings.TrimSuffix(trimmed, "FAILED"))
		default:
			goto markersDone
		}
	}
markersDone:

	if strings.HasPrefix(s, "project ") {
		proj := strings.TrimSpace(strings.TrimPrefix(s, "project "))
		if idx := strings.Index(proj, " -> "); idx >= 0 {
			proj = strings.TrimSpace(proj[:idx])
		}
		node.GroupID = "project"
		node.ArtifactID = proj
		return node, proj != ""
	}

	var resolved string
	if left, right, hasArrow := strings.Cut(s, " -> "); hasArrow {
		s = strings.TrimSpace(left)
		resolved = strings.TrimSpace(right)
	}

	parts := strings.Split(s, ":")
	if len(parts) < 2 {
		return DependencyNode{}, false
	}
	node.GroupID = strings.TrimSpace(parts[0])
	node.ArtifactID = strings.TrimSpace(parts[1])
	if node.GroupID == "" || node.ArtifactID == "" {
		return DependencyNode{}, false
	}
	if len(parts) >= 3 {
		node.Version = strings.TrimSpace(parts[2])
	}
	if resolved != "" {
		node.ResolvedVersion = resolved
		reqClean := cleanGradleConstraintVersion(node.Version)
		if reqClean != "" && reqClean != resolved && !strings.ContainsAny(reqClean, "+[](),") {
			node.Conflict = true
			node.ConflictWinner = resolved
		}
	} else {
		node.ResolvedVersion = cleanGradleConstraintVersion(node.Version)
	}

	return node, true
}

func cleanGradleConstraintVersion(v string) string {
	v = strings.TrimSpace(v)
	if strings.HasPrefix(v, "{") && strings.HasSuffix(v, "}") {
		inner := strings.TrimSpace(v[1 : len(v)-1])
		for _, prefix := range []string{"strictly ", "require ", "prefer "} {
			if strings.HasPrefix(inner, prefix) {
				return strings.TrimSpace(strings.TrimPrefix(inner, prefix))
			}
		}
		return inner
	}
	return v
}

func (f *Folder) buildMavenPOMFallback(model *MavenProjectModel, linked []*MavenProjectModel, fallbackReason string) *DependencyAnalysisResult {
	res := &DependencyAnalysisResult{
		BuildSystem:    DependencyBuildSystemMaven,
		Source:         DependencySourceMavenPOM,
		FallbackReason: fallbackReason,
		NodeByID:       make(map[string]int),
		GeneratedAt:    time.Now(),
	}

	nodeSeq := 0
	seenModules := make(map[string]bool)
	addModule := func(id, name, modPath, buildFile, coord string, deps []JavaDependency) {
		if seenModules[id] {
			return
		}
		seenModules[id] = true
		mod := DependencyModule{
			ID:          id,
			Name:        name,
			Path:        modPath,
			BuildFile:   buildFile,
			BuildSystem: DependencyBuildSystemMaven,
			Coordinate:  coord,
		}
		for _, dep := range deps {
			nodeSeq++
			scope := dep.Scope
			if scope == "" {
				scope = "compile"
			}
			node := DependencyNode{
				ID:              fmt.Sprintf("mvn-pom:%s:%d", id, nodeSeq),
				ModuleID:        id,
				ModuleName:      name,
				BuildFile:       buildFile,
				GroupID:         dep.GroupID,
				ArtifactID:      dep.ArtifactID,
				Version:         dep.Version,
				ResolvedVersion: dep.Version,
				Classifier:      dep.Classifier,
				Packaging:       "jar",
				Scope:           scope,
				NormalizedScope: NormalizeDependencyScope(scope),
				Optional:        dep.Optional,
				Direct:          true,
				Depth:           0,
			}
			mod.RootNodeIDs = append(mod.RootNodeIDs, node.ID)
			res.NodeByID[node.ID] = len(res.Nodes)
			res.Nodes = append(res.Nodes, node)
		}
		res.Modules = append(res.Modules, mod)
	}

	addProjectModel := func(m *MavenProjectModel, isPrimary bool) {
		if m == nil {
			return
		}
		basePrefix := ""
		rootID := "."
		rootBuildFile := "pom.xml"
		if !isPrimary {
			if rel, err := filepath.Rel(f.Path, m.ProjectDir); err == nil && filepath.IsLocal(filepath.Clean(rel)) && rel != "." {
				basePrefix = filepath.ToSlash(filepath.Clean(rel))
				rootID = basePrefix
				rootBuildFile = filepath.ToSlash(filepath.Join(basePrefix, "pom.xml"))
			} else {
				rootID = filepath.ToSlash(filepath.Clean(m.ProjectDir))
				rootBuildFile = filepath.ToSlash(filepath.Clean(m.POMPath))
			}
		}
		rootCoord := formatMavenCoord(m.GroupID, m.ArtifactID, m.Packaging, m.Version)
		addModule(rootID, depFirstNonEmpty(m.RootName, m.ArtifactID, filepath.Base(m.ProjectDir)), basePrefix, rootBuildFile, rootCoord, m.Dependencies)

		var walk func(mods []MavenModule)
		walk = func(mods []MavenModule) {
			for _, sub := range mods {
				subPath := sub.Path
				subBuildFile := filepath.ToSlash(filepath.Join(sub.Path, "pom.xml"))
				if !isPrimary {
					if basePrefix != "" {
						subPath = filepath.ToSlash(filepath.Join(basePrefix, sub.Path))
						subBuildFile = filepath.ToSlash(filepath.Join(subPath, "pom.xml"))
					} else {
						subPath = filepath.ToSlash(filepath.Join(m.ProjectDir, sub.Path))
						subBuildFile = filepath.ToSlash(filepath.Join(subPath, "pom.xml"))
					}
				}
				coord := formatMavenCoord(sub.GroupID, sub.ArtifactID, sub.Packaging, sub.Version)
				addModule(subPath, depFirstNonEmpty(sub.Name, sub.ArtifactID, filepath.Base(sub.Path)), subPath, subBuildFile, coord, sub.Dependencies)
				if len(sub.Submodules) > 0 {
					walk(sub.Submodules)
				}
			}
		}
		walk(m.Modules)
	}

	addProjectModel(model, true)
	for _, ext := range linked {
		addProjectModel(ext, false)
	}
	return res
}

func formatMavenCoord(group, artifact, packaging, version string) string {
	if group == "" && artifact == "" {
		return ""
	}
	if packaging == "" {
		packaging = "jar"
	}
	if version == "" {
		return group + ":" + artifact + ":" + packaging
	}
	return group + ":" + artifact + ":" + packaging + ":" + version
}

func (f *Folder) buildGradleScriptFallback(model *GradleProjectModel, fallbackReason string) *DependencyAnalysisResult {
	res := &DependencyAnalysisResult{
		BuildSystem:    DependencyBuildSystemGradle,
		Source:         DependencySourceGradleScript,
		FallbackReason: fallbackReason,
		NodeByID:       make(map[string]int),
		GeneratedAt:    time.Now(),
	}
	if model == nil {
		return res
	}

	root, openErr := f.project.open()
	if openErr == nil {
		defer root.Close()
	}

	nodeSeq := 0
	addModuleDeps := func(id, name, modPath, buildFile string, deps []JavaDependency) {
		mod := DependencyModule{
			ID:          id,
			Name:        name,
			Path:        modPath,
			BuildFile:   buildFile,
			BuildSystem: DependencyBuildSystemGradle,
		}
		for _, dep := range deps {
			nodeSeq++
			scope := dep.Scope
			if scope == "" {
				scope = "implementation"
			}
			node := DependencyNode{
				ID:              fmt.Sprintf("gradle-script:%s:%d", id, nodeSeq),
				ModuleID:        id,
				ModuleName:      name,
				BuildFile:       buildFile,
				GroupID:         dep.GroupID,
				ArtifactID:      dep.ArtifactID,
				Version:         dep.Version,
				ResolvedVersion: dep.Version,
				Packaging:       "jar",
				Scope:           scope,
				NormalizedScope: NormalizeDependencyScope(scope),
				Direct:          true,
				Depth:           0,
			}
			mod.RootNodeIDs = append(mod.RootNodeIDs, node.ID)
			res.NodeByID[node.ID] = len(res.Nodes)
			res.Nodes = append(res.Nodes, node)
		}
		res.Modules = append(res.Modules, mod)
	}

	rootBuildFile := model.BuildFile
	if rootBuildFile == "" {
		rootBuildFile = "build.gradle"
	}
	rootDeps := model.Dependencies
	if root != nil && model.BuildFile != "" {
		if data, err := readBoundedRootFile(root, model.BuildFile); err == nil {
			rootDeps = extractGradleScriptDependencies(string(data))
		}
	}
	addModuleDeps(".", depFirstNonEmpty(model.RootName, filepath.Base(f.Path)), "", rootBuildFile, rootDeps)

	for _, sub := range model.Subprojects {
		var subBuildFile string
		var subDeps []JavaDependency
		if root != nil {
			for _, candidate := range []string{"build.gradle.kts", "build.gradle"} {
				rel := filepath.ToSlash(filepath.Join(sub.Path, candidate))
				if rootFileExists(root, rel) {
					subBuildFile = rel
					if data, err := readBoundedRootFile(root, rel); err == nil {
						subDeps = extractGradleScriptDependencies(string(data))
					}
					break
				}
			}
		}
		if subBuildFile == "" {
			subBuildFile = filepath.ToSlash(filepath.Join(sub.Path, "build.gradle"))
		}
		addModuleDeps(sub.Name, sub.Name, sub.Path, subBuildFile, subDeps)
	}
	return res
}

func extractGradleScriptDependencies(text string) []JavaDependency {
	cleaned := stripGradleComments(text)
	var deps []JavaDependency
	seen := make(map[string]bool)
	for _, m := range gradleDepLinePattern.FindAllStringSubmatch(cleaned, -1) {
		key := m[1] + "|" + m[2] + ":" + m[3] + ":" + m[4]
		if seen[key] {
			continue
		}
		seen[key] = true
		deps = append(deps, JavaDependency{
			Scope:      m[1],
			GroupID:    m[2],
			ArtifactID: m[3],
			Version:    m[4],
		})
	}
	for _, m := range gradleMapDepPattern.FindAllStringSubmatch(cleaned, -1) {
		key := m[1] + "|" + m[2] + ":" + m[3] + ":" + m[4]
		if seen[key] {
			continue
		}
		seen[key] = true
		deps = append(deps, JavaDependency{
			Scope:      m[1],
			GroupID:    m[2],
			ArtifactID: m[3],
			Version:    m[4],
		})
	}
	return deps
}

func (f *Folder) enrichBuildFileLines(res *DependencyAnalysisResult) {
	if res == nil {
		return
	}
	root, err := f.project.open()
	if err != nil {
		return
	}
	defer root.Close()

	contentCache := make(map[string]string)
	loadFile := func(path string) string {
		clean := filepath.ToSlash(filepath.Clean(path))
		if clean == "" || clean == "." {
			return ""
		}
		if text, ok := contentCache[clean]; ok {
			return text
		}
		var data []byte
		var readErr error
		if filepath.IsLocal(clean) {
			data, readErr = readBoundedRootFile(root, clean)
		} else if filepath.IsAbs(path) {
			// Read-only bounded inspection for linked Maven POMs outside root.
			if raw, err := os.ReadFile(filepath.Clean(path)); err == nil && len(raw) <= maxBuildModelBytes {
				data = raw
			} else {
				readErr = fs.ErrNotExist
			}
		} else {
			readErr = fs.ErrInvalid
		}
		if readErr != nil {
			contentCache[clean] = ""
			return ""
		}
		text := string(data)
		contentCache[clean] = text
		return text
	}

	for i := range res.Modules {
		bf := res.Modules[i].BuildFile
		if bf != "" && res.BuildSystem == DependencyBuildSystemGradle && filepath.IsLocal(bf) && !rootFileExists(root, bf) {
			alt := strings.TrimSuffix(bf, ".kts")
			if alt == bf {
				alt = bf + ".kts"
			}
			if rootFileExists(root, alt) {
				res.Modules[i].BuildFile = alt
			}
		}
	}

	modBuildFile := make(map[string]string, len(res.Modules))
	for _, m := range res.Modules {
		modBuildFile[m.ID] = m.BuildFile
		if m.BuildFile != "" && !slices.Contains(res.BuildFiles, m.BuildFile) {
			res.BuildFiles = append(res.BuildFiles, m.BuildFile)
		}
	}

	for i := range res.Nodes {
		n := &res.Nodes[i]
		if bf := modBuildFile[n.ModuleID]; bf != "" {
			n.BuildFile = bf
		}
		if n.BuildFile == "" {
			continue
		}
		if text := loadFile(n.BuildFile); text != "" {
			if line := FindDependencyLineInBuildFile(text, res.BuildSystem, n.GroupID, n.ArtifactID); line > 0 {
				n.BuildFileLine = line
			}
		}
	}
}

func finalizeDependencyAnalysis(res *DependencyAnalysisResult) {
	if res == nil {
		return
	}
	if res.NodeByID == nil {
		res.NodeByID = make(map[string]int, len(res.Nodes))
		for i, n := range res.Nodes {
			res.NodeByID[n.ID] = i
		}
	}

	type agg struct {
		summary         DependencyArtifactSummary
		activeVers      map[string]bool
		activeOrder     []string
		requestedVers   map[string]bool
		requestedOrder  []string
		scopes          map[string]bool
		rawScopes       map[string]bool
		modules         map[string]bool
		nodeIndices     []int
		winner          string
		moduleActiveVer map[string]string
	}
	byKey := make(map[string]*agg)
	var keys []string
	scopeSet := make(map[string]bool)

	for i := range res.Nodes {
		n := &res.Nodes[i]
		if n.NormalizedScope == "" {
			n.NormalizedScope = NormalizeDependencyScope(n.Scope)
		}
		if n.NormalizedScope != "" {
			scopeSet[n.NormalizedScope] = true
		}
		k := n.Key()
		entry, ok := byKey[k]
		if !ok {
			entry = &agg{
				summary: DependencyArtifactSummary{
					Key:        k,
					GroupID:    n.GroupID,
					ArtifactID: n.ArtifactID,
				},
				activeVers:      make(map[string]bool),
				requestedVers:   make(map[string]bool),
				scopes:          make(map[string]bool),
				rawScopes:       make(map[string]bool),
				modules:         make(map[string]bool),
				moduleActiveVer: make(map[string]string),
			}
			byKey[k] = entry
			keys = append(keys, k)
		}
		entry.nodeIndices = append(entry.nodeIndices, i)
		entry.summary.OccurrenceIDs = append(entry.summary.OccurrenceIDs, n.ID)
		if n.Direct {
			entry.summary.HasDirect = true
		}
		if n.Omitted {
			entry.summary.OmittedCount++
		}
		if n.Conflict {
			entry.summary.HasConflict = true
		}
		if n.ConflictWinner != "" && entry.winner == "" {
			entry.winner = cleanGradleConstraintVersion(n.ConflictWinner)
		}
		if cleanReq := cleanGradleConstraintVersion(n.Version); cleanReq != "" {
			if !entry.requestedVers[cleanReq] {
				entry.requestedVers[cleanReq] = true
				entry.requestedOrder = append(entry.requestedOrder, cleanReq)
			}
		}
		if cleanManaged := cleanGradleConstraintVersion(n.ManagedFrom); cleanManaged != "" {
			if !entry.requestedVers[cleanManaged] {
				entry.requestedVers[cleanManaged] = true
				entry.requestedOrder = append(entry.requestedOrder, cleanManaged)
			}
		}
		if !n.Omitted {
			if eff := cleanGradleConstraintVersion(n.EffectiveVersion()); eff != "" {
				if !entry.activeVers[eff] {
					entry.activeVers[eff] = true
					entry.activeOrder = append(entry.activeOrder, eff)
				}
				if _, hasMod := entry.moduleActiveVer[n.ModuleID]; !hasMod {
					entry.moduleActiveVer[n.ModuleID] = eff
				}
				if entry.winner == "" {
					entry.winner = eff
				}
			}
		}
		if n.NormalizedScope != "" {
			entry.scopes[n.NormalizedScope] = true
		}
		if n.Scope != "" {
			entry.rawScopes[n.Scope] = true
		}
		if n.ModuleID != "" {
			entry.modules[n.ModuleID] = true
		}
	}

	conflictCount := 0
	artifacts := make([]DependencyArtifactSummary, 0, len(keys))
	for _, k := range keys {
		entry := byKey[k]
		if len(entry.activeVers) > 1 || len(entry.requestedVers) > 1 {
			entry.summary.HasConflict = true
		}
		// Deterministic winner selection when no explicit conflict winner was set.
		if entry.winner == "" && len(entry.activeOrder) > 0 {
			sorted := slices.Clone(entry.activeOrder)
			slices.Sort(sorted)
			entry.winner = sorted[len(sorted)-1]
		}
		if entry.winner == "" && len(entry.requestedOrder) > 0 {
			sorted := slices.Clone(entry.requestedOrder)
			slices.Sort(sorted)
			entry.winner = sorted[len(sorted)-1]
		}
		entry.summary.ResolvedVersion = entry.winner

		if entry.summary.HasConflict {
			conflictCount++
			for _, idx := range entry.nodeIndices {
				n := &res.Nodes[idx]
				cleanReq := cleanGradleConstraintVersion(n.Version)
				modWinner := entry.moduleActiveVer[n.ModuleID]
				if modWinner == "" {
					modWinner = entry.winner
				}
				if n.ConflictWinner == "" && modWinner != "" {
					n.ConflictWinner = modWinner
				}
				// Mark version mismatches as conflicted without overwriting a module's
				// own legitimately resolved active version with another module's version.
				if cleanReq != "" && entry.winner != "" && cleanReq != entry.winner {
					n.Conflict = true
					if n.Omitted && (n.ResolvedVersion == "" || cleanGradleConstraintVersion(n.ResolvedVersion) == cleanReq) && modWinner != "" {
						n.ResolvedVersion = modWinner
					}
				}
			}
		}

		entry.summary.RequestedVersions = slices.Clone(entry.requestedOrder)
		slices.Sort(entry.summary.RequestedVersions)
		for sc := range entry.scopes {
			entry.summary.Scopes = append(entry.summary.Scopes, sc)
		}
		slices.Sort(entry.summary.Scopes)
		for sc := range entry.rawScopes {
			entry.summary.RawScopes = append(entry.summary.RawScopes, sc)
		}
		slices.Sort(entry.summary.RawScopes)
		for mid := range entry.modules {
			entry.summary.ModuleIDs = append(entry.summary.ModuleIDs, mid)
		}
		slices.Sort(entry.summary.ModuleIDs)
		artifacts = append(artifacts, entry.summary)
	}

	slices.SortStableFunc(artifacts, func(a, b DependencyArtifactSummary) int {
		if a.HasConflict != b.HasConflict {
			if a.HasConflict {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Key), strings.ToLower(b.Key))
	})

	scopeOrder := []string{"compile", "runtime", "provided", "test", "system"}
	var scopes []string
	for _, sc := range scopeOrder {
		if scopeSet[sc] {
			scopes = append(scopes, sc)
			delete(scopeSet, sc)
		}
	}
	var extraScopes []string
	for sc := range scopeSet {
		extraScopes = append(extraScopes, sc)
	}
	slices.Sort(extraScopes)
	scopes = append(scopes, extraScopes...)

	res.Artifacts = artifacts
	res.AvailableScopes = scopes
	res.ConflictCount = conflictCount
}

// FindDependencyLineInBuildFile locates the 1-based line number of a dependency declaration
// in a Maven pom.xml or Gradle build.gradle(.kts) file. Returns 0 if not found.
func FindDependencyLineInBuildFile(content string, buildSystem DependencyBuildSystem, groupID, artifactID string) int {
	if strings.TrimSpace(content) == "" || strings.TrimSpace(artifactID) == "" {
		return 0
	}
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	if buildSystem == DependencyBuildSystemGradle {
		if line, _, ok := findGradleDependencyDeclaration(normalized, groupID, artifactID); ok {
			return line
		}
		// Fallback scan outside explicit dependencies { } block, skipping comments.
		cleaned := stripGradleComments(normalized)
		coord := artifactID
		if groupID != "" {
			coord = groupID + ":" + artifactID
		}
		for i, raw := range strings.Split(cleaned, "\n") {
			if strings.Contains(raw, coord) || (groupID != "" && strings.Contains(raw, groupID) && strings.Contains(raw, artifactID)) {
				return i + 1
			}
		}
		return 0
	}

	if blk, ok := findMavenDependencyBlock(normalized, groupID, artifactID); ok {
		if blk.artifactLine > 0 {
			return blk.artifactLine
		}
		return lineOfOffset(normalized, blk.startByte)
	}
	return 0
}

// BuildMavenExclusionSnippet returns the Maven XML <exclusion> snippet for groupID:artifactID.
func BuildMavenExclusionSnippet(groupID, artifactID string) string {
	g := sanitizeXMLCoordText(groupID)
	a := sanitizeXMLCoordText(artifactID)
	return fmt.Sprintf("<exclusion>\n  <groupId>%s</groupId>\n  <artifactId>%s</artifactId>\n</exclusion>", g, a)
}

// BuildGradleExclusionSnippet returns the Gradle exclude(...) snippet for groupID:artifactID.
func BuildGradleExclusionSnippet(groupID, artifactID string, kotlinDSL bool) string {
	if kotlinDSL {
		return fmt.Sprintf(`exclude(group = %q, module = %q)`, groupID, artifactID)
	}
	return fmt.Sprintf(`exclude group: %q, module: %q`, groupID, artifactID)
}

func sanitizeXMLCoordText(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "&apos;")
	return r.Replace(strings.TrimSpace(s))
}

// ExcludeDependencyInBuildFile inserts an exclusion for excludeGroup:excludeArtifact into
// the declaration of directGroup:directArtifact within a Maven pom.xml or Gradle build script.
// Returns the updated content, the 1-based line of the exclusion, whether a change was made, and any error.
func ExcludeDependencyInBuildFile(content string, buildSystem DependencyBuildSystem, kotlinDSL bool, directGroup, directArtifact, excludeGroup, excludeArtifact string) (string, int, bool, error) {
	if (directGroup != "" && !ValidateDependencyCoordinatePart(directGroup)) ||
		!ValidateDependencyCoordinatePart(directArtifact) ||
		!ValidateDependencyCoordinatePart(excludeGroup) ||
		!ValidateDependencyCoordinatePart(excludeArtifact) {
		return content, 0, false, fs.ErrInvalid
	}
	if buildSystem == DependencyBuildSystemGradle {
		return excludeInGradleBuildFile(content, kotlinDSL, directGroup, directArtifact, excludeGroup, excludeArtifact)
	}
	return excludeInMavenPOM(content, directGroup, directArtifact, excludeGroup, excludeArtifact)
}

type mavenXMLToken struct {
	kind      uint8 // 1=open, 2=close, 3=selfClose, 4=text
	name      string
	text      string
	startByte int
	endByte   int
}

func tokenizeMavenXML(src string) []mavenXMLToken {
	var tokens []mavenXMLToken
	n := len(src)
	i := 0
	for i < n {
		if strings.HasPrefix(src[i:], "<!--") {
			end := strings.Index(src[i+4:], "-->")
			if end < 0 {
				break
			}
			i += 4 + end + 3
			continue
		}
		if strings.HasPrefix(src[i:], "<![CDATA[") {
			end := strings.Index(src[i+9:], "]]>")
			if end < 0 {
				break
			}
			tokens = append(tokens, mavenXMLToken{
				kind:      4,
				text:      src[i+9 : i+9+end],
				startByte: i,
				endByte:   i + 9 + end + 3,
			})
			i += 9 + end + 3
			continue
		}
		if strings.HasPrefix(src[i:], "<?") {
			end := strings.Index(src[i+2:], "?>")
			if end < 0 {
				break
			}
			i += 2 + end + 2
			continue
		}
		if src[i] == '<' {
			start := i
			gt := findTagEnd(src, i+1)
			if gt < 0 {
				break
			}
			raw := strings.TrimSpace(src[i+1 : gt])
			i = gt + 1
			if raw == "" || strings.HasPrefix(raw, "!") {
				continue
			}
			if strings.HasPrefix(raw, "/") {
				name := xmlLocalName(strings.TrimSpace(raw[1:]))
				tokens = append(tokens, mavenXMLToken{kind: 2, name: name, startByte: start, endByte: i})
				continue
			}
			selfClose := strings.HasSuffix(raw, "/")
			if selfClose {
				raw = strings.TrimSpace(raw[:len(raw)-1])
			}
			nameEnd := strings.IndexAny(raw, " \t\r\n")
			name := raw
			if nameEnd >= 0 {
				name = raw[:nameEnd]
			}
			kind := uint8(1)
			if selfClose {
				kind = 3
			}
			tokens = append(tokens, mavenXMLToken{kind: kind, name: xmlLocalName(name), startByte: start, endByte: i})
			continue
		}
		start := i
		next := strings.IndexByte(src[i:], '<')
		if next < 0 {
			next = n - i
		}
		tokens = append(tokens, mavenXMLToken{kind: 4, text: src[start : start+next], startByte: start, endByte: start + next})
		i = start + next
	}
	return tokens
}

func findTagEnd(src string, from int) int {
	var quote byte
	for i := from; i < len(src); i++ {
		c := src[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '>' {
			return i
		}
	}
	return -1
}

func xmlLocalName(name string) string {
	if _, local, ok := strings.Cut(name, ":"); ok {
		return local
	}
	return name
}

type mavenExclusionEntry struct {
	groupID    string
	artifactID string
	line       int
}

type mavenDepBlock struct {
	startByte           int
	closeStartByte      int
	endByte             int
	artifactLine        int
	inDepManagement     bool
	hasExclusions       bool
	exclusionsSelfClose bool
	exclusionsStartByte int
	exclusionsCloseByte int
	exclusionsEndByte   int
	exclusions          []mavenExclusionEntry
}

func findMavenDependencyBlock(normalized, directGroup, directArtifact string) (mavenDepBlock, bool) {
	tokens := tokenizeMavenXML(normalized)
	var stack []string
	var curDep *mavenDepBlock
	curDepGroup := ""
	curDepArtifact := ""
	inExclusions := false
	inExclusion := false
	curExGroup := ""
	curExArtifact := ""
	curExLine := 0

	var bestRegular *mavenDepBlock
	var bestManaged *mavenDepBlock

	hasAncestor := func(name string) bool {
		return slices.Contains(stack, name)
	}
	topTag := func() string {
		if len(stack) == 0 {
			return ""
		}
		return stack[len(stack)-1]
	}

	for _, tok := range tokens {
		switch tok.kind {
		case 1: // open
			if tok.name == "dependency" && curDep == nil && topTag() == "dependencies" && !hasAncestor("plugin") && !hasAncestor("plugins") {
				curDep = &mavenDepBlock{
					startByte:       tok.startByte,
					inDepManagement: hasAncestor("dependencyManagement"),
				}
				curDepGroup = ""
				curDepArtifact = ""
				inExclusions = false
				inExclusion = false
			} else if curDep != nil && tok.name == "exclusions" && topTag() == "dependency" {
				inExclusions = true
				curDep.hasExclusions = true
				curDep.exclusionsStartByte = tok.startByte
			} else if curDep != nil && inExclusions && tok.name == "exclusion" && topTag() == "exclusions" {
				inExclusion = true
				curExGroup = ""
				curExArtifact = ""
				curExLine = lineOfOffset(normalized, tok.startByte)
			}
			stack = append(stack, tok.name)

		case 3: // self-closing
			if curDep != nil && tok.name == "exclusions" && topTag() == "dependency" {
				curDep.hasExclusions = true
				curDep.exclusionsSelfClose = true
				curDep.exclusionsStartByte = tok.startByte
				curDep.exclusionsCloseByte = tok.startByte
				curDep.exclusionsEndByte = tok.endByte
			}

		case 4: // text
			if curDep == nil {
				continue
			}
			val := strings.TrimSpace(tok.text)
			if val == "" {
				continue
			}
			parent := topTag()
			if inExclusion {
				switch parent {
				case "groupId":
					curExGroup += val
				case "artifactId":
					curExArtifact += val
				}
			} else if !inExclusions && len(stack) >= 2 && stack[len(stack)-2] == "dependency" {
				switch parent {
				case "groupId":
					curDepGroup += val
				case "artifactId":
					curDepArtifact += val
					if curDep.artifactLine == 0 {
						curDep.artifactLine = lineOfOffset(normalized, tok.startByte)
					}
				}
			}

		case 2: // close
			if curDep != nil {
				if inExclusion && tok.name == "exclusion" {
					curDep.exclusions = append(curDep.exclusions, mavenExclusionEntry{
						groupID:    strings.TrimSpace(curExGroup),
						artifactID: strings.TrimSpace(curExArtifact),
						line:       curExLine,
					})
					inExclusion = false
				} else if inExclusions && tok.name == "exclusions" {
					curDep.exclusionsCloseByte = tok.startByte
					curDep.exclusionsEndByte = tok.endByte
					inExclusions = false
				} else if tok.name == "dependency" && topTag() == "dependency" {
					curDep.closeStartByte = tok.startByte
					curDep.endByte = tok.endByte
					groupOK := directGroup == "" || strings.TrimSpace(curDepGroup) == directGroup
					artOK := strings.TrimSpace(curDepArtifact) == directArtifact
					if groupOK && artOK {
						matched := *curDep
						if !matched.inDepManagement {
							if bestRegular == nil {
								bestRegular = &matched
							}
						} else if bestManaged == nil {
							bestManaged = &matched
						}
					}
					curDep = nil
					inExclusions = false
					inExclusion = false
				}
			}
			for j := len(stack) - 1; j >= 0; j-- {
				if stack[j] == tok.name {
					stack = stack[:j]
					break
				}
			}
		}
	}

	if bestRegular != nil {
		return *bestRegular, true
	}
	if bestManaged != nil {
		return *bestManaged, true
	}
	return mavenDepBlock{}, false
}

func lineOfOffset(s string, offset int) int {
	if offset < 0 {
		offset = 0
	}
	if offset > len(s) {
		offset = len(s)
	}
	return strings.Count(s[:offset], "\n") + 1
}

func lineStartOfOffset(s string, offset int) int {
	if offset > len(s) {
		offset = len(s)
	}
	idx := strings.LastIndexByte(s[:offset], '\n')
	if idx < 0 {
		return 0
	}
	return idx + 1
}

func excludeInMavenPOM(content, directGroup, directArtifact, excludeGroup, excludeArtifact string) (string, int, bool, error) {
	lineEnding := "\n"
	if strings.Contains(content, "\r\n") {
		lineEnding = "\r\n"
	}
	normalized := strings.ReplaceAll(content, "\r\n", "\n")

	blk, ok := findMavenDependencyBlock(normalized, directGroup, directArtifact)
	if !ok {
		return content, 0, false, errors.New("direct dependency declaration not found in pom.xml")
	}

	// Exact per-<exclusion> idempotency check (never cross-matches across distinct exclusions).
	for _, ex := range blk.exclusions {
		if ex.groupID == excludeGroup && ex.artifactID == excludeArtifact {
			return content, ex.line, false, nil
		}
	}

	depLineStart := lineStartOfOffset(normalized, blk.startByte)
	depIndent := depLeadingWhitespace(normalized[depLineStart:blk.startByte])
	unit := "  "
	// Detect indentation unit from child lines inside the <dependency> block when multiline.
	depSlice := normalized[blk.startByte:blk.endByte]
	if strings.Contains(depSlice, "\n") {
		for _, ln := range strings.Split(depSlice, "\n")[1:] {
			if strings.TrimSpace(ln) == "" || strings.TrimSpace(ln) == "</dependency>" {
				continue
			}
			ws := depLeadingWhitespace(ln)
			if strings.HasPrefix(ws, depIndent) && len(ws) > len(depIndent) {
				unit = ws[len(depIndent):]
			}
			break
		}
	}
	childIndent := depIndent + unit

	var out string
	var insertLine int

	if blk.hasExclusions {
		exLineStart := lineStartOfOffset(normalized, blk.exclusionsStartByte)
		exIndent := childIndent
		if strings.TrimSpace(normalized[exLineStart:blk.exclusionsStartByte]) == "" {
			exIndent = depLeadingWhitespace(normalized[exLineStart:blk.exclusionsStartByte])
		}
		if blk.exclusionsSelfClose {
			block := strings.Join([]string{
				"<exclusions>",
				exIndent + unit + "<exclusion>",
				exIndent + unit + unit + "<groupId>" + excludeGroup + "</groupId>",
				exIndent + unit + unit + "<artifactId>" + excludeArtifact + "</artifactId>",
				exIndent + unit + "</exclusion>",
				exIndent + "</exclusions>",
			}, "\n")
			out = normalized[:blk.exclusionsStartByte] + block + normalized[blk.exclusionsEndByte:]
			insertLine = lineOfOffset(out, blk.exclusionsStartByte) + 1
		} else {
			closeLineStart := lineStartOfOffset(normalized, blk.exclusionsCloseByte)
			closeOnOwnLine := strings.TrimSpace(normalized[closeLineStart:blk.exclusionsCloseByte]) == ""
			if closeOnOwnLine {
				closeIndent := depLeadingWhitespace(normalized[closeLineStart:blk.exclusionsCloseByte])
				snippet := strings.Join([]string{
					closeIndent + unit + "<exclusion>",
					closeIndent + unit + unit + "<groupId>" + excludeGroup + "</groupId>",
					closeIndent + unit + unit + "<artifactId>" + excludeArtifact + "</artifactId>",
					closeIndent + unit + "</exclusion>",
				}, "\n") + "\n"
				out = normalized[:closeLineStart] + snippet + normalized[closeLineStart:]
				insertLine = lineOfOffset(out, closeLineStart)
			} else {
				// Single-line <exclusions>...</exclusions>: insert cleanly before </exclusions>.
				snippet := "\n" + strings.Join([]string{
					exIndent + unit + "<exclusion>",
					exIndent + unit + unit + "<groupId>" + excludeGroup + "</groupId>",
					exIndent + unit + unit + "<artifactId>" + excludeArtifact + "</artifactId>",
					exIndent + unit + "</exclusion>",
				}, "\n") + "\n" + exIndent
				out = normalized[:blk.exclusionsCloseByte] + snippet + normalized[blk.exclusionsCloseByte:]
				insertLine = lineOfOffset(out, blk.exclusionsCloseByte) + 1
			}
		}
	} else {
		closeLineStart := lineStartOfOffset(normalized, blk.closeStartByte)
		closeOnOwnLine := strings.TrimSpace(normalized[closeLineStart:blk.closeStartByte]) == ""
		exclusionsBlock := strings.Join([]string{
			childIndent + "<exclusions>",
			childIndent + unit + "<exclusion>",
			childIndent + unit + unit + "<groupId>" + excludeGroup + "</groupId>",
			childIndent + unit + unit + "<artifactId>" + excludeArtifact + "</artifactId>",
			childIndent + unit + "</exclusion>",
			childIndent + "</exclusions>",
		}, "\n")
		if closeOnOwnLine {
			out = normalized[:closeLineStart] + exclusionsBlock + "\n" + normalized[closeLineStart:]
			insertLine = lineOfOffset(out, closeLineStart) + 1
		} else {
			// Single-line <dependency>...</dependency>: expand cleanly before </dependency>.
			out = normalized[:blk.closeStartByte] + "\n" + exclusionsBlock + "\n" + depIndent + normalized[blk.closeStartByte:]
			insertLine = lineOfOffset(out, blk.closeStartByte) + 2
		}
	}

	if lineEnding == "\r\n" {
		out = strings.ReplaceAll(out, "\n", "\r\n")
	}
	return out, insertLine, true, nil
}

type gradleSpan struct {
	start int
	end   int
}

func findGradleDependenciesBlocks(src string) []gradleSpan {
	var blocks []gradleSpan
	n := len(src)
	i := 0
	for i < n {
		if next, skipped := skipGradleTrivia(src, i); skipped {
			i = next
			continue
		}
		if isIdentStart(src[i]) {
			start := i
			for i < n && isIdentPart(src[i]) {
				i++
			}
			ident := src[start:i]
			if ident == "dependencies" {
				j := skipGradleSpaceAndComments(src, i)
				if j < n && src[j] == '{' {
					closeIdx := findMatchingBrace(src, j)
					if closeIdx > j {
						blocks = append(blocks, gradleSpan{start: j + 1, end: closeIdx})
						i = closeIdx + 1
						continue
					}
				}
			}
			continue
		}
		i++
	}
	return blocks
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isIdentPart(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func skipGradleTrivia(src string, i int) (int, bool) {
	n := len(src)
	if i >= n {
		return i, false
	}
	if src[i] == '/' && i+1 < n {
		if src[i+1] == '/' {
			i += 2
			for i < n && src[i] != '\n' {
				i++
			}
			return i, true
		}
		if src[i+1] == '*' {
			i += 2
			for i+1 < n && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			if i+1 < n {
				i += 2
			} else {
				i = n
			}
			return i, true
		}
	}
	if src[i] == '"' || src[i] == '\'' {
		q := src[i]
		if i+2 < n && src[i+1] == q && src[i+2] == q {
			i += 3
			for i+2 < n && !(src[i] == q && src[i+1] == q && src[i+2] == q) {
				i++
			}
			if i+2 < n {
				i += 3
			} else {
				i = n
			}
			return i, true
		}
		i++
		for i < n && src[i] != '\n' {
			if src[i] == '\\' && i+1 < n {
				i += 2
				continue
			}
			if src[i] == q {
				i++
				break
			}
			i++
		}
		return i, true
	}
	return i, false
}

func skipGradleSpaceAndComments(src string, i int) int {
	n := len(src)
	for i < n {
		if src[i] == ' ' || src[i] == '\t' || src[i] == '\r' || src[i] == '\n' {
			i++
			continue
		}
		if src[i] == '/' && i+1 < n && (src[i+1] == '/' || src[i+1] == '*') {
			next, _ := skipGradleTrivia(src, i)
			i = next
			continue
		}
		break
	}
	return i
}

func findMatchingBrace(src string, openIdx int) int {
	if openIdx < 0 || openIdx >= len(src) || src[openIdx] != '{' {
		return -1
	}
	depth := 0
	for i := openIdx; i < len(src); {
		if next, skipped := skipGradleTrivia(src, i); skipped {
			i = next
			continue
		}
		switch src[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
		i++
	}
	return -1
}

// splitGradleLineComment splits a single line into code (before any unquoted // comment)
// and trailing comment text (including the leading //). Rejects lines containing unclosed
// block comments or string literals.
func splitGradleLineComment(line string) (code string, comment string, ok bool) {
	inSingle := false
	inDouble := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inSingle {
			if c == '\\' && i+1 < len(line) {
				i++
				continue
			}
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			if c == '\\' && i+1 < len(line) {
				i++
				continue
			}
			if c == '"' {
				inDouble = false
			}
			continue
		}
		if c == '\'' {
			inSingle = true
			continue
		}
		if c == '"' {
			inDouble = true
			continue
		}
		if c == '/' && i+1 < len(line) {
			if line[i+1] == '/' {
				return strings.TrimRight(line[:i], " \t"), strings.TrimSpace(line[i:]), true
			}
			if line[i+1] == '*' {
				end := strings.Index(line[i+2:], "*/")
				if end < 0 {
					return "", "", false
				}
				i += 2 + end + 1
				continue
			}
		}
	}
	if inSingle || inDouble {
		return "", "", false
	}
	return strings.TrimRight(line, " \t"), "", true
}

func findGradleDependencyDeclaration(normalized, groupID, artifactID string) (lineNum int, lineOffset int, ok bool) {
	blocks := findGradleDependenciesBlocks(normalized)
	if len(blocks) == 0 {
		return 0, 0, false
	}
	cleaned := stripGradleComments(normalized)
	cleanedLines := strings.Split(cleaned, "\n")

	coord := artifactID
	if groupID != "" {
		coord = groupID + ":" + artifactID
	}
	lineStarts := make([]int, len(cleanedLines))
	off := 0
	for i, ln := range cleanedLines {
		lineStarts[i] = off
		off += len(ln) + 1
	}

	for _, blk := range blocks {
		startLine := lineOfOffset(normalized, blk.start)
		endLine := lineOfOffset(normalized, blk.end)
		for ln := startLine; ln <= endLine && ln <= len(cleanedLines); ln++ {
			codeLine := strings.TrimSpace(cleanedLines[ln-1])
			if codeLine == "" || strings.HasPrefix(codeLine, "exclude") {
				continue
			}
			if strings.Contains(codeLine, coord) {
				return ln, lineStarts[ln-1], true
			}
			if groupID != "" &&
				(strings.Contains(codeLine, `"`+groupID+`"`) || strings.Contains(codeLine, `'`+groupID+`'`)) &&
				(strings.Contains(codeLine, `"`+artifactID+`"`) || strings.Contains(codeLine, `'`+artifactID+`'`)) {
				return ln, lineStarts[ln-1], true
			}
		}
	}
	return 0, 0, false
}

func gradleLineHasUnbalancedParensOrMultipleStmts(code string) bool {
	inSingle, inDouble := false, false
	parens := 0
	for i := 0; i < len(code); i++ {
		c := code[i]
		if inSingle {
			if c == '\\' && i+1 < len(code) {
				i++
				continue
			}
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			if c == '\\' && i+1 < len(code) {
				i++
				continue
			}
			if c == '"' {
				inDouble = false
			}
			continue
		}
		switch c {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '(':
			parens++
		case ')':
			parens--
			if parens < 0 {
				return true
			}
		case ';':
			return true
		}
	}
	return parens != 0 || inSingle || inDouble
}

var gradleSimpleConfigCallRe = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)[ \t]+(.+)$`)

func parenthesizeGroovyDependencyCall(code string) (string, bool) {
	indent := depLeadingWhitespace(code)
	trimmed := strings.TrimSpace(code)
	if trimmed == "" || strings.HasSuffix(trimmed, `\`) {
		return "", false
	}
	// Reject complex chained expressions we cannot safely rewrite.
	if strings.Contains(trimmed, " as ") || strings.Contains(trimmed, "/*") {
		return "", false
	}
	if gradleLineHasUnbalancedParensOrMultipleStmts(trimmed) {
		return "", false
	}
	// Already parenthesized: e.g. implementation("a:b:1.0") or implementation(group: 'a', name: 'b', version: '1.0')
	if openIdx := strings.IndexByte(trimmed, '('); openIdx > 0 {
		prefix := strings.TrimSpace(trimmed[:openIdx])
		if isAllIdent(prefix) && strings.HasSuffix(trimmed, ")") {
			return indent + trimmed, true
		}
		return "", false
	}
	// Parenthesis-less Groovy call: e.g. implementation 'a:b:1.0' or implementation group: 'a', name: 'b', version: '1.0'
	m := gradleSimpleConfigCallRe.FindStringSubmatch(trimmed)
	if len(m) != 3 {
		return "", false
	}
	cfg := m[1]
	args := strings.TrimSpace(m[2])
	if args == "" {
		return "", false
	}
	return indent + cfg + "(" + args + ")", true
}

func isAllIdent(s string) bool {
	if s == "" || !isIdentStart(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isIdentPart(s[i]) {
			return false
		}
	}
	return true
}

func gradleBlockContainsExclusion(blockBody, excludeGroup, excludeArtifact string) (int, bool) {
	cleaned := stripGradleComments(blockBody)
	for i, raw := range strings.Split(cleaned, "\n") {
		t := strings.TrimSpace(raw)
		if !strings.Contains(t, "exclude") {
			continue
		}
		hasGroup := strings.Contains(t, `"`+excludeGroup+`"`) || strings.Contains(t, `'`+excludeGroup+`'`)
		hasArt := strings.Contains(t, `"`+excludeArtifact+`"`) || strings.Contains(t, `'`+excludeArtifact+`'`)
		if hasGroup && hasArt {
			return i, true
		}
	}
	return 0, false
}

func excludeInGradleBuildFile(content string, kotlinDSL bool, directGroup, directArtifact, excludeGroup, excludeArtifact string) (string, int, bool, error) {
	lineEnding := "\n"
	if strings.Contains(content, "\r\n") {
		lineEnding = "\r\n"
	}
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	targetLine, _, found := findGradleDependencyDeclaration(normalized, directGroup, directArtifact)
	if !found || targetLine <= 0 || targetLine > len(lines) {
		return content, 0, false, errors.New("direct dependency declaration not found in Gradle dependencies block")
	}
	idx := targetLine - 1
	rawLine := lines[idx]
	code, trailingComment, ok := splitGradleLineComment(rawLine)
	if !ok || strings.TrimSpace(code) == "" {
		return content, 0, false, errors.New("dependency declaration syntax cannot be safely rewritten")
	}
	indent := depLeadingWhitespace(code)
	excludeStmt := BuildGradleExclusionSnippet(excludeGroup, excludeArtifact, kotlinDSL)

	// Locate offset of rawLine in normalized.
	lineOffset := 0
	for k := 0; k < idx; k++ {
		lineOffset += len(lines[k]) + 1
	}

	// Case 1: Declaration already has a `{ ... }` configuration closure on this line.
	openBraceRel := findUnquotedBrace(code)
	if openBraceRel >= 0 {
		openAbs := lineOffset + openBraceRel
		closeAbs := findMatchingBrace(normalized, openAbs)
		if closeAbs <= openAbs {
			return content, 0, false, errors.New("unmatched brace in Gradle dependency block")
		}
		blockBody := normalized[openAbs+1 : closeAbs]
		if relLine, exists := gradleBlockContainsExclusion(blockBody, excludeGroup, excludeArtifact); exists {
			return content, lineOfOffset(normalized, openAbs) + relLine, false, nil
		}

		// Insert exclusion cleanly inside `{ ... }`, handling both single-line and multi-line blocks.
		closeLineStart := lineStartOfOffset(normalized, closeAbs)
		closeOnOwnLine := strings.TrimSpace(normalized[closeLineStart:closeAbs]) == ""
		var out string
		var insertLine int
		if closeOnOwnLine {
			bodyIndent := indent + "    "
			// Match existing child indentation when available.
			for _, ln := range strings.Split(blockBody, "\n") {
				if strings.TrimSpace(ln) != "" {
					ws := depLeadingWhitespace(ln)
					if len(ws) > len(indent) {
						bodyIndent = ws
					}
					break
				}
			}
			out = normalized[:closeLineStart] + bodyIndent + excludeStmt + "\n" + normalized[closeLineStart:]
			insertLine = lineOfOffset(out, closeLineStart)
		} else {
			// Single-line closure: e.g. `implementation("a:b:1.0") { isTransitive = true }`
			inner := strings.TrimSpace(blockBody)
			var expanded string
			if inner == "" {
				expanded = "\n" + indent + "    " + excludeStmt + "\n" + indent
			} else {
				expanded = "\n" + indent + "    " + inner + "\n" + indent + "    " + excludeStmt + "\n" + indent
			}
			out = normalized[:openAbs+1] + expanded + normalized[closeAbs:]
			insertLine = lineOfOffset(out, openAbs) + 1
			if inner != "" {
				insertLine++
			}
		}
		if lineEnding == "\r\n" {
			out = strings.ReplaceAll(out, "\n", "\r\n")
		}
		return out, insertLine, true, nil
	}

	// Case 2: Single-line dependency declaration -> normalize Groovy parenthesis-less syntax and open `{ ... }`.
	callExpr, safe := parenthesizeGroovyDependencyCall(code)
	if !safe {
		return content, 0, false, errors.New("complex Gradle dependency expression cannot be safely rewritten")
	}
	openLine := callExpr + " {"
	if trailingComment != "" {
		openLine += " " + trailingComment
	}
	replacement := []string{
		openLine,
		indent + "    " + excludeStmt,
		indent + "}",
	}
	updated := make([]string, 0, len(lines)+2)
	updated = append(updated, lines[:idx]...)
	updated = append(updated, replacement...)
	updated = append(updated, lines[idx+1:]...)
	return strings.Join(updated, lineEnding), idx + 2, true, nil
}

func findUnquotedBrace(code string) int {
	inSingle, inDouble := false, false
	for i := 0; i < len(code); i++ {
		c := code[i]
		if inSingle {
			if c == '\\' && i+1 < len(code) {
				i++
				continue
			}
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			if c == '\\' && i+1 < len(code) {
				i++
				continue
			}
			if c == '"' {
				inDouble = false
			}
			continue
		}
		switch c {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '{':
			return i
		}
	}
	return -1
}

func depLeadingWhitespace(s string) string {
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return s[:i]
}

func depFirstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
