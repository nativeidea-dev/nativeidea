package workbench

import (
	"bufio"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/procutil"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	tomcatDetailTabServer        = "server"
	tomcatDetailTabDeployment    = "deployment"
	tomcatDetailTabConfiguration = "configuration"
)

type tomcatRuntimeState struct {
	console   executionConsole
	activeTab *core.Signal[string]
	running   *core.Signal[bool]
	status    *core.Signal[string]
	errText   *core.Signal[string]
	runID     uint64
	cancel    context.CancelFunc
}

func newTomcatRuntimeState(cx *core.Scope) *tomcatRuntimeState {
	return &tomcatRuntimeState{
		console:   newExecutionConsole(cx),
		activeTab: core.NewSignal(cx, tomcatDetailTabConfiguration),
		running:   core.NewSignal(cx, false),
		status:    core.NewSignal(cx, ""),
		errText:   core.NewSignal(cx, ""),
	}
}

func (s *projectServices) tomcatRuntime(cx *core.Scope, tomcatID string) *tomcatRuntimeState {
	if s == nil {
		return nil
	}
	if tomcatID == "" {
		tomcatID = "tomcat-default"
	}
	if s.tomcatRuntimes == nil {
		s.tomcatRuntimes = make(map[string]*tomcatRuntimeState)
	}
	if rt, ok := s.tomcatRuntimes[tomcatID]; ok && rt != nil {
		return rt
	}
	rt := newTomcatRuntimeState(cx)
	s.tomcatRuntimes[tomcatID] = rt
	return rt
}

func tomcatConfigFromRunConfig(cfg goRunConfig) workspace.TomcatConfig {
	port := 8080
	if p, err := strconv.Atoi(strings.TrimSpace(cfg.Params["httpPort"])); err == nil && p > 0 && p <= 65535 {
		port = p
	}
	env, _ := parseRunEnvironment(cfg.GenericEnvironment)
	return workspace.TomcatConfig{
		ID:                firstNonEmpty(cfg.ID, cfg.Name),
		Name:              firstNonEmpty(cfg.Name, "Tomcat"),
		CatalinaHome:      strings.TrimSpace(cfg.Params["tomcatHome"]),
		Port:              port,
		ArtifactPath:      strings.TrimSpace(cfg.Params["deploymentPath"]),
		ContextPath:       strings.TrimSpace(cfg.Params["contextPath"]),
		BeforeLaunchTool:  strings.TrimSpace(cfg.Params["beforeLaunchTool"]),
		BeforeLaunchGoals: strings.TrimSpace(cfg.Params["beforeLaunchGoals"]),
		Env:               env,
	}
}

func runConfigFromTomcatConfig(tc workspace.TomcatConfig, existing *goRunConfig) goRunConfig {
	var rc goRunConfig
	if existing != nil {
		rc = cloneRunConfig(*existing)
	}
	rc.ID = firstNonEmpty(tc.ID, rc.ID, "tomcat-"+rand.Text()[:6])
	rc.Name = firstNonEmpty(tc.Name, rc.Name, "Tomcat Local")
	rc.TypeID = "tomcat"
	params := maps.Clone(rc.Params)
	if params == nil {
		if spec := runConfigSchemaRegistry["tomcat"]; spec != nil && spec.DefaultParams != nil {
			params = spec.DefaultParams()
		} else {
			params = make(map[string]string)
		}
	}
	params["tomcatHome"] = tc.CatalinaHome
	port := tc.Port
	if port <= 0 {
		port = 8080
	}
	params["httpPort"] = strconv.Itoa(port)
	params["deploymentPath"] = tc.ArtifactPath
	if tc.ArtifactPath != "" && (params["deployment"] == "" || params["deployment"] == "artifact") {
		params["deployment"] = "war"
	}
	params["contextPath"] = tc.ContextPath
	params["beforeLaunchTool"] = tc.BeforeLaunchTool
	params["beforeLaunchGoals"] = tc.BeforeLaunchGoals
	rc.Params = params
	if spec := runConfigSchemaRegistry["tomcat"]; spec != nil && spec.Apply != nil {
		spec.Apply(&rc, params)
	}
	return rc
}

// projectTomcatConfigs returns persisted TypeID=="tomcat" run configurations from the project.
func (w *workbench) projectTomcatConfigs(tree *projectTree) []workspace.TomcatConfig {
	if tree == nil {
		return nil
	}
	var out []workspace.TomcatConfig
	seen := make(map[string]bool)
	for _, cfg := range w.runConfigs(tree).Items {
		if runConfigEffectiveTypeID(cfg) != "tomcat" {
			continue
		}
		tc := tomcatConfigFromRunConfig(cfg)
		if tc.ID == "" || seen[tc.ID] {
			continue
		}
		seen[tc.ID] = true
		out = append(out, tc)
	}
	return out
}

func (w *workbench) upsertProjectRunConfig(tree *projectTree, cfg goRunConfig) {
	if tree == nil || cfg.ID == "" {
		return
	}
	configs := w.runConfigs(tree)
	items := slices.Clone(configs.Items)
	replaced := false
	for i := range items {
		if items[i].ID == cfg.ID {
			items[i] = cloneRunConfig(cfg)
			replaced = true
			break
		}
	}
	if !replaced {
		items = append(items, cloneRunConfig(cfg))
	}
	configs.Items = items
	w.storeRunConfigs(tree, configs)
}

func (w *workbench) addTomcatConfigAndSelect(tree *projectTree) {
	if tree == nil || tree.services == nil {
		return
	}
	svc := tree.services
	id := "tomcat-" + rand.Text()[:6]
	existing := w.projectTomcatConfigs(tree)
	name := "Tomcat Local"
	if len(existing) > 0 {
		name = fmt.Sprintf("Tomcat %d", len(existing)+1)
	}
	tc := workspace.TomcatConfig{
		ID:                id,
		Name:              name,
		Port:              8080,
		BeforeLaunchTool:  "maven",
		BeforeLaunchGoals: "package",
	}
	rc := runConfigFromTomcatConfig(tc, nil)
	if !slices.Contains(w.servicesConfigTypes(tree), "tomcat") {
		w.toggleServicesConfigType(tree, "tomcat")
	}
	w.upsertProjectRunConfig(tree, rc)
	svc.unhideConfig(id)
	svc.expandGroup(servicesGroupTomcat)
	svc.tomcatSelected.Set(id)
	svc.selectNode(servicesTomcatPref + id)
	svc.bumpRevision()
}

func (w *workbench) selectedTomcatConfig(tree *projectTree) (workspace.TomcatConfig, int) {
	if tree == nil || tree.services == nil {
		return workspace.TomcatConfig{}, -1
	}
	svc := tree.services
	id := svc.tomcatSelected.Get()
	configs := w.projectTomcatConfigs(tree)
	for i, c := range configs {
		if c.ID == id {
			return c, i
		}
	}
	if len(configs) > 0 {
		return configs[0], 0
	}
	return workspace.TomcatConfig{}, -1
}

func (w *workbench) updateSelectedTomcat(tree *projectTree, mutate func(*workspace.TomcatConfig)) {
	if tree == nil || tree.services == nil {
		return
	}
	tc, idx := w.selectedTomcatConfig(tree)
	if idx < 0 {
		return
	}
	mutate(&tc)
	var existing *goRunConfig
	if found, ok := w.findRunConfigByID(tree, tc.ID); ok && runConfigEffectiveTypeID(found) == "tomcat" {
		existing = &found
	}
	rc := runConfigFromTomcatConfig(tc, existing)
	w.upsertProjectRunConfig(tree, rc)
	tree.services.tomcatSelected.Set(tc.ID)
	tree.services.bumpRevision()
}

func (w *workbench) startTomcatServer(tree *projectTree, redeploy bool) {
	if tree == nil || tree.services == nil {
		return
	}
	svc := tree.services
	cfg, idx := w.selectedTomcatConfig(tree)
	if idx < 0 {
		return
	}
	rt := svc.tomcatRuntime(w.cx, cfg.ID)
	if err := w.checkServiceTrust(tree, tree.trusted.GetUntracked()); err != nil {
		svc.tomcatError.Set(err.Error())
		rt.errText.Set(err.Error())
		return
	}
	if tree.tools == nil {
		return
	}

	if rt.cancel != nil && (redeploy || rt.running.GetUntracked()) {
		rt.cancel()
		rt.cancel = nil
	}
	rt.runID++
	runID := rt.runID
	ctx, cancel := context.WithCancel(tree.tools)
	rt.cancel = cancel
	svc.tomcatError.Set("")
	rt.errText.Set("")
	rt.running.Set(true)
	rt.console.output.Set(nil)
	if rt.console.activeLinkIndex != nil {
		rt.console.activeLinkIndex.Set(-1)
	}
	rt.activeTab.Set(tomcatDetailTabServer)
	startingMsg := locales.For(w.cx).ServicesTomcatStarting(cfg.Name)
	svc.tomcatStatus.Set(startingMsg)
	rt.status.Set(startingMsg)
	svc.bumpRevision()

	rootPath := tree.root.Path
	mvnPrefs := w.effectiveMavenExecutionSettings(rootPath)
	mvnPrefs.RunnerJRE = w.effectiveJavaJDKForRoot(rootPath, mvnPrefs.RunnerJRE)
	gradleSettings := w.effectiveGradleExecutionSettings(rootPath)
	jdkHome := w.effectiveJavaJDKForRoot(rootPath, mvnPrefs.RunnerJRE)
	encoding := w.effectiveConsolePreferences(rootPath).Encoding

	appendLog := func(stream workspace.GoOutputStream, line string) {
		w.cx.Post(func() {
			if (tree.ctx != nil && tree.ctx.Err() != nil) || rt.runID != runID {
				return
			}
			rt.console.appendOutput([]runOutput{{stream: stream, text: line + "\n"}})
		})
	}

	go func() {
		defer func() {
			w.cx.Post(func() {
				if (tree.ctx == nil || tree.ctx.Err() == nil) && rt.runID == runID {
					rt.running.Set(false)
					rt.cancel = nil
					svc.bumpRevision()
				}
			})
		}()

		if exe, args, err := workspace.BuildTomcatBeforeLaunchCommand(cfg, rootPath); err != nil {
			w.cx.Post(func() {
				if (tree.ctx == nil || tree.ctx.Err() == nil) && rt.runID == runID {
					msg := w.reason(err)
					svc.tomcatError.Set(msg)
					rt.errText.Set(msg)
				}
			})
			return
		} else if exe != "" {
			tool := strings.ToLower(strings.TrimSpace(cfg.BeforeLaunchTool))
			emitLog := func(ev workspace.GoEvent) {
				if text := strings.TrimRight(ev.Output, "\r\n"); text != "" {
					appendLog(ev.Stream, text)
				}
			}
			var buildErr error
			switch tool {
			case "maven":
				buildErr = tree.root.RunMaven(ctx, mvnPrefs, exe, args, ".", cfg.Env, encoding, emitLog)
			case "gradle":
				buildErr = tree.root.RunGradle(ctx, gradleSettings, exe, args, ".", cfg.Env, encoding, emitLog)
			default:
				appendLog(workspace.GoSystem, "$ "+exe+" "+strings.Join(args, " "))
				buildCmd := procutil.CommandContext(ctx, exe, args...)
				workspace.UseProcessGroup(buildCmd)
				buildCmd.WaitDelay = 2 * time.Second
				buildCmd.Dir = rootPath
				buildCmd.Env = workspace.EnrichSubprocessEnv(os.Environ(), cfg.Env, workspace.SubprocessEnvOptions{PreferredJDKHome: jdkHome})
				out, err := buildCmd.CombinedOutput()
				if len(out) > 0 {
					appendLog(workspace.GoStdout, strings.TrimSpace(string(out)))
				}
				buildErr = err
			}
			if buildErr != nil {
				w.cx.Post(func() {
					if (tree.ctx == nil || tree.ctx.Err() == nil) && rt.runID == runID {
						msg := w.reason(buildErr)
						svc.tomcatError.Set(msg)
						rt.errText.Set(msg)
					}
				})
				return
			}
		}

		if strings.TrimSpace(cfg.ArtifactPath) != "" {
			dest, depErr := workspace.DeployTomcatArtifact(cfg, rootPath)
			if depErr != nil {
				w.cx.Post(func() {
					if (tree.ctx == nil || tree.ctx.Err() == nil) && rt.runID == runID {
						svc.tomcatError.Set(depErr.Error())
						rt.errText.Set(depErr.Error())
					}
				})
				return
			}
			appendLog(workspace.GoSystem, "Deployed artifact to "+dest)
		}

		exe, args, env, err := workspace.BuildTomcatCommand(cfg, "run")
		if err != nil {
			w.cx.Post(func() {
				if (tree.ctx == nil || tree.ctx.Err() == nil) && rt.runID == runID {
					svc.tomcatError.Set(err.Error())
					rt.errText.Set(err.Error())
				}
			})
			return
		}
		appendLog(workspace.GoSystem, "$ "+exe+" "+strings.Join(args, " "))
		cmd := procutil.CommandContext(ctx, exe, args...)
		workspace.UseProcessGroup(cmd)
		cmd.WaitDelay = 2 * time.Second
		cmd.Dir = rootPath
		cmd.Env = workspace.EnrichSubprocessEnv(os.Environ(), env, workspace.SubprocessEnvOptions{PreferredJDKHome: jdkHome})
		pr, pw := io.Pipe()
		cmd.Stdout = pw
		cmd.Stderr = pw
		if err := cmd.Start(); err != nil {
			_ = pr.Close()
			_ = pw.Close()
			w.cx.Post(func() {
				if (tree.ctx == nil || tree.ctx.Err() == nil) && rt.runID == runID {
					svc.tomcatError.Set(err.Error())
					rt.errText.Set(err.Error())
				}
			})
			return
		}
		w.cx.Post(func() {
			if (tree.ctx == nil || tree.ctx.Err() == nil) && rt.runID == runID {
				status := fmt.Sprintf("%s (:%d)", cfg.Name, cfg.Port)
				svc.tomcatStatus.Set(status)
				rt.status.Set(status)
			}
		})
		go func() {
			_ = cmd.Wait()
			_ = pw.Close()
		}()
		scanner := bufio.NewScanner(pr)
		scanner.Buffer(make([]byte, 0, 16<<10), 1<<20)
		for scanner.Scan() {
			appendLog(workspace.GoStdout, workspace.DecodeConsoleLine(scanner.Bytes(), ""))
		}
		_ = pr.Close()
		w.cx.Post(func() {
			if (tree.ctx == nil || tree.ctx.Err() == nil) && rt.runID == runID {
				stopped := locales.For(w.cx).ExecutionStopped()
				svc.tomcatStatus.Set(stopped)
				rt.status.Set(stopped)
			}
		})
	}()
}

func (w *workbench) stopTomcatServer(tree *projectTree) {
	if tree == nil || tree.services == nil {
		return
	}
	svc := tree.services
	cfg, idx := w.selectedTomcatConfig(tree)
	if idx >= 0 {
		if rt := svc.tomcatRuntime(w.cx, cfg.ID); rt != nil {
			rt.runID++
			if rt.cancel != nil {
				rt.cancel()
				rt.cancel = nil
			}
			rt.running.Set(false)
			rt.status.Set(locales.For(w.cx).ExecutionStopped())
		}
	}
	if idx >= 0 && strings.TrimSpace(cfg.CatalinaHome) != "" && tree.tools != nil && w.checkServiceTrust(tree, tree.trusted.GetUntracked()) == nil {
		if exe, args, env, err := workspace.BuildTomcatCommand(cfg, "stop"); err == nil {
			toolsCtx := tree.tools
			go func() {
				stopCtx, cancel := context.WithTimeout(toolsCtx, 10*time.Second)
				defer cancel()
				cmd := procutil.CommandContext(stopCtx, exe, args...)
				workspace.UseProcessGroup(cmd)
				cmd.WaitDelay = 2 * time.Second
				cmd.Env = append(os.Environ(), env...)
				_ = cmd.Run()
			}()
		}
	}
	svc.tomcatStatus.Set(locales.For(w.cx).ExecutionStopped())
	svc.bumpRevision()
}

type tomcatViewBinding struct {
	tomcatID string
	tab      string
}

// tomcatServicesView renders the persistent Tomcat detail panel with Start / Debug / Stop /
// Redeploy / Edit Configuration header and Server (real executionConsole) / Deployment / Configuration sub-tabs.
func (w *workbench) tomcatServicesView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	svc := tree.services

	hasTomcats := core.NewMemo(cx, func() bool {
		return len(w.projectTomcatConfigs(tree)) > 0
	})

	return core.Dynamic(func(cx *core.Scope) core.Node {
		if !hasTomcats.Get() {
			return core.View{
				TestID: "services.tomcat.panel",
				Style:  fill.Merge(center).Merge(core.Style{Gap: 10, Padding: core.All(16)}),
				Children: []core.Node{
					icons.View(icons.Tomcat, 24, nil),
					core.Text{ContentFunc: tr.ServicesTomcatEmpty, Style: core.Style{Color: core.ColorTextMuted}},
					ui.Button{
						TestID:   "services.tomcat.add",
						TextFunc: tr.ServicesAddTomcatServer,
						Variant:  ui.ButtonOutline,
						Size:     ui.SizeSmall,
						OnPress:  func() { w.addTomcatConfigAndSelect(tree) },
					},
				},
			}
		}
		return w.tomcatConfiguredServicesView(cx, tree, svc, tr)
	})
}

func (w *workbench) tomcatConfiguredServicesView(cx *core.Scope, tree *projectTree, svc *projectServices, tr locales.Messages) core.Node {

	current := func() workspace.TomcatConfig {
		cfg, _ := w.selectedTomcatConfig(tree)
		return cfg
	}

	selectedTomcatID := core.NewMemo(cx, func() string {
		if id := svc.tomcatSelected.Get(); id != "" {
			return id
		}
		if cfgs := w.projectTomcatConfigs(tree); len(cfgs) > 0 {
			return cfgs[0].ID
		}
		return "tomcat-default"
	})

	currentRuntime := func() *tomcatRuntimeState {
		return svc.tomcatRuntime(w.cx, selectedTomcatID.Get())
	}

	viewBinding := core.NewMemo(cx, func() tomcatViewBinding {
		id := selectedTomcatID.Get()
		rt := svc.tomcatRuntime(w.cx, id)
		return tomcatViewBinding{
			tomcatID: id,
			tab:      rt.activeTab.Get(),
		}
	})

	isRunning := func() bool {
		return currentRuntime().running.Get()
	}

	toolbar := core.View{
		Role:  core.RoleToolbar,
		Style: row.Merge(core.Style{Height: core.Pt(30), Gap: 6, Padding: core.Symmetric(0, 8), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			ui.Button{
				TestID:   "services.tomcat.start",
				TextFunc: tr.ServicesStart,
				Variant:  ui.ButtonPrimary,
				Size:     ui.SizeSmall,
				Disabled: isRunning,
				OnPress:  func() { w.startTomcatServer(tree, false) },
			},
			ui.Button{
				TestID:   "services.tomcat.debug",
				TextFunc: tr.Debug,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				Disabled: isRunning,
				OnPress: func() {
					if err := w.checkServiceTrust(tree, tree.trusted.GetUntracked()); err != nil {
						svc.tomcatError.Set(err.Error())
						currentRuntime().errText.Set(err.Error())
						return
					}
					tc := current()
					if rc, ok := w.findRunConfigByID(tree, tc.ID); ok {
						w.debugGoConfig(tree, rc)
						return
					}
					rc := runConfigFromTomcatConfig(tc, nil)
					w.upsertProjectRunConfig(tree, rc)
					w.debugGoConfig(tree, rc)
				},
			},
			ui.Button{
				TestID:   "services.tomcat.stop",
				TextFunc: tr.ServicesStop,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				Disabled: func() bool { return !isRunning() },
				OnPress:  func() { w.stopTomcatServer(tree) },
			},
			ui.Button{
				TestID:   "services.tomcat.redeploy",
				TextFunc: tr.ServicesTomcatRedeploy,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				OnPress:  func() { w.startTomcatServer(tree, true) },
			},
			iconButton(cx, "services.tomcat.edit-config", tr.ServicesEditConfiguration, icons.Edit, 24, func() {
				tc := current()
				if _, ok := w.findRunConfigByID(tree, tc.ID); ok {
					w.showRunConfigFor(tc.ID, core.FocusedRef(w.cx))
					return
				}
				w.showRunConfigWithDraft(runConfigFromTomcatConfig(tc, nil), core.FocusedRef(w.cx))
			}),
			ui.Button{
				TestID:   "services.tomcat.add",
				TextFunc: tr.Add,
				Variant:  ui.ButtonOutline,
				Size:     ui.SizeSmall,
				OnPress:  func() { w.addTomcatConfigAndSelect(tree) },
			},
			core.View{Style: fill},
			core.Text{
				TestID: "services.tomcat.status",
				ContentFunc: func() string {
					if s := currentRuntime().status.Get(); s != "" {
						return s
					}
					return svc.tomcatStatus.Get()
				},
				StyleFunc: func() core.Style { return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()}) },
			},
		},
	}

	tabPill := func(tabID, testID string, label func() string) core.Node {
		selected := func() bool { return currentRuntime().activeTab.Get() == tabID }
		return base.Tab{
			TestID:    testID,
			LabelFunc: label,
			Selected:  selected,
			OnPress:   func(core.PressEvent) { currentRuntime().activeTab.Set(tabID) },
			Style:     row.Merge(core.Style{Height: core.Pt(22), Padding: core.Symmetric(0, 10), CornerRadius: 4}),
			StyleFunc: func() core.Style {
				s := hoverStyle(cx)
				s.Color = role(cx, "text")()
				if selected() {
					s.Background = role(cx, "toolbarSelected")()
					s.Hover = &core.Style{Background: s.Background}
				}
				return s
			},
			Children: []core.Node{
				core.Text{ContentFunc: label, MaxLines: 1, Style: core.Style{FontSize: labelSize}},
			},
		}
	}

	subTabBar := core.View{
		Role:  core.RoleToolbar,
		Style: row.Merge(core.Style{Height: core.Pt(28), Gap: 4, Padding: core.Symmetric(0, 8), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			base.Tabs{
				TestID: "services.tomcat.tabs",
				Label:  tr.ServicesTomcat(),
				Style:  row.Merge(core.Style{Gap: 2}),
				Children: []core.Node{
					tabPill(tomcatDetailTabServer, "services.tomcat.tab.server", tr.ServicesTomcatTabServer),
					tabPill(tomcatDetailTabDeployment, "services.tomcat.tab.deployment", tr.ServicesTomcatTabDeployment),
					tabPill(tomcatDetailTabConfiguration, "services.tomcat.tab.configuration", tr.ServicesTomcatTabConfiguration),
				},
			},
		},
	}

	fieldInput := func(testID string, label func() string, val func() string, onChange func(string)) core.Node {
		return core.View{
			Style: core.Style{Gap: 3},
			Children: []core.Node{
				core.Text{ContentFunc: label, Style: core.Style{FontSize: labelSize, Color: core.ThemeColor("secondary")}},
				core.Input{
					TestID:        testID,
					LabelFunc:     label,
					Value:         val,
					OnChange:      onChange,
					NoAutoCorrect: true,
					Style:         core.Style{Height: core.Pt(26), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1},
					StyleFunc:     func() core.Style { return w.textStyle(labelSize).Merge(settingsFieldStyle(cx)) },
				},
			},
		}
	}

	body := core.Dynamic(func(cx *core.Scope) core.Node {
		binding := viewBinding.Get()
		rt := svc.tomcatRuntime(w.cx, binding.tomcatID)
		switch binding.tab {
		case tomcatDetailTabServer:
			tomcatID := binding.tomcatID
			rt.console.onSourceLink = func(link workspace.ConsoleSourceLink) {
				moduleDir := ""
				if rc, ok := w.findRunConfigByID(tree, tomcatID); ok {
					moduleDir = consoleLinkModuleDir(rc)
				}
				w.openConsoleSourceLink(tree, moduleDir, link)
			}
			findField := new(core.Ref)
			cx.Effect(func() {
				if w.pane.Get() == servicesPaneID && w.openDialog.Get() == "" && tree.docks.visible(servicesPaneID) {
					cx.OnKeyWith("mod+f", core.KeyOptions{When: core.KeyAlways}, func() {
						rt.console.findOpen.Set(true)
						cx.Post(findField.Focus)
					})
				}
			})
			return w.executionConsoleWithVerticalToolbar(cx, servicesPaneID, "services.tomcat.logs", tr.ServicesServerLogs, &rt.console, findField)

		case tomcatDetailTabDeployment:
			return core.Scroll{
				TestID: "services.tomcat.deployment.panel",
				Style:  fill.Merge(core.Style{Padding: core.All(12)}),
				Children: []core.Node{
					core.View{
						Style: core.Style{MaxWidth: core.Pt(520), Gap: 10},
						Children: []core.Node{
							core.Text{ContentFunc: tr.ServicesTomcatDeploymentHint, Style: core.Style{FontSize: labelSize, Color: core.ColorTextMuted}},
							fieldInput("services.tomcat.artifact", tr.ServicesTomcatArtifact, func() string { return current().ArtifactPath }, func(v string) {
								w.updateSelectedTomcat(tree, func(c *workspace.TomcatConfig) { c.ArtifactPath = v })
							}),
							fieldInput("services.tomcat.context-path", tr.ServicesTomcatContextPath, func() string { return current().ContextPath }, func(v string) {
								w.updateSelectedTomcat(tree, func(c *workspace.TomcatConfig) { c.ContextPath = v })
							}),
							core.View{
								Style: row.Merge(core.Style{Gap: 8}),
								Children: []core.Node{
									core.Text{
										TestID: "services.tomcat.url",
										ContentFunc: func() string {
											tc := current()
											port := tc.Port
											if port <= 0 {
												port = 8080
											}
											ctxPath := strings.TrimSpace(tc.ContextPath)
											if ctxPath != "" && !strings.HasPrefix(ctxPath, "/") {
												ctxPath = "/" + ctxPath
											}
											return fmt.Sprintf("http://localhost:%d%s", port, ctxPath)
										},
										Style: core.Style{FontFamily: codeFont, FontSize: labelSize, Color: core.ThemeColor("link")},
									},
								},
							},
						},
					},
				},
			}

		default:
			initialPort := core.Untracked(cx, func() int {
				return current().Port
			})
			if initialPort <= 0 {
				initialPort = 8080
			}
			portDraft := core.NewSignal(cx, strconv.Itoa(initialPort))
			lastSyncedPort := initialPort
			cx.Effect(func() {
				cfgPort := current().Port
				if cfgPort <= 0 {
					cfgPort = 8080
				}
				if cfgPort != lastSyncedPort {
					lastSyncedPort = cfgPort
					portDraft.Set(strconv.Itoa(cfgPort))
				}
			})

			return core.Scroll{
				TestID: "services.tomcat.config.panel",
				Style:  fill.Merge(core.Style{Padding: core.All(12)}),
				Children: []core.Node{
					core.View{
						Style: core.Style{MaxWidth: core.Pt(560), Gap: 10},
						Children: []core.Node{
							fieldInput("services.tomcat.home", tr.ServicesTomcatCatalinaHome, func() string { return current().CatalinaHome }, func(v string) {
								w.updateSelectedTomcat(tree, func(c *workspace.TomcatConfig) { c.CatalinaHome = v })
							}),
							core.View{Style: row.Merge(core.Style{Gap: 10}), Children: []core.Node{
								core.View{Style: core.Style{Width: core.Pt(110)}, Children: []core.Node{
									fieldInput("services.tomcat.port", tr.ServicesTomcatPort, portDraft.Get, func(v string) {
										portDraft.Set(v)
										if p, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && p > 0 && p <= 65535 {
											lastSyncedPort = p
											w.updateSelectedTomcat(tree, func(c *workspace.TomcatConfig) { c.Port = p })
										}
									}),
								}},
								core.View{Style: fill, Children: []core.Node{
									fieldInput("services.tomcat.artifact", tr.ServicesTomcatArtifact, func() string { return current().ArtifactPath }, func(v string) {
										w.updateSelectedTomcat(tree, func(c *workspace.TomcatConfig) { c.ArtifactPath = v })
									}),
								}},
							}},
							core.View{Style: row.Merge(core.Style{Gap: 10}), Children: []core.Node{
								core.View{Style: core.Style{Width: core.Pt(140), Gap: 3}, Children: []core.Node{
									core.Text{ContentFunc: tr.ServicesTomcatBeforeLaunch, Style: core.Style{FontSize: labelSize, Color: core.ThemeColor("secondary")}},
									ui.Select[string]{
										TestID:    "services.tomcat.buildtool",
										LabelFunc: tr.ServicesTomcatBeforeLaunch,
										Value:     func() string { return current().BeforeLaunchTool },
										OnChange: func(v string) {
											w.updateSelectedTomcat(tree, func(c *workspace.TomcatConfig) { c.BeforeLaunchTool = v })
										},
										OptionsFunc: func() []ui.Option[string] {
											return []ui.Option[string]{
												{Value: "", Label: tr.None()},
												{Value: "maven", Label: "Maven"},
												{Value: "gradle", Label: "Gradle"},
											}
										},
									},
								}},
								core.View{Style: fill, Children: []core.Node{
									fieldInput("services.tomcat.goals", tr.ServicesTomcatGoals, func() string { return current().BeforeLaunchGoals }, func(v string) {
										w.updateSelectedTomcat(tree, func(c *workspace.TomcatConfig) { c.BeforeLaunchGoals = v })
									}),
								}},
							}},
						},
					},
				},
			}
		}
	})

	return core.View{
		TestID: "services.tomcat.panel",
		Style:  fill,
		Children: []core.Node{
			toolbar,
			subTabBar,
			notice(cx, "services.tomcat.error", svc.tomcatError),
			w.actuatorTrustBar(cx, tree, tr, "services.tomcat.trust", nil),
			body,
		},
	}
}
