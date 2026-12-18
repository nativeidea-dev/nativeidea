package workbench

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) associatedFilePatterns(root string) []string {
	if patterns, configured := w.fileAssociations.Get()[root]; configured {
		return patterns
	}
	return []string{"*.xlsx", "*.xls", "*.docx", "*.doc", "*.pptx", "*.ppt", "*.pdf"}
}

func matchesAssociatedFile(patterns []string, path string, operatingSystem core.OS) bool {
	name := filepath.Base(path)
	fold := operatingSystem == core.OSMacOS || operatingSystem == core.OSWindows
	if fold {
		name = strings.ToLower(name)
	}
	for _, pattern := range patterns {
		if fold {
			pattern = strings.ToLower(pattern)
		}
		if filetypes.MatchName(pattern, name) {
			return true
		}
	}
	return false
}

func fileTypesSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	ignored := core.NewSignal(cx, false)
	sectionTab := func(label string, showIgnored bool) core.Node {
		selected := func() bool { return ignored.Get() == showIgnored }
		return base.Tab{Label: label, Selected: selected, OnPress: func(core.PressEvent) { ignored.Set(showIgnored) },
			Style: core.Style{Padding: core.Symmetric(5, 9), CornerRadius: 4},
			StyleFunc: func() core.Style {
				style := hoverStyle(cx)
				if selected() {
					style.Background = cx.Palette().Colors["tabFill"]
				}
				return style
			}, Children: []core.Node{core.Text{Content: label}}}
	}
	return core.View{TestID: "settings.file-types", Style: fill, Children: []core.Node{
		core.View{Style: core.Style{Padding: core.Edges{Top: 14, Left: 20, Right: 20, Bottom: 4}}, Children: []core.Node{
			settingsBreadcrumb(cx, tr.EditorSettings, tr.FileTypes),
		}},
		core.View{Style: core.Style{Borders: core.Edges{Bottom: 1}},
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
			Children: []core.Node{
				base.Tabs{Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(6, 14), Wrap: core.Wrap}), Label: tr.FileTypes(),
					Children: []core.Node{sectionTab(tr.RecognizedFileTypes(), false), sectionTab(tr.IgnoredFilesAndFolders(), true)}},
			}},
		core.Scroll{Style: fill, Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				if ignored.Get() {
					return ignoredFileTypeSettings(cx, d)
				}
				return core.View{Style: core.Style{Padding: core.All(14), Gap: 12}, Children: []core.Node{
					recognizedFileTypes(cx, d),
					core.Text{Role: core.RoleHeader, Content: tr.AssociatedApplications(), Style: core.Style{FontWeight: ui.Semibold}},
					filePatternList(cx, d, "settings.associated", tr.FileNamePatterns(), "*.xlsx", d.associated.Get, d.associated.Set),
				}}
			}),
		}},
	}}
}

func ignoredFileTypeSettings(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	return core.View{Style: core.Style{Padding: core.All(14), Gap: 12}, Children: []core.Node{
		filePatternList(cx, d, "settings.filetype.ignored", tr.IgnoreFilesAndFolders(), "*.ext",
			func() []string { return d.fileTypes.Get().IgnoredPatterns() },
			func(patterns []string) {
				settings := d.fileTypes.Get()
				settings.IgnoredNames = append([]string{}, patterns...)
				d.fileTypes.Set(settings)
			}),
		filePatternList(cx, d, "settings.filetype.excluded", tr.ExcludePatterns(), "**/dist",
			func() []string { return d.fileTypes.Get().ExcludePatterns() },
			func(patterns []string) {
				settings := d.fileTypes.Get()
				settings.Exclude = append([]string{}, patterns...)
				d.fileTypes.Set(settings)
			}),
	}}
}

func filePatternList(cx *core.Scope, d *settingsDialog, id, label, placeholder string, patterns func() []string, setPatterns func([]string)) core.Node {
	tr := locales.For(cx)
	pattern := core.NewSignal(cx, "")
	var input core.Ref
	value := func() string { return strings.TrimSpace(pattern.Get()) }
	disabled := func() bool { return d.busy.Get() || value() == "" || slices.Contains(patterns(), value()) }
	add := func() {
		if disabled() {
			return
		}
		setPatterns(append(slices.Clone(patterns()), value()))
		pattern.Set("")
		input.Focus()
	}
	addButton := iconButton(cx, id+".add", tr.AddFilePattern, icons.Plus, 26, add)
	addButton.Disabled = disabled
	remove := func(name string) {
		setPatterns(slices.DeleteFunc(slices.Clone(patterns()), func(existing string) bool { return existing == name }))
	}
	return core.View{Style: core.Style{Gap: 5}, Children: []core.Node{
		core.Text{Content: label},
		core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
			ui.Input{Ref: &input, TestID: id + ".input", Label: label,
				Placeholder: placeholder, Disabled: d.busy.Get, Value: pattern.Get, OnChange: pattern.Set,
				OnSubmit: func(string) { add() }, Style: fill},
			addButton,
		}},
		core.Each(patterns, func(value string) string { return value }, func(cx *core.Scope, item func() string, _ func() int) core.Node {
			name := item()
			button := iconButton(cx, id+".remove", func() string {
				return tr.RemoveFilePattern(name)
			}, icons.Minus, 24, func() { remove(name) })
			button.Disabled = d.busy.Get
			return core.View{TestID: id + ".row", Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(2, 6)}),
				Children: []core.Node{core.Text{Content: name, Style: fill}, button}}
		}),
	}}
}
