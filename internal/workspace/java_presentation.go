package workspace

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

const maxJavaPresentationReadBytes = 64 << 10

// JavaFileKind classifies the primary top-level JVM declaration in a .java or .kt file.
type JavaFileKind string

const (
	JavaKindNone          JavaFileKind = ""
	JavaKindClass         JavaFileKind = "class"
	JavaKindAbstractClass JavaFileKind = "abstractClass"
	JavaKindInterface     JavaFileKind = "interface"
	JavaKindEnum          JavaFileKind = "enum"
	JavaKindRecord        JavaFileKind = "record"
	JavaKindAnnotation    JavaFileKind = "annotation"
	JavaKindException     JavaFileKind = "exception"
	JavaKindObject        JavaFileKind = "object"
)

// JavaFilePresentation captures semantic icon and display metadata for a Java/Kotlin source file.
type JavaFilePresentation struct {
	Kind        JavaFileKind
	PrimaryName string
	SpringBoot  bool
	Runnable    bool
	Deprecated  bool
}

var (
	reJVMTestFileName      = regexp.MustCompile(`(?:Tests?|[a-z0-9]IT)\.(?:java|kt)$`)
	reSpringBootConfigName = regexp.MustCompile(`^(?:application|bootstrap)(?:[-_.].*)?\.(?:yml|yaml|properties)$`)
	reJVMSourceDirSuffix   = regexp.MustCompile(`(?:^|/)(?:java|kotlin|scala|groovy)$`)
)

// IsJVMTestFileName reports whether filename follows standard JVM test naming conventions (*Test.java, *Tests.java, *IT.java).
func IsJVMTestFileName(filename string) bool {
	return reJVMTestFileName.MatchString(filename)
}

// IsSpringBootConfigFileName reports whether filename is an application/bootstrap YAML or properties file.
func IsSpringBootConfigFileName(filename string) bool {
	return reSpringBootConfigName.MatchString(filename)
}

// IsJavaIdentifier reports whether s is a valid Java identifier (excluding empty strings and keywords).
func IsJavaIdentifier(s string) bool {
	if s == "" {
		return false
	}
	switch s {
	case "abstract", "assert", "boolean", "break", "byte", "case", "catch", "char", "class",
		"const", "continue", "default", "do", "double", "else", "enum", "extends", "final",
		"finally", "float", "for", "goto", "if", "implements", "import", "instanceof", "int",
		"interface", "long", "native", "new", "package", "private", "protected", "public",
		"return", "short", "static", "strictfp", "super", "switch", "synchronized", "this",
		"throw", "throws", "transient", "try", "void", "volatile", "while", "true", "false", "null", "_":
		return false
	}
	for i, r := range s {
		if i == 0 {
			if !(unicode.IsLetter(r) || r == '_' || r == '$') {
				return false
			}
		} else if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '$') {
			return false
		}
	}
	return true
}

// ClassifyJavaFile reads a bounded prefix of absPath and classifies its top-level JVM declaration.
func ClassifyJavaFile(absPath string) (JavaFilePresentation, int64, error) {
	info, err := os.Stat(absPath)
	if err != nil {
		return JavaFilePresentation{}, 0, err
	}
	mtime := info.ModTime().UnixNano()
	if info.IsDir() {
		return JavaFilePresentation{}, mtime, nil
	}
	f, err := os.Open(absPath)
	if err != nil {
		return JavaFilePresentation{}, mtime, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxJavaPresentationReadBytes))
	if err != nil {
		return JavaFilePresentation{}, mtime, err
	}
	return ClassifyJavaSource(filepath.Base(absPath), string(data)), mtime, nil
}

// ClassifyJavaSource extracts the semantic presentation of a Java source file in a single fast pass.
func ClassifyJavaSource(filename, source string) JavaFilePresentation {
	stem := strings.TrimSuffix(filename, filepath.Ext(filename))
	stripped := stripJavaCommentsAndLiterals(source)
	tokens := scanJavaTokens(stripped)

	type typeCandidate struct {
		kind       JavaFileKind
		name       string
		isPublic   bool
		springBoot bool
		deprecated bool
	}

	var candidates []typeCandidate
	var pendingAnnos []string
	var pendingMods []string
	braceDepth := 0
	parenDepth := 0

	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		switch tok {
		case "{":
			braceDepth++
			pendingAnnos = nil
			pendingMods = nil
			continue
		case "}":
			if braceDepth > 0 {
				braceDepth--
			}
			pendingAnnos = nil
			pendingMods = nil
			continue
		case "(":
			parenDepth++
			continue
		case ")":
			if parenDepth > 0 {
				parenDepth--
			}
			continue
		case ";":
			if braceDepth == 0 && parenDepth == 0 {
				pendingAnnos = nil
				pendingMods = nil
			}
			continue
		}
		if braceDepth != 0 || parenDepth != 0 {
			continue
		}

		// Top-level annotation: `@Name` or `@interface Name`
		if tok == "@" {
			if i+1 < len(tokens) && tokens[i+1] == "interface" {
				// Annotation type declaration: `@interface Foo`
				if i+2 < len(tokens) && isSimpleIdent(tokens[i+2]) {
					candidates = append(candidates, typeCandidate{
						kind:       JavaKindAnnotation,
						name:       tokens[i+2],
						isPublic:   slices.Contains(pendingMods, "public"),
						springBoot: slices.Contains(pendingAnnos, "SpringBootApplication"),
						deprecated: slices.Contains(pendingAnnos, "Deprecated"),
					})
					i += 2
				}
				pendingAnnos = nil
				pendingMods = nil
				continue
			}
			// Annotation usage: `@Foo.Bar(...)`
			j := i + 1
			lastIdent := ""
			for j < len(tokens) {
				if isSimpleIdent(tokens[j]) {
					lastIdent = tokens[j]
					j++
					if j < len(tokens) && tokens[j] == "." {
						j++
						continue
					}
				}
				break
			}
			if lastIdent != "" {
				pendingAnnos = append(pendingAnnos, lastIdent)
			}
			// Skip optional annotation argument list `(...)`
			if j < len(tokens) && tokens[j] == "(" {
				depth := 1
				j++
				for j < len(tokens) && depth > 0 {
					if tokens[j] == "(" {
						depth++
					} else if tokens[j] == ")" {
						depth--
					}
					j++
				}
			}
			i = j - 1
			continue
		}

		switch tok {
		case "public", "protected", "private", "abstract", "static", "final", "sealed", "non-sealed", "strictfp":
			pendingMods = append(pendingMods, tok)
			continue
		case "class", "interface", "enum", "record":
			if i+1 >= len(tokens) || !isSimpleIdent(tokens[i+1]) {
				pendingAnnos = nil
				pendingMods = nil
				continue
			}
			name := tokens[i+1]
			kind := JavaKindClass
			switch tok {
			case "class":
				if slices.Contains(pendingMods, "abstract") {
					kind = JavaKindAbstractClass
				} else {
					kind = JavaKindClass
				}
			case "interface":
				kind = JavaKindInterface
			case "enum":
				kind = JavaKindEnum
			case "record":
				kind = JavaKindRecord
			}
			// Inspect header up to `{` to detect `extends ...Exception/Error/Throwable`
			if kind == JavaKindClass || kind == JavaKindAbstractClass {
				if isExceptionHeader(tokens, i+2) {
					kind = JavaKindException
				}
			}
			candidates = append(candidates, typeCandidate{
				kind:       kind,
				name:       name,
				isPublic:   slices.Contains(pendingMods, "public"),
				springBoot: slices.Contains(pendingAnnos, "SpringBootApplication"),
				deprecated: slices.Contains(pendingAnnos, "Deprecated"),
			})
			pendingAnnos = nil
			pendingMods = nil
			i++
		case "package", "import":
			// Skip until semicolon
			for i+1 < len(tokens) && tokens[i+1] != ";" {
				i++
			}
			pendingAnnos = nil
			pendingMods = nil
		}
	}

	if len(candidates) == 0 {
		return JavaFilePresentation{
			SpringBoot: IsSpringBootSource(stripped),
			Runnable:   len(DetectJavaMainMethods(stripped)) > 0,
		}
	}

	// Pick primary top-level type: exact stem match > public type > first type.
	chosen := candidates[0]
	foundMatch := false
	for _, c := range candidates {
		if c.name == stem {
			chosen = c
			foundMatch = true
			break
		}
	}
	if !foundMatch {
		for _, c := range candidates {
			if c.isPublic {
				chosen = c
				break
			}
		}
	}

	springBoot := chosen.springBoot || IsSpringBootSource(stripped)
	runnable := len(DetectJavaMainMethods(stripped)) > 0
	return JavaFilePresentation{
		Kind:        chosen.kind,
		PrimaryName: chosen.name,
		SpringBoot:  springBoot,
		Runnable:    runnable,
		Deprecated:  chosen.deprecated,
	}
}

func isExceptionHeader(tokens []string, start int) bool {
	angleDepth := 0
	for i := start; i < len(tokens); i++ {
		tok := tokens[i]
		switch tok {
		case "{", ";":
			return false
		case "<":
			angleDepth++
		case ">":
			if angleDepth > 0 {
				angleDepth--
			}
		case "extends":
			if angleDepth != 0 {
				continue
			}
			// Read super type name (possibly qualified, e.g. java.lang.RuntimeException)
			last := ""
			for j := i + 1; j < len(tokens); j++ {
				t := tokens[j]
				if isSimpleIdent(t) {
					last = t
					continue
				}
				if t == "." {
					continue
				}
				break
			}
			return isThrowableTypeName(last)
		}
	}
	return false
}

func isThrowableTypeName(name string) bool {
	if name == "" {
		return false
	}
	return name == "Throwable" || name == "Exception" || name == "Error" ||
		strings.HasSuffix(name, "Exception") || strings.HasSuffix(name, "Error") || strings.HasSuffix(name, "Throwable")
}

func isSimpleIdent(tok string) bool {
	if tok == "" {
		return false
	}
	for i, r := range tok {
		if i == 0 {
			if !(unicode.IsLetter(r) || r == '_' || r == '$') {
				return false
			}
		} else if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '$') {
			return false
		}
	}
	return true
}

// stripJavaCommentsAndLiterals replaces comments and string/char literals with spaces while preserving structure.
func stripJavaCommentsAndLiterals(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	n := len(src)
	for i := 0; i < n; {
		c := src[i]
		// Line comment
		if c == '/' && i+1 < n && src[i+1] == '/' {
			i += 2
			for i < n && src[i] != '\n' {
				i++
			}
			b.WriteByte(' ')
			continue
		}
		// Block comment
		if c == '/' && i+1 < n && src[i+1] == '*' {
			i += 2
			for i+1 < n && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			if i+1 < n {
				i += 2
			} else {
				i = n
			}
			b.WriteByte(' ')
			continue
		}
		// Text block """..."""
		if c == '"' && i+2 < n && src[i+1] == '"' && src[i+2] == '"' {
			i += 3
			for i < n {
				if src[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if src[i] == '"' && i+2 < n && src[i+1] == '"' && src[i+2] == '"' {
					i += 3
					break
				}
				i++
			}
			b.WriteByte(' ')
			continue
		}
		// String or char literal
		if c == '"' || c == '\'' {
			quote := c
			i++
			for i < n && src[i] != quote {
				if src[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if src[i] == '\n' {
					break
				}
				i++
			}
			if i < n && src[i] == quote {
				i++
			}
			b.WriteByte(' ')
			continue
		}
		b.WriteByte(c)
		i++
	}
	return b.String()
}

func scanJavaTokens(src string) []string {
	var out []string
	n := len(src)
	for i := 0; i < n; {
		c := src[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' {
			i++
			continue
		}
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '$' || c >= 0x80 {
			start := i
			i++
			for i < n {
				ch := src[i]
				if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '$' || ch >= 0x80 {
					i++
					continue
				}
				// Handle `non-sealed` contextual keyword
				if ch == '-' && src[start:i] == "non" && strings.HasPrefix(src[i:], "-sealed") {
					i += len("-sealed")
				}
				break
			}
			out = append(out, src[start:i])
			continue
		}
		out = append(out, src[i:i+1])
		i++
	}
	return out
}

// JVMProjectLayout describes detected Maven/Gradle modules, source/test/resource roots,
// and Spring framework presence for the Project Tree.
type JVMProjectLayout struct {
	// Modules maps clean slash-separated module dir ("" for root, "acmeorg-bussiness", etc.) to "maven" or "gradle".
	Modules map[string]string
	// Roles maps clean slash-separated relative folder paths to their effective FolderRole.
	Roles map[string]FolderRole
	// DetectedRoles stores auto-detected roles before manual user overrides.
	DetectedRoles map[string]FolderRole
	// MavenOutputDirs maps clean slash-separated module dir to its effective Maven output dir (e.g. "target" or "mod/custom-out").
	MavenOutputDirs map[string]string
	// SpringProject reports whether any Maven/Gradle module uses Spring / Spring Boot.
	SpringProject bool
}

// DetectJVMProjectLayout computes the module directories and effective folder roles for a workspace.
// Safe to run off the UI goroutine.
func DetectJVMProjectLayout(root string, maven *MavenProjectModel, gradle *GradleProjectModel, structure ProjectStructureConfig) JVMProjectLayout {
	layout := JVMProjectLayout{
		Modules:         make(map[string]string),
		Roles:           make(map[string]FolderRole),
		DetectedRoles:   make(map[string]FolderRole),
		MavenOutputDirs: make(map[string]string),
	}
	if root == "" {
		return layout
	}

	addModule := func(rel, tool string) {
		rel = normalizeRelSlash(rel)
		if _, exists := layout.Modules[rel]; !exists {
			layout.Modules[rel] = tool
		}
	}

	// If no pre-inspected Maven model was supplied but root/pom.xml exists, inspect it read-only
	// so activeByDefault profiles and explicit <build><resources> are respected immediately.
	if maven == nil && fileIsRegular(filepath.Join(root, "pom.xml")) {
		if folder, err := OpenFolder(root); err == nil {
			if inspected, err := folder.InspectMavenProject(); err == nil {
				maven = inspected
			}
		}
	}

	mavenBuildDirs := make(map[string]MavenBuildDirectories)

	// 1. Collect Maven modules from inspected model (recursively) and root pom.xml.
	if maven != nil {
		addModule("", "maven")
		if maven.BuildDirs.resolved {
			mavenBuildDirs[""] = maven.BuildDirs
		}
		if mavenHasSpring(maven.Dependencies, maven.Plugins) {
			layout.SpringProject = true
		}
		var walkMod func(mods []MavenModule)
		walkMod = func(mods []MavenModule) {
			for _, m := range mods {
				modRel := normalizeRelSlash(m.Path)
				addModule(modRel, "maven")
				if m.BuildDirs.resolved {
					mavenBuildDirs[modRel] = m.BuildDirs
				}
				if mavenHasSpring(m.Dependencies, m.Plugins) {
					layout.SpringProject = true
				}
				if len(m.Submodules) > 0 {
					walkMod(m.Submodules)
				}
			}
		}
		walkMod(maven.Modules)
	} else if fileIsRegular(filepath.Join(root, "pom.xml")) {
		addModule("", "maven")
	}

	// 2. Collect Gradle modules from inspected model and root build scripts.
	if gradle != nil {
		addModule("", "gradle")
		for _, g := range gradle.TaskGroups {
			for _, t := range g.Tasks {
				if t.Name == "bootRun" {
					layout.SpringProject = true
				}
			}
		}
		for _, dep := range gradle.Dependencies {
			if strings.HasPrefix(dep.GroupID, "org.springframework") {
				layout.SpringProject = true
			}
		}
		for _, sub := range gradle.Subprojects {
			addModule(sub.Path, "gradle")
		}
	} else if hasGradleMarkerInDir(root) {
		addModule("", "gradle")
	}

	// 3. Also scan immediate and second-level subdirectories for pom.xml / build.gradle(.kts)
	// so multi-module layouts are recognized immediately even before Maven sync completes.
	if len(layout.Modules) > 0 {
		scanSubdirsForBuildFiles(root, "", 0, 2, addModule)
	}

	osRoot, openErr := os.OpenRoot(root)
	if openErr == nil {
		defer osRoot.Close()
	}
	relDirExists := func(rel string) bool {
		rel = normalizeRelSlash(rel)
		if rel == "" {
			return false
		}
		if osRoot != nil {
			return rootDirExists(osRoot, rel)
		}
		clean := filepath.Clean(filepath.FromSlash(rel))
		if !filepath.IsLocal(clean) {
			return false
		}
		return dirExists(filepath.Join(root, clean))
	}

	setDetectedRole := func(rel string, role FolderRole) {
		rel = normalizeRelSlash(rel)
		if rel == "" {
			return
		}
		if existing, ok := layout.DetectedRoles[rel]; !ok || folderRolePriority(role) > folderRolePriority(existing) {
			layout.DetectedRoles[rel] = role
		}
	}

	// 4. For every detected Maven/Gradle module, register effective source/test/resource/excluded roots
	// using deterministic role priority (Source > Test > Resources > TestResources > Excluded)
	// so source/test roots are never downgraded across modules or when src/main/java is also in <resources>.
	for modRel, tool := range layout.Modules {
		joinRel := func(sub string) string {
			if modRel == "" {
				return sub
			}
			return modRel + "/" + sub
		}
		if tool == "maven" {
			if bd, ok := mavenBuildDirs[modRel]; ok && bd.resolved {
				if bd.OutputDir != "" {
					setDetectedRole(bd.OutputDir, FolderRoleExcluded)
					layout.MavenOutputDirs[modRel] = bd.OutputDir
				} else if bd.CustomOutputDir {
					// Record explicit custom output dir even if not created yet so stale target/classes is not misclassified.
					layout.MavenOutputDirs[modRel] = ""
				}
				for _, r := range bd.TestResourceDirs {
					setDetectedRole(r, FolderRoleTestResources)
				}
				for _, r := range bd.ResourceDirs {
					setDetectedRole(r, FolderRoleResources)
				}
				for _, r := range bd.TestSourceDirs {
					setDetectedRole(r, FolderRoleTest)
				}
				for _, sub := range []string{"src/test/kotlin", "src/test/scala", "src/test/groovy"} {
					if rel := joinRel(sub); relDirExists(rel) {
						setDetectedRole(rel, FolderRoleTest)
					}
				}
				for _, r := range bd.SourceDirs {
					setDetectedRole(r, FolderRoleSource)
				}
				for _, sub := range []string{"src/main/kotlin", "src/main/scala", "src/main/groovy"} {
					if rel := joinRel(sub); relDirExists(rel) {
						setDetectedRole(rel, FolderRoleSource)
					}
				}
				continue
			}
		}

		// Standard defaults for Gradle modules and uninspected Maven submodules.
		if tool == "maven" {
			if rel := joinRel("target"); relDirExists(rel) {
				setDetectedRole(rel, FolderRoleExcluded)
				layout.MavenOutputDirs[modRel] = rel
			}
		}
		if tool == "gradle" {
			if rel := joinRel("build"); relDirExists(rel) {
				setDetectedRole(rel, FolderRoleExcluded)
			}
		}
		if rel := joinRel("src/test/resources"); relDirExists(rel) {
			setDetectedRole(rel, FolderRoleTestResources)
		}
		if rel := joinRel("src/main/resources"); relDirExists(rel) {
			setDetectedRole(rel, FolderRoleResources)
		}
		for _, sub := range []string{"src/test/java", "src/test/kotlin", "src/test/scala", "src/test/groovy"} {
			if rel := joinRel(sub); relDirExists(rel) {
				setDetectedRole(rel, FolderRoleTest)
			}
		}
		for _, sub := range []string{"src/main/java", "src/main/kotlin", "src/main/scala", "src/main/groovy"} {
			if rel := joinRel(sub); relDirExists(rel) {
				setDetectedRole(rel, FolderRoleSource)
			}
		}
	}

	// 5. Merge detected roles with manual Project Structure overrides.
	for rel, role := range layout.DetectedRoles {
		if !slices.Contains(structure.UnmarkedRoots, rel) {
			layout.Roles[rel] = role
		}
	}
	for _, rel := range structure.SourceRoots {
		if r := normalizeRelSlash(rel); r != "" {
			layout.Roles[r] = FolderRoleSource
		}
	}
	for _, rel := range structure.TestRoots {
		if r := normalizeRelSlash(rel); r != "" {
			layout.Roles[r] = FolderRoleTest
		}
	}
	for _, rel := range structure.ResourceRoots {
		if r := normalizeRelSlash(rel); r != "" {
			layout.Roles[r] = FolderRoleResources
		}
	}
	for _, rel := range structure.TestResources {
		if r := normalizeRelSlash(rel); r != "" {
			layout.Roles[r] = FolderRoleTestResources
		}
	}
	for _, rel := range structure.ExcludedRoots {
		if r := normalizeRelSlash(rel); r != "" {
			layout.Roles[r] = FolderRoleExcluded
		}
	}
	return layout
}

func scanSubdirsForBuildFiles(root, relPrefix string, depth, maxDepth int, add func(rel, tool string)) {
	if depth >= maxDepth {
		return
	}
	dir := root
	if relPrefix != "" {
		dir = filepath.Join(root, filepath.FromSlash(relPrefix))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, ".") || isHeavyExcludedDirName(name) || name == "src" {
			continue
		}
		childRel := name
		if relPrefix != "" {
			childRel = relPrefix + "/" + name
		}
		childAbs := filepath.Join(dir, name)
		if fileIsRegular(filepath.Join(childAbs, "pom.xml")) {
			add(childRel, "maven")
			scanSubdirsForBuildFiles(root, childRel, depth+1, maxDepth, add)
		} else if hasGradleMarkerInDir(childAbs) {
			add(childRel, "gradle")
			scanSubdirsForBuildFiles(root, childRel, depth+1, maxDepth, add)
		}
	}
}

func mavenHasSpring(deps []JavaDependency, plugins []MavenPlugin) bool {
	for _, d := range deps {
		if strings.HasPrefix(d.GroupID, "org.springframework") {
			return true
		}
	}
	for _, p := range plugins {
		if strings.HasPrefix(p.GroupID, "org.springframework") {
			return true
		}
	}
	return false
}

func folderRolePriority(role FolderRole) int {
	switch role {
	case FolderRoleExcluded:
		return 1
	case FolderRoleTestResources:
		return 2
	case FolderRoleResources:
		return 3
	case FolderRoleTest:
		return 4
	case FolderRoleSource:
		return 5
	default:
		return 0
	}
}

func normalizeRelSlash(rel string) string {
	rel = strings.TrimSpace(filepath.ToSlash(rel))
	rel = strings.TrimPrefix(rel, "./")
	rel = strings.Trim(rel, "/")
	if rel == "." {
		return ""
	}
	return rel
}

// Equal reports whether two JVMProjectLayout snapshots are identical.
func (l JVMProjectLayout) Equal(other JVMProjectLayout) bool {
	if l.SpringProject != other.SpringProject ||
		len(l.Modules) != len(other.Modules) ||
		len(l.Roles) != len(other.Roles) ||
		len(l.DetectedRoles) != len(other.DetectedRoles) ||
		len(l.MavenOutputDirs) != len(other.MavenOutputDirs) {
		return false
	}
	for k, v := range l.Modules {
		if other.Modules[k] != v {
			return false
		}
	}
	for k, v := range l.Roles {
		if other.Roles[k] != v {
			return false
		}
	}
	for k, v := range l.DetectedRoles {
		if other.DetectedRoles[k] != v {
			return false
		}
	}
	for k, v := range l.MavenOutputDirs {
		if ov, ok := other.MavenOutputDirs[k]; !ok || ov != v {
			return false
		}
	}
	return true
}

// FolderRoleFor returns the exact effective role of relPath (if any).
func (l JVMProjectLayout) FolderRoleFor(relPath string) FolderRole {
	rel := normalizeRelSlash(relPath)
	if rel == "" {
		return FolderRoleNone
	}
	return l.Roles[rel]
}

// ContainingRootRole returns the innermost effective root path and role containing relPath.
func (l JVMProjectLayout) ContainingRootRole(relPath string) (string, FolderRole) {
	rel := normalizeRelSlash(relPath)
	if rel == "" {
		return "", FolderRoleNone
	}
	bestLen := -1
	bestRoot := ""
	bestRole := FolderRoleNone
	for r, role := range l.Roles {
		if rel == r || strings.HasPrefix(rel, r+"/") {
			if len(r) > bestLen {
				bestLen = len(r)
				bestRoot = r
				bestRole = role
			}
		}
	}
	return bestRoot, bestRole
}

func classifyOutputSubfolder(sub string) string {
	switch {
	case sub == "generated-test-sources" || strings.HasPrefix(sub, "generated-test-sources/"):
		return "generatedTest"
	case sub == "generated-sources" || strings.HasPrefix(sub, "generated-sources/") ||
		sub == "generated" || strings.HasPrefix(sub, "generated/"):
		return "generatedSource"
	case sub == "classes" || strings.HasPrefix(sub, "classes/") ||
		sub == "test-classes" || strings.HasPrefix(sub, "test-classes/"):
		return "compiled"
	case sub == "site/apidocs" || strings.HasPrefix(sub, "site/apidocs/") ||
		sub == "apidocs" || strings.HasPrefix(sub, "apidocs/") ||
		sub == "docs/javadoc" || strings.HasPrefix(sub, "docs/javadoc/") ||
		sub == "javadoc" || strings.HasPrefix(sub, "javadoc/"):
		return "javadoc"
	default:
		return ""
	}
}

// OutputFolderKind classifies Maven/Gradle generated and compiled output folders under configured
// Maven output directories (default target/) or Gradle build/.
func (l JVMProjectLayout) OutputFolderKind(relPath string) string {
	rel := normalizeRelSlash(relPath)
	if rel == "" || len(l.Modules) == 0 {
		return ""
	}
	for _, outDir := range l.MavenOutputDirs {
		outDir = normalizeRelSlash(outDir)
		if outDir == "" {
			continue
		}
		if sub, ok := strings.CutPrefix(rel, outDir+"/"); ok {
			if kind := classifyOutputSubfolder(sub); kind != "" {
				return kind
			}
		}
	}
	parts := strings.Split(rel, "/")
	for i := 0; i < len(parts)-1; i++ {
		output := parts[i]
		if output != "target" && output != "build" {
			continue
		}
		prefix := strings.Join(parts[:i], "/")
		tool, ok := l.Modules[prefix]
		if !ok {
			continue
		}
		if (output == "target" && tool != "maven") || (output == "build" && tool != "gradle") {
			continue
		}
		if output == "target" {
			if _, hasCfg := l.MavenOutputDirs[prefix]; hasCfg {
				continue
			}
		}
		if kind := classifyOutputSubfolder(strings.Join(parts[i+1:], "/")); kind != "" {
			return kind
		}
	}
	return ""
}

// IsSubmoduleFolder reports whether relPath is a non-root Maven or Gradle module directory.
func (l JVMProjectLayout) IsSubmoduleFolder(relPath string) (string, bool) {
	rel := normalizeRelSlash(relPath)
	if rel == "" {
		return "", false
	}
	tool, ok := l.Modules[rel]
	return tool, ok
}

// RootModuleTool returns "maven" or "gradle" if the project root itself is a Maven/Gradle module.
func (l JVMProjectLayout) RootModuleTool() string {
	return l.Modules[""]
}

// IsJVMPackageFolder reports whether relPath is a package directory strictly nested inside a JVM source/test root.
func (l JVMProjectLayout) IsJVMPackageFolder(relPath string) bool {
	rel := normalizeRelSlash(relPath)
	if rel == "" {
		return false
	}
	// Exact root folders keep their source/test root icon, not package icon.
	if l.FolderRoleFor(rel) != FolderRoleNone {
		return false
	}
	if l.OutputFolderKind(rel) != "" {
		return false
	}
	rootRel, role := l.ContainingRootRole(rel)
	if role != FolderRoleSource && role != FolderRoleTest {
		return false
	}
	if len(l.Modules) > 0 || reJVMSourceDirSuffix.MatchString(rootRel) {
		return true
	}
	return false
}

// IsInJVMSourceOrTestRoot reports whether relPath (file or directory) resides inside a source or test root.
func (l JVMProjectLayout) IsInJVMSourceOrTestRoot(relPath string) (FolderRole, bool) {
	_, role := l.ContainingRootRole(relPath)
	if role == FolderRoleSource || role == FolderRoleTest {
		return role, true
	}
	return FolderRoleNone, false
}

// IsCompactBoundary reports whether compact-middle-packages MUST NOT merge across relPath.
// Module roots, source roots, test roots, resources roots, test-resources roots, and excluded roots
// never compact-merge with their children (e.g. src/main/java never merges into java/com).
func (l JVMProjectLayout) IsCompactBoundary(relPath string) bool {
	rel := normalizeRelSlash(relPath)
	if rel == "" {
		return true
	}
	if _, ok := l.Modules[rel]; ok {
		return true
	}
	if l.Roles[rel] != FolderRoleNone {
		return true
	}
	// Also guard standard JVM source/resources roots even before async layout completes.
	if strings.HasSuffix(rel, "/src/main/java") || rel == "src/main/java" ||
		strings.HasSuffix(rel, "/src/test/java") || rel == "src/test/java" ||
		strings.HasSuffix(rel, "/src/main/kotlin") || rel == "src/main/kotlin" ||
		strings.HasSuffix(rel, "/src/test/kotlin") || rel == "src/test/kotlin" ||
		strings.HasSuffix(rel, "/src/main/resources") || rel == "src/main/resources" ||
		strings.HasSuffix(rel, "/src/test/resources") || rel == "src/test/resources" {
		return true
	}
	return false
}

// IsCompactPackageChain reports whether a compacted directory chain starting at relPath
// should join segments with "." (JVM packages) instead of "/".
func (l JVMProjectLayout) IsCompactPackageChain(relPath string) bool {
	return l.IsJVMPackageFolder(relPath)
}
