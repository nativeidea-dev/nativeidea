package workbench

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/diff"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	gitShelveID           = "vcs.shelve"
	gitShelveSilentlyID   = "vcs.shelveSilently"
	gitUnshelveID         = "vcs.unshelve"
	gitUnshelveSilentlyID = "vcs.unshelveSilently"
	gitShowShelfID        = "vcs.showShelf"
	gitShelfDialogID      = "git-shelf-dialog"
)

type gitShelfDialog struct {
	tree    *projectTree
	kind    string
	shelf   workspace.GitShelf
	path    string
	changes *core.Signal[[]workspace.GitChange]
	ready   *core.Signal[bool]
	invoker *core.Ref
	saving  bool
}

func (w *workbench) gitShelfActions() actionCatalog {
	show := func() { w.showGitTab(w.project.Get(), gitTab{kind: gitShelfTab}) }
	unshelve := func(silently bool) {
		tree := w.project.Get()
		shelf, path := tree.git.selectedShelf()
		if shelf.ID == "" {
			show()
			return
		}
		if !silently {
			w.openGitShelfDialog(tree, gitUnshelveID, shelf, path)
			return
		}
		var paths []string
		for _, file := range shelf.Files {
			if path == "" || file.Path == path {
				paths = append(paths, file.Path)
			}
		}
		lists := tree.git.changelists.Get()
		target := lists.Active
		if list := lists.FindName(shelf.Name); list.ID != "" && list.Name == shelf.Name {
			target = list.ID
		}
		w.applyGitShelf(tree, nil, shelf, paths, w.shelfPreferences.Get().removeApplied(tree.root.Path), target)
	}
	return actionCatalog{
		{id: gitShelveID, label: locales.Messages.GitShelve, menu: locales.Messages.Git,
			reason: w.gitWriteReason, run: func() { w.openGitShelfDialog(w.project.Get(), gitShelveID, workspace.GitShelf{}, "") }},
		{id: gitShelveSilentlyID, label: locales.Messages.GitShelveSilently, menu: locales.Messages.Git, keyWhen: core.KeyAlways,
			reason: w.gitWriteReason, run: func() { w.shelveGitChangesSilently(w.project.Get()) }},
		{id: gitUnshelveID, label: locales.Messages.GitUnshelve, menu: locales.Messages.Git, reason: w.gitWriteReason, run: func() { unshelve(false) }},
		{id: gitUnshelveSilentlyID, label: locales.Messages.GitUnshelveSilently, menu: locales.Messages.Git,
			shortcut: "mod+alt+u", reason: w.gitWriteReason, run: func() { unshelve(true) }},
		{id: gitShowShelfID, label: locales.Messages.GitShowShelf, menu: locales.Messages.Git, reason: w.gitRepositoryRequired, run: show},
	}
}

func (w *workbench) gitShelfStore(tree *projectTree) workspace.GitShelfStore {
	return workspace.NewGitShelfStore(w.cx.DataDir(), tree.canonical)
}

func (w *workbench) shelveGitChangesSilently(tree *projectTree) {
	tr := locales.For(w.cx)
	w.saveBeforeClose(w.allTabs(), func(clean bool) {
		if !clean || w.project.Get() != tree || w.gitWriteReason(tr) != "" {
			return
		}
		lists, store := tree.git.changelists.Get(), w.gitShelfStore(tree)
		title := tr.GitShelfDefaultName()
		if len(lists.Lists) > 1 {
			title = lists.Find(lists.Active).Name
		}
		var shelf workspace.GitShelf
		w.gitMutation(tree, func(ctx context.Context) error {
			status, err := tree.root.GitStatus(ctx)
			if err != nil {
				return err
			}
			changes := slices.DeleteFunc(status.Changes, func(change workspace.GitChange) bool {
				return !change.CanShelve() || lists.ForFile(change.Path) != lists.Active
			})
			if len(changes) == 0 {
				return nil
			}
			review, err := tree.root.GitReviewShelf(ctx, changes)
			if err != nil || len(review.Files) == 0 {
				return err
			}
			shelf, err = tree.root.GitShelve(ctx, store, review, title, changes)
			return err
		}, func(err error) {
			if shelf.ID != "" {
				w.syncProject(tree)
				level, detail := icons.Info, ""
				if err != nil {
					level, detail = icons.Warning, w.gitError(err)
				}
				w.notify(tree, level, tr.GitShelfCreated(shelf.Name), detail)
			} else if err == nil {
				w.notify(tree, icons.Info, tr.GitNoShelvableChanges(), "")
			}
		})
	})
}

func (w *workbench) openGitShelfDialog(tree *projectTree, kind string, shelf workspace.GitShelf, path string) {
	if tree != w.project.Get() || w.openDialog.Get() != "" || tree.git.busy.Get() || tree.git.shelfSaving || !tree.trusted.Get() {
		return
	}
	tree.git.errorMessage.Set("")
	w.shelfDialog = &gitShelfDialog{tree: tree, kind: kind, shelf: shelf, path: path, invoker: core.FocusedRef(w.cx),
		changes: core.NewSignalFunc(w.cx, []workspace.GitChange(nil), slices.Equal), ready: core.NewSignal(w.cx, kind != gitShelveID)}
	w.openDialog.Set(gitShelfDialogID)
}

func (g *projectGit) selectedShelf() (workspace.GitShelf, string) {
	id, path, _ := strings.Cut(g.shelfKey.Get(), "\x00")
	for _, shelf := range g.shelves.Get() {
		if shelf.ID == id && (path == "" || slices.ContainsFunc(shelf.Files, func(file workspace.GitShelfFile) bool { return file.Path == path })) {
			return shelf, path
		}
	}
	return workspace.GitShelf{}, ""
}

func (w *workbench) watchGitShelves(cx *core.Scope, tree *projectTree) {
	g := tree.git
	store := w.gitShelfStore(tree)
	cx.Effect(func() {
		g.refresh.Get()
		if g.head.Get() == nil || g.busy.Get() {
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			items, err := store.List()
			cx.Post(func() {
				if ctx.Err() != nil || tree != w.project.Get() {
					return
				}
				if err != nil {
					g.errorMessage.Set(w.gitError(err))
					return
				}
				cx.Batch(func() {
					g.shelves.Set(items)
					if shelf, _ := g.selectedShelf(); shelf.ID == "" {
						id, _, _ := strings.Cut(g.shelfKey.Get(), "\x00")
						if slices.ContainsFunc(items, func(item workspace.GitShelf) bool { return item.ID == id }) {
							g.shelfKey.Set(id)
						} else if len(items) > 0 {
							g.shelfKey.Set(items[0].ID)
						} else {
							g.shelfKey.Set("")
						}
					}
				})
			})
		}()
	})
}

func (w *workbench) gitShelfView(cx *core.Scope, tree *projectTree) core.Node {
	g, tr := tree.git, locales.For(cx)
	entries, selected := g.shelves, g.shelfKey
	focused := core.NewSignal(cx, false)
	store := w.gitShelfStore(tree)
	cx.Effect(func() {
		if focused.Get() {
			w.bindActionKeys(cx, w.actions.byID(gitUnshelveSilentlyID))
		}
	})
	rename := func() {
		shelf, _ := g.selectedShelf()
		w.openGitShelfDialog(tree, "rename", shelf, "")
	}
	disabled := func() bool {
		shelf, _ := g.selectedShelf()
		return shelf.ID == "" || g.busy.Get() || !tree.trusted.Get()
	}
	deleteShelf := func() {
		shelf, _ := g.selectedShelf()
		w.confirmGitMerge(tr.GitShelfDelete(), tr.GitShelfDeletePrompt(shelf.Name), tr.GitShelfDelete(), true, func() {
			if !disabled() && w.project.Get() == tree {
				w.gitMutation(tree, func(context.Context) error { return store.Remove(shelf) }, nil)
			}
		})
	}
	list := base.Tree{
		TestID: "git-shelf.entries", Label: tr.GitShelf(), Ref: &g.shelfRef, Style: fill, EstimatedSize: w.metrics().row,
		Items: func() []base.TreeItem {
			var items []base.TreeItem
			for _, entry := range entries.Get() {
				row := base.TreeItem{ID: entry.ID, Label: entry.Name}
				for _, file := range entry.Files {
					row.Children = append(row.Children, base.TreeItem{ID: entry.ID + "\x00" + file.Path, Label: file.Path})
				}
				items = append(items, row)
			}
			return items
		}, OnSelectedChange: selected.Set, OnAction: func(id string) {
			selected.Set(id)
			if _, _, file := strings.Cut(id, "\x00"); !file {
				w.runAction(gitUnshelveID)
			}
		},
		Empty: core.Text{Content: tr.GitNoShelves(), StyleFunc: ui.Colored(role(cx, "textMuted")), Style: core.Style{Padding: core.All(8)}},
		Selected: func() *string {
			id := selected.Get()
			if id == "" {
				return nil
			}
			return &id
		},
		Row: func(cx *core.Scope, rowInfo base.TreeRow) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				info := rowInfo.Entry()
				icon := icons.View(icons.Shelve, 16, ui.Inherited)
				if !info.Folder {
					icon = w.fileIconView(cx, "", func() string { return info.Label }, 16, ui.Inherited)
				}
				return core.View{Style: row.Merge(core.Style{Gap: 6, Padding: core.Edges{Left: 6 + 12*core.Points(info.Depth)}}),
					OnContextMenu: func(event core.ContextMenuEvent) {
						if info.ID == "" {
							return
						}
						selected.Set(info.ID)
						shelf, path := g.selectedShelf()
						origin := gitPatchOrigin{path: path, shelf: &shelf}
						diffTitle := path
						if diffTitle == "" {
							diffTitle = shelf.Name
						}
						showPopupMenu(cx, []desktop.MenuItem{
							{Label: tr.GitUnshelve(), Disabled: disabled(), OnSelect: func() { w.runAction(gitUnshelveID) }},
							{Label: tr.GitUnshelveSilently(), Disabled: disabled(), OnSelect: func() { w.runAction(gitUnshelveSilentlyID) }},
							{Label: tr.ShowGitDiff(), Disabled: shelf.ID == "", OnSelect: func() {
								p := shelf.Patch(nil)
								if path != "" {
									p = shelf.Patch([]string{path})
								}
								w.openGitFileDiff(&gitFileDiff{
									tree:        tree,
									key:         "shelf\x00" + shelf.ID + "\x00" + path,
									path:        diffTitle,
									localPath:   path,
									id:          "git-file-diff.patch",
									beforeLabel: tr.GitShelf(),
									afterLabel:  shelf.Name,
									load:        func(context.Context) (string, error) { return p, nil },
								})
							}},
							{Separator: true},
							{Label: tr.GitShelfRename(), Disabled: disabled(), OnSelect: rename},
							{Label: tr.GitShelfDelete(), Disabled: disabled(), OnSelect: deleteShelf},
							{Separator: true},
							{Label: tr.GitCreatePatch(), OnSelect: func() { w.openGitPatch(tree, origin) }},
							{Label: tr.GitCopyPatch(), OnSelect: func() { w.copyGitPatch(tree, origin) }},
						}, event.PagePosition, nil)
					},
					Children: []core.Node{gitShelfDisclosure(cx, rowInfo), icon, core.Text{Content: info.Label, MaxLines: 1}}}
			})
		},
	}
	axis := core.NewMemo(cx, func() base.Axis { return w.gitStashDockAxis(tree) })
	return core.View{Style: fill, TestID: "git-shelf", OnFocusIn: func() { focused.Set(true) }, OnFocusOut: func() { focused.Set(false) }, Children: []core.Node{
		core.View{Role: core.RoleToolbar, Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(2, 6)}), Children: []core.Node{
			mergeButton(cx, "git-shelf.shelve", tr.GitShelve(), icons.Shelve, func() { w.runAction(gitShelveID) }, func() bool { return g.busy.Get() || !tree.trusted.Get() }),
			mergeButton(cx, "git-shelf.unshelve", tr.GitUnshelve(), icons.Unshelve, func() { w.runAction(gitUnshelveID) }, disabled),
			mergeButton(cx, "git-shelf.rename", tr.GitShelfRename(), icons.Edit, rename, disabled),
			mergeButton(cx, "git-shelf.create-patch", tr.GitCreatePatchFromShelf(), fileIcon("changes.patch"), func() {
				shelf, path := g.selectedShelf()
				w.openGitPatch(tree, gitPatchOrigin{shelf: &shelf, path: path})
			}, disabled),
			mergeButton(cx, "git-shelf.delete", tr.GitShelfDelete(), icons.Delete, deleteShelf, disabled),
		}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			return base.ResizablePanelGroup{Axis: axis.Get(), TestID: "git-shelf.split", HandleLabel: tr.GitShelfResize(),
				HandleStyleFunc: ui.Filled(role(cx, "line")), Style: fill, Panels: []base.ResizablePanel{
					{Size: func() core.Points { return 200 }, MinSize: 80, Children: []core.Node{list}},
					{MinSize: 100, Children: []core.Node{diff.View{TestID: "git-shelf.preview", StylesFunc: w.gitDiffStyles(cx), Patch: func() string {
						entry, path := g.selectedShelf()
						if path != "" {
							return entry.Patch([]string{path})
						}
						return entry.Patch(nil)
					}, Unified: true, Selectable: true, SoftWrap: true, FontFamily: codeFont, Style: fill}}},
				}}
		}),
	}}
}

func (w *workbench) gitShelfDialogView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	close := func() {
		if d := w.shelfDialog; d != nil && !d.tree.git.busy.Get() {
			w.openDialog.Set("")
			cx.Post(func() {
				if w.openDialog.Get() == "" && w.project.Get() == d.tree && d.invoker != nil {
					d.invoker.Focus()
				}
			})
		}
	}
	title := func() string {
		if d := w.shelfDialog; d != nil {
			switch d.kind {
			case gitUnshelveID:
				return tr.GitUnshelveTitle()
			case "rename":
				return tr.GitShelfRename()
			}
		}
		return tr.GitShelveTitle()
	}
	dialog := centeredDialog(cx, 560)
	dialog.TestID, dialog.LabelFunc = gitShelfDialogID, title
	dialog.Open = func() bool { return w.openDialog.Get() == gitShelfDialogID }
	dialog.NoCloseOnEscape = true
	dialog.OnCancel = close
	dialog.Children = []core.Node{
		centeredDialogTitle(cx, title, close, func() bool { return w.shelfDialog != nil && w.shelfDialog.tree.git.busy.Get() }),
		core.Dynamic(func(cx *core.Scope) core.Node {
			if w.openDialog.Get() != gitShelfDialogID || w.shelfDialog == nil {
				return nil
			}
			return w.gitShelfForm(cx, w.shelfDialog, close)
		}),
	}
	return dialog
}

func (w *workbench) gitShelfForm(cx *core.Scope, d *gitShelfDialog, close func()) core.Node {
	tree, tr := d.tree, locales.For(cx)
	store := w.gitShelfStore(tree)
	name := core.NewSignal(cx, d.shelf.Name)
	if d.kind == gitShelveID {
		name.Set(tr.GitShelfDefaultName())
	}
	remove := core.NewSignal(cx, w.shelfPreferences.Get().removeApplied(tree.root.Path))
	target := core.NewSignal(cx, "")
	if d.kind == gitUnshelveID {
		target.Set(core.Untracked(cx, tree.git.changelists.Get).Active)
	}
	excluded := core.NewSignalFunc(cx, map[string]bool(nil), nil)
	cx.Effect(func() {
		if d.kind != gitShelveID {
			return
		}
		ctx := cx.Context()
		go func() {
			status, err := tree.root.GitStatus(ctx)
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree || w.shelfDialog != d {
					return
				}
				if err != nil {
					tree.git.errorMessage.Set(w.gitError(err))
				}
				d.changes.Set(slices.DeleteFunc(status.Changes, func(c workspace.GitChange) bool { return !c.CanShelve() }))
				d.ready.Set(true)
			})
		}()
	})
	files := func() []string {
		var out []string
		if d.kind == gitShelveID {
			for _, change := range d.changes.Get() {
				out = append(out, change.Path)
			}
		} else {
			for _, file := range d.shelf.Files {
				if d.path == "" || file.Path == d.path {
					out = append(out, file.Path)
				}
			}
		}
		return out
	}
	selected := func() []string {
		return slices.DeleteFunc(files(), func(path string) bool { return excluded.Get()[path] })
	}
	disabled := func() bool {
		return !d.ready.Get() || tree.git.busy.Get() || !tree.trusted.Get() || d.kind != "rename" && len(selected()) == 0 ||
			d.kind != gitUnshelveID && strings.TrimSpace(name.Get()) == ""
	}
	run := func() {
		if disabled() || d.saving {
			return
		}
		paths, title, drop := selected(), name.Get(), remove.Get()
		if d.kind == gitUnshelveID {
			w.applyGitShelf(tree, d, d.shelf, paths, drop, target.Get())
			return
		}
		changes := slices.DeleteFunc(slices.Clone(d.changes.Get()), func(c workspace.GitChange) bool { return !slices.Contains(paths, c.Path) })
		d.saving = true
		w.saveBeforeClose(w.allTabs(), func(clean bool) {
			d.saving = false
			if !clean || disabled() || w.project.Get() != tree || w.shelfDialog != d || w.openDialog.Get() != gitShelfDialogID {
				return
			}
			var shelf workspace.GitShelf
			w.gitMutation(tree, func(ctx context.Context) error {
				if d.kind == "rename" {
					return store.Rename(d.shelf, title)
				}
				review, err := tree.root.GitReviewShelf(ctx, changes)
				if err != nil {
					return err
				}
				shelf, err = tree.root.GitShelve(ctx, store, review, title, changes)
				return err
			}, func(err error) {
				w.syncProject(tree)
				if err != nil {
					if shelf.ID != "" {
						w.notify(tree, icons.Warning, tr.GitShelfCreated(shelf.Name), w.gitError(err))
					}
					return
				}
				w.openDialog.Set("")
				w.showGitTab(tree, gitTab{kind: gitShelfTab})
				if d.kind == gitShelveID {
					w.notify(tree, icons.Info, tr.GitShelfCreated(shelf.Name), "")
				}
			})
		})
	}
	label, action := tr.GitShelfFiles(), tr.GitShelveTitle()
	if d.kind == gitUnshelveID {
		label, action = tr.GitUnshelfFiles(), tr.GitUnshelveApply()
	} else if d.kind == "rename" {
		action = tr.Ok()
	}
	var form []core.Node
	if d.kind == gitShelveID {
		form = append(form, core.Text{ContentFunc: func() string {
			if !d.ready.Get() {
				return tr.Loading()
			}
			if len(files()) == 0 {
				return tr.GitNoShelvableChanges()
			}
			return tr.GitShelfCount(strconv.Itoa(len(selected())), strconv.Itoa(len(files())))
		}})
	} else if d.kind == gitUnshelveID {
		form = append(form, core.Text{Content: d.shelf.Name, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))})
	}
	if d.kind != "rename" {
		form = append(form, w.gitShelfChecklist(cx, d, label, files, excluded))
	}
	if d.kind == gitUnshelveID {
		if !tree.git.useStagingArea() {
			lists := core.Untracked(cx, tree.git.changelists.Get)
			options := make([]ui.Option[string], 0, len(lists.Lists))
			for _, list := range lists.Lists {
				label := list.Name
				if list.ID == lists.Active {
					label = tr.GitChangelistActive(label)
				}
				options = append(options, ui.Option[string]{Value: list.ID, Label: label})
			}
			form = append(form, core.View{Style: core.Style{Gap: 8}, Children: []core.Node{
				core.Text{Content: tr.GitUnshelveChangelist(), Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "secondary"))},
				ui.Select[string]{TestID: "git-shelf.changelist", Label: tr.GitPatchChangelist(), Options: options,
					Value: target.Get, OnChange: target.Set, Disabled: tree.git.busy.Get,
					Style: core.Style{Width: core.Pct(100), Height: core.Pt(28), CornerRadius: 4}},
			}})
		}
		check := welcomeCheckbox(cx, "git-shelf.remove-applied", tr.GitShelfRemoveApplied, remove.Get, remove.Set)
		check.Disabled = tree.git.busy.Get
		form = append(form, check)
	} else {
		form = append(form, core.Text{Content: tr.GitRemoteName()}, ui.Input{TestID: "git-shelf.name", Label: tr.GitRemoteName(),
			AutoFocus: true, Value: name.Get, OnChange: name.Set, OnSubmit: func(string) { run() }})
	}
	buttonStyle := core.Style{CornerRadius: 4, MinWidth: core.Pt(72), Height: core.Pt(28)}
	form = append(form, notice(cx, "git-shelf.error", tree.git.errorMessage), gitDialogButtons(
		ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, Style: buttonStyle, Disabled: tree.git.busy.Get, OnPress: close},
		ui.Button{TestID: "git-shelf.apply", Text: action, Style: buttonStyle, Variant: ui.ButtonPrimary, AutoFocus: d.kind == gitUnshelveID, Disabled: disabled, OnPress: run},
	))
	return core.View{Style: core.Style{Gap: 8, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Padding: core.Edges{Top: 8, Left: 14, Right: 14, Bottom: 12}}, Children: form}
}

func (w *workbench) applyGitShelf(tree *projectTree, dialog *gitShelfDialog, shelf workspace.GitShelf, paths []string, remove bool, target string) {
	g, tr := tree.git, locales.For(w.cx)
	if len(paths) == 0 || w.project.Get() != tree || g.shelfSaving || w.gitWriteReason(tr) != "" {
		return
	}
	g.shelfSaving = true
	w.saveBeforeClose(w.allTabs(), func(clean bool) {
		g.shelfSaving = false
		if !clean || w.project.Get() != tree || w.closing.Get() || w.confirming || w.gitWriteReason(tr) != "" {
			return
		}
		if dialog != nil {
			if w.shelfDialog != dialog || w.openDialog.Get() != gitShelfDialogID {
				return
			}
		} else if w.openDialog.Get() != "" {
			return
		}
		if tree.git.useStagingArea() {
			target = ""
		}
		store := w.gitShelfStore(tree)
		var applied []string
		var markErr error
		w.gitMutation(tree, func(ctx context.Context) error {
			var err error
			applied, err = tree.root.GitUnshelve(ctx, store, shelf, paths, remove)
			if len(applied) != 0 && target != "" {
				markErr = tree.root.GitMarkIntentToAdd(ctx, applied)
			}
			return err
		}, func(err error) {
			if len(applied) != 0 && target != "" {
				w.storeSetting(g.changelists.Update(func(lists workspace.GitChangelists) workspace.GitChangelists {
					return lists.Move(applied, target)
				}))
			}
			w.syncProject(tree)
			if err != nil {
				if dialog == nil {
					w.notify(tree, icons.Warning, tr.GitUnshelveTitle(), w.gitError(err))
				}
				return
			}
			if dialog != nil {
				w.openDialog.Set("")
				w.showGitTab(tree, gitTab{kind: gitShelfTab})
			}
			if markErr != nil {
				w.notify(tree, icons.Warning, tr.GitMarkAddedFailed(), w.gitError(markErr))
			}
			w.notify(tree, icons.Info, tr.GitShelfApplied(shelf.Name), "")
		})
	})
}
