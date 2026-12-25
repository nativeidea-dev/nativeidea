package workbench

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	compareWithID       = "diff.compareWith"
	compareWithEditorID = "diff.compareWithEditor"
	compareClipboardID  = "diff.compareWithClipboard"
)

type comparisonSide struct {
	disk        *workspace.Document
	projectPath string
	label       func(locales.Messages) string
	detail      string
	language    string
	text        string
}

type fileComparison struct {
	tree        *projectTree
	left, right comparisonSide
	key         string
	title       func(locales.Messages) string
}

func (w *workbench) comparisonActions() actionCatalog {
	reason := func(tr locales.Messages, path string) string {
		if w.project.Get() == nil {
			return tr.RequiresProject()
		}
		if path == "" {
			return tr.RequiresFile()
		}
		return ""
	}
	return actionCatalog{
		{id: compareWithID, label: locales.Messages.CompareWithFile, menu: locales.Messages.EditMenu,
			reason: func(tr locales.Messages) string { return reason(tr, w.comparisonPath()) },
			run:    func() { w.compareWithFile(w.comparisonPath()) }},
		{id: compareWithEditorID, label: locales.Messages.CompareWithEditor, menu: locales.Messages.EditMenu,
			keywords: []string{"diff", "compare", "editor", "file"},
			reason: func(tr locales.Messages) string {
				if why := reason(tr, w.activeComparisonPath()); why != "" {
					return why
				}
				return ""
			},
			run: func() {
				if selected := w.comparisonPath(); selected != "" && selected != w.activeComparisonPath() {
					w.compareFileWithActiveEditor(selected)
					return
				}
				w.comparePickedFileWithEditor()
			}},
		{id: compareClipboardID, label: locales.Messages.CompareWithClipboard, menu: locales.Messages.EditMenu,
			reason: func(tr locales.Messages) string { return reason(tr, w.activeComparisonPath()) },
			run:    func() { w.compareWithClipboard(w.activeComparisonPath()) }},
	}
}

func (w *workbench) comparisonPath() string {
	if tree := w.project.Get(); tree != nil && w.pane.Get() == "project" {
		path := tree.selected.Get()
		if path != "." && !strings.HasSuffix(path, string(filepath.Separator)) &&
			!strings.HasPrefix(path, "\x00") && path != "" {
			return path
		}
	}
	return w.activeComparisonPath()
}

func (w *workbench) activeComparisonPath() string {
	if tab := w.active.Get(); tab != nil && tab.disk != nil && tab.disk.Kind == workspace.TextFile {
		return tab.path.Get()
	}
	return ""
}

func (w *workbench) comparisonMenuItems(cx *core.Scope, path string, clipboard bool) []desktop.MenuItem {
	tr := locales.For(cx)
	shortcut := ""
	if !clipboard {
		shortcut = "mod+d"
	}
	items := []desktop.MenuItem{terminalMenuItem(cx, tr.CompareWithFile(), shortcut, icons.Diff, func() { w.compareWithFile(path) })}
	if activePath := w.activeComparisonPath(); activePath != "" && activePath != path {
		items = append(items, terminalMenuItem(cx, tr.CompareWithEditor(), "", icons.Diff, func() { w.compareFileWithActiveEditor(path) }))
	}
	if clipboard {
		items = append(items, terminalMenuItem(cx, tr.CompareWithClipboard(), "", icons.Diff, func() { w.compareWithClipboard(path) }))
	}
	return items
}

func (w *workbench) startFileComparison(path string) (*projectTree, func() bool) {
	tree := w.project.Get()
	if tree == nil || path == "" || w.closing.Get() || w.confirming || w.openDialog.Get() != "" {
		return nil, nil
	}
	w.comparisonRequest++
	request := w.comparisonRequest
	w.clearStatusMessage()
	return tree, func() bool {
		return w.comparisonRequest == request && tree == w.project.Get() && !w.closing.Get() &&
			!w.confirming && w.openDialog.Get() == ""
	}
}

func (w *workbench) compareWithFile(path string) {
	tree, current := w.startFileComparison(path)
	if tree == nil {
		return
	}
	tr := locales.For(w.cx)
	w.cx.PickFiles(core.PickFilesOptions{Title: tr.CompareWithFileTitle(), Start: filepath.Dir(absoluteDocumentPath(tree, path))},
		func(files []core.File, err error) {
			if !current() {
				return
			}
			if err != nil {
				w.showWorkbenchError("", tr.FileComparisonFailed(w.reason(err)))
				return
			}
			if len(files) == 0 || files[0].Path == "" {
				return
			}
			picked := filepath.Clean(files[0].Path)
			left := w.comparisonSnapshot(tree, path)
			leftEncoding := w.fileEncodingOptions(tree.root.Path, path)
			pickedRoot := ""
			if relative, relErr := filepath.Rel(tree.root.Path, picked); relErr == nil && filepath.IsLocal(relative) {
				pickedRoot = tree.root.Path
			}
			pickedEncoding := w.fileEncodingOptions(pickedRoot, picked)
			go func() {
				var err error
				if left.disk == nil {
					left, err = readProjectComparisonSide(tree, path, leftEncoding)
				}
				var right comparisonSide
				if err == nil {
					right, err = readPickedComparisonSide(tree, picked, leftEncoding, pickedEncoding)
				}
				w.cx.Post(func() {
					if !current() {
						return
					}
					if err != nil {
						w.showWorkbenchError("", tr.FileComparisonFailed(w.reason(err)))
						return
					}
					if left.disk.AbsolutePath() == right.disk.AbsolutePath() {
						return
					}
					for _, side := range []*comparisonSide{&left, &right} {
						label := side.disk.AbsolutePath()
						if filepath.IsLocal(side.projectPath) {
							label = side.projectPath
						}
						side.label = func(locales.Messages) string { return filepath.ToSlash(label) }
						side.detail = ""
					}
					w.openFileComparison(fileComparison{tree: tree, left: left, right: right,
						key: "file-compare\x00" + left.disk.AbsolutePath() + "\x00" + right.disk.AbsolutePath(),
						title: func(locales.Messages) string {
							return filepath.Base(left.disk.Path) + " ↔ " + filepath.Base(right.disk.Path)
						}})
				})
			}()
		})
}

func (w *workbench) compareFileWithActiveEditor(path string) {
	activePath := w.activeComparisonPath()
	if activePath == "" || path == "" || path == activePath {
		return
	}
	tree, current := w.startFileComparison(path)
	if tree == nil {
		return
	}
	tr := locales.For(w.cx)
	left := w.comparisonSnapshot(tree, path)
	right := w.comparisonSnapshot(tree, activePath)
	leftEnc := w.fileEncodingOptions(tree.root.Path, path)
	rightEnc := w.fileEncodingOptions(tree.root.Path, activePath)
	go func() {
		var err error
		if left.disk == nil {
			left, err = readProjectComparisonSide(tree, path, leftEnc)
		}
		if err == nil && right.disk == nil {
			right, err = readProjectComparisonSide(tree, activePath, rightEnc)
		}
		w.cx.Post(func() {
			if !current() {
				return
			}
			if err != nil {
				w.showWorkbenchError("", tr.FileComparisonFailed(w.reason(err)))
				return
			}
			for _, side := range []*comparisonSide{&left, &right} {
				label := side.disk.AbsolutePath()
				if filepath.IsLocal(side.projectPath) {
					label = side.projectPath
				}
				side.label = func(locales.Messages) string { return filepath.ToSlash(label) }
				side.detail = ""
			}
			w.openFileComparison(fileComparison{
				tree: tree, left: left, right: right,
				key: "file-editor-compare\x00" + left.disk.AbsolutePath() + "\x00" + right.disk.AbsolutePath(),
				title: func(locales.Messages) string {
					return filepath.Base(left.disk.Path) + " ↔ " + filepath.Base(right.disk.Path)
				},
			})
		})
	}()
}

func (w *workbench) comparePickedFileWithEditor() {
	activePath := w.activeComparisonPath()
	if activePath == "" {
		return
	}
	w.compareWithFile(activePath)
}

func (w *workbench) compareWithClipboard(path string) {
	tree, current := w.startFileComparison(path)
	if tree == nil {
		return
	}
	tab := w.active.Get()
	selection := ""
	if tab != nil && tab.path.Get() == path && tab.disk != nil && tab.disk.Kind == workspace.TextFile {
		selection = comparisonSelection(tab)
	}
	snapshot := w.comparisonSnapshot(tree, path)
	encodingOptions := w.fileEncodingOptions(tree.root.Path, path)
	w.cx.ReadClipboard(func(text string) {
		if !current() {
			return
		}
		text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
		tr := locales.For(w.cx)
		go func() {
			right := snapshot
			var err error
			if right.disk == nil {
				right, err = readProjectComparisonSide(tree, path, encodingOptions)
			}
			w.cx.Post(func() {
				if !current() {
					return
				}
				if err != nil {
					w.showWorkbenchError("", tr.FileComparisonFailed(w.reason(err)))
					return
				}
				filename := filepath.Base(path)
				title := func(tr locales.Messages) string { return tr.ClipboardFileComparison(filename) }
				right.label = func(locales.Messages) string { return filename }
				right.language = editorLanguage(w.detectFileType(path, right.text))
				if selection != "" {
					title = func(tr locales.Messages) string { return tr.ClipboardSelectionComparison(filename) }
					right.label = func(tr locales.Messages) string { return tr.ClipboardSelectionSource(filename) }
					right.disk, right.text = nil, selection
				}
				sum := sha256.Sum256([]byte(text))
				key := "clipboard-compare\x00" + path + "\x00" + hex.EncodeToString(sum[:])
				if selection != "" {
					selected := sha256.Sum256([]byte(selection))
					key += "\x00" + hex.EncodeToString(selected[:])
				}
				w.openFileComparison(fileComparison{
					tree: tree, key: key, title: title, right: right,
					left: comparisonSide{text: text, language: right.language, label: locales.Messages.ClipboardComparisonSource},
				})
			})
		}()
	})
}

func comparisonSelection(tab *buffer) string {
	selections := tab.ref.Selections()
	if len(selections) == 0 {
		return ""
	}
	main := selections[len(selections)-1]
	if main.Anchor == main.Head {
		return ""
	}
	index := workspace.IndexText(tab.text)
	from, to := index.Offset(workspace.Position(main.Anchor)), index.Offset(workspace.Position(main.Head))
	return tab.text[min(from, to):max(from, to)]
}

func readProjectComparisonSide(tree *projectTree, path string, options ...workspace.EncodingOptions) (comparisonSide, error) {
	folder, name, err := workbenchFileScope(tree.root, tree.scratchDir, path)
	if err != nil {
		return comparisonSide{}, err
	}
	encodingOptions := workspace.EncodingOptions{Fallback: "utf-8"}
	if len(options) > 0 {
		encodingOptions = options[0]
	}
	disk, err := folder.OpenEditorDocumentWithEncoding(name, false, encodingOptions)
	return fileComparisonSource(disk, path, err)
}

func (w *workbench) comparisonSnapshot(tree *projectTree, path string) comparisonSide {
	tab := w.comparisonTabAt(absoluteDocumentPath(tree, path))
	if tab == nil {
		return comparisonSide{}
	}
	side, _ := fileComparisonSource(tab.disk, path, nil)
	side.language = editorLanguage(tab.fileType)
	return side
}

func readPickedComparisonSide(tree *projectTree, path string, projectOptions, globalOptions workspace.EncodingOptions) (comparisonSide, error) {
	if !filepath.IsAbs(path) {
		return comparisonSide{}, fs.ErrInvalid
	}
	if scratchFilePath(tree.scratchDir, path) {
		return readProjectComparisonSide(tree, path, projectOptions)
	}
	if relative, err := filepath.Rel(tree.root.Path, path); err == nil && filepath.IsLocal(relative) {
		return readProjectComparisonSide(tree, relative, projectOptions)
	}
	disk, err := openLooseDocument(path, globalOptions)
	return fileComparisonSource(disk, "", err)
}

func fileComparisonSource(disk *workspace.Document, projectPath string, err error) (comparisonSide, error) {
	if err != nil {
		return comparisonSide{}, err
	}
	if disk.Kind != workspace.TextFile {
		return comparisonSide{}, workspace.ErrText
	}
	path := disk.AbsolutePath()
	if filepath.IsLocal(projectPath) {
		path = projectPath
	}
	detail := filepath.ToSlash(filepath.Dir(path))
	if detail == "." {
		detail = ""
	}
	return comparisonSide{disk: disk, projectPath: projectPath, text: disk.Text, detail: detail,
		label: func(locales.Messages) string { return filepath.Base(path) }}, nil
}

func (w *workbench) openFileComparison(d fileComparison) {
	for _, side := range []*comparisonSide{&d.left, &d.right} {
		if side.disk == nil || side.language != "" {
			continue
		}
		path := side.projectPath
		if path == "" {
			path = side.disk.AbsolutePath()
		}
		side.language = editorLanguage(w.detectFileType(path, side.text))
	}
	w.presentFileDiff(&fileDiffPresentation{tree: d.tree, key: d.key, title: d.title,
		view: func(cx *core.Scope, host fileDiffHost) core.Node { return w.fileComparisonView(cx, d, host) }})
}

func (w *workbench) comparisonTab(side comparisonSide) *buffer {
	if side.disk == nil {
		return nil
	}
	return w.comparisonTabAt(side.disk.AbsolutePath())
}

func (w *workbench) comparisonTabAt(path string) *buffer {
	for _, owner := range *w.workbenches {
		if owner != w && owner.project.Get() != nil {
			continue
		}
		for _, tab := range owner.allTabs() {
			if tab.disk != nil && tab.disk.Kind == workspace.TextFile && tab.disk.AbsolutePath() == path {
				return tab
			}
		}
	}
	return nil
}

func (w *workbench) openComparisonSource(tree *projectTree, side comparisonSide, position *editor.Position) {
	if tree != w.project.Get() || side.disk == nil || w.closing.Get() || w.confirming {
		return
	}
	if w.openDialog.Get() == gitFileDiffDialogID {
		w.openDialog.Set("")
	}
	if b := w.comparisonTab(side); b != nil {
		b.owner.cx.CurrentWindow().Focus()
		b.owner.activateTab(b, true)
		if position != nil {
			b.owner.cx.Post(func() {
				if b.owner.active.Get() == b {
					b.owner.jumpTo(b, *position, false)
				}
			})
		}
		return
	}
	if side.projectPath != "" {
		w.openEditor(tree.root, side.projectPath, editorOpening{inEditor: true, position: position})
		return
	}
	w.lightEditWindow(func(next *workbench) {
		next.openLightFiles([]string{side.disk.AbsolutePath()}, editorOpening{inEditor: true, position: position})
	})
}

func (w *workbench) applyComparisonChange(tree *projectTree, side comparisonSide, before, after string, failed func()) {
	if before == after {
		return
	}
	if side.disk == nil || side.disk.ReadOnly || tree != w.project.Get() || w.closing.Get() || w.confirming {
		failed()
		return
	}
	apply := func(tab *buffer) {
		if tree != w.project.Get() || w.closing.Get() || w.confirming || tab.owner.disposed || tab.owner.closing.Get() ||
			tab.disk == nil || tab.disk.ReadOnly || tab.saving.Get() || tab.composing.Get() ||
			tab.text != before || tab.disk.AbsolutePath() != side.disk.AbsolutePath() || !slices.Contains(tab.group.tabs.Get(), tab) {
			failed()
			return
		}
		tab.ref.Edit([]editor.Edit{editorReplacement(before, after)})
		if tab.text != after {
			failed()
		}
	}
	if b := w.comparisonTab(side); b != nil {
		apply(b)
		return
	}
	path := side.projectPath
	if path == "" {
		path = side.disk.AbsolutePath()
	}
	tab := w.insertTab(w.group.Get(), w.newDocument(side.disk, path), editorOpening{background: true})
	w.warmTab(tab, func() { apply(tab) })
}

func (w *workbench) showEditorComparisonMenu(cx *core.Scope, tab *buffer, at core.Point) {
	if w.project.Get() == nil || tab.disk == nil {
		return
	}
	tr := locales.For(cx)
	items := []desktop.MenuItem{
		{Label: tr.EditorCopy(), Disabled: tab.ref.SelectedText() == "", OnSelect: func() {
			w.copyEditorSelection(tab, !w.plainEditorClipboard.Get())
		}},
		{Label: tr.EditorPaste(), Disabled: tab.disk.ReadOnly, OnSelect: func() {
			if tab.paste != nil {
				tab.paste()
			} else {
				tab.ref.Run(editor.Paste)
			}
		}},
		{Separator: true},
		w.menuAction(tr, goDeclarationID),
		{Separator: true},
	}
	items = append(items, w.comparisonMenuItems(cx, tab.path.Get(), true)...)
	if bpItems := w.breakpointContextMenuItems(cx, tab, tab.caret.Get().Line); len(bpItems) > 0 {
		items = append(items,
			desktop.MenuItem{Separator: true},
			desktop.MenuItem{
				Label: tr.DebugBreakpointsMenu(),
				Icon:  desktop.MenuIcon{SVG: icons.ViewBreakpoints.SVG(cx.Dark(), 14)},
				Items: bpItems,
			},
		)
	}
	if pythonFile(tab.path.Get()) || editorLanguage(tab.fileType) == "python" {
		items = append(items,
			desktop.MenuItem{Separator: true},
			w.menuAction(tr, pythonConsoleExecID),
		)
	}
	if tree := w.project.Get(); tree != nil && w.gitAnyRepositoryRequired(tr) == "" {
		hasSelection := strings.TrimSpace(comparisonSelection(tab)) != ""
		items = append(items,
			desktop.MenuItem{Separator: true},
			desktop.MenuItem{
				Label: tr.Git(),
				Icon:  desktop.MenuIcon{SVG: icons.Branch.SVG(cx.Dark(), 14)},
				Items: w.gitContextMenuItems(cx, tree, tab.path.Get(), true, hasSelection),
			},
		)
	}
	showPopupMenu(cx, items, at, tab.ref.Focus)
}
