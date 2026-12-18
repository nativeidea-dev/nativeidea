package workbench

import (
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) genericRunConfigForm(cx *core.Scope, tree *projectTree, current func() goRunConfig,
	change func(func(*goRunConfig))) core.Node {
	tr := locales.For(cx)
	config := core.Untracked(cx, current)
	width := core.NewSignal(cx, core.Points(600))
	wide := func() bool { return width.Get() > 360 }
	input := func(id string, label, placeholder func() string, get func(goRunConfig) string,
		set func(*goRunConfig, string)) core.Input {
		return core.Input{TestID: id, LabelFunc: label, PlaceholderFunc: placeholder, NoAutoCorrect: true,
			Value: func() string { return get(current()) }, OnChange: func(value string) { change(func(c *goRunConfig) { set(c, value) }) },
			Style: fill.Merge(core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1}),
			StyleFunc: func() core.Style {
				style := w.textStyle(bodySize).Merge(settingsFieldStyle(cx))
				style.FontFamily = codeFont
				return style
			}}
	}
	field := func(label func() string, control core.Node) core.Node {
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
				return core.Style{Width: core.Pt((width.Get() - 32) * .328), FlexShrink: core.NoShrink, MinHeight: core.Pt(28), JustifyContent: core.JustifyCenter}
			}, Children: []core.Node{core.Text{ContentFunc: label,
				StyleFunc: func() core.Style { return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "secondary")()}) }}}},
			core.View{Style: fill, Children: []core.Node{control}},
		}}
	}
	name := input("run-config.name", tr.ConfigurationName, nil, func(c goRunConfig) string { return c.Name },
		func(c *goRunConfig, value string) { c.Name = value })
	name.Invalid = func() bool { return strings.TrimSpace(current().Name) == "" }
	shared := welcomeCheckbox(cx, "run-config.shared", tr.StoreRunConfigurationAsProjectFile,
		func() bool { return current().Shared }, func(value bool) {
			change(func(c *goRunConfig) { c.Shared = value })
		})
	shared.Disabled = func() bool { return !tree.trusted.Get() }

	executable := input("run-config.executable", tr.RunConfigExecutable, nil,
		func(c goRunConfig) string { return c.Executable }, func(c *goRunConfig, value string) { c.Executable = value })
	executable.Invalid = func() bool { return strings.TrimSpace(current().Executable) == "" }
	arguments := input("run-config.generic-args", tr.RunProgramArguments, nil,
		func(c goRunConfig) string { return c.ArgumentsText }, func(c *goRunConfig, value string) { c.ArgumentsText = value })
	arguments.Invalid = func() bool {
		_, err := parseRunArguments(current().ArgumentsText)
		return err != nil
	}
	directory := input("run-config.generic-dir", tr.WorkingDirectory, tr.SettingsTerminalProjectRoot,
		func(c goRunConfig) string { return c.WorkingDirectory }, func(c *goRunConfig, value string) { c.WorkingDirectory = value })
	directory.Invalid = func() bool {
		value := strings.TrimSpace(current().WorkingDirectory)
		return value != "" && !filepath.IsLocal(value)
	}
	browse := iconButton(cx, "run-config.generic-dir.browse", tr.RunBrowse, icons.OpenFolder, 20, func() {
		start := filepath.Join(tree.root.Path, current().WorkingDirectory)
		cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.WorkingDirectory(), Start: start}, func(dirs []core.Directory, err error) {
			if err != nil || len(dirs) == 0 || w.project.Get() != tree {
				return
			}
			relative, err := filepath.Rel(tree.root.Path, dirs[0].Path)
			if err == nil && filepath.IsLocal(relative) {
				change(func(c *goRunConfig) { c.WorkingDirectory = relative })
			}
		})
	})
	environment := input("run-config.generic-env", tr.RunEnvironment, nil,
		func(c goRunConfig) string { return c.GenericEnvironment },
		func(c *goRunConfig, value string) { c.GenericEnvironment = value })
	environment.Invalid = func() bool {
		_, err := parseRunEnvironment(current().GenericEnvironment)
		return err != nil
	}

	header := core.View{Style: row.Merge(core.Style{Gap: 16, RowGap: 8}), StyleFunc: func() core.Style {
		if width.Get() < 480 {
			return core.Style{Direction: core.Column, AlignItems: core.AlignStretch}
		}
		return core.Style{}
	}, Children: []core.Node{name, shared}}
	typeLabel := runConfigTypeLabel(tr, config.TypeID)
	icon := runConfigTypeIcon(config.TypeID)
	return core.View{TestID: "run-config.form", OnLayout: func(bounds core.Bounds) { width.Set(bounds.Size.Width) },
		Style: fill.Merge(core.Style{Padding: core.Edges{Left: 16, Right: 16, Top: 12}, Gap: 8}),
		Children: []core.Node{
			core.View{Style: core.Style{Padding: core.Edges{Bottom: 10}, Borders: core.Edges{Bottom: 1}},
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "popupBorder")()} },
				Children:  []core.Node{field(tr.ConfigurationName, header)}},
			core.Scroll{TestID: "run-config.settings", Style: fill, Children: []core.Node{core.View{Style: core.Style{Gap: 8, Padding: core.Edges{Right: 10, Bottom: 12}},
				Children: []core.Node{
					core.View{Style: row.Merge(core.Style{Height: core.Pt(18), Gap: 6}), Children: []core.Node{
						icons.View(icon, 13, nil), core.Text{Content: typeLabel, Style: core.Style{FontWeight: ui.Semibold}},
					}},
					field(tr.RunConfigExecutable, executable),
					field(tr.RunProgramArguments, arguments),
					field(tr.WorkingDirectory, core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{directory, browse}}),
					field(tr.RunEnvironment, core.View{Style: core.Style{Gap: 4}, Children: []core.Node{environment,
						core.Text{ContentFunc: tr.RunEnvironmentHint, Style: core.Style{FontSize: labelSize},
							StyleFunc: ui.Colored(role(cx, "textMuted"))}}}),
				}}}},
		}}
}
