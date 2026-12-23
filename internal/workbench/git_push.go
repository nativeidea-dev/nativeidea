package workbench

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/diff"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) pushAfterCommit(tree *projectTree, revision string) {
	tr := locales.For(w.cx)
	prefs := w.gitProjectSettings(tree.root.Path)
	show := readGitPreference(prefs, gitShowPushDialogField, true)
	onlyProtected := readGitPreference(prefs, gitPushOnlyProtectedField, false)
	if revision == "" || show && !onlyProtected {
		w.runAction(gitPushID)
		return
	}
	var destination string
	w.gitCancellableMutation(tree, tr.GitPushButton(), func(ctx context.Context) error {
		state, err := tree.root.GitRemoteState(ctx)
		if err != nil {
			return err
		}
		if state.Tip != revision || state.Upstream.Name == "" || !workspace.ValidGitBranchName(state.Branch) ||
			show && prefs.toolSettings().ProtectsBranch(state.Branch) {
			return nil
		}
		for _, ref := range state.References {
			if ref.Kind == workspace.GitLocalBranch && ref.Current && ref.Tip == revision {
				review, err := tree.root.GitReviewPush(ctx, state.Upstream, ref, state.Branch)
				if err != nil {
					return err
				}
				destination = review.Remote.Name + "/" + review.Target
				return tree.root.GitPush(ctx, review, workspace.GitPushOptions{})
			}
		}
		return nil
	}, func(err error) {
		switch {
		case errors.Is(err, context.Canceled):
			w.notify(tree, icons.Info, tr.GitSyncCancelled(tr.GitPushButton()), "")
		case err != nil:
			w.notify(tree, icons.Error, tr.GitPushFailedTitle(), w.gitError(err))
			w.runAction(gitPushID)
		case destination == "":
			w.runAction(gitPushID)
		default:
			w.notify(tree, icons.Info, tr.GitPushed(destination), "")
		}
	})
}

func (w *workbench) gitPushForm(cx *core.Scope, d *gitRemoteDialog, close func()) core.Node {
	tr := locales.For(cx)
	remoteName := core.NewSignal(cx, "")
	targetEdit := core.NewSignal(cx, (*string)(nil))
	upstream, upstreamTouched := core.NewSignal(cx, false), core.NewSignal(cx, false)
	tags, force := core.NewSignal(cx, false), core.NewSignal(cx, false)
	tagsMode := core.NewSignal(cx, workspace.GitPushTagsAll)
	hasPrePushHook := core.NewSignal(cx, false)
	runHooks := core.NewSignal(cx, true)
	detail := core.NewSignal(cx, "")
	review := core.NewSignalFunc(cx, (*workspace.GitPushReview)(nil), gitPushReviewsEqual)
	reviewLoading := core.NewSignal(cx, false)
	source := core.NewMemo(cx, func() workspace.GitRef {
		if state := d.state.Get(); state != nil {
			name := d.source.Name
			if name == "" {
				name = state.Head.Branch
			}
			if i := slices.IndexFunc(state.References, func(ref workspace.GitRef) bool {
				return ref.Kind == workspace.GitLocalBranch && ref.Name == name
			}); i >= 0 {
				return state.References[i]
			}
		}
		return workspace.GitRef{}
	})
	remote := core.NewMemo(cx, func() workspace.GitRemote { return gitRemoteChoice(d.state.Get(), remoteName.Get()) })
	target := core.NewMemo(cx, func() string {
		if edit := targetEdit.Get(); edit != nil {
			return *edit
		}
		if state := d.state.Get(); state != nil && state.Head.Branch == source.Get().Name && state.Upstream == remote.Get() {
			return state.Branch
		}
		return source.Get().Name
	})
	choice := func(name string) { targetEdit.Set(&name); force.Set(false); d.rejection.Set(nil) }
	cx.Effect(func() {
		r, t := remote.Get().Name, strings.TrimSpace(target.Get())
		if r != "" && t != "" {
			d.pushTitle.Set(tr.GitPushCommitsTo(r + "/" + t))
		} else {
			d.pushTitle.Set("")
		}
	})
	cx.Effect(func() {
		repo := d.currentRepo()
		if repo == nil {
			hasPrePushHook.Set(false)
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			found := repo.GitHasHook(ctx, "pre-push")
			cx.Post(func() {
				if ctx.Err() == nil && w.project.Get() == d.tree && w.remoteDialog == d && d.currentRepo() == repo {
					hasPrePushHook.Set(found)
				}
			})
		}()
	})
	lastEpoch := core.Untracked(cx, d.reviewEpoch.Get)
	cx.Effect(func() {
		r, src, t := remote.Get(), source.Get(), strings.TrimSpace(target.Get())
		state := d.state.Get()
		repo := d.currentRepo()
		stale := d.stateStale()
		epoch := d.reviewEpoch.Get()
		if epoch != lastEpoch {
			lastEpoch = epoch
			review.Set(nil)
		}
		if state == nil || d.disabled() || stale {
			reviewLoading.Set(false)
			return
		}
		detail.Set("")
		switch {
		case src.Name == "":
			review.Set(nil)
			reviewLoading.Set(false)
			detail.Set(tr.GitPushNeedsBranch())
		case r.Name == "":
			review.Set(nil)
			reviewLoading.Set(false)
			detail.Set(tr.GitPullNoRemotes())
		case !workspace.ValidGitBranchName(t):
			review.Set(nil)
			reviewLoading.Set(false)
			detail.Set(tr.GitPushInvalidTarget())
		default:
			if cur := review.GetUntracked(); cur == nil || cur.Remote != r || cur.Source != src || cur.Target != t {
				review.Set(nil)
			}
			reviewLoading.Set(true)
			ctx, cancel := context.WithCancel(cx.Context())
			cx.Cleanup(cancel)
			go func() {
				timer := time.NewTimer(130 * time.Millisecond)
				defer timer.Stop()
				select {
				case <-ctx.Done():
					return
				case <-timer.C:
				}
				data, err := repo.GitReviewPushCommit(ctx, r, src, d.sourceCommit, t)
				cx.Post(func() {
					if ctx.Err() != nil || w.project.Get() != d.tree || w.remoteDialog != d || d.currentRepo() != repo {
						return
					}
					if err != nil {
						cx.Batch(func() {
							review.Set(nil)
							reviewLoading.Set(false)
							detail.Set(w.gitError(err))
						})
						return
					}
					cx.Batch(func() {
						review.Set(&data)
						reviewLoading.Set(false)
						if !upstreamTouched.Get() {
							upstream.Set(data.UpstreamRemote == "")
						}
					})
				})
			}()
		}
	})
	canForce := func() bool {
		data := review.Get()
		return data != nil && data.ForceAllowed
	}
	canRun := func() bool {
		return !d.disabled() && !d.stateStale() && !reviewLoading.Get() && review.Get() != nil
	}
	run := func() {
		data := review.Get()
		if !canRun() || data == nil || data.Target != strings.TrimSpace(target.Get()) || data.Remote != remote.Get() ||
			data.Source != source.Get() {
			return
		}
		repo := d.currentRepo()
		var selectedTagsMode workspace.GitPushTagsMode
		if tags.Get() {
			selectedTagsMode = tagsMode.Get()
		}
		options := workspace.GitPushOptions{
			ForceWithLease: force.Get() && canForce(),
			SetUpstream:    upstream.Get(),
			IncludeTags:    tags.Get(),
			TagsMode:       selectedTagsMode,
			NoVerify:       hasPrePushHook.Get() && !runHooks.Get(),
		}
		push := func() {
			if !canRun() || w.project.Get() != d.tree || w.remoteDialog != d || review.Get() != data {
				return
			}
			d.rejection.Set(nil)
			d.savedStash.Set(nil)
			w.gitCancellableMutation(d.tree, tr.GitPushRunning(data.Remote.Name+"/"+data.Target), func(ctx context.Context) error {
				return repo.GitPush(ctx, *data, options)
			}, func(err error) {
				var rejection *workspace.GitRemoteRejectionError
				switch {
				case err == nil:
					w.openDialog.Set("")
					w.notify(d.tree, icons.Info, tr.GitPushed(data.Remote.Name+"/"+data.Target), "")
				case errors.Is(err, context.Canceled):
					d.tree.git.errorMessage.Set("")
					w.notify(d.tree, icons.Info, tr.GitSyncCancelled(tr.GitPushButton()), "")
				case errors.As(err, &rejection):
					d.rejection.Set(rejection)
					w.notify(d.tree, icons.Error, tr.GitPushRejectedTitle(), w.gitError(err))
				default:
					w.notify(d.tree, icons.Error, tr.GitPushFailedTitle(), w.gitError(err))
				}
			})
		}
		if options.ForceWithLease {
			w.confirmGitMerge(tr.GitForcePush(), tr.GitForcePushPrompt(data.Remote.Name+"/"+data.Target), tr.GitForcePush(), true, push)
		} else {
			push()
		}
	}
	rejectionRecovery := core.Dynamic(func(cx *core.Scope) core.Node {
		rej := d.rejection.Get()
		if rej == nil || rej.Operation != "push" {
			return nil
		}
		r := remote.Get()
		t := strings.TrimSpace(target.Get())
		var actions []core.Node
		switch rej.Kind {
		case workspace.GitRejectNonFastForward:
			canPull := r.Name != "" && workspace.ValidGitBranchName(t)
			actions = append(actions,
				ui.Button{TestID: "git-push.recover-merge", Text: tr.GitRecoverPullMerge(), Variant: ui.ButtonOutline,
					Disabled: func() bool { return d.disabled() || !canPull },
					OnPress:  func() { w.recoverRejectedPushPull(d, r, t, false) }},
				ui.Button{TestID: "git-push.recover-rebase", Text: tr.GitRecoverPullRebase(), Variant: ui.ButtonOutline,
					Disabled: func() bool { return d.disabled() || !canPull },
					OnPress:  func() { w.recoverRejectedPushPull(d, r, t, true) }},
				ui.Button{TestID: "git-push.recover-fetch", Text: tr.GitRecoverFetchReview(), Variant: ui.ButtonOutline,
					Disabled: func() bool { return d.disabled() || r.Name == "" },
					OnPress: func() {
						selection := r
						w.fetchGitRemotes(d.tree, d.currentRepo(), &selection)
					}},
			)
		case workspace.GitRejectStaleLease:
			actions = append(actions, ui.Button{TestID: "git-push.recover-fetch", Text: tr.GitRecoverFetchReview(), Variant: ui.ButtonOutline,
				Disabled: func() bool { return d.disabled() || r.Name == "" },
				OnPress: func() {
					selection := r
					w.fetchGitRemotes(d.tree, d.currentRepo(), &selection)
				}})
		}
		if len(actions) == 0 {
			return nil
		}
		return core.View{TestID: "git-push.rejection", Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: actions}
	})
	return core.View{Style: core.Style{Gap: 10}, Children: []core.Node{
		core.View{TestID: "git-push.target-bar", Style: row.Merge(core.Style{Gap: 6, Wrap: core.Wrap}), Children: []core.Node{
			core.Text{
				TestID: "git-push.source",
				ContentFunc: func() string {
					src := source.Get().Name
					if src == "" {
						return ""
					}
					if data := review.Get(); data != nil && data.UpstreamRemote == "" && upstream.Get() {
						if data.RemoteTip == "" {
							return tr.GitPushNoUpstreamTrack(src)
						}
						return tr.GitPushNoUpstreamTrackExisting(src)
					}
					return src + " →"
				},
				Style:     core.Style{FontSize: bodySize},
				StyleFunc: ui.Colored(role(cx, "secondary")),
			},
			core.View{Style: row.Merge(core.Style{Gap: 4}), Children: []core.Node{
				w.gitPushRemotePicker(cx, d, func() string { return remote.Get().Name }, func(name string) {
					remoteName.Set(name)
					targetEdit.Set(nil)
					force.Set(false)
					d.rejection.Set(nil)
				}),
				core.Show{When: func() bool { return remote.Get().Name != "" }, Then: func(cx *core.Scope) core.Node {
					return core.View{Style: row.Merge(core.Style{Gap: 4}), Children: []core.Node{
						core.Text{Content: "/", StyleFunc: ui.Colored(role(cx, "faint"))},
						w.pushTargetField(cx, d, target.Get, choice, func() []string {
							if state := d.state.Get(); state != nil {
								return state.Branches(remote.Get().Name)
							}
							return nil
						}),
					}}
				}},
				core.Show{When: func() bool {
					data := review.Get()
					return data != nil && data.RemoteTip == ""
				}, Then: func(cx *core.Scope) core.Node {
					return core.Text{
						TestID:    "git-push.new-branch-badge",
						Content:   tr.GitPushNewBranch(),
						Style:     core.Style{FontSize: labelSize, Padding: core.Edges{Left: 2}},
						StyleFunc: ui.Colored(role(cx, "subtle")),
					}
				}},
			}},
		}},
		rejectionRecovery,
		notice(cx, "git-push.review-error", detail),
		w.gitPushReviewView(cx, d, review),
		core.View{TestID: "git-push.footer", Style: row.Merge(core.Style{Gap: 10, Wrap: core.Wrap, Padding: core.Edges{Top: 2}}), Children: []core.Node{
			ui.Checkbox{TestID: "git-push.force", Text: tr.GitPushForceWithLease(), Checked: force.Get, OnChange: force.Set,
				Disabled: func() bool { return !canRun() || !canForce() }},
			core.Show{When: hasPrePushHook.Get, Then: func(*core.Scope) core.Node {
				return ui.Checkbox{TestID: "git-push.run-hooks", Text: tr.GitCommitRunHooks(), Checked: runHooks.Get, OnChange: runHooks.Set, Disabled: d.disabled}
			}},
			ui.Checkbox{TestID: "git-push.upstream", Text: tr.GitPushSetUpstream(), Checked: upstream.Get,
				OnChange: func(checked bool) { upstreamTouched.Set(true); upstream.Set(checked) }, Disabled: d.disabled},
			core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
				ui.Checkbox{TestID: "git-push.tags", Text: tr.GitPushTags(), Checked: tags.Get, OnChange: tags.Set, Disabled: d.disabled},
				ui.Select[workspace.GitPushTagsMode]{
					TestID:   "git-push.tags-mode",
					Label:    tr.GitPushTagsModeLabel(),
					Style:    core.Style{Width: core.Pt(114), Height: core.Pt(26), FontSize: labelSize, Padding: core.Symmetric(0, 8)},
					Disabled: func() bool { return d.disabled() || !tags.Get() },
					Value:    tagsMode.Get,
					OnChange: tagsMode.Set,
					Options: []ui.Option[workspace.GitPushTagsMode]{
						{Value: workspace.GitPushTagsAll, Label: tr.GitPushTagsAll()},
						{Value: workspace.GitPushTagsCurrentBranch, Label: tr.GitPushTagsCurrentBranch()},
					},
				},
			}},
			core.View{Style: fill},
			core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
				ui.Button{TestID: "git-push.run", TextFunc: func() string {
					if force.Get() && canForce() {
						return tr.GitForcePush()
					}
					return tr.GitPushButton()
				}, Variant: ui.ButtonPrimary, Size: ui.SizeSmall, Style: core.Style{MinWidth: core.Pt(64)},
					Disabled: func() bool { return !canRun() }, OnPress: run},
				ui.Button{TestID: "git-push.cancel", Text: tr.Cancel(), Variant: ui.ButtonOutline, Size: ui.SizeSmall,
					Style: core.Style{MinWidth: core.Pt(64)}, Disabled: d.tree.git.busy.Get, OnPress: close},
			}},
		}},
	}}
}

func (w *workbench) gitPushRemotePicker(cx *core.Scope, d *gitRemoteDialog, value func() string, change func(string)) core.Node {
	tr := locales.For(cx)
	const defineRemoteValue = "__define_remote__"
	open := core.NewSignal(cx, false)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		state := d.state.Get()
		if state == nil {
			return nil
		}
		remotes := state.Remotes
		if len(remotes) == 0 {
			return commitLink(cx, "git-push.remote", tr.GitDefineRemote, tr.GitDefineRemote, func() {
				d.edit.Set(&workspace.GitRemote{})
			})
		}
		items := func() []base.SelectItem {
			out := make([]base.SelectItem, 0, len(remotes)+1)
			for _, item := range remotes {
				out = append(out, base.SelectItem{Value: item.Name, Title: item.Name})
			}
			out = append(out, base.SelectItem{Value: defineRemoteValue, Title: tr.GitDefineRemote() + "…"})
			return out
		}
		return base.Select{
			TestID:       "git-push.remote",
			Label:        tr.GitRemote(),
			Items:        items,
			Disabled:     d.disabled,
			Open:         open.Get,
			OnOpenChange: func(v bool, _ base.Reason) { open.Set(v) },
			Value: func() *string {
				v := value()
				if v == "" {
					return nil
				}
				return &v
			},
			OnChange: func(v *string) {
				if v == nil {
					return
				}
				if *v == defineRemoteValue {
					d.edit.Set(&workspace.GitRemote{})
					return
				}
				change(*v)
			},
			Offset: 4, Margin: 8,
			Style: core.Style{Group: "button", CornerRadius: 4},
			StyleFunc: func() core.Style {
				return core.Style{FocusVisible: ui.FocusRing(cx, 2)}
			},
			Trigger: core.View{
				Style: row.Merge(core.Style{Height: core.Pt(24), Padding: core.Edges{Left: 6, Right: 4}, Gap: 3, CornerRadius: 4}),
				StyleFunc: func() core.Style {
					p := cx.Palette()
					s := core.Style{
						Color: role(cx, "secondary")(),
						Hover: &core.Style{Background: p.SurfaceHover, Color: role(cx, "strong")()},
					}
					if open.Get() {
						s.Background = p.SurfaceHover
						s.Color = role(cx, "strong")()
					}
					return s
				},
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string {
							if v := value(); v != "" {
								return v
							}
							return tr.GitRemote()
						},
						MaxLines: 1,
						Style:    core.Style{FontSize: bodySize},
					},
					icons.View(icons.ChevronDown, 13, role(cx, "subtle")),
				},
			},
			PopupStyle: core.Style{MinWidth: core.Pt(160), Padding: core.Symmetric(4, 0)},
			PopupStyleFunc: func() core.Style {
				return welcomeMenuSurface(cx)
			},
			ListStyle: core.Style{MaxHeight: core.Pt(240)},
			ItemStyle: row.Merge(core.Style{Padding: core.Symmetric(4, 10), Margin: core.Symmetric(0, 4), CornerRadius: 4}),
			ItemStyleFunc: func() core.Style {
				p := cx.Palette()
				return core.Style{Hover: &core.Style{Background: p.SurfaceHover}, AriaSelected: &core.Style{Background: p.Selection}}
			},
			RenderItem: func(e base.SelectEntry) core.Node {
				if e.Value == defineRemoteValue {
					return core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
						icons.View(icons.Plus, 13, role(cx, "subtle")),
						core.Text{Content: e.Title, MaxLines: 1, Style: core.Style{FontSize: bodySize}},
					}}
				}
				return core.Text{Content: e.Title, MaxLines: 1, Style: core.Style{FontSize: bodySize}}
			},
		}
	})
}

func (w *workbench) recoverRejectedPushPull(d *gitRemoteDialog, remote workspace.GitRemote, branch string, rebase bool) {
	tree := d.tree
	state := d.state.Get()
	if state == nil || d.disabled() || d.isSaving {
		return
	}
	repo := d.currentRepo()
	d.isSaving = true
	w.saveBeforeClose(w.allTabs(), func(clean bool) {
		d.isSaving = false
		if !clean || w.project.Get() != tree || w.remoteDialog != d || w.openDialog.Get() != gitRemoteDialogID || d.disabled() {
			return
		}
		tr := locales.For(w.cx)
		var flags workspace.GitPullFlags
		if rebase {
			flags = workspace.GitPullRebase
		}
		d.rejection.Set(nil)
		d.savedStash.Set(nil)
		d.invalidateReview()
		w.gitCancellableMutation(tree, tr.GitPullRunning(remote.Name+"/"+branch), func(ctx context.Context) error {
			return repo.GitPullWithOptions(ctx, *state, remote, branch, workspace.GitPullOptions{Flags: flags})
		}, func(err error) {
			var conflict *workspace.GitOperationConflictError
			var saved *workspace.GitUpdateStashError
			w.syncProject(tree)
			switch {
			case err == nil:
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
			}
		})
	})
}

func (w *workbench) pushTargetField(cx *core.Scope, d *gitRemoteDialog, target func() string, change func(string), branches func() []string) core.Node {
	tr := locales.For(cx)
	open := core.NewSignal(cx, false)
	matches := func() []string {
		query := strings.ToLower(strings.TrimSpace(target()))
		var results []string
		for _, branch := range branches() {
			if strings.Contains(strings.ToLower(branch), query) {
				results = append(results, branch)
			}
		}
		return results
	}
	pick := func(value string) {
		change(value)
		open.Set(false)
	}
	return core.View{Style: core.Style{Width: core.Pt(230), FlexShrink: core.Shrink(1)}, Children: []core.Node{
		ui.Input{TestID: "git-push.target", Label: tr.GitPushTarget(), Value: target, Disabled: d.disabled, NoAutoCorrect: true,
			Style:    core.Style{Height: core.Pt(26), FontFamily: codeFont, FontSize: labelSize, Padding: core.Symmetric(0, 8)},
			OnChange: func(text string) { change(text); open.Set(true) }, OnSubmit: func(_ string) {
				if items := matches(); open.Get() && len(items) == 1 {
					pick(items[0])
				}
			}},
		core.Show{When: open.Get, Then: func(cx *core.Scope) core.Node {
			return base.List{TestID: "git-push.targets", Label: tr.GitPushTargets(), Selection: base.NewSelection(cx, false),
				StyleFunc: func() core.Style {
					return core.Style{Height: core.Pt(w.metrics().row * core.Points(max(1, min(len(matches()), 4))))}
				},
				EstimatedSize: w.metrics().row, Count: func() int { return len(matches()) },
				Key: func(i int) any { return matches()[i] }, RowLabel: func(i int) string { return matches()[i] },
				OnActivate: func(i int) { pick(matches()[i]) }, Empty: core.Text{Content: tr.GitPushNoMatches()},
				Row: func(cx *core.Scope, r core.ListRow) core.Node {
					return base.Button{Style: row.Merge(core.Style{Padding: core.Symmetric(0, 6), CornerRadius: 3}),
						StyleFunc: func() core.Style { return hoverStyle(cx) },
						OnPress:   func(core.PressEvent) { pick(matches()[r.Index()]) },
						Children:  []core.Node{core.Text{ContentFunc: func() string { return matches()[r.Index()] }, MaxLines: 1}}}
				},
			}
		}},
	}}
}

func (w *workbench) gitPushReviewView(cx *core.Scope, d *gitRemoteDialog, review *core.Signal[*workspace.GitPushReview]) core.Node {
	tr := locales.For(cx)
	selectedCommit := core.NewSignal(cx, "")
	groupByDir := core.NewSignal(cx, false)
	files := core.NewSignalFunc(cx, []workspace.GitChange(nil), slices.Equal)
	filesLoading := core.NewSignal(cx, false)
	filesErr := core.NewSignal(cx, "")
	commitMessage := core.NewSignal(cx, "")
	selectedFile := core.NewSignal(cx, (*workspace.GitChange)(nil))
	diffPatch := core.NewSignal(cx, "")
	diffLoading := core.NewSignal(cx, false)
	diffErr := core.NewSignal(cx, "")

	activeCommits := core.NewMemoFunc(cx, func() []workspace.GitCommit {
		data := review.Get()
		if data == nil || len(data.Commits) == 0 {
			return nil
		}
		if hash := selectedCommit.Get(); hash != "" {
			for _, c := range data.Commits {
				if c.Hash == hash {
					return []workspace.GitCommit{c}
				}
			}
		}
		return data.Commits
	}, func(a, b []workspace.GitCommit) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i].Hash != b[i].Hash {
				return false
			}
		}
		return true
	})

	cx.Effect(func() {
		data := review.Get()
		if data == nil {
			cx.Batch(func() {
				selectedCommit.Set("")
				files.Set(nil)
				filesLoading.Set(false)
				filesErr.Set("")
				commitMessage.Set("")
				selectedFile.Set(nil)
				diffPatch.Set("")
			})
			return
		}
		hash := selectedCommit.Get()
		if hash != "" && !slices.ContainsFunc(data.Commits, func(c workspace.GitCommit) bool { return c.Hash == hash }) {
			selectedCommit.Set("")
		}
	})

	cx.Effect(func() {
		commits := activeCommits.Get()
		repo := d.currentRepo()
		if repo == nil || len(commits) == 0 {
			cx.Batch(func() {
				files.Set(nil)
				filesLoading.Set(false)
				filesErr.Set("")
				commitMessage.Set("")
				selectedFile.Set(nil)
				diffPatch.Set("")
			})
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		filesLoading.Set(true)
		filesErr.Set("")
		selectedFile.Set(nil)
		diffPatch.Set("")
		go func() {
			var changes []workspace.GitChange
			var msg string
			var err error
			if len(commits) == 1 {
				details, derr := repo.GitCommitDetails(ctx, commits[0].Hash)
				changes, msg, err = details.Changes, details.Message, derr
			} else {
				changes, err = repo.GitCommitsChanges(ctx, commits)
			}
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != d.tree || w.remoteDialog != d {
					return
				}
				cx.Batch(func() {
					filesLoading.Set(false)
					if err != nil {
						filesErr.Set(w.gitError(err))
						files.Set(nil)
						commitMessage.Set("")
						return
					}
					files.Set(changes)
					commitMessage.Set(msg)
				})
			})
		}()
	})

	cx.Effect(func() {
		file := selectedFile.Get()
		commits := activeCommits.Get()
		repo := d.currentRepo()
		if file == nil || repo == nil || len(commits) == 0 {
			diffPatch.Set("")
			diffLoading.Set(false)
			diffErr.Set("")
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		diffLoading.Set(true)
		diffErr.Set("")
		change := *file
		go func() {
			patch, err := repo.GitCommitsPatch(ctx, commits, change)
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != d.tree || w.remoteDialog != d {
					return
				}
				cx.Batch(func() {
					diffLoading.Set(false)
					if err != nil {
						diffErr.Set(w.gitError(err))
						diffPatch.Set("")
						return
					}
					diffPatch.Set(patch)
				})
			})
		}()
	})

	return core.View{
		StyleFunc: func() core.Style {
			h := core.Points(340)
			if selectedFile.Get() != nil {
				h = 440
			}
			return core.Style{
				Height: core.Pt(min(h, max(240, cx.Env().Window().Height-220))),
			}
		},
		Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				data := review.Get()
				if data == nil {
					return core.View{Style: fill.Merge(center), Children: []core.Node{
						ui.Spinner{Size: 16, Label: tr.Loading()},
					}}
				}
				emptyMsg := tr.GitPushNoCommits()
				if data.UpstreamRemote != "" {
					emptyMsg = tr.GitPushEverythingUpToDate()
				}
				commitsHeight := core.NewSignal(cx, core.Points(0))
				commitsEmpty := core.View{
					Style: center.Merge(core.Style{Width: core.Pct(100), Padding: core.All(12)}),
					StyleFunc: func() core.Style {
						if h := commitsHeight.Get(); h > 0 {
							return core.Style{MinHeight: core.Pt(max(48, h-8))}
						}
						return core.Style{MinHeight: core.Pt(120)}
					},
					Children: []core.Node{
						core.Text{
							Content:   emptyMsg,
							Style:     core.Style{FontSize: bodySize, TextAlign: core.TextAlignCenter},
							StyleFunc: ui.Colored(role(cx, "faint")),
						},
					},
				}
				if len(data.Commits) == 0 {
					return core.View{
						TestID:   "git-push.commits",
						Role:     core.RoleRegion,
						Label:    tr.GitCommits(),
						Style:    fill.Merge(core.Style{BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden}),
						OnLayout: func(b core.Bounds) { commitsHeight.Set(b.Size.Height) },
						StyleFunc: func() core.Style {
							return core.Style{BorderColor: role(cx, "border")(), Background: w.toolWindowSurface(cx)}
						},
						Children: []core.Node{commitsEmpty},
					}
				}
				commitsPane := core.View{
					Style: fill.Merge(core.Style{Padding: core.Edges{Right: 8}}),
					Children: []core.Node{
						core.View{
							Style:    fill.Merge(core.Style{BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden}),
							OnLayout: func(b core.Bounds) { commitsHeight.Set(b.Size.Height) },
							StyleFunc: func() core.Style {
								return core.Style{BorderColor: role(cx, "border")(), Background: w.toolWindowSurface(cx)}
							},
							Children: []core.Node{
								base.Tree{
									Label: tr.GitCommits(), TestID: "git-push.commits", Style: fill, EstimatedSize: w.metrics().row,
									ListStyle: core.Style{Padding: core.All(4)},
									ItemStyleFunc: func() core.Style {
										p := cx.Palette()
										return core.Style{
											Height:       core.Pt(w.metrics().row),
											CornerRadius: 4,
											Hover:        &core.Style{Background: p.SurfaceHover},
											AriaSelected: &core.Style{Background: p.Selection},
										}
									},
									Items: func() []base.TreeItem {
										items := make([]base.TreeItem, 0, len(data.Commits))
										for _, commit := range data.Commits {
											items = append(items, base.TreeItem{ID: commit.Hash, Label: commit.Subject})
										}
										return items
									},
									Selected: func() *string {
										h := selectedCommit.Get()
										if h == "" {
											return nil
										}
										return &h
									},
									OnSelectedChange: func(id string) {
										if selectedCommit.Get() == id {
											selectedCommit.Set("")
										} else {
											selectedCommit.Set(id)
										}
									},
									Empty: commitsEmpty,
									Row: func(cx *core.Scope, info base.TreeRow) core.Node {
										entry := info.Entry()
										var commit workspace.GitCommit
										for _, c := range data.Commits {
											if c.Hash == entry.ID {
												commit = c
												break
											}
										}
										meta := commit.Short
										if commit.Author != "" {
											meta += " · " + commit.Author
										}
										if !commit.Date.IsZero() {
											meta += " · " + commit.Date.Format("2006-01-02 15:04")
										}
										return core.View{
											Style:   row.Merge(core.Style{Padding: core.Symmetric(0, 8), Width: core.Pct(100)}),
											Tooltip: core.Text{Content: meta + "\n" + commit.Subject},
											Children: []core.Node{
												core.Text{
													Content:   commit.Subject,
													MaxLines:  1,
													Style:     core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail},
													StyleFunc: ui.Colored(role(cx, "strong")),
												},
											},
										}
									},
								},
							},
						},
					},
				}

				type pushFileModel struct {
					items []base.TreeItem
					byID  map[string]workspace.GitChange
					dirs  []string
				}
				fileTreeExpanded := core.NewSignalFunc(cx, []string(nil), slices.Equal)
				fileItems := core.NewMemoFunc(cx, func() pushFileModel {
					changes := files.Get()
					byID := make(map[string]workspace.GitChange, len(changes))
					raw := make([]base.TreeItem, 0, len(changes))
					for _, ch := range changes {
						id := "push-file:" + ch.Path
						byID[id] = ch
						raw = append(raw, base.TreeItem{ID: id, Label: filepath.ToSlash(ch.Path)})
					}
					if groupByDir.Get() {
						grouped := organizeGitChangeFolders("push-files", raw)
						var dirs []string
						var collect func([]base.TreeItem)
						collect = func(items []base.TreeItem) {
							for _, item := range items {
								if len(item.Children) > 0 {
									dirs = append(dirs, item.ID)
									collect(item.Children)
								}
							}
						}
						collect(grouped)
						return pushFileModel{items: grouped, byID: byID, dirs: dirs}
					}
					return pushFileModel{items: raw, byID: byID}
				}, nil)
				var lastDirs []string
				cx.Effect(func() {
					dirs := fileItems.Get().dirs
					if !slices.Equal(dirs, lastDirs) {
						lastDirs = slices.Clone(dirs)
						fileTreeExpanded.Set(dirs)
					}
				})

				groupBtn := iconButton(cx, "git-push.group-dir", tr.GitPushGroupByDirectory, icons.Folder, 22, func() {
					groupByDir.Set(!groupByDir.Get())
				})
				groupBtn.Selected = groupByDir.Get
				groupBtn.StyleFunc = func() core.Style {
					s := hoverStyle(cx)
					if groupByDir.Get() {
						s.Background = cx.Palette().Selection
						s.Color = role(cx, "strong")()
					}
					return s
				}

				filesHeader := core.View{
					TestID: "git-push.files-header",
					Style:  row.Merge(core.Style{MinHeight: core.Pt(24), Padding: core.Edges{Bottom: 4}, Gap: 6, FlexShrink: core.NoShrink}),
					Children: []core.Node{
						core.Text{
							ContentFunc: func() string {
								n := len(files.Get())
								var countText string
								switch n {
								case 0:
									countText = tr.GitCommitFiles()
								case 1:
									countText = tr.GitLocalOneFile()
								default:
									countText = tr.GitLocalFileCount(strconv.Itoa(n))
								}
								if c := len(activeCommits.Get()); c > 1 {
									countText += " " + tr.GitPushInCommits(strconv.Itoa(c))
								}
								return countText
							},
							MaxLines:  1,
							Style:     core.Style{FontSize: labelSize},
							StyleFunc: ui.Colored(role(cx, "subtle")),
						},
						core.View{Style: fill},
						core.Show{
							When: func() bool { return selectedCommit.Get() != "" && len(data.Commits) > 1 },
							Then: func(cx *core.Scope) core.Node {
								return commitLink(cx, "git-push.show-all", tr.GitPushShowAllCommits, tr.GitPushShowAllCommits, func() {
									selectedCommit.Set("")
								})
							},
						},
						groupBtn,
					},
				}

				filesTreeBox := core.View{
					Style: fill.Merge(core.Style{BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden}),
					StyleFunc: func() core.Style {
						return core.Style{BorderColor: role(cx, "border")(), Background: w.toolWindowSurface(cx)}
					},
					Children: []core.Node{
						core.Dynamic(func(cx *core.Scope) core.Node {
							if filesLoading.Get() {
								return core.View{Style: fill.Merge(center), Children: []core.Node{ui.Spinner{Size: 14, Label: tr.Loading()}}}
							}
							if msg := filesErr.Get(); msg != "" {
								return core.Text{Content: msg, Style: core.Style{Padding: core.All(8)}, StyleFunc: ui.Colored(role(cx, "danger"))}
							}
							model := fileItems.Get()
							items, byID := model.items, model.byID
							return base.Tree{
								TestID: "git-push.files", Label: tr.GitCommitFiles(), Style: fill, EstimatedSize: w.metrics().row,
								ListStyle: core.Style{Padding: core.All(4)},
								ItemStyleFunc: func() core.Style {
									p := cx.Palette()
									return core.Style{
										Height:       core.Pt(w.metrics().row),
										CornerRadius: 4,
										Hover:        &core.Style{Background: p.SurfaceHover},
										AriaSelected: &core.Style{Background: p.Selection},
									}
								},
								Items:            func() []base.TreeItem { return items },
								Expanded:         fileTreeExpanded.Get,
								OnExpandedChange: fileTreeExpanded.Set,
								Selected: func() *string {
									if f := selectedFile.Get(); f != nil {
										id := "push-file:" + f.Path
										return &id
									}
									return nil
								},
								OnSelectedChange: func(id string) {
									if ch, ok := byID[id]; ok {
										selectedFile.Set(&ch)
									}
								},
								OnAction: func(id string) {
									if ch, ok := byID[id]; ok {
										selectedFile.Set(&ch)
									}
								},
								Row: func(cx *core.Scope, info base.TreeRow) core.Node {
									entry := info.Entry()
									ch, isFile := byID[entry.ID]
									indent := 6 + core.Points(entry.Depth)*14
									if !isFile {
										return core.View{
											Style: row.Merge(core.Style{Gap: 4, Padding: core.Edges{Left: indent}}),
											Children: []core.Node{
												icons.View(icons.Folder, 14, role(cx, "secondary")),
												core.Text{Content: entry.Label, MaxLines: 1, Style: core.Style{FontSize: bodySize}},
											},
										}
									}
									parent := ""
									if !groupByDir.Get() {
										if dir := filepath.Dir(ch.Path); dir != "." {
											parent = filepath.ToSlash(dir)
										}
									}
									colorRole := gitLocalFileColor(ch)
									return core.View{
										Style: row.Merge(core.Style{Gap: 5, Padding: core.Edges{Left: indent}, Width: core.Pct(100)}),
										Children: []core.Node{
											w.fileIconView(cx, "", func() string { return ch.Path }, 14, role(cx, "secondary")),
											core.Text{
												Content:   filepath.Base(ch.Path),
												MaxLines:  1,
												Style:     core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
												StyleFunc: ui.Colored(role(cx, colorRole)),
											},
											core.Text{
												Content:   parent,
												MaxLines:  1,
												Style:     core.Style{FlexShrink: core.Shrink(2), MinWidth: core.Pt(0)},
												StyleFunc: ui.Colored(role(cx, "textMuted")),
											},
										},
									}
								},
							}
						}),
					},
				}

				commitDetails := core.Dynamic(func(cx *core.Scope) core.Node {
					commits := activeCommits.Get()
					if len(commits) != 1 {
						return nil
					}
					c := commits[0]
					msg := strings.TrimRight(commitMessage.Get(), "\r\n")
					if msg == "" {
						msg = c.Subject
					}
					subject, body, _ := strings.Cut(msg, "\n")
					subject = strings.TrimRight(subject, "\r")
					body = strings.TrimLeft(body, "\r\n")
					meta := c.Short
					if c.Author != "" {
						meta += " " + c.Author
					}
					if !c.Date.IsZero() {
						meta += " · " + c.Date.Format("2006-01-02 15:04")
					}
					var detailsChildren []core.Node
					detailsChildren = append(detailsChildren, core.Text{
						TestID:     "git-push.commit-details-subject",
						Content:    subject,
						Selectable: core.SelectableOn,
						Style:      core.Style{FontFamily: codeFont, FontSize: labelSize, FontWeight: ui.Semibold},
						StyleFunc:  ui.Colored(role(cx, "strong")),
					})
					if body != "" {
						detailsChildren = append(detailsChildren, core.Text{
							Content:    body,
							Selectable: core.SelectableOn,
							Style:      core.Style{FontFamily: codeFont, FontSize: labelSize},
							StyleFunc:  ui.Colored(role(cx, "text")),
						})
					}
					detailsChildren = append(detailsChildren, core.Text{
						TestID:     "git-push.commit-details-meta",
						Content:    meta,
						MaxLines:   1,
						Selectable: core.SelectableOn,
						Style:      core.Style{FontSize: tinySize, Padding: core.Edges{Top: 2}},
						StyleFunc:  ui.Colored(role(cx, "subtle")),
					})
					return core.View{
						TestID: "git-push.commit-details",
						Role:   core.RoleRegion,
						Label:  tr.GitPushCommitDetails(),
						Style:  fill.Merge(core.Style{BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden, Padding: core.Symmetric(6, 8), Margin: core.Edges{Top: 6}}),
						StyleFunc: func() core.Style {
							return core.Style{BorderColor: role(cx, "border")(), Background: w.toolWindowSurface(cx)}
						},
						Children: []core.Node{
							core.Scroll{Style: fill, Children: []core.Node{
								core.View{Style: core.Style{Gap: 2}, Children: detailsChildren},
							}},
						},
					}
				})

				filesBody := base.ResizablePanelGroup{
					Axis:            base.Vertical,
					Style:           fill,
					HandleLabel:     tr.ResizeGitDiff(),
					HandleStyleFunc: ui.Filled(role(cx, "line")),
					Panels: []base.ResizablePanel{
						{MinSize: 90, Children: []core.Node{filesTreeBox}},
						{MinSize: 72, Size: func() core.Points { return 96 }, Visible: func() bool { return len(activeCommits.Get()) == 1 }, Children: []core.Node{commitDetails}},
					},
				}

				filesPane := core.View{TestID: "git-push.files-pane", Style: fill.Merge(core.Style{Padding: core.Edges{Left: 8}}), Children: []core.Node{
					filesHeader,
					filesBody,
				}}

				sides := base.ResizablePanelGroup{
					TestID:          "git-push.split",
					Axis:            base.Horizontal,
					Style:           fill,
					HandleLabel:     tr.ResizeGitDiff(),
					HandleStyleFunc: ui.Filled(role(cx, "line")),
					Panels: []base.ResizablePanel{
						{MinSize: 200, Children: []core.Node{commitsPane}},
						{MinSize: 200, Children: []core.Node{filesPane}},
					},
				}

				diffPane := core.View{TestID: "git-push.diff-preview", Style: fill.Merge(core.Style{Padding: core.Edges{Top: 6}}), Children: []core.Node{
					core.View{
						Style: row.Merge(core.Style{Padding: core.Edges{Bottom: 4}, Gap: 6, FlexShrink: core.NoShrink}),
						Children: []core.Node{
							core.Text{
								ContentFunc: func() string {
									if f := selectedFile.Get(); f != nil {
										return filepath.ToSlash(f.Path)
									}
									return ""
								},
								MaxLines:  1,
								Style:     fill.Merge(core.Style{FontSize: labelSize}),
								StyleFunc: ui.Colored(role(cx, "subtle")),
							},
							iconButton(cx, "git-push.diff-close", tr.GitPushCloseDiff, icons.Close, 20, func() {
								selectedFile.Set(nil)
							}),
						},
					},
					core.View{
						Style: fill.Merge(core.Style{BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden}),
						StyleFunc: func() core.Style {
							return core.Style{BorderColor: role(cx, "border")()}
						},
						Children: []core.Node{
							func() core.Node {
								diffMode := core.NewMemo(cx, func() string {
									if diffLoading.Get() {
										return "loading"
									}
									if diffErr.Get() != "" {
										return "error"
									}
									if diffPatch.Get() == "" {
										return "empty"
									}
									return "diff"
								})
								return core.Dynamic(func(cx *core.Scope) core.Node {
									switch diffMode.Get() {
									case "loading":
										return core.View{Style: fill.Merge(center), Children: []core.Node{ui.Spinner{Size: 14, LabelFunc: tr.Loading}}}
									case "error":
										return core.Text{ContentFunc: diffErr.Get, Style: core.Style{Padding: core.All(8)}, StyleFunc: ui.Colored(role(cx, "danger"))}
									case "empty":
										return core.Text{ContentFunc: tr.GitStagingNoDiff, Style: core.Style{Padding: core.All(8)}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
									default:
										return diff.View{
											TestID:      "git-push.diff-view",
											Patch:       diffPatch.Get,
											UnifiedFunc: func() bool { return true },
											Selectable:  true,
											SoftWrap:    true,
											StylesFunc:  w.gitDiffStyles(cx),
											FontFamily:  codeFont,
											FontSize:    labelSize,
											Style:       fill,
										}
									}
								})
							}(),
						},
					},
				}}

				return base.ResizablePanelGroup{
					Axis:            base.Vertical,
					Style:           fill,
					HandleLabel:     tr.ResizeGitDiff(),
					HandleStyleFunc: ui.Filled(role(cx, "line")),
					Panels: []base.ResizablePanel{
						{MinSize: 140, Children: []core.Node{sides}},
						{MinSize: 110, Visible: func() bool { return selectedFile.Get() != nil }, Children: []core.Node{diffPane}},
					},
				}
			}),
		},
	}
}

func gitPushReviewsEqual(a, b *workspace.GitPushReview) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.Equal(*b)
}
