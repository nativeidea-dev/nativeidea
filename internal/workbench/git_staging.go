package workbench

import (
	"context"
	"errors"
	"path/filepath"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/merge"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const gitThreeSideDiffID = "vcs.showThreeSideDiff"

type gitStagingSession struct {
	tree         *projectTree
	file         workspace.GitChange
	snapshot     *core.Signal[*workspace.GitStaging]
	index, local *core.Signal[string]
	message      *core.Signal[string]
	reload       *core.Signal[uint64]
	fromLocal    bool
}

func (w *workbench) gitStagingAction() workbenchAction {
	return workbenchAction{id: gitThreeSideDiffID, label: locales.Messages.GitThreeSideDiff, menu: locales.Messages.Git,
		reason: func(tr locales.Messages) string {
			if why := w.gitRepositoryRequired(tr); why != "" {
				return why
			}
			if w.project.Get().git.selected.Get().change.Path == "" {
				return tr.SelectGitChange()
			}
			return ""
		}, run: func() {
			tree := w.project.Get()
			w.openGitStaging(tree, tree.git.selected.Get().change)
		}}
}

func (w *workbench) openGitStaging(tree *projectTree, file workspace.GitChange) {
	s := &gitStagingSession{tree: tree, file: file, snapshot: core.NewSignal(w.cx, (*workspace.GitStaging)(nil)),
		index: core.NewSignal(w.cx, ""), local: core.NewSignal(w.cx, ""), message: core.NewSignal(w.cx, ""),
		reload: core.NewSignal(w.cx, uint64(0))}
	w.openInput(&editorInput{key: "staging\x00" + file.Path, icon: icons.Diff,
		title: func(tr locales.Messages) string { return tr.GitDiffTab(filepath.Base(file.Path)) },
		view: func(cx *core.Scope, tab *buffer) core.Node {
			return w.gitStagingView(cx, s, tab)
		},
		draftModified: func() bool { return s.indexDirty() || s.localDirty() },
		discardTitle:  locales.Messages.GitStagingCancel, discardMessage: locales.Messages.GitStagingCancelPrompt,
	})
}

func (s *gitStagingSession) indexDirty() bool {
	return s.snapshot.Get() != nil && s.snapshot.Get().Index != s.index.Get()
}

func (s *gitStagingSession) localDirty() bool {
	return s.snapshot.Get() != nil && s.snapshot.Get().Worktree != nil && s.snapshot.Get().Worktree.Text != s.local.Get()
}

func (s *gitStagingSession) unavailable() bool {
	return !s.tree.trusted.Get() || s.tree.git.busy.Get() || s.snapshot.Get() == nil
}

func (w *workbench) watchStaging(cx *core.Scope, s *gitStagingSession) {
	s.tree.git.refresh.Get()
	s.reload.Get()
	if s.tree.git.busy.Get() {
		return
	}
	file := s.file
	if status := s.tree.git.status.Get(); status != nil {
		if i := slices.IndexFunc(status.Changes, func(change workspace.GitChange) bool { return change.Path == file.Path }); i >= 0 {
			file = status.Changes[i]
		}
	}
	ctx, cancel := context.WithCancel(cx.Context())
	cx.Cleanup(cancel)
	go func() {
		snapshot, err := s.tree.root.GitStaging(ctx, file)
		cx.Post(func() {
			if ctx.Err() != nil || s.tree != w.project.Get() || s.indexDirty() || s.localDirty() {
				return
			}
			if err != nil {
				message := w.gitError(err)
				if errors.Is(err, workspace.ErrText) {
					message = locales.GitStagingTextOnly(w.cx)
				}
				s.message.Set(message)
				return
			}
			s.install(snapshot, false)
		})
	}()
}

func (s *gitStagingSession) install(snapshot workspace.GitStaging, keepLocal bool) {
	if keepLocal {
		snapshot.Worktree = s.snapshot.Get().Worktree
	}
	s.fromLocal = false
	s.snapshot.Set(&snapshot)
	s.index.Set(snapshot.Index)
	if !keepLocal {
		local := ""
		if snapshot.Worktree != nil {
			local = snapshot.Worktree.Text
		}
		s.local.Set(local)
	}
}

func (w *workbench) reloadGitStaging(s *gitStagingSession) {
	reset := func() {
		if s.tree.git.busy.Get() || s.tree != w.project.Get() {
			return
		}
		if seen := s.snapshot.Get(); seen != nil {
			s.install(*seen, false)
		}
		s.message.Set("")
		s.reload.Update(func(n uint64) uint64 { return n + 1 })
	}
	if s.indexDirty() || s.localDirty() {
		tr := locales.For(w.cx)
		w.confirmGitMerge(tr.Reload(), tr.GitStagingCancelPrompt(), tr.Discard(), true, reset)
	} else {
		reset()
	}
}

func (w *workbench) saveGitStagingIndex(s *gitStagingSession, text string, fromLocal bool) {
	if s.unavailable() || s.tree != w.project.Get() {
		return
	}
	snapshot, file := *s.snapshot.Get(), s.file
	reviewWorktree := fromLocal || s.fromLocal
	var next workspace.GitStaging
	s.message.Set("")
	w.gitMutation(s.tree, func(ctx context.Context) error {
		if err := s.tree.root.GitWriteIndex(ctx, snapshot, text, reviewWorktree); err != nil {
			return err
		}
		var err error
		next, err = s.tree.root.GitStaging(ctx, file)
		return err
	}, func(err error) {
		if err != nil {
			s.message.Set(w.gitError(err))
			return
		}
		s.install(next, s.localDirty())
	})
}

func (w *workbench) saveGitStagingLocal(s *gitStagingSession) {
	if s.unavailable() || !s.localDirty() || !w.conflictSourceClean(s.tree, s.file.Path, s.message) {
		return
	}
	snapshot, text := *s.snapshot.Get(), s.local.Get()
	var saved *workspace.Document
	s.message.Set("")
	w.gitMutation(s.tree, func(ctx context.Context) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var err error
		saved, err = snapshot.Worktree.Save(text)
		return err
	}, func(err error) {
		if err != nil {
			s.message.Set(w.gitError(err))
			return
		}
		snapshot.Worktree = saved
		s.snapshot.Set(&snapshot)
		w.syncProject(s.tree)
	})
}

type stagingHunk struct {
	side  int
	edit  merge.Edit
	other merge.Range
}

func stagingHunks(index, head, local string, hasLocal bool) []stagingHunk {
	var hunks []stagingHunk
	appendSide := func(side int, text string) {
		shift := 0
		for _, edit := range merge.LineEdits(index, text) {
			start := edit.Start + shift
			hunks = append(hunks, stagingHunk{side: side, edit: edit, other: merge.Range{Start: start, End: start + len(edit.Text)}})
			shift += len(edit.Text) - (edit.End - edit.Start)
		}
	}
	appendSide(0, head)
	if hasLocal {
		appendSide(2, local)
	}
	return hunks
}

func (w *workbench) gitStagingView(cx *core.Scope, s *gitStagingSession, tab *buffer) core.Node {
	tr := locales.For(cx)
	cx.Effect(func() { w.watchStaging(cx, s) })
	active := core.NewSignal(cx, -1)
	head := func() string {
		if seen := s.snapshot.Get(); seen != nil {
			return seen.Head
		}
		return ""
	}
	hunks := core.NewSignalFunc(cx, []stagingHunk(nil), slices.Equal)
	type stagingText struct {
		index, head, local string
		hasLocal           bool
		loaded             bool
	}
	currentText := core.NewMemo(cx, func() stagingText {
		if snapshot := s.snapshot.Get(); snapshot != nil {
			return stagingText{s.index.Get(), snapshot.Head, s.local.Get(), snapshot.Worktree != nil, true}
		}
		return stagingText{}
	})
	cx.Effect(func() {
		values := currentText.Get()
		hunks.Set(nil)
		active.Set(-1)
		if !values.loaded {
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			next := stagingHunks(values.index, values.head, values.local, values.hasLocal)
			cx.Post(func() {
				if ctx.Err() == nil && w.project.Get() == s.tree {
					hunks.Set(next)
				}
			})
		}()
	})
	var refs [3]baseeditor.Ref
	values := [3]func() string{head, s.index.Get, s.local.Get}
	focus := func(direction int) {
		diff := hunks.Get()
		if len(diff) == 0 {
			return
		}
		i := (active.Get() + direction + len(diff)) % len(diff)
		if direction < 0 && active.Get() < 0 {
			i = len(diff) - 1
		}
		active.Set(i)
		hunk := diff[i]
		refs[1].RevealPosition(baseeditor.Position(workspace.IndexText(values[1]()).Position(hunk.edit.Start)), true)
		refs[hunk.side].RevealPosition(baseeditor.Position(workspace.IndexText(values[hunk.side]()).Position(hunk.other.Start)), true)
	}
	current := func() (stagingHunk, bool) {
		h := hunks.Get()
		if i := active.Get(); i >= 0 && i < len(h) {
			return h[i], true
		}
		return stagingHunk{}, false
	}
	transfer := func(from int) {
		hunk, ok := current()
		if !ok || hunk.side != from || s.unavailable() {
			return
		}
		text := s.index.Get()
		next := text[:hunk.edit.Start] + hunk.edit.Text + text[hunk.edit.End:]
		if s.indexDirty() {
			s.fromLocal = s.fromLocal || from == 2
			refs[1].Edit([]baseeditor.Edit{{Range: mergeEditorRange(workspace.IndexText(text), hunk.edit.Range), Text: hunk.edit.Text}})
		} else {
			w.saveGitStagingIndex(s, next, from == 2)
		}
	}
	revert := func() {
		hunk, ok := current()
		if !ok || hunk.side != 2 || s.unavailable() {
			return
		}
		value := s.local.Get()
		index := s.index.Get()
		refs[2].Edit([]baseeditor.Edit{{Range: mergeEditorRange(workspace.IndexText(value), hunk.other),
			Text: index[hunk.edit.Start:hunk.edit.End]}})
	}
	available := func(side int) func() bool {
		return func() bool {
			hunk, ok := current()
			return !ok || hunk.side != side || s.unavailable()
		}
	}
	var panels []base.ResizablePanel
	for side, title := range [3]string{"HEAD", tr.GitStagedIndex(), tr.GitLocalVersion()} {
		decide := func(change []baseeditor.Selection) {
			if len(change) == 0 {
				return
			}
			at := workspace.IndexText(values[side]()).Offset(workspace.Position(change[len(change)-1].Head))
			for i, hunk := range hunks.Get() {
				span := hunk.other
				if side == 1 {
					span = hunk.edit.Range
				} else if hunk.side != side {
					continue
				}
				if span.Start <= at && at < max(span.Start+1, span.End) {
					active.Set(i)
					return
				}
			}
		}
		marks := func() []baseeditor.Decoration {
			index := workspace.IndexText(values[side]())
			var marks []baseeditor.Decoration
			for i, hunk := range hunks.Get() {
				span := hunk.other
				if side == 1 {
					span = hunk.edit.Range
				} else if hunk.side != side {
					continue
				}
				ink := role(cx, "info")()
				alpha := float32(.12)
				if i == active.Get() {
					alpha = .26
				}
				marks = append(marks, baseeditor.Decoration{Range: mergeEditorRange(index, span),
					LineStyle: core.Style{Background: ink.Faded(alpha)}, Gutter: &baseeditor.GutterMark{Style: core.Style{Background: ink}}})
			}
			return marks
		}
		id := [3]string{"head", "index", "local"}[side]
		readOnly := core.NewMemo(cx, func() bool {
			seen := s.snapshot.Get()
			return side == 0 || s.unavailable() || side == 2 && seen.Worktree == nil
		})
		panel := func(cx *core.Scope) core.Node {
			change := func(text string) {
				if s.unavailable() {
					return
				}
				switch side {
				case 1:
					s.index.Set(text)
				case 2:
					s.local.Set(text)
				}
			}
			return editor.Editor{Ref: &refs[side], TestID: "git-staging." + id, Label: title, Style: fill,
				Value: values[side], OnChange: change, ReadOnly: readOnly.Get(), Decorations: marks, OnSelectionChange: decide,
				Language: filepath.Base(s.file.Path), FontFamily: codeFont, FontSize: bodySize, LineHeight: codeLine, NoFolding: true}
		}
		panels = append(panels, base.ResizablePanel{MinSize: 80, Children: []core.Node{
			core.Text{Content: title, Style: core.Style{Padding: core.Symmetric(4, 8), FontSize: labelSize},
				StyleFunc: func() core.Style { return core.Style{Background: role(cx, "raised")(), Color: role(cx, "secondary")()} }},
			core.Dynamic(panel),
		}})
	}
	return core.View{TestID: "git-staging", Style: fill, OnKeyDown: func(event core.KeyEvent) bool {
		if event.Key != "f7" || event.Modifiers.Platform || event.Modifiers.Alt || event.Modifiers.Control {
			return false
		}
		direction := 1
		if event.Modifiers.Shift {
			direction = -1
		}
		focus(direction)
		return true
	}, Children: []core.Node{
		notice(cx, "git-staging.error", s.message),
		core.View{Role: core.RoleToolbar, Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(2, 6), Wrap: core.Wrap}), Children: []core.Node{
			mergeButton(cx, "git-staging.previous", tr.GitMergePrevious(), icons.Up, func() { focus(-1) }, func() bool { return len(hunks.Get()) == 0 }),
			mergeButton(cx, "git-staging.next", tr.GitMergeNext(), icons.Down, func() { focus(1) }, func() bool { return len(hunks.Get()) == 0 }),
			mergeButton(cx, "git-staging.unstage", tr.UnstageGitHunk(), icons.MergeAcceptLeft, func() { transfer(0) }, available(0)),
			mergeButton(cx, "git-staging.stage", tr.StageGitHunk(), icons.MergeAcceptRight, func() { transfer(2) }, available(2)),
			mergeButton(cx, "git-staging.revert", tr.GitRevertChange(), icons.MergeAcceptLeft, revert, available(2)),
			mergeButton(cx, "git-staging.reload", tr.Reload(), icons.Refresh, func() { w.reloadGitStaging(s) }, s.tree.git.busy.Get),
			mergeButton(cx, "git-staging.source", tr.GoToSource(), icons.FileText, func() { w.openFile(s.tree.root, s.file.Path, false) },
				func() bool { return s.snapshot.Get() == nil || s.snapshot.Get().Worktree == nil }),
		}},
		base.ResizablePanelGroup{TestID: "git-staging.panes", Axis: base.Horizontal, Style: fill, HandleLabel: tr.GitStagingResize(), Panels: panels},
		core.View{Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(4, 8), Wrap: core.Wrap}), Children: []core.Node{
			core.View{Style: fill},
			ui.Button{TestID: "git-staging.save-local", Text: tr.GitSaveLocal(), Variant: ui.ButtonOutline,
				Disabled: func() bool { return s.unavailable() || !s.localDirty() }, OnPress: func() { w.saveGitStagingLocal(s) }},
			ui.Button{TestID: "git-staging.save-index", Text: tr.GitSaveStaged(), Variant: ui.ButtonPrimary,
				Disabled: func() bool { return s.unavailable() || !s.indexDirty() }, OnPress: func() { w.saveGitStagingIndex(s, s.index.Get(), false) }},
			ui.Button{Text: tr.Close(), Variant: ui.ButtonOutline, Disabled: s.tree.git.busy.Get,
				OnPress: func() { w.runTabAction(closeTabID, tab) }},
		}},
	}}
}
