package workbench

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) compoundRunConfigForm(cx *core.Scope, tree *projectTree, current func() goRunConfig,
	change func(func(*goRunConfig)), all func() []goRunConfig) core.Node {
	tr := locales.For(cx)
	config := core.Untracked(cx, current)
	rows := core.Each(func() []goRunConfig {
		currentConfig := current()
		var candidates []goRunConfig
		for _, candidate := range all() {
			if candidate.ID == currentConfig.ID || slices.Contains(currentConfig.CompoundIDs, candidate.ID) {
				candidates = append(candidates, candidate)
				continue
			}
			if !compoundWouldCycle(currentConfig.ID, candidate.ID, all()) {
				candidates = append(candidates, candidate)
			}
		}
		return candidates
	}, func(candidate goRunConfig) string { return candidate.ID }, func(cx *core.Scope, candidate func() goRunConfig, _ func() int) core.Node {
		item := candidate()
		check := welcomeCheckbox(cx, "run-config.compound.member."+item.ID, func() string {
			return candidate().Name
		}, func() bool {
			return slices.Contains(current().CompoundIDs, candidate().ID)
		}, func(checked bool) {
			id := candidate().ID
			change(func(config *goRunConfig) {
				if checked {
					if !slices.Contains(config.CompoundIDs, id) {
						config.CompoundIDs = append(config.CompoundIDs, id)
					}
					return
				}
				config.CompoundIDs = slices.DeleteFunc(slices.Clone(config.CompoundIDs), func(member string) bool {
					return member == id
				})
			})
		})
		check.Children = []core.Node{
			icons.View(runConfigGlyph(item), 14, nil),
			core.Text{ContentFunc: func() string { return candidate().Name }, Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}},
		}
		return core.View{Style: row.Merge(core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 6), Gap: 8}),
			Children: []core.Node{check}}
	})
	shown := core.NewSignalFunc(cx, map[string]bool{}, nil)
	content := core.View{TestID: "run-config.compound.members", Style: core.Style{Gap: 8}, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
			core.Text{ContentFunc: tr.RunConfigMembers, Style: core.Style{FontWeight: ui.Semibold}},
			core.View{Style: fill},
			w.runConfigModifyOptionsButton(cx, current, change, shown),
		}},
		rows,
		core.Show{When: func() bool { return shown.Get()["beforeLaunch"] || len(current().BeforeLaunch) > 0 }, Then: func(cx *core.Scope) core.Node {
			return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
				core.Text{ContentFunc: tr.RunConfigBeforeLaunch, StyleFunc: ui.Colored(role(cx, "secondary"))},
				w.runConfigBeforeLaunchEditor(cx, current, change, all),
			}}
		}},
	}}
	return w.specialRunConfigForm(cx, tree, current, change, config, content)
}

func (w *workbench) unityEditorRunConfigForm(cx *core.Scope, tree *projectTree, current func() goRunConfig,
	change func(func(*goRunConfig))) core.Node {
	config := core.Untracked(cx, current)
	return w.specialRunConfigForm(cx, tree, current, change, config,
		core.Text{TestID: "run-config.unity.note", ContentFunc: locales.For(cx).RunConfigUnityUnavailable,
			Style: core.Style{MaxWidth: core.Pct(100)}, StyleFunc: ui.Colored(role(cx, "textMuted"))})
}

func (w *workbench) unsupportedDebugRunConfigForm(cx *core.Scope, tree *projectTree, current func() goRunConfig,
	change func(func(*goRunConfig))) core.Node {
	config := core.Untracked(cx, current)
	return w.specialRunConfigForm(cx, tree, current, change, config,
		core.Text{TestID: "run-config.adapter.note", ContentFunc: locales.For(cx).RunConfigDebugTypeUnavailable,
			Style: core.Style{MaxWidth: core.Pct(100)}, StyleFunc: ui.Colored(role(cx, "textMuted"))})
}

func (w *workbench) goRemoteRunConfigForm(cx *core.Scope, tree *projectTree, current func() goRunConfig,
	change func(func(*goRunConfig))) core.Node {
	tr := locales.For(cx)
	input := func(id string, label, placeholder func() string, value func(goRunConfig) string, set func(*goRunConfig, string)) core.Input {
		return core.Input{TestID: id, LabelFunc: label, PlaceholderFunc: placeholder, NoAutoCorrect: true,
			Value:    func() string { return value(current()) },
			OnChange: func(value string) { change(func(config *goRunConfig) { set(config, value) }) },
			Style:    fill.Merge(core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1}),
			StyleFunc: func() core.Style {
				style := w.textStyle(bodySize).Merge(settingsFieldStyle(cx))
				style.FontFamily = codeFont
				return style
			}}
	}
	field := func(label func() string, control core.Node) core.Node {
		return core.View{Style: core.Style{Gap: 5}, Children: []core.Node{
			core.Text{ContentFunc: label, StyleFunc: ui.Colored(role(cx, "secondary"))},
			control,
		}}
	}
	host := input("run-config.remote.host", tr.RunConfigRemoteHost, nil,
		func(config goRunConfig) string { return config.RemoteHost }, func(config *goRunConfig, value string) { config.RemoteHost = value })
	host.Invalid = func() bool { return strings.TrimSpace(current().RemoteHost) == "" }
	port := input("run-config.remote.port", tr.RunConfigRemotePort, nil,
		func(config goRunConfig) string { return config.RemotePort }, func(config *goRunConfig, value string) { config.RemotePort = value })
	port.Invalid = func() bool { return !validDebugPort(current().RemotePort) }
	localRoot := input("run-config.remote.localRoot", tr.RunConfigLocalRoot, tr.SettingsTerminalProjectRoot,
		func(config goRunConfig) string { return config.LocalRoot }, func(config *goRunConfig, value string) { config.LocalRoot = value })
	localRoot.Invalid = func() bool {
		value := strings.TrimSpace(current().LocalRoot)
		return value != "" && !filepath.IsLocal(value)
	}
	remoteRoot := input("run-config.remote.remoteRoot", tr.RunConfigRemoteRoot, nil,
		func(config goRunConfig) string { return config.RemoteRoot }, func(config *goRunConfig, value string) { config.RemoteRoot = value })
	remoteRoot.Invalid = func() bool {
		value := strings.TrimSpace(current().RemoteRoot)
		return value != "" && !filepath.IsAbs(value)
	}
	content := core.View{TestID: "run-config.remote.form", Style: core.Style{Gap: 10}, Children: []core.Node{
		core.Text{TestID: "run-config.remote.hint", ContentFunc: tr.RunConfigGoRemoteHint, Style: core.Style{FontFamily: codeFont, FontSize: labelSize},
			StyleFunc: ui.Colored(role(cx, "textMuted"))},
		core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
			field(tr.RunConfigRemoteHost, host), field(tr.RunConfigRemotePort, port),
		}},
		field(tr.RunConfigLocalRoot, localRoot),
		field(tr.RunConfigRemoteRoot, remoteRoot),
	}}
	return w.specialRunConfigForm(cx, tree, current, change, core.Untracked(cx, current), content)
}

func validDebugPort(value string) bool {
	port, err := strconv.Atoi(strings.TrimSpace(value))
	return err == nil && port > 0 && port <= 65535
}

func (w *workbench) specialRunConfigForm(cx *core.Scope, tree *projectTree, current func() goRunConfig,
	change func(func(*goRunConfig)), config goRunConfig, content core.Node) core.Node {
	tr := locales.For(cx)
	width := core.NewSignal(cx, core.Points(600))
	name := core.Input{TestID: "run-config.name", LabelFunc: tr.ConfigurationName, NoAutoCorrect: true,
		Value:     func() string { return current().Name },
		OnChange:  func(value string) { change(func(config *goRunConfig) { config.Name = value }) },
		Style:     fill.Merge(core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1}),
		StyleFunc: func() core.Style { return w.textStyle(bodySize).Merge(settingsFieldStyle(cx)) },
		Invalid:   func() bool { return strings.TrimSpace(current().Name) == "" }}
	shared := welcomeCheckbox(cx, "run-config.shared", tr.StoreRunConfigurationAsProjectFile,
		func() bool { return current().Shared }, func(value bool) {
			change(func(config *goRunConfig) { config.Shared = value })
		})
	shared.Disabled = func() bool { return !tree.trusted.Get() }
	header := core.View{Style: row.Merge(core.Style{Gap: 16, RowGap: 8}), StyleFunc: func() core.Style {
		if width.Get() < 480 {
			return core.Style{Direction: core.Column, AlignItems: core.AlignStretch}
		}
		return core.Style{}
	}, Children: []core.Node{name, shared}}
	field := core.View{Style: core.Style{Gap: 4}, StyleFunc: func() core.Style {
		if width.Get() < 360 {
			return core.Style{Direction: core.Column}
		}
		return core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignStart}
	}, Children: []core.Node{
		core.View{StyleFunc: func() core.Style {
			if width.Get() < 360 {
				return core.Style{}
			}
			return core.Style{Width: core.Pt((width.Get() - 32) * .328), FlexShrink: core.NoShrink, MinHeight: core.Pt(28), JustifyContent: core.JustifyCenter}
		}, Children: []core.Node{core.Text{ContentFunc: tr.ConfigurationName,
			StyleFunc: func() core.Style { return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "secondary")()}) }}}},
		core.View{Style: fill, Children: []core.Node{header}},
	}}
	typeName := runConfigTypeLabel(tr, config.TypeID)
	typeIcon := runConfigTypeIcon(config.TypeID)
	return core.View{TestID: "run-config.form", OnLayout: func(bounds core.Bounds) { width.Set(bounds.Size.Width) },
		Style: fill.Merge(core.Style{Padding: core.Edges{Left: 16, Right: 16, Top: 12}, Gap: 8}), Children: []core.Node{
			core.View{Style: core.Style{Padding: core.Edges{Bottom: 10}, Borders: core.Edges{Bottom: 1}},
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "popupBorder")()} }, Children: []core.Node{field}},
			core.Scroll{TestID: "run-config.settings", Style: fill, Children: []core.Node{core.View{
				Style: core.Style{Gap: 8, Padding: core.Edges{Right: 10, Bottom: 12}}, Children: []core.Node{
					core.View{Style: row.Merge(core.Style{Height: core.Pt(18), Gap: 6}), Children: []core.Node{
						icons.View(typeIcon, 13, nil), core.Text{Content: typeName, Style: core.Style{FontWeight: ui.Semibold}},
					}},
					content,
				},
			}}},
		}}
}

func compoundWouldCycle(parentID, candidateID string, configs []goRunConfig) bool {
	if parentID == candidateID {
		return true
	}
	visited := make(map[string]bool)
	var contains func(string) bool
	contains = func(id string) bool {
		if id == parentID {
			return true
		}
		if visited[id] {
			return false
		}
		visited[id] = true
		index := slices.IndexFunc(configs, func(config goRunConfig) bool { return config.ID == id })
		if index < 0 {
			return false
		}
		for _, childID := range configs[index].CompoundIDs {
			if contains(childID) {
				return true
			}
		}
		return false
	}
	return contains(candidateID)
}
