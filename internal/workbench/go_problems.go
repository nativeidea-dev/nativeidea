package workbench

import (
	"maps"
	"reflect"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/gols"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	problemsToolID    = "toolwindow.problems"
	nextProblemID     = "navigate.nextError"
	previousProblemID = "navigate.prevError"
)

type goProblems struct {
	wholeProject *core.Signal[bool]
	tsTab        *core.Signal[bool]
	tsWatch      *tsWatchState
	filter       *core.Signal[[3]bool]
	ref          base.TreeRef
	reports      *core.Signal[map[string]goProblemFile]
	lastSeqGen   uint64
	lastSeq      map[string]uint64
}

type goProblemFile struct {
	text  string
	items []editor.Diagnostic
}

type goProblem struct {
	id   string
	path string
	editor.Diagnostic
}

func newGoProblems(cx *core.Scope) *goProblems {
	return &goProblems{
		wholeProject: core.NewSignal(cx, false),
		tsTab:        core.NewSignal(cx, false),
		tsWatch:      newTSWatchState(cx),
		filter:       core.NewSignal(cx, [3]bool{true, true, true}),
		reports:      core.NewSignalFunc(cx, map[string]goProblemFile{}, nil),
		lastSeq:      make(map[string]uint64),
	}
}

func (w *workbench) receiveGoDiagnostics(tree *projectTree, session *goSession, d gols.Diagnostics) {
	seq := session.diagSeq.Add(1)
	go func() {
		client, err := session.wait(tree.ctx)
		if err != nil {
			return
		}
		path, text, ok := client.DiagnosticDocument(d)
		if !ok {
			return
		}
		w.cx.Post(func() {
			if tree.ctx.Err() != nil || tree.goService.GetUntracked() != session {
				return
			}
			// P2-4: Scope diagnostic lastSeq strictly by Go session generation so
			// a restarted/re-trusted session's diagSeq=1 is never dropped by a
			// previous session's higher lastSeq!
			if tree.problems.lastSeqGen != session.gen {
				clear(tree.problems.lastSeq)
				tree.problems.lastSeqGen = session.gen
			}
			if seq < tree.problems.lastSeq[path] {
				return
			}
			items := make([]editor.Diagnostic, 0, len(d.Items))
			for _, item := range d.Items {
				severity := item.Severity - 1
				if item.Severity < 1 || item.Severity > 4 {
					severity = 0
				}
				items = append(items, editor.Diagnostic{
					Range:    editor.Range{Start: editor.Position(gols.WorkbenchPosition(item.Range.Start)), End: editor.Position(gols.WorkbenchPosition(item.Range.End))},
					Severity: editor.Severity(severity), Source: item.Source, Message: item.Message, Code: string(item.Code),
				})
			}
			var tab *buffer
			for _, b := range w.projectTreeBuffers(tree) {
				if b.path.Get() == path {
					tab = b
					break
				}
			}
			if tab == nil || tab.text != text {
				return
			}
			tree.problems.lastSeq[path] = seq
			seen := noteInspectionCodes(w.inspectionSeenCodes.Get(), "gopls", items)
			if !reflect.DeepEqual(seen, w.inspectionSeenCodes.Get()) {
				w.storeSetting(w.inspectionSeenCodes.Set(seen))
			}
			reports := maps.Clone(tree.problems.reports.Get())
			reports[path] = goProblemFile{text: text, items: items}
			tree.problems.reports.Set(reports)
		})
	}()
}

func (w *workbench) editorProblems(b *buffer) []editor.Diagnostic {
	if tree := w.bufferProjectTree(b); tree != nil {
		b.version.Get()
		var out []editor.Diagnostic
		if report := tree.problems.reports.Get()[b.path.Get()]; report.text == b.text && len(report.items) > 0 {
			out = append(out, w.filteredInspectionsFor(tree, "gopls", report.items)...)
		}
		if lspItems := w.lspEditorProblems(tree, b); len(lspItems) > 0 {
			out = append(out, lspItems...)
		}
		return out
	}
	return nil
}

func (w *workbench) fileProblems(b *buffer) []editor.Diagnostic {
	b.version.Get()
	return slices.Concat(
		w.editorProblems(b),
		w.pluginProblemsForBuffer(b),
		w.graphqlDiagnostics(b),
		w.styledCSSDiagnostics(b),
		w.spellingDiagnostics(b),
		w.filteredInspections("merge-conflict-markers", gitMarkerDiagnostics(w.cx, b.text)),
	)
}

func (w *workbench) collectFileProblems() map[string][]editor.Diagnostic {
	files := make(map[string][]editor.Diagnostic)
	tree := w.project.Get()
	if tree == nil {
		return files
	}
	openPaths := make(map[string]bool)
	for _, tab := range w.allTabs() {
		path := bufferPluginPath(tab)
		if (tab.disk == nil && tab.virtualDoc == nil) || path == "" || openPaths[path] {
			continue
		}
		openPaths[path] = true
		if items := w.fileProblems(tab); len(items) > 0 {
			files[path] = items
		}
	}
	// Include inspection-filtered unified-LSP diagnostics for non-open project files.
	if tree.lsp != nil {
		for path := range tree.lsp.diagnostics.Get() {
			if openPaths[path] || goFile(path) {
				continue
			}
			var items []editor.Diagnostic
			for _, g := range w.lspEditorProblemsGrouped(tree, path) {
				items = append(items, g.items...)
			}
			if pluginItems := w.pluginProblems(path); len(pluginItems) > 0 {
				items = append(items, pluginItems...)
			}
			if len(items) > 0 {
				files[path] = items
			}
		}
	}
	// Include inspection-filtered plugin diagnostics for any non-open project paths.
	for _, path := range w.allPluginDiagnosticPaths() {
		if openPaths[path] || files[path] != nil {
			continue
		}
		if items := w.pluginProblems(path); len(items) > 0 {
			files[path] = items
		}
	}
	return files
}

func (w *workbench) problemNavigationActions(reason func(locales.Messages) string) actionCatalog {
	return actionCatalog{
		{id: nextProblemID, label: locales.Messages.SettingsNextProblem, menu: locales.Messages.NavigateMenu,
			shortcut: "f2", keyWhen: core.KeyAlways, editorOnly: true, reason: reason,
			run: func() { w.stepProblem(false) }},
		{id: previousProblemID, label: locales.Messages.SettingsPreviousProblem, menu: locales.Messages.NavigateMenu,
			shortcut: "shift+f2", keyWhen: core.KeyAlways, editorOnly: true, reason: reason,
			run: func() { w.stepProblem(true) }},
	}
}

func (w *workbench) stepProblem(backward bool) {
	tab := w.active.Get()
	items := w.fileProblems(tab)
	if len(items) == 0 {
		w.showStatusMessage(locales.SettingsNoFileProblems(w.cx))
		return
	}
	if !w.codeEditingPreferences.Get().IncludeAllProblems {
		rank := func(item editor.Diagnostic) editor.Severity { return min(item.Severity, editor.SeverityInfo) }
		best := rank(slices.MinFunc(items, func(a, b editor.Diagnostic) int { return int(rank(a)) - int(rank(b)) }))
		items = slices.DeleteFunc(items, func(item editor.Diagnostic) bool { return rank(item) != best })
	}
	slices.SortStableFunc(items, func(a, b editor.Diagnostic) int { return comparePosition(a.Range.Start, b.Range.Start) })
	if backward {
		slices.Reverse(items)
	}
	caret, target := tab.caret.Get(), items[0]
	for _, item := range items {
		difference := comparePosition(item.Range.Start, caret)
		if !backward && difference > 0 || backward && difference < 0 && comparePosition(item.Range.End, caret) < 0 {
			target = item
			break
		}
	}
	w.jumpTo(tab, target.Range.Start, true)
	w.showStatusMessage(target.Message)
}

func (w *workbench) toggleGoProblems() {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	p := tree.problems
	if w.hideFocusedDock(tree, problemsPaneID) {
		return
	}
	tree.docks.show(problemsPaneID)
	w.focusDock(tree, problemsPaneID, p.ref.Focus)
	if w.active.Get() != nil && goFile(w.active.Get().path.Get()) && tree.goService.Get() == nil {
		w.startGoSession(tree)
	}
}

func (w *workbench) goProblemsAction(reason func(locales.Messages) string) workbenchAction {
	key := "alt+6"
	if w.cx.Env().OS() == core.OSMacOS {
		key = "mod+6"
	}
	return workbenchAction{id: problemsToolID, label: locales.Messages.Problems, menu: locales.Messages.ViewMenu,
		shortcut: key, keyWhen: core.KeyAlways, reason: reason, run: w.toggleGoProblems}
}
