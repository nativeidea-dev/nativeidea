package workbench

import (
	"maps"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type runConfigFieldControl uint8

const (
	rcFieldText runConfigFieldControl = iota
	rcFieldSelect
	rcFieldCheckbox
	rcFieldTextarea
	rcFieldOutput
)

type runConfigBrowseKind uint8

const (
	rcBrowseNone runConfigBrowseKind = iota
	rcBrowseFile
	rcBrowseDir
)

type rcSelectOpt struct {
	Value string
	Label string
}

type runConfigFieldSpec struct {
	Key            string
	TestID         string
	Label          func(locales.Messages) string
	Placeholder    func(locales.Messages) string
	Hint           func(locales.Messages) string
	Control        runConfigFieldControl
	Mono           bool
	Required       bool
	Browse         runConfigBrowseKind
	BrowseFunc     func(map[string]string) runConfigBrowseKind
	Options        func(locales.Messages) []rcSelectOpt
	DynamicOptions func(w *workbench, tree *projectTree, tr locales.Messages, current string) []rcSelectOpt
	Visible        func(map[string]string) bool
	OutputValue    func(map[string]string) string
	Validate       func(value string, params map[string]string) bool
}

type runConfigTypeSpec struct {
	ID                   string
	OwnsWorkingDirectory bool
	DebugOnly            bool
	NoTerminal           bool
	DefaultDebugAdapter  string
	FormTestID           string
	DefaultParams        func() map[string]string
	Fields               []runConfigFieldSpec
	Hydrate              func(c goRunConfig) map[string]string
	Apply                func(c *goRunConfig, p map[string]string)
	CommandPreview       func(c goRunConfig, p map[string]string) string
}

const (
	jvmClasspathRuntime = "${classpath}"
	jvmClasspathTest    = "${testClasspath}"
	jvmRootModule       = "."
)

func rcOn(p map[string]string, key string) bool {
	return p[key] == "true"
}

func rcDefaultPython() string {
	if runtime.GOOS == "windows" {
		return "python"
	}
	return "python3"
}

func rcWrapperCmd(unix, win, plain string, useWrapper bool) string {
	if !useWrapper {
		return plain
	}
	if runtime.GOOS == "windows" {
		return win
	}
	return "./" + unix
}

func rcPortOr(p map[string]string, fallback string) string {
	if v := strings.TrimSpace(p["port"]); validDebugPort(v) {
		return v
	}
	return fallback
}

func rcHostOr(p map[string]string, fallback string) string {
	if v := strings.TrimSpace(p["host"]); v != "" {
		return v
	}
	return fallback
}

func rcJDWPAgentArgs(p map[string]string) string {
	mode := p["mode"]
	jdk := p["jdk"]
	if jdk == "" {
		jdk = "9"
	}
	port := rcPortOr(p, "5005")
	var opts string
	if mode == "listen" {
		opts = "transport=dt_socket,server=n,address=" + rcHostOr(p, "localhost") + ":" + port + ",suspend=y"
	} else {
		addrPrefix := ""
		if jdk == "9" {
			addrPrefix = "*:"
		}
		opts = "transport=dt_socket,server=y,suspend=n,address=" + addrPrefix + port
	}
	if jdk == "1.4" {
		return "-Xdebug -Xrunjdwp:" + opts
	}
	return "-agentlib:jdwp=" + opts
}

func rcDelveServerCmd(p map[string]string) string {
	return "dlv debug --headless --listen=:" + rcPortOr(p, "2345") + " --api-version=2 --accept-multiclient"
}

func rcDebugpyServerCmd(p map[string]string) string {
	return "python -m debugpy --listen 0.0.0.0:" + rcPortOr(p, "5678") + " --wait-for-client app.py"
}

func rcDebugpyConnectLine(p map[string]string) string {
	host := rcHostOr(p, "localhost")
	return `import debugpy; debugpy.connect(("` + host + `", ` + rcPortOr(p, "5678") + `)); debugpy.wait_for_client()`
}

func rcNodeInspectCmd(p map[string]string) string {
	bin := "node"
	if rcOn(p, "restart") {
		bin = "nodemon"
	}
	return bin + " --inspect=0.0.0.0:" + rcPortOr(p, "9229") + " app.js"
}

func rcXdebugCmd(p map[string]string) string {
	return "php -dxdebug.mode=debug -dxdebug.start_with_request=yes -dxdebug.client_port=" + rcPortOr(p, "9003") + " script.php"
}

func rcBuildJDKOptions(w *workbench, tree *projectTree, defaultLabel string, current string) []rcSelectOpt {
	opts := []rcSelectOpt{{Value: "", Label: defaultLabel}}
	seen := map[string]bool{"": true}
	var extraHomes []string
	if tree != nil && tree.root != nil {
		if home := strings.TrimSpace(w.effectiveJavaHome(tree.root.Path)); home != "" {
			extraHomes = append(extraHomes, home)
		}
	}
	sdks := workspace.DiscoverJavaSDKs(workspace.JavaSDKDiscoveryOptions{ExtraHomes: extraHomes})
	for _, sdk := range sdks {
		if sdk.Home == "" || seen[sdk.Home] {
			continue
		}
		seen[sdk.Home] = true
		label := sdk.Name
		if label == "" {
			label = sdk.Home
		}
		opts = append(opts, rcSelectOpt{Value: sdk.Home, Label: label})
	}
	if current != "" && !seen[current] {
		opts = append(opts, rcSelectOpt{Value: current, Label: current})
	}
	return opts
}

func rcBuildJavaModuleOptions(tree *projectTree, defaultLabel string, includeDefault bool, current string) []rcSelectOpt {
	var opts []rcSelectOpt
	seen := make(map[string]bool)
	if includeDefault {
		opts = append(opts, rcSelectOpt{Value: "", Label: defaultLabel})
		seen[""] = true
	}
	if tree != nil && tree.root != nil {
		rootName := filepath.Base(tree.root.Path)
		if rootName == "" || rootName == "." {
			rootName = jvmRootModule
		}
		opts = append(opts, rcSelectOpt{Value: jvmRootModule, Label: rootName})
		seen[jvmRootModule] = true
		if tree.maven != nil && tree.maven.model.GetUntracked() != nil {
			for _, mod := range tree.maven.model.GetUntracked().Modules {
				p := strings.Trim(filepath.ToSlash(strings.TrimSpace(mod.Path)), "/")
				if p == "" || p == "." || seen[p] {
					continue
				}
				seen[p] = true
				label := mod.Name
				if label == "" {
					label = filepath.Base(p)
				}
				if strings.Contains(p, "/") {
					label += " (" + p + ")"
				}
				opts = append(opts, rcSelectOpt{Value: p, Label: label})
			}
		} else {
			for _, mod := range tree.root.DiscoverMavenReactorModules() {
				p := strings.Trim(filepath.ToSlash(strings.TrimSpace(mod.Path)), "/")
				if p == "" || p == "." || seen[p] {
					continue
				}
				seen[p] = true
				label := mod.Name
				if label == "" {
					label = filepath.Base(p)
				}
				opts = append(opts, rcSelectOpt{Value: p, Label: label})
			}
		}
	}
	if current != "" && !seen[current] {
		opts = append(opts, rcSelectOpt{Value: current, Label: current})
	}
	return opts
}

func rcBuildPythonInterpreterOptions(w *workbench, tree *projectTree, tr locales.Messages, current string) []rcSelectOpt {
	opts := []rcSelectOpt{
		{Value: "", Label: tr.RunConfigFieldProjectDefault()},
		{Value: "custom", Label: tr.RunConfigFieldCustomCommand()},
	}
	seen := map[string]bool{"": true, "custom": true}
	if tree != nil && tree.root != nil {
		for _, cand := range workspace.DiscoverPythonInterpreters(workspace.PythonDiscoveryOptions{ProjectRoot: tree.root.Path}) {
			if cand.Path == "" || seen[cand.Path] {
				continue
			}
			seen[cand.Path] = true
			label := cand.Name
			if label == "" {
				label = cand.Path
			}
			opts = append(opts, rcSelectOpt{Value: cand.Path, Label: label})
		}
	}
	if current != "" && !seen[current] {
		opts = append(opts, rcSelectOpt{Value: current, Label: current})
	}
	return opts
}

func rcWords(text string) []string {
	return strings.Fields(text)
}

func rcIsSpringBootRunGoal(goal string) bool {
	return goal == "spring-boot:run" || strings.HasSuffix(goal, ":run") && strings.Contains(goal, "spring-boot-maven-plugin")
}

func rcIsMavenTestGoal(goal string) bool {
	switch goal {
	case "test", "verify", "integration-test", "surefire:test", "failsafe:integration-test":
		return true
	}
	return false
}

func rcIsGradleBootRunTask(task string) bool {
	return task == "bootRun" || strings.HasSuffix(task, ":bootRun")
}

func rcIsGradleJvmTask(task string) bool {
	if rcIsGradleBootRunTask(task) || task == "run" || strings.HasSuffix(task, ":run") ||
		task == "test" || strings.HasSuffix(task, ":test") ||
		task == "integrationTest" || strings.HasSuffix(task, ":integrationTest") ||
		task == "check" || strings.HasSuffix(task, ":check") {
		return true
	}
	return false
}

func rcJoinPropertyArgs(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		if a != "" && !strings.ContainsAny(a, " \t\"'") {
			out[i] = a
		} else if strings.ContainsRune(a, '"') {
			out[i] = "'" + a + "'"
		} else {
			out[i] = `"` + a + `"`
		}
	}
	return strings.Join(out, " ")
}

func rcJreJava(home string) string {
	home = strings.TrimSpace(home)
	if home == "" {
		return "java"
	}
	lower := strings.ToLower(home)
	if strings.HasSuffix(lower, "/bin/java") || strings.HasSuffix(lower, `\bin\java.exe`) || strings.HasSuffix(lower, "/bin/java.exe") {
		return home
	}
	exe := "java"
	if runtime.GOOS == "windows" {
		exe = "java.exe"
	}
	return filepath.Join(home, "bin", exe)
}

func rcUpdatePolicyFields(tomcat bool) []runConfigFieldSpec {
	return []runConfigFieldSpec{
		{
			Key: "onUpdate", Label: locales.Messages.RunConfigFieldOnUpdate, Control: rcFieldSelect,
			Options: func(tr locales.Messages) []rcSelectOpt {
				opts := []rcSelectOpt{
					{Value: "ask", Label: tr.RunConfigUpdateAsk()},
					{Value: "resources", Label: tr.RunConfigUpdateResources()},
					{Value: "classes", Label: tr.RunConfigUpdateClasses()},
				}
				if tomcat {
					opts = append(opts, rcSelectOpt{Value: "redeploy", Label: tr.RunConfigUpdateRedeploy()})
				}
				opts = append(opts, rcSelectOpt{Value: "restart", Label: tr.RunConfigUpdateRestart()})
				return opts
			},
		},
		{
			Key: "onDeactivation", Label: locales.Messages.RunConfigFieldOnDeactivation,
			Hint: locales.Messages.RunConfigFieldOnDeactivationHint, Control: rcFieldSelect,
			Options: func(tr locales.Messages) []rcSelectOpt {
				return []rcSelectOpt{
					{Value: "none", Label: tr.RunConfigUpdateNothing()},
					{Value: "resources", Label: tr.RunConfigUpdateResources()},
					{Value: "classes", Label: tr.RunConfigUpdateClasses()},
				}
			},
		},
	}
}

func rcJvmApplicationSpec(spring bool) *runConfigTypeSpec {
	id := "application"
	if spring {
		id = "spring-boot"
	}
	fields := []runConfigFieldSpec{
		{
			Key: "mainClass", TestID: "run-config.jvm.mainClass",
			Label: locales.Messages.RunConfigFieldMainClass, Placeholder: locales.Messages.RunConfigFieldMainClassPlaceholder,
			Mono: true, Required: true,
		},
		{
			Key: "vmOptions", TestID: "run-config.jvm.vmOptions",
			Label: locales.Messages.RunConfigFieldVMOptions, Placeholder: locales.Messages.RunConfigFieldVMOptionsPlaceholder,
			Control: rcFieldTextarea, Mono: true,
		},
		{
			Key: "programArgs", TestID: "run-config.jvm.programArgs",
			Label: locales.Messages.RunProgramArguments, Placeholder: locales.Messages.RunConfigFieldArgsPlaceholder,
			Mono: true,
		},
	}
	if spring {
		fields = append(fields, runConfigFieldSpec{
			Key: "activeProfiles", TestID: "run-config.jvm.activeProfiles",
			Label: locales.Messages.RunConfigFieldActiveProfiles, Placeholder: locales.Messages.RunConfigFieldActiveProfilesPlaceholder,
			Hint: locales.Messages.RunConfigFieldActiveProfilesHint, Mono: true,
		})
		fields = append(fields, rcUpdatePolicyFields(false)...)
	}
	fields = append(fields,
		runConfigFieldSpec{
			Key: "jre", TestID: "run-config.jvm.jre",
			Label: locales.Messages.RunConfigFieldJRE, Control: rcFieldSelect,
			DynamicOptions: func(w *workbench, tree *projectTree, tr locales.Messages, cur string) []rcSelectOpt {
				return rcBuildJDKOptions(w, tree, tr.RunConfigFieldJREDefaultModule(), cur)
			},
		},
		runConfigFieldSpec{
			Key: "enhancedClassRedefinition", TestID: "run-config.jvm.enhancedRedefinition",
			Label: locales.Messages.RunConfigFieldEnhancedRedefinition, Hint: locales.Messages.RunConfigFieldEnhancedRedefinitionHint,
			Control: rcFieldCheckbox,
		},
		runConfigFieldSpec{
			Key: "module", TestID: "run-config.jvm.module",
			Label: locales.Messages.RunConfigFieldUseModuleClasspath, Control: rcFieldSelect,
			DynamicOptions: func(_ *workbench, tree *projectTree, tr locales.Messages, cur string) []rcSelectOpt {
				return rcBuildJavaModuleOptions(tree, tr.RunConfigFieldFindByMainClass(), true, cur)
			},
		},
		runConfigFieldSpec{
			Key: "classpath", TestID: "run-config.jvm.classpath",
			Label: locales.Messages.RunConfigFieldClasspath, Control: rcFieldSelect,
			Options: func(tr locales.Messages) []rcSelectOpt {
				return []rcSelectOpt{
					{Value: jvmClasspathRuntime, Label: tr.RunConfigFieldClasspathRuntime()},
					{Value: jvmClasspathTest, Label: tr.RunConfigFieldClasspathTest()},
				}
			},
		},
	)
	return &runConfigTypeSpec{
		ID:                  id,
		DefaultDebugAdapter: "java-debug",
		DefaultParams: func() map[string]string {
			p := map[string]string{"classpath": jvmClasspathRuntime}
			if spring {
				p["onUpdate"] = "ask"
				p["onDeactivation"] = "none"
			}
			return p
		},
		Fields: fields,
		Hydrate: func(c goRunConfig) map[string]string {
			p := make(map[string]string)
			maps.Copy(p, c.Params)
			if p["classpath"] == "" {
				p["classpath"] = jvmClasspathRuntime
			}
			if spring {
				if p["onUpdate"] == "" {
					p["onUpdate"] = "ask"
				}
				if p["onDeactivation"] == "" {
					p["onDeactivation"] = "none"
				}
			}
			if p["module"] == "" && c.ModuleDir != "" {
				p["module"] = c.ModuleDir
			}
			if p["mainClass"] == "" && strings.TrimSpace(c.ArgumentsText) != "" {
				if args, err := parseRunArguments(c.ArgumentsText); err == nil {
					vmOpts, mainClass, progArgs := splitJavaLaunchArgs(args)
					// Strip -cp <val> if present in vmOpts
					var cleanVM []string
					for i := 0; i < len(vmOpts); i++ {
						if (vmOpts[i] == "-cp" || vmOpts[i] == "-classpath") && i+1 < len(vmOpts) {
							if vmOpts[i+1] == jvmClasspathTest {
								p["classpath"] = jvmClasspathTest
							}
							i++
							continue
						}
						cleanVM = append(cleanVM, vmOpts[i])
					}
					if mainClass != "" {
						p["mainClass"] = mainClass
					}
					if len(cleanVM) > 0 && p["vmOptions"] == "" {
						p["vmOptions"] = formatRunArguments(cleanVM)
					}
					if spring && len(progArgs) > 0 && strings.HasPrefix(progArgs[0], "--spring.profiles.active=") && p["activeProfiles"] == "" {
						p["activeProfiles"] = strings.TrimPrefix(progArgs[0], "--spring.profiles.active=")
						progArgs = progArgs[1:]
					}
					if len(progArgs) > 0 && p["programArgs"] == "" {
						p["programArgs"] = formatRunArguments(progArgs)
					}
				}
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			if jre := strings.TrimSpace(p["jre"]); jre != "" {
				c.Executable = rcJreJava(jre)
			} else {
				c.Executable = "java"
			}
			if mod := strings.TrimSpace(p["module"]); mod != "" {
				if mod == jvmRootModule {
					c.ModuleDir = "."
				} else {
					c.ModuleDir = mod
				}
			} else {
				c.ModuleDir = ""
			}
			var combined []string
			if vm, err := parseRunArguments(p["vmOptions"]); err == nil {
				combined = append(combined, vm...)
			}
			if main := strings.TrimSpace(p["mainClass"]); main != "" {
				combined = append(combined, main)
			}
			if spring {
				if prof := strings.TrimSpace(p["activeProfiles"]); prof != "" {
					combined = append(combined, "--spring.profiles.active="+prof)
				}
			}
			if prog, err := parseRunArguments(p["programArgs"]); err == nil {
				combined = append(combined, prog...)
			}
			c.ArgumentsText = formatRunArguments(combined)
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			cmd := "java"
			if jre := strings.TrimSpace(p["jre"]); jre != "" {
				cmd = rcJreJava(jre)
			}
			var parts []string
			parts = append(parts, cmd)
			if vm, err := parseRunArguments(p["vmOptions"]); err == nil {
				parts = append(parts, vm...)
			}
			cp := p["classpath"]
			if cp == "" {
				cp = jvmClasspathRuntime
			}
			parts = append(parts, "-cp", cp)
			if main := strings.TrimSpace(p["mainClass"]); main != "" {
				parts = append(parts, main)
			}
			if spring {
				if prof := strings.TrimSpace(p["activeProfiles"]); prof != "" {
					parts = append(parts, "--spring.profiles.active="+prof)
				}
			}
			if prog, err := parseRunArguments(p["programArgs"]); err == nil {
				parts = append(parts, prog...)
			}
			return formatRunArguments(parts)
		},
	}
}

func rcBuildToolSpec(id, unix, win, plain string, wrapperDefault bool, isMaven bool) *runConfigTypeSpec {
	projectLabel := locales.Messages.RunConfigFieldGradleProject
	tasksLabel := locales.Messages.RunConfigFieldTasks
	wrapperLabel := locales.Messages.RunConfigFieldUseGradleWrapper
	vmHint := locales.Messages.RunConfigFieldGradleVMHint
	profHint := locales.Messages.RunConfigFieldGradleProfilesHint
	if isMaven {
		projectLabel = locales.Messages.RunConfigFieldMavenProject
		tasksLabel = locales.Messages.RunConfigFieldGoals
		wrapperLabel = locales.Messages.RunConfigFieldUseMavenWrapper
		vmHint = locales.Messages.RunConfigFieldMavenVMHint
		profHint = locales.Messages.RunConfigFieldMavenProfilesHint
	}
	showVM := func(p map[string]string) bool {
		for _, w := range rcWords(p["tasks"]) {
			if isMaven && (rcIsSpringBootRunGoal(w) || rcIsMavenTestGoal(w)) {
				return true
			}
			if !isMaven && rcIsGradleJvmTask(w) {
				return true
			}
		}
		return false
	}
	showProfiles := func(p map[string]string) bool {
		for _, w := range rcWords(p["tasks"]) {
			if isMaven && rcIsSpringBootRunGoal(w) {
				return true
			}
			if !isMaven && rcIsGradleBootRunTask(w) {
				return true
			}
		}
		return false
	}
	buildArgs := func(p map[string]string) []string {
		var args []string
		if t, err := parseRunArguments(p["tasks"]); err == nil {
			args = append(args, t...)
		}
		if a, err := parseRunArguments(p["arguments"]); err == nil {
			args = append(args, a...)
		}
		if isMaven {
			goals := rcWords(p["tasks"])
			vm, _ := parseRunArguments(p["vmOptions"])
			hasBoot := slices.ContainsFunc(goals, rcIsSpringBootRunGoal)
			hasTest := slices.ContainsFunc(goals, rcIsMavenTestGoal)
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
		} else {
			tasks := rcWords(p["tasks"])
			if slices.ContainsFunc(tasks, rcIsGradleBootRunTask) {
				if prof := strings.TrimSpace(p["activeProfiles"]); prof != "" {
					args = append(args, "-Dspring.profiles.active="+prof)
				}
			}
		}
		return args
	}
	return &runConfigTypeSpec{
		ID:                   id,
		OwnsWorkingDirectory: true,
		DefaultParams: func() map[string]string {
			p := map[string]string{}
			if wrapperDefault {
				p["wrapper"] = "true"
			}
			return p
		},
		Fields: []runConfigFieldSpec{
			{Key: "projectDir", TestID: "run-config." + id + ".projectDir", Label: projectLabel, Placeholder: locales.Messages.SettingsTerminalProjectRoot, Mono: true, Browse: rcBrowseDir},
			{Key: "tasks", TestID: "run-config." + id + ".tasks", Label: tasksLabel, Mono: true, Required: true},
			{Key: "arguments", TestID: "run-config." + id + ".arguments", Label: locales.Messages.RunConfigFieldArguments, Placeholder: locales.Messages.RunConfigFieldArgsPlaceholder, Mono: true},
			{Key: "vmOptions", TestID: "run-config." + id + ".vmOptions", Label: locales.Messages.RunConfigFieldVMOptions, Placeholder: locales.Messages.RunConfigFieldVMOptionsPlaceholder, Hint: vmHint, Control: rcFieldTextarea, Mono: true, Visible: showVM},
			{Key: "activeProfiles", TestID: "run-config." + id + ".activeProfiles", Label: locales.Messages.RunConfigFieldActiveProfiles, Placeholder: locales.Messages.RunConfigFieldActiveProfilesPlaceholder, Hint: profHint, Mono: true, Visible: showProfiles},
			{Key: "wrapper", TestID: "run-config." + id + ".wrapper", Label: wrapperLabel, Control: rcFieldCheckbox},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := make(map[string]string)
			maps.Copy(p, c.Params)
			if p["projectDir"] == "" && c.WorkingDirectory != "" && c.WorkingDirectory != "." {
				p["projectDir"] = c.WorkingDirectory
			}
			if p["tasks"] == "" && strings.TrimSpace(c.ArgumentsText) != "" {
				p["tasks"] = strings.TrimSpace(c.ArgumentsText)
			}
			if _, ok := c.Params["wrapper"]; !ok {
				lower := strings.ToLower(filepath.Base(strings.TrimSpace(c.Executable)))
				if lower == unix || lower == strings.ToLower(win) {
					p["wrapper"] = "true"
				} else if lower == "" && wrapperDefault {
					p["wrapper"] = "true"
				}
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.Executable = rcWrapperCmd(unix, win, plain, rcOn(p, "wrapper"))
			c.ArgumentsText = formatRunArguments(buildArgs(p))
			dir := strings.TrimSpace(p["projectDir"])
			if dir == "" {
				dir = "."
			}
			c.WorkingDirectory = dir
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			cmd := rcWrapperCmd(unix, win, plain, rcOn(p, "wrapper"))
			parts := append([]string{cmd}, buildArgs(p)...)
			return formatRunArguments(parts)
		},
	}
}

func rcDockerContainerFields(visible func(map[string]string) bool) []runConfigFieldSpec {
	return []runConfigFieldSpec{
		{Key: "containerName", Label: locales.Messages.RunConfigFieldContainerName, Mono: true, Visible: visible},
		{Key: "detach", Label: locales.Messages.RunConfigFieldDetach, Control: rcFieldCheckbox, Visible: visible},
		{Key: "ports", Label: locales.Messages.RunConfigFieldBindPorts, Mono: true, Visible: visible},
		{Key: "volumes", Label: locales.Messages.RunConfigFieldBindMounts, Mono: true, Visible: visible},
		{Key: "containerEnv", Label: locales.Messages.RunConfigFieldContainerEnv, Mono: true, Visible: visible},
		{Key: "runOptions", Label: locales.Messages.RunConfigFieldRunOptions, Mono: true, Visible: visible},
	}
}

func rcPythonInterpreterFields() []runConfigFieldSpec {
	customVis := func(p map[string]string) bool { return p["interpreter"] == "custom" }
	return []runConfigFieldSpec{
		{
			Key: "interpreter", TestID: "run-config.python.interpreter",
			Label: locales.Messages.RunConfigPythonInterpreter, Control: rcFieldSelect,
			DynamicOptions: rcBuildPythonInterpreterOptions,
		},
		{
			Key: "command", TestID: "run-config.python.command",
			Label: locales.Messages.RunConfigFieldCommand, Mono: true, Required: true,
			Visible: customVis,
		},
		{
			Key: "runnerArgs", TestID: "run-config.python.runnerArgs",
			Label: locales.Messages.RunConfigFieldRunnerArgs, Mono: true,
		},
	}
}

func rcSplitCSVOrSpace(text string, sepSpace bool) []string {
	return strings.FieldsFunc(text, func(r rune) bool {
		if r == ';' || r == '\n' {
			return true
		}
		if sepSpace && (r == ',' || r == ' ' || r == '\t') {
			return true
		}
		return false
	})
}

var runConfigSchemaRegistry map[string]*runConfigTypeSpec

func runConfigTypeSpecFor(typeID string) *runConfigTypeSpec {
	if runConfigSchemaRegistry == nil {
		runConfigSchemaRegistry = buildRunConfigSchemaRegistry()
	}
	return runConfigSchemaRegistry[typeID]
}

func hydrateRunConfigParams(c goRunConfig) map[string]string {
	spec := runConfigTypeSpecFor(c.TypeID)
	if spec == nil {
		return maps.Clone(c.Params)
	}
	if spec.Hydrate != nil {
		return spec.Hydrate(c)
	}
	p := make(map[string]string)
	if spec.DefaultParams != nil {
		maps.Copy(p, spec.DefaultParams())
	}
	maps.Copy(p, c.Params)
	return p
}

func applyRunConfigParams(c *goRunConfig, p map[string]string) {
	spec := runConfigTypeSpecFor(c.TypeID)
	if spec == nil {
		c.Params = maps.Clone(p)
		return
	}
	if spec.Apply != nil {
		spec.Apply(c, p)
		return
	}
	c.Params = maps.Clone(p)
}

func previewRunConfigCommand(c goRunConfig) string {
	if c.TypeID == "" {
		// Go Build / Go Test preview
		var parts []string
		parts = append(parts, "go")
		switch c.Task.Kind {
		case workspace.GoTest:
			parts = append(parts, "test")
			parts = append(parts, c.Task.ToolArguments...)
			if c.Task.Test != "" {
				parts = append(parts, "-run", c.Task.Test)
			}
			parts = append(parts, runConfigTargetValue(c))
			if len(c.Task.Arguments) > 0 {
				parts = append(parts, "-args")
				parts = append(parts, c.Task.Arguments...)
			}
		case workspace.GoBuild:
			parts = append(parts, "build")
			parts = append(parts, c.Task.ToolArguments...)
			if c.Task.OutputDirectory != "" {
				parts = append(parts, "-o", c.Task.OutputDirectory)
			}
			parts = append(parts, runConfigTargetValue(c))
		default:
			parts = append(parts, "run")
			parts = append(parts, c.Task.ToolArguments...)
			parts = append(parts, runConfigTargetValue(c))
			parts = append(parts, c.Task.Arguments...)
		}
		return formatRunArguments(parts)
	}
	spec := runConfigTypeSpecFor(c.TypeID)
	if spec != nil && spec.CommandPreview != nil {
		return spec.CommandPreview(c, hydrateRunConfigParams(c))
	}
	return strings.TrimSpace(c.Executable + " " + c.ArgumentsText)
}

func buildRunConfigSchemaRegistry() map[string]*runConfigTypeSpec {
	reg := make(map[string]*runConfigTypeSpec)
	add := func(s *runConfigTypeSpec) { reg[s.ID] = s }

	// 1-2. Spring Boot & Java Application
	add(rcJvmApplicationSpec(true))
	add(rcJvmApplicationSpec(false))

	// 3. JAR Application
	add(&runConfigTypeSpec{
		ID:                  "jar-application",
		DefaultDebugAdapter: "java-debug",
		Fields: []runConfigFieldSpec{
			{Key: "jarPath", TestID: "run-config.jar.path", Label: locales.Messages.RunConfigFieldJarPath, Mono: true, Required: true, Browse: rcBrowseFile},
			{Key: "vmOptions", TestID: "run-config.jar.vmOptions", Label: locales.Messages.RunConfigFieldVMOptions, Placeholder: locales.Messages.RunConfigFieldVMOptionsPlaceholder, Control: rcFieldTextarea, Mono: true},
			{Key: "programArgs", TestID: "run-config.jar.programArgs", Label: locales.Messages.RunProgramArguments, Placeholder: locales.Messages.RunConfigFieldArgsPlaceholder, Mono: true},
			{
				Key: "jre", TestID: "run-config.jar.jre", Label: locales.Messages.RunConfigFieldJRE, Control: rcFieldSelect,
				DynamicOptions: func(w *workbench, tree *projectTree, tr locales.Messages, cur string) []rcSelectOpt {
					return rcBuildJDKOptions(w, tree, tr.RunConfigFieldJREDefaultProject(), cur)
				},
			},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["jarPath"] == "" && strings.TrimSpace(c.ArgumentsText) != "" {
				if args, err := parseRunArguments(c.ArgumentsText); err == nil {
					for i := 0; i < len(args); i++ {
						if args[i] == "-jar" && i+1 < len(args) {
							if i > 0 && p["vmOptions"] == "" {
								p["vmOptions"] = formatRunArguments(args[:i])
							}
							p["jarPath"] = args[i+1]
							if i+2 < len(args) && p["programArgs"] == "" {
								p["programArgs"] = formatRunArguments(args[i+2:])
							}
							break
						}
					}
				}
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.Executable = rcJreJava(p["jre"])
			var args []string
			if vm, err := parseRunArguments(p["vmOptions"]); err == nil {
				args = append(args, vm...)
			}
			args = append(args, "-jar")
			if jar := strings.TrimSpace(p["jarPath"]); jar != "" {
				args = append(args, jar)
			}
			if prog, err := parseRunArguments(p["programArgs"]); err == nil {
				args = append(args, prog...)
			}
			c.ArgumentsText = formatRunArguments(args)
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			parts := []string{rcJreJava(p["jre"])}
			if vm, err := parseRunArguments(p["vmOptions"]); err == nil {
				parts = append(parts, vm...)
			}
			parts = append(parts, "-jar", strings.TrimSpace(p["jarPath"]))
			if prog, err := parseRunArguments(p["programArgs"]); err == nil {
				parts = append(parts, prog...)
			}
			return formatRunArguments(parts)
		},
	})

	// 4. JUnit
	junitKindVis := func(kinds ...string) func(map[string]string) bool {
		return func(p map[string]string) bool {
			k := p["testKind"]
			if k == "" {
				k = "class"
			}
			return slices.Contains(kinds, k)
		}
	}
	add(&runConfigTypeSpec{
		ID:                   "junit",
		OwnsWorkingDirectory: true,
		DefaultDebugAdapter:  "java-debug",
		DefaultParams:        func() map[string]string { return map[string]string{"module": jvmRootModule, "testKind": "class"} },
		Fields: []runConfigFieldSpec{
			{
				Key: "module", TestID: "run-config.junit.module", Label: locales.Messages.RunConfigFieldModule, Control: rcFieldSelect,
				DynamicOptions: func(_ *workbench, tree *projectTree, _ locales.Messages, cur string) []rcSelectOpt {
					return rcBuildJavaModuleOptions(tree, "", false, cur)
				},
			},
			{
				Key: "testKind", TestID: "run-config.junit.testKind", Label: locales.Messages.RunConfigFieldTestKind, Control: rcFieldSelect,
				Options: func(tr locales.Messages) []rcSelectOpt {
					return []rcSelectOpt{
						{Value: "all", Label: tr.RunConfigTestKindAll()},
						{Value: "package", Label: tr.RunConfigTestKindPackage()},
						{Value: "class", Label: tr.RunConfigTestKindClass()},
						{Value: "method", Label: tr.RunConfigTestKindMethod()},
						{Value: "pattern", Label: tr.RunConfigTestKindPattern()},
					}
				},
			},
			{Key: "packageName", TestID: "run-config.junit.package", Label: locales.Messages.RunConfigFieldPackage, Mono: true, Required: true, Visible: junitKindVis("package")},
			{Key: "className", TestID: "run-config.junit.class", Label: locales.Messages.RunConfigFieldClass, Mono: true, Required: true, Visible: junitKindVis("class", "method")},
			{Key: "methodName", TestID: "run-config.junit.method", Label: locales.Messages.RunConfigFieldMethod, Mono: true, Required: true, Visible: junitKindVis("method")},
			{Key: "pattern", TestID: "run-config.junit.pattern", Label: locales.Messages.RunConfigFieldPattern, Mono: true, Required: true, Visible: junitKindVis("pattern")},
			{Key: "vmOptions", TestID: "run-config.junit.vmOptions", Label: locales.Messages.RunConfigFieldVMOptions, Placeholder: locales.Messages.RunConfigFieldVMOptionsPlaceholder, Hint: locales.Messages.RunConfigFieldJUnitVMHint, Control: rcFieldTextarea, Mono: true},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["module"] == "" {
				if c.ModuleDir != "" {
					p["module"] = c.ModuleDir
				} else {
					p["module"] = jvmRootModule
				}
			}
			if p["testKind"] == "" {
				if args, err := parseRunArguments(c.ArgumentsText); err == nil {
					cls, _ := splitJavaTestArgs(args)
					if cls != "" {
						if classPart, methodPart, ok := strings.Cut(cls, "#"); ok {
							p["testKind"] = "method"
							p["className"] = classPart
							p["methodName"] = methodPart
						} else {
							p["testKind"] = "class"
							p["className"] = cls
						}
					} else {
						p["testKind"] = "all"
					}
				} else {
					p["testKind"] = "all"
				}
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.IsTest = true
			if mod := strings.TrimSpace(p["module"]); mod != "" && mod != jvmRootModule {
				c.ModuleDir = mod
			} else {
				c.ModuleDir = ""
			}
			args := []string{"test"}
			if c.ModuleDir != "" {
				args = append(args, "-pl", c.ModuleDir)
			}
			switch p["testKind"] {
			case "package":
				if pkg := strings.TrimSpace(p["packageName"]); pkg != "" {
					args = append(args, "-Dtest="+pkg+".**.*")
				}
			case "class":
				if cls := strings.TrimSpace(p["className"]); cls != "" {
					args = append(args, "-Dtest="+cls)
				}
			case "method":
				if cls := strings.TrimSpace(p["className"]); cls != "" {
					target := cls
					if m := strings.TrimSpace(p["methodName"]); m != "" {
						target += "#" + m
					}
					args = append(args, "-Dtest="+target)
				}
			case "pattern":
				if pat := strings.TrimSpace(p["pattern"]); pat != "" {
					args = append(args, "-Dtest="+pat)
				}
			}
			if vm, err := parseRunArguments(p["vmOptions"]); err == nil && len(vm) > 0 {
				args = append(args, "-DargLine="+rcJoinPropertyArgs(vm))
			}
			if strings.TrimSpace(c.Executable) == "" {
				c.Executable = "mvn"
			}
			c.ArgumentsText = formatRunArguments(args)
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			tmp := c
			runConfigSchemaRegistry["junit"].Apply(&tmp, p)
			exe := tmp.Executable
			if exe == "" {
				exe = "mvn"
			}
			return strings.TrimSpace(exe + " " + tmp.ArgumentsText)
		},
	})

	// 5-6. Maven & Gradle
	add(rcBuildToolSpec("maven", "mvnw", "mvnw.cmd", "mvn", false, true))
	add(rcBuildToolSpec("gradle", "gradlew", "gradlew.bat", "gradle", true, false))

	// 7. Tomcat Server
	tomcatFields := []runConfigFieldSpec{
		{Key: "tomcatHome", TestID: "run-config.tomcat.home", Label: locales.Messages.RunConfigFieldTomcatHome, Mono: true, Required: true, Browse: rcBrowseDir},
		{Key: "tomcatBase", Label: locales.Messages.RunConfigFieldTomcatBase, Mono: true, Browse: rcBrowseDir},
		{
			Key: "deployment", Label: locales.Messages.RunConfigFieldDeployment, Control: rcFieldSelect,
			Options: func(tr locales.Messages) []rcSelectOpt {
				return []rcSelectOpt{
					{Value: "artifact", Label: tr.RunConfigTomcatDeployArtifact()},
					{Value: "war", Label: tr.RunConfigTomcatDeployWar()},
					{Value: "directory", Label: tr.RunConfigTomcatDeployDir()},
				}
			},
		},
		{
			Key: "deploymentPath", Label: locales.Messages.RunConfigFieldDeploymentPath, Mono: true, Required: true,
			Visible: func(p map[string]string) bool { return p["deployment"] != "" && p["deployment"] != "artifact" },
			BrowseFunc: func(p map[string]string) runConfigBrowseKind {
				if p["deployment"] == "war" {
					return rcBrowseFile
				}
				return rcBrowseDir
			},
		},
		{Key: "contextPath", Label: locales.Messages.RunConfigFieldContextPath, Mono: true},
		{Key: "contextDescriptor", Label: locales.Messages.RunConfigFieldContextDescriptor, Mono: true, Browse: rcBrowseFile},
		{Key: "deployTomcatApps", Label: locales.Messages.RunConfigFieldDeployTomcatApps, Control: rcFieldCheckbox},
		{Key: "openBrowser", Label: locales.Messages.RunConfigFieldOpenBrowser, Control: rcFieldCheckbox},
		{Key: "browserUrl", Label: locales.Messages.RunConfigFieldBrowserURL, Mono: true, Visible: func(p map[string]string) bool { return rcOn(p, "openBrowser") }},
	}
	tomcatFields = append(tomcatFields, rcUpdatePolicyFields(true)...)
	tomcatFields = append(tomcatFields,
		runConfigFieldSpec{
			Key: "jre", Label: locales.Messages.RunConfigFieldJRE, Control: rcFieldSelect,
			DynamicOptions: func(w *workbench, tree *projectTree, tr locales.Messages, cur string) []rcSelectOpt {
				return rcBuildJDKOptions(w, tree, tr.RunConfigFieldJREDefaultProject(), cur)
			},
		},
		runConfigFieldSpec{Key: "vmOptions", Label: locales.Messages.RunConfigFieldVMOptions, Control: rcFieldTextarea, Mono: true},
		runConfigFieldSpec{Key: "httpPort", Label: locales.Messages.RunConfigFieldHTTPPort, Mono: true, Required: true, Validate: func(v string, _ map[string]string) bool { return validDebugPort(v) }},
		runConfigFieldSpec{Key: "httpsPort", Label: locales.Messages.RunConfigFieldHTTPSPort, Mono: true, Validate: func(v string, _ map[string]string) bool { return v == "" || validDebugPort(v) }},
		runConfigFieldSpec{Key: "jmxPort", Label: locales.Messages.RunConfigFieldJMXPort, Mono: true, Validate: func(v string, _ map[string]string) bool { return v == "" || validDebugPort(v) }},
		runConfigFieldSpec{Key: "ajpPort", Label: locales.Messages.RunConfigFieldAJPPort, Mono: true, Validate: func(v string, _ map[string]string) bool { return v == "" || validDebugPort(v) }},
		runConfigFieldSpec{Key: "shutdownPort", Label: locales.Messages.RunConfigFieldShutdownPort, Mono: true, Validate: func(v string, _ map[string]string) bool { return v == "" || validDebugPort(v) }},
		runConfigFieldSpec{Key: "buildArtifact", Label: locales.Messages.RunConfigFieldBuildArtifact, Control: rcFieldCheckbox, Visible: func(p map[string]string) bool { return p["deployment"] == "" || p["deployment"] == "artifact" }},
	)
	add(&runConfigTypeSpec{
		ID:                  "tomcat",
		NoTerminal:          true,
		DefaultDebugAdapter: "java-debug",
		DefaultParams: func() map[string]string {
			return map[string]string{
				"deployment":     "artifact",
				"httpPort":       "8080",
				"jmxPort":        "1099",
				"buildArtifact":  "true",
				"openBrowser":    "true",
				"onUpdate":       "ask",
				"onDeactivation": "none",
			}
		},
		Fields: tomcatFields,
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			exe := "catalina.sh"
			if runtime.GOOS == "windows" {
				exe = "catalina.bat"
			}
			if home := strings.TrimSpace(p["tomcatHome"]); home != "" {
				c.Executable = filepath.Join(home, "bin", exe)
			} else {
				c.Executable = exe
			}
			c.ArgumentsText = "run"
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			if home := strings.TrimSpace(p["tomcatHome"]); home != "" {
				return filepath.Join(home, "bin", "catalina.sh") + " run"
			}
			return "catalina run"
		},
	})

	// 8. Remote JVM Debug
	add(&runConfigTypeSpec{
		ID:                  "remote-jvm",
		DebugOnly:           true,
		DefaultDebugAdapter: "java-debug",
		DefaultParams:       func() map[string]string { return map[string]string{"mode": "attach", "host": "localhost", "port": "5005", "jdk": "9"} },
		Fields: []runConfigFieldSpec{
			{
				Key: "mode", TestID: "run-config.remote-jvm.mode", Label: locales.Messages.RunConfigFieldDebuggerMode, Control: rcFieldSelect,
				Options: func(tr locales.Messages) []rcSelectOpt {
					return []rcSelectOpt{
						{Value: "attach", Label: tr.RunConfigDebuggerModeAttach()},
						{Value: "listen", Label: tr.RunConfigDebuggerModeListen()},
					}
				},
			},
			{Key: "host", TestID: "run-config.remote-jvm.host", Label: locales.Messages.RunConfigRemoteHost, Mono: true, Required: true},
			{Key: "port", TestID: "run-config.remote-jvm.port", Label: locales.Messages.RunConfigRemotePort, Mono: true, Required: true, Validate: func(v string, _ map[string]string) bool { return validDebugPort(v) }},
			{
				Key: "jdk", TestID: "run-config.remote-jvm.jdk", Label: locales.Messages.RunConfigFieldRemoteJDK, Control: rcFieldSelect,
				Options: func(tr locales.Messages) []rcSelectOpt {
					return []rcSelectOpt{
						{Value: "9", Label: tr.RunConfigRemoteJDK9()},
						{Value: "5", Label: tr.RunConfigRemoteJDK5()},
						{Value: "1.4", Label: tr.RunConfigRemoteJDK14()},
					}
				},
			},
			{Key: "args", TestID: "run-config.remote-jvm.args", Label: locales.Messages.RunConfigFieldRemoteJVMArgs, Hint: locales.Messages.RunConfigFieldRemoteJVMArgsHint, Control: rcFieldOutput, Mono: true, OutputValue: rcJDWPAgentArgs},
			{Key: "module", TestID: "run-config.remote-jvm.module", Label: locales.Messages.RunConfigFieldUseModuleClasspathSimple, Placeholder: locales.Messages.SettingsTerminalProjectRoot, Mono: true},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["mode"] == "" {
				p["mode"] = "attach"
			}
			if p["jdk"] == "" {
				p["jdk"] = "9"
			}
			if p["host"] == "" {
				if c.RemoteHost != "" {
					p["host"] = c.RemoteHost
				} else {
					p["host"] = "localhost"
				}
			}
			if p["port"] == "" {
				if c.RemotePort != "" {
					p["port"] = c.RemotePort
				} else {
					p["port"] = "5005"
				}
			}
			if p["module"] == "" && c.ModuleDir != "" {
				p["module"] = c.ModuleDir
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.RemoteHost = strings.TrimSpace(p["host"])
			c.RemotePort = strings.TrimSpace(p["port"])
			c.ModuleDir = strings.TrimSpace(p["module"])
		},
	})

	// 9. Go Remote
	add(&runConfigTypeSpec{
		ID:                  "go-remote",
		DebugOnly:           true,
		DefaultDebugAdapter: "delve",
		FormTestID:          "run-config.remote.form",
		DefaultParams:       func() map[string]string { return map[string]string{"host": "localhost", "port": "2345"} },
		Fields: []runConfigFieldSpec{
			{Key: "host", TestID: "run-config.remote.host", Label: locales.Messages.RunConfigRemoteHost, Mono: true, Required: true},
			{Key: "port", TestID: "run-config.remote.port", Label: locales.Messages.RunConfigRemotePort, Mono: true, Required: true, Validate: func(v string, _ map[string]string) bool { return validDebugPort(v) }},
			{Key: "hint", TestID: "run-config.remote.hint", Label: locales.Messages.RunConfigFieldStartRemoteWith, Control: rcFieldOutput, Mono: true, OutputValue: rcDelveServerCmd},
			{Key: "localRoot", TestID: "run-config.remote.localRoot", Label: locales.Messages.RunConfigLocalRoot, Placeholder: locales.Messages.SettingsTerminalProjectRoot, Mono: true},
			{Key: "remoteRoot", TestID: "run-config.remote.remoteRoot", Label: locales.Messages.RunConfigRemoteRoot, Mono: true},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["host"] == "" {
				p["host"] = firstNonEmpty(c.RemoteHost, "localhost")
			}
			if p["port"] == "" {
				p["port"] = firstNonEmpty(c.RemotePort, "2345")
			}
			if p["localRoot"] == "" {
				p["localRoot"] = c.LocalRoot
			}
			if p["remoteRoot"] == "" {
				p["remoteRoot"] = c.RemoteRoot
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.RemoteHost = strings.TrimSpace(p["host"])
			c.RemotePort = strings.TrimSpace(p["port"])
			c.LocalRoot = strings.TrimSpace(p["localRoot"])
			c.RemoteRoot = strings.TrimSpace(p["remoteRoot"])
		},
	})

	// 10. Python
	pyFields := []runConfigFieldSpec{
		{
			Key: "mode", TestID: "run-config.python.mode", Label: locales.Messages.RunConfigFieldExecute, Control: rcFieldSelect,
			Options: func(tr locales.Messages) []rcSelectOpt {
				return []rcSelectOpt{
					{Value: "script", Label: tr.RunConfigShellModeFile()},
					{Value: "module", Label: tr.RunConfigFieldModule()},
				}
			},
		},
		{
			Key: "script", TestID: "run-config.python.target", Label: locales.Messages.RunConfigFieldScriptPath,
			Placeholder: locales.Messages.RunConfigPythonScriptPlaceholder, Mono: true, Required: true, Browse: rcBrowseFile,
			Visible: func(p map[string]string) bool { return p["mode"] != "module" },
		},
		{
			Key: "module", TestID: "run-config.python.target", Label: locales.Messages.RunConfigFieldModule,
			Placeholder: locales.Messages.RunConfigPythonModulePlaceholder, Mono: true, Required: true,
			Visible: func(p map[string]string) bool { return p["mode"] == "module" },
		},
		{Key: "args", TestID: "run-config.generic-args", Label: locales.Messages.RunConfigFieldArguments, Placeholder: locales.Messages.RunConfigFieldArgsPlaceholder, Mono: true},
	}
	pyFields = append(pyFields, rcPythonInterpreterFields()...)
	add(&runConfigTypeSpec{
		ID:                  "python",
		DefaultDebugAdapter: "debugpy",
		DefaultParams:       func() map[string]string { return map[string]string{"mode": "script", "command": rcDefaultPython()} },
		Fields:              pyFields,
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["mode"] == "" {
				if c.PythonTargetMode == workspace.PythonTargetModule {
					p["mode"] = "module"
				} else {
					p["mode"] = "script"
				}
			}
			if p["mode"] == "module" {
				if p["module"] == "" {
					p["module"] = c.PythonTarget
				}
			} else if p["script"] == "" {
				p["script"] = c.PythonTarget
			}
			if p["args"] == "" && c.ArgumentsText != "" {
				p["args"] = c.ArgumentsText
			}
			if p["interpreter"] == "" && c.PythonInterpreter != "" {
				p["interpreter"] = c.PythonInterpreter
			}
			if p["command"] == "" {
				p["command"] = firstNonEmpty(c.PythonInterpreter, c.Executable, rcDefaultPython())
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			if p["mode"] == "module" {
				c.PythonTargetMode = workspace.PythonTargetModule
				c.PythonTarget = strings.TrimSpace(p["module"])
			} else {
				c.PythonTargetMode = workspace.PythonTargetScript
				c.PythonTarget = strings.TrimSpace(p["script"])
			}
			c.ArgumentsText = p["args"]
			switch interp := strings.TrimSpace(p["interpreter"]); interp {
			case "":
				c.PythonInterpreter = ""
			case "custom":
				c.PythonInterpreter = strings.TrimSpace(p["command"])
			default:
				c.PythonInterpreter = interp
			}
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			cmd := rcDefaultPython()
			switch interp := strings.TrimSpace(p["interpreter"]); interp {
			case "custom":
				cmd = firstNonEmpty(strings.TrimSpace(p["command"]), cmd)
			case "":
			default:
				cmd = interp
			}
			parts := []string{cmd}
			if ra, err := parseRunArguments(p["runnerArgs"]); err == nil {
				parts = append(parts, ra...)
			}
			if p["mode"] == "module" {
				if mod := strings.TrimSpace(p["module"]); mod != "" {
					parts = append(parts, "-m", mod)
				}
			} else if scr := strings.TrimSpace(p["script"]); scr != "" {
				parts = append(parts, scr)
			}
			if a, err := parseRunArguments(p["args"]); err == nil {
				parts = append(parts, a...)
			}
			return formatRunArguments(parts)
		},
	})

	// 11. pytest
	add(&runConfigTypeSpec{
		ID:                  "pytest",
		DefaultDebugAdapter: "debugpy",
		DefaultParams:       func() map[string]string { return map[string]string{"command": "pytest"} },
		Fields: []runConfigFieldSpec{
			{Key: "command", Label: locales.Messages.RunConfigFieldCommand, Mono: true, Required: true},
			{Key: "runnerArgs", Label: locales.Messages.RunConfigFieldRunnerArgs, Mono: true},
			{Key: "target", TestID: "run-config.python.testTarget", Label: locales.Messages.RunConfigFieldTarget, Placeholder: locales.Messages.RunConfigPythonTestTargetPlaceholder, Mono: true},
			{Key: "options", TestID: "run-config.python.testPattern", Label: locales.Messages.RunConfigFieldPytestOptions, Mono: true},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["command"] == "" {
				p["command"] = firstNonEmpty(c.Executable, "pytest")
			}
			if p["target"] == "" {
				p["target"] = c.PythonTarget
			}
			if p["options"] == "" {
				var opts []string
				if strings.TrimSpace(c.PythonTestPattern) != "" {
					opts = append(opts, "-k", strings.TrimSpace(c.PythonTestPattern))
				}
				if extra, err := parseRunArguments(c.ArgumentsText); err == nil {
					opts = append(opts, extra...)
				}
				p["options"] = formatRunArguments(opts)
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.IsTest = true
			c.PythonTestRunner = workspace.PythonTestRunnerPytest
			c.PythonTarget = strings.TrimSpace(p["target"])
			opts := strings.TrimSpace(p["options"])
			if opts != "" && !strings.HasPrefix(opts, "-") {
				c.PythonTestPattern = opts
				c.ArgumentsText = ""
			} else {
				c.PythonTestPattern = ""
				c.ArgumentsText = opts
			}
			cmd := strings.TrimSpace(p["command"])
			if cmd != "" && cmd != "pytest" {
				c.Executable = cmd
			} else {
				c.Executable = ""
			}
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			parts := []string{firstNonEmpty(strings.TrimSpace(p["command"]), "pytest")}
			if ra, err := parseRunArguments(p["runnerArgs"]); err == nil {
				parts = append(parts, ra...)
			}
			if t, err := parseRunArguments(p["target"]); err == nil {
				parts = append(parts, t...)
			}
			if o, err := parseRunArguments(p["options"]); err == nil {
				parts = append(parts, o...)
			}
			return formatRunArguments(parts)
		},
	})

	// 12. Python unittest
	add(&runConfigTypeSpec{
		ID:                  "python-unittest",
		DefaultDebugAdapter: "debugpy",
		DefaultParams:       func() map[string]string { return map[string]string{"command": rcDefaultPython()} },
		Fields: []runConfigFieldSpec{
			{Key: "target", TestID: "run-config.python.testTarget", Label: locales.Messages.RunConfigFieldTarget, Mono: true},
			{Key: "options", TestID: "run-config.python.testPattern", Label: locales.Messages.RunConfigFieldOptions, Mono: true},
			{Key: "command", Label: locales.Messages.RunConfigFieldCommand, Mono: true, Required: true},
			{Key: "runnerArgs", Label: locales.Messages.RunConfigFieldRunnerArgs, Mono: true},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["command"] == "" {
				p["command"] = firstNonEmpty(c.Executable, rcDefaultPython())
			}
			if p["target"] == "" {
				p["target"] = c.PythonTarget
			}
			if p["options"] == "" {
				p["options"] = c.ArgumentsText
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.IsTest = true
			c.PythonTestRunner = workspace.PythonTestRunnerUnittest
			c.PythonTarget = strings.TrimSpace(p["target"])
			c.ArgumentsText = strings.TrimSpace(p["options"])
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			parts := []string{firstNonEmpty(strings.TrimSpace(p["command"]), rcDefaultPython())}
			if ra, err := parseRunArguments(p["runnerArgs"]); err == nil {
				parts = append(parts, ra...)
			}
			parts = append(parts, "-m", "unittest")
			if t, err := parseRunArguments(p["target"]); err == nil {
				parts = append(parts, t...)
			}
			if o, err := parseRunArguments(p["options"]); err == nil {
				parts = append(parts, o...)
			}
			return formatRunArguments(parts)
		},
	})

	// 13. Python doctest
	add(&runConfigTypeSpec{
		ID:                  "doctest",
		DefaultDebugAdapter: "debugpy",
		DefaultParams:       func() map[string]string { return map[string]string{"command": rcDefaultPython()} },
		Fields: []runConfigFieldSpec{
			{Key: "target", TestID: "run-config.doctest.target", Label: locales.Messages.RunConfigFieldTarget, Mono: true, Required: true},
			{Key: "options", Label: locales.Messages.RunConfigFieldOptions, Mono: true},
			{Key: "command", Label: locales.Messages.RunConfigFieldCommand, Mono: true, Required: true},
			{Key: "runnerArgs", Label: locales.Messages.RunConfigFieldRunnerArgs, Mono: true},
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.IsTest = true
			c.Executable = firstNonEmpty(strings.TrimSpace(p["command"]), rcDefaultPython())
			var args []string
			if ra, err := parseRunArguments(p["runnerArgs"]); err == nil {
				args = append(args, ra...)
			}
			args = append(args, "-m", "doctest")
			if o, err := parseRunArguments(p["options"]); err == nil {
				args = append(args, o...)
			}
			if t, err := parseRunArguments(p["target"]); err == nil {
				args = append(args, t...)
			}
			c.ArgumentsText = formatRunArguments(args)
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			tmp := c
			runConfigSchemaRegistry["doctest"].Apply(&tmp, p)
			return strings.TrimSpace(tmp.Executable + " " + tmp.ArgumentsText)
		},
	})

	// 14. Django tests
	djangoTestFields := append(rcPythonInterpreterFields(),
		runConfigFieldSpec{Key: "target", Label: locales.Messages.RunConfigFieldTarget, Mono: true},
		runConfigFieldSpec{Key: "settings", TestID: "run-config.django.settings", Label: locales.Messages.RunConfigDjangoSettings, Mono: true},
		runConfigFieldSpec{Key: "options", Label: locales.Messages.RunConfigFieldOptions, Mono: true},
	)
	add(&runConfigTypeSpec{
		ID:                  "django-test",
		DefaultDebugAdapter: "debugpy",
		DefaultParams:       func() map[string]string { return map[string]string{"command": rcDefaultPython()} },
		Fields:              djangoTestFields,
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["command"] == "" {
				p["command"] = firstNonEmpty(c.PythonInterpreter, rcDefaultPython())
			}
			if p["settings"] == "" {
				p["settings"] = c.DjangoSettingsModule
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.IsTest = true
			c.DjangoSettingsModule = strings.TrimSpace(p["settings"])
			c.Executable = firstNonEmpty(strings.TrimSpace(p["command"]), rcDefaultPython())
			var args []string
			if ra, err := parseRunArguments(p["runnerArgs"]); err == nil {
				args = append(args, ra...)
			}
			args = append(args, "manage.py", "test")
			if t, err := parseRunArguments(p["target"]); err == nil {
				args = append(args, t...)
			}
			if s := strings.TrimSpace(p["settings"]); s != "" {
				args = append(args, "--settings", s)
			}
			if o, err := parseRunArguments(p["options"]); err == nil {
				args = append(args, o...)
			}
			c.ArgumentsText = formatRunArguments(args)
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			tmp := c
			runConfigSchemaRegistry["django-test"].Apply(&tmp, p)
			return strings.TrimSpace(tmp.Executable + " " + tmp.ArgumentsText)
		},
	})

	// 15. Django Server (NativeIDEA native type)
	djangoServerFields := append([]runConfigFieldSpec{
		{Key: "managePy", TestID: "run-config.framework.app", Label: locales.Messages.RunConfigFieldScriptPath, Mono: true},
		{Key: "settings", TestID: "run-config.django.settings", Label: locales.Messages.RunConfigDjangoSettings, Mono: true},
		{Key: "host", TestID: "run-config.framework.host", Label: locales.Messages.RunConfigFrameworkHost, Mono: true},
		{Key: "port", TestID: "run-config.framework.port", Label: locales.Messages.RunConfigFrameworkPort, Mono: true, Validate: func(v string, _ map[string]string) bool { return v == "" || validDebugPort(v) }},
		{Key: "noReload", Label: locales.Messages.RunConfigDjangoNoReload, Control: rcFieldCheckbox},
		{Key: "options", Label: locales.Messages.RunConfigFieldAdditionalOptions, Mono: true},
	}, rcPythonInterpreterFields()...)
	add(&runConfigTypeSpec{
		ID:                  "django-server",
		DefaultDebugAdapter: "debugpy",
		DefaultParams:       func() map[string]string { return map[string]string{"managePy": "manage.py", "host": "127.0.0.1", "port": "8000", "command": rcDefaultPython()} },
		Fields:              djangoServerFields,
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["managePy"] == "" {
				p["managePy"] = firstNonEmpty(c.PythonTarget, "manage.py")
			}
			if p["settings"] == "" {
				p["settings"] = c.DjangoSettingsModule
			}
			if p["host"] == "" {
				p["host"] = firstNonEmpty(c.RemoteHost, "127.0.0.1")
			}
			if p["port"] == "" {
				p["port"] = firstNonEmpty(c.RemotePort, "8000")
			}
			if p["noReload"] == "" && c.PythonFrameworkNoReload {
				p["noReload"] = "true"
			}
			if p["options"] == "" {
				p["options"] = c.ArgumentsText
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.PythonTarget = firstNonEmpty(strings.TrimSpace(p["managePy"]), "manage.py")
			c.DjangoSettingsModule = strings.TrimSpace(p["settings"])
			c.RemoteHost = strings.TrimSpace(p["host"])
			c.RemotePort = strings.TrimSpace(p["port"])
			c.PythonFrameworkNoReload = rcOn(p, "noReload")
			c.ArgumentsText = strings.TrimSpace(p["options"])
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			parts := []string{firstNonEmpty(strings.TrimSpace(p["command"]), rcDefaultPython()), firstNonEmpty(strings.TrimSpace(p["managePy"]), "manage.py"), "runserver"}
			addr := rcHostOr(p, "127.0.0.1") + ":" + rcPortOr(p, "8000")
			parts = append(parts, addr)
			if rcOn(p, "noReload") {
				parts = append(parts, "--noreload")
			}
			if s := strings.TrimSpace(p["settings"]); s != "" {
				parts = append(parts, "--settings="+s)
			}
			if o, err := parseRunArguments(p["options"]); err == nil {
				parts = append(parts, o...)
			}
			return formatRunArguments(parts)
		},
	})

	// 16. Flask server
	flaskFields := append(rcPythonInterpreterFields(),
		runConfigFieldSpec{Key: "app", TestID: "run-config.framework.app", Label: locales.Messages.RunConfigFrameworkApp, Mono: true},
		runConfigFieldSpec{Key: "debug", Label: locales.Messages.RunConfigFieldDebugMode, Control: rcFieldCheckbox},
		runConfigFieldSpec{Key: "host", TestID: "run-config.framework.host", Label: locales.Messages.RunConfigFrameworkHost, Mono: true},
		runConfigFieldSpec{Key: "port", TestID: "run-config.framework.port", Label: locales.Messages.RunConfigFrameworkPort, Mono: true, Validate: func(v string, _ map[string]string) bool { return v == "" || validDebugPort(v) }},
		runConfigFieldSpec{Key: "options", Label: locales.Messages.RunConfigFieldAdditionalOptions, Mono: true},
	)
	add(&runConfigTypeSpec{
		ID:                  "flask",
		DefaultDebugAdapter: "debugpy",
		DefaultParams:       func() map[string]string { return map[string]string{"command": rcDefaultPython(), "debug": "true", "host": "127.0.0.1", "port": "5000"} },
		Fields:              flaskFields,
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["app"] == "" {
				p["app"] = c.PythonTarget
			}
			if p["host"] == "" {
				p["host"] = firstNonEmpty(c.RemoteHost, "127.0.0.1")
			}
			if p["port"] == "" {
				p["port"] = firstNonEmpty(c.RemotePort, "5000")
			}
			if p["options"] == "" {
				p["options"] = c.ArgumentsText
			}
			if _, ok := p["debug"]; !ok && !c.PythonFrameworkNoReload {
				p["debug"] = "true"
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.PythonTarget = strings.TrimSpace(p["app"])
			c.RemoteHost = strings.TrimSpace(p["host"])
			c.RemotePort = strings.TrimSpace(p["port"])
			c.PythonFrameworkNoReload = !rcOn(p, "debug")
			c.ArgumentsText = strings.TrimSpace(p["options"])
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			parts := []string{firstNonEmpty(strings.TrimSpace(p["command"]), rcDefaultPython())}
			if ra, err := parseRunArguments(p["runnerArgs"]); err == nil {
				parts = append(parts, ra...)
			}
			parts = append(parts, "-m", "flask", "run")
			if h := strings.TrimSpace(p["host"]); h != "" {
				parts = append(parts, "--host", h)
			}
			if port := strings.TrimSpace(p["port"]); port != "" {
				parts = append(parts, "--port", port)
			}
			if o, err := parseRunArguments(p["options"]); err == nil {
				parts = append(parts, o...)
			}
			return formatRunArguments(parts)
		},
	})

	// 17. FastAPI
	fastapiFields := append(rcPythonInterpreterFields(),
		runConfigFieldSpec{Key: "app", TestID: "run-config.framework.app", Label: locales.Messages.RunConfigFrameworkApp, Placeholder: locales.Messages.RunConfigFrameworkAppPlaceholder, Mono: true, Required: true},
		runConfigFieldSpec{Key: "reload", Label: locales.Messages.RunConfigFieldReloadOnChanges, Control: rcFieldCheckbox},
		runConfigFieldSpec{Key: "host", TestID: "run-config.framework.host", Label: locales.Messages.RunConfigFrameworkHost, Mono: true},
		runConfigFieldSpec{Key: "port", TestID: "run-config.framework.port", Label: locales.Messages.RunConfigFrameworkPort, Mono: true, Validate: func(v string, _ map[string]string) bool { return v == "" || validDebugPort(v) }},
		runConfigFieldSpec{Key: "options", Label: locales.Messages.RunConfigFieldAdditionalOptions, Mono: true},
	)
	add(&runConfigTypeSpec{
		ID:                  "fastapi",
		DefaultDebugAdapter: "debugpy",
		DefaultParams:       func() map[string]string { return map[string]string{"command": rcDefaultPython(), "app": "main:app", "reload": "true", "host": "127.0.0.1", "port": "8000"} },
		Fields:              fastapiFields,
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["app"] == "" {
				p["app"] = firstNonEmpty(c.PythonTarget, "main:app")
			}
			if p["host"] == "" {
				p["host"] = firstNonEmpty(c.RemoteHost, "127.0.0.1")
			}
			if p["port"] == "" {
				p["port"] = firstNonEmpty(c.RemotePort, "8000")
			}
			if _, ok := p["reload"]; !ok && !c.PythonFrameworkNoReload {
				p["reload"] = "true"
			}
			if p["options"] == "" {
				p["options"] = c.ArgumentsText
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.PythonTarget = strings.TrimSpace(p["app"])
			c.RemoteHost = strings.TrimSpace(p["host"])
			c.RemotePort = strings.TrimSpace(p["port"])
			c.PythonFrameworkNoReload = !rcOn(p, "reload")
			c.ArgumentsText = strings.TrimSpace(p["options"])
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			parts := []string{firstNonEmpty(strings.TrimSpace(p["command"]), rcDefaultPython())}
			if ra, err := parseRunArguments(p["runnerArgs"]); err == nil {
				parts = append(parts, ra...)
			}
			parts = append(parts, "-m", "uvicorn")
			if app := strings.TrimSpace(p["app"]); app != "" {
				parts = append(parts, app)
			}
			if rcOn(p, "reload") {
				parts = append(parts, "--reload")
			}
			if h := strings.TrimSpace(p["host"]); h != "" {
				parts = append(parts, "--host", h)
			}
			if port := strings.TrimSpace(p["port"]); port != "" {
				parts = append(parts, "--port", port)
			}
			if o, err := parseRunArguments(p["options"]); err == nil {
				parts = append(parts, o...)
			}
			return formatRunArguments(parts)
		},
	})

	// 18. Celery
	celeryCall := func(p map[string]string) bool { return p["mode"] == "call" }
	celeryFields := append([]runConfigFieldSpec{
		{
			Key: "mode", Label: locales.Messages.RunConfigFieldRun, Control: rcFieldSelect,
			Options: func(tr locales.Messages) []rcSelectOpt {
				return []rcSelectOpt{
					{Value: "worker", Label: tr.RunConfigCeleryModeWorker()},
					{Value: "call", Label: tr.RunConfigCeleryModeCall()},
				}
			},
		},
		{Key: "app", TestID: "run-config.framework.app", Label: locales.Messages.RunConfigFieldCeleryApp, Mono: true},
		{Key: "beat", Label: locales.Messages.RunConfigFieldCeleryBeat, Control: rcFieldCheckbox, Visible: func(p map[string]string) bool { return !celeryCall(p) }},
		{Key: "module", Label: locales.Messages.RunConfigFieldModule, Mono: true, Visible: celeryCall},
		{Key: "task", Label: locales.Messages.RunConfigFieldCeleryTask, Mono: true, Required: true, Visible: celeryCall},
		{Key: "taskArgs", Label: locales.Messages.RunConfigFieldCeleryTaskArgs, Mono: true, Visible: celeryCall},
		{Key: "taskKwargs", Label: locales.Messages.RunConfigFieldCeleryTaskKwargs, Mono: true, Visible: celeryCall},
		{Key: "options", Label: locales.Messages.RunConfigFieldParameters, Mono: true},
	}, rcPythonInterpreterFields()...)
	add(&runConfigTypeSpec{
		ID:                  "celery",
		DefaultDebugAdapter: "debugpy",
		DefaultParams:       func() map[string]string { return map[string]string{"mode": "worker", "command": rcDefaultPython()} },
		Fields:              celeryFields,
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["mode"] == "" {
				p["mode"] = "worker"
			}
			if p["app"] == "" {
				p["app"] = c.PythonTarget
			}
			if p["options"] == "" {
				p["options"] = c.ArgumentsText
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.PythonTarget = strings.TrimSpace(p["app"])
			c.ArgumentsText = strings.TrimSpace(p["options"])
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			parts := []string{firstNonEmpty(strings.TrimSpace(p["command"]), rcDefaultPython())}
			if ra, err := parseRunArguments(p["runnerArgs"]); err == nil {
				parts = append(parts, ra...)
			}
			parts = append(parts, "-m", "celery")
			if celeryCall(p) {
				mod := strings.TrimSpace(p["module"])
				task := strings.TrimSpace(p["task"])
				app := firstNonEmpty(strings.TrimSpace(p["app"]), mod)
				if app != "" {
					parts = append(parts, "-A", app)
				}
				full := task
				if mod != "" && task != "" {
					full = mod + "." + task
				}
				parts = append(parts, "call", full)
				if a := strings.TrimSpace(p["taskArgs"]); a != "" {
					parts = append(parts, "--args", a)
				}
				if kw := strings.TrimSpace(p["taskKwargs"]); kw != "" {
					parts = append(parts, "--kwargs", kw)
				}
			} else {
				if app := strings.TrimSpace(p["app"]); app != "" {
					parts = append(parts, "-A", app)
				}
				parts = append(parts, "worker")
				if rcOn(p, "beat") {
					parts = append(parts, "-B")
				}
			}
			if o, err := parseRunArguments(p["options"]); err == nil {
				parts = append(parts, o...)
			}
			return formatRunArguments(parts)
		},
	})

	// 19. Python Remote Debug (debugpy)
	add(&runConfigTypeSpec{
		ID:                  "python-remote",
		DebugOnly:           true,
		DefaultDebugAdapter: "debugpy",
		FormTestID:          "run-config.remote.form",
		DefaultParams:       func() map[string]string { return map[string]string{"host": "localhost", "port": "5678"} },
		Fields: []runConfigFieldSpec{
			{Key: "host", TestID: "run-config.remote.host", Label: locales.Messages.RunConfigRemoteHost, Mono: true, Required: true},
			{Key: "port", TestID: "run-config.remote.port", Label: locales.Messages.RunConfigRemotePort, Mono: true, Required: true, Validate: func(v string, _ map[string]string) bool { return validDebugPort(v) }},
			{Key: "hint", Label: locales.Messages.RunConfigFieldStartRemoteWith, Control: rcFieldOutput, Mono: true, OutputValue: rcDebugpyServerCmd},
			{Key: "localRoot", TestID: "run-config.remote.localRoot", Label: locales.Messages.RunConfigLocalRoot, Placeholder: locales.Messages.SettingsTerminalProjectRoot, Mono: true},
			{Key: "remoteRoot", TestID: "run-config.remote.remoteRoot", Label: locales.Messages.RunConfigRemoteRoot, Mono: true},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			p["host"] = firstNonEmpty(p["host"], c.RemoteHost, "localhost")
			p["port"] = firstNonEmpty(p["port"], c.RemotePort, "5678")
			if p["localRoot"] == "" {
				p["localRoot"] = c.LocalRoot
			}
			if p["remoteRoot"] == "" {
				p["remoteRoot"] = c.RemoteRoot
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.RemoteHost = strings.TrimSpace(p["host"])
			c.RemotePort = strings.TrimSpace(p["port"])
			c.LocalRoot = strings.TrimSpace(p["localRoot"])
			c.RemoteRoot = strings.TrimSpace(p["remoteRoot"])
		},
	})

	// 20. Python Debug Server
	add(&runConfigTypeSpec{
		ID:                  "python-debug-server",
		DebugOnly:           true,
		DefaultDebugAdapter: "debugpy",
		FormTestID:          "run-config.debugServer.form",
		DefaultParams:       func() map[string]string { return map[string]string{"host": "localhost", "port": "5678"} },
		Fields: []runConfigFieldSpec{
			{Key: "host", TestID: "run-config.remote.host", Label: locales.Messages.RunConfigFieldIDEHostName, Mono: true, Required: true},
			{Key: "port", TestID: "run-config.remote.port", Label: locales.Messages.RunConfigRemotePort, Mono: true, Required: true, Validate: func(v string, _ map[string]string) bool { return validDebugPort(v) }},
			{Key: "hint", Label: locales.Messages.RunConfigFieldAddToProgram, Control: rcFieldOutput, Mono: true, OutputValue: rcDebugpyConnectLine},
			{Key: "localRoot", TestID: "run-config.remote.localRoot", Label: locales.Messages.RunConfigLocalRoot, Placeholder: locales.Messages.SettingsTerminalProjectRoot, Mono: true},
			{Key: "remoteRoot", TestID: "run-config.remote.remoteRoot", Label: locales.Messages.RunConfigRemoteRoot, Mono: true},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			p["host"] = firstNonEmpty(p["host"], c.RemoteHost, "localhost")
			p["port"] = firstNonEmpty(p["port"], c.RemotePort, "5678")
			if p["localRoot"] == "" {
				p["localRoot"] = c.LocalRoot
			}
			if p["remoteRoot"] == "" {
				p["remoteRoot"] = c.RemoteRoot
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.RemoteHost = strings.TrimSpace(p["host"])
			c.RemotePort = strings.TrimSpace(p["port"])
			c.LocalRoot = strings.TrimSpace(p["localRoot"])
			c.RemoteRoot = strings.TrimSpace(p["remoteRoot"])
		},
	})

	// 21. Node.js
	add(&runConfigTypeSpec{
		ID:                  "node",
		DefaultDebugAdapter: "js-debug",
		FormTestID:          "run-config.node.form",
		Fields: []runConfigFieldSpec{
			{Key: "interpreter", Label: locales.Messages.RunConfigFieldNodeInterpreter, Placeholder: locales.Messages.RunConfigFieldProjectDefault, Mono: true, Browse: rcBrowseFile},
			{Key: "nodeOptions", Label: locales.Messages.RunConfigFieldNodeOptions, Mono: true},
			{Key: "file", TestID: "run-config.node.script", Label: locales.Messages.RunConfigFieldJSFile, Placeholder: locales.Messages.RunConfigNodeScriptPlaceholder, Mono: true, Required: true, Browse: rcBrowseFile},
			{Key: "arguments", TestID: "run-config.node.args", Label: locales.Messages.RunConfigFieldAppArguments, Placeholder: locales.Messages.RunConfigFieldArgsPlaceholder, Mono: true},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["file"] == "" {
				p["file"] = c.JSTestTarget
			}
			if p["arguments"] == "" {
				p["arguments"] = c.ArgumentsText
			}
			if p["interpreter"] == "" && c.Executable != "" && c.Executable != "node" {
				p["interpreter"] = c.Executable
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.Executable = firstNonEmpty(strings.TrimSpace(p["interpreter"]), "node")
			c.JSTestTarget = strings.TrimSpace(p["file"])
			c.ArgumentsText = strings.TrimSpace(p["arguments"])
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			parts := []string{firstNonEmpty(strings.TrimSpace(p["interpreter"]), "node")}
			if opts, err := parseRunArguments(p["nodeOptions"]); err == nil {
				parts = append(parts, opts...)
			}
			if f := strings.TrimSpace(p["file"]); f != "" {
				parts = append(parts, f)
			}
			if a, err := parseRunArguments(p["arguments"]); err == nil {
				parts = append(parts, a...)
			}
			return formatRunArguments(parts)
		},
	})

	// 22. npm
	add(&runConfigTypeSpec{
		ID:                   "npm",
		OwnsWorkingDirectory: true,
		DefaultDebugAdapter:  "js-debug",
		DefaultParams:        func() map[string]string { return map[string]string{"packageManager": "npm", "command": "run"} },
		Fields: []runConfigFieldSpec{
			{Key: "packageDir", Label: locales.Messages.RunConfigFieldPackageDir, Placeholder: locales.Messages.SettingsTerminalProjectRoot, Mono: true, Browse: rcBrowseDir},
			{
				Key: "command", Label: locales.Messages.RunConfigFieldCommand, Control: rcFieldSelect,
				Options: func(_ locales.Messages) []rcSelectOpt {
					return []rcSelectOpt{
						{Value: "run", Label: "run"}, {Value: "test", Label: "test"}, {Value: "start", Label: "start"},
						{Value: "install", Label: "install"}, {Value: "ci", Label: "ci"}, {Value: "publish", Label: "publish"}, {Value: "pack", Label: "pack"},
					}
				},
			},
			{Key: "script", Label: locales.Messages.RunConfigFieldScript, Mono: true, Required: true, Visible: func(p map[string]string) bool { return p["command"] == "" || p["command"] == "run" }},
			{Key: "arguments", Label: locales.Messages.RunConfigFieldArguments, Placeholder: locales.Messages.RunConfigFieldArgsPlaceholder, Mono: true},
			{
				Key: "packageManager", Label: locales.Messages.RunConfigFieldPackageManager, Control: rcFieldSelect,
				Options: func(_ locales.Messages) []rcSelectOpt {
					return []rcSelectOpt{{Value: "npm", Label: "npm"}, {Value: "pnpm", Label: "pnpm"}, {Value: "yarn", Label: "yarn"}, {Value: "bun", Label: "bun"}}
				},
			},
			{Key: "nodeInterpreter", Label: locales.Messages.RunConfigFieldNodeInterpreter, Placeholder: locales.Messages.RunConfigFieldProjectDefault, Mono: true, Browse: rcBrowseFile},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["packageManager"] == "" {
				pm := filepath.Base(strings.TrimSpace(c.Executable))
				if pm != "npm" && pm != "pnpm" && pm != "yarn" && pm != "bun" {
					pm = "npm"
				}
				p["packageManager"] = pm
			}
			if p["command"] == "" {
				p["command"] = "run"
				if args, err := parseRunArguments(c.ArgumentsText); err == nil && len(args) > 0 {
					p["command"] = args[0]
					if args[0] == "run" && len(args) > 1 {
						p["script"] = args[1]
						if len(args) > 2 {
							p["arguments"] = formatRunArguments(args[2:])
						}
					} else if len(args) > 1 {
						p["arguments"] = formatRunArguments(args[1:])
					}
				}
			}
			if p["packageDir"] == "" && c.WorkingDirectory != "" && c.WorkingDirectory != "." {
				p["packageDir"] = c.WorkingDirectory
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			pm := firstNonEmpty(strings.TrimSpace(p["packageManager"]), "npm")
			cmd := firstNonEmpty(strings.TrimSpace(p["command"]), "run")
			c.Executable = pm
			args := []string{cmd}
			if cmd == "run" && strings.TrimSpace(p["script"]) != "" {
				args = append(args, strings.TrimSpace(p["script"]))
			}
			if a, err := parseRunArguments(p["arguments"]); err == nil {
				args = append(args, a...)
			}
			c.ArgumentsText = formatRunArguments(args)
			c.WorkingDirectory = firstNonEmpty(strings.TrimSpace(p["packageDir"]), ".")
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			tmp := c
			runConfigSchemaRegistry["npm"].Apply(&tmp, p)
			return strings.TrimSpace(tmp.Executable + " " + tmp.ArgumentsText)
		},
	})

	// 23. Bun
	add(&runConfigTypeSpec{
		ID:                   "bun",
		OwnsWorkingDirectory: true,
		DefaultDebugAdapter:  "bun-dap",
		DefaultParams:        func() map[string]string { return map[string]string{"command": "run"} },
		Fields: []runConfigFieldSpec{
			{Key: "packageDir", Label: locales.Messages.WorkingDirectory, Placeholder: locales.Messages.SettingsTerminalProjectRoot, Mono: true, Browse: rcBrowseDir},
			{
				Key: "command", Label: locales.Messages.RunConfigFieldCommand, Control: rcFieldSelect,
				Options: func(_ locales.Messages) []rcSelectOpt {
					return []rcSelectOpt{{Value: "run", Label: "run"}, {Value: "test", Label: "test"}}
				},
			},
			{Key: "script", Label: locales.Messages.RunConfigFieldScript, Mono: true, Required: true, Visible: func(p map[string]string) bool { return p["command"] == "" || p["command"] == "run" }},
			{Key: "arguments", Label: locales.Messages.RunConfigFieldArguments, Placeholder: locales.Messages.RunConfigFieldArgsPlaceholder, Mono: true},
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			cmd := firstNonEmpty(strings.TrimSpace(p["command"]), "run")
			c.Executable = "bun"
			args := []string{cmd}
			if cmd == "run" && strings.TrimSpace(p["script"]) != "" {
				args = append(args, strings.TrimSpace(p["script"]))
			}
			if a, err := parseRunArguments(p["arguments"]); err == nil {
				args = append(args, a...)
			}
			c.ArgumentsText = formatRunArguments(args)
			c.WorkingDirectory = firstNonEmpty(strings.TrimSpace(p["packageDir"]), ".")
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			tmp := c
			runConfigSchemaRegistry["bun"].Apply(&tmp, p)
			return strings.TrimSpace(tmp.Executable + " " + tmp.ArgumentsText)
		},
	})

	// 24. Cypress
	add(&runConfigTypeSpec{
		ID:                   "cypress",
		OwnsWorkingDirectory: true,
		NoTerminal:           true,
		DefaultParams:        func() map[string]string { return map[string]string{"testingType": "e2e"} },
		Fields: []runConfigFieldSpec{
			{Key: "packageDir", Label: locales.Messages.RunConfigFieldCypressDir, Placeholder: locales.Messages.SettingsTerminalProjectRoot, Mono: true, Browse: rcBrowseDir},
			{
				Key: "testingType", Label: locales.Messages.RunConfigFieldTestingType, Control: rcFieldSelect,
				Options: func(tr locales.Messages) []rcSelectOpt {
					return []rcSelectOpt{
						{Value: "e2e", Label: tr.RunConfigTestingTypeE2E()},
						{Value: "component", Label: tr.RunConfigTestingTypeComponent()},
					}
				},
			},
			{Key: "browser", Label: locales.Messages.RunConfigFieldBrowser, Mono: true},
			{Key: "spec", TestID: "run-config.js-test.target", Label: locales.Messages.RunConfigFieldSpecs, Mono: true},
			{Key: "options", Label: locales.Messages.RunConfigFieldCypressOptions, Mono: true},
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.IsTest = true
			c.Executable = "npx"
			args := []string{"cypress", "run"}
			if p["testingType"] == "component" {
				args = append(args, "--component")
			}
			if b := strings.TrimSpace(p["browser"]); b != "" {
				args = append(args, "--browser", b)
			}
			if s := strings.TrimSpace(p["spec"]); s != "" {
				args = append(args, "--spec", s)
			}
			if o, err := parseRunArguments(p["options"]); err == nil {
				args = append(args, o...)
			}
			c.ArgumentsText = formatRunArguments(args)
			c.JSTestTarget = strings.TrimSpace(p["spec"])
			c.WorkingDirectory = firstNonEmpty(strings.TrimSpace(p["packageDir"]), ".")
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			tmp := c
			runConfigSchemaRegistry["cypress"].Apply(&tmp, p)
			return strings.TrimSpace(tmp.Executable + " " + tmp.ArgumentsText)
		},
	})

	// 25. JavaScript Debug (js-browser)
	add(&runConfigTypeSpec{
		ID:                  "js-browser",
		DebugOnly:           true,
		DefaultDebugAdapter: "js-debug",
		DefaultParams:       func() map[string]string { return map[string]string{"url": "http://localhost:5173", "browser": "chrome"} },
		Fields: []runConfigFieldSpec{
			{Key: "url", TestID: "run-config.js-browser.url", Label: locales.Messages.RunConfigFieldURL, Mono: true, Required: true},
			{
				Key: "browser", Label: locales.Messages.RunConfigFieldBrowser, Control: rcFieldSelect,
				Options: func(_ locales.Messages) []rcSelectOpt {
					return []rcSelectOpt{{Value: "chrome", Label: "Chrome"}, {Value: "edge", Label: "Edge"}}
				},
			},
			{Key: "webRoot", Label: locales.Messages.RunConfigFieldWebRoot, Placeholder: locales.Messages.SettingsTerminalProjectRoot, Mono: true, Browse: rcBrowseDir},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			p["url"] = firstNonEmpty(p["url"], c.DebugURL, "http://localhost:5173")
			if p["browser"] == "" {
				p["browser"] = "chrome"
			}
			if p["webRoot"] == "" {
				p["webRoot"] = c.LocalRoot
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.DebugURL = strings.TrimSpace(p["url"])
			c.LocalRoot = strings.TrimSpace(p["webRoot"])
			if c.RemotePort == "" {
				c.RemotePort = "9222"
			}
			if c.RemoteHost == "" {
				c.RemoteHost = "127.0.0.1"
			}
		},
	})

	// 26. Attach to Node.js
	add(&runConfigTypeSpec{
		ID:                  "node-remote",
		DebugOnly:           true,
		DefaultDebugAdapter: "js-debug",
		DefaultParams:       func() map[string]string { return map[string]string{"host": "localhost", "port": "9229"} },
		Fields: []runConfigFieldSpec{
			{Key: "host", TestID: "run-config.remote.host", Label: locales.Messages.RunConfigRemoteHost, Mono: true, Required: true},
			{Key: "port", TestID: "run-config.remote.port", Label: locales.Messages.RunConfigRemotePort, Mono: true, Required: true, Validate: func(v string, _ map[string]string) bool { return validDebugPort(v) }},
			{Key: "hint", Label: locales.Messages.RunConfigFieldStartRemoteWith, Control: rcFieldOutput, Mono: true, OutputValue: rcNodeInspectCmd},
			{Key: "restart", Label: locales.Messages.RunConfigNodeAutoReconnect, Control: rcFieldCheckbox},
			{Key: "localRoot", TestID: "run-config.remote.localRoot", Label: locales.Messages.RunConfigLocalRoot, Placeholder: locales.Messages.SettingsTerminalProjectRoot, Mono: true},
			{Key: "remoteRoot", TestID: "run-config.remote.remoteRoot", Label: locales.Messages.RunConfigRemoteRoot, Mono: true},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			p["host"] = firstNonEmpty(p["host"], c.RemoteHost, "localhost")
			p["port"] = firstNonEmpty(p["port"], c.RemotePort, "9229")
			if _, ok := p["restart"]; !ok && c.AutoReconnect {
				p["restart"] = "true"
			}
			if p["localRoot"] == "" {
				p["localRoot"] = c.LocalRoot
			}
			if p["remoteRoot"] == "" {
				p["remoteRoot"] = c.RemoteRoot
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.RemoteHost = strings.TrimSpace(p["host"])
			c.RemotePort = strings.TrimSpace(p["port"])
			c.AutoReconnect = rcOn(p, "restart")
			c.LocalRoot = strings.TrimSpace(p["localRoot"])
			c.RemoteRoot = strings.TrimSpace(p["remoteRoot"])
		},
	})

	// 27. Shell Script
	shellMode := func(want string) func(map[string]string) bool {
		return func(p map[string]string) bool {
			m := p["mode"]
			if m == "" {
				m = "file"
			}
			return m == want
		}
	}
	add(&runConfigTypeSpec{
		ID:            "shell",
		DefaultParams: func() map[string]string { return map[string]string{"mode": "file"} },
		Fields: []runConfigFieldSpec{
			{
				Key: "mode", TestID: "run-config.shell.mode", Label: locales.Messages.RunConfigFieldExecute, Control: rcFieldSelect,
				Options: func(tr locales.Messages) []rcSelectOpt {
					return []rcSelectOpt{
						{Value: "file", Label: tr.RunConfigShellModeFile()},
						{Value: "text", Label: tr.RunConfigShellModeText()},
						{Value: "command", Label: tr.RunConfigShellModeCommand()},
					}
				},
			},
			{Key: "path", TestID: "run-config.shell.path", Label: locales.Messages.RunConfigFieldScriptPath, Mono: true, Required: true, Browse: rcBrowseFile, Visible: shellMode("file")},
			{Key: "options", Label: locales.Messages.RunConfigFieldScriptOptions, Mono: true, Visible: shellMode("file")},
			{Key: "interpreter", Label: locales.Messages.RunConfigFieldInterpreterPath, Placeholder: locales.Messages.RunConfigFieldInterpreterPathPlaceholder, Mono: true, Browse: rcBrowseFile, Visible: shellMode("file")},
			{Key: "interpreterOptions", Label: locales.Messages.RunConfigFieldInterpreterOptions, Mono: true, Visible: func(p map[string]string) bool { return shellMode("file")(p) && strings.TrimSpace(p["interpreter"]) != "" }},
			{Key: "script", TestID: "run-config.shell.script", Label: locales.Messages.RunConfigFieldScriptText, Control: rcFieldTextarea, Mono: true, Required: true, Visible: shellMode("text")},
			{Key: "command", TestID: "run-config.shell.command", Label: locales.Messages.RunConfigFieldCommand, Placeholder: locales.Messages.RunConfigFieldCommandPlaceholder, Mono: true, Required: true, Visible: shellMode("command")},
			{Key: "args", Label: locales.Messages.RunConfigFieldArguments, Placeholder: locales.Messages.RunConfigFieldArgsPlaceholder, Mono: true, Visible: shellMode("command")},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["mode"] == "" {
				if c.Executable != "" && c.Executable != "sh" {
					p["mode"] = "command"
					p["command"] = c.Executable
					p["args"] = c.ArgumentsText
				} else {
					p["mode"] = "file"
				}
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			switch p["mode"] {
			case "text":
				if runtime.GOOS == "windows" {
					c.Executable = "cmd"
					c.ArgumentsText = formatRunArguments([]string{"/C", p["script"]})
				} else {
					c.Executable = "/bin/sh"
					c.ArgumentsText = formatRunArguments([]string{"-c", p["script"]})
				}
			case "command":
				c.Executable = strings.TrimSpace(p["command"])
				c.ArgumentsText = strings.TrimSpace(p["args"])
			default:
				scriptPath := strings.TrimSpace(p["path"])
				interp := strings.TrimSpace(p["interpreter"])
				if interp == "" {
					c.Executable = scriptPath
					c.ArgumentsText = strings.TrimSpace(p["options"])
				} else {
					c.Executable = interp
					var args []string
					if io, err := parseRunArguments(p["interpreterOptions"]); err == nil {
						args = append(args, io...)
					}
					if scriptPath != "" {
						args = append(args, scriptPath)
					}
					if so, err := parseRunArguments(p["options"]); err == nil {
						args = append(args, so...)
					}
					c.ArgumentsText = formatRunArguments(args)
				}
			}
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			if p["mode"] == "text" {
				return strings.TrimSpace(p["script"])
			}
			tmp := c
			runConfigSchemaRegistry["shell"].Apply(&tmp, p)
			return strings.TrimSpace(tmp.Executable + " " + tmp.ArgumentsText)
		},
	})

	// 28. Program
	add(&runConfigTypeSpec{
		ID: "program",
		Fields: []runConfigFieldSpec{
			{Key: "program", TestID: "run-config.executable", Label: locales.Messages.RunConfigExecutable, Mono: true, Required: true, Browse: rcBrowseFile},
			{Key: "arguments", TestID: "run-config.generic-args", Label: locales.Messages.RunProgramArguments, Placeholder: locales.Messages.RunConfigFieldArgsPlaceholder, Mono: true},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["program"] == "" {
				p["program"] = c.Executable
			}
			if p["arguments"] == "" {
				p["arguments"] = c.ArgumentsText
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.Executable = strings.TrimSpace(p["program"])
			c.ArgumentsText = p["arguments"]
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			return strings.TrimSpace(p["program"] + " " + p["arguments"])
		},
	})

	// 29-31. Ruby / Rake / RSpec
	add(&runConfigTypeSpec{
		ID:                  "ruby-script",
		DefaultDebugAdapter: "rdbg",
		Fields: []runConfigFieldSpec{
			{Key: "script", Label: locales.Messages.RunConfigFieldRubyScript, Mono: true, Required: true, Browse: rcBrowseFile},
			{Key: "scriptArgs", Label: locales.Messages.RunConfigFieldScriptArgs, Mono: true},
			{Key: "rubyArgs", Label: locales.Messages.RunConfigFieldRubyArgs, Mono: true},
			{Key: "bundler", Label: locales.Messages.RunConfigFieldBundler, Control: rcFieldCheckbox},
			{Key: "command", Label: locales.Messages.RunConfigFieldLauncher, Mono: true},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["script"] == "" {
				if args, err := parseRunArguments(c.ArgumentsText); err == nil && len(args) > 0 {
					i := 0
					if len(args) >= 2 && args[0] == "exec" && args[1] == "ruby" {
						p["bundler"] = "true"
						i = 2
					}
					var rubyArgs []string
					for i < len(args) && strings.HasPrefix(args[i], "-") {
						rubyArgs = append(rubyArgs, args[i])
						i++
					}
					if i < len(args) {
						p["script"] = args[i]
						if len(rubyArgs) > 0 && p["rubyArgs"] == "" {
							p["rubyArgs"] = formatRunArguments(rubyArgs)
						}
						if i+1 < len(args) && p["scriptArgs"] == "" {
							p["scriptArgs"] = formatRunArguments(args[i+1:])
						}
					}
				}
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			var args []string
			if rcOn(p, "bundler") {
				c.Executable = firstNonEmpty(strings.TrimSpace(p["command"]), "bundle")
				args = append(args, "exec", "ruby")
			} else {
				c.Executable = firstNonEmpty(strings.TrimSpace(p["command"]), "ruby")
			}
			if ra, err := parseRunArguments(p["rubyArgs"]); err == nil {
				args = append(args, ra...)
			}
			if s := strings.TrimSpace(p["script"]); s != "" {
				args = append(args, s)
			}
			if sa, err := parseRunArguments(p["scriptArgs"]); err == nil {
				args = append(args, sa...)
			}
			c.ArgumentsText = formatRunArguments(args)
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			tmp := c
			runConfigSchemaRegistry["ruby-script"].Apply(&tmp, p)
			return strings.TrimSpace(tmp.Executable + " " + tmp.ArgumentsText)
		},
	})
	add(&runConfigTypeSpec{
		ID:                  "rake",
		DefaultDebugAdapter: "rdbg",
		DefaultParams:       func() map[string]string { return map[string]string{"bundler": "true"} },
		Fields: []runConfigFieldSpec{
			{Key: "task", Label: locales.Messages.RunConfigFieldCeleryTask, Mono: true},
			{Key: "options", Label: locales.Messages.RunConfigFieldRakeOptions, Mono: true},
			{Key: "bundler", Label: locales.Messages.RunConfigFieldBundler, Control: rcFieldCheckbox},
			{Key: "command", Label: locales.Messages.RunConfigFieldLauncher, Mono: true},
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			var args []string
			if rcOn(p, "bundler") {
				c.Executable = firstNonEmpty(strings.TrimSpace(p["command"]), "bundle")
				args = append(args, "exec", "rake")
			} else {
				c.Executable = firstNonEmpty(strings.TrimSpace(p["command"]), "rake")
			}
			if o, err := parseRunArguments(p["options"]); err == nil {
				args = append(args, o...)
			}
			if t, err := parseRunArguments(p["task"]); err == nil {
				args = append(args, t...)
			}
			c.ArgumentsText = formatRunArguments(args)
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			tmp := c
			runConfigSchemaRegistry["rake"].Apply(&tmp, p)
			return strings.TrimSpace(tmp.Executable + " " + tmp.ArgumentsText)
		},
	})
	add(&runConfigTypeSpec{
		ID:                  "rspec",
		DefaultDebugAdapter: "rdbg",
		DefaultParams:       func() map[string]string { return map[string]string{"bundler": "true"} },
		Fields: []runConfigFieldSpec{
			{Key: "target", Label: locales.Messages.RunConfigFieldTarget, Mono: true},
			{Key: "options", Label: locales.Messages.RunConfigFieldRSpecOptions, Mono: true},
			{Key: "bundler", Label: locales.Messages.RunConfigFieldBundler, Control: rcFieldCheckbox},
			{Key: "command", Label: locales.Messages.RunConfigFieldLauncher, Mono: true},
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.IsTest = true
			var args []string
			if rcOn(p, "bundler") {
				c.Executable = firstNonEmpty(strings.TrimSpace(p["command"]), "bundle")
				args = append(args, "exec", "rspec")
			} else {
				c.Executable = firstNonEmpty(strings.TrimSpace(p["command"]), "rspec")
			}
			if o, err := parseRunArguments(p["options"]); err == nil {
				args = append(args, o...)
			}
			if t, err := parseRunArguments(p["target"]); err == nil {
				args = append(args, t...)
			}
			c.ArgumentsText = formatRunArguments(args)
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			tmp := c
			runConfigSchemaRegistry["rspec"].Apply(&tmp, p)
			return strings.TrimSpace(tmp.Executable + " " + tmp.ArgumentsText)
		},
	})

	// 32-33. PHPUnit & PHP Remote Debug (Xdebug)
	add(&runConfigTypeSpec{
		ID:                  "phpunit",
		DefaultDebugAdapter: "php-debug",
		DefaultParams:       func() map[string]string { return map[string]string{"command": "vendor/bin/phpunit"} },
		Fields: []runConfigFieldSpec{
			{Key: "command", Label: locales.Messages.RunConfigFieldCommand, Mono: true, Required: true},
			{Key: "target", Label: locales.Messages.RunConfigFieldTarget, Mono: true},
			{Key: "configuration", Label: locales.Messages.RunConfigFieldConfigFile, Mono: true},
			{Key: "filter", Label: locales.Messages.RunConfigFieldTestFilter, Mono: true},
			{Key: "options", Label: locales.Messages.RunConfigFieldPHPUnitOptions, Mono: true},
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.IsTest = true
			c.Executable = firstNonEmpty(strings.TrimSpace(p["command"]), "vendor/bin/phpunit")
			var args []string
			if cfg := strings.TrimSpace(p["configuration"]); cfg != "" {
				args = append(args, "--configuration", cfg)
			}
			if flt := strings.TrimSpace(p["filter"]); flt != "" {
				args = append(args, "--filter", flt)
			}
			if o, err := parseRunArguments(p["options"]); err == nil {
				args = append(args, o...)
			}
			if t, err := parseRunArguments(p["target"]); err == nil {
				args = append(args, t...)
			}
			c.ArgumentsText = formatRunArguments(args)
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			tmp := c
			runConfigSchemaRegistry["phpunit"].Apply(&tmp, p)
			return strings.TrimSpace(tmp.Executable + " " + tmp.ArgumentsText)
		},
	})
	add(&runConfigTypeSpec{
		ID:                  "php-remote",
		DebugOnly:           true,
		DefaultDebugAdapter: "php-debug",
		DefaultParams:       func() map[string]string { return map[string]string{"port": "9003"} },
		Fields: []runConfigFieldSpec{
			{Key: "port", TestID: "run-config.php-remote.port", Label: locales.Messages.RunConfigRemotePort, Mono: true, Required: true, Validate: func(v string, _ map[string]string) bool { return validDebugPort(v) }},
			{Key: "hint", Label: locales.Messages.RunConfigFieldStartRemoteWith, Control: rcFieldOutput, Mono: true, OutputValue: rcXdebugCmd},
			{Key: "localRoot", TestID: "run-config.php-remote.localRoot", Label: locales.Messages.RunConfigLocalRoot, Placeholder: locales.Messages.SettingsTerminalProjectRoot, Mono: true},
			{Key: "remoteRoot", TestID: "run-config.php-remote.remoteRoot", Label: locales.Messages.RunConfigRemoteRoot, Mono: true},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			p["port"] = firstNonEmpty(p["port"], c.RemotePort, "9003")
			if p["localRoot"] == "" {
				p["localRoot"] = c.LocalRoot
			}
			if p["remoteRoot"] == "" {
				p["remoteRoot"] = c.RemoteRoot
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			if c.RemoteHost == "" {
				c.RemoteHost = "127.0.0.1"
			}
			c.RemotePort = strings.TrimSpace(p["port"])
			c.LocalRoot = strings.TrimSpace(p["localRoot"])
			c.RemoteRoot = strings.TrimSpace(p["remoteRoot"])
		},
	})

	// 34-35. .NET Project & dotnet test (+ dotnet-watch, dotnet-publish)
	add(&runConfigTypeSpec{
		ID:                  "dotnet-project",
		DefaultDebugAdapter: "netcoredbg",
		Fields: []runConfigFieldSpec{
			{Key: "project", Label: locales.Messages.RunConfigFieldDotnetProject, Mono: true, Required: true, Browse: rcBrowseFile},
			{Key: "framework", Label: locales.Messages.RunConfigFieldTargetFramework, Mono: true},
			{Key: "launchProfile", Label: locales.Messages.RunConfigFieldLaunchProfile, Mono: true},
			{Key: "programArgs", Label: locales.Messages.RunProgramArguments, Mono: true},
			{Key: "watch", Label: locales.Messages.RunConfigFieldDotnetWatch, Control: rcFieldCheckbox},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["project"] == "" {
				if args, err := parseRunArguments(c.ArgumentsText); err == nil && len(args) > 0 {
					for i := 0; i < len(args); i++ {
						if args[i] == "--project" && i+1 < len(args) {
							p["project"] = args[i+1]
							break
						}
						if rest, ok := strings.CutPrefix(args[i], "--project="); ok {
							p["project"] = rest
							break
						}
					}
					if p["project"] == "" {
						for _, arg := range args {
							if arg == "run" || arg == "watch" || arg == "--" || strings.HasPrefix(arg, "-") {
								continue
							}
							p["project"] = arg
							break
						}
					}
				}
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.Executable = "dotnet"
			var args []string
			if rcOn(p, "watch") {
				args = append(args, "watch", "--non-interactive")
			}
			args = append(args, "run", "--project", strings.TrimSpace(p["project"]))
			if fw := strings.TrimSpace(p["framework"]); fw != "" {
				args = append(args, "--framework", fw)
			}
			if lp := strings.TrimSpace(p["launchProfile"]); lp != "" {
				args = append(args, "--launch-profile", lp)
			} else {
				args = append(args, "--no-launch-profile")
			}
			if pa, err := parseRunArguments(p["programArgs"]); err == nil && len(pa) > 0 {
				args = append(args, "--")
				args = append(args, pa...)
			}
			c.ArgumentsText = formatRunArguments(args)
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			tmp := c
			runConfigSchemaRegistry["dotnet-project"].Apply(&tmp, p)
			return strings.TrimSpace(tmp.Executable + " " + tmp.ArgumentsText)
		},
	})
	add(&runConfigTypeSpec{
		ID:                  "dotnet-test",
		DefaultDebugAdapter: "netcoredbg",
		Fields: []runConfigFieldSpec{
			{Key: "project", Label: locales.Messages.RunConfigFieldDotnetProject, Mono: true, Required: true, Browse: rcBrowseFile},
			{Key: "framework", Label: locales.Messages.RunConfigFieldTargetFramework, Mono: true},
			{Key: "programArgs", Label: locales.Messages.RunConfigFieldTestArgs, Mono: true},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["project"] == "" {
				if args, err := parseRunArguments(c.ArgumentsText); err == nil && len(args) > 0 {
					for _, arg := range args {
						if arg == "test" || arg == "--" || strings.HasPrefix(arg, "-") {
							continue
						}
						p["project"] = arg
						break
					}
				}
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.IsTest = true
			c.Executable = "dotnet"
			args := []string{"test"}
			if proj := strings.TrimSpace(p["project"]); proj != "" {
				args = append(args, proj)
			}
			if fw := strings.TrimSpace(p["framework"]); fw != "" {
				args = append(args, "--framework", fw)
			}
			if pa, err := parseRunArguments(p["programArgs"]); err == nil {
				args = append(args, pa...)
			}
			c.ArgumentsText = formatRunArguments(args)
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			tmp := c
			runConfigSchemaRegistry["dotnet-test"].Apply(&tmp, p)
			return strings.TrimSpace(tmp.Executable + " " + tmp.ArgumentsText)
		},
	})

	// 36. Flutter
	add(&runConfigTypeSpec{
		ID:                  "flutter",
		DefaultDebugAdapter: "dart",
		DefaultParams:       func() map[string]string { return map[string]string{"entry": "lib/main.dart"} },
		Fields: []runConfigFieldSpec{
			{Key: "entry", Label: locales.Messages.RunConfigFieldDartEntrypoint, Mono: true, Browse: rcBrowseFile},
			{Key: "device", Label: locales.Messages.RunConfigFieldDevice, Mono: true},
			{
				Key: "mode", Label: locales.Messages.RunConfigFieldBuildMode, Control: rcFieldSelect,
				Options: func(tr locales.Messages) []rcSelectOpt {
					return []rcSelectOpt{
						{Value: "", Label: tr.RunConfigBuildModeDebug()},
						{Value: "profile", Label: tr.RunConfigBuildModeProfile()},
						{Value: "release", Label: tr.RunConfigBuildModeRelease()},
					}
				},
			},
			{Key: "flavor", Label: locales.Messages.RunConfigFieldBuildFlavor, Mono: true},
			{Key: "arguments", Label: locales.Messages.RunConfigFieldFlutterRunArgs, Mono: true},
			{Key: "attachArgs", Label: locales.Messages.RunConfigFieldFlutterAttachArgs, Mono: true},
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.Executable = "flutter"
			args := []string{"run", "-t", firstNonEmpty(strings.TrimSpace(p["entry"]), "lib/main.dart")}
			if d := strings.TrimSpace(p["device"]); d != "" {
				args = append(args, "-d", d)
			}
			if p["mode"] == "profile" || p["mode"] == "release" {
				args = append(args, "--"+p["mode"])
			}
			if fl := strings.TrimSpace(p["flavor"]); fl != "" {
				args = append(args, "--flavor="+fl)
			}
			if a, err := parseRunArguments(p["arguments"]); err == nil {
				args = append(args, a...)
			}
			c.ArgumentsText = formatRunArguments(args)
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			tmp := c
			runConfigSchemaRegistry["flutter"].Apply(&tmp, p)
			return strings.TrimSpace(tmp.Executable + " " + tmp.ArgumentsText)
		},
	})

	// 37. Xcode App (xcode-build)
	add(&runConfigTypeSpec{
		ID:                  "xcode-build",
		DefaultDebugAdapter: "lldb-dap",
		Fields: []runConfigFieldSpec{
			{Key: "container", Label: locales.Messages.RunConfigFieldXcodeContainer, Mono: true, Required: true, Browse: rcBrowseDir},
			{Key: "scheme", Label: locales.Messages.RunConfigFieldXcodeScheme, Required: true},
			{Key: "configuration", Label: locales.Messages.RunConfigFieldBuildConfig},
			{Key: "simulator", Label: locales.Messages.RunConfigFieldSimulator, Mono: true},
			{Key: "arguments", Label: locales.Messages.RunConfigFieldLaunchArgs, Mono: true},
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.Executable = "xcodebuild"
			container := strings.TrimSpace(p["container"])
			flag := "-project"
			if strings.HasSuffix(container, ".xcworkspace") {
				flag = "-workspace"
			}
			args := []string{}
			if container != "" {
				args = append(args, flag, container)
			}
			if s := strings.TrimSpace(p["scheme"]); s != "" {
				args = append(args, "-scheme", s)
			}
			if cfg := strings.TrimSpace(p["configuration"]); cfg != "" {
				args = append(args, "-configuration", cfg)
			}
			if a, err := parseRunArguments(p["arguments"]); err == nil {
				args = append(args, a...)
			}
			c.ArgumentsText = formatRunArguments(args)
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			tmp := c
			runConfigSchemaRegistry["xcode-build"].Apply(&tmp, p)
			return strings.TrimSpace(tmp.Executable + " " + tmp.ArgumentsText)
		},
	})

	// 38-39. Godot & Attach to Godot
	add(&runConfigTypeSpec{
		ID:                   "godot",
		OwnsWorkingDirectory: true,
		DefaultDebugAdapter:  "godot",
		Fields: []runConfigFieldSpec{
			{Key: "projectDir", Label: locales.Messages.RunConfigFieldProjectDir, Placeholder: locales.Messages.SettingsTerminalProjectRoot, Mono: true, Browse: rcBrowseDir},
			{Key: "scene", Label: locales.Messages.RunConfigFieldScene, Mono: true},
			{Key: "arguments", Label: locales.Messages.RunConfigFieldArguments, Mono: true},
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.Executable = "godot"
			args := []string{"--path", "."}
			if sc := strings.TrimSpace(p["scene"]); sc != "" {
				args = append(args, sc)
			}
			if a, err := parseRunArguments(p["arguments"]); err == nil {
				args = append(args, a...)
			}
			c.ArgumentsText = formatRunArguments(args)
			c.WorkingDirectory = firstNonEmpty(strings.TrimSpace(p["projectDir"]), ".")
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			tmp := c
			runConfigSchemaRegistry["godot"].Apply(&tmp, p)
			return strings.TrimSpace(tmp.Executable + " " + tmp.ArgumentsText)
		},
	})
	add(&runConfigTypeSpec{
		ID:                  "godot-attach",
		DebugOnly:           true,
		DefaultDebugAdapter: "godot",
		DefaultParams:       func() map[string]string { return map[string]string{"host": "localhost", "port": "6006"} },
		Fields: []runConfigFieldSpec{
			{Key: "host", Label: locales.Messages.RunConfigRemoteHost, Mono: true, Required: true},
			{Key: "port", Label: locales.Messages.RunConfigRemotePort, Mono: true, Required: true, Validate: func(v string, _ map[string]string) bool { return validDebugPort(v) }},
			{Key: "hint", Label: locales.Messages.RunConfigFieldBeforeAttaching, Control: rcFieldOutput, OutputValue: func(map[string]string) string {
				return "Open the project in the Godot editor and run a scene (F5 / F6)"
			}},
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.RemoteHost = strings.TrimSpace(p["host"])
			c.RemotePort = strings.TrimSpace(p["port"])
		},
	})

	// 40. Unreal Engine
	add(&runConfigTypeSpec{
		ID:                  "unreal-editor",
		DefaultDebugAdapter: "lldb-dap",
		Fields: []runConfigFieldSpec{
			{Key: "project", Label: locales.Messages.RunConfigFieldProject, Mono: true, Required: true, Browse: rcBrowseFile},
			{Key: "arguments", Label: locales.Messages.RunConfigFieldArguments, Mono: true},
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.Executable = "UnrealEditor"
			var args []string
			if pr := strings.TrimSpace(p["project"]); pr != "" {
				args = append(args, pr)
			}
			if a, err := parseRunArguments(p["arguments"]); err == nil {
				args = append(args, a...)
			}
			c.ArgumentsText = formatRunArguments(args)
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			tmp := c
			runConfigSchemaRegistry["unreal-editor"].Apply(&tmp, p)
			return strings.TrimSpace(tmp.Executable + " " + tmp.ArgumentsText)
		},
	})

	// 41-43. Docker: Dockerfile, Docker Image, Docker Compose
	dockerConnField := runConfigFieldSpec{
		Key: "connection", Label: locales.Messages.RunConfigFieldServer, Control: rcFieldSelect,
		Options: func(_ locales.Messages) []rcSelectOpt { return []rcSelectOpt{{Value: "default", Label: "Docker"}} },
	}
	runImgVis := func(p map[string]string) bool { return rcOn(p, "runImage") }
	dockerfileFields := []runConfigFieldSpec{
		dockerConnField,
		{Key: "dockerfile", Label: locales.Messages.RunConfigFieldDockerfile, Mono: true, Required: true, Browse: rcBrowseFile},
		{Key: "context", Label: locales.Messages.RunConfigFieldContextFolder, Mono: true, Browse: rcBrowseDir},
		{Key: "tag", Label: locales.Messages.RunConfigFieldImageTag, Mono: true},
		{Key: "target", Label: locales.Messages.RunConfigFieldBuildStage, Mono: true},
		{Key: "buildArgs", Label: locales.Messages.RunConfigFieldBuildArgs, Mono: true},
		{Key: "buildOptions", Label: locales.Messages.RunConfigFieldBuildOptions, Mono: true},
		{Key: "runImage", Label: locales.Messages.RunConfigFieldRunBuiltImage, Control: rcFieldCheckbox},
	}
	dockerfileFields = append(dockerfileFields, rcDockerContainerFields(runImgVis)...)
	dockerfileFields = append(dockerfileFields, runConfigFieldSpec{Key: "command", Label: locales.Messages.RunConfigFieldCommand, Mono: true, Visible: runImgVis})
	add(&runConfigTypeSpec{
		ID:                   "docker-dockerfile",
		OwnsWorkingDirectory: true,
		DefaultParams:        func() map[string]string { return map[string]string{"connection": "default", "dockerfile": "Dockerfile", "runImage": "true", "detach": "true"} },
		Fields:               dockerfileFields,
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.Executable = "docker"
			file := firstNonEmpty(strings.TrimSpace(p["dockerfile"]), "Dockerfile")
			ctxDir := strings.TrimSpace(p["context"])
			if ctxDir == "" {
				ctxDir = filepath.Dir(file)
			}
			args := []string{"build", "-f", file}
			if tag := strings.TrimSpace(p["tag"]); tag != "" {
				args = append(args, "-t", tag)
			}
			if st := strings.TrimSpace(p["target"]); st != "" {
				args = append(args, "--target", st)
			}
			for _, ba := range rcSplitCSVOrSpace(p["buildArgs"], false) {
				args = append(args, "--build-arg", ba)
			}
			if bo, err := parseRunArguments(p["buildOptions"]); err == nil {
				args = append(args, bo...)
			}
			args = append(args, ctxDir)
			c.ArgumentsText = formatRunArguments(args)
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			tmp := c
			runConfigSchemaRegistry["docker-dockerfile"].Apply(&tmp, p)
			return strings.TrimSpace(tmp.Executable + " " + tmp.ArgumentsText)
		},
	})

	dockerImgFields := []runConfigFieldSpec{
		dockerConnField,
		{Key: "image", Label: locales.Messages.RunConfigFieldImageID, Mono: true, Required: true},
		{Key: "pull", Label: locales.Messages.RunConfigFieldPullBeforeRun, Control: rcFieldCheckbox},
	}
	dockerImgFields = append(dockerImgFields, rcDockerContainerFields(nil)...)
	dockerImgFields = append(dockerImgFields, runConfigFieldSpec{Key: "command", Label: locales.Messages.RunConfigFieldCommand, Mono: true})
	add(&runConfigTypeSpec{
		ID:                   "docker-image",
		OwnsWorkingDirectory: true,
		DefaultParams:        func() map[string]string { return map[string]string{"connection": "default", "detach": "true"} },
		Fields:               dockerImgFields,
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.Executable = "docker"
			args := []string{"run"}
			if rcOn(p, "detach") {
				args = append(args, "-d")
			}
			if name := strings.TrimSpace(p["containerName"]); name != "" {
				args = append(args, "--name", name)
			}
			if rcOn(p, "pull") {
				args = append(args, "--pull", "always")
			}
			for _, port := range rcSplitCSVOrSpace(p["ports"], true) {
				args = append(args, "-p", port)
			}
			for _, vol := range rcSplitCSVOrSpace(p["volumes"], false) {
				args = append(args, "-v", vol)
			}
			for _, ev := range rcSplitCSVOrSpace(p["containerEnv"], false) {
				args = append(args, "-e", ev)
			}
			if ro, err := parseRunArguments(p["runOptions"]); err == nil {
				args = append(args, ro...)
			}
			if img := strings.TrimSpace(p["image"]); img != "" {
				args = append(args, img)
			}
			if cmd, err := parseRunArguments(p["command"]); err == nil {
				args = append(args, cmd...)
			}
			c.ArgumentsText = formatRunArguments(args)
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			tmp := c
			runConfigSchemaRegistry["docker-image"].Apply(&tmp, p)
			return strings.TrimSpace(tmp.Executable + " " + tmp.ArgumentsText)
		},
	})

	add(&runConfigTypeSpec{
		ID:                   "docker-compose",
		OwnsWorkingDirectory: true,
		DefaultParams:        func() map[string]string { return map[string]string{"connection": "default", "files": "docker-compose.yml"} },
		Fields: []runConfigFieldSpec{
			dockerConnField,
			{Key: "files", Label: locales.Messages.RunConfigFieldComposeFiles, Mono: true, Required: true},
			{Key: "services", Label: locales.Messages.RunConfigFieldServices, Mono: true},
			{Key: "project", Label: locales.Messages.RunConfigFieldProjectName, Mono: true},
			{Key: "detach", Label: locales.Messages.RunConfigFieldDetach, Control: rcFieldCheckbox},
			{Key: "build", Label: locales.Messages.RunConfigFieldComposeBuild, Control: rcFieldCheckbox},
			{Key: "upOptions", Label: locales.Messages.RunConfigFieldUpOptions, Mono: true},
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.Executable = "docker"
			args := []string{"compose"}
			for _, f := range rcSplitCSVOrSpace(p["files"], false) {
				args = append(args, "-f", f)
			}
			if proj := strings.TrimSpace(p["project"]); proj != "" {
				args = append(args, "-p", proj)
			}
			args = append(args, "up")
			if rcOn(p, "detach") {
				args = append(args, "-d")
			}
			if rcOn(p, "build") {
				args = append(args, "--build")
			}
			if uo, err := parseRunArguments(p["upOptions"]); err == nil {
				args = append(args, uo...)
			}
			args = append(args, rcSplitCSVOrSpace(p["services"], true)...)
			c.ArgumentsText = formatRunArguments(args)
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			tmp := c
			runConfigSchemaRegistry["docker-compose"].Apply(&tmp, p)
			return strings.TrimSpace(tmp.Executable + " " + tmp.ArgumentsText)
		},
	})

	// Additional NativeIDEA native-language types: clean typed schemas inside the same unified ConfigForm!
	addSimpleTool := func(id, bin, defaultCmd, adapter string, isTest bool) {
		add(&runConfigTypeSpec{
			ID:                  id,
			DefaultDebugAdapter: adapter,
			DefaultParams:       func() map[string]string { return map[string]string{"command": defaultCmd} },
			Fields: []runConfigFieldSpec{
				{Key: "command", Label: locales.Messages.RunConfigFieldCommand, Mono: true, Required: true},
				{Key: "arguments", Label: locales.Messages.RunConfigFieldArguments, Placeholder: locales.Messages.RunConfigFieldArgsPlaceholder, Mono: true},
			},
			Hydrate: func(c goRunConfig) map[string]string {
				p := maps.Clone(c.Params)
				if p == nil {
					p = map[string]string{}
				}
				if p["command"] == "" {
					if strings.TrimSpace(c.ArgumentsText) != "" {
						p["command"] = strings.TrimSpace(c.ArgumentsText)
					} else {
						p["command"] = defaultCmd
					}
				}
				return p
			},
			Apply: func(c *goRunConfig, p map[string]string) {
				c.Params = maps.Clone(p)
				if isTest {
					c.IsTest = true
				}
				if strings.TrimSpace(c.Executable) == "" {
					c.Executable = bin
				}
				var args []string
				if cmd, err := parseRunArguments(p["command"]); err == nil {
					args = append(args, cmd...)
				}
				if a, err := parseRunArguments(p["arguments"]); err == nil {
					args = append(args, a...)
				}
				c.ArgumentsText = formatRunArguments(args)
			},
			CommandPreview: func(c goRunConfig, p map[string]string) string {
				exe := firstNonEmpty(strings.TrimSpace(c.Executable), bin)
				return strings.TrimSpace(exe + " " + p["command"] + " " + p["arguments"])
			},
		})
	}
	addSimpleTool("cargo-run", "cargo", "run", "codelldb", false)
	addSimpleTool("cargo-test", "cargo", "test", "codelldb", true)
	addSimpleTool("zig-run", "zig", "build run", "codelldb", false)
	addSimpleTool("zig-test", "zig", "build test", "codelldb", true)
	addSimpleTool("swift-run", "swift", "run", "lldb-dap", false)
	addSimpleTool("swift-test", "swift", "test", "lldb-dap", true)
	addSimpleTool("dart-run", "dart", "run", "dart", false)
	addSimpleTool("dart-test", "dart", "test", "dart", true)
	addSimpleTool("odin-run", "odin", "run .", "codelldb", false)
	addSimpleTool("odin-test", "odin", "test .", "codelldb", true)
	addSimpleTool("ctest", "ctest", "--output-on-failure", "lldb-dap", true)
	addSimpleTool("symfony-server", "symfony", "server:start", "php-debug", false)
	addSimpleTool("dotnet-watch", "dotnet", "watch run", "netcoredbg", false)
	addSimpleTool("dotnet-publish", "dotnet", "publish", "", false)
	addSimpleTool("unreal-build", "UnrealBuildTool", "", "lldb-dap", false)
	add(rcBuildToolSpec("kotlin", "gradlew", "gradlew.bat", "gradle", true, false))
	add(rcBuildToolSpec("kotlin-test", "gradlew", "gradlew.bat", "gradle", true, false))

	add(&runConfigTypeSpec{
		ID:                  "cmake-app",
		DefaultDebugAdapter: "lldb-dap",
		Fields: []runConfigFieldSpec{
			{Key: "executable", TestID: "run-config.executable", Label: locales.Messages.RunConfigExecutable, Mono: true, Required: true, Browse: rcBrowseFile},
			{Key: "arguments", TestID: "run-config.generic-args", Label: locales.Messages.RunProgramArguments, Mono: true},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["executable"] == "" {
				p["executable"] = c.Executable
			}
			if p["arguments"] == "" {
				p["arguments"] = c.ArgumentsText
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.Executable = strings.TrimSpace(p["executable"])
			c.ArgumentsText = strings.TrimSpace(p["arguments"])
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			return strings.TrimSpace(p["executable"] + " " + p["arguments"])
		},
	})

	add(&runConfigTypeSpec{
		ID:                  "php-script",
		DefaultDebugAdapter: "php-debug",
		Fields: []runConfigFieldSpec{
			{Key: "script", Label: locales.Messages.RunConfigFieldScriptPath, Mono: true, Required: true, Browse: rcBrowseFile},
			{Key: "arguments", Label: locales.Messages.RunConfigFieldScriptArgs, Mono: true},
		},
		Hydrate: func(c goRunConfig) map[string]string {
			p := maps.Clone(c.Params)
			if p == nil {
				p = map[string]string{}
			}
			if p["script"] == "" {
				if args, err := parseRunArguments(c.ArgumentsText); err == nil && len(args) > 0 {
					p["script"] = args[0]
					p["arguments"] = formatRunArguments(args[1:])
				}
			}
			return p
		},
		Apply: func(c *goRunConfig, p map[string]string) {
			c.Params = maps.Clone(p)
			c.Executable = "php"
			var args []string
			if s := strings.TrimSpace(p["script"]); s != "" {
				args = append(args, s)
			}
			if a, err := parseRunArguments(p["arguments"]); err == nil {
				args = append(args, a...)
			}
			c.ArgumentsText = formatRunArguments(args)
		},
		CommandPreview: func(c goRunConfig, p map[string]string) string {
			tmp := c
			runConfigSchemaRegistry["php-script"].Apply(&tmp, p)
			return strings.TrimSpace(tmp.Executable + " " + tmp.ArgumentsText)
		},
	})

	for _, jsTestID := range []string{"jest", "vitest", "jasmine"} {
		id := jsTestID
		add(&runConfigTypeSpec{
			ID:                  id,
			DefaultDebugAdapter: "js-debug",
			FormTestID:          "run-config.js-test.form",
			Fields: []runConfigFieldSpec{
				{Key: "target", TestID: "run-config.js-test.target", Label: locales.Messages.RunConfigJSTestTarget, Placeholder: locales.Messages.RunConfigJSTestTargetPlaceholder, Mono: true},
				{Key: "pattern", TestID: "run-config.js-test.pattern", Label: locales.Messages.RunConfigJSTestPattern, Placeholder: locales.Messages.RunConfigJSTestPatternPlaceholder, Mono: true},
				{Key: "watch", TestID: "run-config.js-test.watch", Label: locales.Messages.RunConfigJSTestWatchMode, Control: rcFieldCheckbox, Visible: func(map[string]string) bool { return id == "jest" || id == "vitest" }},
				{Key: "arguments", TestID: "run-config.js-test.args", Label: locales.Messages.RunProgramArguments, Mono: true},
			},
			Hydrate: func(c goRunConfig) map[string]string {
				p := maps.Clone(c.Params)
				if p == nil {
					p = map[string]string{}
				}
				if p["target"] == "" {
					p["target"] = c.JSTestTarget
				}
				if p["pattern"] == "" {
					p["pattern"] = c.JSTestPattern
				}
				if _, ok := p["watch"]; !ok && c.WatchMode {
					p["watch"] = "true"
				}
				if p["arguments"] == "" {
					p["arguments"] = c.ArgumentsText
				}
				return p
			},
			Apply: func(c *goRunConfig, p map[string]string) {
				c.Params = maps.Clone(p)
				c.IsTest = true
				c.Executable = id
				c.JSTestTarget = strings.TrimSpace(p["target"])
				c.JSTestPattern = strings.TrimSpace(p["pattern"])
				c.WatchMode = rcOn(p, "watch")
				c.ArgumentsText = strings.TrimSpace(p["arguments"])
			},
			CommandPreview: func(c goRunConfig, p map[string]string) string {
				parts := []string{"npx", id}
				if t := strings.TrimSpace(p["target"]); t != "" {
					parts = append(parts, t)
				}
				if pat := strings.TrimSpace(p["pattern"]); pat != "" {
					parts = append(parts, "-t", pat)
				}
				if rcOn(p, "watch") {
					parts = append(parts, "--watch")
				}
				if a, err := parseRunArguments(p["arguments"]); err == nil {
					parts = append(parts, a...)
				}
				return formatRunArguments(parts)
			},
		})
	}

	return reg
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
