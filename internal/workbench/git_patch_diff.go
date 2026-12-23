package workbench

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/diff"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) openGitPatchDiff(cx *core.Scope, d *gitPatchDialog, repo *workspace.Folder, review *workspace.GitPatchReview, path string) {
	if repo == nil {
		repo = d.tree.root
	}
	files := review.Files()
	first := slices.IndexFunc(files, func(file workspace.GitPatchFile) bool { return file.Source == path })
	if first < 0 || !w.currentGitPatch(d) {
		return
	}
	tr := locales.For(cx)
	ctx := cx.Context()
	desktop.OpenWindow(w.windowOwner, desktop.WindowOptions{
		Key: "git-patch-diff:" + repo.Path, Title: tr.GitPatchDiff(files[first].Path), Width: 900, Height: 560,
	}, func(cx *core.Scope) core.Node {
		window, own := cx.CurrentWindow(), cx.Context()
		go func() {
			select {
			case <-ctx.Done():
				cx.Post(window.Close)
			case <-own.Done():
			}
		}()
		pos := core.NewSignal(cx, first)
		file := func() workspace.GitPatchFile { return files[pos.Get()] }
		type patchPreview struct {
			path     string
			versions workspace.GitPatchVersions
			err      error
		}
		loaded := core.NewSignal(cx, (*patchPreview)(nil))
		cx.Effect(func() {
			current := file()
			loaded.Set(nil)
			if current.Binary || !strings.Contains(current.Diff, "\n@@ ") {
				return
			}
			request, cancel := context.WithCancel(cx.Context())
			cx.Cleanup(cancel)
			go func() {
				versions, err := repo.GitPreviewPatchFile(request, *review, current.Source)
				cx.Post(func() {
					if request.Err() == nil {
						loaded.Set(&patchPreview{path: current.Path, versions: versions, err: err})
					}
				})
			}()
		})
		cx.Effect(func() { w.applyAppearance(cx) })
		cx.Effect(func() { desktop.SetTitle(cx, tr.GitPatchDiff(file().Path)) })
		step := func(delta int) { pos.Set(max(0, min(len(files)-1, pos.Get()+delta))) }
		modifier := "alt"
		if cx.Env().OS() == core.OSMacOS {
			modifier = "ctrl"
		}
		cx.OnKey(modifier+"+shift+left", func() { step(-1) })
		cx.OnKey(modifier+"+shift+right", func() { step(1) })
		cx.OnKey("escape", window.Close)
		return core.View{TestID: "git-patch-diff-window", Style: fill.Merge(core.Style{FontFamily: uiFont, FontSize: bodySize}),
			StyleFunc: func() core.Style { return core.Style{Background: role(cx, "surface")(), Color: role(cx, "text")()} },
			Children: []core.Node{
				core.View{Role: core.RoleToolbar, Style: row.Merge(core.Style{Padding: core.Symmetric(4, 8), Gap: 5}), Children: []core.Node{
					mergeButton(cx, "git-patch-diff.previous", tr.GitPatchPreviousFile(), icons.Left, func() { step(-1) }, func() bool { return pos.Get() == 0 }),
					mergeButton(cx, "git-patch-diff.next", tr.GitPatchNextFile(), icons.Right, func() { step(1) }, func() bool { return pos.Get() == len(files)-1 }),
					core.Text{ContentFunc: func() string { return file().Path }, MaxLines: 1, Style: fill},
					mergeButton(cx, "git-patch-diff.close", tr.Close(), icons.Close, window.Close, nil),
				}},
				core.Show{When: func() bool { return file().Problem != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Text{Role: core.RoleStatus, ContentFunc: func() string { return file().Problem },
						Style: core.Style{Padding: core.All(8)}, StyleFunc: ui.Colored(role(cx, "warning"))}
				}},
				func() core.Node {
					patchMode := core.NewMemo(cx, func() string {
						current := file()
						if current.Binary {
							return "binary"
						}
						if !strings.Contains(current.Diff, "\n@@ ") {
							return "plain"
						}
						preview := loaded.Get()
						if preview == nil || preview.path != current.Path {
							return "loading"
						}
						if preview.err != nil {
							return "error"
						}
						if preview.versions.Base == nil {
							return "two-way"
						}
						return "three-way:" + current.Path
					})
					return core.Dynamic(func(cx *core.Scope) core.Node {
						mode := patchMode.Get()
						switch {
						case mode == "binary":
							return core.Text{ContentFunc: tr.HexBinaryFile, Style: core.Style{Padding: core.All(12)}}
						case mode == "plain":
							return core.Scroll{Style: fill, Children: []core.Node{
								core.Text{ContentFunc: func() string { return file().Diff }, Style: core.Style{FontFamily: codeFont, Padding: core.All(8)}}},
							}
						case mode == "loading":
							return core.Text{ContentFunc: tr.Loading, Style: core.Style{Padding: core.All(12)}}
						case mode == "error":
							return core.View{Style: fill, Children: []core.Node{
								core.Text{TestID: "git-patch-diff.error", Role: core.RoleStatus,
									ContentFunc: func() string {
										if p := loaded.Get(); p != nil && p.err != nil {
											return w.gitError(p.err)
										}
										return ""
									},
									Style: core.Style{Padding: core.All(8)}, StyleFunc: ui.Colored(role(cx, "warning"))},
								diff.View{TestID: "git-patch.preview", StylesFunc: w.gitDiffStyles(cx),
									Patch: func() string { return file().Diff },
									Style: fill, SoftWrap: true, Selectable: true, FontFamily: codeFont, FontSize: bodySize},
							}}
						case mode == "two-way":
							caption := func(title func() string) core.Node {
								return core.Text{ContentFunc: title, MaxLines: 1, Style: fill.Merge(core.Style{
									Height: core.Pt(26), Padding: core.Symmetric(4, 8), FontSize: labelSize, Borders: core.Edges{Bottom: 1},
								}), StyleFunc: func() core.Style {
									return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")(), Color: role(cx, "secondary")()}
								}}
							}
							return core.View{Style: fill, Children: []core.Node{
								core.View{Style: row, Children: []core.Node{caption(tr.GitPatchLocalVersion), caption(tr.GitPatchPatchedVersion)}},
								diff.View{TestID: "git-patch.preview", StylesFunc: w.gitDiffStyles(cx),
									OldValue: func() string {
										if p := loaded.Get(); p != nil {
											return p.versions.Local
										}
										return ""
									},
									NewValue: func() string {
										if p := loaded.Get(); p != nil {
											return p.versions.Patched
										}
										return ""
									},
									LanguageFunc: func() string { return filepath.Base(file().Path) },
									Style:        fill, SoftWrap: true, Selectable: true, FontFamily: codeFont, FontSize: bodySize},
							}}
						default:
							current := file()
							preview := loaded.GetUntracked()
							return w.gitPatchVersionsView(cx, current.Path, preview.versions)
						}
					})
				}(),
			}}
	})
}

func (w *workbench) gitPatchVersionsView(cx *core.Scope, path string, versions workspace.GitPatchVersions) core.Node {
	tr := locales.For(cx)
	caption := func(title string) core.Node {
		return core.Text{Content: title, MaxLines: 1, Style: fill.Merge(core.Style{
			Height: core.Pt(26), Padding: core.Symmetric(4, 8), FontSize: labelSize, Borders: core.Edges{Bottom: 1},
		}), StyleFunc: func() core.Style {
			return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")(), Color: role(cx, "secondary")()}
		}}
	}
	name := filepath.Base(path)
	if versions.Base == nil {
		return core.View{Style: fill, Children: []core.Node{
			core.View{Style: row, Children: []core.Node{caption(tr.GitPatchLocalVersion()), caption(tr.GitPatchPatchedVersion())}},
			diff.View{TestID: "git-patch.preview", StylesFunc: w.gitDiffStyles(cx), OldValue: func() string { return versions.Local },
				NewValue: func() string { return versions.Patched }, Language: name, Style: fill,
				SoftWrap: true, Selectable: true, FontFamily: codeFont, FontSize: bodySize},
		}}
	}
	pane := func(id, title, text string) base.ResizablePanel {
		return base.ResizablePanel{MinSize: 100, Children: []core.Node{
			core.View{Style: row, Children: []core.Node{caption(title)}},
			editor.Editor{TestID: "git-patch-diff." + id, Label: title, Value: func() string { return text },
				Style: fill, Language: name, ReadOnly: true, NoFolding: true,
				FontFamily: codeFont, FontSize: bodySize, LineHeight: codeLine},
		}}
	}
	return base.ResizablePanelGroup{TestID: "git-patch.preview", Axis: base.Horizontal, Style: fill,
		HandleLabel: tr.ResizeGitDiff(), Panels: []base.ResizablePanel{
			pane("local", tr.GitPatchLocalVersion(), versions.Local),
			pane("base", tr.GitMergeBase(), *versions.Base),
			pane("patched", tr.GitPatchPatchedVersion(), versions.Patched),
		}}
}
