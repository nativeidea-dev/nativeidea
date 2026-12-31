package workbench

import (
	"fmt"

	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/merge"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (p *gitMergePanes) bumpLayout() {
	p.layoutRev.Update(func(n uint64) uint64 { return n + 1 })
}

func (p *gitMergePanes) focusResultChange(index int) {
	if index < 0 || index >= len(p.draft.Changes) {
		return
	}
	pos := baseeditor.Position(p.indexes[merge.Result]().Position(p.draft.Changes[index].Ranges[merge.Result].Start))
	p.refs[merge.Result].SetSelections([]baseeditor.Selection{{Anchor: pos, Head: pos}})
}

func (p *gitMergePanes) gutter(cx *core.Scope, side merge.Version, id string) core.Node {
	tr := locales.For(cx)
	top := func(i int) core.Points {
		p.s.version.Get()
		p.layoutRev.Get()
		p.top[side].Get()
		return p.bandY(side, p.draft.Changes[i].Ranges[side], -1).top
	}
	visible := func() []int {
		p.s.version.Get()
		p.layoutRev.Get()
		p.top[side].Get()
		height := p.height[side].Get()
		var rows []int
		for i, change := range p.draft.Changes {
			if !change.Conflict || !p.draft.CanResolve(change) {
				continue
			}
			if y := top(i); y+codeLine > 0 && y < height {
				rows = append(rows, i)
			}
		}
		return rows
	}
	return core.View{TestID: id + ".resolve-gutter", Style: core.Style{Width: core.Pt(18), FlexShrink: core.NoShrink, Overflow: core.Hidden},
		StyleFunc: func() core.Style {
			if p.w != nil && p.s != nil {
				lang := editorLanguage(p.w.detectFileType(p.s.path, ""))
				return core.Style{Background: p.w.resolvedEditorGutterBackground(cx, lang)}
			}
			bg := role(cx, "editorSurface")()
			if bg == 0 {
				bg = role(cx, "surface")()
			}
			return core.Style{Background: bg}
		},
		Children: []core.Node{core.Each(visible, func(i int) int { return i },
			func(cx *core.Scope, index func() int, _ func() int) core.Node {
				btn := base.Button{TestID: id + ".resolve", Label: tr.GitMergeResolveSimple(), Disabled: p.s.unavailable,
					Tooltip: core.Text{Content: tr.GitMergeResolveSimple()},
					Style:   center.Merge(core.Style{Width: core.Pt(18), Height: core.Pt(codeLine), CornerRadius: 3}),
					StyleFunc: func() core.Style {
						return hoverStyle(cx)
					}, Children: []core.Node{icons.View(icons.MergeWand, 14, nil)},
					OnPress: func(core.PressEvent) {
						idx := index()
						p.active.Set(idx)
						p.focusResultChange(idx)
						p.mutate(func() []merge.Edit { return p.draft.ResolveChange(idx) })
					}}
				return core.View{Style: row.Merge(core.Style{Position: core.Absolute, Left: core.Pt(0)}),
					StyleFunc: func() core.Style { return core.Style{Top: core.Pt(top(index()))} },
					Children:  []core.Node{btn}}
			})},
	}
}

func (p *gitMergePanes) dividerScrollTarget(leftSide, rightSide merge.Version) *core.Ref {
	if s := p.scrollRefs[merge.Result]; s != nil {
		if ref := s.Get(); ref != nil {
			return ref
		}
	}
	if s := p.scrollRefs[leftSide]; s != nil {
		if ref := s.Get(); ref != nil {
			return ref
		}
	}
	if s := p.scrollRefs[rightSide]; s != nil {
		return s.Get()
	}
	return nil
}

func (w *workbench) gitMergeDivider(cx *core.Scope, p *gitMergePanes, divIdx int) core.Node {
	leftSide, rightSide, actionSide := merge.Yours, merge.Result, merge.Yours
	dividerName, actionID := "left", "git-merge.yours"
	if divIdx == 1 {
		leftSide, rightSide, actionSide = merge.Result, merge.Theirs, merge.Theirs
		dividerName, actionID = "right", "git-merge.theirs"
	}
	return core.View{
		TestID: "git-merge.divider." + dividerName,
		Style:  core.Style{Width: core.Pt(mergeDividerWidth), FlexShrink: core.NoShrink, Overflow: core.Hidden},
		Children: []core.Node{
			core.View{
				Style: core.Style{Height: core.Pt(w.metrics().row), FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "raised")(), Borders: core.Edges{Bottom: 1}, BorderColor: role(cx, "line")()}
				},
			},
			core.View{
				Ref:          &p.dividerRefs[divIdx],
				ScrollTarget: func() *core.Ref { return p.dividerScrollTarget(leftSide, rightSide) },
				Style:        fill.Merge(core.Style{Overflow: core.Hidden}),
				StyleFunc: func() core.Style {
					return core.Style{
						Background:  role(cx, "surface")(),
						Borders:     core.Edges{Left: 1, Right: 1},
						BorderColor: role(cx, "line")(),
					}
				},
				OnLayout: func(core.Bounds) { p.bumpLayout() },
				Children: []core.Node{
					p.connectorCanvas(cx, divIdx, dividerName, leftSide, rightSide, actionSide),
					p.dividerActions(cx, divIdx, actionSide, actionID),
				},
			},
		},
	}
}

func (p *gitMergePanes) connectorColors(cx *core.Scope, idx int, change merge.Change, side merge.Version) (core.Color, float32, float32) {
	ink := p.changeInk(cx, change, side)
	switch {
	case change.Resolved:
		return ink, .08, .25
	case idx == p.active.Get():
		return ink, .28, .85
	default:
		return ink, .16, .45
	}
}

func (p *gitMergePanes) connectorCanvas(cx *core.Scope, divIdx int, dividerName string, leftSide, rightSide, actionSide merge.Version) core.Node {
	return core.Canvas{
		TestID: "git-merge.connectors." + dividerName,
		Style:  core.Style{Position: core.Absolute, Left: core.Pt(0), Right: core.Pt(0), Top: core.Pt(0), Bottom: core.Pt(0)},
		OnPress: func(event core.PressEvent) {
			x, y := event.Position.X, event.Position.Y
			for _, g := range p.connectors[divIdx] {
				t := float32(0.5)
				if g.width > 0 {
					t = min(max(float32(x/g.width), 0), 1)
				}
				top := core.Points(float32(g.leftTop)*(1-t) + float32(g.rightTop)*t)
				bot := core.Points(float32(g.leftBottom)*(1-t) + float32(g.rightBottom)*t)
				if y >= top-3 && y <= bot+3 {
					p.active.Set(g.change)
					return
				}
			}
		},
		Draw: func(draw *core.Drawing, size core.Size) {
			p.s.version.Get()
			p.layoutRev.Get()
			p.top[leftSide].Get()
			p.top[rightSide].Get()
			p.height[leftSide].Get()
			p.height[rightSide].Get()
			active := p.active.Get()

			x := float32(size.Width)
			ctrl := x * 0.5
			drawn := p.connectors[divIdx][:0]
			for i, change := range p.draft.Changes {
				if divIdx == 0 && !change.Yours {
					continue
				}
				if divIdx == 1 && !change.Theirs {
					continue
				}
				lb := p.bandY(leftSide, change.Ranges[leftSide], divIdx)
				rb := p.bandY(rightSide, change.Ranges[rightSide], divIdx)
				if max(lb.bottom, rb.bottom) < -2 || min(lb.top, rb.top) > size.Height+2 {
					continue
				}
				ink, fillAlpha, strokeAlpha := p.connectorColors(cx, i, change, actionSide)
				lt, lbot := float32(lb.top), float32(lb.bottom)
				rt, rbot := float32(rb.top), float32(rb.bottom)
				if lb.zeroLine && rb.zeroLine {
					draw.SetStrokeColor(ink.Faded(strokeAlpha)).SetLineWidth(1.5).
						BeginPath().MoveTo(0, lt).
						CubicTo(ctrl, lt, ctrl, rt, x, rt).
						Stroke()
				} else {
					draw.SetFillColor(ink.Faded(fillAlpha)).
						BeginPath().
						MoveTo(0, lt).
						CubicTo(ctrl, lt, ctrl, rt, x, rt).
						LineTo(x, rbot).
						CubicTo(ctrl, rbot, ctrl, lbot, 0, lbot).
						ClosePath().
						Fill()
					strokeWidth := float32(1)
					if i == active && !change.Resolved {
						strokeWidth = 1.5
					}
					draw.SetStrokeColor(ink.Faded(strokeAlpha)).SetLineWidth(strokeWidth).
						BeginPath().
						MoveTo(0, lt).
						CubicTo(ctrl, lt, ctrl, rt, x, rt).
						Stroke().
						BeginPath().
						MoveTo(0, lbot).
						CubicTo(ctrl, lbot, ctrl, rbot, x, rbot).
						Stroke()
				}
				geom := mergeConnectorGeom{
					change:      i,
					leftTop:     lb.top,
					leftBottom:  lb.bottom,
					rightTop:    rb.top,
					rightBottom: rb.bottom,
					leftZero:    lb.zeroLine,
					rightZero:   rb.zeroLine,
					width:       size.Width,
					height:      size.Height,
					active:      i == active,
					resolved:    change.Resolved,
					conflict:    change.Conflict,
				}
				drawn = append(drawn, geom)
				topY := min(lb.top, rb.top)
				botY := max(lb.bottom, rb.bottom)
				draw.Node(core.CanvasNode{
					ID:     fmt.Sprintf("connector-%d", i),
					TestID: fmt.Sprintf("git-merge.connector.%s.%d", dividerName, i),
					Bounds: core.Bounds{
						Origin: core.Point{X: 0, Y: topY},
						Size:   core.Size{Width: size.Width, Height: max(2, botY-topY)},
					},
					Role:  core.RoleButton,
					Label: fmt.Sprintf("change=%d divider=%s lt=%.2f lb=%.2f rt=%.2f rb=%.2f lz=%t rz=%t active=%t resolved=%t", i, dividerName, lb.top, lb.bottom, rb.top, rb.bottom, lb.zeroLine, rb.zeroLine, i == active, change.Resolved),
				})
			}
			p.connectors[divIdx] = drawn
		},
	}
}

func (p *gitMergePanes) dividerActions(cx *core.Scope, divIdx int, side merge.Version, id string) core.Node {
	tr := locales.For(cx)
	glyph, label := icons.MergeAcceptLeft, tr.GitAcceptYours()
	if side == merge.Theirs {
		glyph, label = icons.MergeAcceptRight, tr.GitAcceptTheirs()
	}
	buttonTop := func(i int) core.Points {
		p.s.version.Get()
		p.layoutRev.Get()
		p.top[side].Get()
		band := p.bandY(side, p.draft.Changes[i].Ranges[side], divIdx)
		if band.top < 0 && band.bottom >= codeLine {
			return 0
		}
		return band.top
	}
	visible := func() []int {
		p.s.version.Get()
		p.layoutRev.Get()
		p.top[side].Get()
		height := p.height[side].Get()
		var rows []int
		for i, change := range p.draft.Changes {
			if !change.Pending(side) {
				continue
			}
			band := p.bandY(side, change.Ranges[side], divIdx)
			if max(band.bottom, band.top+codeLine) > 0 && band.top < height {
				rows = append(rows, i)
			}
		}
		return rows
	}
	return core.Each(visible, func(i int) int { return i },
		func(cx *core.Scope, index func() int, _ func() int) core.Node {
			control := func(suffix, label string, icon icons.Name, run func(core.PressEvent)) core.Node {
				return base.Button{TestID: id + suffix, Label: label, Disabled: p.s.unavailable,
					Tooltip: core.Text{Content: label},
					Style:   center.Merge(core.Style{Width: core.Pt(18), Height: core.Pt(codeLine), CornerRadius: 3}),
					StyleFunc: func() core.Style {
						return hoverStyle(cx)
					}, Children: []core.Node{icons.View(icon, 14, nil)}, OnPress: run}
			}
			decide := func(accept bool) func(core.PressEvent) {
				return func(e core.PressEvent) {
					idx := index()
					p.active.Set(idx)
					p.focusResultChange(idx)
					p.mutate(func() []merge.Edit {
						return p.draft.DecideSide(idx, side, accept, primaryModifierHeld(core.Untracked(cx, cx.Env().AppleKeys), e.Modifiers))
					})
				}
			}
			buttons := []core.Node{
				control(".choose", label, glyph, decide(true)),
				control(".ignore", tr.GitMergeIgnore(), icons.MergeIgnore, decide(false)),
			}
			return core.View{
				Style: row.Merge(core.Style{Position: core.Absolute, Left: core.Pt(0), Right: core.Pt(0), JustifyContent: core.JustifyCenter}),
				StyleFunc: func() core.Style {
					return core.Style{Top: core.Pt(buttonTop(index()))}
				},
				Children: buttons,
			}
		})
}

func (p *gitMergePanes) bandY(side merge.Version, span merge.Range, divIdx int) mergeBand {
	var offsetY core.Points
	if divIdx >= 0 && divIdx < len(p.dividerRefs) {
		if editorFrame, okE := p.editorRefs[side].Bounds(); okE {
			if divFrame, okD := p.dividerRefs[divIdx].Bounds(); okD {
				offsetY = editorFrame.Origin.Y - divFrame.Origin.Y
			}
		}
	}
	text := p.indexes[side]()
	ref := &p.refs[side]
	scrollY := p.top[side].GetUntracked()
	lineEdge := func(line int, endOfLine bool) core.Points {
		if boxes := ref.RangeBounds(baseeditor.Range{
			Start: baseeditor.Position{Line: line},
			End:   baseeditor.Position{Line: line + 1},
		}); len(boxes) > 0 {
			if endOfLine {
				last := boxes[len(boxes)-1].Frame
				return last.Origin.Y + last.Size.Height + offsetY
			}
			return boxes[0].Frame.Origin.Y + offsetY
		}
		if line > 0 {
			if boxes := ref.RangeBounds(baseeditor.Range{
				Start: baseeditor.Position{Line: line - 1},
				End:   baseeditor.Position{Line: line},
			}); len(boxes) > 0 {
				last := boxes[len(boxes)-1].Frame
				y := last.Origin.Y + last.Size.Height + offsetY
				if endOfLine {
					return y + last.Size.Height
				}
				return y
			}
		}
		if endOfLine {
			return core.Points(line+1)*codeLine - scrollY + offsetY
		}
		return core.Points(line)*codeLine - scrollY + offsetY
	}
	if span.Start == span.End {
		pos := text.Position(span.Start)
		endOfLine := pos.Column > 0 && span.Start == len(text.Text)
		y := lineEdge(pos.Line, endOfLine)
		return mergeBand{top: y, bottom: y, zeroLine: true}
	}
	lines := mergeLines(text, span)
	first := int(lines[0])
	last := max(first, int(lines[1])-1)
	return mergeBand{
		top:      lineEdge(first, false),
		bottom:   lineEdge(last, true),
		zeroLine: false,
	}
}

func (p *gitMergePanes) mountEditor(side merge.Version, e editor.Editor) core.Node {
	return core.Func(func(cx *core.Scope) core.Node {
		focused, composing := core.NewSignal(cx, false), core.NewSignal(cx, false)
		onFocus, onBlur := e.OnFocus, e.OnBlur
		e.OnFocus = func() {
			focused.Set(true)
			if onFocus != nil {
				onFocus()
			}
		}
		e.OnBlur = func() {
			focused.Set(false)
			if onBlur != nil {
				onBlur()
			}
		}
		view := e.Render(cx).Render(cx).(core.View)
		view.Ref = &p.editorRefs[side]
		if scroll, ok := view.Children[0].(core.Scroll); ok {
			if content, ok := scroll.Children[0].(core.View); ok && len(content.Children) == 2 {
				if gutter, ok := content.Children[0].(core.View); ok {
					gutter.TestID = e.TestID + ".gutter"
					content.Children[0] = gutter
					scroll.Children[0] = content
				}
			}
			if s := p.scrollRefs[side]; s != nil {
				s.Set(scroll.Ref)
				cx.Cleanup(func() {
					if s.GetUntracked() == scroll.Ref {
						s.Set(nil)
					}
				})
			}
			report := scroll.OnScroll
			scroll.OnScroll = func(event core.ScrollEvent) {
				if report != nil {
					report(event)
				}
				if !event.Stale {
					p.followScroll(side, event.Offset.Y, event.Size.Height)
				}
			}
			view.Children[0] = scroll
		}
		if side != merge.Result {
			return view
		}
		for i, child := range view.Children {
			if input, ok := child.(core.Input); ok {
				report := input.OnCompositionChange
				input.OnCompositionChange = func(event core.Composition) {
					if report != nil {
						report(event)
					}
					composing.Set(event.Composing)
				}
				view.Children[i] = input
				break
			}
		}
		view.Children = append(view.Children, core.Show{
			When: func() bool { return focused.Get() && !composing.Get() },
			Then: func(cx *core.Scope) core.Node {
				apply := func(restore func() bool) func() {
					return func() {
						if !p.s.unavailable() && restore() {
							p.s.version.Update(func(n uint64) uint64 { return n + 1 })
						}
					}
				}
				cx.OnKeyWith("mod+z", core.KeyOptions{When: core.KeyAlways}, apply(p.draft.Undo))
				cx.OnKeyWith("mod+shift+z", core.KeyOptions{When: core.KeyAlways}, apply(p.draft.Redo))
				return core.Group{}
			},
		})
		return view
	})
}

func (p *gitMergePanes) catchScroll(side merge.Version) {
	top := p.refs[side].ScrollOffset().Y
	prev := p.top[side].GetUntracked()
	p.top[side].Set(top)
	if !sameScrollPosition(prev, top) {
		p.echoes[side] = &top
	} else {
		p.echoes[side] = nil
	}
}

func (p *gitMergePanes) followScroll(source merge.Version, top, height core.Points) {
	echo := p.echoes[source]
	if sameScrollPosition(p.top[source].GetUntracked(), top) {
		if echo != nil && sameScrollPosition(*echo, top) {
			p.echoes[source] = nil
		}
		return
	}
	p.top[source].Set(top)
	p.echoes[source] = nil
	if echo != nil && sameScrollPosition(*echo, top) {
		return
	}
	anchor := height / 3
	for _, target := range mergePaneOrder {
		if target == source {
			continue
		}
		ref := &p.refs[target]
		pos := ref.ScrollOffset()
		at := p.transferLine(source, target, (top+anchor)/codeLine)*codeLine - anchor
		if sameScrollPosition(pos.Y, at) {
			continue
		}
		pos.Y = at
		ref.SetScrollOffset(pos)
		p.catchScroll(target)
	}
}

func (p *gitMergePanes) transferLine(source, target merge.Version, line core.Points) core.Points {
	from, to := p.indexes[source](), p.indexes[target]()
	var offset core.Points
	for _, change := range p.draft.Changes {
		a, b := mergeLines(from, change.Ranges[source]), mergeLines(to, change.Ranges[target])
		if line < a[0] {
			break
		}
		if a[1] > a[0] && line < a[1] {
			return b[0] + (line-a[0])*(b[1]-b[0])/(a[1]-a[0])
		}
		offset = b[1] - a[1]
	}
	return max(0, line+offset)
}

func mergeLines(text workspace.TextIndex, span merge.Range) [2]core.Points {
	a, b := text.Position(span.Start), text.Position(span.End)
	end := core.Points(b.Line)
	if b.Column > 0 && span.Start < span.End {
		end++
	}
	return [2]core.Points{core.Points(a.Line), end}
}
