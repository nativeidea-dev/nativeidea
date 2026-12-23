// Package docking holds the project tool-window layout independently of its views.
package docking

import "maps"

type Side uint8

const (
	Left Side = iota
	Right
	Bottom
	SideCount
)

type Slot uint8

const (
	LeftTop Slot = iota
	LeftBottom
	RightTop
	RightBottom
	BottomLeft
	BottomRight
	SlotCount
)

func (s Slot) Side() Side { return Side(s / 2) }

type Visible [SlotCount]string

type ViewMode uint8

const (
	DockPinned ViewMode = iota
	DockUnpinned
	Undocked
)

type Layout struct {
	Visible          Visible
	Placements       map[string]Slot
	Orders           map[string]int
	Buttons          map[string]bool
	ViewModes        map[string]ViewMode
	Sizes            [SideCount]float32
	WindowSizes      map[string][SideCount]float32
	Splits           [SideCount]float32
	Maximized        string
	MaximizedWindows map[string]bool
}

func Default() Layout {
	return Layout{Visible: Visible{LeftTop: "project"}, Sizes: [SideCount]float32{240, 300, 280},
		Splits: [SideCount]float32{0.5, 0.5, 0.5}}
}

func (l Layout) Slot(id string, defaultSlot Slot) Slot {
	if slot, ok := l.Placements[id]; ok && slot < SlotCount {
		return slot
	}
	return defaultSlot
}

func (l Layout) HasButton(id string, onUse bool) bool {
	if visible, ok := l.Buttons[id]; ok {
		return visible
	}
	return !onUse
}

func (l *Layout) ResizeSide(side Side, size float32, remember bool) {
	l.Sizes[side] = size
	if !remember {
		return
	}
	l.WindowSizes = maps.Clone(l.WindowSizes)
	if l.WindowSizes == nil {
		l.WindowSizes = make(map[string][SideCount]float32)
	}
	first := Slot(side * 2)
	for _, id := range l.Visible[first : first+2] {
		if id != "" {
			sizes := l.WindowSizes[id]
			sizes[side] = size
			l.WindowSizes[id] = sizes
		}
	}
}

func (l *Layout) SetButton(id string, visible bool) {
	l.Buttons = maps.Clone(l.Buttons)
	if l.Buttons == nil {
		l.Buttons = make(map[string]bool)
	}
	l.Buttons[id] = visible
}

func (l *Layout) SetMaximized(id string, maximized bool) {
	if id == "" {
		return
	}
	l.MaximizedWindows = maps.Clone(l.MaximizedWindows)
	if !maximized {
		delete(l.MaximizedWindows, id)
		if l.Maximized == id {
			l.Maximized = ""
		}
		return
	}
	if l.MaximizedWindows == nil {
		l.MaximizedWindows = make(map[string]bool)
	}
	l.MaximizedWindows[id] = true
	l.Maximized = id
}

func (l *Layout) SetViewMode(id string, mode ViewMode) {
	l.ViewModes = maps.Clone(l.ViewModes)
	if mode == DockPinned {
		delete(l.ViewModes, id)
		return
	}
	if l.ViewModes == nil {
		l.ViewModes = make(map[string]ViewMode)
	}
	l.ViewModes[id] = mode
}

func (l *Layout) Move(id string, from, to Slot) {
	if from == to || to >= SlotCount {
		return
	}
	l.Placements = maps.Clone(l.Placements)
	if l.Placements == nil {
		l.Placements = make(map[string]Slot)
	}
	l.Placements[id] = to
	if l.Visible[from] == id {
		l.Visible[from] = ""
		l.Visible[to] = id
	}
	if from.Side() != to.Side() && (l.Maximized == id || l.MaximizedWindows[id]) {
		l.SetMaximized(id, false)
	}
}

// SetOrder takes the full membership of one slot, including hidden buttons.
func (l *Layout) SetOrder(ids []string) {
	l.Orders = maps.Clone(l.Orders)
	if l.Orders == nil {
		l.Orders = make(map[string]int)
	}
	for i, id := range ids {
		l.Orders[id] = i + 1
	}
}
