package workbench

import (
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/viewer"
	"github.com/nsgo-dev/nsgo-rich/diagram"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) markdownDiagram(cx *core.Scope, b *buffer, code textview.CodeBlock) core.Node {
	tr := locales.For(cx)
	full, saving := core.NewSignal(cx, false), core.NewSignal(cx, false)
	message := core.NewSignal(cx, "")
	makeDiagram := func(id string) core.Node {
		return diagram.View{Source: code.Code, TestID: id, NoImages: true, Style: core.Style{AlignSelf: core.AlignCenter}, ErrorStyle: core.Style{FontFamily: codeFont},
			ThemeFunc: func() *diagram.Theme {
				p := cx.Palette()
				return &diagram.Theme{Background: p.Surface, Surface: p.Colors["raised"], SurfaceAlt: p.Background,
					Text: p.Text, Muted: p.TextMuted, Border: p.Border, Line: p.TextMuted, Accent: p.Accent}
			}}
	}
	var invoker *core.Ref
	open := func() {
		if w.openDialog.Get() != "" {
			return
		}
		invoker = core.FocusedRef(cx)
		w.openDialog.Set("markdown.diagram")
		full.Set(true)
	}
	close := func() {
		full.Set(false)
		if w.openDialog.Get() == "markdown.diagram" {
			w.openDialog.Set("")
		}
	}
	cx.Cleanup(func() {
		if full.GetUntracked() && w.openDialog.GetUntracked() == "markdown.diagram" {
			w.openDialog.Set("")
		}
	})
	save := func(raster bool) {
		if saving.Get() || w.project.Get() == nil || b != w.active.Get() {
			return
		}
		saving.Set(true)
		message.Set("")
		start := b.disk.Folder().Path
		look := viewer.DiagramTheme(cx.Palette())
		extension, mediaType := ".svg", "image/svg+xml"
		if raster {
			extension, mediaType = ".png", "image/png"
		}
		go func() {
			data, err := viewer.ExportDiagram(code.Code, look, raster)
			cx.Post(func() {
				if b != w.active.Get() {
					saving.Set(false)
					return
				}
				if err != nil {
					saving.Set(false)
					message.Set(tr.DiagramSaveFailed(w.reason(err)))
					return
				}
				cx.SaveFile(core.SaveOptions{Name: "mermaid-diagram" + extension, MIME: mediaType, Start: start, Data: data},
					func(_ bool, _ string, err error) {
						saving.Set(false)
						if err != nil {
							message.Set(tr.DiagramSaveFailed(w.reason(err)))
						}
					})
			})
		}()
	}
	toolbar := func(fullscreen bool) core.Node {
		download := iconButton(cx, "markdown-diagram.save", tr.DownloadDiagram, icons.Download, 24, func() { save(true) })
		download.Disabled = saving.Get
		vector := iconButton(cx, "markdown-diagram.saveSVG", tr.SaveDiagramSVG, icons.Export, 24, func() { save(false) })
		vector.Disabled = saving.Get
		button := iconButton(cx, "markdown-diagram.fullscreen", tr.FullScreenDiagram, icons.Fullscreen, 24, open)
		if fullscreen {
			button = iconButton(cx, "markdown-diagram.close", tr.Close, icons.Close, 24, close)
		}
		return core.View{Style: row.Merge(core.Style{JustifyContent: core.JustifyEnd, Gap: 4}), Children: []core.Node{
			iconButton(cx, "markdown-diagram.copy", tr.MarkdownCopyCode, icons.Copy, 24, func() { cx.SetClipboard(code.Code) }),
			download, vector, button,
		}}
	}
	return core.View{Style: core.Style{Gap: 6, MinWidth: core.Pt(0)}, Children: []core.Node{
		toolbar(false),
		makeDiagram("markdown-diagram"),
		notice(cx, "markdown-diagram.error", message),
		base.Dialog{Animation: core.ModalNone, TestID: "markdown-diagram-dialog", Label: tr.FullScreenDiagram(), Open: full.Get,
			OnOpenChange: func(on bool, _ base.Reason) {
				if !on {
					close()
				}
			},
			OnClose: func() {
				if invoker != nil {
					invoker.Focus()
				}
			},
			PopupStyle: core.Style{Width: core.Pct(96), Height: core.Pct(94), Padding: core.All(12), CornerRadius: 10},
			PopupStyleFunc: func() core.Style {
				return core.Style{Background: cx.Palette().Surface, Shadows: dialogShadows(cx.Palette())}
			},
			Children: []core.Node{toolbar(true), core.Func(func(cx *core.Scope) core.Node {
				return expandedDiagramViewport(cx, makeDiagram("markdown-diagram-expanded"))
			}), notice(cx, "markdown-diagram.error", message)},
		},
	}}
}

func expandedDiagramViewport(cx *core.Scope, drawing core.Node) core.Node {
	state := newImageViewerState(cx)
	fit := func() {
		natural, viewport := state.natural.Get(), state.viewport.Get()
		if natural.Width > 0 && natural.Height > 0 && viewport.Width > 0 && viewport.Height > 0 {
			state.center(min(3, fitImageZoom(natural, viewport)))
		}
	}
	cx.Effect(fit)
	var dragStart imageTransform
	return core.View{TestID: "markdown-diagram.viewport", Style: fill.Merge(core.Style{Overflow: core.Hidden, Cursor: core.CursorGrab}),
		OnLayout: func(bounds core.Bounds) { state.viewport.Set(bounds.Size) },
		OnMouseDown: func(e core.MouseButtonEvent) {
			if e.Button == core.MouseButtonLeft && e.Clicks == 2 {
				fit()
			}
		},
		OnWheel: func(e core.WheelEvent) bool {
			if e.Modifiers.Platform || e.Modifiers.Control {
				delta := markdownWheelDelta(cx.Env().OS(), e)
				state.zoomAt(state.view.Get().Zoom*markdownAssetZoom(delta), e.Position)
				return true
			}
			return false
		},
		OnPan: func(e core.PanEvent) {
			switch e.Phase {
			case core.GestureBegan:
				dragStart = state.view.Get()
			case core.GestureChanged:
				next := dragStart
				next.X += e.Translation.X
				next.Y += e.Translation.Y
				state.view.Set(next)
			}
		},
		Children: []core.Node{core.View{TestID: "markdown-diagram.drawing",
			OnLayout: func(bounds core.Bounds) { state.natural.Set(bounds.Size) },
			StyleFunc: func() core.Style {
				transform := state.view.Get()
				return core.Style{Position: core.Absolute, Left: core.Pt(0), Top: core.Pt(0),
					TransformOrigin: core.ObjectPosition{X: core.PositionAxis{Offset: core.Pt(0)}, Y: core.PositionAxis{Offset: core.Pt(0)}},
					Transform:       core.Transform{Scale: float32(transform.Zoom), TranslateX: transform.X, TranslateY: transform.Y}}
			},
			Children: []core.Node{drawing},
		}},
	}
}
