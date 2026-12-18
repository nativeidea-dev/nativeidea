package workbench

import (
	"path/filepath"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

type projectOpenPolicy string

const (
	openProjectAsk     projectOpenPolicy = "ask"
	openProjectNew     projectOpenPolicy = "new"
	openProjectTab     projectOpenPolicy = "tab"
	openProjectCurrent projectOpenPolicy = "same"
)

type projectOpenPrompt struct {
	name           string
	here, new, tab func()
	cancel         func()
	invoker        *core.Ref
}

func (w *workbench) routeProjectOpen(path string, here, newWindow func(), onCancel ...func()) {
	w.routeProjectOpenWithTab(path, here, newWindow, nil, onCancel...)
}

func (w *workbench) routeProjectOpenWithTab(path string, here, newWindow, newTab func(), onCancel ...func()) {
	switch w.projectOpenPolicy.Get() {
	case openProjectCurrent:
		here()
	case openProjectNew:
		newWindow()
	case openProjectTab:
		if newTab != nil {
			newTab()
		} else {
			newWindow()
		}
	default:
		w.confirming = true
		prompt := &projectOpenPrompt{name: filepath.Base(path), here: here, new: newWindow, tab: newTab, invoker: core.FocusedRef(w.cx)}
		if len(onCancel) != 0 {
			prompt.cancel = onCancel[0]
		}
		w.projectOpenPrompt.Set(prompt)
	}
}

func (w *workbench) projectOpenPromptView(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { return w.projectOpenPrompt.Get() != nil }, Then: func(cx *core.Scope) core.Node {
		tr := locales.For(cx)
		p := w.projectOpenPrompt.Get()
		remember := core.NewSignal(cx, false)
		finish := func(choice projectOpenPolicy) {
			if w.projectOpenPrompt.Get() != p {
				return
			}
			w.projectOpenPrompt.Set(nil)
			w.confirming = false
			if choice == openProjectAsk && p.cancel != nil {
				p.cancel()
			}
			if choice != openProjectAsk && remember.Get() {
				w.storeSetting(w.projectOpenPolicy.Set(choice))
			}
			switch choice {
			case openProjectCurrent:
				p.here()
			case openProjectNew:
				p.new()
			case openProjectTab:
				if p.tab != nil {
					p.tab()
				} else {
					p.new()
				}
			default:
				w.clearProjectOpening()
				if p.invoker != nil {
					p.invoker.Focus()
				}
			}
		}
		cancel := func() { finish(openProjectAsk) }
		accept := func() { finish(openProjectCurrent) }
		buttons := []core.Node{
			recentRemovalButton(cx, "project.open.cancel", tr.Cancel, cancel, false),
			recentRemovalButton(cx, "project.open.new", tr.SettingsOpenNewWindow, func() { finish(openProjectNew) }, false),
		}
		if p.tab != nil {
			buttons = append(buttons, recentRemovalButton(cx, "project.open.tab", tr.SettingsOpenNewTab, func() { finish(openProjectTab) }, false))
		}
		buttons = append(buttons, recentRemovalButton(cx, "project.open.current", tr.SettingsOpenCurrentWindow, accept, true))
		dialog := centeredDialog(cx, 520)
		dialog.TestID, dialog.LabelFunc = "project.open.prompt", tr.SettingsOpenProjectTitle
		dialog.Open = func() bool { return w.projectOpenPrompt.Get() == p }
		dialog.OnCancel, dialog.OnConfirm = cancel, accept
		dialog.Children = []core.Node{
			core.View{Style: core.Style{Padding: core.All(20), Gap: 12}, Children: []core.Node{
				core.Text{ContentFunc: tr.SettingsOpenProjectTitle, Role: core.RoleHeader, Style: core.Style{FontWeight: ui.Semibold}},
				core.Text{Content: tr.SettingsOpenProjectQuestion(p.name)},
				welcomeCheckbox(cx, "project.open.remember", tr.SettingsDoNotAskAgain, remember.Get, remember.Set),
				core.View{Style: row.Merge(core.Style{Wrap: core.Wrap, Gap: 10, JustifyContent: core.JustifyEnd}), Children: buttons},
			}},
		}
		return dialog
	}}
}
