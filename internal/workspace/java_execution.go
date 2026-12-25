package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

// JavaBuildOptions configures an IDE-delegated javac compilation.
type JavaBuildOptions struct {
	JDKHome              string
	Directory            string
	IncludeTests         bool
	Incremental          bool
	SourceEncoding       string
	OutputDir            string
	TestOutputDir        string
	ExtraClasspath       []string
	JavacArgs            []string
	MavenLocalRepository string
	GradleUserHome       string
	Environment          []string
	OutputEncoding       string
}

// SingleJavaFileRunOptions configures running a standalone .java source file directly on the project JDK.
type SingleJavaFileRunOptions struct {
	JDKHome        string
	FilePath       string
	Directory      string
	VMOptions      []string
	ProgramArgs    []string
	ExtraClasspath []string
	Environment    []string
	OutputEncoding string
}

// JavaBuildResult summarizes a completed IDE Java build.
type JavaBuildResult struct {
	Layout          JavaClasspathLayout
	CompiledSources int
	CompiledTests   int
	MainOutputDir   string
	TestOutputDir   string
}

// JavaRunOptions configures an IDE Java application launch (`java -cp ...`).
type JavaRunOptions struct {
	JDKHome              string
	Directory            string
	MainClass            string
	ProgramArgs          []string
	VMOptions            []string
	ExtraClasspath       []string
	BuildBeforeRun       bool
	MavenLocalRepository string
	GradleUserHome       string
	Environment          []string
	OutputEncoding       string
}

// JavaTestOptions configures an IDE Java test run (`java -cp ...` test runner).
type JavaTestOptions struct {
	JDKHome              string
	Directory            string
	TestClass            string
	TestArgs             []string
	VMOptions            []string
	ExtraClasspath       []string
	BuildBeforeRun       bool
	MavenLocalRepository string
	GradleUserHome       string
	Environment          []string
	OutputEncoding       string
}

// RunJavaBuild compiles project Java sources into the resolved module output directory using javac.
func (f *Folder) RunJavaBuild(ctx context.Context, opts JavaBuildOptions, emit func(GoEvent)) (JavaBuildResult, error) {
	if err := f.RequireTrust(); err != nil {
		return JavaBuildResult{}, err
	}
	if err := validateJavaEnvAndArgs(opts.JavacArgs, opts.Environment); err != nil {
		return JavaBuildResult{}, err
	}
	workingDirectory, err := f.taskDirectory(defaultJavaDir(opts.Directory))
	if err != nil {
		return JavaBuildResult{}, err
	}
	resolvedJDK := strings.TrimSpace(opts.JDKHome)
	if resolvedJDK == "" {
		if _, explicitEnvJDK := LookupEnvSlice(opts.Environment, "JAVA_HOME"); !explicitEnvJDK {
			if res, resErr := f.ResolveProjectJDKForTarget("", opts.MavenLocalRepository); resErr == nil {
				resolvedJDK = res.SDK.Home
				if res.Warning != "" && emit != nil {
					emit(GoEvent{Action: "output", Stream: GoStderr, Output: "[NativeIDEA] " + res.Warning + "\n"})
				}
			}
		}
	}
	opts.JDKHome = resolvedJDK
	javacBin, err := JavaToolExecutable(opts.JDKHome, "javac")
	if err != nil {
		return JavaBuildResult{}, err
	}
	layout, err := f.ResolveJavaProjectClasspath(opts)
	if err != nil {
		return JavaBuildResult{}, err
	}

	mainSources, err := collectJavaFiles(layout.MainSourceDirs)
	if err != nil {
		return JavaBuildResult{}, err
	}
	var testSources []string
	if opts.IncludeTests {
		testSources, err = collectJavaFiles(layout.TestSourceDirs)
		if err != nil {
			return JavaBuildResult{}, err
		}
	}
	if len(mainSources) == 0 && len(testSources) == 0 {
		return JavaBuildResult{Layout: layout, MainOutputDir: layout.MainOutputDir, TestOutputDir: layout.TestOutputDir},
			errors.New("no Java source files found to compile")
	}

	grace := ProcessTerminationTimeout(ctx)
	env := javaProcessEnvironment(os.Environ(), opts.JDKHome, opts.Environment)
	result := JavaBuildResult{
		Layout:        layout,
		MainOutputDir: layout.MainOutputDir,
		TestOutputDir: layout.TestOutputDir,
	}

	if len(mainSources) > 0 {
		if err := os.MkdirAll(layout.MainOutputDir, 0755); err != nil {
			return JavaBuildResult{}, err
		}
		toCompile := mainSources
		if opts.Incremental {
			toCompile = filterIncrementalJavaSources(mainSources, layout.MainSourceDirs, layout.MainOutputDir)
		}
		if len(toCompile) > 0 {
			args := make([]string, 0, len(opts.JavacArgs)+len(toCompile)+8)
			args = append(args, opts.JavacArgs...)
			if layout.SourceEncoding != "" && !hasJavacFlag(opts.JavacArgs, "-encoding") {
				args = append(args, "-encoding", layout.SourceEncoding)
			}
			if len(layout.GeneratedSourceDirs) > 0 && !hasJavacFlag(opts.JavacArgs, "-s") {
				_ = os.MkdirAll(layout.GeneratedSourceDirs[0], 0755)
				args = append(args, "-s", layout.GeneratedSourceDirs[0])
			}
			args = append(args, "-d", layout.MainOutputDir)
			cpEntries := slices.Clone(layout.MainClasspath)
			if opts.Incremental {
				// Include existing compiled output directory so incremental compilation resolves unchanged classes.
				cpEntries = append([]string{layout.MainOutputDir}, cpEntries...)
			}
			if cp := joinClasspath(cpEntries); cp != "" {
				args = append(args, "-cp", cp)
			}
			args = append(args, toCompile...)
			cmd := procutil.CommandContext(ctx, javacBin, args...)
			cmd.Dir = workingDirectory
			cmd.Env = env
			if err := runTaskCommandWithTerminationTimeout(ctx, cmd, false, opts.OutputEncoding, grace, emit); err != nil {
				return result, err
			}
			result.CompiledSources = len(toCompile)
		}
	}

	if opts.IncludeTests && len(testSources) > 0 {
		if err := os.MkdirAll(layout.TestOutputDir, 0755); err != nil {
			return result, err
		}
		toCompile := testSources
		if opts.Incremental {
			toCompile = filterIncrementalJavaSources(testSources, layout.TestSourceDirs, layout.TestOutputDir)
		}
		if len(toCompile) > 0 {
			testCP := append([]string{layout.MainOutputDir}, layout.ResourceDirs...)
			if opts.Incremental {
				testCP = append([]string{layout.TestOutputDir}, testCP...)
			}
			testCP = append(testCP, layout.TestClasspath...)
			args := make([]string, 0, len(opts.JavacArgs)+len(toCompile)+6)
			args = append(args, opts.JavacArgs...)
			if layout.SourceEncoding != "" && !hasJavacFlag(opts.JavacArgs, "-encoding") {
				args = append(args, "-encoding", layout.SourceEncoding)
			}
			args = append(args, "-d", layout.TestOutputDir)
			if cp := joinClasspath(testCP); cp != "" {
				args = append(args, "-cp", cp)
			}
			args = append(args, toCompile...)
			cmd := procutil.CommandContext(ctx, javacBin, args...)
			cmd.Dir = workingDirectory
			cmd.Env = env
			if err := runTaskCommandWithTerminationTimeout(ctx, cmd, false, opts.OutputEncoding, grace, emit); err != nil {
				return result, err
			}
			result.CompiledTests = len(toCompile)
		}
	}

	return result, nil
}

// RunJavaApplication compiles (when BuildBeforeRun is set) and launches a Java application
// directly via `java -cp <classpath> <mainClass> <args...>`.
func (f *Folder) RunJavaApplication(ctx context.Context, opts JavaRunOptions, emit func(GoEvent)) error {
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
	resolvedJDK := strings.TrimSpace(opts.JDKHome)
	if resolvedJDK == "" {
		if _, explicitEnvJDK := LookupEnvSlice(opts.Environment, "JAVA_HOME"); !explicitEnvJDK {
			if res, resErr := f.ResolveProjectJDKForTarget("", opts.MavenLocalRepository); resErr == nil {
				resolvedJDK = res.SDK.Home
				if res.Warning != "" && emit != nil {
					emit(GoEvent{Action: "output", Stream: GoStderr, Output: "[NativeIDEA] " + res.Warning + "\n"})
				}
			}
		}
	}
	opts.JDKHome = resolvedJDK
	buildOpts := JavaBuildOptions{
		JDKHome:              opts.JDKHome,
		Directory:            opts.Directory,
		ExtraClasspath:       opts.ExtraClasspath,
		MavenLocalRepository: opts.MavenLocalRepository,
		GradleUserHome:       opts.GradleUserHome,
		Environment:          opts.Environment,
		OutputEncoding:       opts.OutputEncoding,
	}
	var layout JavaClasspathLayout
	if opts.BuildBeforeRun {
		buildResult, buildErr := f.RunJavaBuild(ctx, buildOpts, emit)
		if buildErr != nil {
			return buildErr
		}
		layout = buildResult.Layout
	} else {
		layout, err = f.ResolveJavaProjectClasspath(buildOpts)
		if err != nil {
			return err
		}
	}

	mainClass := strings.TrimSpace(opts.MainClass)
	if mainClass == "" {
		mainClass = layout.ResolvedMainCls
	}
	if mainClass == "" {
		mainClass = detectJavaMainClass(layout.MainSourceDirs)
	}
	if mainClass == "" {
		return errors.New("no Java main class specified or detected")
	}

	javaBin, err := JavaToolExecutable(opts.JDKHome, "java")
	if err != nil {
		return err
	}
	cleanVMOpts, userCP := extractVMOptionClasspath(opts.VMOptions)
	cpEntries := append([]string{layout.MainOutputDir}, layout.ResourceDirs...)
	cpEntries = append(cpEntries, layout.MainClasspath...)
	cpEntries = absolutizeClasspathEntries(workingDirectory, append(cpEntries, userCP...))
	vmOpts := JavaUTF8VMOptions(cleanVMOpts)
	args := make([]string, 0, len(vmOpts)+len(opts.ProgramArgs)+4)
	args = append(args, vmOpts...)
	if cp := joinClasspath(cpEntries); cp != "" {
		cpArgs, cleanupCP, cpErr := PrepareJavaClasspathArgsInDir(javaBin, workingDirectory, cp)
		if cpErr != nil {
			return cpErr
		}
		defer cleanupCP()
		args = append(args, cpArgs...)
	}
	args = append(args, mainClass)
	args = append(args, opts.ProgramArgs...)

	cmd := procutil.CommandContext(ctx, javaBin, args...)
	cmd.Dir = workingDirectory
	cmd.Env = javaProcessEnvironment(os.Environ(), opts.JDKHome, opts.Environment)
	return runTaskCommandWithTerminationTimeout(ctx, cmd, false, opts.OutputEncoding, ProcessTerminationTimeout(ctx), emit)
}

// RunSingleJavaFile runs a standalone .java file directly on the project JDK via
// JEP 330 source-file launch (`java [vmOptions...] [-cp ...] <file.java> [programArgs...]`).
func (f *Folder) RunSingleJavaFile(ctx context.Context, opts SingleJavaFileRunOptions, emit func(GoEvent)) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if err := validateJavaEnvAndArgs(opts.VMOptions, opts.Environment); err != nil {
		return err
	}
	if err := validateJavaEnvAndArgs(opts.ProgramArgs, nil); err != nil {
		return err
	}
	filePath := strings.TrimSpace(opts.FilePath)
	if filePath == "" || strings.ContainsRune(filePath, 0) || !strings.EqualFold(filepath.Ext(filePath), ".java") {
		return fs.ErrInvalid
	}
	workingDirectory, err := f.taskDirectory(defaultJavaDir(opts.Directory))
	if err != nil {
		return err
	}
	resolvedFile := filePath
	if !filepath.IsAbs(resolvedFile) {
		clean := filepath.Clean(resolvedFile)
		if !filepath.IsLocal(clean) {
			return fs.ErrInvalid
		}
		resolvedFile = filepath.Join(f.Path, clean)
	}
	info, err := os.Stat(resolvedFile)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fs.ErrInvalid
	}
	javaBin, err := JavaToolExecutable(opts.JDKHome, "java")
	if err != nil {
		return err
	}
	cleanVMOpts, userCP := extractVMOptionClasspath(opts.VMOptions)
	cpEntries := absolutizeClasspathEntries(workingDirectory, append(slices.Clone(opts.ExtraClasspath), userCP...))
	vmOpts := JavaUTF8VMOptions(cleanVMOpts)
	args := make([]string, 0, len(vmOpts)+len(opts.ProgramArgs)+4)
	args = append(args, vmOpts...)
	if cp := joinClasspath(cpEntries); cp != "" {
		cpArgs, cleanupCP, cpErr := PrepareJavaClasspathArgsInDir(javaBin, workingDirectory, cp)
		if cpErr != nil {
			return cpErr
		}
		defer cleanupCP()
		args = append(args, cpArgs...)
	}
	args = append(args, resolvedFile)
	args = append(args, opts.ProgramArgs...)

	cmd := procutil.CommandContext(ctx, javaBin, args...)
	cmd.Dir = workingDirectory
	cmd.Env = javaProcessEnvironment(os.Environ(), opts.JDKHome, opts.Environment)
	return runTaskCommandWithTerminationTimeout(ctx, cmd, false, opts.OutputEncoding, ProcessTerminationTimeout(ctx), emit)
}

// DetectJavaMainMethods returns zero-based line numbers of `main` methods declared in a .java source file.
func DetectJavaMainMethods(text string) []int {
	var lines []int
	for i, line := range strings.Split(text, "\n") {
		if javaMainMethodPattern.MatchString(line) || javaInstanceMainPattern.MatchString(line) {
			lines = append(lines, i)
		}
	}
	return lines
}

var javaInstanceMainPattern = regexp.MustCompile(`\bvoid\s+main\s*\(\s*(?:String(?:\s*\[\s*\]|\s*\.\.\.)\s+[A-Za-z_][A-Za-z0-9_]*)?\s*\)`)

func hasJavacFlag(args []string, flag string) bool {
	return slices.Contains(args, flag)
}

func filterIncrementalJavaSources(sources, sourceDirs []string, outputDir string) []string {
	var changed []string
	for _, src := range sources {
		srcInfo, err := os.Stat(src)
		if err != nil {
			changed = append(changed, src)
			continue
		}
		classRel := ""
		for _, root := range sourceDirs {
			if rel, relErr := filepath.Rel(root, src); relErr == nil && filepath.IsLocal(rel) && !strings.HasPrefix(rel, "..") {
				classRel = strings.TrimSuffix(rel, ".java") + ".class"
				break
			}
		}
		if classRel == "" {
			changed = append(changed, src)
			continue
		}
		classPath := filepath.Join(outputDir, classRel)
		clsInfo, statErr := os.Stat(classPath)
		if statErr != nil || srcInfo.ModTime().After(clsInfo.ModTime()) {
			changed = append(changed, src)
		}
	}
	return changed
}

// RunJavaTests compiles sources & tests (when BuildBeforeRun is set) and runs Java tests
// directly via the JDK `java` executable, emitting structured pass/fail test events.
func (f *Folder) RunJavaTests(ctx context.Context, opts JavaTestOptions, emit func(GoEvent)) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if err := validateJavaEnvAndArgs(opts.VMOptions, opts.Environment); err != nil {
		return err
	}
	if err := validateJavaEnvAndArgs(opts.TestArgs, nil); err != nil {
		return err
	}
	workingDirectory, err := f.taskDirectory(defaultJavaDir(opts.Directory))
	if err != nil {
		return err
	}
	resolvedJDK := strings.TrimSpace(opts.JDKHome)
	if resolvedJDK == "" {
		if _, explicitEnvJDK := LookupEnvSlice(opts.Environment, "JAVA_HOME"); !explicitEnvJDK {
			if res, resErr := f.ResolveProjectJDKForTarget("", opts.MavenLocalRepository); resErr == nil {
				resolvedJDK = res.SDK.Home
				if res.Warning != "" && emit != nil {
					emit(GoEvent{Action: "output", Stream: GoStderr, Output: "[NativeIDEA] " + res.Warning + "\n"})
				}
			}
		}
	}
	opts.JDKHome = resolvedJDK
	buildOpts := JavaBuildOptions{
		JDKHome:              opts.JDKHome,
		Directory:            opts.Directory,
		IncludeTests:         true,
		ExtraClasspath:       opts.ExtraClasspath,
		MavenLocalRepository: opts.MavenLocalRepository,
		GradleUserHome:       opts.GradleUserHome,
		Environment:          opts.Environment,
		OutputEncoding:       opts.OutputEncoding,
	}
	var layout JavaClasspathLayout
	if opts.BuildBeforeRun {
		buildResult, buildErr := f.RunJavaBuild(ctx, buildOpts, emit)
		if buildErr != nil {
			return buildErr
		}
		layout = buildResult.Layout
	} else {
		layout, err = f.ResolveJavaProjectClasspath(buildOpts)
		if err != nil {
			return err
		}
	}

	javaBin, err := JavaToolExecutable(opts.JDKHome, "java")
	if err != nil {
		return err
	}
	cleanVMOpts, userCP := extractVMOptionClasspath(opts.VMOptions)
	cpEntries := []string{layout.TestOutputDir, layout.MainOutputDir}
	cpEntries = append(cpEntries, layout.TestResources...)
	cpEntries = append(cpEntries, layout.ResourceDirs...)
	cpEntries = append(cpEntries, layout.TestClasspath...)
	cpEntries = absolutizeClasspathEntries(workingDirectory, append(cpEntries, userCP...))

	runnerArgs := buildJavaTestRunnerArgs(cpEntries, layout.TestSourceDirs, strings.TrimSpace(opts.TestClass), opts.TestArgs)
	vmOpts := JavaUTF8VMOptions(cleanVMOpts)
	args := make([]string, 0, len(vmOpts)+len(runnerArgs)+2)
	args = append(args, vmOpts...)
	if cp := joinClasspath(cpEntries); cp != "" {
		cpArgs, cleanupCP, cpErr := PrepareJavaClasspathArgsInDir(javaBin, workingDirectory, cp)
		if cpErr != nil {
			return cpErr
		}
		defer cleanupCP()
		args = append(args, cpArgs...)
	}
	args = append(args, runnerArgs...)

	cmd := procutil.CommandContext(ctx, javaBin, args...)
	cmd.Dir = workingDirectory
	cmd.Env = javaProcessEnvironment(os.Environ(), opts.JDKHome, opts.Environment)

	parser := newJavaTestEventParser()
	return runTaskCommandWithTerminationTimeout(ctx, cmd, false, opts.OutputEncoding, ProcessTerminationTimeout(ctx), func(event GoEvent) {
		if event.Stream == GoSystem {
			emit(event)
			return
		}
		emitted := parser.feed(event)
		if len(emitted) == 0 {
			emit(event)
			return
		}
		for _, item := range emitted {
			emit(item)
		}
	})
}

func buildJavaTestRunnerArgs(classpath, testSourceDirs []string, testClass string, extraArgs []string) []string {
	hasJUnit5 := false
	hasJUnit4 := false
	for _, entry := range classpath {
		base := strings.ToLower(filepath.Base(entry))
		if strings.Contains(base, "junit-platform-console") {
			hasJUnit5 = true
		}
		if strings.HasPrefix(base, "junit-4") || base == "junit.jar" {
			hasJUnit4 = true
		}
	}
	if hasJUnit5 {
		args := []string{"org.junit.platform.console.ConsoleLauncher", "--details=tree"}
		if testClass != "" {
			if strings.Contains(testClass, "#") {
				args = append(args, "--select-method", testClass)
			} else {
				args = append(args, "--select-class", testClass)
			}
		} else {
			args = append(args, "--scan-classpath")
		}
		return append(args, extraArgs...)
	}
	if hasJUnit4 {
		classes := []string{}
		if testClass != "" {
			cls, _, _ := strings.Cut(testClass, "#")
			classes = append(classes, cls)
		} else {
			classes = detectJavaTestClasses(testSourceDirs)
		}
		args := append([]string{"org.junit.runner.JUnitCore"}, classes...)
		return append(args, extraArgs...)
	}
	// Fallback: invoke JUnit Platform ConsoleLauncher when no explicit JAR was detected,
	// or direct test class if a specific class was requested and no launcher JAR exists.
	args := []string{"org.junit.platform.console.ConsoleLauncher"}
	if testClass != "" {
		if strings.Contains(testClass, "#") {
			args = append(args, "--select-method", testClass)
		} else {
			args = append(args, "--select-class", testClass)
		}
	} else {
		args = append(args, "--scan-classpath")
	}
	return append(args, extraArgs...)
}

var (
	javacDiagnosticPattern = regexp.MustCompile(`^(.+\.java):([0-9]+)(?::([0-9]+))?:[ \t]*(error|warning):[ \t]*(.*)$`)
)

// JavaBuildMessages extracts javac compiler diagnostics into editor source coordinates.
func (f *Folder) JavaBuildMessages(directory, stderr string) []GoBuildMessage {
	workingDirectory, err := f.taskDirectory(defaultJavaDir(directory))
	if err != nil {
		return nil
	}
	root, err := filepath.EvalSymlinks(f.Path)
	if err != nil {
		return nil
	}
	linesByFile := make(map[string][]string)
	var messages []GoBuildMessage
	for line := range strings.SplitSeq(stderr, "\n") {
		trimmed := strings.TrimSpace(line)
		fields := javacDiagnosticPattern.FindStringSubmatch(trimmed)
		if fields == nil {
			continue
		}
		sev := strings.ToLower(fields[4])
		path := fields[1]
		if !filepath.IsAbs(path) {
			path = filepath.Join(workingDirectory, path)
		}
		if realPath, evalErr := filepath.EvalSymlinks(path); evalErr == nil {
			path = realPath
		}
		name, relErr := filepath.Rel(root, path)
		if relErr != nil || !filepath.IsLocal(name) {
			messages = append(messages, GoBuildMessage{Text: trimmed, Severity: sev})
			continue
		}
		row, _ := strconv.Atoi(fields[2])
		column := 1
		if fields[3] != "" {
			if c, convErr := strconv.Atoi(fields[3]); convErr == nil && c > 0 {
				column = c
			}
		}
		lines, seen := linesByFile[name]
		if !seen {
			if doc, docErr := f.OpenDocument(name); docErr == nil {
				lines = strings.Split(doc.Text, "\n")
			}
			linesByFile[name] = lines
		}
		if row < 1 || row > len(lines) {
			messages = append(messages, GoBuildMessage{
				SourceLocation: SourceLocation{Path: name, Start: Position{Line: max(0, row-1)}},
				Text:           fields[5],
				Severity:       sev,
			})
			continue
		}
		text := lines[row-1]
		at := Position{Line: row - 1, Column: UTF16Len(text[:min(column-1, len(text))])}
		messages = append(messages, GoBuildMessage{
			SourceLocation: SourceLocation{Path: name, Start: at, End: at},
			Text:           fields[5],
			Severity:       sev,
		})
	}
	return messages
}

type javaTestEventParser struct {
	pending      string
	currentClass string
}

func newJavaTestEventParser() *javaTestEventParser {
	return &javaTestEventParser{}
}

var (
	// Matches: PASS com.example.AppTest#testAdd (0.012s) | FAIL ... | SKIP ...
	javaStructuredTestLine = regexp.MustCompile(`^(PASS|FAIL|SKIP|RUN)\s+([A-Za-z0-9_.$]+)[#.](\S+?)(?:\(\))?(?:\s+\(([0-9.]+)s\))?(?:\s*-\s*(.*))?$`)
	// Matches Gradle-style: com.example.AppTest > testAdd() PASSED
	javaGradleTestLine = regexp.MustCompile(`^([A-Za-z0-9_.$]+)\s+>\s+([A-Za-z0-9_$]+)(?:\(\))?\s+(PASSED|FAILED|SKIPPED)(?:\s+\(([0-9.]+)s\))?$`)
	// Matches JUnit Platform console tree class header: ├─ AppTest ✔ or └─ com.example.AppTest
	javaJUnitTreeClassLine = regexp.MustCompile(`^[│\s]*[├└]─\s+([A-Za-z0-9_.$]+)(?:\s+[✔✘✓✗]|$)`)
	// Matches JUnit Platform console tree method: │  ├─ testAdd() ✔ or │  └─ testFail() ✘ reason
	javaJUnitTreeMethodLine = regexp.MustCompile(`^[│\s]*[├└]─\s+([A-Za-z0-9_$]+)\(\)\s+([✔✘✓✗⊘])(?:\s+(.*))?$`)
)

func (p *javaTestEventParser) feed(event GoEvent) []GoEvent {
	p.pending += event.Output
	var out []GoEvent
	for {
		idx := strings.IndexByte(p.pending, '\n')
		if idx < 0 {
			break
		}
		line := p.pending[:idx+1]
		p.pending = p.pending[idx+1:]
		out = append(out, p.parseLine(line, event.Stream)...)
	}
	return out
}

func (p *javaTestEventParser) parseLine(line string, stream GoOutputStream) []GoEvent {
	trimmed := strings.TrimSpace(line)
	if match := javaStructuredTestLine.FindStringSubmatch(trimmed); match != nil {
		action := strings.ToLower(match[1])
		elapsed, _ := strconv.ParseFloat(match[4], 64)
		return []GoEvent{{
			Action:  action,
			Package: match[2],
			Test:    match[3],
			Elapsed: elapsed,
			Output:  line,
			Stream:  stream,
		}}
	}
	if match := javaGradleTestLine.FindStringSubmatch(trimmed); match != nil {
		action := "pass"
		switch match[3] {
		case "FAILED":
			action = "fail"
		case "SKIPPED":
			action = "skip"
		}
		elapsed, _ := strconv.ParseFloat(match[4], 64)
		return []GoEvent{{
			Action:  action,
			Package: match[1],
			Test:    match[2],
			Elapsed: elapsed,
			Output:  line,
			Stream:  stream,
		}}
	}
	if match := javaJUnitTreeMethodLine.FindStringSubmatch(trimmed); match != nil {
		action := "pass"
		switch match[2] {
		case "✘", "✗":
			action = "fail"
		case "⊘":
			action = "skip"
		}
		pkg := p.currentClass
		if pkg == "" {
			pkg = "JUnit"
		}
		return []GoEvent{{
			Action:  action,
			Package: pkg,
			Test:    match[1],
			Output:  line,
			Stream:  stream,
		}}
	}
	if match := javaJUnitTreeClassLine.FindStringSubmatch(trimmed); match != nil {
		name := match[1]
		if name != "JUnit" && name != "Jupiter" && !strings.EqualFold(name, "vintage") {
			p.currentClass = name
		}
	}
	return []GoEvent{{Action: "output", Output: line, Stream: stream}}
}

func collectJavaFiles(dirs []string) ([]string, error) {
	var files []string
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			if strings.HasSuffix(d.Name(), ".java") {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	slices.Sort(files)
	return files, nil
}

var (
	javaPackageDeclPattern = regexp.MustCompile(`(?m)^\s*package\s+([A-Za-z0-9_.]+)\s*;`)
	javaMainMethodPattern  = regexp.MustCompile(`public\s+static\s+void\s+main\s*\(\s*String`)
	javaTestAnnoPattern    = regexp.MustCompile(`@Test\b|extends\s+TestCase\b`)
)

func detectJavaMainClass(sourceDirs []string) string {
	files, err := collectJavaFiles(sourceDirs)
	if err != nil {
		return ""
	}
	for _, file := range files {
		data, readErr := os.ReadFile(file)
		if readErr != nil {
			continue
		}
		text := string(data)
		if !javaMainMethodPattern.MatchString(text) {
			continue
		}
		return javaClassNameFromSource(file, text)
	}
	return ""
}

func detectJavaTestClasses(testSourceDirs []string) []string {
	files, err := collectJavaFiles(testSourceDirs)
	if err != nil {
		return nil
	}
	var classes []string
	for _, file := range files {
		data, readErr := os.ReadFile(file)
		if readErr != nil {
			continue
		}
		text := string(data)
		base := strings.TrimSuffix(filepath.Base(file), ".java")
		if javaTestAnnoPattern.MatchString(text) || strings.HasSuffix(base, "Test") || strings.HasSuffix(base, "Tests") {
			classes = append(classes, javaClassNameFromSource(file, text))
		}
	}
	return classes
}

func javaClassNameFromSource(file, text string) string {
	base := strings.TrimSuffix(filepath.Base(file), ".java")
	if match := javaPackageDeclPattern.FindStringSubmatch(text); match != nil {
		return match[1] + "." + base
	}
	return base
}

func joinClasspath(entries []string) string {
	filtered := make([]string, 0, len(entries))
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry != "" && !slices.Contains(filtered, entry) {
			filtered = append(filtered, entry)
		}
	}
	return strings.Join(filtered, string(filepath.ListSeparator))
}

func validateJavaEnvAndArgs(args, environment []string) error {
	for _, arg := range args {
		if strings.ContainsRune(arg, 0) {
			return fs.ErrInvalid
		}
	}
	for _, entry := range environment {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || key == "" || strings.ContainsAny(entry, "\x00\r\n") {
			return fs.ErrInvalid
		}
	}
	return nil
}

func javaProcessEnvironment(base []string, jdkHome string, configured []string) []string {
	return EnrichSubprocessEnv(base, configured, SubprocessEnvOptions{
		PreferredJDKHome: jdkHome,
	})
}
