package workbench

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui/diff"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/viewer"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const gitFileDiffDialogID = "git-file-diff-dialog"

type gitFileDiff struct {
	tree          *projectTree
	key, path, id string
	load          func(context.Context) (string, error)
}

type fileDiffPresentation struct {
	tree    *projectTree
	key     string
	title   func(locales.Messages) string
	view    func(*core.Scope, fileDiffHost) core.Node
	invoker *core.Ref
}

type fileDiffHost struct {
	tab      *buffer
	close    func()
	move     func()
	detached bool
}

func (w *workbench) openGitChangeDiff(tree *projectTree, selected trackedGitSelection) {
	if selected.change.Conflicted() {
		w.showGitConflicts(tree, "")
		return
	}
	if viewer.IsComparableImagePath(selected.change.Path) {
		beforeRev, afterRev := "HEAD", "WORKTREE"
		if selected.index {
			afterRev = ":0"
		} else if selected.change.Staged() {
			beforeRev = ":0"
		}
		beforePath := selected.change.Path
		if selected.change.Original != "" {
			beforePath = selected.change.Original
		}
		w.openGitImageDiff(&gitImageDiffSpec{
			tree:        tree,
			key:         "changes-img\x00" + selected.change.Path + "\x00" + strconv.FormatBool(selected.index),
			path:        selected.change.Path,
			beforeLabel: beforeRev,
			afterLabel:  afterRev,
			load: func(ctx context.Context) ([]byte, []byte, error) {
				var before []byte
				var err error
				if !selected.change.Untracked() {
					before, err = tree.root.GitShowBlob(ctx, beforeRev, beforePath)
					if err != nil {
						return nil, nil, err
					}
				}
				after, err := tree.root.GitShowBlob(ctx, afterRev, selected.change.Path)
				return before, after, err
			},
		})
		return
	}
	w.openGitFileDiff(&gitFileDiff{
		tree: tree, key: "changes\x00" + selected.change.Path + "\x00" + strconv.FormatBool(selected.index),
		path: selected.change.Path, id: "git-file-diff.patch",
		load: func(ctx context.Context) (string, error) {
			return tree.root.GitDiff(ctx, selected.change, selected.index)
		},
	})
}

func (w *workbench) openGitFileDiff(d *gitFileDiff) {
	if d.path == "" {
		return
	}
	w.presentFileDiff(&fileDiffPresentation{
		tree: d.tree, key: d.key,
		title: func(tr locales.Messages) string { return tr.GitDiffTab(filepath.Base(d.path)) },
		view:  func(cx *core.Scope, _ fileDiffHost) core.Node { return w.gitFileDiffPane(cx, d) },
	})
}

func (w *workbench) presentFileDiff(d *fileDiffPresentation) {
	if w.project.Get() != d.tree || w.closing.Get() || w.confirming || w.openDialog.Get() != "" {
		return
	}
	if !w.nonModalCommit(d.tree) {
		d.invoker = core.FocusedRef(w.cx)
		w.gitFileDiff = d
		w.openDialog.Set(gitFileDiffDialogID)
		return
	}
	if w.gitConfirmationFor(d.tree.root.Path).DiffAsTab == confirmationOn {
		w.openFileDiffTab(d)
		return
	}
	w.openFileDiffWindow(d)
}

func (w *workbench) openFileDiffTab(d *fileDiffPresentation) {
	w.openInput(&editorInput{key: d.key, icon: icons.Diff, title: d.title,
		view: func(cx *core.Scope, tab *buffer) core.Node {
			return d.view(cx, fileDiffHost{tab: tab, close: func() { w.runTabAction(closeTabID, tab) },
				move: func() { w.openFileDiffWindow(d) }})
		}})
}

func (w *workbench) openFileDiffWindow(d *fileDiffPresentation) {
	language := w.cx.Env().Language()
	desktop.OpenWindow(w.windowOwner, desktop.WindowOptions{
		Key: "git-file-diff:" + d.tree.root.Path + ":" + d.key, Title: d.title(locales.For(w.cx)), Width: 900, Height: 580,
	}, func(cx *core.Scope) core.Node {
		cx.SetLocale(language)
		cx.Effect(func() { w.applyAppearance(cx) })
		window, ctx := cx.CurrentWindow(), cx.Context()
		go func() {
			select {
			case <-d.tree.ctx.Done():
				cx.Post(window.Close)
			case <-ctx.Done():
			}
		}()
		close := window.Close
		cx.OnKeyWith("mod+w", core.KeyOptions{When: core.KeyAlways}, close)
		cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, close)
		return withPopupMenu(func(cx *core.Scope) core.Node {
			return d.view(cx, fileDiffHost{close: close, detached: true, move: func() {
				if w.project.Get() == d.tree && !w.closing.Get() && !w.confirming && w.openDialog.Get() == "" {
					w.openFileDiffTab(d)
					close()
					w.cx.CurrentWindow().Focus()
				}
			}})
		})
	})
}

func (w *workbench) gitFileDiffDialog(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { return w.openDialog.Get() == gitFileDiffDialogID }, Then: func(cx *core.Scope) core.Node {
		d := w.gitFileDiff
		title := func() string { return d.title(locales.For(cx)) }
		close := func() { w.openDialog.Set("") }
		cx.Cleanup(func() {
			if w.gitFileDiff == d {
				w.gitFileDiff = nil
			}
			w.cx.Post(func() {
				if w.project.Get() == d.tree && w.openDialog.Get() == "" && d.invoker != nil {
					d.invoker.Focus()
				}
			})
		})
		cx.Effect(func() {
			if w.project.Get() != d.tree {
				close()
			}
		})
		dialog := centeredDialog(cx, 880)
		dialog.TestID, dialog.LabelFunc, dialog.DefaultOpen = gitFileDiffDialogID, title, true
		dialog.NoCloseOnEscape, dialog.OnCancel = true, close
		dialog.Children = []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() { core.TriggerBack(cx) })
				return centeredDialogTitle(cx, title, close, nil)
			}),
			core.View{Style: core.Style{Height: core.Pt(490), MinHeight: core.Pt(0), FlexShrink: core.Shrink(1)},
				Children: []core.Node{withPopupMenu(func(cx *core.Scope) core.Node {
					return d.view(cx, fileDiffHost{close: close, move: func() { w.openFileDiffWindow(d) }})
				})}},
		}
		return dialog
	}}
}

func (w *workbench) gitFileDiffPane(cx *core.Scope, d *gitFileDiff) core.Node {
	tr := locales.For(cx)
	message, patch := core.NewSignal(cx, tr.Loading()), core.NewSignal(cx, "")
	cx.Effect(func() {
		d.tree.git.refresh.Get()
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			body, err := d.load(ctx)
			cx.Post(func() {
				if ctx.Err() != nil || d.tree != w.project.Get() {
					return
				}
				message.Set("")
				if err != nil {
					message.Set(w.gitError(err))
				} else if body == "" {
					message.Set(tr.GitStagingNoDiff())
				}
				patch.Set(body)
			})
		}()
	})
	return core.View{Style: fill, StyleFunc: func() core.Style {
		return core.Style{Background: cx.Palette().Surface, Color: cx.Palette().Text}
	}, Children: []core.Node{
		notice(cx, d.id+".message", message),
		core.Dynamic(func(cx *core.Scope) core.Node {
			body := patch.Get()
			var lfsBanner core.Node
			if ptr, ok := workspace.ParseGitLFSPointerFromDiff(body); ok {
				lfsBanner = w.gitLFSPointerBanner(cx, d.tree, "git-diff.lfs-banner", d.path, ptr)
			}
			if !strings.Contains(body, "\n@@ ") {
				return core.View{Style: fill, Children: []core.Node{
					lfsBanner,
					core.Scroll{TestID: d.id, Style: fill, Children: []core.Node{
						core.Text{Content: body, Style: core.Style{FontFamily: codeFont, FontSize: bodySize, Padding: core.All(6)}},
					}},
				}}
			}
			return core.View{Style: fill, Children: []core.Node{
				lfsBanner,
				diff.View{TestID: d.id, Patch: patch.Get, Selectable: true, SoftWrap: true,
					StylesFunc: w.gitDiffStyles(cx), FontFamily: codeFont, FontSize: bodySize, Style: fill},
			}}
		}),
	}}
}
