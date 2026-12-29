package workbench

import (
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type codeVisionHint struct {
	line, indent                   int
	kind, position, label, tooltip string
	query                          goUsageQuery
}

type editorCodeVision struct {
	w           *workbench
	tab         *buffer
	editor      *editor.Editor
	hints       func() []codeVisionHint
	blame       func() []workspace.GitBlameLine
	sourceLines func() []string
}

func isLargeCodeVisionDocument(text string) bool {
	return len(text) > syntaxOnDemandMaxBytes || strings.Count(text, "\n") >= syntaxOnDemandMaxLines
}

func (w *workbench) bindEditorCodeVision(cx *core.Scope, tab *buffer, e *editor.Editor, blame func() []workspace.GitBlameLine) *editorCodeVision {
	if e.Language != "go" || tab.isSystemReadOnly() || tab.disk == nil {
		return nil
	}
	counts := w.watchGoUsageHints(cx, tab)
	if blame == nil {
		blame = w.watchEditorBlame(cx, tab)
	}
	v := &editorCodeVision{w: w, tab: tab, editor: e, blame: blame}
	isLarge := core.NewMemo(cx, func() bool {
		tab.version.Get()
		return isLargeCodeVisionDocument(tab.text)
	})
	sourceLines := core.NewMemoFunc(cx, func() []string {
		if isLarge.Get() {
			return nil
		}
		tab.version.Get()
		return strings.Split(tab.text, "\n")
	}, nil)
	v.sourceLines = sourceLines.Get
	v.hints = func() []codeVisionHint {
		if !w.codeVisionEnabled() || isLarge.Get() {
			return nil
		}
		path, outline := tab.path.Get(), tab.outline.Get()
		if outline == nil || outline.path != path || outline.version != tab.version.Get() {
			return nil
		}
		p, tr := normalizeInlayHintPreferences(w.inlayHintPreferences.Get()), locales.For(cx)
		if !p.CodeVisionUsages && !p.CodeVisionAuthor {
			return nil
		}
		lines := sourceLines.Get()
		// Compute hints across the full normal-sized file (not per-viewport) so
		// scrolling never adds/removes Block decorations or triggers O(N) relayout.
		matched := goUsageTargetsWithSymbolsLimit(path, outline.symbols, 0, len(lines), 160)
		if len(matched) == 0 {
			return nil
		}
		var usageList []goUsageCount
		showUsages := p.CodeVisionUsages && w.goUsageHintsEnabled(w.bufferProjectTree(tab), tab)
		if showUsages {
			usageList = counts()
		}
		var blameLines []workspace.GitBlameLine
		if p.CodeVisionAuthor {
			blameLines = v.blame()
		}
		var hints []codeVisionHint
		for _, target := range matched {
			query := target.query
			line := codeVisionDeclarationLine(lines, query.position.Line)
			indent := 0
			for _, ch := range lines[line] {
				if ch == ' ' {
					indent++
				} else if ch == '\t' {
					indent += max(1, e.TabSize) - indent%max(1, e.TabSize)
				} else {
					break
				}
			}
			if showUsages && len(usageList) > 0 {
				if i := slices.IndexFunc(usageList, func(h goUsageCount) bool { return h.query == query }); i >= 0 {
					count := usageList[i].count
					if count != 0 || p.CodeVisionNoUsages {
						label := tr.CodeVisionUsageCount(strconv.Itoa(count))
						if count == 0 {
							label = tr.CodeVisionNoUsages()
						}
						if count == 1 {
							label = tr.CodeVisionOneUsage()
						}
						hints = append(hints, codeVisionHint{line: line, indent: indent, kind: "usages", position: p.CodeVisionUsagesPosition,
							label: label, tooltip: tr.CodeVisionUsageTooltip(query.symbol), query: query})
					}
				}
			}
			if p.CodeVisionAuthor && len(blameLines) > 0 {
				symbol := target.symbol
				if author := declarationAuthor(blameLines, symbol.Start.Line, symbol.End.Line); author != nil {
					label, tooltip := w.codeAuthorText(cx, author)
					hints = append(hints, codeVisionHint{line: line, indent: indent, kind: "author", position: p.CodeVisionAuthorPosition,
						label: label, tooltip: tooltip, query: query})
				}
			}
		}
		return hints
	}
	hints := core.NewMemoFunc(cx, v.hints, slices.Equal)
	v.hints = hints.Get
	topGroups := core.NewMemoFunc(cx, func() [][]codeVisionHint {
		return codeVisionGroups(v.hints(), "top")
	}, func(a, b [][]codeVisionHint) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if !slices.Equal(a[i], b[i]) {
				return false
			}
		}
		return true
	})
	decorations := e.Decorations
	e.Decorations = func() []editor.Decoration {
		marks := decorations()
		for _, group := range topGroups.Get() {
			at := editor.Position{Line: group[0].line}
			indent := editorDigitWidth(cx, e) * core.Points(group[0].indent)
			marks = append(marks, editor.Decoration{Range: editor.Range{Start: at, End: at}, Block: true,
				Height: v.height(cx), Replace: core.View{TestID: "editor-code-vision-top",
					Style: row.Merge(core.Style{Height: core.Pt(v.height(cx)), Padding: core.Edges{Left: 4 + indent}, Gap: 12,
						Overflow: core.Hidden, AlignSelf: core.AlignStretch}), Children: v.hintViews(cx, group)}})
		}
		return marks
	}
	// Only top-positioned blocks shift text and gutter line heights.
	var prevTopCount int
	topInitialized := false
	cx.Effect(func() {
		cur := topGroups.Get()
		if !topInitialized {
			topInitialized = true
			prevTopCount = len(cur)
			if len(cur) == 0 {
				return
			}
		} else if len(cur) == 0 && prevTopCount == 0 {
			return
		} else {
			prevTopCount = len(cur)
		}
		cx.Post(func() { tab.viewChanged.Update(func(n uint64) uint64 { return n + 1 }) })
	})
	return v
}

func codeVisionDeclarationLine(lines []string, line int) int {
	line = min(len(lines)-1, max(0, line))
	for i := 0; i < 50 && line > 0; i++ {
		previous := strings.TrimSpace(lines[line-1])
		if !(strings.HasPrefix(previous, "///") || strings.HasPrefix(previous, "//!") ||
			strings.HasPrefix(previous, "/**") || strings.HasPrefix(previous, "*")) {
			break
		}
		line--
	}
	return line
}

func codeVisionGroups(hints []codeVisionHint, position string) [][]codeVisionHint {
	var groups [][]codeVisionHint
	for _, hint := range hints {
		if hint.position != position {
			continue
		}
		if len(groups) == 0 || groups[len(groups)-1][0].line != hint.line {
			groups = append(groups, nil)
		}
		groups[len(groups)-1] = append(groups[len(groups)-1], hint)
	}
	return groups
}

func (v *editorCodeVision) height(cx *core.Scope) core.Points {
	return max(16, core.Points(cx.MeasureText("Ag中", core.Font{Family: v.w.interfaceStyle(0).FontFamily, Size: max(1, v.editor.FontSize-1)}).LineHeight))
}

var codeVisionAuthorIcon = core.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><path fill="currentColor" d="M8 2a3 3 0 110 6 3 3 0 010-6zM2.5 14c0-3 2.5-5 5.5-5s5.5 2 5.5 5z"/></svg>`))

func (v *editorCodeVision) hintViews(cx *core.Scope, hints []codeVisionHint) []core.Node {
	var nodes []core.Node
	for _, hint := range hints {
		var children []core.Node
		if hint.kind == "author" {
			children = append(children, core.Icon{SVG: codeVisionAuthorIcon, Style: core.Style{Width: core.Pt(10), Height: core.Pt(10)}})
		}
		children = append(children, core.Text{Content: hint.label})
		nodes = append(nodes, core.View{TestID: "editor-" + map[string]string{"usages": "usage", "author": "author"}[hint.kind] + "-hint",
			Role: core.RoleButton, Label: hint.label, NoFocus: true,
			Style: row.Merge(core.Style{Gap: 4, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style {
				return core.Style{FontFamily: v.w.interfaceStyle(0).FontFamily, FontSize: max(1, v.editor.FontSize-1), Color: role(cx, "editorUsageHint")(),
					Hover: &core.Style{Color: role(cx, "accent")(), Cursor: core.CursorPointer, TextDecoration: core.TextDecorationUnderline}}
			}, Tooltip: core.Text{Content: hint.tooltip},
			OnPress: func(core.PressEvent) {
				v.w.activateTab(v.tab, false)
				v.tab.ref.Focus()
				if hint.kind == "author" {
					v.w.toggleGitAnnotations(v.tab)
				} else if tree := v.w.project.Get(); v.w.goUsageHintsEnabled(tree, v.tab) {
					v.tab.ref.SetSelections([]editor.Selection{{Anchor: editor.Position(hint.query.position), Head: editor.Position(hint.query.position)}})
					v.w.showGoUsages(tree, hint.query)
				}
			}, OnContextMenu: func(event core.ContextMenuEvent) {
				showPopupMenu(cx, v.w.codeVisionMenu(cx, hint.kind), event.PagePosition, nil)
			}, Children: children})
	}
	return nodes
}

func (w *workbench) codeVisionMenu(cx *core.Scope, kind string) []desktop.MenuItem {
	tr := locales.For(cx)
	hide := tr.HideCodeVisionUsages()
	if kind == "author" {
		hide = tr.HideCodeVisionAuthor()
	}
	return []desktop.MenuItem{
		{Label: hide, OnSelect: func() {
			w.storeSetting(w.inlayHintPreferences.Update(func(p inlayHintPreferences) inlayHintPreferences {
				p = normalizeInlayHintPreferences(p)
				if kind == "author" {
					p.CodeVisionAuthor = false
				} else {
					p.CodeVisionUsages = false
				}
				return p
			}))
		}},
		{Label: tr.HideCodeVision(), OnSelect: func() { w.setCodeVisionEnabled(false) }},
		{Separator: true},
		{Label: tr.CodeVisionSettings(), OnSelect: func() { w.showSettingsPage(inlayHintsSettingsPage) }},
	}
}

func (v *editorCodeVision) rightView(cx *core.Scope, text *core.Ref) core.Node {
	if v == nil {
		return nil
	}
	visibleLines := core.NewMemo(cx, func() [2]int {
		v.tab.viewChanged.Get()
		r := v.tab.ref.VisibleRange()
		return [2]int{r.Start.Line, r.End.Line}
	})
	visibleRightGroups := core.NewMemoFunc(cx, func() [][]codeVisionHint {
		all := codeVisionGroups(v.hints(), "right")
		if len(all) == 0 {
			return nil
		}
		vis := visibleLines.Get()
		var out [][]codeVisionHint
		for _, g := range all {
			if line := g[0].line; line >= vis[0]-10 && line <= vis[1]+10 {
				out = append(out, g)
			}
		}
		return out
	}, func(a, b [][]codeVisionHint) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if !slices.Equal(a[i], b[i]) {
				return false
			}
		}
		return true
	})
	return core.Each(visibleRightGroups.Get,
		func(group []codeVisionHint) int { return group[0].line }, func(cx *core.Scope, group func() []codeVisionHint, _ func() int) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				b, line := v.tab, group()[0].line
				b.viewChanged.Get()
				frame, attached := text.Bounds()
				if !attached || !b.refLineVisible(line) {
					return nil
				}
				lines := v.sourceLines()
				if line >= len(lines) {
					return nil
				}
				boxes := b.ref.RangeBounds(editor.Range{Start: editor.Position{Line: line}, End: editor.Position{Line: line, Column: workspace.UTF16Len(lines[line])}})
				if len(boxes) == 0 {
					return nil
				}
				end := boxes[len(boxes)-1].Page
				return core.View{TestID: "editor-code-vision-right", Style: row.Merge(core.Style{Position: core.Absolute,
					Left: core.Pt(end.Origin.X + end.Size.Width - frame.Origin.X + 12), Top: core.Pt(end.Origin.Y - frame.Origin.Y),
					Height: core.Pt(v.editor.LineHeight), Gap: 12}), Children: v.hintViews(cx, group())}
			})
		})
}
