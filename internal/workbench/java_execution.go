package workbench

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const javaBuildID = "build.javaProject"

func mavenProjectPresent(tree *projectTree) bool {
	if tree == nil {
		return false
	}
	tree.revision.Get()
	if directory := tree.dirs["."]; directory != nil {
		for _, entry := range directory.Entries {
			if !entry.IsDir() && entry.Name() == "pom.xml" {
				return true
			}
		}
		return false
	}
	return tree.root != nil && tree.root.HasMavenProject()
}

func gradleProjectPresent(tree *projectTree) bool {
	if tree == nil {
		return false
	}
	tree.revision.Get()
	if directory := tree.dirs["."]; directory != nil {
		for _, entry := range directory.Entries {
			if entry.IsDir() {
				continue
			}
			switch entry.Name() {
			case "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts":
				return true
			}
		}
		return false
	}
	return tree.root != nil && tree.root.HasGradleProject()
}

func javaFile(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".java")
}

func javaProjectPresent(tree *projectTree) bool {
	if tree == nil {
		return false
	}
	if mavenProjectPresent(tree) || gradleProjectPresent(tree) {
		return true
	}
	if tab := tree.activeTab(); tab != nil && javaFile(tab.path.Get()) {
		return true
	}
	return false
}

func isJavaBuildTool(tool string) bool {
	return tool == "javac" || tool == "gradle-build" || tool == "maven-build"
}

func isTestExecutionConfig(config goRunConfig) bool {
	return config.Task.Kind == workspace.GoTest || config.TypeID == "junit" || config.BuildTool == "java-test"
}

func (w *workbench) effectiveJavaJDKForRoot(root, preferred string) string {
	if strings.TrimSpace(preferred) != "" {
		return strings.TrimSpace(preferred)
	}
	return w.effectiveJavaHome(root)
}

func (w *workbench) effectiveGradleExecutionSettings(root string) workspace.GradleExecutionSettings {
	prefs := w.effectiveGradlePreferences(root)
	return workspace.GradleExecutionSettings{
		Distribution:     prefs.Distribution,
		Home:             prefs.Home,
		JVM:              w.effectiveJavaJDKForRoot(root, prefs.JVM),
		UserHome:         prefs.UserHome,
		IsolatedProjects: prefs.IsolatedProjects,
	}
}

func (w *workbench) scheduleJavaRunTargetDiscovery(tree *projectTree, rev int) {
	if tree == nil || tree.root == nil {
		return
	}
	if tree.javaRunTargets == nil {
		tree.javaRunTargets = core.NewSignalFunc(w.cx, []workspace.JavaRunTarget(nil), slices.Equal[[]workspace.JavaRunTarget])
	}
	if tree.javaRunTargetsStarted && tree.javaRunTargetsRev == rev {
		return
	}
	if tree.javaRunTargetsCancel != nil {
		tree.javaRunTargetsCancel()
	}
	parentCtx := tree.ctx
	if parentCtx == nil {
		parentCtx = w.workbenchContext()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	tree.javaRunTargetsCancel = cancel
	tree.javaRunTargetsStarted = true
	tree.javaRunTargetsRev = rev
	tree.javaRunTargetsReq++
	req := tree.javaRunTargetsReq
	folder := tree.root
	go func() {
		defer cancel()
		targets := folder.DiscoverJavaRunTargets(ctx)
		if ctx.Err() != nil {
			return
		}
		w.cx.Post(func() {
			if w.cx.Disposed() || w.project.Get() != tree || tree.javaRunTargetsReq != req {
				return
			}
			tree.defaultRunConfigsValid = false
			tree.javaRunTargets.Set(targets)
		})
	}()
}

// defaultJavaRunConfigs builds runnable Spring Boot and Java Application configurations
// from asynchronously discovered targets (never blocking the NSGo UI goroutine), followed
// by standard Maven/Gradle lifecycle configurations.
func (w *workbench) defaultJavaRunConfigs(tree *projectTree) []goRunConfig {
	if tree == nil || tree.root == nil {
		return nil
	}
	rev := tree.revision.Get()
	w.scheduleJavaRunTargetDiscovery(tree, rev)
	var targets []workspace.JavaRunTarget
	if tree.javaRunTargets != nil {
		targets = tree.javaRunTargets.Get()
	}
	nameCount := make(map[string]int, len(targets))
	for _, t := range targets {
		nameCount[t.SimpleName]++
	}
	var items []goRunConfig
	for _, t := range targets {
		typeID := "application"
		idPrefix := "java-app:"
		if t.IsSpringBoot {
			typeID = "spring-boot"
			idPrefix = "spring-boot:"
		}
		buildTool := "java-app"
		switch t.BuildSystem {
		case "maven":
			buildTool = "maven-java"
		case "gradle":
			buildTool = "gradle-java"
		}
		name := t.SimpleName
		if nameCount[t.SimpleName] > 1 && t.ModuleName != "" {
			name = t.SimpleName + " (" + t.ModuleName + ")"
		}
		items = append(items, goRunConfig{
			ID:               idPrefix + t.ModuleDir + ":" + t.ClassName,
			Name:             name,
			TypeID:           typeID,
			BuildTool:        buildTool,
			ModuleDir:        t.ModuleDir,
			Executable:       "java",
			ArgumentsText:    t.ClassName,
			WorkingDirectory: ".",
		})
	}
	if mavenProjectPresent(tree) {
		items = append(items,
			goRunConfig{
				ID:               "maven:test",
				Name:             "Maven test",
				TypeID:           "maven",
				Executable:       "mvn",
				ArgumentsText:    "test",
				WorkingDirectory: ".",
			},
			goRunConfig{
				ID:               "maven:package",
				Name:             "Maven package",
				TypeID:           "maven",
				Executable:       "mvn",
				ArgumentsText:    "package",
				WorkingDirectory: ".",
			},
		)
	}
	if gradleProjectPresent(tree) {
		items = append(items,
			goRunConfig{
				ID:               "gradle:build",
				Name:             "Gradle build",
				TypeID:           "gradle",
				Executable:       "gradle",
				ArgumentsText:    "build",
				WorkingDirectory: ".",
			},
			goRunConfig{
				ID:               "gradle:test",
				Name:             "Gradle test",
				TypeID:           "gradle",
				Executable:       "gradle",
				ArgumentsText:    "test",
				WorkingDirectory: ".",
			},
		)
	}
	return items
}

// javaRunConfigForFile builds the right run configuration for a .java file containing a main method:
//   - Inside a Maven or Gradle module source root -> Spring Boot / Java Application config with ModuleDir & FQCN
//   - Standalone .java file outside build source roots -> JEP 330 single-file config
func (w *workbench) javaRunConfigForFile(tree *projectTree, path, text string) (goRunConfig, bool) {
	if tree == nil || tree.root == nil || !filepath.IsLocal(path) || !javaFile(path) {
		return goRunConfig{}, false
	}
	isSpring := workspace.IsSpringBootSource(text)
	if len(workspace.DetectJavaMainMethods(text)) == 0 && !isSpring {
		return goRunConfig{}, false
	}
	slashPath := filepath.ToSlash(filepath.Clean(path))
	modInfo := tree.root.ResolveJavaSourceModule(slashPath)
	if modInfo.InBuildModule {
		fqcn := workspace.JavaClassNameFromSource(slashPath, text)
		simple := strings.TrimSuffix(filepath.Base(slashPath), filepath.Ext(slashPath))
		typeID := "application"
		idPrefix := "java-app:"
		if isSpring {
			typeID = "spring-boot"
			idPrefix = "spring-boot:"
		}
		buildTool := "maven-java"
		if modInfo.BuildSystem == "gradle" {
			buildTool = "gradle-java"
		}
		return goRunConfig{
			ID:               idPrefix + modInfo.ModuleDir + ":" + fqcn,
			Name:             simple,
			TypeID:           typeID,
			BuildTool:        buildTool,
			ModuleDir:        modInfo.ModuleDir,
			Executable:       "java",
			ArgumentsText:    fqcn,
			WorkingDirectory: ".",
		}, true
	}
	base := filepath.Base(slashPath)
	return goRunConfig{
		ID:               "java-file:" + slashPath,
		Name:             base,
		TypeID:           "application",
		BuildTool:        "java-single-file",
		Executable:       "java",
		ArgumentsText:    slashPath,
		WorkingDirectory: ".",
	}, true
}

// javaContextRunConfigForTab builds a runnable Java/Spring Boot configuration when
// the active .java tab defines a main method or @SpringBootApplication.
func (w *workbench) javaContextRunConfigForTab(tree *projectTree, tab *buffer) (goRunConfig, bool) {
	if tree == nil || tab == nil || tab.input != nil {
		return goRunConfig{}, false
	}
	path := tab.path.Get()
	if !javaFile(path) {
		return goRunConfig{}, false
	}
	version := tab.version.Get()
	treeRev := tree.revision.Get()
	if tab.javaRunCfgValid &&
		tab.javaRunCfgTree == tree &&
		tab.javaRunCfgPath == path &&
		tab.javaRunCfgVersion == version &&
		tab.javaRunCfgTreeRev == treeRev {
		return tab.javaRunCfgValue, tab.javaRunCfgOK
	}
	cfg, ok := w.javaRunConfigForFile(tree, path, tab.text)
	tab.javaRunCfgValid = true
	tab.javaRunCfgTree = tree
	tab.javaRunCfgPath = path
	tab.javaRunCfgVersion = version
	tab.javaRunCfgTreeRev = treeRev
	tab.javaRunCfgValue = cfg
	tab.javaRunCfgOK = ok
	return cfg, ok
}

func (w *workbench) toggleGradleRunUsing(root string) string {
	settings := cloneGradleSettings(w.gradlePreferences.Get())
	current := w.effectiveGradlePreferences(root)
	nextMode := "ide"
	if current.RunUsing == "ide" {
		nextMode = "gradle"
	}
	current.RunUsing = nextMode
	current.TestUsing = nextMode
	if root != "" {
		if current == settings.Global {
			delete(settings.Projects, root)
		} else {
			settings.Projects[root] = current
		}
	} else {
		settings.Global = current
	}
	w.storeSetting(w.gradlePreferences.Set(settings))
	return nextMode
}

func (w *workbench) requireTrustedJavaTool(tree *projectTree, title string) bool {
	if tree == nil || w.project.Get() != tree {
		return false
	}
	if !tree.trusted.Get() || tree.tools == nil {
		w.notifyGroup(tree, notificationRun, icons.Warning, title, locales.For(w.cx).ProjectRestricted())
		return false
	}
	return true
}

func (w *workbench) startJavaBuild(tree *projectTree, includeTests bool) {
	tr := locales.For(w.cx)
	if !w.requireTrustedJavaTool(tree, tr.JavaBuildProject()) {
		return
	}
	root := tree.root.Path
	gradlePrefs := w.effectiveGradlePreferences(root)
	mavenPrefsRaw := w.effectiveMavenPreferences(root)
	mavenPrefs := w.effectiveMavenExecutionSettings(root)
	if mavenProjectPresent(tree) && mavenPrefsRaw.DelegateBuild {
		encoding := w.effectiveConsolePreferences(root).Encoding
		goal := "compile"
		if includeTests {
			goal = "test-compile"
		}
		config := goRunConfig{
			Name:             filepath.Base(root) + " — Maven " + goal,
			BuildTool:        "maven-build",
			WorkingDirectory: ".",
		}
		w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			return nil, tree.root.RunMaven(ctx, mavenPrefs, "mvn", []string{goal}, ".", nil, encoding, emit)
		})
		return
	}
	if gradleProjectPresent(tree) && gradlePrefs.RunUsing == "gradle" {
		settings := w.effectiveGradleExecutionSettings(root)
		encoding := w.effectiveConsolePreferences(root).Encoding
		tasks := []string{"classes"}
		if includeTests {
			tasks = []string{"build"}
		}
		config := goRunConfig{
			Name:             filepath.Base(root) + " — Gradle " + tasks[0],
			BuildTool:        "gradle-build",
			WorkingDirectory: ".",
		}
		w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			return nil, tree.root.RunGradle(ctx, settings, "gradle", tasks, ".", nil, encoding, emit)
		})
		return
	}

	jdkHome := w.effectiveJavaJDKForRoot(root, gradlePrefs.JVM)
	if jdkHome == "" {
		jdkHome = mavenPrefs.RunnerJRE
	}
	opts := workspace.JavaBuildOptions{
		JDKHome:              jdkHome,
		Directory:            ".",
		IncludeTests:         includeTests,
		Incremental:          true,
		MavenLocalRepository: mavenPrefs.LocalRepository,
		GradleUserHome:       gradlePrefs.UserHome,
		OutputEncoding:       w.effectiveConsolePreferences(root).Encoding,
	}
	config := goRunConfig{
		Name:             filepath.Base(root) + " — " + tr.JavaBuildProject(),
		BuildTool:        "javac",
		WorkingDirectory: ".",
	}
	w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
		_, err := tree.root.RunJavaBuild(ctx, opts, emit)
		return nil, err
	})
}

func (w *workbench) startMavenGoalForModule(tree *projectTree, projectDir, modulePath, goal string) {
	tr := locales.For(w.cx)
	goal = strings.TrimSpace(goal)
	if goal == "" {
		goal = "compile"
	}
	// Strip a leading `mvn` / `mvnw` token if entered in Execute Maven Goal.
	fields := strings.Fields(goal)
	if len(fields) > 0 {
		firstLower := strings.ToLower(fields[0])
		if firstLower == "mvn" || firstLower == "mvnw" || firstLower == "./mvnw" || firstLower == ".\\mvnw" || firstLower == "mvnw.cmd" || firstLower == "mvn.cmd" {
			fields = fields[1:]
		}
	}
	if len(fields) == 0 {
		fields = []string{"compile"}
	}
	goalText := strings.Join(fields, " ")
	if !w.requireTrustedJavaTool(tree, tr.MavenToolWindow()) {
		return
	}
	modulePath = strings.Trim(filepath.ToSlash(strings.TrimSpace(modulePath)), "/")
	if modulePath == "." {
		modulePath = ""
	}
	argsText := goalText
	namePrefix := "Maven"
	if tree.maven != nil && tree.maven.model.GetUntracked() != nil && tree.maven.model.GetUntracked().RootName != "" {
		namePrefix = tree.maven.model.GetUntracked().RootName
	}
	if modulePath != "" {
		namePrefix = filepath.Base(modulePath)
		if !strings.Contains(argsText, "-pl ") && !strings.HasPrefix(argsText, "-pl") {
			argsText = "-pl " + modulePath + " " + argsText
		}
	}
	config := goRunConfig{
		ID:               "maven-tool:" + modulePath + ":" + goalText,
		Name:             namePrefix + " [" + strings.Join(fields, ",") + "]",
		TypeID:           "maven",
		ModuleDir:        modulePath,
		Executable:       "mvn",
		ArgumentsText:    argsText,
		WorkingDirectory: ".",
	}
	if projectDir != "" && filepath.Clean(projectDir) != filepath.Clean(tree.root.Path) {
		root := tree.root.Path
		prefs := w.effectiveMavenExecutionSettings(root)
		prefs.RunnerJRE = w.effectiveJavaJDKForRoot(root, prefs.RunnerJRE)
		encoding := w.effectiveConsolePreferences(root).Encoding
		w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			folder, err := workspace.OpenFolder(projectDir)
			if err != nil {
				return nil, err
			}
			folder.SetRestricted(false)
			arguments, err := parseRunArguments(argsText)
			if err != nil {
				return nil, err
			}
			return nil, folder.RunMaven(ctx, prefs, "mvn", arguments, ".", nil, encoding, emit)
		})
		return
	}
	w.startExecution(tree, config)
}

func (w *workbench) startMavenGenerateSources(tree *projectTree, projectDir, modulePath string) {
	tr := locales.For(w.cx)
	if !w.requireTrustedJavaTool(tree, tr.MavenToolGenerateSources()) {
		return
	}
	root := tree.root.Path
	prefs := w.effectiveMavenExecutionSettings(root)
	prefs.RunnerJRE = w.effectiveJavaJDKForRoot(root, prefs.RunnerJRE)
	encoding := w.effectiveConsolePreferences(root).Encoding
	args := []string{"generate-sources"}
	modulePath = strings.Trim(filepath.ToSlash(strings.TrimSpace(modulePath)), "/")
	if modulePath != "" && modulePath != "." {
		args = append([]string{"-pl", modulePath}, args...)
	}
	config := goRunConfig{
		ID:               "maven-tool:generate-sources:" + modulePath,
		Name:             tr.MavenToolGenerateSources(),
		TypeID:           "maven",
		ModuleDir:        modulePath,
		Executable:       "mvn",
		ArgumentsText:    strings.Join(args, " "),
		WorkingDirectory: ".",
	}
	w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
		target := tree.root
		if projectDir != "" && filepath.Clean(projectDir) != filepath.Clean(root) {
			ext, err := workspace.OpenFolder(projectDir)
			if err != nil {
				return nil, err
			}
			ext.SetRestricted(false)
			target = ext
		}
		err := target.RunMaven(ctx, prefs, "mvn", args, ".", nil, encoding, emit)
		w.cx.Post(func() {
			if w.project.Get() == tree {
				w.reloadMavenProject(tree)
				tree.refreshJVMLayout()
			}
		})
		return nil, err
	})
}

func (w *workbench) startMavenDownloadSources(tree *projectTree, includeJavadoc bool) {
	tr := locales.For(w.cx)
	if !w.requireTrustedJavaTool(tree, tr.MavenToolDownloadSources()) {
		return
	}
	root := tree.root.Path
	prefs := w.effectiveMavenExecutionSettings(root)
	prefs.RunnerJRE = w.effectiveJavaJDKForRoot(root, prefs.RunnerJRE)
	encoding := w.effectiveConsolePreferences(root).Encoding
	config := goRunConfig{
		ID:               "maven-tool:download-sources",
		Name:             tr.MavenToolDownloadSources(),
		TypeID:           "maven",
		Executable:       "mvn",
		ArgumentsText:    "dependency:sources",
		WorkingDirectory: ".",
	}
	w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
		return nil, tree.root.DownloadMavenSources(ctx, workspace.MavenDownloadSourcesOptions{
			Settings:       prefs,
			Executable:     "mvn",
			Directory:      ".",
			IncludeJavadoc: includeJavadoc,
			OutputEncoding: encoding,
		}, emit)
	})
}

func (w *workbench) startGradleTask(tree *projectTree, taskName string) {
	tr := locales.For(w.cx)
	taskName = strings.TrimSpace(taskName)
	if taskName == "" {
		taskName = "build"
	}
	if !w.requireTrustedJavaTool(tree, tr.GradleToolWindow()) {
		return
	}
	root := tree.root.Path
	prefs := w.effectiveGradlePreferences(root)
	switch taskName {
	case "test":
		w.startExecution(tree, goRunConfig{
			ID:               "gradle-tool:test",
			Name:             "Gradle test",
			TypeID:           "junit",
			Executable:       "java",
			WorkingDirectory: ".",
		})
		return
	case "build", "classes", "compileJava":
		if prefs.RunUsing == "ide" {
			w.startJavaBuild(tree, taskName == "build")
			return
		}
	case "run":
		if prefs.RunUsing == "ide" {
			w.startExecution(tree, goRunConfig{
				ID:               "gradle-tool:run",
				Name:             "Gradle run",
				TypeID:           "application",
				Executable:       "java",
				WorkingDirectory: ".",
			})
			return
		}
	}
	w.startExecution(tree, goRunConfig{
		ID:               "gradle-tool:" + taskName,
		Name:             "Gradle " + taskName,
		TypeID:           "gradle",
		Executable:       "gradle",
		ArgumentsText:    taskName,
		WorkingDirectory: ".",
	})
}

func (w *workbench) startJavaRunConfiguration(tree *projectTree, config goRunConfig) bool {
	root := tree.root.Path
	encoding := w.effectiveConsolePreferences(root).Encoding
	gradlePrefs := w.effectiveGradlePreferences(root)
	mavenPrefs := w.effectiveMavenExecutionSettings(root)
	defaultJavaHome := w.effectiveJavaHome(root)
	beforeSnap := w.snapshotBeforeLaunch(tree, config)

	switch config.TypeID {
	case "spring-boot":
		execLower := strings.ToLower(strings.TrimSpace(config.Executable))
		isExplicitMavenGoal := execLower == "mvn" || execLower == "mvnw" || execLower == "./mvnw" || execLower == ".\\mvnw" ||
			strings.Contains(config.ArgumentsText, "spring-boot:run")
		if isExplicitMavenGoal {
			if mod := strings.TrimSpace(config.ModuleDir); mod != "" && mod != "." {
				w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
					if err := runBeforeLaunchTasks(ctx, tree.root, config, beforeSnap, emit); err != nil {
						return nil, err
					}
					arguments, err := parseRunArguments(config.ArgumentsText)
					if err != nil {
						return nil, err
					}
					environment, err := resolveRunConfigEnv(root, config)
					if err != nil {
						return nil, err
					}
					mvnPrefs := mavenPrefs
					mvnPrefs.RunnerJRE = firstNonEmpty(mvnPrefs.RunnerJRE, defaultJavaHome)
					mvnArgs := arguments
					if !hasMavenProjectsArg(arguments) {
						safeMod, modErr := sanitizeMavenModuleDir(mod)
						if modErr != nil {
							return nil, modErr
						}
						mvnArgs = append([]string{"-pl", safeMod, "-am"}, arguments...)
					}
					return nil, tree.root.RunMaven(ctx, mvnPrefs, config.Executable, mvnArgs, ".", environment, encoding, emit)
				})
				return true
			}
			return false
		}
		if (config.BuildTool == "gradle-java" || (gradleProjectPresent(tree) && !mavenProjectPresent(tree))) && gradlePrefs.RunUsing == "gradle" {
			settings := w.effectiveGradleExecutionSettings(root)
			w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
				if err := runBeforeLaunchTasks(ctx, tree.root, config, beforeSnap, emit); err != nil {
					return nil, err
				}
				launch, err := resolveJavaAppLaunch(config)
				if err != nil {
					return nil, err
				}
				if launch.JDKHome != "" {
					settings.JVM = launch.JDKHome
				}
				environment, err := resolveRunConfigEnv(root, config)
				if err != nil {
					return nil, err
				}
				task := "bootRun"
				if launch.ModuleDir != "" && launch.ModuleDir != "." {
					sub := ":" + strings.ReplaceAll(strings.Trim(filepath.ToSlash(launch.ModuleDir), "/"), "/", ":")
					task = sub + ":bootRun"
				}
				gradleArgs := []string{task}
				if len(launch.ProgramArgs) > 0 {
					gradleArgs = append(gradleArgs, "--args="+strings.Join(launch.ProgramArgs, " "))
				}
				return nil, tree.root.RunGradle(ctx, settings, "gradle", gradleArgs, config.WorkingDirectory, environment, encoding, emit)
			})
			return true
		}
		if config.BuildTool == "maven-java" || mavenProjectPresent(tree) {
			w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
				if err := runBeforeLaunchTasks(ctx, tree.root, config, beforeSnap, emit); err != nil {
					return nil, err
				}
				launch, err := resolveJavaAppLaunch(config)
				if err != nil {
					return nil, err
				}
				jdkHome := firstNonEmpty(launch.JDKHome, mavenPrefs.RunnerJRE, defaultJavaHome)
				mvnPrefs := mavenPrefs
				mvnPrefs.RunnerJRE = jdkHome
				environment, err := resolveRunConfigEnv(root, config)
				if err != nil {
					return nil, err
				}
				return nil, tree.root.RunMavenJavaApplication(ctx, workspace.MavenJavaRunOptions{
					MavenSettings:  mvnPrefs,
					JDKHome:        jdkHome,
					ModuleDir:      launch.ModuleDir,
					Directory:      config.WorkingDirectory,
					MainClass:      launch.MainClass,
					VMOptions:      launch.VMOptions,
					ProgramArgs:    launch.ProgramArgs,
					Environment:    environment,
					OutputEncoding: encoding,
					BuildBeforeRun: launch.BuildBeforeRun,
					IncludeTests:   launch.IncludeTests,
				}, emit)
			})
			return true
		}
		w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			if err := runBeforeLaunchTasks(ctx, tree.root, config, beforeSnap, emit); err != nil {
				return nil, err
			}
			launch, err := resolveJavaAppLaunch(config)
			if err != nil {
				return nil, err
			}
			jdkHome := firstNonEmpty(launch.JDKHome, gradlePrefs.JVM, mavenPrefs.RunnerJRE, defaultJavaHome)
			environment, err := resolveRunConfigEnv(root, config)
			if err != nil {
				return nil, err
			}
			runDir := config.WorkingDirectory
			if launch.ModuleDir != "" && launch.ModuleDir != "." {
				runDir = launch.ModuleDir
			}
			return nil, tree.root.RunJavaApplication(ctx, workspace.JavaRunOptions{
				JDKHome:              jdkHome,
				Directory:            runDir,
				MainClass:            launch.MainClass,
				VMOptions:            launch.VMOptions,
				ProgramArgs:          launch.ProgramArgs,
				BuildBeforeRun:       launch.BuildBeforeRun,
				MavenLocalRepository: mavenPrefs.LocalRepository,
				GradleUserHome:       gradlePrefs.UserHome,
				Environment:          environment,
				OutputEncoding:       encoding,
			}, emit)
		})
		return true

	case "jar-application":
		w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			if err := runBeforeLaunchTasks(ctx, tree.root, config, beforeSnap, emit); err != nil {
				return nil, err
			}
			p := hydrateRunConfigParams(config)
			jdkHome := firstNonEmpty(p["jre"], gradlePrefs.JVM, mavenPrefs.RunnerJRE, defaultJavaHome)
			exe := rcJreJava(jdkHome)
			var args []string
			if vm, err := parseRunArguments(p["vmOptions"]); err != nil {
				return nil, err
			} else {
				args = append(args, vm...)
			}
			args = append(args, "-jar", strings.TrimSpace(p["jarPath"]))
			if prog, err := parseRunArguments(p["programArgs"]); err != nil {
				return nil, err
			} else {
				args = append(args, prog...)
			}
			environment, err := resolveRunConfigEnv(root, config)
			if err != nil {
				return nil, err
			}
			dir := firstNonEmpty(strings.TrimSpace(config.WorkingDirectory), ".")
			return nil, tree.root.RunExecutableWithEncoding(ctx, exe, args, dir, environment, encoding, emit)
		})
		return true

	case "application":
		if config.BuildTool == "java-single-file" || strings.HasSuffix(strings.ToLower(strings.TrimSpace(config.ArgumentsText)), ".java") {
			// Defense-in-depth: if a .java file resides inside a Maven/Gradle module source root,
			// compile and launch it with full module + dependency classpath rather than JEP 330 single-file mode.
			if parsedArgs, parseErr := parseRunArguments(config.ArgumentsText); parseErr == nil && len(parsedArgs) > 0 && javaFile(parsedArgs[0]) {
				modInfo := tree.root.ResolveJavaSourceModule(parsedArgs[0])
				if modInfo.InBuildModule {
					absFile := parsedArgs[0]
					if !filepath.IsAbs(absFile) {
						absFile = filepath.Join(root, filepath.FromSlash(absFile))
					}
					srcBytes, _ := os.ReadFile(absFile)
					fqcn := workspace.JavaClassNameFromSource(parsedArgs[0], string(srcBytes))
					converted := config
					converted.BuildTool = modInfo.BuildSystem + "-java"
					converted.ModuleDir = modInfo.ModuleDir
					if workspace.IsSpringBootSource(string(srcBytes)) {
						converted.TypeID = "spring-boot"
					}
					converted.ArgumentsText = strings.Join(append([]string{fqcn}, parsedArgs[1:]...), " ")
					return w.startJavaRunConfiguration(tree, converted)
				}
			}
			jdkHome := firstNonEmpty(gradlePrefs.JVM, mavenPrefs.RunnerJRE, defaultJavaHome)
			w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
				arguments, err := parseRunArguments(config.ArgumentsText)
				if err != nil {
					return nil, err
				}
				environment, err := parseRunEnvironment(config.GenericEnvironment)
				if err != nil {
					return nil, err
				}
				if len(arguments) == 0 {
					return nil, tree.root.RunSingleJavaFile(ctx, workspace.SingleJavaFileRunOptions{JDKHome: jdkHome}, emit)
				}
				fileArg := arguments[0]
				progArgs := arguments[1:]
				return nil, tree.root.RunSingleJavaFile(ctx, workspace.SingleJavaFileRunOptions{
					JDKHome:        jdkHome,
					FilePath:       fileArg,
					Directory:      config.WorkingDirectory,
					ProgramArgs:    progArgs,
					Environment:    environment,
					OutputEncoding: encoding,
				}, emit)
			})
			return true
		}
		if config.BuildTool == "maven-java" || (mavenProjectPresent(tree) && !gradleProjectPresent(tree)) {
			w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
				if err := runBeforeLaunchTasks(ctx, tree.root, config, beforeSnap, emit); err != nil {
					return nil, err
				}
				launch, err := resolveJavaAppLaunch(config)
				if err != nil {
					return nil, err
				}
				jdkHome := firstNonEmpty(launch.JDKHome, mavenPrefs.RunnerJRE, defaultJavaHome)
				mvnPrefs := mavenPrefs
				mvnPrefs.RunnerJRE = jdkHome
				environment, err := resolveRunConfigEnv(root, config)
				if err != nil {
					return nil, err
				}
				return nil, tree.root.RunMavenJavaApplication(ctx, workspace.MavenJavaRunOptions{
					MavenSettings:  mvnPrefs,
					JDKHome:        jdkHome,
					ModuleDir:      launch.ModuleDir,
					Directory:      config.WorkingDirectory,
					MainClass:      launch.MainClass,
					VMOptions:      launch.VMOptions,
					ProgramArgs:    launch.ProgramArgs,
					Environment:    environment,
					OutputEncoding: encoding,
					BuildBeforeRun: launch.BuildBeforeRun,
					IncludeTests:   launch.IncludeTests,
				}, emit)
			})
			return true
		}
		if gradleProjectPresent(tree) && gradlePrefs.RunUsing == "gradle" {
			settings := w.effectiveGradleExecutionSettings(root)
			w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
				if err := runBeforeLaunchTasks(ctx, tree.root, config, beforeSnap, emit); err != nil {
					return nil, err
				}
				launch, err := resolveJavaAppLaunch(config)
				if err != nil {
					return nil, err
				}
				if launch.JDKHome != "" {
					settings.JVM = launch.JDKHome
				}
				environment, err := resolveRunConfigEnv(root, config)
				if err != nil {
					return nil, err
				}
				task := "run"
				if launch.ModuleDir != "" && launch.ModuleDir != "." {
					sub := ":" + strings.ReplaceAll(strings.Trim(filepath.ToSlash(launch.ModuleDir), "/"), "/", ":")
					task = sub + ":run"
				}
				gradleArgs := []string{task}
				if len(launch.ProgramArgs) > 0 {
					gradleArgs = append(gradleArgs, "--args="+strings.Join(launch.ProgramArgs, " "))
				}
				return nil, tree.root.RunGradle(ctx, settings, "gradle", gradleArgs, config.WorkingDirectory, environment, encoding, emit)
			})
			return true
		}
		w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			if err := runBeforeLaunchTasks(ctx, tree.root, config, beforeSnap, emit); err != nil {
				return nil, err
			}
			launch, err := resolveJavaAppLaunch(config)
			if err != nil {
				return nil, err
			}
			jdkHome := firstNonEmpty(launch.JDKHome, gradlePrefs.JVM, mavenPrefs.RunnerJRE, defaultJavaHome)
			environment, err := resolveRunConfigEnv(root, config)
			if err != nil {
				return nil, err
			}
			runDir := config.WorkingDirectory
			if launch.ModuleDir != "" && launch.ModuleDir != "." {
				runDir = launch.ModuleDir
			}
			return nil, tree.root.RunJavaApplication(ctx, workspace.JavaRunOptions{
				JDKHome:              jdkHome,
				Directory:            runDir,
				MainClass:            launch.MainClass,
				VMOptions:            launch.VMOptions,
				ProgramArgs:          launch.ProgramArgs,
				BuildBeforeRun:       launch.BuildBeforeRun,
				MavenLocalRepository: mavenPrefs.LocalRepository,
				GradleUserHome:       gradlePrefs.UserHome,
				Environment:          environment,
				OutputEncoding:       encoding,
			}, emit)
		})
		return true

	case "junit":
		if gradleProjectPresent(tree) {
			if gradlePrefs.TestUsing == "gradle" {
				settings := w.effectiveGradleExecutionSettings(root)
				w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
					arguments, err := parseRunArguments(config.ArgumentsText)
					if err != nil {
						return nil, err
					}
					environment, err := parseRunEnvironment(config.GenericEnvironment)
					if err != nil {
						return nil, err
					}
					gradleArgs := []string{"test"}
					if len(arguments) > 0 {
						if len(arguments) == 1 && !strings.HasPrefix(arguments[0], "-") && arguments[0] != "test" {
							gradleArgs = append(gradleArgs, "--tests", arguments[0])
						} else if arguments[0] != "test" {
							gradleArgs = append(gradleArgs, arguments...)
						}
					}
					return nil, tree.root.RunGradle(ctx, settings, "gradle", gradleArgs, config.WorkingDirectory, environment, encoding, emit)
				})
				return true
			}
			jdkHome := firstNonEmpty(gradlePrefs.JVM, defaultJavaHome)
			w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
				arguments, err := parseRunArguments(config.ArgumentsText)
				if err != nil {
					return nil, err
				}
				environment, err := parseRunEnvironment(config.GenericEnvironment)
				if err != nil {
					return nil, err
				}
				testClass, extraArgs := splitJavaTestArgs(arguments)
				return nil, tree.root.RunJavaTests(ctx, workspace.JavaTestOptions{
					JDKHome:              jdkHome,
					Directory:            config.WorkingDirectory,
					TestClass:            testClass,
					TestArgs:             extraArgs,
					BuildBeforeRun:       true,
					MavenLocalRepository: mavenPrefs.LocalRepository,
					GradleUserHome:       gradlePrefs.UserHome,
					Environment:          environment,
					OutputEncoding:       encoding,
				}, emit)
			})
			return true
		}
		// Non-Gradle project: when Maven RunTestsUsing == "maven", delegate JUnit tests to Maven Surefire;
		// otherwise if Executable is "java" or empty, use IDE JUnit execution.
		mavenPrefsRaw := w.effectiveMavenPreferences(root)
		if mavenProjectPresent(tree) && mavenPrefsRaw.RunTestsUsing == "maven" {
			w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
				if err := runBeforeLaunchTasks(ctx, tree.root, config, beforeSnap, emit); err != nil {
					return nil, err
				}
				arguments, err := parseRunArguments(config.ArgumentsText)
				if err != nil {
					return nil, err
				}
				environment, err := resolveRunConfigEnv(root, config)
				if err != nil {
					return nil, err
				}
				testClass, extraArgs := splitJavaTestArgs(arguments)
				mvnArgs, err := buildMavenJUnitArgs(config.ModuleDir, testClass, extraArgs)
				if err != nil {
					return nil, err
				}
				mvnPrefs := mavenPrefs
				mvnPrefs.SkipTests = false
				return nil, tree.root.RunMaven(ctx, mvnPrefs, "mvn", mvnArgs, ".", environment, encoding, emit)
			})
			return true
		}
		if config.Executable == "" || config.Executable == "java" || config.BuildTool == "java-test" {
			jdkHome := firstNonEmpty(mavenPrefs.RunnerJRE, defaultJavaHome)
			w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
				arguments, err := parseRunArguments(config.ArgumentsText)
				if err != nil {
					return nil, err
				}
				environment, err := parseRunEnvironment(config.GenericEnvironment)
				if err != nil {
					return nil, err
				}
				testClass, extraArgs := splitJavaTestArgs(arguments)
				return nil, tree.root.RunJavaTests(ctx, workspace.JavaTestOptions{
					JDKHome:              jdkHome,
					Directory:            config.WorkingDirectory,
					TestClass:            testClass,
					TestArgs:             extraArgs,
					BuildBeforeRun:       true,
					MavenLocalRepository: mavenPrefs.LocalRepository,
					GradleUserHome:       gradlePrefs.UserHome,
					Environment:          environment,
					OutputEncoding:       encoding,
				}, emit)
			})
			return true
		}
		return false
	}
	return false
}

func sanitizeMavenModuleDir(moduleDir string) (string, error) {
	mod := strings.TrimSpace(moduleDir)
	if mod == "" || mod == "." {
		return "", nil
	}
	if strings.ContainsRune(mod, 0) || strings.HasPrefix(mod, "-") {
		return "", fs.ErrInvalid
	}
	clean := filepath.Clean(filepath.FromSlash(mod))
	if clean == "." || !filepath.IsLocal(clean) {
		return "", fs.ErrInvalid
	}
	return filepath.ToSlash(clean), nil
}

func hasMavenProjectsArg(args []string) bool {
	for _, arg := range args {
		if arg == "-pl" || arg == "--projects" ||
			strings.HasPrefix(arg, "-pl=") || strings.HasPrefix(arg, "--projects=") {
			return true
		}
		if strings.HasPrefix(arg, "-pl") && len(arg) > len("-pl") {
			return true
		}
	}
	return false
}

func buildMavenJUnitArgs(moduleDir, testClass string, extraArgs []string) ([]string, error) {
	mvnArgs := []string{"test"}
	if !hasMavenProjectsArg(extraArgs) {
		safeMod, err := sanitizeMavenModuleDir(moduleDir)
		if err != nil {
			return nil, err
		}
		if safeMod != "" {
			mvnArgs = append([]string{"-pl", safeMod, "-am"}, mvnArgs...)
		}
	}
	if testClass != "" {
		mvnArgs = append(mvnArgs, "-Dtest="+testClass)
	}
	mvnArgs = append(mvnArgs, extraArgs...)

	hasAlsoMake := false
	hasTestFilter := false
	hasFailIfNoTests := false
	for _, arg := range mvnArgs {
		switch {
		case arg == "-am" || arg == "--also-make":
			hasAlsoMake = true
		case strings.HasPrefix(arg, "-Dtest="):
			hasTestFilter = true
		case arg == "-DfailIfNoTests" || strings.HasPrefix(arg, "-DfailIfNoTests="):
			hasFailIfNoTests = true
		}
	}
	if hasAlsoMake && hasTestFilter && !hasFailIfNoTests {
		mvnArgs = append(mvnArgs, "-DfailIfNoTests=false")
	}
	return mvnArgs, nil
}

func splitJavaLaunchArgs(args []string) (vmOpts []string, mainClass string, programArgs []string) {
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		vmOpts = append(vmOpts, args[i])
		i++
	}
	if i < len(args) {
		mainClass = args[i]
		programArgs = args[i+1:]
	}
	return vmOpts, mainClass, programArgs
}

func splitJavaTestArgs(args []string) (testClass string, extraArgs []string) {
	if len(args) == 0 {
		return "", nil
	}
	if args[0] == "test" {
		args = args[1:]
	}
	if len(args) == 0 {
		return "", nil
	}
	if !strings.HasPrefix(args[0], "-") {
		return args[0], args[1:]
	}
	return "", args
}
