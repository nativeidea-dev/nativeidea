package workbench

import "github.com/nsgo-dev/nsgo/core"

func (w *workbench) editorGeneralMouse(cx *core.Scope, b *buffer, node core.Node) core.Node {
	text, ok := node.(core.View)
	if !ok {
		return node
	}
	w.editorMouseKeymap(cx, b, &text)
	prefs := core.Untracked(cx, w.currentEditorGeneral.Get)
	if !prefs.WheelZoom && !w.hasKeymapWheel(core.Untracked(cx, w.keymap.Get)) {
		return text
	}
	wheelKeymap := w.keymapWheelHandler(cx, w.pane.Get)
	text.OnWheel = func(event core.WheelEvent) bool {
		if wheelKeymap(event) {
			return true
		}
		prefs := w.currentEditorGeneral.Get()
		delta := markdownWheelDelta(cx.Env().OS(), event)
		zoom := event.Modifiers.Control
		if cx.Env().OS() == core.OSMacOS {
			zoom = event.Modifiers.Platform
		}
		if !zoom || !prefs.WheelZoom {
			return false
		}
		if delta == 0 || b.composing.Get() {
			return true
		}
		step := 1
		if delta > 0 {
			step = -1
		}
		focused := b.editorFocus.Get()
		font := w.currentEditorFont.Get()
		w.refreshEditorTabs(func(tab *buffer) bool {
			if tab != b && (!prefs.WheelZoomAll || tab.input != nil || tab.image != nil || tab.hex != nil || tab.composing.Get()) {
				return false
			}
			start, _ := editorFontLayout(font, tab.fontZoom)
			next := min(72, max(6, int(start)+step))
			tab.fontZoom = next - font.Size
			return next != int(start)
		})
		if focused {
			w.cx.Post(w.focusActiveEditor)
		}
		return true
	}
	return text
}
