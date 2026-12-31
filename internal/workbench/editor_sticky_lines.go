package workbench

import (
	"slices"
	"sort"
	"strconv"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
)

type stickyHeader struct {
	line int
	text string
}

func (w *workbench) editorStickyLines(cx *core.Scope, b *buffer) core.Node {
	id := "editor-sticky"
	if b.markdown != nil {
		id = "markdown-sticky"
	}
	topLine := core.NewMemo(cx, func() int {
		b.viewChanged.Get()
		return b.ref.VisibleRange().Start.Line
	})
	headers := core.NewMemoFunc(cx, func() []stickyHeader {
		prefs := w.markdownPreferences.Get()
		if !prefs.stickyLines(b.fileType) {
			return nil
		}
		line, version := topLine.Get(), b.version.Get()
		var visible []stickyHeader
		if m := b.markdown; m != nil {
			doc := m.doc.Get()
			if doc == nil || doc.Version != version {
				return nil
			}
			last := sort.Search(len(doc.Headings), func(i int) bool { return doc.Headings[i].Line >= line }) - 1
			for last >= 0 && len(visible) < prefs.stickyLimit() {
				heading := doc.Headings[last]
				if line < heading.End {
					visible = append(visible, stickyHeader{heading.Line, heading.Source})
				}
				last = heading.Parent
			}
		} else {
			outline := b.outline.Get()
			if outline == nil || outline.version != version || outline.path != b.path.Get() {
				return nil
			}
			last := sort.Search(len(outline.scopes), func(i int) bool { return outline.scopes[i].Start >= line }) - 1
			for i := last; i >= 0 && len(visible) < prefs.stickyLimit(); {
				region := outline.scopes[i]
				if region.End >= line && region.Start >= 0 && region.Start < len(outline.lines) {
					visible = append(visible, stickyHeader{region.Start, outline.lines[region.Start]})
				}
				if i < len(outline.scopeParents) {
					i = outline.scopeParents[i]
				} else {
					i--
				}
			}
		}
		slices.Reverse(visible)
		return visible
	}, slices.Equal)
	slots := core.NewMemoFunc(cx, func() []int {
		n := len(headers.Get())
		out := make([]int, n)
		for i := range out {
			out[i] = i
		}
		return out
	}, slices.Equal)
	return core.Show{When: func() bool { return len(headers.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
		return core.View{TestID: id + "-lines", ScrollTarget: b.scrollRef.Get, Style: core.Style{
			Position: core.Absolute, Top: core.Pt(0), Left: core.Pt(0), Right: core.Pt(0), ZIndex: 4,
		}, StyleFunc: func() core.Style {
			p := cx.Palette()
			bg := w.resolvedEditorCanvasBackground(cx, editorLanguage(b.fileType))
			if bg == 0 {
				bg = p.Surface
			}
			return core.Style{Background: bg, Borders: core.Edges{Bottom: 1}, BorderColor: p.Colors["line"]}
		}, Children: []core.Node{
			core.Each(slots.Get, func(i int) int { return i },
				func(cx *core.Scope, idx func() int, _ func() int) core.Node {
					get := func() stickyHeader {
						all := headers.Get()
						if i := idx(); i >= 0 && i < len(all) {
							return all[i]
						}
						return stickyHeader{}
					}
					var textRef core.Ref
					return base.Button{TestID: id + "-line", NoFocus: true,
						LabelFunc: func() string { return get().text },
						Style:     row.Merge(core.Style{Height: core.Pt(codeLine), Overflow: core.Hidden, FontSize: bodySize}),
						StyleFunc: func() core.Style {
							font := w.currentEditorFont.Get()
							return hoverStyle(cx).Merge(core.Style{FontFamily: font.fontFamily(), FontFeatures: font.fontFeatures()})
						},
						OnPress: func(e core.PressEvent) {
							heading := get()
							p := editor.Position{Line: heading.line}
							if !e.Keyboard {
								if bounds, ok := textRef.Bounds(); ok {
									column, _, _ := textRef.TextCaretAt(core.Point{
										X: e.PagePosition.X - bounds.Origin.X, Y: e.PagePosition.Y - bounds.Origin.Y,
									})
									p.Column = column
								}
							}
							w.activateTab(b, false)
							if m := b.markdown; m != nil {
								m.preferPreview.Set(false)
							}
							w.jumpTo(b, p, true)
						},
						Children: []core.Node{
							core.Text{TestID: id + "-gutter", MaxLines: 1, ContentFunc: func() string { return strconv.Itoa(get().line + 1) },
								Style: core.Style{Width: core.Pt(54), Height: core.Pt(codeLine), Padding: core.Edges{Left: 12}, LineHeight: codeLine, Color: core.ThemeColor("currentLineNumber")},
								StyleFunc: func() core.Style {
									return core.Style{
										Background:  w.resolvedEditorGutterBackground(cx, editorLanguage(b.fileType)),
										Borders:     core.Edges{Right: 1},
										BorderColor: role(cx, "editorGutterBorder")(),
									}
								},
							},
							core.Text{Ref: &textRef, ContentFunc: func() string { return get().text }, MaxLines: 1,
								Style: fill.Merge(core.Style{Padding: core.Edges{Left: 4}, LineHeight: codeLine, Color: core.ThemeColor("editorText")}),
							},
						}}
				}),
		}}
	}}
}
