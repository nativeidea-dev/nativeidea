package workbench

import (
	"context"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/gols"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) goParameterInfo(cx *core.Scope, b *buffer) core.Node {
	info := core.NewSignal(cx, gols.Signature{})
	cx.Effect(func() {
		info.Set(gols.Signature{})
		prefs, position := w.completionPreferences.Get(), b.caret.Get()
		b.version.Get()
		if prefs.NoParameters || w.active.Get() != b || w.pane.Get() != "editor" || b.composing.Get() || b.completion.Get() != nil ||
			w.openDialog.Get() != "" || w.settings != nil {
			return
		}
		at := b.textIndex().Offset(workspace.Position(position))
		if !strings.ContainsRune(b.text[max(0, at-2048):at], '(') {
			return
		}
		ctx := cx.Context()
		cx.AfterFunc(prefs.parametersDelay(), func() {
			editorGoLookup(cx, w, b, ctx, func(client *gols.Client, request context.Context, path string) (gols.Signature, error) {
				return client.SignatureHelp(request, path, workspace.Position(position))
			}, func(value gols.Signature) {
				if b.caret.Get() == position && w.pane.Get() == "editor" && b.completion.Get() == nil && w.openDialog.Get() == "" && w.settings == nil {
					info.Set(value)
				}
			})
		})
	})
	return core.Show{When: func() bool { return info.Get().Label != "" }, Then: func(cx *core.Scope) core.Node {
		dismiss := func() { info.Set(gols.Signature{}) }
		cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, dismiss)
		return core.Overlay{TestID: "editor.parameterInfo", LabelFunc: locales.For(cx).SettingsParameterInfo,
			AnchorBounds: func() core.Bounds {
				b.viewChanged.Get()
				frame, _ := b.ref.CaretBounds()
				return frame.Page
			}, Placement: core.PlaceTop, Offset: 4, Align: core.AlignStart, Margin: 6, OnCancel: dismiss,
			PointerEvents: core.PointerEventsNone,
			Style:         core.Style{MaxWidth: core.Pt(480), Padding: core.Symmetric(6, 10), BorderWidth: 1, CornerRadius: 6},
			StyleFunc:     func() core.Style { return editorSuggestionPopupStyle(cx) },
			Children: []core.Node{core.Text{Style: core.Style{FontFamily: codeFont}, SpansFunc: func() []core.Span {
				value := info.Get()
				start, rest, found := strings.Cut(value.Label, value.Parameter)
				if value.Parameter == "" || !found {
					return []core.Span{{Content: value.Label}}
				}
				return []core.Span{{Content: start}, {Content: value.Parameter, Style: core.Style{FontWeight: ui.Semibold}}, {Content: rest}}
			}}},
		}
	}}
}
