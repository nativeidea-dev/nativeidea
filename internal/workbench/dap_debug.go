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
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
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

// dapAdapterResolutionSnapshot captures UI/preference inputs needed to
// atomically resolve and acquire the exact DAP adapter off the UI goroutine
// right before process launch (preventing TOCTOU version drift).
type dapAdapterResolutionSnapshot struct {
	root        string
	runTypeID   string
	dartPrefs   workspace.FlutterDartSettings
	cppPrefs    workspace.CppSettings
	dbgPrefs    debuggerGeneralPreferences
	swiftPrefs  workspace.SwiftSettings
	rubyPrefs   workspace.RubySettings
	customPaths map[string][2]string // toolID -> {globalCustom, projectCustom}
}

// unifiedDAPPlan captures all UI/preference state on the NSGo engine goroutine
// before starting any debug adapter process or I/O.
type unifiedDAPPlan struct {
	spec               dapclient.AdapterSpec
	opts               dapclient.LaunchOptions
	adapterBinary      string
	adapterArgs        []string
	adapterEnv         []string
	resolveSnap        dapAdapterResolutionSnapshot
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

type acquiredDAPAdapter struct {
	binary         string
	extraArgs      []string
	toolID         string
	managedVersion string
	isOSGiBundle   bool
	bundleJarPath  string
	release        func()
	missing        *dapclient.MissingAdapterError
}

func (w *workbench) captureDAPAdapterResolutionSnapshot(root string, spec dapclient.AdapterSpec, config goRunConfig) dapAdapterResolutionSnapshot {
	snap := dapAdapterResolutionSnapshot{
		root:        root,
		runTypeID:   config.TypeID,
		customPaths: make(map[string][2]string),
	}
	captureTool := func(id string) {
		if id == "" {
			return
		}
		if _, ok := snap.customPaths[id]; ok {
			return
		}
		g, p := w.debuggerAdapterCustomPaths(root, id)
		snap.customPaths[id] = [2]string{g, p}
	}
	for _, tid := range spec.AllToolIDs() {
		captureTool(tid)
	}
	switch spec.ID {
	case "dart-debug":
		snap.dartPrefs = w.effectiveFlutterDartPreferences(root)
		captureTool("flutter-debug")
	case "cpp-codelldb":
		snap.cppPrefs = w.effectiveCppSettings(root)
		snap.dbgPrefs = w.effectiveDebuggerGeneralPreferences(root)
		captureTool("gdb")
		captureTool("lldb-dap")
	case "swift-lldb":
		snap.swiftPrefs = w.effectiveSwiftSettings(root)
		captureTool("lldb-dap")
	case "rdbg":
		snap.rubyPrefs = w.effectiveRubyPreferences(root)
	}
	return snap
}

func resolveAndAcquireDAPAdapter(mgr *toolchain.Manager, spec dapclient.AdapterSpec, snap dapAdapterResolutionSnapshot) acquiredDAPAdapter {
	toolsDir := mgr.ToolsDir()
	root := snap.root

	resolveManagedOrIsolatedTool := func(toolID, explicitPath string) (string, string, func(), bool) {
		explicitPath = strings.TrimSpace(explicitPath)
		if explicitPath != "" && toolchain.IsThirdPartyIDEToolPath(explicitPath, toolsDir) {
			explicitPath = ""
		}
		if toolSpec, ok := toolchain.LookupSpec(toolID); ok {
			cp := snap.customPaths[toolID]
			globalCustom, projectCustom := cp[0], cp[1]
			if explicitPath != "" {
				projectCustom = explicitPath
			}
			res, rel := mgr.ResolveAndAcquire(toolSpec, toolchain.ResolveOptions{
				GlobalCustomPath:  globalCustom,
				ProjectCustomPath: projectCustom,
				ProjectRoot:       root,
			})
			if res.Found {
				ver := ""
				if res.Source == toolchain.SourceIDEManaged {
					ver = res.Version
				} else if v, r2 := mgr.AcquireForPath(toolID, res.Path); v != "" {
					rel()
					ver = v
					rel = r2
				}
				return res.Path, ver, rel, true
			}
			rel()
		}
		return "", "", func() {}, false
	}

	acquireExplicit := func(toolID, p string) (string, func()) {
		if toolID == "" || p == "" {
			return "", func() {}
		}
		return mgr.AcquireForPath(toolID, p)
	}

	// 1. Check language-specific SDK/toolchain settings before falling back to toolchain.Manager.
	switch spec.ID {
	case "dart-debug":
		dartPrefs := snap.dartPrefs
		if snap.runTypeID == "flutter" {
			if dartPrefs.FlutterSDKPath != "" {
				if cand := findBinaryInToolchainDir(dartPrefs.FlutterSDKPath, "flutter"); cand != "" && !toolchain.IsThirdPartyIDEToolPath(cand, toolsDir) {
					return acquiredDAPAdapter{binary: cand, extraArgs: []string{"debug_adapter"}, release: func() {}}
				}
			}
			if p, ver, rel, ok := resolveManagedOrIsolatedTool("flutter-debug", ""); ok {
				return acquiredDAPAdapter{binary: p, extraArgs: []string{"debug_adapter"}, toolID: "flutter-debug", managedVersion: ver, release: rel}
			}
		} else if dartPrefs.FlutterSDKPath != "" || dartPrefs.DartSDKPath != "" {
			if dartBin := workspace.ResolveDartExecutable(root, dartPrefs.FlutterSDKPath, dartPrefs.DartSDKPath); dartBin != "" && !toolchain.IsThirdPartyIDEToolPath(dartBin, toolsDir) {
				return acquiredDAPAdapter{binary: dartBin, extraArgs: []string{"debug_adapter"}, release: func() {}}
			}
		}
	case "cpp-codelldb":
		cppPrefs := snap.cppPrefs
		dbgPrefs := snap.dbgPrefs
		if dbgPrefs.GDBExecutable != "" {
			cppPrefs.GDBPath = dbgPrefs.GDBExecutable
		}
		if dbgPrefs.LLDBDAPExecutable != "" {
			cppPrefs.LLDBDAPPath = dbgPrefs.LLDBDAPExecutable
		}
		resolveGDB := func() (acquiredDAPAdapter, bool) {
			if cppPrefs.GDBPath != "" {
				if p := workspace.ResolveGDBExecutable(cppPrefs); p != "" && !toolchain.IsThirdPartyIDEToolPath(p, toolsDir) {
					ver, rel := acquireExplicit("gdb", p)
					return acquiredDAPAdapter{binary: p, extraArgs: []string{"--interpreter=dap"}, toolID: "gdb", managedVersion: ver, release: rel}, true
				}
			}
			if p, ver, rel, ok := resolveManagedOrIsolatedTool("gdb", ""); ok {
				return acquiredDAPAdapter{binary: p, extraArgs: []string{"--interpreter=dap"}, toolID: "gdb", managedVersion: ver, release: rel}, true
			}
			if p := workspace.ResolveGDBExecutable(workspace.CppSettings{}); p != "" && !toolchain.IsThirdPartyIDEToolPath(p, toolsDir) {
				ver, rel := acquireExplicit("gdb", p)
				return acquiredDAPAdapter{binary: p, extraArgs: []string{"--interpreter=dap"}, toolID: "gdb", managedVersion: ver, release: rel}, true
			}
			return acquiredDAPAdapter{}, false
		}
		resolveLLDBDAP := func() (acquiredDAPAdapter, bool) {
			if cppPrefs.LLDBDAPPath != "" {
				if p := workspace.ResolveLLDBDAPExecutable(cppPrefs); p != "" && !toolchain.IsThirdPartyIDEToolPath(p, toolsDir) {
					ver, rel := acquireExplicit("lldb-dap", p)
					return acquiredDAPAdapter{binary: p, toolID: "lldb-dap", managedVersion: ver, release: rel}, true
				}
			}
			if p, ver, rel, ok := resolveManagedOrIsolatedTool("lldb-dap", ""); ok {
				return acquiredDAPAdapter{binary: p, toolID: "lldb-dap", managedVersion: ver, release: rel}, true
			}
			if p := workspace.ResolveLLDBDAPExecutable(workspace.CppSettings{}); p != "" && !toolchain.IsThirdPartyIDEToolPath(p, toolsDir) {
				ver, rel := acquireExplicit("lldb-dap", p)
				return acquiredDAPAdapter{binary: p, toolID: "lldb-dap", managedVersion: ver, release: rel}, true
			}
			return acquiredDAPAdapter{}, false
		}
		switch cppPrefs.PreferredDebugger {
		case "codelldb":
			// Let step 2 resolve codelldb first via toolchain.Manager.
		case "gdb":
			if a, ok := resolveGDB(); ok {
				return a
			}
		case "lldb-dap":
			if a, ok := resolveLLDBDAP(); ok {
				return a
			}
		default:
			if cppPrefs.LLDBDAPPath != "" {
				if p := workspace.ResolveLLDBDAPExecutable(cppPrefs); p != "" && !toolchain.IsThirdPartyIDEToolPath(p, toolsDir) {
					ver, rel := acquireExplicit("lldb-dap", p)
					return acquiredDAPAdapter{binary: p, toolID: "lldb-dap", managedVersion: ver, release: rel}
				}
			}
			if cppPrefs.GDBPath != "" {
				if p := workspace.ResolveGDBExecutable(cppPrefs); p != "" && !toolchain.IsThirdPartyIDEToolPath(p, toolsDir) {
					ver, rel := acquireExplicit("gdb", p)
					return acquiredDAPAdapter{binary: p, extraArgs: []string{"--interpreter=dap"}, toolID: "gdb", managedVersion: ver, release: rel}
				}
			}
		}
	case "swift-lldb":
		swiftPrefs := snap.swiftPrefs
		if swiftPrefs.ToolchainPath != "" {
			if cand := findBinaryInToolchainDir(swiftPrefs.ToolchainPath, "lldb-dap"); cand != "" && !toolchain.IsThirdPartyIDEToolPath(cand, toolsDir) {
				ver, rel := acquireExplicit("lldb-dap", cand)
				return acquiredDAPAdapter{binary: cand, extraArgs: slices.Clone(spec.Args), toolID: "lldb-dap", managedVersion: ver, release: rel}
			}
		}
	case "rdbg":
		rubyPrefs := snap.rubyPrefs
		if rubyPrefs.InterpreterPath != "" {
			if cand := findBinaryInToolchainDir(filepath.Dir(rubyPrefs.InterpreterPath), "rdbg"); cand != "" && !toolchain.IsThirdPartyIDEToolPath(cand, toolsDir) {
				ver, rel := acquireExplicit("rdbg", cand)
				return acquiredDAPAdapter{binary: cand, extraArgs: slices.Clone(spec.Args), toolID: "rdbg", managedVersion: ver, release: rel}
			}
		}
	}

	// 2. Resolve primary + fallback ToolIDs atomically via internal/toolchain.Manager.
	var checked []string
	for _, toolID := range spec.AllToolIDs() {
		toolSpec, ok := toolchain.LookupSpec(toolID)
		if !ok {
			continue
		}
		checked = append(checked, toolSpec.BinaryName)
		cp := snap.customPaths[toolID]
		res, rel := mgr.ResolveAndAcquire(toolSpec, toolchain.ResolveOptions{
			GlobalCustomPath:  cp[0],
			ProjectCustomPath: cp[1],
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
			ver := ""
			if res.Source == toolchain.SourceIDEManaged {
				ver = res.Version
			} else if v, r2 := mgr.AcquireForPath(toolID, res.Path); v != "" {
				rel()
				ver = v
				rel = r2
			}
			var bundleJar string
			if toolSpec.OSGiBundle && ver != "" {
				if jar, okJar := mgr.ManagedBundleJAR(toolSpec); okJar {
					bundleJar = jar
				}
			}
			return acquiredDAPAdapter{
				binary:         res.Path,
				extraArgs:      args,
				toolID:         toolID,
				managedVersion: ver,
				isOSGiBundle:   toolSpec.OSGiBundle && ver != "",
				bundleJarPath:  bundleJar,
				release:        rel,
			}
		}
		rel()
	}
	if len(checked) == 0 && spec.Command != "" {
		checked = []string{spec.Command}
	}
	return acquiredDAPAdapter{
		release: func() {},
		missing: &dapclient.MissingAdapterError{
			Spec:        spec,
			BinaryNames: checked,
		},
	}
}

func (w *workbench) resolveDAPAdapterBinary(root string, spec dapclient.AdapterSpec, config goRunConfig) (binary string, extraArgs []string, missing *dapclient.MissingAdapterError) {
	snap := w.captureDAPAdapterResolutionSnapshot(root, spec, config)
	acq := resolveAndAcquireDAPAdapter(w.toolchainManager(), spec, snap)
	if acq.release != nil {
		acq.release()
	}
	return acq.binary, acq.extraArgs, acq.missing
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

	resolveSnap := w.captureDAPAdapterResolutionSnapshot(root, spec, config)
	binary, adapterArgs, missing := w.resolveDAPAdapterBinary(root, spec, config)
	return unifiedDAPPlan{
		spec:               spec,
		opts:               opts,
		adapterBinary:      binary,
		adapterArgs:        adapterArgs,
		adapterEnv:         env,
		resolveSnap:        resolveSnap,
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
		var bundleJarPath string
		adapterBinary := plan.adapterBinary
		adapterArgs := plan.adapterArgs
		var releaseTool = func() {}
		if factory == nil {
			// P1-7: Promote any pending versions FIRST, then resolve and atomically
			// acquire the exact binary + version inside coord.ioMu so the launched
			// process never runs a stale pre-promotion path and fallback adapters
			// (lldb-dap, gdb, java-debug) always hold a shared directory reference.
			for _, tid := range plan.spec.AllToolIDs() {
				w.tryActivatePendingToolInBackground(tid)
			}
			if plan.spec.ID == "cpp-codelldb" {
				w.tryActivatePendingToolInBackground("lldb-dap")
				w.tryActivatePendingToolInBackground("gdb")
			}
			acq := resolveAndAcquireDAPAdapter(mgr, plan.spec, plan.resolveSnap)
			if acq.missing != nil {
				if acq.release != nil {
					acq.release()
				}
				missing := acq.missing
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
			adapterBinary = acq.binary
			adapterArgs = acq.extraArgs
			if acq.toolID != "" {
				activeToolID = acq.toolID
			}
			activeManagedVer = acq.managedVersion
			useJDTLSBundle = acq.isOSGiBundle
			bundleJarPath = acq.bundleJarPath
			if activeManagedVer != "" && activeToolID != "" {
				localRel := w.acquireActiveLocalTool(activeToolID, "")
				relVer := acq.release
				releaseTool = func() {
					if relVer != nil {
						relVer()
					}
					localRel()
				}
			} else if acq.release != nil {
				releaseTool = acq.release
			}
		}
		defer releaseTool()

		var rawClient *dapclient.Client
		if factory != nil {
			rawClient, err = factory(ctx, plan.spec, adapterBinary, plan.opts)
		} else if useJDTLSBundle {
			// P1-4 / P1-6: Java OSGi bundle (`java-debug`) runs inside Eclipse JDT.LS.
			// Ensure a JDT.LS session with the verified bundle JAR is started on-demand
			// (even when no .java file was opened yet, or after late java-debug install),
			// call `vscode.java.startDebugSession`, and connect via TCP DAP.
			rawClient, err = w.startJavaDebugViaJDTLS(ctx, tree, bundleJarPath)
		} else {
			cmd := procutil.CommandContext(ctx, adapterBinary, adapterArgs...)
			cmd.Dir = plan.opts.Directory
			cmd.Env = toolchain.MergeAndCleanEnv(os.Environ(), plan.adapterEnv, mgr.ToolsDir())
			rawClient, err = dapclient.StartProcess(ctx, cmd, grace)
		}
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				finish(tr.ExecutionStopped())
				return
			}
			if activeManagedVer != "" && activeToolID != "" {
				w.handleManagedToolStartFailure(activeToolID, activeManagedVer, true)
			}
			finish(tr.DebugFailed(sanitizeSyncLogMessage(err.Error(), mgr.ToolsDir())))
			return
		}
		client := godebug.FromDAP(rawClient)
		defer client.Close()

		banner := plan.spec.Name
		if adapterBinary != "" {
			banner += " (" + adapterBinary + ")"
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
					if ctx.Err() != nil || errors.Is(err, context.Canceled) {
						finish(tr.ExecutionStopped())
						return
					}
					if activeManagedVer != "" && activeToolID != "" {
						w.handleManagedToolStartFailure(activeToolID, activeManagedVer, true)
					}
					if stderr := rawClient.Stderr(); stderr != "" {
						cleanedErr := sanitizeSyncLogMessage(stderr, mgr.ToolsDir())
						cx.Post(func() {
							if valid() {
								session.appendOutput([]runOutput{{stream: workspace.GoStderr, text: cleanedErr + "\n"}})
							}
						})
					}
					finish(tr.DebugFailed(sanitizeSyncLogMessage(err.Error(), mgr.ToolsDir())))
					return
				}
				if activeManagedVer != "" && activeToolID != "" {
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
								if ctx.Err() != nil || errors.Is(err, context.Canceled) {
									finish(tr.ExecutionStopped())
									return
								}
								if activeManagedVer != "" && activeToolID != "" {
									w.handleManagedToolStartFailure(activeToolID, activeManagedVer, true)
								}
								finish(tr.DebugFailed(sanitizeSyncLogMessage(err.Error(), mgr.ToolsDir())))
								return
							}
						case <-time.After(500 * time.Millisecond):
							if ctx.Err() == nil && activeManagedVer != "" && activeToolID != "" {
								w.handleManagedToolStartFailure(activeToolID, activeManagedVer, true)
							}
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

func jdtlsSessionMatchesLombok(sess *lsp.Session, wantJAR string) bool {
	if sess == nil {
		return false
	}
	got := strings.TrimSpace(lsp.JDTLSLombokAgentPath(sess.Args()))
	want := strings.TrimSpace(wantJAR)
	if got == "" && want == "" {
		return true
	}
	if got == "" || want == "" {
		return false
	}
	return filepath.Clean(got) == filepath.Clean(want)
}

func jdtlsSessionHasBundle(sess *lsp.Session, bundleJar string) bool {
	if sess == nil || bundleJar == "" {
		return sess != nil
	}
	initOpts := sess.Spec().InitOptions
	if initOpts == nil {
		return false
	}
	raw, ok := initOpts["bundles"]
	if !ok {
		return false
	}
	want := filepath.Clean(bundleJar)
	switch list := raw.(type) {
	case []string:
		for _, item := range list {
			if filepath.Clean(item) == want {
				return true
			}
		}
	case []any:
		for _, item := range list {
			if s, ok := item.(string); ok && filepath.Clean(s) == want {
				return true
			}
		}
	}
	return false
}

func startJavaDebugViaJDTLS(ctx context.Context, tree *projectTree) (*dapclient.Client, error) {
	return (*workbench)(nil).startJavaDebugViaJDTLS(ctx, tree, "")
}

// validateJDTLSOnUI performs a unified UI-thread check of project trust,
// live JDT.LS enabled state, selection config fingerprint, active router
// session identity, executable path, and java-debug bundle version (P1-5).
func (w *workbench) validateJDTLSOnUI(
	ctx context.Context,
	tree *projectTree,
	expectedSess *lsp.Session,
	expectedBundleJar string,
	expectedFingerprint string,
	expectedExe string,
) (snap lspSelectionSnapshot, curSess *lsp.Session, err error) {
	if w == nil || w.cx == nil {
		return lspSelectionSnapshot{}, tree.lsp.router.Session("jdtls"), nil
	}
	type checkRes struct {
		snap lspSelectionSnapshot
		sess *lsp.Session
		err  error
	}
	ch := make(chan checkRes, 1)
	w.cx.Post(func() {
		if ctx.Err() != nil {
			ch <- checkRes{err: ctx.Err()}
			return
		}
		if w.disposed || w.cx.Disposed() || w.project.Get() != tree || tree.lsp == nil || !tree.trusted.Get() {
			ch <- checkRes{err: errors.New("Eclipse JDT.LS cannot be used for an untrusted or closed project")}
			return
		}
		s := w.captureLSPSelectionSnapshot(tree, "java", "")
		if s.isServerDisabled("jdtls") {
			ch <- checkRes{err: errors.New("Eclipse JDT.LS is disabled; enable Eclipse JDT.LS to use java-debug")}
			return
		}
		if expectedFingerprint != "" && s.jdtlsFingerprint() != expectedFingerprint {
			ch <- checkRes{err: errors.New("Eclipse JDT.LS selection configuration changed during launch")}
			return
		}
		cur := tree.lsp.router.Session("jdtls")
		if expectedSess != nil && cur != expectedSess {
			ch <- checkRes{err: errors.New("Eclipse JDT.LS session was replaced or removed during launch")}
			return
		}
		if expectedExe != "" && cur != nil && filepath.Clean(cur.Executable()) != filepath.Clean(expectedExe) {
			ch <- checkRes{err: errors.New("Eclipse JDT.LS executable path changed during launch")}
			return
		}
		if expectedBundleJar != "" {
			if cached := w.cachedJavaDebugBundleJAR(); cached != "" && filepath.Clean(cached) != filepath.Clean(expectedBundleJar) {
				ch <- checkRes{err: errors.New("java-debug plugin version changed during launch")}
				return
			}
			if cur != nil && !jdtlsSessionHasBundle(cur, expectedBundleJar) {
				ch <- checkRes{err: errors.New("Eclipse JDT.LS session lacks required java-debug bundle")}
				return
			}
		}
		if cur != nil {
			w.ensureJavaDocsSyncedToJDTLSSession(tree, cur)
		}
		ch <- checkRes{snap: s, sess: cur}
	})
	select {
	case <-ctx.Done():
		return lspSelectionSnapshot{}, nil, ctx.Err()
	case r := <-ch:
		return r.snap, r.sess, r.err
	}
}

// startJavaDebugViaJDTLS ensures an Eclipse JDT.LS session loaded with the
// verified java-debug OSGi bundle JAR is active (starting JDT.LS on-demand when
// no .java file was opened yet, or reloading JDT.LS if java-debug was installed
// or JDT.LS executable/config changed), calls `vscode.java.startDebugSession`,
// and connects a TCP DAP client to the returned loopback port, re-validating
// live JDT.LS enabled/config/trust state at every async wait boundary (P1-5).
func (w *workbench) startJavaDebugViaJDTLS(ctx context.Context, tree *projectTree, bundleJar string) (*dapclient.Client, error) {
	if tree == nil || tree.lsp == nil || tree.lsp.router == nil {
		return nil, errors.New("Eclipse JDT.LS is not active; enable Eclipse JDT.LS to use the managed java-debug OSGi bundle")
	}
	if bundleJar == "" {
		bundleJar = w.refreshJavaDebugBundleCacheInBackground()
	} else {
		w.refreshJavaDebugBundleCacheInBackground()
	}

	var (
		jdtlsSess *lsp.Session
		activeFP  string
		activeExe string
	)

	if w != nil && w.cx != nil {
		// P1-5: Unified check on fast-reuse path (catches disabled JDT.LS,
		// explicit custom executable path changes, and selection fingerprint changes!).
		snap, curSess, valErr := w.validateJDTLSOnUI(ctx, tree, nil, "", "", "")
		if valErr != nil {
			return nil, valErr
		}
		curFP := snap.jdtlsFingerprint()
		customExe := snap.explicitCustomPath("jdtls")
		exeMatches := curSess != nil && (customExe == "" || filepath.Clean(curSess.Executable()) == filepath.Clean(customExe))
		fpMatches := curSess != nil && tree.lsp.getJDTLSLastFingerprint() == curFP
		lombokMatches := curSess != nil && jdtlsSessionMatchesLombok(curSess, snap.lombokJAR)
		needsSetup := curSess == nil ||
			(bundleJar != "" && !jdtlsSessionHasBundle(curSess, bundleJar)) ||
			tree.lsp.hasPendingJDTLSTeardown() ||
			!exeMatches ||
			!fpMatches ||
			!lombokMatches
		if needsSetup {
			var reloadErr error
			jdtlsSess, reloadErr = w.ensureOrReloadJDTLSSession(ctx, tree, bundleJar)
			if reloadErr != nil {
				return nil, reloadErr
			}
			postSnap, _, postErr := w.validateJDTLSOnUI(ctx, tree, jdtlsSess, bundleJar, "", "")
			if postErr != nil {
				return nil, postErr
			}
			activeFP = postSnap.jdtlsFingerprint()
			activeExe = jdtlsSess.Executable()
		} else {
			jdtlsSess = curSess
			activeFP = curFP
			activeExe = curSess.Executable()
		}
	} else {
		jdtlsSess = tree.lsp.router.Session("jdtls")
	}

	if jdtlsSess == nil {
		return nil, errors.New("Eclipse JDT.LS session not found; enable Eclipse JDT.LS to use the managed java-debug OSGi bundle")
	}
	client, err := jdtlsSess.EnsureStarted(ctx)
	if err != nil {
		return nil, fmt.Errorf("start Eclipse JDT.LS for java-debug: %w", err)
	}
	// P1-5: Re-validate right after EnsureStarted (catches disable/config change during initialize!).
	if _, _, valErr := w.validateJDTLSOnUI(ctx, tree, jdtlsSess, bundleJar, activeFP, activeExe); valErr != nil {
		return nil, valErr
	}

	var rawResult json.RawMessage
	if err := client.ExecuteCommand(ctx, "vscode.java.startDebugSession", nil, &rawResult); err != nil {
		return nil, fmt.Errorf("jdtls vscode.java.startDebugSession failed: %w", err)
	}
	// P1-5: Re-validate right after ExecuteCommand (catches disable/config change during startDebugSession!).
	if _, _, valErr := w.validateJDTLSOnUI(ctx, tree, jdtlsSess, bundleJar, activeFP, activeExe); valErr != nil {
		return nil, valErr
	}

	port, err := parseJDTLSDebugSessionPort(rawResult)
	if err != nil {
		return nil, err
	}
	dapClient, err := dapclient.ConnectTCP(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	// Final guard after TCP dial so no live DAP client ever leaks after disable/revoke!
	if _, _, valErr := w.validateJDTLSOnUI(ctx, tree, jdtlsSess, bundleJar, activeFP, activeExe); valErr != nil {
		dapClient.Close()
		return nil, valErr
	}
	return dapClient, nil
}

// ensureJavaDocsSyncedToJDTLSSession must be called on the UI thread; it bumps
// w.lspRevision whenever any open Java tab has not yet synced to sess.InstanceID().
func (w *workbench) ensureJavaDocsSyncedToJDTLSSession(tree *projectTree, sess *lsp.Session) {
	if w == nil || tree == nil || tree.lsp == nil || sess == nil || w.lspRevision == nil {
		return
	}
	wantSuffix := fmt.Sprintf("#%d", sess.InstanceID())
	for _, tab := range w.projectTreeBuffers(tree) {
		if tab.disk == nil || tab.fileType != "java" {
			continue
		}
		uri := w.lspDocumentURI(tree, tab.path.Get())
		doc, ok := tree.lsp.openedDocs[uri]
		if !ok {
			w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
			return
		}
		if key := doc.serverKeyByID["jdtls"]; !strings.HasSuffix(key, wantSuffix) {
			w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
			return
		}
	}
}

// ensureOrReloadJDTLSSession coalesces concurrent JDT.LS reloads per project
// (P2-c), performs cold JDT.LS selection/resolution off the NSGo engine thread
// (P2-c), re-verifies live JDT.LS enabled/config fingerprint before every
// detach/attach/reuse (P1-01), persists old-session teardown completion on the
// project independent of single-request ctx (P2-03), unconditionally owns
// stopping any detached session at the exact detach site (P1-B), and ensures
// open Java tabs (including unsaved text) are re-synced via didOpen (P2-01).
func (w *workbench) ensureOrReloadJDTLSSession(ctx context.Context, tree *projectTree, bundleJar string) (*lsp.Session, error) {
	wantClean := ""
	if bundleJar != "" {
		wantClean = filepath.Clean(bundleJar)
	}

	// P2-c: Coalesce concurrent JDT.LS reloads per project.
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		tree.lsp.jdtlsReloadMu.Lock()
		inflight := tree.lsp.jdtlsReloadInflight
		if inflight != nil {
			tree.lsp.jdtlsReloadMu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-inflight.done:
			}
			// P2-03: Wait for any persisted teardown even if the earlier caller canceled.
			if err := tree.lsp.waitJDTLSTeardown(ctx); err != nil {
				return nil, err
			}
			if inflight.bundleJar == wantClean && inflight.err == nil && inflight.sess != nil {
				if cur := tree.lsp.router.Session("jdtls"); cur == inflight.sess && (bundleJar == "" || jdtlsSessionHasBundle(cur, bundleJar)) {
					// P1-01 & P2-01: Verify JDT.LS is still enabled and open Java docs synced.
					checkCh := make(chan error, 1)
					w.cx.Post(func() {
						if ctx.Err() != nil {
							checkCh <- ctx.Err()
							return
						}
						if w.disposed || w.cx.Disposed() || w.project.Get() != tree || tree.lsp == nil || !tree.trusted.Get() {
							checkCh <- errors.New("Eclipse JDT.LS cannot be started for an untrusted or closed project")
							return
						}
						if w.captureLSPSelectionSnapshot(tree, "java", "").isServerDisabled("jdtls") {
							checkCh <- errors.New("Eclipse JDT.LS is disabled; enable Eclipse JDT.LS to use java-debug")
							return
						}
						w.ensureJavaDocsSyncedToJDTLSSession(tree, cur)
						checkCh <- nil
					})
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case err := <-checkCh:
						if err != nil {
							return nil, err
						}
					}
					return cur, nil
				}
			}
			continue
		}
		flight := &jdtlsReloadFlight{
			bundleJar: wantClean,
			done:      make(chan struct{}),
		}
		tree.lsp.jdtlsReloadInflight = flight
		tree.lsp.jdtlsReloadMu.Unlock()

		sess, err := w.runJDTLSSetupOrReload(ctx, tree, bundleJar)
		flight.sess = sess
		flight.err = err
		tree.lsp.jdtlsReloadMu.Lock()
		if tree.lsp.jdtlsReloadInflight == flight {
			tree.lsp.jdtlsReloadInflight = nil
		}
		tree.lsp.jdtlsReloadMu.Unlock()
		close(flight.done)
		return sess, err
	}
}

func (w *workbench) runJDTLSSetupOrReload(ctx context.Context, tree *projectTree, bundleJar string) (*lsp.Session, error) {
	// P2-03: Always wait for any prior persisted old-session teardown before
	// proceeding, even if an earlier request's ctx was canceled mid-shutdown.
	if err := tree.lsp.waitJDTLSTeardown(ctx); err != nil {
		return nil, err
	}

	for attempt := 0; attempt < 4; attempt++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		// Phase 1 (UI thread, ZERO disk I/O / ZERO mgr.Resolve): capture lightweight
		// selection preferences snapshot + fingerprint, reject disabled JDT.LS, or
		// reuse an already-ready enabled session.
		type snapResult struct {
			readySess   *lsp.Session
			snap        lspSelectionSnapshot
			fingerprint string
			mgr         *toolchain.Manager
			err         error
		}
		snapDone := make(chan snapResult, 1)
		w.cx.Post(func() {
			if ctx.Err() != nil {
				snapDone <- snapResult{err: ctx.Err()}
				return
			}
			if w.disposed || w.cx.Disposed() || w.project.Get() != tree || tree.lsp == nil || !tree.trusted.Get() {
				snapDone <- snapResult{err: errors.New("Eclipse JDT.LS cannot be started for an untrusted or closed project")}
				return
			}
			snap := w.captureLSPSelectionSnapshot(tree, "java", "")
			if snap.isServerDisabled("jdtls") {
				snapDone <- snapResult{err: errors.New("Eclipse JDT.LS is disabled; enable Eclipse JDT.LS to use java-debug")}
				return
			}
			if curSess := tree.lsp.router.Session("jdtls"); curSess != nil &&
				(bundleJar == "" || jdtlsSessionHasBundle(curSess, bundleJar)) &&
				jdtlsSessionMatchesLombok(curSess, snap.lombokJAR) &&
				!tree.lsp.hasPendingJDTLSTeardown() &&
				tree.lsp.getJDTLSLastFingerprint() == snap.jdtlsFingerprint() &&
				(snap.explicitCustomPath("jdtls") == "" || filepath.Clean(curSess.Executable()) == filepath.Clean(snap.explicitCustomPath("jdtls"))) {
				w.ensureJavaDocsSyncedToJDTLSSession(tree, curSess)
				snapDone <- snapResult{readySess: curSess}
				return
			}
			snapDone <- snapResult{
				snap:        snap,
				fingerprint: snap.jdtlsFingerprint(),
				mgr:         w.toolchainManager(),
			}
		})
		var sRes snapResult
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case sRes = <-snapDone:
		}
		if sRes.err != nil {
			return nil, sRes.err
		}
		if sRes.readySess != nil {
			return sRes.readySess, nil
		}

		// Phase 2 (background goroutine, OFF NSGo engine thread): perform cold JDT.LS
		// binary resolution and Lombok agent detection without blocking UI callbacks!
		if w.onJDTLSResolveForTest != nil {
			w.onJDTLSResolveForTest()
		}
		_ = w.refreshProjectLombokSync(ctx, tree)
		plan := resolveLSPSelectionSnapshot(sRes.mgr, sRes.snap)
		var jdtlsEntry *lsp.SelectionEntry
		for i := range plan.Candidates {
			if plan.Candidates[i].Spec.ID == "jdtls" {
				e := plan.Candidates[i]
				if !e.Disabled && !e.Missing && e.Resolution.Path != "" {
					e.Active = true
					jdtlsEntry = &e
				}
				break
			}
		}
		if jdtlsEntry == nil {
			return nil, errors.New("Eclipse JDT.LS is not installed or is disabled; install or enable jdtls to use java-debug")
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		// Phase 3 (UI thread, strictly non-blocking): re-verify live selection &
		// disabled config (P1-01), then either attach fresh JDT.LS or detach stale
		// JDT.LS and persist its background teardown channel on tree.lsp (P1-B, P2-03).
		type detachResult struct {
			stopDone  chan struct{}
			reloadGen uint64
			newSess   *lsp.Session
			retry     bool
			err       error
		}
		detachDone := make(chan detachResult, 1)
		w.cx.Post(func() {
			if ctx.Err() != nil {
				detachDone <- detachResult{err: ctx.Err()}
				return
			}
			if w.disposed || w.cx.Disposed() || w.project.Get() != tree || tree.lsp == nil || !tree.trusted.Get() {
				detachDone <- detachResult{err: errors.New("Eclipse JDT.LS cannot be started for an untrusted or closed project")}
				return
			}
			// P1-01: Re-check live selection/disabled config before detaching, attaching, or reusing!
			liveSnap := w.captureLSPSelectionSnapshot(tree, "java", "")
			if liveSnap.isServerDisabled("jdtls") {
				detachDone <- detachResult{err: errors.New("Eclipse JDT.LS was disabled during reload; aborting java-debug launch")}
				return
			}
			if liveSnap.jdtlsFingerprint() != sRes.fingerprint {
				detachDone <- detachResult{retry: true}
				return
			}

			curSess := tree.lsp.router.Session("jdtls")
			curMatches := curSess != nil &&
				(bundleJar == "" || jdtlsSessionHasBundle(curSess, bundleJar)) &&
				jdtlsSessionMatchesLombok(curSess, liveSnap.lombokJAR) &&
				filepath.Clean(curSess.Executable()) == filepath.Clean(jdtlsEntry.Resolution.Path) &&
				!tree.lsp.hasPendingJDTLSTeardown()
			if curMatches {
				tree.lsp.setJDTLSLastFingerprint(sRes.fingerprint)
				w.ensureJavaDocsSyncedToJDTLSSession(tree, curSess)
				detachDone <- detachResult{newSess: curSess}
				return
			}
			if curSess != nil {
				gen := tree.lsp.jdtlsReloadGen.Add(1)
				detached := tree.lsp.router.DetachSession("jdtls")
				var stopDone chan struct{}
				if detached != nil {
					// P1-B, P2-03, P2-2 & P2-C: Unconditionally schedule background
					// Stop at the exact detach site AND bind the project-level
					// teardown barrier strictly to the REAL process-exit channel
					// from StopAsync (NOT the 5s JSON-RPC shutdown ctx timeout!).
					stopDone = tree.lsp.registerJDTLSTeardown(func() {
						stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
						defer stopCancel()
						<-detached.StopAsync(stopCtx)
					})
				} else {
					stopDone = make(chan struct{})
					close(stopDone)
				}
				detachDone <- detachResult{stopDone: stopDone, reloadGen: gen}
				return
			}
			reconcilePlan := lsp.SelectionPlan{
				LanguageID: "java",
				Primary:    jdtlsEntry,
				Candidates: []lsp.SelectionEntry{*jdtlsEntry},
			}
			w.reconcileLSPSessions(tree, reconcilePlan)
			newSess := tree.lsp.router.Session("jdtls")
			tree.lsp.setJDTLSLastFingerprint(sRes.fingerprint)
			w.ensureJavaDocsSyncedToJDTLSSession(tree, newSess)
			detachDone <- detachResult{newSess: newSess}
		})
		var dRes detachResult
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case dRes = <-detachDone:
		}
		if dRes.err != nil {
			return nil, dRes.err
		}
		if dRes.retry {
			continue
		}
		if dRes.stopDone == nil {
			return dRes.newSess, nil
		}

		// Phase 4 (background goroutine): wait for detached old JDT.LS to finish
		// stopping off the engine thread, then verify bundle version hasn't shifted.
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-dRes.stopDone:
		}
		if err := tree.lsp.waitJDTLSTeardown(ctx); err != nil {
			return nil, err
		}
		if bundleJar != "" {
			if latest := w.refreshJavaDebugBundleCacheInBackground(); latest != "" && filepath.Clean(latest) != filepath.Clean(bundleJar) {
				return nil, errors.New("java-debug plugin version changed during JDT.LS reload")
			}
		}

		// Phase 5 (UI thread, strictly non-blocking using pre-resolved jdtlsEntry):
		// re-verify project, trust, context, session generation, live JDT.LS
		// enabled/selection config (P1-01), and java-debug bundle version, then
		// attach replacement and ensure open Java tabs (including unsaved text)
		// are re-sent via didOpen (P2-01).
		type attachResult struct {
			newSess *lsp.Session
			retry   bool
			err     error
		}
		attachDone := make(chan attachResult, 1)
		reloadGen := dRes.reloadGen
		w.cx.Post(func() {
			if ctx.Err() != nil {
				attachDone <- attachResult{err: ctx.Err()}
				return
			}
			if w.disposed || w.cx.Disposed() || w.project.Get() != tree || tree.lsp == nil || !tree.trusted.Get() {
				attachDone <- attachResult{err: errors.New("Eclipse JDT.LS reload aborted: project closed or untrusted")}
				return
			}
			if tree.lsp.jdtlsReloadGen.Load() != reloadGen {
				attachDone <- attachResult{err: errors.New("Eclipse JDT.LS reload superseded by a newer reload")}
				return
			}
			// P1-01: Re-check live selection/disabled config before attaching replacement!
			liveSnap := w.captureLSPSelectionSnapshot(tree, "java", "")
			if liveSnap.isServerDisabled("jdtls") {
				attachDone <- attachResult{err: errors.New("Eclipse JDT.LS was disabled during shutdown; aborting reload")}
				return
			}
			if liveSnap.jdtlsFingerprint() != sRes.fingerprint {
				attachDone <- attachResult{retry: true}
				return
			}
			if bundleJar != "" {
				if cached := w.cachedJavaDebugBundleJAR(); cached != "" && filepath.Clean(cached) != filepath.Clean(bundleJar) {
					attachDone <- attachResult{err: errors.New("Eclipse JDT.LS reload aborted: java-debug bundle version changed")}
					return
				}
			}
			if curSess := tree.lsp.router.Session("jdtls"); curSess != nil {
				if (bundleJar == "" || jdtlsSessionHasBundle(curSess, bundleJar)) &&
					jdtlsSessionMatchesLombok(curSess, liveSnap.lombokJAR) &&
					filepath.Clean(curSess.Executable()) == filepath.Clean(jdtlsEntry.Resolution.Path) {
					tree.lsp.setJDTLSLastFingerprint(sRes.fingerprint)
					w.ensureJavaDocsSyncedToJDTLSSession(tree, curSess)
					attachDone <- attachResult{newSess: curSess}
					return
				}
				attachDone <- attachResult{err: errors.New("Eclipse JDT.LS session replaced concurrently without required config/bundle")}
				return
			}
			reconcilePlan := lsp.SelectionPlan{
				LanguageID: "java",
				Primary:    jdtlsEntry,
				Candidates: []lsp.SelectionEntry{*jdtlsEntry},
			}
			w.reconcileLSPSessions(tree, reconcilePlan)
			newSess := tree.lsp.router.Session("jdtls")
			tree.lsp.setJDTLSLastFingerprint(sRes.fingerprint)
			w.ensureJavaDocsSyncedToJDTLSSession(tree, newSess)
			attachDone <- attachResult{newSess: newSess}
		})
		var aRes attachResult
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case aRes = <-attachDone:
		}
		if aRes.err != nil {
			return nil, aRes.err
		}
		if aRes.retry {
			continue
		}
		return aRes.newSess, nil
	}
	return nil, errors.New("Eclipse JDT.LS selection config changed repeatedly during reload")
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
