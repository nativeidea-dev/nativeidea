package workbench

import (
	"fmt"
	"math"
	"github.com/nativeidea-dev/nativeidea/internal/viewer"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nativeidea-dev/nativeidea/internal/icons"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	imageZoomInID      = "image.zoomIn"
	imageZoomOutID     = "image.zoomOut"
	imageActualSizeID  = "image.actualSize"
	imageFitID         = "image.fitToWindow"
	imageChessboardID  = "image.toggleChessboard"
	viewerOpenAsTextID = "viewer.openAsText"
)

type imageTransform struct {
	Zoom float64
	X, Y core.Points
}

func (v imageTransform) zoomAt(z float64, point core.Point) imageTransform {
	z = clampImageZoom(z)
	scale := core.Points(z / v.Zoom)
	return imageTransform{Zoom: z,
		X: point.X - (point.X-v.X)*scale, Y: point.Y - (point.Y-v.Y)*scale}
}

type imageViewerState struct {
	natural, viewport *core.Signal[core.Size]
	view              *core.Signal[imageTransform]
}

func newImageViewerState(cx *core.Scope) *imageViewerState {
	return &imageViewerState{
		natural: core.NewSignal(cx, core.Size{}), viewport: core.NewSignal(cx, core.Size{}),
		view: core.NewSignal(cx, imageTransform{}),
	}
}

func clampImageZoom(z float64) float64 { return min(64, max(1.0/32, z)) }

func fitImageZoom(natural, viewport core.Size) float64 {
	if natural.Width <= 0 || natural.Height <= 0 || viewport.Width <= 32 || viewport.Height <= 32 {
		return 1
	}
	return clampImageZoom(min(float64(viewport.Width-32)/float64(natural.Width),
		float64(viewport.Height-32)/float64(natural.Height)))
}

func (s *imageViewerState) center(zoom float64) {
	natural, viewport := s.natural.Get(), s.viewport.Get()
	s.view.Set(imageTransform{
		Zoom: zoom, X: (viewport.Width - natural.Width*core.Points(zoom)) / 2,
		Y: (viewport.Height - natural.Height*core.Points(zoom)) / 2,
	})
}

func (s *imageViewerState) initialize() {
	if n, v := s.natural.Get(), s.viewport.Get(); s.view.Get().Zoom == 0 &&
		n.Width > 0 && n.Height > 0 && v.Width > 0 && v.Height > 0 {
		s.center(min(1, fitImageZoom(n, v)))
	}
}

func (s *imageViewerState) zoomAt(z float64, point core.Point) {
	v := s.view.Get()
	if v.Zoom == 0 {
		return
	}
	s.view.Set(v.zoomAt(z, point))
}

func (s *imageViewerState) zoomStep(direction int) {
	old := s.view.Get().Zoom
	z := old * math.Pow(1.25, float64(direction))
	if old < 1 && z > 1 || old > 1 && z < 1 {
		z = 1
	}
	viewport := s.viewport.Get()
	s.zoomAt(z, core.Point{X: viewport.Width / 2, Y: viewport.Height / 2})
}

func activeImageState(b *buffer) *imageViewerState {
	if b == nil {
		return nil
	}
	if b.image != nil {
		return b.image
	}
	if b.svgPreview != nil {
		return b.svgPreview.image
	}
	return nil
}

func (w *workbench) viewerActions() actionCatalog {
	imageRequired := func(tr locales.Messages) string {
		if b := w.active.Get(); b != nil {
			b.reload.Get()
			if activeImageState(b) != nil {
				return ""
			}
		}
		return tr.RequiresImage()
	}
	imageAction := func(id string, label func(locales.Messages) string, run func(*imageViewerState)) workbenchAction {
		return workbenchAction{id: id, label: label, menu: locales.Messages.ViewMenu, reason: func(tr locales.Messages) string {
			if reason := imageRequired(tr); reason != "" {
				return reason
			}
			if size := activeImageState(w.active.Get()).natural.Get(); size.Width <= 0 || size.Height <= 0 {
				return tr.ImageLoading()
			}
			return ""
		},
			run: func() {
				b := w.active.Get()
				if state := activeImageState(b); state != nil {
					run(state)
				}
				b.viewChanged.Update(func(n uint64) uint64 { return n + 1 })
				w.focusActiveEditor()
			}}
	}
	return actionCatalog{
		imageAction(imageZoomInID, locales.Messages.ViewerZoomIn, func(s *imageViewerState) { s.zoomStep(1) }),
		imageAction(imageZoomOutID, locales.Messages.ViewerZoomOut, func(s *imageViewerState) { s.zoomStep(-1) }),
		imageAction(imageActualSizeID, locales.Messages.ImageActualSize, func(s *imageViewerState) { s.center(1) }),
		imageAction(imageFitID, locales.Messages.ImageFit, func(s *imageViewerState) { s.center(fitImageZoom(s.natural.Get(), s.viewport.Get())) }),
		{id: imageChessboardID, label: locales.Messages.ImageChessboard, menu: locales.Messages.ViewMenu, reason: imageRequired,
			checked: w.imageChessboard.Get, run: func() { w.storeSetting(w.imageChessboard.Set(!w.imageChessboard.Get())); w.focusActiveEditor() }},
		{id: viewerOpenAsTextID, label: locales.Messages.OpenAsText, menu: locales.Messages.ViewMenu,
			reason: func(tr locales.Messages) string {
				if b := w.active.Get(); b != nil {
					b.reload.Get()
					if canOpenAsText(b.disk) {
						return ""
					}
				}
				return tr.RequiresTextViewer()
			}, run: w.openViewerAsText},
	}
}

func canOpenAsText(doc *workspace.Document) bool {
	return doc != nil && (doc.Kind == workspace.HexFile && !doc.Binary ||
		doc.Kind == workspace.ImageFile && strings.EqualFold(filepath.Ext(doc.Path), ".svg"))
}

func (w *workbench) openViewerAsText() {
	b := w.active.Get()
	if b == nil || !canOpenAsText(b.disk) || b.saving.Get() {
		return
	}
	tree, disk, version := w.project.Get(), b.disk, b.version.Get()
	b.message.Set("")
	go func() {
		next, err := disk.Folder().OpenEditorDocument(disk.Path, true)
		w.cx.Post(func() {
			if w.project.Get() != tree || w.active.Get() != b || b.disk != disk || b.version.Get() != version || w.closing.Get() {
				return
			}
			if err != nil {
				b.message.Set(locales.OpenFileFailed(w.cx, disk.Path, w.reason(err)))
				return
			}
			w.useDiskVersion(b.document, w.allTabs(), next, false)
			w.focusActiveEditor()
		})
	}()
}

func viewerSize(tr locales.Messages, size int64) string {
	if size < 1024 {
		return tr.HttpResponseBytes(fmt.Sprint(size))
	}
	units := []string{"KB", "MB", "GB", "TB"}
	n, unit := float64(size)/1024, 0
	for n >= 1024 && unit < len(units)-1 {
		n /= 1024
		unit++
	}
	if n >= 100 {
		return fmt.Sprintf("%.0f %s", n, units[unit])
	}
	return fmt.Sprintf("%.1f %s", n, units[unit])
}

func (w *workbench) viewerButton(cx *core.Scope, b *buffer, id string, icon glyph) base.Button {
	tr, action := locales.For(cx), w.actions.byID(id)
	button := iconButton(cx, id, func() string { return action.label(tr) }, icon, 24, func() {
		w.activateTab(b, false)
		w.runAction(id)
	})
	button.NoFocus = true
	button.Disabled = func() bool {
		if w.closing.Get() || w.openDialog.Get() != "" {
			return true
		}
		switch id {
		case imageZoomInID, imageZoomOutID, imageActualSizeID, imageFitID:
			state := activeImageState(b)
			if state == nil {
				return true
			}
			size := state.natural.Get()
			return size.Width <= 0 || size.Height <= 0
		}
		return false
	}
	if action.checked != nil {
		button.Selected = action.checked
	}
	return button
}

func (w *workbench) viewerTextButton(cx *core.Scope, b *buffer) core.Node {
	tr := locales.For(cx)
	return base.Button{TestID: viewerOpenAsTextID, Label: tr.OpenAsText(), OnPress: func(core.PressEvent) {
		w.activateTab(b, false)
		w.runAction(viewerOpenAsTextID)
	}, Style: row.Merge(core.Style{Padding: core.Symmetric(3, 8), CornerRadius: 4, BorderWidth: 1}),
		StyleFunc: func() core.Style { return hoverStyle(cx).Merge(core.Style{BorderColor: cx.Palette().Border}) },
		Children:  []core.Node{core.Text{Content: tr.OpenAsText(), Style: core.Style{FontSize: labelSize}}}}
}

func (w *workbench) imageViewer(cx *core.Scope, b *buffer) core.Node {
	state, disk, tr := b.image, b.disk, locales.For(cx)
	data := core.NewSignal(cx, (*viewer.Image)(nil))
	message := core.NewSignal(cx, "")
	go func() {
		im, err := viewer.ReadImage(disk)
		cx.Post(func() {
			if b.disk != disk {
				return
			}
			if err != nil {
				message.Set(tr.ImageReadFailed(w.reason(err)))
				return
			}
			im.Prepare(cx, func(im *viewer.Image, err error) {
				if b.disk != disk {
					return
				}
				if err != nil {
					message.Set(tr.ImageReadFailed(w.reason(err)))
					return
				}
				data.Set(im)
				state.natural.Set(im.Size())
				state.initialize()
			})
		})
	}()
	var dragStart imageTransform
	changed := func() { b.viewChanged.Update(func(n uint64) uint64 { return n + 1 }) }
	cx.Effect(func() {
		state.view.Get()
		changed()
	})
	toolbar := []core.Node{
		w.viewerButton(cx, b, imageChessboardID, icons.Chessboard),
		w.viewerButton(cx, b, "document.reload", icons.Refresh),
		w.viewerButton(cx, b, imageZoomOutID, icons.ZoomOut),
		w.viewerButton(cx, b, imageZoomInID, icons.ZoomIn),
		w.viewerButton(cx, b, imageActualSizeID, icons.ActualSize),
		w.viewerButton(cx, b, imageFitID, icons.FitImage),
	}
	if canOpenAsText(disk) {
		toolbar = append(toolbar, w.viewerTextButton(cx, b))
	}
	toolbar = append(toolbar, core.View{Style: fill},
		core.Text{TestID: "image-dimensions", ContentFunc: func() string {
			n := state.natural.Get()
			if n.Width <= 0 || n.Height <= 0 {
				return ""
			}
			return fmt.Sprintf("%.0f × %.0f", n.Width, n.Height)
		}}, core.Text{TestID: "image-size", Content: viewerSize(tr, disk.Size())},
		core.Text{TestID: "image-zoom", ContentFunc: func() string {
			return fmt.Sprintf("%.0f%%", max(0, state.view.Get().Zoom)*100)
		}})
	canvas := core.View{Ref: &b.viewerRef, TestID: "image-canvas", Role: core.RoleRegion, Label: tr.ImageViewer(),
		Focusable: func() bool { return true }, Style: fill.Merge(core.Style{Overflow: core.Hidden}),
		OnMouseDown: w.withMouseKeymap(func(core.MouseButtonEvent) { b.viewerRef.Focus() }),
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
			core.Canvas{Style: core.Style{Position: core.Absolute, Left: core.Pt(0), Top: core.Pt(0), Width: core.Pct(100), Height: core.Pct(100)},
				Draw: func(d *core.Drawing, size core.Size) {
					if w.imageChessboard.Get() {
						paintImageChessboard(d, cx.Palette(), state.view.Get(), state.natural.Get(), size)
					}
				}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				if im := data.Get(); im != nil {
					return im.View("image-content", filepath.Base(disk.Path), func() core.Style {
						v, n := state.view.Get(), state.natural.Get()
						return core.Style{Position: core.Absolute, Left: core.Pt(v.X), Top: core.Pt(v.Y),
							Width: core.Pt(n.Width * core.Points(v.Zoom)), Height: core.Pt(n.Height * core.Points(v.Zoom))}
					}, func(size core.Size) {
						state.natural.Set(size)
						state.initialize()
					}, func(err error) { message.Set(tr.ImageReadFailed(w.reason(err))) })
				}
				return nil
			}),
		},
	}
	return core.View{TestID: "image-viewer", Style: fill, Children: []core.Node{
		core.View{Role: core.RoleToolbar, Label: tr.ImageViewer(), Style: row.Merge(core.Style{Wrap: core.Wrap, Padding: core.Symmetric(3, 8), Gap: 5}),
			StyleFunc: ui.Colored(role(cx, "textMuted")), Children: toolbar},
		notice(cx, "image-error", message),
		canvas,
	}}
}

func paintImageChessboard(d *core.Drawing, p core.Palette, view imageTransform, natural, viewport core.Size) {
	const cell = 8
	left, top := max(0, view.X), max(0, view.Y)
	right := min(viewport.Width, view.X+natural.Width*core.Points(view.Zoom))
	bottom := min(viewport.Height, view.Y+natural.Height*core.Points(view.Zoom))
	if left >= right || top >= bottom {
		return
	}
	colors := [2]core.Color{p.Surface, p.Colors["inactiveRow"]}
	d.SetFillColor(colors[0]).FillRect(float32(left), float32(top), float32(right-left), float32(bottom-top))
	d.SetFillColor(colors[1])
	x0, y0 := int(math.Floor(float64(left-view.X)/cell)), int(math.Floor(float64(top-view.Y)/cell))
	for y := y0; ; y++ {
		yy := view.Y + core.Points(y*cell)
		if yy >= bottom {
			break
		}
		for x := x0; ; x++ {
			xx := view.X + core.Points(x*cell)
			if xx >= right {
				break
			}
			if (x+y)&1 == 1 {
				a, b := max(left, xx), max(top, yy)
				d.FillRect(float32(a), float32(b), float32(min(xx+cell, right)-a), float32(min(yy+cell, bottom)-b))
			}
		}
	}
}
