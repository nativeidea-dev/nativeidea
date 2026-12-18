package workbench

import (
	"strings"
	"time"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type editorDocComment struct {
	start, end editor.Position
	document   textview.Document
}

func readEditorDocComments(language, source string) []editorDocComment {
	if !strings.Contains(source, "/**") && !strings.Contains(source, "///") && !strings.Contains(source, "//!") {
		return nil
	}
	lexer := lexers.Get(language)
	if lexer == nil {
		return nil
	}
	tokens, err := lexer.Tokenise(nil, source)
	if err != nil {
		return nil
	}
	type comment struct {
		start, end int
		text       string
		block      bool
	}
	var found []comment
	offset := 0
	for token := tokens(); token != chroma.EOF; token = tokens() {
		start := offset
		offset = min(len(source), offset+len(token.Value))
		if !token.Type.InCategory(chroma.Comment) || start == offset {
			continue
		}
		raw := strings.TrimRight(source[start:offset], " \t\n\r")
		block := strings.HasPrefix(raw, "/**") && !strings.HasPrefix(raw, "/**/") && strings.HasSuffix(raw, "*/")
		line := strings.HasPrefix(raw, "///") && !strings.HasPrefix(raw, "////") || strings.HasPrefix(raw, "//!")
		if !line && !block {
			continue
		}
		end := start + len(raw)
		before := strings.LastIndexByte(source[:start], '\n') + 1
		after, _, _ := strings.Cut(source[end:], "\n")
		if strings.TrimSpace(source[before:start]) != "" || strings.TrimSpace(after) != "" {
			continue
		}
		if line && len(found) > 0 {
			prev := &found[len(found)-1]
			gap := source[prev.end:start]
			if !prev.block && strings.Count(gap, "\n") == 1 && strings.TrimSpace(gap) == "" {
				prev.end = end
				continue
			}
		}
		found = append(found, comment{start: start, end: end, block: block})
	}
	if len(found) == 0 {
		return nil
	}
	index := workspace.IndexText(source)
	var docs []editorDocComment
	for _, match := range found {
		raw := source[match.start:match.end]
		if match.block {
			raw = raw[3 : len(raw)-2]
		}
		var lines []string
		for line := range strings.SplitSeq(raw, "\n") {
			line = strings.TrimLeft(line, " \t")
			if match.block {
				line = strings.TrimPrefix(line, "*")
			} else if strings.HasPrefix(line, "///") || strings.HasPrefix(line, "//!") {
				line = line[3:]
			}
			lines = append(lines, strings.TrimPrefix(line, " "))
		}
		if description := strings.TrimSpace(strings.Join(lines, "\n")); description != "" {
			docs = append(docs, editorDocComment{start: editor.Position(index.Position(match.start)), end: editor.Position(index.Position(match.end)),
				document: textview.Parse(description)})
		}
	}
	return docs
}

func (w *workbench) editorDocComments(cx *core.Scope, b *buffer, language string, text *core.Ref) core.Node {
	comments := core.NewSignalFunc(cx, []editorDocComment(nil), nil)
	raw := core.NewSignal(cx, -1)
	cx.Effect(func() {
		comments.Set(nil)
		raw.Set(-1)
		if !w.editorAppearancePreferences.Get().RenderDocComments || b.group.active.Get() != b {
			return
		}
		version, source := b.version.Get(), b.text
		ctx := cx.Context()
		cx.AfterFunc(100*time.Millisecond, func() {
			go func() {
				found := readEditorDocComments(language, source)
				cx.Post(func() {
					if ctx.Err() == nil && b.version.Get() == version && w.editorAppearancePreferences.Get().RenderDocComments {
						comments.Set(found)
					}
				})
			}()
		})
	})
	visibleLines := core.NewMemo(cx, func() [2]int {
		b.viewChanged.Get()
		r := b.ref.VisibleRange()
		return [2]int{r.Start.Line, r.End.Line}
	})
	return core.Each(func() []editorDocComment {
		all := comments.Get()
		if len(all) == 0 {
			return nil
		}
		visible := visibleLines.Get()
		var docs []editorDocComment
		for _, doc := range all {
			if doc.end.Line >= visible[0] && doc.start.Line <= visible[1] {
				docs = append(docs, doc)
			}
		}
		return docs
	}, func(doc editorDocComment) int { return doc.start.Line }, func(cx *core.Scope, doc func() editorDocComment, _ func() int) core.Node {
		tr := locales.For(cx)
		box := func() (core.Bounds, bool) {
			b.viewChanged.Get()
			frame, attached := text.Bounds()
			if !attached || !b.refLineVisible(doc().start.Line) {
				return core.Bounds{}, false
			}
			boxes := b.ref.RangeBounds(editor.Range{Start: doc().start, End: doc().end})
			if len(boxes) == 0 {
				return core.Bounds{}, false
			}
			first, last := boxes[0].Page, boxes[len(boxes)-1].Page
			return core.Bounds{Origin: core.Point{X: first.Origin.X - frame.Origin.X, Y: first.Origin.Y - frame.Origin.Y},
				Size: core.Size{Height: last.Origin.Y + last.Size.Height - first.Origin.Y}}, true
		}
		return core.Show{When: func() bool {
			line := b.caret.Get().Line
			_, ok := box()
			return ok && raw.Get() != doc().start.Line && (line < doc().start.Line || line > doc().end.Line)
		}, Then: func(cx *core.Scope) core.Node {
			preview := ui.TextView{DocumentFunc: func() textview.Document { return doc().document },
				RenderImage: func(_ *core.Scope, image textview.Image) core.Node { return core.Text{Content: image.Alt} },
				StyleOf: func(part textview.Part) core.Style {
					if part == textview.PartRoot {
						return core.Style{FontFamily: uiFont, FontSize: bodySize, LineHeight: codeLine}
					}
					return core.Style{}
				}}
			button := iconButton(cx, "editor-doc-source", tr.SettingsEditorEditDocSource, icons.DocCommentEdit, 18, func() {
				raw.Set(doc().start.Line)
				b.ref.Focus()
			})
			button.NoFocus = true
			button.Style = button.Style.Merge(core.Style{Position: core.Absolute, Left: core.Pt(0), Top: core.Pt(0)})
			return core.View{TestID: "editor-rendered-doc",
				Style: core.Style{Position: core.Absolute, Right: core.Pt(0), Overflow: core.Hidden, Padding: core.Edges{Left: 20}},
				StyleFunc: func() core.Style {
					at, _ := box()
					return core.Style{Left: core.Pt(at.Origin.X), Top: core.Pt(at.Origin.Y),
						Height: core.Pt(at.Size.Height), Background: cx.Palette().Surface}
				}, Children: []core.Node{preview, button}}
		}}
	})
}

func (b *buffer) refLineVisible(line int) bool {
	for _, fold := range b.ref.Folds() {
		if line > fold.StartLine && line <= fold.EndLine {
			return false
		}
	}
	return true
}
