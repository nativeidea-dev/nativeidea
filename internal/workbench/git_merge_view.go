package workbench

import (
	"fmt"
	"path/filepath"
	"strconv"

	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/diff"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/merge"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) gitMergeView(cx *core.Scope, tab *buffer, s *gitMergeSession) core.Node {
	tr := locales.For(cx)
	cx.Effect(func() { w.loadGitMerge(cx, s) })
	return core.View{TestID: "git-merge", Style: fill, Children: []core.Node{
		notice(cx, "git-merge.error", s.message),
		core.Dynamic(func(cx *core.Scope) core.Node {
			c := s.content.Get()
			if c == nil {
				return core.View{Style: fill.Merge(center).Merge(core.Style{Gap: 8}), Children: []core.Node{
					core.Show{When: s.loading.Get, Then: func(*core.Scope) core.Node {
						return core.Text{Content: tr.Loading(), Role: core.RoleStatus}
					}, Else: func(*core.Scope) core.Node {
						return ui.Button{TestID: "git-merge.reload", Text: tr.Reload(), Variant: ui.ButtonOutline,
							OnPress: func() { w.reloadGitMerge(s) }}
					}},
					ui.Button{TestID: "git-merge.cancel", Text: tr.Cancel(), Variant: ui.ButtonGhost,
						OnPress: func() { w.runTabAction(closeTabID, tab) }},
				}}
			}
			if c.draft == nil {
				return core.View{Style: fill.Merge(center).Merge(core.Style{Gap: 12}), Children: []core.Node{
					core.Text{Content: tr.GitBinaryConflict()},
					w.gitMergeFooter(cx, tr, s, tab, c),
				}}
			}
			return w.gitTextMerge(cx, s, c, tab)
		}),
	}}
}

func (s *gitMergeSession) unavailable() bool {
	return s.loading.Get() || s.tree.git.busy.Get() || !s.tree.trusted.Get()
}

func (w *workbench) gitMergeFooter(cx *core.Scope, tr locales.Messages, s *gitMergeSession, tab *buffer, c *gitMergeContent) core.Node {
	side := func(id, label string, side workspace.GitConflictSide) core.Node {
		return ui.Button{TestID: id, Text: label, Variant: ui.ButtonOutline, Disabled: s.unavailable,
			OnPress: func() { w.applyGitMerge(s, c, &side) }}
	}
	return core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap, Padding: core.Symmetric(6, 10), Borders: core.Edges{Top: 1}}),
		StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "surface")(), BorderColor: role(cx, "line")()}
		},
		Children: []core.Node{
			side("git-merge.accept-yours", tr.GitAcceptYours(), workspace.GitConflictYours),
			side("git-merge.accept-theirs", tr.GitAcceptTheirs(), workspace.GitConflictTheirs),
			core.View{Style: fill},
			ui.Button{TestID: "git-merge.cancel", Text: tr.Cancel(), Variant: ui.ButtonOutline,
				Disabled: s.tree.git.busy.Get, OnPress: func() { w.runTabAction(closeTabID, tab) }},
			core.Show{When: func() bool { return c.draft != nil }, Then: func(*core.Scope) core.Node {
				return ui.Button{TestID: "git-merge.apply", Text: tr.GitMergeApply(), Variant: ui.ButtonPrimary,
					Disabled: s.unavailable, OnPress: func() { w.applyGitMerge(s, c, nil) }}
			}},
		}}
}

const (
	mergeDividerWidth core.Points = 38
	mergePaneMinWidth core.Points = 100
)

type mergeBand struct {
	top, bottom core.Points
	zeroLine    bool
}

type mergeConnectorGeom struct {
	change      int
	leftTop     core.Points
	leftBottom  core.Points
	rightTop    core.Points
	rightBottom core.Points
	leftZero    bool
	rightZero   bool
	width       core.Points
	height      core.Points
	active      bool
	resolved    bool
	conflict    bool
}

type gitMergePanes struct {
	w           *workbench
	s           *gitMergeSession
	draft       *merge.Draft
	refs        [4]baseeditor.Ref
	editorRefs  [4]core.Ref
	scrollRefs  [4]*core.Signal[*core.Ref]
	dividerRefs [2]core.Ref
	indexes     [4]func() workspace.TextIndex
	active      *core.Signal[int]
	top         [4]*core.Signal[core.Points]
	height      [4]*core.Signal[core.Points]
	layoutRev   *core.Signal[uint64]
	connectors  [2][]mergeConnectorGeom
	echoes      [4]*core.Points
}

var mergePaneOrder = [...]merge.Version{merge.Yours, merge.Result, merge.Theirs}

func (w *workbench) gitTextMerge(cx *core.Scope, s *gitMergeSession, c *gitMergeContent, tab *buffer) core.Node {
	tr := locales.For(cx)
	p := &gitMergePanes{
		w:         w,
		s:         s,
		draft:     c.draft,
		active:    core.NewSignal(cx, -1),
		layoutRev: core.NewSignal(cx, uint64(0)),
	}
	s.panes = p
	w.activeMerge = p
	cx.Cleanup(func() {
		if s.panes == p {
			s.panes = nil
		}
		if w.activeMerge == p {
			w.activeMerge = nil
		}
	})
	for _, side := range mergePaneOrder {
		p.scrollRefs[side] = core.NewSignal[*core.Ref](cx, nil)
		p.top[side] = core.NewSignal(cx, core.Points(0))
		p.height[side] = core.NewSignal(cx, core.Points(0))
		p.indexes[side] = core.NewMemoFunc(cx, func() workspace.TextIndex {
			if side == merge.Result {
				s.version.Get()
				return workspace.IndexText(c.draft.Text)
			}
			return workspace.IndexText(c.draft.Original[side])
		}, func(a, b workspace.TextIndex) bool { return a.Text == b.Text }).Get
	}
	summary := core.NewMemo(cx, func() merge.Summary {
		s.version.Get()
		return c.draft.Summary()
	})
	left, right := mergeTitles(tr, c.conflict.Context)
	width := core.NewSignal(cx, core.Points(0))
	sizes := core.NewSignal(cx, [3]core.Points{.30, .40, .30})
	paneWidths := func() [3]core.Points {
		total := width.Get()
		avail := max(0, total-2*mergeDividerWidth)
		if avail <= 0 {
			return [3]core.Points{}
		}
		r := sizes.Get()
		minW := min(mergePaneMinWidth, avail/3)
		w0 := max(minW, avail*r[0])
		w1 := max(minW, avail*r[1])
		w2 := max(minW, avail-w0-w1)
		if sum := w0 + w1 + w2; sum > avail && sum > 0 {
			scale := avail / sum
			w0, w1 = w0*scale, w1*scale
			w2 = max(0, avail-w0-w1)
		}
		return [3]core.Points{w0, w1, w2}
	}
	paneStyle := func(i int) func() core.Style {
		return func() core.Style {
			ws := paneWidths()
			if ws[i] <= 0 {
				r := sizes.Get()
				return core.Style{FlexBasis: core.Pt(0), FlexGrow: float32(r[i]), FlexShrink: core.Shrink(float32(r[i])), Height: core.Pct(100), MinWidth: core.Pt(0), Overflow: core.Hidden}
			}
			return core.Style{Width: core.Pt(ws[i]), Height: core.Pct(100), FlexShrink: core.NoShrink, MinWidth: core.Pt(0), Overflow: core.Hidden}
		}
	}
	resizeHandle := func(index int) core.Node {
		var startSizes [3]core.Points
		var startAvail core.Points
		applyDelta := func(dx core.Points) {
			if startAvail <= 0 {
				return
			}
			minW := min(mergePaneMinWidth, (startSizes[index]+startSizes[index+1])*startAvail/2)
			pairTotal := (startSizes[index] + startSizes[index+1]) * startAvail
			a := min(max(startSizes[index]*startAvail+dx, minW), pairTotal-minW)
			b := pairTotal - a
			next := startSizes
			next[index] = a / startAvail
			next[index+1] = b / startAvail
			sizes.Set(next)
			p.bumpLayout()
		}
		return base.ResizeHandle{
			TestID:    fmt.Sprintf("git-merge.panes-handle-%d", index),
			Axis:      base.Horizontal,
			Edge:      base.HandleCentered,
			Thickness: 5,
			Label:     tr.GitMergeResize(),
			StyleFunc: func() core.Style { return core.Style{Background: core.Transparent} },
			OnDragStart: func() {
				startSizes = sizes.GetUntracked()
				startAvail = max(0, width.GetUntracked()-2*mergeDividerWidth)
			},
			OnDragMove: applyDelta,
			OnDragEnd:  applyDelta,
			OnDoublePress: func() {
				sizes.Set([3]core.Points{.30, .40, .30})
				p.bumpLayout()
			},
		}
	}
	disabled := func() bool { return s.unavailable() || summary.Get().Pending == 0 }
	return core.View{Style: fill.Merge(core.Style{Overflow: core.Hidden}), OnKeyDown: func(e core.KeyEvent) bool {
		if e.Key != "f7" || disabled() || e.Modifiers.Alt || e.Modifiers.Control || e.Modifiers.Platform {
			return false
		}
		dir := 1
		if e.Modifiers.Shift {
			dir = -1
		}
		p.step(dir)
		return true
	}, Children: []core.Node{
		w.gitMergeToolbar(cx, p, summary, left, right, func() { w.reloadGitMerge(s) }),
		core.Show{When: func() bool { return summary.Get().Pending == 0 }, Then: func(cx *core.Scope) core.Node {
			return core.View{Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(2, 10), Wrap: core.Wrap}),
				StyleFunc: func() core.Style { return core.Style{Background: role(cx, "success")().Faded(.10)} },
				Children: []core.Node{
					core.Text{Content: tr.GitMergeProcessedBanner()},
					base.Button{TestID: "git-merge.finish", Label: tr.GitMergeFinish(), Disabled: s.unavailable,
						Style: core.Style{Padding: core.All(4), CornerRadius: 4}, StyleFunc: func() core.Style {
							return hoverStyle(cx).Merge(core.Style{Color: role(cx, "link")()})
						},
						Children: []core.Node{core.Text{Content: tr.GitMergeFinish()}},
						OnPress:  func(core.PressEvent) { w.applyGitMerge(s, c, nil) }},
				}}
		}},
		core.View{TestID: "git-merge.panes", Style: fill.Merge(core.Style{Direction: core.Row, AlignItems: core.AlignStretch, Overflow: core.Hidden}),
			OnLayout: func(b core.Bounds) {
				width.Set(b.Size.Width)
				p.bumpLayout()
			},
			Children: []core.Node{
				core.View{StyleFunc: paneStyle(0), Children: []core.Node{
					w.gitMergePane(cx, p, merge.Yours, "yours", left, tr.GitYourVersion()),
				}},
				resizeHandle(0),
				w.gitMergeDivider(cx, p, 0),
				core.View{StyleFunc: paneStyle(1), Children: []core.Node{
					w.gitMergePane(cx, p, merge.Result, "result", tr.GitMergeResult(), ""),
				}},
				resizeHandle(1),
				w.gitMergeDivider(cx, p, 1),
				core.View{StyleFunc: paneStyle(2), Children: []core.Node{
					w.gitMergePane(cx, p, merge.Theirs, "theirs", right, tr.GitTheirVersion()),
				}},
			},
		},
		w.gitMergeFooter(cx, tr, s, tab, c),
	}}
}

func (w *workbench) gitMergePane(cx *core.Scope, p *gitMergePanes, side merge.Version, id, title, caption string) core.Node {
	testID := "git-merge." + id
	width := core.NewSignal(cx, core.Points(0))
	small := func() bool { return caption != "" && width.Get() != 0 && width.Get() < 180 }
	name := title
	if caption != "" {
		name = caption
	}
	titled := row.Merge(core.Style{Height: core.Pt(w.metrics().row), Padding: core.Symmetric(0, 8)})
	if side == merge.Result {
		titled.JustifyContent = core.JustifyCenter
	}
	var initialText string
	if side == merge.Result {
		initialText = p.draft.Text
	} else {
		initialText = p.draft.Original[side]
	}
	lang := editorLanguage(w.detectFileType(p.s.path, ""))
	paneFocused := core.NewSignal(cx, false)
	source := p.mountEditor(side, editor.Editor{
		TestID: testID, Label: name, Ref: &p.refs[side], Value: func() string { return p.indexes[side]().Text },
		Language: filepath.Base(p.s.path), FontFamily: codeFont, LineHeight: codeLine, FontSize: bodySize,
		Style: fill, NoFolding: true, NoHighlighting: len(initialText) > 1<<20, ReadOnly: side != merge.Result,
		OnFocus: func() { paneFocused.Set(true) },
		OnBlur:  func() { paneFocused.Set(false) },
		StyleFunc: func() core.Style {
			return core.Style{Background: w.resolvedEditorCanvasBackground(cx, lang)}
		},
		StylesFunc: func() baseeditor.Styles {
			c := cx.Palette().Colors
			activeLine := core.Transparent
			activeNumber := c["gutter"]
			if paneFocused.Get() {
				activeLine = c["currentLine"]
				activeNumber = c["currentLineNumber"]
			}
			return baseeditor.Styles{
				Gutter:           core.Style{Color: c["gutter"], Background: w.resolvedEditorGutterBackground(cx, lang)},
				LineNumber:       core.Style{Color: c["gutter"]},
				ActiveLineNumber: core.Style{Color: activeNumber},
				ActiveLine:       core.Style{Background: activeLine},
				Content:          core.Style{Color: c["editorText"]},
				Caret:            core.Style{Background: c["caret"]},
				Selection:        core.Style{Background: c["editorSelection"]},
			}
		},
		OnLayout: func(bounds core.Bounds) {
			p.height[side].Set(bounds.Size.Height)
			if top := p.refs[side].ScrollOffset().Y; !sameScrollPosition(p.top[side].GetUntracked(), top) {
				p.top[side].Set(top)
			}
			p.bumpLayout()
		},
		Decorations: func() []baseeditor.Decoration { return p.decorations(cx, side) },
		OnSelectionChange: func(selections []baseeditor.Selection) {
			if len(selections) > 0 {
				p.selectChange(side, selections[len(selections)-1].Head)
			}
		},
		OnChange: func(text string) {
			if side == merge.Result && text != p.draft.Text {
				p.draft.SetText(text)
				p.s.version.Update(func(n uint64) uint64 { return n + 1 })
			}
		},
	})
	var bodyChildren []core.Node
	if side == merge.Result {
		bodyChildren = []core.Node{p.gutter(cx, side, testID), source}
	} else {
		bodyChildren = []core.Node{source}
	}
	return core.View{TestID: testID + ".pane", Label: name, Role: core.RoleRegion,
		OnLayout: func(bounds core.Bounds) { width.Set(bounds.Size.Width) },
		Style:    fill.Merge(core.Style{Overflow: core.Hidden}), Children: []core.Node{
			core.View{Style: titled,
				StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "raised")(), Borders: core.Edges{Bottom: 1}, BorderColor: role(cx, "line")()}
				}, Children: []core.Node{core.Text{ContentFunc: func() string {
					if small() {
						return caption
					}
					return title
				}, MaxLines: 1, Style: core.Style{FlexShrink: core.Shrink(1), FontSize: labelSize, Color: core.ThemeColor("secondary")}}}},
			core.View{Style: fill.Merge(core.Style{Direction: core.Row, Overflow: core.Hidden}), Children: bodyChildren},
		}}
}

func mergeButton(cx *core.Scope, id, label string, glyph glyph, run func(), disabled func() bool) base.Button {
	b := iconButton(cx, id, func() string { return label }, glyph, 24, run)
	b.Disabled = disabled
	b.Children = []core.Node{icons.View(glyph, 16, nil)}
	return b
}

func (w *workbench) gitMergeToolbar(cx *core.Scope, p *gitMergePanes, summary *core.Memo[merge.Summary], left, right string, reload func()) core.Node {
	tr := locales.For(cx)
	d := p.draft
	sep := core.View{Style: core.Style{Width: core.Pt(1), Height: core.Pt(16), Margin: core.Edges{Left: 3, Right: 3}},
		StyleFunc: func() core.Style { return core.Style{Background: role(cx, "border")()} }}
	button := func(id, title string, glyph glyph, run func(), available func(merge.Summary) bool) core.Node {
		return mergeButton(cx, "git-merge."+id, title, glyph, run,
			func() bool { return p.s.unavailable() || !available(summary.Get()) })
	}
	cmd := func(id, title string, glyph glyph, apply func() []merge.Edit, available func(merge.Summary) bool) core.Node {
		return button(id, title, glyph, func() { p.mutate(apply); p.step(1) }, available)
	}
	hasPending := func(s merge.Summary) bool { return s.Pending != 0 }
	return core.View{Style: row.Merge(core.Style{MinHeight: core.Pt(32), Gap: 2, Padding: core.Symmetric(2, 8), Wrap: core.Wrap}),
		StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "surface")(), Borders: core.Edges{Bottom: 1}, BorderColor: role(cx, "line")()}
		}, Children: []core.Node{
			button("previous", tr.GitMergePrevious(), icons.Up, func() { p.step(-1) }, hasPending),
			button("next", tr.GitMergeNext(), icons.Down, func() { p.step(1) }, hasPending), sep,
			cmd("apply-left", tr.GitMergeApplyLeft(), icons.MergeApplyLeft, func() []merge.Edit { return d.ApplyNonConflicting(merge.Yours) },
				func(s merge.Summary) bool { return s.Left }),
			cmd("apply-all", tr.GitMergeApplyAll(), icons.MergeApplyAll, func() []merge.Edit { return d.ApplyNonConflicting(merge.Base) },
				func(s merge.Summary) bool { return s.Left || s.Right }),
			cmd("apply-right", tr.GitMergeApplyRight(), icons.MergeApplyRight, func() []merge.Edit { return d.ApplyNonConflicting(merge.Theirs) },
				func(s merge.Summary) bool { return s.Right }),
			cmd("simple", tr.GitMergeResolveSimple(), icons.MergeSimple, d.ResolveSimple, func(s merge.Summary) bool { return s.Simple }),
			cmd("revert", tr.GitMergeRevert(), icons.MergeRevert, d.Revert, func(s merge.Summary) bool { return s.Revert }), sep,
			popupButton(mergeButton(cx, "git-merge.compare", tr.GitMergeCompare(), icons.Diff, nil, nil), func() []desktop.MenuItem {
				return w.gitMergeCompareItems(cx, p, left, right)
			}),
			core.View{Style: fill},
			core.Text{TestID: "git-merge.status", ContentFunc: func() string { return gitMergeStatus(tr, summary.Get()) },
				Role: core.RoleStatus, Style: core.Style{FontSize: labelSize}, StyleFunc: func() core.Style {
					color := "vcsConflict"
					if summary.Get().Pending == 0 {
						color = "textMuted"
					}
					return core.Style{Color: role(cx, color)()}
				}},
			mergeButton(cx, "git-merge.reload", tr.Reload(), icons.Refresh, reload,
				func() bool { return p.s.loading.Get() || p.s.tree.git.busy.Get() }),
			popupButton(mergeButton(cx, "git-merge.settings", tr.Settings(), icons.Settings, nil, nil), func() []desktop.MenuItem {
				return []desktop.MenuItem{{Label: tr.GitMergeAutoApply(), Checkable: true, Checked: w.gitMergeAutoApply.Get(),
					Disabled: p.s.unavailable(), OnSelect: func() {
						next := !w.gitMergeAutoApply.Get()
						w.gitMergeAutoApply.Set(next)
						if next {
							p.mutate(func() []merge.Edit { return d.ApplyNonConflicting(merge.Base) })
							p.step(1)
						}
					}}}
			}),
		}}
}

func gitMergeStatus(tr locales.Messages, info merge.Summary) string {
	if info.Pending == 0 {
		return tr.GitMergeProcessed()
	}
	left := tr.GitMergeChangesLeft(strconv.Itoa(info.Pending))
	if info.Pending == 1 {
		left = tr.GitMergeOneChangeLeft()
	}
	if info.Conflicts == 0 {
		return left
	}
	conflicts := tr.GitMergeConflictsLeft(strconv.Itoa(info.Conflicts))
	if info.Conflicts == 1 {
		conflicts = tr.GitMergeOneConflictLeft()
	}
	return tr.GitMergeStatusWithConflicts(left, conflicts)
}

func (p *gitMergePanes) mutate(cmd func() []merge.Edit) {
	if p.s.unavailable() {
		return
	}
	before := p.indexes[merge.Result]()
	edits := cmd()
	var native []baseeditor.Edit
	for _, edit := range edits {
		native = append(native, baseeditor.Edit{Text: edit.Text, Range: mergeEditorRange(before, edit.Range)})
	}
	p.refs[merge.Result].Edit(native)
	p.s.version.Update(func(n uint64) uint64 { return n + 1 })
	for _, side := range mergePaneOrder {
		p.catchScroll(side)
	}
	p.bumpLayout()
}

func (p *gitMergePanes) selectChange(side merge.Version, position baseeditor.Position) {
	at := p.indexes[side]().Offset(workspace.Position(position))
	for i, change := range p.draft.Changes {
		if side == merge.Yours && !change.Yours || side == merge.Theirs && !change.Theirs {
			continue
		}
		span := change.Ranges[side]
		if span.Start <= at && at < max(span.End, span.Start+1) {
			p.active.Set(i)
			return
		}
	}
}

func (p *gitMergePanes) step(dir int) {
	n := len(p.draft.Changes)
	if n == 0 {
		return
	}
	start := p.active.Get()
	if start < 0 && dir < 0 {
		start = 0
	}
	for i := range n {
		index := (start + dir*(i+1) + 2*n) % n
		change := p.draft.Changes[index]
		if change.Resolved {
			continue
		}
		p.active.Set(index)
		for _, side := range mergePaneOrder {
			pos := baseeditor.Position(p.indexes[side]().Position(change.Ranges[side].Start))
			if side == merge.Result {
				p.refs[side].SetSelections([]baseeditor.Selection{{Anchor: pos, Head: pos}})
			}
			p.refs[side].RevealPosition(pos, true)
			p.catchScroll(side)
		}
		p.bumpLayout()
		return
	}
}

func mergeEditorRange(text workspace.TextIndex, span merge.Range) baseeditor.Range {
	return baseeditor.Range{Start: baseeditor.Position(text.Position(span.Start)), End: baseeditor.Position(text.Position(span.End))}
}

func (p *gitMergePanes) changeInk(cx *core.Scope, change merge.Change, side merge.Version) core.Color {
	if change.Resolved {
		return role(cx, "textMuted")()
	}
	if change.Conflict {
		return role(cx, "vcsConflict")()
	}
	span := change.Ranges[side]
	if span.Start == span.End {
		if side == merge.Result {
			return role(cx, "success")()
		}
		return role(cx, "diffDeleted")()
	}
	if side != merge.Result && change.Ranges[merge.Result].Start == change.Ranges[merge.Result].End {
		return role(cx, "success")()
	}
	return role(cx, "info")()
}

func (p *gitMergePanes) decorations(cx *core.Scope, side merge.Version) []baseeditor.Decoration {
	p.s.version.Get()
	text := p.indexes[side]()
	active := p.active.Get()
	var marks []baseeditor.Decoration
	for i, change := range p.draft.Changes {
		if side == merge.Yours && !change.Yours || side == merge.Theirs && !change.Theirs {
			continue
		}
		span := change.Ranges[side]
		zeroLine := span.Start == span.End
		if span.End > span.Start && text.Text[span.End-1] == '\n' {
			span.End--
		}
		ink := p.changeInk(cx, change, side)
		alpha := float32(.14)
		switch {
		case change.Resolved:
			alpha = .08
		case i == active:
			alpha = .24
		}
		if zeroLine {
			border := core.Edges{Top: 2}
			pos := text.Position(span.Start)
			if pos.Column > 0 && span.Start == len(text.Text) {
				border = core.Edges{Bottom: 2}
			}
			marks = append(marks, baseeditor.Decoration{
				Range:     mergeEditorRange(text, span),
				LineStyle: core.Style{Borders: border, BorderColor: ink.Faded(min(1, alpha*3.2))},
				Gutter:    &baseeditor.GutterMark{Placement: baseeditor.GutterBefore, Style: core.Style{Background: ink}},
			})
			continue
		}
		marks = append(marks, baseeditor.Decoration{Range: mergeEditorRange(text, span),
			LineStyle: core.Style{Background: ink.Faded(alpha)},
			Gutter:    &baseeditor.GutterMark{Style: core.Style{Background: ink}},
		})
	}
	return marks
}

func (w *workbench) gitMergeCompareItems(cx *core.Scope, p *gitMergePanes, left, right string) []desktop.MenuItem {
	tr := locales.For(cx)
	names := [4]string{tr.GitMergeBase(), left, right, tr.GitMergeResult()}
	var items []desktop.MenuItem
	for _, pair := range [][2]merge.Version{
		{merge.Yours, merge.Theirs}, {merge.Yours, merge.Base}, {merge.Theirs, merge.Base},
		{merge.Yours, merge.Result}, {merge.Theirs, merge.Result}, {merge.Base, merge.Result},
	} {
		a, b := pair[0], pair[1]
		label := tr.GitMergeComparePair(names[a], names[b])
		items = append(items, desktop.MenuItem{Label: label, OnSelect: func() {
			text := func(side merge.Version) string {
				if side == merge.Result {
					return p.draft.Text
				}
				return p.draft.Original[side]
			}
			before, after := text(a), text(b)
			key := p.s.input.key + "\x00" + strconv.Itoa(int(a)) + strconv.Itoa(int(b)) +
				"\x00" + strconv.FormatUint(p.s.revision.Get(), 10) + "\x00" + strconv.FormatUint(p.s.version.Get(), 10)
			w.openInput(&editorInput{key: key, icon: icons.Diff,
				title: func(tr locales.Messages) string { return tr.GitDiffTab(filepath.Base(p.s.path)) },
				view: func(cx *core.Scope, _ *buffer) core.Node {
					return core.View{Style: fill, Children: []core.Node{
						core.Text{Content: label, Style: core.Style{Padding: core.All(8)}},
						diff.View{TestID: "git-merge.comparison", StylesFunc: w.gitDiffStyles(cx), OldValue: func() string { return before },
							NewValue: func() string { return after }, Selectable: true, FontFamily: codeFont,
							FontSize: bodySize, Style: fill},
					}}
				}})
		}})
	}
	return items
}
