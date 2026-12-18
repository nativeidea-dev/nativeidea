package workbench

import (
	"context"
	"errors"
	"maps"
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

const gitRebaseID = "vcs.rebase"

type gitRebasePreferences struct {
	Base  string
	Flags workspace.GitRebaseFlags
	Root  bool
}

var gitRebaseFlagLabels = []struct {
	flag workspace.GitRebaseFlags
	name string
}{
	{workspace.GitRebaseMerges, "--rebase-merges"}, {workspace.GitRebaseKeepEmpty, "--keep-empty"},
	{workspace.GitRebaseUpdateRefs, "--update-refs"}, {workspace.GitRebaseAutosquash, "--autosquash"},
	{workspace.GitRebaseNoAutosquash, "--no-autosquash"},
}

func (w *workbench) gitRebaseAction() workbenchAction {
	return workbenchAction{id: gitRebaseID, label: locales.Messages.GitRebaseAction, menu: locales.Messages.Git,
		reason: w.gitIntegrationReason, run: func() { w.openGitIntegration(gitRebaseID) }}
}

func (w *workbench) gitRebaseForm(cx *core.Scope, d *gitIntegrationDialog) core.Node {
	tr, tree := locales.For(cx), d.tree
	roots := core.NewMemoFunc(cx, func() []workspace.GitRoot { return gitEffectiveRoots(tree) }, slices.Equal)
	initialRoot := w.initialGitRoot(tree, core.Untracked(cx, roots.Get))
	selectedRoot := core.NewSignal(cx, initialRoot)
	preferences := core.NewPersisted(cx, "gitRebaseOptions:"+tree.root.Path, gitRebasePreferences{}, core.PersistOptions{})
	subPreferences := core.NewPersisted(cx, "gitRebaseRootOptions:"+tree.root.Path, map[string]gitRebasePreferences{}, core.PersistOptions{})
	loadPrefs := func(rel string) gitRebasePreferences {
		if rel == "." || rel == "" {
			return core.Untracked(cx, preferences.Get)
		}
		return core.Untracked(cx, subPreferences.Get)[rel]
	}
	savePrefs := func(rel string, value gitRebasePreferences) {
		if rel == "." || rel == "" {
			w.storeSetting(preferences.Set(value))
			return
		}
		next := maps.Clone(core.Untracked(cx, subPreferences.Get))
		if next == nil {
			next = make(map[string]gitRebasePreferences)
		}
		next[rel] = value
		w.storeSetting(subPreferences.Set(next))
	}
	initial := loadPrefs(initialRoot)
	upstream, onto, branch := core.NewSignal(cx, initial.Base), core.NewSignal(cx, ""), core.NewSignal(cx, "")
	useOnto, switchBranch := core.NewSignal(cx, false), core.NewSignal(cx, false)
	root := core.NewSignal(cx, initial.Root)
	flags, pending := core.NewSignal(cx, initial.Flags), core.NewSignal(cx, false)
	problem := core.NewSignal(cx, "")
	reload := core.NewSignal(cx, uint64(0))
	selectRoot := func(rel string) {
		if rel == selectedRoot.Get() {
			return
		}
		pref := loadPrefs(rel)
		cx.Batch(func() {
			selectedRoot.Set(rel)
			upstream.Set(pref.Base)
			onto.Set("")
			branch.Set("")
			useOnto.Set(false)
			switchBranch.Set(false)
			root.Set(pref.Root)
			flags.Set(pref.Flags)
			problem.Set("")
		})
	}
	info := w.watchGitIntegration(cx, d, selectedRoot, reload, problem)
	refs := func() []workspace.GitRef {
		if state := info.Get(); state != nil {
			return state.refs
		}
		return nil
	}
	head := func() string {
		if state := info.Get(); state != nil {
			return state.conflicts.Yours
		}
		return ""
	}
	chosenBranch := func() workspace.GitRef {
		if switchBranch.Get() {
			name := branch.Get()
			if name == "" {
				name = head()
			}
			for _, ref := range refs() {
				if ref.Kind == workspace.GitLocalBranch && ref.Name == name {
					return ref
				}
			}
		}
		return workspace.GitRef{}
	}
	upstreamReview := w.reviewRebaseRevision(cx, d, info, upstream.Get, func() bool { return !root.Get() })
	ontoReview := w.reviewRebaseRevision(cx, d, info, onto.Get, useOnto.Get)
	busy := func() bool { return pending.Get() || tree.git.busy.Get() }
	disabled := func() bool {
		state := info.Get()
		return busy() || !tree.trusted.Get() || state == nil || state.conflicts.InProgress() || len(state.conflicts.Files) > 0 ||
			!flags.Get().Valid() || !root.Get() && upstreamReview.Get().revision.Commit == "" ||
			useOnto.Get() && ontoReview.Get().revision.Commit == "" && (!root.Get() || strings.TrimSpace(onto.Get()) != "") ||
			switchBranch.Get() && chosenBranch().Name == ""
	}
	close := func() { w.closeGitIntegration(d) }
	apply := func() {
		if disabled() || !w.currentGitIntegration(d) {
			return
		}
		loaded := info.Get()
		repo, rel := loaded.repo, loaded.relative
		state := loaded.conflicts.GitConflictContext
		options := workspace.GitRebaseOptions{Root: root.Get(), Flags: flags.Get(), Branch: chosenBranch()}
		if !options.Root {
			options.Upstream = upstreamReview.Get().revision
		}
		base := options.Upstream.Name
		if useOnto.Get() {
			options.Onto = ontoReview.Get().revision
			base = options.Onto.Name
		}
		rebased := head()
		if options.Branch.Name != "" {
			rebased = options.Branch.Name
		}
		label := gitRevisionLabel(base, refs())
		pending.Set(true)
		w.saveBeforeClose(w.allTabs(), func(clean bool) {
			pending.Set(false)
			if !clean || disabled() || !w.currentGitIntegration(d) || info.Get() != loaded {
				return
			}
			savePrefs(rel, gitRebasePreferences{base, options.Flags, options.Root})
			problem.Set("")
			w.gitMutation(tree, func(ctx context.Context) error { return repo.GitRebase(ctx, state, options) }, func(err error) {
				w.syncProject(tree)
				var conflict *workspace.GitOperationConflictError
				var saved *workspace.GitUpdateStashError
				switch {
				case err == nil:
					close()
					title := tr.GitRebasedBranch(rebased, label)
					if base == "" {
						title = tr.GitRebasedFromRoot(rebased)
					}
					w.notify(tree, icons.Info, title, "")
				case errors.As(err, &saved):
					close()
					w.notify(tree, icons.Warning, tr.GitRebase(), tr.GitSavedLocalChanges(saved.Stash))
					if saved.Conflicts {
						w.showGitConflictsFor(tree, repo, "")
					}
				case errors.As(err, &conflict):
					close()
					w.showGitConflictsFor(tree, repo, "")
				default:
					problem.Set(w.gitError(err))
					if errors.Is(err, workspace.ErrGitRefChanged) {
						reload.Update(func(n uint64) uint64 { return n + 1 })
					}
				}
			})
		})
	}
	optionsMenu := func() []desktop.MenuItem {
		items := []desktop.MenuItem{
			{Label: tr.GitRebaseSwitchBranch(), Checkable: true, Checked: switchBranch.Get(),
				OnSelect: func() { switchBranch.Update(func(on bool) bool { return !on }) }},
			{Label: "--onto", Checkable: true, Checked: useOnto.Get(), OnSelect: func() {
				if useOnto.Get() {
					upstream.Set(onto.Get())
					onto.Set("")
				} else {
					onto.Set(upstream.Get())
					upstream.Set("")
				}
				useOnto.Update(func(on bool) bool { return !on })
			}},
			{Label: "--root", Checkable: true, Checked: root.Get(), OnSelect: func() { root.Update(func(on bool) bool { return !on }) }},
		}
		for _, option := range gitRebaseFlagLabels {
			current := flags.Get()
			next := current ^ option.flag
			items = append(items, desktop.MenuItem{Label: option.name, Checkable: true, Checked: current&option.flag != 0,
				Disabled: !next.Valid(), OnSelect: func() { flags.Set(next) }})
		}
		return items
	}
	choices := func() []workspace.GitRef {
		var choices []workspace.GitRef
		current := head()
		if ref := chosenBranch(); ref.Name != "" {
			current = ref.Name
		}
		for _, ref := range refs() {
			if ref.Kind != workspace.GitLocalBranch || ref.Name != current {
				choices = append(choices, ref)
			}
		}
		return choices
	}
	return ui.Dialog{TestID: "git-rebase-dialog", Open: func() bool { return true }, NoCloseOnBackdropPress: true,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open && !busy() {
				close()
			}
		},
		TitleFunc: func() string {
			if current := head(); current != "" {
				return tr.GitRebaseBranchTitle(current)
			}
			return tr.GitRebase()
		}, TitleStyle: core.Style{FontSize: bodySize, FontWeight: ui.Semibold},
		StyleFunc: func() core.Style { return gitReferenceDialogStyle(cx, 640) },
		Children: []core.Node{
			core.Show{When: func() bool { return len(roots.Get()) > 1 }, Then: func(cx *core.Scope) core.Node {
				return gitRepositoryFormRow(cx)(tr.GitTagRepository(), ui.Select[string]{
					TestID: "git-rebase.repository", Label: tr.GitPatchRepository(), Placeholder: tr.GitSelectRepository(),
					OptionsFunc: func() []ui.Option[string] { return gitRootOptions(tree, roots.Get()) },
					Style:       fill, Disabled: busy, Value: selectedRoot.Get, OnChange: selectRoot,
				})
			}},
			gitIntegrationRow("git-rebase.command-row",
				core.Text{Content: "git rebase", Style: gitCommandStyle()},
				core.Show{When: useOnto.Get, Then: func(cx *core.Scope) core.Node {
					return core.Group{core.Text{Content: "--onto", Style: gitCommandStyle()},
						w.gitRebaseRevisionField(cx, "git-rebase.onto", tr.GitRebaseNewBase(), onto, choices, busy, ontoReview.Get, root.Get())}
				}},
				core.Show{When: func() bool { return !useOnto.Get() && !root.Get() }, Then: func(cx *core.Scope) core.Node {
					return w.gitRebaseRevisionField(cx, "git-rebase.upstream", tr.GitRebaseUpstream(), upstream, choices, busy, upstreamReview.Get, true)
				}}),
			core.Show{When: switchBranch.Get, Then: func(cx *core.Scope) core.Node {
				return gitRepositoryFormRow(cx)(tr.GitRebaseBranch(), ui.Select[string]{TestID: "git-rebase.branch", Label: tr.GitRebaseBranch(),
					OptionsFunc: func() []ui.Option[string] {
						var items []ui.Option[string]
						for _, ref := range refs() {
							if ref.Kind == workspace.GitLocalBranch {
								items = append(items, ui.Option[string]{Label: ref.Name, Value: ref.Name, Leading: icons.View(icons.Branch, 16, ui.Inherited)})
							}
						}
						return items
					}, Style: fill, Disabled: busy, Value: func() string { return chosenBranch().Name }, OnChange: branch.Set})
			}},
			core.Show{When: func() bool { return useOnto.Get() && !root.Get() }, Then: func(cx *core.Scope) core.Node {
				return gitRepositoryFormRow(cx)(tr.GitRebaseOldBase(),
					w.gitRebaseRevisionField(cx, "git-rebase.old-base", tr.GitRebaseOldBase(), upstream, choices, busy, upstreamReview.Get, false))
			}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				var labels []string
				if root.Get() {
					labels = append(labels, "--root")
				}
				for _, flag := range gitRebaseFlagLabels {
					if flags.Get()&flag.flag != 0 {
						labels = append(labels, flag.name)
					}
				}
				return gitIntegrationFlags(cx, "git-rebase.flags", tr.GitRebaseOptions(), labels)
			}),
			notice(cx, "git-rebase.error", problem),
			gitIntegrationButtons("git-rebase.footer", w.gitIntegrationOptions(cx, "git-rebase.options", busy, optionsMenu),
				ui.Button{TestID: "git-rebase.cancel", Text: tr.Cancel(), Variant: ui.ButtonOutline, Disabled: busy, OnPress: close},
				ui.Button{TestID: "git-rebase.apply", Text: tr.GitRebase(), Variant: ui.ButtonPrimary, Disabled: disabled, OnPress: apply}),
		}}
}

type rebaseRevisionCheck struct {
	revision workspace.GitRevision
	missing  bool
}

func (w *workbench) reviewRebaseRevision(cx *core.Scope, d *gitIntegrationDialog, info *core.Signal[*gitIntegrationStatus],
	value func() string, enabled func() bool) *core.Signal[rebaseRevisionCheck] {
	checked := core.NewSignal(cx, rebaseRevisionCheck{})
	cx.Effect(func() {
		checked.Set(rebaseRevisionCheck{})
		loaded := info.Get()
		rev := strings.TrimSpace(value())
		if loaded == nil || !enabled() || rev == "" {
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			reviewed, err := loaded.repo.GitResolveRevision(ctx, rev)
			cx.Post(func() {
				if ctx.Err() == nil && w.currentGitIntegration(d) && info.Get() == loaded {
					checked.Set(rebaseRevisionCheck{reviewed, err != nil})
				}
			})
		}()
	})
	return checked
}

func (w *workbench) gitRebaseRevisionField(cx *core.Scope, id, label string, selected *core.Signal[string], refs func() []workspace.GitRef,
	busy func() bool, check func() rebaseRevisionCheck, focus bool) core.Node {
	tr := locales.For(cx)
	description := func() string {
		if check().missing {
			return tr.GitRebaseMissingCommit(gitRevisionLabel(selected.Get(), refs()))
		}
		return ""
	}
	input := ui.Input{TestID: id, Label: label, Value: func() string { return gitRevisionLabel(selected.Get(), refs()) },
		OnChange: selected.Set, AutoFocus: focus, NoAutoCorrect: true, Style: fill.Merge(core.Style{MinWidth: core.Pt(70)}),
		Placeholder: label, Disabled: busy, Invalid: func() bool { return check().missing }, AccessibilityDescriptionFunc: description}
	arrow := mergeButton(cx, id+".choose", tr.GitSelectBranch(), icons.ChevronDown, nil, busy)
	return core.View{Style: fill.Merge(core.Style{Gap: 3, MinWidth: core.Pt(0)}), Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Gap: 3}), Children: []core.Node{input, popupButton(arrow, func() []desktop.MenuItem {
			var items []desktop.MenuItem
			for _, ref := range refs() {
				items = append(items, desktop.MenuItem{Label: ref.Name, OnSelect: func() { selected.Set(ref.FullName) }})
			}
			return items
		})}},
		core.Show{When: func() bool { return check().missing }, Then: func(cx *core.Scope) core.Node {
			return core.Text{Role: core.RoleStatus, ContentFunc: description, StyleFunc: ui.Colored(role(cx, "danger"))}
		}},
	}}
}

func gitRevisionLabel(name string, refs []workspace.GitRef) string {
	for _, ref := range refs {
		if ref.FullName == name {
			return ref.Name
		}
	}
	return name
}
