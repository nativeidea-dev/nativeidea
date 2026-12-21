package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	mavenRuntimeClasspathRelFile = "target/nativeidea-runtime-cp.txt"
	mavenTestClasspathRelFile    = "target/nativeidea-test-cp.txt"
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
	utf8VM := JavaUTF8VMOptions(vmOptions)
	args := make([]string, 0, len(utf8VM)+len(programArgs)+2)
	args = append(args, utf8VM...)
	if argFilePath != "" {
		args = append(args, "@"+argFilePath)
	}
	args = append(args, mainClass)
	args = append(args, programArgs...)
	return args
}

// mavenClasspathCacheFresh reports whether cpFileAbs exists and is newer than all reactor pom.xml files.
func mavenClasspathCacheFresh(projectRoot string, mCtx MavenModuleContext, cpFileAbs string) bool {
	cpInfo, err := os.Stat(cpFileAbs)
	if err != nil || cpInfo.IsDir() {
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

// RunMavenJavaApplication compiles the owning Maven module (and upstream sibling modules via
// `-pl <module> -am`) and launches the target Java/Spring Boot main class via `java @<argfile>`
// with complete reactor + dependency classpath and UTF-8 console encoding flags.
func (f *Folder) RunMavenJavaApplication(ctx context.Context, opts MavenJavaRunOptions, emit func(GoEvent)) error {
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
		targets := f.DiscoverJavaRunTargets()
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

	mvnSettings := opts.MavenSettings
	if mvnSettings.RunnerJRE == "" && strings.TrimSpace(opts.JDKHome) != "" {
		mvnSettings.RunnerJRE = strings.TrimSpace(opts.JDKHome)
	}
	mvnSettings, err = f.resolveMavenSettings(mvnSettings)
	if err != nil {
		return err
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
	cacheFresh := mavenClasspathCacheFresh(f.Path, mCtx, cpFileAbs)

	// Step A (+ Step B when classpath cache is missing/stale): Compile with Maven & resolve runtime classpath.
	if opts.BuildBeforeRun || !cacheFresh {
		var mvnDirRel string
		var mvnArgs []string
		if !cacheFresh {
			mvnDirRel, mvnArgs = BuildMavenClasspathArgs(mCtx, mvnSettings, cpRelFile, scope, opts.BuildBeforeRun)
		} else {
			mvnDirRel, mvnArgs = BuildMavenCompileArgs(mCtx, mvnSettings, opts.IncludeTests)
		}
		mvnWorkDir, dirErr := f.taskDirectory(mvnDirRel)
		if dirErr != nil {
			return dirErr
		}
		resolvedMaven, cmdErr := f.resolveMavenCommand(mvnSettings, mvnExec, filepath.Clean(mvnDirRel), mvnWorkDir, opts.Environment)
		if cmdErr != nil {
			return cmdErr
		}
		mvnCmd := exec.CommandContext(ctx, resolvedMaven.Executable, mvnArgs...)
		mvnCmd.Dir = mvnWorkDir
		mvnCmd.Env = mavenEnvironmentWithResolved(mvnCmd.Environ(), mvnSettings, resolvedMaven, opts.Environment)
		if runErr := runTaskCommandWithTerminationTimeout(ctx, mvnCmd, false, opts.OutputEncoding, grace, emit); runErr != nil {
			return runErr
		}
		// Touch cache file mtime if Maven wrote it cleanly so repeated runs hit cache immediately.
		if _, statErr := os.Stat(cpFileAbs); statErr == nil {
			now := time.Now()
			_ = os.Chtimes(cpFileAbs, now, now)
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
			JDKHome:              opts.JDKHome,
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

	cpEntries := AssembleMavenRuntimeClasspath(f.Path, mCtx, opts.IncludeTests, depCPText, extraCP)
	classpath := joinClasspath(cpEntries)

	// Step B2: Write Windows-safe @argfile so huge Spring Boot classpaths never hit CreateProcess 32KB limit.
	var argFilePath string
	if classpath != "" {
		var argErr error
		argFilePath, argErr = WriteJavaArgFile(classpath)
		if argErr != nil {
			return argErr
		}
		defer os.Remove(argFilePath)
	}

	javaBin, err := JavaToolExecutable(opts.JDKHome, "java")
	if err != nil {
		return err
	}
	javaArgs := BuildMavenJavaLaunchArgs(argFilePath, opts.VMOptions, mainClass, opts.ProgramArgs)
	cmd := exec.CommandContext(ctx, javaBin, javaArgs...)
	cmd.Dir = workingDirectory
	cmd.Env = javaProcessEnvironment(os.Environ(), opts.JDKHome, opts.Environment)
	return runTaskCommandWithTerminationTimeout(ctx, cmd, false, opts.OutputEncoding, grace, emit)
}
