package workbench

import (
	"time"

	"github.com/ebitengine/purego/objc"
	"github.com/nsgo-dev/nsgo/core"
)

// The editor's text field owns hardware keys while focused. AppKit's
// local monitor sees modifier-only gestures in that field and leaves all
// events available to the native input control and NSGo.
func observeNativeModifierTaps(cx *core.Scope, activate func(key, title string)) bool {
	eventClass := objc.ID(objc.GetClass("NSEvent"))
	if cx.Env().OS() != core.OSMacOS || eventClass == 0 {
		return false
	}
	ctx := cx.Context()
	sel := objc.RegisterName
	onMain := func(fn func()) {
		task := objc.NewBlock(func(objc.Block) { fn() })
		objc.ID(objc.GetClass("NSOperationQueue")).Send(sel("mainQueue")).Send(sel("addOperationWithBlock:"), task)
		task.Release()
	}
	var monitor objc.ID
	onMain(func() {
		if ctx.Err() != nil {
			return
		}
		const (
			leftDown      = 1
			rightDown     = 3
			keyDown       = 10
			flagsChanged  = 12
			otherDown     = 25
			shiftFlag     = 1 << 17
			controlFlag   = 1 << 18
			modifierFlags = shiftFlag | controlFlag | 1<<19 | 1<<20
		)
		var shift, control modifierTap
		var previousWindow objc.ID
		reset := func(now time.Time, typing bool) {
			shift.interrupt(now, typing)
			control.interrupt(now, typing)
		}
		handler := objc.NewBlock(func(_ objc.Block, event objc.ID) objc.ID {
			window := event.Send(sel("window"))
			if window != previousWindow {
				reset(time.Now(), false)
				previousWindow = window
			}
			if window == 0 || ctx.Err() != nil || !objc.Send[bool](window, sel("isKeyWindow")) {
				return event
			}
			now := time.Now()
			switch objc.Send[uint](event, sel("type")) {
			case flagsChanged:
				code := objc.Send[uint16](event, sel("keyCode"))
				flags := objc.Send[uint](event, sel("modifierFlags"))
				var key string
				switch code {
				case 56, 60:
					control.interrupt(now, false)
					if shift.tap(flags&shiftFlag != 0, flags&(modifierFlags^shiftFlag) != 0, now) {
						key = "shift"
					}
				case 59, 62:
					shift.interrupt(now, false)
					if control.tap(flags&controlFlag != 0, flags&(modifierFlags^controlFlag) != 0, now) {
						key = "ctrl"
					}
				default:
					reset(now, false)
					return event
				}
				if key != "" {
					title := objc.Send[string](window.Send(sel("title")), sel("UTF8String"))
					activate(key, title)
				}
			case keyDown:
				code := objc.Send[uint16](event, sel("keyCode"))
				reset(now, code != 48 && code != 53)
			default:
				reset(now, false)
			}
			return event
		})
		mask := uint64(1<<leftDown | 1<<rightDown | 1<<keyDown | 1<<flagsChanged | 1<<otherDown)
		monitor = eventClass.Send(sel("addLocalMonitorForEventsMatchingMask:handler:"), mask, handler).Send(sel("retain"))
		handler.Release()
	})
	cx.Cleanup(func() {
		onMain(func() {
			if monitor != 0 {
				eventClass.Send(sel("removeMonitor:"), monitor)
				monitor.Send(sel("release"))
				monitor = 0
			}
		})
	})
	return true
}
