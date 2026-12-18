package icons

import (
	"math"
	"slices"

	"github.com/nsgo-dev/nsgo/core"
)

type fileIconThemeSource func() (*ResolvedFileIconTheme, FileIconThemeOptions)

var fileIconThemeContext = core.NewKey[fileIconThemeSource]("file icon theme", nil)

func ProvideFileIconTheme(cx *core.Scope, source func() (*ResolvedFileIconTheme, FileIconThemeOptions)) {
	fileIconThemeContext.Provide(cx, source)
}

// ThemedSVG resolves overrides for the release names associated with a glyph.
func ThemedSVG(cx *core.Scope, name Name, size core.Points) *core.SVG {
	dark := cx.Dark()
	if source := fileIconThemeContext.Use(cx); source != nil {
		theme, options := source()
		for _, key := range overrideNames[name] {
			if svg := theme.override(key, dark, options); svg != nil {
				return svg
			}
		}
	}
	return name.SVG(dark, size)
}

// ThemeIcon adapts a native icon's appearance to the selected file icon theme.
func ThemeIcon(cx *core.Scope, icon core.Icon) core.Node {
	source := fileIconThemeContext.Use(cx)
	if source == nil {
		return icon
	}
	options := func() FileIconThemeOptions {
		_, options := source()
		return options
	}
	style := icon.StyleFunc
	icon.StyleFunc = func() core.Style {
		result := core.Style{}
		if style != nil {
			result = style()
		}
		current := options()
		if opacity, ok := current.Number(OpacityOption); ok {
			result.Opacity = core.Alpha(float32(opacity) / 100)
		}
		if saturation, ok := current.Number(SaturationOption); ok && saturation != 0 {
			result.Filters = []core.Filter{core.Saturate(1 - float32(saturation)/20)}
		}
		return result
	}
	mono := core.NewMemo(cx, func() bool { return options().Color(MonochromeOption) != "" })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if !mono.Get() {
			return icon
		}
		return core.Canvas{TestID: icon.TestID, Style: icon.Style, StyleFunc: icon.StyleFunc,
			Label: icon.Label, LabelFunc: icon.LabelFunc, OnPress: icon.OnPress, OnLayout: icon.OnLayout, Ref: icon.Ref,
			Draw: func(d *core.Drawing, size core.Size) {
				svg := icon.SVG
				if icon.SVGFunc != nil {
					svg = icon.SVGFunc()
				}
				ink := icon.Style.Merge(icon.StyleFunc()).Color
				if ink == 0 {
					ink = cx.Palette().Text
				}
				first := len(d.Ops)
				svg.Draw(d, size, ink)
				tint := FileIconThemeColor(options().Color(MonochromeOption))
				tintIconDrawing(d.Ops[first:], tint)
			},
		}
	})
}

func tintIconDrawing(ops []core.DrawOp, tint core.Color) {
	tr, tg, tb, _ := tint.Components()
	recolor := func(color core.Color) core.Color {
		r, g, b, a := color.Components()
		luma := 1.4*(0.2126*r+0.7152*g+0.0722*b) + 0.15
		channel := func(c float64) uint32 {
			return uint32(math.Round(min(1, c*luma) * 255))
		}
		rgb := channel(tr)<<16 | channel(tg)<<8 | channel(tb)
		return core.RGBA(rgb, float32(a))
	}
	for i := range ops {
		op := &ops[i]
		switch op.Kind {
		case core.DrawFillColor, core.DrawStrokeColor:
			op.Color = recolor(op.Color)
		case core.DrawFillGradient, core.DrawStrokeGradient:
			if op.Gradient != nil {
				gradient := *op.Gradient
				gradient.Stops = slices.Clone(gradient.Stops)
				for i := range gradient.Stops {
					gradient.Stops[i].Color = recolor(gradient.Stops[i].Color)
				}
				op.Gradient = &gradient
			}
		}
	}
}
