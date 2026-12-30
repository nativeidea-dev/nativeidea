package workbench

import (
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/core"
)

const searchEverywhereID = "navigate.searchEverywhere"

type modifierTap struct {
	step       int
	last       time.Time
	otherKeyAt time.Time
}

func (g *modifierTap) interrupt(at time.Time, typing bool) {
	g.step = 0
	g.otherKeyAt = time.Time{}
	if typing {
		g.otherKeyAt = at
	}
}

func (g *modifierTap) tap(pressed, withOtherModifier bool, now time.Time) bool {
	if withOtherModifier {
		g.step = 0
		return false
	}
	if now.Sub(g.last) > 300*time.Millisecond {
		g.step = 0
	}
	if pressed && now.Sub(g.otherKeyAt) < 100*time.Millisecond {
		g.step = 0
		return false
	}
	g.last = now
	if pressed {
		if g.step == 0 || g.step == 2 {
			g.step++
		} else {
			g.step = 0
		}
		return false
	}
	switch g.step {
	case 1:
		g.step = 2
	case 3:
		g.step = 0
		return true
	}
	return false
}

func (w *workbench) runModifierAction(key string) {
	if w.pane.Get() == terminalPaneID {
		return
	}
	if b := w.active.Get(); b != nil && b.composing.Get() {
		return
	}
	if key == "ctrl" {
		w.runAction(runAnythingID)
		return
	}
	if w.openDialog.Get() == findActionID && w.actionSearch != nil {
		if !w.actionSearch.composing && w.actionSearch.toggleNonProject != nil {
			w.actionSearch.toggleNonProject()
		}
		return
	}
	w.runAction(searchEverywhereID)
}

func (w *workbench) interruptModifierTaps() {
	if w != nil && w.cancelModifierTaps != nil {
		w.cancelModifierTaps()
	}
}

func (w *workbench) watchModifierTaps() {
	cx := w.cx
	if observeNativeModifierTaps(cx, func(key, title string) {
		cx.Post(func() {
			if w.windowTitle == title && cx.Env().Lifecycle() == core.LifecycleActive {
				w.runModifierAction(key)
			}
		})
	}) {
		return
	}
	keysOfInterest := []string{"shift", "ctrl"}
	gestures := make([]modifierTap, len(keysOfInterest))
	held := make([]bool, len(keysOfInterest))
	w.cancelModifierTaps = func() {
		now := cx.Now()
		keys := core.Untracked(cx, func() []string { return core.KeysDown(cx) })
		for i, key := range keysOfInterest {
			gestures[i].interrupt(now, false)
			held[i] = slices.Contains(keys, key)
		}
	}
	cx.Effect(func() {
		keys := core.KeysDown(cx)
		buttons := core.MouseButtonsDown(cx)
		now := cx.Now()
		lifecycleActive := cx.Env().Lifecycle() == core.LifecycleActive
		for i, key := range keysOfInterest {
			pressed := slices.Contains(keys, key)
			if !lifecycleActive {
				gestures[i].interrupt(now, false)
				held[i] = false
				continue
			}
			if len(buttons) > 0 {
				gestures[i].interrupt(now, false)
				held[i] = pressed
				continue
			}
			if len(keys) > 0 && !(len(keys) == 1 && pressed) {
				typing := slices.ContainsFunc(keys, func(key string) bool {
					switch key {
					case "shift", "ctrl", "alt", "meta", "escape", "tab":
						return false
					default:
						return true
					}
				})
				gestures[i].interrupt(now, typing)
			} else if pressed != held[i] && gestures[i].tap(pressed, false, now) {
				cx.Untrack(func() { w.runModifierAction(key) })
			}
			held[i] = pressed
		}
	})
}
