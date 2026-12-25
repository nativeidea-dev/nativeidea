package workbench

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	lightNewFileID  = "file.newUntitled"
	lightOpenFileID = "file.openFile"
	lightProjectID  = "lightEdit.openProject"
)

func (w *workbench) lightEditActions() actionCatalog {
	return actionCatalog{
		{id: lightNewFileID, label: locales.Messages.WelcomeNewFile, menu: locales.Messages.FileMenu, run: w.newLightFile},
		{id: lightOpenFileID, label: locales.Messages.WelcomeOpenFile, menu: locales.Messages.FileMenu, run: w.pickLightFiles},
		{id: lightProjectID, label: locales.Messages.WelcomeOpenProject, menu: locales.Messages.FileMenu, reason: func(tr locales.Messages) string {
			if !w.lightEdit.Get() {
				return tr.RequiresFile()
			}
			return ""
		}, run: w.openLightFileAsProject},
	}
}

func (w *workbench) lightEditWindow(open func(*workbench)) {
	if w.project.Get() == nil {
		open(w)
		return
	}
	size := w.cx.Env().Window()
	desktop.OpenWindow(w.windowOwner, desktop.WindowOptions{Title: locales.WelcomeLightEdit(w.cx), Width: size.Width, Height: size.Height},
		func(cx *core.Scope) core.Node {
			next := newSecondaryWorkbench(cx)
			next.joinWorkbenchWindows(w)
			open(next)
			return next.view()
		})
}

func (w *workbench) newLightFile() {
	w.lightEditWindow(func(w *workbench) {
		name := locales.WelcomeUntitled(w.cx)
		for i := 2; slices.ContainsFunc(w.allTabs(), func(b *buffer) bool { return b.path.Get() == name }); i++ {
			name = locales.WelcomeUntitled(w.cx) + " " + strconv.Itoa(i)
		}
		w.cx.Batch(func() {
			w.lightEdit.Set(true)
			w.insertTab(w.group.Get(), w.newDocumentState(name, "", "\n"), editorOpening{})
		})
	})
}

func (w *workbench) pickLightFiles() {
	revision := w.projectRequest
	w.cx.PickFiles(core.PickFilesOptions{Title: locales.WelcomeOpenFile(w.cx), Multiple: true}, func(files []core.File, err error) {
		if w.projectRequest != revision || w.closing.Get() || w.confirming {
			return
		}
		if err != nil {
			w.reportFolderError(locales.OpenFailed(w.cx, w.reason(err)))
			return
		}
		var paths []string
		for _, file := range files {
			if file.Path != "" {
				paths = append(paths, file.Path)
			}
		}
		if len(paths) != 0 {
			w.lightEditWindow(func(next *workbench) { next.openLightFiles(paths, editorOpening{}) })
		}
	})
}

func openLooseDocument(path string, options ...workspace.EncodingOptions) (*workspace.Document, error) {
	root, err := workspace.OpenFolder(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	encodingOptions := workspace.EncodingOptions{Fallback: "utf-8"}
	if len(options) > 0 {
		encodingOptions = options[0]
	}
	return root.OpenEditorDocumentWithEncoding(filepath.Base(path), false, encodingOptions)
}

func (w *workbench) openLightFiles(paths []string, open editorOpening) {
	if w.project.Get() != nil || w.closing.Get() || w.confirming {
		return
	}
	w.request++
	request, revision := w.request, w.projectRequest
	encodingOptions := w.fileEncodingOptions("", "")
	w.clearFolderError()
	type loaded struct {
		path string
		doc  *workspace.Document
		err  error
	}
	go func() {
		result := make([]loaded, 0, len(paths))
		for _, path := range paths {
			path = filepath.Clean(path)
			disk, err := openLooseDocument(path, encodingOptions)
			result = append(result, loaded{path, disk, err})
		}
		w.cx.Post(func() {
			if w.request != request || w.projectRequest != revision || w.project.Get() != nil || w.closing.Get() {
				return
			}
			var failure string
			w.cx.Batch(func() {
				for _, r := range result {
					if r.err != nil {
						failure = locales.OpenFileFailed(w.cx, r.path, w.reason(r.err))
						continue
					}
					w.lightEdit.Set(true)
					g := w.group.Get()
					if open.closed != nil && slices.Contains(w.editorLayout.Get().groups(), open.closed.group) {
						g = open.closed.group
					}
					if i := slices.IndexFunc(g.tabs.Get(), func(b *buffer) bool { return b.path.Get() == r.path }); i >= 0 {
						w.activateTab(g.tabs.Get()[i], true)
					} else {
						w.insertTab(g, w.newDocument(r.doc, r.path), open)
					}
				}
			})
			if failure != "" {
				w.reportFolderError(failure)
			}
		})
	}()
}

func droppedLocalPath(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return ""
	}
	path := u.Path
	if runtime.GOOS == "windows" && len(path) >= 3 && path[0] == '/' && path[2] == ':' {
		path = path[1:]
	}
	path = filepath.FromSlash(path)
	if !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
		return ""
	}
	return filepath.Clean(path)
}

func (w *workbench) openDroppedPaths(uris []string) {
	if w.openDialog.Get() != "" || w.confirming || w.closing.Get() {
		return
	}
	w.projectRequest++
	w.clearProjectOpening()
	revision := w.projectRequest
	uris = slices.Clone(uris)
	go func() {
		var directory string
		var paths []string
		for _, uri := range uris {
			path := droppedLocalPath(uri)
			if path == "" {
				continue
			}
			info, err := os.Stat(path)
			if err != nil {
				continue
			}
			switch {
			case info.IsDir() && directory == "":
				directory = path
			case info.Mode().IsRegular():
				paths = append(paths, path)
			}
		}
		w.cx.Post(func() {
			if w.projectRequest != revision || w.closing.Get() || w.confirming {
				return
			}
			if len(paths) != 0 {
				w.openLightFiles(paths, editorOpening{})
				if directory != "" {
					w.openProjectWindow(directory)
				}
			} else if directory != "" {
				w.openProject(directory)
			}
		})
	}()
}

func (w *workbench) openLightFileAsProject() {
	if b := w.active.Get(); b != nil && b.disk != nil {
		path := b.disk.AbsolutePath()
		w.requestProject(filepath.Dir(path), false, func(target *workbench, tree *projectTree) {
			target.openEditor(tree.root, filepath.Base(path), editorOpening{inEditor: true})
		})
		return
	}
	w.pickProject()
}

func (w *workbench) saveUntitled(b *buffer, done func(bool)) {
	path, text := b.path.Get(), b.text
	diskText := text
	if b.nativeToASCII && strings.EqualFold(filepath.Ext(path), ".properties") {
		diskText = workspace.EncodePropertiesASCII(diskText)
	}
	data, encodeErr := workspace.EncodeFileText(diskText, b.encoding, b.hasBOM)
	if encodeErr != nil {
		b.message.Set(locales.SaveFailed(w.cx, path, w.reason(encodeErr)))
		if done != nil {
			done(false)
		}
		return
	}
	if done != nil {
		b.afterSave = append(b.afterSave, done)
	}
	b.saving.Set(true)
	b.message.Set("")
	finish := func(saved bool, err error) {
		b.saving.Set(false)
		if err != nil {
			b.message.Set(locales.SaveFailed(w.cx, path, w.reason(err)))
		}
		pending := b.afterSave
		b.afterSave = nil
		for _, callback := range pending {
			callback(saved && err == nil && !b.dirty.Get())
		}
	}
	w.cx.SaveFile(core.SaveOptions{Name: untitledSaveFileName(b), Data: data, Accept: func(target string) error {
		if slices.ContainsFunc(w.allTabs(), func(tab *buffer) bool { return tab != b && tab.path.Get() == target }) {
			return errors.New(locales.WelcomeFileAlreadyOpen(w.cx))
		}
		return nil
	}}, func(saved bool, destination string, err error) {
		if !saved || err != nil {
			finish(false, err)
			return
		}
		options := w.fileEncodingOptions("", destination)
		go func() {
			disk, err := openLooseDocument(destination, options)
			w.cx.Post(func() {
				if err == nil {
					if b.virtualDoc != nil && w.plugins != nil {
						w.plugins.detachVirtualDocument(b)
					}
					b.disk = disk
					b.encoding, b.hasBOM, b.nativeToASCII = disk.Encoding, disk.HasBOM, disk.NativeToASCII
					b.path.Set(destination)
					b.endings.Set(disk.LineEndings)
					b.dirty.Set(b.text != text)
					b.conflict.Set(disk.Text != text)
				}
				finish(true, err)
			})
		}()
	})
}

func (w *workbench) lightEditView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	return core.View{TestID: "light-edit", Style: fill, StyleFunc: ui.Filled(role(cx, "surface")), Children: []core.Node{
		w.titlebar(cx, core.Text{ContentFunc: tr.WelcomeLightEdit}, core.View{Style: fill},
			iconButton(cx, lightNewFileID, tr.WelcomeNewFile, icons.NewFile, 28, func() { w.runAction(lightNewFileID) }),
			iconButton(cx, lightOpenFileID, tr.WelcomeOpenFile, icons.FileText, 28, func() { w.runAction(lightOpenFileID) })),
		core.Dynamic(func(cx *core.Scope) core.Node { return w.editorLayoutView(cx, w.editorLayout.Get()) }),
		core.View{TestID: "status-bar", Style: row.Merge(core.Style{Height: core.Pt(30), Padding: core.Symmetric(0, 12), Gap: 12, Overflow: core.Hidden}), StyleFunc: ui.Filled(role(cx, "raised")),
			Children: []core.Node{core.Text{ContentFunc: tr.WelcomeLightEdit, Style: core.Style{FlexShrink: core.NoShrink}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				base.Button{TestID: lightProjectID, LabelFunc: tr.WelcomeOpenProject, OnPress: func(core.PressEvent) { w.runAction(lightProjectID) },
					Style: core.Style{FlexShrink: core.NoShrink}, StyleFunc: ui.Colored(role(cx, "link")), Children: []core.Node{core.Text{ContentFunc: tr.WelcomeOpenProject}}},
				core.Show{When: func() bool { return w.statusMessage.Get() != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Text{
						TestID:      "status-bar.message",
						Role:        core.RoleStatus,
						LiveRegion:  core.LiveRegionPolite,
						ContentFunc: w.statusMessage.Get,
						MaxLines:    1,
						Style:       core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail},
						StyleFunc: func() core.Style {
							return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "secondary")()})
						},
					}
				}, Else: func(*core.Scope) core.Node { return core.View{Style: fill} }},
			}},
		w.windowNotificationBalloons(cx),
	}}
}
