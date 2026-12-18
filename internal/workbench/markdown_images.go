package workbench

import (
	"encoding/base64"
	"math"
	"mime"
	"github.com/nativeidea-dev/nativeidea/internal/viewer"
	"net/url"
	"strings"

	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func imagePathForMIME(kind string) string {
	kind, _, _ = mime.ParseMediaType(kind)
	switch kind {
	case "image/png":
		return "image.png"
	case "image/jpeg":
		return "image.jpg"
	case "image/gif":
		return "image.gif"
	case "image/webp":
		return "image.webp"
	case "image/svg+xml":
		return "image.svg"
	case "image/x-icon", "image/vnd.microsoft.icon":
		return "image.ico"
	case "image/bmp", "image/x-ms-bmp":
		return "image.bmp"
	case "image/avif":
		return "image.avif"
	case "image/tiff":
		return "image.tiff"
	}
	return ""
}

func embeddedMarkdownImage(source string) (*viewer.Image, error) {
	header, encoded, ok := strings.Cut(strings.TrimPrefix(source, "data:"), ",")
	if !ok || len(encoded) > workspace.MaxImageSize*4 {
		return nil, workspace.ErrFileSize
	}
	header, encoded64 := strings.CutSuffix(header, ";base64")
	path := imagePathForMIME(header)
	if path == "" {
		return nil, workspace.ErrRegular
	}
	var data []byte
	var err error
	if encoded64 {
		data, err = base64.StdEncoding.DecodeString(encoded)
	} else {
		var unescaped string
		unescaped, err = url.PathUnescape(encoded)
		data = []byte(unescaped)
	}
	if err != nil {
		return nil, err
	}
	if len(data) > workspace.MaxImageSize {
		return nil, workspace.ErrFileSize
	}
	return viewer.DecodeImage(data, path)
}

func markdownWheelDelta(os core.OS, event core.WheelEvent) core.Points {
	if os == core.OSMacOS {
		// NSGo 0.4.0's macOS view wheel handler reports AppKit's
		// delta, which is opposite to the content's scroll offset.
		return -event.Delta.Y
	}
	return event.Delta.Y
}

func markdownAssetZoom(delta core.Points) float64 {
	return min(1.5, max(2.0/3, math.Exp(-float64(delta)*.004)))
}

func (w *workbench) markdownImageViewport(cx *core.Scope, m *markdownState, image textview.Image, im *viewer.Image, failed func(error)) core.Node {
	original := imageTransform{Zoom: 1}
	view := core.NewSignal(cx, original)
	viewport := core.NewSignal(cx, core.Size{})
	natural := core.NewSignal(cx, im.Size())
	var dragStart imageTransform
	return core.View{TestID: "markdown-image.viewport",
		StyleFunc: func() core.Style {
			size := natural.Get()
			style := core.Style{MaxWidth: core.Pct(100), AlignSelf: core.AlignStart, Overflow: core.Hidden,
				Width: image.Width, Height: image.Height, AspectRatio: float32(size.Width / size.Height)}
			if image.Width.IsAuto() && image.Height.IsAuto() {
				style.Width = core.Pt(size.Width * w.markdownPreviewScale(m))
			}
			if view.Get().Zoom > 1 {
				style.Cursor = core.CursorGrab
			}
			return style
		},
		OnLayout: func(bounds core.Bounds) { viewport.Set(bounds.Size) },
		OnWheel: w.withWheelKeymap(cx, func(e core.WheelEvent) {
			dy := markdownWheelDelta(cx.Env().OS(), e)
			if dy == 0 {
				return
			}
			if e.Modifiers.Platform || e.Modifiers.Control {
				current := view.Get()
				view.Set(current.zoomAt(current.Zoom*markdownAssetZoom(dy), e.Position))
			} else if limit, ok := m.previewScrollLimit(); ok {
				next := min(max(0, m.offset.Y+dy), limit)
				if next != m.offset.Y {
					m.scroll.ScrollTo(core.Point{Y: next}, false)
				}
			}
		}),
		OnPan: func(e core.PanEvent) {
			switch e.Phase {
			case core.GestureBegan:
				dragStart = view.Get()
			case core.GestureChanged:
				if dragStart.Zoom > 1 {
					next := dragStart
					next.X += e.Translation.X
					next.Y += e.Translation.Y
					view.Set(next)
				}
			}
		},
		OnPress: func(e core.PressEvent) {
			if e.Clicks == 2 {
				view.Set(original)
			}
		},
		Children: []core.Node{im.View("markdown-image", image.Alt, func() core.Style {
			transform, box := view.Get(), viewport.Get()
			return core.Style{Position: core.Absolute, Left: core.Pt(transform.X), Top: core.Pt(transform.Y),
				Width: core.Pt(box.Width * core.Points(transform.Zoom)), Height: core.Pt(box.Height * core.Points(transform.Zoom))}
		}, natural.Set, failed)},
	}
}
