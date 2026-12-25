package workbench

import (
	"context"
	"errors"
	"go/token"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	renameGoID                 = "refactor.rename"
	undoRefactoringID          = "refactor.undo"
	refactorMoveID             = "refactor.move"
	refactorChangeSignatureID  = "refactor.changeSignature"
	refactorExtractInterfaceID = "refactor.extractInterface"
)

type refactorSource struct {
	tab     *buffer
	version uint64
	disk    *workspace.Document
	text    string
}

type refactorFile struct {
	file   workspace.FileEdits
	before refactorSource
	after  string
}

type refactorPlan struct {
	files []refactorFile
}

type renameGo struct {
	tree                  *projectTree
	source                *buffer
	position              workspace.Position
	oldName               string
	name                  *core.Signal[string]
	searchCommentsStrings *core.Signal[bool]
	message               *core.Signal[string]
	pending               *core.Signal[bool]
	preview               *core.Signal[*refactorPlan]
}

func (w *workbench) refactoringActions(reason func(locales.Messages) string) actionCatalog {
	lspRefactorReason := func(tr locales.Messages) string {
		if why := reason(tr); why != "" {
			return why
		}
		tab := w.active.Get()
		tree := w.project.Get()
		if !w.usesUnifiedLSP(tree, tab) {
			return tr.RequiresGoFile()
		}
		if tree == nil || tree.tools == nil || !tree.trusted.Get() {
			return tr.ProjectRestricted()
		}
		return ""
	}
	return actionCatalog{
		{id: renameGoID, label: locales.Messages.Rename, menu: locales.Messages.RefactorMenu, shortcut: "shift+f6", keyWhen: core.KeyAlways, editorOnly: true,
			reason: func(tr locales.Messages) string {
				if why := reason(tr); why != "" {
					return why
				}
				tab := w.active.Get()
				if !goFile(tab.path.Get()) && !pythonFile(tab.path.Get()) && !w.usesUnifiedLSP(w.project.Get(), tab) && !w.hasPluginRenameProviders(tab.fileType) {
					return tr.RequiresGoFile()
				}
				return ""
			}, run: w.showGoRename},
		{id: refactorMoveID, label: locales.Messages.RefactorMove, menu: locales.Messages.RefactorMenu, shortcut: "f6", keyWhen: core.KeyAlways, editorOnly: true,
			reason: lspRefactorReason, run: func() {
				w.lspRefactorCodeActions(w.project.Get(), w.active.Get(), []string{"refactor.move", "refactor"})
			}},
		{id: refactorChangeSignatureID, label: locales.Messages.RefactorChangeSignature, menu: locales.Messages.RefactorMenu, shortcut: "mod+f6", keyWhen: core.KeyAlways, editorOnly: true,
			reason: lspRefactorReason, run: func() {
				w.lspRefactorCodeActions(w.project.Get(), w.active.Get(), []string{"refactor.rewrite", "refactor"})
			}},
		{id: refactorExtractInterfaceID, label: locales.Messages.RefactorExtractInterface, menu: locales.Messages.RefactorMenu, editorOnly: true,
			reason: lspRefactorReason, run: func() {
				w.lspRefactorCodeActions(w.project.Get(), w.active.Get(), []string{"refactor.extract.interface", "refactor.extract", "refactor"})
			}},
		{id: undoRefactoringID, label: locales.Messages.UndoRefactoring, menu: locales.Messages.RefactorMenu,
			reason: func(tr locales.Messages) string {
				if tree := w.project.Get(); tree == nil || tree.refactorUndo.Get() == nil {
					return tr.NoRefactoring()
				}
				return ""
			}, run: func() {
				tree := w.project.Get()
				w.applyRefactor(tree, tree.refactorUndo.Get(), false, func(err error) {
					if err != nil {
						w.showWorkbenchError("", w.goLanguageError(locales.For(w.cx), err))
					}
				})
			}},
	}
}

func (w *workbench) showGoRename() {
	tree, source := w.project.Get(), w.active.Get()
	pos := workspace.Position(source.caret.Get())
	old := symbolAt(source.text, pos)
	if old == "" {
		w.showStatusMessage(locales.NoMatchingSymbols(w.cx))
		return
	}
	cx := w.cx
	w.renameGo = &renameGo{tree: tree, source: source, position: pos, oldName: old, name: core.NewSignal(cx, old),
		searchCommentsStrings: core.NewSignal(cx, false),
		message:               core.NewSignal(cx, ""), pending: core.NewSignal(cx, false), preview: core.NewSignal(cx, (*refactorPlan)(nil))}
	w.openDialog.Set(renameGoID)
}

func (w *workbench) refactorSources() map[string]refactorSource {
	open := make(map[string]refactorSource)
	for _, b := range w.allTabs() {
		if b.virtualDoc != nil && !b.isReadOnly() {
			src := refactorSource{tab: b, version: b.version.Get(), disk: b.disk, text: b.text}
			open[b.virtualDoc.documentID] = src
			if p := strings.TrimSpace(b.path.Get()); p != "" {
				open[p] = src
			}
			continue
		}
		if b.disk != nil && b.disk.Kind == workspace.TextFile && !b.disk.ReadOnly {
			open[b.path.Get()] = refactorSource{tab: b, version: b.version.Get(), disk: b.disk, text: b.text}
		}
	}
	return open
}

func (w *workbench) previewGoRename() {
	r := w.renameGo
	if r == nil || r.pending.Get() {
		return
	}
	name := strings.TrimSpace(r.name.Get())
	validName := token.IsIdentifier(name)
	if !goFile(r.source.path.Get()) {
		validName = isValidRefactorIdentifier(name)
	}
	if !validName || name == r.oldName {
		r.message.Set(locales.ValidGoName(w.cx))
		return
	}
	tree := r.tree
	if w.project.Get() != tree || w.active.Get() != r.source {
		return
	}
	if w.usesUnifiedLSP(tree, r.source) {
		w.previewLSPRename(r, name)
		return
	}
	if pythonFile(r.source.path.Get()) {
		w.previewPythonLocalRename(r, name)
		return
	}
	if !goFile(r.source.path.Get()) && w.hasPluginRenameProviders(r.source.fileType) {
		w.previewPluginFallbackRename(r, name)
		return
	}
	path := r.source.path.Get()
	original := w.refactorSources()
	snap := w.goDocuments(tree)
	session := w.startGoSession(tree)
	r.pending.Set(true)
	r.preview.Set(nil)
	r.message.Set("")
	go func() {
		ctx, cancel := context.WithTimeout(tree.ctx, 25*time.Second)
		defer cancel()
		client, err := session.wait(ctx)
		if err == nil {
			err = snap.sync(ctx, client)
		}
		var edits []workspace.FileEdits
		if err == nil {
			edits, err = client.Rename(ctx, path, r.position, name)
		}
		var plan *refactorPlan
		if err == nil {
			plan, err = readRefactorPlan(ctx, tree.root, original, edits, r.oldName)
		}
		w.cx.Post(func() {
			if w.renameGo != r || w.project.Get() != tree || w.openDialog.Get() != renameGoID {
				return
			}
			r.pending.Set(false)
			if err != nil {
				r.message.Set(w.goLanguageError(locales.For(w.cx), err))
			} else if w.refactorCurrent(plan) {
				r.preview.Set(plan)
			} else {
				r.message.Set(locales.SearchResultsChanged(w.cx))
			}
		})
	}()
}

func (w *workbench) previewPluginFallbackRename(r *renameGo, newName string) {
	tree := r.tree
	if tree == nil || !tree.trusted.Get() {
		r.message.Set(locales.ProjectRestricted(w.cx))
		return
	}
	path := bufferPluginPath(r.source)
	lang := r.source.fileType
	original := w.refactorSources()
	providers := w.matchingPluginRenameProviders(lang)
	virtualSnap := w.plugins.snapshotVirtualDocKeys(true)
	req := pluginapi.RenameProviderRequest{
		Path:       path,
		LanguageID: lang,
		Line:       r.position.Line,
		Column:     r.position.Column,
		NewName:    newName,
		Text:       r.source.text,
	}
	r.pending.Set(true)
	r.preview.Set(nil)
	r.message.Set("")
	stale := func() bool {
		return w.disposed || w.renameGo != r || w.project.Get() != tree || w.openDialog.Get() != renameGoID
	}
	go func() {
		ctx, cancel := context.WithTimeout(tree.ctx, 15*time.Second)
		defer cancel()
		replaceEdits, augmentEdits, hasReplace, err := invokePluginRenameProvidersBackgroundWithVirtual(ctx, w.cx, false, stale, tree.root.Path, virtualSnap, providers, req)
		var fileEdits []workspace.FileEdits
		if err == nil {
			if hasReplace {
				fileEdits = replaceEdits
			} else {
				fileEdits = augmentEdits
			}
		}
		var plan *refactorPlan
		if err == nil && len(fileEdits) > 0 {
			plan, err = readRefactorPlan(ctx, tree.root, original, fileEdits, "")
		}
		w.cx.Post(func() {
			if stale() {
				return
			}
			r.pending.Set(false)
			if err != nil {
				r.message.Set(w.reason(err))
			} else if plan == nil || len(plan.files) == 0 {
				r.message.Set(locales.NoMatchingSymbols(w.cx))
			} else if w.refactorCurrent(plan) {
				r.preview.Set(plan)
			} else {
				r.message.Set(locales.SearchResultsChanged(w.cx))
			}
		})
	}()
}

func readRefactorPlan(ctx context.Context, root *workspace.Folder, open map[string]refactorSource, edited []workspace.FileEdits, oldName string) (*refactorPlan, error) {
	plan := new(refactorPlan)
	for _, file := range edited {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		before, opened := open[file.Path]
		if !opened {
			d, err := root.OpenDocument(file.Path)
			if err != nil {
				return nil, err
			}
			before = refactorSource{text: d.Text, disk: d}
		}
		if oldName != "" {
			index := workspace.IndexText(before.text)
			for _, e := range file.Edits {
				start, end := index.Offset(e.Start), index.Offset(e.End)
				if start > end || e.Start == e.End || before.text[start:end] != oldName {
					return nil, workspace.ErrChanged
				}
			}
		}
		text, err := workspace.ApplyTextEdits(before.text, file.Edits)
		if err != nil {
			return nil, err
		}
		if before.text != text {
			plan.files = append(plan.files, refactorFile{file: file, before: before, after: text})
		}
	}
	return plan, nil
}

func (w *workbench) refactorCurrent(plan *refactorPlan) bool {
	if plan == nil {
		return false
	}
	open := w.refactorSources()
	for _, file := range plan.files {
		before, now := file.before, open[file.file.Path]
		if before.tab == nil {
			if now.tab != nil {
				return false
			}
		} else if now.tab == nil || now.tab.document != before.tab.document || now.version != before.version ||
			now.disk != before.disk || now.tab.saving.Get() || now.tab.composing.Get() || now.tab.conflict.Get() {
			return false
		}
	}
	return true
}

func (w *workbench) applyRefactor(tree *projectTree, plan *refactorPlan, remember bool, done func(error)) {
	if w.project.Get() != tree || w.closing.Get() || w.confirming || !w.refactorCurrent(plan) {
		done(workspace.ErrChanged)
		return
	}
	w.confirming = true
	changes := make([]workspace.DocumentChange, 0, len(plan.files))
	type virtualDiskSave struct {
		path string
		disk *workspace.Document
		text string
	}
	var virtualSaves []virtualDiskSave
	for _, item := range plan.files {
		if item.before.tab != nil && item.before.tab.virtualDoc != nil {
			if item.before.disk != nil {
				virtualSaves = append(virtualSaves, virtualDiskSave{
					path: item.file.Path,
					disk: item.before.disk,
					text: item.after,
				})
			}
			continue
		}
		if item.before.disk == nil {
			continue
		}
		change := workspace.DocumentChange{Before: item.before.disk}
		if item.before.tab == nil {
			text := item.after
			change.Text = &text
		}
		changes = append(changes, change)
	}
	go func() {
		var disks map[string]*workspace.Document
		var err error
		if len(changes) > 0 {
			disks, err = tree.root.ChangeDocuments(tree.ctx, changes)
		}
		savedVirtualDisks := make(map[string]*workspace.Document, len(virtualSaves))
		if err == nil {
			for _, vs := range virtualSaves {
				nextDisk, saveErr := vs.disk.Save(vs.text)
				if saveErr != nil {
					err = saveErr
					break
				}
				savedVirtualDisks[vs.path] = nextDisk
			}
		}
		w.cx.Post(func() {
			if w.project.Get() != tree {
				w.confirming = false
				return
			}
			if err != nil {
				w.confirming = false
				done(err)
				return
			}
			if !w.refactorCurrent(plan) {
				var rollback []workspace.DocumentChange
				for _, f := range plan.files {
					if current := disks[f.file.Path]; current != nil {
						rollback = append(rollback, workspace.DocumentChange{Before: current, Text: &f.before.text})
					}
				}
				go func() {
					_, err := tree.root.ChangeDocuments(tree.ctx, rollback)
					w.cx.Post(func() {
						w.confirming = false
						done(errors.Join(workspace.ErrChanged, err))
					})
				}()
				return
			}
			w.confirming = false
			open := w.refactorSources()
			undo := new(refactorPlan)
			for _, item := range plan.files {
				name := item.file.Path
				inverse := refactorFile{file: workspace.FileEdits{Path: name}, after: item.before.text}
				if state := open[name]; state.tab != nil {
					var edits []editor.Edit
					if len(item.file.Edits) == 0 {
						edits = []editor.Edit{editorReplacement(state.text, item.after)}
					} else {
						edits = workbenchTextEdits(item.file.Edits)
					}
					_ = w.applyBufferEdits(state.tab, edits)
					nextDisk := state.disk
					if saved, ok := savedVirtualDisks[name]; ok && saved != nil {
						state.tab.disk = saved
						state.tab.dirty.Set(state.tab.text != saved.Text)
						nextDisk = saved
					}
					inverse.before = refactorSource{tab: state.tab, version: state.tab.version.Get(), disk: nextDisk, text: item.after}
				} else {
					inverse.before = refactorSource{disk: disks[name], text: item.after}
				}
				undo.files = append(undo.files, inverse)
			}
			if remember {
				tree.refactorUndo.Set(undo)
			} else {
				tree.refactorUndo.Set(nil)
			}
			if tree.git.started.Get() {
				w.refreshGit(tree)
			}
			tree.todo.invalidate()
			done(nil)
		})
	}()
}

func (w *workbench) renameGoDialog(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	close := func() {
		if !w.confirming {
			w.renameGo = nil
			w.openDialog.Set("")
			w.focusActiveEditor()
		}
	}
	return base.Dialog{Animation: core.ModalNone, TestID: "rename-go-dialog", Label: tr.RenameTitle(), Open: func() bool { return w.openDialog.Get() == renameGoID },
		NoCloseOnEscape: true, NoCloseOnBackdropPress: true, OnCancel: close, BackdropStyle: core.Style{Background: core.Transparent},
		PopupStyle: core.Style{Padding: core.All(14), Gap: 8, BorderWidth: 1, CornerRadius: 10},
		PopupStyleFunc: func() core.Style {
			size, p := cx.Env().Window(), cx.Palette()
			return core.Style{Width: core.Pt(min(640, size.Width-24)), MaxHeight: core.Pt(size.Height - 24), Background: p.Colors["popup"],
				BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{core.Func(func(cx *core.Scope) core.Node {
			r := w.renameGo
			if r == nil {
				return nil
			}
			apply := func() {
				if plan := r.preview.Get(); plan != nil {
					r.pending.Set(true)
					w.applyRefactor(r.tree, plan, true, func(err error) {
						r.pending.Set(false)
						if err == nil {
							close()
							return
						}
						if errors.Is(err, workspace.ErrChanged) {
							r.message.Set(tr.RefactoringChanged())
						} else {
							r.message.Set(w.goLanguageError(tr, err))
						}
					})
				}
			}
			return core.View{Style: core.Style{Gap: 9}, Children: []core.Node{
				core.Text{Content: tr.RenameSymbol(r.oldName), Style: core.Style{FontWeight: ui.Semibold}, StyleFunc: func() core.Style { return w.textStyle(15) }},
				ui.Input{TestID: "rename-go.name", Label: tr.RenameTo(), Placeholder: tr.RenameTo(), AutoFocus: true, NoAutoCorrect: true,
					Value: r.name.Get, Disabled: r.pending.Get, OnChange: func(name string) { r.name.Set(name); r.preview.Set(nil); r.message.Set("") },
					OnSubmit: func(string) { w.previewGoRename() }},
				core.Show{When: func() bool { return pythonFile(r.source.path.Get()) }, Then: func(cx *core.Scope) core.Node {
					return welcomeCheckbox(cx, "rename-go.searchCommentsStrings", tr.PythonRenameCommentsStrings,
						r.searchCommentsStrings.Get, func(checked bool) {
							r.searchCommentsStrings.Set(checked)
							r.preview.Set(nil)
						})
				}},
				core.Dynamic(func(cx *core.Scope) core.Node {
					plan := r.preview.Get()
					if plan == nil {
						return nil
					}
					children := []core.Node{core.Text{Content: tr.RefactoringFiles(strconv.Itoa(len(plan.files))), StyleFunc: func() core.Style { return w.textStyle(labelSize) }}}
					for _, f := range plan.files {
						children = append(children, core.Text{Content: f.file.Path, Style: core.Style{FontWeight: ui.Semibold}})
						if len(f.file.Edits) > 0 {
							before := workspace.IndexText(f.before.text)
							first := f.file.Edits[0]
							hit := before.Hit(f.file.Path, workspace.TextMatch{ByteRange: workspace.ByteRange{Start: before.Offset(first.Start), End: before.Offset(first.End)}})
							after := workspace.IndexText(f.after)
							offset := after.Offset(first.Start)
							post := after.Hit(f.file.Path, workspace.TextMatch{ByteRange: workspace.ByteRange{Start: offset, End: offset}})
							children = append(children, core.Text{Content: hit.Line + "\n" + post.Line, Style: core.Style{FontFamily: codeFont, FontSize: bodySize}})
						}
					}
					return core.Scroll{TestID: "rename-go.preview", Style: core.Style{MaxHeight: core.Pt(390), FlexShrink: core.Shrink(1)}, Children: []core.Node{
						core.View{Style: core.Style{Gap: 5, Padding: core.All(8)}, Children: children},
					}}
				}),
				notice(cx, "rename-go.error", r.message),
				core.View{Style: row.Merge(core.Style{Gap: 6, JustifyContent: core.JustifyEnd}), Children: []core.Node{
					ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, OnPress: close},
					ui.Button{TestID: "rename-go.compute", Text: tr.SearchPreview(), Variant: ui.ButtonOutline, Disabled: r.pending.Get, OnPress: w.previewGoRename},
					ui.Button{TestID: "rename-go.apply", Text: tr.RefactorMenu(), Variant: ui.ButtonPrimary, Disabled: func() bool {
						p := r.preview.Get()
						return r.pending.Get() || p == nil || len(p.files) == 0
					}, OnPress: apply},
				}},
			}}
		})}}
}
