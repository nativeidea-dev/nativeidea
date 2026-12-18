package workbench

import (
	"fmt"
	"html"
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	richCopySettingsPage = "editor.general.richTextCopy"
	editorCopyPlainID    = "code.copyAsPlainText"
	editorCopyRichID     = "code.copyAsRichText"
)

func richCopySettingsView(cx *core.Scope, plain *core.Signal[bool]) core.Node {
	tr := locales.For(cx)
	check := settingsCheckbox(cx, "settings.richCopy.default", tr.SettingsRichCopyByDefault,
		func() bool { return !plain.Get() }, func(rich bool) { plain.Set(!rich) })
	return settingsPage(cx, "settings.richCopy", []func() string{tr.EditorSettings, tr.GeneralSettings, tr.SettingsRichCopy},
		settingsCheckboxHint(cx, check, tr.SettingsRichCopyHint))
}

func (w *workbench) editorCopyActions(editorRequired func(locales.Messages) string) actionCatalog {
	return actionCatalog{
		{id: editorCopyPlainID, label: locales.Messages.EditorCopyPlain, menu: locales.Messages.EditMenu,
			editorOnly: true, reason: editorRequired, run: func() { w.copyEditorSelection(w.active.Get(), false) }},
		{id: editorCopyRichID, label: locales.Messages.EditorCopyRich, menu: locales.Messages.EditMenu,
			editorOnly: true, reason: editorRequired, run: func() { w.copyEditorSelection(w.active.Get(), true) }},
	}
}

func (w *workbench) copyEditorSelection(tab *buffer, rich bool) {
	cx := w.cx
	w.editorCopySequence++
	sequence := w.editorCopySequence
	selections := tab.ref.Selections()
	text := tab.ref.SelectedText()
	if text != "" {
		w.recordClipboardHistory(text)
	}
	if !rich || len(selections) != 1 || text == "" || cx.Env().OS() != core.OSMacOS {
		tab.ref.Run(editor.Copy)
		return
	}
	source, language, selection := tab.text, editorLanguage(tab.fileType), selections[0]
	schemeID := w.editorColorSchemeID.Get()
	fallback := w.editorColorScheme.Get()
	theme, appearance, enabled := editorSchemeTheme(schemeID, w.customEditorColorSchemes.Get(), fallback,
		w.accent.Get(), w.appearanceAccessibility.Get().RedGreenVision)
	if !enabled {
		theme, appearance = workbenchTheme(w.activeTheme(cx), w.accent.Get(), w.appearanceAccessibility.Get().RedGreenVision)
	}
	dark := appearance == core.AppearanceDark
	palette := theme.Light
	if dark {
		palette = theme.Dark
	}
	foreground, background := palette.Colors["editorText"], palette.Surface
	cx.ClipboardChangeCount(func(original int64) {
		if sequence != w.editorCopySequence {
			return
		}
		if original < 0 {
			cx.SetClipboard(text)
			return
		}
		go func() {
			index := workspace.IndexText(source)
			a, b := index.Offset(workspace.Position(selection.Anchor)), index.Offset(workspace.Position(selection.Head))
			formatted := richEditorHTML(source, text, language, min(a, b), max(a, b), foreground, background, dark)
			cx.Post(func() {
				if sequence != w.editorCopySequence {
					return
				}
				cx.ClipboardChangeCount(func(current int64) {
					if sequence != w.editorCopySequence || original != current {
						return
					}
					cx.WriteClipboardItems([]core.ClipboardItem{{Representations: []core.ClipboardRepresentation{
						{Type: "public.utf8-plain-text", Data: []byte(text)},
						{Type: "public.html", Data: []byte(formatted)},
					}}}, func(err error) {
						if err != nil && sequence == w.editorCopySequence {
							cx.SetClipboard(text)
						}
					})
				})
			})
		}()
	})
}

func richEditorHTML(source, text, language string, start, end int, foreground, background core.Color, dark bool) string {
	var out strings.Builder
	fmt.Fprintf(&out, `<pre style="font-family:'%s',monospace;font-size:%dpt;color:#%06x;background:#%06x">`,
		html.EscapeString(codeFont), bodySize, uint32(foreground)>>8, uint32(background)>>8)
	lexer := lexers.Get(language)
	if lexer == nil || start >= end || source[start:end] != text {
		out.WriteString(html.EscapeString(text))
	} else {
		// Start the lexer at the beginning of the document so a selection
		// inside a multiline comment or string retains the correct ink.
		tokens, err := chroma.Coalesce(lexer).Tokenise(nil, source)
		if err != nil {
			out.WriteString(html.EscapeString(text))
		} else {
			appendRichEditorTokens(&out, source, tokens, start, end, dark)
		}
	}
	out.WriteString("</pre>")
	return out.String()
}

func appendRichEditorTokens(out *strings.Builder, source string, tokens chroma.Iterator, start, end int, dark bool) {
	offset, written := 0, start
	for tok := tokens(); tok != chroma.EOF && offset < end; tok = tokens() {
		stop := offset + len(tok.Value)
		lo, hi := max(start, offset), min(end, stop)
		offset = stop
		if lo >= hi {
			continue
		}
		text := html.EscapeString(source[lo:hi])
		color, italic := richEditorTokenColor(tok.Type, dark)
		switch {
		case italic:
			fmt.Fprintf(out, `<span style="color:#%06x;font-style:italic">%s</span>`, color, text)
		case color != 0:
			fmt.Fprintf(out, `<span style="color:#%06x">%s</span>`, color, text)
		default:
			out.WriteString(text)
		}
		written = hi
	}
	out.WriteString(html.EscapeString(source[written:end]))
}

func richEditorTokenColor(kind chroma.TokenType, dark bool) (uint32, bool) {
	var light, night uint32
	italic := false
	switch {
	case kind.InCategory(chroma.Comment):
		light, night, italic = 0x6e7781, 0x7d7a72, true
	case kind == chroma.KeywordType || kind == chroma.NameBuiltin || kind == chroma.NameTag:
		light, night = 0x0a7285, 0x6fd3d8
	case kind == chroma.KeywordConstant || kind == chroma.NameConstant || kind.SubCategory() == chroma.LiteralNumber:
		light, night = 0x953800, 0xf5b27a
	case kind.InCategory(chroma.Keyword) || kind == chroma.OperatorWord:
		light, night = 0x8250df, 0xc4a7ff
	case kind.SubCategory() == chroma.LiteralString || kind == chroma.GenericInserted:
		light, night = 0x116329, 0x9fd68a
	case kind == chroma.NameFunction || kind == chroma.NameClass || kind == chroma.NameNamespace:
		light, night = 0x0550ae, 0x82b8ff
	case kind == chroma.NameAttribute || kind == chroma.NameProperty:
		light, night = 0x7d4e00, 0xf0c674
	}
	if dark {
		return night, italic
	}
	return light, italic
}
