package workbench

import (
	"maps"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) projectFileTypes() filetypes.Settings {
	if project := w.project.Get(); project != nil {
		return w.fileTypes.Get()[project.root.Path]
	}
	return filetypes.Settings{}
}

func (w *workbench) detectFileType(path, source string) string {
	return w.projectFileTypes().Detect(path, source)
}

func (w *workbench) isMarkdownPreview(path, fileType string) bool {
	settings := w.projectFileTypes()
	if assigned := settings.Assigned(path); assigned != "" {
		return assigned == filetypes.Markdown || assigned == "restructuredtext"
	}
	if fileType == "restructuredtext" || workspace.IsRSTPath(path) || workspace.IsMDXPath(path) {
		return true
	}
	return fileType == filetypes.Markdown && workspace.IsMarkdownPath(path)
}

func editorLanguage(fileType string) string {
	switch fileType {
	case "javascriptreact":
		return "javascript"
	case "typescriptreact":
		return "typescript"
	case "shellscript":
		return "shell"
	}
	return fileType
}

func (w *workbench) fileOverrideIcon(path string) icons.Name {
	if language := filetypes.ByID(w.projectFileTypes().Assigned(path)); language.ID != "" {
		if sample := language.SampleName(); sample != "" {
			return icons.File(sample)
		}
	}
	return ""
}

func (w *workbench) setProjectFileTypes(root string, settings filetypes.Settings) error {
	before := w.fileTypes.Get()[root]
	if err := w.fileTypes.Update(func(old map[string]filetypes.Settings) map[string]filetypes.Settings {
		next := make(map[string]filetypes.Settings, len(old)+1)
		maps.Copy(next, old)
		next[root] = settings
		return next
	}); err != nil {
		return err
	}
	if tree := w.project.Get(); tree != nil && tree.root.Path == root {
		if !slices.Equal(before.IgnoredPatterns(), settings.IgnoredPatterns()) || !slices.Equal(before.ExcludePatterns(), settings.ExcludePatterns()) {
			tree.root.SetFileRules(settings)
			tree.revision.Update(func(n int) int { return n + 1 })
			tree.todo.invalidate()
			if tree.git.started.Get() {
				w.refreshGit(tree)
			}
		}
		w.refreshOpenFileTypes()
	}
	return nil
}

func (w *workbench) refreshOpenFileTypes() {
	w.refreshEditorTabs(func(tab *buffer) bool {
		if tab.disk == nil || tab.disk.Kind != workspace.TextFile {
			return false
		}
		path := tab.path.Get()
		fileType := w.detectFileType(path, tab.disk.Text)
		preview := w.isMarkdownPreview(path, fileType) && !tab.disk.ReadOnly
		return tab.fileType != fileType || (tab.markdown != nil) != preview
	})
}

func (w *workbench) refreshEditorTabs(changed func(*buffer) bool) {
	w.cx.Batch(func() {
		for _, group := range w.editorLayout.Get().groups() {
			var tabs []*buffer
			for i, tab := range group.tabs.Get() {
				if !changed(tab) {
					continue
				}
				if tabs == nil {
					tabs = slices.Clone(group.tabs.Get())
				}
				next := w.newTab(group, tab.document, tab.preview.Get(), tab.pinned.Get())
				next.caret.Set(tab.caret.Get())
				next.initialView = tab.initialView
				if next.initialView == nil {
					next.initialView = &editorViewState{Selections: tab.ref.Selections(), Scroll: tab.ref.ScrollOffset()}
				}
				if tab.fileType == next.fileType {
					next.initialView.Folds = tab.ref.Folds()
					if tab.markdown != nil && next.markdown != nil {
						next.markdown.mode.Set(tab.markdown.mode.Get())
						next.markdown.zoom.Set(tab.markdown.zoom.Get())
						next.markdown.preferPreview.Set(tab.markdown.preferPreview.Get())
						scroll := tab.markdown.offset
						next.markdown.restoreOffset = &scroll
					}
				}
				next.fontZoom = tab.fontZoom
				next.used = tab.used
				tabs[i] = next
				// The detached editor keeps the shared document's native undo history.
				if tab != tab.undoOwner {
					tab.content.Dispose()
				}
				if group.active.Get() == tab {
					group.active.Set(next)
				}
			}
			if tabs != nil {
				group.tabs.Set(tabs)
			}
		}
	})
}

func (w *workbench) fileTypeMenu(tree *projectTree, path string) []desktop.MenuItem {
	if tree == nil {
		return nil
	}
	tr := locales.For(w.cx)
	current := w.projectFileTypes().Overrides[path]
	set := func(id string) {
		if tree != w.project.Get() {
			return
		}
		settings := w.projectFileTypes().WithOverride(path, id)
		w.storeSetting(w.setProjectFileTypes(tree.root.Path, settings))
		w.focusActiveEditor()
	}
	languages := filetypes.Languages()
	options := make([]desktop.MenuItem, 0, len(languages))
	for _, language := range languages {
		id := language.ID
		options = append(options, desktop.MenuItem{Label: language.Name, Checkable: true, Checked: current == id,
			OnSelect: func() { set(id) }})
	}
	items := []desktop.MenuItem{{Label: tr.OverrideFileType(), Items: options}}
	if current != "" {
		items = append(items, desktop.MenuItem{Label: tr.RevertFileTypeOverride(), OnSelect: func() { set("") }})
	}
	return items
}

func filterFileTypes(types filetypes.Settings, filter string) []filetypes.Language {
	filter = strings.ToLower(strings.TrimSpace(filter))
	if filter == "" {
		return filetypes.Languages()
	}
	var result []filetypes.Language
	for _, language := range filetypes.Languages() {
		if strings.Contains(strings.ToLower(language.Name), filter) ||
			slices.ContainsFunc(types.Patterns(language.ID), func(pattern string) bool {
				return strings.Contains(strings.ToLower(pattern), filter)
			}) {
			result = append(result, language)
		}
	}
	return result
}
