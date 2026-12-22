package workbench

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	gitRollbackID       = "vcs.rollback"
	gitRollbackDialogID = "git-rollback-dialog"
)

type gitRollbackDialog struct {
	tree        *projectTree
	invoker     *core.Ref
	preselected []string
}

func (w *workbench) gitRollbackAction() workbenchAction {
	return workbenchAction{
		id:       gitRollbackID,
		label:    locales.Messages.GitRollbackAction,
		menu:     locales.Messages.Git,
		shortcut: "mod+alt+z",
		keyWhen:  core.KeyAlways,
		keywords: []string{"git", "rollback", "revert", "discard"},
		reason: func(tr locales.Messages) string {
			if why := w.gitWriteReason(tr); why != "" {
				return why
			}
			status := w.project.Get().git.status.Get()
			if status == nil || len(gitRollbackCandidates(status.Changes)) == 0 {
				return tr.GitRollbackNoChanges()
			}
			return ""
		},
		run: func() {
			tree := w.project.Get()
			w.openGitRollbackDialog(tree, w.defaultRollbackSelection(tree))
		},
	}
}

func gitRollbackCandidates(changes []workspace.GitChange) []workspace.GitChange {
	var out []workspace.GitChange
	for _, change := range changes {
		if !change.Conflicted() {
			out = append(out, change)
		}
	}
	return out
}

func (w *workbench) defaultRollbackSelection(tree *projectTree) []string {
	if tree == nil {
		return nil
	}
	pane := w.pane.Get()
	if pane == commitPaneID || pane == gitPaneID {
		if rows := tree.git.selectedRows.Get(); len(rows) > 0 {
			var paths []string
			for _, id := range rows {
				if p := gitRollbackRowPath(id); p != "" && !slices.Contains(paths, p) {
					paths = append(paths, p)
				}
			}
			if len(paths) > 0 {
				return paths
			}
		}
		if sel := tree.git.selected.Get().change.Path; sel != "" {
			return []string{sel}
		}
	}
	if pane == "project" {
		if selected := strings.TrimSpace(tree.selected.Get()); selected != "" && selected != "." && !strings.HasPrefix(selected, "\x00") {
			clean := filepath.ToSlash(filepath.Clean(selected))
			if status := tree.git.status.Get(); status != nil {
				var paths []string
				for _, ch := range gitRollbackCandidates(status.Changes) {
					p := filepath.ToSlash(filepath.Clean(ch.Path))
					if p == clean || strings.HasPrefix(p, clean+"/") {
						paths = append(paths, ch.Path)
					}
				}
				if len(paths) > 0 {
					return paths
				}
			}
		}
	}
	if tab := w.active.Get(); tab != nil && tab.disk != nil && filepath.IsLocal(tab.path.Get()) {
		clean := filepath.ToSlash(filepath.Clean(tab.path.Get()))
		if status := tree.git.status.Get(); status != nil {
			for _, ch := range gitRollbackCandidates(status.Changes) {
				if filepath.ToSlash(filepath.Clean(ch.Path)) == clean {
					return []string{ch.Path}
				}
			}
		}
	}
	return nil
}

func gitRollbackRowPath(rowID string) string {
	// Commit/Local Changes tree rows encode file IDs as "<prefix>\x00<path>".
	if _, rest, ok := strings.Cut(rowID, "\x00"); ok && rest != "" && !strings.Contains(rest, "\x00") {
		return rest
	}
	return ""
}

func (w *workbench) openGitRollbackDialog(tree *projectTree, preselected []string) {
	if tree == nil || w.project.Get() != tree || w.closing.Get() || w.openDialog.Get() != "" ||
		tree.git.busy.Get() || !tree.trusted.Get() {
		return
	}
	tree.git.errorMessage.Set("")
	w.rollbackDialog = &gitRollbackDialog{
		tree:        tree,
		invoker:     core.FocusedRef(w.cx),
		preselected: slices.Clone(preselected),
	}
	w.openDialog.Set(gitRollbackDialogID)
}

func (w *workbench) gitRollbackDialogView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	closeDlg := func() {
		d := w.rollbackDialog
		if d != nil && d.tree.git.busy.Get() {
			return
		}
		w.openDialog.Set("")
		w.rollbackDialog = nil
		if d != nil && d.invoker != nil && w.project.Get() == d.tree {
			cx.Post(d.invoker.Focus)
		}
	}
	return ui.Dialog{
		TestID:                 gitRollbackDialogID,
		TitleFunc:              tr.GitLocalRollback,
		Open:                   func() bool { return w.openDialog.Get() == gitRollbackDialogID && w.rollbackDialog != nil },
		NoCloseOnBackdropPress: true,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				closeDlg()
			}
		},
		StyleFunc: func() core.Style {
			return core.Style{Width: core.Pt(max(320, min(560, cx.Env().Window().Width-32)))}
		},
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			if w.openDialog.Get() != gitRollbackDialogID || w.rollbackDialog == nil {
				return nil
			}
			return w.gitRollbackBody(cx, w.rollbackDialog, closeDlg)
		})},
	}
}

type gitRollbackGroup struct {
	id      string
	label   string
	changes []workspace.GitChange
}

func (w *workbench) gitRollbackBody(cx *core.Scope, d *gitRollbackDialog, closeDlg func()) core.Node {
	tr, tree := locales.For(cx), d.tree
	g := tree.git

	allChanges := core.NewMemoFunc(cx, func() []workspace.GitChange {
		status := g.status.Get()
		if status == nil {
			return nil
		}
		return gitRollbackCandidates(status.Changes)
	}, slices.Equal)

	groups := core.NewMemoFunc(cx, func() []gitRollbackGroup {
		changes := allChanges.Get()
		if len(changes) == 0 {
			return nil
		}
		lists := g.changelists.Get()
		byList := make(map[string][]workspace.GitChange)
		var untracked []workspace.GitChange
		for _, ch := range changes {
			if ch.Untracked() {
				untracked = append(untracked, ch)
				continue
			}
			listID := lists.ForFile(ch.Path)
			byList[listID] = append(byList[listID], ch)
		}
		var out []gitRollbackGroup
		for _, list := range lists.Lists {
			if items := byList[list.ID]; len(items) > 0 {
				name := list.Name
				if list.ID == workspace.DefaultGitChangelist && name == "" {
					name = tr.GitChanges()
				}
				out = append(out, gitRollbackGroup{id: "list:" + list.ID, label: name, changes: items})
			}
		}
		if len(untracked) > 0 {
			out = append(out, gitRollbackGroup{id: "unversioned", label: tr.UnversionedFiles(), changes: untracked})
		}
		return out
	}, nil)

	initialChecked := make(map[string]bool)
	initialAll := core.Untracked(cx, allChanges.Get)
	preSet := make(map[string]bool, len(d.preselected))
	for _, p := range d.preselected {
		preSet[filepath.ToSlash(filepath.Clean(p))] = true
	}
	onlyUntrackedPreselected := len(preSet) > 0
	for _, ch := range initialAll {
		clean := filepath.ToSlash(filepath.Clean(ch.Path))
		if len(preSet) > 0 {
			if preSet[clean] {
				initialChecked[ch.Path] = true
				if !ch.Untracked() {
					onlyUntrackedPreselected = false
				}
			}
		} else if !ch.Untracked() {
			initialChecked[ch.Path] = true
			onlyUntrackedPreselected = false
		}
	}
	if len(initialChecked) == 0 && len(initialAll) > 0 {
		for _, ch := range initialAll {
			initialChecked[ch.Path] = true
		}
		onlyUntrackedPreselected = !slices.ContainsFunc(initialAll, func(ch workspace.GitChange) bool { return !ch.Untracked() })
	}

	checked := core.NewSignalFunc(cx, initialChecked, maps.Equal)
	deleteAdded := core.NewSignal(cx, onlyUntrackedPreselected)
	problem := core.NewSignal(cx, "")
	busy := func() bool { return g.busy.Get() || !tree.trusted.Get() }

	selectedChanges := core.NewMemoFunc(cx, func() []workspace.GitChange {
		sel := checked.Get()
		var out []workspace.GitChange
		for _, ch := range allChanges.Get() {
			if sel[ch.Path] {
				out = append(out, ch)
			}
		}
		return out
	}, slices.Equal)

	hasAddedOrUntracked := core.NewMemo(cx, func() bool {
		for _, ch := range selectedChanges.Get() {
			if ch.Untracked() || ch.Index == 'A' {
				return true
			}
		}
		return false
	})

	setPaths := func(changes []workspace.GitChange, on bool) {
		next := maps.Clone(checked.Get())
		if next == nil {
			next = make(map[string]bool)
		}
		for _, ch := range changes {
			if on {
				next[ch.Path] = true
			} else {
				delete(next, ch.Path)
			}
		}
		checked.Set(next)
	}

	applyRollback := func() {
		chosen := selectedChanges.Get()
		if len(chosen) == 0 || busy() || w.project.Get() != tree {
			return
		}
		removeAdded := deleteAdded.Get()
		pathSet := make(map[string]bool, len(chosen)*2)
		for _, ch := range chosen {
			pathSet[filepath.ToSlash(filepath.Clean(ch.Path))] = true
			if ch.Original != "" {
				pathSet[filepath.ToSlash(filepath.Clean(ch.Original))] = true
			}
		}
		affected := slices.DeleteFunc(w.allTabs(), func(tab *buffer) bool {
			return !pathSet[filepath.ToSlash(filepath.Clean(tab.path.Get()))]
		})
		w.saveBeforeClose(affected, func(clean bool) {
			if !clean || w.project.Get() != tree || busy() {
				return
			}
			problem.Set("")
			w.gitMutation(tree, func(ctx context.Context) error {
				return tree.root.GitRollbackChanges(ctx, chosen, removeAdded)
			}, func(err error) {
				if err != nil {
					problem.Set(w.gitError(err))
					return
				}
				closeDlg()
				w.syncProject(tree)
				msg := tr.GitRollbackManyDone(strconv.Itoa(len(chosen)))
				if len(chosen) == 1 {
					msg = tr.GitRollbackOneDone()
				}
				w.notify(tree, icons.Info, msg, "")
			})
		})
	}

	return core.View{Style: core.Style{Gap: 10}, Children: []core.Node{
		notice(cx, "git-rollback.error", problem),
		core.View{
			TestID: "git-rollback.list",
			Role:   core.RoleGroup,
			Label:  tr.GitRollbackFilesLabel(),
			Style:  core.Style{Height: core.Pt(260), BorderWidth: 1, CornerRadius: 6, Overflow: core.Hidden},
			StyleFunc: func() core.Style {
				return core.Style{BorderColor: role(cx, "border")(), Background: role(cx, "surface")()}
			},
			Children: []core.Node{
				core.Scroll{Style: fill, Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						grps := groups.Get()
						if len(grps) == 0 {
							return core.Text{
								Content:   tr.GitRollbackNoChanges(),
								Style:     core.Style{Padding: core.All(10)},
								StyleFunc: ui.Colored(role(cx, "textMuted")),
							}
						}
						sel := checked.Get()
						var rows []core.Node
						for _, grp := range grps {
							grp := grp
							checkedCount := 0
							for _, ch := range grp.changes {
								if sel[ch.Path] {
									checkedCount++
								}
							}
							allOn := checkedCount == len(grp.changes)
							mixed := checkedCount > 0 && !allOn
							rows = append(rows, core.View{
								TestID: "git-rollback.group." + grp.id,
								Style:  row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 8), AlignItems: core.AlignCenter}),
								Children: []core.Node{
									ui.Checkbox{
										TestID:        "git-rollback.group-check." + grp.id,
										Text:          grp.label + " (" + strconv.Itoa(len(grp.changes)) + ")",
										Checked:       func() bool { return allOn },
										Indeterminate: func() bool { return mixed },
										Disabled:      busy,
										OnChange:      func(on bool) { setPaths(grp.changes, on) },
									},
								},
							})
							for _, ch := range grp.changes {
								ch := ch
								isOn := sel[ch.Path]
								colorRole := gitChangeColorRole(ch)
								rows = append(rows, core.View{
									TestID: "git-rollback.file." + ch.Path,
									Style:  row.Merge(core.Style{Gap: 6, Padding: core.Edges{Top: 2, Bottom: 2, Left: 26, Right: 8}, AlignItems: core.AlignCenter}),
									Children: []core.Node{
										ui.Checkbox{
											TestID:   "git-rollback.check." + ch.Path,
											Label:    ch.Path,
											Checked:  func() bool { return isOn },
											Disabled: busy,
											OnChange: func(on bool) { setPaths([]workspace.GitChange{ch}, on) },
										},
										w.fileIconView(cx, "", func() string { return ch.Path }, 14, role(cx, "secondary")),
										core.Text{
											Content:   filepath.ToSlash(ch.Path),
											MaxLines:  1,
											Style:     fill.Merge(core.Style{TextOverflow: core.EllipsizeTail}),
											StyleFunc: ui.Colored(role(cx, colorRole)),
										},
									},
								})
							}
						}
						return core.View{Style: core.Style{Padding: core.Symmetric(4, 0), Gap: 1}, Children: rows}
					}),
				}},
			},
		},
		core.Dynamic(func(cx *core.Scope) core.Node {
			chosen := selectedChanges.Get()
			if len(chosen) == 0 {
				return core.Text{
					TestID:    "git-rollback.summary",
					Role:      core.RoleStatus,
					Content:   tr.GitRollbackNoSelection(),
					Style:     core.Style{FontSize: labelSize},
					StyleFunc: ui.Colored(role(cx, "textMuted")),
				}
			}
			var added, modified, deleted int
			for _, ch := range chosen {
				switch {
				case ch.Untracked() || ch.Index == 'A':
					added++
				case ch.Index == 'D' || ch.Worktree == 'D':
					deleted++
				default:
					modified++
				}
			}
			var parts []core.Node
			if added > 0 {
				parts = append(parts, core.Text{Content: tr.GitRollbackCountAdded(strconv.Itoa(added)), Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "vcsAdded"))})
			}
			if modified > 0 {
				parts = append(parts, core.Text{Content: tr.GitRollbackCountModified(strconv.Itoa(modified)), Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "vcsModified"))})
			}
			if deleted > 0 {
				parts = append(parts, core.Text{Content: tr.GitRollbackCountDeleted(strconv.Itoa(deleted)), Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "vcsDeleted"))})
			}
			return core.View{TestID: "git-rollback.summary", Role: core.RoleStatus, Style: row.Merge(core.Style{Gap: 10}), Children: parts}
		}),
		ui.Checkbox{
			TestID:   "git-rollback.delete-added",
			Text:     tr.GitRollbackDeleteAdded(),
			Checked:  func() bool { return hasAddedOrUntracked.Get() && deleteAdded.Get() },
			Disabled: func() bool { return busy() || !hasAddedOrUntracked.Get() },
			OnChange: deleteAdded.Set,
		},
		gitDialogButtons(
			ui.Button{TestID: "git-rollback.cancel", Text: tr.Cancel(), Variant: ui.ButtonOutline, Disabled: g.busy.Get, OnPress: closeDlg},
			ui.Button{
				TestID:   "git-rollback.apply",
				Text:     tr.GitLocalRollbackAction(),
				Variant:  ui.ButtonPrimary,
				Disabled: func() bool { return busy() || len(selectedChanges.Get()) == 0 },
				OnPress:  applyRollback,
			},
		),
	}}
}

func gitChangeColorRole(change workspace.GitChange) string {
	switch {
	case change.Conflicted():
		return "vcsConflict"
	case change.Untracked():
		return "vcsUntracked"
	case change.Index == 'D' || change.Worktree == 'D':
		return "vcsDeleted"
	case change.Index == 'A':
		return "vcsAdded"
	default:
		return "vcsModified"
	}
}
