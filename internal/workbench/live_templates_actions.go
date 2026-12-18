package workbench

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/livetemplates"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	insertLiveTemplateActionID   = "code.insertLiveTemplate"
	surroundWithActionID         = "code.surroundWith"
	surroundLiveTemplateActionID = "code.surroundWithLiveTemplate"
	liveTemplateCompletionPrefix = "\x00nativeidea-live-template:"
)

var (
	liveTemplateClassName  = regexp.MustCompile(`\b(?:class|struct|interface|enum|trait|type)\s+([A-Za-z_$][A-Za-z0-9_$]*)`)
	liveTemplateMethodName = regexp.MustCompile(`\b(?:func|fn|def)\s+(?:\([^)]*\)\s*)?([A-Za-z_$][A-Za-z0-9_$]*)\s*\(`)
)

type liveTemplateSession struct {
	buffer  *buffer
	fields  []liveTemplateSessionField
	current int
	start   int
	end     int
	version uint64
}

type liveTemplateSessionField struct {
	occurrences []livetemplates.Occurrence
	complete    bool
}

type liveTemplateSurroundTarget struct {
	rangeToReplace editor.Range
	selection      string
	indent         string
	lines          bool
	inline         bool
	version        uint64
	selections     []editor.Selection
}

func (w *workbench) liveTemplateActions(editorRequired, editableRequired func(locales.Messages) string) actionCatalog {
	return actionCatalog{
		{id: insertLiveTemplateActionID, label: locales.Messages.InsertLiveTemplate, menu: locales.Messages.CodeMenu,
			shortcut: "mod+j", keyWhen: core.KeyAlways, editorOnly: true, reason: editorRequired, run: w.showLiveTemplateChooser},
		{id: surroundWithActionID, label: locales.Messages.SurroundWith, menu: locales.Messages.CodeMenu,
			shortcut: "mod+alt+t", keyWhen: core.KeyAlways, editorOnly: true, reason: editableRequired, run: func() { w.showSurroundChooser(false) }},
		{id: surroundLiveTemplateActionID, label: locales.Messages.SurroundWithLiveTemplate, menu: locales.Messages.CodeMenu,
			shortcut: "mod+alt+j", keyWhen: core.KeyAlways, editorOnly: true, reason: editableRequired, run: w.showLiveTemplateSurroundChooser},
	}
}

func (w *workbench) effectiveLiveTemplates() []livetemplates.Template {
	return livetemplates.MergeTemplates(w.liveTemplatesSettings.Get().Custom)
}

func (w *workbench) liveTemplateCompletionItems(b *buffer, request editor.CompletionRequest) []editor.CompletionItem {
	if b == nil || !w.liveTemplatesSettings.Get().Options.ShowInCompletion {
		return nil
	}
	start := b.ref.OffsetToPosition(request.QueryStart)
	rangeToReplace := editor.Range{Start: start, End: request.Position}
	caret := workspace.IndexText(b.text).Offset(workspace.Position(request.Position))
	templates := livetemplates.Applicable(w.effectiveLiveTemplates(), editorLanguage(b.fileType), w.liveTemplateCommentContext(b), liveTemplateContexts(b, caret)...)
	items := make([]editor.CompletionItem, 0, len(templates))
	for _, template := range templates {
		if livetemplates.UsesSelection(template.Body) {
			continue
		}
		items = append(items, editor.CompletionItem{
			Label: template.Abbrev, Kind: "snippet", Detail: livetemplates.TemplateDescription(template),
			FilterText: template.Abbrev, InsertText: liveTemplateCompletionPrefix + template.ID, Range: &rangeToReplace,
		})
	}
	return items
}

func (w *workbench) liveTemplateByID(id string) (livetemplates.Template, bool) {
	for _, template := range w.effectiveLiveTemplates() {
		if template.ID == id {
			return template, true
		}
	}
	return livetemplates.Template{}, false
}

func (w *workbench) showLiveTemplateChooser() {
	b := w.active.Get()
	if b == nil {
		return
	}
	language := editorLanguage(b.fileType)
	templates := slices.DeleteFunc(livetemplates.Applicable(w.effectiveLiveTemplates(), language, w.liveTemplateCommentContext(b), liveTemplateContexts(b, caretOffset(b))...), func(template livetemplates.Template) bool {
		return livetemplates.UsesSelection(template.Body)
	})
	if len(templates) == 0 {
		return
	}
	items := make([]desktop.MenuItem, 0, len(templates))
	for _, template := range templates {
		template := template
		items = append(items, desktop.MenuItem{Label: template.Abbrev + "  " + livetemplates.TemplateDescription(template), OnSelect: func() {
			w.expandLiveTemplate(b, template, editor.Range{}, false, "")
		}})
	}
	w.showLiveTemplateMenu(b, items)
}

func (w *workbench) showLiveTemplateMenu(b *buffer, items []desktop.MenuItem) {
	at := core.Point{}
	if caret, ok := b.ref.CaretBounds(); ok {
		at = caret.Page.Origin
	}
	showPopupMenu(w.cx, items, at, b.ref.Focus)
}

func (w *workbench) showLiveTemplateSurroundChooser() {
	w.showSurroundChooser(true)
}

func (w *workbench) showSurroundChooser(templatesOnly bool) {
	b := w.active.Get()
	if b == nil {
		return
	}
	w.liveTemplateSurroundRequest++
	request := w.liveTemplateSurroundRequest
	target, ok := liveTemplateSurroundTargetFor(b)
	if !ok {
		return
	}
	selections := target.selections
	if editorLanguage(b.fileType) == "go" && len(selections) == 1 && selections[0].Anchor == selections[0].Head {
		text, version, caret, project := b.text, target.version, caretOffset(b), w.project.Get()
		ctx := w.cx.Context()
		go func() {
			start, end, found := goSurroundStatementRange(text, caret)
			w.cx.Post(func() {
				if ctx.Err() != nil || request != w.liveTemplateSurroundRequest || w.project.Get() != project || w.active.Get() != b ||
					b.version.Get() != version || !slices.Equal(b.ref.Selections(), selections) {
					return
				}
				if found {
					statementTarget, valid := liveTemplateSurroundStatementTarget(b, start, end)
					if valid {
						target = statementTarget
					}
				}
				w.showSurroundChooserForTarget(b, target, templatesOnly)
			})
		}()
		return
	}
	w.showSurroundChooserForTarget(b, target, templatesOnly)
}

func (w *workbench) showSurroundChooserForTarget(b *buffer, target liveTemplateSurroundTarget, templatesOnly bool) {
	language := editorLanguage(b.fileType)
	var surrounders []livetemplates.Surrounder
	if !templatesOnly {
		surrounders = livetemplates.SurroundersFor(language, target.lines, target.inline)
	}
	templates := slices.DeleteFunc(livetemplates.Applicable(w.effectiveLiveTemplates(), language, false), func(template livetemplates.Template) bool {
		return !livetemplates.UsesSelection(template.Body)
	})
	items := make([]contextMenuItem, 0, len(surrounders)+len(templates)+3)
	usedMnemonics := make(map[string]bool, len(surrounders)+len(templates))
	for i, surrounder := range surrounders {
		mnemonic := surroundMnemonic(i)
		usedMnemonics[strings.ToLower(mnemonic)] = true
		surrounder := surrounder
		items = append(items, contextMenuItem{label: surrounder.Description, mnemonic: mnemonic, run: func() {
			w.applyLiveTemplateSurround(b, target, livetemplates.Template{ID: surrounder.ID, Body: surrounder.Body, Variables: surrounder.Variables})
		}})
	}
	if len(templates) > 0 && !templatesOnly {
		items = append(items, contextMenuItem{label: locales.For(w.cx).SettingsLiveTemplates(), header: true})
	}
	for _, template := range templates {
		template := template
		mnemonic := liveTemplateMnemonic(template.Abbrev, usedMnemonics)
		items = append(items, contextMenuItem{label: template.Abbrev + "  " + livetemplates.TemplateDescription(template), mnemonic: mnemonic, run: func() {
			w.applyLiveTemplateSurround(b, target, template)
		}})
	}
	if len(templates) > 0 {
		items = append(items, contextMenuItem{}, contextMenuItem{label: locales.For(w.cx).ConfigureLiveTemplates(), run: func() {
			w.showSettingsPage(liveTemplatesSettingsPage)
		}})
	}
	if len(items) == 0 {
		message := locales.For(w.cx).NothingToSurroundHere()
		if templatesOnly {
			message = locales.For(w.cx).NoLiveTemplatesToSurround()
		}
		items = append(items, contextMenuItem{label: message, header: true})
	}
	label := locales.For(w.cx).SurroundWith()
	if templatesOnly {
		label = locales.For(w.cx).SurroundWithLiveTemplate()
	}
	showLiveTemplateContextMenu(w.cx, b, items, label)
}

func showLiveTemplateContextMenu(cx *core.Scope, b *buffer, items []contextMenuItem, label string) {
	at := core.Point{}
	if caret, ok := b.ref.CaretBounds(); ok {
		at = caret.Page.Origin
	}
	popupMenuKey.Use(cx).open(items, core.Overlay{Label: label, Placement: core.PlaceBottom, Align: core.AlignStart, Offset: 2,
		AnchorBounds: func() core.Bounds { return core.Bounds{Origin: at} }}, b.ref.Focus)
}

func liveTemplateSurroundTargetFor(b *buffer) (liveTemplateSurroundTarget, bool) {
	selections := b.ref.Selections()
	if len(selections) != 1 {
		return liveTemplateSurroundTarget{}, false
	}
	index := workspace.IndexText(b.text)
	selection := selections[0]
	start := index.Offset(workspace.Position(selection.Anchor))
	end := index.Offset(workspace.Position(selection.Head))
	selected := start != end
	if start > end {
		start, end = end, start
	}
	if start < 0 || end < start || end > len(b.text) {
		return liveTemplateSurroundTarget{}, false
	}
	firstLineStart := strings.LastIndex(b.text[:start], "\n") + 1
	firstLineEnd := len(b.text)
	if next := strings.IndexByte(b.text[start:], '\n'); next >= 0 {
		firstLineEnd = start + next
	}
	firstLine := b.text[firstLineStart:firstLineEnd]
	indent := firstLine[:len(firstLine)-len(strings.TrimLeft(firstLine, " \t"))]
	if !selected {
		start = firstLineStart + len(indent)
		end = firstLineEnd
	} else if start <= firstLineStart+len(indent) {
		start = firstLineStart + len(indent)
	}
	return liveTemplateSurroundTargetFromRange(b, selections, start, end, indent, selected)
}

func liveTemplateSurroundStatementTarget(b *buffer, start, end int) (liveTemplateSurroundTarget, bool) {
	selections := b.ref.Selections()
	if len(selections) != 1 || selections[0].Anchor != selections[0].Head || start < 0 || end < start || end > len(b.text) {
		return liveTemplateSurroundTarget{}, false
	}
	lineStart := strings.LastIndex(b.text[:start], "\n") + 1
	lineEnd := len(b.text)
	if next := strings.IndexByte(b.text[start:], '\n'); next >= 0 {
		lineEnd = start + next
	}
	line := b.text[lineStart:lineEnd]
	indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
	return liveTemplateSurroundTargetFromRange(b, selections, start, end, indent, false)
}

func liveTemplateSurroundTargetFromRange(b *buffer, selections []editor.Selection, start, end int, indent string, selected bool) (liveTemplateSurroundTarget, bool) {
	if start < 0 || end < start || end > len(b.text) {
		return liveTemplateSurroundTarget{}, false
	}
	index := workspace.IndexText(b.text)
	firstLineStart := strings.LastIndex(b.text[:start], "\n") + 1
	if start <= firstLineStart+len(indent) {
		start = firstLineStart + len(indent)
	}
	for end > start {
		last, size := utf8.DecodeLastRuneInString(b.text[start:end])
		if !unicode.IsSpace(last) {
			break
		}
		end -= size
	}
	if end < start {
		end = start
	}
	lastLineStart := strings.LastIndex(b.text[:end], "\n") + 1
	lastLineEnd := len(b.text)
	if next := strings.IndexByte(b.text[end:], '\n'); next >= 0 {
		lastLineEnd = end + next
	}
	lines := !selected || start == firstLineStart+len(indent) && strings.TrimSpace(b.text[end:lastLineEnd]) == ""
	inline := selected && firstLineStart == lastLineStart && strings.TrimSpace(b.text[start:end]) != ""
	return liveTemplateSurroundTarget{
		rangeToReplace: editor.Range{Start: editor.Position(index.Position(start)), End: editor.Position(index.Position(end))},
		selection:      b.text[start:end],
		indent:         indent,
		lines:          lines,
		inline:         inline,
		version:        b.version.Get(),
		selections:     slices.Clone(selections),
	}, true
}

func goSurroundStatementRange(source string, caret int) (int, int, bool) {
	if caret < 0 || caret > len(source) {
		return 0, 0, false
	}
	files := token.NewFileSet()
	file, err := parser.ParseFile(files, "", source, parser.ParseComments|parser.AllErrors|parser.SkipObjectResolution)
	if err != nil || file == nil {
		return 0, 0, false
	}
	type candidate struct {
		start int
		end   int
		span  int
		valid bool
	}
	var statementAtCaret, statementOnLine candidate
	var declarationAtCaret, declarationOnLine candidate
	caretLine := strings.Count(source[:caret], "\n")
	consider := func(current *candidate, start, end int, containsCaret, onCaretLine bool) {
		if !containsCaret && !onCaretLine {
			return
		}
		span := end - start
		if current.valid && current.span <= span {
			return
		}
		*current = candidate{start: start, end: end, span: span, valid: true}
	}
	ast.Inspect(file, func(node ast.Node) bool {
		if node == nil || !node.Pos().IsValid() || !node.End().IsValid() {
			return true
		}
		start := files.PositionFor(node.Pos(), false).Offset
		end := files.PositionFor(node.End(), false).Offset
		if start < 0 || end < start || end > len(source) {
			return true
		}
		startLine := files.PositionFor(node.Pos(), false).Line - 1
		endLine := files.PositionFor(node.End(), false).Line - 1
		containsCaret := start <= caret && caret <= end
		onCaretLine := startLine <= caretLine && caretLine <= endLine
		switch typed := node.(type) {
		case ast.Stmt:
			if _, isBlock := typed.(*ast.BlockStmt); !isBlock {
				consider(&statementOnLine, start, end, false, onCaretLine)
				consider(&statementAtCaret, start, end, containsCaret, false)
			}
		case ast.Decl:
			consider(&declarationOnLine, start, end, false, onCaretLine)
			consider(&declarationAtCaret, start, end, containsCaret, false)
		}
		return true
	})
	statement := statementAtCaret
	if !statement.valid {
		statement = statementOnLine
	}
	declaration := declarationAtCaret
	if !declaration.valid {
		declaration = declarationOnLine
	}
	selected := declaration
	if statement.valid && (!declaration.valid || declaration.start <= statement.start && statement.end <= declaration.end) {
		selected = statement
	}
	if !selected.valid {
		return 0, 0, false
	}
	firstLineStart := strings.LastIndex(source[:selected.start], "\n") + 1
	lastLineStart := strings.LastIndex(source[:selected.end], "\n") + 1
	if firstLineStart == lastLineStart || strings.TrimSpace(source[firstLineStart:selected.start]) != "" {
		return 0, 0, false
	}
	lastLineEnd := len(source)
	if next := strings.IndexByte(source[selected.end:], '\n'); next >= 0 {
		lastLineEnd = selected.end + next
	}
	remainder := strings.TrimSpace(source[selected.end:lastLineEnd])
	if remainder != "" && remainder != ";" {
		return 0, 0, false
	}
	return firstLineStart, lastLineEnd, true
}

func surroundMnemonic(index int) string {
	switch {
	case index < 9:
		return string(rune('1' + index))
	case index == 9:
		return "0"
	default:
		return string(rune('A' + index - 10))
	}
}

func liveTemplateMnemonic(abbreviation string, used map[string]bool) string {
	for _, character := range abbreviation {
		mnemonic := strings.ToLower(string(character))
		if !used[mnemonic] {
			used[mnemonic] = true
			return string(character)
		}
	}
	return ""
}

func (w *workbench) applyLiveTemplateSurround(b *buffer, target liveTemplateSurroundTarget, template livetemplates.Template) {
	if w.active.Get() != b || b.version.Get() != target.version || !slices.Equal(b.ref.Selections(), target.selections) {
		return
	}
	index := workspace.IndexText(b.text)
	start := index.Offset(workspace.Position(target.rangeToReplace.Start))
	end := index.Offset(workspace.Position(target.rangeToReplace.End))
	if start < 0 || end < start || end > len(b.text) || b.text[start:end] != target.selection {
		return
	}
	w.expandLiveTemplate(b, template, target.rangeToReplace, true, target.indent)
}

func (w *workbench) expandLiveTemplate(b *buffer, template livetemplates.Template, selection editor.Range, surround bool, selectionIndent string) {
	if b == nil || w.active.Get() != b {
		return
	}
	index := workspace.IndexText(b.text)
	start, end := index.Offset(workspace.Position(selection.Start)), index.Offset(workspace.Position(selection.End))
	if !surround && start == end {
		selections := b.ref.Selections()
		if len(selections) == 0 {
			return
		}
		selected := selections[len(selections)-1]
		start, end = index.Offset(workspace.Position(selected.Anchor)), index.Offset(workspace.Position(selected.Head))
		if start > end {
			start, end = end, start
		}
	}
	if start < 0 || end < start || end > len(b.text) {
		return
	}
	if selectionIndent == "" {
		selectionIndent = liveTemplateIndentAt(b.text, start)
	}
	path := b.path.Get()
	projectName := ""
	if tree := w.project.Get(); tree != nil {
		projectName = filepath.Base(tree.root.Path)
	}
	env := livetemplates.Environment{
		Language: editorLanguage(b.fileType), FilePath: path, Project: projectName, Text: b.text, Offset: start,
		Selection: b.text[start:end], SelectionIndent: selectionIndent, InComment: w.liveTemplateCommentContext(b), Now: time.Now(),
		ClassName:  liveTemplateEnclosingName(b.text, start, liveTemplateClassName),
		MethodName: liveTemplateEnclosingName(b.text, start, liveTemplateMethodName),
	}
	expansion := livetemplates.Expand(template, env)
	b.ref.Edit([]editor.Edit{{Range: editor.Range{Start: editor.Position(index.Position(start)), End: editor.Position(index.Position(end))}, Text: expansion.Text}})
	if b.ref.Value() != b.text {
		b.text = b.ref.Value()
	}
	newIndex := workspace.IndexText(b.text)
	if len(expansion.Fields) == 0 {
		position := editor.Position(newIndex.Position(start + expansion.End))
		b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
		return
	}
	session := &liveTemplateSession{buffer: b, current: 0, start: start, end: start + expansion.End, version: b.version.Get()}
	for _, field := range expansion.Fields {
		session.fields = append(session.fields, liveTemplateSessionField{occurrences: slices.Clone(field.Occurrences), complete: field.Complete})
	}
	w.liveTemplateSession = session
	w.selectLiveTemplateField(session, newIndex)
}

func liveTemplateEnclosingName(text string, offset int, pattern *regexp.Regexp) string {
	if offset < 0 || offset > len(text) {
		return ""
	}
	matches := pattern.FindAllStringSubmatch(text[:offset], -1)
	if len(matches) == 0 || len(matches[len(matches)-1]) < 2 {
		return ""
	}
	return matches[len(matches)-1][1]
}

func (w *workbench) liveTemplateTab(b *buffer, backwards bool) bool {
	session := w.liveTemplateSession
	if session == nil || session.buffer != b {
		return false
	}
	if session.current >= len(session.fields) || session.version != b.version.Get() || !liveTemplateFieldIsActive(b, session, workspace.IndexText(b.text)) {
		w.liveTemplateSession = nil
		return false
	}
	if backwards {
		session.current--
	} else {
		session.current++
	}
	if session.current < 0 {
		session.current = 0
	}
	if session.current >= len(session.fields) {
		w.liveTemplateSession = nil
		index := workspace.IndexText(b.text)
		position := editor.Position(index.Position(min(session.end, len(b.text))))
		b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
		return true
	}
	index := workspace.IndexText(b.text)
	w.selectLiveTemplateField(session, index)
	return true
}

func (w *workbench) selectLiveTemplateField(session *liveTemplateSession, index workspace.TextIndex) {
	if session.current < 0 || session.current >= len(session.fields) {
		return
	}
	selections := make([]editor.Selection, 0, len(session.fields[session.current].occurrences))
	for _, occurrence := range session.fields[session.current].occurrences {
		start, end := session.start+occurrence.Start, session.start+occurrence.End
		selections = append(selections, editor.Selection{Anchor: editor.Position(index.Position(start)), Head: editor.Position(index.Position(end))})
	}
	if len(selections) != 0 {
		session.buffer.ref.SetSelections(selections)
		if session.fields[session.current].complete {
			session.buffer.ref.Run(editor.ShowCompletions)
		}
	}
}

func liveTemplateFieldIsActive(b *buffer, session *liveTemplateSession, index workspace.TextIndex) bool {
	occurrences := session.fields[session.current].occurrences
	selections := b.ref.Selections()
	if len(selections) != len(occurrences) {
		return false
	}
	for i, occurrence := range occurrences {
		start, end := session.start+occurrence.Start, session.start+occurrence.End
		anchor := index.Offset(workspace.Position(selections[i].Anchor))
		head := index.Offset(workspace.Position(selections[i].Head))
		selectionStart, selectionEnd := min(anchor, head), max(anchor, head)
		if selectionStart == start && selectionEnd == end || selectionStart == end && selectionEnd == end {
			continue
		}
		return false
	}
	return true
}

func (w *workbench) liveTemplateDocumentChanged(b *buffer, before, after string) {
	session := w.liveTemplateSession
	if session == nil || session.buffer != b || before == after {
		return
	}
	if session.version+1 != b.version.Get() || session.current < 0 || session.current >= len(session.fields) {
		w.liveTemplateSession = nil
		return
	}
	field := session.fields[session.current]
	priorOccurrences := slices.Clone(field.occurrences)
	selections := b.ref.Selections()
	if len(selections) != len(priorOccurrences) {
		w.liveTemplateSession = nil
		return
	}
	index := workspace.IndexText(after)
	updated := make([]livetemplates.Occurrence, len(priorOccurrences))
	deltas := make([]int, len(priorOccurrences))
	shift := 0
	var value string
	for i, occurrence := range priorOccurrences {
		start := session.start + occurrence.Start + shift
		anchor := index.Offset(workspace.Position(selections[i].Anchor))
		head := index.Offset(workspace.Position(selections[i].Head))
		if anchor != head || head < start || head > len(after) {
			w.liveTemplateSession = nil
			return
		}
		updated[i] = livetemplates.Occurrence{Start: occurrence.Start + shift, End: head - session.start}
		currentValue := after[start:head]
		if i == 0 {
			value = currentValue
		} else if currentValue != value {
			w.liveTemplateSession = nil
			return
		}
		deltas[i] = head - start - (occurrence.End - occurrence.Start)
		shift += deltas[i]
	}
	field.occurrences = updated
	session.fields[session.current] = field
	mapOffset := func(offset int) int {
		shift := 0
		for i, occurrence := range priorOccurrences {
			start, end := session.start+occurrence.Start, session.start+occurrence.End
			if offset >= end {
				shift += deltas[i]
				continue
			}
			if offset > start {
				return offset + shift
			}
			break
		}
		return offset + shift
	}
	for i := range session.fields {
		if i == session.current {
			continue
		}
		for j, occurrence := range session.fields[i].occurrences {
			absoluteStart := mapOffset(session.start + occurrence.Start)
			absoluteEnd := mapOffset(session.start + occurrence.End)
			session.fields[i].occurrences[j] = livetemplates.Occurrence{Start: absoluteStart - session.start, End: absoluteEnd - session.start}
		}
	}
	session.end = mapOffset(session.end)
	session.version = b.version.Get()
}

func liveTemplateAbbreviation(text string, caret int) (string, int) {
	if caret < 0 || caret > len(text) {
		return "", caret
	}
	start := caret
	for start > 0 {
		r := text[start-1]
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' {
			start--
			continue
		}
		break
	}
	return strings.TrimSpace(text[start:caret]), start
}

func liveTemplateIndentAt(text string, offset int) string {
	if offset < 0 || offset > len(text) {
		return ""
	}
	lineStart := strings.LastIndexByte(text[:offset], '\n') + 1
	line := text[lineStart:offset]
	return line[:len(line)-len(strings.TrimLeft(line, " \t"))]
}

func liveTemplateContexts(b *buffer, offset int) []string {
	if b == nil || editorLanguage(b.fileType) != "sql" || offset < 0 || offset > len(b.text) {
		return nil
	}
	return sqlTemplateContexts(b.text, offset)
}

func sqlTemplateContexts(text string, offset int) []string {
	if offset < 0 || offset > len(text) {
		return nil
	}
	contexts := []string{"sql-code"}
	prefix := text[:offset]
	statementStart := strings.LastIndex(prefix, ";") + 1
	statementPrefix := strings.TrimSpace(prefix[statementStart:])
	if statementPrefix == "" || isSQLTemplateAbbreviation(statementPrefix) {
		contexts = append(contexts, "sql-statement", "sql-query")
		return contexts
	}
	upperPrefix := strings.ToUpper(statementPrefix)
	if strings.HasPrefix(upperPrefix, "SELECT") || strings.HasPrefix(upperPrefix, "WITH") || strings.HasSuffix(strings.TrimSpace(prefix), "(") {
		contexts = append(contexts, "sql-query")
	}
	return contexts
}

func isSQLTemplateAbbreviation(value string) bool {
	if strings.ContainsAny(value, " \t\r\n") {
		return false
	}
	return slices.Contains([]string{"sel", "selw", "selc", "lim", "ins", "upd", "del", "tab", "view", "col"}, strings.ToLower(value))
}

func caretOffset(b *buffer) int {
	if b == nil {
		return 0
	}
	selections := b.ref.Selections()
	if len(selections) == 0 {
		return 0
	}
	return workspace.IndexText(b.text).Offset(workspace.Position(selections[len(selections)-1].Head))
}

func (w *workbench) expandLiveTemplateAtTab(b *buffer) bool {
	if b == nil {
		return false
	}
	if w.liveTemplateTab(b, false) {
		return true
	}
	if w.expandPostfixAtTab(b) {
		return true
	}
	if !w.liveTemplatesSettings.Get().Options.ExpandWithTab {
		return false
	}
	selections := b.ref.Selections()
	if len(selections) == 0 {
		return false
	}
	selection := selections[len(selections)-1]
	if selection.Anchor != selection.Head {
		return false
	}
	index := workspace.IndexText(b.text)
	caret := index.Offset(workspace.Position(selection.Head))
	abbrev, start := liveTemplateAbbreviation(b.text, caret)
	if abbrev == "" {
		return false
	}
	language := editorLanguage(b.fileType)
	for _, template := range livetemplates.Applicable(w.effectiveLiveTemplates(), language, w.liveTemplateCommentContext(b), liveTemplateContexts(b, caret)...) {
		if template.Abbrev == abbrev && !livetemplates.UsesSelection(template.Body) {
			w.expandLiveTemplate(b, template, editor.Range{Start: editor.Position(index.Position(start)), End: editor.Position(index.Position(caret))}, false, liveTemplateIndentAt(b.text, start))
			return true
		}
	}
	return false
}

func (w *workbench) liveTemplateCommentContext(b *buffer) bool {
	if b == nil {
		return false
	}
	selection := b.ref.Selections()
	if len(selection) == 0 {
		return false
	}
	index := workspace.IndexText(b.text)
	caret := index.Offset(workspace.Position(selection[len(selection)-1].Head))
	lineStart := strings.LastIndexByte(b.text[:caret], '\n') + 1
	lineEnd := len(b.text)
	if next := strings.IndexByte(b.text[caret:], '\n'); next >= 0 {
		lineEnd = caret + next
	}
	line := b.text[lineStart:lineEnd]
	_, marker := smartCodePrefix(editorLanguage(b.fileType), b.text[lineStart:caret])
	return marker != 0 || strings.HasPrefix(strings.TrimSpace(line), "//") || strings.HasPrefix(strings.TrimSpace(line), "#")
}
