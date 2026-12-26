package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/go-dap"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	dapclient "github.com/nativeidea-dev/nativeidea/internal/dap"
	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/procutil"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) debugAdapterRegistry() *dapclient.Registry {
	if w.dapRegistry == nil {
		w.dapRegistry = dapclient.DefaultRegistry()
	}
	return w.dapRegistry
}

// dapAdapterIDForRunConfig maps multi-language Run/Test configurations routed
// through the unified internal/dap dispatcher to their registered AdapterSpec ID.
func dapAdapterIDForRunConfig(config goRunConfig) (string, bool) {
	switch config.TypeID {
	case "cargo-run", "cargo-test":
		return "rust-codelldb", true
	case "cmake-app", "ctest":
		return "cpp-codelldb", true
	case "zig-run", "zig-test":
		return "zig-codelldb", true
	case "swift-run", "swift-test":
		return "swift-lldb", true
	case "application", "jar-application", "maven", "gradle", "junit", "spring-boot", "remote-jvm", "kotlin", "kotlin-test":
		return "java-debug", true
	case "dotnet-project", "dotnet-test":
		return "netcoredbg", true
	case "php-script", "phpunit", "php-remote":
		return "php-debug", true
	case "ruby-script", "rspec", "rake":
		return "rdbg", true
	case "dart-run", "dart-test", "flutter":
		return "dart-debug", true
	default:
		return "", false
	}
}

func isUnifiedDAPRunConfig(config goRunConfig) bool {
	_, ok := dapAdapterIDForRunConfig(config)
	return ok
}

func isDebuggableRunConfig(config goRunConfig) bool {
	if config.NoDebug {
		return false
	}
	if config.TypeID == "" {
		return config.Task.Kind != workspace.GoBuild
	}
	if config.TypeID == "go-remote" || isJSDebugRunConfig(config) || isPythonConfig(config) || isUnifiedDAPRunConfig(config) {
		return true
	}
	return false
}

// unifiedDAPPlan captures all UI/preference state on the NSGo engine goroutine
// before starting any debug adapter process or I/O.
type unifiedDAPPlan struct {
	spec               dapclient.AdapterSpec
	opts               dapclient.LaunchOptions
	adapterBinary      string
	adapterArgs        []string
	adapterEnv         []string
	missingAdapter     *dapclient.MissingAdapterError
	javaBuildBeforeRun bool
	javaIncludeTests   bool
	javaModuleDir      string
	javaMainClass      string
	javaJDKHome        string
	javaMavenSettings  workspace.MavenExecutionSettings
	javaOutputEncoding string
	err                error
}

func (w *workbench) resolveDAPAdapterBinary(root string, spec dapclient.AdapterSpec, config goRunConfig) (binary string, extraArgs []string, missing *dapclient.MissingAdapterError) {
	mgr := w.toolchainManager()
	toolsDir := mgr.ToolsDir()

	resolveManagedOrIsolatedTool := func(toolID, explicitPath string) (string, bool) {
		explicitPath = strings.TrimSpace(explicitPath)
		if explicitPath != "" && toolchain.IsThirdPartyIDEToolPath(explicitPath, toolsDir) {
			explicitPath = ""
		}
		if toolSpec, ok := toolchain.LookupSpec(toolID); ok {
			globalCustom, projectCustom := w.debuggerAdapterCustomPaths(root, toolID)
			if explicitPath != "" {
				projectCustom = explicitPath
			}
			if res := mgr.Resolve(toolSpec, toolchain.ResolveOptions{
				GlobalCustomPath:  globalCustom,
				ProjectCustomPath: projectCustom,
				ProjectRoot:       root,
			}); res.Found {
				return res.Path, true
			}
		}
		return "", false
	}

	// 1. Check language-specific SDK/toolchain settings before falling back to toolchain.Manager.
	switch spec.ID {
	case "dart-debug":
		dartPrefs := w.effectiveFlutterDartPreferences(root)
		if config.TypeID == "flutter" {
			if dartPrefs.FlutterSDKPath != "" {
				if cand := findBinaryInToolchainDir(dartPrefs.FlutterSDKPath, "flutter"); cand != "" && !toolchain.IsThirdPartyIDEToolPath(cand, toolsDir) {
					return cand, []string{"debug_adapter"}, nil
				}
			}
			if toolSpec, ok := toolchain.LookupSpec("flutter-debug"); ok {
				if res := mgr.Resolve(toolSpec, toolchain.ResolveOptions{ProjectRoot: root}); res.Found {
					return res.Path, []string{"debug_adapter"}, nil
				}
			}
		} else if dartPrefs.FlutterSDKPath != "" || dartPrefs.DartSDKPath != "" {
			if dartBin := workspace.ResolveDartExecutable(root, dartPrefs.FlutterSDKPath, dartPrefs.DartSDKPath); dartBin != "" && !toolchain.IsThirdPartyIDEToolPath(dartBin, toolsDir) {
				return dartBin, []string{"debug_adapter"}, nil
			}
		}
	case "cpp-codelldb":
		cppPrefs := w.effectiveCppSettings(root)
		dbgPrefs := w.effectiveDebuggerGeneralPreferences(root)
		if dbgPrefs.GDBExecutable != "" {
			cppPrefs.GDBPath = dbgPrefs.GDBExecutable
		}
		if dbgPrefs.LLDBDAPExecutable != "" {
			cppPrefs.LLDBDAPPath = dbgPrefs.LLDBDAPExecutable
		}
		resolveGDB := func() (string, bool) {
			if cppPrefs.GDBPath != "" {
				if p := workspace.ResolveGDBExecutable(cppPrefs); p != "" && !toolchain.IsThirdPartyIDEToolPath(p, toolsDir) {
					return p, true
				}
			}
			if p, ok := resolveManagedOrIsolatedTool("gdb", ""); ok {
				return p, true
			}
			if p := workspace.ResolveGDBExecutable(workspace.CppSettings{}); p != "" && !toolchain.IsThirdPartyIDEToolPath(p, toolsDir) {
				return p, true
			}
			return "", false
		}
		resolveLLDBDAP := func() (string, bool) {
			if cppPrefs.LLDBDAPPath != "" {
				if p := workspace.ResolveLLDBDAPExecutable(cppPrefs); p != "" && !toolchain.IsThirdPartyIDEToolPath(p, toolsDir) {
					return p, true
				}
			}
			if p, ok := resolveManagedOrIsolatedTool("lldb-dap", ""); ok {
				return p, true
			}
			if p := workspace.ResolveLLDBDAPExecutable(workspace.CppSettings{}); p != "" && !toolchain.IsThirdPartyIDEToolPath(p, toolsDir) {
				return p, true
			}
			return "", false
		}
		switch cppPrefs.PreferredDebugger {
		case "codelldb":
			// Let step 2 resolve codelldb first via toolchain.Manager.
		case "gdb":
			if p, ok := resolveGDB(); ok {
				return p, []string{"--interpreter=dap"}, nil
			}
		case "lldb-dap":
			if p, ok := resolveLLDBDAP(); ok {
				return p, nil, nil
			}
		default:
			if cppPrefs.LLDBDAPPath != "" {
				if p := workspace.ResolveLLDBDAPExecutable(cppPrefs); p != "" && !toolchain.IsThirdPartyIDEToolPath(p, toolsDir) {
					return p, nil, nil
				}
			}
			if cppPrefs.GDBPath != "" {
				if p := workspace.ResolveGDBExecutable(cppPrefs); p != "" && !toolchain.IsThirdPartyIDEToolPath(p, toolsDir) {
					return p, []string{"--interpreter=dap"}, nil
				}
			}
		}
	case "swift-lldb":
		swiftPrefs := w.effectiveSwiftSettings(root)
		if swiftPrefs.ToolchainPath != "" {
			if cand := findBinaryInToolchainDir(swiftPrefs.ToolchainPath, "lldb-dap"); cand != "" && !toolchain.IsThirdPartyIDEToolPath(cand, toolsDir) {
				return cand, slices.Clone(spec.Args), nil
			}
		}
	case "rdbg":
		rubyPrefs := w.effectiveRubyPreferences(root)
		if rubyPrefs.InterpreterPath != "" {
			if cand := findBinaryInToolchainDir(filepath.Dir(rubyPrefs.InterpreterPath), "rdbg"); cand != "" && !toolchain.IsThirdPartyIDEToolPath(cand, toolsDir) {
				return cand, slices.Clone(spec.Args), nil
			}
		}
	}

	// 2. Resolve primary + fallback ToolIDs via internal/toolchain.Manager.
	var checked []string
	for _, toolID := range spec.AllToolIDs() {
		toolSpec, ok := toolchain.LookupSpec(toolID)
		if !ok {
			continue
		}
		checked = append(checked, toolSpec.BinaryName)
		globalCustom, projectCustom := w.debuggerAdapterCustomPaths(root, toolID)
		res := mgr.Resolve(toolSpec, toolchain.ResolveOptions{
			GlobalCustomPath:  globalCustom,
			ProjectCustomPath: projectCustom,
			ProjectRoot:       root,
		})
		if res.Found {
			args := slices.Clone(spec.Args)
			if spec.ID == "dart-debug" && len(args) == 0 {
				args = []string{"debug_adapter"}
			}
			if toolID == "gdb" && len(args) == 0 {
				args = []string{"--interpreter=dap"}
			}
			return res.Path, args, nil
		}
	}
	if len(checked) == 0 && spec.Command != "" {
		checked = []string{spec.Command}
	}
	return "", nil, &dapclient.MissingAdapterError{
		Spec:        spec,
		BinaryNames: checked,
	}
}

func resolveConfigWorkingDir(root, workingDir string) string {
	dir := strings.TrimSpace(workingDir)
	if dir == "" || dir == "." {
		return root
	}
	if filepath.IsAbs(dir) {
		return filepath.Clean(dir)
	}
	if filepath.IsLocal(dir) {
		return filepath.Join(root, dir)
	}
	return root
}

func (w *workbench) prepareUnifiedDAPPlan(tree *projectTree, config goRunConfig) unifiedDAPPlan {
	if tree == nil || tree.root == nil {
		return unifiedDAPPlan{err: errors.New("no project open")}
	}
	if err := tree.root.RequireTrust(); err != nil {
		return unifiedDAPPlan{err: err}
	}
	adapterID, ok := dapAdapterIDForRunConfig(config)
	if !ok {
		return unifiedDAPPlan{err: dapclient.ErrAdapterNotFound}
	}
	spec, ok := w.debugAdapterRegistry().ByID(adapterID)
	if !ok {
		return unifiedDAPPlan{err: dapclient.ErrAdapterNotFound}
	}

	root := tree.root.Path
	cwd := resolveConfigWorkingDir(root, config.WorkingDirectory)
	args, err := parseRunArguments(config.ArgumentsText)
	if err != nil {
		return unifiedDAPPlan{spec: spec, err: err}
	}
	env, err := parseRunEnvironment(config.GenericEnvironment)
	if err != nil {
		return unifiedDAPPlan{spec: spec, err: err}
	}
	stepping := w.effectiveDebuggerSteppingPreferences(root)

	opts := dapclient.LaunchOptions{
		Mode:            "launch",
		Directory:       cwd,
		Arguments:       args,
		Environment:     env,
		JustMyCode:      stepping.SkipLibraryCode,
		SkipLibraryCode: stepping.SkipLibraryCode,
		SkipFiles:       slices.Clone(config.SkipFiles),
		Extra:           make(map[string]any),
	}

	var (
		javaBuildBeforeRun bool
		javaIncludeTests   bool
		javaModuleDir      string
		javaMainClass      string
		javaJDKHome        string
		javaMavenSettings  workspace.MavenExecutionSettings
		javaOutputEncoding string
	)

	switch spec.ID {
	case "rust-codelldb":
		rustPrefs := w.effectiveRustSettings(root)
		opts.ToolchainPath = rustPrefs.ToolchainLocation
		cargoArgs := slices.Clone(args)
		if len(cargoArgs) == 0 {
			if config.TypeID == "cargo-test" {
				cargoArgs = []string{"test", "--no-run"}
			} else {
				cargoArgs = []string{"build"}
			}
		} else if config.TypeID == "cargo-test" && !slices.Contains(cargoArgs, "--no-run") {
			cargoArgs = append(cargoArgs, "--no-run")
		} else if config.TypeID == "cargo-run" && cargoArgs[0] == "run" {
			cargoArgs[0] = "build"
		}
		if prog := strings.TrimSpace(config.Executable); prog != "" && prog != "cargo" {
			opts.Program = resolveProgramPath(cwd, prog)
		} else {
			opts.Extra["cargo"] = map[string]any{
				"args": cargoArgs,
			}
			opts.Program = filepath.Join(cwd, "target", "debug", filepath.Base(root))
		}
		opts.Arguments = nil

	case "cpp-codelldb":
		cppPrefs := w.effectiveCppSettings(root)
		_ = cppPrefs
		prog := strings.TrimSpace(config.Executable)
		if prog == "" || prog == "cmake" || prog == "ctest" {
			// Use first non-flag argument or CMake build dir binary fallback.
			if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
				prog = args[0]
				opts.Arguments = args[1:]
			} else {
				prog = filepath.Join(cwd, "build", filepath.Base(root))
			}
		}
		opts.Program = resolveProgramPath(cwd, prog)

	case "zig-codelldb":
		zigPrefs := w.effectiveZigSettings(root)
		opts.ToolchainPath = zigPrefs.ExecutablePath
		if prog := strings.TrimSpace(config.Executable); prog != "" && prog != "zig" {
			opts.Program = resolveProgramPath(cwd, prog)
		} else {
			opts.Program = filepath.Join(cwd, "zig-out", "bin", filepath.Base(root))
			if config.TypeID == "zig-test" {
				opts.Extra["zigBuildStep"] = "test"
			} else {
				opts.Extra["zigBuildStep"] = "run"
			}
		}

	case "swift-lldb":
		swiftPrefs := w.effectiveSwiftSettings(root)
		opts.ToolchainPath = swiftPrefs.ToolchainPath
		if prog := strings.TrimSpace(config.Executable); prog != "" && prog != "swift" {
			opts.Program = resolveProgramPath(cwd, prog)
		} else {
			targetName := filepath.Base(root)
			if len(args) >= 2 && args[0] == "run" && !strings.HasPrefix(args[1], "-") {
				targetName = args[1]
			}
			binDir := filepath.Join(cwd, ".build", "debug")
			swiftBin := w.resolveSwiftExecutable(root)
			probeCtx, cancelProbe := context.WithTimeout(tree.tools, 3*time.Second)
			if resolvedBinDir, binErr := tree.root.ResolveSwiftBinPath(probeCtx, swiftBin); binErr == nil && resolvedBinDir != "" {
				binDir = resolvedBinDir
			}
			cancelProbe()
			opts.Program = filepath.Join(binDir, targetName)
			if config.TypeID == "swift-test" {
				opts.Extra["swiftTest"] = true
			}
		}

	case "java-debug":
		javaPrefs := w.effectiveJavaPreferences(root)
		gradlePrefs := w.effectiveGradlePreferences(root)
		javaMavenSettings = w.effectiveMavenExecutionSettings(root)
		javaOutputEncoding = w.effectiveConsolePreferences(root).Encoding
		if gradlePrefs.IsolatedProjects {
			opts.Extra["gradleIsolatedProjects"] = true
		}
		opts.ProjectName = filepath.Base(root)
		if config.TypeID == "remote-jvm" {
			opts.Mode = "attach"
			opts.Host = strings.TrimSpace(config.RemoteHost)
			if opts.Host == "" {
				opts.Host = "127.0.0.1"
			}
			port, _ := strconv.Atoi(strings.TrimSpace(config.RemotePort))
			if port <= 0 {
				port = 5005
			}
			opts.Port = port
		} else {
			launch, launchErr := resolveJavaAppLaunch(config)
			if launchErr != nil {
				return unifiedDAPPlan{spec: spec, err: launchErr}
			}
			if resolvedEnv, envErr := resolveRunConfigEnv(root, config); envErr == nil && len(resolvedEnv) > 0 {
				env = resolvedEnv
				opts.Environment = slices.Clone(resolvedEnv)
			}
			javaJDKHome = w.effectiveJavaJDKForRoot(root, firstNonEmpty(launch.JDKHome, javaPrefs.JDKHome, javaMavenSettings.RunnerJRE))
			if javaJDKHome != "" {
				if javaBin := findBinaryInToolchainDir(javaJDKHome, "java"); javaBin != "" {
					opts.RuntimeExecutable = javaBin
				}
			}
			javaModuleDir = firstNonEmpty(launch.ModuleDir, strings.TrimSpace(config.ModuleDir))
			javaBuildBeforeRun = launch.BuildBeforeRun
			javaIncludeTests = launch.IncludeTests

			opts.VMArgs = formatJavaDAPVMArgs(workspace.JavaUTF8VMOptions(launch.VMOptions))
			if launch.MainClass != "" {
				opts.MainClass = launch.MainClass
				opts.Arguments = launch.ProgramArgs
			} else if strings.TrimSpace(config.Executable) != "" &&
				config.Executable != "java" && config.Executable != "mvn" && config.Executable != "gradle" && config.Executable != "kotlinc" {
				opts.MainClass = config.Executable
			} else {
				opts.MainClass = "Main"
			}
			javaMainClass = opts.MainClass

			addCP := func(entry string) {
				if entry != "" && !slices.Contains(opts.Classpath, entry) {
					opts.Classpath = append(opts.Classpath, entry)
				}
			}
			if javaModuleDir != "" && javaModuleDir != "." {
				for _, cpDir := range []string{"target/classes", "build/classes/java/main", "build/classes/kotlin/main"} {
					full := filepath.Join(root, filepath.FromSlash(javaModuleDir), cpDir)
					if info, statErr := os.Stat(full); statErr == nil && info.IsDir() {
						addCP(full)
					}
				}
			}
			for _, cpDir := range []string{"build/classes/java/main", "build/classes/kotlin/main", "target/classes", "out"} {
				full := filepath.Join(cwd, cpDir)
				if info, statErr := os.Stat(full); statErr == nil && info.IsDir() {
					addCP(full)
				}
			}
			if gradleModel, gErr := tree.root.InspectGradleProject(); gErr == nil {
				if gradleModel.IsolatedProjects {
					opts.Extra["gradleIsolatedProjects"] = true
				}
				for _, sub := range gradleModel.Subprojects {
					subDir := filepath.Join(root, filepath.FromSlash(sub.Path), "build", "classes", "java", "main")
					if info, statErr := os.Stat(subDir); statErr == nil && info.IsDir() {
						addCP(subDir)
					}
				}
			}
			if len(opts.Classpath) == 0 {
				opts.Classpath = []string{cwd}
			}
		}

	case "netcoredbg":
		dotnetPrefs := w.effectiveDotnetSettings(root)
		buildCfg := string(dotnetPrefs.BuildConfiguration)
		if buildCfg == "" {
			buildCfg = string(workspace.DotnetConfigurationDebug)
		}
		prog := strings.TrimSpace(config.Executable)
		if prog == "" || prog == "dotnet" {
			if len(args) > 0 && strings.HasSuffix(strings.ToLower(args[0]), ".dll") {
				prog = args[0]
				opts.Arguments = args[1:]
			} else {
				prog = filepath.Join(cwd, "bin", buildCfg, filepath.Base(root)+".dll")
			}
		}
		opts.Program = resolveProgramPath(cwd, prog)

	case "php-debug":
		phpPrefs := w.effectivePHPPreferences(root)
		opts.Port = phpPrefs.XdebugPort
		if opts.Port <= 0 {
			opts.Port = workspace.DefaultPHPXdebugPort
		}
		opts.StopOnEntry = phpPrefs.BreakAtFirstLine
		opts.MaxConnections = phpPrefs.MaxSimultaneousConnections
		opts.RuntimeExecutable = phpPrefs.InterpreterPath
		if len(phpPrefs.PathMappings) > 0 {
			opts.PathMappings = make(map[string]string, len(phpPrefs.PathMappings))
			for _, m := range phpPrefs.PathMappings {
				if m.RemotePath != "" && m.LocalPath != "" {
					local := m.LocalPath
					if !filepath.IsAbs(local) {
						local = filepath.Join(root, local)
					}
					opts.PathMappings[m.RemotePath] = filepath.Clean(local)
				}
			}
		}
		if config.TypeID == "php-remote" {
			opts.Mode = "attach"
			opts.Host = strings.TrimSpace(config.RemoteHost)
			if opts.Host == "" {
				opts.Host = "127.0.0.1"
			}
			if port, convErr := strconv.Atoi(strings.TrimSpace(config.RemotePort)); convErr == nil && port > 0 {
				opts.Port = port
			}
			if strings.TrimSpace(config.RemoteRoot) != "" {
				localRoot := root
				if strings.TrimSpace(config.LocalRoot) != "" {
					localRoot = filepath.Join(root, strings.TrimSpace(config.LocalRoot))
				}
				if opts.PathMappings == nil {
					opts.PathMappings = make(map[string]string)
				}
				opts.PathMappings[strings.TrimSpace(config.RemoteRoot)] = filepath.Clean(localRoot)
			}
		} else if config.TypeID == "phpunit" {
			phpunitBin := filepath.Join(cwd, "vendor", "bin", "phpunit")
			if _, statErr := os.Stat(phpunitBin); statErr == nil {
				opts.Program = phpunitBin
			} else {
				opts.Program = config.Executable
			}
		} else {
			if len(args) > 0 {
				opts.Program = resolveProgramPath(cwd, args[0])
				opts.Arguments = args[1:]
			} else {
				opts.Program = filepath.Join(cwd, "index.php")
			}
		}

	case "rdbg":
		rubyPrefs := w.effectiveRubyPreferences(root)
		opts.RuntimeExecutable = rubyPrefs.InterpreterPath
		opts.UseBundler = rubyPrefs.UseBundleExec
		if config.TypeID == "rspec" {
			opts.Program = "rspec"
		} else if config.TypeID == "rake" {
			opts.Program = "rake"
		} else if len(args) > 0 {
			opts.Program = resolveProgramPath(cwd, args[0])
			opts.Arguments = args[1:]
		} else {
			opts.Program = filepath.Join(cwd, "main.rb")
		}

	case "dart-debug":
		dartPrefs := w.effectiveFlutterDartPreferences(root)
		opts.DartSDKPath = dartPrefs.DartSDKPath
		opts.FlutterSDKPath = dartPrefs.FlutterSDKPath
		opts.Flutter = config.TypeID == "flutter"
		if config.TypeID == "dart-test" {
			opts.Program = filepath.Join(cwd, "test")
			if len(args) > 0 && args[0] == "test" {
				opts.Arguments = args[1:]
			}
		} else if config.TypeID == "flutter" {
			opts.Program = filepath.Join(cwd, "lib", "main.dart")
			if len(args) > 0 && args[0] == "run" {
				opts.RuntimeArgs = args[1:]
				opts.Arguments = nil
			}
		} else {
			if len(args) >= 2 && args[0] == "run" {
				opts.Program = resolveProgramPath(cwd, args[1])
				opts.Arguments = args[2:]
			} else if len(args) > 0 && args[0] != "run" {
				opts.Program = resolveProgramPath(cwd, args[0])
				opts.Arguments = args[1:]
			} else {
				opts.Program = filepath.Join(cwd, "bin", "main.dart")
			}
		}
	}

	binary, adapterArgs, missing := w.resolveDAPAdapterBinary(root, spec, config)
	return unifiedDAPPlan{
		spec:               spec,
		opts:               opts,
		adapterBinary:      binary,
		adapterArgs:        adapterArgs,
		adapterEnv:         env,
		missingAdapter:     missing,
		javaBuildBeforeRun: javaBuildBeforeRun,
		javaIncludeTests:   javaIncludeTests,
		javaModuleDir:      javaModuleDir,
		javaMainClass:      javaMainClass,
		javaJDKHome:        javaJDKHome,
		javaMavenSettings:  javaMavenSettings,
		javaOutputEncoding: javaOutputEncoding,
	}
}

func formatJavaDAPVMArgs(args []string) string {
	out := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == "" {
			continue
		}
		if !strings.ContainsAny(arg, " \t\r\n\"'") {
			out = append(out, arg)
			continue
		}
		escaped := strings.ReplaceAll(arg, `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, `"`, `\"`)
		out = append(out, `"`+escaped+`"`)
	}
	return strings.Join(out, " ")
}

func resolveProgramPath(cwd, prog string) string {
	prog = strings.TrimSpace(prog)
	if prog == "" || filepath.IsAbs(prog) {
		return prog
	}
	return filepath.Clean(filepath.Join(cwd, prog))
}

func (w *workbench) launchUnifiedDAPNow(tree *projectTree, config goRunConfig, replace *goDebugSession) {
	w.recordRunConfiguration(tree, config)
	debug := tree.debug
	tabs := slices.Clone(debug.tabs.Get())
	if replace == nil {
		for _, tab := range tabs {
			if !tab.active.Get() && !tab.pinned.Get() && sameRunConfig(config, tab.config) {
				replace = tab
				break
			}
		}
	}
	cx, tr := w.cx, locales.For(w.cx)
	runPreferences := w.effectiveRunPreferences(tree.root.Path)
	processOwner := workspace.WithProcessTerminationTimeout(tree.tools,
		time.Duration(runPreferences.TerminationTimeout)*time.Millisecond)
	ctx, cancel := context.WithCancel(processOwner)
	console := newExecutionConsole(cx)
	console.applyPreferences(w.effectiveConsolePreferences(tree.root.Path))
	console.onOutput = w.pluginRunOutputTap(config)

	plan := w.prepareUnifiedDAPPlan(tree, config)
	status := tr.ExecutionConnecting()
	if plan.spec.Name != "" {
		status = tr.DebugStartingAdapter(plan.spec.Name)
	}
	managedInServices := w.isManagedInServices(tree, config)
	sessionID := config.ID
	if sessionID == "" {
		sessionID = config.Name
	}
	session := &goDebugSession{
		config:            config,
		adapterID:         plan.spec.ID,
		ctx:               ctx,
		executionConsole:  console,
		managedInServices: managedInServices,
		status:            core.NewSignal(cx, status),
		active:            core.NewSignal(cx, true),
		stopping:          core.NewSignal(cx, false),
		client:            core.NewSignal(cx, (*godebug.Client)(nil)),
		stopped:           core.NewSignal(cx, (*goDebugStop)(nil)),
		verification:      core.NewSignalFunc(cx, godebug.BreakpointVerification{}, nil),
		lastStop:          core.NewSignal(cx, (*goDebugStop)(nil)),
		vars:              core.NewSignalFunc(cx, []dap.Variable(nil), nil),
		frame:             core.NewSignal(cx, 0),
		consoleTab:        core.NewSignal(cx, false),
		pinned:            core.NewSignal(cx, runPreferences.PinTabs),
		missingDebugpy:    core.NewSignal(cx, ""),
		missingAdapter:    core.NewSignal(cx, (*dapclient.MissingAdapterError)(nil)),
		cancel:            cancel,
		done:              make(chan struct{}),
	}
	if i := slices.Index(tabs, replace); i >= 0 {
		replace.cancel()
		session.pinned.Set(replace.pinned.Get())
		if replace.softWrapOverride.Get() {
			session.softWrapOverride.Set(true)
			session.softWrap.Set(replace.softWrap.Get())
		}
		tabs[i] = session
	} else {
		tabs = append(tabs, session)
	}
	cx.Batch(func() {
		debug.tabs.Set(tabs)
		debug.session.Set(session)
		if managedInServices && tree.services != nil {
			tree.services.attachDebugSession(session)
			tree.services.selectNode(servicesRunNodeID(sessionID))
		}
	})
	if !config.HideToolWindow && (config.FocusToolWindow || runPreferences.ShowOnStart) {
		targetPane := debugPaneID
		if managedInServices {
			targetPane = servicesPaneID
		}
		tree.docks.show(targetPane)
		if config.FocusToolWindow || managedInServices {
			w.focusDockContent(tree, targetPane)
		}
	}

	w.clearFieldWatchHints(tree, nil)
	bpDraft := w.captureDebugBreakpoints(tree, session, 0)
	breakpointRevision := bpDraft.revision
	grace := time.Duration(runPreferences.TerminationTimeout) * time.Millisecond
	factory := w.dapClientFactory
	valid := func() bool { return !cx.Disposed() && w.debugSessionCurrent(tree, session) }
	finish := func(message string) {
		cx.Post(func() {
			if valid() {
				session.active.Set(false)
				session.stopping.Set(false)
				session.client.Set(nil)
				session.stopped.Set(nil)
				session.vars.Set(nil)
				session.frame.Set(0)
				session.status.Set(message)
				if tree.services != nil {
					if config.TypeID == "spring-boot" {
						tree.services.syncSpringBootActive(sessionID)
					} else if managedInServices {
						tree.services.bumpRevision()
					}
				}
				w.handleDebugSessionTerminated(tree)
			}
		})
	}

	go func() {
		defer close(session.done)
		defer session.markFinished()
		defer cancel()
		if err := tree.root.RequireTrust(); err != nil {
			finish(tr.DebugFailed(err.Error()))
			return
		}
		if plan.err != nil {
			finish(tr.DebugFailed(plan.err.Error()))
			return
		}
		if plan.missingAdapter != nil && factory == nil {
			missing := plan.missingAdapter
			binaries := strings.Join(missing.BinaryNames, " / ")
			cx.Post(func() {
				if valid() {
					session.missingAdapter.Set(missing)
					session.appendOutput([]runOutput{{stream: workspace.GoStderr, text: tr.DapMissingBody(binaries) + "\n"}})
					w.notifyMissingDebugAdapter(tree, missing)
				}
			})
			finish(tr.DapMissingTitle(missing.Spec.Name))
			return
		}

		root, err := filepath.EvalSymlinks(tree.root.Path)
		if err != nil {
			finish(tr.DebugFailed(err.Error()))
			return
		}
		breakpoints := bpDraft.snapshot(root)

		if plan.spec.ID == "java-debug" && plan.opts.Mode != "attach" {
			emitBuild := func(ev workspace.GoEvent) {
				if ev.Output == "" {
					return
				}
				cx.Post(func() {
					if valid() {
						session.appendOutput([]runOutput{{stream: ev.Stream, text: ev.Output}})
					}
				})
			}
			resolvedJDKHome := plan.javaJDKHome
			if tree.root.HasMavenProject() {
				cpEntries, jdkHome, prepErr := tree.root.PrepareMavenJavaClasspath(ctx, workspace.MavenJavaRunOptions{
					MavenSettings:  plan.javaMavenSettings,
					JDKHome:        resolvedJDKHome,
					ModuleDir:      plan.javaModuleDir,
					Directory:      config.WorkingDirectory,
					MainClass:      plan.javaMainClass,
					Environment:    plan.opts.Environment,
					OutputEncoding: plan.javaOutputEncoding,
					BuildBeforeRun: plan.javaBuildBeforeRun,
					IncludeTests:   plan.javaIncludeTests,
				}, emitBuild)
				if prepErr != nil {
					if ctx.Err() != nil {
						finish(tr.ExecutionStopped())
					} else {
						finish(tr.DebugFailed(prepErr.Error()))
					}
					return
				}
				if jdkHome != "" {
					resolvedJDKHome = jdkHome
				}
				if len(cpEntries) > 0 {
					plan.opts.Classpath = cpEntries
				}
			} else if resolvedJDKHome == "" {
				if res, resErr := tree.root.ResolveProjectJDKForTarget("", plan.javaMavenSettings.LocalRepository); resErr == nil {
					resolvedJDKHome = res.SDK.Home
					if res.Warning != "" {
						emitBuild(workspace.GoEvent{Action: "output", Stream: workspace.GoStderr, Output: "[NativeIDEA] " + res.Warning + "\n"})
					}
				}
			}
			if resolvedJDKHome != "" {
				if plan.opts.RuntimeExecutable == "" {
					if javaBin, binErr := workspace.JavaToolExecutable(resolvedJDKHome, "java"); binErr == nil {
						plan.opts.RuntimeExecutable = javaBin
					}
				}
				// Pass target JDK only to the debuggee JVM via opts.Environment (respecting
				// user-configured JAVA_HOME, case-insensitively on Windows), NOT plan.adapterEnv
				// which runs the debug adapter itself (which often requires a newer JDK).
				if _, hasJavaHome := workspace.LookupEnvSlice(plan.opts.Environment, "JAVA_HOME"); !hasJavaHome {
					plan.opts.Environment = append(slices.Clone(plan.opts.Environment), "JAVA_HOME="+resolvedJDKHome)
				}
			}
		}

		if ctx.Err() != nil {
			finish(tr.ExecutionStopped())
			return
		}

		adapterID, requestType, launchArgs, err := plan.spec.BuildArgs(plan.opts)
		if err != nil {
			if ctx.Err() != nil {
				finish(tr.ExecutionStopped())
			} else {
				finish(tr.DebugFailed(err.Error()))
			}
			return
		}

		mgr := w.toolchainManager()
		activeToolID := plan.spec.ToolID
		var activeManagedVer string
		var useJDTLSBundle bool
		var releaseTool = func() {}
		if factory == nil && activeToolID != "" {
			if toolSpec, ok := toolchain.LookupSpec(activeToolID); ok {
				w.tryActivatePendingToolInBackground(activeToolID)
				// P1-3: Acquire shared-directory version reference atomically inside
				// coord.ioMu for the exact binary path being launched.
				if ver, relVer := mgr.AcquireForPath(activeToolID, plan.adapterBinary); ver != "" {
					activeManagedVer = ver
					localRel := w.acquireActiveLocalTool(activeToolID, "")
					releaseTool = func() {
						relVer()
						localRel()
					}
					if toolSpec.OSGiBundle {
						useJDTLSBundle = true
					}
				}
			}
		}
		defer releaseTool()

		var rawClient *dapclient.Client
		if factory != nil {
			rawClient, err = factory(ctx, plan.spec, plan.adapterBinary, plan.opts)
		} else if useJDTLSBundle {
			// P1-6: Java OSGi bundle (`java-debug`) runs inside Eclipse JDT.LS.
			// Request a TCP debug session port via `vscode.java.startDebugSession`
			// and connect over TCP DAP to complete the real `initialize` handshake.
			rawClient, err = startJavaDebugViaJDTLS(ctx, tree)
		} else {
			cmd := procutil.CommandContext(ctx, plan.adapterBinary, plan.adapterArgs...)
			cmd.Dir = plan.opts.Directory
			cmd.Env = toolchain.MergeAndCleanEnv(os.Environ(), plan.adapterEnv, mgr.ToolsDir())
			rawClient, err = dapclient.StartProcess(ctx, cmd, grace)
		}
		if err != nil {
			if activeManagedVer != "" {
				w.handleManagedToolStartFailure(activeToolID, activeManagedVer, true)
			}
			if ctx.Err() != nil {
				finish(tr.ExecutionStopped())
			} else {
				finish(tr.DebugFailed(err.Error()))
			}
			return
		}
		client := godebug.FromDAP(rawClient)
		defer client.Close()

		banner := plan.spec.Name
		if plan.adapterBinary != "" {
			banner += " (" + plan.adapterBinary + ")"
		}
		banner += "\n"
		cx.Post(func() {
			if valid() {
				session.root = root
				session.appendOutput([]runOutput{{stream: workspace.GoSystem, text: banner}})
			}
		})

		launched := make(chan error, 1)
		go func() {
			setup, stop := context.WithTimeout(ctx, 15*time.Second)
			defer stop()
			launched <- rawClient.StartSession(setup, adapterID, requestType, launchArgs, breakpoints)
		}()

		outBatch := newConsoleBatcher(cx.Post, func(chunks []runOutput) {
			if valid() {
				session.appendOutput(chunks)
				if config.TypeID == "spring-boot" && tree.services != nil {
					var buf strings.Builder
					for _, ch := range chunks {
						if !session.finished.Load() {
							if bannerPID := workspace.ExtractSpringBootPID(ch.text); bannerPID > 0 {
								session.jvmPID.Store(int64(bannerPID))
							}
						}
						buf.WriteString(ch.text)
					}
					if buf.Len() > 0 {
						tree.services.recordSpringBootOutput(sessionID, buf.String(), true)
					}
				}
			}
		})
		defer func() {
			cx.Post(func() {
				outBatch.Flush()
				outBatch.Stop()
			})
		}()
		launchPending := true
		for {
			select {
			case <-ctx.Done():
				finish(tr.ExecutionStopped())
				return
			case err := <-launched:
				launchPending = false
				if err != nil {
					if activeManagedVer != "" {
						w.handleManagedToolStartFailure(activeToolID, activeManagedVer, true)
					}
					if ctx.Err() != nil {
						finish(tr.ExecutionStopped())
						return
					}
					if stderr := rawClient.Stderr(); stderr != "" {
						cx.Post(func() {
							if valid() {
								session.appendOutput([]runOutput{{stream: workspace.GoStderr, text: stderr + "\n"}})
							}
						})
					}
					finish(tr.DebugFailed(err.Error()))
					return
				}
				if activeManagedVer != "" {
					mgr.ConfirmVersionHealthy(activeToolID, activeManagedVer)
				}
				verification := client.BreakpointVerification()
				cx.Post(func() {
					if valid() {
						session.client.Set(client)
						session.verification.Set(verification)
						if debug.breakpointRevision != breakpointRevision {
							w.syncDebugBreakpoints(tree, session, client)
						}
						if session.stopped.Get() == nil {
							session.status.Set(tr.ExecutionRunning())
						}
					}
				})
			case event, ok := <-client.Events():
				if !ok {
					if launchPending {
						select {
						case err := <-launched:
							if err != nil {
								finish(tr.DebugFailed(err.Error()))
								return
							}
						case <-time.After(500 * time.Millisecond):
						}
					}
					finish(tr.ExecutionStopped())
					return
				}
				switch event := event.(type) {
				case *dap.ProcessEvent:
					if event.Body.SystemProcessId > 0 && !session.finished.Load() {
						session.cmdPID.Store(int64(event.Body.SystemProcessId))
					}
				case *dap.StoppedEvent:
					restore, stopRestore := context.WithTimeout(ctx, 4*time.Second)
					err := client.RestoreBreakpoints(restore)
					stopRestore()
					w.readGoDebugStop(tree, session, client, event.Body, client.BreakpointVerification(), err)
				case *dap.OutputEvent:
					chunk := runOutput{text: event.Body.Output}
					switch event.Body.Category {
					case "stderr":
						chunk.stream = workspace.GoStderr
					case "console", "important":
						chunk.stream = workspace.GoSystem
					}
					outBatch.Add(chunk)
				case *dap.ExitedEvent:
					code := strconv.Itoa(event.Body.ExitCode)
					outBatch.Add(runOutput{stream: workspace.GoSystem, text: "\n" + tr.RunProcessExited(code) + "\n"})
					finish(tr.ExecutionExitCode(code))
					return
				case *dap.TerminatedEvent:
					finish(tr.ExecutionSucceeded())
					return
				}
			}
		}
	}()
}

func debuggerManagedInstallable(toolID string) bool {
	for _, entry := range managedDebuggerEntries() {
		if entry.ToolID == toolID {
			return entry.ManagedInstallable
		}
	}
	return false
}

func (w *workbench) installDebugAdapterFromNotification(tree *projectTree, toolID, displayName string) {
	if toolID == "" {
		return
	}
	tr := locales.For(w.cx)
	mgr := w.toolchainManager()
	toolSpec := debuggerToolSpec(toolID)
	ctx := w.workbenchContext()
	if tree != nil {
		w.notifyGroup(tree, "run", icons.Info, tr.DapMissingInstalling(displayName), "")
	}
	go func() {
		state, err := mgr.InstallLatest(ctx, toolSpec, nil)
		w.cx.Post(func() {
			w.debuggerRevision.Update(func(n uint64) uint64 { return n + 1 })
			if tree == nil || w.project.Get() != tree {
				return
			}
			if err != nil {
				w.notifyGroup(tree, "run", icons.Warning, tr.DapMissingInstallFailed(displayName, err.Error()), "")
				return
			}
			w.notifyGroup(tree, "run", icons.Info, tr.DapMissingInstallDone(displayName, state.ActiveVersion), "")
		})
	}()
}

func (w *workbench) notifyMissingDebugAdapter(tree *projectTree, missing *dapclient.MissingAdapterError) {
	if tree == nil || w.project.Get() != tree || !tree.trusted.Get() || missing == nil {
		return
	}
	tr := locales.For(w.cx)
	binaries := strings.Join(missing.BinaryNames, " / ")
	toolID := missing.Spec.ToolID
	settingsTarget := languageServersSettingsPage
	if toolID != "" {
		settingsTarget = languageServersSettingsPage + "#" + toolID
	}
	var noteID uint64
	var actions []notificationAction
	if debuggerManagedInstallable(toolID) {
		actions = append(actions, notificationAction{
			testID: "dap.missing.install",
			label:  tr.DapMissingInstall(),
			run: func() {
				tree.notifications.dismiss(noteID, false)
				w.installDebugAdapterFromNotification(tree, toolID, missing.Spec.Name)
			},
		})
	}
	actions = append(actions, notificationAction{
		testID: "dap.missing.settings",
		label:  tr.DapMissingOpenSettings(),
		run: func() {
			tree.notifications.dismiss(noteID, false)
			w.showSettingsPage(settingsTarget)
		},
	})
	noteID = w.notifyGroup(tree, "run", icons.Warning,
		tr.DapMissingTitle(missing.Spec.Name),
		tr.DapMissingBody(binaries),
		actions...,
	)
}

func (w *workbench) dapMissingBanner(cx *core.Scope, tree *projectTree, session *goDebugSession) core.Node {
	tr := locales.For(cx)
	return core.Show{
		When: func() bool { return session.missingAdapter != nil && session.missingAdapter.Get() != nil },
		Then: func(cx *core.Scope) core.Node {
			missing := session.missingAdapter.Get()
			if missing == nil {
				return nil
			}
			binaries := strings.Join(missing.BinaryNames, " / ")
			toolID := missing.Spec.ToolID
			settingsTarget := debuggerSettingsPage
			if toolID != "" {
				settingsTarget = debuggerSettingsPage + "#" + toolID
			}
			buttons := []core.Node{
				icons.View(icons.Warning, 15, role(cx, "warning")),
				core.Text{
					Content: tr.DapMissingTitle(missing.Spec.Name) + " — " + tr.DapMissingBody(binaries),
					Style:   fill.Merge(core.Style{MinWidth: core.Pt(180)}),
					StyleFunc: func() core.Style {
						return w.textStyle(bodySize)
					},
				},
			}
			if debuggerManagedInstallable(toolID) {
				buttons = append(buttons, ui.Button{
					TestID:   "debug.adapter.install",
					TextFunc: tr.DapMissingInstall,
					Variant:  ui.ButtonPrimary,
					Size:     ui.SizeSmall,
					OnPress:  func() { w.installDebugAdapterFromNotification(tree, toolID, missing.Spec.Name) },
				})
			}
			buttons = append(buttons, ui.Button{
				TestID:   "debug.adapter.settings",
				TextFunc: tr.DapMissingOpenSettings,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				OnPress:  func() { w.showSettingsPage(settingsTarget) },
			})
			return core.View{
				TestID: "debug.adapter.missing",
				Role:   core.RoleAlert,
				Style: core.Style{
					Padding:    core.Symmetric(8, 12),
					Gap:        6,
					Borders:    core.Edges{Bottom: 1},
					FlexShrink: core.NoShrink,
				},
				StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
				},
				Children: []core.Node{
					core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: buttons},
				},
			}
		},
	}
}

// startJavaDebugViaJDTLS asks the active Eclipse JDT.LS session to open a
// java-debug TCP DAP server via `workspace/executeCommand`
// (`vscode.java.startDebugSession`) and connects a DAP client to that port.
func startJavaDebugViaJDTLS(ctx context.Context, tree *projectTree) (*dapclient.Client, error) {
	if tree == nil || tree.lsp == nil || tree.lsp.router == nil {
		return nil, errors.New("Eclipse JDT.LS is not active; enable Eclipse JDT.LS to use the managed java-debug OSGi bundle")
	}
	jdtlsSess := tree.lsp.router.Session("jdtls")
	if jdtlsSess == nil {
		return nil, errors.New("Eclipse JDT.LS session not found; enable Eclipse JDT.LS to use the managed java-debug OSGi bundle")
	}
	client, err := jdtlsSess.EnsureStarted(ctx)
	if err != nil {
		return nil, fmt.Errorf("start Eclipse JDT.LS for java-debug: %w", err)
	}
	var rawResult json.RawMessage
	if err := client.ExecuteCommand(ctx, "vscode.java.startDebugSession", nil, &rawResult); err != nil {
		return nil, fmt.Errorf("jdtls vscode.java.startDebugSession failed: %w", err)
	}
	port, err := parseJDTLSDebugSessionPort(rawResult)
	if err != nil {
		return nil, err
	}
	return dapclient.ConnectTCP(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
}

func parseJDTLSDebugSessionPort(raw json.RawMessage) (int, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, errors.New("jdtls vscode.java.startDebugSession returned empty port")
	}
	var portInt int
	if err := json.Unmarshal(raw, &portInt); err == nil && portInt > 0 && portInt <= 65535 {
		return portInt, nil
	}
	var portFloat float64
	if err := json.Unmarshal(raw, &portFloat); err == nil && portFloat >= 1 && portFloat <= 65535 {
		return int(portFloat), nil
	}
	var portStr string
	if err := json.Unmarshal(raw, &portStr); err == nil {
		if n, convErr := strconv.Atoi(strings.TrimSpace(portStr)); convErr == nil && n > 0 && n <= 65535 {
			return n, nil
		}
	}
	return 0, fmt.Errorf("jdtls vscode.java.startDebugSession returned invalid port %q", trimmed)
}
