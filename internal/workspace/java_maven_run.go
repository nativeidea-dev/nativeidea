package workspace

import (
	"archive/zip"
	"context"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	mavenRuntimeClasspathRelFile = "target/nativeidea-runtime-cp.txt"
	mavenTestClasspathRelFile    = "target/nativeidea-test-cp.txt"
	javaUnixDirectClasspathLimit = 128 * 1024
)

// MavenModuleContext describes the aggregator root POM, owning module, and sibling
// reactor modules for compiling and launching a Java/Spring Boot class in Maven.
type MavenModuleContext struct {
	RootPomDir      string   // Project-relative slash path to aggregator/root pom.xml dir (usually ".")
	OwningModuleDir string   // Project-relative slash path to owning module dir (e.g. "sample-starter" or ".")
	IsMultiModule   bool     // True when running a submodule or multi-module reactor
	SiblingModules  []string // Project-relative slash paths of all other reactor modules
}

// MavenJavaRunOptions configures compiling and launching a Java/Spring Boot application
// in a single-module or multi-module Maven project.
type MavenJavaRunOptions struct {
	MavenSettings   MavenExecutionSettings
	MavenExecutable string // Defaults to "mvn" (prefers wrapper / configured Maven home)
	JDKHome         string
	ModuleDir       string // Project-relative module dir (optional; auto-detected from MainClass if empty)
	Directory       string // Working directory for the launched java process (defaults to ".")
	MainClass       string
	VMOptions       []string
	ProgramArgs     []string
	ExtraClasspath  []string
	Environment     []string
	OutputEncoding  string
	BuildBeforeRun  bool
	IncludeTests    bool
}

// ResolveMavenModuleContext locates the root aggregator POM, owning module directory, and
// sibling reactor modules for a target module directory and/or fully qualified main class.
func (f *Folder) ResolveMavenModuleContext(moduleDir, mainClass string) (MavenModuleContext, error) {
	if f == nil || f.Path == "" {
		return MavenModuleContext{}, fs.ErrInvalid
	}
	reactorModules := f.DiscoverMavenReactorModules()
	allModules := make([]string, 0, len(reactorModules))
	for _, m := range reactorModules {
		if m.Path != "" && m.Path != "." && !slices.Contains(allModules, m.Path) {
			allModules = append(allModules, m.Path)
		}
	}

	rootPomDir := "."
	if !fileIsRegular(filepath.Join(f.Path, "pom.xml")) {
		rootPomDir = ""
	}

	owning := strings.TrimSpace(moduleDir)
	if owning != "" {
		clean := filepath.ToSlash(filepath.Clean(owning))
		if !filepath.IsLocal(filepath.FromSlash(clean)) {
			return MavenModuleContext{}, fs.ErrInvalid
		}
		owning = clean
		// Walk upward from owning to nearest pom.xml if not directly on one.
		for cur := owning; ; cur = filepath.ToSlash(filepath.Dir(filepath.FromSlash(cur))) {
			abs := f.Path
			if cur != "." {
				abs = filepath.Join(f.Path, filepath.FromSlash(cur))
			}
			if fileIsRegular(filepath.Join(abs, "pom.xml")) {
				owning = cur
				break
			}
			if cur == "." || cur == "" {
				break
			}
		}
	}

	// If no explicit submodule was given (or ".") and the root has submodules, locate the
	// submodule that actually defines mainClass.
	if (owning == "" || owning == ".") && len(allModules) > 0 && strings.TrimSpace(mainClass) != "" {
		classRel := strings.ReplaceAll(strings.TrimSpace(mainClass), ".", "/") + ".java"
		for _, mod := range allModules {
			for _, srcPrefix := range []string{"src/main/java", "src/test/java"} {
				candidate := filepath.Join(f.Path, filepath.FromSlash(mod), filepath.FromSlash(srcPrefix), filepath.FromSlash(classRel))
				if fileIsRegular(candidate) {
					owning = mod
					break
				}
			}
			if owning != "" && owning != "." {
				break
			}
		}
	}

	if owning == "" {
		owning = "."
	}
	if rootPomDir == "" {
		rootPomDir = owning
	}

	var siblings []string
	for _, mod := range allModules {
		if mod != owning {
			siblings = append(siblings, mod)
		}
	}
	isMulti := owning != rootPomDir || len(allModules) > 0

	return MavenModuleContext{
		RootPomDir:      rootPomDir,
		OwningModuleDir: owning,
		IsMultiModule:   isMulti,
		SiblingModules:  siblings,
	}, nil
}

// BuildMavenCompileArgs returns the working directory (project-relative) and Maven CLI arguments
// to compile a single-module or multi-module Maven target (with `-pl <module> -am`).
func BuildMavenCompileArgs(mCtx MavenModuleContext, settings MavenExecutionSettings, includeTests bool) (workDir string, args []string) {
	goal := "compile"
	if includeTests {
		goal = "test-compile"
	}
	if mCtx.IsMultiModule && mCtx.OwningModuleDir != "" && mCtx.OwningModuleDir != "." {
		workDir = mCtx.RootPomDir
		if workDir == "" {
			workDir = "."
		}
		raw := []string{"-pl", mCtx.OwningModuleDir, "-am", goal}
		return workDir, mavenArguments(settings, raw)
	}
	workDir = mCtx.OwningModuleDir
	if workDir == "" {
		workDir = "."
	}
	return workDir, mavenArguments(settings, []string{goal})
}

// BuildMavenClasspathArgs returns the working directory (project-relative) and Maven CLI arguments
// to resolve the module's runtime/test dependency classpath via `dependency:build-classpath`.
// When includeCompile is true, compile/test-compile runs in the same reactor invocation so
// sibling multi-module artifacts resolve even without a prior `mvn install`.
func BuildMavenClasspathArgs(mCtx MavenModuleContext, settings MavenExecutionSettings, outputFile, scope string, includeCompile bool) (workDir string, args []string) {
	if scope == "" {
		scope = "runtime"
	}
	if outputFile == "" {
		if scope == "test" {
			outputFile = mavenTestClasspathRelFile
		} else {
			outputFile = mavenRuntimeClasspathRelFile
		}
	}
	var raw []string
	if mCtx.IsMultiModule && mCtx.OwningModuleDir != "" && mCtx.OwningModuleDir != "." {
		workDir = mCtx.RootPomDir
		if workDir == "" {
			workDir = "."
		}
		raw = append(raw, "-pl", mCtx.OwningModuleDir, "-am")
	} else {
		workDir = mCtx.OwningModuleDir
		if workDir == "" {
			workDir = "."
		}
	}
	if includeCompile {
		if scope == "test" {
			raw = append(raw, "test-compile")
		} else {
			raw = append(raw, "compile")
		}
	}
	raw = append(raw,
		"dependency:build-classpath",
		"-Dmdep.outputFile="+outputFile,
		"-DincludeScope="+scope,
	)
	return workDir, mavenArguments(settings, raw)
}

// SplitClasspath splits a classpath string (supporting both Windows ';' and Unix ':' separators
// while preserving Windows drive prefixes like "D:\...").
func SplitClasspath(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	// If the string contains ';' or Windows drive paths (e.g. "C:\" or "D:/"), split on ';'.
	sep := string(filepath.ListSeparator)
	if strings.ContainsRune(raw, ';') {
		sep = ";"
	} else if len(raw) >= 3 && ((raw[0] >= 'A' && raw[0] <= 'Z') || (raw[0] >= 'a' && raw[0] <= 'z')) && raw[1] == ':' && (raw[2] == '\\' || raw[2] == '/') {
		// Single Windows path entry with no separator.
		return []string{raw}
	} else if strings.ContainsRune(raw, ':') {
		sep = ":"
	}
	parts := strings.Split(raw, sep)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// AssembleMavenRuntimeClasspath builds the ordered classpath entries for launching a Maven module:
//  1. Owning module's target/test-classes (when includeTests) and target/classes
//  2. All sibling reactor modules' target/classes (ahead of .m2 JARs so uninstalled SNAPSHOTs work!)
//  3. Dependency JARs from `dependency:build-classpath`
//  4. Any extra classpath entries
func AssembleMavenRuntimeClasspath(projectRoot string, mCtx MavenModuleContext, includeTests bool, depClasspathText string, extraClasspath []string) []string {
	var entries []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || slices.Contains(entries, p) {
			return
		}
		entries = append(entries, p)
	}

	moduleAbs := func(rel string) string {
		if rel == "" || rel == "." {
			return projectRoot
		}
		return filepath.Join(projectRoot, filepath.FromSlash(rel))
	}

	owningAbs := moduleAbs(mCtx.OwningModuleDir)
	if includeTests {
		add(filepath.Join(owningAbs, "target", "test-classes"))
	}
	add(filepath.Join(owningAbs, "target", "classes"))

	// Sibling reactor modules' target/classes MUST precede ~/.m2 JARs so multi-module
	// Spring Boot projects run cleanly without requiring `mvn install`.
	for _, sib := range mCtx.SiblingModules {
		sibClasses := filepath.Join(moduleAbs(sib), "target", "classes")
		add(sibClasses)
	}

	for _, dep := range SplitClasspath(depClasspathText) {
		add(dep)
	}

	for _, extra := range extraClasspath {
		extra = strings.TrimSpace(extra)
		if extra == "" {
			continue
		}
		if !filepath.IsAbs(extra) {
			extra = filepath.Join(projectRoot, extra)
		}
		add(filepath.Clean(extra))
	}
	return entries
}

// FormatJavaArgFile formats a JDK 9+ `@argfile` passing `-cp "<escaped-classpath>"`.
// Backslashes and quotes are escaped per the Java Command-Line Argument Files specification
// so Windows paths with drive letters, backslashes, and spaces are parsed losslessly.
func FormatJavaArgFile(classpath string) string {
	escaped := strings.ReplaceAll(classpath, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return "-cp\n\"" + escaped + "\"\n"
}

// WriteJavaArgFile writes a temporary JDK 9+ `@argfile` for the given classpath and returns its path.
// The caller is responsible for removing the file after the Java process exits.
func WriteJavaArgFile(classpath string) (string, error) {
	f, err := os.CreateTemp("", "nativeidea-cp-*.argfile")
	if err != nil {
		return "", err
	}
	name := f.Name()
	if _, err := f.WriteString(FormatJavaArgFile(classpath)); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

// FormatJavaClasspathManifest builds a JAR Specification-compliant META-INF/MANIFEST.MF
// whose Class-Path header encodes every classpath entry as a file: URI folded so each
// line including \r\n is strictly <= 72 UTF-8 bytes.
func FormatJavaClasspathManifest(classpath string) string {
	return FormatJavaClasspathManifestForDir("", classpath)
}

// FormatJavaClasspathManifestForDir absolutizes relative classpath entries against workingDir
// (or the current working directory if workingDir is empty) before encoding them as file: URIs
// in META-INF/MANIFEST.MF.
func FormatJavaClasspathManifestForDir(workingDir, classpath string) string {
	entries := absolutizeClasspathEntries(workingDir, SplitClasspath(classpath))
	uris := make([]string, 0, len(entries))
	for _, entry := range entries {
		if uri := classpathEntryToFileURI(entry); uri != "" {
			uris = append(uris, uri)
		}
	}
	var b strings.Builder
	b.WriteString("Manifest-Version: 1.0\r\n")
	if len(uris) > 0 {
		b.WriteString(foldManifestLine("Class-Path: " + strings.Join(uris, " ")))
	}
	b.WriteString("\r\n")
	return b.String()
}

func foldManifestLine(line string) string {
	// JAR manifest lines must be <= 72 UTF-8 bytes INCLUDING the trailing "\r\n",
	// leaving at most 70 content bytes on the first line and 69 bytes after the
	// leading continuation space on subsequent lines.
	const maxContentBytes = 70
	if len(line) <= maxContentBytes {
		return line + "\r\n"
	}
	var b strings.Builder
	remaining := line
	first := true
	for len(remaining) > 0 {
		limit := maxContentBytes
		if !first {
			b.WriteByte(' ')
			limit = maxContentBytes - 1
		}
		if len(remaining) <= limit {
			b.WriteString(remaining)
			b.WriteString("\r\n")
			break
		}
		cut := limit
		for cut > 0 && !utf8.RuneStart(remaining[cut]) {
			cut--
		}
		if cut == 0 {
			_, cut = utf8.DecodeRuneInString(remaining)
		}
		b.WriteString(remaining[:cut])
		b.WriteString("\r\n")
		remaining = remaining[cut:]
		first = false
	}
	return b.String()
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func isClasspathEntryAbs(entry string) bool {
	if filepath.IsAbs(entry) || strings.HasPrefix(entry, "/") || strings.HasPrefix(entry, `\\`) || strings.HasPrefix(entry, "//") {
		return true
	}
	return len(entry) >= 2 && isASCIIAlpha(entry[0]) && entry[1] == ':'
}

func absolutizeClasspathEntries(workingDir string, entries []string) []string {
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if !isClasspathEntryAbs(entry) {
			if workingDir != "" {
				entry = filepath.Clean(filepath.Join(workingDir, entry))
			} else if abs, err := filepath.Abs(entry); err == nil {
				entry = abs
			}
		}
		if !slices.Contains(out, entry) {
			out = append(out, entry)
		}
	}
	return out
}

// extractVMOptionClasspath separates any user-supplied -cp / -classpath / --class-path
// flags out of vmOpts so they can be merged into the effective classpath instead of being
// silently shadowed by a trailing -cp or @argfile.
func extractVMOptionClasspath(vmOpts []string) (cleanVMOpts []string, userCP []string) {
	if len(vmOpts) == 0 {
		return nil, nil
	}
	cleanVMOpts = make([]string, 0, len(vmOpts))
	for i := 0; i < len(vmOpts); i++ {
		opt := vmOpts[i]
		switch {
		case opt == "-cp" || opt == "-classpath" || opt == "--class-path":
			if i+1 < len(vmOpts) {
				userCP = append(userCP, SplitClasspath(vmOpts[i+1])...)
				i++
			}
		case strings.HasPrefix(opt, "--class-path="):
			userCP = append(userCP, SplitClasspath(strings.TrimPrefix(opt, "--class-path="))...)
		case strings.HasPrefix(opt, "-classpath="):
			userCP = append(userCP, SplitClasspath(strings.TrimPrefix(opt, "-classpath="))...)
		case strings.HasPrefix(opt, "-cp="):
			userCP = append(userCP, SplitClasspath(strings.TrimPrefix(opt, "-cp="))...)
		default:
			cleanVMOpts = append(cleanVMOpts, opt)
		}
	}
	return cleanVMOpts, userCP
}

func classpathEntryToFileURI(entry string) string {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return ""
	}
	isDir := false
	if info, err := os.Stat(entry); err == nil {
		isDir = info.IsDir()
	} else {
		lower := strings.ToLower(entry)
		isDir = !strings.HasSuffix(lower, ".jar") && !strings.HasSuffix(lower, ".zip")
	}

	slash := strings.ReplaceAll(entry, `\`, "/")
	isUNC := strings.HasPrefix(slash, "//")
	isWinDrive := len(slash) >= 2 && isASCIIAlpha(slash[0]) && slash[1] == ':'
	if isWinDrive {
		slash = "/" + slash
	}

	rawParts := strings.Split(slash, "/")
	encodedParts := make([]string, len(rawParts))
	for i, seg := range rawParts {
		if seg == "" {
			encodedParts[i] = ""
			continue
		}
		if isWinDrive && i == 1 && len(seg) == 2 && isASCIIAlpha(seg[0]) && seg[1] == ':' {
			encodedParts[i] = seg
			continue
		}
		encodedParts[i] = url.PathEscape(seg)
	}
	encoded := strings.Join(encodedParts, "/")
	if isDir && !strings.HasSuffix(encoded, "/") {
		encoded += "/"
	}
	if isUNC {
		return "file:" + encoded
	}
	if !strings.HasPrefix(encoded, "/") {
		encoded = "/" + encoded
	}
	return "file://" + encoded
}

// WriteJavaClasspathJar creates a temporary classpath-only JAR containing META-INF/MANIFEST.MF
// for launching JDK <= 8 applications with long classpaths or on Windows without @argfile.
func WriteJavaClasspathJar(classpath string) (string, error) {
	return WriteJavaClasspathJarInDir("", classpath)
}

// WriteJavaClasspathJarInDir creates a temporary classpath-only JAR whose manifest Class-Path
// entries are absolutized relative to workingDir before being converted to file: URIs.
func WriteJavaClasspathJarInDir(workingDir, classpath string) (string, error) {
	f, err := os.CreateTemp("", "nativeidea-cp-*.jar")
	if err != nil {
		return "", err
	}
	name := f.Name()
	zw := zip.NewWriter(f)
	w, err := zw.Create("META-INF/MANIFEST.MF")
	if err != nil {
		_ = zw.Close()
		_ = f.Close()
		_ = os.Remove(name)
		return "", err
	}
	if _, err := w.Write([]byte(FormatJavaClasspathManifestForDir(workingDir, classpath))); err != nil {
		_ = zw.Close()
		_ = f.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

// PrepareJavaClasspathArgs selects the optimal, JDK-version-compatible way to pass classpath to java:
//   - JDK >= 9: uses @argfile on Windows or when len(classpath) > 4096; otherwise direct -cp.
//   - JDK <= 8 (or unknown): NEVER uses @argfile (unsupported before JEP 293). Uses direct -cp on
//     Unix when len(classpath) < 128 KB, or a temporary Classpath-only Manifest JAR on Windows or
//     when len(classpath) >= 128 KB.
func PrepareJavaClasspathArgs(javaBin, classpath string) (args []string, cleanup func(), err error) {
	return PrepareJavaClasspathArgsInDir(javaBin, "", classpath)
}

// PrepareJavaClasspathArgsInDir behaves like PrepareJavaClasspathArgs and resolves any relative
// classpath entries against workingDir before emitting a JDK <= 8 Manifest JAR.
func PrepareJavaClasspathArgsInDir(javaBin, workingDir, classpath string) (args []string, cleanup func(), err error) {
	return prepareJavaClasspathArgsForDir(runtime.GOOS, DetectJavaMajorVersion(javaBin), workingDir, classpath)
}

func prepareJavaClasspathArgsFor(goos string, javaMajor int, classpath string) (args []string, cleanup func(), err error) {
	return prepareJavaClasspathArgsForDir(goos, javaMajor, "", classpath)
}

func prepareJavaClasspathArgsForDir(goos string, javaMajor int, workingDir, classpath string) (args []string, cleanup func(), err error) {
	noop := func() {}
	classpath = strings.TrimSpace(classpath)
	if classpath == "" {
		return nil, noop, nil
	}
	if javaMajor >= 9 {
		if goos == "windows" || len(classpath) > 4096 {
			argFile, argErr := WriteJavaArgFile(classpath)
			if argErr != nil {
				return nil, noop, argErr
			}
			return []string{"@" + argFile}, func() { _ = os.Remove(argFile) }, nil
		}
		return []string{"-cp", classpath}, noop, nil
	}
	// JDK <= 8 (or unknown): @argfile is unsupported by the java launcher.
	if goos != "windows" && len(classpath) < javaUnixDirectClasspathLimit {
		return []string{"-cp", classpath}, noop, nil
	}
	jarPath, jarErr := WriteJavaClasspathJarInDir(workingDir, classpath)
	if jarErr != nil {
		return nil, noop, jarErr
	}
	return []string{"-cp", jarPath}, func() { _ = os.Remove(jarPath) }, nil
}

// JavaUTF8VMOptions prepends standard UTF-8 encoding JVM properties when not already set in existing.
func JavaUTF8VMOptions(existing []string) []string {
	var hasFile, hasStdout, hasStderr bool
	for _, opt := range existing {
		switch {
		case strings.HasPrefix(opt, "-Dfile.encoding="):
			hasFile = true
		case strings.HasPrefix(opt, "-Dsun.stdout.encoding="), strings.HasPrefix(opt, "-Dstdout.encoding="):
			hasStdout = true
		case strings.HasPrefix(opt, "-Dsun.stderr.encoding="), strings.HasPrefix(opt, "-Dstderr.encoding="):
			hasStderr = true
		}
	}
	out := make([]string, 0, len(existing)+3)
	if !hasFile {
		out = append(out, "-Dfile.encoding=UTF-8")
	}
	if !hasStdout {
		out = append(out, "-Dsun.stdout.encoding=UTF-8")
	}
	if !hasStderr {
		out = append(out, "-Dsun.stderr.encoding=UTF-8")
	}
	out = append(out, existing...)
	return out
}

// BuildMavenJavaLaunchArgs builds the `java` argv using UTF-8 VM options and `@<argfile>`.
func BuildMavenJavaLaunchArgs(argFilePath string, vmOptions []string, mainClass string, programArgs []string) []string {
	var cpArgs []string
	if argFilePath != "" {
		cpArgs = []string{"@" + argFilePath}
	}
	return BuildMavenJavaLaunchArgsWithCP(cpArgs, vmOptions, mainClass, programArgs)
}

// BuildMavenJavaLaunchArgsWithCP builds the `java` argv using UTF-8 VM options, prepared classpath args, and main class.
func BuildMavenJavaLaunchArgsWithCP(cpArgs, vmOptions []string, mainClass string, programArgs []string) []string {
	utf8VM := JavaUTF8VMOptions(vmOptions)
	args := make([]string, 0, len(utf8VM)+len(cpArgs)+len(programArgs)+1)
	args = append(args, utf8VM...)
	args = append(args, cpArgs...)
	args = append(args, mainClass)
	args = append(args, programArgs...)
	return args
}

// NormalizeMavenProfilesKey returns a canonical sorted comma-separated signature for ActiveProfiles,
// normalizing +id to id and -id to !id while filtering out control characters (\r, \n, \x00).
func NormalizeMavenProfilesKey(activeProfiles string) string {
	var tokens []string
	seen := make(map[string]bool)
	for _, raw := range strings.Split(activeProfiles, ",") {
		tok := strings.TrimSpace(raw)
		if tok == "" || strings.ContainsAny(tok, "\r\n\x00") {
			continue
		}
		negated := false
		for len(tok) > 0 {
			switch tok[0] {
			case '+':
				tok = strings.TrimSpace(tok[1:])
			case '-', '!':
				negated = true
				tok = strings.TrimSpace(tok[1:])
			default:
				goto parsedPrefix
			}
		}
	parsedPrefix:
		if tok == "" || strings.ContainsAny(tok, "\r\n\x00") {
			continue
		}
		if negated {
			tok = "!" + tok
		}
		if seen[tok] {
			continue
		}
		seen[tok] = true
		tokens = append(tokens, tok)
	}
	slices.Sort(tokens)
	return strings.Join(tokens, ",")
}

func mavenClasspathMetaPath(cpFileAbs string) string {
	return cpFileAbs + ".meta"
}

func readMavenClasspathMetaProfiles(cpFileAbs string) (profiles string, exists bool) {
	data, err := os.ReadFile(mavenClasspathMetaPath(cpFileAbs))
	if err != nil {
		return "", false
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && k == "profiles" {
			return NormalizeMavenProfilesKey(v), true
		}
	}
	return "", true
}

func writeMavenClasspathMeta(cpFileAbs, activeProfiles string) {
	metaPath := mavenClasspathMetaPath(cpFileAbs)
	payload := "profiles=" + NormalizeMavenProfilesKey(activeProfiles) + "\n"
	tmp, err := os.CreateTemp(filepath.Dir(metaPath), ".nativeidea-cp-meta-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.WriteString(payload); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, metaPath); err != nil {
		_ = os.Remove(tmpName)
	}
}

// mavenClasspathCacheFresh reports whether cpFileAbs exists, is newer than all reactor pom.xml files,
// and matches the normalized active Maven profile signature.
func mavenClasspathCacheFresh(projectRoot string, mCtx MavenModuleContext, cpFileAbs, activeProfiles string) bool {
	cpInfo, err := os.Stat(cpFileAbs)
	if err != nil || cpInfo.IsDir() {
		return false
	}
	wantProfiles := NormalizeMavenProfilesKey(activeProfiles)
	cachedProfiles, hasMeta := readMavenClasspathMetaProfiles(cpFileAbs)
	if hasMeta {
		if cachedProfiles != wantProfiles {
			return false
		}
	} else if wantProfiles != "" {
		return false
	}
	cpMod := cpInfo.ModTime()
	checkPom := func(relDir string) bool {
		pomAbs := filepath.Join(projectRoot, "pom.xml")
		if relDir != "" && relDir != "." {
			pomAbs = filepath.Join(projectRoot, filepath.FromSlash(relDir), "pom.xml")
		}
		info, statErr := os.Stat(pomAbs)
		if statErr != nil {
			return true
		}
		return !info.ModTime().After(cpMod)
	}
	if !checkPom(mCtx.RootPomDir) || !checkPom(mCtx.OwningModuleDir) {
		return false
	}
	for _, sib := range mCtx.SiblingModules {
		if !checkPom(sib) {
			return false
		}
	}
	return true
}

// ReadCachedMavenClasspath reads the cached runtime classpath file for a Maven module if present.
func (f *Folder) ReadCachedMavenClasspath(moduleDir string, includeTests bool) []string {
	mCtx, err := f.ResolveMavenModuleContext(moduleDir, "")
	if err != nil {
		return nil
	}
	relFile := mavenRuntimeClasspathRelFile
	if includeTests {
		relFile = mavenTestClasspathRelFile
	}
	owningAbs := f.Path
	if mCtx.OwningModuleDir != "" && mCtx.OwningModuleDir != "." {
		owningAbs = filepath.Join(f.Path, filepath.FromSlash(mCtx.OwningModuleDir))
	}
	data, err := os.ReadFile(filepath.Join(owningAbs, filepath.FromSlash(relFile)))
	if err != nil {
		return AssembleMavenRuntimeClasspath(f.Path, mCtx, includeTests, "", nil)
	}
	return AssembleMavenRuntimeClasspath(f.Path, mCtx, includeTests, string(data), nil)
}

// PrepareMavenJavaClasspath compiles the owning Maven module (and upstream sibling modules)
// as needed, ensures the profile-aware runtime/test classpath cache is fresh, resolves the
// effective target JDK, and returns the assembled classpath entries and resolved JDK home.
func (f *Folder) PrepareMavenJavaClasspath(ctx context.Context, opts MavenJavaRunOptions, emit func(GoEvent)) (cpEntries []string, resolvedJDKHome string, err error) {
	if emit == nil {
		emit = func(GoEvent) {}
	}
	if err := f.RequireTrust(); err != nil {
		return nil, "", err
	}
	if err := validateJavaEnvAndArgs(opts.VMOptions, opts.Environment); err != nil {
		return nil, "", err
	}
	if err := validateJavaEnvAndArgs(opts.ProgramArgs, nil); err != nil {
		return nil, "", err
	}

	mainClass := strings.TrimSpace(opts.MainClass)
	mCtx, err := f.ResolveMavenModuleContext(opts.ModuleDir, mainClass)
	if err != nil {
		return nil, "", err
	}

	mvnSettings := opts.MavenSettings
	resolvedJDKHome = strings.TrimSpace(opts.JDKHome)
	if resolvedJDKHome == "" {
		resolvedJDKHome = strings.TrimSpace(mvnSettings.RunnerJRE)
	}
	if resolvedJDKHome == "" {
		if _, explicitEnvJDK := LookupEnvSlice(opts.Environment, "JAVA_HOME"); !explicitEnvJDK {
			if res, resErr := f.ResolveProjectJDKForTarget("", mvnSettings.LocalRepository); resErr == nil {
				resolvedJDKHome = res.SDK.Home
				if res.Warning != "" && emit != nil {
					emit(GoEvent{Action: "output", Stream: GoStderr, Output: "[NativeIDEA] " + res.Warning + "\n"})
				}
			}
		}
	}
	if mvnSettings.RunnerJRE == "" && resolvedJDKHome != "" {
		mvnSettings.RunnerJRE = resolvedJDKHome
	}
	mvnSettings, err = f.resolveMavenSettings(mvnSettings)
	if err != nil {
		return nil, "", err
	}

	mvnExec := strings.TrimSpace(opts.MavenExecutable)
	if mvnExec == "" {
		mvnExec = "mvn"
	}

	scope := "runtime"
	cpRelFile := mavenRuntimeClasspathRelFile
	if opts.IncludeTests {
		scope = "test"
		cpRelFile = mavenTestClasspathRelFile
	}
	owningAbs := f.Path
	if mCtx.OwningModuleDir != "" && mCtx.OwningModuleDir != "." {
		owningAbs = filepath.Join(f.Path, filepath.FromSlash(mCtx.OwningModuleDir))
	}
	cpFileAbs := filepath.Join(owningAbs, filepath.FromSlash(cpRelFile))

	grace := ProcessTerminationTimeout(ctx)
	curProfiles := NormalizeMavenProfilesKey(mvnSettings.ActiveProfiles)
	prevProfiles, hasPrevMeta := readMavenClasspathMetaProfiles(cpFileAbs)
	profileChanged := (hasPrevMeta && prevProfiles != curProfiles) || (!hasPrevMeta && curProfiles != "")
	cacheFresh := mavenClasspathCacheFresh(f.Path, mCtx, cpFileAbs, mvnSettings.ActiveProfiles)

	// Step A (+ Step B when classpath cache is missing/stale): Compile with Maven & resolve runtime classpath.
	if opts.BuildBeforeRun || !cacheFresh {
		var mvnDirRel string
		var mvnArgs []string
		if !cacheFresh {
			mvnDirRel, mvnArgs = BuildMavenClasspathArgs(mCtx, mvnSettings, cpRelFile, scope, opts.BuildBeforeRun)
		} else {
			mvnDirRel, mvnArgs = BuildMavenCompileArgs(mCtx, mvnSettings, opts.IncludeTests)
		}
		if opts.BuildBeforeRun && profileChanged && !hasMavenProperty(mvnArgs, "maven.resources.overwrite") {
			mvnArgs = append(mvnArgs, "-Dmaven.resources.overwrite=true")
		}
		mvnWorkDir, dirErr := f.taskDirectory(mvnDirRel)
		if dirErr != nil {
			return nil, "", dirErr
		}
		resolvedMaven, cmdErr := f.resolveMavenCommand(mvnSettings, mvnExec, filepath.Clean(mvnDirRel), mvnWorkDir, opts.Environment)
		if cmdErr != nil {
			return nil, "", cmdErr
		}
		mvnCmd := exec.CommandContext(ctx, resolvedMaven.Executable, mvnArgs...)
		mvnCmd.Dir = mvnWorkDir
		mvnCmd.Env = mavenEnvironmentWithResolved(mvnCmd.Environ(), mvnSettings, resolvedMaven, opts.Environment)
		if runErr := runTaskCommandWithTerminationTimeout(ctx, mvnCmd, false, opts.OutputEncoding, grace, emit); runErr != nil {
			return nil, "", runErr
		}
		// Only record .meta after a build-enabled invocation so a BuildBeforeRun=false run
		// does not swallow -Dmaven.resources.overwrite=true for the next compile after a profile switch.
		if opts.BuildBeforeRun {
			if _, statErr := os.Stat(cpFileAbs); statErr == nil {
				now := time.Now()
				_ = os.Chtimes(cpFileAbs, now, now)
				writeMavenClasspathMeta(cpFileAbs, mvnSettings.ActiveProfiles)
			}
		}
	}

	// Read resolved dependency classpath (with graceful fallback to static POM local-repo JARs if file missing).
	var depCPText string
	if data, readErr := os.ReadFile(cpFileAbs); readErr == nil {
		depCPText = string(data)
	}
	extraCP := slices.Clone(opts.ExtraClasspath)
	if strings.TrimSpace(depCPText) == "" {
		if layout, layoutErr := f.ResolveJavaProjectClasspath(JavaBuildOptions{
			JDKHome:              resolvedJDKHome,
			Directory:            mCtx.OwningModuleDir,
			MavenLocalRepository: mvnSettings.LocalRepository,
		}); layoutErr == nil {
			if opts.IncludeTests {
				extraCP = append(extraCP, layout.TestClasspath...)
			} else {
				extraCP = append(extraCP, layout.MainClasspath...)
			}
		}
	}

	return AssembleMavenRuntimeClasspath(f.Path, mCtx, opts.IncludeTests, depCPText, extraCP), resolvedJDKHome, nil
}

// RunMavenJavaApplication compiles the owning Maven module (and upstream sibling modules via
// `-pl <module> -am`) and launches the target Java/Spring Boot main class with a JDK-version-aware
// classpath strategy, complete reactor + dependency classpath, and UTF-8 console encoding flags.
func (f *Folder) RunMavenJavaApplication(ctx context.Context, opts MavenJavaRunOptions, emit func(GoEvent)) error {
	if emit == nil {
		emit = func(GoEvent) {}
	}
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if err := validateJavaEnvAndArgs(opts.VMOptions, opts.Environment); err != nil {
		return err
	}
	if err := validateJavaEnvAndArgs(opts.ProgramArgs, nil); err != nil {
		return err
	}
	workingDirectory, err := f.taskDirectory(defaultJavaDir(opts.Directory))
	if err != nil {
		return err
	}

	mainClass := strings.TrimSpace(opts.MainClass)
	mCtx, err := f.ResolveMavenModuleContext(opts.ModuleDir, mainClass)
	if err != nil {
		return err
	}

	if mainClass == "" {
		targets := f.DiscoverJavaRunTargets(ctx)
		for _, t := range targets {
			if t.ModuleDir == mCtx.OwningModuleDir {
				mainClass = t.ClassName
				break
			}
		}
		if mainClass == "" && len(targets) > 0 {
			mainClass = targets[0].ClassName
		}
	}
	if mainClass == "" {
		return errors.New("no Java main class specified or detected")
	}

	opts.MainClass = mainClass
	cpEntries, resolvedJDKHome, err := f.PrepareMavenJavaClasspath(ctx, opts, emit)
	if err != nil {
		return err
	}
	cleanVMOpts, userCP := extractVMOptionClasspath(opts.VMOptions)
	cpEntries = absolutizeClasspathEntries(workingDirectory, append(cpEntries, userCP...))
	classpath := joinClasspath(cpEntries)

	javaBin, err := JavaToolExecutable(resolvedJDKHome, "java")
	if err != nil {
		return err
	}
	cpArgs, cleanupCP, err := PrepareJavaClasspathArgsInDir(javaBin, workingDirectory, classpath)
	if err != nil {
		return err
	}
	defer cleanupCP()

	grace := ProcessTerminationTimeout(ctx)
	javaArgs := BuildMavenJavaLaunchArgsWithCP(cpArgs, cleanVMOpts, mainClass, opts.ProgramArgs)
	cmd := exec.CommandContext(ctx, javaBin, javaArgs...)
	cmd.Dir = workingDirectory
	cmd.Env = javaProcessEnvironment(os.Environ(), resolvedJDKHome, opts.Environment)
	return runTaskCommandWithTerminationTimeout(ctx, cmd, false, opts.OutputEncoding, grace, emit)
}
