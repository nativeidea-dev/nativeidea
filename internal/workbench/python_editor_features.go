package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	pythonCreateTestID      = "python.createTest"
	pythonChangeSignatureID = "python.changeSignature"
	pythonMoveSymbolID      = "python.moveSymbol"
)

type pythonChangeSignatureDialogState struct {
	tree       *projectTree
	source     *buffer
	oldSig     workspace.PythonFunctionSignature
	name       *core.Signal[string]
	paramsText *core.Signal[string]
	returnType *core.Signal[string]
	message    *core.Signal[string]
	pending    *core.Signal[bool]
	preview    *core.Signal[*refactorPlan]
}

type pythonMoveSymbolDialogState struct {
	tree       *projectTree
	source     *buffer
	caretLine  int
	targetPath *core.Signal[string]
	message    *core.Signal[string]
	pending    *core.Signal[bool]
	preview    *core.Signal[*refactorPlan]
}

func (w *workbench) pythonEditorActions(projectRequired, editorRequired func(locales.Messages) string) actionCatalog {
	pythonEditable := func(tr locales.Messages) string {
		if why := editorRequired(tr); why != "" {
			return why
		}
		tab := w.active.Get()
		if !pythonFile(tab.path.Get()) && editorLanguage(tab.fileType) != "python" {
			return tr.RequiresPythonFile()
		}
		return ""
	}
	return actionCatalog{
		{
			id: pythonCreateTestID, label: locales.Messages.PythonCreateTest, menu: locales.Messages.CodeMenu,
			editorOnly: true, reason: pythonEditable, run: w.createPytestTestForActive,
		},
		{
			id: pythonChangeSignatureID, label: locales.Messages.PythonChangeSignature, menu: locales.Messages.RefactorMenu,
			editorOnly: true, reason: pythonEditable, run: w.showPythonChangeSignature,
		},
		{
			id: pythonMoveSymbolID, label: locales.Messages.PythonMoveSymbol, menu: locales.Messages.RefactorMenu,
			editorOnly: true, reason: pythonEditable, run: w.showPythonMoveSymbol,
		},
	}
}

func (w *workbench) openPythonBuffersMap() map[string]string {
	out := make(map[string]string)
	for _, b := range w.allTabs() {
		if b != nil && b.disk != nil && b.disk.Kind == workspace.TextFile {
			p := filepath.ToSlash(b.path.Get())
			if strings.HasSuffix(strings.ToLower(p), ".py") {
				out[p] = b.text
			}
		}
	}
	return out
}

// tryPythonNavigation attempts Django reverse()/render(), Flask render_template(), template tags,
// and pytest fixture Go-to-Definition before falling back to LSP.
func (w *workbench) tryPythonNavigation(tree *projectTree, tab *buffer) bool {
	if tree == nil || tab == nil {
		return false
	}
	path := tab.path.Get()
	isPy := pythonFile(path) || editorLanguage(tab.fileType) == "python"
	isTpl := workspace.IsPythonTemplateFile(path)
	if !isPy && !isTpl {
		return false
	}
	pos := workspace.Position(tab.caret.Get())
	root := tree.root.Path

	// 1. Django reverse()/render(), Flask render_template(), template tags
	if locs := workspace.ResolvePythonFrameworkNavigation(root, path, tab.text, pos); len(locs) > 0 {
		if len(locs) == 1 {
			w.openSourceLocation(tree, locs[0])
		} else {
			w.showSourceLocations(tree, locs)
		}
		return true
	}

	// 2. pytest fixture Go-to-Definition
	if isPy {
		if loc, ok := workspace.ResolvePytestFixtureDefinition(root, path, tab.text, pos, w.openPythonBuffersMap()); ok {
			w.openSourceLocation(tree, loc)
			return true
		}
	}
	return false
}

// pythonCompletionItems returns Django URL/template and pytest fixture completions for the current editor request.
func (w *workbench) pythonCompletionItems(tree *projectTree, b *buffer, request editor.CompletionRequest) []editor.CompletionItem {
	if tree == nil || b == nil {
		return nil
	}
	path := b.path.Get()
	isPy := pythonFile(path) || editorLanguage(b.fileType) == "python"
	isTpl := workspace.IsPythonTemplateFile(path)
	if !isPy && !isTpl {
		return nil
	}
	pos := workspace.Position(request.Position)
	from := completionQueryStartPosition(b.text, request)
	to := request.Position
	var out []editor.CompletionItem

	for _, item := range workspace.CompletePythonFrameworkStrings(tree.root.Path, path, b.text, pos) {
		kind := editor.CompletionKind("value")
		if item.Kind == "template" {
			kind = editor.CompletionKind("file")
		}
		out = append(out, editor.CompletionItem{
			Label:      item.Label,
			Detail:     item.Detail,
			InsertText: item.Label,
			Range:      &editor.Range{Start: from, End: to},
			Kind:       kind,
		})
	}
	if isPy {
		for _, fx := range workspace.CompletePytestFixtures(tree.root.Path, path, b.text, pos, w.openPythonBuffersMap()) {
			detail := "pytest fixture (" + fx.Scope + ")"
			if fx.Path != "" {
				detail += " — " + fx.Path
			}
			out = append(out, editor.CompletionItem{
				Label:         fx.Name,
				Detail:        detail,
				InsertText:    fx.Name,
				Range:         &editor.Range{Start: from, End: to},
				Kind:          editor.CompletionKind("function"),
				Documentation: fx.Doc,
			})
		}
	}
	return out
}

// pythonIntentionItems builds Alt+Enter context actions for Python files:
// auto-import from .dist-info / project / stdlib, Create pytest Test, and django-types hint.
func (w *workbench) pythonIntentionItems(tree *projectTree, tab *buffer) []desktop.MenuItem {
	if tree == nil || tab == nil || (tab.disk != nil && tab.disk.ReadOnly) {
		return nil
	}
	path := tab.path.Get()
	if !pythonFile(path) && editorLanguage(tab.fileType) != "python" {
		return nil
	}
	tr := locales.For(w.cx)
	version := tab.version.Get()
	pos := workspace.Position(tab.caret.Get())
	var items []desktop.MenuItem

	// 1. Auto-import from installed .dist-info packages, project modules, and stdlib
	interp := tree.pythonSDK.Get()
	if !interp.Valid || interp.Path == "" {
		interp = w.effectivePythonInterpreter(tree.root.Path)
	}
	candidates := workspace.PythonAutoImportCandidates(tree.root.Path, interp.SitePackages, path, tab.text, pos)
	for i, cand := range candidates {
		if i >= 6 {
			break
		}
		c := cand
		label := tr.PythonAutoImportAction(c.Symbol, c.Module)
		if strings.HasPrefix(c.ImportStmt, "import ") {
			label = tr.PythonAutoImportModuleAction(c.Module)
		}
		items = append(items, desktop.MenuItem{
			Label: label,
			OnSelect: func() {
				if w.project.Get() == tree && w.active.Get() == tab && tab.version.Get() == version {
					edit := workspace.ComputePythonImportInsertion(tab.text, c.ImportStmt)
					tab.ref.Edit(workbenchTextEdits([]workspace.TextEdit{edit}))
				}
			},
		})
	}

	// 2. Offer django-types hint when editing Django models without django-types installed
	if strings.Contains(tab.text, "models.Model") && tree.trusted.Get() && interp.Path != "" {
		if dj := workspace.DetectDjangoProject(tree.root.Path); dj != nil && !workspace.DjangoHasTypesPackage(interp.SitePackages) {
			pyPath := interp.Path
			items = append(items, desktop.MenuItem{
				Label: tr.PythonDjangoTypesInstall(),
				OnSelect: func() {
					ctx := tree.tools
					if ctx == nil {
						ctx = w.workbenchContext()
					}
					go func() {
						out, err := workspace.InstallPythonPackage(ctx, pyPath, "django-types", true)
						w.cx.Post(func() {
							if w.project.Get() != tree {
								return
							}
							if err != nil {
								msg := err.Error()
								if out != "" {
									msg = out
								}
								w.notifyGroup(tree, notificationSystem, icons.Warning, "django-types", msg)
								return
							}
							w.pythonRevision.Update(func(n uint64) uint64 { return n + 1 })
							w.notifyGroup(tree, notificationSystem, icons.Success, "django-types", tr.SettingsPythonPackagesInstalled("django-types"))
						})
					}()
				},
			})
		}
	}

	// 3. Create pytest Test stub when on a non-test Python function
	if !workspace.IsPythonTestFile(path) {
		if _, ok := workspace.ParsePythonFunctionSignatureAt(tab.text, pos.Line); ok {
			items = append(items, desktop.MenuItem{
				Label:    tr.PythonCreateTest(),
				OnSelect: w.createPytestTestForActive,
			})
		}
	}

	return items
}

func (w *workbench) createPytestTestForActive() {
	tree, tab := w.project.Get(), w.active.Get()
	if tree == nil || tab == nil {
		return
	}
	tr := locales.For(w.cx)
	path := tab.path.Get()
	caretLine := tab.caret.Get().Line

	stub, err := workspace.GeneratePytestStub(tree.root.Path, path, tab.text, caretLine, "", "")
	if err != nil {
		w.showWorkbenchError(tr.PythonCreateTest(), err.Error())
		return
	}
	absTarget := filepath.Join(tree.root.Path, filepath.FromSlash(stub.TestRelPath))
	existing := ""
	if data, readErr := os.ReadFile(absTarget); readErr == nil {
		existing = string(data)
		stub, err = workspace.GeneratePytestStub(tree.root.Path, path, tab.text, caretLine, "", existing)
		if err != nil {
			w.showWorkbenchError(tr.PythonCreateTest(), err.Error())
			return
		}
	}
	if err := os.MkdirAll(filepath.Dir(absTarget), 0o755); err != nil {
		w.showWorkbenchError(tr.PythonCreateTest(), err.Error())
		return
	}
	if err := os.WriteFile(absTarget, []byte(stub.StubCode), 0o644); err != nil {
		w.showWorkbenchError(tr.PythonCreateTest(), err.Error())
		return
	}
	tree.revision.Update(func(n int) int { return n + 1 })
	w.openEditor(tree.root, stub.TestRelPath, editorOpening{})
	w.notifyGroup(tree, notificationSystem, icons.Success, tr.PythonCreateTest(), tr.PythonCreateTestCreated(stub.TestRelPath))
}

func (w *workbench) previewPythonLocalRename(r *renameGo, newName string) {
	tree := r.tree
	path := r.source.path.Get()
	sourceText := r.source.text
	original := w.refactorSources()
	openPyMap := w.openPythonBuffersMap()
	includeComments := r.searchCommentsStrings != nil && r.searchCommentsStrings.Get()

	r.pending.Set(true)
	r.preview.Set(nil)
	r.message.Set("")
	go func() {
		var fileEdits []workspace.FileEdits
		if fxEdits, _, fxOK := workspace.PlanPytestFixtureRename(tree.root.Path, path, sourceText, r.position, newName, openPyMap); fxOK {
			fileEdits = fxEdits
		}
		if includeComments {
			csEdits := workspace.FindPythonCommentAndStringOccurrences(tree.root.Path, r.oldName, newName, openPyMap)
			fileEdits = workspace.MergeFileEdits(fileEdits, csEdits)
		}
		var plan *refactorPlan
		var err error
		if len(fileEdits) > 0 {
			plan, err = readRefactorPlan(tree.ctx, tree.root, original, fileEdits, r.oldName)
		} else {
			err = errors.New("no rename occurrences found")
		}
		w.cx.Post(func() {
			if w.renameGo != r || w.project.Get() != tree || w.openDialog.Get() != renameGoID {
				return
			}
			r.pending.Set(false)
			if err != nil {
				r.message.Set(err.Error())
			} else if w.refactorCurrent(plan) {
				r.preview.Set(plan)
			} else {
				r.message.Set(locales.SearchResultsChanged(w.cx))
			}
		})
	}()
}

// --- Change Signature Dialog ---

func formatParamsEditableString(params []workspace.PythonParamSpec) string {
	parts := make([]string, 0, len(params))
	for _, p := range params {
		s := p.Name
		if p.Annotation != "" {
			s += ": " + p.Annotation
		}
		if p.Default != "" {
			s += " = " + p.Default
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, ", ")
}

func parseParamsEditableString(raw string, orig []workspace.PythonParamSpec) []workspace.PythonParamSpec {
	var out []workspace.PythonParamSpec
	origSet := make(map[string]bool, len(orig))
	for _, p := range orig {
		origSet[p.Name] = true
	}
	for _, chunk := range strings.Split(raw, ",") {
		p := strings.TrimSpace(chunk)
		if p == "" {
			continue
		}
		spec := workspace.PythonParamSpec{}
		if namePart, defPart, hasEq := strings.Cut(p, "="); hasEq {
			spec.Default = strings.TrimSpace(defPart)
			p = strings.TrimSpace(namePart)
		}
		if namePart, annPart, hasColon := strings.Cut(p, ":"); hasColon {
			spec.Annotation = strings.TrimSpace(annPart)
			p = strings.TrimSpace(namePart)
		}
		spec.Name = p
		if origSet[spec.Name] {
			spec.OrigName = spec.Name
		}
		out = append(out, spec)
	}
	return out
}

func (w *workbench) showPythonChangeSignature() {
	tree, tab := w.project.Get(), w.active.Get()
	if tree == nil || tab == nil {
		return
	}
	sig, ok := workspace.ParsePythonFunctionSignatureAt(tab.text, tab.caret.Get().Line)
	if !ok {
		w.showStatusMessage(locales.NoMatchingSymbols(w.cx))
		return
	}
	cx := w.cx
	w.pyChangeSig = &pythonChangeSignatureDialogState{
		tree:       tree,
		source:     tab,
		oldSig:     sig,
		name:       core.NewSignal(cx, sig.Name),
		paramsText: core.NewSignal(cx, formatParamsEditableString(sig.Params)),
		returnType: core.NewSignal(cx, sig.ReturnType),
		message:    core.NewSignal(cx, ""),
		pending:    core.NewSignal(cx, false),
		preview:    core.NewSignal(cx, (*refactorPlan)(nil)),
	}
	w.openDialog.Set(pythonChangeSignatureID)
}

func (w *workbench) previewPythonChangeSignature() {
	st := w.pyChangeSig
	if st == nil || st.pending.Get() {
		return
	}
	tree := st.tree
	if w.project.Get() != tree || w.active.Get() != st.source {
		return
	}
	newSig := st.oldSig
	newSig.Name = strings.TrimSpace(st.name.Get())
	newSig.ReturnType = strings.TrimSpace(st.returnType.Get())
	newSig.Params = parseParamsEditableString(st.paramsText.Get(), st.oldSig.Params)

	interp := tree.pythonSDK.Get()
	original := w.refactorSources()
	openMap := w.openPythonBuffersMap()
	path := st.source.path.Get()
	text := st.source.text
	trusted := tree.trusted.Get()

	st.pending.Set(true)
	st.preview.Set(nil)
	st.message.Set("")
	go func() {
		ctx := tree.ctx
		edits, err := workspace.PlanPythonChangeSignature(ctx, tree.root.Path, interp.Path, trusted, path, text, st.oldSig, newSig, openMap)
		var plan *refactorPlan
		if err == nil {
			plan, err = readRefactorPlan(ctx, tree.root, original, edits, "")
		}
		w.cx.Post(func() {
			if w.pyChangeSig != st || w.project.Get() != tree || w.openDialog.Get() != pythonChangeSignatureID {
				return
			}
			st.pending.Set(false)
			if err != nil {
				st.message.Set(err.Error())
			} else if w.refactorCurrent(plan) {
				st.preview.Set(plan)
			} else {
				st.message.Set(locales.SearchResultsChanged(w.cx))
			}
		})
	}()
}

func (w *workbench) pythonChangeSignatureDialog(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	closeDialog := func() {
		if !w.confirming {
			w.pyChangeSig = nil
			w.openDialog.Set("")
			w.focusActiveEditor()
		}
	}
	return base.Dialog{
		Animation: core.ModalNone, TestID: "python-change-signature-dialog", Label: tr.PythonChangeSignature(),
		Open:            func() bool { return w.openDialog.Get() == pythonChangeSignatureID },
		NoCloseOnEscape: true, NoCloseOnBackdropPress: true, OnCancel: closeDialog,
		BackdropStyle: core.Style{Background: core.Transparent},
		PopupStyle:    core.Style{Padding: core.All(14), Gap: 8, BorderWidth: 1, CornerRadius: 10},
		PopupStyleFunc: func() core.Style {
			size, p := cx.Env().Window(), cx.Palette()
			return core.Style{Width: core.Pt(min(640, size.Width-24)), MaxHeight: core.Pt(size.Height - 24),
				Background: p.Colors["popup"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{core.Func(func(cx *core.Scope) core.Node {
			st := w.pyChangeSig
			if st == nil {
				return nil
			}
			apply := func() {
				if plan := st.preview.Get(); plan != nil {
					st.pending.Set(true)
					w.applyRefactor(st.tree, plan, true, func(err error) {
						st.pending.Set(false)
						if err == nil {
							closeDialog()
							return
						}
						if errors.Is(err, workspace.ErrChanged) {
							st.message.Set(tr.RefactoringChanged())
						} else {
							st.message.Set(err.Error())
						}
					})
				}
			}
			return core.View{Style: core.Style{Gap: 9}, Children: []core.Node{
				core.Text{Content: tr.PythonChangeSignatureTitle(st.oldSig.Name), Style: core.Style{FontWeight: ui.Semibold}, StyleFunc: func() core.Style { return w.textStyle(15) }},
				ui.Input{TestID: "python.changeSig.name", Label: tr.ConfigurationName(), AutoFocus: true, NoAutoCorrect: true,
					Value: st.name.Get, Disabled: st.pending.Get, OnChange: func(v string) { st.name.Set(v); st.preview.Set(nil) }},
				ui.Input{TestID: "python.changeSig.params", Label: tr.PythonChangeSignatureParams(), Placeholder: tr.PythonChangeSignatureParams(), NoAutoCorrect: true,
					Value: st.paramsText.Get, Disabled: st.pending.Get, OnChange: func(v string) { st.paramsText.Set(v); st.preview.Set(nil) },
					OnSubmit: func(string) { w.previewPythonChangeSignature() }},
				ui.Input{TestID: "python.changeSig.return", Label: tr.PythonChangeSignatureReturn(), Placeholder: tr.PythonChangeSignatureReturn(), NoAutoCorrect: true,
					Value: st.returnType.Get, Disabled: st.pending.Get, OnChange: func(v string) { st.returnType.Set(v); st.preview.Set(nil) }},
				core.Dynamic(func(cx *core.Scope) core.Node {
					plan := st.preview.Get()
					if plan == nil {
						return nil
					}
					children := []core.Node{core.Text{Content: tr.RefactoringFiles(strconv.Itoa(len(plan.files))), StyleFunc: func() core.Style { return w.textStyle(labelSize) }}}
					for _, f := range plan.files {
						children = append(children, core.Text{Content: f.file.Path, Style: core.Style{FontWeight: ui.Semibold}})
					}
					return core.Scroll{TestID: "python.changeSig.preview", Style: core.Style{MaxHeight: core.Pt(240)}, Children: []core.Node{
						core.View{Style: core.Style{Gap: 4, Padding: core.All(6)}, Children: children},
					}}
				}),
				notice(cx, "python.changeSig.error", st.message),
				core.View{Style: row.Merge(core.Style{Gap: 6, JustifyContent: core.JustifyEnd}), Children: []core.Node{
					ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, OnPress: closeDialog},
					ui.Button{TestID: "python.changeSig.compute", Text: tr.SearchPreview(), Variant: ui.ButtonOutline, Disabled: st.pending.Get, OnPress: w.previewPythonChangeSignature},
					ui.Button{TestID: "python.changeSig.apply", Text: tr.RefactorMenu(), Variant: ui.ButtonPrimary, Disabled: func() bool {
						p := st.preview.Get()
						return st.pending.Get() || p == nil || len(p.files) == 0
					}, OnPress: apply},
				}},
			}}
		})},
	}
}

// --- Move Symbol Dialog ---

func (w *workbench) showPythonMoveSymbol() {
	tree, tab := w.project.Get(), w.active.Get()
	if tree == nil || tab == nil {
		return
	}
	cx := w.cx
	dir := filepath.Dir(tab.path.Get())
	defaultTarget := "helpers.py"
	if dir != "." && dir != "" {
		defaultTarget = filepath.ToSlash(filepath.Join(dir, "helpers.py"))
	}
	w.pyMoveSymbol = &pythonMoveSymbolDialogState{
		tree:       tree,
		source:     tab,
		caretLine:  tab.caret.Get().Line,
		targetPath: core.NewSignal(cx, defaultTarget),
		message:    core.NewSignal(cx, ""),
		pending:    core.NewSignal(cx, false),
		preview:    core.NewSignal(cx, (*refactorPlan)(nil)),
	}
	w.openDialog.Set(pythonMoveSymbolID)
}

func (w *workbench) previewPythonMoveSymbol() {
	st := w.pyMoveSymbol
	if st == nil || st.pending.Get() {
		return
	}
	tree := st.tree
	if w.project.Get() != tree || w.active.Get() != st.source {
		return
	}
	dstRel := filepath.ToSlash(filepath.Clean(strings.TrimSpace(st.targetPath.Get())))
	if !filepath.IsLocal(dstRel) || !strings.HasSuffix(strings.ToLower(dstRel), ".py") {
		st.message.Set("Target must be a project-local .py path")
		return
	}
	// Ensure target file exists so readRefactorPlan can read its disk document.
	absDst := filepath.Join(tree.root.Path, filepath.FromSlash(dstRel))
	if _, err := os.Stat(absDst); os.IsNotExist(err) {
		_ = os.MkdirAll(filepath.Dir(absDst), 0o755)
		_ = os.WriteFile(absDst, []byte(""), 0o644)
	}
	dstText := ""
	if openBuf := w.openPythonBuffersMap()[dstRel]; openBuf != "" {
		dstText = openBuf
	} else if data, err := os.ReadFile(absDst); err == nil {
		dstText = string(data)
	}

	interp := tree.pythonSDK.Get()
	original := w.refactorSources()
	openMap := w.openPythonBuffersMap()
	srcRel := st.source.path.Get()
	srcText := st.source.text
	trusted := tree.trusted.Get()

	st.pending.Set(true)
	st.preview.Set(nil)
	st.message.Set("")
	go func() {
		ctx := tree.ctx
		_, edits, err := workspace.PlanPythonMoveSymbol(ctx, tree.root.Path, interp.Path, trusted, srcRel, srcText, dstRel, dstText, st.caretLine, openMap)
		var plan *refactorPlan
		if err == nil {
			plan, err = readRefactorPlan(ctx, tree.root, original, edits, "")
		}
		w.cx.Post(func() {
			if w.pyMoveSymbol != st || w.project.Get() != tree || w.openDialog.Get() != pythonMoveSymbolID {
				return
			}
			st.pending.Set(false)
			if err != nil {
				st.message.Set(err.Error())
			} else if w.refactorCurrent(plan) {
				st.preview.Set(plan)
			} else {
				st.message.Set(locales.SearchResultsChanged(w.cx))
			}
		})
	}()
}

func (w *workbench) pythonMoveSymbolDialog(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	closeDialog := func() {
		if !w.confirming {
			w.pyMoveSymbol = nil
			w.openDialog.Set("")
			w.focusActiveEditor()
		}
	}
	return base.Dialog{
		Animation: core.ModalNone, TestID: "python-move-symbol-dialog", Label: tr.PythonMoveSymbolTitle(),
		Open:            func() bool { return w.openDialog.Get() == pythonMoveSymbolID },
		NoCloseOnEscape: true, NoCloseOnBackdropPress: true, OnCancel: closeDialog,
		BackdropStyle: core.Style{Background: core.Transparent},
		PopupStyle:    core.Style{Padding: core.All(14), Gap: 8, BorderWidth: 1, CornerRadius: 10},
		PopupStyleFunc: func() core.Style {
			size, p := cx.Env().Window(), cx.Palette()
			return core.Style{Width: core.Pt(min(600, size.Width-24)), MaxHeight: core.Pt(size.Height - 24),
				Background: p.Colors["popup"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{core.Func(func(cx *core.Scope) core.Node {
			st := w.pyMoveSymbol
			if st == nil {
				return nil
			}
			apply := func() {
				if plan := st.preview.Get(); plan != nil {
					st.pending.Set(true)
					w.applyRefactor(st.tree, plan, true, func(err error) {
						st.pending.Set(false)
						if err == nil {
							closeDialog()
							return
						}
						if errors.Is(err, workspace.ErrChanged) {
							st.message.Set(tr.RefactoringChanged())
						} else {
							st.message.Set(err.Error())
						}
					})
				}
			}
			return core.View{Style: core.Style{Gap: 9}, Children: []core.Node{
				core.Text{Content: tr.PythonMoveSymbolTitle(), Style: core.Style{FontWeight: ui.Semibold}, StyleFunc: func() core.Style { return w.textStyle(15) }},
				ui.Input{TestID: "python.moveSymbol.target", Label: tr.PythonMoveSymbolTarget(), Placeholder: tr.PythonMoveSymbolTarget(), AutoFocus: true, NoAutoCorrect: true,
					Value: st.targetPath.Get, Disabled: st.pending.Get, OnChange: func(v string) { st.targetPath.Set(v); st.preview.Set(nil) },
					OnSubmit: func(string) { w.previewPythonMoveSymbol() }},
				core.Dynamic(func(cx *core.Scope) core.Node {
					plan := st.preview.Get()
					if plan == nil {
						return nil
					}
					children := []core.Node{core.Text{Content: tr.RefactoringFiles(strconv.Itoa(len(plan.files))), StyleFunc: func() core.Style { return w.textStyle(labelSize) }}}
					for _, f := range plan.files {
						children = append(children, core.Text{Content: f.file.Path, Style: core.Style{FontWeight: ui.Semibold}})
					}
					return core.Scroll{TestID: "python.moveSymbol.preview", Style: core.Style{MaxHeight: core.Pt(220)}, Children: []core.Node{
						core.View{Style: core.Style{Gap: 4, Padding: core.All(6)}, Children: children},
					}}
				}),
				notice(cx, "python.moveSymbol.error", st.message),
				core.View{Style: row.Merge(core.Style{Gap: 6, JustifyContent: core.JustifyEnd}), Children: []core.Node{
					ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, OnPress: closeDialog},
					ui.Button{TestID: "python.moveSymbol.compute", Text: tr.SearchPreview(), Variant: ui.ButtonOutline, Disabled: st.pending.Get, OnPress: w.previewPythonMoveSymbol},
					ui.Button{TestID: "python.moveSymbol.apply", Text: tr.RefactorMenu(), Variant: ui.ButtonPrimary, Disabled: func() bool {
						p := st.preview.Get()
						return st.pending.Get() || p == nil || len(p.files) == 0
					}, OnPress: apply},
				}},
			}}
		})},
	}
}
