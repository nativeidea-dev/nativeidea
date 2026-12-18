package viewer

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"log"
	"math"
	"strings"

	"github.com/firede/limu"
	"github.com/firede/limu/layout"
	"github.com/firede/limu/scene"
	"github.com/firede/limu/style"
	"github.com/firede/limu/svg"
	"github.com/firede/limu/text"
	"github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/fontscan"
	"github.com/go-text/typesetting/shaping"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/srwiley/oksvg"
	"github.com/srwiley/rasterx"
	"golang.org/x/image/math/fixed"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/resources"
)

func DiagramTheme(p core.Palette) style.Look {
	ink := func(c core.Color) style.Color {
		return style.Color{R: uint8(c >> 24), G: uint8(c >> 16), B: uint8(c >> 8), A: uint8(c)}
	}
	theme := style.Default()
	theme.Bg, theme.Fg = ink(p.Surface), ink(p.Text)
	theme.Muted, theme.Line = ink(p.TextMuted), ink(p.TextMuted)
	theme.Surface, theme.SurfaceAlt = ink(p.Colors["raised"]), ink(p.Background)
	theme.Border, theme.Accent = ink(p.Border), ink(p.Accent)
	return style.Look{Theme: theme}
}

// PNG uses the same Go diagram layout and vector shapes as the SVG export.
// Shape the labels into glyph outlines so the rasterizer can draw them too.
func ExportDiagram(source string, look style.Look, raster bool) ([]byte, error) {
	options := svg.Options{Look: look, Literal: true, FontFamily: resources.InterfaceFont, MonoFamily: resources.CodeFont,
		ImageSchemes: []string{}}
	layoutOptions := layout.Options{ImageSchemes: []string{}}
	if !raster {
		drawing, err := limu.Layout(source, &layoutOptions)
		if err != nil {
			return nil, err
		}
		return []byte(svg.Render(drawing, &options)), nil
	}
	labels, err := newDiagramLabels()
	if err != nil {
		return nil, err
	}
	layoutOptions.Measurer = labels
	drawing, err := limu.Layout(source, &layoutOptions)
	if err != nil {
		return nil, err
	}
	width, height := math.Ceil(drawing.Width*2), math.Ceil(drawing.Height*2)
	if !(width >= 1 && height >= 1 && width <= 8192 && height <= 8192 && width*height <= 24_000_000) {
		return nil, workspace.ErrFileSize
	}
	options.Draw = func(w *svg.Writer, item *scene.Item, paint style.Style, _ func()) {
		w.Raw(`<g opacity="`)
		w.Num(paint.Opacity.Or(1))
		w.Raw(`">`)
		w.Parts(item, paint)
		w.Ends(item, paint)
		labels.draw(w, item, paint)
		w.Raw("</g>")
	}
	vector, err := oksvg.ReadIconStream(strings.NewReader(svg.Render(drawing, &options)))
	if err != nil {
		return nil, err
	}
	output := image.NewRGBA(image.Rect(0, 0, int(width), int(height)))
	bg := look.Theme.Bg
	draw.Draw(output, output.Bounds(), image.NewUniform(color.NRGBA{R: bg.R, G: bg.G, B: bg.B, A: 255}), image.Point{}, draw.Src)
	vector.SetTarget(0, 0, width, height)
	painter := rasterx.NewScannerGV(output.Bounds().Dx(), output.Bounds().Dy(), output, output.Bounds())
	vector.Draw(rasterx.NewDasher(output.Bounds().Dx(), output.Bounds().Dy(), painter), 1)
	var data bytes.Buffer
	if err := png.Encode(&data, output); err != nil {
		return nil, err
	}
	return data.Bytes(), nil
}

type diagramLabels struct {
	faces    [4]*font.Face
	fallback *fontscan.FontMap
	face     *font.Face
	segments shaping.Segmenter
	shaper   shaping.HarfbuzzShaper
}

func newDiagramLabels() (*diagramLabels, error) {
	labels := &diagramLabels{}
	for i, name := range []string{"fonts/Inter.ttf", "fonts/JetBrainsMono.ttf"} {
		data, err := resources.Fonts.ReadFile(name)
		if err != nil {
			return nil, err
		}
		regular, err := font.ParseTTF(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		bold := font.NewFace(regular.Font)
		bold.SetVariations([]font.Variation{{Tag: opentype.MustNewTag("wght"), Value: 700}})
		labels.faces[i*2], labels.faces[i*2+1] = regular, bold
	}
	return labels, nil
}

func (l *diagramLabels) ResolveFace(r rune) *font.Face {
	if _, ok := l.face.NominalGlyph(r); ok {
		return l.face
	}
	if l.fallback == nil {
		l.fallback = fontscan.NewFontMap(log.New(io.Discard, "", 0))
		_ = l.fallback.UseSystemFonts("")
	}
	if fallback := l.fallback.ResolveFace(r); fallback != nil {
		return fallback
	}
	return l.face
}

func (l *diagramLabels) shape(s string, size float64, face text.Face, drawGlyph func(font.GlyphOutline, float64, float64, float64)) float64 {
	index := 0
	if face&text.Mono != 0 {
		index += 2
	}
	if face&text.Bold != 0 {
		index++
	}
	l.face = l.faces[index]
	input := shaping.Input{Text: []rune(s), Size: fixed.Int26_6(math.Round(size * 64))}
	input.RunEnd = len(input.Text)
	var x float64
	for _, segment := range l.segments.Split(input, l) {
		run := l.shaper.Shape(segment)
		if drawGlyph == nil {
			x += float64(run.Advance) / 64
			continue
		}
		scale := size / float64(run.Face.Upem())
		for _, glyph := range run.Glyphs {
			if outline, ok := run.Face.GlyphDataOutline(glyph.GlyphID); ok {
				drawGlyph(outline, x+float64(glyph.XOffset)/64, -float64(glyph.YOffset)/64, scale)
			}
			x += float64(glyph.Advance) / 64
		}
	}
	return x
}

func (l *diagramLabels) Width(s string, size float64, face text.Face) float64 {
	return l.shape(s, size, face, nil)
}

func (l *diagramLabels) draw(w *svg.Writer, item *scene.Item, paint style.Style) {
	label := item.Label
	if label == nil || label.Empty() {
		return
	}
	if item.Rotate != 0 {
		w.Raw(`<g transform="rotate(`)
		w.Num(item.Rotate)
		w.Raw(" ")
		w.Num(item.At.X)
		w.Raw(" ")
		w.Num(item.At.Y)
		w.Raw(`)">`)
	}
	y := item.At.Y - label.Height/2 + label.LineHeight/2 + label.Size*.35
	for i, line := range label.Lines {
		x := item.At.X
		switch item.Align {
		case scene.End:
			x -= label.Widths[i]
		case scene.Start:
		default:
			x -= label.Widths[i] / 2
		}
		var path, underlines scene.Path
		for _, span := range line {
			size, baseline := label.Size, y
			switch {
			case span.Face&text.Sup != 0:
				size, baseline = size/1.2, baseline-size/3
			case span.Face&text.Sub != 0:
				size, baseline = size/1.2, baseline+size/5
			}
			if span.Text != "" {
				shear := 0.0
				if span.Face&text.Italic != 0 {
					shear = .20
				}
				l.shape(span.Text, size, span.Face, func(outline font.GlyphOutline, gx, gy, scale float64) {
					for j, segment := range outline.Segments {
						if segment.Op == opentype.SegmentOpMoveTo && j > 0 {
							path.Close()
						}
						path.Ops = append(path.Ops, scene.Op(segment.Op))
						for _, pt := range segment.ArgsSlice() {
							path.Args = append(path.Args, x+gx+(float64(pt.X)+float64(pt.Y)*shear)*scale,
								baseline+gy-float64(pt.Y)*scale)
						}
					}
					if len(outline.Segments) != 0 {
						path.Close()
					}
				})
				if span.Face&text.Underline != 0 {
					underlines.RoundRect(scene.Rect{X: x, Y: baseline + size/10, W: span.Width, H: max(1, size/15)}, 0)
				}
			}
			x += span.Width
		}
		if len(path.Ops) > 0 {
			w.Raw(`<path d="`)
			w.Path(&path)
			w.Raw(`"`)
			w.PaintAttr("fill", paint.Text)
			if paint.Halo.Visible() {
				w.PaintAttr("stroke", paint.Halo)
				w.Raw(` stroke-linejoin="round" stroke-width="`)
				w.Num(paint.HaloWidth.Or(0))
				w.Raw(`" paint-order="stroke"`)
			}
			w.Raw("/>")
		}
		if len(underlines.Ops) > 0 {
			w.Raw(`<path d="`)
			w.Path(&underlines)
			w.Raw(`"`)
			w.PaintAttr("fill", paint.Text)
			w.Raw("/>")
		}
		y += label.LineHeight
	}
	if item.Rotate != 0 {
		w.Raw("</g>")
	}
}
