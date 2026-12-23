package workbench

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/merge"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	gitNextChangeID   = "vcs.nextChange"
	gitPrevChangeID   = "vcs.prevChange"
	gitGutterDebounce = 120 * time.Millisecond
)

type editorGitGutterState struct {
	rootRel string
	repoRel string
	base    workspace.GitGutterBase
	hunks   []workspace.GitGutterHunk
	version uint64
}

func equalEditorGitGutterState(a, b editorGitGutterState) bool {
	return a.rootRel == b.rootRel && a.repoRel == b.repoRel &&
		a.version == b.version && a.base.HasHead == b.base.HasHead &&
		a.base.HasIndex == b.base.HasIndex &&
		a.base.Staging.RevisionKey() == b.base.Staging.RevisionKey() &&
		slices.Equal(a.hunks, b.hunks)
}

type editorGitGutterPopupState struct {
	hunkIndex int
	anchor    core.Bounds
	version   uint64
}

func (w *workbench) gitGutterActions() actionCatalog {
	reason := func(tr locales.Messages) string {
		if why := w.gitAnyRepositoryRequired(tr); why != "" {
			return why
		}
		tab := w.active.Get()
		if tab == nil || tab.disk == nil || tab.input != nil {
			return tr.RequiresFile()
		}
		if tab.disk.Kind != workspace.TextFile {
			return tr.RequiresTextEditor()
		}
		if len(tab.gitGutter.Get().hunks) == 0 {
			return tr.GitNoChangesInFile()
		}
		return ""
	}
	return actionCatalog{
		{
			id:       gitNextChangeID,
			label:    locales.Messages.GitNextChange,
			menu:     locales.Messages.Git,
			shortcut: "ctrl+alt+shift+down",
			keyWhen:  core.KeyAlways,
			keywords: []string{"git", "vcs", "change", "hunk", "next", "diff", "gutter"},
			reason:   reason,
			run:      func() { w.navigateEditorGitChange(w.active.Get(), 1) },
		},
		{
			id:       gitPrevChangeID,
			label:    locales.Messages.GitPrevChange,
			menu:     locales.Messages.Git,
			shortcut: "ctrl+alt+shift+up",
			keyWhen:  core.KeyAlways,
			keywords: []string{"git", "vcs", "change", "hunk", "previous", "prev", "diff", "gutter"},
			reason:   reason,
			run:      func() { w.navigateEditorGitChange(w.active.Get(), -1) },
		},
	}
}

func (w *workbench) navigateEditorGitChange(b *buffer, direction int) int {
	if b == nil || b.disk == nil || b.input != nil || b.disk.Kind != workspace.TextFile {
		return -1
	}
	state := b.gitGutter.GetUntracked()
	hunks := state.hunks
	if len(hunks) == 0 {
		return -1
	}
	caretLine := b.caret.GetUntracked().Line
	targetIdx := -1
	if direction >= 0 {
		for i, h := range hunks {
			if h.StartLine > caretLine {
				targetIdx = i
				break
			}
		}
		if targetIdx < 0 {
			targetIdx = 0
		}
	} else {
		for i := len(hunks) - 1; i >= 0; i-- {
			if hunks[i].StartLine < caretLine {
				targetIdx = i
				break
			}
		}
		if targetIdx < 0 {
			targetIdx = len(hunks) - 1
		}
	}
	w.jumpToEditorGitHunk(b, hunks[targetIdx])
	return targetIdx
}

func (w *workbench) jumpToEditorGitHunk(b *buffer, hunk workspace.GitGutterHunk) {
	if b == nil {
		return
	}
	lineCount := strings.Count(b.text, "\n") + 1
	targetLine := min(max(0, hunk.StartLine), max(0, lineCount-1))
	pos := baseeditor.Position{Line: targetLine, Column: 0}
	b.ref.SetSelections([]baseeditor.Selection{{Anchor: pos, Head: pos}})
	b.caret.Set(pos)
	b.ref.RevealPosition(pos, true)
	b.ref.Focus()
}

func gitGutterRenameOriginal(tree *projectTree, rootRel, repoRel string) string {
	if tree == nil {
		return ""
	}
	check := func(status *workspace.GitStatus, prefix string) string {
		if status == nil {
			return ""
		}
		for _, ch := range status.Changes {
			if ch.Original == "" {
				continue
			}
			if prefix == "." {
				if ch.Path == repoRel {
					return ch.Original
				}
			} else if strings.TrimPrefix(ch.Path, prefix+"/") == repoRel {
				return strings.TrimPrefix(ch.Original, prefix+"/")
			}
		}
		return ""
	}
	if rootRel == "." {
		return check(tree.git.status.Get(), ".")
	}
	return check(tree.git.nestedStatus.Get(), rootRel)
}

func (w *workbench) bindEditorGitGutter(cx *core.Scope, b *buffer, e *baseeditor.Editor) {
	if b == nil || b.disk == nil || b.input != nil || b.disk.Kind != workspace.TextFile || b.disk.LargeText() {
		return
	}
	type baseSnapshot struct {
		loaded  bool
		rootRel string
		repoRel string
		base    workspace.GitGutterBase
	}
	baseSnap := core.NewSignalFunc(cx, baseSnapshot{}, func(a, b baseSnapshot) bool {
		return a.loaded == b.loaded && a.rootRel == b.rootRel && a.repoRel == b.repoRel &&
			a.base.HasHead == b.base.HasHead && a.base.HasIndex == b.base.HasIndex &&
			a.base.Staging.RevisionKey() == b.base.Staging.RevisionKey()
	})

	// Reload HEAD/Index baseline when repository state or path changes (not on every edit).
	cx.Effect(func() {
		tree := w.project.Get()
		path := b.path.Get()
		if tree == nil || b.disk == nil || b.disk.Folder() == nil || b.disk.Folder().Path != tree.root.Path || !w.gitIntegrationEnabled() {
			baseSnap.Set(baseSnapshot{})
			return
		}
		tree.revision.Get()
		tree.git.refresh.Get()
		tree.git.head.Get()
		tree.git.status.Get()
		tree.git.nestedStatus.Get()
		tree.git.roots.Get()
		if b.group.active.Get() != b {
			return
		}
		rootRel, repoRel, ok := resolveFileGitRoot(tree, path)
		if !ok {
			baseSnap.Set(baseSnapshot{})
			return
		}
		original := gitGutterRenameOriginal(tree, rootRel, repoRel)
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			reqCtx, reqCancel := context.WithTimeout(ctx, 8*time.Second)
			defer reqCancel()
			repo, err := tree.root.GitRootFolder(rootRel)
			if err != nil {
				cx.Post(func() {
					if ctx.Err() == nil && w.project.Get() == tree && b.path.Get() == path {
						baseSnap.Set(baseSnapshot{})
					}
				})
				return
			}
			base, err := repo.GitGutterBase(reqCtx, repoRel, original)
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree || b.path.Get() != path {
					return
				}
				if err != nil {
					baseSnap.Set(baseSnapshot{})
					return
				}
				baseSnap.Set(baseSnapshot{
					loaded:  true,
					rootRel: rootRel,
					repoRel: repoRel,
					base:    base,
				})
			})
		}()
	})

	// Recompute line-level hunks asynchronously (debounced during active edits).
	var lastBaseKey [2]string
	var lastBaseLoaded bool
	var diffSeq uint64
	cx.Effect(func() {
		snap := baseSnap.Get()
		version := b.version.Get()
		path := b.path.Get()
		if !snap.loaded || (!snap.base.HasHead && !snap.base.HasIndex) || workspace.ExceedsGitGutterLimit(b.text) {
			lastBaseLoaded = false
			b.gitGutter.Set(editorGitGutterState{})
			return
		}
		textCopy := b.text
		curKey := snap.base.Staging.RevisionKey()
		immediate := !lastBaseLoaded || curKey != lastBaseKey
		lastBaseLoaded = true
		lastBaseKey = curKey
		diffSeq++
		myDiffSeq := diffSeq
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		run := func() {
			if ctx.Err() != nil {
				return
			}
			go func() {
				if ctx.Err() != nil {
					return
				}
				hunks := workspace.ComputeGitGutterHunks(snap.base, textCopy)
				cx.Post(func() {
					if ctx.Err() != nil || diffSeq != myDiffSeq || b.path.Get() != path || b.version.Get() != version {
						return
					}
					b.gitGutter.Set(editorGitGutterState{
						rootRel: snap.rootRel,
						repoRel: snap.repoRel,
						base:    snap.base,
						hunks:   hunks,
						version: version,
					})
				})
			}()
		}
		if immediate {
			run()
		} else {
			stop := cx.AfterFunc(gitGutterDebounce, run)
			cx.Cleanup(func() { stop() })
		}
	})
}

func gitGutterColor(cx *core.Scope, kind workspace.GitGutterKind) core.Color {
	switch kind {
	case workspace.GitGutterAdded:
		return role(cx, "vcsAdded")()
	case workspace.GitGutterDeleted:
		return role(cx, "vcsDeleted")()
	default:
		return role(cx, "vcsModified")()
	}
}

func gitGutterKindLabel(tr locales.Messages, kind workspace.GitGutterKind) string {
	switch kind {
	case workspace.GitGutterAdded:
		return tr.GitGutterAdded()
	case workspace.GitGutterDeleted:
		return tr.GitGutterDeleted()
	default:
		return tr.GitGutterModified()
	}
}

func gitGutterStageLabel(tr locales.Messages, stage workspace.GitGutterStage) string {
	switch stage {
	case workspace.GitGutterStaged:
		return tr.GitGutterStaged()
	case workspace.GitGutterPartiallyStaged:
		return tr.GitGutterPartiallyStaged()
	default:
		return tr.GitGutterUnstaged()
	}
}

func gitGutterKindLinesLabel(tr locales.Messages, kind workspace.GitGutterKind) string {
	switch kind {
	case workspace.GitGutterAdded:
		return tr.GitGutterAddedLinesLabel()
	case workspace.GitGutterDeleted:
		return tr.GitGutterDeletedLinesLabel()
	default:
		return tr.GitGutterModifiedLinesLabel()
	}
}

func (w *workbench) editorGitGutterOverviewDecorations(cx *core.Scope, b *buffer) []baseeditor.Decoration {
	if b == nil || b.gitGutter == nil {
		return nil
	}
	state := b.gitGutter.Get()
	if len(state.hunks) == 0 {
		return nil
	}
	lineCount := strings.Count(b.text, "\n") + 1
	out := make([]baseeditor.Decoration, 0, len(state.hunks))
	for _, hunk := range state.hunks {
		ink := gitGutterColor(cx, hunk.Kind)
		if hunk.Stage == workspace.GitGutterStaged {
			ink = ink.Faded(0.65)
		}
		var rng baseeditor.Range
		if hunk.Kind == workspace.GitGutterDeleted {
			line := min(max(0, hunk.StartLine), max(0, lineCount-1))
			rng = baseeditor.Range{Start: baseeditor.Position{Line: line}, End: baseeditor.Position{Line: line}}
		} else {
			start := min(max(0, hunk.StartLine), max(0, lineCount-1))
			end := min(max(start, hunk.EndLine-1), max(0, lineCount-1))
			rng = baseeditor.Range{Start: baseeditor.Position{Line: start}, End: baseeditor.Position{Line: end, Column: 1}}
		}
		out = append(out, baseeditor.Decoration{
			Range: rng,
			OverviewRuler: &baseeditor.OverviewRulerMark{
				Lane:  baseeditor.LaneLeft,
				Style: core.Style{Background: ink},
			},
		})
	}
	return out
}

func (w *workbench) editorGitGutterLayer(cx *core.Scope, b *buffer, lineHeight core.Points, gutterWidth *core.Signal[core.Points]) core.Node {
	type placedHunk struct {
		index   int
		hunk    workspace.GitGutterHunk
		top     core.Points
		height  core.Points
		version uint64
	}
	layerRef := new(core.Ref)
	tr := locales.For(cx)

	items := core.NewMemoFunc(cx, func() []placedHunk {
		state := b.gitGutter.Get()
		if len(state.hunks) == 0 {
			return nil
		}
		b.viewChanged.Get()
		b.version.Get()
		gutterWidth.Get()
		vis := b.ref.VisibleRange()
		lineCount := strings.Count(b.text, "\n") + 1
		scrollY := b.ref.ScrollOffset().Y
		var placed []placedHunk
		for i, hunk := range state.hunks {
			if hunk.Kind == workspace.GitGutterDeleted {
				atLine := hunk.StartLine
				atBottom := false
				if atLine >= lineCount {
					atLine = max(0, lineCount-1)
					atBottom = true
				}
				if atLine < vis.Start.Line-1 || atLine > vis.End.Line+1 {
					continue
				}
				boxes := editorSingleLineBoxes(&b.ref, b.text, lineCount, atLine)
				if len(boxes) == 0 {
					continue
				}
				top := boxes[0].Frame.Origin.Y + scrollY - 4
				if atBottom {
					last := boxes[len(boxes)-1]
					top = last.Frame.Origin.Y + last.Frame.Size.Height + scrollY - 4
				}
				placed = append(placed, placedHunk{
					index:   i,
					hunk:    hunk,
					top:     max(0, top),
					height:  8,
					version: state.version,
				})
				continue
			}
			firstLine := min(max(0, hunk.StartLine), max(0, lineCount-1))
			lastLine := min(max(firstLine, hunk.EndLine-1), max(0, lineCount-1))
			if lastLine < vis.Start.Line || firstLine > vis.End.Line {
				continue
			}
			visFirst := max(firstLine, vis.Start.Line)
			visLast := min(lastLine, vis.End.Line)
			firstBoxes := editorSingleLineBoxes(&b.ref, b.text, lineCount, visFirst)
			lastBoxes := firstBoxes
			if visLast != visFirst {
				lastBoxes = editorSingleLineBoxes(&b.ref, b.text, lineCount, visLast)
			}
			if len(firstBoxes) == 0 || len(lastBoxes) == 0 {
				continue
			}
			top := firstBoxes[0].Frame.Origin.Y + scrollY
			bottomBox := lastBoxes[len(lastBoxes)-1]
			bottom := bottomBox.Frame.Origin.Y + bottomBox.Frame.Size.Height + scrollY
			h := max(lineHeight, bottom-top)
			placed = append(placed, placedHunk{
				index:   i,
				hunk:    hunk,
				top:     top,
				height:  h,
				version: state.version,
			})
		}
		return placed
	}, nil)

	return core.View{
		TestID:        "editor-git-gutter-layer",
		Ref:           layerRef,
		PointerEvents: core.PointerEventsBoxNone,
		Style: core.Style{
			Position: core.Absolute,
			Top:      core.Pt(0),
			Bottom:   core.Pt(0),
			Right:    core.Pt(0),
			Width:    core.Pt(10),
			ZIndex:   3,
		},
		Children: []core.Node{
			core.Each(items.Get, func(it placedHunk) int { return it.index },
				func(cx *core.Scope, item func() placedHunk, _ func() int) core.Node {
					label := func() string {
						h := item().hunk
						return fmt.Sprintf("%s (%s)", gitGutterKindLabel(tr, h.Kind), gitGutterStageLabel(tr, h.Stage))
					}
					return core.View{
						TestID:    "editor-git-gutter-marker",
						Role:      core.RoleButton,
						NoFocus:   true,
						LabelFunc: label,
						Tooltip:   core.Text{ContentFunc: label},
						Style: core.Style{
							Position:       core.Absolute,
							Right:          core.Pt(0),
							Width:          core.Pt(8),
							Cursor:         core.CursorPointer,
							AlignItems:     core.AlignEnd,
							JustifyContent: core.JustifyCenter,
						},
						StyleFunc: func() core.Style {
							it := item()
							return core.Style{
								Top:    core.Pt(it.top),
								Height: core.Pt(it.height),
							}
						},
						OnPress: func(event core.PressEvent) {
							it := item()
							anchor := core.Bounds{
								Origin: core.Point{X: event.PagePosition.X, Y: event.PagePosition.Y},
								Size:   core.Size{Width: 8, Height: it.height},
							}
							if frame, ok := layerRef.Bounds(); ok {
								anchor = core.Bounds{
									Origin: core.Point{X: frame.Origin.X + frame.Size.Width, Y: frame.Origin.Y + it.top},
									Size:   core.Size{Width: 4, Height: it.height},
								}
							}
							b.gitGutterPopup.Set(&editorGitGutterPopupState{
								hunkIndex: it.index,
								anchor:    anchor,
								version:   it.version,
							})
						},
						Children: []core.Node{
							core.Show{
								When: func() bool { return item().hunk.Kind == workspace.GitGutterDeleted },
								Then: func(cx *core.Scope) core.Node {
									return core.Canvas{
										Style: core.Style{Width: core.Pt(5), Height: core.Pt(7), Margin: core.Edges{Right: 1}, PointerEvents: core.PointerEventsNone},
										Draw: func(draw *core.Drawing, size core.Size) {
											it := item()
											ink := gitGutterColor(cx, it.hunk.Kind)
											w, h := float32(size.Width), float32(size.Height)
											draw.BeginPath().MoveTo(0, 0).LineTo(w, h/2).LineTo(0, h).ClosePath()
											if it.hunk.Stage == workspace.GitGutterStaged {
												draw.SetFillColor(ink.Faded(0.28)).Fill()
												draw.BeginPath().MoveTo(0.5, 0.5).LineTo(w-0.5, h/2).LineTo(0.5, h-0.5).ClosePath()
												draw.SetStrokeColor(ink).SetLineWidth(1).Stroke()
											} else {
												draw.SetFillColor(ink).Fill()
											}
										},
									}
								},
							},
							core.Show{
								When: func() bool { return item().hunk.Kind != workspace.GitGutterDeleted },
								Then: func(cx *core.Scope) core.Node {
									return core.View{
										PointerEvents: core.PointerEventsNone,
										Style:         core.Style{Direction: core.Row, Height: core.Pct(100), Margin: core.Edges{Right: 1}},
										StyleFunc: func() core.Style {
											it := item()
											ink := gitGutterColor(cx, it.hunk.Kind)
											switch it.hunk.Stage {
											case workspace.GitGutterStaged:
												return core.Style{
													Width:       core.Pt(3),
													Background:  ink.Faded(0.24),
													BorderWidth: 1,
													BorderColor: ink,
												}
											case workspace.GitGutterPartiallyStaged:
												return core.Style{
													Width:       core.Pt(4),
													Background:  ink.Faded(0.32),
													Borders:     core.Edges{Left: 2, Right: 1},
													BorderColor: ink,
												}
											default:
												return core.Style{
													Width:      core.Pt(3),
													Background: ink,
												}
											}
										},
									}
								},
							},
						},
					}
				}),
		},
	}
}

func (w *workbench) editorGitGutterPopup(cx *core.Scope, b *buffer) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		popup := b.gitGutterPopup.Get()
		if popup == nil {
			return nil
		}
		tr := locales.For(cx)
		closePopup := func() {
			b.gitGutterPopup.Set(nil)
		}
		cx.Effect(func() {
			if w.active.Get() != b || w.openDialog.Get() != "" ||
				b.version.Get() != popup.version || b.composing.Get() ||
				len(b.gitGutter.Get().hunks) == 0 {
				closePopup()
			}
		})
		state := b.gitGutter.Get()
		if len(state.hunks) == 0 {
			return nil
		}
		idx := min(max(0, popup.hunkIndex), len(state.hunks)-1)
		hunk := state.hunks[idx]
		total := len(state.hunks)
		tree := w.project.Get()

		stepHunk := func(delta int) {
			cur := b.gitGutter.GetUntracked()
			if len(cur.hunks) == 0 {
				closePopup()
				return
			}
			nextIdx := (idx + delta + len(cur.hunks)) % len(cur.hunks)
			nextHunk := cur.hunks[nextIdx]
			w.jumpToEditorGitHunk(b, nextHunk)
			nextAnchor := popup.anchor
			lineCount := strings.Count(b.text, "\n") + 1
			targetLine := min(max(0, nextHunk.StartLine), max(0, lineCount-1))
			if boxes := editorSingleLineBoxes(&b.ref, b.text, lineCount, targetLine); len(boxes) > 0 {
				nextAnchor.Origin.Y = boxes[0].Page.Origin.Y
				nextAnchor.Size.Height = max(boxes[0].Page.Size.Height, 16)
			}
			b.gitGutterPopup.Set(&editorGitGutterPopupState{
				hunkIndex: nextIdx,
				anchor:    nextAnchor,
				version:   cur.version,
			})
		}

		rollbackHunk := func() {
			cur := b.gitGutter.GetUntracked()
			if b.isReadOnly() || b.composing.GetUntracked() || cur.version != b.version.GetUntracked() || idx >= len(cur.hunks) {
				return
			}
			h := cur.hunks[idx]
			if h.ByteStart < 0 || h.ByteEnd > len(b.text) || b.text[h.ByteStart:h.ByteEnd] != h.NewText {
				return
			}
			b.ref.Edit([]baseeditor.Edit{{
				Range: mergeEditorRange(workspace.IndexText(b.text), merge.Range{Start: h.ByteStart, End: h.ByteEnd}),
				Text:  h.OldText,
			}})
			closePopup()
			b.ref.Focus()
		}

		copyOldText := func() {
			if hunk.OldText == "" {
				return
			}
			cx.SetClipboard(hunk.OldText)
		}

		showDiff := func() {
			closePopup()
			if tree == nil || state.repoRel == "" {
				return
			}
			rootRel, repoRel := state.rootRel, state.repoRel
			change := workspace.GitChange{Path: repoRel, Worktree: 'M'}
			if !state.base.HasHead && state.base.HasIndex {
				change.Index = 'A'
				change.Worktree = ' '
			}
			w.openGitFileDiff(&gitFileDiff{
				tree:    tree,
				key:     "gutter-diff\x00" + rootRel + "\x00" + repoRel,
				path:    repoRel,
				rootRel: rootRel,
				id:      "git-file-diff.patch",
				load: func(ctx context.Context) (string, error) {
					repo, err := tree.root.GitRootFolder(rootRel)
					if err != nil {
						return "", err
					}
					return repo.GitWorkingTreeDiff(ctx, change)
				},
			})
		}

		unstage := hunk.Stage == workspace.GitGutterStaged
		stageLabel := tr.StageChange
		stageIcon := icons.Plus
		if unstage {
			stageLabel = tr.UnstageChange
			stageIcon = icons.Minus
		}
		stageHunk := func() {
			if tree == nil || !tree.trusted.Get() || tree.git.busy.Get() || b.saving.GetUntracked() || b.composing.GetUntracked() {
				return
			}
			cur := b.gitGutter.GetUntracked()
			if idx >= len(cur.hunks) || !cur.base.HasIndex {
				return
			}
			runStage := func() {
				latest := b.gitGutter.GetUntracked()
				if tree != w.project.Get() || !tree.trusted.Get() || tree.git.busy.Get() || idx >= len(latest.hunks) || !latest.base.HasIndex {
					return
				}
				if !unstage && b.dirty.GetUntracked() {
					return
				}
				h := latest.hunks[idx]
				textSnapshot := b.text
				baseSnapshot := latest.base
				rootRel := latest.rootRel
				w.gitMutation(tree, func(ctx context.Context) error {
					repo, err := tree.root.GitRootFolder(rootRel)
					if err != nil {
						return err
					}
					return repo.GitStageGutterHunk(ctx, baseSnapshot, textSnapshot, h, unstage)
				}, func(err error) {
					if err != nil {
						w.notify(tree, icons.Warning, stageLabel(), w.gitError(err))
					}
				})
			}
			if !unstage && b.dirty.GetUntracked() {
				w.saveDocument(b, false, func(saved bool) {
					if saved {
						runStage()
					}
				})
				return
			}
			runStage()
		}

		disableStage := func() bool {
			return tree == nil || !tree.trusted.Get() || tree.git.busy.Get() ||
				b.saving.Get() || b.composing.Get() || !b.gitGutter.Get().base.HasIndex
		}

		prevBtn := iconButton(cx, "editor-git-gutter-popup.prev", tr.GitPrevChange, icons.Up, 22, func() { stepHunk(-1) })
		prevBtn.Disabled = func() bool { return total <= 1 }
		nextBtn := iconButton(cx, "editor-git-gutter-popup.next", tr.GitNextChange, icons.Down, 22, func() { stepHunk(1) })
		nextBtn.Disabled = func() bool { return total <= 1 }
		rollbackBtn := iconButton(cx, "editor-git-gutter-popup.rollback", tr.GitGutterRollback, icons.Undo, 22, rollbackHunk)
		rollbackBtn.Disabled = func() bool { return b.isReadOnly() || b.composing.Get() }
		copyBtn := iconButton(cx, "editor-git-gutter-popup.copy", tr.GitGutterCopyOldText, icons.Copy, 22, copyOldText)
		copyBtn.Disabled = func() bool { return hunk.OldText == "" }
		diffBtn := iconButton(cx, "editor-git-gutter-popup.show-diff", tr.ShowGitDiff, icons.Diff, 22, showDiff)
		stageBtn := iconButton(cx, "editor-git-gutter-popup.stage", stageLabel, stageIcon, 22, stageHunk)
		stageBtn.Disabled = disableStage

		var bodyNode core.Node
		if hunk.OldText != "" {
			oldLines := strings.Split(strings.TrimSuffix(hunk.OldText, "\n"), "\n")
			var lineNodes []core.Node
			for _, lineText := range oldLines {
				display := lineText
				if display == "" {
					display = " "
				}
				lineNodes = append(lineNodes, core.Text{
					Content:   display,
					Style:     core.Style{FontFamily: codeFont, FontSize: bodySize, LineHeight: codeLine},
					StyleFunc: ui.Colored(role(cx, "editorText")),
				})
			}
			bodyNode = core.Scroll{
				TestID: "editor-git-gutter-popup.old-text",
				Style:  core.Style{MinHeight: core.Pt(30), MaxHeight: core.Pt(240), Padding: core.Symmetric(6, 10)},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					bg := ui.Mix(p.Colors["popup"], p.Colors["diffDeleted"], 0.14)
					return core.Style{Background: bg}
				},
				Children: []core.Node{
					core.View{Style: core.Style{MinWidth: core.Pct(100)}, Children: lineNodes},
				},
			}
		} else {
			lineRange := strconv.Itoa(hunk.StartLine + 1)
			if hunk.EndLine > hunk.StartLine+1 {
				lineRange = fmt.Sprintf("%d–%d", hunk.StartLine+1, hunk.EndLine)
			}
			bodyNode = core.View{
				TestID: "editor-git-gutter-popup.added-summary",
				Style:  core.Style{Padding: core.Symmetric(6, 10)},
				Children: []core.Node{
					core.Text{
						Content:   tr.GitGutterAddedLines(lineRange),
						Style:     core.Style{FontSize: labelSize},
						StyleFunc: ui.Colored(role(cx, "vcsAdded")),
					},
				},
			}
		}

		statusLabel := core.Text{
			TestID:    "editor-git-gutter-popup.status",
			Content:   gitGutterKindLinesLabel(tr, hunk.Kind),
			MaxLines:  1,
			Style:     core.Style{FontSize: labelSize, Margin: core.Edges{Left: 4}},
			StyleFunc: ui.Colored(role(cx, "textMuted")),
		}

		stageBadge := core.Text{
			TestID:  "editor-git-gutter-popup.stage-badge",
			Content: gitGutterStageLabel(tr, hunk.Stage),
			Style:   core.Style{FontSize: tinySize, Padding: core.Symmetric(1, 5), CornerRadius: 4},
			StyleFunc: func() core.Style {
				ink := gitGutterColor(cx, hunk.Kind)
				return core.Style{Background: ink.Faded(0.16), Color: role(cx, "secondary")()}
			},
		}

		return core.Overlay{
			TestID:         "editor-git-gutter-popup",
			Role:           core.RoleRegion,
			Label:          tr.GitGutterPopupTitle(),
			AnchorBounds:   func() core.Bounds { return popup.anchor },
			Placement:      core.PlaceRight,
			Align:          core.AlignStart,
			Offset:         6,
			Margin:         8,
			PointerEvents:  core.PointerEventsAuto,
			OnPressOutside: func(core.Point) { closePopup() },
			OnCancel: func() {
				closePopup()
				b.ref.Focus()
			},
			Style: core.Style{
				MinWidth:     core.Pt(280),
				MaxWidth:     core.Pt(520),
				MaxHeight:    core.Pt(300),
				CornerRadius: 6,
				BorderWidth:  1,
				Overflow:     core.Hidden,
			},
			StyleFunc: func() core.Style { return blamePopupSurface(cx) },
			Children: []core.Node{
				core.View{
					Role:  core.RoleToolbar,
					Label: tr.GitGutterPopupTitle(),
					Style: row.Merge(core.Style{Gap: 2, Padding: core.Symmetric(4, 6), FlexShrink: core.NoShrink}),
					StyleFunc: func() core.Style {
						return core.Style{
							Background:  role(cx, "popup")(),
							Borders:     core.Edges{Bottom: 1},
							BorderColor: role(cx, "line")(),
						}
					},
					Children: []core.Node{
						prevBtn,
						nextBtn,
						rollbackBtn,
						diffBtn,
						copyBtn,
						stageBtn,
						statusLabel,
						stageBadge,
						core.Text{
							TestID:    "editor-git-gutter-popup.position",
							Content:   tr.GitGutterChangePosition(strconv.Itoa(idx+1), strconv.Itoa(total)),
							Style:     core.Style{FontSize: tinySize, Margin: core.Edges{Left: 2, Right: 2}},
							StyleFunc: ui.Colored(role(cx, "textMuted")),
						},
						core.View{Style: fill},
						iconButton(cx, "editor-git-gutter-popup.close", tr.Close, icons.Close, 20, func() {
							closePopup()
							b.ref.Focus()
						}),
					},
				},
				bodyNode,
			},
		}
	})
}
