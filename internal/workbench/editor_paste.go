package workbench

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) pasteEditorClipboard(cx *core.Scope, tab *buffer, paste func(core.PasteEvent)) {
	if tab != w.active.Get() || tab.isReadOnly() || tab.composing.Get() || w.openDialog.Get() != "" || w.settings != nil {
		return
	}
	path, version := tab.path.Get(), tab.version.Get()
	selections := tab.ref.Selections()
	current := func() bool {
		return w.active.Get() == tab && !tab.isReadOnly() && tab.path.Get() == path && tab.version.Get() == version &&
			!tab.composing.Get() && w.openDialog.Get() == "" && w.settings == nil && slices.Equal(selections, tab.ref.Selections())
	}
	text := func() {
		cx.ReadClipboard(func(value string) {
			if current() && value != "" {
				paste(core.PasteEvent{Text: value})
			}
		})
	}
	if tab.markdown == nil {
		text()
		return
	}
	cx.ReadClipboardFiles(func(uris []string) {
		if !current() {
			return
		}
		if fileDropImages(uris) {
			paste(core.PasteEvent{URIs: uris})
			return
		}
		cx.ReadClipboardImage(func(image core.ClipboardImage, ok bool, err error) {
			if !current() {
				return
			}
			switch {
			case err != nil:
				tab.message.Set(locales.MarkdownImageImportFailed(w.cx, w.reason(err)))
			case ok:
				paste(core.PasteEvent{Files: []core.PastedFile{{MIME: "image/png", Data: image.PNG}}})
			default:
				text()
			}
		})
	})
}
