package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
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

func (f *Folder) analyzeMavenDependencies(ctx context.Context, opts AnalyzeDependenciesOptions) (*DependencyAnalysisResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	jdkVersion := ""
	if opts.JDKHome != "" {
		if sdk, err := ValidateJavaSDK(opts.JDKHome); err == nil {
			jdkVersion = sdk.Version
		}
	}
	actCtx := DefaultMavenProfileActivationContext(f.Path, jdkVersion, opts.MavenSettings.ActiveProfiles)
	model, modelErr := f.InspectMavenProjectWithOptions(actCtx, opts.MavenSettings)

	var fallbackReason string
	if !opts.SkipCLI {
		if trustErr := f.RequireTrust(); trustErr != nil {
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

	if modelErr != nil {
		return nil, modelErr
	}
	res := f.buildMavenPOMFallback(model, fallbackReason)
	f.enrichBuildFileLines(res)
	finalizeDependencyAnalysis(res)
	return res, nil
}

func (f *Folder) analyzeMavenViaCLI(ctx context.Context, opts AnalyzeDependenciesOptions, model *MavenProjectModel) (*DependencyAnalysisResult, error) {
	if err := f.RequireTrust(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	settings := opts.MavenSettings
	if strings.TrimSpace(settings.RunnerJRE) == "" && strings.TrimSpace(opts.JDKHome) != "" {
		settings.RunnerJRE = opts.JDKHome
	}
	var out strings.Builder
	args := []string{"dependency:tree", "-Dverbose", "-B"}
	err := f.RunMaven(ctx, settings, "mvn", args, ".", nil, opts.OutputEncoding, func(ev GoEvent) {
		if ev.Action == "output" {
			out.WriteString(ev.Output)
		}
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	output := out.String()
	parsed := ParseMavenDependencyTreeOutput(output, model)
	if len(parsed.Modules) == 0 {
		if err != nil {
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

	settings := opts.GradleSettings
	if strings.TrimSpace(settings.JVM) == "" && strings.TrimSpace(opts.JDKHome) != "" {
		settings.JVM = opts.JDKHome
	}
	tasks := []string{"dependencies"}
	if model != nil {
		for _, sub := range model.Subprojects {
			name := strings.TrimSpace(sub.Name)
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
	var out strings.Builder
	err := f.RunGradle(ctx, settings, "gradle", args, ".", nil, opts.OutputEncoding, func(ev GoEvent) {
		if ev.Action == "output" {
			out.WriteString(ev.Output)
		}
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	parsed := ParseGradleDependenciesOutput(out.String(), model)
	if len(parsed.Modules) == 0 {
		if err != nil {
			return nil, err
		}
		return nil, errors.New("gradle dependencies returned no dependency graph")
	}
	parsed.Source = DependencySourceGradleCLI
	return parsed, nil
}

var (
	depAnsiEscapePattern = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)
	mavenTreeHeaderRegex = regexp.MustCompile(`---\s+[^:]*dependency[^:]*:[^:]+:tree\b.*@\s+(.+?)\s+---`)
	gradleTaskHeaderRe   = regexp.MustCompile(`^>\s+Task\s+(:?[^:\s]+(?::[^:\s]+)*):dependencies\b|^>\s+Task\s+:dependencies\b`)
	gradleProjectHdrRe   = regexp.MustCompile(`^(?:Root project|Project)\s+'([^']+)'`)
	gradleConfigHdrRe    = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_.-]*)(?:\s+-\s+(.*))?$`)
	gradleMapDepPattern  = regexp.MustCompile(`(?m)^[ \t]*(implementation|api|compileOnly|runtimeOnly|testImplementation|testRuntimeOnly|testCompileOnly|annotationProcessor|kapt|ksp|providedCompile|providedRuntime)\b[^\r\n]*\bgroup[ \t]*[:=][ \t]*["']([^"']+)["'][^\r\n]*\bname[ \t]*[:=][ \t]*["']([^"']+)["'](?:[^\r\n]*\bversion[ \t]*[:=][ \t]*["']([^"']+)["'])?`)
)

func stripANSI(s string) string {
	return depAnsiEscapePattern.ReplaceAllString(s, "")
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

	// Build a lookup from module artifactId/name to known MavenModule metadata.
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

	var currentModIdx = -1
	var pendingHeaderName string
	var stack []string // stack[depth] = nodeID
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
		// Strip standard Maven log prefix "[INFO] "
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

		// Tree branch line?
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

		// Check if line is a module root coordinate: group:artifact:packaging:version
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
		case strings.HasPrefix(body[i:], "├── "), strings.HasPrefix(body[i:], "└── "):
			prefixLen := len("├── ")
			if strings.HasPrefix(body[i:], "└── ") {
				prefixLen = len("└── ")
			}
			return depth, strings.TrimSpace(body[i+prefixLen:]), true
		case strings.HasPrefix(body[i:], "|  "), strings.HasPrefix(body[i:], "   "):
			depth++
			i += 3
		case strings.HasPrefix(body[i:], "│  "):
			depth++
			i += len("│  ")
		case strings.HasPrefix(body[i:], "│   "):
			depth++
			i += len("│   ")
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
	var notes string

	// Omitted entries in `mvn dependency:tree -Dverbose` are wrapped in outer parentheses:
	//   (org.slf4j:slf4j-api:jar:1.7.36:compile - omitted for conflict with 2.0.9)
	//   (org.slf4j:slf4j-api:jar:2.0.9:compile - omitted for duplicate)
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		inner := strings.TrimSpace(s[1 : len(s)-1])
		if coordPart, notePart, hasNote := strings.Cut(inner, " - "); hasNote {
			s = strings.TrimSpace(coordPart)
			notes = strings.TrimSpace(notePart)
		} else {
			s = inner
		}
		node.Omitted = true
	} else if idx := strings.Index(s, " ("); idx > 0 && strings.HasSuffix(s, ")") {
		notes = strings.TrimSpace(s[idx+2 : len(s)-1])
		s = strings.TrimSpace(s[:idx])
	}

	// Parse coordinates:
	//   5 parts: group:artifact:packaging:version:scope
	//   6 parts: group:artifact:packaging:classifier:version:scope
	//   4 parts: group:artifact:packaging:version (rare)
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

	if notes != "" {
		for _, segment := range strings.Split(notes, ";") {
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
					node.ConflictWinner = winner
					node.ResolvedVersion = winner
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
					node.ManagedFrom = from
					if from != node.Version {
						node.Conflict = true
						node.ConflictWinner = node.Version
						node.ResolvedVersion = node.Version
					}
				}
			}
		}
	}

	return node, true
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
	var stack []string
	nodeSeq := 0

	ensureModule := func(rawName string) int {
		key := strings.ToLower(strings.TrimSpace(rawName))
		info, ok := knownByKey[key]
		if !ok {
			if rawName == "" || rawName == ":" {
				info = knownByKey["."]
			} else {
				clean := strings.TrimPrefix(strings.TrimSpace(rawName), ":")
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
				currentModIdx = ensureModule(":")
			} else {
				currentModIdx = ensureModule(sub)
			}
			currentConfig = ""
			stack = nil
			continue
		}

		if m := gradleProjectHdrRe.FindStringSubmatch(trimmed); len(m) > 1 {
			currentModIdx = ensureModule(m[1])
			currentConfig = ""
			stack = nil
			continue
		}

		depth, payload, isBranch := parseGradleTreeLinePrefix(line)
		if isBranch {
			if currentModIdx < 0 {
				currentModIdx = ensureModule(":")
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

		// Configuration header line: e.g., "compileClasspath - Compile classpath for source set 'main'."
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") &&
			!strings.HasPrefix(trimmed, "BUILD ") && !strings.HasPrefix(trimmed, "A web-based") &&
			!strings.HasPrefix(trimmed, "To see a list") && !strings.HasPrefix(trimmed, "Deprecated") {
			if m := gradleConfigHdrRe.FindStringSubmatch(trimmed); len(m) > 1 {
				cfg := m[1]
				if isGradleConfigurationName(cfg) {
					if currentModIdx < 0 {
						currentModIdx = ensureModule(":")
					}
					currentConfig = cfg
					stack = nil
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
		case strings.HasPrefix(line[i:], "├── "), strings.HasPrefix(line[i:], "└── "):
			prefixLen := len("├── ")
			if strings.HasPrefix(line[i:], "└── ") {
				prefixLen = len("└── ")
			}
			return depth, strings.TrimSpace(line[i+prefixLen:]), true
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

	// Strip trailing Gradle markers: (*), (c), (n)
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

	// Handle project dependencies: "project :core"
	if strings.HasPrefix(s, "project ") {
		proj := strings.TrimSpace(strings.TrimPrefix(s, "project "))
		if idx := strings.Index(proj, " -> "); idx >= 0 {
			proj = strings.TrimSpace(proj[:idx])
		}
		node.GroupID = "project"
		node.ArtifactID = proj
		return node, proj != ""
	}

	// Handle resolution arrow: "group:artifact:1.0 -> 2.0" or "group:artifact -> 2.0"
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
		// Detect conflict when a concrete requested version was upgraded/downgraded to a different resolved version.
		reqClean := cleanGradleConstraintVersion(node.Version)
		if reqClean != "" && reqClean != resolved && !strings.ContainsAny(reqClean, "+[](),") {
			node.Conflict = true
			node.ConflictWinner = resolved
		}
	} else {
		node.ResolvedVersion = node.Version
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
	}
	return v
}

func (f *Folder) buildMavenPOMFallback(model *MavenProjectModel, fallbackReason string) *DependencyAnalysisResult {
	res := &DependencyAnalysisResult{
		BuildSystem:    DependencyBuildSystemMaven,
		Source:         DependencySourceMavenPOM,
		FallbackReason: fallbackReason,
		NodeByID:       make(map[string]int),
		GeneratedAt:    time.Now(),
	}
	if model == nil {
		return res
	}

	nodeSeq := 0
	addModule := func(id, name, modPath, buildFile, coord string, deps []JavaDependency) {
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

	rootCoord := formatMavenCoord(model.GroupID, model.ArtifactID, model.Packaging, model.Version)
	addModule(".", depFirstNonEmpty(model.RootName, model.ArtifactID, filepath.Base(f.Path)), "", "pom.xml", rootCoord, model.Dependencies)

	var walk func(mods []MavenModule)
	walk = func(mods []MavenModule) {
		for _, m := range mods {
			bf := filepath.ToSlash(filepath.Join(m.Path, "pom.xml"))
			coord := formatMavenCoord(m.GroupID, m.ArtifactID, m.Packaging, m.Version)
			addModule(m.Path, depFirstNonEmpty(m.Name, m.ArtifactID, filepath.Base(m.Path)), m.Path, bf, coord, m.Dependencies)
			if len(m.Submodules) > 0 {
				walk(m.Submodules)
			}
		}
	}
	walk(model.Modules)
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
	loadFile := func(rel string) string {
		rel = filepath.ToSlash(filepath.Clean(rel))
		if rel == "" || rel == "." || !filepath.IsLocal(rel) {
			return ""
		}
		if text, ok := contentCache[rel]; ok {
			return text
		}
		data, readErr := readBoundedRootFile(root, rel)
		if readErr != nil {
			contentCache[rel] = ""
			return ""
		}
		text := string(data)
		contentCache[rel] = text
		return text
	}

	// Ensure module build files exist (preferring .kts when present for Gradle).
	for i := range res.Modules {
		bf := res.Modules[i].BuildFile
		if bf != "" && res.BuildSystem == DependencyBuildSystemGradle && !rootFileExists(root, bf) {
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

	// Group occurrences by group:artifact to aggregate versions, scopes, and cross-module conflicts.
	type agg struct {
		summary       DependencyArtifactSummary
		activeVers    map[string]bool
		requestedVers map[string]bool
		scopes        map[string]bool
		rawScopes     map[string]bool
		modules       map[string]bool
		nodeIndices   []int
		winner        string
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
				activeVers:    make(map[string]bool),
				requestedVers: make(map[string]bool),
				scopes:        make(map[string]bool),
				rawScopes:     make(map[string]bool),
				modules:       make(map[string]bool),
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
			entry.winner = n.ConflictWinner
		}
		if n.Version != "" {
			entry.requestedVers[n.Version] = true
		}
		if n.ManagedFrom != "" {
			entry.requestedVers[n.ManagedFrom] = true
		}
		if !n.Omitted {
			if eff := n.EffectiveVersion(); eff != "" {
				entry.activeVers[eff] = true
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
		// If multiple distinct requested or active versions exist across modules/edges, mark conflict.
		if len(entry.activeVers) > 1 || len(entry.requestedVers) > 1 {
			entry.summary.HasConflict = true
		}
		if entry.winner == "" {
			for v := range entry.activeVers {
				entry.winner = v
				break
			}
		}
		if entry.winner == "" {
			for v := range entry.requestedVers {
				entry.winner = v
				break
			}
		}
		entry.summary.ResolvedVersion = entry.winner

		if entry.summary.HasConflict {
			conflictCount++
			for _, idx := range entry.nodeIndices {
				n := &res.Nodes[idx]
				if n.ConflictWinner == "" && entry.winner != "" {
					n.ConflictWinner = entry.winner
				}
				if n.Version != "" && entry.winner != "" && n.Version != entry.winner {
					n.Conflict = true
					if n.ResolvedVersion == "" || n.ResolvedVersion == n.Version {
						n.ResolvedVersion = entry.winner
					}
				}
			}
		}

		for v := range entry.requestedVers {
			entry.summary.RequestedVersions = append(entry.summary.RequestedVersions, v)
		}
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
	lines := strings.Split(content, "\n")
	if buildSystem == DependencyBuildSystemGradle {
		coord := artifactID
		if groupID != "" {
			coord = groupID + ":" + artifactID
		}
		for i, raw := range lines {
			trimmed := strings.TrimSpace(raw)
			if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") {
				continue
			}
			if strings.Contains(raw, coord) {
				return i + 1
			}
			if groupID != "" && strings.Contains(raw, groupID) && strings.Contains(raw, artifactID) {
				return i + 1
			}
		}
		return 0
	}

	// Maven pom.xml: match inside <dependency>...</dependency> blocks.
	inDep := false
	depStartLine := 0
	foundGroup := false
	foundArtifact := false
	artifactLine := 0
	groupTag := "<groupId>" + groupID + "</groupId>"
	artifactTag := "<artifactId>" + artifactID + "</artifactId>"
	for i, raw := range lines {
		lineNum := i + 1
		if strings.Contains(raw, "<dependency>") || strings.Contains(raw, "<dependency ") {
			inDep = true
			depStartLine = lineNum
			foundGroup = groupID == ""
			foundArtifact = false
			artifactLine = 0
		}
		if inDep {
			if groupID != "" && strings.Contains(raw, groupTag) {
				foundGroup = true
			}
			if strings.Contains(raw, artifactTag) {
				foundArtifact = true
				artifactLine = lineNum
			}
			if strings.Contains(raw, "</dependency>") {
				if foundGroup && foundArtifact {
					if artifactLine > 0 {
						return artifactLine
					}
					return depStartLine
				}
				inDep = false
			}
		}
	}
	// Fallback: match standalone <artifactId> line if groupId came from a property.
	for i, raw := range lines {
		if strings.Contains(raw, artifactTag) {
			return i + 1
		}
	}
	return 0
}

// BuildMavenExclusionSnippet returns the Maven XML <exclusion> snippet for groupID:artifactID.
func BuildMavenExclusionSnippet(groupID, artifactID string) string {
	return fmt.Sprintf("<exclusion>\n  <groupId>%s</groupId>\n  <artifactId>%s</artifactId>\n</exclusion>", groupID, artifactID)
}

// BuildGradleExclusionSnippet returns the Gradle exclude(...) snippet for groupID:artifactID.
func BuildGradleExclusionSnippet(groupID, artifactID string, kotlinDSL bool) string {
	if kotlinDSL {
		return fmt.Sprintf(`exclude(group = %q, module = %q)`, groupID, artifactID)
	}
	return fmt.Sprintf(`exclude group: '%s', module: '%s'`, groupID, artifactID)
}

// ExcludeDependencyInBuildFile inserts an exclusion for excludeGroup:excludeArtifact into
// the declaration of directGroup:directArtifact within a Maven pom.xml or Gradle build script.
// Returns the updated content, the 1-based line of the exclusion, whether a change was made, and any error.
func ExcludeDependencyInBuildFile(content string, buildSystem DependencyBuildSystem, kotlinDSL bool, directGroup, directArtifact, excludeGroup, excludeArtifact string) (string, int, bool, error) {
	if directArtifact == "" || excludeGroup == "" || excludeArtifact == "" {
		return content, 0, false, fs.ErrInvalid
	}
	if buildSystem == DependencyBuildSystemGradle {
		return excludeInGradleBuildFile(content, kotlinDSL, directGroup, directArtifact, excludeGroup, excludeArtifact)
	}
	return excludeInMavenPOM(content, directGroup, directArtifact, excludeGroup, excludeArtifact)
}

func excludeInMavenPOM(content, directGroup, directArtifact, excludeGroup, excludeArtifact string) (string, int, bool, error) {
	lineEnding := "\n"
	if strings.Contains(content, "\r\n") {
		lineEnding = "\r\n"
	}
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	groupTag := "<groupId>" + directGroup + "</groupId>"
	artifactTag := "<artifactId>" + directArtifact + "</artifactId>"

	depStart, depEnd := -1, -1
	inDep := false
	foundGroup := false
	foundArtifact := false
	for i, line := range lines {
		if strings.Contains(line, "<dependency>") || strings.Contains(line, "<dependency ") {
			inDep = true
			depStart = i
			foundGroup = directGroup == ""
			foundArtifact = false
		}
		if inDep {
			if directGroup != "" && strings.Contains(line, groupTag) {
				foundGroup = true
			}
			if strings.Contains(line, artifactTag) {
				foundArtifact = true
			}
			if strings.Contains(line, "</dependency>") {
				if foundGroup && foundArtifact {
					depEnd = i
					break
				}
				inDep = false
				depStart = -1
			}
		}
	}
	if depStart < 0 || depEnd < 0 {
		return content, 0, false, errors.New("direct dependency declaration not found in pom.xml")
	}

	block := strings.Join(lines[depStart:depEnd+1], "\n")
	if strings.Contains(block, "<groupId>"+excludeGroup+"</groupId>") &&
		strings.Contains(block, "<artifactId>"+excludeArtifact+"</artifactId>") &&
		strings.Contains(block, "<exclusions>") {
		return content, depStart + 1, false, nil
	}

	depIndent := depLeadingWhitespace(lines[depStart])
	childIndent := depIndent + "  "
	for i := depStart + 1; i < depEnd; i++ {
		if strings.TrimSpace(lines[i]) != "" {
			childIndent = depLeadingWhitespace(lines[i])
			break
		}
	}
	unit := "  "
	if strings.HasPrefix(childIndent, depIndent) && len(childIndent) > len(depIndent) {
		unit = childIndent[len(depIndent):]
	}

	// If <exclusions> already exists inside this <dependency>, insert before </exclusions>.
	exclusionsClose := -1
	for i := depStart + 1; i < depEnd; i++ {
		if strings.Contains(lines[i], "</exclusions>") {
			exclusionsClose = i
			break
		}
	}

	var insertAt int
	var toInsert []string
	if exclusionsClose >= 0 {
		exIndent := depLeadingWhitespace(lines[exclusionsClose])
		insertAt = exclusionsClose
		toInsert = []string{
			exIndent + unit + "<exclusion>",
			exIndent + unit + unit + "<groupId>" + excludeGroup + "</groupId>",
			exIndent + unit + unit + "<artifactId>" + excludeArtifact + "</artifactId>",
			exIndent + unit + "</exclusion>",
		}
	} else {
		insertAt = depEnd
		toInsert = []string{
			childIndent + "<exclusions>",
			childIndent + unit + "<exclusion>",
			childIndent + unit + unit + "<groupId>" + excludeGroup + "</groupId>",
			childIndent + unit + unit + "<artifactId>" + excludeArtifact + "</artifactId>",
			childIndent + unit + "</exclusion>",
			childIndent + "</exclusions>",
		}
	}

	updated := make([]string, 0, len(lines)+len(toInsert))
	updated = append(updated, lines[:insertAt]...)
	updated = append(updated, toInsert...)
	updated = append(updated, lines[insertAt:]...)
	return strings.Join(updated, lineEnding), insertAt + 1, true, nil
}

func excludeInGradleBuildFile(content string, kotlinDSL bool, directGroup, directArtifact, excludeGroup, excludeArtifact string) (string, int, bool, error) {
	lineEnding := "\n"
	if strings.Contains(content, "\r\n") {
		lineEnding = "\r\n"
	}
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	targetLine := FindDependencyLineInBuildFile(normalized, DependencyBuildSystemGradle, directGroup, directArtifact)
	if targetLine <= 0 || targetLine > len(lines) {
		return content, 0, false, errors.New("direct dependency declaration not found in Gradle build file")
	}
	idx := targetLine - 1
	line := lines[idx]
	indent := depLeadingWhitespace(line)
	excludeStmt := BuildGradleExclusionSnippet(excludeGroup, excludeArtifact, kotlinDSL)

	// Check if this declaration already opens a configuration block.
	if strings.HasSuffix(strings.TrimSpace(line), "{") {
		// Check if already excluded in this block.
		for j := idx + 1; j < len(lines); j++ {
			t := strings.TrimSpace(lines[j])
			if t == "}" {
				break
			}
			if strings.Contains(t, excludeGroup) && strings.Contains(t, excludeArtifact) && strings.Contains(t, "exclude") {
				return content, j + 1, false, nil
			}
		}
		toInsert := []string{indent + "    " + excludeStmt}
		updated := make([]string, 0, len(lines)+1)
		updated = append(updated, lines[:idx+1]...)
		updated = append(updated, toInsert...)
		updated = append(updated, lines[idx+1:]...)
		return strings.Join(updated, lineEnding), idx + 2, true, nil
	}

	// Single-line dependency: append `{ ... }` block.
	trimmedRight := strings.TrimRight(line, " \t")
	replacement := []string{
		trimmedRight + " {",
		indent + "    " + excludeStmt,
		indent + "}",
	}
	updated := make([]string, 0, len(lines)+2)
	updated = append(updated, lines[:idx]...)
	updated = append(updated, replacement...)
	updated = append(updated, lines[idx+1:]...)
	return strings.Join(updated, lineEnding), idx + 2, true, nil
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
