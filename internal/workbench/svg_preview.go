package workbench

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/viewer"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type svgPreviewState struct {
	mode       *core.Signal[markdownMode]
	image      *imageViewerState
	decoded    *core.Signal[*viewer.Image]
	parseError *core.Signal[string]
}

func isSVGPath(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".svg")
}

func newSVGPreviewState(cx *core.Scope, mode markdownMode) *svgPreviewState {
	if mode != markdownPreview && mode != markdownEditor {
		mode = markdownSplit
	}
	return &svgPreviewState{
		mode:       core.NewSignal(cx, mode),
		image:      newImageViewerState(cx),
		decoded:    core.NewSignal(cx, (*viewer.Image)(nil)),
		parseError: core.NewSignal(cx, ""),
	}
}

func (w *workbench) setSVGPreviewMode(b *buffer, mode markdownMode) {
	if b == nil || b.svgPreview == nil || b.svgPreview.mode.Get() == mode {
		return
	}
	b.svgPreview.mode.Set(mode)
	b.viewChanged.Update(func(n uint64) uint64 { return n + 1 })
	w.focusActiveEditor()
}

func (w *workbench) svgLayoutActions(cx *core.Scope, b *buffer) core.Node {
	controls := []struct {
		id   string
		mode markdownMode
		icon glyph
	}{
		{markdownEditorID, markdownEditor, icons.EditorOnly},
		{markdownSplitID, markdownSplit, icons.EditorPreview},
		{markdownPreviewID, markdownPreview, icons.PreviewOnly},
	}
	var buttons []core.Node
	tr := locales.For(cx)
	for _, ctl := range controls {
		a := w.actions.byID(ctl.id)
		button := iconButton(cx, ctl.id, func() string { return a.label(tr) }, ctl.icon, 24, func() {
			w.activateTab(b, false)
			w.runAction(ctl.id)
		})
		button.Selected = func() bool { return b.svgPreview != nil && b.svgPreview.mode.Get() == ctl.mode }
		button.StyleFunc = func() core.Style {
			s := hoverStyle(cx)
			s.AriaSelected = &core.Style{Background: role(cx, "toolbarSelected")()}
			return s
		}
		buttons = append(buttons, button)
	}
	return core.View{Role: core.RoleToolbar, Label: tr.MarkdownLayout(), Style: row, Children: buttons}
}

func (w *workbench) svgPreviewEditor(cx *core.Scope, b *buffer) core.Node {
	sp := b.svgPreview
	source := core.NewHolder(cx, func(cx *core.Scope) core.Node { return w.textBufferEditor(cx, b) })
	preview := core.NewHolder(cx, func(cx *core.Scope) core.Node { return w.svgLivePreviewPane(cx, b) })

	type decodeReq struct {
		version uint64
		path    string
		draft   string
	}
	pending := make(chan decodeReq, 1)
	ctx := cx.Context()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case req := <-pending:
				im, err := viewer.DecodeImage([]byte(req.draft), req.path)
				cx.Post(func() {
					if b.version.Get() != req.version || b.path.Get() != req.path || b.svgPreview != sp {
						return
					}
					if err != nil {
						sp.parseError.Set(locales.For(cx).ImageReadFailed(w.reason(err)))
						return
					}
					sp.parseError.Set("")
					sp.decoded.Set(im)
					prevSize := sp.image.natural.Get()
					nextSize := im.Size()
					sp.image.natural.Set(nextSize)
					if prevSize != nextSize || sp.image.view.Get().Zoom == 0 {
						sp.image.view.Set(imageTransform{})
						sp.image.initialize()
					}
				})
			}
		}
	}()

	var enqueued decodeReq
	cx.Effect(func() {
		version, path := b.version.Get(), b.path.Get()
		if sp.mode.Get() == markdownEditor {
			return
		}
		if enqueued.version == version && enqueued.path == path {
			return
		}
		select {
		case <-pending:
		default:
		}
		enqueued = decodeReq{version: version, path: path, draft: b.text}
		pending <- enqueued
	})

	orientation := core.NewMemo(cx, func() base.Axis {
		if w.markdownPreferences.Get().Axis == base.Vertical {
			return base.Vertical
		}
		return base.Horizontal
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		axis := orientation.Get()
		size := func(i int) func() core.Points {
			return func() core.Points { return w.markdownSizes.Get()[axis][i] }
		}
		return base.ResizablePanelGroup{
			Axis: axis, TestID: "svg-split", HandleLabel: locales.ResizeMarkdown(cx), Style: fill,
			HandleStyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Colors["line"]} },
			OnResize: func(sizes []core.Points) {
				if len(sizes) == 2 {
					next := w.markdownSizes.Get()
					next[axis] = [2]core.Points{sizes[0], sizes[1]}
					w.storeSetting(w.markdownSizes.Set(next))
				}
			},
			Panels: []base.ResizablePanel{
				{Visible: func() bool { return sp.mode.Get() != markdownPreview }, Size: size(0), Children: []core.Node{source.Place()}},
				{Visible: func() bool { return sp.mode.Get() != markdownEditor }, Size: size(1), Children: []core.Node{preview.Place()}},
			},
		}
	})
}

func (w *workbench) svgLivePreviewPane(cx *core.Scope, b *buffer) core.Node {
	sp := b.svgPreview
	state := sp.image
	tr := locales.For(cx)
	var dragStart imageTransform

	toolbar := []core.Node{
		w.viewerButton(cx, b, imageChessboardID, icons.Chessboard),
		w.viewerButton(cx, b, imageZoomOutID, icons.ZoomOut),
		w.viewerButton(cx, b, imageZoomInID, icons.ZoomIn),
		w.viewerButton(cx, b, imageActualSizeID, icons.ActualSize),
		w.viewerButton(cx, b, imageFitID, icons.FitImage),
		core.View{Style: fill},
		core.Text{TestID: "svg-preview-dimensions", ContentFunc: func() string {
			n := state.natural.Get()
			if n.Width <= 0 || n.Height <= 0 {
				return ""
			}
			return fmt.Sprintf("%.0f × %.0f", n.Width, n.Height)
		}, Style: core.Style{FontSize: labelSize, Margin: core.Edges{Right: 4}}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		core.Text{TestID: "svg-preview-zoom", ContentFunc: func() string {
			return fmt.Sprintf("%.0f%%", max(0, state.view.Get().Zoom)*100)
		}, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
	}

	canvas := core.View{
		TestID: "svg-preview-canvas", Role: core.RoleRegion, Label: tr.ImageViewer(),
		Style: fill.Merge(core.Style{Overflow: core.Hidden}),
		OnLayout: func(bounds core.Bounds) {
			if bounds.Size.Width <= 0 || bounds.Size.Height <= 0 {
				return
			}
			before := state.viewport.Get()
			state.viewport.Set(bounds.Size)
			if view := state.view.Get(); view.Zoom > 0 && before.Width > 0 {
				view.X += (bounds.Size.Width - before.Width) / 2
				view.Y += (bounds.Size.Height - before.Height) / 2
				state.view.Set(view)
			}
			state.initialize()
		},
		OnWheel: w.withWheelKeymap(cx, func(event core.WheelEvent) {
			if event.Modifiers.Platform || event.Modifiers.Control {
				state.zoomAt(state.view.Get().Zoom*math.Exp(-float64(event.Delta.Y)*.01), event.Position)
			} else {
				v := state.view.Get()
				v.X -= event.Delta.X
				v.Y -= event.Delta.Y
				state.view.Set(v)
			}
		}),
		OnPan: func(event core.PanEvent) {
			switch event.Phase {
			case core.GestureBegan:
				dragStart = state.view.Get()
			case core.GestureChanged:
				v := dragStart
				v.X += event.Translation.X
				v.Y += event.Translation.Y
				state.view.Set(v)
			}
		},
		Children: []core.Node{
			core.Canvas{
				Style: core.Style{Position: core.Absolute, Left: core.Pt(0), Top: core.Pt(0), Width: core.Pct(100), Height: core.Pct(100)},
				Draw: func(d *core.Drawing, size core.Size) {
					if w.imageChessboard.Get() {
						paintImageChessboard(d, cx.Palette(), state.view.Get(), state.natural.Get(), size)
					}
				},
			},
			core.Dynamic(func(cx *core.Scope) core.Node {
				if im := sp.decoded.Get(); im != nil {
					return im.View("svg-preview-content", filepath.Base(b.path.Get()), func() core.Style {
						v, n := state.view.Get(), state.natural.Get()
						return core.Style{
							Position: core.Absolute,
							Left:     core.Pt(v.X),
							Top:      core.Pt(v.Y),
							Width:    core.Pt(n.Width * core.Points(v.Zoom)),
							Height:   core.Pt(n.Height * core.Points(v.Zoom)),
						}
					}, func(size core.Size) {
						state.natural.Set(size)
						state.initialize()
					}, func(err error) { sp.parseError.Set(tr.ImageReadFailed(w.reason(err))) })
				}
				return nil
			}),
		},
	}

	return core.View{
		TestID: "svg-preview",
		Style:  fill,
		StyleFunc: func() core.Style {
			return core.Style{Background: cx.Palette().Surface}
		},
		Children: []core.Node{
			core.View{
				Role: core.RoleToolbar, Label: tr.ImageViewer(),
				Style:     row.Merge(core.Style{Wrap: core.Wrap, Padding: core.Symmetric(3, 8), Gap: 5, Borders: core.Edges{Bottom: 1}}),
				StyleFunc: func() core.Style { return core.Style{Color: role(cx, "textMuted")(), BorderColor: role(cx, "line")()} },
				Children:  toolbar,
			},
			notice(cx, "svg-preview-error", sp.parseError),
			canvas,
		},
	}
}
