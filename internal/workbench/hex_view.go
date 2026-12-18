package workbench

import (
	"fmt"
	"maps"
	"math"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nativeidea-dev/nativeidea/internal/icons"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	hexRowBytes                = 16
	hexRowHeight   core.Points = 20
	hexScrollLimit core.Points = 8_000_000
)

type hexViewerState struct {
	scrollTop *core.Signal[core.Points]
	selected  *core.Signal[int64]
}

func newHexViewerState(cx *core.Scope) *hexViewerState {
	return &hexViewerState{scrollTop: core.NewSignal(cx, core.Points(0)), selected: core.NewSignal(cx, int64(-1))}
}

type hexViewport struct {
	spacer, shift core.Points
	first, last   int64
}

func hexRows(size int64) int64 {
	return size/hexRowBytes + int64((size%hexRowBytes+hexRowBytes-1)/hexRowBytes)
}

func hexViewportAt(top, height core.Points, rows int64) hexViewport {
	full := float64(rows) * float64(hexRowHeight)
	spacer := min(full, float64(hexScrollLimit))
	scrollRange := max(0, spacer-float64(height))
	virtualRange := max(0, full-float64(height))
	offset := 0.0
	if scrollRange > 0 {
		offset = min(scrollRange, max(0, float64(top))) / scrollRange * virtualRange
	}
	first := int64(math.Floor(offset / float64(hexRowHeight)))
	shift := core.Points(offset - float64(first)*float64(hexRowHeight))
	return hexViewport{spacer: core.Points(spacer), first: first, shift: shift,
		last: min(rows-1, first+int64(math.Ceil(float64(height/hexRowHeight)))+1)}
}

func hexScrollForRow(row, rows int64, height core.Points) core.Points {
	full := float64(rows) * float64(hexRowHeight)
	scrollRange := max(0, min(full, float64(hexScrollLimit))-float64(height))
	virtualRange := max(0, full-float64(height))
	if virtualRange == 0 {
		return 0
	}
	return core.Points(min(virtualRange, float64(max(0, row))*float64(hexRowHeight)) / virtualRange * scrollRange)
}

func hexASCII(b byte) string {
	if b >= 0x20 && b < 0x7f {
		return string(b)
	}
	return "."
}

func (w *workbench) hexViewer(cx *core.Scope, b *buffer) core.Node {
	state, disk, tr := b.hex, b.disk, locales.For(cx)
	total, rows := disk.Size(), hexRows(disk.Size())
	digits := max(8, len(fmt.Sprintf("%X", max(0, total-1))))
	var scroll core.Ref
	height, width := core.NewSignal(cx, core.Points(0)), core.NewSignal(cx, core.Points(0))
	pages := core.NewSignalFunc(cx, map[int64][]byte{}, nil)
	message := core.NewSignal(cx, "")
	requested := make(map[int64]bool)
	state.selected.Set(min(max(-1, state.selected.GetUntracked()), total-1))
	initialTop := state.scrollTop.GetUntracked()
	visible := core.NewMemo(cx, func() hexViewport { return hexViewportAt(state.scrollTop.Get(), height.Get(), rows) })
	pageOf := func(offset int64) int64 { return offset / workspace.HexPageSize }
	byteAt := func(offset int64) (byte, bool) {
		page := pages.Get()[pageOf(offset)]
		i := int(offset % workspace.HexPageSize)
		if offset < 0 || offset >= total || i >= len(page) || i < 0 {
			return 0, false
		}
		return page[i], true
	}
	cx.Effect(func() {
		v := visible.Get()
		if total == 0 || v.last < v.first {
			return
		}
		first, last := pageOf(v.first*hexRowBytes), pageOf(v.last*hexRowBytes)
		have := pages.Get()
		for page := first; page <= last; page++ {
			if _, ok := have[page]; ok || requested[page] {
				continue
			}
			requested[page] = true
			go func(page int64) {
				data, err := disk.ReadRange(page*workspace.HexPageSize, workspace.HexPageSize)
				cx.Post(func() {
					if b.disk != disk {
						return
					}
					if err != nil {
						message.Set(tr.HexReadFailed(w.reason(err)))
						return
					}
					delete(requested, page)
					v := visible.Get()
					first, last := pageOf(v.first*hexRowBytes), pageOf(v.last*hexRowBytes)
					next := maps.Clone(pages.Get())
					// A fast scroll or a multi-gigabyte file keeps only
					// pages near the current viewport in memory.
					for key := range next {
						if key < first-2 || key > last+2 {
							delete(next, key)
						}
					}
					if page >= first-2 && page <= last+2 {
						next[page] = data
					}
					pages.Set(next)
				})
			}(page)
		}
	})
	reveal := func(offset int64) {
		v, row := visible.Get(), offset/hexRowBytes
		pageRows := max(int64(1), int64(height.Get()/hexRowHeight)-1)
		top := state.scrollTop.Get()
		if row < v.first || row == v.first && v.shift > 0 {
			top = hexScrollForRow(row, rows, height.Get())
		} else if row > v.first+pageRows {
			top = hexScrollForRow(row-pageRows, rows, height.Get())
		}
		state.scrollTop.Set(top)
		scroll.ScrollTo(core.Point{Y: top}, false)
	}
	choose := func(offset int64) {
		if offset >= 0 && offset < total {
			state.selected.Set(offset)
			cx.Post(func() { b.viewerRef.Focus() })
		}
	}
	keyDown := func(e core.KeyEvent) bool {
		if total == 0 {
			return false
		}
		cur, page := max(0, state.selected.Get()), max(int64(1), int64(height.Get()/hexRowHeight)-1)*hexRowBytes
		next := cur
		switch e.Key {
		case "left":
			next--
		case "right":
			next++
		case "up":
			next -= hexRowBytes
		case "down":
			next += hexRowBytes
		case "pageup":
			next -= page
		case "pagedown":
			next += page
		case "home":
			next = cur - cur%hexRowBytes
			if e.Modifiers.Control || e.Modifiers.Platform {
				next = 0
			}
		case "end":
			next = cur - cur%hexRowBytes + hexRowBytes - 1
			if e.Modifiers.Control || e.Modifiers.Platform {
				next = total - 1
			}
		default:
			return false
		}
		next = min(max(0, next), total-1)
		state.selected.Set(next)
		reveal(next)
		return true
	}
	cx.Effect(func() {
		state.scrollTop.Get()
		state.selected.Get()
		b.viewChanged.Update(func(n uint64) uint64 { return n + 1 })
	})
	kind := tr.HexBinaryFile()
	if !disk.Binary {
		kind = tr.HexLargeFile()
	}
	toolbar := []core.Node{
		icons.View(icons.Lock, 14, ui.Inherited),
		core.Text{TestID: "hex-file-info", Content: kind + " · " + viewerSize(tr, total) + " · " + tr.FileReadOnly()},
		core.View{Style: fill},
		core.Text{TestID: "hex-selection", ContentFunc: func() string {
			offset := state.selected.Get()
			if offset < 0 {
				return ""
			}
			label := tr.HexOffset(fmt.Sprintf("%X", offset), fmt.Sprint(offset))
			if value, ok := byteAt(offset); ok {
				label += fmt.Sprintf(" · 0x%02X = %d", value, value)
			}
			return label
		}},
	}
	if canOpenAsText(disk) {
		toolbar = append(toolbar, w.viewerTextButton(cx, b))
	}
	offsetWidth := core.Points(digits*9 + 18)
	hexWidth, asciiWidth := core.Points(24), core.Points(10)
	contentWidth := offsetWidth + hexWidth*hexRowBytes + asciiWidth*hexRowBytes + 22
	mono := core.Style{FontFamily: codeFont, FontSize: bodySize, LineHeight: hexRowHeight}
	header := []core.Node{core.Text{Content: "", Style: core.Style{Width: core.Pt(offsetWidth)}}}
	for i := range hexRowBytes {
		header = append(header, core.Text{Content: fmt.Sprintf("%02X", i), Style: mono.Merge(core.Style{Width: core.Pt(hexWidth), TextAlign: core.TextAlignCenter})})
	}
	header = append(header, core.Text{Content: tr.HexDecodedText(), Style: core.Style{Margin: core.Edges{Left: 10}, FontSize: labelSize}})

	cell := func(offset int64, ascii bool) core.Node {
		id, size := fmt.Sprintf("hex-byte-%d", offset), hexWidth
		if ascii {
			id, size = fmt.Sprintf("hex-ascii-%d", offset), asciiWidth
		}
		content := func() string {
			value, ok := byteAt(offset)
			if ok {
				if ascii {
					return hexASCII(value)
				}
				return fmt.Sprintf("%02X", value)
			}
			if offset >= total || ascii {
				return ""
			}
			return "··"
		}
		return base.Button{TestID: id, NoFocus: true, LabelFunc: content, OnPress: func(core.PressEvent) { choose(offset) },
			Selected: func() bool { return state.selected.Get() == offset }, Disabled: func() bool { return offset >= total },
			Style: center.Merge(core.Style{Width: core.Pt(size), Height: core.Pt(hexRowHeight)}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				ink := p.Text
				if value, ok := byteAt(offset); !ok || value == 0 {
					ink = p.TextMuted
				}
				return core.Style{Color: ink, Selected: &core.Style{Background: p.Colors["editorSelection"]},
					Hover: &core.Style{Background: p.SurfaceHover}}
			},
			Children: []core.Node{core.Text{ContentFunc: content, Style: mono}}}
	}
	rowIndices := func() []int64 {
		v := visible.Get()
		if v.first > v.last {
			return nil
		}
		indices := make([]int64, int(v.last-v.first+1))
		for i := range indices {
			indices[i] = v.first + int64(i)
		}
		return indices
	}
	scrollView := core.Scroll{TestID: "hex-scroll", Ref: &scroll, Style: fill,
		ContentOffset: core.Point{Y: initialTop},
		OnLayout: func(bounds core.Bounds) {
			height.Set(bounds.Size.Height)
		},
		OnScroll: func(e core.ScrollEvent) {
			if !e.Stale {
				state.scrollTop.Set(e.Offset.Y)
			}
		},
		Children: []core.Node{core.View{StyleFunc: func() core.Style {
			return core.Style{Height: core.Pt(max(visible.Get().spacer, height.Get()))}
		}, Children: []core.Node{
			core.Each(rowIndices, func(r int64) int64 { return r }, func(cx *core.Scope, index func() int64, _ func() int) core.Node {
				r := index()
				offset := r * hexRowBytes
				children := []core.Node{core.Text{Content: fmt.Sprintf("%0*X", digits, offset),
					Style:     mono.Merge(core.Style{Width: core.Pt(offsetWidth), Padding: core.Edges{Left: 8}}),
					StyleFunc: ui.Colored(role(cx, "textMuted"))}}
				for i := range hexRowBytes {
					children = append(children, cell(offset+int64(i), false))
				}
				children = append(children, core.View{Style: core.Style{Width: core.Pt(10)}})
				for i := range hexRowBytes {
					children = append(children, cell(offset+int64(i), true))
				}
				return core.View{TestID: "hex-row", Style: row.Merge(core.Style{Position: core.Absolute, Left: core.Pt(0), Height: core.Pt(hexRowHeight)}),
					StyleFunc: func() core.Style {
						v := visible.Get()
						return core.Style{Top: core.Pt(state.scrollTop.Get() + core.Points(r-v.first)*hexRowHeight - v.shift)}
					}, Children: children}
			}),
		}}},
	}
	return core.View{Ref: &b.viewerRef, TestID: "hex-viewer", Role: core.RoleRegion, Label: tr.HexViewer(),
		Focusable: func() bool { return true }, OnKeyDown: keyDown, Style: fill,
		Children: []core.Node{
			core.View{Role: core.RoleToolbar, Label: tr.HexViewer(), Style: row.Merge(core.Style{Wrap: core.Wrap, Gap: 6, Padding: core.Symmetric(4, 8)}),
				StyleFunc: ui.Colored(role(cx, "textMuted")), Children: toolbar},
			notice(cx, "hex-error", message),
			core.Scroll{Horizontal: true, Style: fill, OnLayout: func(bounds core.Bounds) { width.Set(bounds.Size.Width) },
				Children: []core.Node{core.View{Style: core.Style{Height: core.Pct(100)}, StyleFunc: func() core.Style {
					return core.Style{Width: core.Pt(max(contentWidth, width.Get()))}
				}, Children: []core.Node{
					core.View{TestID: "hex-header", Style: row.Merge(core.Style{Height: core.Pt(hexRowHeight)}), StyleFunc: func() core.Style {
						return core.Style{Background: cx.Palette().Colors["raised"], Color: cx.Palette().TextMuted}
					}, Children: header},
					scrollView,
				}}},
			},
		},
	}
}
