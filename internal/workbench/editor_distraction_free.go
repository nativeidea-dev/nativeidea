package workbench

import (
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const distractionFreeActionID = "editor.toggleZen"

func (w *workbench) distractionFreeAction() workbenchAction {
	return workbenchAction{
		id: distractionFreeActionID, menu: locales.Messages.ViewMenu,
		label: func(tr locales.Messages) string {
			if w.distractionFree.Get() {
				return tr.SettingsEditorExitDistractionFree()
			}
			return tr.SettingsEditorDistractionFree()
		},
		checked: w.distractionFree.Get,
		reason: func(tr locales.Messages) string {
			if w.project.Get() == nil && !w.lightEdit.Get() {
				return tr.RequiresProject()
			}
			return ""
		},
		run: func() {
			active := !w.distractionFree.Get()
			err := w.distractionFree.Set(active)
			w.storeSetting(err)
			if err != nil {
				return
			}
			tree := w.project.Get()
			if active && tree != nil {
				tr := locales.For(w.cx)
				w.notifyGroup(tree, notificationDistractionFree, icons.Info, tr.SettingsEditorDistractionTitle(), tr.SettingsEditorExitDistractionHint(),
					notificationAction{label: tr.SettingsEditorExitDistractionFree(), run: func() { w.runAction(distractionFreeActionID) }})
			}
			w.cx.Post(w.focusActiveEditor)
		},
	}
}
