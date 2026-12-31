package workbench

import (
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func absoluteDocumentPath(tree *projectTree, path string) string {
	if tree == nil || filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(tree.root.Path, path)
}

func hasPendingChanges(tabs []*buffer) bool {
	return slices.ContainsFunc(tabs, func(b *buffer) bool { return b.dirty.Get() || b.saving.Get() || b.modifiedInput() })
}

func (b *buffer) modifiedInput() bool {
	return b.input != nil && b.input.draftModified != nil && b.input.draftModified()
}

// A close acts on a fixed set of documents. Wait for existing writes before
// asking, and apply the discard decision only when the caller commits the close.
func (w *workbench) guardClose(tabs []*buffer, done func(bool)) {
	w.guardCloseDocuments(tabs, true, done)
}

func (w *workbench) guardCloseDocuments(tabs []*buffer, keepOtherWindows bool, done func(bool)) {
	if w.closing.Get() || w.confirming {
		done(false)
		return
	}
	w.request++
	w.closing.Set(true)
	remaining := make(map[*document]bool)
	for _, tab := range w.allTabs() {
		if !slices.Contains(tabs, tab) {
			remaining[tab.document] = true
		}
	}
	var closing []*buffer
	for _, tab := range tabs {
		if !remaining[tab.document] {
			closing = append(closing, tab)
			remaining[tab.document] = true
		}
	}
	finish := func(ok bool) {
		done(ok)
		w.closing.Set(false)
	}
	var wait func()
	confirmed := make(map[*buffer]bool)
	wait = func() {
		var dirty []*buffer
		for _, b := range closing {
			if b.saving.Get() {
				b.afterSave = append(b.afterSave, func(bool) { wait() })
				return
			}
			if keepOtherWindows && b.sharedWindow &&
				slices.ContainsFunc(w.documentTabs(b.document), func(other *buffer) bool {
					return other.owner != w && !other.owner.disposed && !other.owner.closing.Get()
				}) {
				continue
			}
			if b.modifiedInput() && !confirmed[b] {
				tr := locales.For(w.cx)
				label := tr.GitMergeExit()
				if b.input.terminal != nil {
					label = tr.TerminalTerminateButton()
				}
				w.openAlertDialog(core.AlertConfig{
					Title: b.input.discardTitle(tr), Message: b.input.discardMessage(tr), Cancelable: true,
					Actions: []core.AlertAction{{Label: tr.Cancel(), Role: core.AlertCancel}, {Label: label, Role: core.AlertDestructive}},
				}, func(choice int) {
					if choice == 1 {
						confirmed[b] = true
						wait()
					} else {
						finish(false)
						w.focusActiveEditor()
					}
				})
				return
			}
			if b.dirty.Get() {
				dirty = append(dirty, b)
			}
		}
		if len(dirty) == 0 {
			finish(true)
			return
		}
		tr := locales.For(w.cx)
		title := tr.UnsavedTitle(bufferDisplayTitle(dirty[0]))
		if len(dirty) > 1 {
			title = tr.UnsavedFilesTitle(strconv.Itoa(len(dirty)))
		}
		w.openAlertDialog(core.AlertConfig{
			Title: title, Cancelable: true,
			Actions: []core.AlertAction{
				{Label: tr.Save()}, {Label: tr.KeepEditing(), Role: core.AlertCancel}, {Label: tr.Discard(), Role: core.AlertDestructive},
			},
		}, func(choice int) {
			switch choice {
			case 0:
				w.saveBeforeClose(dirty, finish)
			case 2:
				finish(true)
			default:
				finish(false)
				w.focusActiveEditor()
			}
		})
	}
	wait()
}

func (w *workbench) saveBeforeClose(tabs []*buffer, done func(bool)) {
	for _, b := range tabs {
		if !b.dirty.Get() && !b.saving.Get() {
			continue
		}
		after := func(clean bool) {
			if clean {
				w.saveBeforeClose(tabs, done)
				return
			}
			done(false)
			w.activateTab(b, true)
		}
		if b.saving.Get() {
			b.afterSave = append(b.afterSave, after)
		} else {
			w.saveDocument(b, false, after)
		}
		return
	}
	done(true)
}

func (w *workbench) saveActive() {
	if b := w.active.Get(); b != nil && !b.saving.Get() && (b.dirty.Get() || (w.lightEdit.Get() && b.disk == nil && b.input == nil)) {
		w.saveDocument(b, false, nil)
	}
}

func (w *workbench) saveAll() {
	if w.lightEdit.Get() {
		if b := w.active.Get(); b != nil && b.disk == nil && !b.dirty.Get() && !b.saving.Get() {
			w.saveActive()
		} else {
			w.saveBeforeClose(w.allTabs(), func(bool) {})
		}
		return
	}
	for _, b := range w.allTabs() {
		if b.dirty.Get() && !b.saving.Get() {
			w.saveDocument(b, false, nil)
		}
	}
}

func (w *workbench) saveCopy() {
	if b := w.active.Get(); b != nil && b.disk != nil && !b.saving.Get() && !b.isReadOnly() {
		w.saveDocument(b, true, nil)
	}
}

func (w *workbench) saveDocument(b *buffer, asCopy bool, done func(bool)) {
	w.writeDocument(b, asCopy, false, done)
}

func (w *workbench) writeDocument(b *buffer, asCopy, automatic bool, done func(bool)) {
	baseline, text := b.disk, b.text
	if baseline == nil {
		w.saveUntitled(b, done)
		return
	}
	save := baseline.Save
	version := b.version.Get()
	var prepare func(string) string
	var cleanup workspace.SaveCleanup
	if !asCopy {
		cleanup = w.editorSaveCleanup(b)
		if !automatic {
			prepare = w.prepareSaveText(b)
		}
	}
	tree := w.project.Get()
	limit, now := w.historyLimit.Get(), w.cx.WallTime()
	recordHistory := tree != nil && !asCopy && b.virtualDoc == nil && filepath.IsLocal(b.path.Get())
	if asCopy {
		save = baseline.SaveCopy
	} else if separator := b.lineSeparatorOverride; separator != "" {
		save = func(text string) (*workspace.Document, error) { return baseline.SaveWithLineSeparator(text, separator) }
	} else if current := b.endings.Get(); current != "" && current != baseline.LineEndings {
		save = func(text string) (*workspace.Document, error) { return baseline.SaveWithLineSeparator(text, current) }
	} else if separator := w.effectiveCodeStyle().General.LineSeparator; separator != "" && separator != "Auto" {
		save = func(text string) (*workspace.Document, error) { return baseline.SaveWithLineSeparator(text, separator) }
	}
	if tree != nil && tree.remote != nil && !asCopy && b.virtualDoc == nil {
		localSave := save
		save = func(text string) (*workspace.Document, error) {
			next, err := localSave(text)
			if err != nil {
				return nil, err
			}
			return tree.remote.saveDocument(tree.ctx, next, text)
		}
	}
	if done != nil {
		b.afterSave = append(b.afterSave, done)
	}
	b.saving.Set(true)
	b.message.Set("")
	go func() {
		formatted := text
		if prepare != nil {
			formatted = prepare(text)
		}
		formatted = cleanup.Apply(baseline.Text, formatted)
		next, err := save(formatted)
		var historyErr error
		if err == nil && recordHistory && formatted != baseline.Text {
			historyErr = tree.localHistory.Record(baseline.Path, baseline.Text, now, limit)
		}
		w.cx.Post(func() {
			b.saving.Set(false)
			var remoteSaveErr *remoteProjectSaveError
			switch {
			case errors.Is(err, workspace.ErrChanged):
				b.conflict.Set(true)
			case errors.As(err, &remoteSaveErr) && next != nil:
				b.disk = next
				b.message.Set(locales.RemoteProjectSaveFailed(w.cx, w.reason(remoteSaveErr)))
				b.conflict.Set(false)
				b.dirty.Set(true)
			case err != nil:
				b.message.Set(locales.SaveFailed(w.cx, baseline.Path, w.reason(err)))
			default:
				b.disk = next
				b.lineSeparatorOverride = ""
				if historyErr != nil {
					b.message.Set(locales.LocalHistoryUnavailable(w.cx, w.reason(historyErr)))
				}
				if formatted != text && b.version.Get() == version && b.text == text {
					owner := b.undoOwner
					if owner == nil || owner.owner.disposed {
						owner = b
					}
					_ = w.applyBufferEdits(owner, []editor.Edit{editorReplacement(text, formatted)})
				}
				path := next.Path
				if filepath.IsAbs(b.path.Get()) {
					path = next.AbsolutePath()
				}
				b.path.Set(path)
				b.endings.Set(next.LineEndings)
				b.conflict.Set(false)
				b.dirty.Set(b.text != next.Text)
				if tree != nil && tree.remote == nil && b.virtualDoc == nil && w.project.Get() == tree {
					w.checkJSDependenciesChanged(tree, next.Path)
					w.checkJavaLombokBuildFileChanged(tree, next.Path)
					switch strings.ToLower(filepath.Ext(next.Path)) {
					case ".css", ".scss", ".sass", ".less", ".vue", ".svelte", ".html", ".tsx", ".jsx", ".ts", ".js":
						w.refreshProjectCSSVars(tree)
					}
					tree.todo.invalidate()
					tree.invalidateJavaFileCache(next.Path)
					w.refreshGitStatus(tree)
					if !asCopy && !b.dirty.Get() {
						w.notifyLSPSaved(tree, b)
						if w.plugins != nil {
							w.plugins.notifyWorkspaceDocumentSaved(b)
						}
						deployment := w.effectiveDeploymentSettings(tree.root.Path)
						if deployment.AutoUpload == workspace.AutoUploadAlways || deployment.AutoUpload == workspace.AutoUploadOnExplicitSave && !automatic {
							if serverID := w.deploymentDefaultServerID(deployment); serverID != "" {
								w.startDeploymentTransfer(tree, deployment, serverID, []string{path}, deploymentUploadKind)
							}
						}
					}
				}
				if asCopy && tree != nil && w.project.Get() == tree {
					if active := w.active.Get(); active != nil && active.document == b.document {
						tree.selected.Set(path)
					}
					tree.read(filepath.Dir(path))
				}
			}
			clean := err == nil && !b.dirty.Get()
			pending := b.afterSave
			b.afterSave = nil
			for _, f := range pending {
				f(clean)
			}
		})
	}()
}

func (w *workbench) reloadActive() {
	b := w.active.Get()
	if b == nil || b.disk == nil || b.saving.Get() {
		return
	}
	reload := func() {
		tree := w.project.Get()
		baseline, text := b.disk, b.text
		b.message.Set("")
		go func() {
			next, err := baseline.ReadEditorCurrent()
			w.cx.Post(func() {
				open := w.allTabs()
				if w.project.Get() != tree || !slices.ContainsFunc(open, func(tab *buffer) bool { return tab.document == b.document }) || b.saving.Get() ||
					b.disk != baseline || b.text != text || w.closing.Get() {
					return
				}
				if err != nil {
					b.message.Set(locales.OpenFileFailed(w.cx, baseline.Path, w.reason(err)))
					return
				}
				w.useDiskVersion(b.document, open, next, false)
			})
		}()
	}
	if !b.dirty.Get() {
		reload()
		return
	}
	tr := locales.For(w.cx)
	w.confirming = true
	w.openAlertDialog(core.AlertConfig{
		Title: tr.ReloadTitle(b.path.Get()), Cancelable: true,
		Actions: []core.AlertAction{{Label: tr.KeepEditing(), Role: core.AlertCancel}, {Label: tr.Reload(), Role: core.AlertDestructive}},
	}, func(choice int) {
		w.confirming = false
		if choice == 1 {
			reload()
		} else {
			w.focusActiveEditor()
		}
	})
}
