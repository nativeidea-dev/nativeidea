package workbench

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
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
	remote     bool
	launch     godebug.PythonLaunch
	attach     godebug.PythonAttach
	factory    func(context.Context, godebug.PythonLaunch) (*godebug.Client, error)
	err        error
}

func (w *workbench) preparePythonDebugPlan(tree *projectTree, config goRunConfig) pythonDebugPlan {
	if isPythonRemoteConfig(config) {
		attachCfg, err := w.buildPythonDebugAttach(tree, config, tree.root.Path, godebug.Breakpoints{})
		return pythonDebugPlan{remote: true, attach: attachCfg, err: err}
	}
	launchCfg, err := w.buildPythonDebugLaunch(tree, config, godebug.Breakpoints{})
	return pythonDebugPlan{launch: launchCfg, factory: w.pythonDebugClientFactory, err: err}
}

func startPythonDebugClientFromPlan(ctx context.Context, plan pythonDebugPlan,
	root string, breakpoints godebug.Breakpoints, grace time.Duration) (*godebug.Client, func(context.Context) error, string, error) {
	if plan.err != nil {
		return nil, nil, "", plan.err
	}
	if plan.remote {
		attachCfg := plan.attach
		attachCfg.Breakpoints = breakpoints
		if attachCfg.LocalRoot == "" {
			attachCfg.LocalRoot = root
		}
		address := net.JoinHostPort(attachCfg.Host, strconv.Itoa(attachCfg.Port))
		if attachCfg.Listen {
			client, err := godebug.StartDebugpyAdapter(ctx, attachCfg.Python, attachCfg.Directory, attachCfg.Environment, grace)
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
		client, err = godebug.StartDebugpyAdapter(ctx, launchCfg.Python, launchCfg.Directory, launchCfg.Environment, grace)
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
