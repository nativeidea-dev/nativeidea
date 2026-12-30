package workbench

import (
	"context"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	gitOperationsID           = "vcs.operations"
	gitCreateRepoID           = "vcs.createRepository"
	gitAddToVcsID             = "vcs.addToVcs"
	gitCommitAndPushID        = "vcs.commitAndPush"
	gitToggleAmendID          = "vcs.toggleAmend"
	gitShowMessageHistoryID   = "vcs.showMessageHistory"
	gitShowStashesID          = "vcs.showStashes"
	gitCopyBranchNameID       = "vcs.copyBranchName"
	gitCompareWithBranchID    = "vcs.compareWithBranch"
	gitShowHistorySelectionID = "vcs.showHistoryForSelection"
	gitIgnoreSharedID         = "vcs.ignoreShared"
	gitIgnoreLocalID          = "vcs.ignoreLocal"
	gitHubCreatePRID          = "vcs.github.createPullRequest"
	gitHubCheckoutPRID        = "vcs.github.checkoutPullRequest"
	gitHubOpenInBrowserID     = "vcs.github.openInBrowser"
	gitOperationsPopupID      = "vcs-operations-popup"
)

type gitOperationsPopupState struct {
	tree    *projectTree
	invoker *core.Ref
}

func projectHasGitEntry(tree *projectTree) bool {
	if tree == nil || tree.root == nil {
		return false
	}
	if slices.ContainsFunc(tree.root.Entries, func(entry fs.DirEntry) bool { return entry.Name() == ".git" }) {
		return true
	}
	if dir := tree.dirs["."]; dir != nil && slices.ContainsFunc(dir.Entries, func(entry fs.DirEntry) bool { return entry.Name() == ".git" }) {
		return true
	}
	if tree.remote == nil && tree.root.Path != "" {
		if _, err := os.Stat(filepath.Join(tree.root.Path, ".git")); err == nil {
			return true
		}
	}
	return false
}

func resolvePathOrRootGitRoot(tree *projectTree, projectPath string) (rootRel, repoRel string, ok bool) {
	if tree == nil {
		return "", "", false
	}
	clean := path.Clean(filepath.ToSlash(strings.TrimSpace(projectPath)))
	if clean == "" || clean == "." {
		if tree.git.head.Get() != nil {
			return ".", ".", true
		}
		return "", "", false
	}
	for _, root := range tree.git.roots.Get() {
		if root.Relative == clean {
			return root.Relative, ".", true
		}
	}
	return resolveFileGitRoot(tree, clean)
}

func escapeURLPathSegments(raw string) string {
	parts := strings.Split(strings.Trim(raw, "/"), "/")
	escaped := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" {
			continue
		}
		escaped = append(escaped, url.PathEscape(seg))
	}
	return strings.Join(escaped, "/")
}

func (w *workbench) gitOperationsPopupActions(projectRequired func(locales.Messages) string) actionCatalog {
	macOS := w.cx.Env().OS() == core.OSMacOS
	opsKey := "alt+`"
	amendKey := "alt+m"
	if macOS {
		opsKey = "ctrl+v"
		amendKey = "ctrl+alt+m"
	}
	return actionCatalog{
		{
			id:       gitOperationsID,
			label:    locales.Messages.GitOperationsPopup,
			menu:     locales.Messages.Git,
			shortcut: opsKey,
			keyWhen:  core.KeyAlways,
			keywords: []string{"git", "vcs", "quick list", "operations"},
			reason:   projectRequired,
			run:      w.showGitOperationsPopup,
		},
		{
			id:       gitCreateRepoID,
			label:    locales.Messages.GitCreateRepository,
			menu:     locales.Messages.Git,
			keywords: []string{"git", "init", "create", "repository", "enable version control"},
			reason: func(tr locales.Messages) string {
				if why := projectRequired(tr); why != "" {
					return why
				}
				if !w.gitIntegrationEnabled() {
					return tr.GitIntegrationDisabled()
				}
				if why := w.trustedProjectReason(tr); why != "" {
					return why
				}
				tree := w.project.Get()
				if tree.git.head.Get() != nil || projectHasGitEntry(tree) {
					return tr.GitCreateRepositoryExists()
				}
				if tree.git.busy.Get() {
					return tr.GitOperationInProgress()
				}
				return ""
			},
			run: func() { w.createGitRepository(w.project.Get()) },
		},
		{
			id:       gitAddToVcsID,
			label:    locales.Messages.GitAddToVcs,
			menu:     locales.Messages.Git,
			shortcut: "mod+alt+a",
			keyWhen:  core.KeyAlways,
			keywords: []string{"git", "add", "stage", "track"},
			reason: func(tr locales.Messages) string {
				if why := w.gitMultiRootWriteReason(tr); why != "" {
					return why
				}
				if w.gitContextTargetPath(w.project.Get()) == "" {
					return tr.RequiresFile()
				}
				return ""
			},
			run: func() {
				tree := w.project.Get()
				if target := w.gitContextTargetPath(tree); target != "" {
					w.addPathsToGit(tree, []string{target})
				}
			},
		},
		{
			id:       gitCommitAndPushID,
			label:    locales.Messages.GitCommitAndPush,
			menu:     locales.Messages.Git,
			shortcut: "mod+alt+k",
			keyWhen:  core.KeyAlways,
			keywords: []string{"git", "commit", "push"},
			reason:   w.gitWriteReason,
			run:      w.runGitCommitAndPush,
		},
		{
			id:       gitToggleAmendID,
			label:    locales.Messages.GitToggleAmendAction,
			menu:     locales.Messages.Git,
			shortcut: amendKey,
			keywords: []string{"git", "amend", "commit"},
			reason:   w.gitWriteReason,
			checked: func() bool {
				tree := w.project.Get()
				return tree != nil && tree.git.commitAmend.Get()
			},
			run: func() {
				tree := w.project.Get()
				if tree == nil {
					return
				}
				ref := &tree.git.messageRef
				if !w.nonModalCommit(tree) && w.openDialog.Get() == gitCommitDialogID {
					ref = &tree.git.dialogMessageRef
				}
				w.toggleCommitAmend(tree, !tree.git.commitAmend.Get(), ref)
			},
		},
		{
			id:       gitShowMessageHistoryID,
			label:    locales.Messages.GitShowMessageHistoryAction,
			menu:     locales.Messages.Git,
			shortcut: "ctrl+m",
			keywords: []string{"git", "commit", "history", "message"},
			reason:   w.gitRepositoryRequired,
			run: func() {
				tree := w.project.Get()
				if tree == nil {
					return
				}
				if w.nonModalCommit(tree) {
					w.showCommit()
				} else if w.openDialog.Get() != gitCommitDialogID {
					w.openGitCommitDialog(tree)
				}
				tree.git.commitHistoryTick.Update(func(n uint64) uint64 { return n + 1 })
			},
		},
		{
			id:       gitShowStashesID,
			label:    locales.Messages.GitShowStashes,
			menu:     locales.Messages.Git,
			keywords: []string{"git", "stash", "stashes"},
			reason:   w.gitRepositoryRequired,
			run: func() {
				tree := w.project.Get()
				w.refreshGit(tree)
				if w.nonModalCommit(tree) {
					w.showCommitStashTab(tree, gitStashTab)
					return
				}
				w.showGitTab(tree, gitTab{kind: gitStashTab})
			},
		},
		{
			id:       gitCopyBranchNameID,
			label:    locales.Messages.GitCopyBranchName,
			menu:     locales.Messages.Git,
			keywords: []string{"git", "branch", "copy"},
			reason: func(tr locales.Messages) string {
				if why := w.gitRepositoryRequired(tr); why != "" {
					return why
				}
				head := w.project.Get().git.head.Get()
				if head == nil || (head.Branch == "" && head.Commit == "") {
					return tr.NoGitRepository()
				}
				return ""
			},
			run: func() {
				tree := w.project.Get()
				if tree == nil {
					return
				}
				head := tree.git.head.Get()
				if head == nil {
					return
				}
				name := head.Branch
				if name == "" {
					name = head.Commit
				}
				if name == "" {
					return
				}
				w.cx.SetClipboard(name)
				w.notify(tree, icons.Info, locales.For(w.cx).GitBranchNameCopied(name), "")
			},
		},
		{
			id:       gitCompareWithBranchID,
			label:    locales.Messages.GitCompareWithBranch,
			menu:     locales.Messages.Git,
			keywords: []string{"git", "compare", "branch", "diff"},
			reason:   w.gitAnyRepositoryRequired,
			run: func() {
				w.showGitBranches(nil)
			},
		},
		{
			id:       gitShowHistorySelectionID,
			label:    locales.Messages.GitShowHistoryForSelection,
			menu:     locales.Messages.Git,
			keywords: []string{"git", "history", "selection", "lines"},
			reason: func(tr locales.Messages) string {
				if why := w.gitAnyRepositoryRequired(tr); why != "" {
					return why
				}
				tab := w.active.Get()
				if tab == nil || tab.disk == nil || tab.disk.Kind != workspace.TextFile || !filepath.IsLocal(tab.path.Get()) {
					return tr.RequiresTextEditor()
				}
				if strings.TrimSpace(comparisonSelection(tab)) == "" {
					return tr.RequiresTextEditor()
				}
				if _, _, ok := resolveFileGitRoot(w.project.Get(), tab.path.Get()); !ok {
					return tr.NoGitRepository()
				}
				return ""
			},
			run: func() {
				w.showGitSelectionHistory(w.project.Get(), w.active.Get())
			},
		},
		{
			id:       gitIgnoreSharedID,
			label:    locales.Messages.GitIgnoreShared,
			menu:     locales.Messages.Git,
			keywords: []string{"git", "ignore", "gitignore"},
			reason: func(tr locales.Messages) string {
				if why := w.gitMultiRootWriteReason(tr); why != "" {
					return why
				}
				target := w.gitContextTargetPath(w.project.Get())
				if target == "" || target == "." {
					return tr.RequiresFile()
				}
				if _, _, ok := resolveFileGitRoot(w.project.Get(), target); !ok {
					return tr.NoGitRepository()
				}
				return ""
			},
			run: func() {
				tree := w.project.Get()
				if target := w.gitContextTargetPath(tree); target != "" && target != "." {
					w.addPathsToGitIgnore(tree, []string{target}, false)
				}
			},
		},
		{
			id:       gitIgnoreLocalID,
			label:    locales.Messages.GitIgnoreLocal,
			menu:     locales.Messages.Git,
			keywords: []string{"git", "ignore", "exclude"},
			reason: func(tr locales.Messages) string {
				if why := w.gitMultiRootWriteReason(tr); why != "" {
					return why
				}
				target := w.gitContextTargetPath(w.project.Get())
				if target == "" || target == "." {
					return tr.RequiresFile()
				}
				if _, _, ok := resolveFileGitRoot(w.project.Get(), target); !ok {
					return tr.NoGitRepository()
				}
				return ""
			},
			run: func() {
				tree := w.project.Get()
				if target := w.gitContextTargetPath(tree); target != "" && target != "." {
					w.addPathsToGitIgnore(tree, []string{target}, true)
				}
			},
		},
		{
			id:       gitHubCreatePRID,
			label:    locales.Messages.GitHubCreatePullRequest,
			menu:     locales.Messages.Git,
			keywords: []string{"github", "pull request", "create", "pr"},
			reason:   w.gitAnyRepositoryRequired,
			run: func() {
				w.openGitHubCompareOrPR(w.project.Get(), true)
			},
		},
		{
			id:       gitHubCheckoutPRID,
			label:    locales.Messages.GitHubCheckoutPullRequest,
			menu:     locales.Messages.Git,
			keywords: []string{"github", "pull request", "checkout", "pr"},
			reason:   w.gitAnyRepositoryRequired,
			run: func() {
				tree := w.project.Get()
				w.showGitTab(tree, gitTab{kind: gitPullRequestsTab})
			},
		},
		{
			id:       gitHubOpenInBrowserID,
			label:    locales.Messages.GitHubOpenInBrowser,
			menu:     locales.Messages.Git,
			keywords: []string{"github", "browser", "open", "web"},
			reason:   w.gitAnyRepositoryRequired,
			run: func() {
				w.openGitHubCompareOrPR(w.project.Get(), false)
			},
		},
	}
}

func (w *workbench) gitContextTargetPath(tree *projectTree) string {
	if tree == nil {
		return ""
	}
	pane := w.pane.Get()
	if pane == "project" {
		selected := strings.TrimSpace(tree.selected.Get())
		if selected != "" && !strings.HasPrefix(selected, "\x00") {
			return path.Clean(filepath.ToSlash(selected))
		}
	}
	if pane == commitPaneID || pane == gitPaneID {
		if sel := tree.git.selected.Get().change.Path; sel != "" {
			return path.Clean(filepath.ToSlash(sel))
		}
	}
	if tab := w.active.Get(); tab != nil && tab.disk != nil && filepath.IsLocal(tab.path.Get()) {
		return path.Clean(filepath.ToSlash(tab.path.Get()))
	}
	if selected := strings.TrimSpace(tree.selected.Get()); selected != "" && !strings.HasPrefix(selected, "\x00") {
		return path.Clean(filepath.ToSlash(selected))
	}
	return ""
}

func (w *workbench) runGitCommitAndPush() {
	tree := w.project.Get()
	if tree == nil || w.gitWriteReason(locales.For(w.cx)) != "" {
		return
	}
	if tree.git.commitMessageComposing {
		w.submitCommitFromShortcut(tree, w.activeCommitMessageRef(tree), gitCommitAndPush)
		return
	}
	attempt := w.commitAttempt(tree)
	if !w.nonModalCommit(tree) || (strings.TrimSpace(attempt.message) == "" && !attempt.amend) ||
		(len(attempt.files) == 0 && !attempt.amend && !attempt.indexOnly) {
		w.showCommit()
		return
	}
	w.submitCommitFromShortcut(tree, w.activeCommitMessageRef(tree), gitCommitAndPush)
}

func (w *workbench) createGitRepository(tree *projectTree) {
	if tree == nil || !w.gitIntegrationEnabled() || !tree.trusted.Get() || tree.git.busy.Get() ||
		tree.git.head.Get() != nil || projectHasGitEntry(tree) {
		return
	}
	tr := locales.For(w.cx)
	w.gitMutation(tree, func(ctx context.Context) error {
		return tree.root.GitInit(ctx)
	}, func(err error) {
		if err == nil {
			w.syncProject(tree)
			w.refreshGit(tree)
			w.notify(tree, icons.Info, tr.GitCreateRepositoryDone(), filepath.Base(tree.root.Path))
		}
	})
}

func (w *workbench) addPathsToGit(tree *projectTree, paths []string) {
	if tree == nil || len(paths) == 0 || w.gitMultiRootWriteReason(locales.For(w.cx)) != "" {
		return
	}
	type rootBatch struct {
		rootRel string
		paths   []string
	}
	var batches []rootBatch
	index := make(map[string]int)
	for _, p := range paths {
		rootRel, repoRel, ok := resolvePathOrRootGitRoot(tree, p)
		if !ok {
			continue
		}
		idx, exists := index[rootRel]
		if !exists {
			idx = len(batches)
			index[rootRel] = idx
			batches = append(batches, rootBatch{rootRel: rootRel})
		}
		if !slices.Contains(batches[idx].paths, repoRel) {
			batches[idx].paths = append(batches[idx].paths, repoRel)
		}
	}
	if len(batches) == 0 {
		return
	}
	tr := locales.For(w.cx)
	w.gitMutation(tree, func(ctx context.Context) error {
		for _, batch := range batches {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			repo, err := tree.root.GitRootFolder(batch.rootRel)
			if err != nil {
				return err
			}
			if err := repo.GitAddPaths(ctx, batch.paths); err != nil {
				return err
			}
		}
		return nil
	}, func(err error) {
		if err == nil {
			w.syncProject(tree)
			w.notify(tree, icons.Info, tr.GitAddToVcsDone(), strings.Join(paths, ", "))
		}
	})
}

func (w *workbench) addPathsToGitIgnore(tree *projectTree, paths []string, local bool) {
	if tree == nil || len(paths) == 0 || w.gitMultiRootWriteReason(locales.For(w.cx)) != "" {
		return
	}
	type rootBatch struct {
		rootRel string
		paths   []string
	}
	var batches []rootBatch
	index := make(map[string]int)
	for _, p := range paths {
		rootRel, repoRel, ok := resolveFileGitRoot(tree, p)
		if !ok || repoRel == "" || repoRel == "." {
			continue
		}
		idx, exists := index[rootRel]
		if !exists {
			idx = len(batches)
			index[rootRel] = idx
			batches = append(batches, rootBatch{rootRel: rootRel})
		}
		if !slices.Contains(batches[idx].paths, repoRel) {
			batches[idx].paths = append(batches[idx].paths, repoRel)
		}
	}
	if len(batches) == 0 {
		return
	}
	tr := locales.For(w.cx)
	fileLabel := tr.GitIgnoreShared()
	if local {
		fileLabel = tr.GitIgnoreLocal()
	}
	w.gitMutation(tree, func(ctx context.Context) error {
		for _, batch := range batches {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			repo, err := tree.root.GitRootFolder(batch.rootRel)
			if err != nil {
				return err
			}
			if err := repo.GitAddToIgnore(ctx, batch.paths, local); err != nil {
				return err
			}
		}
		return nil
	}, func(err error) {
		if err == nil {
			w.syncProject(tree)
			w.notify(tree, icons.Info, tr.GitAddedToIgnore(fileLabel), strings.Join(paths, ", "))
		}
	})
}

func (w *workbench) showGitSelectionHistory(tree *projectTree, tab *buffer) {
	if tree == nil || tab == nil || tab.disk == nil || !filepath.IsLocal(tab.path.Get()) {
		return
	}
	startLine, endLine := editorSelectedLineRange(tab)
	if startLine < 1 || endLine < startLine {
		return
	}
	target := fmt.Sprintf("%s\x00%d\x00%d", path.Clean(filepath.ToSlash(tab.path.Get())), startLine, endLine)
	w.showGitTab(tree, gitTab{kind: gitSelectionHistoryTab, target: target})
}

func editorSelectedLineRange(tab *buffer) (int, int) {
	if tab == nil {
		return 0, 0
	}
	selections := tab.ref.Selections()
	if len(selections) == 0 {
		return 0, 0
	}
	main := selections[len(selections)-1]
	start, end := main.Anchor, main.Head
	if start.Line > end.Line || (start.Line == end.Line && start.Column > end.Column) {
		start, end = end, start
	}
	endLine := end.Line
	if end.Column == 0 && endLine > start.Line {
		endLine--
	}
	return start.Line + 1, endLine + 1
}

func (w *workbench) openGitHubCompareOrPR(tree *projectTree, createPR bool) {
	if tree == nil || tree.tools == nil {
		return
	}
	ctx := tree.tools
	rootRel := w.initialGitRoot(tree, gitEffectiveRoots(tree))
	var repoFilePath string
	if tab := w.active.Get(); tab != nil && tab.disk != nil && filepath.IsLocal(tab.path.Get()) {
		if resolvedRoot, rel, ok := resolveFileGitRoot(tree, tab.path.Get()); ok {
			rootRel = resolvedRoot
			repoFilePath = rel
		}
	}
	go func() {
		repoFolder, err := tree.root.GitRootFolder(rootRel)
		var state workspace.GitRemoteState
		if err == nil {
			state, err = repoFolder.GitRemoteState(ctx)
		}
		w.cx.Post(func() {
			if ctx.Err() != nil || w.project.Get() != tree {
				return
			}
			tr := locales.For(w.cx)
			if err != nil {
				w.notify(tree, icons.Warning, tr.MenuGitHub(), w.gitError(err))
				return
			}
			var repo workspace.GitHubRepoRef
			found := false
			for _, remote := range state.Remotes {
				if remote.Name == "origin" {
					if parsed, ok := workspace.ParseGitHubRemote(remote.URL); ok {
						repo, found = parsed, true
						break
					}
				}
			}
			if !found {
				for _, remote := range state.Remotes {
					if parsed, ok := workspace.ParseGitHubRemote(remote.URL); ok {
						repo, found = parsed, true
						break
					}
				}
			}
			if !found {
				if createPR {
					w.showGitTab(tree, gitTab{kind: gitPullRequestsTab})
					return
				}
				w.notify(tree, icons.Warning, tr.MenuGitHub(), tr.GitHubNoRemoteURL())
				return
			}
			baseURL := fmt.Sprintf("https://%s/%s/%s", repo.Host, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo))
			target := baseURL
			branch := state.Head.Branch
			if createPR {
				if branch != "" {
					target = baseURL + "/compare/" + escapeURLPathSegments(branch) + "?expand=1"
				} else {
					target = baseURL + "/compare"
				}
			} else if repoFilePath != "" {
				ref := branch
				if ref == "" {
					ref = state.Head.Commit
				}
				if ref != "" {
					target = baseURL + "/blob/" + escapeURLPathSegments(ref) + "/" + escapeURLPathSegments(repoFilePath)
				}
			}
			w.cx.OpenURL(target, nil)
		})
	}()
}

func (w *workbench) showGitOperationsPopup() {
	tree := w.project.Get()
	if tree == nil || w.openDialog.Get() != "" || w.closing.Get() || w.confirming {
		return
	}
	w.gitOpsPopup = &gitOperationsPopupState{
		tree:    tree,
		invoker: core.FocusedRef(w.cx),
	}
	w.openDialog.Set(gitOperationsPopupID)
}

type gitOperationPopupItem struct {
	header    bool
	separator bool
	label     string
	icon      glyph
	actionID  string
	disabled  bool
	shortcut  string
	run       func()
}

func (w *workbench) gitOperationPopupItems(tr locales.Messages, tree *projectTree) []gitOperationPopupItem {
	inGit := tree != nil && w.gitIntegrationEnabled() && (tree.git.head.Get() != nil || len(tree.git.roots.Get()) > 0)
	pane := w.pane.Get()
	fromAction := func(id string, icon glyph) gitOperationPopupItem {
		a := w.actions.byID(id)
		return gitOperationPopupItem{
			label:    a.label(tr),
			icon:     icon,
			actionID: id,
			disabled: a.unavailable(tr, pane) != "",
			shortcut: w.primaryShortcut(a),
			run:      func() { w.runActionIn(id, pane) },
		}
	}
	if !inGit {
		return []gitOperationPopupItem{
			fromAction(gitCreateRepoID, icons.Branch),
			{separator: true},
			fromAction(localHistoryActionID, icons.History),
		}
	}
	return []gitOperationPopupItem{
		{header: true, label: tr.Git()},
		fromAction(gitCommitID, icons.Commit),
		fromAction(gitRollbackID, icons.Undo),
		{separator: true},
		fromAction(gitShowHistoryID, icons.History),
		fromAction(gitAnnotateID, icons.History),
		fromAction(gitShowDiffID, icons.Diff),
		fromAction(gitCompareWithBranchID, icons.Diff),
		{separator: true},
		fromAction(gitBranchesID, icons.Branch),
		fromAction(gitCopyBranchNameID, icons.Copy),
		fromAction(gitPushID, icons.GitPush),
		fromAction(gitStashID, icons.Archive),
		fromAction(gitUnstashID, icons.Unshelve),
		{separator: true},
		fromAction(gitWorktreesID, icons.Branch),
		fromAction(gitAddToVcsID, icons.Plus),
		fromAction(gitResolveConflictsID, icons.GitResolve),
		{separator: true},
		fromAction(localHistoryActionID, icons.History),
	}
}

func (w *workbench) gitOperationsPopupView(cx *core.Scope) core.Node {
	return core.Show{
		When: func() bool { return w.openDialog.Get() == gitOperationsPopupID && w.gitOpsPopup != nil },
		Then: func(cx *core.Scope) core.Node {
			d, tr := w.gitOpsPopup, locales.For(cx)
			if d == nil {
				return nil
			}
			items := w.gitOperationPopupItems(tr, d.tree)
			actionIndices := make([]int, 0, len(items))
			numberByIndex := make(map[int]int)
			for i, item := range items {
				if item.header || item.separator {
					continue
				}
				actionIndices = append(actionIndices, i)
				if len(actionIndices) <= 9 {
					numberByIndex[i] = len(actionIndices)
				}
			}
			firstEnabled := -1
			for _, idx := range actionIndices {
				if !items[idx].disabled {
					firstEnabled = idx
					break
				}
			}
			active := core.NewSignal(cx, firstEnabled)
			refs := make([]core.Ref, len(items))
			closePopup := func(restoreFocus bool) {
				if w.openDialog.Get() != gitOperationsPopupID || w.gitOpsPopup != d {
					return
				}
				w.openDialog.Set("")
				w.gitOpsPopup = nil
				if restoreFocus && d.invoker != nil {
					invoker, ownerTree := d.invoker, d.tree
					w.cx.Post(func() {
						if !w.closing.Get() && w.project.Get() == ownerTree && w.openDialog.Get() == "" {
							invoker.Focus()
						}
					})
				}
			}
			trigger := func(index int) {
				if w.gitOpsPopup != d || index < 0 || index >= len(items) {
					return
				}
				item := items[index]
				if item.header || item.separator || item.disabled || item.run == nil {
					return
				}
				ownerTree, run := d.tree, item.run
				closePopup(false)
				w.cx.Post(func() {
					if !w.closing.Get() && w.project.Get() == ownerTree && w.openDialog.Get() == "" {
						run()
					}
				})
			}
			move := func(delta int) {
				if len(actionIndices) == 0 {
					return
				}
				cur := slices.Index(actionIndices, active.Get())
				for step := 1; step <= len(actionIndices); step++ {
					nextPos := (cur + delta*step + len(actionIndices)*step) % len(actionIndices)
					idx := actionIndices[nextPos]
					if !items[idx].disabled {
						active.Set(idx)
						refs[idx].Focus()
						refs[idx].Reveal(core.RevealOptions{Vertical: core.ScrollAlignNearest})
						return
					}
				}
			}
			cx.Post(func() {
				if w.gitOpsPopup == d && w.openDialog.Get() == gitOperationsPopupID &&
					w.project.Get() == d.tree && firstEnabled >= 0 && firstEnabled < len(refs) {
					refs[firstEnabled].Focus()
				}
			})
			macOS := cx.Env().OS() == core.OSMacOS
			lang := cx.Env().Language()
			rows := make([]core.Node, 0, len(items))
			for i, item := range items {
				idx := i
				if item.separator {
					rows = append(rows, welcomeMenuSeparator(cx))
					continue
				}
				if item.header {
					rows = append(rows, core.Text{
						Content: item.label,
						Style:   core.Style{Padding: core.Symmetric(4, 10), FontSize: labelSize, FontWeight: ui.Semibold, Color: core.ColorTextMuted},
					})
					continue
				}
				numBadge := core.View{Style: core.Style{Width: core.Pt(16), FlexShrink: core.NoShrink}}
				if num, ok := numberByIndex[idx]; ok {
					numBadge = core.View{
						Style: center.Merge(core.Style{Width: core.Pt(16), FlexShrink: core.NoShrink}),
						Children: []core.Node{core.Text{
							Content: strconv.Itoa(num),
							Style:   core.Style{FontSize: labelSize, FontFamily: codeFont, Color: core.ColorTextMuted},
						}},
					}
				}
				textRole, iconRole := "strong", "icon"
				if item.disabled {
					textRole, iconRole = "faint", "faint"
				}
				rowChildren := []core.Node{
					numBadge,
					icons.View(item.icon, 14, role(cx, iconRole)),
					core.Text{Content: item.label, MaxLines: 1, Style: fill.Merge(core.Style{TextOverflow: core.EllipsizeTail, Color: core.ThemeColor(textRole)})},
				}
				if item.shortcut != "" {
					rowChildren = append(rowChildren, core.Text{
						Content:  core.KeyLabel(item.shortcut, cx.Env().OS(), macOS, lang),
						MaxLines: 1,
						Style:    core.Style{FontSize: labelSize, FlexShrink: core.NoShrink, Margin: core.Edges{Left: 8}, Color: core.ColorTextMuted},
					})
				}
				rows = append(rows, core.View{
					Ref:      &refs[idx],
					TestID:   "vcs-operations." + item.actionID,
					Role:     core.RoleMenuItem,
					Label:    item.label,
					Disabled: func() bool { return item.disabled },
					Style:    row.Merge(core.Style{Gap: 6, Height: core.Pt(26), Padding: core.Symmetric(0, 8), Margin: core.Symmetric(0, 4), CornerRadius: 5}),
					StyleFunc: func() core.Style {
						if active.Get() == idx && !item.disabled {
							return core.Style{Background: cx.Palette().Selection}
						}
						return hoverStyle(cx)
					},
					OnFocus: func() { active.Set(idx) },
					OnMouseEnter: func(core.MouseEvent) {
						if !item.disabled {
							active.Set(idx)
						}
					},
					OnPress:  func(core.PressEvent) { trigger(idx) },
					Children: rowChildren,
				})
			}

			dialog := centeredDialog(cx, 360)
			dialog.TestID = gitOperationsPopupID
			dialog.LabelFunc = tr.GitOperationsTitle
			dialog.DefaultOpen = true
			dialog.NoCloseOnEscape = true
			dialog.OnCancel = func() { closePopup(true) }
			dialog.Children = []core.Node{
				core.Dynamic(func(cx *core.Scope) core.Node {
					cx.Effect(func() {
						if w.project.Get() != d.tree {
							closePopup(false)
							return
						}
						cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() { closePopup(true) })
						cx.OnKeyWith("down", core.KeyOptions{When: core.KeyAlways, Repeat: true}, func() { move(1) })
						cx.OnKeyWith("up", core.KeyOptions{When: core.KeyAlways, Repeat: true}, func() { move(-1) })
						cx.OnKeyWith("enter", core.KeyOptions{When: core.KeyAlways}, func() { trigger(active.Get()) })
						for num := 1; num <= 9 && num <= len(actionIndices); num++ {
							idx := actionIndices[num-1]
							key := strconv.Itoa(num)
							cx.OnKeyWith(key, core.KeyOptions{When: core.KeyAlways}, func() { trigger(idx) })
						}
					})
					return centeredDialogTitle(cx, tr.GitOperationsTitle, func() { closePopup(true) }, nil)
				}),
				core.Scroll{
					TestID: "vcs-operations.list",
					Style:  core.Style{MaxHeight: core.Pt(420), Padding: core.Symmetric(4, 0)},
					Children: []core.Node{
						core.View{Role: core.RoleMenu, Label: tr.GitOperationsTitle(), Style: core.Style{Gap: 1}, Children: rows},
					},
				},
			}
			return dialog
		},
	}
}

// gitContextMenuItems builds the contextual Git submenu shared by Project Tree
// (both files and directories), Editor Tabs, and Editor Content.
func (w *workbench) gitContextMenuItems(cx *core.Scope, tree *projectTree, targetPath string, isFile, hasSelection bool) []desktop.MenuItem {
	tr := locales.For(cx)
	cleanPath := path.Clean(filepath.ToSlash(strings.TrimSpace(targetPath)))
	if cleanPath == "" {
		cleanPath = "."
	}
	menuIcon := func(icon glyph) desktop.MenuIcon { return desktop.MenuIcon{SVG: icon.SVG(cx.Dark(), 14)} }
	withIcon := func(item desktop.MenuItem, icon glyph) desktop.MenuItem {
		item.Icon = menuIcon(icon)
		return item
	}
	writeDisabled := w.gitMultiRootWriteReason(tr) != ""
	var matchingChanges []workspace.GitChange
	if status := tree.git.projectTreeStatus(); status != nil {
		for _, ch := range status.Changes {
			chPath := path.Clean(filepath.ToSlash(ch.Path))
			if cleanPath == "." || chPath == cleanPath || strings.HasPrefix(chPath, cleanPath+"/") {
				matchingChanges = append(matchingChanges, ch)
			}
		}
	}
	commitLabel := tr.CommitAction()
	if isFile {
		commitLabel = tr.GitCommitFile()
	} else if cleanPath != "." {
		commitLabel = tr.GitCommitDirectory()
	}
	commitItem := desktop.MenuItem{
		Label:    commitLabel,
		Icon:     menuIcon(icons.Commit),
		Shortcut: w.primaryShortcut(w.actions.byID(gitCommitID)),
		Disabled: writeDisabled,
		OnSelect: func() {
			if len(matchingChanges) > 0 {
				w.includeChangelist(tree, matchingChanges)
			} else {
				w.showCommit()
			}
		},
	}
	_, _, canAdd := resolvePathOrRootGitRoot(tree, cleanPath)
	addItem := desktop.MenuItem{
		Label:    tr.GitAddAction(),
		Icon:     menuIcon(icons.Plus),
		Shortcut: w.primaryShortcut(w.actions.byID(gitAddToVcsID)),
		Disabled: writeDisabled || !canAdd,
		OnSelect: func() { w.addPathsToGit(tree, []string{cleanPath}) },
	}

	items := []desktop.MenuItem{commitItem, addItem}
	if _, _, canIgnore := resolveFileGitRoot(tree, cleanPath); cleanPath != "." && canIgnore {
		items = append(items, desktop.MenuItem{
			Label:    tr.GitAddToGitignore(),
			Disabled: writeDisabled,
			Items: []desktop.MenuItem{
				{Label: tr.GitIgnoreShared(), Disabled: writeDisabled, OnSelect: func() { w.addPathsToGitIgnore(tree, []string{cleanPath}, false) }},
				{Label: tr.GitIgnoreLocal(), Disabled: writeDisabled, OnSelect: func() { w.addPathsToGitIgnore(tree, []string{cleanPath}, true) }},
			},
		})
	}
	items = append(items, desktop.MenuItem{Separator: true})

	if isFile {
		active := w.active.Get()
		canAnnotate := active != nil && path.Clean(filepath.ToSlash(active.path.Get())) == cleanPath && w.canAnnotateBuffer(active)
		annotateItem := desktop.MenuItem{
			Label:     tr.AnnotateWithGitBlame(),
			Icon:      menuIcon(icons.History),
			Checkable: canAnnotate,
			Checked:   canAnnotate && active.annotations.Get(),
			Disabled:  !canAnnotate && !filepath.IsLocal(filepath.FromSlash(cleanPath)),
			OnSelect: func() {
				if active != nil && path.Clean(filepath.ToSlash(active.path.Get())) == cleanPath {
					w.toggleGitAnnotations(active)
					return
				}
				w.openEditor(tree.root, filepath.FromSlash(cleanPath), editorOpening{
					inEditor: true,
					onReady: func(tab *buffer) {
						if tab != nil && w.canAnnotateBuffer(tab) && !tab.annotations.Get() {
							w.toggleGitAnnotations(tab)
						}
					},
				})
			},
		}
		items = append(items, annotateItem)
	}

	diffDisabled := len(matchingChanges) == 0
	historyLabel := tr.MenuShowHistory()
	if isFile {
		historyLabel = tr.ShowGitFileHistory()
	}
	items = append(items,
		desktop.MenuItem{
			Label:    tr.ShowGitDiff(),
			Icon:     menuIcon(icons.Diff),
			Shortcut: w.primaryShortcut(w.actions.byID(gitShowDiffID)),
			Disabled: diffDisabled,
			OnSelect: func() {
				if len(matchingChanges) > 0 {
					w.openGitChangeDiff(tree, trackedGitSelection{change: matchingChanges[0]})
				}
			},
		},
		withIcon(w.menuAction(tr, gitCompareWithBranchID), icons.Diff),
		desktop.MenuItem{
			Label: historyLabel,
			Icon:  menuIcon(icons.History),
			OnSelect: func() {
				if cleanPath == "." {
					w.runAction(gitShowLogID)
					return
				}
				w.showGitFileHistory(tree, filepath.FromSlash(cleanPath))
			},
		},
	)
	if hasSelection {
		items = append(items, withIcon(w.menuAction(tr, gitShowHistorySelectionID), icons.History))
	}
	rollbackPaths := make([]string, 0, len(matchingChanges))
	for _, ch := range matchingChanges {
		if !ch.Conflicted() {
			rollbackPaths = append(rollbackPaths, ch.Path)
		}
	}
	items = append(items,
		desktop.MenuItem{
			Label:    tr.GitRollbackAction(),
			Icon:     menuIcon(icons.Undo),
			Shortcut: w.primaryShortcut(w.actions.byID(gitRollbackID)),
			Disabled: writeDisabled || len(rollbackPaths) == 0,
			OnSelect: func() { w.openGitRollbackDialog(tree, rollbackPaths) },
		},
		desktop.MenuItem{Separator: true},
		withIcon(w.menuAction(tr, gitPushID), icons.GitPush),
		withIcon(w.menuAction(tr, gitPullID), icons.GitPull),
		withIcon(w.menuAction(tr, gitFetchID), icons.GitFetch),
		desktop.MenuItem{Separator: true},
		w.menuAction(tr, gitMergeID),
		w.menuAction(tr, gitRebaseID),
		desktop.MenuItem{Separator: true},
		withIcon(w.menuAction(tr, gitBranchesID), icons.Branch),
		withIcon(w.menuAction(tr, gitNewBranchID), icons.Plus),
		withIcon(w.menuAction(tr, gitNewTagID), icons.Tag),
		w.menuAction(tr, gitResetHeadID),
		desktop.MenuItem{Separator: true},
		withIcon(w.menuAction(tr, gitStashID), icons.Archive),
		withIcon(w.menuAction(tr, gitUnstashID), icons.Unshelve),
		desktop.MenuItem{Separator: true},
		desktop.MenuItem{
			Label: tr.MenuGitHub(),
			Icon:  menuIcon(icons.GitHub),
			Items: w.gitHubSubmenuItems(tr),
		},
		w.menuAction(tr, gitManageRemotesID),
		desktop.MenuItem{
			Label:    tr.MenuGitClone(),
			Icon:     menuIcon(icons.GitPull),
			OnSelect: func() { w.runAction(cloneProjectID) },
		},
	)
	return items
}

func (w *workbench) gitHubSubmenuItems(tr locales.Messages) []desktop.MenuItem {
	labeled := func(id, label string) desktop.MenuItem {
		item := w.menuAction(tr, id)
		item.Label = label
		return item
	}
	return []desktop.MenuItem{
		labeled(gitPullRequestsID, tr.MenuViewPullRequests()),
		w.menuAction(tr, gitHubCreatePRID),
		w.menuAction(tr, gitHubCheckoutPRID),
		w.menuAction(tr, gitHubOpenInBrowserID),
		w.menuAction(tr, gitHubCreateGistID),
		w.menuAction(tr, gitHubShareProjectID),
		w.menuAction(tr, gitHubActionsActionID),
	}
}
