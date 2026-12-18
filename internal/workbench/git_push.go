package workbench

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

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
			w.notify(tree, icons.Warning, tr.GitPushButton(), w.gitError(err))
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
	detail := core.NewSignal(cx, "")
	review := core.NewSignal(cx, (*workspace.GitPushReview)(nil))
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
		r, src, t := remote.Get(), source.Get(), strings.TrimSpace(target.Get())
		state := d.state.Get()
		repo := d.currentRepo()
		if state == nil || d.disabled() {
			return
		}
		review.Set(nil)
		detail.Set("")
		switch {
		case src.Name == "":
			detail.Set(tr.GitPushNeedsBranch())
		case r.Name == "":
			detail.Set(tr.GitPullNoRemotes())
		case !workspace.ValidGitBranchName(t):
			detail.Set(tr.GitPushInvalidTarget())
		default:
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
				data, err := repo.GitReviewPush(ctx, r, src, t)
				cx.Post(func() {
					if ctx.Err() != nil || w.project.Get() != d.tree || w.remoteDialog != d || d.currentRepo() != repo {
						return
					}
					if err != nil {
						detail.Set(w.gitError(err))
						return
					}
					cx.Batch(func() {
						review.Set(&data)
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
	run := func() {
		data := review.Get()
		if data == nil || data.Target != strings.TrimSpace(target.Get()) || data.Remote != remote.Get() ||
			data.Source != source.Get() || d.disabled() {
			return
		}
		repo := d.currentRepo()
		options := workspace.GitPushOptions{ForceWithLease: force.Get() && canForce(), SetUpstream: upstream.Get(), IncludeTags: tags.Get()}
		push := func() {
			if d.disabled() || w.project.Get() != d.tree || w.remoteDialog != d || review.Get() != data {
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
		core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: []core.Node{
			core.Text{ContentFunc: func() string { return source.Get().Name }, Style: core.Style{FontFamily: codeFont}},
			icons.View(icons.Right, 16, role(cx, "textMuted")),
			gitRemotePicker(tr, d, "git-push.remote", func() string { return remote.Get().Name }, func(name string) {
				remoteName.Set(name)
				targetEdit.Set(nil)
				force.Set(false)
				d.rejection.Set(nil)
			}),
			w.pushTargetField(cx, d, target.Get, choice, func() []string {
				if state := d.state.Get(); state != nil {
					return state.Branches(remote.Get().Name)
				}
				return nil
			}),
			mergeButton(cx, "git-push.fetch", tr.GitPushFetchReview(), icons.GitFetch, func() {
				r := remote.Get()
				w.fetchGitRemotes(d.tree, d.currentRepo(), &r)
			}, func() bool { return d.disabled() || remote.Get().Name == "" }),
		}},
		core.Show{When: func() bool { return review.Get() != nil }, Then: func(cx *core.Scope) core.Node {
			return core.Text{
				TestID: "git-push.upstream-status",
				ContentFunc: func() string {
					data := review.Get()
					if data == nil {
						return ""
					}
					if data.UpstreamRemote != "" && data.UpstreamBranch != "" {
						return tr.GitPushUpstreamTracks(data.UpstreamRemote + "/" + data.UpstreamBranch)
					}
					return tr.GitPushNoUpstream()
				},
				Style:     core.Style{FontSize: labelSize},
				StyleFunc: ui.Colored(role(cx, "textMuted")),
			}
		}},
		rejectionRecovery,
		notice(cx, "git-push.review-error", detail),
		w.gitPushReviewView(cx, d, review),
		core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: []core.Node{
			ui.Checkbox{TestID: "git-push.force", Text: tr.GitForcePush(), Checked: force.Get, OnChange: force.Set,
				Disabled: func() bool { return d.disabled() || !canForce() }},
			ui.Checkbox{TestID: "git-push.upstream", Text: tr.GitPushSetUpstream(), Checked: upstream.Get,
				OnChange: func(checked bool) { upstreamTouched.Set(true); upstream.Set(checked) }, Disabled: d.disabled},
			ui.Checkbox{TestID: "git-push.tags", Text: tr.GitPushTags(), Checked: tags.Get, OnChange: tags.Set, Disabled: d.disabled},
			core.View{Style: fill},
			ui.Button{TestID: "git-push.run", TextFunc: func() string {
				if force.Get() && canForce() {
					return tr.GitForcePush()
				}
				return tr.GitPushButton()
			}, Variant: ui.ButtonPrimary, Disabled: func() bool { return d.disabled() || review.Get() == nil }, OnPress: run},
			ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, Disabled: d.tree.git.busy.Get, OnPress: close},
		}},
	}}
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
	return core.View{Style: core.Style{Width: core.Pt(265), FlexShrink: core.Shrink(1)}, Children: []core.Node{
		ui.Input{TestID: "git-push.target", Label: tr.GitPushTarget(), Value: target, Disabled: d.disabled, NoAutoCorrect: true,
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
	return core.View{Style: core.Style{Height: core.Pt(230), BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden},
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "border")()} }, Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				data := review.Get()
				if data == nil {
					return nil
				}
				label := tr.GitPushReviewTarget(data.Source.Name, data.Remote.Name+"/"+data.Target)
				commits := base.Tree{Label: tr.GitCommits(), TestID: "git-push.commits", Style: fill, EstimatedSize: w.metrics().row,
					Items: func() []base.TreeItem {
						items := make([]base.TreeItem, 0, len(data.Commits))
						for _, commit := range data.Commits {
							items = append(items, base.TreeItem{ID: commit.Hash, Label: commit.Subject})
						}
						return items
					},
					Empty: core.Text{Content: tr.GitPushNoCommits(), Style: core.Style{Padding: core.All(8)}, StyleFunc: ui.Colored(role(cx, "textMuted"))}}
				return core.View{Style: fill, Children: []core.Node{
					core.Text{Content: label, Style: core.Style{Padding: core.All(6), FontWeight: ui.Semibold}}, commits,
				}}
			}),
		}}
}
