package workbench

import (
	"maps"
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

const (
	gitNewChangelistID    = "vcs.changelist.new"
	gitEditChangelistID   = "vcs.changelist.edit"
	gitMoveChangelistID   = "vcs.changelist.move"
	gitChangelistDialogID = "git-changelist-dialog"
)

type gitChangelistDialog struct {
	tree    *projectTree
	invoker *core.Ref
	list    workspace.GitChangelist
	path    string
}

func (w *workbench) gitChangelistActions() actionCatalog {
	reason := func(tr locales.Messages) string {
		if why := w.gitWriteReason(tr); why != "" {
			return why
		}
		if w.project.Get().git.useStagingArea() {
			return tr.GitChangelistsStagingEnabled()
		}
		return ""
	}
	moveKey := "alt+shift+m"
	if w.cx.Env().OS() == core.OSMacOS {
		moveKey = "mod+shift+m"
	}
	return actionCatalog{
		{id: gitNewChangelistID, label: locales.Messages.GitNewChangelist, menu: locales.Messages.Git, reason: reason,
			run: func() { w.openGitChangelist(w.project.Get(), "", "") }},
		{id: gitEditChangelistID, label: locales.Messages.GitEditChangelist, menu: locales.Messages.Git, reason: reason,
			run: func() {
				tree := w.project.Get()
				w.openGitChangelist(tree, tree.git.changelists.Get().Active, "")
			}},
		{id: gitMoveChangelistID, label: locales.Messages.GitMoveChangelist, menu: locales.Messages.Git, shortcut: moveKey, keyWhen: core.KeyNotEditing,
			reason: func(tr locales.Messages) string {
				if why := reason(tr); why != "" {
					return why
				}
				change := w.project.Get().git.selected.Get().change
				if change.Path == "" || change.Untracked() || change.Conflicted() {
					return tr.SelectGitChange()
				}
				return ""
			}, run: func() {
				tree := w.project.Get()
				w.openGitChangelist(tree, "", tree.git.selected.Get().change.Path)
			}},
	}
}

func (w *workbench) openGitChangelist(tree *projectTree, id, path string) {
	if tree == nil || w.project.Get() != tree || w.openDialog.Get() != "" || w.closing.Get() ||
		tree.git.useStagingArea() || w.gitWriteReason(locales.For(w.cx)) != "" {
		return
	}
	list := tree.git.changelists.Get().Find(id)
	if id != "" && list.ID == "" {
		return
	}
	w.changelistDialog = &gitChangelistDialog{tree: tree, invoker: core.FocusedRef(w.cx), list: list, path: path}
	w.openDialog.Set(gitChangelistDialogID)
}

func (w *workbench) assignGitPatchChangelist(tree *projectTree, name string, paths []string) {
	state := tree.git.changelists.Get()
	list := state.FindName(name)
	if list.ID == "" {
		state, list = state.Save(workspace.GitChangelist{Name: name}, false)
	}
	w.storeSetting(tree.git.changelists.Set(state.Move(paths, list.ID)))
}

func (w *workbench) gitChangelistItems(tr locales.Messages, tree *projectTree, id string, changes []workspace.GitChange) []desktop.MenuItem {
	lists := tree.git.changelists
	active := id == lists.Get().Active
	disabled := w.gitWriteReason(tr) != ""
	var items []desktop.MenuItem
	if len(changes) > 0 {
		items = append(items, desktop.MenuItem{Label: tr.CommitAction(), Disabled: disabled, OnSelect: func() {
			w.includeChangelist(tree, changes)
		}}, desktop.MenuItem{Separator: true})
	}
	items = append(items,
		w.menuAction(tr, gitNewChangelistID),
		desktop.MenuItem{Label: tr.GitEditChangelist(), Disabled: disabled, OnSelect: func() { w.openGitChangelist(tree, id, "") }},
	)
	if active {
		return items
	}
	return append(items,
		desktop.MenuItem{Label: tr.GitSetActiveChangelist(), Disabled: disabled, OnSelect: func() {
			if tree == w.project.Get() && w.gitWriteReason(tr) == "" && !tree.git.useStagingArea() {
				state := lists.Get()
				if state.Find(id).ID != "" {
					state.Active = id
					w.storeSetting(lists.Set(state))
				}
			}
		}},
		desktop.MenuItem{Label: tr.GitDeleteChangelist(), Disabled: disabled, OnSelect: func() {
			w.removeGitChangelist(tree, id)
		}},
	)
}

func (w *workbench) includeChangelist(tree *projectTree, changes []workspace.GitChange) {
	if w.project.Get() != tree || tree.git.useStagingArea() || w.gitWriteReason(locales.For(w.cx)) != "" {
		return
	}
	if status := tree.git.status.Get(); status != nil {
		tree.git.commitIncludes.Set(nil)
		tree.git.setCommitIncludes(status.Changes, false)
		tree.git.setCommitIncludes(changes, true)
		w.showCommit()
	}
}

func (w *workbench) removeGitChangelist(tree *projectTree, id string) {
	tr := locales.For(w.cx)
	lists := tree.git.changelists
	writable := func() bool {
		return tree == w.project.Get() && w.gitWriteReason(tr) == "" && !tree.git.useStagingArea()
	}
	state := lists.Get()
	list := state.Find(id)
	if !writable() || id == state.Active || list.ID == "" {
		return
	}
	remove := func() {
		if writable() && lists.Get().Active == state.Active && lists.Get().Find(id) == list &&
			maps.Equal(lists.Get().Assignments, state.Assignments) {
			w.storeSetting(lists.Update(func(current workspace.GitChangelists) workspace.GitChangelists { return current.Remove(id) }))
		}
	}
	count := 0
	for _, assigned := range state.Assignments {
		if assigned == id {
			count++
		}
	}
	if count == 0 {
		remove()
		return
	}
	message := tr.GitDeleteChangelistPrompt(list.Name, strconv.Itoa(count), state.Find(state.Active).Name)
	if count == 1 {
		message = tr.GitDeleteChangelistOne(list.Name, state.Find(state.Active).Name)
	}
	w.confirmGitMerge(tr.GitDeleteChangelist(), message, tr.GitChangelistDeleteButton(), true, remove)
}

func gitChangelistNameField(cx *core.Scope, tree *projectTree, field ui.Input, excluded string) core.Node {
	tr := locales.For(cx)
	anchor, input := new(core.Ref), new(core.Ref)
	width, open := core.NewSignal(cx, core.Points(0)), core.NewSignal(cx, false)
	focused := core.NewSignal(cx, false)
	active := core.NewSignal(cx, 0)
	options := core.NewMemoFunc(cx, func() []workspace.GitChangelist {
		return slices.DeleteFunc(slices.Clone(tree.git.changelists.Get().Lists), func(list workspace.GitChangelist) bool { return list.ID == excluded })
	}, slices.Equal)
	isNew := func() bool {
		name := strings.TrimSpace(field.Value())
		return name != "" && tree.git.changelists.Get().FindName(name).ID == ""
	}
	disabled := func() bool { return len(options.Get()) == 0 || field.Disabled != nil && field.Disabled() }
	show := func() {
		items := options.Get()
		if disabled() {
			return
		}
		match := slices.IndexFunc(items, func(list workspace.GitChangelist) bool {
			return strings.EqualFold(list.Name, strings.TrimSpace(field.Value()))
		})
		active.Set(max(0, match))
		open.Set(true)
		input.Focus()
	}
	close := func() { open.Set(false) }
	choose := func(list workspace.GitChangelist) {
		field.OnChange(list.Name)
		close()
		input.Focus()
	}
	listboxRef := new(core.Ref)
	optionRefs := newActiveRefTracker(cx)
	field.Ref = input
	field.ControlsFunc = func() []*core.Ref {
		if open.Get() {
			return []*core.Ref{listboxRef}
		}
		return nil
	}
	field.ActiveDescendantFunc = func() *core.Ref {
		if !open.Get() {
			return nil
		}
		items := options.Get()
		if i := active.Get(); i >= 0 && i < len(items) {
			return optionRefs.ref(items[i].ID)
		}
		return nil
	}
	field.OnFocus = func() { focused.Set(true) }
	field.OnBlur = func() { focused.Set(false) }
	field.Style = fill
	field.StyleFunc = func() core.Style {
		right := core.Points(28)
		if isNew() {
			right = 65
		}
		return core.Style{Padding: core.Edges{Left: 10, Right: right}}
	}
	submit := field.OnSubmit
	field.OnSubmit = func(value string) {
		items := options.Get()
		if open.Get() && active.Get() < len(items) {
			choose(items[active.Get()])
		} else if submit != nil {
			submit(value)
		}
	}
	arrow := mergeButton(cx, field.TestID+".choose", tr.GitChooseChangelist(), icons.ChevronDown, func() {
		if open.Get() {
			close()
			input.Focus()
		} else {
			show()
		}
	}, disabled)
	return core.View{Ref: anchor, Style: row.Merge(fill).Merge(core.Style{Position: core.Relative}),
		OnLayout: func(bounds core.Bounds) { width.Set(bounds.Size.Width) },
		Children: []core.Node{
			field,
			core.Show{When: func() bool { return focused.Get() && !disabled() }, Then: func(cx *core.Scope) core.Node {
				move := func(delta int) func() {
					return func() {
						if !open.Get() {
							show()
						} else {
							active.Set(max(0, min(active.Get()+delta, len(options.Get())-1)))
						}
					}
				}
				keys := core.KeyOptions{When: core.KeyAlways, Repeat: true}
				cx.OnKeyWith("down", keys, move(1))
				cx.OnKeyWith("up", keys, move(-1))
				return nil
			}},
			core.View{Style: row.Merge(core.Style{Position: core.Absolute, Right: core.Pt(3), Top: core.Pt(2), Gap: 4}), Children: []core.Node{
				core.Show{When: isNew, Then: func(cx *core.Scope) core.Node {
					return core.Text{Content: tr.GitChangelistNew(), Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "vcsAdded"))}
				}}, arrow,
			}},
			core.Show{When: open.Get, Then: func(cx *core.Scope) core.Node {
				cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, close)
				return core.Overlay{Ref: listboxRef, Anchor: anchor, Placement: core.PlaceBottom, Align: core.AlignStart, Offset: 3, Margin: 8, HoldToRoom: true,
					Role: core.RoleListbox, Label: tr.GitPatchChangelist(), TestID: field.TestID + ".options", OnCancel: close,
					OnPressOutside: func(core.Point) { close() }, Style: core.Style{BorderWidth: 1, CornerRadius: 6, Padding: core.All(3), MaxHeight: core.Pt(260)},
					StyleFunc: func() core.Style {
						return core.Style{Width: core.Pt(width.Get()), Background: role(cx, "raised")(), BorderColor: role(cx, "popupBorder")(), Shadows: dialogShadows(cx.Palette())}
					}, Children: []core.Node{core.Scroll{Style: core.Style{FlexShrink: core.Shrink(1)}, Children: []core.Node{
						core.Each(options.Get, func(list workspace.GitChangelist) string { return list.ID }, func(cx *core.Scope, list func() workspace.GitChangelist, index func() int) core.Node {
							label := func() string {
								if list().ID == tree.git.changelists.Get().Active {
									return tr.GitChangelistActive(list().Name)
								}
								return list().Name
							}
							optRef := new(core.Ref)
							optionRefs.bind(cx, func() string { return list().ID }, optRef)
							return core.View{Ref: optRef, Role: core.RoleOption, LabelFunc: label, Selected: func() bool { return active.Get() == index() },
								NoFocus: true, OnPress: func(core.PressEvent) { choose(list()) },
								Style: core.Style{Padding: core.Symmetric(4, 8), CornerRadius: 3}, StyleFunc: func() core.Style {
									p := cx.Palette()
									return core.Style{Hover: &core.Style{Background: p.SurfaceHover}, AriaSelected: &core.Style{Background: p.Selection}}
								}, Children: []core.Node{core.Text{ContentFunc: label, MaxLines: 1}}}
						}),
					}}}}
			}},
		}}
}

func (w *workbench) gitChangelistView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	current := func() *gitChangelistDialog {
		if w.openDialog.Get() == gitChangelistDialogID {
			return w.changelistDialog
		}
		return nil
	}
	close := func() {
		if d := current(); d != nil {
			w.openDialog.Set("")
			w.changelistDialog = nil
			cx.Post(func() {
				if w.project.Get() == d.tree && w.openDialog.Get() == "" && d.invoker != nil {
					d.invoker.Focus()
				}
			})
		}
	}
	return ui.Dialog{TestID: gitChangelistDialogID, Open: func() bool { return current() != nil },
		TitleFunc: func() string {
			if d := current(); d != nil {
				if d.path != "" {
					return tr.GitMoveChangelistTitle()
				}
				if d.list.ID != "" {
					return tr.GitEditChangelistTitle()
				}
			}
			return tr.GitNewChangelistTitle()
		},
		TitleStyle: core.Style{FontSize: bodySize, FontWeight: ui.Semibold}, NoCloseOnBackdropPress: true,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				close()
			}
		},
		StyleFunc: func() core.Style { return gitReferenceDialogStyle(cx, 500) },
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			if d := current(); d != nil {
				return w.gitChangelistForm(cx, d, close)
			}
			return nil
		})}}
}

func (w *workbench) gitChangelistForm(cx *core.Scope, dialog *gitChangelistDialog, close func()) core.Node {
	tr, tree := locales.For(cx), dialog.tree
	lists := tree.git.changelists
	initialState := core.Untracked(cx, lists.Get)
	original := dialog.list
	moving := dialog.path != ""
	source := ""
	initial := original.Name
	if moving {
		source = initialState.ForFile(dialog.path)
		if initialState.Active != source {
			initial = initialState.Find(initialState.Active).Name
		} else if index := slices.IndexFunc(initialState.Lists, func(list workspace.GitChangelist) bool { return list.ID != source }); index >= 0 {
			initial = initialState.Lists[index].Name
		}
	}
	name, comment := core.NewSignal(cx, initial), core.NewSignal(cx, original.Comment)
	active := core.NewSignal(cx, original.ID == initialState.Active)
	errText := core.NewSignal(cx, "")
	existing := func() workspace.GitChangelist { return lists.Get().FindName(name.Get()) }
	invalid := func() bool {
		found := existing()
		if moving {
			return found.ID != "" && found.ID == source
		}
		return found.ID != "" && found.ID != original.ID
	}
	pending := func() bool { return tree.git.busy.Get() }
	disabled := func() bool { return pending() || strings.TrimSpace(name.Get()) == "" || invalid() }
	apply := func() {
		if disabled() || w.changelistDialog != dialog || tree != w.project.Get() || w.closing.Get() || w.gitWriteReason(tr) != "" {
			return
		}
		state := lists.Get()
		if moving {
			status := tree.git.status.Get()
			if status == nil || !slices.ContainsFunc(status.Changes, func(change workspace.GitChange) bool {
				return change.Path == dialog.path && !change.Untracked() && !change.Conflicted()
			}) || state.ForFile(dialog.path) != source {
				errText.Set(tr.GitChangelistChanged())
				return
			}
		}
		if original.ID != "" && state.Find(original.ID) != original {
			errText.Set(tr.GitChangelistChanged())
			return
		}
		list := original
		list.Name, list.Comment = name.Get(), comment.Get()
		activating := active.Get()
		if target := existing(); moving && target.ID != "" {
			list = target
			activating = false
		}
		if activating {
			if status := tree.git.status.Get(); status != nil {
				state, _ = state.Sync(status.Changes, false)
			}
		}
		state, list = state.Save(list, activating)
		if moving {
			state = state.Move([]string{dialog.path}, list.ID)
		}
		if err := lists.Set(state); err != nil {
			errText.Set(w.reason(err))
			return
		}
		close()
	}
	changedName := func(value string) { name.Set(value); errText.Set("") }
	field := ui.Input{TestID: "git-changelist.name", Label: tr.GitChangelistName(), Value: name.Get, OnChange: changedName,
		OnSubmit: func(string) { apply() }, AutoFocus: true, Invalid: invalid, Disabled: pending, NoAutoCorrect: true, Style: fill,
		AccessibilityDescriptionFunc: func() string {
			if invalid() {
				return tr.GitChangelistNameTaken(existing().Name)
			}
			return ""
		}}
	var input core.Node = field
	if moving {
		input = gitChangelistNameField(cx, tree, field, source)
	}
	commentValue := func() string {
		if found := existing(); moving && found.ID != "" {
			return found.Comment
		}
		return comment.Get()
	}
	readOnly := core.NewMemo(cx, func() bool { return moving && existing().ID != "" })
	line := gitRepositoryFormRow(cx)
	return core.View{Style: core.Style{Gap: 8, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.Scroll{Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{
			core.View{Style: core.Style{Gap: 8, Padding: core.All(1)}, Children: []core.Node{
				line(tr.GitChangelistName(), input),
				core.Show{When: invalid, Then: func(cx *core.Scope) core.Node {
					return core.Text{Role: core.RoleStatus, ContentFunc: func() string { return tr.GitChangelistNameTaken(existing().Name) },
						StyleFunc: ui.Colored(role(cx, "danger"))}
				}},
				line(tr.GitChangelistComment(), core.Dynamic(func(cx *core.Scope) core.Node {
					return ui.Input{TestID: "git-changelist.comment", Label: tr.GitChangelistComment(), Value: commentValue, OnChange: comment.Set,
						Multiline: true, Style: fill.Merge(core.Style{Height: core.Pt(90)}), Readonly: readOnly.Get(), Disabled: pending}
				})),
				ui.Checkbox{TestID: "git-changelist.active", Text: tr.GitChangelistSetActive(), Checked: func() bool {
					if readOnly.Get() {
						return existing().ID == lists.Get().Active
					}
					return active.Get()
				}, OnChange: active.Set, Disabled: func() bool { return pending() || readOnly.Get() || original.ID == lists.Get().Active }},
			}},
		}},
		notice(cx, "git-changelist.error", errText),
		gitDialogButtons(
			ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, OnPress: close},
			ui.Button{TestID: "git-changelist.apply", Text: tr.GitChangelistOK(), Variant: ui.ButtonPrimary, Disabled: disabled, OnPress: apply},
		),
	}}
}
