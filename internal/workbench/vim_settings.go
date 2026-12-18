package workbench

import (
	"fmt"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/vim"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) vimSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	cx.Effect(func() {
		if !w.vimRC.Get().Loaded {
			w.reloadVimRC()
		}
	})
	enabled := settingsCheckbox(cx, "settings.vim.enabled", tr.VimEnableEmulation,
		func() bool { return d.vim.Get().Enabled }, func(value bool) {
			d.vim.Update(func(settings vim.Settings) vim.Settings { settings.Enabled = value; return settings })
		})
	reset := ui.Button{TestID: "settings.vim.reset", TextFunc: tr.VimResetDefaults, Variant: ui.ButtonOutline,
		Disabled: func() bool { return len(d.vim.Get().Handlers) == 0 }, OnPress: func() {
			d.vim.Update(func(settings vim.Settings) vim.Settings {
				settings.Handlers = map[string]vim.Handler{}
				return settings
			})
		}}
	reload := ui.Button{TestID: "settings.vim.reload", TextFunc: tr.VimReloadConfiguration, Variant: ui.ButtonOutline,
		OnPress: w.reloadVimRC}
	body := core.View{Style: core.Style{AlignSelf: core.AlignStretch, Gap: 10}, Children: []core.Node{
		enabled,
		w.vimRCSettings(cx, reload),
		w.vimConflictSettings(cx, d, reset),
	}}
	return paddedSettingsPage("settings.vim", settingsBreadcrumb(cx, tr.EditorSettings, tr.VimSettings),
		core.Edges{Top: 6, Left: 20, Right: 24, Bottom: 20}, body)
}

func (w *workbench) vimRCSettings(cx *core.Scope, reload core.Node) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		status := w.vimRC.Get()
		children := []core.Node{
			core.View{Style: row.Merge(core.Style{AlignSelf: core.AlignStretch, Gap: 8}), Children: []core.Node{
				core.Text{ContentFunc: tr.VimConfigurationFile, Style: core.Style{FontWeight: ui.Semibold}},
				core.View{Style: fill}, reload,
			}},
		}
		if status.Error != "" {
			children = append(children, core.Text{TestID: "settings.vim.error", ContentFunc: func() string {
				return tr.VimReloadError(status.Error)
			}, StyleFunc: ui.Colored(role(cx, "danger"))})
		} else if status.Path == "" {
			children = append(children, core.Text{TestID: "settings.vim.path", ContentFunc: tr.VimNoConfigurationFile,
				StyleFunc: ui.Colored(role(cx, "textMuted"))})
		} else {
			children = append(children, core.Text{TestID: "settings.vim.path", Content: status.Path, MaxLines: 2})
			if status.MappingCount > 0 {
				children = append(children, core.Text{TestID: "settings.vim.mappingCount", ContentFunc: func() string {
					return tr.VimMappingsFound(fmt.Sprint(status.MappingCount))
				}, StyleFunc: ui.Colored(role(cx, "textMuted"))})
			}
		}
		children = append(children,
			core.Text{TestID: "settings.vim.configuration.support", ContentFunc: tr.VimConfigurationSupport,
				StyleFunc: ui.Colored(role(cx, "textMuted"))},
			core.Text{TestID: "settings.vim.configuration.clipboard", ContentFunc: tr.VimClipboardHelp,
				StyleFunc: ui.Colored(role(cx, "textMuted"))},
		)
		if len(status.Ignored) > 0 {
			children = append(children, core.Text{ContentFunc: tr.VimIgnoredLines, Style: core.Style{FontWeight: ui.Semibold}})
			for _, item := range status.Ignored {
				item := item
				children = append(children, core.Text{TestID: fmt.Sprintf("settings.vim.ignored.%d", item.Number),
					ContentFunc: func() string {
						return tr.VimIgnoredLine(fmt.Sprint(item.Number), item.Text, vimIgnoredReason(tr, item.Reason))
					},
					Style:     core.Style{MaxWidth: core.Pct(100)},
					StyleFunc: ui.Colored(role(cx, "textMuted"))})
			}
		}
		return core.View{TestID: "settings.vim.configuration", Style: core.Style{AlignSelf: core.AlignStretch, Direction: core.Column, Gap: 7}, Children: children}
	})
}

func vimIgnoredReason(tr locales.Messages, reason string) string {
	switch reason {
	case "source-not-read":
		return tr.VimIgnoredSource()
	case "mapping-inactive", "mapping-unsupported":
		return tr.VimIgnoredMappingInactive()
	case "mapping-syntax":
		return tr.VimIgnoredMappingSyntax()
	default:
		return tr.VimIgnoredUnsupported()
	}
}

func (w *workbench) vimConflictSettings(cx *core.Scope, d *settingsDialog, reset core.Node) core.Node {
	tr := locales.For(cx)
	macOS := cx.Env().OS() == core.OSMacOS
	widths := []core.Length{core.Pt(90), core.Pt(180), core.Pt(240), core.Pt(112)}
	cell := func(text core.Node, width core.Length, header bool) core.Node {
		style := core.Style{Width: width, MinWidth: width, FlexShrink: core.NoShrink, Padding: core.Symmetric(5, 7)}
		if header {
			return core.View{Role: core.RoleColumnHeader, Style: style.Merge(core.Style{FontWeight: ui.Semibold}), Children: []core.Node{text}}
		}
		return core.View{Style: style, Children: []core.Node{text}}
	}
	columns := func() core.Node {
		return core.View{Role: core.RoleRow, Style: row.Merge(core.Style{AlignSelf: core.AlignStart, Gap: 4}), Children: []core.Node{
			cell(core.Text{ContentFunc: tr.VimShortcut}, widths[0], true),
			cell(core.Text{ContentFunc: tr.VimIDEAction}, widths[1], true),
			cell(core.Text{ContentFunc: tr.VimMeaning}, widths[2], true),
			cell(core.Text{ContentFunc: tr.VimHandler}, widths[3], true),
		}}
	}
	rows := func() []core.Node {
		actions := w.vimIDEActions(d.keymap.Get(), macOS, tr)
		out := make([]core.Node, 0, len(vim.Conflicts))
		for _, conflict := range vim.Conflicts {
			if conflict.HiddenFromSettings {
				continue
			}
			conflict := conflict
			labels := actions[vim.NormalizeStroke(conflict.Stroke)]
			actionText := strings.Join(labels, ", ")
			if actionText == "" {
				actionText = tr.VimNoIDEAction()
			}
			picker := w.welcomeSelect(cx, welcomePicker{
				id:    "settings.vim.handler." + strings.NewReplacer("+", ".", "[", "bracket").Replace(vim.NormalizeStroke(conflict.Stroke)),
				label: func() string { return tr.VimHandler() + " " + conflict.Stroke }, minWidth: 90,
				options: []func() string{tr.VimVimHandler, tr.VimIDEHandler},
				selected: func() int {
					if vim.HandlerFor(d.vim.Get(), conflict.Stroke) == vim.HandlerIDE {
						return 1
					}
					return 0
				},
				choose: func(index int) {
					d.vim.Update(func(settings vim.Settings) vim.Settings {
						settings = vim.CloneSettings(settings)
						selected := vim.HandlerVim
						if index == 1 {
							selected = vim.HandlerIDE
						}
						if selected == conflict.Default {
							delete(settings.Handlers, vim.NormalizeStroke(conflict.Stroke))
						} else {
							settings.Handlers[vim.NormalizeStroke(conflict.Stroke)] = selected
						}
						return settings
					})
				},
			})
			out = append(out, core.View{Role: core.RoleRow, Style: row.Merge(core.Style{AlignSelf: core.AlignStart, Gap: 4}), Children: []core.Node{
				cell(core.Text{Content: formatKeymapBinding(cx, conflict.Stroke)}, widths[0], false),
				cell(core.Text{Content: actionText, MaxLines: 2}, widths[1], false),
				cell(core.Text{ContentFunc: vimConflictMeaning(tr, conflict.Stroke), MaxLines: 2}, widths[2], false),
				cell(picker, widths[3], false),
			}})
		}
		return out
	}
	title := settingsSectionTitle(cx, tr.VimShortcutConflicts)
	title.Style.Margin.Left = 0
	return core.View{TestID: "settings.vim.conflicts", Style: core.Style{AlignSelf: core.AlignStretch, Direction: core.Column, Gap: 8}, Children: []core.Node{
		title,
		core.Text{ContentFunc: tr.VimConflictIntro, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		core.Text{TestID: "settings.vim.conflicts.behavior", ContentFunc: tr.VimConflictBehavior,
			StyleFunc: ui.Colored(role(cx, "textMuted"))},
		core.Scroll{TestID: "settings.vim.conflicts.scroll", Style: core.Style{MaxHeight: core.Pt(350), AlignSelf: core.AlignStretch, BorderWidth: 1,
			BorderColor: role(cx, "line")(), CornerRadius: 4}, Children: []core.Node{
			core.View{Role: core.RoleTable, LabelFunc: tr.VimShortcutConflicts, Style: core.Style{Direction: core.Column, Padding: core.All(3)}, Children: append([]core.Node{columns()}, rows()...)},
		}},
		core.View{Style: row.Merge(core.Style{AlignSelf: core.AlignStart}), Children: []core.Node{reset}},
	}}
}

func (w *workbench) vimIDEActions(keymap map[string]string, macOS bool, tr locales.Messages) map[string][]string {
	actions := make(map[string][]string)
	for _, action := range w.actions {
		for _, shortcut := range action.shortcuts(keymap, macOS) {
			if isMouseKeymapBinding(shortcut) {
				continue
			}
			stroke, rest, hasMore := strings.Cut(shortcut, " ")
			if hasMore || rest != "" {
				continue
			}
			label := keymapBindingLabel(stroke, macOS)
			for _, conflict := range vim.Conflicts {
				if label == conflict.Stroke {
					actions[vim.NormalizeStroke(conflict.Stroke)] = append(actions[vim.NormalizeStroke(conflict.Stroke)], action.label(tr))
				}
			}
		}
	}
	return actions
}

func vimConflictMeaning(tr locales.Messages, stroke string) func() string {
	switch vim.NormalizeStroke(stroke) {
	case "escape":
		return tr.VimEscapeMeaning
	case "ctrl+[":
		return tr.VimCtrlBracketMeaning
	case "ctrl+a":
		return tr.VimCtrlAMeaning
	case "ctrl+b":
		return tr.VimCtrlBMeaning
	case "ctrl+c":
		return tr.VimCtrlCMeaning
	case "ctrl+d":
		return tr.VimCtrlDMeaning
	case "ctrl+e":
		return tr.VimCtrlEMeaning
	case "ctrl+f":
		return tr.VimCtrlFMeaning
	case "ctrl+i":
		return tr.VimCtrlIMeaning
	case "ctrl+k":
		return tr.VimCtrlKMeaning
	case "ctrl+n":
		return tr.VimCtrlNMeaning
	case "ctrl+o":
		return tr.VimCtrlOMeaning
	case "ctrl+p":
		return tr.VimCtrlPMeaning
	case "ctrl+q":
		return tr.VimCtrlQMeaning
	case "ctrl+r":
		return tr.VimCtrlRMeaning
	case "ctrl+t":
		return tr.VimCtrlTMeaning
	case "ctrl+u":
		return tr.VimCtrlUMeaning
	case "ctrl+v":
		return tr.VimCtrlVMeaning
	case "ctrl+w":
		return tr.VimCtrlWMeaning
	case "ctrl+x":
		return tr.VimCtrlXMeaning
	default:
		return tr.VimCtrlYMeaning
	}
}
