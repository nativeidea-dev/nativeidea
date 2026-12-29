package workbench

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	duplicatesPaneID   = "duplicates"
	duplicatesToolID   = "toolwindow.duplicates"
	locateDuplicatesID = "analyze.locateDuplicates"
)

type duplicateScope uint8

const (
	duplicateProject duplicateScope = iota
	duplicateDirectory
	duplicateFile
	duplicateChanged
)

type duplicateQuery struct {
	scope   duplicateScope
	path    string
	options workspace.DuplicateOptions
}

type duplicateResults struct {
	query   duplicateQuery
	report  *workspace.DuplicateReport
	message string
}

type projectDuplicates struct {
	results  *core.Signal[*duplicateResults]
	selected *core.Signal[string]
	expanded *core.Signal[[]string]
	group    *core.Signal[int]
	cancel   context.CancelFunc
}

func newProjectDuplicates(cx *core.Scope) *projectDuplicates {
	return &projectDuplicates{
		results:  core.NewSignal(cx, (*duplicateResults)(nil)),
		selected: core.NewSignal(cx, ""),
		expanded: core.NewSignalFunc(cx, []string(nil), nil),
		group:    core.NewSignal(cx, -1),
	}
}

func (w *workbench) duplicatesDialog(cx *core.Scope, tree *projectTree) core.Node {
	return core.Show{When: func() bool { return w.project.Get() == tree && w.openDialog.Get() == locateDuplicatesID }, Then: func(cx *core.Scope) core.Node {
		tr := locales.For(cx)
		path, directory := "", tree.root.Path
		if tab := w.active.Get(); tab != nil && filepath.IsLocal(tab.path.Get()) && !tab.disk.ReadOnly {
			path = tab.path.Get()
			directory = filepath.Join(directory, filepath.Dir(path))
		}
		close := func() { w.openDialog.Set("") }
		scope := core.NewSignal(cx, duplicateProject)
		dir := core.NewSignal(cx, directory)
		options := w.duplicateOptions.Get()
		minimum := core.NewSignal(cx, strconv.Itoa(options.MinTokens))
		names := core.NewSignal(cx, options.AnonymizeIdentifiers)
		literals := core.NewSignal(cx, options.AnonymizeLiterals)
		valid := func() bool {
			n, err := strconv.Atoi(strings.TrimSpace(minimum.Get()))
			return err == nil && n >= 10 && n <= 10000 && (scope.Get() != duplicateDirectory || strings.TrimSpace(dir.Get()) != "")
		}
		run := func() {
			if !valid() {
				return
			}
			n, _ := strconv.Atoi(strings.TrimSpace(minimum.Get()))
			q := duplicateQuery{scope: scope.Get(), options: workspace.DuplicateOptions{
				MinTokens: n, AnonymizeIdentifiers: names.Get(), AnonymizeLiterals: literals.Get(),
			}}
			switch q.scope {
			case duplicateDirectory:
				q.path = relativeSearchDirectory(tree.root.Path, dir.Get())
			case duplicateFile:
				q.path = path
			}
			w.storeSetting(w.duplicateOptions.Set(q.options))
			close()
			w.runDuplicates(tree, q)
		}
		radio := func(value duplicateScope, label string) ui.Radio {
			return ui.Radio{Text: label, Checked: func() bool { return scope.Get() == value },
				OnChange: func(bool) { scope.Set(value) }}
		}
		fileChoice := radio(duplicateFile, tr.DuplicateCurrentFile())
		if path != "" {
			fileChoice.Text = tr.DuplicateFileScope(filepath.Base(path))
		}
		fileChoice.Disabled = func() bool { return path == "" }
		changed := radio(duplicateChanged, tr.DuplicateChangedFiles())
		changed.Disabled = func() bool { return !tree.trusted.Get() }
		dirDisabled := func() bool { return scope.Get() != duplicateDirectory }
		browse := ui.Button{Text: tr.BrowseDirectory(), Disabled: dirDisabled, OnPress: func() {
			cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.BrowseDirectory()}, func(dirs []core.Directory, err error) {
				if err == nil && len(dirs) > 0 && w.openDialog.Get() == locateDuplicatesID && w.project.Get() == tree {
					dir.Set(dirs[0].Path)
				}
			})
		}}
		dialog := centeredDialog(cx, 440)
		dialog.TestID, dialog.DefaultOpen, dialog.LabelFunc = "duplicates-dialog", true, tr.LocateDuplicatesTitle
		dialog.OnCancel = close
		dialog.OnClose = func() {
			if w.project.Get() == tree && !tree.docks.visible(duplicatesPaneID) {
				w.focusActiveEditor()
			}
		}
		dialog.Children = []core.Node{
			centeredDialogTitle(cx, tr.LocateDuplicatesTitle, close, nil),
			core.View{Style: core.Style{Gap: 10, Padding: core.All(14)}, Children: []core.Node{
				core.Text{ContentFunc: tr.SearchScope, Style: core.Style{Color: core.ColorTextMuted}},
				ui.RadioGroup{Label: tr.SearchScope(), Children: []core.Node{
					radio(duplicateProject, tr.DuplicateWholeProject()),
					core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
						radio(duplicateDirectory, tr.DuplicateDirectoryScope()),
						ui.Input{TestID: "duplicates.directory", Label: tr.SearchDirectory(), Value: dir.Get, OnChange: dir.Set,
							Disabled: dirDisabled, Style: fill.Merge(core.Style{MinWidth: core.Pt(36)})},
						browse,
					}},
					fileChoice,
					changed,
				}},
				core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
					core.Text{ContentFunc: tr.DuplicateMinimumSize},
					ui.Input{TestID: "duplicates.minimum", Label: tr.DuplicateMinimumSize(), Value: minimum.Get,
						OnChange: minimum.Set, OnSubmit: func(string) { run() }, Style: core.Style{Width: core.Pt(80)}},
					core.Text{ContentFunc: tr.DuplicateTokens, Style: core.Style{Color: core.ColorTextMuted}},
				}},
				ui.Checkbox{Text: tr.DuplicateAnonymizeIdentifiers(), Checked: names.Get, OnChange: names.Set},
				ui.Checkbox{Text: tr.DuplicateAnonymizeLiterals(), Checked: literals.Get, OnChange: literals.Set},
				core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd}), Children: []core.Node{
					ui.Button{Text: tr.Cancel(), OnPress: close},
					ui.Button{TestID: "duplicates.analyze", Text: tr.Ok(), Variant: ui.ButtonPrimary,
						Disabled: func() bool { return !valid() }, OnPress: run},
				}},
			}},
		}
		return dialog
	}}
}

func (w *workbench) runDuplicates(tree *projectTree, query duplicateQuery) {
	d := tree.duplicates
	if d.cancel != nil {
		d.cancel()
	}
	ctx, cancel := context.WithCancel(tree.ctx)
	d.cancel = cancel
	result := &duplicateResults{query: query}
	overlays := w.draftOverlays()
	w.cx.Batch(func() {
		d.results.Set(result)
		d.expanded.Set(nil)
		d.selected.Set("")
		d.group.Set(-1)
		tree.docks.show(duplicatesPaneID)
	})
	w.focusDock(tree, duplicatesPaneID, tree.docks.contentRefs[duplicatesPaneID].Focus)
	go func() {
		defer cancel()
		var scope workspace.ProjectTextQuery
		var err error
		switch query.scope {
		case duplicateDirectory:
			scope.Directory = query.path
		case duplicateFile:
			scope.Paths = []string{query.path}
		case duplicateChanged:
			scope.Paths = make([]string, 0)
			var status workspace.GitStatus
			status, err = tree.root.GitStatus(ctx)
			for _, change := range status.Changes {
				if change.Index != 'D' && change.Worktree != 'D' {
					scope.Paths = append(scope.Paths, change.Path)
				}
			}
		}
		var report workspace.DuplicateReport
		if err == nil {
			report, err = tree.root.LocateDuplicates(ctx, scope, overlays, query.options)
		}
		report.Stopped = report.Stopped || ctx.Err() != nil
		w.cx.Post(func() {
			if w.project.Get() != tree || tree.ctx.Err() != nil || d.results.Get() != result {
				return
			}
			d.cancel = nil
			done := &duplicateResults{query: query, report: &report}
			if err != nil && !report.Stopped {
				done.message = w.searchError(err)
			}
			w.cx.Batch(func() {
				d.results.Set(done)
				if len(report.Groups) > 0 {
					d.selected.Set("0")
					d.group.Set(0)
				}
			})
		})
	}()
}
