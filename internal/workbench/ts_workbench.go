package workbench

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	tsExtractTypeAliasID     = "refactor.tsExtractTypeAlias"
	tsExtractInterfaceID     = "refactor.tsExtractInterface"
	tsMoveToFileID           = "refactor.tsMoveToFile"
	tsGoToSourceDefinitionID = "navigate.tsSourceDefinition"
	tsShowServerLogID        = "typescript.showServerLog"
	jsInsertJSDocStubID      = "js.insertJSDocStub"
)

type tsWatchState struct {
	diagnostics *core.Signal[map[string][]editor.Diagnostic]
	errorCount  *core.Signal[int]
	running     *core.Signal[bool]
	compiling   *core.Signal[bool]
	status      *core.Signal[string]
	cancel      context.CancelFunc
	gen         uint64

	mu   sync.Mutex
	logs []string
}

func newTSWatchState(cx *core.Scope) *tsWatchState {
	return &tsWatchState{
		diagnostics: core.NewSignalFunc(cx, map[string][]editor.Diagnostic{}, nil),
		errorCount:  core.NewSignal(cx, 0),
		running:     core.NewSignal(cx, false),
		compiling:   core.NewSignal(cx, false),
		status:      core.NewSignal(cx, ""),
	}
}

func (s *tsWatchState) appendLog(line string) {
	if s == nil || strings.TrimSpace(line) == "" {
		return
	}
	s.mu.Lock()
	s.logs = append(s.logs, line)
	if len(s.logs) > 300 {
		s.logs = s.logs[len(s.logs)-300:]
	}
	s.mu.Unlock()
}

func (s *tsWatchState) logLines() []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.logs)
}

func isTSOrJSFile(path, fileType string) bool {
	switch strings.ToLower(strings.TrimSpace(fileType)) {
	case "typescript", "typescriptreact", "javascript", "javascriptreact":
		return true
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs":
		return true
	}
	return false
}

func isTypeScriptLanguage(path, fileType string) bool {
	switch strings.ToLower(strings.TrimSpace(fileType)) {
	case "typescript", "typescriptreact":
		return true
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".ts", ".tsx", ".mts", ".cts":
		return true
	}
	return false
}

func (w *workbench) tsWatchEnabledForProject(tree *projectTree) bool {
	if tree == nil || tree.root == nil || !tree.trusted.Get() || tree.tools == nil {
		return false
	}
	prefs := w.effectiveTypeScriptPreferences(tree.root.Path)
	if !prefs.Enabled || !prefs.ShowProjectErrors {
		return false
	}
	if prefs.TSConfigPath != "" {
		return true
	}
	hints := tree.root.ReadTypeScriptProjectHints()
	return hints.HasTSConfig
}

func (w *workbench) stopTypeScriptWatch(tree *projectTree) {
	if tree == nil || tree.problems == nil || tree.problems.tsWatch == nil {
		return
	}
	tw := tree.problems.tsWatch
	tw.gen++
	if tw.cancel != nil {
		tw.cancel()
		tw.cancel = nil
	}
	tw.running.Set(false)
	tw.compiling.Set(false)
}

func (w *workbench) startTypeScriptWatch(tree *projectTree) {
	if tree == nil || tree.problems == nil || tree.problems.tsWatch == nil {
		return
	}
	tw := tree.problems.tsWatch
	w.stopTypeScriptWatch(tree)
	if !tree.trusted.Get() || tree.tools == nil || tree.root.RequireTrust() != nil {
		tw.status.Set(locales.ProblemsTypeScriptRestricted(w.cx))
		return
	}
	prefs := w.effectiveTypeScriptPreferences(tree.root.Path)
	if !prefs.Enabled {
		tw.status.Set("")
		return
	}
	ctx, cancel := context.WithCancel(tree.tools)
	tw.cancel = cancel
	tw.gen++
	gen := tw.gen
	tw.running.Set(true)
	tw.compiling.Set(true)
	tw.status.Set(locales.ProblemsTypeScriptCompiling(w.cx))
	tw.appendLog("Starting tsc --noEmit --watch in " + tree.root.Path)

	folder := tree.root
	go func() {
		defer cancel()
		err := folder.StartTypeScriptWatch(ctx, prefs, func(snap workspace.TypeScriptWatchSnapshot) {
			if snap.LogLine != "" {
				tw.appendLog(snap.LogLine)
			}
			grouped := tsDiagnosticsToEditorMap(snap.Diagnostics)
			w.cx.Post(func() {
				if w.project.Get() != tree || tw.gen != gen {
					return
				}
				tw.running.Set(snap.Running)
				tw.compiling.Set(snap.Compiling)
				tw.diagnostics.Set(grouped)
				tw.errorCount.Set(snap.ErrorCount)
				if snap.Status != "" {
					tw.status.Set(snap.Status)
				}
			})
		})
		w.cx.Post(func() {
			if w.project.Get() != tree || tw.gen != gen {
				return
			}
			tw.running.Set(false)
			tw.compiling.Set(false)
			tw.cancel = nil
			if err != nil && ctx.Err() == nil {
				tw.appendLog("tsc watch stopped: " + err.Error())
				tw.status.Set(err.Error())
			}
		})
	}()
}

func tsDiagnosticsToEditorMap(diags []workspace.TypeScriptDiagnostic) map[string][]editor.Diagnostic {
	out := make(map[string][]editor.Diagnostic)
	for _, d := range diags {
		sev := editor.SeverityError
		switch d.Severity {
		case "warning":
			sev = editor.SeverityWarning
		case "message", "info":
			sev = editor.SeverityInfo
		}
		out[d.File] = append(out[d.File], editor.Diagnostic{
			Range: editor.Range{
				Start: editor.Position{Line: d.Line, Column: d.Column},
				End:   editor.Position{Line: d.Line, Column: max(d.Column+1, d.EndColumn)},
			},
			Severity: sev,
			Source:   "tsc",
			Code:     d.Code,
			Message:  d.Message,
		})
	}
	return out
}

func (w *workbench) showTypeScriptServerLog() {
	tree := w.project.Get()
	if tree == nil || tree.lsp == nil {
		return
	}
	tr := locales.For(w.cx)
	var lines []string
	for _, serverID := range []string{"vtsls", "typescript-language-server", "vue-language-server"} {
		for _, line := range tree.lsp.logs(serverID) {
			lines = append(lines, "["+serverID+"] "+line)
		}
	}
	if tree.problems != nil && tree.problems.tsWatch != nil {
		for _, line := range tree.problems.tsWatch.logLines() {
			lines = append(lines, "[tsc --watch] "+line)
		}
	}
	if len(lines) == 0 {
		lines = []string{tr.TsServerLogEmpty()}
	}
	tree.lsp.logDialog.Set(&lspLogDialogState{
		serverID:   "typescript",
		serverName: tr.TsServerLogTitle(),
		lines:      lines,
	})
}

// --- TypeScript Refactorings (Extract Type Alias, Extract Interface, Move to File) & Navigation ---

type tsRefactorKind string

const (
	tsRefactorExtractType      tsRefactorKind = "extract-type"
	tsRefactorExtractInterface tsRefactorKind = "extract-interface"
	tsRefactorMoveToFile       tsRefactorKind = "move-to-file"
)

type tsRefactorDialogState struct {
	tree     *projectTree
	source   *buffer
	kind     tsRefactorKind
	symbol   string
	startOff int
	endOff   int
	input    *core.Signal[string]
	message  *core.Signal[string]
	pending  *core.Signal[bool]
}

const tsRefactorDialogID = "refactor.tsDialog"

func (w *workbench) tsWebActions(projectRequired, editableRequired func(locales.Messages) string) actionCatalog {
	tsReason := func(tr locales.Messages) string {
		if why := editableRequired(tr); why != "" {
			return why
		}
		tab := w.active.Get()
		if !isTSOrJSFile(tab.path.Get(), tab.fileType) {
			return tr.TsRequiresTSFile()
		}
		return ""
	}
	return actionCatalog{
		{
			id: tsExtractTypeAliasID, label: locales.Messages.TsExtractTypeAlias, menu: locales.Messages.RefactorMenu,
			keyWhen: core.KeyAlways, editorOnly: true, reason: tsReason,
			run: func() { w.showTSRefactorDialog(tsRefactorExtractType) },
		},
		{
			id: tsExtractInterfaceID, label: locales.Messages.TsExtractInterface, menu: locales.Messages.RefactorMenu,
			keyWhen: core.KeyAlways, editorOnly: true, reason: tsReason,
			run: func() { w.showTSRefactorDialog(tsRefactorExtractInterface) },
		},
		{
			id: tsMoveToFileID, label: locales.Messages.TsMoveToFile, menu: locales.Messages.RefactorMenu,
			keyWhen: core.KeyAlways, editorOnly: true, reason: tsReason,
			run: func() { w.showTSRefactorDialog(tsRefactorMoveToFile) },
		},
		{
			id: tsGoToSourceDefinitionID, label: locales.Messages.TsGoToSourceDefinition, menu: locales.Messages.NavigateMenu,
			keyWhen: core.KeyAlways, editorOnly: true, reason: tsReason,
			run: w.goToTSSourceDefinition,
		},
		{
			id: tsShowServerLogID, label: locales.Messages.TsShowServerLog, menu: locales.Messages.ToolsMenu,
			reason: projectRequired, run: w.showTypeScriptServerLog,
		},
		{
			id: jsInsertJSDocStubID, label: locales.Messages.JsInsertJSDocStub, menu: locales.Messages.CodeMenu,
			keyWhen: core.KeyAlways, editorOnly: true, reason: tsReason,
			run: w.insertJSDocStubActive,
		},
	}
}

func (w *workbench) effectiveTSCodeStyle() workspace.TypeScriptCodeStyle {
	return workspace.NormalizeTypeScriptCodeStyle(w.effectiveCodeStyle().TypeScriptStyle)
}

func (w *workbench) showTSRefactorDialog(kind tsRefactorKind) {
	tree, tab := w.project.Get(), w.active.Get()
	if tree == nil || tab == nil {
		return
	}
	index := workspace.IndexText(tab.text)
	var startOff, endOff int
	sels := tab.ref.Selections()
	if len(sels) > 0 && sels[0].Anchor != sels[0].Head {
		a := index.Offset(workspace.Position(sels[0].Anchor))
		b := index.Offset(workspace.Position(sels[0].Head))
		startOff, endOff = min(a, b), max(a, b)
	} else {
		off := index.Offset(workspace.Position(tab.caret.Get()))
		startOff, endOff = off, off
	}

	sym := symbolAt(tab.text, workspace.Position(tab.caret.Get()))
	defaultVal := "NewType"
	switch kind {
	case tsRefactorExtractInterface:
		defaultVal = "NewInterface"
	case tsRefactorMoveToFile:
		dir := filepath.ToSlash(filepath.Dir(tab.path.Get()))
		name := sym
		if name == "" {
			name = "extracted"
		}
		ext := filepath.Ext(tab.path.Get())
		if ext == "" {
			ext = ".ts"
		}
		if dir == "." || dir == "" {
			defaultVal = strings.ToLower(name[:1]) + name[1:] + ext
		} else {
			defaultVal = dir + "/" + strings.ToLower(name[:1]) + name[1:] + ext
		}
	}

	cx := w.cx
	w.tsRefactor = &tsRefactorDialogState{
		tree:     tree,
		source:   tab,
		kind:     kind,
		symbol:   sym,
		startOff: startOff,
		endOff:   endOff,
		input:    core.NewSignal(cx, defaultVal),
		message:  core.NewSignal(cx, ""),
		pending:  core.NewSignal(cx, false),
	}
	w.openDialog.Set(tsRefactorDialogID)
}

func (w *workbench) applyTSRefactorDialog() {
	d := w.tsRefactor
	if d == nil || d.pending.Get() || w.project.Get() != d.tree {
		return
	}
	val := strings.TrimSpace(d.input.Get())
	style := w.effectiveTSCodeStyle()
	switch d.kind {
	case tsRefactorExtractType:
		plan, err := workspace.PlanTSExtractTypeAlias(d.source.text, d.startOff, d.endOff, val, style)
		if err != nil {
			d.message.Set(err.Error())
			return
		}
		w.applyInFileTSEdits(d.tree, d.source, plan.Edits)
		w.tsRefactor = nil
		w.openDialog.Set("")
		w.focusActiveEditor()

	case tsRefactorExtractInterface:
		plan, err := workspace.PlanTSExtractInterface(d.source.text, d.startOff, d.endOff, val, style)
		if err != nil {
			d.message.Set(err.Error())
			return
		}
		w.applyInFileTSEdits(d.tree, d.source, plan.Edits)
		w.tsRefactor = nil
		w.openDialog.Set("")
		w.focusActiveEditor()

	case tsRefactorMoveToFile:
		if d.symbol == "" {
			d.message.Set(locales.NoMatchingSymbols(w.cx))
			return
		}
		tree := d.tree
		srcPath := d.source.path.Get()
		openSources := w.refactorSources()
		d.pending.Set(true)
		d.message.Set("")
		go func() {
			files := collectProjectTSFiles(tree.root.Path, openSources)
			aliases := workspace.LoadProjectBundlerAliases(tree.root.Path)
			movePlan, err := workspace.PlanTSMoveToFile(tree.root.Path, srcPath, val, files, d.symbol, aliases, style)
			if err != nil {
				w.cx.Post(func() {
					if w.tsRefactor == d {
						d.pending.Set(false)
						d.message.Set(err.Error())
					}
				})
				return
			}
			// Create target file on disk first if it does not yet exist.
			if movePlan.CreateTarget {
				targetAbs := filepath.Join(tree.root.Path, filepath.FromSlash(movePlan.TargetPath))
				if mkErr := os.MkdirAll(filepath.Dir(targetAbs), 0o755); mkErr != nil {
					w.cx.Post(func() {
						if w.tsRefactor == d {
							d.pending.Set(false)
							d.message.Set(mkErr.Error())
						}
					})
					return
				}
				if wErr := os.WriteFile(targetAbs, []byte(movePlan.TargetContent), 0o644); wErr != nil {
					w.cx.Post(func() {
						if w.tsRefactor == d {
							d.pending.Set(false)
							d.message.Set(wErr.Error())
						}
					})
					return
				}
			}
			plan, err := readRefactorPlan(tree.ctx, tree.root, openSources, movePlan.FileEdits, "")
			w.cx.Post(func() {
				if w.tsRefactor != d || w.project.Get() != tree {
					return
				}
				if err != nil {
					d.pending.Set(false)
					d.message.Set(err.Error())
					return
				}
				w.applyRefactor(tree, plan, true, func(applyErr error) {
					d.pending.Set(false)
					if applyErr != nil {
						d.message.Set(applyErr.Error())
						return
					}
					w.tsRefactor = nil
					w.openDialog.Set("")
					tree.read(filepath.Dir(filepath.FromSlash(movePlan.TargetPath)))
					w.openEditor(tree.root, movePlan.TargetPath, editorOpening{})
				})
			})
		}()
	}
}

func (w *workbench) applyInFileTSEdits(tree *projectTree, tab *buffer, edits []workspace.TextEdit) {
	beforeText := tab.text
	tab.ref.Edit(workbenchTextEdits(edits))
	if tree != nil && tab.disk != nil {
		undo := &refactorPlan{
			files: []refactorFile{{
				file:   workspace.FileEdits{Path: tab.path.Get()},
				before: refactorSource{tab: tab, version: tab.version.Get(), disk: tab.disk, text: tab.text},
				after:  beforeText,
			}},
		}
		tree.refactorUndo.Set(undo)
	}
}

func collectProjectTSFiles(root string, open map[string]refactorSource) map[string]string {
	files := make(map[string]string, len(open)+16)
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == "dist" || name == "build" || name == ".next" {
				return filepath.SkipDir
			}
			return nil
		}
		if !isTSOrJSFile(d.Name(), "") {
			return nil
		}
		rel, relErr := filepath.Rel(root, p)
		if relErr != nil {
			return nil
		}
		slash := filepath.ToSlash(rel)
		if src, ok := open[slash]; ok {
			files[slash] = src.text
			return nil
		}
		if info, statErr := d.Info(); statErr == nil && info.Size() <= 2<<20 {
			if data, readErr := os.ReadFile(p); readErr == nil {
				files[slash] = string(data)
			}
		}
		return nil
	})
	for p, src := range open {
		files[filepath.ToSlash(p)] = src.text
	}
	return files
}

func (w *workbench) tsRefactorDialog(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	close := func() {
		if d := w.tsRefactor; d == nil || !d.pending.Get() {
			w.tsRefactor = nil
			w.openDialog.Set("")
			w.focusActiveEditor()
		}
	}
	return base.Dialog{
		Animation: core.ModalNone, TestID: "ts-refactor-dialog", Label: tr.RefactorMenu(),
		Open:            func() bool { return w.openDialog.Get() == tsRefactorDialogID },
		NoCloseOnEscape: true, NoCloseOnBackdropPress: true, OnCancel: close,
		BackdropStyle: core.Style{Background: core.Transparent},
		PopupStyle:    core.Style{Padding: core.All(14), Gap: 8, BorderWidth: 1, CornerRadius: 10},
		PopupStyleFunc: func() core.Style {
			size, p := cx.Env().Window(), cx.Palette()
			return core.Style{Width: core.Pt(min(460, size.Width-24)), Background: p.Colors["popup"],
				BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{core.Func(func(cx *core.Scope) core.Node {
			d := w.tsRefactor
			if d == nil {
				return nil
			}
			title := tr.TsExtractTypeAlias()
			fieldLabel := tr.TsExtractNameLabel()
			placeholder := ""
			switch d.kind {
			case tsRefactorExtractInterface:
				title = tr.TsExtractInterface()
			case tsRefactorMoveToFile:
				title = tr.TsMoveToFile()
				fieldLabel = tr.TsMoveTargetFileLabel()
				placeholder = tr.TsMoveTargetFilePlaceholder()
			}
			return core.View{Style: core.Style{Gap: 10}, Children: []core.Node{
				core.Text{Content: title, Style: core.Style{FontWeight: ui.Semibold}, StyleFunc: func() core.Style { return w.textStyle(15) }},
				ui.Input{
					TestID: "ts-refactor.input", Label: fieldLabel, Placeholder: placeholder,
					AutoFocus: true, NoAutoCorrect: true, Value: d.input.Get, Disabled: d.pending.Get,
					OnChange: func(v string) { d.input.Set(v); d.message.Set("") },
					OnSubmit: func(string) { w.applyTSRefactorDialog() },
				},
				notice(cx, "ts-refactor.error", d.message),
				core.View{Style: row.Merge(core.Style{Gap: 6, JustifyContent: core.JustifyEnd}), Children: []core.Node{
					ui.Button{TestID: "ts-refactor.cancel", Text: tr.Cancel(), Variant: ui.ButtonOutline, OnPress: close},
					ui.Button{TestID: "ts-refactor.apply", Text: tr.RefactorMenu(), Variant: ui.ButtonPrimary, Disabled: d.pending.Get, OnPress: w.applyTSRefactorDialog},
				}},
			}}
		})},
	}
}

var tsImportSpecifierAtLineRe = regexp.MustCompile(`(?:from\s+|import\s*\(|require\s*\()\s*['"]([^'"]+)['"]`)

func (w *workbench) goToTSSourceDefinition() {
	tree, tab := w.project.Get(), w.active.Get()
	if tree == nil || tab == nil {
		return
	}
	pos := tab.caret.Get()
	sym := symbolAt(tab.text, workspace.Position(pos))
	lines := strings.Split(tab.text, "\n")
	specifier := ""
	if pos.Line >= 0 && pos.Line < len(lines) {
		if m := tsImportSpecifierAtLineRe.FindStringSubmatch(lines[pos.Line]); m != nil {
			specifier = m[1]
		}
	}
	if specifier == "" && sym != "" {
		// Search file imports for the specifier that imports sym.
		for _, line := range lines {
			if strings.Contains(line, "import ") && strings.Contains(line, sym) {
				if m := tsImportSpecifierAtLineRe.FindStringSubmatch(line); m != nil {
					specifier = m[1]
					break
				}
			}
		}
	}
	relPath := tab.path.Get()
	go func() {
		aliases := workspace.LoadProjectBundlerAliases(tree.root.Path)
		target, ok := workspace.ResolveTSSourceDefinition(tree.root.Path, relPath, specifier, sym, aliases)
		w.cx.Post(func() {
			if w.project.Get() != tree {
				return
			}
			if ok && target.Path != "" {
				at := editor.Position{Line: target.Line, Column: target.Column}
				w.openEditor(tree.root, target.Path, editorOpening{position: &at})
				return
			}
			// Fall back to standard LSP Go to Declaration.
			if w.usesUnifiedLSP(tree, tab) {
				w.lspGoToDeclaration(tree, tab)
				return
			}
			w.showStatusMessage(locales.NoMatchingSymbols(w.cx))
		})
	}()
}

// --- JSDoc Stub Generation ---

func (w *workbench) smartJSDocStub(b *buffer, offset int) (smartKeyEdit, bool) {
	if b == nil || !isTSOrJSFile(b.path.Get(), b.fileType) {
		return smartKeyEdit{}, false
	}
	isTS := isTypeScriptLanguage(b.path.Get(), b.fileType)
	start, end, replacement, caretRel, ok := workspace.JSDocStubForTrigger(b.text, offset, isTS)
	if !ok {
		return smartKeyEdit{}, false
	}
	edit := smartKeyReplacement(start, end, replacement)
	edit.anchor, edit.head = caretRel, caretRel
	return edit, true
}

func (w *workbench) insertJSDocStubActive() {
	tab := w.active.Get()
	if tab == nil || (tab.disk != nil && tab.disk.ReadOnly) {
		return
	}
	w.insertJSDocStub(tab)
}

func (w *workbench) insertJSDocStub(tab *buffer) bool {
	if tab == nil || !isTSOrJSFile(tab.path.Get(), tab.fileType) {
		return false
	}
	index := workspace.IndexText(tab.text)
	offset := index.Offset(workspace.Position(tab.caret.Get()))
	isTS := isTypeScriptLanguage(tab.path.Get(), tab.fileType)
	insertAt, replacement, caretRel, ok := workspace.JSDocStubForDeclaration(tab.text, offset, isTS)
	if !ok {
		return false
	}
	edit := smartKeyReplacement(insertAt, insertAt, replacement)
	edit.anchor, edit.head = caretRel, caretRel
	return tab.applySmartKeyEdits(index, []smartKeyEdit{edit})
}

// --- CSS Custom Properties, Tailwind & styled-components Insight ---

func (w *workbench) projectCSSCustomProperties(tree *projectTree) map[string]workspace.CSSCustomProperty {
	if tree == nil || tree.root == nil {
		return nil
	}
	props := workspace.ScanProjectCSSCustomProperties(tree.root.Path)
	// Merge unsaved open buffer CSS custom properties so edits are reflected immediately.
	openFiles := make(map[string]string)
	for _, tab := range w.allTabs() {
		if tab.disk != nil && strings.Contains(tab.text, "--") {
			openFiles[tab.path.Get()] = tab.text
		}
	}
	if len(openFiles) > 0 {
		openProps := workspace.ScanCSSCustomProperties(openFiles)
		if props == nil {
			props = make(map[string]workspace.CSSCustomProperty, len(openProps))
		}
		maps.Copy(props, openProps)
	}
	return props
}

func (w *workbench) styledCSSDiagnostics(b *buffer) []editor.Diagnostic {
	if b == nil || !isTSOrJSFile(b.path.Get(), b.fileType) || !strings.Contains(b.text, "`") {
		return nil
	}
	var cssVars map[string]workspace.CSSCustomProperty
	if tree := w.project.Get(); tree != nil && tree.cssVars != nil {
		cssVars = tree.cssVars.Get()
	}
	raw := workspace.DiagnoseStyledComponents(b.text, cssVars)
	if len(raw) == 0 {
		return nil
	}
	out := make([]editor.Diagnostic, 0, len(raw))
	for _, d := range raw {
		sev := editor.SeverityWarning
		if d.Severity == "error" {
			sev = editor.SeverityError
		}
		out = append(out, editor.Diagnostic{
			Range: editor.Range{
				Start: editor.Position{Line: d.StartLine, Column: d.StartCol},
				End:   editor.Position{Line: d.EndLine, Column: d.EndCol},
			},
			Severity: sev,
			Source:   "styled-css",
			Code:     d.Code,
			Message:  d.Message,
		})
	}
	return out
}

func (w *workbench) refreshProjectCSSVars(tree *projectTree) {
	if tree == nil || tree.root == nil || tree.cssVars == nil {
		return
	}
	go func() {
		props := workspace.ScanProjectCSSCustomProperties(tree.root.Path)
		w.cx.Post(func() {
			if w.project.Get() == tree && tree.cssVars != nil {
				tree.cssVars.Set(props)
			}
		})
	}()
}

func (w *workbench) webCompletionItems(b *buffer, request editor.CompletionRequest) []editor.CompletionItem {
	if b == nil {
		return nil
	}
	lang := strings.ToLower(strings.TrimSpace(b.fileType))
	switch lang {
	case "css", "scss", "sass", "less", "html", "vue", "svelte", "astro",
		"javascript", "javascriptreact", "typescript", "typescriptreact":
	default:
		return nil
	}
	tree := w.project.Get()
	var cssVars map[string]workspace.CSSCustomProperty
	if tree != nil && tree.cssVars != nil {
		cssVars = tree.cssVars.Get()
		if len(cssVars) == 0 && tree.root != nil {
			cssVars = w.projectCSSCustomProperties(tree)
			tree.cssVars.Set(cssVars)
		}
	}
	// Also scan current buffer for local CSS custom properties.
	if strings.Contains(b.text, "--") {
		local := workspace.ScanCSSCustomProperties(map[string]string{b.path.Get(): b.text})
		if len(local) > 0 {
			merged := make(map[string]workspace.CSSCustomProperty, len(cssVars)+len(local))
			maps.Copy(merged, cssVars)
			maps.Copy(merged, local)
			cssVars = merged
		}
	}

	index := workspace.IndexText(b.text)
	offset := index.Offset(workspace.Position(request.Position))
	from := completionQueryStartPosition(b.text, request)
	to := request.Position

	var raw []workspace.StyledCSSCompletion
	// 1. Inside styled-components / emotion template literal
	if isTSOrJSFile(b.path.Get(), lang) {
		if styled := workspace.StyledCSSCompletionsAt(b.text, offset, cssVars); len(styled) > 0 {
			raw = append(raw, styled...)
		}
	}
	// 2. CSS var(--...) completion in stylesheets / HTML / Vue
	lineStart := strings.LastIndexByte(b.text[:offset], '\n') + 1
	before := b.text[lineStart:offset]
	if idx := strings.LastIndex(before, "var("); idx >= 0 && !strings.Contains(before[idx:], ")") {
		prefix := strings.TrimSpace(before[idx+4:])
		from = editor.Position{Line: request.Position.Line, Column: max(0, request.Position.Column-workspace.UTF16Len(prefix))}
		raw = append(raw, workspace.CSSVarCompletions(cssVars, prefix, false)...)
	} else if strings.HasPrefix(request.Query, "--") {
		raw = append(raw, workspace.CSSVarCompletions(cssVars, request.Query, false)...)
	}
	// 3. Tailwind CSS color class completion
	if tw := workspace.TailwindColorCompletions(request.Query); len(tw) > 0 {
		raw = append(raw, tw...)
	}

	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]editor.CompletionItem, 0, len(raw))
	for _, c := range raw {
		if seen[c.Label] {
			continue
		}
		seen[c.Label] = true
		detail := c.Detail
		if c.HasColor && !strings.Contains(detail, "#") {
			detail = c.Color.HexString() + " " + detail
		}
		out = append(out, editor.CompletionItem{
			Label:      c.Label,
			InsertText: c.InsertText,
			Detail:     strings.TrimSpace(detail),
			Kind:       editor.CompletionKind(c.Kind),
			Range:      &editor.Range{Start: from, End: to},
		})
	}
	return out
}

func completionSwatchColor(item editor.CompletionItem) (core.Color, bool) {
	if item.Kind != "color" {
		return core.Transparent, false
	}
	// Extract first #hex token from item.Detail
	idx := strings.IndexByte(item.Detail, '#')
	if idx < 0 {
		return core.Transparent, false
	}
	end := idx + 1
	for end < len(item.Detail) && strings.ContainsRune("0123456789abcdefABCDEF", rune(item.Detail[end])) {
		end++
	}
	return cssHexColor(item.Detail[idx+1 : end])
}

func formatDiagnosticPosition(d editor.Diagnostic) string {
	if d.Range.Start.Column > 0 || d.Source == "tsc" {
		return ":" + strconv.Itoa(d.Range.Start.Line+1) + ":" + strconv.Itoa(d.Range.Start.Column+1)
	}
	return ":" + strconv.Itoa(d.Range.Start.Line+1)
}
