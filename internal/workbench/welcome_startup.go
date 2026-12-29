package workbench

import (
	"path/filepath"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) reopenStartupProject() {
	path := w.startupProject.Get()
	if path == "" || !w.reopenLastProject.Get() {
		return
	}
	w.storeSetting(w.startupProject.Set(""))
	w.openingStartupProject.Set(path)
	w.openProject(path)
}

func (w *workbench) startupProjectView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	status := func() string { return tr.WelcomeOpeningProject(filepath.Base(w.openingStartupProject.Get())) }
	return core.View{TestID: "welcome-reopening", Style: fill.Merge(core.Style{Background: core.ColorSurface}), Children: []core.Node{
		w.titlebar(cx, core.Text{ContentFunc: tr.Welcome}),
		core.View{Style: fill.Merge(center).Merge(core.Style{Gap: 14, Padding: core.Edges{Bottom: 38}}), Children: []core.Node{
			core.View{Role: core.RoleStatus, Style: row.Merge(core.Style{Gap: 10}), Children: []core.Node{
				w.busySpinner(cx, 16, status), core.Text{ContentFunc: status},
			}},
			ui.Button{TestID: "welcome.reopen-cancel", Text: tr.Cancel(), Variant: ui.ButtonOutline, OnPress: func() {
				w.projectRequest++
				w.clearProjectOpening()
			}},
		}},
	}}
}
