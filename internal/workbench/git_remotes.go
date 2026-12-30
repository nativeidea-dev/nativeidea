package workbench

import (
	"context"
	"errors"
	"slices"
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
	gitManageRemotesID = "vcs.manageRemotes"
	gitFetchID         = "vcs.fetch"
	gitPullID          = "vcs.pull"
	gitUpdateID        = "vcs.update"
	gitPushID          = "vcs.push"
	gitRemoteDialogID  = "git-remote-dialog"
)

type gitRemoteDialog struct {
	tree         *projectTree
	kind         string
	invoker      *core.Ref
	selectedRoot *core.Signal[string]
	repo         *core.Signal[*workspace.Folder]
	edit         *core.Signal[*workspace.GitRemote]
	state        *core.Signal[*workspace.GitRemoteState]
	stateLoading *core.Signal[bool]
	stateRefresh *core.Signal[uint64]
	reviewEpoch  *core.Signal[uint64]
	rejection    *core.Signal[*workspace.GitRemoteRejectionError]
	savedStash   *core.Signal[*workspace.GitUpdateStashError]
	pushTitle    *core.Signal[string]
	source       workspace.GitRef
	sourceCommit string
	isSaving     bool
}

func (d *gitRemoteDialog) currentRepo() *workspace.Folder {
	if repo := d.repo.Get(); repo != nil {
		return repo
	}
	return d.tree.root
}

func (w *workbench) gitRemoteActions() actionCatalog {
	reason := w.gitMultiRootWriteReason
	return actionCatalog{
		{id: gitManageRemotesID, label: locales.Messages.GitManageRemotes, menu: locales.Messages.Git, reason: reason,
			run: func() { w.showGitRemoteDialog(gitManageRemotesID) }},
		{id: gitPullID, label: locales.Messages.GitPull, menu: locales.Messages.Git, reason: reason,
			run: func() { w.showGitRemoteDialog(gitPullID) }},
		{id: gitUpdateID, label: locales.Messages.GitUpdateProject, menu: locales.Messages.Git, shortcut: "mod+t", keyWhen: core.KeyAlways, reason: reason,
			run: w.showGitUpdate},
		{id: gitPushID, label: locales.Messages.GitPush, menu: locales.Messages.Git, shortcut: "mod+shift+k", keyWhen: core.KeyAlways, reason: reason,
			run: func() { w.showGitRemoteDialog(gitPushID) }},
		{id: gitFetchID, label: locales.Messages.GitFetch, menu: locales.Messages.Git, reason: reason,
			run: func() { w.fetchGitRemotes(w.project.Get(), nil, nil) }},
	}
}

func (w *workbench) showGitRemoteDialog(kind string) {
	tree := w.project.Get()
	tree.git.errorMessage.Set("")
	initialRoot := w.initialGitRoot(tree, gitEffectiveRoots(tree))
	w.remoteDialog = &gitRemoteDialog{
		tree:         tree,
		kind:         kind,
		invoker:      core.FocusedRef(w.cx),
		selectedRoot: core.NewSignal(w.cx, initialRoot),
		repo:         core.NewSignal(w.cx, tree.root),
		edit:         core.NewSignal(w.cx, (*workspace.GitRemote)(nil)),
		state:        core.NewSignal(w.cx, (*workspace.GitRemoteState)(nil)),
		stateLoading: core.NewSignal(w.cx, true),
		stateRefresh: core.NewSignal(w.cx, ^uint64(0)),
		reviewEpoch:  core.NewSignal(w.cx, uint64(0)),
		rejection:    core.NewSignal(w.cx, (*workspace.GitRemoteRejectionError)(nil)),
		savedStash:   core.NewSignal(w.cx, (*workspace.GitUpdateStashError)(nil)),
		pushTitle:    core.NewSignal(w.cx, ""),
	}
	w.openDialog.Set(gitRemoteDialogID)
}

func (d *gitRemoteDialog) disabled() bool {
	return d.tree.git.busy.Get() || !d.tree.trusted.Get()
}

func (d *gitRemoteDialog) stateStale() bool {
	return d.stateLoading.Get() || d.stateRefresh.Get() != d.tree.git.refresh.Get()
}

func (d *gitRemoteDialog) invalidateReview() {
	d.reviewEpoch.Update(func(n uint64) uint64 { return n + 1 })
}

func (w *workbench) fetchGitRemotes(tree *projectTree, repo *workspace.Folder, remote *workspace.GitRemote) {
	if w.project.Get() != tree || tree.git.busy.Get() || !tree.trusted.Get() {
		return
	}
	tr := locales.For(w.cx)
	roots := gitEffectiveRoots(tree)
	w.gitCancellableMutation(tree, tr.GitFetchRunning(), func(ctx context.Context) error {
		if repo != nil {
			return repo.GitFetch(ctx, remote)
		}
		if remote != nil || len(roots) <= 1 {
			target := tree.root
			if len(roots) == 1 && roots[0].Relative != "." {
				if sub, err := tree.root.GitRootFolder(roots[0].Relative); err == nil {
					target = sub
				}
			}
			return target.GitFetch(ctx, remote)
		}
		for _, root := range roots {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			sub, err := tree.root.GitRootFolder(root.Relative)
			if err != nil {
				return err
			}
			if err := sub.GitFetch(ctx, nil); err != nil {
				return err
			}
		}
		return nil
	}, func(err error) {
		switch {
		case err == nil:
			if w.remoteDialog != nil && w.remoteDialog.tree == tree {
				w.remoteDialog.rejection.Set(nil)
				w.remoteDialog.invalidateReview()
			}
			w.notify(tree, icons.Info, tr.GitFetched(), "")
		case errors.Is(err, context.Canceled):
			w.notify(tree, icons.Info, tr.GitSyncCancelled(tr.GitFetch()), "")
		case w.openDialog.Get() == "":
			w.notify(tree, icons.Warning, tr.GitFetch(), w.gitError(err))
		}
	})
}

func (w *workbench) gitRemoteView(cx *core.Scope) core.Node {
	close := func() {
		if d := w.remoteDialog; d != nil && !d.tree.git.busy.Get() {
			if d.edit.Get() != nil {
				d.edit.Set(nil)
				return
			}
			w.openDialog.Set("")
			cx.Post(func() {
				if d.invoker != nil && w.openDialog.Get() == "" && w.project.Get() == d.tree {
					d.invoker.Focus()
				}
			})
		}
	}
	return ui.Dialog{
		TestID: gitRemoteDialogID, Open: func() bool { return w.openDialog.Get() == gitRemoteDialogID },
		NoCloseOnBackdropPress: true,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				close()
			}
		},
		TitleFunc: func() string {
			tr := locales.For(cx)
			d := w.remoteDialog
			if d != nil {
				if edit := d.edit.Get(); edit != nil {
					if edit.Name == "" {
						return tr.GitDefineRemote()
					}
					return tr.GitEditRemoteTitle()
				}
				if d.kind == gitPullID {
					branch := "HEAD"
					if state := d.state.Get(); state != nil && state.Head.Branch != "" {
						branch = state.Head.Branch
					}
					return tr.GitPullTo(branch)
				}
				if d.kind == gitUpdateID {
					return tr.GitUpdateProjectTitle()
				}
				if d.kind == gitPushID {
					if title := d.pushTitle.Get(); title != "" {
						return title
					}
					return tr.GitPushCommits()
				}
			}
			return tr.GitRemotes()
		},
		TitleStyleFunc: func() core.Style {
			if d := w.remoteDialog; d != nil && d.edit.Get() == nil {
				if d.kind == gitPushID {
					return core.Style{FontSize: bodySize + 1, FontWeight: ui.Semibold, Color: role(cx, "strong")()}
				}
				if d.kind == gitUpdateID {
					return core.Style{FontSize: bodySize, FontWeight: ui.Semibold, Color: role(cx, "strong")()}
				}
			}
			return core.Style{}
		},
		StyleFunc: func() core.Style {
			width := core.Points(600)
			extra := core.Style{}
			if d := w.remoteDialog; d != nil {
				if d.edit.Get() != nil {
					width = 460
				} else if d.kind == gitPullID {
					width = 640
				} else if d.kind == gitUpdateID {
					tr := locales.For(cx)
					p := cx.Palette()
					font := core.Font{Size: bodySize}
					footerWidth := core.Points(cx.MeasureText(tr.GitUpdateDontShow(), font).Width +
						cx.MeasureText(tr.GitResetUpstream(), font).Width +
						max(float32(68), cx.MeasureText(tr.Cancel(), font).Width+32) +
						max(float32(68), cx.MeasureText(tr.Ok(), font).Width+32) + 148)
					width = max(core.Points(470), footerWidth)
					extra = core.Style{
						CornerRadius: 10,
						Padding:      core.Edges{Top: 14, Right: 16, Bottom: 14, Left: 16},
						Gap:          14,
						Background:   p.Colors["dialog"],
						Color:        p.Colors["strong"],
						BorderColor:  p.Colors["popupBorder"],
						Shadows:      dialogShadows(p),
					}
				} else if d.kind == gitPushID {
					p := cx.Palette()
					width = 820
					extra = core.Style{
						CornerRadius: 10,
						Padding:      core.Edges{Top: 14, Right: 16, Bottom: 16, Left: 16},
						Gap:          10,
						Background:   p.Colors["dialog"],
						Color:        p.Colors["strong"],
						BorderColor:  p.Colors["popupBorder"],
						Shadows:      dialogShadows(p),
					}
				}
			}
			return extra.Merge(core.Style{Width: core.Pt(max(0, min(width, cx.Env().Window().Width-28)))})
		},
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			if w.openDialog.Get() != gitRemoteDialogID || w.remoteDialog == nil {
				return nil
			}
			d := w.remoteDialog
			return w.gitRemoteBody(cx, d, close)
		})},
	}
}

func (w *workbench) gitRemoteBody(cx *core.Scope, d *gitRemoteDialog, close func()) core.Node {
	tr := locales.For(cx)
	g := d.tree.git
	roots := core.NewMemoFunc(cx, func() []workspace.GitRoot { return gitEffectiveRoots(d.tree) }, slices.Equal)
	cx.Effect(func() {
		rev := g.refresh.Get()
		rel := d.selectedRoot.Get()
		if d.disabled() {
			return
		}
		d.stateLoading.Set(true)
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			folder, err := d.tree.root.GitRootFolder(rel)
			var state workspace.GitRemoteState
			if err == nil {
				state, err = folder.GitRemoteState(ctx)
			}
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != d.tree || w.remoteDialog != d || d.selectedRoot.Get() != rel {
					return
				}
				if err != nil {
					cx.Batch(func() {
						d.stateRefresh.Set(rev)
						d.stateLoading.Set(false)
						g.errorMessage.Set(w.gitError(err))
					})
					return
				}
				cx.Batch(func() {
					d.repo.Set(folder)
					d.state.Set(&state)
					d.stateRefresh.Set(rev)
					d.stateLoading.Set(false)
				})
			})
		}()
	})
	repoRow := core.Show{
		When: func() bool { return d.edit.Get() == nil && len(roots.Get()) > 1 },
		Then: func(cx *core.Scope) core.Node {
			return core.View{Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignCenter}), Children: []core.Node{
				core.Text{Content: tr.GitTagRepository(), Style: core.Style{FontSize: labelSize}},
				ui.Select[string]{
					TestID:      "git-remote.repository",
					Label:       tr.GitSelectRepository(),
					Style:       core.Style{Width: core.Pt(240)},
					Disabled:    d.disabled,
					OptionsFunc: func() []ui.Option[string] { return gitRootOptions(d.tree, roots.Get()) },
					Value:       d.selectedRoot.Get,
					OnChange: func(rel string) {
						if rel == d.selectedRoot.Get() {
							return
						}
						cx.Batch(func() {
							d.source = workspace.GitRef{}
							d.sourceCommit = ""
							d.selectedRoot.Set(rel)
							d.state.Set(nil)
							d.invalidateReview()
							d.rejection.Set(nil)
							d.savedStash.Set(nil)
							g.errorMessage.Set("")
						})
					},
				},
			}}
		},
	}
	stashRecovery := core.Show{
		When: func() bool { return d.savedStash.Get() != nil },
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "git-remote.stash-recovery",
				Role:   core.RoleAlert,
				Style:  row.Merge(core.Style{Gap: 8, Padding: core.All(8), BorderWidth: 1, CornerRadius: 4, AlignItems: core.AlignCenter, Wrap: core.Wrap}),
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: role(cx, "border")()}
				},
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string {
							if saved := d.savedStash.Get(); saved != nil {
								return tr.GitCheckoutStashSaved(saved.Stash)
							}
							return ""
						},
						Style: fill,
					},
					ui.Button{
						TestID:  "git-remote.open-stashes",
						Text:    tr.GitRecoverOpenStashes(),
						Variant: ui.ButtonOutline,
						Disabled: func() bool {
							return d.disabled()
						},
						OnPress: func() {
							w.openDialog.Set("")
							w.runAction(gitUnstashID)
						},
					},
				},
			}
		},
	}
	return core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
		repoRow,
		w.gitRemoteProgressBar(cx, d.tree),
		notice(cx, "git-remotes.error", g.errorMessage),
		stashRecovery,
		core.Dynamic(func(cx *core.Scope) core.Node {
			if current := d.edit.Get(); current != nil {
				return w.gitRemoteForm(cx, d, *current, close)
			}
			switch d.kind {
			case gitPullID:
				return w.gitPullForm(cx, d, close)
			case gitUpdateID:
				return w.gitUpdateForm(cx, d, close)
			case gitPushID:
				return w.gitPushForm(cx, d, close)
			default:
				return w.gitRemoteList(cx, d, tr, close)
			}
		}),
	}}
}

func (w *workbench) gitRemoteProgressBar(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		op := tree.git.activeOp.Get()
		if op == nil {
			return nil
		}
		text := op.label
		if op.cancelling {
			text = tr.GitSyncCancelling()
		} else if op.stage != "" {
			text = op.label + " — " + op.stage
		}
		return core.View{
			TestID: "git-remote.progress",
			Role:   core.RoleStatus,
			Style:  row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(6, 10), BorderWidth: 1, CornerRadius: 4, AlignItems: core.AlignCenter}),
			StyleFunc: func() core.Style {
				return core.Style{BorderColor: role(cx, "border")()}
			},
			Children: []core.Node{
				ui.Spinner{Size: 14, Label: op.label},
				core.Text{TestID: "git-remote.progress-text", Content: text, MaxLines: 1, Style: fill},
				ui.Button{
					TestID:   "git-remote.cancel-op",
					Text:     tr.GitSyncCancel(),
					Variant:  ui.ButtonOutline,
					Disabled: func() bool { return op.cancelling },
					OnPress:  func() { w.cancelGitActiveOperation(tree) },
				},
			},
		}
	})
}

func (w *workbench) gitRemoteList(cx *core.Scope, d *gitRemoteDialog, tr locales.Messages, close func()) core.Node {
	selected := core.NewSignal(cx, "")
	remotes := func() []workspace.GitRemote {
		if state := d.state.Get(); state != nil {
			return state.Remotes
		}
		return nil
	}
	current := func() workspace.GitRemote {
		items := remotes()
		if i := slices.IndexFunc(items, func(remote workspace.GitRemote) bool { return remote.Name == selected.Get() }); i >= 0 {
			return items[i]
		}
		if len(items) > 0 {
			return items[0]
		}
		return workspace.GitRemote{}
	}
	edit := func(remote workspace.GitRemote) {
		if !d.disabled() {
			d.tree.git.errorMessage.Set("")
			d.edit.Set(&remote)
		}
	}
	remove := func() {
		remote := current()
		w.confirmGitMerge(tr.GitRemoveRemote(), tr.GitRemoveRemotePrompt(remote.Name), tr.GitRemoveRemote(), true, func() {
			w.editGitRemote(d, remote, workspace.GitRemote{})
		})
	}
	hasSelection := func() bool { return d.disabled() || current().Name == "" }
	list := base.Tree{TestID: "git-remotes.list", Label: tr.GitRemotesLabel(), EstimatedSize: w.metrics().row, Style: fill,
		Items: func() []base.TreeItem {
			var items []base.TreeItem
			for _, remote := range remotes() {
				items = append(items, base.TreeItem{ID: remote.Name, Label: remote.Name})
			}
			return items
		}, Selected: func() *string {
			name := current().Name
			if name == "" {
				return nil
			}
			return &name
		},
		OnSelectedChange: selected.Set,
		OnAction: func(name string) {
			for _, remote := range remotes() {
				if remote.Name == name {
					edit(remote)
					return
				}
			}
		},
		Empty: core.Text{ContentFunc: func() string {
			if d.state.Get() == nil {
				return tr.Loading()
			}
			return tr.GitNoRemotes()
		}, Style: core.Style{Padding: core.All(8), Color: core.ColorTextMuted}},
		RenderItem: func(entry base.TreeEntry) core.Node {
			return core.View{Style: row.Merge(core.Style{Padding: core.Symmetric(0, 8), Gap: 8}), Children: []core.Node{
				core.Text{Content: entry.Label, Style: core.Style{Width: core.Pt(108)}, MaxLines: 1},
				core.Text{ContentFunc: func() string {
					for _, remote := range remotes() {
						if remote.Name == entry.Label {
							return remote.URL
						}
					}
					return ""
				}, Style: fill, MaxLines: 1},
			}}
		},
	}
	return core.View{Style: core.Style{Gap: 10}, Children: []core.Node{
		core.View{Style: core.Style{Height: core.Pt(245), BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden},
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "border")()} }, Children: []core.Node{
				core.View{Role: core.RoleToolbar, Label: tr.GitRemotesLabel(), Style: row.Merge(core.Style{Gap: 2, Padding: core.All(4)}), Children: []core.Node{
					mergeButton(cx, "git-remotes.add", tr.GitAddRemote(), icons.Plus, func() { edit(workspace.GitRemote{}) },
						func() bool { return d.disabled() || d.state.Get() == nil }),
					mergeButton(cx, "git-remotes.remove", tr.GitRemoveRemote(), icons.Minus, remove, hasSelection),
					mergeButton(cx, "git-remotes.edit", tr.GitEditRemote(), icons.Edit, func() { edit(current()) }, hasSelection),
				}},
				core.View{Style: row.Merge(core.Style{Padding: core.Symmetric(2, 8), Gap: 8}), Children: []core.Node{
					core.Text{Content: tr.GitRemoteName(), Style: core.Style{Width: core.Pt(108), FontSize: labelSize}},
					core.Text{Content: tr.GitRemoteURL(), Style: core.Style{FontSize: labelSize}},
				}},
				list,
			}},
		gitDialogButtons(ui.Button{TestID: "git-remotes.done", Text: tr.Ok(), Variant: ui.ButtonPrimary,
			Disabled: d.tree.git.busy.Get, OnPress: close}),
	}}
}

func (w *workbench) gitRemoteForm(cx *core.Scope, d *gitRemoteDialog, before workspace.GitRemote, close func()) core.Node {
	tr := locales.For(cx)
	defaultName := before.Name
	if defaultName == "" {
		defaultName = "origin"
		if s := d.state.GetUntracked(); s != nil && slices.ContainsFunc(s.Remotes, func(r workspace.GitRemote) bool { return r.Name == defaultName }) {
			defaultName = ""
		}
	}
	name, url := core.NewSignal(cx, defaultName), core.NewSignal(cx, before.URL)
	validation := core.NewMemo(cx, func() string {
		next := strings.TrimSpace(name.Get())
		switch {
		case !workspace.ValidGitRemoteName(next):
			return tr.GitInvalidRemoteName()
		case !workspace.ValidGitRemoteURL(strings.TrimSpace(url.Get())):
			return tr.GitEnterRemoteURL()
		}
		if s := d.state.Get(); next != before.Name && s != nil && slices.ContainsFunc(s.Remotes, func(r workspace.GitRemote) bool { return r.Name == next }) {
			return tr.GitDuplicateRemote(next)
		}
		return ""
	})
	disabled := func() bool { return d.disabled() || validation.Get() != "" }
	save := func() {
		if !disabled() {
			w.editGitRemote(d, before, workspace.GitRemote{Name: strings.TrimSpace(name.Get()), URL: strings.TrimSpace(url.Get())})
		}
	}
	return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{
		core.Text{Content: tr.GitRemoteName()},
		ui.Input{TestID: "git-remotes.name", Label: tr.GitRemoteName(), AutoFocus: true, Value: name.Get, OnChange: name.Set, Disabled: d.disabled},
		core.Text{Content: tr.GitRemoteURL()},
		ui.Input{TestID: "git-remotes.url", Label: tr.GitRemoteURL(), Value: url.Get, OnChange: url.Set, Disabled: d.disabled,
			NoAutoCorrect: true, OnSubmit: func(string) { save() }},
		core.Text{ContentFunc: validation.Get, Style: core.Style{Color: core.ColorDanger}},
		gitDialogButtons(
			ui.Button{TestID: "git-remotes.cancel", Text: tr.Cancel(), Variant: ui.ButtonOutline, Disabled: d.tree.git.busy.Get, OnPress: close},
			ui.Button{TestID: "git-remotes.save", Text: tr.Ok(), Variant: ui.ButtonPrimary, Disabled: disabled, OnPress: save},
		),
	}}
}

func (w *workbench) editGitRemote(d *gitRemoteDialog, before, after workspace.GitRemote) {
	if w.remoteDialog != d || w.project.Get() != d.tree || d.disabled() {
		return
	}
	repo := d.currentRepo()
	w.gitMutation(d.tree, func(ctx context.Context) error { return repo.EditGitRemote(ctx, before, after) },
		func(err error) {
			if err == nil {
				d.edit.Set(nil)
				d.invalidateReview()
			}
		})
}

func gitDialogButtons(buttons ...core.Node) core.Node {
	return core.View{Style: row.Merge(core.Style{JustifyContent: core.JustifyEnd, Gap: 8, Wrap: core.Wrap}), Children: buttons}
}

func gitRemoteChoice(state *workspace.GitRemoteState, choice string) workspace.GitRemote {
	if state == nil {
		return workspace.GitRemote{}
	}
	for _, name := range []string{choice, state.Upstream.Name, "origin"} {
		if i := slices.IndexFunc(state.Remotes, func(r workspace.GitRemote) bool { return r.Name == name }); i >= 0 {
			return state.Remotes[i]
		}
	}
	if len(state.Remotes) != 0 {
		return state.Remotes[0]
	}
	return workspace.GitRemote{}
}

func (w *workbench) gitPullForm(cx *core.Scope, d *gitRemoteDialog, close func()) core.Node {
	tr := locales.For(cx)
	remote, branch := core.NewSignal(cx, ""), core.NewSignal(cx, "")
	flags := core.NewSignal(cx, workspace.GitPullFlags(0))
	setUpstream := core.NewSignal(cx, false)
	setUpstreamTouched := core.NewSignal(cx, false)
	cx.Effect(func() {
		state := d.state.Get()
		if state == nil || setUpstreamTouched.Get() {
			return
		}
		setUpstream.Set(state.Head.Branch != "" && state.Upstream.Name == "")
	})
	selected := func() workspace.GitRemote { return gitRemoteChoice(d.state.Get(), remote.Get()) }
	names := func() []string {
		if state := d.state.Get(); state != nil {
			return state.Branches(selected().Name)
		}
		return nil
	}
	chosen := func() string {
		state := d.state.Get()
		if state == nil {
			return ""
		}
		options := names()
		for _, name := range []string{branch.Get(), state.Branch, state.Head.Branch} {
			if slices.Contains(options, name) {
				return name
			}
		}
		return ""
	}
	runWith := func(nextFlags workspace.GitPullFlags) {
		state, target, source := d.state.Get(), selected(), chosen()
		if d.disabled() || d.isSaving || state == nil || target.Name == "" || source == "" {
			return
		}
		opts := workspace.GitPullOptions{
			Flags:       nextFlags,
			SetUpstream: setUpstream.Get() && state.Head.Branch != "",
		}
		w.pullGitRemote(d, d.currentRepo(), *state, target, source, opts)
	}
	run := func() { runWith(flags.Get()) }
	remotePicker := gitRemotePicker(tr, d, "git-pull.remote", func() string { return selected().Name },
		func(value string) { remote.Set(value); branch.Set(""); d.rejection.Set(nil) })
	branchPicker := ui.Select[string]{TestID: "git-pull.branch", Label: tr.GitPullBranch(), Placeholder: tr.GitPullBranch(),
		Style: core.Style{Width: core.Pt(225)}, Searchable: true, Disabled: func() bool { return d.disabled() || selected().Name == "" },
		OptionsFunc: func() []ui.Option[string] {
			var options []ui.Option[string]
			for _, name := range names() {
				options = append(options, ui.Option[string]{Value: name, Label: name})
			}
			return options
		}, Value: chosen, OnChange: func(value string) { branch.Set(value); d.rejection.Set(nil) }}
	fetch := mergeButton(cx, "git-pull.fetch", tr.GitFetchBranches(), icons.Refresh, func() {
		selection := selected()
		w.fetchGitRemotes(d.tree, d.currentRepo(), &selection)
	}, func() bool { return d.disabled() || selected().Name == "" })
	options := popupButton(mergeButton(cx, "git-pull.options", tr.GitPullOptions(), icons.More, nil, d.disabled),
		func() []desktop.MenuItem {
			var menu []desktop.MenuItem
			active := flags.Get()
			for _, item := range []struct {
				mask workspace.GitPullFlags
				name string
			}{
				{workspace.GitPullRebase, "--rebase"}, {workspace.GitPullNoFF, "--no-ff"},
				{workspace.GitPullFFOnly, "--ff-only"}, {workspace.GitPullSquash, "--squash"},
				{workspace.GitPullNoCommit, "--no-commit"}, {workspace.GitPullNoVerify, "--no-verify"},
			} {
				next := active ^ item.mask
				menu = append(menu, desktop.MenuItem{Label: item.name, Checkable: true, Checked: active&item.mask != 0,
					Disabled: !next.Valid(), OnSelect: func() { flags.Set(next) }})
			}
			return menu
		})
	rejectionRecovery := core.Dynamic(func(cx *core.Scope) core.Node {
		rej := d.rejection.Get()
		if rej == nil || rej.Operation != "pull" {
			return nil
		}
		var actions []core.Node
		switch rej.Kind {
		case workspace.GitRejectDiverged, workspace.GitRejectNonFastForward:
			actions = append(actions,
				ui.Button{TestID: "git-pull.recover-merge", Text: tr.GitRecoverPullMerge(), Variant: ui.ButtonOutline,
					Disabled: d.disabled, OnPress: func() {
						next := flags.Get() &^ (workspace.GitPullFFOnly | workspace.GitPullRebase)
						flags.Set(next)
						runWith(next)
					}},
				ui.Button{TestID: "git-pull.recover-rebase", Text: tr.GitRecoverPullRebase(), Variant: ui.ButtonOutline,
					Disabled: d.disabled, OnPress: func() {
						next := (flags.Get() &^ (workspace.GitPullFFOnly | workspace.GitPullNoFF | workspace.GitPullSquash | workspace.GitPullNoCommit)) | workspace.GitPullRebase
						flags.Set(next)
						runWith(next)
					}},
			)
		case workspace.GitRejectMissingRef:
			actions = append(actions, ui.Button{TestID: "git-pull.recover-fetch", Text: tr.GitRecoverFetchReview(), Variant: ui.ButtonOutline,
				Disabled: func() bool { return d.disabled() || selected().Name == "" }, OnPress: func() {
					selection := selected()
					w.fetchGitRemotes(d.tree, d.currentRepo(), &selection)
				}})
		}
		if len(actions) == 0 {
			return nil
		}
		return core.View{TestID: "git-pull.rejection", Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: actions}
	})
	return core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
		core.Show{When: func() bool { return d.state.Get() != nil && selected().Name == "" }, Then: func(*core.Scope) core.Node {
			return core.Text{Content: tr.GitPullNoRemotes(), Style: core.Style{Color: core.ColorTextMuted}}
		}, Else: func(*core.Scope) core.Node {
			return core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: []core.Node{
				core.Text{Content: "git pull", Style: core.Style{FontFamily: codeFont}}, remotePicker, branchPicker, fetch,
			}}
		}},
		rejectionRecovery,
		core.Text{Content: tr.GitPullStashNotice(), Style: core.Style{FontSize: labelSize, Color: core.ColorTextMuted}},
		core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: []core.Node{
			options,
			ui.Checkbox{
				TestID:  "git-pull.set-upstream",
				Text:    tr.GitPullSetUpstream(),
				Checked: setUpstream.Get,
				OnChange: func(checked bool) {
					setUpstreamTouched.Set(true)
					setUpstream.Set(checked)
				},
				Disabled: func() bool {
					state := d.state.Get()
					return d.disabled() || state == nil || state.Head.Branch == ""
				},
			},
			core.View{Style: fill},
			ui.Button{TestID: "git-pull.run", Text: tr.GitPullButton(), Variant: ui.ButtonPrimary,
				Disabled: func() bool { return d.disabled() || chosen() == "" }, OnPress: run},
			ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, Disabled: d.tree.git.busy.Get, OnPress: close},
		}},
	}}
}

func gitRemotePicker(tr locales.Messages, d *gitRemoteDialog, id string, value func() string, change func(string)) core.Node {
	return ui.Select[string]{TestID: id, Label: tr.GitRemote(), Placeholder: tr.GitRemote(),
		Style: core.Style{Width: core.Pt(150)}, Searchable: true, Disabled: d.disabled,
		OptionsFunc: func() []ui.Option[string] {
			var options []ui.Option[string]
			if state := d.state.Get(); state != nil {
				for _, item := range state.Remotes {
					options = append(options, ui.Option[string]{Value: item.Name, Label: item.Name})
				}
			}
			return options
		}, Value: value, OnChange: change}
}

func (w *workbench) pullGitRemote(d *gitRemoteDialog, repo *workspace.Folder, state workspace.GitRemoteState, remote workspace.GitRemote, branch string, opts workspace.GitPullOptions) {
	tree := d.tree
	if repo == nil {
		repo = tree.root
	}
	d.isSaving = true
	w.saveBeforeClose(w.allTabs(), func(clean bool) {
		d.isSaving = false
		if !clean || w.project.Get() != tree || w.remoteDialog != d || w.openDialog.Get() != gitRemoteDialogID || d.disabled() {
			return
		}
		tr := locales.For(w.cx)
		d.rejection.Set(nil)
		d.savedStash.Set(nil)
		w.gitCancellableMutation(tree, tr.GitPullRunning(remote.Name+"/"+branch), func(ctx context.Context) error {
			return repo.GitPullWithOptions(ctx, state, remote, branch, opts)
		}, func(err error) {
			var conflict *workspace.GitOperationConflictError
			var saved *workspace.GitUpdateStashError
			var rejection *workspace.GitRemoteRejectionError
			w.syncProject(tree)
			switch {
			case err == nil:
				w.openDialog.Set("")
				w.notify(tree, icons.Info, tr.GitPulled(remote.Name+"/"+branch, state.Head.Branch), "")
			case errors.Is(err, context.Canceled):
				tree.git.errorMessage.Set("")
				w.notify(tree, icons.Info, tr.GitSyncCancelled(tr.GitPullButton()), "")
			case errors.As(err, &saved):
				w.notify(tree, icons.Warning, tr.GitCheckoutStashSaved(saved.Stash), w.gitError(saved.Cause))
				if saved.Conflicts {
					tree.git.errorMessage.Set("")
					w.openDialog.Set("")
					stash := saved.Stash
					if errors.As(saved.Cause, &conflict) {
						stash = ""
					}
					w.showGitConflictsFor(tree, repo, stash)
				} else {
					d.savedStash.Set(saved)
				}
			case errors.As(err, &conflict):
				tree.git.errorMessage.Set("")
				w.openDialog.Set("")
				w.showGitConflictsFor(tree, repo, "")
			case errors.As(err, &rejection):
				d.rejection.Set(rejection)
			}
		})
	})
}
