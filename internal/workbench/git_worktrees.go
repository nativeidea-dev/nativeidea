package workbench

import (
	"context"
	"errors"
	"path/filepath"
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
	gitWorktreesID   = "vcs.worktrees"
	gitNewWorktreeID = "vcs.newWorktree"
)

type gitWorktreeDialog struct {
	tree    *projectTree
	invoker *core.Ref
	source  workspace.GitRef
	created bool
}

func (w *workbench) gitWorktreeActions() actionCatalog {
	return actionCatalog{
		{id: gitWorktreesID, label: locales.Messages.ShowGitWorktrees, menu: locales.Messages.Git, reason: w.gitRepositoryRequired,
			run: func() { w.showGitTab(w.project.Get(), gitTab{kind: gitWorktreesTab}) }},
		{id: gitNewWorktreeID, label: locales.Messages.NewGitWorktree, menu: locales.Messages.Git, reason: func(tr locales.Messages) string {
			if reason := w.gitRepositoryRequired(tr); reason != "" {
				return reason
			}
			if w.project.Get().git.busy.Get() {
				return tr.GitOperationInProgress()
			}
			return ""
		}, run: func() { w.showNewWorktree(workspace.GitRef{}) }},
	}
}

func (w *workbench) gitWorktreesView(cx *core.Scope, tree *projectTree) core.Node {
	tr, g := locales.For(cx), tree.git
	entries := core.NewSignalFunc(cx, []workspace.GitWorktree(nil), slices.Equal)
	loading := core.NewSignal(cx, true)
	selected := core.NewSignal(cx, "")
	selectedEntry := func() workspace.GitWorktree {
		path := selected.Get()
		for _, entry := range entries.Get() {
			if entry.Path == path {
				return entry
			}
		}
		return workspace.GitWorktree{}
	}
	cx.Effect(func() {
		g.refresh.Get()
		if g.busy.Get() {
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			list, err := tree.root.GitWorktrees(ctx)
			cx.Post(func() {
				if w.project.Get() != tree || ctx.Err() != nil {
					return
				}
				loading.Set(false)
				if err != nil {
					g.errorMessage.Set(w.gitError(err))
					return
				}
				entries.Set(list)
			})
		}()
	})

	openable := func() bool {
		item := selectedEntry()
		return item.Path != "" && !item.Current && !item.Prunable
	}
	editable := func() bool { return openable() && !selectedEntry().Main && !g.busy.Get() }
	removable := func() bool { return editable() && !selectedEntry().Locked }
	open := func() {
		if openable() {
			w.openProjectWindow(selectedEntry().Path)
		}
	}
	lockLabel := func() string {
		if selectedEntry().Locked {
			return tr.UnlockGitWorktree()
		}
		return tr.LockGitWorktree()
	}
	toggleLock := func() {
		if editable() {
			item := selectedEntry()
			w.gitMutation(tree, func(ctx context.Context) error { return tree.root.GitLockWorktree(ctx, item) }, nil)
		}
	}
	remove := func() {
		item := selectedEntry()
		if removable() {
			w.confirmRemoveWorktree(tree, item)
		}
	}
	button := func(id string, label func() string, icon glyph, enabled func() bool, run func()) core.Node {
		b := iconButton(cx, id, label, icon, 24, run)
		b.Disabled = func() bool { return !enabled() }
		return b
	}
	menu := func(at core.Point) {
		showPopupMenu(cx, []desktop.MenuItem{
			{Label: tr.OpenWorktreeWindow(), Disabled: !openable(), OnSelect: open},
			{Label: lockLabel(), Disabled: !editable(), OnSelect: toggleLock},
			{Label: tr.RemoveGitWorktree(), Disabled: !removable(), OnSelect: remove},
		}, at, nil)
	}
	description := func(item workspace.GitWorktree) string {
		if item.Branch != "" {
			return item.Branch
		}
		return item.Commit[:min(8, len(item.Commit))]
	}
	return core.View{TestID: "git-worktrees", Style: fill.Merge(core.Style{Direction: core.Row, Padding: core.Symmetric(2, 6), Gap: 4}),
		Role: core.RoleRegion, Label: tr.GitWorktrees(), Children: []core.Node{
			core.View{Style: core.Style{Gap: 2}, Children: []core.Node{
				button("git-worktree.new", tr.NewGitWorktree, icons.Plus, func() bool { return tree.trusted.Get() && !g.busy.Get() },
					func() { w.runAction(gitNewWorktreeID) }),
				button("git-worktree.open", tr.OpenWorktreeWindow, icons.OpenFolder, openable, open),
				button("git-worktree.lock", lockLabel, icons.Lock, editable, toggleLock),
				button("git-worktree.remove", tr.RemoveGitWorktree, icons.Minus, removable, remove),
			}},
			base.Tree{TestID: "git-worktrees.tree", Label: tr.GitWorktrees(), Ref: &g.worktreesRef, Style: fill, EstimatedSize: 44,
				Items: func() []base.TreeItem {
					var rows []base.TreeItem
					for _, item := range entries.Get() {
						label := filepath.Base(item.Path) + " " + description(item)
						rows = append(rows, base.TreeItem{ID: item.Path, Label: strings.TrimSpace(label)})
					}
					return rows
				},
				Selected: func() *string {
					path := selected.Get()
					return &path
				},
				OnSelectedChange: selected.Set,
				OnAction:         func(path string) { selected.Set(path); open() },
				ItemStyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Height: core.Pt(44), CornerRadius: 4,
						Hover: &core.Style{Background: p.SurfaceHover}, AriaSelected: &core.Style{Background: p.Selection}}
				},
				Empty: core.Text{ContentFunc: func() string {
					if loading.Get() {
						return tr.Loading()
					}
					return tr.NoGitWorktrees()
				}},
				RenderItem: func(rowEntry base.TreeEntry) core.Node {
					var item workspace.GitWorktree
					for _, candidate := range entries.Get() {
						if candidate.Path == rowEntry.ID {
							item = candidate
							break
						}
					}
					var icon core.Node = icons.View(icons.RepositoryFolder, 16, role(cx, "textMuted"))
					if item.Locked {
						icon = icons.View(icons.Lock, 16, role(cx, "textMuted"))
					}
					return core.View{Style: row.Merge(core.Style{Gap: 8, Height: core.Pt(44), Padding: core.Symmetric(2, 6)}),
						Tooltip:       core.Text{Content: item.Path},
						OnContextMenu: func(e core.ContextMenuEvent) { selected.Set(item.Path); menu(e.PagePosition) },
						Children: []core.Node{icon, core.View{Style: fill, Children: []core.Node{
							core.Text{Content: filepath.Base(item.Path), MaxLines: 1, StyleFunc: func() core.Style { return w.textStyle(bodySize) }},
							core.Text{Content: description(item), MaxLines: 1, StyleFunc: func() core.Style {
								return w.textStyle(bodySize).Merge(core.Style{Color: cx.Palette().Colors["textMuted"]})
							}},
						}}, core.Text{Content: item.Path, MaxLines: 1, Style: core.Style{MaxWidth: core.Pct(55)},
							StyleFunc: ui.Colored(role(cx, "textMuted"))}},
					}
				},
			},
		}}
}

func (w *workbench) confirmRemoveWorktree(tree *projectTree, item workspace.GitWorktree) {
	tr := locales.For(w.cx)
	if !w.worktreeWindows[item.Path].Closed() {
		tree.git.errorMessage.Set(tr.CloseOpenGitWorktree())
		return
	}
	w.openConfirmDialog(tr.RemoveGitWorktree(), tr.GitWorktreeRemovePrompt(item.Path), tr.RemoveGitWorktree(), true, func() {
		if w.project.Get() == tree && !tree.git.busy.Get() && w.worktreeWindows[item.Path].Closed() {
			w.gitMutation(tree, func(ctx context.Context) error { return tree.root.GitRemoveWorktree(ctx, item) }, nil)
		}
	})
}

func (w *workbench) showNewWorktree(source workspace.GitRef) {
	tree := w.project.Get()
	tree.git.errorMessage.Set("")
	w.worktreeDialog = &gitWorktreeDialog{tree: tree, source: source, invoker: core.FocusedRef(w.cx)}
	w.openDialog.Set(gitNewWorktreeID)
}

func (w *workbench) gitWorktreeDialogView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	title := strings.TrimSuffix(tr.NewGitWorktree(), "…")
	dismiss := func() {
		if d := w.worktreeDialog; d != nil && !d.tree.git.busy.Get() {
			w.openDialog.Set("")
		}
	}
	return base.Dialog{Animation: core.ModalNone, TestID: "new-worktree", Label: title, Open: func() bool { return w.openDialog.Get() == gitNewWorktreeID },
		NoCloseOnBackdropPress: true, NoCloseOnEscape: true, OnCancel: dismiss, OnClose: func() {
			d := w.worktreeDialog
			w.worktreeDialog = nil
			if d != nil && w.project.Get() == d.tree {
				if d.created {
					w.showGitTab(d.tree, gitTab{kind: gitWorktreesTab})
				} else if d.invoker != nil {
					d.invoker.Focus()
				}
			}
		},
		LayerStyle: core.Style{JustifyContent: core.JustifyStart},
		PopupStyle: core.Style{BorderWidth: 1, CornerRadius: 10, Padding: core.All(14), Overflow: core.Hidden},
		PopupStyleFunc: func() core.Style {
			p, size := cx.Palette(), cx.Env().Window()
			top := max(w.metrics().header, size.Height*.1)
			return core.Style{Width: core.Pt(max(0, min(490, size.Width-24))), MaxHeight: core.Pt(max(0, size.Height-top-12)),
				Margin: core.Edges{Top: top}, Background: p.Colors["raised"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{core.Func(func(cx *core.Scope) core.Node {
			if d := w.worktreeDialog; d != nil {
				return w.gitWorktreeForm(cx, d, title, dismiss)
			}
			return nil
		})}}
}

type worktreeMode int

const (
	worktreeNewBranch worktreeMode = iota
	worktreeExistingBranch
	worktreeDetached
)

func (w *workbench) gitWorktreeForm(cx *core.Scope, d *gitWorktreeDialog, title string, dismiss func()) core.Node {
	tr, g := locales.For(cx), d.tree.git
	srcName := d.source.Name
	if srcName == "" {
		if head := g.head.Get(); head != nil {
			srcName = head.Branch
		}
	}
	if srcName == "" {
		srcName = "HEAD"
	}
	suffix := strings.ReplaceAll(srcName, "/", "-") + "-wt"
	projectPath := d.tree.root.Path
	prefs := w.gitProjectSettings(projectPath)
	savedCmd := strings.TrimSpace(prefs.worktreeSetupCommand())
	name := core.NewSignal(cx, filepath.Base(projectPath)+"-"+suffix)
	parent := core.NewSignal(cx, filepath.Dir(projectPath))
	branch := core.NewSignal(cx, suffix)
	source := core.NewSignal(cx, d.source)
	mode := core.NewSignal(cx, worktreeNewBranch)
	runSetup := core.NewSignal(cx, savedCmd != "" && d.tree.trusted.Get())
	setupCommand := core.NewSignal(cx, savedCmd)
	setupArgs := core.NewSignal(cx, prefs.worktreeSetupArguments())
	refs := core.NewSignalFunc(cx, []workspace.GitRef(nil), slices.Equal)
	composing := core.NewSignal(cx, false)
	busy := g.busy.Get
	trusted := d.tree.trusted.Get
	cx.Effect(func() {
		if w.project.Get() != d.tree {
			w.openDialog.Set("")
		}
		if !trusted() && runSetup.Get() {
			runSetup.Set(false)
		}
		if !composing.Get() && !busy() {
			cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, dismiss)
		}
	})
	ctx := cx.Context()
	go func() {
		list, err := d.tree.root.GitRefs(ctx)
		cx.Post(func() {
			if w.worktreeDialog == d && ctx.Err() == nil {
				if err != nil {
					g.errorMessage.Set(w.gitError(err))
				} else {
					refs.Set(list)
				}
			}
		})
	}()
	field := func(id, label string, value *core.Signal[string], autofocus bool) core.Node {
		return ui.Input{TestID: id, Label: label, Value: value.Get, OnChange: value.Set, AutoFocus: autofocus,
			NoAutoCorrect: true, Disabled: busy, Style: fill, OnCompositionChange: func(e core.Composition) { composing.Set(e.Composing) }}
	}
	line := func(label string, input core.Node) core.Node {
		return core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
			core.Text{Content: label, Style: core.Style{Width: core.Pt(100)}, StyleFunc: func() core.Style { return w.textStyle(labelSize) }},
			input,
		}}
	}
	destination := func() string { return filepath.Join(parent.Get(), name.Get()) }
	branchValid := func() bool {
		return workspace.ValidGitBranchName(branch.Get()) && !slices.ContainsFunc(refs.Get(), func(ref workspace.GitRef) bool {
			return ref.Kind == workspace.GitLocalBranch && ref.Name == branch.Get()
		})
	}
	setupValidation := core.NewMemo(cx, func() string {
		if !runSetup.Get() {
			return ""
		}
		if !trusted() {
			return tr.WorktreeSetupTrustRequired()
		}
		if strings.TrimSpace(setupCommand.Get()) == "" {
			return tr.WorktreeSetupCommand()
		}
		if raw := setupArgs.Get(); strings.TrimSpace(raw) != "" {
			if _, err := parseRunArguments(raw); err != nil {
				return tr.WorktreeSetupInvalidArgs()
			}
		}
		return ""
	})
	canCreate := func() bool {
		path := name.Get()
		if !trusted() || busy() || composing.Get() || path == "" || path == "." || path == ".." || strings.ContainsAny(path, "/\\") || !filepath.IsAbs(parent.Get()) {
			return false
		}
		if runSetup.Get() && setupValidation.Get() != "" {
			return false
		}
		switch mode.Get() {
		case worktreeNewBranch:
			return branchValid()
		case worktreeExistingBranch:
			ref := source.Get()
			return ref.FullName != "" && ref.Kind == workspace.GitLocalBranch && !ref.Current
		default:
			return true
		}
	}
	create := func() {
		if !canCreate() || d.tree != w.project.Get() || !d.tree.trusted.Get() {
			return
		}
		dir, folder, ref, choice := parent.Get(), name.Get(), source.Get(), mode.Get()
		var newBranch string
		if choice == worktreeNewBranch {
			newBranch = branch.Get()
		}
		var script *workspace.GitWorktreeSetupScript
		label := title
		if runSetup.Get() {
			args, err := parseRunArguments(setupArgs.Get())
			if err != nil {
				g.errorMessage.Set(tr.WorktreeSetupInvalidArgs())
				return
			}
			script = &workspace.GitWorktreeSetupScript{
				Executable: strings.TrimSpace(setupCommand.Get()),
				Arguments:  args,
			}
			label = tr.WorktreeSetupRunning()
		}
		var result workspace.GitWorktreeSetupResult
		w.gitCancellableMutation(d.tree, label, func(ctx context.Context) error {
			var err error
			result, err = d.tree.root.GitAddWorktreeWithSetup(ctx, dir, folder, ref, newBranch, choice == worktreeDetached, script)
			return err
		}, func(err error) {
			var setupErr *workspace.GitWorktreeSetupError
			switch {
			case err == nil:
				d.created = true
				w.openDialog.Set("")
				if result.Ran {
					w.notify(d.tree, icons.Info, tr.WorktreeSetupCompleted(), "")
				}
			case errors.As(err, &setupErr):
				d.created = true
				w.openDialog.Set("")
				if errors.Is(setupErr, context.Canceled) {
					g.errorMessage.Set("")
					w.notify(d.tree, icons.Warning, tr.WorktreeSetupCancelled(), "")
					return
				}
				detail := strings.TrimSpace(setupErr.Result.Output)
				if detail == "" {
					detail = setupErr.Error()
				}
				headline := tr.WorktreeSetupFailed(strconv.Itoa(setupErr.Result.ExitCode))
				g.errorMessage.Set(headline + ": " + detail)
				w.notify(d.tree, icons.Warning, headline, detail)
			}
		})
	}
	return core.View{Style: core.Style{Gap: 10, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.Text{Content: title, Style: core.Style{FontWeight: ui.Semibold}, Role: core.RoleHeader},
		w.gitRemoteProgressBar(cx, d.tree),
		core.Scroll{Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{
			core.View{Style: core.Style{Gap: 7}, Children: []core.Node{
				line(tr.WorktreeName(), field("new-worktree.name", tr.WorktreeName(), name, true)),
				line(tr.WorktreeLocation(), core.View{Style: row.Merge(fill).Merge(core.Style{Gap: 4}), Children: []core.Node{
					field("new-worktree.location", tr.WorktreeLocation(), parent, false),
					iconButton(cx, "new-worktree.browse", tr.BrowseWorktreeLocation, icons.OpenFolder, 24, func() {
						if busy() {
							return
						}
						cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.WorktreeLocation()}, func(dirs []core.Directory, err error) {
							if w.worktreeDialog == d && err == nil && len(dirs) > 0 {
								parent.Set(dirs[0].Path)
							}
						})
					}),
				}}),
				line(tr.WorktreeSource(), ui.Select[workspace.GitRef]{TestID: "new-worktree.ref", Label: tr.WorktreeSource(), Value: source.Get,
					OnChange: source.Set, Disabled: busy, Style: fill,
					OptionsFunc: func() []ui.Option[workspace.GitRef] {
						options := []ui.Option[workspace.GitRef]{{Label: "HEAD"}}
						for _, ref := range refs.Get() {
							options = append(options, ui.Option[workspace.GitRef]{Value: ref, Label: ref.Name})
						}
						if d.source.FullName != "" && !slices.Contains(refs.Get(), d.source) {
							options = append(options, ui.Option[workspace.GitRef]{Value: d.source, Label: d.source.Name})
						}
						return options
					}}),
				line(tr.WorktreeCheckout(), ui.Select[worktreeMode]{TestID: "new-worktree.mode", Label: tr.WorktreeCheckout(), Value: mode.Get,
					OnChange: mode.Set, Disabled: busy, Style: fill, Options: []ui.Option[worktreeMode]{
						{Value: worktreeNewBranch, Label: tr.WorktreeCreateBranch()},
						{Value: worktreeExistingBranch, Label: tr.WorktreeUseBranch()},
						{Value: worktreeDetached, Label: tr.GitCheckoutDetached()},
					}}),
				core.Show{When: func() bool { return mode.Get() == worktreeNewBranch }, Then: func(*core.Scope) core.Node {
					return line(tr.NewGitBranchName(), field("new-worktree.branch", tr.NewGitBranchName(), branch, false))
				}},
				ui.Checkbox{
					TestID:   "new-worktree.run-setup",
					Text:     tr.WorktreeSetupRun(),
					Checked:  runSetup.Get,
					OnChange: runSetup.Set,
					Disabled: func() bool { return busy() || !trusted() },
				},
				core.Show{When: runSetup.Get, Then: func(*core.Scope) core.Node {
					return core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
						line(tr.WorktreeSetupCommand(), field("new-worktree.setup-command", tr.WorktreeSetupCommand(), setupCommand, false)),
						line(tr.WorktreeSetupArguments(), field("new-worktree.setup-args", tr.WorktreeSetupArguments(), setupArgs, false)),
						core.Text{Content: tr.WorktreeSetupHint(), Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						core.Show{When: func() bool { return setupValidation.Get() != "" }, Then: func(cx *core.Scope) core.Node {
							return core.Text{TestID: "new-worktree.setup-error", ContentFunc: setupValidation.Get,
								Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "danger"))}
						}},
					}}
				}},
				core.Show{When: func() bool { return !trusted() }, Then: func(cx *core.Scope) core.Node {
					return core.Text{TestID: "new-worktree.trust-warning", Role: core.RoleAlert, Content: tr.WorktreeSetupTrustRequired(),
						Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "danger"))}
				}},
				core.Text{TestID: "new-worktree.destination", ContentFunc: func() string { return tr.WorktreeDestination(destination()) },
					StyleFunc: ui.Colored(role(cx, "textMuted"))},
				notice(cx, "new-worktree.error", g.errorMessage),
			}},
		}},
		core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd}), Children: []core.Node{
			ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, Disabled: busy, OnPress: dismiss},
			ui.Button{TestID: "new-worktree.apply", Text: tr.CreateProject(), Variant: ui.ButtonPrimary,
				Disabled: func() bool { return !canCreate() }, OnPress: create},
		}},
	}}
}
