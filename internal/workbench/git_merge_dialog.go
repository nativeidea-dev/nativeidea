package workbench

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const gitMergeID = "vcs.merge"

type gitMergePreferences struct {
	Branch                     string
	Flags                      workspace.GitPullFlags
	UseMessage, AllowUnrelated bool
}

func (w *workbench) gitMergeAction() workbenchAction {
	return workbenchAction{id: gitMergeID, label: locales.Messages.GitMergeAction, menu: locales.Messages.Git,
		reason: w.gitIntegrationReason, run: func() { w.openGitIntegration(gitMergeID) }}
}

func (w *workbench) gitMergeForm(cx *core.Scope, d *gitIntegrationDialog) core.Node {
	tr, tree := locales.For(cx), d.tree
	roots := core.NewMemoFunc(cx, func() []workspace.GitRoot { return gitEffectiveRoots(tree) }, slices.Equal)
	initialRoot := w.initialGitRoot(tree, core.Untracked(cx, roots.Get))
	selectedRoot := core.NewSignal(cx, initialRoot)
	preferences := core.NewPersisted(cx, "gitMergeOptions:"+tree.root.Path, gitMergePreferences{}, core.PersistOptions{})
	subPreferences := core.NewPersisted(cx, "gitMergeRootOptions:"+tree.root.Path, map[string]gitMergePreferences{}, core.PersistOptions{})
	loadPrefs := func(rel string) gitMergePreferences {
		if rel == "." || rel == "" {
			return core.Untracked(cx, preferences.Get)
		}
		return core.Untracked(cx, subPreferences.Get)[rel]
	}
	savePrefs := func(rel string, value gitMergePreferences) {
		if rel == "." || rel == "" {
			w.storeSetting(preferences.Set(value))
			return
		}
		next := maps.Clone(core.Untracked(cx, subPreferences.Get))
		if next == nil {
			next = make(map[string]gitMergePreferences)
		}
		next[rel] = value
		w.storeSetting(subPreferences.Set(next))
	}
	initial := loadPrefs(initialRoot)
	flags := core.NewSignal(cx, initial.Flags)
	useMessage, unrelated := core.NewSignal(cx, initial.UseMessage), core.NewSignal(cx, initial.AllowUnrelated)
	branch := core.NewSignal(cx, initial.Branch)
	message, problem := core.NewSignal(cx, ""), core.NewSignal(cx, "")
	pending := core.NewSignal(cx, false)
	reload := core.NewSignal(cx, uint64(0))
	selectRoot := func(rel string) {
		if rel == selectedRoot.Get() {
			return
		}
		pref := loadPrefs(rel)
		cx.Batch(func() {
			selectedRoot.Set(rel)
			branch.Set(pref.Branch)
			flags.Set(pref.Flags)
			useMessage.Set(pref.UseMessage)
			unrelated.Set(pref.AllowUnrelated)
			message.Set("")
			problem.Set("")
		})
	}
	info := w.watchGitIntegration(cx, d, selectedRoot, reload, problem)
	target := core.NewMemo(cx, func() workspace.GitRef {
		var first workspace.GitRef
		if state := info.Get(); state != nil {
			for _, ref := range state.refs {
				if !mergeCandidate(ref) {
					continue
				}
				if ref.FullName == branch.Get() {
					return ref
				}
				if first.FullName == "" {
					first = ref
				}
			}
		}
		return first
	})
	type mergeCheck struct {
		ref    workspace.GitRef
		merged bool
	}
	checked := core.NewSignal(cx, mergeCheck{})
	cx.Effect(func() {
		ref, loaded := target.Get(), info.Get()
		checked.Set(mergeCheck{})
		if loaded == nil || ref.FullName == "" {
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			merged, err := loaded.repo.GitBranchAlreadyMerged(ctx, loaded.conflicts.GitConflictContext, ref)
			cx.Post(func() {
				if ctx.Err() == nil && err == nil && w.currentGitIntegration(d) && info.Get() == loaded {
					checked.Set(mergeCheck{ref, merged})
				}
			})
		}()
	})
	mergeOptions := func() workspace.GitMergeOptions {
		options := workspace.GitMergeOptions{Flags: flags.Get(), AllowUnrelatedHistories: unrelated.Get()}
		if useMessage.Get() {
			options.Message = message.Get()
		}
		return options
	}
	busy := func() bool { return pending.Get() || tree.git.busy.Get() }
	disabled := func() bool {
		state, check := info.Get(), checked.Get()
		return busy() || !tree.trusted.Get() || state == nil || state.conflicts.InProgress() || len(state.conflicts.Files) > 0 ||
			check.ref.FullName == "" || check.ref != target.Get() || check.merged || !mergeOptions().Valid()
	}
	close := func() { w.closeGitIntegration(d) }
	submit := func() {
		if disabled() || !w.currentGitIntegration(d) {
			return
		}
		loaded := info.Get()
		repo, rel := loaded.repo, loaded.relative
		review, ref, options := loaded.conflicts.GitConflictContext, target.Get(), mergeOptions()
		pending.Set(true)
		w.saveBeforeClose(w.allTabs(), func(clean bool) {
			pending.Set(false)
			if !clean || disabled() || !w.currentGitIntegration(d) || info.Get() != loaded {
				return
			}
			savePrefs(rel, gitMergePreferences{ref.FullName, options.Flags, useMessage.Get(), options.AllowUnrelatedHistories})
			problem.Set("")
			var result workspace.GitMergeResult
			w.gitMutation(tree, func(ctx context.Context) error {
				var err error
				result, err = repo.GitMerge(ctx, review, ref, options)
				return err
			}, func(err error) {
				w.syncProject(tree)
				var conflict *workspace.GitOperationConflictError
				var blockers *workspace.GitLocalChangesProblem
				switch {
				case err == nil:
					close()
					w.reportGitMerge(tree, review, ref, result)
				case errors.As(err, &conflict):
					close()
					w.showGitConflictsFor(tree, repo, "")
				case errors.As(err, &blockers):
					close()
					w.notify(tree, icons.Warning, tr.GitMergeFailed(), tr.GitMergeWouldOverwrite(), notificationAction{
						label: tr.GitMergeViewFiles(), run: func() { w.showGitMergeBlockersFor(tree, repo, blockers) },
					})
				default:
					problem.Set(w.gitError(err))
					if errors.Is(err, workspace.ErrGitRefChanged) {
						reload.Update(func(n uint64) uint64 { return n + 1 })
					}
				}
			})
		})
	}
	const messageConflict = workspace.GitPullFFOnly | workspace.GitPullSquash | workspace.GitPullNoCommit
	optionsMenu := func() []desktop.MenuItem {
		var items []desktop.MenuItem
		for _, option := range gitMergeFlagLabels {
			current := flags.Get()
			next := current ^ option.flag
			items = append(items, desktop.MenuItem{Label: option.name, Checkable: true, Checked: current&option.flag != 0,
				Disabled: !next.Valid() || (useMessage.Get() && next&messageConflict != 0),
				OnSelect: func() { flags.Set(next) }})
		}
		return append(items,
			desktop.MenuItem{Label: tr.GitMergeMessageOption(), Checkable: true, Checked: useMessage.Get(), Disabled: flags.Get()&messageConflict != 0,
				OnSelect: func() { useMessage.Update(func(enabled bool) bool { return !enabled }); message.Set("") }},
			desktop.MenuItem{Label: "--allow-unrelated-histories", Checkable: true, Checked: unrelated.Get(),
				OnSelect: func() { unrelated.Update(func(enabled bool) bool { return !enabled }) }},
		)
	}
	return ui.Dialog{TestID: "git-merge-dialog", Open: func() bool { return true }, NoCloseOnBackdropPress: true,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open && !busy() {
				close()
			}
		},
		TitleFunc: func() string {
			if state := info.Get(); state != nil && state.conflicts.Yours != "" {
				return tr.GitMergeIntoTitle(state.conflicts.Yours)
			}
			return tr.GitMerge()
		}, TitleStyle: core.Style{FontSize: bodySize, FontWeight: ui.Semibold},
		StyleFunc: func() core.Style { return gitReferenceDialogStyle(cx, 640) },
		Children: []core.Node{
			core.Show{When: func() bool { return len(roots.Get()) > 1 }, Then: func(cx *core.Scope) core.Node {
				return gitRepositoryFormRow(cx)(tr.GitTagRepository(), ui.Select[string]{
					TestID: "git-merge.repository", Label: tr.GitPatchRepository(), Placeholder: tr.GitSelectRepository(),
					OptionsFunc: func() []ui.Option[string] { return gitRootOptions(tree, roots.Get()) },
					Style:       fill, Disabled: busy, Value: selectedRoot.Get, OnChange: selectRoot,
				})
			}},
			gitIntegrationRow("git-merge.command-row",
				core.Text{Content: "git merge", Style: gitCommandStyle()},
				core.Dynamic(func(cx *core.Scope) core.Node {
					var choices []ui.Option[string]
					if snapshot := info.Get(); snapshot != nil {
						for _, b := range snapshot.refs {
							if mergeCandidate(b) {
								choices = append(choices, ui.Option[string]{Value: b.FullName, Label: b.Name, Leading: icons.View(icons.Branch, 16, ui.Inherited)})
							}
						}
					}
					return ui.Select[string]{TestID: "git-merge.branch", Label: tr.GitBranchToMerge(), Placeholder: tr.GitSelectBranch(), Options: choices,
						Style: fill.Merge(core.Style{MinWidth: core.Pt(135)}), Disabled: func() bool { return busy() || len(choices) == 0 },
						Value: func() string { return target.Get().FullName }, OnChange: branch.Set}
				})),
			core.Show{When: func() bool { return checked.Get().merged }, Then: func(cx *core.Scope) core.Node {
				return core.View{TestID: "git-merge.already-merged", Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
					icons.View(icons.Warning, 14, role(cx, "danger")),
					core.Text{Role: core.RoleStatus, ContentFunc: func() string { return tr.GitAlreadyMerged(target.Get().Name) },
						StyleFunc: ui.Colored(role(cx, "danger"))},
				}}
			}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				var labels []string
				for _, flag := range gitMergeFlagLabels {
					if flags.Get()&flag.flag != 0 {
						labels = append(labels, flag.name)
					}
				}
				if useMessage.Get() {
					labels = append(labels, "-m")
				}
				if unrelated.Get() {
					labels = append(labels, "--allow-unrelated-histories")
				}
				return gitIntegrationFlags(cx, "git-merge.flags", tr.GitMergeOptions(), labels)
			}),
			core.Show{When: useMessage.Get, Then: func(cx *core.Scope) core.Node {
				return core.View{TestID: "git-merge.message-section", Style: core.Style{Gap: 4}, Children: []core.Node{
					core.Text{Content: tr.CommitMessage(), Style: core.Style{FontSize: bodySize}},
					ui.Input{TestID: "git-merge.message", Label: tr.CommitMessage(), Value: message.Get, OnChange: message.Set,
						Multiline: true, Disabled: busy, Style: core.Style{Height: core.Pt(92)}},
				}}
			}},
			notice(cx, "git-merge.error", problem),
			gitIntegrationButtons("git-merge.footer", w.gitIntegrationOptions(cx, "git-merge.options", busy, optionsMenu),
				ui.Button{TestID: "git-merge.cancel", Text: tr.Cancel(), Variant: ui.ButtonOutline, OnPress: close, Disabled: busy},
				ui.Button{TestID: "git-merge.apply", Text: tr.GitMerge(), Variant: ui.ButtonPrimary, Disabled: disabled, OnPress: submit}),
		}}
}

func mergeCandidate(ref workspace.GitRef) bool { return !ref.Current && ref.Kind != workspace.GitTag }

var gitMergeFlagLabels = []struct {
	flag workspace.GitPullFlags
	name string
}{
	{workspace.GitPullNoFF, "--no-ff"}, {workspace.GitPullFFOnly, "--ff-only"},
	{workspace.GitPullSquash, "--squash"}, {workspace.GitPullNoCommit, "--no-commit"}, {workspace.GitPullNoVerify, "--no-verify"},
}

func (w *workbench) reportGitMerge(tree *projectTree, review workspace.GitConflictContext, ref workspace.GitRef, result workspace.GitMergeResult) {
	tr := locales.For(w.cx)
	if result == workspace.GitMergeCompleted {
		w.notify(tree, icons.Info, tr.GitMergedBranch(ref.Name, review.Yours), "")
		return
	}
	title := tr.GitMergeReadyToCommit()
	if result == workspace.GitMergeSquashed {
		title = tr.GitSquashReadyToCommit()
	}
	tree.git.preparedMessage.Set(tr.GitMergeDefaultMessage(ref.Name, review.Yours))
	w.notify(tree, icons.Info, title, "", notificationAction{label: tr.CommitAction(), run: func() {
		if w.project.Get() == tree {
			w.showCommit()
		}
	}})
}
