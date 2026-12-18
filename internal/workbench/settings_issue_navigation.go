package workbench

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const issueNavigationPage = "vcs.issueNavigation"

type issueNavigationSettings struct {
	Global   []workspace.IssueLinkRule
	Projects map[string][]workspace.IssueLinkRule
}

type issueNavigationDraft struct {
	global, project []workspace.IssueLinkRule
	scoped          bool
}

func (d issueNavigationDraft) rules() []workspace.IssueLinkRule {
	if d.scoped && d.project != nil {
		return d.project
	}
	return d.global
}

func (d issueNavigationDraft) normalized() issueNavigationDraft {
	clean := func(rules []workspace.IssueLinkRule) []workspace.IssueLinkRule {
		rules = slices.Clone(rules)
		for i := range rules {
			rules[i].Pattern = strings.TrimSpace(rules[i].Pattern)
			rules[i].Link = strings.TrimSpace(rules[i].Link)
		}
		return slices.DeleteFunc(rules, func(rule workspace.IssueLinkRule) bool { return rule.Pattern == "" })
	}
	d.global, d.project = clean(d.global), clean(d.project)
	if slices.Equal(d.project, d.global) {
		d.project = nil
	}
	return d
}

func (d issueNavigationDraft) dirty(saved issueNavigationDraft) bool {
	d = d.normalized()
	return !slices.Equal(d.global, saved.global) || (d.project == nil) != (saved.project == nil) || !slices.Equal(d.project, saved.project)
}

func (w *workbench) applyIssueNavigation(d *settingsDialog) error {
	next := d.issueNavigation.Get().normalized()
	if !next.dirty(d.savedIssueNavigation) {
		d.issueNavigation.Set(next)
		return nil
	}
	if err := w.issueNavigation.Update(func(settings issueNavigationSettings) issueNavigationSettings {
		settings.Global = next.global
		if d.projectRoot != "" {
			projects := make(map[string][]workspace.IssueLinkRule, len(settings.Projects)+1)
			maps.Copy(projects, settings.Projects)
			if next.project == nil {
				delete(projects, d.projectRoot)
			} else {
				projects[d.projectRoot] = next.project
			}
			settings.Projects = projects
		}
		return settings
	}); err != nil {
		return err
	}
	d.savedIssueNavigation = next
	d.issueNavigation.Set(next)
	return nil
}

func issueNavigationView(cx *core.Scope, d *settingsDialog) core.Node {
	const prefix = "settings.issueNavigation."
	tr := locales.For(cx)
	draft := d.issueNavigation
	rules := core.NewMemoFunc(cx, func() []workspace.IssueLinkRule { return draft.Get().rules() }, slices.Equal)
	count := core.NewMemo(cx, func() int { return len(rules.Get()) })
	selected := core.NewSignal(cx, -1)
	type rowEdit struct {
		index  int
		before issueNavigationDraft
	}
	editing := core.NewSignal[*rowEdit](cx, nil)
	set := func(next []workspace.IssueLinkRule) {
		draft.Update(func(p issueNavigationDraft) issueNavigationDraft {
			if p.scoped {
				p.project = next
			} else {
				p.global = next
			}
			return p
		})
	}
	finish := func(restore bool) {
		edit := editing.Get()
		if edit == nil {
			return
		}
		editing.Set(nil)
		if restore {
			draft.Set(edit.before)
			if selected.Get() >= len(edit.before.rules()) {
				selected.Set(-1)
			}
		} else {
			draft.Set(draft.Get().normalized())
			if selected.Get() >= count.Get() {
				selected.Set(-1)
			}
		}
	}
	appendRule := func(rule workspace.IssueLinkRule) {
		set(append(slices.Clone(rules.Get()), rule))
	}
	editRow := func(index int) {
		finish(false)
		if index < 0 || index > count.Get() {
			return
		}
		edit := &rowEdit{index: index, before: draft.Get()}
		if index == count.Get() {
			appendRule(workspace.IssueLinkRule{})
		}
		selected.Set(index)
		editing.Set(edit)
	}
	// Both Apply and Reset dismiss the inline editor.
	cx.Effect(func() {
		d.applied.Get()
		editing.Set(nil)
	})
	selectedValid := func() bool { return selected.Get() >= 0 && selected.Get() < count.Get() }
	add := iconButton(cx, prefix+"add", tr.AddConfiguration, icons.Plus, 22, func() {
		finish(false)
		editRow(count.Get())
	})
	remove := iconButton(cx, prefix+"remove", tr.RemoveConfiguration, icons.Minus, 22, func() {
		index := selected.Get()
		editing.Set(nil)
		set(slices.Delete(slices.Clone(rules.Get()), index, index+1))
		selected.Set(-1)
	})
	edit := iconButton(cx, prefix+"edit", tr.SettingsIssueEdit, icons.Edit, 22, func() { editRow(selected.Get()) })
	remove.Disabled = func() bool { return !selectedValid() }
	edit.Disabled = remove.Disabled
	bottom := func() core.Style { return core.Style{BorderColor: role(cx, "border")()} }
	cell := fill.Merge(core.Style{FlexBasis: core.Pt(0), MinWidth: core.Pt(0), Padding: core.Symmetric(0, 8)})
	columnHeader := func(label func() string) core.Node {
		return core.Text{Role: core.RoleColumnHeader, ContentFunc: label, Style: cell, StyleFunc: ui.Colored(role(cx, "textMuted"))}
	}
	tableRows := core.Dynamic(func(cx *core.Scope) core.Node {
		length := count.Get()
		nodes := make([]core.Node, 0, length)
		for index := range length {
			id := prefix + "row." + strconv.Itoa(index)
			rule := func() workspace.IssueLinkRule {
				if list := rules.Get(); index < len(list) {
					return list[index]
				}
				return workspace.IssueLinkRule{}
			}
			nodes = append(nodes, core.View{TestID: id, Role: core.RoleRow, SelectionItem: func() bool { return true },
				LabelFunc: func() string { return rule().Pattern }, Selected: func() bool { return selected.Get() == index },
				OnPress: func(e core.PressEvent) {
					selected.Set(index)
					if e.Clicks == 2 {
						editRow(index)
					}
				},
				Style: row.Merge(core.Style{MinHeight: core.Pt(24)}),
				StyleFunc: func() core.Style {
					return core.Style{Hover: &core.Style{Background: role(cx, "treeHover")()},
						AriaSelected: &core.Style{Background: role(cx, "selection")()}}
				}, Children: []core.Node{core.Show{When: func() bool {
					return editing.Get() != nil && editing.Get().index == index
				}, Then: func(cx *core.Scope) core.Node {
					active := editing.Get()
					var patternRef, linkRef core.Ref
					blur := func() {
						cx.Post(func() {
							if editing.Get() == active && !patternRef.HoldsFocus() && !linkRef.HoldsFocus() {
								finish(false)
							}
						})
					}
					cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() { finish(true) })
					field := func(ref *core.Ref, key string, label func() string, placeholder string, get func() string, setValue func(*workspace.IssueLinkRule, string), focus bool) core.Node {
						return core.Input{Ref: ref, TestID: id + "." + key, LabelFunc: label, Placeholder: placeholder, Value: get,
							NoAutoCorrect: true, AutoFocus: focus, OnBlur: blur, OnSubmit: func(string) { finish(false) },
							OnChange: func(value string) {
								next := slices.Clone(rules.Get())
								setValue(&next[index], value)
								set(next)
							}, Style: cell.Merge(core.Style{Height: core.Pt(24), FontFamily: codeFont})}
					}
					return core.Group{
						field(&patternRef, "pattern", tr.SettingsIssueID, "[A-Z]+-\\d+", func() string { return rule().Pattern },
							func(r *workspace.IssueLinkRule, value string) { r.Pattern = value }, true),
						field(&linkRef, "link", tr.SettingsIssueLink, "https://tracker.example.com/issue/$0", func() string { return rule().Link },
							func(r *workspace.IssueLinkRule, value string) { r.Link = value }, false),
					}
				}, Else: func(*core.Scope) core.Node {
					style := cell.Merge(core.Style{FontFamily: codeFont})
					return core.Group{
						core.Text{Role: core.RoleCell, ContentFunc: func() string { return rule().Pattern }, Style: style, MaxLines: 1},
						core.Text{Role: core.RoleCell, ContentFunc: func() string { return rule().Link }, Style: style, MaxLines: 1},
					}
				}}},
			})
		}
		if length == 0 {
			return core.Text{ContentFunc: tr.SettingsIssueEmpty, Style: core.Style{Padding: core.Symmetric(4, 8), TextAlign: core.TextAlignCenter},
				StyleFunc: ui.Colored(role(cx, "textMuted"))}
		}
		return core.Group(nodes)
	})
	table := core.View{Style: core.Style{AlignSelf: core.AlignStretch, BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden},
		StyleFunc: bottom, Children: []core.Node{
			core.View{Role: core.RoleToolbar, LabelFunc: tr.SettingsIssueActions,
				Style:     row.Merge(core.Style{Gap: 2, Padding: core.Symmetric(2, 4), Borders: core.Edges{Bottom: 1}}),
				StyleFunc: bottom, Children: []core.Node{add, remove, edit}},
			core.View{Role: core.RoleTable, LabelFunc: tr.SettingsIssueRules, Children: []core.Node{
				core.View{Role: core.RoleRow, Style: row.Merge(core.Style{MinHeight: core.Pt(24), Borders: core.Edges{Bottom: 1}}), StyleFunc: bottom,
					Children: []core.Node{columnHeader(tr.SettingsIssueID), columnHeader(tr.SettingsIssueLink)}},
				tableRows,
			}},
		}}
	invalid := core.NewMemo(cx, func() string {
		var patterns []string
		for _, rule := range rules.Get() {
			if rule.Pattern != "" && !rule.ValidPattern() {
				patterns = append(patterns, rule.Pattern)
			}
		}
		return strings.Join(patterns, ", ")
	})
	preset := func(id string, label func() string, pattern, link string) core.Node {
		return ui.Button{TestID: prefix + id, TextFunc: label, Variant: ui.ButtonOutline,
			Size: ui.SizeSmall, Style: core.Style{CornerRadius: 4}, TextStyle: core.Style{FontSize: bodySize}, OnPress: func() {
				finish(false)
				appendRule(workspace.IssueLinkRule{Pattern: pattern, Link: link})
			}}
	}
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.issueNavigation", func() bool { return draft.Get().scoped }, func(project bool) {
			finish(false)
			selected.Set(-1)
			draft.Update(func(p issueNavigationDraft) issueNavigationDraft { p.scoped = project; return p })
		})
	}
	return settingsPageWithHeader("settings.issueNavigation", settingsBreadcrumbWithActions(cx, scope, tr.VersionControlSettings, tr.SettingsIssueNavigation),
		core.View{Style: core.Style{AlignSelf: core.AlignStretch, MaxWidth: core.Pt(662), Gap: 6}, Children: []core.Node{
			core.Text{ContentFunc: tr.SettingsIssueLabel},
			table,
			core.Text{ContentFunc: tr.SettingsIssueHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			core.Show{When: func() bool { return invalid.Get() != "" }, Then: func(cx *core.Scope) core.Node {
				return core.Text{Role: core.RoleStatus, TestID: prefix + "invalid",
					ContentFunc: func() string { return tr.SettingsIssueInvalid(invalid.Get()) }, StyleFunc: ui.Colored(role(cx, "danger"))}
			}},
		}},
		core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: []core.Node{
			core.Text{ContentFunc: settingsLabelWithColon(cx, tr.SettingsIssueAddPattern)},
			preset("jira", tr.SettingsIssueAddJira, "[A-Z][A-Z0-9]+-\\d+", "https://jira.example.com/browse/$0"),
			preset("youtrack", tr.SettingsIssueAddYouTrack, "[A-Z][A-Z0-9]+-\\d+", "https://youtrack.example.com/issue/$0"),
			preset("github", tr.SettingsIssueAddGitHub, "#(\\d+)", "https://github.com/owner/repo/issues/$1"),
		}},
	)
}
