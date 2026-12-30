package workbench

import (
	"errors"
	"go/format"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/fileandcodetemplates"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	newFileID      = "project.newFile"
	newDirectoryID = "project.newDirectory"
	renameEntryID  = "project.rename"
	trashEntryID   = "project.delete"
	entryDialogID  = "project.entry"
)

type projectEntryDialog struct {
	tree                          *projectTree
	action, path                  string
	directory                     bool
	name, message                 *core.Signal[string]
	busy                          *core.Signal[bool]
	fileAndCodeTemplates          []fileandcodetemplates.Template
	fileAndCodeTemplatesID        *core.Signal[string]
	fileAndCodeTemplatesKindID    *core.Signal[string]
	fileAndCodeTemplatesVariables *core.Signal[*projectEntryFileAndCodeTemplatesVariables]
	ref                           core.Ref
}

type projectEntryFileAndCodeTemplatesVariables struct {
	values map[string]string
}

func (w *workbench) projectEntryActions(projectRequired func(locales.Messages) string) actionCatalog {
	selected := func(tr locales.Messages) string {
		if why := projectRequired(tr); why != "" {
			return why
		}
		id := w.project.Get().selected.Get()
		if id == "." || id == "" || strings.HasPrefix(id, "\x00") {
			return tr.SelectProjectItem()
		}
		return ""
	}
	return actionCatalog{
		{id: newFileID, label: locales.Messages.NewProjectFile, menu: locales.Messages.FileMenu, shortcut: "mod+n", reason: projectRequired,
			run: func() { w.showProjectEntry(newFileID) }},
		{id: newDirectoryID, label: locales.Messages.NewProjectDirectory, menu: locales.Messages.FileMenu, reason: func(tr locales.Messages) string {
			if why := projectRequired(tr); why != "" {
				return why
			}
			tree := w.project.Get()
			if path := tree.selected.Get(); path == scratchRootID || scratchFilePath(tree.scratchDir, path) {
				return tr.SelectProjectItem()
			}
			return ""
		},
			run: func() { w.showProjectEntry(newDirectoryID) }},
		{id: renameEntryID, label: locales.Messages.Rename, menu: locales.Messages.FileMenu, shortcut: "shift+f6", reason: selected,
			run: func() { w.showProjectEntry(renameEntryID) }},
		{id: trashEntryID, label: locales.Messages.MoveToTrash, menu: locales.Messages.FileMenu, reason: selected,
			run: w.trashProjectEntry},
	}
}

func (w *workbench) showProjectEntry(action string) {
	tree := w.project.Get()
	dir := tree.selected.Get()
	path := filepath.Clean(dir)
	directory := strings.HasSuffix(dir, string(filepath.Separator))
	if dir == scratchRootID {
		path, directory = tree.scratchDir, true
	}
	name := ""
	if action == renameEntryID {
		name = filepath.Base(path)
	} else if !directory {
		path = filepath.Dir(path)
	}
	cx := w.cx
	d := &projectEntryDialog{tree: tree, action: action, path: path, directory: directory,
		name: core.NewSignal(cx, name), message: core.NewSignal(cx, ""), busy: core.NewSignal(cx, false)}
	if action == newFileID {
		preferences := w.effectiveFileAndCodeTemplatesPreferences(tree.root.Path)
		for _, template := range fileandcodetemplates.MergeTemplates(preferences) {
			if template.Enabled {
				d.fileAndCodeTemplates = append(d.fileAndCodeTemplates, template)
			}
		}
		if len(d.fileAndCodeTemplates) == 0 {
			d.fileAndCodeTemplates = []fileandcodetemplates.Template{fileandcodetemplates.BuiltinTemplates()[0]}
		}
		selected := d.fileAndCodeTemplates[0]
		name = fileAndCodeTemplatesInitialName(selected)
		kindID := ""
		if len(selected.Kinds) > 0 {
			kindID = selected.Kinds[0].ID
		}
		d.name.Set(name)
		d.fileAndCodeTemplatesID = core.NewSignal(cx, selected.ID)
		d.fileAndCodeTemplatesKindID = core.NewSignal(cx, kindID)
		d.fileAndCodeTemplatesVariables = core.NewSignal(cx, &projectEntryFileAndCodeTemplatesVariables{values: map[string]string{}})
	}
	w.entryDialog = d
	w.openDialog.Set(entryDialogID)
	cx.Post(func() {
		if w.entryDialog == d {
			d.ref.Focus()
			d.ref.SetSelection(0, core.UTF16Len(name))
		}
	})
}

func (w *workbench) submitProjectEntry(d *projectEntryDialog) {
	tree, name := d.tree, d.name.Get()
	if w.project.Get() != tree || d.busy.Get() || w.confirming || name == "" {
		return
	}
	if d.action == renameEntryID {
		for _, b := range w.allTabs() {
			if underProjectEntry(d.path, b.path.Get()) && b.saving.Get() {
				d.message.Set(locales.SaveInProgress(w.cx))
				return
			}
		}
		w.request++
	}
	d.busy.Set(true)
	w.confirming = true
	d.message.Set("")
	var selectedFileAndCodeTemplate fileandcodetemplates.Template
	var selectedFileAndCodeTemplateKind fileandcodetemplates.Kind
	var selectedFileAndCodeTemplatePlan fileandcodetemplates.Plan
	var fileAndCodeTemplatesValues map[string]string
	var fileAndCodeTemplatesIncludes, fileAndCodeTemplatesCode []fileandcodetemplates.Fragment
	if d.action == newFileID {
		selected, selectedKind, ok := selectedProjectEntryFileAndCodeTemplate(d)
		if !ok {
			d.busy.Set(false)
			w.confirming = false
			d.message.Set(locales.For(w.cx).ProjectFileTemplateUnavailable())
			return
		}
		selectedFileAndCodeTemplate = selected
		selectedFileAndCodeTemplateKind = selectedKind
		selectedFileAndCodeTemplate = fileandcodetemplates.WithKind(selectedFileAndCodeTemplate, selectedFileAndCodeTemplateKind)
		var err error
		selectedFileAndCodeTemplatePlan, err = fileandcodetemplates.PlanFile(selectedFileAndCodeTemplate, d.path, name)
		if err != nil {
			d.busy.Set(false)
			w.confirming = false
			d.message.Set(locales.For(w.cx).SettingsFileAndCodeTemplatesInvalidName())
			return
		}
		fileAndCodeTemplatesValues = maps.Clone(d.fileAndCodeTemplatesVariables.Get().values)
		for _, variable := range selectedFileAndCodeTemplate.Variables {
			if strings.TrimSpace(fileAndCodeTemplatesValues[variable.Name]) == "" {
				d.busy.Set(false)
				w.confirming = false
				d.message.Set(locales.For(w.cx).SettingsFileAndCodeTemplatesRequiredVariable())
				return
			}
		}
		preferences := w.effectiveFileAndCodeTemplatesPreferences(tree.root.Path)
		fileAndCodeTemplatesIncludes = fileandcodetemplates.MergeIncludes(preferences)
		fileAndCodeTemplatesCode = fileandcodetemplates.MergeCodeTemplates(preferences)
	}
	template := ""
	if d.action == httpNewProjectID {
		if !isHTTPRequestFile(name) {
			name += ".http"
		}
		template = httpRequestTemplate(locales.For(w.cx))
	}
	encodingPreferences := w.effectiveFileEncodingPreferences(tree.root.Path)
	encodingOptions := w.fileEncodingOptions(tree.root.Path, "")
	encodingName := encodingOptions.Fallback
	hasBOM := encodingName == "utf-8" && (encodingPreferences.UTF8BOM == "always" ||
		encodingPreferences.UTF8BOM == "windows" && runtime.GOOS == "windows")
	go func() {
		folder, entry, err := tree.entryFolder(d.path, d.action != renameEntryID)
		var path string
		fileCaret := -1
		if err == nil {
			switch d.action {
			case renameEntryID:
				path, err = folder.RenameEntry(entry, name)
			case httpNewProjectID:
				path, err = folder.CreateTextFile(entry, name, template, 0644)
			case newFileID:
				body := fileAndCodeTemplatesBody(selectedFileAndCodeTemplate, selectedFileAndCodeTemplateKind, selectedFileAndCodeTemplatePlan, tree.root.Path, fileAndCodeTemplatesValues,
					fileAndCodeTemplatesIncludes, fileAndCodeTemplatesCode)
				if err == nil && strings.EqualFold(selectedFileAndCodeTemplate.Extension, "go") && fileandcodetemplates.Reformats(selectedFileAndCodeTemplate) {
					formatted, formatErr := format.Source([]byte(body.Text))
					if formatErr != nil {
						err = formatErr
					} else {
						formattedBody := string(formatted)
						fileCaret = fileandcodetemplates.CaretAfterReformat(body.Text, body.Caret, formattedBody)
						body.Text = formattedBody
					}
				} else {
					fileCaret = body.Caret
				}
				var data []byte
				if err == nil {
					data, err = folder.EditorFileBytes(filepath.FromSlash(selectedFileAndCodeTemplatePlan.Path), body.Text, encodingOptions, hasBOM)
				}
				if err == nil {
					path, err = folder.CreatePathFileBytes(selectedFileAndCodeTemplatePlan.Path, data, 0644)
				}
			default:
				path, err = folder.CreateEntry(entry, name, d.action == newDirectoryID)
			}
			if folder != tree.root {
				path = filepath.Join(folder.Path, path)
			}
		}
		w.cx.Post(func() {
			w.confirming = false
			d.busy.Set(false)
			if w.project.Get() != tree || w.entryDialog != d {
				return
			}
			if err != nil {
				tr := locales.For(w.cx)
				reason := w.reason(err)
				if errors.Is(err, fs.ErrExist) {
					reason = tr.ProjectNameExists()
				}
				d.message.Set(tr.ProjectEntryFailed(reason))
				return
			}
			w.entryDialog = nil
			w.openDialog.Set("")
			if d.action == renameEntryID {
				w.relocateProjectEntry(tree, d.path, path)
			}
			if d.action == newDirectoryID || (d.directory && d.action == renameEntryID) {
				tree.invalidateJavaFileCache()
			} else if d.action == renameEntryID {
				tree.invalidateJavaFileCache(d.path, path)
			} else if d.action == newFileID || d.action == httpNewProjectID {
				tree.invalidateJavaFileCache(path)
			}
			tree.todo.invalidate()
			w.refreshGitStatus(tree)
			tree.read(filepath.Dir(path))
			if d.action == newDirectoryID || d.directory && d.action == renameEntryID {
				tree.revealDirectory(path)
			} else {
				if d.action == newFileID || d.action == httpNewProjectID {
					if d.action == newFileID {
						caretOffset := fileCaret
						w.openEditor(tree.root, path, editorOpening{onReady: func(tab *buffer) {
							if caretOffset >= 0 {
								position := baseeditor.Position(workspace.IndexText(tab.text).Position(caretOffset))
								w.jumpTo(tab, position, false)
							}
						}})
					} else {
						w.openFile(tree.root, path, false)
					}
					w.confirmGitEntryChange(tree, path, true)
				} else {
					tree.selected.Set(path)
					w.focusProject()
				}
			}
		})
	}()
}

func (w *workbench) projectEntryFileAndCodeTemplatesControls(cx *core.Scope, d *projectEntryDialog, tr locales.Messages) []core.Node {
	templateOptions := make([]func() string, 0, len(d.fileAndCodeTemplates))
	templateDetails := make([]func() string, 0, len(d.fileAndCodeTemplates))
	for _, template := range d.fileAndCodeTemplates {
		template := template
		templateOptions = append(templateOptions, func() string { return template.Name })
		templateDetails = append(templateDetails, func() string { return projectEntryTemplateExtension(template) })
	}
	templatePicker := w.welcomeSelect(cx, welcomePicker{
		id: "project-entry.template", label: tr.ProjectFileTemplate, options: templateOptions, details: templateDetails, minWidth: 180,
		selected: func() int {
			for index, template := range d.fileAndCodeTemplates {
				if template.ID == d.fileAndCodeTemplatesID.Get() {
					return index
				}
			}
			return 0
		},
		choose: func(index int) {
			template := d.fileAndCodeTemplates[index]
			d.fileAndCodeTemplatesID.Set(template.ID)
			d.fileAndCodeTemplatesKindID.Set(projectEntryFirstKindID(template))
			d.fileAndCodeTemplatesVariables.Set(&projectEntryFileAndCodeTemplatesVariables{values: map[string]string{}})
			d.name.Set(fileAndCodeTemplatesInitialName(template))
			d.message.Set("")
		},
	})
	fields := []core.Node{projectEntryLabeledField(cx, tr.ProjectFileTemplate(), templatePicker)}
	template, _, ok := selectedProjectEntryFileAndCodeTemplate(d)
	if !ok {
		return fields
	}
	if len(template.Kinds) > 1 {
		kindOptions := make([]func() string, 0, len(template.Kinds))
		kindDetails := make([]func() string, 0, len(template.Kinds))
		for _, kind := range template.Kinds {
			kind := kind
			kindOptions = append(kindOptions, func() string { return kind.Label })
			kindDetails = append(kindDetails, func() string {
				extension := kind.Extension
				if extension == "" {
					extension = template.Extension
				}
				return projectEntryExtensionLabel(extension)
			})
		}
		kindPicker := w.welcomeSelect(cx, welcomePicker{
			id: "project-entry.template-kind", label: tr.ProjectFileTemplateKind, options: kindOptions, details: kindDetails, minWidth: 180,
			selected: func() int {
				for index, kind := range template.Kinds {
					if kind.ID == d.fileAndCodeTemplatesKindID.Get() {
						return index
					}
				}
				return 0
			},
			choose: func(index int) {
				d.fileAndCodeTemplatesKindID.Set(template.Kinds[index].ID)
				d.message.Set("")
			},
		})
		fields = append(fields, projectEntryLabeledField(cx, tr.ProjectFileTemplateKind(), kindPicker))
	}
	return fields
}

func projectEntryLabeledField(cx *core.Scope, label string, control core.Node) core.Node {
	return core.View{Style: row.Merge(core.Style{Gap: 10, AlignItems: core.AlignCenter}), Children: []core.Node{
		core.View{Style: core.Style{Width: core.Pt(82), FlexShrink: core.NoShrink}, Children: []core.Node{settingsLabel(cx, func() string { return label })}},
		core.View{Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0)}, Children: []core.Node{control}},
	}}
}

func projectEntryFileAndCodeTemplatesVariableFields(d *projectEntryDialog) []core.Node {
	template, _, ok := selectedProjectEntryFileAndCodeTemplate(d)
	if !ok || len(template.Variables) == 0 {
		return nil
	}
	fields := make([]core.Node, 0, len(template.Variables))
	for _, variable := range template.Variables {
		variable := variable
		label := variable.Prompt
		if label == "" {
			label = variable.Name
		}
		fields = append(fields, ui.Input{
			TestID: "project-entry.template.variable." + safeTemplateID(variable.Name), Label: label,
			Value: func() string { return d.fileAndCodeTemplatesVariables.Get().values[variable.Name] },
			OnChange: func(value string) {
				values := maps.Clone(d.fileAndCodeTemplatesVariables.Get().values)
				values[variable.Name] = value
				d.fileAndCodeTemplatesVariables.Set(&projectEntryFileAndCodeTemplatesVariables{values: values})
			},
			Disabled: d.busy.Get, NoAutoCorrect: true,
		})
	}
	return fields
}

func selectedProjectEntryFileAndCodeTemplate(d *projectEntryDialog) (fileandcodetemplates.Template, fileandcodetemplates.Kind, bool) {
	if d == nil || d.fileAndCodeTemplatesID == nil {
		return fileandcodetemplates.Template{}, fileandcodetemplates.Kind{}, false
	}
	for _, template := range d.fileAndCodeTemplates {
		if template.ID != d.fileAndCodeTemplatesID.Get() {
			continue
		}
		for _, kind := range template.Kinds {
			if kind.ID == d.fileAndCodeTemplatesKindID.Get() {
				return template, kind, true
			}
		}
		if len(template.Kinds) > 0 {
			return template, template.Kinds[0], true
		}
		return template, fileandcodetemplates.Kind{ID: "default"}, true
	}
	return fileandcodetemplates.Template{}, fileandcodetemplates.Kind{}, false
}

func projectEntryFirstKindID(template fileandcodetemplates.Template) string {
	if len(template.Kinds) == 0 {
		return "default"
	}
	return template.Kinds[0].ID
}

func fileAndCodeTemplatesInitialName(template fileandcodetemplates.Template) string {
	if template.FileName != "" {
		return template.FileName
	}
	return template.DefaultName
}

func projectEntryTemplateExtension(template fileandcodetemplates.Template) string {
	if _, kind, ok := selectedTemplateDefaultKind(template); ok {
		return projectEntryExtensionLabel(fileandcodetemplates.WithKind(template, kind).Extension)
	}
	return projectEntryExtensionLabel(template.Extension)
}

func selectedTemplateDefaultKind(template fileandcodetemplates.Template) (fileandcodetemplates.Template, fileandcodetemplates.Kind, bool) {
	if len(template.Kinds) == 0 {
		return template, fileandcodetemplates.Kind{}, false
	}
	return template, template.Kinds[0], true
}

func projectEntryExtensionLabel(extension string) string {
	if extension == "" {
		return ""
	}
	return "." + strings.TrimPrefix(extension, ".")
}

func fileAndCodeTemplatesBody(template fileandcodetemplates.Template, kind fileandcodetemplates.Kind, plan fileandcodetemplates.Plan,
	projectRoot string, values map[string]string, includes, code []fileandcodetemplates.Fragment) fileandcodetemplates.Rendered {
	username := ""
	if currentUser, err := user.Current(); err == nil {
		username = currentUser.Username
	}
	return fileandcodetemplates.Render(kind.Body, fileandcodetemplates.Variables{
		Name: plan.Name, FileName: plan.FileName, PackageName: fileAndCodeTemplatesPackageName(template, plan.Directory, filepath.Base(projectRoot)),
		ProjectName: filepath.Base(projectRoot), User: username, Values: values,
	}, includes, code)
}

func fileAndCodeTemplatesPackageName(template fileandcodetemplates.Template, directory, projectName string) string {
	directory = strings.ReplaceAll(directory, "\\", "/")
	switch template.PackageStyle {
	case fileandcodetemplates.PackageGo:
		name := projectName
		if directory != "" && path.Clean(directory) != "." {
			name = path.Base(path.Clean(directory))
		}
		name = fileandcodetemplates.StyleName(name, fileandcodetemplates.NameSnake)
		if name == "" {
			name = "main"
		}
		if !token.IsIdentifier(name) {
			name = "main"
		}
		if token.Lookup(name).IsKeyword() {
			name += "_"
		}
		return name
	case fileandcodetemplates.PackageJVM, fileandcodetemplates.PackageCSharp:
		return strings.ReplaceAll(strings.Trim(directory, "/."), "/", ".")
	case fileandcodetemplates.PackagePHP:
		return strings.ReplaceAll(strings.Trim(directory, "/."), "/", "\\")
	default:
		return ""
	}
}

func underProjectEntry(dir, name string) bool {
	return dir == name || strings.HasPrefix(name, dir+string(filepath.Separator))
}

func (w *workbench) relocateProjectEntry(tree *projectTree, from, to string) {
	move := func(path string) string {
		if underProjectEntry(from, path) {
			return to + strings.TrimPrefix(path, from)
		}
		return path
	}
	seen := make(map[*document]bool)
	for _, b := range w.allTabs() {
		if seen[b.document] {
			continue
		}
		seen[b.document] = true
		old := b.path.Get()
		if next := move(old); next != old {
			diskPath := next
			if filepath.IsAbs(next) {
				diskPath = filepath.Base(next)
			}
			b.disk = b.disk.Moved(diskPath)
			b.path.Set(next)
		}
	}
	tree.expanded.Update(func(items []string) []string {
		out := slices.Clone(items)
		for i, item := range items {
			out[i] = move(item)
		}
		return out
	})
	history := tree.navigation.Get()
	history.places = slices.Clone(history.places)
	for i := range history.places {
		history.places[i].path = move(history.places[i].path)
	}
	tree.navigation.Set(history)
	closed := slices.Clone(w.closedTabs.Get())
	for i := range closed {
		closed[i].path = move(closed[i].path)
	}
	w.closedTabs.Set(closed)
}

func (w *workbench) trashProjectEntry() {
	tree := w.project.Get()
	path := filepath.Clean(tree.selected.Get())
	w.confirming = true
	tr := locales.For(w.cx)
	w.openAlertDialog(core.AlertConfig{
		Title: tr.TrashProjectEntry(path), Cancelable: true,
		Actions: []core.AlertAction{{Label: tr.Cancel(), Role: core.AlertCancel}, {Label: tr.MoveToTrash(), Role: core.AlertDestructive}},
	}, func(choice int) {
		w.confirming = false
		if choice != 1 || w.project.Get() != tree {
			return
		}
		var tabs []*buffer
		for _, b := range w.allTabs() {
			if underProjectEntry(path, b.path.Get()) {
				tabs = append(tabs, b)
			}
		}
		w.guardClose(tabs, func(ok bool) {
			if !ok || w.project.Get() != tree {
				return
			}
			w.confirming = true
			go func() {
				folder, relative, err := tree.entryFolder(path, false)
				absolute := ""
				isDir := false
				if err == nil {
					absolute, err = folder.TrashPath(relative)
					if err == nil {
						if info, statErr := os.Lstat(absolute); statErr == nil {
							isDir = info.IsDir()
						}
					}
				}
				w.cx.Post(func() {
					finish := func(err error) {
						w.confirming = false
						if w.project.Get() != tree {
							return
						}
						if err != nil {
							w.reportFolderError(locales.ProjectEntryFailed(w.cx, w.reason(err)))
							return
						}
						w.removeTabs(tabs)
						if isDir {
							tree.invalidateJavaFileCache()
						} else {
							tree.invalidateJavaFileCache(path)
						}
						tree.todo.invalidate()
						parent := filepath.Dir(path)
						if parent == tree.scratchDir {
							parent = scratchRootID
						}
						tree.selected.Set(parent)
						tree.read(filepath.Dir(path))
						w.refreshGitStatus(tree)
						w.confirmGitEntryChange(tree, path, false)
					}
					if err != nil {
						finish(err)
						return
					}
					desktop.TrashFile(w.cx, absolute, func(_ string, err error) { finish(err) })
				})
			}()
		})
	})
}

func (w *workbench) projectEntryDialog(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	close := func() {
		if !w.confirming {
			w.entryDialog = nil
			w.openDialog.Set("")
			w.focusProject()
		}
	}
	label := func() string {
		if d := w.entryDialog; d != nil {
			return w.actions.byID(d.action).label(tr)
		}
		return tr.NewProjectFile()
	}
	return base.Dialog{Animation: core.ModalNone, TestID: "project-entry-dialog", LabelFunc: label, Open: func() bool { return w.openDialog.Get() == entryDialogID },
		NoCloseOnEscape: true, NoCloseOnBackdropPress: true, OnCancel: close,
		BackdropStyle: core.Style{Background: core.Transparent}, PopupStyle: core.Style{Padding: core.All(16), BorderWidth: 1, CornerRadius: 10, Gap: 8},
		PopupStyleFunc: func() core.Style {
			p := cx.Palette()
			width := core.Points(420)
			if d := w.entryDialog; d != nil && d.action == newFileID {
				width = 620
			}
			return core.Style{Width: core.Pt(min(width, max(0, cx.Env().Window().Width-24))), MaxHeight: core.Pct(88),
				Background: p.Colors["popup"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			d := w.entryDialog
			if d == nil {
				return nil
			}
			if d.action == newFileID {
				d.fileAndCodeTemplatesID.Get()
				d.fileAndCodeTemplatesKindID.Get()
				d.fileAndCodeTemplatesVariables.Get()
			}
			children := []core.Node{core.Text{ContentFunc: label}}
			var selectedTemplate fileandcodetemplates.Template
			if d.action == newFileID {
				children = append(children, w.projectEntryFileAndCodeTemplatesControls(cx, d, tr)...)
				selectedTemplate, _, _ = selectedProjectEntryFileAndCodeTemplate(d)
			}
			nameLabel := tr.ConfigurationName()
			if extension := projectEntryTemplateExtension(selectedTemplate); d.action == newFileID && extension != "" {
				nameLabel = tr.ProjectFileTemplateName(strings.TrimPrefix(extension, "."))
			}
			children = append(children, ui.Input{TestID: "project-entry.name", Ref: &d.ref, Label: nameLabel,
				Value: d.name.Get, OnChange: d.name.Set, AutoFocus: true, Readonly: selectedTemplate.FileName != "" && d.action == newFileID,
				Disabled: d.busy.Get, NoAutoCorrect: true, OnSubmit: func(string) { w.submitProjectEntry(d) }})
			if d.action == newFileID {
				children = append(children, projectEntryFileAndCodeTemplatesVariableFields(d)...)
			}
			children = append(children, notice(cx, "project-entry.error", d.message),
				core.View{Style: row.Merge(core.Style{Gap: 6, JustifyContent: core.JustifyEnd}), Children: []core.Node{
					ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, Disabled: d.busy.Get, OnPress: close},
					ui.Button{TestID: "project-entry.apply", Text: tr.Ok(), Variant: ui.ButtonPrimary,
						Disabled: func() bool { return d.busy.Get() || d.name.Get() == "" }, OnPress: func() { w.submitProjectEntry(d) }},
				}})
			return core.Scroll{TestID: "project-entry.content", Style: core.Style{MaxHeight: core.Pct(85)}, Children: []core.Node{
				core.View{Style: core.Style{Gap: 9}, Children: children},
			}}
		})}}
}

func (w *workbench) projectEntryMenu(tr locales.Messages, tree *projectTree, path string, file bool) []desktop.MenuItem {
	menuIcon := func(icon glyph) desktop.MenuIcon { return desktop.MenuIcon{SVG: icon.SVG(w.cx.Dark(), 14)} }
	withIcon := func(item desktop.MenuItem, icon glyph) desktop.MenuItem {
		item.Icon = menuIcon(icon)
		return item
	}
	if path == scratchRootID || scratchFilePath(tree.scratchDir, path) {
		items := []desktop.MenuItem{
			withIcon(w.menuAction(tr, newScratchID), icons.NewFile),
			w.menuAction(tr, httpNewID),
		}
		if file {
			items = append(items, desktop.MenuItem{Separator: true},
				withIcon(w.menuAction(tr, renameEntryID), icons.Edit),
				withIcon(w.menuAction(tr, trashEntryID), icons.Delete))
		}
		return items
	}
	newMenu := desktop.MenuItem{
		Label: tr.NewMenu(),
		Icon:  menuIcon(icons.Plus),
		Items: []desktop.MenuItem{
			withIcon(w.menuAction(tr, newFileID), icons.NewFile),
			withIcon(w.menuAction(tr, newDirectoryID), icons.Folder),
			{Separator: true},
			w.menuAction(tr, httpNewProjectID),
		},
	}
	absPath := absoluteDocumentPath(tree, path)
	copyPaths := []desktop.MenuItem{
		{Label: tr.AbsolutePath(), OnSelect: func() { w.cx.SetClipboard(absPath) }},
		{Label: tr.FileName(), OnSelect: func() { w.cx.SetClipboard(filepath.Base(absPath)) }},
	}
	if path != "." && filepath.IsLocal(path) {
		copyPaths = append(copyPaths, desktop.MenuItem{
			Label:    tr.PathFromContentRoot(),
			OnSelect: func() { w.cx.SetClipboard(filepath.ToSlash(path)) },
		})
	}
	openIn := desktop.MenuItem{
		Label: tr.TabOpenIn(),
		Icon:  menuIcon(icons.ExternalLink),
		Items: []desktop.MenuItem{
			{Label: revealInFileManagerLabel(w.cx), OnSelect: func() {
				w.cx.RevealFile(absPath, func(err error) {
					if err != nil && w.project.Get() == tree {
						w.showWorkbenchError("", w.reason(err))
					}
				})
			}},
		},
	}
	items := []desktop.MenuItem{
		newMenu,
		{Separator: true},
		{Label: tr.CopyPathReference(), Icon: menuIcon(icons.Copy), Items: copyPaths},
		openIn,
		{Separator: true},
		withIcon(w.menuAction(tr, renameEntryID), icons.Edit),
		withIcon(w.menuAction(tr, trashEntryID), icons.Delete),
	}
	if w.gitAnyRepositoryRequired(tr) == "" {
		items = append(items, desktop.MenuItem{Separator: true}, desktop.MenuItem{
			Label: tr.Git(),
			Icon:  menuIcon(icons.Branch),
			Items: w.gitContextMenuItems(w.cx, tree, path, file, false),
		})
	}
	if file {
		items = append(items, desktop.MenuItem{Separator: true})
		if tree.localHistory.Enabled() {
			lh := w.localHistoryMenu(tr, tree, path)
			lh.Icon = menuIcon(icons.History)
			items = append(items, lh)
		}
		items = append(items, w.fileTypeMenu(tree, path)...)
		items = append(items, desktop.MenuItem{Separator: true})
		items = append(items, w.comparisonMenuItems(w.cx, path, false)...)
	}
	if color := w.fileColorMenu(tr, tree, path, !file); color != nil {
		items = append(items, desktop.MenuItem{Separator: true}, *color)
	}
	items = append(items, w.deploymentContextMenuItems(tr, tree, path)...)
	return items
}
