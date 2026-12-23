package workbench

import (
	"context"
	"errors"
	"path/filepath"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/diff"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	gitStashID   = "vcs.stash"
	gitUnstashID = "vcs.unstash"
)

type gitStashDialog struct {
	tree      *projectTree
	invoker   *core.Ref
	restore   bool
	docked    bool
	composing *core.Signal[bool]
}

func (d *gitStashDialog) title(tr locales.Messages) string {
	if d.restore {
		return tr.GitUnstash()
	}
	return tr.GitStash()
}

func (w *workbench) gitStashActions() actionCatalog {
	reason := func(tr locales.Messages) string {
		if why := w.gitRepositoryRequired(tr); why != "" {
			return why
		}
		if w.project.Get().git.busy.Get() {
			return tr.GitOperationInProgress()
		}
		return ""
	}
	return actionCatalog{
		{id: gitStashID, label: locales.Messages.GitStashAction, menu: locales.Messages.Git, reason: reason,
			run: func() { w.showGitStash(false) }},
		{id: gitUnstashID, label: locales.Messages.GitUnstashAction, menu: locales.Messages.Git, reason: reason,
			run: func() { w.showGitStash(true) }},
	}
}

func (w *workbench) showGitStash(restore bool) {
	tree := w.project.Get()
	tree.git.errorMessage.Set("")
	w.stashDialog = &gitStashDialog{tree: tree, invoker: core.FocusedRef(w.cx), restore: restore,
		composing: core.NewSignal(w.cx, false)}
	w.openDialog.Set(gitStashID)
}

func (w *workbench) watchGitStashes(cx *core.Scope, tree *projectTree) {
	g := tree.git
	cx.Effect(func() {
		g.refresh.Get()
		if g.head.Get() == nil || g.busy.Get() {
			if g.head.Get() == nil {
				g.stashes.Set(nil)
			}
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			list, err := tree.root.GitStashes(ctx)
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree {
					return
				}
				if err == nil {
					g.stashes.Set(list)
				}
			})
		}()
	})
}

func (w *workbench) gitStashDialogView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	dismiss := func() {
		if d := w.stashDialog; d != nil && !d.tree.git.busy.Get() && !d.composing.Get() {
			w.openDialog.Set("")
		}
	}
	return base.Dialog{Animation: core.ModalNone, TestID: "git-stash", LabelFunc: func() string {
		if d := w.stashDialog; d != nil {
			return d.title(tr)
		}
		return tr.GitStash()
	}, Open: func() bool { return w.openDialog.Get() == gitStashID },
		NoCloseOnEscape: true, NoCloseOnBackdropPress: true, OnCancel: dismiss,
		OnClose: func() {
			d := w.stashDialog
			w.stashDialog = nil
			if d != nil && w.project.Get() == d.tree && d.invoker != nil {
				d.invoker.Focus()
			}
		},
		LayerStyle: core.Style{JustifyContent: core.JustifyStart},
		PopupStyle: core.Style{BorderWidth: 1, CornerRadius: 10, Padding: core.All(14), Overflow: core.Hidden},
		PopupStyleFunc: func() core.Style {
			p, size := cx.Palette(), cx.Env().Window()
			top := max(w.metrics().header, size.Height*.1)
			return core.Style{Width: core.Pt(max(0, min(520, size.Width-24))), MaxHeight: core.Pt(max(0, size.Height-top-12)),
				Margin: core.Edges{Top: top}, Background: p.Colors["raised"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{core.Func(func(cx *core.Scope) core.Node {
			d := w.stashDialog
			if d == nil {
				return nil
			}
			cx.Effect(func() {
				if w.project.Get() != d.tree {
					w.openDialog.Set("")
				}
				if !d.composing.Get() && !d.tree.git.busy.Get() && w.alertDialog.Get() == nil {
					cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, dismiss)
				}
			})
			var body core.Node
			if d.restore {
				body = w.gitUnstashForm(cx, d, dismiss)
			} else {
				body = w.gitStashForm(cx, d, dismiss)
			}
			return core.View{Style: core.Style{Gap: 8, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{
				core.Text{Content: d.title(tr), Role: core.RoleHeader, Style: core.Style{FontWeight: ui.Semibold}},
				core.Text{ContentFunc: func() string {
					if head := d.tree.git.head.Get(); head != nil {
						if head.Branch != "" {
							return tr.GitCurrentBranch(head.Branch)
						}
						return tr.GitCurrentBranch(head.Commit)
					}
					return ""
				}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				notice(cx, "git-stash-error", d.tree.git.errorMessage),
				body,
			}}
		})}}
}

func (w *workbench) gitStashForm(cx *core.Scope, d *gitStashDialog, dismiss func()) core.Node {
	tr, g := locales.For(cx), d.tree.git
	message := core.NewSignal(cx, "")
	keepIndex, includeUntracked := core.NewSignal(cx, false), core.NewSignal(cx, false)
	busy := g.busy.Get
	submit := func() {
		if w.project.Get() != d.tree || busy() || d.composing.Get() {
			return
		}
		text, keep, include := message.Get(), keepIndex.Get(), includeUntracked.Get()
		w.gitMutation(d.tree, func(ctx context.Context) error {
			return d.tree.root.GitPushStash(ctx, text, keep, include)
		}, func(err error) {
			if err == nil {
				w.openDialog.Set("")
			}
			w.syncProject(d.tree)
		})
	}
	cx.Effect(func() {
		if !d.composing.Get() && !busy() {
			cx.OnKeyWith("ctrl+enter", core.KeyOptions{When: core.KeyAlways}, submit)
		}
	})
	return core.View{Style: core.Style{Gap: 6, FlexShrink: core.Shrink(1)}, Children: []core.Node{
		ui.Input{TestID: "git-stash.message", Label: tr.GitStashMessage(), Placeholder: tr.GitStashMessage(), Multiline: true,
			AutoFocus: true, Value: message.Get, OnChange: message.Set, Disabled: busy, Style: core.Style{Height: core.Pt(72)},
			OnCompositionChange: func(e core.Composition) { d.composing.Set(e.Composing) }},
		ui.Checkbox{TestID: "git-stash.keep-index", Text: tr.GitKeepIndex(), Checked: keepIndex.Get, OnChange: keepIndex.Set, Disabled: busy},
		ui.Checkbox{TestID: "git-stash.include-untracked", Text: tr.GitIncludeUntracked(), Checked: includeUntracked.Get, OnChange: includeUntracked.Set, Disabled: busy},
		core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd}), Children: []core.Node{
			ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, Disabled: busy, OnPress: dismiss},
			ui.Button{TestID: "git-stash.apply", Text: tr.GitStash(), Variant: ui.ButtonPrimary, Disabled: busy, OnPress: submit},
		}},
	}}
}

func (w *workbench) gitUnstashForm(cx *core.Scope, d *gitStashDialog, dismiss func()) core.Node {
	tr, g := locales.For(cx), d.tree.git
	stashes := core.NewSignalFunc(cx, []workspace.GitStash(nil), slices.Equal)
	selected := core.NewSignal(cx, workspace.GitStash{})
	loading := core.NewSignal(cx, true)
	branch := core.NewSignal(cx, "")
	pop, index, preview := core.NewSignal(cx, false), core.NewSignal(cx, false), core.NewSignal(cx, false)
	patch := core.NewSignal(cx, "")
	busy := g.busy.Get
	var ref *base.TreeRef
	if d.docked {
		ref = &g.stashRef
	}
	cx.Effect(func() {
		g.refresh.Get()
		if busy() {
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			list, err := d.tree.root.GitStashes(ctx)
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != d.tree {
					return
				}
				loading.Set(false)
				if err != nil {
					g.errorMessage.Set(w.gitError(err))
					return
				}
				stashes.Set(list)
				if !slices.Contains(list, selected.Get()) {
					if len(list) > 0 {
						selected.Set(list[0])
					} else {
						selected.Set(workspace.GitStash{})
					}
				}
			})
		}()
	})
	cx.Effect(func() {
		stash := selected.Get()
		patch.Set("")
		if !preview.Get() || stash.Hash == "" {
			return
		}
		g.refresh.Get()
		withParent := d.docked && w.gitPreferences.Get().CompareStashWithParent
		var drafts map[string]string
		if !withParent {
			drafts = make(map[string]string)
			for _, tab := range w.allTabs() {
				path := tab.path.Get()
				if filepath.IsLocal(path) && tab.dirty.Get() {
					tab.version.Get()
					drafts[path] = tab.text
				}
			}
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			var result string
			var err error
			if withParent {
				result, err = d.tree.root.GitStashDiff(ctx, stash)
			} else {
				result, err = d.tree.root.GitStashLocalDiff(ctx, stash, drafts)
			}
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != d.tree {
					return
				}
				if err != nil {
					g.errorMessage.Set(w.gitError(err))
				} else {
					patch.Set(result)
				}
			})
		}()
	})
	available := func() bool {
		return !busy() && !d.composing.Get() && w.project.Get() == d.tree && d.tree.trusted.Get() && selected.Get().Hash != ""
	}
	use := func(stash workspace.GitStash, action workspace.GitStashAction) {
		if !available() || selected.Get() != stash {
			return
		}
		reinstate, name := index.Get(), branch.Get()
		w.gitMutation(d.tree, func(ctx context.Context) error {
			return d.tree.root.GitUseStash(ctx, stash, action, reinstate, name)
		}, func(err error) {
			var conflict *workspace.GitUnstashConflictError
			if errors.As(err, &conflict) {
				g.errorMessage.Set("")
				dismiss()
				w.notify(d.tree, icons.Warning, tr.GitUnstashConflicts(), conflict.Stash.Message)
				w.showGitConflicts(d.tree, conflict.Stash.Name)
			}
			if err == nil && action != workspace.GitStashDrop {
				dismiss()
			}
			if action != workspace.GitStashDrop {
				w.syncProject(d.tree)
			}
		})
	}
	drop := func() {
		stash := selected.Get()
		if !available() {
			return
		}
		w.openConfirmDialog(tr.GitDropStash(), stash.Message, tr.GitDropStash(), true, func() {
			use(stash, workspace.GitStashDrop)
		})
	}
	return core.View{Style: core.Style{Gap: 6, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignStart}), Children: []core.Node{
			base.Tree{Ref: ref, TestID: "git-unstash.list", Label: tr.GitStashes(), EstimatedSize: w.metrics().row,
				Style: fill.Merge(core.Style{Height: core.Pt(100)}), Disabled: busy,
				Items: func() []base.TreeItem {
					items := make([]base.TreeItem, 0, len(stashes.Get()))
					for _, stash := range stashes.Get() {
						items = append(items, base.TreeItem{ID: stash.Name, Label: stash.Message})
					}
					return items
				}, Selected: func() *string { name := selected.Get().Name; return &name },
				OnSelectedChange: func(name string) {
					for _, item := range stashes.Get() {
						if item.Name == name {
							selected.Set(item)
							break
						}
					}
				}, ItemStyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Height: core.Pt(w.metrics().row), Padding: core.Symmetric(0, 6), CornerRadius: 4,
						AriaSelected: &core.Style{Background: p.Selection}, Hover: &core.Style{Background: p.SurfaceHover}}
				},
				Empty: core.Text{ContentFunc: func() string {
					if loading.Get() {
						return tr.Loading()
					}
					return tr.NoGitStashes()
				}, Style: core.Style{Padding: core.All(6)}}},
			core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
				ui.Button{TestID: "git-unstash.preview", Text: tr.ShowGitStashChanges(), Variant: ui.ButtonOutline,
					Disabled: func() bool { return !available() }, OnPress: func() { preview.Set(!preview.Get()) }},
				ui.Button{TestID: "git-unstash.drop", Text: tr.GitDropStash(), Variant: ui.ButtonOutline,
					Disabled: func() bool { return !available() }, OnPress: drop},
			}},
		}},
		core.Show{When: preview.Get, Then: func(cx *core.Scope) core.Node {
			return diff.View{TestID: "git-unstash.diff", StylesFunc: w.gitDiffStyles(cx), Patch: patch.Get, Unified: true, Selectable: true, SoftWrap: true,
				FontFamily: codeFont, FontSize: bodySize, SeparatorHeight: 22, Style: core.Style{Height: core.Pt(150), FlexShrink: core.Shrink(1)}}
		}},
		ui.Input{TestID: "git-unstash.branch", Label: tr.GitUnstashBranch(), Placeholder: tr.GitUnstashBranch(), Value: branch.Get, OnChange: branch.Set,
			NoAutoCorrect: true, Disabled: busy, OnCompositionChange: func(e core.Composition) { d.composing.Set(e.Composing) }},
		core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
			ui.Checkbox{TestID: "git-unstash.pop", Text: tr.GitPopStash(), Checked: func() bool { return branch.Get() != "" || pop.Get() }, OnChange: pop.Set,
				Disabled: func() bool { return busy() || branch.Get() != "" }},
			ui.Checkbox{TestID: "git-unstash.index", Text: tr.GitReinstateIndex(), Checked: index.Get, OnChange: index.Set,
				Disabled: func() bool { return busy() || branch.Get() != "" }},
		}},
		core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd}), Children: []core.Node{
			core.Show{When: func() bool { return !d.docked }, Then: func(*core.Scope) core.Node {
				return ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, Disabled: busy, OnPress: dismiss}
			}},
			ui.Button{TestID: "git-unstash.apply", Variant: ui.ButtonPrimary, TextFunc: func() string {
				if branch.Get() != "" {
					return tr.GitUnstashCreateBranch()
				}
				if pop.Get() {
					return tr.GitPopStash()
				}
				return tr.GitApplyStash()
			}, Disabled: func() bool { return !available() || branch.Get() != "" && !workspace.ValidGitBranchName(branch.Get()) }, OnPress: func() {
				action := workspace.GitStashApply
				if branch.Get() != "" {
					action = workspace.GitStashBranch
				} else if pop.Get() {
					action = workspace.GitStashPop
				}
				use(selected.Get(), action)
			}},
		}},
	}}
}
