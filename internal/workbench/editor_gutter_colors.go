package workbench

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"golang.org/x/image/colornames"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type sourceColor struct {
	start, end int
	line       int
	ink        core.Color
}

func (w *workbench) watchColorGutterIcons(cx *core.Scope, b *buffer) func() []editorGutterIcon {
	switch b.fileType {
	case "css", "scss", "sass", "less", "html", "vue", "svelte", "astro",
		"javascript", "javascriptreact", "typescript", "typescriptreact":
	default:
		return func() []editorGutterIcon { return nil }
	}
	marks := core.NewSignalFunc(cx, []editorGutterIcon(nil), nil)
	tr := locales.For(cx)
	cx.Effect(func() {
		marks.Set(nil)
		if !w.gutterIconPreferences.Get().shows(gutterColors) {
			return
		}
		version, source, language := b.version.Get(), b.text, b.fileType
		var cssVars map[string]workspace.CSSCustomProperty
		if tree := w.bufferProjectTree(b); tree != nil && tree.cssVars != nil {
			cssVars = tree.cssVars.Get()
		}
		ctx := cx.Context()
		cx.AfterFunc(180*time.Millisecond, func() {
			go func() {
				var colors []sourceColor
				switch language {
				case "css", "scss", "sass", "less":
					colors = stylesheetColors(language, source)
				}
				// Merge project-wide CSS var(--...) colors, Tailwind utility class swatches, and styled-components colors.
				webColors := workspace.FindWebColorOccurrences(language, source, cssVars)
				for _, wc := range webColors {
					rgb := uint32(wc.Color.R)<<16 | uint32(wc.Color.G)<<8 | uint32(wc.Color.B)
					colors = append(colors, sourceColor{
						start: wc.Start,
						end:   wc.End,
						line:  wc.Line,
						ink:   core.RGBA(rgb, wc.Color.Alpha),
					})
				}
				cx.Post(func() {
					if ctx.Err() != nil || b.version.Get() != version {
						return
					}
					options := make([]editorGutterIcon, 0, len(colors))
					for _, color := range colors {
						color := color
						options = append(options, editorGutterIcon{line: color.line, group: gutterColors, color: color.ink,
							label: tr.SettingsGutterColorPreview() + " " + source[color.start:color.end], run: func() {
								w.activateTab(b, true)
								b.ref.SetSelections([]editor.Selection{
									{Anchor: b.ref.OffsetToPosition(workspace.UTF16Len(source[:color.start])),
										Head: b.ref.OffsetToPosition(workspace.UTF16Len(source[:color.end]))},
								})
							}})
					}
					marks.Set(options)
				})
			}()
		})
	})
	return marks.Get
}

func stylesheetColors(language, source string) []sourceColor {
	lexer := lexers.Get(language)
	if lexer == nil {
		return nil
	}
	next, err := lexer.Tokenise(nil, source)
	if err != nil {
		return nil
	}
	var marks []sourceColor
	offset, line, consumed := 0, 0, 0
	for t := next(); t != chroma.EOF; t = next() {
		start, number := offset, line
		offset += len(t.Value)
		line += strings.Count(t.Value, "\n")
		if offset > len(source) {
			break
		}
		if start < consumed {
			continue
		}
		value, end := t.Value, offset
		var ink core.Color
		var ok bool
		switch t.Type {
		case chroma.LiteralNumberHex:
			for end < len(source) && strings.ContainsRune("0123456789abcdefABCDEF", rune(source[end])) {
				end++
			}
			ink, ok = cssHexColor(source[start+1 : end])
			if end < len(source) && (source[end] >= 'a' && source[end] <= 'z' || source[end] >= 'A' && source[end] <= 'Z' || source[end] == '-' || source[end] == '_') {
				ok = false
			}
		case chroma.KeywordConstant, chroma.NameBuiltin:
			name := strings.ToLower(value)
			if c, named := colornames.Map[name]; named {
				ink, ok = core.RGB(uint32(c.R)<<16|uint32(c.G)<<8|uint32(c.B)), true
			} else if name == "rebeccapurple" {
				ink, ok = core.RGB(0x663399), true
			} else if name == "transparent" {
				ink, ok = core.Transparent, true
			} else if (name == "rgb" || name == "rgba" || name == "hsl" || name == "hsla") && end < len(source) && source[end] == '(' {
				if close := strings.IndexByte(source[end+1:], ')'); close >= 0 {
					last := end + 1 + close
					ink, ok = cssFunctionalColor(name, source[end+1:last])
					end = last + 1
				}
			}
		}
		if ok {
			marks = append(marks, sourceColor{start, end, number, ink})
			consumed = end
		}
	}
	return marks
}

func cssHexColor(value string) (core.Color, bool) {
	if len(value) == 3 || len(value) == 4 {
		var expanded strings.Builder
		for i := range len(value) {
			expanded.WriteByte(value[i])
			expanded.WriteByte(value[i])
		}
		value = expanded.String()
	}
	hex, err := strconv.ParseUint(value, 16, 32)
	if err != nil {
		return core.Transparent, false
	}
	switch len(value) {
	case 6:
		return core.RGB(uint32(hex)), true
	case 8:
		return core.RGBA(uint32(hex>>8), float32(hex&255)/255), true
	}
	return core.Transparent, false
}

func cssFunctionalColor(name, value string) (core.Color, bool) {
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\r' || r == '\n' || r == ',' || r == '/'
	})
	if len(fields) < 3 || len(fields) > 4 {
		return core.Transparent, false
	}
	var components [4]float64
	for i, field := range fields {
		number, percent := strings.CutSuffix(field, "%")
		f, err := strconv.ParseFloat(number, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return core.Transparent, false
		}
		if percent {
			f /= 100
		} else if i < 3 && strings.HasPrefix(name, "rgb") {
			f /= 255
		}
		components[i] = f
	}
	alpha := float32(1)
	if len(fields) == 4 {
		alpha = float32(min(1, max(0, components[3])))
	}
	r, g, b := components[0], components[1], components[2]
	if strings.HasPrefix(name, "hsl") {
		h, s, l := math.Mod(r, 360)/30, min(1, max(0, g)), min(1, max(0, b))
		if h < 0 {
			h += 12
		}
		channel := func(n float64) float64 {
			k := math.Mod(n+h, 12)
			return l - s*min(l, 1-l)*max(-1, min(k-3, 9-k, 1))
		}
		r, g, b = channel(0), channel(8), channel(4)
	}
	byteOf := func(v float64) uint32 { return uint32(math.Round(min(1, max(0, v)) * 255)) }
	return core.RGBA(byteOf(r)<<16|byteOf(g)<<8|byteOf(b), alpha), true
}
