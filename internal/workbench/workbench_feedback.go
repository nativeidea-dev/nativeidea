package workbench

import (
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const statusMessageTimeout = 6 * time.Second

// showStatusMessage displays a non-layout-shifting transient message in the
// bottom status bar and clears it automatically after statusMessageTimeout or
// on the next edit, tab change, or navigation action.
func (w *workbench) showStatusMessage(message string) {
	if w.statusMessageTimer != nil {
		w.statusMessageTimer()
		w.statusMessageTimer = nil
	}
	w.statusMessageSeq++
	seq := w.statusMessageSeq
	message = strings.TrimSpace(message)
	w.statusMessage.Set(message)
	if message == "" || w.disposed {
		return
	}
	w.cx.Run(func() {
		w.statusMessageTimer = w.cx.AfterFunc(statusMessageTimeout, func() {
			if w.disposed || w.statusMessageSeq != seq {
				return
			}
			w.statusMessageTimer = nil
			w.statusMessage.Set("")
		})
	})
}

func (w *workbench) clearStatusMessage() {
	if w.statusMessageTimer != nil {
		w.statusMessageTimer()
		w.statusMessageTimer = nil
	}
	w.statusMessageSeq++
	if w.statusMessage.GetUntracked() != "" {
		w.statusMessage.Set("")
	}
}

// showWorkbenchError surfaces an operational error through a non-layout-shifting
// bottom-right notification balloon (deduplicated against active balloons) and
// logs it to the active project's Notifications timeline when a project is open.
// In LightEdit and detached editor windows (where w.project is nil), it uses
// w.windowNotifications so errors remain visible without adding any top banner.
func (w *workbench) showWorkbenchError(title, body string) {
	body = strings.TrimSpace(body)
	if body == "" {
		return
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = locales.TestError(w.cx)
	}
	if tree := w.project.Get(); tree != nil {
		w.notifyErrorDedup(tree, notificationSystem, title, body)
		return
	}
	w.notifyWindowErrorDedup(title, body)
}

func (w *workbench) notifyErrorDedup(tree *projectTree, group notificationGroup, title, body string) uint64 {
	if tree == nil || w.project.Get() != tree {
		return 0
	}
	for _, item := range tree.notifications.items.Get() {
		if item.balloon && item.group == group && item.icon == icons.Error && item.title == title && item.body == body {
			return item.id
		}
	}
	return w.notifyGroup(tree, group, icons.Error, title, body)
}

func (w *workbench) notifyWindowErrorDedup(title, body string) uint64 {
	if w.windowNotifications == nil {
		return 0
	}
	for _, item := range w.windowNotifications.items.Get() {
		if item.balloon && item.group == notificationSystem && item.icon == icons.Error && item.title == title && item.body == body {
			return item.id
		}
	}
	prefs := w.notificationPreferences.Get()
	groupPrefs := prefs.group(notificationSystem)
	if prefs.HideBalloons || groupPrefs.Popup == notificationSilent {
		return 0
	}
	w.windowNotifications.nextID++
	id := w.windowNotifications.nextID
	note := notification{
		id:      id,
		group:   notificationSystem,
		title:   title,
		body:    body,
		time:    w.cx.WallTime(),
		icon:    icons.Error,
		balloon: true,
		log:     false,
		sticky:  true,
		timeout: 5 * time.Minute,
	}
	w.windowNotifications.items.Update(func(old []notification) []notification {
		return append([]notification{note}, old[:min(len(old), 19)]...)
	})
	return id
}

// reportFolderError shows open-project failures inline on the Welcome screen
// (where there is no editor tab bar) and routes runtime errors in open project
// or LightEdit windows to a non-layout-shifting bottom-right notification balloon.
func (w *workbench) reportFolderError(body string) {
	body = strings.TrimSpace(body)
	if body == "" {
		w.clearFolderError()
		return
	}
	if w.project.Get() == nil && !w.lightEdit.Get() {
		w.folderError.Set(body)
		return
	}
	w.clearFolderError()
	w.showWorkbenchError("", body)
}

func (w *workbench) clearFolderError() {
	if w.folderError.GetUntracked() != "" {
		w.folderError.Set("")
	}
}

func (w *workbench) clearWindowNotifications() {
	if w.windowNotifications != nil && len(w.windowNotifications.items.GetUntracked()) > 0 {
		w.windowNotifications.items.Set(nil)
	}
}
