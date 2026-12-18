package workbench

import (
	"context"
	"path/filepath"
	"slices"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	gitCreatePatchID         = "vcs.createPatch"
	gitCopyPatchID           = "vcs.copyPatch"
	gitApplyPatchID          = "vcs.applyPatch"
	gitApplyClipboardPatchID = "vcs.applyPatchFromClipboard"
	gitPatchDialogID         = "git-patch-dialog"
)

type gitPatchOrigin struct {
	path    string
	side    workspace.GitPatchSource
	shelf   *workspace.GitShelf
	commits []workspace.GitCommit
}

func (o gitPatchOrigin) shelfPatch() (string, error) {
	var paths []string
	if o.path != "" {
		paths = []string{o.path}
	}
	patch := o.shelf.Patch(paths)
	if patch == "" {
		return "", workspace.ErrGitPatchEmpty
	}
	return patch, nil
}

type gitPatchDialog struct {
	tree          *projectTree
	origin        gitPatchOrigin
	invoker       *core.Ref
	importing     bool
	source, patch string
	busy          *core.Signal[bool]
	message       *core.Signal[string]
	savedPath     *core.Signal[string]
	size          *core.Signal[core.Size]
}

func (w *workbench) gitPatchActions() actionCatalog {
	return actionCatalog{
		{id: gitCreatePatchID, label: locales.Messages.GitCreatePatch, menu: locales.Messages.Git,
			reason: w.gitRepositoryRequired, run: func() { w.openGitPatch(w.project.Get(), gitPatchOrigin{}) }},
		{id: gitCopyPatchID, label: locales.Messages.GitCopyPatch, menu: locales.Messages.Git,
			reason: w.gitRepositoryRequired, run: func() { w.copyGitPatch(w.project.Get(), gitPatchOrigin{}) }},
		{id: gitApplyPatchID, label: locales.Messages.GitApplyPatch, menu: locales.Messages.Git,
			reason: w.gitMultiRootWriteReason, run: func() { w.chooseGitPatch(w.project.Get(), "") }},
		{id: gitApplyClipboardPatchID, label: locales.Messages.GitApplyPatchClipboard, menu: locales.Messages.Git,
			reason: w.gitMultiRootWriteReason, run: func() { w.readClipboardGitPatch(w.project.Get()) }},
	}
}

func (w *workbench) openGitPatch(tree *projectTree, origin gitPatchOrigin) {
	w.showGitPatch(&gitPatchDialog{tree: tree, origin: origin})
}

func (w *workbench) showGitPatch(d *gitPatchDialog) {
	if d.tree != w.project.Get() || w.openDialog.Get() != "" || w.closing.Get() {
		return
	}
	w.patchRequest++
	d.invoker = core.FocusedRef(w.cx)
	d.busy, d.message = core.NewSignal(w.cx, false), core.NewSignal(w.cx, "")
	d.savedPath = core.NewSignal(w.cx, "")
	d.size = core.NewSignal(w.cx, core.Size{Width: 660, Height: 238})
	w.patchDialog = d
	w.openDialog.Set(gitPatchDialogID)
}

func (w *workbench) currentGitPatch(d *gitPatchDialog) bool {
	return w.patchDialog == d && w.project.Get() == d.tree && w.openDialog.Get() == gitPatchDialogID && !w.closing.Get()
}

func (w *workbench) closeGitPatch(d *gitPatchDialog) {
	if !w.currentGitPatch(d) {
		return
	}
	w.openDialog.Set("")
	w.patchDialog = nil
	w.cx.Post(func() {
		if w.project.Get() == d.tree && w.openDialog.Get() == "" && d.invoker != nil {
			d.invoker.Focus()
		}
	})
}

func (w *workbench) chooseGitPatch(tree *projectTree, path string) {
	tr := locales.For(w.cx)
	w.patchRequest++
	request := w.patchRequest
	current := func() bool {
		return w.patchRequest == request && w.project.Get() == tree && w.openDialog.Get() == "" && !w.closing.Get()
	}
	read := func(path string) {
		go func() {
			patch, err := workspace.ReadGitPatch(path)
			w.cx.Post(func() {
				if !current() {
					return
				}
				if err != nil {
					w.notify(tree, icons.Error, tr.GitApplyPatchTitle(), w.reason(err))
					return
				}
				w.showGitPatch(&gitPatchDialog{tree: tree, importing: true, source: path, patch: patch})
			})
		}()
	}
	if path != "" {
		read(path)
		return
	}
	w.cx.PickFiles(core.PickFilesOptions{Title: tr.GitApplyPatchTitle(), Start: tree.root.Path,
		Types: []string{".patch", ".diff"}, TypesName: tr.GitPatchFile()}, func(files []core.File, err error) {
		if !current() {
			return
		}
		if err != nil {
			w.notify(tree, icons.Error, tr.GitApplyPatchTitle(), w.reason(err))
		} else if len(files) != 0 && files[0].Path != "" {
			read(files[0].Path)
		}
	})
}

func (w *workbench) readClipboardGitPatch(tree *projectTree) {
	w.patchRequest++
	request := w.patchRequest
	w.cx.ReadClipboard(func(patch string) {
		if w.patchRequest == request && w.project.Get() == tree {
			w.showGitPatch(&gitPatchDialog{tree: tree, importing: true, source: locales.GitPatchClipboard(w.cx), patch: patch})
		}
	})
}

func gitPatchChanges(ctx context.Context, tree *projectTree, origin gitPatchOrigin) ([]workspace.GitChange, error) {
	status, err := tree.root.GitStatus(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(status.Changes, func(change workspace.GitChange) bool {
		if origin.path != "" && origin.path != change.Path {
			return true
		}
		switch origin.side {
		case workspace.GitPatchStagedChanges:
			return !change.Staged()
		case workspace.GitPatchUnstagedChanges:
			return !change.Modified() && !change.Untracked()
		default:
			return change.Untracked() && tree.root.IgnoredName(filepath.Base(change.Path))
		}
	}), nil
}

func (w *workbench) copyGitPatch(tree *projectTree, origin gitPatchOrigin) {
	w.patchRequest++
	request := w.patchRequest
	prepare := func(clean bool) {
		if !clean || w.project.Get() != tree || request != w.patchRequest {
			return
		}
		go func() {
			var patch string
			var err error
			if origin.shelf != nil {
				patch, err = origin.shelfPatch()
			} else {
				var changes []workspace.GitChange
				changes, err = gitPatchChanges(tree.ctx, tree, origin)
				if err == nil {
					patch, err = tree.root.GitCreatePatch(tree.ctx, changes, workspace.GitPatchExport{Source: origin.side})
				}
			}
			w.cx.Post(func() {
				if tree != w.project.Get() || request != w.patchRequest || w.closing.Get() {
					return
				}
				tr := locales.For(w.cx)
				if err != nil {
					w.notify(tree, icons.Error, tr.GitCreatePatchTitle(), w.gitError(err))
					return
				}
				w.cx.SetClipboard(patch)
				w.notify(tree, icons.Info, tr.GitPatchCopied(), "")
			})
		}()
	}
	if origin.shelf != nil {
		prepare(true)
		return
	}
	tabs := w.allTabs()
	if origin.path != "" {
		tabs = slices.DeleteFunc(tabs, func(tab *buffer) bool { return tab.path.Get() != origin.path })
	}
	w.saveBeforeClose(tabs, prepare)
}

func (w *workbench) exportGitPatch(d *gitPatchDialog, changes []workspace.GitChange, export workspace.GitPatchExport, destination, encoding string) {
	if !w.currentGitPatch(d) || d.busy.Get() {
		return
	}
	d.busy.Set(true)
	d.message.Set("")
	prepare := func(clean bool) {
		if !w.currentGitPatch(d) || !clean {
			d.busy.Set(false)
			return
		}
		tree, origin := d.tree, d.origin
		go func() {
			var patch string
			var err error
			switch {
			case origin.shelf != nil:
				patch, err = origin.shelfPatch()
			case len(origin.commits) != 0:
				commits := gitCommitHashes(origin.commits)
				slices.Reverse(commits)
				patch, err = tree.root.GitCreateCommitsPatch(tree.ctx, commits, export)
			default:
				patch, err = tree.root.GitCreatePatch(tree.ctx, changes, export)
			}
			var data []byte
			if err == nil && destination != "" {
				data, err = workspace.EncodeGitPatch(patch, encoding)
			}
			w.cx.Post(func() {
				if !w.currentGitPatch(d) {
					return
				}
				if err != nil {
					d.busy.Set(false)
					d.message.Set(w.gitError(err))
					return
				}
				w.deliverGitPatch(d, patch, destination, data)
			})
		}()
	}
	if len(d.origin.commits) != 0 || d.origin.shelf != nil {
		prepare(true)
		return
	}
	tabs := slices.DeleteFunc(w.allTabs(), func(tab *buffer) bool {
		return !slices.ContainsFunc(changes, func(change workspace.GitChange) bool { return change.Path == tab.path.Get() })
	})
	w.saveBeforeClose(tabs, prepare)
}

func (w *workbench) deliverGitPatch(d *gitPatchDialog, patch, destination string, data []byte) {
	tr := locales.For(w.cx)
	if destination == "" {
		w.cx.SetClipboard(patch)
		d.busy.Set(false)
		w.closeGitPatch(d)
		w.notify(d.tree, icons.Info, tr.GitPatchCopied(), "")
		return
	}
	w.cx.SaveFile(core.SaveOptions{Name: filepath.Base(destination), Start: filepath.Dir(destination), Data: data},
		func(saved bool, path string, err error) {
			if !w.currentGitPatch(d) {
				return
			}
			d.busy.Set(false)
			if err != nil {
				d.message.Set(w.reason(err))
			} else if saved {
				w.notify(d.tree, icons.Info, tr.GitPatchSaved(filepath.Base(path)), "")
				switch w.gitConfirmationFor(d.tree.root.Path).PatchSaved {
				case patchSavedAsk:
					d.savedPath.Set(path)
				case patchSavedReveal:
					w.closeGitPatch(d)
					w.revealSavedGitPatch(d.tree, path)
				default:
					w.closeGitPatch(d)
				}
			}
		})
}
