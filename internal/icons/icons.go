// Package icons renders the built-in NativeIDEA icon assets through NSGo.
package icons

import (
	"bytes"
	"embed"
	"regexp"
	"strings"
	"sync"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

type Name string

//go:embed assets
var assets embed.FS

type variant struct {
	name        Name
	dark, large bool
}

var (
	parsed       sync.Map
	colorPattern = regexp.MustCompile(`(?i)#[0-9a-f]{3,8}\b`)
)

// TrimCache drops cached parsed SVGs so they can be rebuilt lazily on demand.
func TrimCache() {
	parsed.Clear()
}

func View(name Name, size core.Points, tint func() core.Color) core.Node {
	return ViewOf(func() Name { return name }, size, tint)
}

func ViewOf(name func() Name, size core.Points, tint func() core.Color) core.Node {
	return core.Func(func(cx *core.Scope) core.Node {
		return ThemeIcon(cx, core.Icon{SVGFunc: func() *core.SVG { return ThemedSVG(cx, name(), size) },
			Style: core.Style{Width: core.Pt(size), Height: core.Pt(size)},
			StyleFunc: func() core.Style {
				if tint == nil {
					return core.Style{}
				}
				return core.Style{Color: tint()}
			},
		})
	})
}

func (name Name) SVG(dark bool, size core.Points) *core.SVG {
	switch name {
	case Application:
		return lucide.CodeXml()
	case Save:
		return lucide.Save()
	case Moon:
		return lucide.Moon()
	case Sun:
		return lucide.Sun()
	case ToolDatabase:
		return lucide.Database()
	case "":
		return nil
	}
	key := variant{name, dark, size >= 18}
	if loaded, ok := parsed.Load(key); ok {
		return loaded.(*core.SVG)
	}
	glyph := core.MustParseSVG(svgSource(key))
	loaded, _ := parsed.LoadOrStore(key, glyph)
	return loaded.(*core.SVG)
}

func svgSource(key variant) []byte {
	base := "assets/" + string(key.name)
	light, _ := assets.ReadFile(base + ".svg")
	if key.large {
		if large, err := assets.ReadFile(base + "@20x20.svg"); err == nil {
			base += "@20x20"
			light = large
		}
	}
	dark, _ := assets.ReadFile(base + "_dark.svg")
	if !strings.HasPrefix(string(key.name), "expui/breakpoints/") &&
		monochrome(light, "#6c707e") && (len(dark) == 0 || monochrome(dark, "#ced0d6")) {
		return colorPattern.ReplaceAll(light, []byte("currentColor"))
	}
	if key.dark && len(dark) > 0 {
		return dark
	}
	return light
}

func monochrome(data []byte, gray string) bool {
	colors := colorPattern.FindAll(data, -1)
	for _, value := range colors {
		if !bytes.EqualFold(value, []byte(gray)) {
			return false
		}
	}
	return len(colors) > 0
}
