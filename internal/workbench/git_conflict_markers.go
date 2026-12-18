package workbench

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/merge"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) gitConflictBanner(cx *core.Scope, tab *buffer) core.Node {
	tree, tr := w.project.Get(), locales.For(cx)
	return core.Show{When: func() bool {
		path := tab.path.Get()
		return tree != nil && slices.ContainsFunc(tree.git.unmerged.Get(), func(file workspace.GitConflictFile) bool { return file.Path == path })
	}, Then: func(cx *core.Scope) core.Node {
		return core.View{TestID: "git-conflict-banner", Role: core.RoleStatus,
			Style:     row.Merge(core.Style{Gap: 8, Wrap: core.Wrap, Padding: core.Symmetric(4, 8)}),
			StyleFunc: func() core.Style { return core.Style{Background: role(cx, "warning")().Faded(.13)} },
			Children: []core.Node{
				icons.View(icons.Warning, 16, ui.Inherited),
				core.Text{Content: tr.GitFileConflict()},
				core.View{Style: fill},
				base.Button{TestID: "git-conflict-banner.resolve", Label: tr.GitResolveConflicts(), Disabled: tree.git.busy.Get,
					OnPress: func(core.PressEvent) { w.openGitMerge(tree, tab.path.Get()) },
					Style:   core.Style{Padding: core.All(4), CornerRadius: 4},
					StyleFunc: func() core.Style {
						return hoverStyle(cx).Merge(core.Style{Color: role(cx, "link")()})
					},
					Children: []core.Node{core.Text{Content: tr.GitResolveConflicts()}}},
			}}
	}}
}

func gitMarkerDiagnostics(cx *core.Scope, text string) []editor.Diagnostic {
	if len(text) > 2_000_000 || !strings.Contains(text, "<<<<<<<") {
		return nil
	}
	blocks := merge.Markers(text)
	if len(blocks) == 0 {
		return nil
	}
	index, tr := workspace.IndexText(text), locales.For(cx)
	var diagnostics []editor.Diagnostic
	for _, block := range blocks {
		for _, line := range block.Lines {
			diagnostics = append(diagnostics, editor.Diagnostic{Range: mergeEditorRange(index, line),
				Message: tr.GitUnresolvedMarker(), Source: tr.Git(), Severity: editor.SeverityError})
		}
	}
	return diagnostics
}

func (w *workbench) gitConflictMarkerActions(editorRequired, editableRequired func(locales.Messages) string) actionCatalog {
	var actions actionCatalog
	for _, entry := range []struct {
		id    string
		label func(locales.Messages) string
		run   func()
		edit  bool
	}{
		{"vcs.acceptYours", locales.Messages.GitAcceptMarkerYours, func() { w.acceptGitMarker(merge.Yours) }, true},
		{"vcs.acceptTheirs", locales.Messages.GitAcceptMarkerTheirs, func() { w.acceptGitMarker(merge.Theirs) }, true},
		{"vcs.acceptBoth", locales.Messages.GitAcceptMarkerBoth, func() { w.acceptGitMarker(merge.Result) }, true},
		{"vcs.nextConflict", locales.Messages.GitNextMarker, func() { w.gotoGitMarker(1) }, false},
		{"vcs.prevConflict", locales.Messages.GitPreviousMarker, func() { w.gotoGitMarker(-1) }, false},
	} {
		reason := editorRequired
		if entry.edit {
			reason = editableRequired
		}
		actions = append(actions, workbenchAction{id: entry.id, label: entry.label, menu: locales.Messages.Git, run: entry.run,
			reason: reason, editorOnly: true})
	}
	return actions
}

func (w *workbench) acceptGitMarker(side merge.Version) {
	tree, tab := w.project.Get(), w.active.Get()
	if tree == nil || tab == nil || tab.disk == nil || tab.disk.ReadOnly {
		return
	}
	index := workspace.IndexText(tab.text)
	offset := index.Offset(workspace.Position(tab.caret.Get()))
	for _, block := range merge.Markers(tab.text) {
		if offset < block.Start || offset >= block.End {
			continue
		}
		yours, theirs := block.Ours, block.Theirs
		if tree.git.conflicts.Get().context.Operation == "rebase" {
			yours, theirs = theirs, yours
		}
		text := yours + theirs
		if side == merge.Yours {
			text = yours
		} else if side == merge.Theirs {
			text = theirs
		}
		tab.ref.Edit([]editor.Edit{{Text: text, Range: mergeEditorRange(index, block.Range)}})
		w.jumpTo(tab, editor.Position(workspace.IndexText(tab.text).Position(block.Start)), false)
		return
	}
	w.notify(tree, icons.Info, locales.GitCaretOutsideConflict(w.cx), "")
}

func (w *workbench) gotoGitMarker(dir int) {
	tab := w.active.Get()
	if tab == nil || tab.disk == nil {
		return
	}
	blocks := merge.Markers(tab.text)
	if len(blocks) == 0 {
		return
	}
	index := workspace.IndexText(tab.text)
	offset := index.Offset(workspace.Position(tab.caret.Get()))
	target := blocks[0].Start
	if dir > 0 {
		for _, block := range blocks {
			if block.Start > offset {
				target = block.Start
				break
			}
		}
	} else {
		target = blocks[len(blocks)-1].Start
		for i := len(blocks) - 1; i >= 0; i-- {
			if blocks[i].End < offset {
				target = blocks[i].Start
				break
			}
		}
	}
	w.jumpTo(tab, editor.Position(index.Position(target)), true)
}
