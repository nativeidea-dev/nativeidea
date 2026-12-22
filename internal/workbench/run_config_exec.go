package workbench

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

// resolveRunConfigEnv merges .env files, type-specific environment variables,
// and explicit GenericEnvironment entries (later entries override earlier ones).
func resolveRunConfigEnv(root string, config goRunConfig) ([]string, error) {
	var merged []string
	setKV := func(k, v string) {
		prefix := k + "="
		for i, existing := range merged {
			if strings.HasPrefix(existing, prefix) {
				merged[i] = prefix + v
				return
			}
		}
		merged = append(merged, prefix+v)
	}

	// 1. Load project-relative .env files (restricted to project root).
	if root != "" {
		for _, rel := range config.EnvFiles {
			rel = strings.TrimSpace(rel)
			if rel == "" || !filepath.IsLocal(rel) {
				continue
			}
			data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
			if err != nil {
				continue
			}
			for _, line := range strings.Split(string(data), "\n") {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				line = strings.TrimPrefix(line, "export ")
				k, v, ok := strings.Cut(line, "=")
				if !ok {
					continue
				}
				k = strings.TrimSpace(k)
				v = strings.TrimSpace(v)
				if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
					v = v[1 : len(v)-1]
				}
				if k != "" {
					setKV(k, v)
				}
			}
		}
	}

	// 2. Type-specific env injections.
	p := hydrateRunConfigParams(config)
	switch config.TypeID {
	case "flask":
		if app := strings.TrimSpace(p["app"]); app != "" {
			setKV("FLASK_APP", app)
		}
		if rcOn(p, "debug") {
			setKV("FLASK_DEBUG", "1")
		}
	case "tomcat":
		if home := strings.TrimSpace(p["tomcatHome"]); home != "" {
			setKV("CATALINA_HOME", home)
		}
		if base := strings.TrimSpace(p["tomcatBase"]); base != "" {
			setKV("CATALINA_BASE", base)
		}
		if jre := strings.TrimSpace(p["jre"]); jre != "" {
			setKV("JAVA_HOME", jre)
		}
		if vm := strings.TrimSpace(p["vmOptions"]); vm != "" {
			setKV("CATALINA_OPTS", vm)
		}
	case "npm":
		if interp := strings.TrimSpace(p["nodeInterpreter"]); interp != "" {
			binDir := filepath.Dir(interp)
			if curPath := os.Getenv("PATH"); curPath != "" {
				setKV("PATH", binDir+string(os.PathListSeparator)+curPath)
			} else {
				setKV("PATH", binDir)
			}
		}
	}

	// 3. Explicit user environment variables take highest precedence.
	explicit, err := parseRunEnvironment(config.GenericEnvironment)
	if err != nil {
		return nil, err
	}
	for _, entry := range explicit {
		if k, v, ok := strings.Cut(entry, "="); ok {
			setKV(k, v)
		}
	}
	return merged, nil
}

type javaAppLaunchSpec struct {
	JDKHome        string
	ModuleDir      string
	MainClass      string
	VMOptions      []string
	ProgramArgs    []string
	IncludeTests   bool
	BuildBeforeRun bool
}

// resolveJavaAppLaunch extracts the full typed launch parameters for Spring Boot
// and Java Application configurations, with full backward compatibility for legacy
// configs that only populated ArgumentsText and ModuleDir.
func resolveJavaAppLaunch(config goRunConfig) (javaAppLaunchSpec, error) {
	p := hydrateRunConfigParams(config)
	spec := javaAppLaunchSpec{
		JDKHome:        strings.TrimSpace(p["jre"]),
		ModuleDir:      strings.TrimSpace(p["module"]),
		MainClass:      strings.TrimSpace(p["mainClass"]),
		IncludeTests:   p["classpath"] == jvmClasspathTest,
		BuildBeforeRun: config.BuildPolicy != "noBuild",
	}
	if spec.ModuleDir == jvmRootModule {
		spec.ModuleDir = "."
	}
	if spec.ModuleDir == "" {
		spec.ModuleDir = strings.TrimSpace(config.ModuleDir)
	}
	if vmText := strings.TrimSpace(p["vmOptions"]); vmText != "" {
		vm, err := parseRunArguments(vmText)
		if err != nil {
			return javaAppLaunchSpec{}, err
		}
		spec.VMOptions = append(spec.VMOptions, vm...)
	}
	if config.TypeID == "spring-boot" {
		if prof := strings.TrimSpace(p["activeProfiles"]); prof != "" {
			spec.ProgramArgs = append(spec.ProgramArgs, "--spring.profiles.active="+prof)
		}
	}
	if progText := strings.TrimSpace(p["programArgs"]); progText != "" {
		prog, err := parseRunArguments(progText)
		if err != nil {
			return javaAppLaunchSpec{}, err
		}
		spec.ProgramArgs = append(spec.ProgramArgs, prog...)
	}
	return spec, nil
}

// resolveMavenLaunch extracts executable, argv, and working directory for Maven run configs.
func resolveMavenLaunch(config goRunConfig) (exe string, args []string, workDir string, err error) {
	p := hydrateRunConfigParams(config)
	hasStructured := len(config.Params) > 0
	if !hasStructured {
		args, err = parseRunArguments(config.ArgumentsText)
		if err != nil {
			return "", nil, "", err
		}
		exe = firstNonEmpty(strings.TrimSpace(config.Executable), "mvn")
		workDir = firstNonEmpty(strings.TrimSpace(config.WorkingDirectory), ".")
		return exe, args, workDir, nil
	}
	exe = rcWrapperCmd("mvnw", "mvnw.cmd", "mvn", rcOn(p, "wrapper"))
	if t, err := parseRunArguments(p["tasks"]); err != nil {
		return "", nil, "", err
	} else {
		args = append(args, t...)
	}
	if a, err := parseRunArguments(p["arguments"]); err != nil {
		return "", nil, "", err
	} else {
		args = append(args, a...)
	}
	goals := rcWords(p["tasks"])
	vm, vmErr := parseRunArguments(p["vmOptions"])
	if vmErr != nil {
		return "", nil, "", vmErr
	}
	hasBoot := false
	hasTest := false
	for _, g := range goals {
		if rcIsSpringBootRunGoal(g) {
			hasBoot = true
		}
		if rcIsMavenTestGoal(g) {
			hasTest = true
		}
	}
	if hasBoot {
		if len(vm) > 0 {
			args = append(args, "-Dspring-boot.run.jvmArguments="+rcJoinPropertyArgs(vm))
		}
		if prof := strings.TrimSpace(p["activeProfiles"]); prof != "" {
			args = append(args, "-Dspring-boot.run.profiles="+prof)
		}
	} else if len(vm) > 0 && hasTest {
		args = append(args, "-DargLine="+rcJoinPropertyArgs(vm))
	}
	workDir = firstNonEmpty(strings.TrimSpace(p["projectDir"]), strings.TrimSpace(config.WorkingDirectory), ".")
	return exe, args, workDir, nil
}

// resolveGradleLaunch extracts executable, argv, and working directory for Gradle run configs.
func resolveGradleLaunch(config goRunConfig) (exe string, args []string, workDir string, err error) {
	p := hydrateRunConfigParams(config)
	hasStructured := len(config.Params) > 0
	if !hasStructured {
		args, err = parseRunArguments(config.ArgumentsText)
		if err != nil {
			return "", nil, "", err
		}
		exe = firstNonEmpty(strings.TrimSpace(config.Executable), "gradle")
		workDir = firstNonEmpty(strings.TrimSpace(config.WorkingDirectory), ".")
		return exe, args, workDir, nil
	}
	exe = rcWrapperCmd("gradlew", "gradlew.bat", "gradle", rcOn(p, "wrapper"))
	if t, err := parseRunArguments(p["tasks"]); err != nil {
		return "", nil, "", err
	} else {
		args = append(args, t...)
	}
	if a, err := parseRunArguments(p["arguments"]); err != nil {
		return "", nil, "", err
	} else {
		args = append(args, a...)
	}
	tasks := rcWords(p["tasks"])
	for _, t := range tasks {
		if rcIsGradleBootRunTask(t) {
			if prof := strings.TrimSpace(p["activeProfiles"]); prof != "" {
				args = append(args, "-Dspring.profiles.active="+prof)
			}
			break
		}
	}
	workDir = firstNonEmpty(strings.TrimSpace(p["projectDir"]), strings.TrimSpace(config.WorkingDirectory), ".")
	return exe, args, workDir, nil
}

// resolveShellLaunch extracts direct executable + argv for Shell Script configs across all 3 modes.
func resolveShellLaunch(config goRunConfig) (exe string, args []string, err error) {
	p := hydrateRunConfigParams(config)
	switch p["mode"] {
	case "text":
		script := p["script"]
		if strings.TrimSpace(script) == "" {
			return "", nil, errors.New("script text is required")
		}
		if runtime.GOOS == "windows" {
			return "cmd", []string{"/C", script}, nil
		}
		return "/bin/sh", []string{"-c", script}, nil
	case "command":
		cmd := strings.TrimSpace(p["command"])
		if cmd == "" {
			return "", nil, errors.New("command is required")
		}
		args, err = parseRunArguments(p["args"])
		return cmd, args, err
	default:
		path := strings.TrimSpace(p["path"])
		if path == "" {
			if strings.TrimSpace(config.Executable) != "" {
				args, err = parseRunArguments(config.ArgumentsText)
				return strings.TrimSpace(config.Executable), args, err
			}
			return "", nil, errors.New("script path is required")
		}
		opts, err := parseRunArguments(p["options"])
		if err != nil {
			return "", nil, err
		}
		interp := strings.TrimSpace(p["interpreter"])
		if interp == "" {
			return path, opts, nil
		}
		interpOpts, err := parseRunArguments(p["interpreterOptions"])
		if err != nil {
			return "", nil, err
		}
		args = append(interpOpts, path)
		args = append(args, opts...)
		return interp, args, nil
	}
}

// beforeLaunchSnapshot captures UI Signal state on the NSGo engine goroutine
// so background before-launch tasks never read reactive Signals off-thread.
type beforeLaunchSnapshot struct {
	root           string
	encoding       string
	hasMaven       bool
	hasGradle      bool
	mavenSettings  workspace.MavenExecutionSettings
	gradleSettings workspace.GradleExecutionSettings
}

func (w *workbench) snapshotBeforeLaunch(tree *projectTree, config goRunConfig) beforeLaunchSnapshot {
	if len(config.BeforeLaunch) == 0 || tree == nil || tree.root == nil {
		return beforeLaunchSnapshot{}
	}
	root := tree.root.Path
	mvnPrefs := w.effectiveMavenExecutionSettings(root)
	mvnPrefs.RunnerJRE = w.effectiveJavaJDKForRoot(root, mvnPrefs.RunnerJRE)
	return beforeLaunchSnapshot{
		root:           root,
		encoding:       w.effectiveConsolePreferences(root).Encoding,
		hasMaven:       mavenProjectPresent(tree),
		hasGradle:      gradleProjectPresent(tree),
		mavenSettings:  mvnPrefs,
		gradleSettings: w.effectiveGradleExecutionSettings(root),
	}
}

// runBeforeLaunchTasks executes a configuration's Before launch tasks in order,
// stopping on the first error, using only snapshotted values safe for background goroutines.
func runBeforeLaunchTasks(
	ctx context.Context,
	folder *workspace.Folder,
	config goRunConfig,
	snap beforeLaunchSnapshot,
	emit func(workspace.GoEvent),
) error {
	if len(config.BeforeLaunch) == 0 || folder == nil {
		return nil
	}
	root := snap.root
	if root == "" {
		root = folder.Path
	}
	encoding := snap.encoding
	for _, task := range config.BeforeLaunch {
		switch task.Kind {
		case "build":
			if snap.hasMaven {
				if err := folder.RunMaven(ctx, snap.mavenSettings, "mvn", []string{"compile"}, ".", nil, encoding, emit); err != nil {
					return err
				}
			} else if snap.hasGradle {
				if err := folder.RunGradle(ctx, snap.gradleSettings, "gradle", []string{"classes"}, ".", nil, encoding, emit); err != nil {
					return err
				}
			} else if projectHasGoFiles(root) {
				if err := folder.RunGo(ctx, workspace.GoTask{Kind: workspace.GoBuild, Directory: ".", Package: "./..."}, emit); err != nil {
					return err
				}
			}
		case "buildModule":
			mod := strings.TrimSpace(task.Target)
			if mod == "" {
				mod = config.ModuleDir
			}
			if snap.hasMaven && mod != "" && mod != "." {
				safeMod, err := sanitizeMavenModuleDir(mod)
				if err != nil {
					return err
				}
				if safeMod != "" {
					if err := folder.RunMaven(ctx, snap.mavenSettings, "mvn", []string{"-pl", safeMod, "-am", "compile"}, ".", nil, encoding, emit); err != nil {
						return err
					}
				}
			}
		case "maven":
			args, err := parseRunArguments(task.Target)
			if err != nil {
				return err
			}
			if len(args) > 0 {
				dir := firstNonEmpty(task.ProjectDir, ".")
				if err := folder.RunMaven(ctx, snap.mavenSettings, "mvn", args, dir, nil, encoding, emit); err != nil {
					return err
				}
			}
		case "gradle":
			args, err := parseRunArguments(task.Target)
			if err != nil {
				return err
			}
			if len(args) > 0 {
				dir := firstNonEmpty(task.ProjectDir, ".")
				if err := folder.RunGradle(ctx, snap.gradleSettings, "gradle", args, dir, nil, encoding, emit); err != nil {
					return err
				}
			}
		case "command":
			cmdText := strings.TrimSpace(task.Target)
			if cmdText == "" {
				continue
			}
			shellBin, shellArgs := "/bin/sh", []string{"-c", cmdText}
			if runtime.GOOS == "windows" {
				shellBin, shellArgs = "cmd", []string{"/C", cmdText}
			}
			dir := firstNonEmpty(strings.TrimSpace(config.WorkingDirectory), ".")
			if err := folder.RunExecutableWithEncoding(ctx, shellBin, shellArgs, dir, nil, encoding, emit); err != nil {
				return err
			}
		}
	}
	return nil
}
