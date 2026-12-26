package workbench

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) buildPythonDebugLaunch(tree *projectTree, config goRunConfig, breakpoints godebug.Breakpoints) (godebug.PythonLaunch, error) {
	if tree == nil || tree.root == nil {
		return godebug.PythonLaunch{}, errors.New("no project open")
	}
	if err := tree.root.RequireTrust(); err != nil {
		return godebug.PythonLaunch{}, err
	}
	stepping := w.effectiveDebuggerSteppingPreferences(tree.root.Path)
	pyDebug := w.effectivePythonDebuggerPreferences(tree.root.Path)

	launch := godebug.PythonLaunch{
		JustMyCode:  stepping.SkipLibraryCode,
		SubProcess:  pyDebug.AttachSubprocess,
		Gevent:      pyDebug.Gevent,
		Django:      config.TypeID == "django-server" || config.TypeID == "django-test",
		Jinja:       config.TypeID == "flask" || config.TypeID == "fastapi",
		StopOnEntry: false,
		Breakpoints: breakpoints,
	}
	// Automatically enable Django / Jinja2 template debugging when template breakpoints exist.
	for bpFile := range w.breakpoints.Get()[tree.root.Path] {
		if workspace.IsPythonTemplateFile(bpFile) {
			_, dj, jj := workspace.PythonTemplateDAPMapping(tree.root.Path, bpFile, config.TypeID)
			if dj {
				launch.Django = true
			}
			if jj {
				launch.Jinja = true
			}
		}
	}
	// When debugging Django/Flask/FastAPI servers, disable reloader so debugpy stays attached.
	if config.TypeID == "django-server" || config.TypeID == "flask" || config.TypeID == "fastapi" {
		config.PythonFrameworkNoReload = true
	}

	if isPythonTestConfig(config) {
		task, err := w.buildPythonTestTask(tree, config, nil)
		if err != nil {
			return godebug.PythonLaunch{}, err
		}
		spec, err := tree.root.BuildPythonTestCommand(task)
		if err != nil {
			return godebug.PythonLaunch{}, err
		}
		// BuildPythonTestCommand always yields ["-m", "pytest"|"unittest", ...args]
		if len(spec.Args) >= 2 && spec.Args[0] == "-m" {
			launch.Module = spec.Args[1]
			launch.Arguments = spec.Args[2:]
		} else {
			launch.Module = pythonTestRunnerForConfig(config)
			launch.Arguments = spec.Args
		}
		launch.Python = spec.Executable
		launch.Directory = spec.Dir
		launch.Environment = spec.Env
		return launch, nil
	}

	task, err := w.buildPythonRunTask(tree, config)
	if err != nil {
		return godebug.PythonLaunch{}, err
	}
	spec, err := tree.root.BuildPythonRunCommand(task)
	if err != nil {
		return godebug.PythonLaunch{}, err
	}
	launch.Python = spec.Executable
	launch.Directory = spec.Dir
	launch.Environment = spec.Env
	if len(spec.Args) >= 2 && spec.Args[0] == "-m" {
		launch.Module = spec.Args[1]
		launch.Arguments = spec.Args[2:]
	} else if len(spec.Args) >= 1 {
		program := spec.Args[0]
		if !filepath.IsAbs(program) {
			program = filepath.Join(spec.Dir, program)
		}
		launch.Program = filepath.Clean(program)
		launch.Arguments = spec.Args[1:]
	}
	return launch, nil
}

func (w *workbench) buildPythonDebugAttach(tree *projectTree, config goRunConfig, root string, breakpoints godebug.Breakpoints) (godebug.PythonAttach, error) {
	if tree == nil || tree.root == nil {
		return godebug.PythonAttach{}, errors.New("no project open")
	}
	if err := tree.root.RequireTrust(); err != nil {
		return godebug.PythonAttach{}, err
	}
	port, err := strconv.Atoi(strings.TrimSpace(config.RemotePort))
	if err != nil || port <= 0 || port > 65535 {
		return godebug.PythonAttach{}, errors.New("invalid remote debug port")
	}
	stepping := w.effectiveDebuggerSteppingPreferences(tree.root.Path)
	pyDebug := w.effectivePythonDebuggerPreferences(tree.root.Path)
	localRoot := root
	if strings.TrimSpace(config.LocalRoot) != "" {
		localRoot = filepath.Join(root, strings.TrimSpace(config.LocalRoot))
	}
	attach := godebug.PythonAttach{
		Host:        strings.TrimSpace(config.RemoteHost),
		Port:        port,
		Listen:      isPythonDebugServerConfig(config),
		LocalRoot:   localRoot,
		RemoteRoot:  strings.TrimSpace(config.RemoteRoot),
		JustMyCode:  stepping.SkipLibraryCode,
		SubProcess:  pyDebug.AttachSubprocess,
		Gevent:      pyDebug.Gevent,
		Breakpoints: breakpoints,
	}
	if attach.Listen {
		interp, interpErr := w.resolvePythonConfigInterpreter(tree, config)
		if interpErr != nil {
			return godebug.PythonAttach{}, interpErr
		}
		attach.Python = interp.Path
		attach.Directory = resolveConfigWorkingDir(tree.root.Path, config.WorkingDirectory)
		attach.Environment = workspace.BuildPythonEnvironment(nil, tree.root.Path, interp.Path, interp.VenvRoot, w.effectivePythonExtraPaths(tree.root.Path), nil)
	}
	for bpFile := range w.breakpoints.Get()[tree.root.Path] {
		if workspace.IsPythonTemplateFile(bpFile) {
			_, dj, jj := workspace.PythonTemplateDAPMapping(tree.root.Path, bpFile, config.TypeID)
			if dj {
				attach.Django = true
			}
			if jj {
				attach.Jinja = true
			}
		}
	}
	return attach, nil
}

// pythonDebugPlan captures all UI/preference state on the NSGo engine goroutine
// before spawning any background process or network I/O.
type pythonDebugPlan struct {
	remote           bool
	launch           godebug.PythonLaunch
	attach           godebug.PythonAttach
	factory          func(context.Context, godebug.PythonLaunch) (*godebug.Client, error)
	mgr              *toolchain.Manager
	managedToolsDir  string
	globalCustomPath string
	projCustomPath   string
	projectRoot      string
	err              error
}

func (w *workbench) preparePythonDebugPlan(tree *projectTree, config goRunConfig) pythonDebugPlan {
	mgr := w.toolchainManager()
	root := ""
	if tree != nil && tree.root != nil {
		root = tree.root.Path
	}
	globalCustom, projCustom := w.debuggerAdapterCustomPaths(root, "debugpy")
	if isPythonRemoteConfig(config) {
		attachCfg, err := w.buildPythonDebugAttach(tree, config, root, godebug.Breakpoints{})
		return pythonDebugPlan{
			remote:           true,
			attach:           attachCfg,
			mgr:              mgr,
			managedToolsDir:  mgr.ToolsDir(),
			globalCustomPath: globalCustom,
			projCustomPath:   projCustom,
			projectRoot:      root,
			err:              err,
		}
	}
	launchCfg, err := w.buildPythonDebugLaunch(tree, config, godebug.Breakpoints{})
	return pythonDebugPlan{
		launch:           launchCfg,
		factory:          w.pythonDebugClientFactory,
		mgr:              mgr,
		managedToolsDir:  mgr.ToolsDir(),
		globalCustomPath: globalCustom,
		projCustomPath:   projCustom,
		projectRoot:      root,
		err:              err,
	}
}

// resolveDebugpyAdapter resolves a debugpy adapter off the UI goroutine while
// preserving strict provenance and priority order:
//  1. SourceCustom (project/global explicit custom path)
//  2. SourceProjectEnv (e.g. .venv/bin/debugpy or .venv/bin/python with debugpy)
//  3. SourceSystemPATH (isolated PATH excluding third-party IDE directories)
//  4. SourceIDEManaged (NativeIDEA managed debugpy venv/launcher fallback)
//
// Note: resolveAndAcquireDebugpyLauncher checks targetPython for debugpy right
// after SourceCustom (priority #2 overall) before falling back to #3/#4/#5.
func resolveDebugpyAdapter(plan pythonDebugPlan) (adapterPython, adapterCmd, version string, source toolchain.Source, found bool) {
	adapterPy, adapterCmd, version, source, release, found := resolveAndAcquireDebugpyAdapter(plan)
	if release != nil {
		release()
	}
	return adapterPy, adapterCmd, version, source, found
}

// resolveAndAcquireDebugpyAdapter atomically resolves debugpy following strict
// priority order (Custom -> ProjectEnv -> isolated SystemPATH -> IDE-managed)
// and holds a shared-directory version reference whenever SourceIDEManaged is
// selected.
func resolveAndAcquireDebugpyAdapter(plan pythonDebugPlan) (adapterPython, adapterCmd, version string, source toolchain.Source, release func(), found bool) {
	return resolveAndAcquireDebugpyLauncher(context.Background(), plan, "")
}

// resolveAndAcquireDebugpyLauncher atomically resolves the debugpy launcher
// following strict priority order:
//  1. Explicit custom config path (SourceCustom)
//  2. Target Python interpreter when it already has the debugpy module installed
//  3. Project virtualenv (ProjectEnvRelPaths binary via Manager.FindInProjectEnv
//     or venv python with debugpy module installed)
//  4. Isolated System PATH (LookPathFiltered)
//  5. NativeIDEA IDE-managed tool fallback (atomically acquired inside coord.ioMu)
func resolveAndAcquireDebugpyLauncher(ctx context.Context, plan pythonDebugPlan, targetPython string) (adapterPython, adapterCmd, version string, source toolchain.Source, release func(), found bool) {
	noop := func() {}
	if plan.mgr == nil {
		return "", "", "", toolchain.SourceNone, noop, false
	}
	spec, ok := toolchain.LookupSpec("debugpy")
	if !ok {
		return "", "", "", toolchain.SourceNone, noop, false
	}
	if ctx == nil {
		ctx = context.Background()
	}

	isExecFile := func(p string) bool {
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			return false
		}
		if runtime.GOOS == "windows" {
			return true
		}
		return info.Mode()&0o111 != 0
	}

	pythonNames := []string{"python", "python3"}
	if runtime.GOOS == "windows" {
		pythonNames = []string{"python.exe", "python"}
	}

	launcherFromPath := func(exePath, ver string, src toolchain.Source, rel func()) (string, string, string, toolchain.Source, func(), bool) {
		if exePath == "" || toolchain.IsThirdPartyIDEToolPath(exePath, plan.managedToolsDir) {
			if rel != nil {
				rel()
			}
			return "", "", "", toolchain.SourceNone, noop, false
		}
		dir := filepath.Dir(exePath)
		if src == toolchain.SourceIDEManaged || src == toolchain.SourceProjectEnv {
			if !toolchain.IsThirdPartyIDEToolPath(dir, plan.managedToolsDir) {
				for _, name := range pythonNames {
					cand := filepath.Join(dir, name)
					if !isExecFile(cand) || toolchain.IsThirdPartyIDEToolPath(cand, plan.managedToolsDir) {
						continue
					}
					// P2-a: Verify the sibling python interpreter actually runs and
					// imports debugpy before preferring it over .venv/bin/debugpy.
					if hasMod, _ := workspace.PythonModuleExists(ctx, cand, "debugpy", true); hasMod {
						return cand, "", ver, src, rel, true
					}
				}
			}
		}
		return "", exePath, ver, src, rel, true
	}

	// 1. Explicit custom path (project or global).
	if strings.TrimSpace(plan.projCustomPath) != "" || strings.TrimSpace(plan.globalCustomPath) != "" {
		res := plan.mgr.Resolve(spec, toolchain.ResolveOptions{
			Mode:              toolchain.ModeCustom,
			ProjectRoot:       plan.projectRoot,
			GlobalCustomPath:  plan.globalCustomPath,
			ProjectCustomPath: plan.projCustomPath,
		})
		if res.Found && res.Path != "" {
			ver, rel := plan.mgr.AcquireForPath("debugpy", res.Path)
			return launcherFromPath(res.Path, ver, toolchain.SourceCustom, rel)
		}
	}

	// 2. Target Python interpreter if it already has the debugpy module.
	targetPython = strings.TrimSpace(targetPython)
	if targetPython != "" && !toolchain.IsThirdPartyIDEToolPath(targetPython, plan.managedToolsDir) {
		if hasMod, _ := workspace.PythonModuleExists(ctx, targetPython, "debugpy", true); hasMod {
			return targetPython, "", "", toolchain.SourceNone, noop, true
		}
	}

	// 3. Project environment (.venv/bin/debugpy, .venv/Scripts/debugpy.exe, or
	//    a project virtualenv Python with debugpy module installed).
	if plan.projectRoot != "" {
		if cand, _ := plan.mgr.FindInProjectEnv(plan.projectRoot, spec); cand != "" {
			return launcherFromPath(cand, "", toolchain.SourceProjectEnv, noop)
		}
		cleanTarget := ""
		if targetPython != "" {
			cleanTarget = filepath.Clean(targetPython)
		}
		for _, relDir := range spec.ProjectEnvRelPaths {
			dir := filepath.Join(plan.projectRoot, filepath.FromSlash(relDir))
			if toolchain.IsThirdPartyIDEToolPath(dir, plan.managedToolsDir) {
				continue
			}
			for _, name := range pythonNames {
				pyCand := filepath.Join(dir, name)
				if cleanTarget != "" && filepath.Clean(pyCand) == cleanTarget {
					continue
				}
				if !isExecFile(pyCand) || toolchain.IsThirdPartyIDEToolPath(pyCand, plan.managedToolsDir) {
					continue
				}
				if hasMod, _ := workspace.PythonModuleExists(ctx, pyCand, "debugpy", true); hasMod {
					return pyCand, "", "", toolchain.SourceProjectEnv, noop, true
				}
			}
		}
	}

	// 4. Isolated System PATH (takes priority over IDE-managed fallback!).
	if pathBin, err := plan.mgr.LookPathFiltered(spec.BinaryName); err == nil && pathBin != "" {
		return launcherFromPath(pathBin, "", toolchain.SourceSystemPATH, noop)
	}

	// 5. NativeIDEA IDE-managed fallback (atomically acquired inside coord.ioMu).
	res, rel := plan.mgr.ResolveAndAcquire(spec, toolchain.ResolveOptions{
		Mode:        toolchain.ModeManagedOnly,
		ProjectRoot: plan.projectRoot,
	})
	if res.Found && res.Path != "" {
		return launcherFromPath(res.Path, res.Version, toolchain.SourceIDEManaged, rel)
	}
	rel()
	return "", "", "", toolchain.SourceNone, noop, false
}

// resolveManagedDebugpyAdapter resolves NativeIDEA's managed debugpy adapter.
func resolveManagedDebugpyAdapter(plan pythonDebugPlan) (adapterPython, adapterCmd, version string, isManaged bool) {
	py, cmd, ver, src, ok := resolveDebugpyAdapter(plan)
	if !ok || src != toolchain.SourceIDEManaged {
		return "", "", "", false
	}
	return py, cmd, ver, true
}

type preResolvedDebugpy struct {
	set        bool
	adapterPy  string
	adapterCmd string
}

func startPythonDebugClientFromPlan(ctx context.Context, plan pythonDebugPlan,
	root string, breakpoints godebug.Breakpoints, grace time.Duration) (*godebug.Client, func(context.Context) error, string, error) {
	return startPythonDebugClientFromPlanWithAdapter(ctx, plan, root, breakpoints, grace, preResolvedDebugpy{})
}

func startPythonDebugClientFromPlanWithAdapter(ctx context.Context, plan pythonDebugPlan,
	root string, breakpoints godebug.Breakpoints, grace time.Duration, pre preResolvedDebugpy) (*godebug.Client, func(context.Context) error, string, error) {
	if plan.err != nil {
		return nil, nil, "", plan.err
	}
	adapterEnv := func(base []string) []string {
		return toolchain.MergeAndCleanEnv(os.Environ(), base, plan.managedToolsDir)
	}
	// selectDebugpyLauncher respects strict priority:
	//  1. Explicit user custom path (SourceCustom)
	//  2. Project target Python if it already has debugpy installed
	//  3. Project-env / isolated System PATH debugpy (SourceProjectEnv / SourceSystemPATH)
	//  4. NativeIDEA managed debugpy venv/launcher fallback (SourceIDEManaged)
	selectDebugpyLauncher := func(targetPython string) (adapterPy, adapterCmd string) {
		if pre.set {
			return pre.adapterPy, pre.adapterCmd
		}
		resPy, resCmd, _, _, rel, found := resolveAndAcquireDebugpyLauncher(ctx, plan, targetPython)
		if rel != nil {
			rel()
		}
		if found {
			return resPy, resCmd
		}
		return targetPython, ""
	}
	if plan.remote {
		attachCfg := plan.attach
		attachCfg.Breakpoints = breakpoints
		if attachCfg.LocalRoot == "" {
			attachCfg.LocalRoot = root
		}
		address := net.JoinHostPort(attachCfg.Host, strconv.Itoa(attachCfg.Port))
		if attachCfg.Listen {
			adapterPy, adapterCmd := selectDebugpyLauncher(attachCfg.Python)
			var (
				client *godebug.Client
				err    error
			)
			if adapterCmd != "" {
				attachCfg.AdapterCommand = adapterCmd
				client, err = godebug.StartDebugpyAdapterCommand(ctx, adapterCmd, nil, attachCfg.Directory, adapterEnv(attachCfg.Environment), grace)
			} else {
				attachCfg.AdapterPython = adapterPy
				client, err = godebug.StartDebugpyAdapter(ctx, adapterPy, attachCfg.Directory, adapterEnv(attachCfg.Environment), grace)
			}
			if err != nil {
				return nil, nil, "", err
			}
			banner := "Python Debug Server listening on " + address + " (waiting for debugpy.connect)\n"
			return client, func(setupCtx context.Context) error {
				return client.AttachPython(setupCtx, attachCfg)
			}, banner, nil
		}
		client, err := godebug.ConnectRemote(ctx, address)
		if err != nil {
			return nil, nil, "", err
		}
		banner := "Connecting to debugpy at " + address + "\n"
		return client, func(setupCtx context.Context) error {
			return client.AttachPython(setupCtx, attachCfg)
		}, banner, nil
	}

	launchCfg := plan.launch
	launchCfg.Breakpoints = breakpoints
	var client *godebug.Client
	var err error
	if plan.factory != nil {
		client, err = plan.factory(ctx, launchCfg)
	} else {
		adapterPy, adapterCmd := selectDebugpyLauncher(launchCfg.Python)
		if adapterCmd != "" {
			launchCfg.AdapterCommand = adapterCmd
			client, err = godebug.StartDebugpyAdapterCommand(ctx, adapterCmd, nil, launchCfg.Directory, adapterEnv(launchCfg.Environment), grace)
		} else {
			if adapterPy != launchCfg.Python {
				launchCfg.AdapterPython = adapterPy
			}
			client, err = godebug.StartDebugpyAdapter(ctx, adapterPy, launchCfg.Directory, adapterEnv(launchCfg.Environment), grace)
		}
	}
	if err != nil {
		return nil, nil, "", err
	}
	target := launchCfg.Program
	if launchCfg.Module != "" {
		target = "-m " + launchCfg.Module
	}
	banner := launchCfg.Python + " -m debugpy " + target + "\n"
	return client, func(setupCtx context.Context) error {
		return client.LaunchPython(setupCtx, launchCfg)
	}, banner, nil
}

func (w *workbench) debugpyMissingBanner(cx *core.Scope, tree *projectTree, session *goDebugSession) core.Node {
	tr := locales.For(cx)
	installing := core.NewSignal(cx, false)
	installMessage := core.NewSignal(cx, "")
	installFailed := core.NewSignal(cx, false)
	return core.Show{
		When: func() bool { return session.missingDebugpy != nil && session.missingDebugpy.Get() != "" },
		Then: func(cx *core.Scope) core.Node {
			interpreter := session.missingDebugpy.Get()
			installBtn := ui.Button{
				TestID:   "debug.debugpy.install",
				TextFunc: tr.DebugpyInstallAction,
				Variant:  ui.ButtonPrimary,
				Size:     ui.SizeSmall,
				Disabled: func() bool { return installing.Get() || !tree.trusted.Get() },
				OnPress: func() {
					if installing.Get() || !tree.trusted.Get() {
						return
					}
					installing.Set(true)
					installFailed.Set(false)
					installMessage.Set(tr.DebugpyInstalling())
					ctx := tree.tools
					if ctx == nil {
						ctx = w.workbenchContext()
					}
					go func() {
						out, err := workspace.InstallPythonPackage(ctx, interpreter, "debugpy", true)
						cx.Post(func() {
							installing.Set(false)
							if err != nil {
								installFailed.Set(true)
								msg := err.Error()
								if out != "" {
									msg = out
								}
								installMessage.Set(msg)
								return
							}
							installFailed.Set(false)
							installMessage.Set(tr.DebugpyInstallSucceeded())
							session.missingDebugpy.Set("")
							session.appendOutput([]runOutput{{stream: workspace.GoSystem, text: "\n" + tr.DebugpyInstallSucceeded() + "\n"}})
						})
					}()
				},
			}
			settingsBtn := ui.Button{
				TestID:   "debug.debugpy.settings",
				TextFunc: tr.DebugpyOpenPythonSettings,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				OnPress:  func() { w.showSettingsPage(pythonDependenciesSettingsPage) },
			}
			return core.View{
				TestID: "debug.debugpy.missing",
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
					core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: []core.Node{
						icons.View(icons.Warning, 15, role(cx, "warning")),
						core.Text{
							Content: tr.DebugpyMissingMessage(interpreter),
							Style:   fill.Merge(core.Style{MinWidth: core.Pt(180)}),
							StyleFunc: func() core.Style {
								return w.textStyle(bodySize)
							},
						},
						installBtn,
						settingsBtn,
					}},
					core.Show{When: func() bool { return installMessage.Get() != "" }, Then: func(cx *core.Scope) core.Node {
						return core.Text{
							TestID:      "debug.debugpy.installStatus",
							ContentFunc: installMessage.Get,
							Style:       core.Style{FontSize: labelSize},
							StyleFunc: func() core.Style {
								if installFailed.Get() {
									return core.Style{Color: cx.Palette().Danger}
								}
								return core.Style{Color: role(cx, "textMuted")()}
							},
						}
					}},
				},
			}
		},
	}
}
