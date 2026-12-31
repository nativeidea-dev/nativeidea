package workbench

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

type exitPreferences struct {
	Confirm, CloseWithoutWelcome, CloseTabs bool
}

type exitPrompt struct {
	answer func(bool)
}

func (w *workbench) joinWorkbenchWindows(parent *workbench) {
	w.windowOwner, w.worktreeWindows = parent.windowOwner, parent.worktreeWindows
	w.goCache, w.goCacheRoot = parent.goCache, parent.goCacheRoot
	w.workbenches = parent.workbenches
	*w.workbenches = append(*w.workbenches, w)
}

func (w *workbench) installWindowCloseHandlers() {
	cx := w.cx
	w.workbenches = &[]*workbench{w}
	cx.Cleanup(func() {
		w.disposed = true
		w.disposedAtomic.Store(true)
		if w.consoleLinkCancel != nil {
			w.consoleLinkCancel()
			w.consoleLinkCancel = nil
		}
		w.clearStatusMessage()
		w.disposeAllProjectTabs()
		*w.workbenches = slices.DeleteFunc(*w.workbenches, func(other *workbench) bool { return other == w })
	})
	win := cx.CurrentWindow()
	win.OnClosing(cx, func(event *core.WindowClosing) {
		last := len(*w.workbenches) == 1
		hasSession := w.project.Get() != nil || w.lightEdit.Get()
		prefs := w.exitPreferences.Get()
		showWelcome := last && hasSession && !w.auxiliaryEditor && !prefs.CloseWithoutWelcome
		confirm := last && prefs.Confirm && !showWelcome
		buffers := w.allWindowBuffers()
		if !showWelcome && !confirm && !w.closing.Get() && !w.confirming && !hasPendingChanges(buffers) {
			w.saveAllClosingEditorSessions()
			return
		}
		event.Cancel()
		proceed := func(ok bool) {
			if !ok {
				return
			}
			w.guardClose(w.allWindowBuffers(), func(ok bool) {
				if ok {
					if showWelcome {
						w.leaveAllProjects()
					} else {
						w.saveAllClosingEditorSessions()
						win.Close()
					}
				}
			})
		}
		if confirm {
			w.confirmExit(proceed)
		} else {
			proceed(true)
		}
	})
	desktop.OnQuitRequest(cx, func(q *desktop.QuitRequest) {
		if q.Forced() {
			w.saveAllClosingEditorSessions()
			return
		}
		windows := slices.Clone(*w.workbenches)
		prompt := w
		for _, candidate := range windows {
			if candidate.cx.Env().Lifecycle() == core.LifecycleActive {
				prompt = candidate
				break
			}
		}
		reply := q.Defer()
		proceed := func(ok bool) {
			if !ok {
				reply(false)
				return
			}
			guardWorkbenches(windows, func(ok bool) {
				if ok {
					for _, window := range windows {
						if !window.cx.CurrentWindow().Closed() {
							window.saveAllClosingEditorSessions()
						}
					}
				}
				reply(ok)
			})
		}
		restartingForUpdate := false
		for _, candidate := range windows {
			if candidate.updateSession != nil && candidate.updateSession.restartingForUpdate {
				candidate.updateSession.restartingForUpdate = false
				restartingForUpdate = true
			}
		}
		if prompt.exitPreferences.Get().Confirm && !restartingForUpdate {
			prompt.confirmExit(proceed)
		} else {
			proceed(true)
		}
	})
}

func guardWorkbenches(windows []*workbench, done func(bool)) {
	for i, w := range windows {
		win := w.cx.CurrentWindow()
		if win.Closed() {
			continue
		}
		if w.closing.Get() || w.confirming {
			done(false)
			return
		}
		buffers := w.allWindowBuffers()
		if !hasPendingChanges(buffers) {
			continue
		}
		win.Focus()
		w.guardCloseDocuments(buffers, false, func(ok bool) {
			if ok {
				guardWorkbenches(windows[i+1:], done)
			} else {
				done(false)
			}
		})
		return
	}
	done(true)
}

func (w *workbench) confirmExit(answer func(bool)) {
	if w.confirming || w.closing.Get() {
		answer(false)
		return
	}
	w.cx.CurrentWindow().Focus()
	w.confirming = true
	w.exitPrompt.Set(&exitPrompt{answer: answer})
}

func (w *workbench) exitConfirmationView(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { return w.exitPrompt.Get() != nil }, Then: func(cx *core.Scope) core.Node {
		tr := locales.For(cx)
		prompt := w.exitPrompt.Get()
		remember := core.NewSignal(cx, false)
		finish := func(ok bool) {
			if w.exitPrompt.Get() != prompt {
				return
			}
			w.exitPrompt.Set(nil)
			w.confirming = false
			if ok && remember.Get() {
				w.storeSetting(w.exitPreferences.Update(func(p exitPreferences) exitPreferences { p.Confirm = false; return p }))
			}
			prompt.answer(ok)
		}
		cancel := func() { finish(false) }
		accept := func() { finish(true) }
		dialog := centeredDialog(cx, 460)
		dialog.TestID, dialog.LabelFunc = "exit.confirmation", tr.SettingsExitTitle
		dialog.Open = func() bool { return w.exitPrompt.Get() == prompt }
		dialog.OnCancel, dialog.OnConfirm = cancel, accept
		dialog.Children = []core.Node{
			core.View{Style: core.Style{Padding: core.All(20), Gap: 12}, Children: []core.Node{
				core.Text{Role: core.RoleHeader, ContentFunc: tr.SettingsExitTitle, Style: core.Style{FontWeight: ui.Semibold}},
				core.Text{ContentFunc: tr.SettingsExitMessage},
				welcomeCheckbox(cx, "exit.remember", tr.SettingsDoNotAskAgain, remember.Get, remember.Set),
				core.View{Style: row.Merge(core.Style{Gap: 12, JustifyContent: core.JustifyEnd}), Children: []core.Node{
					recentRemovalButton(cx, "exit.cancel", tr.Cancel, cancel, false),
					recentRemovalButton(cx, "exit.confirm", tr.SettingsExit, accept, true),
				}},
			}},
		}
		return dialog
	}}
}
