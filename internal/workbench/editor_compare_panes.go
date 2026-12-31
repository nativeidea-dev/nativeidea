package workbench

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const comparisonDividerWidth = 29

type comparisonGap struct {
	first, last [2]int
}

func (p *comparisonView) splitPane(cx *core.Scope, side int, name string) core.Node {
	return core.View{Style: fill.Merge(core.Style{FlexBasis: core.Pt(0), MinWidth: core.Pt(0)}), Children: []core.Node{
		p.caption(cx, "comparison.caption."+name, []int{side}),
		p.pane(cx, side, name, false),
	}}
}

func (p *comparisonView) unifiedCaption(cx *core.Scope) core.Node {
	order := p.order()
	return p.caption(cx, "comparison.caption.unified", order[:])
}

func (p *comparisonView) caption(cx *core.Scope, id string, sides []int) core.Node {
	tr := locales.For(cx)
	label := func() string {
		sources := p.sources.Get()
		var parts []string
		for _, side := range sides {
			source := sources[side]
			parts = append(parts, strings.TrimSpace(source.label(tr)+" "+source.detail))
		}
		return strings.Join(parts, " → ")
	}
	var children []core.Node
	for i, side := range sides {
		if i > 0 {
			children = append(children, core.Text{Content: "→"})
		}
		children = append(children, core.Text{ContentFunc: func() string { return p.sources.Get()[side].label(tr) },
			MaxLines: 1, Style: core.Style{MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)}})
		children = append(children, core.Text{ContentFunc: func() string { return p.sources.Get()[side].detail },
			MaxLines: 1, Style: core.Style{MinWidth: core.Pt(0), FlexShrink: core.Shrink(1), FontSize: labelSize},
			StyleFunc: func() core.Style {
				if p.sources.Get()[side].detail == "" {
					return core.Style{Display: core.DisplayNone}
				}
				return core.Style{Color: role(cx, "textMuted")()}
			}})
		if len(sides) == 1 {
			children = append(children, core.Show{When: func() bool { return p.editable(side) }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: tr.ComparisonEditable,
					Style: core.Style{FontSize: tinySize, Padding: core.Symmetric(0, 5), CornerRadius: 3},
					StyleFunc: func() core.Style {
						return core.Style{Background: role(cx, "accent")().Faded(.15), Color: role(cx, "link")()}
					}}
			}})
		}
	}
	return core.View{TestID: id, LabelFunc: label, Tooltip: core.Text{ContentFunc: label},
		Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(0, 12), FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style {
			return core.Style{Height: core.Pt(p.w.metrics().row), Borders: core.Edges{Bottom: 1},
				BorderColor: role(cx, "line")(), Color: role(cx, "secondary")()}
		}, Children: children}
}

func (p *comparisonView) pane(cx *core.Scope, side int, name string, unified bool) core.Node {
	tr := locales.For(cx)
	style := fill.Merge(core.Style{MinWidth: core.Pt(0), Overflow: core.Hidden})
	sourceLabel := core.NewMemo(cx, func() string { return p.sources.Get()[side].label(tr) })
	sourceLanguage := core.NewMemo(cx, func() string { return p.sources.Get()[side].language })
	readOnly := core.NewMemo(cx, func() bool { return !p.editable(side) })
	wrap := core.NewMemo(cx, p.softWrap)
	largeText := core.NewMemo(cx, func() bool { return len(p.text.Get().value[side]) > 1<<20 })
	return core.View{TestID: "comparison.pane." + name, Style: style,
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			label := sourceLabel.Get()
			font := p.w.currentEditorFont.Get()
			size, height := editorFontLayout(font, 0)
			ref := &p.refs[side]
			focused, composing := core.NewSignal(cx, false), core.NewSignal(cx, false)
			value := func() string { return p.text.Get().value[side] }
			var previous string
			boundsSeen := false
			e := editor.Editor{TestID: "comparison.editor." + name, Label: label,
				Ref: ref, Value: func() string { previous = value(); return previous },
				ReadOnlyFunc: readOnly.Get, LanguageFunc: sourceLanguage.Get,
				NoHighlighting: largeText.Get(),
				NoFolding:      true, NoIndentGuides: true, NoActiveLine: true, SoftWrapFunc: wrap.Get, ScrollBeyondLastLine: -1,
				FontFamily: font.fontFamily(), FontSize: size, LineHeight: height, Style: style,
				StyleFunc: func() core.Style {
					bg := p.w.resolvedEditorCanvasBackground(cx, sourceLanguage.Get())
					return core.Style{Background: bg}
				},
				OnFocus: func() { focused.Set(true); p.focused.Set(side) },
				OnBlur:  func() { focused.Set(false) },
				OnChange: func(after string) {
					before := previous
					previous = after
					p.change(side, before, after)
				},
				OnSelectionChange: func(sels []baseeditor.Selection) {
					if len(sels) > 0 {
						p.selectChange(side, sels[len(sels)-1].Head.Line)
					}
				},
				OnLayout: func(bounds core.Bounds) {
					p.heights[side].Set(bounds.Size.Height)
					if !boundsSeen && bounds.Size.Height > 0 {
						boundsSeen = true
						if saved := p.positions[side]; len(saved) != 0 {
							ref.SetSelections(saved)
						}
						ref.SetScrollOffset(p.offsets[side])
					}
				},
				StylesFunc: func() baseeditor.Styles {
					color := cx.Palette().Colors
					activeNumber := color["gutter"]
					if focused.Get() {
						activeNumber = color["currentLineNumber"]
					}
					return baseeditor.Styles{Gutter: core.Style{Background: p.w.resolvedEditorGutterBackground(cx, sourceLanguage.Get())},
						LineNumber:       core.Style{Color: color["gutter"], FontSize: max(size-1, 1)},
						ActiveLineNumber: core.Style{Color: activeNumber},
						Content:          core.Style{Color: color["editorText"], FontWeight: core.FontWeight(font.MainWeight), FontFeatures: font.fontFeatures(), Padding: core.Edges{Left: 1}},
						Caret:            core.Style{Background: color["caret"]},
						Selection:        core.Style{Background: color["editorSelection"]}}
				},
				Decorations:   func() []baseeditor.Decoration { return p.decorations(cx, side, unified, height) },
				OnContextMenu: func(event baseeditor.ContextMenuEvent) { p.showContextMenu(cx, side, event.At) },
			}
			view := e.Render(cx).Render(cx).(core.View)
			var gutterWidth func() core.Points
			if scroll, ok := view.Children[0].(core.Scroll); ok {
				p.scrollRefs[side].Set(scroll.Ref)
				cx.Cleanup(func() {
					if p.scrollRefs[side].GetUntracked() == scroll.Ref {
						p.scrollRefs[side].Set(nil)
					}
				})
				if content, ok := scroll.Children[0].(core.View); ok && len(content.Children) == 2 {
					if gutter, ok := content.Children[0].(core.View); ok {
						gutter.TestID = "comparison.gutter." + name
						content.Children[0] = gutter
						scroll.Children[0] = content
					}
				}
				if name == "left" {
					gutterWidth = comparisonPlaceRightGutter(&scroll)
				}
				report := scroll.OnScroll
				scroll.OnScroll = func(event core.ScrollEvent) {
					report(event)
					if !event.Stale {
						p.followScroll(side, event.Offset.Y, height, unified)
					}
				}
				view.Children[0] = scroll
			}
			for i, child := range view.Children {
				if input, ok := child.(core.Input); ok {
					if gutterWidth != nil {
						place := input.StyleFunc
						input.StyleFunc = func() core.Style {
							style := place()
							if x, ok := style.Left.Points(); ok {
								style.Left = core.Pt(max(0, x-gutterWidth()))
							}
							return style
						}
					}
					report := input.OnCompositionChange
					input.OnCompositionChange = func(event core.Composition) {
						report(event)
						composing.Set(event.Composing)
					}
					view.Children[i] = input
					break
				}
			}
			view.Children = append(view.Children, core.Show{
				When: func() bool { return focused.Get() && !composing.Get() },
				Then: func(cx *core.Scope) core.Node {
					keys := core.KeyOptions{When: core.KeyAlways}
					cx.OnKeyWith("mod+z", keys, func() { p.history(baseeditor.Undo) })
					cx.OnKeyWith("mod+shift+z", keys, func() { p.history(baseeditor.Redo) })
					return core.Group{}
				},
			})
			return p.wrapPaneWithBlame(cx, side, name, height, view)
		})}}
}

func (p *comparisonView) gitBlameTarget(side int) (rootRel, repoRel string, ok bool) {
	if p.request.tree == nil {
		return "", "", false
	}
	src := p.sources.Get()[side]
	candidate := src.projectPath
	if candidate == "" {
		if src.disk == nil || src.disk.Folder() == nil || src.disk.Folder().Path != p.request.tree.root.Path {
			return "", "", false
		}
		candidate = src.disk.Path
	}
	if candidate == "" {
		return "", "", false
	}
	return resolveFileGitRoot(p.request.tree, candidate)
}

func (p *comparisonView) wrapPaneWithBlame(cx *core.Scope, side int, name string, lineHeight core.Points, content core.View) core.Node {
	blameSnap := core.NewSignalFunc(cx, gitBlameSnapshot{}, func(a, b gitBlameSnapshot) bool {
		return a.rootRel == b.rootRel && a.repoRel == b.repoRel && a.loading == b.loading &&
			a.err == b.err && slices.Equal(a.lines, b.lines)
	})
	var lastTargetKey string
	cx.Effect(func() {
		if !p.annotate[side].Get() {
			lastTargetKey = ""
			blameSnap.Set(gitBlameSnapshot{})
			return
		}
		tree := p.request.tree
		rootRel, repoRel, ok := p.gitBlameTarget(side)
		if tree == nil || !ok {
			lastTargetKey = ""
			blameSnap.Set(gitBlameSnapshot{err: locales.For(cx).NoGitRepository()})
			return
		}
		textCopy := p.text.Get().value[side]
		opts := normalizeGitAnnotationOptions(p.w.gitAnnotationPrefs.Get())
		targetKey := rootRel + "\x00" + repoRel
		immediate := targetKey != lastTargetKey
		lastTargetKey = targetKey
		if immediate {
			blameSnap.Set(gitBlameSnapshot{rootRel: rootRel, repoRel: repoRel, loading: true})
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		run := func() {
			if ctx.Err() != nil {
				return
			}
			go func() {
				reqCtx, reqCancel := context.WithTimeout(ctx, 10*time.Second)
				defer reqCancel()
				repo, err := tree.root.GitRootFolder(rootRel)
				if err != nil {
					cx.Post(func() {
						if ctx.Err() == nil {
							blameSnap.Set(gitBlameSnapshot{rootRel: rootRel, repoRel: repoRel, err: p.w.gitError(err)})
						}
					})
					return
				}
				lines, err := repo.GitBlameWithOptions(reqCtx, repoRel, workspace.GitBlameOptions{
					Contents:                   &textCopy,
					IgnoreWhitespace:           opts.IgnoreWhitespace,
					DetectMovementsWithinFile:  opts.Movement == gitAnnotationMovementWithinFile,
					DetectMovementsAcrossFiles: opts.Movement == gitAnnotationMovementAcrossFiles,
				})
				cx.Post(func() {
					if ctx.Err() != nil {
						return
					}
					if err != nil {
						blameSnap.Set(gitBlameSnapshot{rootRel: rootRel, repoRel: repoRel, err: formatGitBlameError(cx, err)})
						return
					}
					blameSnap.Set(gitBlameSnapshot{lines: lines, rootRel: rootRel, repoRel: repoRel})
				})
			}()
		}
		if immediate {
			run()
		} else {
			stop := cx.AfterFunc(250*time.Millisecond, run)
			cx.Cleanup(func() { stop() })
		}
	})

	type diffBlameMetrics struct {
		ageIdx blameCommitAgeIndex
		layout blameColumnLayout
	}
	metricsMemo := core.NewMemoFunc(cx, func() diffBlameMetrics {
		snap := blameSnap.Get()
		opts := normalizeGitAnnotationOptions(p.w.gitAnnotationPrefs.Get())
		ageIdx := buildBlameCommitAgeIndex(snap.lines)
		layout := computeBlameColumnLayout(cx, snap.lines, ageIdx.latestCommit, opts, cx.WallTime().Local(), p.w.datePreferences.Get())
		return diffBlameMetrics{ageIdx: ageIdx, layout: layout}
	}, func(a, b diffBlameMetrics) bool { return false })

	tr := locales.For(cx)
	colRef := new(core.Ref)
	colBounds := core.NewSignal(cx, core.Bounds{})
	blameColumn := core.Show{
		When: p.annotate[side].Get,
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID:   "comparison.blame." + name,
				Ref:      colRef,
				Role:     core.RoleRegion,
				Label:    tr.AnnotateWithGitBlame(),
				OnLayout: func(bounds core.Bounds) { colBounds.Set(bounds) },
				Style:    core.Style{FlexShrink: core.NoShrink, Overflow: core.Hidden},
				StyleFunc: func() core.Style {
					m := metricsMemo.Get()
					return core.Style{
						Width:       core.Pt(m.layout.totalWidth),
						Background:  p.w.resolvedEditorGutterBackground(cx, p.sources.Get()[side].language),
						Borders:     core.Edges{Right: 1},
						BorderColor: role(cx, "editorGutterBorder")(),
					}
				},
				Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
					p.tops[side].Get()
					p.heights[side].Get()
					colBounds.Get()
					snap := blameSnap.Get()
					opts := normalizeGitAnnotationOptions(p.w.gitAnnotationPrefs.Get())
					if snap.loading && len(snap.lines) == 0 {
						return core.Text{Content: tr.Loading(), Style: core.Style{Padding: core.All(6), FontSize: labelSize, Color: core.ColorTextMuted}}
					}
					if snap.err != "" && len(snap.lines) == 0 {
						return core.Text{Content: snap.err, Style: core.Style{Padding: core.All(6), FontSize: labelSize, Color: core.ColorTextMuted}}
					}
					frame, attached := colRef.Bounds()
					if !attached {
						return nil
					}
					vis := p.refs[side].VisibleRange()
					m := metricsMemo.Get()
					ageIdx := m.ageIdx
					colLayout := m.layout
					now := cx.WallTime().Local()
					datePrefs := p.w.datePreferences.Get()
					var rows core.Group
					for i, line := range snap.lines {
						if i < vis.Start.Line || i > vis.End.Line {
							continue
						}
						boxes := p.refs[side].RangeBounds(baseeditor.Range{Start: baseeditor.Position{Line: i}, End: baseeditor.Position{Line: i + 1}})
						if len(boxes) == 0 {
							continue
						}
						rowTop := boxes[0].Page.Origin.Y - frame.Origin.Y
						var parts []string
						var cells []core.Node
						if line.Committed() {
							if opts.ShowRevision {
								parts = append(parts, line.ShortCommit())
								cells = append(cells, core.Text{Content: line.ShortCommit(), MaxLines: 1, Style: core.Style{Width: core.Pt(colLayout.revWidth), FlexShrink: core.NoShrink}})
							}
							if opts.showDate() {
								dt := formatAnnotationDate(cx, line.Date, now, datePrefs)
								parts = append(parts, dt)
								cells = append(cells, core.Text{Content: dt, MaxLines: 1, Style: core.Style{Width: core.Pt(colLayout.dateWidth), FlexShrink: core.NoShrink}})
							}
							if opts.showAuthor() {
								author := formatAnnotationAuthorName(line.Author, opts.NameMode)
								parts = append(parts, author)
								cells = append(cells, core.Text{Content: author, MaxLines: 1, Style: core.Style{Width: core.Pt(colLayout.authorWidth), FlexShrink: core.NoShrink}})
							}
						}
						l := line
						rows = append(rows, core.View{
							TestID: "comparison.blame-row." + name,
							Label:  strings.Join(parts, "  "),
							Style: core.Style{
								Position:   core.Absolute,
								Left:       core.Pt(0),
								Width:      core.Pct(100),
								Top:        core.Pt(rowTop),
								Height:     core.Pt(lineHeight),
								Direction:  core.Row,
								AlignItems: core.AlignCenter,
								Gap:        4,
								Padding:    core.Edges{Left: 4, Right: 8},
								FontSize:   labelSize,
								LineHeight: lineHeight,
							},
							StyleFunc: func() core.Style {
								gutterBg := p.w.resolvedEditorGutterBackground(cx, p.sources.Get()[side].language)
								bg, _ := gitAnnotationRowColorOnSurface(ageIdx, l, opts.ColorMode, gutterBg)
								return core.Style{Background: bg, Color: role(cx, "secondary")()}
							},
							Children: cells,
						})
					}
					return rows
				})},
			}
		},
	}
	return core.View{
		Style: fill.Merge(core.Style{Direction: core.Row, AlignItems: core.AlignStretch, Overflow: core.Hidden}),
		Children: []core.Node{
			blameColumn,
			core.View{Style: fill.Merge(core.Style{Overflow: core.Hidden}), Children: []core.Node{content}},
		},
	}
}

// Keep NSGo's virtualized gutter rows in the same scroll view as the text.
func comparisonPlaceRightGutter(scroll *core.Scroll) func() core.Points {
	content, ok := scroll.Children[0].(core.View)
	if !ok || len(content.Children) != 2 {
		return nil
	}
	gutter, ok := content.Children[0].(core.View)
	if !ok || gutter.StyleFunc == nil {
		return nil
	}
	baseStyle := gutter.StyleFunc
	gutter.StyleFunc = func() core.Style {
		s := baseStyle()
		// Keep right-aligned line numbers clear of the vertical scrollbar track.
		s.Margin.Right += 10
		return s
	}
	content.Children = []core.Node{content.Children[1], gutter}
	scroll.Children[0] = content
	return func() core.Points {
		width, _ := baseStyle().Width.Points()
		return width
	}
}

func (p *comparisonView) followScroll(side int, y, lineHeight core.Points, unified bool) {
	if sameScrollPosition(p.tops[side].Get(), y) {
		return
	}
	p.tops[side].Set(y)
	if unified || p.options.Get().Independent {
		return
	}
	other := 1 - side
	if p.options.Get().Align {
		p.scrollTo(other, y)
		return
	}
	model := p.model()
	if model == nil || lineHeight == 0 {
		return
	}
	// With collapsed ranges, align the nearest visible line on the other side.
	if !p.options.Get().ExpandAll {
		pos := p.refs[side].VisibleRange().Start
		otherPos := baseeditor.Position{Line: int(comparisonMappedLine(model, side, core.Points(pos.Line)))}
		if box := p.refs[other].RangeBounds(baseeditor.Range{Start: otherPos, End: otherPos}); len(box) > 0 {
			p.scrollTo(other, p.refs[other].ScrollOffset().Y+box[0].Frame.Origin.Y)
		}
		return
	}
	p.scrollTo(other, comparisonMappedLine(model, side, y/lineHeight)*lineHeight)
}

func (p *comparisonView) scrollTo(side int, y core.Points) {
	pos := p.refs[side].ScrollOffset()
	if !sameScrollPosition(pos.Y, y) {
		pos.Y = y
		p.refs[side].SetScrollOffset(pos)
		p.tops[side].Set(p.refs[side].ScrollOffset().Y)
	}
}

func comparisonMappedLine(model *comparisonModel, side int, line core.Points) core.Points {
	var delta core.Points
	for _, change := range model.changes {
		a, b := change.lines[side], change.lines[1-side]
		start, end := core.Points(a[0]), core.Points(a[1])
		if line < start {
			break
		}
		if line < end {
			return core.Points(b[0]) + (line-start)*core.Points(b[1]-b[0])/(end-start)
		}
		delta = core.Points(b[1] - a[1])
	}
	return line + delta
}

func (p *comparisonView) decorations(cx *core.Scope, side int, unified bool, height core.Points) []baseeditor.Decoration {
	model := p.model()
	if model == nil {
		return nil
	}
	options := p.options.Get()
	text := model.indexes[side]
	order := p.order()
	var marks []baseeditor.Decoration
	for i, change := range model.changes {
		span := change.spans[side]
		ink := p.changeColor(cx, change)
		mark := span
		if mark.End > mark.Start && text.Text[mark.End-1] == '\n' {
			mark.End--
		}
		if span.Start != span.End && options.Highlight != compareHighlightNone {
			fill := ink
			if len(change.words[side]) != 0 {
				fill = ink.Faded(.30)
			}
			marks = append(marks, baseeditor.Decoration{Range: mergeEditorRange(text, mark),
				LineStyle: core.Style{Background: fill}, OverviewRuler: &baseeditor.OverviewRulerMark{Style: core.Style{Background: ink}}})
			for _, word := range change.words[side] {
				marks = append(marks, baseeditor.Decoration{Range: mergeEditorRange(text, word), Style: core.Style{Background: ink}})
			}
		}
		if unified {
			other := change.spans[order[0]]
			if other.Start != other.End {
				pos := comparisonInsertionAt(text, span.Start)
				marks = append(marks, baseeditor.Decoration{Range: pos, Block: true,
					Height:  height * core.Points(change.lines[order[0]][1]-change.lines[order[0]][0]),
					Replace: p.unifiedDeletion(cx, i, model.input.value[order[0]][other.Start:other.End], ink)})
			}
		} else if options.Align {
			rows := change.lines[1-side][1] - change.lines[1-side][0] - (change.lines[side][1] - change.lines[side][0])
			if rows > 0 {
				marks = append(marks, baseeditor.Decoration{Range: comparisonInsertionAt(text, span.End), Block: true,
					Height: core.Points(rows) * height, Replace: core.View{Style: fill.Merge(core.Style{Background: core.ColorSurface})}})
			}
		}
	}
	if !options.ExpandAll {
		marks = append(marks, p.collapseDecorations(cx, model, side, height)...)
	}
	return marks
}

func comparisonInsertionAt(index workspace.TextIndex, offset int) baseeditor.Range {
	pos := baseeditor.Position(index.Position(offset))
	return baseeditor.Range{Start: pos, End: pos}
}

func comparisonInsertion(text string, offset int) baseeditor.Range {
	pos := baseeditor.Position{}
	if before := text[:offset]; before != "" {
		pos.Line = strings.Count(before, "\n")
		pos.Column = core.UTF16Len(before[strings.LastIndexByte(before, '\n')+1:])
	}
	return baseeditor.Range{Start: pos, End: pos}
}

func (p *comparisonView) changeColor(cx *core.Scope, change comparisonChange) core.Color {
	order := p.order()
	roleName := "diffModified"
	switch {
	case change.spans[order[0]].Start == change.spans[order[0]].End:
		roleName = "diffInserted"
	case change.spans[order[1]].Start == change.spans[order[1]].End:
		roleName = "diffDeleted"
	}
	if p.w.appearanceAccessibility.Get().RedGreenVision && roleName == "diffInserted" {
		roleName = "diffModified"
	}
	return role(cx, roleName)()
}

func (p *comparisonView) unifiedDeletion(cx *core.Scope, i int, text string, ink core.Color) core.Node {
	return core.View{Style: row.Merge(fill).Merge(core.Style{Gap: 3}), StyleFunc: func() core.Style {
		if p.options.Get().Highlight == compareHighlightNone {
			return core.Style{}
		}
		return core.Style{Background: ink.Faded(.35)}
	}, Children: []core.Node{
		p.hunkButton(cx, p.order()[0], i),
		core.Text{Content: strings.TrimSuffix(text, "\n"), Style: fill.Merge(core.Style{FontFamily: codeFont, FontSize: bodySize, LineHeight: codeLine})},
	}}
}

func (p *comparisonView) collapseDecorations(cx *core.Scope, model *comparisonModel, side int, height core.Points) []baseeditor.Decoration {
	const contextLines = 3
	stats := p.expanded.Get()
	ends := [2]int{strings.Count(model.input.value[0], "\n") + 1, strings.Count(model.input.value[1], "\n") + 1}
	previous := [2]int{}
	var marks []baseeditor.Decoration
	for i := 0; i <= len(model.changes); i++ {
		next := ends
		if i < len(model.changes) {
			for j, lines := range model.changes[i].lines {
				next[j] = lines[0]
			}
		}
		gap := comparisonGap{}
		for j := range next {
			gap.first[j] = previous[j]
			gap.last[j] = next[j]
			if i != 0 {
				gap.first[j] += contextLines
			}
			if i < len(model.changes) {
				gap.last[j] -= contextLines
			}
		}
		start, end := gap.first[side], gap.last[side]
		if end-start >= 6 && !slices.Contains(stats, gap) {
			line := func(n int) baseeditor.Position {
				if n == ends[side] {
					return baseeditor.Position(model.indexes[side].Position(len(model.input.value[side])))
				}
				return baseeditor.Position{Line: n}
			}
			marks = append(marks, baseeditor.Decoration{Range: baseeditor.Range{Start: line(start), End: line(end)},
				Block: true, Height: height, Replace: p.expandButton(cx, gap, end-start)})
		}
		if i < len(model.changes) {
			for j, lines := range model.changes[i].lines {
				previous[j] = lines[1]
			}
		}
	}
	return marks
}

func (p *comparisonView) expandButton(cx *core.Scope, gap comparisonGap, lines int) core.Node {
	label := func() string { return locales.ComparisonUnchangedLines(cx, strconv.Itoa(lines)) }
	return base.Button{LabelFunc: label, Style: row.Merge(fill).Merge(core.Style{Gap: 6, Padding: core.Symmetric(0, 8)}),
		StyleFunc: func() core.Style {
			return hoverStyle(cx).Merge(core.Style{Background: role(cx, "raised")(), Color: role(cx, "secondary")()})
		},
		OnPress: func(core.PressEvent) {
			p.expanded.Update(func(old []comparisonGap) []comparisonGap { return append(slices.Clone(old), gap) })
		},
		Children: []core.Node{icons.View(icons.ExpandAll, 14, nil), core.Text{ContentFunc: label, Style: core.Style{FontSize: labelSize}}}}
}

func (p *comparisonView) dividerScrollTarget() *core.Ref {
	order := p.order()
	if ref := p.scrollRefs[order[0]].Get(); ref != nil {
		return ref
	}
	return p.scrollRefs[order[1]].Get()
}

func (p *comparisonView) divider(cx *core.Scope) core.Node {
	// The divider starts below the captions, at the same y-position as the code panes.
	style := core.Style{Width: core.Pt(comparisonDividerWidth), FlexShrink: core.NoShrink}
	return core.View{Style: style, Children: []core.Node{
		core.View{StyleFunc: func() core.Style {
			return core.Style{Height: core.Pt(p.w.metrics().row), Borders: core.Edges{Bottom: 1}, BorderColor: role(cx, "line")()}
		}},
		core.View{TestID: "comparison.divider", ScrollTarget: p.dividerScrollTarget, Style: fill.Merge(core.Style{Overflow: core.Hidden}), StyleFunc: func() core.Style {
			return core.Style{Borders: core.Edges{Left: 1, Right: 1}, BorderColor: role(cx, "line")()}
		}, Children: []core.Node{p.changeConnections(cx), p.dividerChanges(cx)}},
	}}
}

func (p *comparisonView) changeConnections(cx *core.Scope) core.Node {
	return core.Canvas{
		Style: core.Style{Position: core.Absolute, Left: core.Pt(0), Right: core.Pt(0), Top: core.Pt(0), Bottom: core.Pt(0),
			PointerEvents: core.PointerEventsNone},
		Draw: func(draw *core.Drawing, size core.Size) {
			model := p.model()
			if model == nil || p.options.Get().Highlight == compareHighlightNone {
				return
			}
			order := p.order()
			for _, side := range order {
				p.tops[side].Get()
			}
			x, control := float32(size.Width), float32(size.Width)/2
			for _, change := range model.changes {
				lt := float32(p.changeEdge(model, change, order[0], false))
				lb := float32(p.changeEdge(model, change, order[0], true))
				rt := float32(p.changeEdge(model, change, order[1], false))
				rb := float32(p.changeEdge(model, change, order[1], true))
				if max(lb, rb) < 0 || min(lt, rt) > float32(size.Height) {
					continue
				}
				draw.SetFillColor(p.changeColor(cx, change)).BeginPath().MoveTo(0, lt).
					CubicTo(control, lt, control, rt, x, rt).LineTo(x, rb).
					CubicTo(control, rb, control, lb, 0, lb).ClosePath().Fill()
			}
		},
	}
}

func (p *comparisonView) dividerChanges(cx *core.Scope) core.Node {
	return core.Each(func() []int {
		model := p.model()
		if model == nil {
			return nil
		}
		var visible []int
		left := p.order()[0]
		p.tops[left].Get()
		h := p.heights[left].Get()
		for i, change := range model.changes {
			if y := p.changeEdge(model, change, left, false); y > -codeLine && y < h {
				visible = append(visible, i)
			}
		}
		return visible
	}, func(i int) int { return i }, func(cx *core.Scope, index func() int, _ func() int) core.Node {
		left, right := p.order()[0], p.order()[1]
		return core.View{Style: center.Merge(core.Style{Position: core.Absolute, Left: core.Pt(0), Right: core.Pt(0)}),
			StyleFunc: func() core.Style {
				if model := p.model(); model != nil && index() < len(model.changes) {
					p.tops[left].Get()
					return core.Style{Top: core.Pt(max(0, p.changeEdge(model, model.changes[index()], left, false)))}
				}
				return core.Style{Display: core.DisplayNone}
			},
			Children: []core.Node{
				p.hunkButton(cx, left, index()), p.hunkButton(cx, right, index()),
			}}
	})
}

func (p *comparisonView) changeEdge(model *comparisonModel, change comparisonChange, side int, end bool) core.Points {
	length := model.input.value[side]
	span := change.spans[side]
	offset := span.Start
	if end {
		offset = span.End
	}
	pos := comparisonInsertionAt(model.indexes[side], offset)
	if boxes := p.refs[side].RangeBounds(pos); len(boxes) != 0 {
		top := boxes[0].Frame.Origin.Y
		if end && span.End > span.Start && length[span.End-1] != '\n' {
			top += boxes[0].Frame.Size.Height
		}
		return top
	}
	return core.Points(pos.Start.Line)*codeLine - p.tops[side].Get()
}

func (p *comparisonView) hunkButton(cx *core.Scope, side, index int) core.Node {
	target := 1 - side
	if !p.editable(target) {
		return nil
	}
	tr := locales.For(cx)
	id, glyph, label := "comparison.applyLeft", icons.MergeAcceptLeft, tr.ComparisonAcceptLeft
	if p.order()[1] == side {
		id, glyph, label = "comparison.applyRight", icons.MergeAcceptRight, tr.ComparisonAcceptRight
	}
	return comparisonButton(cx, id, label, glyph, func() { p.transfer(side, index) })
}
