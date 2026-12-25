package workbench

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/fileandcodetemplates"
	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	selectLineAtCaretID       = "editor.selectLineAtCaret"
	swapSelectionBoundariesID = "editor.swapSelectionBoundaries"
	moveForwardParagraphID    = "editor.moveCaretForwardParagraph"
	moveBackwardParagraphID   = "editor.moveCaretBackwardParagraph"
	moveUpAndScrollID         = "editor.moveUpAndScroll"
	moveDownAndScrollID       = "editor.moveDownAndScroll"
	scrollUpAndMoveID         = "editor.scrollUpAndMove"
	scrollDownAndMoveID       = "editor.scrollDownAndMove"
	scrollToTopID             = "editor.scrollToTop"
	scrollToBottomID          = "editor.scrollToBottom"
	cutLineBackwardID         = "code.cutLineBackward"
	pasteFromHistoryID        = "code.pasteFromHistory"
	fileSaveAsID              = "file.saveAs"
	fileSaveAsTemplateID      = "file.saveAsTemplate"
	newScratchFromSelectionID = "file.newScratchFromSelection"
	rearrangeCodeID           = "code.rearrange"
)

const clipboardHistoryLimit = 20

func (w *workbench) recordClipboardHistory(text string) {
	if text == "" || w == nil || w.clipboardHistory == nil {
		return
	}
	w.clipboardHistory.Update(func(items []string) []string {
		next := make([]string, 0, min(len(items)+1, clipboardHistoryLimit))
		next = append(next, text)
		for _, item := range items {
			if item == text {
				continue
			}
			next = append(next, item)
			if len(next) >= clipboardHistoryLimit {
				break
			}
		}
		return next
	})
}

func (w *workbench) extendedEditorActions(
	projectRequired, editorRequired, editableRequired func(locales.Messages) string,
) actionCatalog {
	edit, file, code := locales.Messages.EditMenu, locales.Messages.FileMenu, locales.Messages.CodeMenu
	return actionCatalog{
		{
			id: selectLineAtCaretID, label: locales.Messages.EditorSelectLineAtCaret,
			menu: edit, editorOnly: true, reason: editorRequired,
			run: func() { w.selectLineAtCaret(w.active.Get()) },
		},
		{
			id: swapSelectionBoundariesID, label: locales.Messages.EditorSwapSelectionBoundaries,
			menu: edit, editorOnly: true, reason: editorRequired,
			run: func() { w.swapSelectionBoundaries(w.active.Get()) },
		},
		{
			id: moveForwardParagraphID, label: locales.Messages.EditorMoveForwardParagraph,
			menu: edit, editorOnly: true, reason: editorRequired,
			run: func() { w.moveCaretParagraph(w.active.Get(), 1) },
		},
		{
			id: moveBackwardParagraphID, label: locales.Messages.EditorMoveBackwardParagraph,
			menu: edit, editorOnly: true, reason: editorRequired,
			run: func() { w.moveCaretParagraph(w.active.Get(), -1) },
		},
		{
			id: moveUpAndScrollID, label: locales.Messages.EditorMoveUpAndScroll,
			menu: edit, editorOnly: true, reason: editorRequired,
			run: func() { w.moveAndScroll(w.active.Get(), -1) },
		},
		{
			id: moveDownAndScrollID, label: locales.Messages.EditorMoveDownAndScroll,
			menu: edit, editorOnly: true, reason: editorRequired,
			run: func() { w.moveAndScroll(w.active.Get(), 1) },
		},
		{
			id: scrollUpAndMoveID, label: locales.Messages.EditorScrollUpAndMove,
			menu: edit, editorOnly: true, reason: editorRequired,
			run: func() { w.scrollAndMoveIfNecessary(w.active.Get(), -1) },
		},
		{
			id: scrollDownAndMoveID, label: locales.Messages.EditorScrollDownAndMove,
			menu: edit, editorOnly: true, reason: editorRequired,
			run: func() { w.scrollAndMoveIfNecessary(w.active.Get(), 1) },
		},
		{
			id: scrollToTopID, label: locales.Messages.EditorScrollToTop,
			menu: edit, editorOnly: true, reason: editorRequired,
			run: func() { w.scrollToEdge(w.active.Get(), true) },
		},
		{
			id: scrollToBottomID, label: locales.Messages.EditorScrollToBottom,
			menu: edit, editorOnly: true, reason: editorRequired,
			run: func() { w.scrollToEdge(w.active.Get(), false) },
		},
		{
			id: cutLineBackwardID, label: locales.Messages.CodeCutLineBackward,
			menu: edit, editorOnly: true, reason: editableRequired,
			run: func() { w.cutLineBackward(w.active.Get()) },
		},
		{
			id: pasteFromHistoryID, label: locales.Messages.CodePasteFromHistory,
			menu: edit, shortcut: "mod+shift+v", keyWhen: core.KeyAlways, editorOnly: true,
			reason: editableRequired,
			run:    func() { w.openDialog.Set(pasteFromHistoryID) },
		},
		{
			id: fileSaveAsID, label: locales.Messages.FileSaveAs,
			menu: file, reason: editorRequired,
			run: func() { w.saveActiveAs(w.active.Get()) },
		},
		{
			id: fileSaveAsTemplateID, label: locales.Messages.FileSaveAsTemplate,
			menu: file, reason: editorRequired,
			run: func() { w.openDialog.Set(fileSaveAsTemplateID) },
		},
		{
			id: newScratchFromSelectionID, label: locales.Messages.FileNewScratchFromSelection,
			menu: file,
			reason: func(tr locales.Messages) string {
				if why := projectRequired(tr); why != "" {
					return why
				}
				return editorRequired(tr)
			},
			run: func() { w.newScratchFromSelection(w.active.Get()) },
		},
		{
			id: rearrangeCodeID, label: locales.Messages.CodeRearrange,
			menu: code, editorOnly: true, reason: editableRequired,
			run: func() { w.rearrangeActiveCode(w.active.Get()) },
		},
	}
}

func (w *workbench) selectLineAtCaret(b *buffer) {
	if b == nil {
		return
	}
	lines := strings.Split(b.text, "\n")
	if len(lines) == 0 {
		return
	}
	sels := b.ref.Selections()
	if len(sels) == 0 {
		sels = []editor.Selection{{Anchor: b.caret.Get(), Head: b.caret.Get()}}
	}
	next := make([]editor.Selection, len(sels))
	for i, sel := range sels {
		startLine := min(sel.Anchor.Line, sel.Head.Line)
		endLine := max(sel.Anchor.Line, sel.Head.Line)
		// If full line(s) already selected from col 0 to start of next line, extend by one line.
		if sel.Anchor.Column == 0 && sel.Head.Column == 0 && endLine > startLine && endLine < len(lines) {
			endLine++
		} else if endLine+1 < len(lines) {
			endLine = endLine + 1
		} else {
			next[i] = editor.Selection{
				Anchor: editor.Position{Line: startLine, Column: 0},
				Head:   editor.Position{Line: endLine, Column: workspace.UTF16Len(lines[endLine])},
			}
			continue
		}
		if endLine < len(lines) {
			next[i] = editor.Selection{
				Anchor: editor.Position{Line: startLine, Column: 0},
				Head:   editor.Position{Line: endLine, Column: 0},
			}
		} else {
			last := len(lines) - 1
			next[i] = editor.Selection{
				Anchor: editor.Position{Line: startLine, Column: 0},
				Head:   editor.Position{Line: last, Column: workspace.UTF16Len(lines[last])},
			}
		}
	}
	b.ref.SetSelections(next)
}

func (w *workbench) swapSelectionBoundaries(b *buffer) {
	if b == nil {
		return
	}
	sels := b.ref.Selections()
	if len(sels) == 0 {
		return
	}
	swapped := make([]editor.Selection, len(sels))
	for i, sel := range sels {
		swapped[i] = editor.Selection{Anchor: sel.Head, Head: sel.Anchor}
	}
	b.ref.SetSelections(swapped)
	b.ref.RevealPosition(swapped[len(swapped)-1].Head, false)
}

func paragraphTargetLine(lines []string, line, dir int) (int, int) {
	if len(lines) == 0 {
		return 0, 0
	}
	line = min(max(0, line), len(lines)-1)
	if dir > 0 {
		i := line
		// Skip current non-blank paragraph lines.
		for i < len(lines) && strings.TrimSpace(lines[i]) != "" {
			i++
		}
		// Skip blank separator lines.
		for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
			i++
		}
		if i >= len(lines) {
			last := len(lines) - 1
			return last, workspace.UTF16Len(lines[last])
		}
		return i, 0
	}
	// Backward
	i := line - 1
	// Skip blank separator lines above.
	for i >= 0 && strings.TrimSpace(lines[i]) == "" {
		i--
	}
	if i < 0 {
		return 0, 0
	}
	// Walk to start of that paragraph.
	for i > 0 && strings.TrimSpace(lines[i-1]) != "" {
		i--
	}
	return i, 0
}

func (w *workbench) moveCaretParagraph(b *buffer, dir int) {
	if b == nil {
		return
	}
	lines := strings.Split(b.text, "\n")
	caret := b.caret.Get()
	if sels := b.ref.Selections(); len(sels) > 0 {
		caret = sels[len(sels)-1].Head
	}
	targetLine, targetCol := paragraphTargetLine(lines, caret.Line, dir)
	pos := editor.Position{Line: targetLine, Column: targetCol}
	b.ref.SetSelections([]editor.Selection{{Anchor: pos, Head: pos}})
	b.ref.RevealPosition(pos, false)
}

func (w *workbench) moveAndScroll(b *buffer, delta int) {
	if b == nil {
		return
	}
	lines := strings.Split(b.text, "\n")
	if len(lines) == 0 {
		return
	}
	caret := b.caret.Get()
	if sels := b.ref.Selections(); len(sels) > 0 {
		caret = sels[len(sels)-1].Head
	}
	targetLine := min(max(0, caret.Line+delta), len(lines)-1)
	col := min(caret.Column, workspace.UTF16Len(lines[targetLine]))
	pos := editor.Position{Line: targetLine, Column: col}
	b.ref.SetSelections([]editor.Selection{{Anchor: pos, Head: pos}})
	_, lineHeight := editorFontLayout(w.currentEditorFont.Get(), b.fontZoom)
	off := b.ref.ScrollOffset()
	off.Y = max(0, off.Y+core.Points(delta)*lineHeight)
	b.ref.SetScrollOffset(off)
	b.viewChanged.Update(func(n uint64) uint64 { return n + 1 })
}

func (w *workbench) scrollAndMoveIfNecessary(b *buffer, delta int) {
	if b == nil {
		return
	}
	lines := strings.Split(b.text, "\n")
	if len(lines) == 0 {
		return
	}
	_, lineHeight := editorFontLayout(w.currentEditorFont.Get(), b.fontZoom)
	off := b.ref.ScrollOffset()
	off.Y = max(0, off.Y+core.Points(delta)*lineHeight)
	b.ref.SetScrollOffset(off)
	b.viewChanged.Update(func(n uint64) uint64 { return n + 1 })

	vis := b.ref.VisibleRange()
	caret := b.caret.Get()
	if sels := b.ref.Selections(); len(sels) > 0 {
		caret = sels[len(sels)-1].Head
	}
	nextLine := caret.Line
	if vis.End.Line >= vis.Start.Line && vis.End.Line > 0 {
		if nextLine < vis.Start.Line {
			nextLine = vis.Start.Line
		} else if nextLine > vis.End.Line {
			nextLine = vis.End.Line
		}
	}
	nextLine = min(max(0, nextLine), len(lines)-1)
	if nextLine != caret.Line {
		col := min(caret.Column, workspace.UTF16Len(lines[nextLine]))
		pos := editor.Position{Line: nextLine, Column: col}
		b.ref.SetSelections([]editor.Selection{{Anchor: pos, Head: pos}})
	}
}

func (w *workbench) scrollToEdge(b *buffer, top bool) {
	if b == nil {
		return
	}
	off := b.ref.ScrollOffset()
	if top {
		off.Y = 0
	} else {
		_, lineHeight := editorFontLayout(w.currentEditorFont.Get(), b.fontZoom)
		lineCount := strings.Count(b.text, "\n") + 1
		off.Y = core.Points(lineCount) * lineHeight
	}
	b.ref.SetScrollOffset(off)
	b.viewChanged.Update(func(n uint64) uint64 { return n + 1 })
}

func (w *workbench) cutLineBackward(b *buffer) {
	if b == nil {
		return
	}
	sels := b.ref.Selections()
	if len(sels) == 0 {
		return
	}
	sel := sels[len(sels)-1]
	line := sel.Head.Line
	col := sel.Head.Column
	if col <= 0 {
		return
	}
	index := workspace.IndexText(b.text)
	startOff := index.Offset(workspace.Position{Line: line, Column: 0})
	endOff := index.Offset(workspace.Position{Line: line, Column: col})
	if endOff <= startOff {
		return
	}
	removed := b.text[startOff:endOff]
	w.cx.SetClipboard(removed)
	w.recordClipboardHistory(removed)
	b.ref.Edit([]editor.Edit{{
		Range: editor.Range{
			Start: editor.Position{Line: line, Column: 0},
			End:   editor.Position{Line: line, Column: col},
		},
		Text: "",
	}})
	pos := editor.Position{Line: line, Column: 0}
	b.ref.SetSelections([]editor.Selection{{Anchor: pos, Head: pos}})
}

func (w *workbench) saveActiveAs(b *buffer) {
	if b == nil {
		return
	}
	suggested := filepath.Base(b.path.Get())
	if suggested == "" || suggested == "." {
		suggested = "untitled.txt"
	}
	dir := ""
	if tree := w.project.Get(); tree != nil {
		dir = tree.root.Path
		if filepath.IsLocal(b.path.Get()) {
			dir = filepath.Join(tree.root.Path, filepath.Dir(b.path.Get()))
		}
	}
	data := []byte(b.text)
	tree := w.project.Get()
	w.cx.SaveFile(core.SaveOptions{
		Name:  suggested,
		Start: dir,
		Data:  data,
	}, func(saved bool, chosen string, err error) {
		if err != nil {
			w.showWorkbenchError("", locales.FileSaveAsFailed(w.cx, chosen, w.reason(err)))
			return
		}
		if !saved || strings.TrimSpace(chosen) == "" {
			return
		}
		if tree != nil && w.project.Get() == tree {
			if rel, relErr := filepath.Rel(tree.root.Path, chosen); relErr == nil && filepath.IsLocal(rel) {
				tree.read(filepath.Dir(rel))
				w.openEditor(tree.root, rel, editorOpening{})
				return
			}
		}
		w.clearStatusMessage()
	})
}

func (w *workbench) newScratchFromSelection(b *buffer) {
	if b == nil || w.project.Get() == nil {
		return
	}
	text := b.ref.SelectedText()
	if text == "" {
		text = b.text
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(b.path.Get())), ".")
	if ext == "" {
		if lang := filetypes.ByID(b.fileType); lang.ID != "" {
			if sample := lang.SampleName(); sample != "" {
				ext = strings.TrimPrefix(strings.ToLower(filepath.Ext(sample)), ".")
			}
		}
	}
	if ext == "" {
		ext = "txt"
	}
	w.createScratch("scratch", ext, text, nil)
}

func (w *workbench) rearrangeActiveCode(b *buffer) {
	if b == nil {
		return
	}
	rearranged := workspace.RearrangeCode(b.path.Get(), editorLanguage(b.fileType), b.text)
	if rearranged == b.text {
		return
	}
	owner := b.undoOwner
	if owner == nil || owner.owner.disposed {
		owner = b
	}
	owner.ref.Edit([]editor.Edit{editorReplacement(b.text, rearranged)})
}

func (w *workbench) pasteHistoryDialog(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	selectedIdx := core.NewSignal(cx, 0)
	close := func() {
		w.openDialog.Set("")
		w.focusActiveEditor()
	}
	pasteSelected := func() {
		items := w.clipboardHistory.Get()
		idx := selectedIdx.Get()
		if idx < 0 || idx >= len(items) {
			return
		}
		text := items[idx]
		w.openDialog.Set("")
		if b := w.active.Get(); b != nil && (b.disk == nil || !b.disk.ReadOnly) {
			b.ref.Insert(text)
		}
		w.focusActiveEditor()
	}
	removeSelected := func() {
		items := w.clipboardHistory.Get()
		idx := selectedIdx.Get()
		if idx < 0 || idx >= len(items) {
			return
		}
		next := slices.Delete(slices.Clone(items), idx, idx+1)
		w.clipboardHistory.Set(next)
		if idx >= len(next) && len(next) > 0 {
			selectedIdx.Set(len(next) - 1)
		}
	}
	return base.Dialog{
		Animation: core.ModalNone, TestID: "paste-history-dialog", LabelFunc: tr.PasteHistoryTitle,
		Open: func() bool { return w.openDialog.Get() == pasteFromHistoryID },
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				w.openDialog.Set("")
			} else {
				selectedIdx.Set(0)
			}
		},
		OnClose:    func() { w.focusActiveEditor() },
		PopupStyle: core.Style{Width: core.Pt(560), MaxWidth: core.Pct(92), Height: core.Pt(420), MaxHeight: core.Pct(80), CornerRadius: 10, BorderWidth: 1, Padding: core.All(14), Gap: 10},
		PopupStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Background: p.Colors["dialog"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{
			core.Text{ContentFunc: tr.PasteHistoryTitle, Style: core.Style{FontSize: bodySize, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "strong"))},
			core.Show{
				When: func() bool { return len(w.clipboardHistory.Get()) == 0 },
				Then: func(cx *core.Scope) core.Node {
					return core.View{Style: fill.Merge(core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}), Children: []core.Node{
						core.Text{TestID: "paste-history.empty", ContentFunc: tr.PasteHistoryEmpty, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					}}
				},
				Else: func(cx *core.Scope) core.Node {
					return core.View{Style: fill.Merge(core.Style{Gap: 8}), Children: []core.Node{
						core.Scroll{Style: core.Style{Height: core.Pt(180), BorderWidth: 1, CornerRadius: 4},
							StyleFunc: func() core.Style {
								return core.Style{BorderColor: role(cx, "fieldBorder")(), Background: role(cx, "field")()}
							},
							Children: []core.Node{
								core.Each(func() []int {
									n := len(w.clipboardHistory.Get())
									ids := make([]int, n)
									for i := range n {
										ids[i] = i
									}
									return ids
								}, func(i int) int { return i }, func(cx *core.Scope, idx func() int, _ func() int) core.Node {
									return base.Button{
										TestID: "paste-history.item",
										LabelFunc: func() string {
											items := w.clipboardHistory.Get()
											if i := idx(); i < len(items) {
												return firstPreviewLine(items[i])
											}
											return ""
										},
										OnPress: func(e core.PressEvent) {
											selectedIdx.Set(idx())
											if e.Clicks >= 2 {
												pasteSelected()
											}
										},
										Style: row.Merge(core.Style{Width: core.Pct(100), Height: core.Pt(26), Padding: core.Symmetric(0, 8)}),
										StyleFunc: func() core.Style {
											if selectedIdx.Get() == idx() {
												return core.Style{Background: role(cx, "selection")(), Color: role(cx, "strong")()}
											}
											return hoverStyle(cx)
										},
										Children: []core.Node{
											core.Text{MaxLines: 1, ContentFunc: func() string {
												items := w.clipboardHistory.Get()
												if i := idx(); i < len(items) {
													return firstPreviewLine(items[i])
												}
												return ""
											}, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}},
										},
									}
								}),
							},
						},
						core.Scroll{Style: fill.Merge(core.Style{BorderWidth: 1, CornerRadius: 4, Padding: core.All(8)}),
							StyleFunc: func() core.Style {
								return core.Style{BorderColor: role(cx, "line")(), Background: cx.Palette().Surface}
							},
							Children: []core.Node{
								core.Text{TestID: "paste-history.preview", ContentFunc: func() string {
									items := w.clipboardHistory.Get()
									if i := selectedIdx.Get(); i >= 0 && i < len(items) {
										return items[i]
									}
									return ""
								}, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}},
							},
						},
					}}
				},
			},
			core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
				ui.Button{TestID: "paste-history.remove", TextFunc: tr.PasteHistoryRemove, Variant: ui.ButtonOutline,
					Disabled: func() bool { return len(w.clipboardHistory.Get()) == 0 }, OnPress: removeSelected},
				ui.Button{TestID: "paste-history.clear", TextFunc: tr.PasteHistoryClear, Variant: ui.ButtonOutline,
					Disabled: func() bool { return len(w.clipboardHistory.Get()) == 0 }, OnPress: func() { w.clipboardHistory.Set(nil) }},
				core.View{Style: fill},
				ui.Button{TestID: "paste-history.cancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline, OnPress: close},
				ui.Button{TestID: "paste-history.paste", TextFunc: tr.PasteHistoryPastePlain, Variant: ui.ButtonPrimary,
					Disabled: func() bool { return len(w.clipboardHistory.Get()) == 0 }, OnPress: pasteSelected},
			}},
		},
	}
}

func firstPreviewLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if len(line) > 80 {
		return line[:80] + "…"
	}
	if line == "" {
		return "(whitespace)"
	}
	return line
}

func (w *workbench) saveAsTemplateDialog(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	name := core.NewSignal(cx, "")
	ext := core.NewSignal(cx, "")
	cx.Effect(func() {
		if w.openDialog.Get() != fileSaveAsTemplateID {
			return
		}
		if b := w.active.Get(); b != nil {
			baseName := filepath.Base(b.path.Get())
			fileExt := strings.TrimPrefix(filepath.Ext(baseName), ".")
			stem := strings.TrimSuffix(baseName, filepath.Ext(baseName))
			name.Set(stem)
			ext.Set(fileExt)
		}
	})
	close := func() {
		w.openDialog.Set("")
		w.focusActiveEditor()
	}
	save := func() {
		tplName := strings.TrimSpace(name.Get())
		tplExt := strings.TrimPrefix(strings.TrimSpace(ext.Get()), ".")
		b := w.active.Get()
		if tplName == "" || b == nil {
			return
		}
		id := "custom." + strings.ToLower(strings.ReplaceAll(tplName, " ", "_"))
		tpl := fileandcodetemplates.Template{
			ID:        id,
			Name:      tplName,
			Extension: tplExt,
			Enabled:   true,
			Kinds:     []fileandcodetemplates.Kind{{ID: "default", Label: tplName, Body: b.text, Extension: tplExt}},
		}
		w.storeSetting(w.fileAndCodeTemplatesSettings.Update(func(s fileandcodetemplates.PersistentSettings) fileandcodetemplates.PersistentSettings {
			next := s
			next.Default.Templates = maps.Clone(s.Default.Templates)
			if next.Default.Templates == nil {
				next.Default.Templates = make(map[string]fileandcodetemplates.Template)
			}
			next.Default.Templates[id] = tpl
			return next
		}))
		w.showStatusMessage(tr.SaveAsTemplateSaved(tplName))
		close()
	}
	return base.Dialog{
		Animation: core.ModalNone, TestID: "save-as-template-dialog", LabelFunc: tr.SaveAsTemplateTitle,
		Open: func() bool { return w.openDialog.Get() == fileSaveAsTemplateID },
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				w.openDialog.Set("")
			}
		},
		OnClose:    func() { w.focusActiveEditor() },
		PopupStyle: core.Style{Width: core.Pt(420), MaxWidth: core.Pct(92), CornerRadius: 10, BorderWidth: 1, Padding: core.All(16), Gap: 12},
		PopupStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Background: p.Colors["dialog"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{
			core.Text{ContentFunc: tr.SaveAsTemplateTitle, Style: core.Style{FontSize: bodySize, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "strong"))},
			labeledField(110, tr.SaveAsTemplateName, core.Input{
				TestID: "save-as-template.name", AutoFocus: true, Value: name.Get, OnChange: name.Set, OnSubmit: func(string) { save() },
				Style: core.Style{FlexGrow: 1, Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Background: p.Colors["field"], BorderColor: p.Colors["fieldBorder"], Color: p.Colors["strong"]}
				},
			}),
			labeledField(110, tr.SaveAsTemplateExtension, core.Input{
				TestID: "save-as-template.extension", Value: ext.Get, OnChange: ext.Set, OnSubmit: func(string) { save() },
				Style: core.Style{FlexGrow: 1, Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Background: p.Colors["field"], BorderColor: p.Colors["fieldBorder"], Color: p.Colors["strong"]}
				},
			}),
			core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd}), Children: []core.Node{
				ui.Button{TestID: "save-as-template.cancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline, OnPress: close},
				ui.Button{TestID: "save-as-template.save", TextFunc: tr.Save, Variant: ui.ButtonPrimary,
					Disabled: func() bool { return strings.TrimSpace(name.Get()) == "" }, OnPress: save},
			}},
		},
	}
}
