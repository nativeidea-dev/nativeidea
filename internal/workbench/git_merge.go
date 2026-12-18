package workbench

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/merge"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type gitMergeSession struct {
	tree     *projectTree
	repo     *workspace.Folder
	path     string
	input    *editorInput
	content  *core.Signal[*gitMergeContent]
	revision *core.Signal[uint64]
	version  *core.Signal[uint64]
	loading  *core.Signal[bool]
	message  *core.Signal[string]
	panes    *gitMergePanes
}

func (s *gitMergeSession) folder() *workspace.Folder {
	if s.repo != nil {
		return s.repo
	}
	return s.tree.root
}

type gitMergeContent struct {
	conflict workspace.GitConflict
	draft    *merge.Draft
}

func (w *workbench) openGitMerge(tree *projectTree, path string) {
	w.openGitMergeFor(tree, tree.root, path)
}

func (w *workbench) openGitMergeFor(tree *projectTree, repo *workspace.Folder, path string) {
	if tree != w.project.Get() || w.closing.Get() {
		return
	}
	if repo == nil {
		repo = tree.root
	}
	key := "merge\x00" + gitProjectPathForRepo(tree, repo, path)
	for _, b := range w.allTabs() {
		if b.input != nil && b.input.key == key {
			w.activateTab(b, true)
			return
		}
	}
	s := &gitMergeSession{tree: tree, repo: repo, path: path, content: core.NewSignal(w.cx, (*gitMergeContent)(nil)),
		revision: core.NewSignal(w.cx, uint64(0)), version: core.NewSignal(w.cx, uint64(0)),
		loading: core.NewSignal(w.cx, true), message: core.NewSignal(w.cx, "")}
	s.input = &editorInput{key: key, icon: icons.Diff,
		title:        func(tr locales.Messages) string { return tr.GitMergeTab(filepath.Base(path)) },
		view:         func(cx *core.Scope, tab *buffer) core.Node { return w.gitMergeView(cx, tab, s) },
		discardTitle: locales.Messages.GitMergeCancel, discardMessage: locales.Messages.GitMergeCancelPrompt,
		draftModified: func() bool {
			c := s.content.Get()
			s.version.Get()
			return c != nil && c.draft != nil && c.draft.Modified()
		},
	}
	w.openInput(s.input)
}

func (w *workbench) loadGitMerge(cx *core.Scope, s *gitMergeSession) {
	s.revision.Get()
	if !s.loading.GetUntracked() {
		return
	}
	autoApply := w.gitMergeAutoApply.Get()
	ctx, cancel := context.WithCancel(cx.Context())
	cx.Cleanup(cancel)
	go func() {
		conflict, err := s.folder().GitReadConflict(ctx, s.path)
		content := &gitMergeContent{conflict: conflict}
		if err == nil && conflict.Text {
			content.draft = merge.New(conflict.Base, conflict.Yours, conflict.Theirs)
			if autoApply {
				content.draft.ApplyNonConflicting(merge.Base)
			}
		}
		cx.Post(func() {
			if ctx.Err() != nil || w.project.Get() != s.tree {
				return
			}
			if err != nil {
				s.message.Set(w.gitError(err))
			} else {
				s.message.Set("")
				s.content.Set(content)
			}
			s.loading.Set(false)
		})
	}()
}

func (w *workbench) reloadGitMerge(s *gitMergeSession) {
	if w.project.Get() != s.tree || s.tree.git.busy.Get() || w.closing.Get() {
		return
	}
	reload := func() {
		s.message.Set("")
		s.loading.Set(true)
		s.revision.Update(func(n uint64) uint64 { return n + 1 })
	}
	if !s.input.draftModified() {
		reload()
		return
	}
	tr := locales.For(w.cx)
	w.confirmGitMerge(tr.Reload(), tr.GitMergeReloadPrompt(), tr.GitMergeDiscard(), true, reload)
}

func (w *workbench) confirmGitMerge(title, message, label string, discard bool, run func()) {
	w.openConfirmDialog(title, message, label, discard, run)
}

// Merge actions freeze their reviewed versions and text before leaving the
// engine. The source document may also be open in another editor group.
func (w *workbench) applyGitMerge(s *gitMergeSession, c *gitMergeContent, side *workspace.GitConflictSide) {
	tr := locales.For(w.cx)
	version := s.version.Get()
	apply := func() {
		tree, repo := s.tree, s.folder()
		if w.project.Get() != tree || s.content.Get() != c || s.version.Get() != version ||
			s.loading.Get() || w.closing.Get() || tree.git.busy.Get() || !tree.trusted.Get() ||
			!w.conflictSourceClean(tree, gitProjectPathForRepo(tree, repo, s.path), s.message) {
			return
		}
		var text string
		if c.draft != nil {
			text = c.draft.Text
		}
		review := c.conflict
		s.message.Set("")
		w.gitMutation(tree, func(ctx context.Context) error {
			if side != nil {
				return repo.GitAcceptConflict(ctx, review, *side)
			}
			var err error
			review, err = repo.GitApplyConflict(ctx, review, text)
			return err
		}, func(err error) {
			if err != nil {
				c.conflict = review
				s.message.Set(w.gitError(err))
				return
			}
			var resolved []*buffer
			for _, tab := range w.allTabs() {
				if tab.input == s.input {
					resolved = append(resolved, tab)
				}
			}
			w.removeTabs(resolved)
			w.syncProject(tree)
			w.notify(tree, icons.Info, tr.GitConflictFileResolved(filepath.Base(s.path)), "")
		})
	}
	if side != nil {
		if s.input.draftModified() {
			title := tr.GitAcceptYours()
			if *side == workspace.GitConflictTheirs {
				title = tr.GitAcceptTheirs()
			}
			w.confirmGitMerge(title, tr.GitMergeDiscardPrompt(), tr.GitMergeDiscard(), true, apply)
		} else {
			apply()
		}
		return
	}
	if c.draft == nil {
		return
	}
	if count := c.draft.Summary().Pending; count > 0 {
		w.confirmGitMerge(tr.GitMergeUnresolvedChanges(), tr.GitMergeUnresolvedPrompt(strconv.Itoa(count)), tr.GitMergeMarkResolved(), false, apply)
	} else {
		apply()
	}
}

func mergeTitles(tr locales.Messages, state workspace.GitConflictContext) (string, string) {
	short := func(part string) string {
		if (len(part) == 40 || len(part) == 64) && strings.Trim(part, "0123456789abcdef") == "" {
			return part[:8]
		}
		return part
	}
	left, right := tr.GitYourVersion(), tr.GitTheirVersion()
	if state.Yours != "" {
		left = tr.GitMergeChangesFrom(short(state.Yours))
	}
	if state.Theirs != "" {
		right = tr.GitMergeChangesFrom(short(state.Theirs))
	}
	switch state.Operation {
	case "patch":
		return tr.GitPatchLocalVersion(), tr.GitPatchPatchedVersion()
	case "unstash":
		if state.Reversed {
			return tr.GitMergeYourChanges(), left
		}
		return tr.GitLocalChanges(), tr.GitMergeStashChanges()
	case "rebase":
		if state.Commit != "" {
			left = tr.GitMergeRebasing(short(state.Commit), state.Yours)
		}
		return left, tr.GitMergeRebased()
	}
	return left, right
}
