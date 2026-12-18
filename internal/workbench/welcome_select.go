package workbench

import (
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
)

type welcomePicker struct {
	id         string
	label      func() string
	options    []func() string
	details    []func() string
	selected   func() int
	choose     func(int)
	disabled   func() bool
	minWidth   core.Points
	allowEmpty bool
}

func (w *workbench) welcomeSelect(cx *core.Scope, picker welcomePicker) core.Node {
	const (
		rowHeight = 24
		rowInset  = 6
		rowPad    = 8
		rowGap    = 6
		checkSize = 12
		margin    = 6
	)
	trigger, list, listbox := new(core.Ref), new(core.Ref), new(core.Ref)
	optionRefs := make([]core.Ref, len(picker.options))
	width := core.NewSignal[core.Points](cx, 0)
	open := core.NewSignal(cx, false)
	active := core.NewSignal(cx, 0)
	selected := func() int {
		index := picker.selected()
		if index < 0 && picker.allowEmpty {
			return -1
		}
		return min(len(picker.options)-1, max(0, index))
	}
	value := func() string {
		if index := selected(); index >= 0 {
			return picker.options[index]()
		}
		return ""
	}
	disabled := func() bool { return picker.choose == nil || picker.disabled != nil && picker.disabled() }
	settingsControl := strings.HasPrefix(picker.id, "settings.")
	closeList := func() { open.Set(false) }
	var prefix string
	var lastTyped time.Time
	showList := func() {
		if disabled() {
			return
		}
		prefix = ""
		active.Set(max(0, selected()))
		trigger.Focus()
		open.Set(true)
	}
	choose := func(index int) {
		closeList()
		if index != selected() {
			picker.choose(index)
		}
		trigger.Focus()
	}
	// Keep a keyboard-highlighted row visible if the popup is height-limited.
	reveal := func() {
		viewport, placed := list.Bounds()
		index := active.Get()
		if option, ok := optionRefs[index].Bounds(); placed && ok {
			top := core.Points(index * rowHeight)
			if option.Origin.Y < viewport.Origin.Y {
				list.ScrollTo(core.Point{Y: top}, false)
			} else if option.Origin.Y+option.Size.Height > viewport.Origin.Y+viewport.Size.Height {
				list.ScrollTo(core.Point{Y: top + rowHeight - viewport.Size.Height}, false)
			}
		}
	}
	move := func(index int) {
		active.Set(index)
		reveal()
	}
	onKey := func(e core.KeyEvent) bool {
		if e.Modifiers.Control || e.Modifiers.Alt || e.Modifiers.Platform {
			return false
		}
		if !open.Get() {
			if e.Key == "down" || e.Key == "up" {
				showList()
				return true
			}
			return false
		}
		n, index := len(picker.options), active.Get()
		switch e.Key {
		case "tab":
			closeList()
			return false
		case "escape":
			closeList()
		case "enter", "space":
			choose(index)
		case "down":
			move((index + 1) % n)
		case "up":
			move((index + n - 1) % n)
		case "home", "pageup":
			move(0)
		case "end", "pagedown":
			move(n - 1)
		default:
			if utf8.RuneCountInString(e.Key) != 1 {
				return false
			}
			key := strings.ToLower(e.Key)
			now := time.Now()
			if now.Sub(lastTyped) >= 800*time.Millisecond {
				prefix = ""
			}
			prefix += key
			lastTyped = now
			query, start := prefix, 0
			if strings.Trim(prefix, key) == "" {
				query, start = key, 1
			}
			for step := start; step < start+n; step++ {
				next := (index + step) % n
				if strings.HasPrefix(strings.ToLower(picker.options[next]()), query) {
					move(next)
					break
				}
			}
		}
		return true
	}
	button := core.View{
		Ref: trigger, Role: core.RoleCombobox, TestID: picker.id, LabelFunc: picker.label,
		Disabled: disabled, Expanded: open.Get, ShowsExpanded: true,
		ControlsFunc: func() []*core.Ref {
			if open.Get() && !disabled() {
				return []*core.Ref{listbox}
			}
			return nil
		},
		ActiveDescendantFunc: func() *core.Ref {
			if !open.Get() || disabled() {
				return nil
			}
			if idx := active.Get(); idx >= 0 && idx < len(optionRefs) {
				return &optionRefs[idx]
			}
			return nil
		},
		AccessibilityValue: func() core.AccessibilityValue { return core.AccessibilityValue{Text: value()} },
		OnLayout:           func(bounds core.Bounds) { width.Set(bounds.Size.Width) },
		OnKeyDown:          onKey,
		OnPress: func(core.PressEvent) {
			if open.Get() {
				closeList()
			} else {
				showList()
			}
		},
		Style: row.Merge(core.Style{Height: core.Pt(28), MinWidth: core.Pt(picker.minWidth), MaxWidth: core.Pct(100), Gap: 6, CornerRadius: 4,
			BorderWidth: 1, Padding: core.Edges{Left: 8, Right: 5}}),
		StyleFunc: func() core.Style {
			p := cx.Palette()
			focus := &core.Style{BorderColor: p.Focus, OutlineWidth: 1, OutlineColor: p.Focus}
			inactive := &core.Style{Color: p.Colors["faint"], BorderColor: p.Colors["line"]}
			if settingsControl {
				inactive.Background = core.Transparent
			}
			return core.Style{Color: p.Colors["strong"], Background: p.Colors["field"], BorderColor: p.Colors["fieldBorder"],
				FocusVisible: focus, Expanded: focus, Disabled: inactive}
		},
		Children: []core.Node{core.Text{ContentFunc: value, MaxLines: 1, Style: core.Style{MinWidth: core.Pt(0), FlexShrink: core.Shrink(1), FlexGrow: 1}},
			core.Show{When: func() bool { return !settingsControl || !disabled() }, Then: func(cx *core.Scope) core.Node {
				return icons.View(icons.ChevronDown, 14, role(cx, "textMuted"))
			}}},
	}
	return core.Group{button, core.Show{When: func() bool { return open.Get() && !disabled() }, Then: func(cx *core.Scope) core.Node {
		options := make([]core.Node, 0, len(picker.options))
		for index, label := range picker.options {
			checked := func() bool { return index == selected() }
			text := core.Text{ContentFunc: label, MaxLines: 1, Style: core.Style{MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)}}
			var detail core.Node
			if len(picker.details) > index && picker.details[index] != nil {
				text.Style.MaxWidth = core.Pct(70)
				text.Style.FlexGrow = 1
				detail = core.Text{ContentFunc: picker.details[index], MaxLines: 1, Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
					StyleFunc: ui.Colored(role(cx, "textMuted"))}
			}
			options = append(options, core.View{Ref: &optionRefs[index], Role: core.RoleOption, LabelFunc: label,
				NoFocus: true, Selected: checked, OnPress: func(core.PressEvent) { choose(index) },
				OnMouseEnter: func(core.MouseEvent) { active.Set(index) },
				Style: row.Merge(core.Style{Height: core.Pt(rowHeight), FlexShrink: core.NoShrink, CornerRadius: 5, Gap: rowGap,
					Margin: core.Symmetric(0, rowInset), Padding: core.Symmetric(0, rowPad)}),
				StyleFunc: func() core.Style {
					if index == active.Get() {
						return core.Style{Background: cx.Palette().Selection}
					}
					return core.Style{}
				},
				Children: []core.Node{
					core.View{Style: center.Merge(core.Style{Width: core.Pt(checkSize), Height: core.Pt(checkSize), FlexShrink: core.NoShrink}),
						Children: []core.Node{core.Show{When: checked, Then: func(cx *core.Scope) core.Node {
							return icons.View(icons.Check, checkSize, role(cx, "textMuted"))
						}}}},
					text, detail,
				},
			})
		}
		// The stock Select positions the selected row over the trigger. Anchor to
		// the full trigger here and give every row room for its text and checkmark.
		return core.Overlay{Ref: listbox, Anchor: trigger, Placement: core.PlaceBottom, Align: core.AlignStart,
			Offset: 4, Margin: margin, HoldToRoom: true, OnCancel: closeList, OnPressOutside: func(core.Point) { closeList() },
			TestID: picker.id + ".options", Role: core.RoleListbox, LabelFunc: picker.label,
			Style: core.Style{CornerRadius: 10, BorderWidth: 1, Padding: core.Symmetric(6, 0)},
			StyleFunc: func() core.Style {
				look := w.interfaceStyle(bodySize)
				if d := w.settings; d != nil && settingsControl {
					look = settingsFontStyle(d.appearance.Get())
				}
				font := core.Font{Family: look.FontFamily, Size: look.FontSize}
				var longest float32
				for index, label := range picker.options {
					width := cx.MeasureText(label(), font).Width
					if len(picker.details) > index && picker.details[index] != nil {
						width += rowGap + min(240, cx.MeasureText(picker.details[index](), font).Width)
					}
					longest = max(longest, width)
				}
				contentWidth := core.Points(math.Ceil(float64(longest))) + 2*(1+rowInset+rowPad) + rowGap + checkSize
				p := cx.Palette()
				return look.Merge(core.Style{
					Width: core.Pt(max(width.Get(), contentWidth)), MaxWidth: core.Pt(max(0, cx.Env().Window().Width-2*margin)),
					Color: p.Colors["strong"], Background: p.Colors["popup"], BorderColor: p.Colors["popupBorder"],
					Shadows: []core.BoxShadow{ui.Shadow(0, 6, 20, 0, p.Colors["popupShadow"])},
				})
			},
			Children: []core.Node{core.Scroll{Ref: list, OnLayout: func(core.Bounds) { reveal() },
				Style: core.Style{Height: core.Pt(core.Points(len(options) * rowHeight)), MaxHeight: core.Pt(320),
					MinHeight: core.Pt(0), FlexShrink: core.Shrink(1), Overflow: core.Hidden}, Children: options}},
		}
	}}}
}
