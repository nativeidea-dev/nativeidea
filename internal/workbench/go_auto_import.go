package workbench

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/gols"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const pasteImportsDialog = "editor.pasteImports"

type importCandidate struct {
	title string
	edits []workspace.TextEdit
}

type pastedGoText struct {
	version uint64
	span    editor.Range
}

func (w *workbench) watchGoAutoImports(cx *core.Scope, b *buffer) (core.Node, func(string)) {
	if !goFile(b.path.GetUntracked()) || b.disk == nil || b.disk.ReadOnly {
		return nil, nil
	}
	paste := core.NewSignal(cx, pastedGoText{})
	choices := core.NewSignalFunc(cx, []importCandidate(nil), nil)
	var offered uint64
	closeForm := func() {
		choices.Set(nil)
		if w.openDialog.Get() == pasteImportsDialog {
			w.openDialog.Set("")
			w.focusActiveEditor()
		}
	}
	cx.Cleanup(closeForm)

	var attemptedVersion uint64
	var attemptedPreferences autoImportPreferences
	attemptedLines := map[int]bool{}
	cx.Effect(func() {
		tree, prefs, version := w.project.Get(), w.autoImportPreferences.Get(), b.version.Get()
		if tree == nil || tree.tools == nil || w.active.Get() != b || !b.editorFocus.Get() || b.composing.Get() ||
			w.openDialog.Get() != "" || w.settings != nil {
			return
		}
		pasted := paste.Get()
		onPaste := pasted.version == version && prefs.Paste != importsNever
		if !onPaste && !prefs.Unambiguous && (!prefs.Optimize || !b.dirty.Get()) {
			return
		}
		if tree.goService.GetUntracked() == nil {
			w.startGoSession(tree)
		}
		report, ready := tree.problems.reports.Get()[b.path.Get()]
		if !ready || report.text != b.text {
			return
		}
		caret := b.caret.Get().Line
		if attemptedVersion != version || attemptedPreferences != prefs {
			attemptedVersion = version
			attemptedPreferences = prefs
			clear(attemptedLines)
		}
		if attemptedLines[caret] {
			return
		}
		text := b.text
		ctx := cx.Context()
		cx.AfterFunc(1500*time.Millisecond, func() {
			attemptedLines[caret] = true
			editorGoLookup(cx, w, b, ctx, func(client *gols.Client, request context.Context, path string) ([]importCandidate, error) {
				return goImportCandidates(request, client, path, text, prefs, report.items, caret, pasted.span, onPaste)
			}, func(found []importCandidate) {
				if len(found) == 0 || w.openDialog.Get() != "" || w.settings != nil || b.caret.Get().Line != caret ||
					w.autoImportPreferences.Get() != prefs || b.composing.Get() || !b.editorFocus.Get() {
					return
				}
				if onPaste && prefs.Paste == importsAsk {
					offered = version
					choices.Set(found)
					w.openDialog.Set(pasteImportsDialog)
				} else {
					applyGoImportCandidates(b, found)
				}
			})
		})
	})
	markPaste := func(before string) {
		if w.autoImportPreferences.Get().Paste == importsNever {
			return
		}
		edit := editorReplacement(before, b.text)
		index := workspace.IndexText(b.text)
		end := index.Offset(workspace.Position(edit.Range.Start)) + len(edit.Text)
		paste.Set(pastedGoText{version: b.version.Get(),
			span: editor.Range{Start: edit.Range.Start, End: editor.Position(index.Position(end))}})
	}
	dialog := core.Show{When: func() bool { return len(choices.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
		candidates := choices.Get()
		tr := locales.For(cx)
		selection := make([]*core.Signal[bool], len(candidates))
		checks := make([]core.Node, len(candidates))
		for i, candidate := range candidates {
			selection[i] = core.NewSignal(cx, true)
			checks[i] = settingsCheckbox(cx, "editor.pasteImports.item", func() string { return candidate.title },
				selection[i].Get, selection[i].Set)
		}
		apply := func() {
			if w.active.Get() == b && b.version.Get() == offered && w.autoImportPreferences.Get().Paste != importsNever {
				var picked []importCandidate
				for i, candidate := range candidates {
					if selection[i].Get() {
						picked = append(picked, candidate)
					}
				}
				applyGoImportCandidates(b, picked)
			}
			closeForm()
		}
		cx.Effect(func() {
			if w.active.Get() != b || b.version.Get() != offered {
				cx.Post(closeForm)
			}
		})
		dialog := centeredDialog(cx, 460)
		dialog.TestID, dialog.LabelFunc = "editor.pasteImports", tr.SettingsAddImportsOnPaste
		dialog.Open = func() bool { return w.openDialog.Get() == pasteImportsDialog }
		dialog.OnCancel = closeForm
		accept := ui.Button{TestID: "editor.pasteImports.accept", Text: tr.SettingsAddImports(), OnPress: apply,
			Disabled: func() bool {
				return !slices.ContainsFunc(selection, func(s *core.Signal[bool]) bool { return s.Get() })
			}}
		cancel := ui.Button{TestID: "editor.pasteImports.cancel", Text: tr.Cancel(), Variant: ui.ButtonOutline, OnPress: closeForm}
		buttons := []core.Node{accept, cancel}
		if cx.Env().OS() == core.OSMacOS {
			buttons = []core.Node{cancel, accept}
		}
		dialog.Children = []core.Node{core.View{Style: core.Style{Padding: core.All(16), Gap: 12}, Children: []core.Node{
			core.Text{Role: core.RoleHeader, ContentFunc: tr.SettingsAddImportsOnPaste, Style: core.Style{FontWeight: ui.Semibold}},
			core.Text{ContentFunc: tr.SettingsSelectPasteImports},
			core.View{Style: core.Style{Gap: 8, Padding: core.All(8), BorderWidth: 1, CornerRadius: 4},
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: checks},
			core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd}), Children: buttons},
		}}}
		return dialog
	}}
	return dialog, markPaste
}

func goImportCandidates(ctx context.Context, client *gols.Client, path, text string, prefs autoImportPreferences,
	diagnostics []editor.Diagnostic, caret int, pasted editor.Range, onPaste bool) ([]importCandidate, error) {
	var candidates []importCandidate
	var combined []workspace.TextEdit
	diagnosticErrors := 0
	for _, diagnostic := range diagnostics {
		if diagnostic.Severity != editor.SeverityError {
			continue
		}
		diagnosticErrors++
		if diagnosticErrors > 8 || !strings.HasPrefix(diagnostic.Message, "undefined: ") {
			continue
		}
		if onPaste {
			if comparePosition(diagnostic.Range.End, pasted.Start) <= 0 || comparePosition(diagnostic.Range.Start, pasted.End) >= 0 {
				continue
			}
		} else if !prefs.Unambiguous || diagnostic.Range.Start.Line <= caret && caret <= diagnostic.Range.End.Line {
			continue
		}
		candidate, err := goImportQuickFix(ctx, client, path, diagnostic)
		if err != nil {
			return nil, err
		}
		if len(candidate.edits) == 0 || !onPaste && editsTouchLine(candidate.edits, caret) {
			continue
		}
		if !onPaste {
			return []importCandidate{candidate}, nil
		}
		next := slices.Clone(combined)
		for _, edit := range candidate.edits {
			if !slices.Contains(next, edit) {
				next = append(next, edit)
			}
		}
		if len(next) != len(combined) {
			if result, err := workspace.ApplyTextEdits(text, next); err == nil && result != text {
				combined, candidates = next, append(candidates, candidate)
			}
		}
	}
	if !onPaste && prefs.Optimize && diagnosticErrors == 0 {
		edits := client.SourceActionEdits(ctx, path, text, "source.organizeImports")
		if len(edits) != 0 && !editsTouchLine(edits, caret) {
			candidates = append(candidates, importCandidate{edits: edits})
		}
	}
	return candidates, nil
}

func editsTouchLine(edits []workspace.TextEdit, line int) bool {
	return slices.ContainsFunc(edits, func(edit workspace.TextEdit) bool { return edit.Start.Line <= line && line <= edit.End.Line })
}

func goImportQuickFix(ctx context.Context, client *gols.Client, path string, diagnostic editor.Diagnostic) (importCandidate, error) {
	position := func(p editor.Position) gols.Position { return gols.Position{Line: p.Line, Character: p.Column} }
	span := diagnostic.Range
	actions, err := client.CodeActions(ctx, path, workspace.Position(span.Start), workspace.Position(span.End), []gols.Diagnostic{{
		Range: gols.Range{Start: position(span.Start), End: position(span.End)}, Severity: 1, Source: diagnostic.Source,
		Message: diagnostic.Message, Code: json.RawMessage(diagnostic.Code),
	}})
	if err != nil {
		return importCandidate{}, err
	}
	fixes := slices.DeleteFunc(actions, func(action gols.CodeAction) bool {
		return !strings.Contains(strings.ToLower(action.Title), "import") || action.Kind != "" && !strings.HasPrefix(action.Kind, "quickfix")
	})
	if len(fixes) != 1 {
		return importCandidate{}, nil
	}
	files, err := client.ResolveCodeAction(ctx, fixes[0])
	if err != nil || len(files) != 1 || files[0].Path != path {
		return importCandidate{}, err
	}
	return importCandidate{title: fixes[0].Title, edits: files[0].Edits}, nil
}

func applyGoImportCandidates(b *buffer, candidates []importCandidate) {
	var combined []workspace.TextEdit
	for _, candidate := range candidates {
		for _, edit := range candidate.edits {
			if !slices.Contains(combined, edit) {
				combined = append(combined, edit)
			}
		}
	}
	if next, err := workspace.ApplyTextEdits(b.text, combined); err == nil && next != b.text {
		edits := make([]editor.Edit, len(combined))
		for i, edit := range combined {
			edits[i] = editor.Edit{Range: editor.Range{Start: editor.Position(edit.Start), End: editor.Position(edit.End)}, Text: edit.Text}
		}
		b.ref.Edit(edits)
	}
}
