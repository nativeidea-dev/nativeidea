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
				style := icon.Style
				if icon.StyleFunc != nil {
					style = style.Merge(icon.StyleFunc())
				}
				ink := cx.ResolveColor(style.Color)
				if ink == 0 {
					ink = cx.ResolveColor(cx.Palette().Text)
				}
				first := len(d.Ops)
				svg.Draw(d, size, ink)
				tint := cx.ResolveColor(FileIconThemeColor(options().Color(MonochromeOption)))
				tintIconDrawing(d, first, tint, cx.ResolveColor)
			},
		}
	})
}

func tintIconDrawing(d *core.Drawing, first int, tint core.Color, resolve func(core.Color) core.Color) {
	tr, tg, tb, _ := tint.Components()
	recolor := func(color core.Color) core.Color {
		if resolve != nil {
			color = resolve(color)
		}
		r, g, b, a := color.Components()
		luma := 1.4*(0.2126*r+0.7152*g+0.0722*b) + 0.15
		channel := func(c float64) uint32 {
			return uint32(math.Round(min(1, c*luma) * 255))
		}
		rgb := channel(tr)<<16 | channel(tg)<<8 | channel(tb)
		return core.RGBA(rgb, float32(a))
	}
	end := len(d.Ops)
	for i := first; i < end; i++ {
		op := &d.Ops[i]
		switch op.Kind {
		case core.DrawFillColor, core.DrawStrokeColor:
			op.Color = recolor(op.Color)
		case core.DrawFillGradient, core.DrawStrokeGradient:
			if orig := d.OpGradient(op); orig != nil {
				gradient := *orig
				gradient.Stops = slices.Clone(gradient.Stops)
				for j := range gradient.Stops {
					gradient.Stops[j].Color = recolor(gradient.Stops[j].Color)
				}
				kind := op.Kind
				before := len(d.Ops)
				if kind == core.DrawFillGradient {
					d.SetFillGradient(&gradient)
				} else {
					d.SetStrokeGradient(&gradient)
				}
				registered := d.Ops[len(d.Ops)-1]
				d.Ops = d.Ops[:before]
				d.Ops[i] = registered
			}
		}
	}
}
