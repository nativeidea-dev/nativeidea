package workbench

import (
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type runConfigOption[T comparable] struct {
	value T
	label func() string
}

func runConfigSelect[T comparable](cx *core.Scope, id string, title func() string, value func() T, set func(T), options ...runConfigOption[T]) core.Node {
	label := func() string {
		for _, option := range options {
			if value() == option.value {
				return option.label()
			}
		}
		return options[0].label()
	}
	button := base.Button{TestID: id, LabelFunc: title, Style: row.Merge(core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1}),
		StyleFunc: func() core.Style {
			return settingsFieldStyle(cx).Merge(core.Style{Hover: &core.Style{BorderColor: role(cx, "secondary")()}})
		}, Children: []core.Node{core.Text{ContentFunc: label, Style: fill, MaxLines: 1}, icons.View(icons.ChevronDown, 13, role(cx, "textMuted"))}}
	return popupButton(button, func() []desktop.MenuItem {
		items := make([]desktop.MenuItem, 0, len(options))
		for _, option := range options {
			items = append(items, desktop.MenuItem{Label: option.label(), Radio: true, Checked: value() == option.value,
				OnSelect: func() { set(option.value) }})
		}
		return items
	})
}

func (w *workbench) runConfigForm(cx *core.Scope, tree *projectTree, current func() goRunConfig, change func(func(*goRunConfig)),
	template bool, all func() []goRunConfig) core.Node {
	tr := locales.For(cx)
	typeID := core.Untracked(cx, current).TypeID
	switch typeID {
	case "compound":
		return w.compoundRunConfigForm(cx, tree, current, change, all)
	case "unity-editor":
		return w.unityEditorRunConfigForm(cx, tree, current, change)
	case "":
	default:
		if spec := runConfigTypeSpecFor(typeID); spec != nil {
			return w.typedRunConfigForm(cx, tree, spec, current, change, template, all)
		}
		if option, ok := runConfigTypeOption(typeID); ok && option.debugOnly {
			return w.unsupportedDebugRunConfigForm(cx, tree, current, change)
		}
		return w.genericRunConfigForm(cx, tree, current, change)
	}
	detected := !core.Untracked(cx, current).Custom
	width := core.NewSignal(cx, core.Points(600))
	wide := func() bool { return width.Get() > 360 }
	shown := core.NewSignalFunc(cx, map[string]bool{}, nil)
	input := func(id string, label, placeholder func() string, mono bool, get func(goRunConfig) string, set func(*goRunConfig, string)) core.Input {
		return core.Input{TestID: id, LabelFunc: label, PlaceholderFunc: placeholder, NoAutoCorrect: true,
			Value: func() string { return get(current()) }, OnChange: func(value string) { change(func(c *goRunConfig) { set(c, value) }) },
			Style: fill.Merge(core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1}),
			StyleFunc: func() core.Style {
				style := w.textStyle(bodySize).Merge(settingsFieldStyle(cx))
				if mono {
					style.FontFamily = codeFont
				}
				return style
			}}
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
	checked := func(id string, label func() string, get func(goRunConfig) bool, set func(*goRunConfig, bool)) base.Checkbox {
		box := welcomeCheckbox(cx, id, label, func() bool { return get(current()) },
			func(value bool) { change(func(c *goRunConfig) { set(c, value) }) })
		box.Style = box.Style.Merge(core.Style{Gap: 6, MinHeight: core.Pt(18)})
		box.IndicatorStyle = box.IndicatorStyle.Merge(core.Style{Width: core.Pt(12), Height: core.Pt(12), CornerRadius: 3})
		box.Indicator = core.Show{When: box.Checked, Then: func(cx *core.Scope) core.Node {
			return icons.View(icons.Check, 10, role(cx, "accentText"))
		}}
		return box
	}
	controls := func(field core.Node, buttons ...core.Node) core.Node {
		return core.View{Style: row.Merge(core.Style{Gap: 6}), Children: append([]core.Node{field}, buttons...)}
	}
	pathField := func(id string, label, hint func() string, get func(goRunConfig) string, set func(*goRunConfig, string)) core.Node {
		browse := iconButton(cx, id+".browse", tr.RunBrowse, icons.OpenFolder, 20, func() {
			path := filepath.Join(tree.root.Path, get(current()))
			cx.PickDirectories(core.PickDirectoriesOptions{Title: label(), Start: path}, func(dirs []core.Directory, err error) {
				if err != nil || len(dirs) == 0 {
					return
				}
				rel, err := filepath.Rel(tree.root.Path, dirs[0].Path)
				if err == nil && filepath.IsLocal(rel) {
					change(func(c *goRunConfig) { set(c, rel) })
				}
			})
		})
		return controls(input(id, label, hint, true, get, set), browse)
	}
	textArgs := func(id string, label func() string, tools bool) core.Node {
		field := input(id, label, nil, true, func(c goRunConfig) string {
			text, args := c.ProgramText, c.Task.Arguments
			if tools {
				text, args = c.ToolText, c.Task.ToolArguments
			}
			if text != nil {
				return *text
			}
			return formatRunArguments(args)
		}, func(c *goRunConfig, value string) {
			args, _ := parseRunArguments(value)
			if tools {
				c.ToolText, c.Task.ToolArguments = &value, args
			} else {
				c.ProgramText, c.Task.Arguments = &value, args
				c.Task.TestProgramArgs = c.Task.Kind == workspace.GoTest
			}
		})
		field.Invalid = func() bool {
			c := current()
			text := c.ProgramText
			if tools {
				text = c.ToolText
			}
			if text != nil {
				_, err := parseRunArguments(*text)
				return err != nil
			}
			return false
		}
		return field
	}
	env := input("run-config.env", tr.RunEnvironment, nil, true, func(c goRunConfig) string {
		if c.EnvironmentText != nil {
			return *c.EnvironmentText
		}
		return strings.Join(c.Task.Environment, "; ")
	}, func(c *goRunConfig, value string) {
		c.EnvironmentText = &value
		c.Task.Environment, _ = parseRunEnvironment(value)
	})
	env.Invalid = func() bool {
		if value := current().EnvironmentText; value != nil {
			_, err := parseRunEnvironment(*value)
			return err != nil
		}
		return false
	}
	targetInvalid := func() bool { return strings.TrimSpace(runConfigTargetValue(current())) == "" }
	target := input("run-config.package", tr.GoRunTarget, nil, true, runConfigTargetValue,
		func(c *goRunConfig, value string) { c.Task.Package, c.Task.Scope = value, runConfigScope(*c) })
	target.Invalid = targetInvalid

	mode := func() workspace.GoTaskKind {
		if current().Task.Kind == workspace.GoTest {
			return workspace.GoTest
		}
		return workspace.GoRun
	}
	testMode := func() bool { return mode() == workspace.GoTest }
	disabled := func() bool { return !tree.trusted.Get() }
	name := input("run-config.name", tr.ConfigurationName, nil, false, func(c goRunConfig) string { return c.Name },
		func(c *goRunConfig, name string) { c.Name = name })
	name.Invalid = func() bool { return strings.TrimSpace(current().Name) == "" }
	shared := checked("run-config.shared", tr.StoreRunConfigurationAsProjectFile, func(c goRunConfig) bool { return c.Shared },
		func(c *goRunConfig, value bool) { c.Shared = value })
	shared.Disabled = disabled
	runOn := core.Dynamic(func(cx *core.Scope) core.Node {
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
		return runConfigSelect(cx, "run-config.target", tr.RunOn, func() string {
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
	})
	goMode := runConfigSelect(cx, "run-config.kind", tr.GoConfigurationKind, mode, func(kind workspace.GoTaskKind) {
		change(func(c *goRunConfig) { c.Task.Kind, c.Task.TestProgramArgs = kind, kind == workspace.GoTest })
	}, runConfigOption[workspace.GoTaskKind]{workspace.GoRun, tr.GoBuildConfiguration},
		runConfigOption[workspace.GoTaskKind]{workspace.GoTest, tr.GoTestConfiguration})
	scope := runConfigSelect(cx, "run-config.scope", tr.GoRunKind, func() string { return runConfigScope(current()) },
		func(scope string) { change(func(c *goRunConfig) { c.Task.Scope = scope }) },
		runConfigOption[string]{"directory", tr.GoRunDirectory}, runConfigOption[string]{"file", tr.GoRunFile},
		runConfigOption[string]{"package", tr.GoRunPackageScope})
	adapter := runConfigSelect(cx, "run-config.adapter", tr.DebugAdapter, func() bool { return current().NoDebug },
		func(value bool) { change(func(c *goRunConfig) { c.NoDebug = value }) },
		runConfigOption[bool]{false, tr.DelveAdapter}, runConfigOption[bool]{true, tr.NoDebugAdapter})
	opts := w.runConfigModifyOptionsButton(cx, current, change, shown)
	note := func(label func() string) core.Node {
		return core.Text{ContentFunc: label, Style: core.Style{Padding: core.Symmetric(4, 12), Borders: core.Edges{Bottom: 1}},
			StyleFunc: func() core.Style {
				return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "secondary")(), BorderColor: role(cx, "popupBorder")()})
			}}
	}
	hint := func(text func() string) core.Node {
		return core.Text{ContentFunc: text, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
	}
	return core.View{TestID: "run-config.form", OnLayout: func(bounds core.Bounds) { width.Set(bounds.Size.Width) },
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
			core.Scroll{TestID: "run-config.settings", Style: fill, Children: []core.Node{core.View{Style: core.Style{Gap: 8, Padding: core.Edges{Right: 10, Bottom: 12}},
				Children: []core.Node{
					field(tr.RunOn, core.View{Style: core.Style{Gap: 4}, Children: []core.Node{runOn, hint(tr.RunTargetsHint)}}),
					core.View{Style: row.Merge(core.Style{Gap: 4, Height: core.Pt(18)}), Children: []core.Node{
						core.Text{ContentFunc: tr.GoBuildConfiguration, Style: core.Style{FontWeight: ui.Semibold}},
						core.View{Style: fill}, opts,
					}},
					field(tr.GoConfigurationKind, goMode), field(tr.GoRunKind, scope), field(tr.GoRunTarget, target),
					core.Show{When: func() bool { return !testMode() }, Then: func(cx *core.Scope) core.Node {
						return core.Group{
							field(tr.GoOutputDirectory, pathField("run-config.output", tr.GoOutputDirectory, nil,
								func(c goRunConfig) string { return c.Task.OutputDirectory }, func(c *goRunConfig, path string) { c.Task.OutputDirectory = path })),
							field(nil, checked("run-config.run-after-build", tr.GoRunAfterBuild,
								func(c goRunConfig) bool { return c.Task.Kind == workspace.GoRun }, func(c *goRunConfig, on bool) {
									c.Task.Kind = workspace.GoBuild
									if on {
										c.Task.Kind = workspace.GoRun
									}
								})),
						}
					}, Else: func(cx *core.Scope) core.Node {
						return field(tr.GoRunPattern, input("run-config.test", tr.GoRunPattern, nil, true,
							func(c goRunConfig) string { return c.Task.Test }, func(c *goRunConfig, pattern string) { c.Task.Test = pattern }))
					}},
					field(tr.GoToolArguments, textArgs("run-config.tool-args", tr.GoToolArguments, true)),
					field(nil, checked("run-config.custom-tags", tr.GoUseCustomBuildTags,
						func(c goRunConfig) bool { return !c.Task.SkipCustomTags }, func(c *goRunConfig, on bool) { c.Task.SkipCustomTags = !on })),
					field(tr.RunProgramArguments, textArgs("run-config.args", tr.RunProgramArguments, false)),
					field(tr.GoRunModule, input("run-config.module", tr.GoRunModule, tr.SettingsTerminalProjectRoot, true,
						func(c goRunConfig) string { return c.Task.Module }, func(c *goRunConfig, path string) { c.Task.Module = path })),
					field(tr.WorkingDirectory, pathField("run-config.dir", tr.WorkingDirectory, tr.SettingsTerminalProjectRoot,
						func(c goRunConfig) string {
							if c.Task.Directory == "." && c.Task.Module == "" {
								return ""
							}
							return c.Task.Directory
						}, func(c *goRunConfig, dir string) { c.Task.Directory = dir })),
					field(tr.RunEnvironment, core.View{Style: core.Style{Gap: 4}, Children: []core.Node{env, hint(tr.RunEnvironmentHint)}}),
					core.Show{When: func() bool { return shown.Get()["envFiles"] || len(current().EnvFiles) > 0 }, Then: func(cx *core.Scope) core.Node {
						in := input("run-config.envFiles", tr.RunConfigOptEnvFiles, nil, true,
							func(c goRunConfig) string { return strings.Join(c.EnvFiles, ";") },
							func(c *goRunConfig, v string) {
								var files []string
								for _, part := range strings.Split(v, ";") {
									if trimmed := strings.TrimSpace(part); trimmed != "" {
										files = append(files, trimmed)
									}
								}
								c.EnvFiles = files
							})
						return field(tr.RunConfigOptEnvFiles, core.View{Style: core.Style{Gap: 4}, Children: []core.Node{in, hint(tr.RunConfigOptEnvFilesHint)}})
					}},
					core.Show{When: func() bool { return shown.Get()["stdinFile"] || strings.TrimSpace(current().StdinFile) != "" }, Then: func(cx *core.Scope) core.Node {
						return field(tr.RunConfigOptRedirectInputFrom, input("run-config.stdinFile", tr.RunConfigOptRedirectInputFrom, tr.RunConfigOptFileRelativePlaceholder, true,
							func(c goRunConfig) string { return c.StdinFile }, func(c *goRunConfig, v string) { c.StdinFile = v }))
					}},
					core.Show{When: func() bool { return shown.Get()["outputFile"] || strings.TrimSpace(current().OutputFile) != "" }, Then: func(cx *core.Scope) core.Node {
						return field(tr.RunConfigOptSaveOutput, input("run-config.outputFile", tr.RunConfigOptSaveOutput, tr.RunConfigOptFileRelativePlaceholder, true,
							func(c goRunConfig) string { return c.OutputFile }, func(c *goRunConfig, v string) { c.OutputFile = v }))
					}},
					field(tr.DebugAdapter, adapter),
					core.Show{When: func() bool { return shown.Get()["beforeLaunch"] || len(current().BeforeLaunch) > 0 }, Then: func(cx *core.Scope) core.Node {
						return field(tr.RunConfigBeforeLaunch, w.runConfigBeforeLaunchEditor(cx, current, change, all))
					}},
					w.runConfigOptionChips(cx, current, change),
					core.Show{When: func() bool { return !template }, Then: func(cx *core.Scope) core.Node {
						return w.runConfigCommandPreview(cx, current)
					}},
				}}}},
		}}
}

func runConfigScope(c goRunConfig) string {
	if c.Task.Scope != "" {
		return c.Task.Scope
	}
	return "package"
}

func runConfigTargetValue(c goRunConfig) string {
	if c.Task.Package != "" || c.Task.Scope != "" {
		return c.Task.Package
	}
	if c.Task.Kind == workspace.GoTest {
		return "./..."
	}
	return "."
}

func runConfigInvalid(c goRunConfig) bool {
	if c.TypeID != "" {
		if strings.TrimSpace(c.Name) == "" {
			return true
		}
		if c.TypeID == "compound" || c.TypeID == "unity-editor" {
			return false
		}
		if spec := runConfigTypeSpecFor(c.TypeID); spec != nil {
			p := hydrateRunConfigParams(c)
			for _, f := range spec.Fields {
				if f.Control == rcFieldOutput {
					continue
				}
				if f.Visible != nil && !f.Visible(p) {
					continue
				}
				v := strings.TrimSpace(p[f.Key])
				if f.Required && v == "" {
					return true
				}
				if f.Validate != nil && v != "" && !f.Validate(v, p) {
					return true
				}
			}
			if spec.DebugOnly {
				localRoot, remoteRoot := strings.TrimSpace(c.LocalRoot), strings.TrimSpace(c.RemoteRoot)
				return (localRoot != "" && !filepath.IsLocal(localRoot)) || (remoteRoot != "" && !filepath.IsAbs(remoteRoot))
			}
			if directory := strings.TrimSpace(c.WorkingDirectory); directory != "" && !filepath.IsLocal(directory) {
				return true
			}
			if _, err := parseRunEnvironment(c.GenericEnvironment); err != nil {
				return true
			}
			return false
		}
		if c.TypeID == "js-launch" {
			return strings.TrimSpace(c.Executable) == "" || !validDebugPort(c.RemotePort)
		}
		if option, ok := runConfigTypeOption(c.TypeID); ok && option.debugOnly {
			return false
		}
		if strings.TrimSpace(c.Executable) == "" {
			return true
		}
		if directory := strings.TrimSpace(c.WorkingDirectory); directory != "" && !filepath.IsLocal(directory) {
			return true
		}
		if _, err := parseRunArguments(c.ArgumentsText); err != nil {
			return true
		}
		if _, err := parseRunEnvironment(c.GenericEnvironment); err != nil {
			return true
		}
		return false
	}
	if strings.TrimSpace(c.Name) == "" || strings.TrimSpace(runConfigTargetValue(c)) == "" {
		return true
	}
	for _, value := range []*string{c.ToolText, c.ProgramText} {
		if value != nil {
			if _, err := parseRunArguments(*value); err != nil {
				return true
			}
		}
	}
	if c.EnvironmentText != nil {
		_, err := parseRunEnvironment(*c.EnvironmentText)
		return err != nil
	}
	return false
}

func formatRunArguments(args []string) string {
	pieces := slices.Clone(args)
	for i, arg := range pieces {
		if arg == "" || strings.ContainsAny(arg, " \\'\"\t\r\n") {
			pieces[i] = strconv.Quote(arg)
		}
	}
	return strings.Join(pieces, " ")
}

func parseRunArguments(text string) ([]string, error) {
	var args []string
	var arg strings.Builder
	var quote rune
	var haveArg, escaped bool
	for _, r := range text {
		switch {
		case escaped:
			arg.WriteRune(r)
			escaped = false
		case r == '\\' && quote != '\'':
			escaped, haveArg = true, true
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				arg.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, haveArg = r, true
		case unicode.IsSpace(r):
			if haveArg {
				args = append(args, arg.String())
				arg.Reset()
				haveArg = false
			}
		default:
			arg.WriteRune(r)
			haveArg = true
		}
	}
	if escaped || quote != 0 || strings.ContainsRune(text, 0) {
		return nil, errors.New("invalid quoted arguments")
	}
	if haveArg {
		args = append(args, arg.String())
	}
	return args, nil
}

func parseRunEnvironment(text string) ([]string, error) {
	var entries []string
	for _, part := range strings.FieldsFunc(text, func(r rune) bool { return r == ';' || r == '\n' }) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		key, value, ok := strings.Cut(part, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" || strings.IndexFunc(key, unicode.IsSpace) >= 0 || strings.ContainsRune(part, 0) {
			return nil, errors.New("invalid environment variable")
		}
		entries = append(entries, key+"="+value)
	}
	return entries, nil
}

func runConfigResize(cx *core.Scope, size *core.Signal[core.Size], width, height func() core.Points) core.Node {
	var start core.Size
	change := func(w, h core.Points) {
		env := cx.Env().Window()
		size.Set(core.Size{
			Width:  min(max(w, 640), env.Width-48),
			Height: min(max(h, 300), env.Height-64),
		})
	}
	return core.View{TestID: "run-config.resize", Role: core.RoleAdjustable, LabelFunc: locales.For(cx).ResizeRunConfigurations,
		Focusable: func() bool { return true },
		Style: core.Style{Position: core.Absolute, Bottom: core.Pt(1), Right: core.Pt(1), Width: core.Pt(12), Height: core.Pt(12),
			BorderWidth: 0, Cursor: core.CursorNwseResize, ZIndex: 1},
		OnPan: func(e core.PanEvent) {
			switch e.Phase {
			case core.GestureBegan:
				start = core.Size{Width: width(), Height: height()}
			case core.GestureChanged, core.GestureEnded:
				change(start.Width+e.Translation.X, start.Height+e.Translation.Y)
			}
		}, OnKeyDown: func(e core.KeyEvent) bool {
			switch e.Key {
			case "left":
				change(width()-12, height())
			case "right":
				change(width()+12, height())
			case "up":
				change(width(), height()-12)
			case "down":
				change(width(), height()+12)
			default:
				return false
			}
			return true
		},
	}
}

func numberedRunName(name string, n int) string {
	return name + " (" + strconv.Itoa(n) + ")"
}
