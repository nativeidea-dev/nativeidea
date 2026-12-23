package workbench

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

// editorInput is an editor tab backed by project data such as a Git comparison.
type editorInput struct {
	key      string
	title    func(locales.Messages) string
	icon     glyph
	iconView func(*core.Scope) core.Node
	dirty    func() bool
	tooltip  func() string
	onClose  func()
	noReopen bool
	view     func(*core.Scope, *buffer) core.Node
	terminal *terminalTab
	// A draft input confirms discarding at the last close and has no
	// reopen entry. Its Apply operation is owned by the input.
	draftModified  func() bool
	discardTitle   func(locales.Messages) string
	discardMessage func(locales.Messages) string
}

func (w *workbench) openInput(input *editorInput) {
	w.openInputWithOptions(input, editorOpening{})
}

func (w *workbench) openInputWithOptions(input *editorInput, open editorOpening) {
	g := w.group.Get()
	find := func(b *buffer) bool { return b.input != nil && b.input.key == input.key }
	if i := slices.IndexFunc(g.tabs.Get(), find); i >= 0 {
		w.activateTab(g.tabs.Get()[i], !open.keepFocus)
		return
	}
	tabs := w.allTabs()
	if i := slices.IndexFunc(tabs, find); i >= 0 {
		w.insertTab(g, tabs[i].document, open)
		return
	}
	w.insertTab(g, w.inputDocument(input), open)
}

func (w *workbench) inputDocument(input *editorInput) *document {
	doc := w.newDocumentState("", "", "")
	doc.input = input
	return doc
}
