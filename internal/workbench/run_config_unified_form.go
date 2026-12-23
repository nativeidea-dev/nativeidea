package workbench

import (
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func runConfigBuildPolicyApplies(c goRunConfig) bool {
	switch c.TypeID {
	case "spring-boot", "application", "maven", "gradle":
		return true
	}
	return false
}

func runConfigIsDebugOnly(c goRunConfig) bool {
	if c.TypeID == "unity-editor" {
		return true
	}
	if spec := runConfigTypeSpecFor(c.TypeID); spec != nil {
		return spec.DebugOnly
	}
	if opt, ok := runConfigTypeOption(c.TypeID); ok {
		return opt.debugOnly
	}
	return false
}

func runConfigNoProcess(c goRunConfig) bool {
	return c.TypeID == "compound" || runConfigIsDebugOnly(c)
}

func runConfigTerminalApplies(c goRunConfig) bool {
	if runConfigNoProcess(c) || c.IsTest || isTestExecutionConfig(c) {
		return false
	}
	if spec := runConfigTypeSpecFor(c.TypeID); spec != nil && spec.NoTerminal {
		return false
	}
	return c.TypeID != ""
}

func runConfigEffectiveDebugAdapter(c goRunConfig) string {
	if c.NoDebug {
		return ""
	}
	if c.DebugAdapter != "" {
		return c.DebugAdapter
	}
	if c.TypeID == "" {
		return "delve"
	}
	if spec := runConfigTypeSpecFor(c.TypeID); spec != nil {
		return spec.DefaultDebugAdapter
	}
	return ""
}

func (w *workbench) runConfigModifyOptionsButton(
	cx *core.Scope,
	current func() goRunConfig,
	change func(func(*goRunConfig)),
	shown *core.Signal[map[string]bool],
) core.Node {
	tr := locales.For(cx)
	isShown := func(id string) bool {
		c := current()
		if shown.Get()[id] {
			return true
		}
		switch id {
		case "stdinFile":
			return strings.TrimSpace(c.StdinFile) != ""
		case "envFiles":
			return len(c.EnvFiles) > 0
		case "outputFile":
			return strings.TrimSpace(c.OutputFile) != ""
		case "beforeLaunch":
			return len(c.BeforeLaunch) > 0
		case "buildPolicy":
			return c.BuildPolicy != "" && c.BuildPolicy != "automatic"
		}
		return false
	}
	toggleShown := func(id string, clearFn func(*goRunConfig)) {
		cur := shown.Get()
		next := make(map[string]bool, len(cur)+1)
		maps.Copy(next, cur)
		if isShown(id) {
			delete(next, id)
			shown.Set(next)
			if clearFn != nil {
				change(clearFn)
			}
		} else {
			next[id] = true
			shown.Set(next)
		}
	}
	modify := base.Button{
		TestID: "run-config.modify", LabelFunc: tr.ModifyRunOptions,
		Style:     row.Merge(core.Style{Height: core.Pt(20), Padding: core.Symmetric(0, 4), Gap: 2, CornerRadius: 4}),
		StyleFunc: func() core.Style { return hoverStyle(cx).Merge(core.Style{Color: role(cx, "link")()}) },
		Children: []core.Node{
			core.Text{ContentFunc: tr.ModifyRunOptions},
			icons.View(icons.ChevronDown, 12, ui.Inherited),
		},
	}
	btn := menuButton(modify, func() []desktop.MenuItem {
		c := current()
		noProc := runConfigNoProcess(c)
		compound := c.TypeID == "compound"
		var items []desktop.MenuItem
		if !noProc {
			osItems := []desktop.MenuItem{
				{Label: tr.RunConfigOptGroupOS(), Disabled: true},
				{Label: tr.RunConfigOptAllowParallel(), Checkable: true, Checked: c.AllowParallel,
					OnSelect: func() { change(func(cfg *goRunConfig) { cfg.AllowParallel = !cfg.AllowParallel }) }},
				{Label: tr.RunConfigOptRedirectInput(), Checkable: true, Checked: isShown("stdinFile"), Disabled: c.EmulateTerminal && !isShown("stdinFile"),
					OnSelect: func() { toggleShown("stdinFile", func(cfg *goRunConfig) { cfg.StdinFile = "" }) }},
				{Label: tr.RunConfigOptEnvFiles(), Checkable: true, Checked: isShown("envFiles"),
					OnSelect: func() { toggleShown("envFiles", func(cfg *goRunConfig) { cfg.EnvFiles = nil }) }},
			}
			if runConfigTerminalApplies(c) || c.EmulateTerminal {
				osItems = append(osItems, desktop.MenuItem{
					Label: tr.RunConfigOptEmulateTerminal(), Checkable: true, Checked: c.EmulateTerminal, Disabled: isShown("stdinFile") && !c.EmulateTerminal,
					OnSelect: func() { change(func(cfg *goRunConfig) { cfg.EmulateTerminal = !cfg.EmulateTerminal }) },
				})
			}
			items = append(items, osItems...)
			items = append(items, desktop.MenuItem{Separator: true},
				desktop.MenuItem{Label: tr.RunConfigOptGroupLogs(), Disabled: true},
				desktop.MenuItem{Label: tr.RunConfigOptSaveOutput(), Checkable: true, Checked: isShown("outputFile"),
					OnSelect: func() { toggleShown("outputFile", func(cfg *goRunConfig) { cfg.OutputFile = "" }) }},
				desktop.MenuItem{Label: tr.RunConfigOptShowOnStdout(), Checkable: true, Checked: c.ShowOnStdout,
					OnSelect: func() { change(func(cfg *goRunConfig) { cfg.ShowOnStdout = !cfg.ShowOnStdout }) }},
				desktop.MenuItem{Label: tr.RunConfigOptShowOnStderr(), Checkable: true, Checked: c.ShowOnStderr,
					OnSelect: func() { change(func(cfg *goRunConfig) { cfg.ShowOnStderr = !cfg.ShowOnStderr }) }},
				desktop.MenuItem{Separator: true},
				desktop.MenuItem{Label: tr.RunConfigOptGroupTest(), Disabled: true},
				desktop.MenuItem{Label: tr.RunConfigOptShowInTestRunner(), Checkable: true, Checked: c.IsTest,
					OnSelect: func() {
						change(func(cfg *goRunConfig) {
							cfg.IsTest = !cfg.IsTest
							if cfg.IsTest {
								cfg.EmulateTerminal = false
							}
						})
					}},
			)
			if isJSWatchableTestConfig(c) {
				items = append(items, desktop.MenuItem{
					Label: tr.RunConfigOptWatch(), Checkable: true, Checked: c.WatchMode,
					OnSelect: func() { change(func(cfg *goRunConfig) { cfg.WatchMode = !cfg.WatchMode }) },
				})
			}
			items = append(items, desktop.MenuItem{Separator: true})
		}
		items = append(items, desktop.MenuItem{Label: tr.RunConfigOptGroupBeforeLaunch(), Disabled: true})
		if runConfigBuildPolicyApplies(c) {
			items = append(items, desktop.MenuItem{
				Label: tr.RunConfigOptBuild(), Checkable: true, Checked: isShown("buildPolicy"),
				OnSelect: func() {
					toggleShown("buildPolicy", func(cfg *goRunConfig) { cfg.BuildPolicy = "" })
				},
			})
		}
		items = append(items, desktop.MenuItem{
			Label: tr.RunConfigOptAddBeforeLaunch(), Checkable: true, Checked: isShown("beforeLaunch"),
			OnSelect: func() { toggleShown("beforeLaunch", func(cfg *goRunConfig) { cfg.BeforeLaunch = nil }) },
		})
		if !compound {
			items = append(items,
				desktop.MenuItem{Label: tr.OpenRunToolsOnStart(), Checkable: true, Checked: !c.HideToolWindow,
					OnSelect: func() { change(func(cfg *goRunConfig) { cfg.HideToolWindow = !cfg.HideToolWindow }) }},
				desktop.MenuItem{Label: tr.FocusRunToolsOnStart(), Checkable: true, Checked: c.FocusToolWindow, Disabled: c.HideToolWindow,
					OnSelect: func() { change(func(cfg *goRunConfig) { cfg.FocusToolWindow = !cfg.FocusToolWindow }) }},
			)
		}
		return items
	}, core.AlignEnd, nil)
	return core.View{Style: row.Merge(core.Style{Gap: 4}), Children: []core.Node{
		btn,
		core.Text{Content: "⌥M", Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
	}}
}

func (w *workbench) runConfigBeforeLaunchEditor(
	cx *core.Scope,
	current func() goRunConfig,
	change func(func(*goRunConfig)),
	all func() []goRunConfig,
) core.Node {
	tr := locales.For(cx)
	taskLabel := func(t runBeforeLaunchTask) string {
		switch t.Kind {
		case "build":
			return tr.RunConfigBeforeLaunchBuildProject()
		case "buildModule":
			if t.Target != "" {
				return tr.RunConfigBeforeLaunchBuildModule() + " '" + t.Target + "'"
			}
			return tr.RunConfigBeforeLaunchBuildModule()
		case "buildArtifacts":
			return tr.RunConfigBeforeLaunchBuildArtifacts()
		case "maven":
			if t.Target != "" {
				return tr.RunConfigBeforeLaunchMaven() + ": " + t.Target
			}
			return tr.RunConfigBeforeLaunchMaven()
		case "gradle":
			if t.Target != "" {
				return tr.RunConfigBeforeLaunchGradle() + ": " + t.Target
			}
			return tr.RunConfigBeforeLaunchGradle()
		case "run":
			for _, other := range all() {
				if other.ID == t.Target {
					return tr.RunNamedConfiguration(other.Name)
				}
			}
			return tr.RunConfigBeforeLaunchRunConfig()
		case "toolWindow":
			return tr.RunConfigBeforeLaunchToolWindow() + ": " + t.Target
		default:
			if t.Target != "" {
				return t.Target
			}
			return tr.RunConfigBeforeLaunchShell()
		}
	}
	addTask := func(task runBeforeLaunchTask) {
		change(func(c *goRunConfig) {
			c.BeforeLaunch = append(slices.Clone(c.BeforeLaunch), task)
		})
	}
	addBtn := base.Button{
		TestID: "run-config.beforeLaunch.add", LabelFunc: tr.RunConfigBeforeLaunchAddTask,
		Style:     row.Merge(core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 8), Gap: 4, CornerRadius: 4, BorderWidth: 1}),
		StyleFunc: func() core.Style { return settingsFieldStyle(cx).Merge(hoverStyle(cx)) },
		Children: []core.Node{
			icons.View(icons.Plus, 12, role(cx, "secondary")),
			core.Text{ContentFunc: tr.RunConfigBeforeLaunchAddTask, Style: core.Style{FontSize: labelSize}},
		},
	}
	addMenu := menuButton(addBtn, func() []desktop.MenuItem {
		c := current()
		var runnable []desktop.MenuItem
		for _, other := range all() {
			if other.ID == c.ID || other.TypeID == "compound" {
				continue
			}
			targetID := other.ID
			runnable = append(runnable, desktop.MenuItem{
				Label:    other.Name,
				OnSelect: func() { addTask(runBeforeLaunchTask{Kind: "run", Target: targetID}) },
			})
		}
		return []desktop.MenuItem{
			{Label: tr.RunConfigBeforeLaunchBuildProject(), OnSelect: func() { addTask(runBeforeLaunchTask{Kind: "build"}) }},
			{Label: tr.RunConfigBeforeLaunchBuildModule(), Disabled: c.ModuleDir == "",
				OnSelect: func() { addTask(runBeforeLaunchTask{Kind: "buildModule", Target: c.ModuleDir}) }},
			{Label: tr.RunConfigBeforeLaunchBuildArtifacts(), OnSelect: func() { addTask(runBeforeLaunchTask{Kind: "buildArtifacts"}) }},
			{Label: tr.RunConfigBeforeLaunchRunConfig(), Disabled: len(runnable) == 0, Items: runnable},
			{Label: tr.RunConfigBeforeLaunchMaven(), OnSelect: func() { addTask(runBeforeLaunchTask{Kind: "maven", Target: "compile"}) }},
			{Label: tr.RunConfigBeforeLaunchGradle(), OnSelect: func() { addTask(runBeforeLaunchTask{Kind: "gradle", Target: "classes"}) }},
			{Label: tr.RunConfigBeforeLaunchShell(), OnSelect: func() { addTask(runBeforeLaunchTask{Kind: "command", Target: ""}) }},
		}
	}, core.AlignStart, nil)

	beforeLaunchShape := core.NewMemoFunc(cx, func() []string {
		tasks := current().BeforeLaunch
		shape := make([]string, len(tasks))
		for i, t := range tasks {
			shape[i] = t.Kind
		}
		return shape
	}, slices.Equal)

	return core.View{TestID: "run-config.beforeLaunch", Style: core.Style{Gap: 4}, Children: []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node {
			kinds := beforeLaunchShape.Get()
			if len(kinds) == 0 {
				return core.Group{}
			}
			rows := make([]core.Node, 0, len(kinds))
			for idx, kind := range kinds {
				i, k := idx, kind
				var body core.Node
				if k == "command" || k == "maven" || k == "gradle" {
					placeholder := tr.RunConfigBeforeLaunchShellPlaceholder
					if k == "maven" {
						placeholder = tr.RunConfigFieldGoals
					} else if k == "gradle" {
						placeholder = tr.RunConfigFieldTasks
					}
					body = core.Input{
						TestID: "run-config.beforeLaunch.input." + strconv.Itoa(i), PlaceholderFunc: placeholder, NoAutoCorrect: true,
						Value: func() string {
							cur := current().BeforeLaunch
							if i < len(cur) {
								return cur[i].Target
							}
							return ""
						},
						OnChange: func(v string) {
							change(func(c *goRunConfig) {
								if i < len(c.BeforeLaunch) {
									c.BeforeLaunch = slices.Clone(c.BeforeLaunch)
									c.BeforeLaunch[i].Target = v
								}
							})
						},
						Style: fill.Merge(core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 6), CornerRadius: 4, BorderWidth: 1}),
						StyleFunc: func() core.Style {
							s := w.textStyle(labelSize).Merge(settingsFieldStyle(cx))
							s.FontFamily = codeFont
							return s
						},
					}
				} else {
					body = core.Text{
						ContentFunc: func() string {
							cur := current().BeforeLaunch
							if i < len(cur) {
								return taskLabel(cur[i])
							}
							return ""
						},
						MaxLines: 1,
						Style:    fill.Merge(core.Style{FontSize: labelSize}),
					}
				}
				removeBtn := iconButton(cx, "run-config.beforeLaunch.remove."+strconv.Itoa(i), tr.RemoveRunConfiguration, icons.Close, 18, func() {
					change(func(c *goRunConfig) {
						if i < len(c.BeforeLaunch) {
							c.BeforeLaunch = slices.Delete(slices.Clone(c.BeforeLaunch), i, i+1)
						}
					})
				})
				rows = append(rows, core.View{
					Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(2, 6), CornerRadius: 4, BorderWidth: 1}),
					StyleFunc: func() core.Style {
						return core.Style{BorderColor: role(cx, "popupBorder")(), Background: cx.Palette().Surface}
					},
					Children: []core.Node{
						core.Text{Content: strconv.Itoa(i+1) + ".", Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						body,
						removeBtn,
					},
				})
			}
			return core.View{Style: core.Style{Gap: 4}, Children: rows}
		}),
		core.View{Style: row, Children: []core.Node{addMenu}},
	}}
}

func (w *workbench) runConfigOptionChips(cx *core.Scope, current func() goRunConfig, change func(func(*goRunConfig))) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		c := current()
		noProc := runConfigNoProcess(c)
		type chipItem struct {
			id    string
			label string
			clear func(*goRunConfig)
		}
		var chips []chipItem
		if !noProc {
			if c.AllowParallel {
				chips = append(chips, chipItem{"allowParallel", tr.RunConfigOptAllowParallel(), func(cfg *goRunConfig) { cfg.AllowParallel = false }})
			}
			if c.EmulateTerminal {
				chips = append(chips, chipItem{"emulateTerminal", tr.RunConfigOptEmulateTerminal(), func(cfg *goRunConfig) { cfg.EmulateTerminal = false }})
			}
			if c.ShowOnStdout {
				chips = append(chips, chipItem{"showOnStdout", tr.RunConfigOptShowOnStdout(), func(cfg *goRunConfig) { cfg.ShowOnStdout = false }})
			}
			if c.ShowOnStderr {
				chips = append(chips, chipItem{"showOnStderr", tr.RunConfigOptShowOnStderr(), func(cfg *goRunConfig) { cfg.ShowOnStderr = false }})
			}
			if c.IsTest {
				chips = append(chips, chipItem{"isTest", tr.RunConfigOptShowInTestRunner(), func(cfg *goRunConfig) { cfg.IsTest = false }})
			}
			if c.WatchMode && isJSWatchableTestConfig(c) {
				chips = append(chips, chipItem{"watch", tr.RunConfigOptWatch(), func(cfg *goRunConfig) { cfg.WatchMode = false }})
			}
		}
		if c.FocusToolWindow {
			chips = append(chips, chipItem{"focusToolWindow", tr.FocusRunToolsOnStart(), func(cfg *goRunConfig) { cfg.FocusToolWindow = false }})
		}
		if len(chips) == 0 {
			return core.Group{}
		}
		nodes := make([]core.Node, 0, len(chips))
		for _, ch := range chips {
			item := ch
			closeBtn := iconButton(cx, "run-config.chip.remove."+item.id, tr.RemoveRunConfiguration, icons.Close, 16, func() {
				change(item.clear)
			})
			nodes = append(nodes, core.View{
				TestID: "run-config.chip." + item.id,
				Style:  row.Merge(core.Style{Gap: 4, Padding: core.Edges{Left: 8, Right: 2, Top: 2, Bottom: 2}, CornerRadius: 10, BorderWidth: 1}),
				StyleFunc: func() core.Style {
					return core.Style{Background: cx.Palette().Surface, BorderColor: role(cx, "popupBorder")()}
				},
				Children: []core.Node{
					core.Text{Content: item.label, Style: core.Style{FontSize: labelSize}},
					closeBtn,
				},
			})
		}
		return core.View{Style: row.Merge(core.Style{Gap: 6, RowGap: 4, Wrap: core.Wrap}), Children: nodes}
	})
}

func (w *workbench) runConfigCommandPreview(cx *core.Scope, current func() goRunConfig) core.Node {
	tr := locales.For(cx)
	return core.View{
		TestID: "run-config.preview",
		Style:  core.Style{Gap: 4, Padding: core.All(8), CornerRadius: 4, BorderWidth: 1, Margin: core.Edges{Top: 4}},
		StyleFunc: func() core.Style {
			return core.Style{Background: cx.Palette().Surface, BorderColor: role(cx, "popupBorder")()}
		},
		Children: []core.Node{
			core.Text{ContentFunc: tr.RunConfigCommandLine, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			core.Text{
				TestID: "run-config.preview.text",
				ContentFunc: func() string {
					cmd := strings.TrimSpace(previewRunConfigCommand(current()))
					if cmd == "" {
						return "—"
					}
					return cmd
				},
				Style:     core.Style{FontFamily: codeFont, FontSize: labelSize},
				StyleFunc: ui.Colored(role(cx, "secondary")),
			},
		},
	}
}

func (w *workbench) runConfigDebugAdapterSelect(cx *core.Scope, current func() goRunConfig, change func(func(*goRunConfig))) core.Node {
	tr := locales.For(cx)
	return runConfigSelect(cx, "run-config.adapter", tr.DebugAdapter,
		func() string { return runConfigEffectiveDebugAdapter(current()) },
		func(v string) {
			change(func(c *goRunConfig) {
				c.DebugAdapter = v
				c.NoDebug = v == ""
			})
		},
		runConfigOption[string]{"", tr.NoDebugAdapter},
		runConfigOption[string]{"java-debug", tr.RunConfigAdapterJava},
		runConfigOption[string]{"delve", tr.DelveAdapter},
		runConfigOption[string]{"debugpy", tr.RunConfigAdapterPython},
		runConfigOption[string]{"js-debug", tr.RunConfigAdapterJS},
		runConfigOption[string]{"netcoredbg", tr.RunConfigAdapterDotnet},
		runConfigOption[string]{"codelldb", tr.RunConfigAdapterCodeLLDB},
		runConfigOption[string]{"lldb-dap", tr.RunConfigAdapterLLDB},
		runConfigOption[string]{"gdb", tr.RunConfigAdapterGDB},
		runConfigOption[string]{"php-debug", tr.RunConfigAdapterPHP},
		runConfigOption[string]{"rdbg", tr.RunConfigAdapterRuby},
		runConfigOption[string]{"bun-dap", tr.RunConfigAdapterBun},
	)
}

func (w *workbench) runConfigBuildPolicySelect(cx *core.Scope, current func() goRunConfig, change func(func(*goRunConfig))) core.Node {
	tr := locales.For(cx)
	return runConfigSelect(cx, "run-config.buildPolicy", tr.RunConfigOptBuild,
		func() string {
			if p := current().BuildPolicy; p != "" {
				return p
			}
			return "automatic"
		},
		func(v string) {
			change(func(c *goRunConfig) {
				if v == "automatic" {
					c.BuildPolicy = ""
				} else {
					c.BuildPolicy = v
				}
			})
		},
		runConfigOption[string]{"automatic", tr.RunConfigBuildAutomatic},
		runConfigOption[string]{"make", tr.RunConfigBuildMake},
		runConfigOption[string]{"rebuild", tr.RunConfigBuildRebuild},
		runConfigOption[string]{"noBuild", tr.RunConfigBuildNoBuild},
		runConfigOption[string]{"makeAndContinueOnErrors", tr.RunConfigBuildNoErrorCheck},
	)
}

func (w *workbench) runConfigRunOnControl(cx *core.Scope, tree *projectTree, current func() goRunConfig, change func(func(*goRunConfig))) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		settings := w.effectiveRunTargetSet(tree.root.Path)
		options := []runConfigOption[string]{
			{value: "__default", label: tr.DefaultRunTarget},
			{value: "", label: tr.RunOnLocalMachine},
		}
		for _, target := range settings.Targets {
			id, name := target.ID, target.Name
			options = append(options, runConfigOption[string]{value: id, label: func() string { return name }})
		}
		if selected := current().Target; selected != "" && !slices.ContainsFunc(settings.Targets, func(target workspace.RunTarget) bool { return target.ID == selected }) {
			id := selected
			options = append(options, runConfigOption[string]{value: id, label: func() string { return id + " (missing)" }})
		}
		sel := runConfigSelect(cx, "run-config.target", tr.RunOn, func() string {
			config := current()
			if config.LocalTarget {
				return ""
			}
			if config.Target != "" {
				return config.Target
			}
			return "__default"
		}, func(value string) {
			change(func(config *goRunConfig) {
				config.LocalTarget = value == ""
				if value == "__default" || value == "" {
					config.Target = ""
				} else {
					config.Target = value
				}
			})
		}, options...)
		hintFunc := func() string {
			if current().Target != "" {
				return tr.RunConfigTargetNoDebugHint()
			}
			if len(settings.Targets) > 0 {
				return ""
			}
			return tr.RunConfigRunTargetsHint()
		}
		return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
			sel,
			core.Show{When: func() bool { return hintFunc() != "" }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: hintFunc, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
			}},
		}}
	})
}

func (w *workbench) typedRunConfigForm(
	cx *core.Scope,
	tree *projectTree,
	spec *runConfigTypeSpec,
	current func() goRunConfig,
	change func(func(*goRunConfig)),
	template bool,
	all func() []goRunConfig,
) core.Node {
	tr := locales.For(cx)
	initial := core.Untracked(cx, current)
	detected := !initial.Custom
	width := core.NewSignal(cx, core.Points(600))
	wide := func() bool { return width.Get() > 360 }
	shown := core.NewSignalFunc(cx, map[string]bool{}, nil)

	paramsOf := func() map[string]string { return hydrateRunConfigParams(current()) }
	setParam := func(key, value string) {
		change(func(c *goRunConfig) {
			p := hydrateRunConfigParams(*c)
			if p == nil {
				p = map[string]string{}
			}
			if value == "" {
				delete(p, key)
			} else {
				p[key] = value
			}
			applyRunConfigParams(c, p)
		})
	}

	fieldRow := func(label func() string, control core.Node, fraction core.Points) core.Node {
		var caption core.Node
		if label != nil {
			caption = core.Text{ContentFunc: label, StyleFunc: func() core.Style {
				return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "secondary")()})
			}}
		}
		return core.View{Style: core.Style{Gap: 4}, StyleFunc: func() core.Style {
			if !wide() {
				return core.Style{Direction: core.Column}
			}
			return core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignStart}
		}, Children: []core.Node{
			core.View{StyleFunc: func() core.Style {
				if !wide() {
					return core.Style{}
				}
				style := core.Style{Width: core.Pt((width.Get() - 32) * fraction), FlexShrink: core.NoShrink, JustifyContent: core.JustifyCenter}
				if caption != nil {
					style.MinHeight = core.Pt(28)
				}
				return style
			}, Children: []core.Node{caption}},
			core.View{Style: fill, Children: []core.Node{control}},
		}}
	}
	field := func(label func() string, control core.Node) core.Node { return fieldRow(label, control, .328) }
	makeInput := func(id string, label, placeholder func() string, mono bool, get func() string, set func(string)) core.Input {
		return core.Input{
			TestID: id, LabelFunc: label, PlaceholderFunc: placeholder, NoAutoCorrect: true,
			Value: get, OnChange: set,
			Style: fill.Merge(core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1}),
			StyleFunc: func() core.Style {
				style := w.textStyle(bodySize).Merge(settingsFieldStyle(cx))
				if mono {
					style.FontFamily = codeFont
				}
				return style
			},
		}
	}
	makeCheck := func(id string, label func() string, get func() bool, set func(bool)) base.Checkbox {
		box := welcomeCheckbox(cx, id, label, get, set)
		box.Style = box.Style.Merge(core.Style{Gap: 6, MinHeight: core.Pt(22)})
		box.IndicatorStyle = box.IndicatorStyle.Merge(core.Style{Width: core.Pt(12), Height: core.Pt(12), CornerRadius: 3})
		box.Indicator = core.Show{When: box.Checked, Then: func(cx *core.Scope) core.Node {
			return icons.View(icons.Check, 10, role(cx, "accentText"))
		}}
		return box
	}
	browseControl := func(id string, title func() string, dir bool, get func() string, set func(string)) core.Node {
		return iconButton(cx, id+".browse", tr.RunBrowse, icons.OpenFolder, 20, func() {
			start := tree.root.Path
			if cur := strings.TrimSpace(get()); cur != "" {
				if filepath.IsAbs(cur) {
					start = cur
				} else {
					start = filepath.Join(tree.root.Path, cur)
				}
			}
			if dir {
				cx.PickDirectories(core.PickDirectoriesOptions{Title: title(), Start: start}, func(dirs []core.Directory, err error) {
					if err != nil || len(dirs) == 0 || w.project.Get() != tree {
						return
					}
					if rel, relErr := filepath.Rel(tree.root.Path, dirs[0].Path); relErr == nil && filepath.IsLocal(rel) {
						set(filepath.ToSlash(rel))
					} else {
						set(dirs[0].Path)
					}
				})
				return
			}
			cx.PickFiles(core.PickFilesOptions{Title: title(), Start: start}, func(files []core.File, err error) {
				if err != nil || len(files) == 0 || w.project.Get() != tree {
					return
				}
				if rel, relErr := filepath.Rel(tree.root.Path, files[0].Path); relErr == nil && filepath.IsLocal(rel) {
					set(filepath.ToSlash(rel))
				} else {
					set(files[0].Path)
				}
			})
		})
	}

	name := makeInput("run-config.name", tr.ConfigurationName, nil, false,
		func() string { return current().Name },
		func(v string) { change(func(c *goRunConfig) { c.Name = v }) })
	name.Invalid = func() bool { return strings.TrimSpace(current().Name) == "" }
	shared := makeCheck("run-config.shared", tr.StoreRunConfigurationAsProjectFile,
		func() bool { return current().Shared },
		func(v bool) { change(func(c *goRunConfig) { c.Shared = v }) })
	shared.Disabled = func() bool { return !tree.trusted.Get() }

	note := func(label func() string) core.Node {
		return core.Text{ContentFunc: label, Style: core.Style{Padding: core.Symmetric(4, 12), Borders: core.Edges{Bottom: 1}},
			StyleFunc: func() core.Style {
				return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "secondary")(), BorderColor: role(cx, "popupBorder")()})
			}}
	}

	renderSpecField := func(f runConfigFieldSpec) core.Node {
		testID := f.TestID
		if testID == "" {
			testID = "run-config." + spec.ID + "." + f.Key
		}
		labelFn := func() string { return f.Label(tr) }
		var placeholderFn func() string
		if f.Placeholder != nil {
			placeholderFn = func() string { return f.Placeholder(tr) }
		}
		var control core.Node
		switch f.Control {
		case rcFieldCheckbox:
			control = makeCheck(testID, labelFn, func() bool { return rcOn(paramsOf(), f.Key) }, func(v bool) {
				if v {
					setParam(f.Key, "true")
				} else {
					setParam(f.Key, "false")
				}
			})
		case rcFieldSelect:
			control = core.Dynamic(func(cx *core.Scope) core.Node {
				curVal := paramsOf()[f.Key]
				var opts []rcSelectOpt
				if f.DynamicOptions != nil {
					opts = f.DynamicOptions(w, tree, tr, curVal)
				} else if f.Options != nil {
					opts = f.Options(tr)
				}
				if len(opts) == 0 {
					opts = []rcSelectOpt{{Value: "", Label: "—"}}
				}
				rcOpts := make([]runConfigOption[string], 0, len(opts))
				for _, o := range opts {
					lbl := o.Label
					rcOpts = append(rcOpts, runConfigOption[string]{value: o.Value, label: func() string { return lbl }})
				}
				return runConfigSelect(cx, testID, labelFn, func() string { return paramsOf()[f.Key] }, func(v string) {
					setParam(f.Key, v)
				}, rcOpts...)
			})
		case rcFieldOutput:
			copied := core.NewSignal(cx, false)
			copyBtn := iconButton(cx, testID+".copy", func() string {
				if copied.Get() {
					return tr.RunConfigCopied()
				}
				return tr.RunConfigCopy()
			}, icons.Copy, 20, func() {
				if f.OutputValue != nil {
					cx.SetClipboard(f.OutputValue(paramsOf()))
					copied.Set(true)
				}
			})
			outBox := core.View{
				TestID: testID,
				Style:  fill.Merge(core.Style{Padding: core.Symmetric(6, 8), CornerRadius: 4, BorderWidth: 1}),
				StyleFunc: func() core.Style {
					return core.Style{Background: cx.Palette().Surface, BorderColor: role(cx, "popupBorder")()}
				},
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string {
							if f.OutputValue != nil {
								return f.OutputValue(paramsOf())
							}
							return ""
						},
						Style:     core.Style{FontFamily: codeFont, FontSize: labelSize},
						StyleFunc: ui.Colored(role(cx, "secondary")),
					},
				},
			}
			control = core.View{Style: row.Merge(core.Style{Gap: 6, AlignItems: core.AlignStart}), Children: []core.Node{outBox, copyBtn}}
		case rcFieldTextarea:
			in := makeInput(testID, labelFn, placeholderFn, f.Mono, func() string { return paramsOf()[f.Key] }, func(v string) { setParam(f.Key, v) })
			in.Multiline = true
			in.Style = fill.Merge(core.Style{MinHeight: core.Pt(48), Padding: core.Symmetric(6, 8), CornerRadius: 4, BorderWidth: 1})
			if f.Required || f.Validate != nil {
				in.Invalid = func() bool {
					if template {
						return false
					}
					p := paramsOf()
					v := strings.TrimSpace(p[f.Key])
					if f.Required && v == "" {
						return true
					}
					return f.Validate != nil && v != "" && !f.Validate(v, p)
				}
			}
			control = in
		default:
			in := makeInput(testID, labelFn, placeholderFn, f.Mono, func() string { return paramsOf()[f.Key] }, func(v string) { setParam(f.Key, v) })
			if f.Required || f.Validate != nil {
				in.Invalid = func() bool {
					if template {
						return false
					}
					p := paramsOf()
					v := strings.TrimSpace(p[f.Key])
					if f.Required && v == "" {
						return true
					}
					return f.Validate != nil && v != "" && !f.Validate(v, p)
				}
			}
			browseKind := f.Browse
			if f.BrowseFunc != nil {
				control = core.Dynamic(func(cx *core.Scope) core.Node {
					bk := f.BrowseFunc(paramsOf())
					if bk == rcBrowseNone {
						return in
					}
					return core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
						in, browseControl(testID, labelFn, bk == rcBrowseDir, func() string { return paramsOf()[f.Key] }, func(v string) { setParam(f.Key, v) }),
					}}
				})
			} else if browseKind != rcBrowseNone {
				control = core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
					in, browseControl(testID, labelFn, browseKind == rcBrowseDir, func() string { return paramsOf()[f.Key] }, func(v string) { setParam(f.Key, v) }),
				}}
			} else {
				control = in
			}
		}

		if f.Hint != nil {
			hintFn := func() string { return f.Hint(tr) }
			control = core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
				control,
				core.Text{ContentFunc: hintFn, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}}
		}
		var rowNode core.Node
		if f.Control == rcFieldCheckbox {
			rowNode = field(nil, control)
		} else {
			rowNode = field(labelFn, control)
		}
		if f.Visible != nil {
			return core.Show{When: func() bool { return f.Visible(paramsOf()) }, Then: func(*core.Scope) core.Node { return rowNode }}
		}
		return rowNode
	}

	var specNodes []core.Node
	for _, f := range spec.Fields {
		specNodes = append(specNodes, renderSpecField(f))
	}
	specContainer := core.View{TestID: spec.FormTestID, Style: core.Style{Gap: 8}, Children: specNodes}

	noProc := spec.DebugOnly
	typeLabel := runConfigTypeLabel(tr, spec.ID)
	typeIcon := runConfigTypeIcon(spec.ID)

	var bodyChildren []core.Node
	if !noProc {
		bodyChildren = append(bodyChildren, field(tr.RunOn, w.runConfigRunOnControl(cx, tree, current, change)))
	}
	bodyChildren = append(bodyChildren,
		core.View{Style: row.Merge(core.Style{Height: core.Pt(20), Gap: 6}), Children: []core.Node{
			icons.View(typeIcon, 13, nil),
			core.Text{Content: typeLabel, Style: core.Style{FontWeight: ui.Semibold}},
			core.View{Style: fill},
			w.runConfigModifyOptionsButton(cx, current, change, shown),
		}},
		specContainer,
	)

	if !noProc {
		if !spec.OwnsWorkingDirectory {
			dirInput := makeInput("run-config.generic-dir", tr.WorkingDirectory, tr.SettingsTerminalProjectRoot, true,
				func() string {
					if d := current().WorkingDirectory; d != "" && d != "." {
						return d
					}
					return ""
				},
				func(v string) { change(func(c *goRunConfig) { c.WorkingDirectory = v }) })
			dirInput.Invalid = func() bool {
				v := strings.TrimSpace(current().WorkingDirectory)
				return v != "" && !filepath.IsLocal(v)
			}
			dirBrowse := browseControl("run-config.generic-dir", tr.WorkingDirectory, true,
				func() string { return current().WorkingDirectory },
				func(v string) { change(func(c *goRunConfig) { c.WorkingDirectory = v }) })
			bodyChildren = append(bodyChildren, field(tr.WorkingDirectory, core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{dirInput, dirBrowse}}))
		}
		envInput := makeInput("run-config.generic-env", tr.RunEnvironment, nil, true,
			func() string { return current().GenericEnvironment },
			func(v string) { change(func(c *goRunConfig) { c.GenericEnvironment = v }) })
		envInput.Invalid = func() bool { _, err := parseRunEnvironment(current().GenericEnvironment); return err != nil }
		bodyChildren = append(bodyChildren, field(tr.RunEnvironment, core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
			envInput,
			core.Text{ContentFunc: tr.RunEnvironmentHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}}))

		// Optional Modify-options value fields
		bodyChildren = append(bodyChildren,
			core.Show{When: func() bool { return shown.Get()["envFiles"] || len(current().EnvFiles) > 0 }, Then: func(cx *core.Scope) core.Node {
				in := makeInput("run-config.envFiles", tr.RunConfigOptEnvFiles, nil, true,
					func() string { return strings.Join(current().EnvFiles, ";") },
					func(v string) {
						change(func(c *goRunConfig) {
							var files []string
							for _, part := range strings.Split(v, ";") {
								if trimmed := strings.TrimSpace(part); trimmed != "" {
									files = append(files, trimmed)
								}
							}
							c.EnvFiles = files
						})
					})
				return field(tr.RunConfigOptEnvFiles, core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
					in,
					core.Text{ContentFunc: tr.RunConfigOptEnvFilesHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				}})
			}},
			core.Show{When: func() bool { return shown.Get()["stdinFile"] || strings.TrimSpace(current().StdinFile) != "" }, Then: func(cx *core.Scope) core.Node {
				in := makeInput("run-config.stdinFile", tr.RunConfigOptRedirectInputFrom, tr.RunConfigOptFileRelativePlaceholder, true,
					func() string { return current().StdinFile },
					func(v string) { change(func(c *goRunConfig) { c.StdinFile = v }) })
				browse := browseControl("run-config.stdinFile", tr.RunConfigOptRedirectInputFrom, false,
					func() string { return current().StdinFile },
					func(v string) { change(func(c *goRunConfig) { c.StdinFile = v }) })
				return field(tr.RunConfigOptRedirectInputFrom, core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{in, browse}})
			}},
			core.Show{When: func() bool { return shown.Get()["outputFile"] || strings.TrimSpace(current().OutputFile) != "" }, Then: func(cx *core.Scope) core.Node {
				in := makeInput("run-config.outputFile", tr.RunConfigOptSaveOutput, tr.RunConfigOptFileRelativePlaceholder, true,
					func() string { return current().OutputFile },
					func(v string) { change(func(c *goRunConfig) { c.OutputFile = v }) })
				return field(tr.RunConfigOptSaveOutput, in)
			}},
			field(tr.DebugAdapter, w.runConfigDebugAdapterSelect(cx, current, change)),
		)
	}

	if runConfigBuildPolicyApplies(initial) {
		bodyChildren = append(bodyChildren, core.Show{
			When: func() bool {
				p := current().BuildPolicy
				return shown.Get()["buildPolicy"] || (p != "" && p != "automatic")
			},
			Then: func(cx *core.Scope) core.Node {
				return field(tr.RunConfigOptBuild, core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
					w.runConfigBuildPolicySelect(cx, current, change),
					core.Text{ContentFunc: tr.RunConfigOptBuildHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				}})
			},
		})
	}

	bodyChildren = append(bodyChildren,
		core.Show{When: func() bool { return shown.Get()["beforeLaunch"] || len(current().BeforeLaunch) > 0 }, Then: func(cx *core.Scope) core.Node {
			return field(tr.RunConfigBeforeLaunch, w.runConfigBeforeLaunchEditor(cx, current, change, all))
		}},
		w.runConfigOptionChips(cx, current, change),
	)
	if !noProc && !template {
		bodyChildren = append(bodyChildren, w.runConfigCommandPreview(cx, current))
	}

	return core.View{
		TestID: "run-config.form", OnLayout: func(bounds core.Bounds) { width.Set(bounds.Size.Width) },
		Style: fill.Merge(core.Style{Padding: core.Edges{Left: 16, Right: 16, Top: 12}, Gap: 8}),
		Children: []core.Node{
			core.Show{When: func() bool { return template || detected }, Then: func(cx *core.Scope) core.Node {
				if template {
					return note(tr.RunTemplateNotice)
				}
				return note(tr.DetectedRunConfiguration)
			}},
			core.Show{When: func() bool { return !template }, Then: func(cx *core.Scope) core.Node {
				header := core.View{Style: row.Merge(core.Style{Gap: 16, RowGap: 8}), StyleFunc: func() core.Style {
					if width.Get() < 480 {
						return core.Style{Direction: core.Column, AlignItems: core.AlignStretch}
					}
					return core.Style{}
				}, Children: []core.Node{name, shared}}
				return core.View{Style: core.Style{Padding: core.Edges{Bottom: 10}, Borders: core.Edges{Bottom: 1}},
					StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "popupBorder")()} },
					Children:  []core.Node{fieldRow(tr.ConfigurationName, header, .25)}}
			}},
			core.Scroll{TestID: "run-config.settings", Style: fill, Children: []core.Node{
				core.View{Style: core.Style{Gap: 8, Padding: core.Edges{Right: 10, Bottom: 12}}, Children: bodyChildren},
			}},
		},
	}
}
