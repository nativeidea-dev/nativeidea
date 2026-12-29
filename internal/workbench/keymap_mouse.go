package workbench

import (
	"math"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func isMouseKeymapBinding(binding string) bool {
	key := strings.ToLower(binding[strings.LastIndex(binding, "+")+1:])
	return strings.HasPrefix(key, "button") || key == "wheelup" || key == "wheeldown"
}

func formatKeymapBinding(cx *core.Scope, binding string) string {
	strokes := strings.Fields(binding)
	if len(strokes) == 0 {
		return ""
	}
	labels := make([]string, len(strokes))
	for i, stroke := range strokes {
		labels[i] = formatKeymapStroke(cx, stroke)
	}
	return strings.Join(labels, "  ")
}

func formatKeymapStroke(cx *core.Scope, binding string) string {
	macOS := cx.Env().OS() == core.OSMacOS
	stroke := parseKeymapStroke(binding, macOS)
	key := stroke.key
	tr := locales.For(cx)
	name := canonicalKeymapKey(key)
	switch key {
	case "button1":
		name = tr.KeymapLeftClick()
	case "button2":
		name = tr.KeymapMiddleClick()
	case "button4", "button5":
		name = tr.KeymapButtonClick(strings.TrimPrefix(key, "button"))
	case "wheelup":
		name = tr.KeymapWheelUp()
	case "wheeldown":
		name = tr.KeymapWheelDown()
	}
	if !macOS {
		canonical := keymapBindingLabel(binding, false)
		return strings.TrimSuffix(canonical, canonicalKeymapKey(key)) + name
	}
	switch key {
	case "enter":
		name = "↵"
	case "escape", "tab", "backspace", "delete", "up", "down", "left", "right", "pageup", "pagedown":
		name = cx.KeyLabel(key)
	}
	modifiers := strings.TrimSuffix(cx.KeyLabel(binding), cx.KeyLabel(key))
	return spacedKeymapBinding(modifiers, name)
}

func spacedKeymapBinding(modifiers, key string) string {
	if modifiers == "" {
		return key
	}
	var label strings.Builder
	for _, modifier := range modifiers {
		if label.Len() > 0 {
			label.WriteRune('\u2009')
		}
		label.WriteRune(modifier)
	}
	label.WriteRune('\u2009')
	label.WriteString(key)
	return label.String()
}

func keymapMouseStroke(event core.MouseButtonEvent) string {
	key := ""
	switch event.Button {
	case core.MouseButtonLeft:
		if !event.Modifiers.Control && !event.Modifiers.Alt && !event.Modifiers.Platform {
			return ""
		}
		key = "button1"
	case core.MouseButtonMiddle:
		key = "button2"
	case core.MouseButtonBack:
		key = "button4"
	case core.MouseButtonForward:
		key = "button5"
	default:
		return ""
	}
	return (core.KeyEvent{Key: key, Modifiers: event.Modifiers}).Shortcut()
}

func keymapWheelStroke(os core.OS, event core.WheelEvent) string {
	delta := markdownWheelDelta(os, event)
	if delta == 0 || math.Abs(float64(delta)) < math.Abs(float64(event.Delta.X)) {
		return ""
	}
	key := "wheeldown"
	if delta < 0 {
		key = "wheelup"
	}
	return (core.KeyEvent{Key: key, Modifiers: event.Modifiers}).Shortcut()
}

func (w *workbench) mouseKeymapAction(binding, pane string) workbenchAction {
	if binding == "" || w.settings != nil || w.openDialog.Get() != "" ||
		w.confirming || w.closing.Get() || w.contextMenu.request.Get() != nil {
		return workbenchAction{}
	}
	settings := w.keymap.Get()
	macOS := w.cx.Env().OS() == core.OSMacOS
	profiles := keymapCustomProfiles(settings)
	stroke := parseKeymapStroke(binding, macOS)
	for i := len(w.actions) - 1; i >= 0; i-- {
		action := w.actions[i]
		if action.mouseSelection {
			continue
		}
		for _, key := range action.shortcutsWithProfiles(settings, profiles, macOS) {
			if isMouseKeymapBinding(key) && parseKeymapStroke(key, macOS) == stroke &&
				action.unavailable(locales.For(w.cx), pane) == "" {
				return action
			}
		}
	}
	return workbenchAction{}
}

func (w *workbench) dispatchMouseKeymap(event core.MouseButtonEvent) bool {
	// Middle clicks outside the editor belong to controls such as tabs and the terminal.
	if event.Button == core.MouseButtonMiddle {
		return false
	}
	pane := w.pane.Get()
	action := w.mouseKeymapAction(keymapMouseStroke(event), pane)
	return action.id != "" && w.runActionIn(action.id, pane)
}

func (w *workbench) withMouseKeymap(next func(core.MouseButtonEvent)) func(core.MouseButtonEvent) {
	return func(event core.MouseButtonEvent) {
		if !w.dispatchMouseKeymap(event) && next != nil {
			next(event)
		}
	}
}

func (w *workbench) hasKeymapWheel(settings map[string]string) bool {
	profiles := keymapCustomProfiles(settings)
	macOS := w.cx.Env().OS() == core.OSMacOS
	for _, action := range w.actions {
		for _, binding := range action.shortcutsWithProfiles(settings, profiles, macOS) {
			key := parseKeymapStroke(binding, macOS).key
			if key == "wheelup" || key == "wheeldown" {
				return true
			}
		}
	}
	return false
}

// Continuous touchpad motion and its momentum form one shortcut gesture.
func (w *workbench) keymapWheelHandler(cx *core.Scope, pane func() string) func(core.WheelEvent) bool {
	var previous time.Time
	var direction core.Points
	var consumed string
	return func(event core.WheelEvent) bool {
		binding := keymapWheelStroke(cx.Env().OS(), event)
		if binding == "" {
			return false
		}
		now := cx.WallTime()
		delta := markdownWheelDelta(cx.Env().OS(), event)
		continuous := event.Touchpad && event.Phase != core.GestureBegan &&
			now.Sub(previous) <= 180*time.Millisecond && delta*direction > 0
		direction = delta
		previous = time.Time{}
		if event.Touchpad {
			previous = now
		}
		if continuous {
			return consumed == binding
		}
		consumed = ""
		location := pane()
		if action := w.mouseKeymapAction(binding, location); action.id != "" && w.runActionIn(action.id, location) {
			consumed = binding
			return true
		}
		return false
	}
}

func (w *workbench) withWheelKeymap(cx *core.Scope, next func(core.WheelEvent) bool) func(core.WheelEvent) bool {
	handle := w.keymapWheelHandler(cx, w.pane.Get)
	return func(event core.WheelEvent) bool {
		if handle(event) {
			return true
		}
		return next != nil && next(event)
	}
}
