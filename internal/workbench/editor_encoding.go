package workbench

import (
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) editorEncodingStatus(cx *core.Scope, b *buffer) core.Node {
	tr := locales.For(cx)
	encodingName := func() string {
		name, hasBOM := b.encoding, b.hasBOM
		if b.disk != nil {
			name, hasBOM = b.disk.Encoding, b.disk.HasBOM
		}
		label := workspace.FileEncodingLabel(name)
		if hasBOM {
			label += " BOM"
		}
		return label
	}
	button := base.Button{TestID: "editor-encoding.status", LabelFunc: tr.FileEncoding,
		Tooltip:   core.Text{ContentFunc: tr.FileEncoding},
		StyleFunc: func() core.Style { return statusBarButtonStyle(cx, w.metrics().status) },
		Children:  []core.Node{core.Text{ContentFunc: encodingName, StyleFunc: func() core.Style { return w.textStyle(labelSize) }}}}
	return core.Func(func(cx *core.Scope) core.Node {
		menu := newPopupMenu(cx)
		return menu.anchorButton(cx, button, func() []contextMenuItem {
			current := strings.TrimSuffix(encodingName(), " BOM")
			items := make([]contextMenuItem, 0, len(workspace.FileEncodings())+4)
			canReload := b.disk != nil && !b.dirty.Get() && !b.saving.Get()
			canConvert := !b.isReadOnly() && (b.disk == nil || b.disk.CanWrite())
			for _, option := range workspace.FileEncodings() {
				name := option.ID
				items = append(items, contextMenuItem{label: option.Label, checkable: true, checked: current == option.Label,
					disabled: current == option.Label || !canReload && !canConvert,
					run:      func() { w.confirmFileEncodingChange(b, name) }})
			}
			documentWritable := !b.isReadOnly() && (b.disk == nil || b.disk.CanWrite())
			if current == "UTF-8" && !b.nativeToASCII && documentWritable {
				items = append(items, contextMenuItem{})
				if b.disk != nil {
					if b.disk.HasBOM {
						items = append(items, contextMenuItem{label: tr.RemoveUTF8BOM(), run: func() { w.changeEditorBOM(b, false) }})
					} else {
						items = append(items, contextMenuItem{label: tr.AddUTF8BOM(), run: func() { w.changeEditorBOM(b, true) }})
					}
				} else if b.hasBOM {
					items = append(items, contextMenuItem{label: tr.RemoveUTF8BOM(), run: func() { w.changeEditorBOM(b, false) }})
				} else {
					items = append(items, contextMenuItem{label: tr.AddUTF8BOM(), run: func() { w.changeEditorBOM(b, true) }})
				}
			}
			items = append(items, contextMenuItem{}, contextMenuItem{
				label: tr.FileEncodingSettingsAction(), icon: icons.Settings,
				run: func() { w.showSettingsPage(fileEncodingsSettingsPage) },
			})
			return items
		}, core.Overlay{Placement: core.PlaceTop, Align: core.AlignEnd, Offset: 4})
	})
}

func (w *workbench) confirmFileEncodingChange(b *buffer, encodingName string) {
	if b == nil || w.active.Get() != b || b.input != nil || b.composing.Get() {
		return
	}
	tree, version, path := w.project.Get(), b.version.Get(), b.path.Get()
	canReload := b.disk != nil && !b.dirty.Get()
	canConvert := !b.isReadOnly() && (b.disk == nil || b.disk.CanWrite())
	if !canReload && !canConvert {
		return
	}
	tr := locales.For(w.cx)
	label := workspace.FileEncodingLabel(encodingName)
	actions := []core.AlertAction{{Label: tr.Cancel(), Role: core.AlertCancel}}
	reloadIndex, convertIndex := -1, -1
	if canReload {
		reloadIndex = len(actions)
		actions = append(actions, core.AlertAction{Label: tr.ReloadWithEncoding()})
	}
	if canConvert {
		convertIndex = len(actions)
		actions = append(actions, core.AlertAction{Label: tr.ConvertToEncoding()})
	}
	w.openAlertDialog(core.AlertConfig{Title: tr.ChangeFileEncoding(), Message: tr.FileEncodingTarget(label), Cancelable: true, Actions: actions}, func(choice int) {
		if tree != w.project.Get() || w.active.Get() != b || b.version.Get() != version || b.path.Get() != path || w.settings != nil {
			return
		}
		switch choice {
		case reloadIndex:
			w.reloadEditorWithEncoding(tree, b, encodingName, version, path)
		case convertIndex:
			w.convertEditorEncoding(b, encodingName)
		}
	})
}

func (w *workbench) reloadEditorWithEncoding(tree *projectTree, b *buffer, encodingName string, version uint64, path string) {
	baseline := b.disk
	if baseline == nil || b.dirty.Get() || b.saving.Get() {
		return
	}
	go func() {
		next, err := baseline.ReloadWithEncoding(encodingName)
		w.cx.Post(func() {
			if w.project.Get() != tree || w.active.Get() != b || b.version.Get() != version || b.path.Get() != path || b.disk != baseline || w.closing.Get() {
				return
			}
			if err != nil {
				b.message.Set(locales.OpenFileFailed(w.cx, filepath.Base(path), w.reason(err)))
				return
			}
			open := w.allTabs()
			w.useDiskVersion(b.document, open, next, false)
		})
	}()
}

func (w *workbench) convertEditorEncoding(b *buffer, encodingName string) {
	if b == nil || w.active.Get() != b || b.isReadOnly() || b.disk != nil && !b.disk.CanWrite() {
		return
	}
	if b.disk == nil {
		if _, ok := workspace.CanonicalFileEncoding(encodingName); !ok {
			return
		}
		b.encoding = encodingName
		if encodingName != "utf-8" && encodingName != "utf-16le" && encodingName != "utf-16be" {
			b.hasBOM = false
		}
	} else {
		next, err := b.disk.WithEncoding(encodingName)
		if err != nil {
			w.fileError.Set(w.reason(err))
			return
		}
		b.disk = next
		b.encoding, b.hasBOM = next.Encoding, next.HasBOM
	}
	b.dirty.Set(true)
	b.reload.Update(func(n uint64) uint64 { return n + 1 })
	b.message.Set("")
}

func (w *workbench) changeEditorBOM(b *buffer, hasBOM bool) {
	if b == nil || w.active.Get() != b || b.isReadOnly() || b.encoding != "utf-8" && (b.disk == nil || b.disk.Encoding != "utf-8") {
		return
	}
	if b.disk != nil {
		next, err := b.disk.WithBOM(hasBOM)
		if err != nil {
			b.message.Set(locales.CannotChangeUTF8BOM(w.cx))
			return
		}
		b.disk = next
		b.hasBOM = next.HasBOM
	} else {
		b.hasBOM = hasBOM
	}
	b.dirty.Set(true)
	b.reload.Update(func(n uint64) uint64 { return n + 1 })
	b.message.Set("")
}
