package workbench

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const gitResolveConflictsID = "vcs.resolveConflicts"

type gitConflictDialog struct {
	tree    *projectTree
	repo    *workspace.Folder
	stash   string
	invoker *core.Ref
	state   *core.Signal[*workspace.GitConflicts]
	size    *core.Signal[core.Size]
}

func (d *gitConflictDialog) folder() *workspace.Folder {
	if d.repo != nil {
		return d.repo
	}
	return d.tree.root
}

func (w *workbench) gitConflictActions() actionCatalog {
	return actionCatalog{{id: gitResolveConflictsID, label: locales.Messages.GitResolveConflicts, menu: locales.Messages.Git,
		reason: func(tr locales.Messages) string {
			if why := w.gitAnyRepositoryRequired(tr); why != "" {
				return why
			}
			if w.project.Get().git.busy.Get() {
				return tr.GitOperationInProgress()
			}
			return ""
		}, run: func() {
			tree := w.project.Get()
			w.showGitConflictsFor(tree, tree.git.conflicts.Get().folder(tree), "")
		}}}
}

func (w *workbench) showGitConflicts(tree *projectTree, stash string) {
	w.showGitConflictsFor(tree, tree.root, stash)
}

func (w *workbench) showGitConflictsFor(tree *projectTree, repo *workspace.Folder, stash string) {
	if tree == nil || w.project.Get() != tree || w.closing.Get() || w.openDialog.Get() != "" {
		return
	}
	if repo == nil {
		repo = tree.root
	}
	tree.git.errorMessage.Set("")
	w.conflictsDialog = &gitConflictDialog{tree: tree, repo: repo, stash: stash, invoker: core.FocusedRef(w.cx),
		state: core.NewSignal(w.cx, (*workspace.GitConflicts)(nil)), size: core.NewSignal(w.cx, core.Size{Width: 680, Height: 336})}
	w.openDialog.Set(gitResolveConflictsID)
}

func (w *workbench) gitConflictsView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	dismiss := func() {
		if d := w.conflictsDialog; d != nil && !d.tree.git.busy.Get() {
			w.openDialog.Set("")
			w.cx.Post(func() {
				if w.openDialog.Get() == "" && d.invoker != nil && w.project.Get() == d.tree {
					d.invoker.Focus()
				}
			})
		}
	}
	return ui.Dialog{
		TestID: "git-conflicts", TitleFunc: tr.GitConflicts,
		Open: func() bool { return w.openDialog.Get() == gitResolveConflictsID },
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				dismiss()
			}
		},
		StyleFunc: func() core.Style {
			s := cx.Env().Window()
			width := core.Points(680)
			if w.conflictsDialog != nil {
				width = w.conflictsDialog.size.Get().Width
			}
			return core.Style{Width: core.Pt(max(0, min(width, s.Width-32))), MaxHeight: core.Pt(max(0, s.Height-32))}
		},
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			if w.openDialog.Get() != gitResolveConflictsID || w.conflictsDialog == nil {
				return nil
			}
			d := w.conflictsDialog
			return core.Group{w.gitConflictList(cx, d), gitDialogResize(cx, "git-conflicts.resize", d.size)}
		})},
		Footer: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			if w.openDialog.Get() != gitResolveConflictsID || w.conflictsDialog == nil {
				return nil
			}
			d := w.conflictsDialog
			closeButton := ui.Button{TestID: "git-conflicts.close", Text: tr.Close(), Variant: ui.ButtonOutline,
				Disabled: d.tree.git.busy.Get, OnPress: dismiss}
			info := d.state.Get()
			if d.stash != "" || info == nil || !info.InProgress() {
				return closeButton
			}
			label := tr.GitFinishMerge()
			if info.Operation != "merge" {
				for _, entry := range gitControls {
					if entry.operation == info.Operation && entry.control == workspace.GitContinueOperation {
						label = entry.label(tr)
					}
				}
			}
			return core.Group{
				core.Show{When: func() bool { return info.Operation == "rebase" }, Then: func(cx *core.Scope) core.Node {
					return ui.Button{TestID: "git-conflicts.abort", Text: tr.GitAbortRebase(), Variant: ui.ButtonOutline,
						Disabled: d.tree.git.busy.Get, OnPress: func() {
							w.controlGitOperationFor(d.tree, d.folder(), info.GitConflictContext, workspace.GitAbortOperation, tr.GitAbortRebase())
						}}
				}},
				ui.Button{TestID: "git-conflicts.continue", Text: label, Variant: ui.ButtonPrimary,
					Disabled: func() bool { return len(info.Files) != 0 || d.tree.git.busy.Get() || !d.tree.trusted.Get() },
					OnPress: func() {
						w.controlGitOperationFor(d.tree, d.folder(), info.GitConflictContext, workspace.GitContinueOperation, label)
					}},
				closeButton,
			}
		})},
	}
}

func gitDialogResize(cx *core.Scope, id string, size *core.Signal[core.Size]) core.Node {
	var start core.Size
	resize := func(from core.Size, dx, dy core.Points) {
		window := cx.Env().Window()
		size.Set(core.Size{Width: max(360, min(window.Width-32, from.Width+dx)),
			Height: max(170, min(window.Height-128, from.Height+dy))})
	}
	return core.View{TestID: id, Label: locales.GitResizeDialog(cx), Role: core.RoleAdjustable,
		Focusable: func() bool { return true }, Style: core.Style{Position: core.Absolute, Bottom: core.Pt(2), Right: core.Pt(2),
			ZIndex: 1, Width: core.Pt(12), Height: core.Pt(12), Cursor: core.CursorNwseResize},
		StyleFunc: func() core.Style {
			ink := role(cx, "border")()
			return core.Style{Borders: core.Edges{Bottom: 2, Right: 2}, BorderColor: ink,
				FocusVisible: &core.Style{BorderColor: cx.Palette().Accent}}
		},
		OnPan: func(e core.PanEvent) {
			switch e.Phase {
			case core.GestureBegan:
				start = size.Get()
				size := cx.Env().Window()
				start.Width = min(start.Width, size.Width-32)
				start.Height = min(start.Height, size.Height-128)
			case core.GestureChanged, core.GestureEnded:
				resize(start, e.Translation.X, e.Translation.Y)
			}
		},
		OnKeyDown: func(e core.KeyEvent) bool {
			from := size.Get()
			switch e.Key {
			case "up":
				resize(from, 0, -12)
			case "down":
				resize(from, 0, 12)
			case "left":
				resize(from, -12, 0)
			case "right":
				resize(from, 12, 0)
			default:
				return false
			}
			return true
		},
	}
}

type gitConflictRow struct {
	file     workspace.GitConflictFile
	section  string
	resolved bool
}

func (r gitConflictRow) key() any {
	if r.section != "" {
		return r.resolved
	}
	return r.file.Path
}

func (w *workbench) gitConflictList(cx *core.Scope, d *gitConflictDialog) core.Node {
	tr, tree, repo := locales.For(cx), d.tree, d.folder()
	stacked := func() bool { return min(d.size.Get().Width, cx.Env().Window().Width-32) < 460 }
	state := d.state
	loadError := core.NewSignal(cx, "")
	selection := base.NewSelection(cx, true)
	var listRef core.Ref
	cx.Effect(func() {
		tree.git.refresh.Get()
		if tree.git.busy.Get() {
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			result, err := repo.GitConflicts(ctx)
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree || w.conflictsDialog != d {
					return
				}
				if err != nil {
					loadError.Set(w.gitError(err))
					return
				}
				prev := state.Get()
				first := prev == nil
				if first && len(result.Files) == 0 && len(result.Resolved) == 0 && result.Operation == "" {
					w.openDialog.Set("")
					w.notify(tree, icons.Info, tr.GitNoMergeConflicts(), "")
					return
				}
				loadError.Set("")
				if first || !reflect.DeepEqual(*prev, result) {
					state.Set(&result)
				}
				var kept []any
				var firstPath string
				for _, file := range slices.Concat(result.Files, result.Resolved) {
					if firstPath == "" {
						firstPath = file.Path
					}
					if selection.Has(file.Path) {
						kept = append(kept, file.Path)
					}
				}
				if len(kept) == 0 && firstPath != "" {
					kept = append(kept, firstPath)
				}
				selection.Set(kept...)
				if first {
					cx.Post(listRef.Focus)
				}
			})
		}()
	})
	rows := core.NewMemoFunc(cx, func() []gitConflictRow {
		var rows []gitConflictRow
		if info := state.Get(); info != nil {
			if len(info.Files) > 0 {
				rows = append(rows, gitConflictRow{section: tr.GitUnresolved()})
				for _, file := range info.Files {
					rows = append(rows, gitConflictRow{file: file})
				}
			}
			if len(info.Resolved) > 0 && d.stash == "" {
				rows = append(rows, gitConflictRow{section: tr.GitResolved(), resolved: true})
				for _, file := range info.Resolved {
					rows = append(rows, gitConflictRow{file: file, resolved: true})
				}
			}
		}
		return rows
	}, slices.Equal)
	selected := func(resolved bool) []workspace.GitConflictFile {
		info := state.Get()
		if info == nil {
			return nil
		}
		files := info.Files
		if resolved {
			files = info.Resolved
		}
		var chosen []workspace.GitConflictFile
		for _, file := range files {
			if selection.Has(file.Path) {
				chosen = append(chosen, file)
			}
		}
		return chosen
	}
	mutable := func() bool { return tree.trusted.Get() && !tree.git.busy.Get() && loadError.Get() == "" }
	edit := func(file workspace.GitConflictFile) {
		if tree.git.busy.Get() {
			return
		}
		w.openDialog.Set("")
		w.openGitMergeFor(tree, repo, file.Path)
	}
	accept := func(side workspace.GitConflictSide) {
		files := selected(false)
		if !mutable() || len(files) == 0 || len(selected(true)) != 0 {
			return
		}
		review := *state.Get()
		w.saveBeforeClose(w.allTabs(), func(clean bool) {
			if !clean || w.project.Get() != tree || w.openDialog.Get() != gitResolveConflictsID || !mutable() {
				return
			}
			w.gitMutation(tree, func(ctx context.Context) error {
				return repo.GitAcceptConflicts(ctx, review, files, side)
			}, func(err error) {
				w.syncProject(tree)
				if err == nil && len(files) == 1 {
					w.notify(tree, icons.Info, tr.GitConflictFileResolved(filepath.Base(files[0].Path)), "")
				}
			})
		})
	}
	revert := func() {
		files := selected(true)
		if !mutable() || len(files) != 1 {
			return
		}
		review, file := *state.Get(), files[0]
		w.openConfirmDialog(tr.GitRevertResolvedTitle(), tr.GitRevertResolvedPrompt(filepath.Base(file.Path)), tr.GitConflictRevert(), true,
			func() {
				if !mutable() || w.project.Get() != tree || !w.conflictSourceClean(tree, gitProjectPathForRepo(tree, repo, file.Path), tree.git.errorMessage) {
					return
				}
				w.gitMutation(tree, func(ctx context.Context) error {
					return repo.GitRevertResolved(ctx, review, file)
				}, func(err error) {
					w.syncProject(tree)
					if err == nil {
						w.notify(tree, icons.Info, tr.GitRevertResolvedDone(), "")
					}
				})
			})
	}
	list := base.List{TestID: "git-conflicts.files", Label: tr.GitConflictedFiles(), Ref: &listRef, Style: fill,
		Selection: selection, EstimatedSize: w.metrics().row,
		Count: func() int { return len(rows.Get()) }, Key: func(i int) any { return rows.Get()[i].key() },
		RowLabel: func(i int) string {
			r := rows.Get()[i]
			if r.section != "" {
				return r.section
			}
			return filepath.ToSlash(r.file.Path)
		},
		OnActivate: func(i int) {
			r := rows.Get()[i]
			if r.section != "" || tree.git.busy.Get() {
				return
			}
			if r.resolved {
				w.openDialog.Set("")
				w.openResolvedGitDiffFor(tree, repo, r.file.Path)
			} else {
				edit(r.file)
			}
		},
		Row: func(cx *core.Scope, index core.ListRow) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				r := rows.Get()[index.Index()]
				if r.section != "" {
					return core.Text{Content: r.section, Style: core.Style{Padding: core.Symmetric(0, 8), FontSize: labelSize},
						StyleFunc: ui.Colored(role(cx, "textMuted")), MaxLines: 1}
				}
				icon, colour := w.fileIconView(cx, "", func() string { return r.file.Path }, 16, ui.Inherited), "vcsConflict"
				if r.resolved {
					icon, colour = icons.View(icons.Check, 16, ui.Inherited), "vcsAdded"
				}
				children := []core.Node{icon,
					core.Text{Content: filepath.Base(r.file.Path), MaxLines: 1, StyleFunc: ui.Colored(role(cx, colour))}}
				if dir := filepath.Dir(r.file.Path); dir != "." {
					children = append(children, core.Text{Content: filepath.ToSlash(dir), MaxLines: 1,
						Style: core.Style{FontSize: labelSize, FlexShrink: core.Shrink(1)}, StyleFunc: ui.Colored(role(cx, "textMuted"))})
				}
				return core.View{Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(0, 8), MinWidth: core.Pt(0)}), Children: children}
			})
		},
	}
	return core.View{StyleFunc: func() core.Style {
		return core.Style{Height: core.Pt(max(170, min(d.size.Get().Height, cx.Env().Window().Height-128))), Gap: 8, FlexShrink: core.Shrink(1)}
	}, Children: []core.Node{
		notice(cx, "git-conflicts.load-error", loadError),
		notice(cx, "git-conflicts.operation-error", tree.git.errorMessage),
		core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: []core.Node{
			core.Text{ContentFunc: func() string {
				if d.stash != "" {
					return tr.GitConflictsDuringUnstash(d.stash)
				}
				if info := state.Get(); info != nil {
					switch info.Operation {
					case "merge":
						return tr.GitMergeOperation(info.Yours)
					case "rebase":
						return tr.GitRebaseOperation(info.Yours)
					}
				}
				return ""
			}},
			core.View{Style: fill},
			core.Text{TestID: "git-conflicts.count", Role: core.RoleStatus, StyleFunc: ui.Colored(role(cx, "textMuted")),
				ContentFunc: func() string {
					info := state.Get()
					if info == nil {
						return tr.Loading()
					}
					switch len(info.Files) {
					case 0:
						if info.Operation == "rebase" && info.Commit != "" && len(info.Resolved) == 0 {
							return tr.GitInteractiveRebasePausedAt(info.Commit[:min(8, len(info.Commit))])
						}
						return tr.GitAllConflictsResolved()
					case 1:
						return tr.GitOneConflict()
					default:
						return tr.GitConflictCount(strconv.Itoa(len(info.Files)))
					}
				}},
		}},
		core.View{Style: fill.Merge(core.Style{Gap: 8}), StyleFunc: func() core.Style {
			if stacked() {
				return core.Style{Direction: core.Column}
			}
			return core.Style{Direction: core.Row}
		}, Children: []core.Node{
			core.View{Style: fill.Merge(core.Style{BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden}),
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "border")()} },
				Children: []core.Node{
					core.Text{Content: tr.GitRemoteName(), Style: core.Style{Padding: core.Symmetric(4, 8), FontSize: labelSize},
						StyleFunc: ui.Colored(role(cx, "textMuted"))}, list,
				}},
			core.View{Style: core.Style{Gap: 6}, StyleFunc: func() core.Style {
				if stacked() {
					return row.Merge(core.Style{Wrap: core.Wrap})
				}
				return core.Style{MaxWidth: core.Pct(40)}
			}, Children: []core.Node{
				core.Show{When: func() bool { return len(selected(false)) == 0 && len(selected(true)) > 0 },
					Then: func(*core.Scope) core.Node {
						return ui.Button{TestID: "git-conflicts.revert", Text: tr.GitRevertResolved(), Variant: ui.ButtonOutline,
							Disabled: func() bool { return !mutable() || len(selected(true)) != 1 }, OnPress: revert}
					}, Else: func(*core.Scope) core.Node {
						return gitConflictButtons(tr, mutable, selected, accept, edit)
					}},
			}},
		}},
	}}
}

func gitConflictButtons(tr locales.Messages, mutable func() bool, selected func(bool) []workspace.GitConflictFile,
	accept func(workspace.GitConflictSide), edit func(workspace.GitConflictFile)) core.Node {
	canAccept := func() bool { return mutable() && len(selected(false)) > 0 && len(selected(true)) == 0 }
	return core.Group{
		ui.Button{TestID: "git-conflicts.yours", Text: tr.GitAcceptYours(), Variant: ui.ButtonOutline,
			Disabled: func() bool { return !canAccept() }, OnPress: func() { accept(workspace.GitConflictYours) }},
		ui.Button{TestID: "git-conflicts.theirs", Text: tr.GitAcceptTheirs(), Variant: ui.ButtonOutline,
			Disabled: func() bool { return !canAccept() }, OnPress: func() { accept(workspace.GitConflictTheirs) }},
		ui.Button{TestID: "git-conflicts.merge", Text: tr.GitMergeFile(), Variant: ui.ButtonPrimary,
			Disabled: func() bool { return len(selected(false)) != 1 || len(selected(true)) != 0 },
			OnPress: func() {
				if files := selected(false); len(files) == 1 && len(selected(true)) == 0 {
					edit(files[0])
				}
			}},
	}
}

func (w *workbench) conflictSourceClean(tree *projectTree, path string, message *core.Signal[string]) bool {
	if slices.ContainsFunc(w.allTabs(), func(tab *buffer) bool {
		return tab.disk != nil && tab.path.Get() == path && (tab.dirty.Get() || tab.saving.Get())
	}) {
		message.Set(locales.For(w.cx).GitConflictSourceDirty(filepath.Base(path)))
		return false
	}
	return tree == w.project.Get()
}

func (w *workbench) openResolvedGitDiffFor(tree *projectTree, repo *workspace.Folder, path string) {
	if repo == nil {
		repo = tree.root
	}
	w.request++
	request := w.request
	go func() {
		comparison, err := repo.CompareGitWorkingTree(tree.ctx, workspace.GitRef{Name: "HEAD", FullName: "HEAD"})
		w.cx.Post(func() {
			if w.project.Get() != tree || w.request != request || w.closing.Get() {
				return
			}
			if err != nil {
				w.showWorkbenchError("", w.gitError(err))
				return
			}
			w.openWorktreePatchFor(tree, repo, comparison, workspace.GitChange{Path: path}, false)
		})
	}()
}
