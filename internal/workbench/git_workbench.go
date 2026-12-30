package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	gitToolID     = "toolwindow.git"
	commitToolID  = "toolwindow.commit"
	gitCommitID   = "vcs.commit"
	gitShowDiffID = "vcs.showDiff"
	gitStageID    = "vcs.stage"
	gitUnstageID  = "vcs.unstage"
	gitRefreshID  = "vcs.refresh"
	gitPaneID     = "git"
	commitPaneID  = "commit"
)

type trackedGitSelection struct {
	change workspace.GitChange
	index  bool
}

func (w *workbench) gitWriteReason(tr locales.Messages) string {
	if why := w.gitRepositoryRequired(tr); why != "" {
		return why
	}
	if why := w.trustedProjectReason(tr); why != "" {
		return why
	}
	if w.project.Get().git.busy.Get() {
		return tr.GitOperationInProgress()
	}
	return ""
}

type gitActiveOperation struct {
	label      string
	stage      string
	percent    int
	cancelling bool
	cancel     context.CancelFunc
}

type projectGit struct {
	roots                       *core.Signal[[]workspace.GitRoot]
	remotes                     *core.Signal[[]workspace.GitRemote]
	subRemotes                  *core.Signal[[]workspace.GitRemote]
	remotesLoaded               *core.Signal[bool]
	subRemotesLoaded            *core.Signal[bool]
	head                        *core.Signal[*workspace.GitHead]
	conflicts                   *core.Signal[gitOperationState]
	unmerged                    *core.Signal[[]workspace.GitConflictFile]
	status                      *core.Signal[*workspace.GitStatus]
	nestedStatus                *core.Signal[*workspace.GitStatus]
	started, busy               *core.Signal[bool]
	activeOp                    *core.Signal[*gitActiveOperation]
	refresh                     *core.Signal[uint64]
	selected                    *core.Signal[trackedGitSelection]
	selectedRow                 *core.Persisted[string]
	selectedRows                *core.Persisted[[]string]
	errorMessage                *core.Signal[string]
	changelists                 *core.Persisted[workspace.GitChangelists]
	commitIncludes              *core.Signal[map[string]bool]
	commitDrafts                *core.Persisted[map[string]string]
	preparedMessage             *core.Signal[string]
	includeChanges              func() bool
	useStagingArea              func() bool
	commitFilter                *core.Persisted[string]
	commitFeedback              *core.Signal[*gitCommitFeedback]
	commitChecking              *core.Signal[bool]
	commitAmend                 *core.Signal[bool]
	commitAmendBefore           string
	commitAmendMessage          string
	commitAmendBeforeAuthor     string
	commitAmendBeforeAuthorDate string
	commitAmendAuthor           string
	commitAmendSeq              uint64
	commitAuthor                *core.Signal[string]
	commitAuthorDate            *core.Signal[string]
	commitRunHooks              *core.Signal[bool]
	commitTestConfig            *core.Persisted[string]
	commitHistory               *core.Persisted[[]string]
	commitHistoryTick           *core.Signal[uint64]
	commitRecentLog             *core.Signal[[]workspace.GitCommit]
	commitDiffPreview           *core.Persisted[bool]
	commitSignOff               *core.Signal[gitPreference[bool]]
	commitSignCommit            *core.Signal[gitPreference[bool]]
	savingCommit                bool
	commitMessageComposing      bool
	commitPendingSubmit         bool
	commitPendingOp             gitCommitOperation
	commitPendingDialog         string
	commitPendingRef            *core.Ref

	messageRef        core.Ref
	dialogMessageRef  core.Ref
	comparison        *core.Signal[*workspace.GitComparison]
	ref               base.TreeRef
	commitRef         base.TreeRef
	tab               *core.Signal[gitTab]
	commitTab         *core.Signal[gitTabKind]
	combineStashShelf *core.Memo[bool]
	logTabs           *core.Signal[[]gitTab]
	logQueries        map[gitTab]string
	logRef            core.Ref
	logListRef        core.Ref
	branchSearchRef   core.Ref
	logBranch         *core.Signal[gitLogBranch]
	logSelectFirst    *core.Signal[bool]
	logTargetCommit   *core.Signal[string]
	logOptions        *core.Persisted[gitLogViewOptions]
	logBookmarks      *core.Persisted[[]string]
	activeLog         *gitLogHandle
	consoleRef        core.Ref
	console           *core.Signal[[]workspace.GitCommandResult]
	localChanges      *core.Persisted[gitLocalChangesOptions]
	worktreesRef      base.TreeRef
	pullRequestsRef   core.Ref
	pullRequests      *gitPRSession
	issuesRef         core.Ref
	issues            *gitIssuesSession
	actionsRef        core.Ref
	actions           *gitActionsSession
	actionsOpened     *core.Signal[bool]
	shelfRef          base.TreeRef
	stashRef          base.TreeRef
	stashes           *core.Signal[[]workspace.GitStash]
	shelves           *core.Signal[[]workspace.GitShelf]
	shelfKey          *core.Signal[string]
	shelfSaving       bool
}

func newProjectGit(cx *core.Scope, canonical string, includeChanges func() bool) *projectGit {
	return &projectGit{
		roots:            core.NewSignalFunc(cx, []workspace.GitRoot(nil), slices.Equal),
		remotes:          core.NewSignalFunc(cx, []workspace.GitRemote(nil), slices.Equal),
		subRemotes:       core.NewSignalFunc(cx, []workspace.GitRemote(nil), slices.Equal),
		remotesLoaded:    core.NewSignal(cx, false),
		subRemotesLoaded: core.NewSignal(cx, false),
		head: core.NewSignalFunc(cx, (*workspace.GitHead)(nil), func(a, b *workspace.GitHead) bool {
			return a == b || a != nil && b != nil && *a == *b
		}),
		status:       core.NewSignalFunc(cx, (*workspace.GitStatus)(nil), gitStatusEqual),
		nestedStatus: core.NewSignalFunc(cx, (*workspace.GitStatus)(nil), gitStatusEqual),
		conflicts:    core.NewSignal(cx, gitOperationState{}),
		unmerged:     core.NewSignalFunc(cx, []workspace.GitConflictFile(nil), slices.Equal),
		started:      core.NewSignal(cx, false), busy: core.NewSignal(cx, false),
		activeOp: core.NewSignal(cx, (*gitActiveOperation)(nil)),
		refresh:  core.NewSignal(cx, uint64(0)), selected: core.NewSignal(cx, trackedGitSelection{}),
		selectedRow:       core.NewPersisted(cx, "gitSelectedRow:"+canonical, "", core.PersistOptions{}),
		selectedRows:      core.NewPersisted(cx, "gitSelectedRows:"+canonical, []string(nil), core.PersistOptions{}),
		errorMessage:      core.NewSignal(cx, ""),
		changelists:       core.NewPersisted(cx, "gitChangelists:"+canonical, workspace.NewGitChangelists(), core.PersistOptions{}),
		commitIncludes:    core.NewSignalFunc(cx, map[string]bool(nil), maps.Equal),
		commitDrafts:      core.NewPersisted(cx, "gitCommitDrafts:"+canonical, map[string]string{}, core.PersistOptions{}),
		preparedMessage:   core.NewSignal(cx, ""),
		includeChanges:    includeChanges,
		commitFilter:      core.NewPersisted(cx, "commitTodoFilter:"+canonical, "", core.PersistOptions{}),
		commitFeedback:    core.NewSignal(cx, (*gitCommitFeedback)(nil)),
		commitChecking:    core.NewSignal(cx, false),
		commitAmend:       core.NewSignal(cx, false),
		commitAuthor:      core.NewSignal(cx, ""),
		commitAuthorDate:  core.NewSignal(cx, ""),
		commitRunHooks:    core.NewSignal(cx, true),
		commitTestConfig:  core.NewPersisted(cx, "commitTestConfig:"+canonical, "", core.PersistOptions{}),
		commitHistory:     core.NewPersisted(cx, "gitCommitHistory:"+canonical, []string(nil), core.PersistOptions{}),
		commitHistoryTick: core.NewSignal(cx, uint64(0)),
		commitRecentLog:   core.NewSignalFunc(cx, []workspace.GitCommit(nil), nil),
		commitDiffPreview: core.NewPersisted(cx, "gitCommitDiffPreview:"+canonical, false, core.PersistOptions{}),
		commitSignOff:     core.NewSignal(cx, gitPreference[bool]{}),
		commitSignCommit:  core.NewSignal(cx, gitPreference[bool]{}),
		comparison:        core.NewSignal(cx, (*workspace.GitComparison)(nil)),

		tab: core.NewSignal(cx, gitTab{kind: gitLogTab}), logTabs: core.NewSignalFunc(cx, []gitTab(nil), slices.Equal),
		commitTab:       core.NewSignal(cx, gitChangesTab),
		logQueries:      make(map[gitTab]string),
		logBranch:       core.NewSignal(cx, gitLogBranch{ref: "HEAD", label: "HEAD"}),
		logSelectFirst:  core.NewSignal(cx, false),
		logTargetCommit: core.NewSignal(cx, ""),
		logOptions:      persistedGitLogViewOptions(cx, canonical),
		logBookmarks:    core.NewPersisted(cx, "gitLogBookmarks:"+canonical, []string(nil), core.PersistOptions{}),
		console:         core.NewSignalFunc(cx, []workspace.GitCommandResult(nil), slices.Equal),
		localChanges:    core.NewPersisted(cx, "gitLocalChanges:"+canonical, gitLocalChangesOptions{}, core.PersistOptions{}),
		actionsOpened:   core.NewSignal(cx, false),
		stashes:         core.NewSignalFunc(cx, []workspace.GitStash(nil), slices.Equal),
		shelves:         core.NewSignalFunc(cx, []workspace.GitShelf(nil), gitShelvesEqual), shelfKey: core.NewSignal(cx, ""),
	}
}

func persistedGitLogViewOptions(cx *core.Scope, canonical string) *core.Persisted[gitLogViewOptions] {
	defaults := defaultGitLogViewOptions()
	return core.NewPersisted(cx, "gitLogViewOptions:"+canonical, defaults, core.PersistOptions{
		Version: 2,
		Migrate: func(from int, data json.RawMessage) (json.RawMessage, error) {
			opts := defaults
			if err := json.Unmarshal(data, &opts); err != nil {
				return nil, err
			}
			if from < 1 {
				opts.HideColumnHeaders = true
				opts.HideHash = true
				opts.HighlightMergeCommits = true
			}
			if from < 2 {
				opts.HideDiffPreview = true
			}
			return json.Marshal(opts)
		},
	})
}

func gitShelvesEqual(a, b []workspace.GitShelf) bool {
	return slices.EqualFunc(a, b, func(x, y workspace.GitShelf) bool {
		return x.ID == y.ID && x.Name == y.Name && x.Head == y.Head && x.Created.Equal(y.Created) &&
			slices.EqualFunc(x.Files, y.Files, func(fx, fy workspace.GitShelfFile) bool {
				return fx.Path == fy.Path && fx.Original == fy.Original && bytes.Equal(fx.Patch, fy.Patch)
			})
	})
}

func (w *workbench) gitActions(projectRequired func(locales.Messages) string) actionCatalog {
	gitKey, commitKey := "alt+9", "alt+0"
	if w.cx.Env().OS() == core.OSMacOS {
		gitKey, commitKey = "mod+9", "mod+0"
	}
	requireSelection := func(index bool) func(locales.Messages) string {
		return func(tr locales.Messages) string {
			if why := projectRequired(tr); why != "" {
				return why
			}
			g := w.project.Get().git
			item := g.selected.Get()
			if item.change.Path == "" || item.index != index || g.busy.Get() {
				return tr.SelectGitChange()
			}
			return ""
		}
	}
	return append(actionCatalog{
		{id: gitToolID, label: locales.Messages.Git, menu: locales.Messages.ViewMenu, shortcut: gitKey, keyWhen: core.KeyAlways,
			reason: projectRequired, run: w.toggleGit},
		{id: commitToolID, label: locales.Messages.Commit, menu: locales.Messages.ViewMenu, shortcut: commitKey, keyWhen: core.KeyAlways,
			reason: func(tr locales.Messages) string {
				if why := projectRequired(tr); why != "" {
					return why
				}
				if !w.nonModalCommit(w.project.Get()) {
					return tr.GitCommitDialogTitle()
				}
				return ""
			}, run: w.toggleCommit},
		{id: gitCommitID, label: locales.Messages.CommitAction, menu: locales.Messages.Git, shortcut: "mod+k", keyWhen: core.KeyAlways,
			reason: w.gitCommitReason, run: w.showCommit},
		{id: gitRunCommitChecksID, label: locales.Messages.GitRunCommitChecks, menu: locales.Messages.Git,
			reason: w.gitWriteReason, run: func() {
				w.gitCommit(w.project.Get(), gitCommitChecksOnly)
			}},
		{id: gitShowDiffID, label: locales.Messages.ShowGitDiff, menu: locales.Messages.Git, shortcut: "mod+d", keyWhen: core.KeyAlways,
			reason: func(tr locales.Messages) string {
				if why := projectRequired(tr); why != "" {
					return why
				}
				if w.project.Get().git.selected.Get().change.Path == "" {
					return tr.SelectGitChange()
				}
				return ""
			}, run: func() {
				tree := w.project.Get()
				w.openGitChangeDiff(tree, tree.git.selected.Get())
			}},
		{id: gitStageID, label: locales.Messages.StageChange, menu: locales.Messages.Git, reason: requireSelection(false),
			run: func() { w.stageGitSelection(false) }},
		{id: gitUnstageID, label: locales.Messages.UnstageChange, menu: locales.Messages.Git, reason: requireSelection(true),
			run: func() { w.stageGitSelection(true) }},
		{id: gitRefreshID, label: locales.Messages.RefreshGit, menu: locales.Messages.Git, reason: projectRequired,
			run: func() { w.refreshGit(w.project.Get()) }},
		{id: gitAnnotateID, label: locales.Messages.AnnotateWithGitBlame, menu: locales.Messages.Git,
			keywords: []string{"git", "blame", "annotate", "annotations"},
			reason:   w.gitAnnotateUnavailable,
			checked:  func() bool { tab := w.active.Get(); return tab != nil && tab.annotations.Get() },
			run:      func() { w.toggleGitAnnotations(w.active.Get()) }},
		{id: gitAnnotateRevisionID, label: locales.Messages.GitBlameAnnotateRevision, menu: locales.Messages.Git,
			keywords: []string{"git", "blame", "annotate", "revision"},
			reason:   w.gitAnnotateUnavailable,
			run:      func() { w.openGitAnnotateRevisionDialog(w.active.Get()) }},
	}, w.gitGutterActions()...)
}

func gitStatusEqual(a, b *workspace.GitStatus) bool {
	return a == b || a != nil && b != nil && a.Branch == b.Branch && a.Upstream == b.Upstream &&
		a.Ahead == b.Ahead && a.Behind == b.Behind && a.Index == b.Index &&
		slices.Equal(a.Changes, b.Changes) && slices.Equal(a.Ignored, b.Ignored)
}

func (g *projectGit) projectTreeStatus() *workspace.GitStatus {
	root := g.status.Get()
	nested := g.nestedStatus.Get()
	if nested == nil || (len(nested.Changes) == 0 && len(nested.Ignored) == 0) {
		return root
	}
	if root == nil {
		return nested
	}
	merged := *root
	merged.Changes = make([]workspace.GitChange, 0, len(root.Changes)+len(nested.Changes))
	merged.Changes = append(merged.Changes, root.Changes...)
	merged.Changes = append(merged.Changes, nested.Changes...)
	merged.Ignored = make([]string, 0, len(root.Ignored)+len(nested.Ignored))
	merged.Ignored = append(merged.Ignored, root.Ignored...)
	merged.Ignored = append(merged.Ignored, nested.Ignored...)
	return &merged
}

func (w *workbench) refreshGit(tree *projectTree) {
	tree.git.started.Set(true)
	tree.git.refresh.Update(func(n uint64) uint64 { return n + 1 })
}

func (w *workbench) refreshGitStatus(tree *projectTree) {
	if tree == nil || !w.gitIntegrationEnabled() {
		return
	}
	if tree.git.started.Get() || tree.git.head.Get() != nil || tree.git.status.Get() != nil ||
		len(tree.git.roots.Get()) > 0 ||
		slices.ContainsFunc(tree.root.Entries, func(entry fs.DirEntry) bool { return entry.Name() == ".git" }) {
		tree.git.refresh.Update(func(n uint64) uint64 { return n + 1 })
	}
}

func (w *workbench) toggleGit() {
	tree := w.project.Get()
	if w.hideFocusedDock(tree, gitPaneID) {
		return
	}
	w.refreshGit(tree)
	tab := tree.git.tab.Get()
	if tab.kind.isStash() && w.nonModalCommit(tree) {
		tab = gitTab{kind: gitLogTab}
	}
	w.showGitTab(tree, tab)
}

func (w *workbench) gitCommitReason(tr locales.Messages) string {
	tree := w.project.Get()
	if tree == nil {
		return tr.RequiresProject()
	}
	if !w.gitIntegrationEnabled() {
		return tr.NoGitRepository()
	}
	if tree.git.head.Get() == nil && len(tree.git.roots.Get()) == 0 && !projectHasGitEntry(tree) {
		return tr.NoGitRepository()
	}
	return ""
}

func isRefFocused(cx *core.Scope, ref *core.Ref) bool {
	if ref == nil {
		return false
	}
	f := core.FocusedRef(cx)
	return f != nil && *f == *ref
}

func clearCommitComposition(g *projectGit, ref *core.Ref) {
	if g == nil {
		return
	}
	if ref != nil && g.commitPendingRef != nil && g.commitPendingRef != ref {
		return
	}
	g.commitMessageComposing = false
	g.commitPendingSubmit = false
	g.commitPendingDialog = ""
	g.commitPendingRef = nil
}

func (w *workbench) activeCommitMessageRef(tree *projectTree) *core.Ref {
	if tree == nil {
		return nil
	}
	if w.openDialog.Get() == gitCommitDialogID {
		return &tree.git.dialogMessageRef
	}
	return &tree.git.messageRef
}

func (w *workbench) focusCommitMessage(tree *projectTree, ref *core.Ref) {
	if tree == nil || ref == nil || w.project.Get() != tree {
		return
	}
	expectedDialog := w.openDialog.Get()
	ref.Focus()
	if !isRefFocused(w.cx, ref) {
		w.cx.Post(func() {
			if w.project.Get() != tree || w.openDialog.Get() != expectedDialog {
				return
			}
			if expectedDialog == "" && (!tree.docks.visible(commitPaneID) || tree.git.commitTab.Get() != gitChangesTab) {
				return
			}
			if expectedDialog == gitCommitDialogID && (w.commitDialog == nil || w.commitDialog.tree != tree) {
				return
			}
			ref.Focus()
		})
	}
}

func (w *workbench) submitCommitFromShortcut(tree *projectTree, ref *core.Ref, operation gitCommitOperation) {
	if tree == nil || w.project.Get() != tree {
		return
	}
	g := tree.git
	if g.busy.Get() || g.savingCommit {
		return
	}
	if g.commitMessageComposing && ref != nil {
		g.commitPendingSubmit = true
		g.commitPendingOp = operation
		g.commitPendingDialog = w.openDialog.Get()
		g.commitPendingRef = ref
		ref.CommitComposition()
		return
	}
	g.commitPendingSubmit = false
	g.commitPendingDialog = ""
	g.commitPendingRef = nil
	w.gitCommit(tree, operation)
}

func (w *workbench) showCommit() {
	tree := w.project.Get()
	if tree == nil || w.gitCommitReason(locales.For(w.cx)) != "" {
		return
	}
	w.refreshGit(tree)
	if !w.nonModalCommit(tree) {
		w.openGitCommitDialog(tree)
		return
	}
	tree.docks.show(commitPaneID)
	tree.git.commitTab.Set(gitChangesTab)
	w.focusDock(tree, commitPaneID, func() { w.focusCommitMessage(tree, &tree.git.messageRef) })
}

func (w *workbench) toggleCommit() {
	tree := w.project.Get()
	if !w.hideFocusedDock(tree, commitPaneID) {
		w.showCommit()
	}
}

func (w *workbench) watchGit(cx *core.Scope, tree *projectTree) {
	g := tree.git
	hasGitEntry := slices.ContainsFunc(tree.root.Entries, func(entry fs.DirEntry) bool { return entry.Name() == ".git" })
	dirtyDirectories := core.NewMemo(cx, func() bool { return w.gitConfirmationFor(tree.root.Path).DirtyDirs == confirmationOn })
	cx.Effect(func() {
		if !w.nonModalCommit(tree) {
			cx.Untrack(func() { w.hideDock(tree, commitPaneID) })
		}
	})
	cx.Effect(func() {
		revision := g.refresh.Get()
		if !w.gitIntegrationEnabled() {
			cx.Batch(func() {
				g.roots.Set(nil)
				g.subRemotes.Set(nil)
				g.subRemotesLoaded.Set(false)
			})
			return
		}
		if g.busy.Get() {
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		ctx = tree.root.GitOperationContext(ctx)
		go func() {
			roots, _ := tree.root.GitRoots(ctx)
			var subConflicts *workspace.GitConflicts
			var subRepo *workspace.Folder
			var subRemotes []workspace.GitRemote
			for _, root := range roots {
				if root.Relative == "." {
					continue
				}
				sub, err := tree.root.GitRootFolder(root.Relative)
				if err != nil {
					continue
				}
				if rs, err := sub.GitRemotes(ctx); err == nil && len(rs) > 0 {
					subRemotes = append(subRemotes, rs...)
				}
				if subConflicts == nil {
					state, err := sub.GitConflicts(ctx)
					if err == nil && (state.InProgress() || len(state.Files) > 0 || len(state.Resolved) > 0) {
						subConflicts = &state
						subRepo = sub
					}
				}
			}
			cx.Post(func() {
				if ctx.Err() != nil || g.refresh.Get() != revision || g.busy.Get() {
					return
				}
				cx.Batch(func() {
					g.roots.Set(roots)
					g.subRemotes.Set(subRemotes)
					g.subRemotesLoaded.Set(true)
					current := g.conflicts.Get()
					if subConflicts != nil && !current.context.InProgress() && current.unresolved == 0 && current.resolved == 0 {
						g.conflicts.Set(gitOperationState{repo: subRepo, context: subConflicts.GitConflictContext, unresolved: len(subConflicts.Files), resolved: len(subConflicts.Resolved)})
						g.unmerged.Set(subConflicts.Files)
					} else if subConflicts == nil && current.repo != nil && current.repo != tree.root {
						g.conflicts.Set(gitOperationState{})
						g.unmerged.Set(nil)
					}
				})
			})
		}()
	})
	cx.Effect(func() {
		revision := g.refresh.Get()
		started := g.started.Get()
		if !w.gitIntegrationEnabled() {
			cx.Batch(func() {
				g.head.Set(nil)
				g.remotes.Set(nil)
				g.remotesLoaded.Set(false)
				g.status.Set(nil)
				g.nestedStatus.Set(nil)
				g.errorMessage.Set("")
			})
			return
		}
		staging := g.useStagingArea()
		autoChangelists := w.autoChangelists.Get() && tree.trusted.Get() && !staging
		updateChanges := started || autoChangelists || dirtyDirectories.Get() || w.gitProjectSettings(tree.root.Path).showProjectBranch()
		if g.busy.Get() || (!hasGitEntry && revision == 0) {
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		ctx = tree.root.GitOperationContext(ctx)
		go func() {
			head, headErr := tree.root.GitHead(ctx)
			var remotes []workspace.GitRemote
			var conflicts workspace.GitConflicts
			var conflictsErr error
			if headErr == nil {
				remotes, _ = tree.root.GitRemotes(ctx)
				conflicts, conflictsErr = tree.root.GitConflicts(ctx)
			}
			var status workspace.GitStatus
			var statusErr error
			var pending workspace.GitPendingChangelist
			if started || headErr == nil {
				status, statusErr = tree.root.GitStatus(ctx)
				if autoChangelists && conflictsErr == nil && statusErr == nil {
					pending = tree.root.GitPendingChangelist(ctx, conflicts.GitConflictContext, status.Index)
				}
			}
			cx.Post(func() {
				if ctx.Err() != nil || g.refresh.Get() != revision || g.busy.Get() {
					return
				}
				cx.Batch(func() {
					if headErr != nil {
						g.head.Set(nil)
						g.remotes.Set(nil)
						g.remotesLoaded.Set(true)
					} else {
						g.head.Set(&head)
						g.remotes.Set(remotes)
						g.remotesLoaded.Set(true)
						if g.errorMessage.Get() == locales.For(cx).NoGitRepository() {
							g.errorMessage.Set("")
						}
					}
					if headErr == nil || g.conflicts.Get().repo == nil || g.conflicts.Get().repo == tree.root {
						g.conflicts.Set(gitOperationState{repo: tree.root, context: conflicts.GitConflictContext, unresolved: len(conflicts.Files), resolved: len(conflicts.Resolved)})
						g.unmerged.Set(conflicts.Files)
					}
					if !started && headErr != nil {
						return
					}
					if statusErr != nil {
						g.status.Set(nil)
						g.errorMessage.Set(w.gitError(statusErr))
						return
					}
					if updateChanges {
						w.updateGitChanges(g, status, staging, conflicts.GitConflictContext, headErr == nil && conflictsErr == nil, pending)
					} else {
						g.status.Set(&status)
					}
				})
			})
		}()
	})
	w.watchNestedGitStatuses(cx, tree)
	w.watchProjectGitFiles(cx, tree)
}

func (w *workbench) updateGitChanges(g *projectGit, snapshot workspace.GitStatus, staging bool,
	operation workspace.GitConflictContext, operationKnown bool, pending workspace.GitPendingChangelist) {
	keepMissing := !operationKnown || operation.InProgress()
	if !staging {
		lists, changed := g.changelists.Get().Sync(snapshot.Changes, keepMissing)
		lists, added := lists.AddAppliedCommit(snapshot.Changes, pending)
		var pruned bool
		if operationKnown {
			lists, pruned = lists.PruneAppliedCommits(operation.Operation)
		}
		if changed || added || pruned {
			w.storeSetting(g.changelists.Set(lists))
		}
		if !keepMissing {
			g.pruneCommitIncludes(snapshot.Changes)
		}
	}
	g.status.Set(&snapshot)
	if len(snapshot.Changes) == 0 {
		g.preparedMessage.Set("")
	}
	selected := g.selected.Get()
	if selected.change.Path == "" {
		if persisted := g.selectedRow.Get(); persisted != "" {
			if _, path, ok := strings.Cut(persisted, ":"); ok && path != "" {
				selected = trackedGitSelection{change: workspace.GitChange{Path: path}, index: strings.HasPrefix(persisted, "staged:")}
			}
		}
	}
	if !keepMissing {
		if rows := g.selectedRows.Get(); len(rows) > 0 {
			existing := make(map[string]bool, len(snapshot.Changes))
			for _, c := range snapshot.Changes {
				existing[c.Path] = true
			}
			kept := slices.DeleteFunc(slices.Clone(rows), func(id string) bool {
				if strings.HasPrefix(id, gitChangelistGroupPrefix) {
					return g.changelists.Get().Find(strings.TrimPrefix(id, gitChangelistGroupPrefix)).ID == ""
				}
				_, path, ok := strings.Cut(id, ":")
				return !ok || !existing[path]
			})
			if !slices.Equal(kept, rows) {
				w.storeSetting(g.selectedRows.Set(kept))
			}
		}
	}
	for _, c := range snapshot.Changes {
		if c.Path == selected.change.Path {
			g.selected.Set(trackedGitSelection{change: c, index: c.Staged() && (selected.index || !c.Modified())})
			return
		}
	}
	g.selected.Set(trackedGitSelection{})
	if !keepMissing && g.selectedRow.Get() != "" && !strings.HasPrefix(g.selectedRow.Get(), gitChangelistGroupPrefix) {
		w.storeSetting(g.selectedRow.Set(""))
	}
}

func (w *workbench) gitError(err error) string {
	tr := locales.For(w.cx)
	var rejection *workspace.GitRemoteRejectionError
	if errors.As(err, &rejection) {
		return w.gitRemoteRejectionText(rejection)
	}
	switch {
	case errors.Is(err, workspace.ErrNoGitRepository):
		return tr.NoGitRepository()
	case errors.Is(err, workspace.ErrGitIndexChanged):
		return tr.GitIndexChanged()
	case errors.Is(err, workspace.ErrGitCommitIndexUpdate):
		return tr.GitCommitIndexUpdate()
	case errors.Is(err, workspace.ErrGitDiffChanged):
		return tr.GitDiffChanged()
	case errors.Is(err, workspace.ErrGitRefChanged):
		return tr.GitRefChanged()
	case errors.Is(err, workspace.ErrGitWorktreeChanged):
		return tr.GitWorktreeChanged()
	case errors.Is(err, workspace.ErrGitStashChanged):
		return tr.GitStashChanged()
	case errors.Is(err, workspace.ErrGitConflictChanged):
		return tr.GitConflictChanged()
	case errors.Is(err, workspace.ErrGitOperationInProgress):
		return tr.GitOperationInProgress()
	case errors.Is(err, workspace.ErrGitMergeMainline):
		return tr.GitMergeMainline()
	case errors.Is(err, workspace.ErrGitRemoteChanged):
		return tr.GitRemoteChanged()
	case errors.Is(err, workspace.ErrGitShelfChanged):
		return tr.GitShelfChanged()
	case errors.Is(err, workspace.ErrGitPatchEmpty):
		return tr.GitPatchEmpty()
	case errors.Is(err, workspace.ErrGitPatchTargets):
		return tr.GitPatchTargets()
	default:
		return tr.GitCommandFailed(err.Error())
	}
}

func (w *workbench) gitRemoteRejectionText(rej *workspace.GitRemoteRejectionError) string {
	tr := locales.For(w.cx)
	target := rej.Remote
	if rej.Branch != "" {
		if target != "" {
			target += "/" + rej.Branch
		} else {
			target = rej.Branch
		}
	}
	switch rej.Kind {
	case workspace.GitRejectNonFastForward:
		return tr.GitRejectNonFastForward(target)
	case workspace.GitRejectStaleLease:
		return tr.GitRejectStaleLease(target)
	case workspace.GitRejectRemoteHook:
		return tr.GitRejectRemoteHook(target)
	case workspace.GitRejectDiverged:
		return tr.GitRejectDiverged(target)
	case workspace.GitRejectMissingRef:
		return tr.GitRejectMissingRef(target)
	case workspace.GitRejectRemoteUnreachable:
		return tr.GitRejectRemoteUnreachable(rej.Remote)
	case workspace.GitRejectLocalChanges:
		return tr.GitRejectLocalChanges(rej.Operation)
	default:
		return tr.GitCommandFailed(rej.Error())
	}
}

func (w *workbench) stageGitSelection(index bool) {
	tree := w.project.Get()
	g := tree.git
	row := g.selected.Get()
	if g.busy.Get() || row.change.Path == "" || row.index != index {
		return
	}
	w.gitMutation(tree, func(ctx context.Context) error { return tree.root.GitStage(ctx, row.change, index) }, nil)
}

func (w *workbench) gitMutation(tree *projectTree, fn func(context.Context) error, onDone func(error)) {
	g := tree.git
	ctx := tree.tools
	if ctx == nil {
		g.errorMessage.Set(locales.ProjectRestricted(w.cx))
		return
	}
	ctx = tree.root.GitOperationContext(ctx)
	ctx = workspace.WithGitCommandLog(ctx, func(result workspace.GitCommandResult) {
		w.cx.Post(func() {
			if w.project.Get() == tree {
				g.console.Update(func(history []workspace.GitCommandResult) []workspace.GitCommandResult {
					return append(slices.Clone(history[max(0, len(history)-199):]), result)
				})
			}
		})
	})
	g.busy.Set(true)
	g.errorMessage.Set("")
	go func() {
		err := fn(ctx)
		w.cx.Post(func() {
			if w.project.Get() != tree {
				return
			}
			w.cx.Batch(func() {
				g.busy.Set(false)
				w.refreshGit(tree)
				if err != nil {
					g.errorMessage.Set(w.gitError(err))
				}
				if onDone != nil {
					onDone(err)
				}
			})
		})
	}()
}

func (w *workbench) gitCancellableMutation(tree *projectTree, label string, fn func(context.Context) error, onDone func(error)) {
	g := tree.git
	parent := tree.tools
	if parent == nil {
		g.errorMessage.Set(locales.ProjectRestricted(w.cx))
		return
	}
	opCtx, opCancel := context.WithCancel(parent)
	op := &gitActiveOperation{label: label, percent: -1, cancel: opCancel}
	ctx := tree.root.GitOperationContext(opCtx)
	ctx = workspace.WithGitCommandLog(ctx, func(result workspace.GitCommandResult) {
		w.cx.Post(func() {
			if w.project.Get() == tree {
				g.console.Update(func(history []workspace.GitCommandResult) []workspace.GitCommandResult {
					return append(slices.Clone(history[max(0, len(history)-199):]), result)
				})
			}
		})
	})
	ctx = workspace.WithGitProgress(ctx, func(progress workspace.GitProgress) {
		w.cx.Post(func() {
			if w.project.Get() != tree {
				return
			}
			cur := g.activeOp.Get()
			if cur == nil || cur.cancel == nil || cur.cancelling {
				return
			}
			next := *cur
			if progress.Stage != "" {
				next.stage = progress.Stage
			}
			next.percent = progress.Percent
			g.activeOp.Set(&next)
		})
	})
	w.cx.Batch(func() {
		g.busy.Set(true)
		g.activeOp.Set(op)
		g.errorMessage.Set("")
	})
	go func() {
		err := fn(ctx)
		opCancel()
		w.cx.Post(func() {
			if w.project.Get() != tree {
				return
			}
			w.cx.Batch(func() {
				g.activeOp.Set(nil)
				g.busy.Set(false)
				w.refreshGit(tree)
				if err != nil && !errors.Is(err, context.Canceled) {
					g.errorMessage.Set(w.gitError(err))
				}
				if onDone != nil {
					onDone(err)
				}
			})
		})
	}()
}

func (w *workbench) cancelGitActiveOperation(tree *projectTree) {
	if tree == nil {
		return
	}
	cur := tree.git.activeOp.Get()
	if cur == nil || cur.cancelling || cur.cancel == nil {
		return
	}
	next := *cur
	next.cancelling = true
	tree.git.activeOp.Set(&next)
	cur.cancel()
}

type gitLocalPreview struct {
	row   trackedGitSelection
	patch string
	whole bool
}

func (w *workbench) gitChangesView(cx *core.Scope, tree *projectTree) core.Node {
	tr, g := locales.For(cx), tree.git
	displayed := core.NewSignal(cx, gitLocalPreview{})
	stagingGroups := core.NewMemo(cx, func() bool { return g.localChanges.Get().GroupByStaging })
	cx.Effect(func() {
		s := g.selected.Get()
		whole := !stagingGroups.Get() && s.change.Staged() && s.change.Modified()
		g.refresh.Get()
		if g.busy.Get() {
			return
		}
		if s.change.Path == "" {
			displayed.Set(gitLocalPreview{})
			return
		}
		if prev := displayed.GetUntracked(); prev.row != s || prev.whole != whole {
			displayed.Set(gitLocalPreview{})
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			var text string
			var err error
			if whole {
				text, err = tree.root.GitWorkingTreeDiff(ctx, s.change)
			} else {
				text, err = tree.root.GitDiff(ctx, s.change, s.index)
			}
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree {
					return
				}
				if err != nil {
					text = w.gitError(err)
				}
				next := gitLocalPreview{row: s, patch: text, whole: whole}
				if displayed.GetUntracked() != next {
					displayed.Set(next)
				}
			})
		}()
	})
	var controls gitLocalChangesControls
	list := w.gitChangesTree(cx, tree, false, &controls)
	axis := core.NewMemo(cx, func() base.Axis { return gitLocalSplitAxis(tree) })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		return base.ResizablePanelGroup{Axis: axis.Get(), TestID: "git-local-split", Style: fill, HandleLabel: tr.ResizeGitDiff(),
			HandleStyleOf: splitHandleStyle,
			Panels: []base.ResizablePanel{
				{TestID: "git-local-files", MinSize: 75, Children: []core.Node{core.View{Style: fill, Children: []core.Node{
					w.gitLocalChangesToolbar(cx, tree, controls),
					list,
				}}}},
				{TestID: "git-local-preview", MinSize: 120, Visible: func() bool { return !g.localChanges.Get().HidePreview },
					Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
						result := displayed.Get()
						if result.row.change.Path == "" {
							return gitPanelEmpty(cx, tr.GitSelectPreviewFile)
						}
						return w.gitLocalDiffView(cx, tree, result, func() bool { return displayed.Get() == result })
					})}},
			}}
	})
}
