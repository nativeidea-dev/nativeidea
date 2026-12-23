package workbench

import (
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (b *buffer) isSystemReadOnly() bool {
	return b != nil && ((b.disk != nil && b.disk.ReadOnly) || (b.virtualDoc != nil && b.virtualDoc.readOnly))
}

func (b *buffer) isReadOnly() bool {
	if b == nil {
		return false
	}
	if b.isSystemReadOnly() {
		return true
	}
	return b.userReadOnly != nil && b.userReadOnly.Get()
}

func (b *buffer) effectiveIndentStyle() codeStyleLanguage {
	if b == nil {
		return defaultCodeStyleLanguage(false, 4)
	}
	if b.indentOverride != nil {
		if override := b.indentOverride.Get(); override != nil {
			return *override
		}
	}
	if b.owner == nil {
		return defaultCodeStyleLanguage(false, 4)
	}
	return b.owner.codeStyleForFile(b.fileType)
}

func (w *workbench) lineSeparatorStatus(cx *core.Scope, b *buffer) core.Node {
	tr := locales.For(cx)
	label := func() string {
		s := b.endings.Get()
		if s == "Mixed" {
			return locales.MixedEndings(cx)
		}
		if s == "" {
			return "LF"
		}
		return s
	}
	button := base.Button{
		TestID:    "line-ending.status",
		LabelFunc: tr.StatusLineSeparator,
		Tooltip:   core.Text{ContentFunc: tr.StatusLineSeparator},
		StyleFunc: func() core.Style { return statusBarButtonStyle(cx, w.metrics().status) },
		Children:  []core.Node{core.Text{TestID: "line-ending", ContentFunc: label, StyleFunc: func() core.Style { return w.textStyle(labelSize) }}},
	}
	return core.Func(func(cx *core.Scope) core.Node {
		menu := newPopupMenu(cx)
		return menu.anchorButton(cx, button, func() []contextMenuItem {
			current := b.endings.Get()
			readOnly := b.isReadOnly()
			options := []struct {
				id    string
				label string
			}{
				{id: "LF", label: tr.LineSeparatorLF()},
				{id: "CRLF", label: tr.LineSeparatorCRLF()},
				{id: "CR", label: tr.LineSeparatorCR()},
			}
			items := make([]contextMenuItem, 0, len(options))
			for _, opt := range options {
				sep := opt.id
				items = append(items, contextMenuItem{
					label:     opt.label,
					checkable: true,
					radio:     true,
					checked:   current == sep,
					disabled:  readOnly || current == sep,
					run:       func() { w.setBufferLineSeparator(b, sep) },
				})
			}
			return items
		}, core.Overlay{Placement: core.PlaceTop, Align: core.AlignEnd, Offset: 4})
	})
}

func (w *workbench) setBufferLineSeparator(b *buffer, separator string) {
	if b == nil || w.active.Get() != b || b.isReadOnly() {
		return
	}
	if separator != "LF" && separator != "CRLF" && separator != "CR" {
		return
	}
	if b.endings.Get() == separator {
		return
	}
	b.lineSeparatorOverride = separator
	b.endings.Set(separator)
	if b.disk == nil || b.disk.LineEndings != separator {
		b.dirty.Set(true)
	}
	b.message.Set("")
}

func (w *workbench) indentationStatus(cx *core.Scope, b *buffer) core.Node {
	tr := locales.For(cx)
	label := func() string {
		style := b.effectiveIndentStyle()
		width := strconv.Itoa(max(1, style.TabSize))
		if style.UseTab {
			return tr.EditorTabsIndent(width)
		}
		return tr.EditorSpaces(width)
	}
	button := base.Button{
		TestID:    "editor-indentation.status",
		LabelFunc: tr.StatusIndentation,
		Tooltip:   core.Text{ContentFunc: tr.StatusIndentation},
		StyleFunc: func() core.Style { return statusBarButtonStyle(cx, w.metrics().status) },
		Children:  []core.Node{core.Text{TestID: "editor-indentation", ContentFunc: label, StyleFunc: func() core.Style { return w.textStyle(labelSize) }}},
	}
	return core.Func(func(cx *core.Scope) core.Node {
		menu := newPopupMenu(cx)
		return menu.anchorButton(cx, button, func() []contextMenuItem {
			style := b.effectiveIndentStyle()
			readOnly := b.isReadOnly()
			lang := editorLanguage(b.fileType)
			configLabel := tr.ConfigureIndents()
			configPage := codeStyleGeneralPage
			if slices.Contains(codeStyleLanguageIDs, lang) {
				configLabel = tr.ConfigureIndentsForLanguage(codeStyleLanguageLabel(tr, lang)())
				configPage = codeStyleLanguagePagePrefix + lang
			}
			items := []contextMenuItem{
				{
					label:     tr.IndentUsingSpaces(),
					checkable: true,
					radio:     true,
					checked:   !style.UseTab,
					run:       func() { w.setBufferIndent(b, false, style.TabSize) },
				},
				{
					label:     tr.IndentUsingTabs(),
					checkable: true,
					radio:     true,
					checked:   style.UseTab,
					run:       func() { w.setBufferIndent(b, true, style.TabSize) },
				},
				{},
			}
			for _, size := range []int{2, 4, 8} {
				sz := size
				items = append(items, contextMenuItem{
					label:     tr.IndentSizeOption(strconv.Itoa(sz)),
					checkable: true,
					radio:     true,
					checked:   style.TabSize == sz,
					run:       func() { w.setBufferIndent(b, style.UseTab, sz) },
				})
			}
			items = append(items,
				contextMenuItem{},
				contextMenuItem{
					label:    tr.ConvertIndentsToSpaces(),
					disabled: readOnly,
					run:      func() { w.convertBufferIndents(b, false) },
				},
				contextMenuItem{
					label:    tr.ConvertIndentsToTabs(),
					disabled: readOnly,
					run:      func() { w.convertBufferIndents(b, true) },
				},
				contextMenuItem{},
				contextMenuItem{
					label: configLabel,
					icon:  icons.Settings,
					run:   func() { w.showSettingsPage(configPage) },
				},
			)
			return items
		}, core.Overlay{Placement: core.PlaceTop, Align: core.AlignEnd, Offset: 4})
	})
}

func (w *workbench) setBufferIndent(b *buffer, useTab bool, tabSize int) {
	if b == nil {
		return
	}
	if tabSize < 1 {
		tabSize = 4
	}
	next := b.effectiveIndentStyle()
	next.UseTab = useTab
	next.TabSize = tabSize
	next.IndentSize = tabSize
	if b.indentOverride == nil {
		b.indentOverride = core.NewSignal[*codeStyleLanguage](w.cx, &next)
	} else {
		b.indentOverride.Set(&next)
	}
	w.refreshEditorTabs(func(tab *buffer) bool { return tab.document == b.document })
	w.cx.Post(w.focusActiveEditor)
}

func (w *workbench) convertBufferIndents(b *buffer, toTabs bool) {
	if b == nil || w.active.Get() != b || b.isReadOnly() || b.input != nil {
		return
	}
	style := b.effectiveIndentStyle()
	tabSize := max(1, style.TabSize)
	converted := convertLeadingIndents(b.text, tabSize, toTabs)
	if converted != b.text {
		owner := b.undoOwner
		if owner == nil || owner.owner.disposed {
			owner = b
		}
		owner.ref.Edit([]baseeditor.Edit{editorReplacement(b.text, converted)})
	}
	w.setBufferIndent(b, toTabs, tabSize)
}

func convertLeadingIndents(text string, tabSize int, toTabs bool) string {
	if tabSize < 1 {
		tabSize = 4
	}
	lines := strings.Split(text, "\n")
	changed := false
	for i, line := range lines {
		leadingEnd := 0
		for leadingEnd < len(line) && (line[leadingEnd] == ' ' || line[leadingEnd] == '\t') {
			leadingEnd++
		}
		if leadingEnd == 0 {
			continue
		}
		prefix := line[:leadingEnd]
		columns := 0
		for j := 0; j < len(prefix); j++ {
			if prefix[j] == '\t' {
				columns += tabSize - (columns % tabSize)
			} else {
				columns++
			}
		}
		var nextPrefix string
		if toTabs {
			nextPrefix = strings.Repeat("\t", columns/tabSize) + strings.Repeat(" ", columns%tabSize)
		} else {
			nextPrefix = strings.Repeat(" ", columns)
		}
		if nextPrefix != prefix {
			lines[i] = nextPrefix + line[leadingEnd:]
			changed = true
		}
	}
	if !changed {
		return text
	}
	return strings.Join(lines, "\n")
}

func (w *workbench) readOnlyStatus(cx *core.Scope, b *buffer) core.Node {
	tr := locales.For(cx)
	label := func() string {
		if b.isReadOnly() {
			return tr.FileReadOnly()
		}
		return tr.EditorFileWritable()
	}
	tooltip := func() string {
		if b.isSystemReadOnly() {
			return tr.StatusReadOnlySystem()
		}
		if b.isReadOnly() {
			return tr.StatusMakeWritable()
		}
		return tr.StatusMakeReadOnly()
	}
	icon := func() icons.Name {
		if b.isReadOnly() {
			return icons.Lock
		}
		return icons.Unlock
	}
	return base.Button{
		TestID:    "editor-file-access",
		LabelFunc: label,
		Tooltip:   core.Text{ContentFunc: tooltip},
		Disabled:  b.isSystemReadOnly,
		OnPress:   func(core.PressEvent) { w.toggleBufferReadOnly(b) },
		StyleFunc: func() core.Style {
			s := statusBarButtonStyle(cx, w.metrics().status)
			s.Padding = core.Symmetric(0, 5)
			if b.isReadOnly() {
				s.Color = role(cx, "warning")()
			}
			return s
		},
		Children: []core.Node{icons.ViewOf(icon, 14, ui.Inherited)},
	}
}

func (w *workbench) toggleBufferReadOnly(b *buffer) {
	if b == nil || b.isSystemReadOnly() {
		return
	}
	if b.userReadOnly == nil {
		b.userReadOnly = core.NewSignal(w.cx, true)
	} else {
		b.userReadOnly.Set(!b.userReadOnly.Get())
	}
	w.refreshEditorTabs(func(tab *buffer) bool { return tab.document == b.document })
	w.cx.Post(w.focusActiveEditor)
}
