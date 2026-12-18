package workbench

import (
	"slices"
	"strconv"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func naturalLanguagesSettingsView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	return settingsPage(cx, "settings.naturalLanguages", []func() string{tr.EditorSettings, tr.SettingsNaturalLanguages},
		settingsSectionTitle(cx, tr.SettingsLanguages),
		core.View{Style: row.Merge(core.Style{AlignSelf: core.AlignStretch, Wrap: core.Wrap, Gap: 16}), Children: []core.Node{
			core.View{Style: core.Style{Gap: 4, FlexGrow: 1, FlexBasis: core.Pt(240)}, Children: []core.Node{
				core.Text{ContentFunc: tr.SettingsSpellingEnglish},
				core.Text{ContentFunc: tr.SettingsSpellingBundled, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}},
			core.Text{ContentFunc: tr.SettingsSpellingUsedBy, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}},
	)
}

func spellingTargetLabel(tr locales.Messages, target string) string {
	switch target {
	case "project":
		return tr.SettingsSpellingProject()
	case "application":
		return tr.SettingsSpellingApplication()
	default:
		return target
	}
}

func (w *workbench) spellingSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	const (
		prefix                       = "settings.spelling."
		defaultDictionaryLabelWidth  = 60
		defaultDictionaryPickerWidth = 90
	)
	var finishCustom, finishWords func(bool)
	finish := func(discard bool) {
		if finishCustom != nil {
			finishCustom(discard)
		}
		if finishWords != nil {
			finishWords(discard)
		}
	}
	d.finishSpellingEdit = finish
	cx.Cleanup(func() { d.finishSpellingEdit = nil })
	scope := core.NewSignal(cx, d.projectRoot != "")
	hint := func(label func() string) core.Node {
		return core.Text{ContentFunc: label, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
	}
	custom, done := spellingList(cx, prefix+"dictionaries", tr.SettingsSpellingDictionaries, tr.SettingsSpellingPath, "~/dictionaries/team.dic", tr.SettingsSpellingNoDictionaries, true,
		func() []string { return d.spelling.Get().Dictionaries },
		func(entries []string) {
			d.spelling.Update(func(p spellingDraft) spellingDraft { p.Dictionaries = entries; return p })
		})
	finishCustom = done
	accepted := core.Dynamic(func(cx *core.Scope) core.Node {
		project := scope.Get()
		label, note := tr.SettingsSpellingApplication, tr.SettingsSpellingApplicationHint
		if project {
			label, note = tr.SettingsSpellingProject, tr.SettingsSpellingProjectHint
		}
		list, commit := spellingList(cx, prefix+"words", label, tr.SettingsSpellingWord, "word", tr.SettingsSpellingNoWords, false,
			func() []string {
				if project {
					return d.spelling.Get().Project
				}
				return d.spelling.Get().Application
			}, func(entries []string) {
				d.spelling.Update(func(p spellingDraft) spellingDraft {
					if project {
						p.Project = entries
					} else {
						p.Application = entries
					}
					return p
				})
			})
		finishWords = commit
		nodes := []core.Node{list, hint(note)}
		if d.projectRoot == "" {
			nodes = append([]core.Node{core.Text{ContentFunc: label}}, nodes...)
		}
		return core.View{TestID: prefix + "wordPanel", Role: core.RoleRegion, LabelFunc: label,
			Style: core.Style{AlignSelf: core.AlignStretch, Gap: 6, Padding: core.Edges{Top: 4}}, Children: nodes}
	})
	var tabs core.Node
	if d.projectRoot != "" {
		tab := func(project bool, id string, label func() string) core.Node {
			node := w.findTab(cx, label(), func() bool { return scope.Get() == project }, func() {
				if scope.Get() != project {
					if finishWords != nil {
						finishWords(false)
					}
					scope.Set(project)
				}
			}).(base.Button)
			node.TestID = prefix + id
			node.Style.Padding = core.Symmetric(0, 9)
			node.Style.CornerRadius = 6
			node.Children = []core.Node{core.Text{ContentFunc: label, MaxLines: 1, StyleFunc: func() core.Style {
				return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")()})
			}}}
			return node
		}
		tabs = base.Tabs{TestID: prefix + "scopes", LabelFunc: tr.SettingsSpellingAccepted,
			Style: row.Merge(core.Style{Gap: 2, Wrap: core.Wrap, MinHeight: core.Pt(30), Padding: core.Symmetric(3, 0)}), Children: []core.Node{
				tab(true, "project", tr.SettingsSpellingProject), tab(false, "application", tr.SettingsSpellingApplication),
			}}
	}
	targets := core.NewMemoFunc(cx, func() []string { return d.spelling.Get().targets(d.projectRoot != "") }, slices.Equal)
	dictionariesTitle := settingsSectionTitle(cx, tr.SettingsSpellingDictionaries)
	dictionariesTitle.Style.Margin.Top = 24
	return settingsPage(cx, "settings.spelling", []func() string{tr.EditorSettings, tr.SettingsNaturalLanguages, tr.SettingsSpelling},
		labeledField(defaultDictionaryLabelWidth, settingsLabelWithColon(cx, tr.SettingsSpellingDefault), core.View{
			TestID: prefix + "defaultControls",
			Style:  core.Style{Gap: 6, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), AlignItems: core.AlignStart},
			Children: []core.Node{core.View{Style: core.Style{Width: core.Pt(defaultDictionaryPickerWidth), AlignSelf: core.AlignStart}, Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
				options := targets.Get()
				labels := make([]func() string, len(options))
				for i, target := range options {
					labels[i] = func() string { return spellingTargetLabel(tr, target) }
				}
				return w.welcomeSelect(cx, welcomePicker{id: prefix + "default", label: tr.SettingsSpellingDefault, options: labels,
					selected: func() int { return slices.Index(options, d.spelling.Get().target(d.projectRoot != "")) },
					choose: func(i int) {
						d.spelling.Update(func(p spellingDraft) spellingDraft { p.Default = options[i]; return p })
					}})
			})}}, core.View{TestID: prefix + "defaultHint", Style: core.Style{AlignSelf: core.AlignStretch}, Children: []core.Node{hint(tr.SettingsSpellingDefaultHint)}}},
		}),
		dictionariesTitle,
		core.Text{ContentFunc: tr.SettingsSpellingFiles},
		custom,
		core.View{TestID: prefix + "dictionariesHint", Style: core.Style{AlignSelf: core.AlignStretch}, Children: []core.Node{hint(tr.SettingsSpellingFilesHint)}},
		settingsSectionTitle(cx, tr.SettingsSpellingAccepted),
		tabs, accepted,
	)
}

// Keep row identity independent of its text so typing does not remount the input.
func spellingList(cx *core.Scope, id string, label, itemLabel func() string, placeholder string, empty func() string, mono bool,
	get func() []string, set func([]string)) (core.Node, func(bool)) {
	tr := locales.For(cx)
	selected, editing := core.NewSignal(cx, -1), core.NewSignal(cx, -1)
	var before []string
	var editEpoch uint64
	var ref core.Ref
	count := core.NewMemo(cx, func() int { return len(get()) })
	finish := func(discard bool) {
		if editing.Get() < 0 {
			return
		}
		editing.Set(-1)
		if discard {
			set(before)
		} else {
			set(spellingEntries(get()))
		}
		if selected.Get() >= len(get()) {
			selected.Set(-1)
		}
	}
	edit := func(index int) {
		finish(false)
		if index < 0 || index > len(get()) {
			return
		}
		before = slices.Clone(get())
		if index == len(get()) {
			set(append(slices.Clone(get()), ""))
		}
		selected.Set(index)
		editEpoch++
		editing.Set(index)
	}
	remove := func() {
		index := selected.Get()
		if index < 0 || index >= len(get()) {
			return
		}
		editing.Set(-1)
		set(slices.Delete(slices.Clone(get()), index, index+1))
		selected.Set(-1)
		ref.Focus()
	}
	valid := func() bool { return selected.Get() >= 0 && selected.Get() < count.Get() }
	add := iconButton(cx, id+".add", tr.AddConfiguration, icons.Plus, 22, func() { finish(false); edit(len(get())) })
	minus := iconButton(cx, id+".remove", tr.RemoveConfiguration, icons.Minus, 22, remove)
	pencil := iconButton(cx, id+".edit", tr.SettingsIssueEdit, icons.Edit, 22, func() { edit(selected.Get()) })
	minus.Disabled, pencil.Disabled = func() bool { return !valid() }, func() bool { return !valid() }
	style := core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 8), MinWidth: core.Pt(0), AlignSelf: core.AlignStretch}
	if mono {
		style.FontFamily = codeFont
	}
	rows := core.Dynamic(func(cx *core.Scope) core.Node {
		length := count.Get()
		if length == 0 {
			return core.Text{ContentFunc: empty, Style: core.Style{Padding: core.Symmetric(4, 8)}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
		}
		nodes := make([]core.Node, 0, length)
		for i := range length {
			value := func() string {
				if list := get(); i < len(list) {
					return list[i]
				}
				return ""
			}
			nodes = append(nodes, core.View{TestID: id + ".row." + strconv.Itoa(i), Role: core.RoleOption,
				SelectionItem: func() bool { return true }, Selected: func() bool { return selected.Get() == i }, LabelFunc: value,
				Style: core.Style{Height: core.Pt(24)}, StyleFunc: func() core.Style {
					return core.Style{Hover: &core.Style{Background: role(cx, "treeHover")()}, AriaSelected: &core.Style{Background: role(cx, "selection")()}}
				},
				OnPress: func(e core.PressEvent) {
					if editing.Get() != i {
						finish(false)
						selected.Set(i)
						ref.Focus()
					}
					if e.Clicks == 2 {
						edit(i)
					}
				},
				Children: []core.Node{core.Show{When: func() bool { return editing.Get() == i }, Then: func(cx *core.Scope) core.Node {
					epoch := editEpoch
					cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() { finish(true); ref.Focus() })
					return core.Input{TestID: id + ".input", LabelFunc: itemLabel, Placeholder: placeholder, Value: value,
						NoAutoCorrect: true, AutoFocus: true, Style: style,
						OnChange: func(text string) {
							list := slices.Clone(get())
							if i < len(list) {
								list[i] = text
								set(list)
							}
						},
						OnSubmit: func(string) { finish(false); ref.Focus() }, OnBlur: func() {
							if epoch == editEpoch && editing.Get() == i {
								finish(false)
							}
						}}
				}, Else: func(*core.Scope) core.Node { return core.Text{ContentFunc: value, MaxLines: 1, Style: style} }}},
			})
		}
		return core.Group(nodes)
	})
	border := func() core.Style { return core.Style{BorderColor: role(cx, "border")()} }
	return core.View{TestID: id, Style: core.Style{AlignSelf: core.AlignStretch, MinWidth: core.Pt(0), BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden},
		StyleFunc: border, Children: []core.Node{
			core.View{Role: core.RoleToolbar, LabelFunc: label, Style: row.Merge(core.Style{Height: core.Pt(28), Gap: 2, Padding: core.Symmetric(0, 4), Borders: core.Edges{Bottom: 1}}),
				StyleFunc: border, Children: []core.Node{add, minus, pencil}},
			core.Scroll{Style: core.Style{MinHeight: core.Pt(120), MaxHeight: core.Pt(260)}, Children: []core.Node{
				core.View{Ref: &ref, TestID: id + ".list", Role: core.RoleListbox, LabelFunc: label, Focusable: func() bool { return true },
					Style: core.Style{MinHeight: core.Pt(120), Padding: core.Symmetric(2, 0)},
					OnKeyDown: func(e core.KeyEvent) bool {
						if editing.Get() >= 0 {
							return false
						}
						switch e.Key {
						case "down":
							selected.Set(min(count.Get()-1, selected.Get()+1))
						case "up":
							selected.Set(max(0, selected.Get()-1))
						case "enter", "f2":
							if valid() {
								edit(selected.Get())
							}
						case "delete", "backspace":
							remove()
						default:
							return false
						}
						return true
					}, Children: []core.Node{rows}},
			}},
		}}, finish
}
