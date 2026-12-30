package workbench

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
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

func (w *workbench) gitPatchView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	current := func() *gitPatchDialog {
		if w.openDialog.Get() == gitPatchDialogID {
			return w.patchDialog
		}
		return nil
	}
	form := ui.Dialog{TestID: gitPatchDialogID, Open: func() bool {
		d := current()
		return d != nil && d.savedPath.Get() == ""
	},
		TitleFunc: func() string {
			if d := current(); d != nil && d.importing {
				return tr.GitApplyPatchTitle()
			}
			return tr.GitCreatePatchTitle()
		},
		LabelFunc: func() string {
			if d := current(); d != nil && d.importing {
				return tr.GitPatchApplySource(filepath.Base(d.source))
			}
			return tr.GitCreatePatchTitle()
		},
		TitleStyle:             core.Style{FontSize: bodySize, FontWeight: ui.Semibold},
		NoCloseOnBackdropPress: true,
		OnOpenChange: func(open bool, _ base.Reason) {
			if d := w.patchDialog; !open && d != nil && !d.busy.Get() {
				w.closeGitPatch(d)
			}
		},
		StyleFunc: func() core.Style {
			width := core.Points(560)
			if d := current(); d != nil && d.importing {
				width = d.size.Get().Width
			}
			window := cx.Env().Window()
			return core.Style{Width: core.Pt(max(0, min(width, window.Width-28))), MaxHeight: core.Pt(max(0, window.Height-35)),
				Padding: core.Edges{Top: 8, Left: 16, Right: 16, Bottom: 12}, Background: role(cx, "raised")(),
				BorderColor: role(cx, "popupBorder")(), CornerRadius: 10, Gap: 12, Shadows: dialogShadows(cx.Palette())}
		},
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			d := current()
			if d == nil {
				return nil
			}
			if d.importing {
				return withPopupMenu(func(cx *core.Scope) core.Node {
					return core.Group{w.gitPatchApplyForm(cx, d), gitDialogResize(cx, "git-patch.resize", d.size)}
				})
			}
			return w.gitPatchExportForm(cx, d)
		})},
	}
	return core.Group{form, core.Dynamic(func(cx *core.Scope) core.Node {
		if d := current(); d != nil && d.savedPath.Get() != "" {
			return w.gitPatchSavedDialog(cx, d, d.savedPath.Get())
		}
		return nil
	})}
}

func (w *workbench) gitPatchExportForm(cx *core.Scope, d *gitPatchDialog) core.Node {
	tr := locales.For(cx)
	root := d.tree.root.Path
	toFile, reverse := core.NewSignal(cx, true), core.NewSignal(cx, false)
	encoding := core.NewSignal(cx, "UTF-8")
	baseDir := core.NewSignal(cx, root)
	destination := core.NewSignal(cx, filepath.Join(root, "changes.patch"))
	changes := core.NewSignalFunc(cx, []workspace.GitChange(nil), slices.Equal)
	ready := core.NewSignal(cx, false)
	var fields []core.Node
	origin := d.origin
	local := origin.shelf == nil && len(origin.commits) == 0
	checklist := newPatchFileList(cx, func() []string {
		var paths []string
		for _, change := range changes.Get() {
			paths = append(paths, change.Path)
		}
		return paths
	})
	if local {
		ctx := cx.Context()
		go func() {
			files, err := gitPatchChanges(ctx, d.tree, origin)
			cx.Post(func() {
				if ctx.Err() != nil || !w.currentGitPatch(d) {
					return
				}
				if err != nil {
					d.message.Set(w.gitError(err))
				} else {
					changes.Set(files)
				}
				ready.Set(true)
			})
		}()
		exportIncluded := core.NewMemoFunc(cx, checklist.included, slices.Equal)
		fields = append(fields, core.View{Style: core.Style{Height: core.Pt(162), Borders: core.All(1), CornerRadius: 4, Overflow: core.Hidden},
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
			Children: []core.Node{
				core.View{TestID: "git-patch.export-header", Style: row.Merge(core.Style{Gap: 5, Padding: core.Symmetric(0, 12), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
					StyleFunc: func() core.Style {
						return core.Style{MinHeight: core.Pt(w.metrics().control), BorderColor: role(cx, "line")()}
					},
					Children: []core.Node{
						ui.Checkbox{TestID: "git-patch.export-include-all", Label: tr.GitPatchIncludeAll(),
							Disabled:      func() bool { return d.busy.Get() || len(changes.Get()) == 0 },
							Checked:       func() bool { return len(changes.Get()) > 0 && len(exportIncluded.Get()) == len(changes.Get()) },
							Indeterminate: func() bool { return len(exportIncluded.Get()) > 0 && len(exportIncluded.Get()) < len(changes.Get()) },
							OnChange:      checklist.includeAll},
						core.Text{Role: core.RoleHeader, Content: tr.GitPatchFiles(), Style: core.Style{FontWeight: ui.Semibold}},
						core.View{Style: fill},
						core.Text{TestID: "git-patch.export-count", ContentFunc: func() string {
							total, count := len(changes.Get()), len(exportIncluded.Get())
							if count != total {
								return tr.GitPatchSelectedFiles(strconv.Itoa(count), strconv.Itoa(total))
							}
							if total == 1 {
								return tr.GitPatchOneFile()
							}
							return tr.GitPatchFileCount(strconv.Itoa(total))
						}, MaxLines: 1, Style: core.Style{FontSize: labelSize, Color: core.ColorTextMuted}},
					}},
				w.gitPatchChecklist(cx, checklist, "git-patch.export-files", d.busy.Get, nil, nil,
					func() string {
						if !ready.Get() {
							return tr.Loading()
						}
						return tr.GitPatchNoChanges()
					}),
			}})
	} else {
		var label string
		if origin.shelf != nil {
			label = origin.shelf.Name
			if origin.path != "" {
				label = filepath.ToSlash(origin.path)
			}
		} else if len(origin.commits) == 1 {
			commit := origin.commits[0]
			label = commit.Short + " " + commit.Subject
		} else {
			label = tr.GitPatchCommits(strconv.Itoa(len(origin.commits)))
		}
		fields = append(fields, core.Text{Content: label, MaxLines: 1, Style: core.Style{Color: core.ColorTextMuted}})
	}
	if origin.shelf == nil {
		fields = append(fields, core.Text{Content: tr.GitPatchBaseDirectory()}, w.gitPatchDirectoryField(cx, d,
			"git-patch.base", tr.GitPatchBaseDirectory(), tr.GitPatchChooseBase(), baseDir))
	}
	fields = append(fields, ui.RadioGroup{Label: tr.GitPatchDestination(), Children: []core.Node{
		ui.Radio{TestID: "git-patch.destination-file", Text: tr.GitPatchSaveFile(), Checked: toFile.Get,
			Disabled: d.busy.Get, OnChange: func(bool) { toFile.Set(true) }},
		ui.Input{TestID: "git-patch.file", Label: tr.GitPatchFile(), Value: destination.Get, OnChange: destination.Set,
			Disabled: func() bool { return !toFile.Get() || d.busy.Get() }},
		ui.Radio{TestID: "git-patch.destination-clipboard", Text: tr.GitPatchCopyClipboard(),
			Checked: func() bool { return !toFile.Get() }, Disabled: d.busy.Get, OnChange: func(bool) { toFile.Set(false) }},
	}})
	fields = append(fields, gitPatchEncodingField(cx, "git-patch.export-encoding", encoding,
		func() bool { return !toFile.Get() || d.busy.Get() }))
	if origin.shelf == nil {
		fields = append(fields, ui.Checkbox{TestID: "git-patch.export-reverse", Text: tr.GitPatchReverse(),
			Checked: reverse.Get, OnChange: reverse.Set, Disabled: d.busy.Get})
	}
	disabled := func() bool {
		return d.busy.Get() || local && len(checklist.included()) == 0 || toFile.Get() && strings.TrimSpace(destination.Get()) == ""
	}
	submit := func() {
		if disabled() {
			return
		}
		var path string
		if toFile.Get() {
			path = strings.TrimSpace(destination.Get())
			if !filepath.IsAbs(path) {
				path = filepath.Join(root, path)
			}
		}
		selected := checklist.included()
		files := slices.DeleteFunc(slices.Clone(changes.Get()), func(c workspace.GitChange) bool { return !slices.Contains(selected, c.Path) })
		w.exportGitPatch(d, files, workspace.GitPatchExport{Base: strings.TrimSpace(baseDir.Get()), Source: origin.side, Reverse: reverse.Get()}, path, encoding.Get())
	}
	return core.View{Style: core.Style{Gap: 8, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.Scroll{Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{
			core.View{Style: core.Style{Gap: 8, Padding: core.All(1)}, Children: fields},
		}},
		notice(cx, "git-patch.error", d.message),
		gitDialogButtons(
			ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, Disabled: d.busy.Get, OnPress: func() { w.closeGitPatch(d) }},
			ui.Button{TestID: "git-patch.create", Text: tr.GitPatchCreate(), Variant: ui.ButtonPrimary, Disabled: disabled, OnPress: submit},
		),
	}}
}

func (w *workbench) gitPatchDirectoryField(cx *core.Scope, d *gitPatchDialog, id, label, chooser string, path *core.Signal[string]) core.Node {
	tr := locales.For(cx)
	browse := mergeButton(cx, id+".browse", tr.BrowseDirectory(), icons.OpenFolder, func() {
		cx.PickDirectories(core.PickDirectoriesOptions{Title: chooser, Start: path.Get()}, func(dirs []core.Directory, err error) {
			if err == nil && len(dirs) > 0 && w.currentGitPatch(d) {
				path.Set(dirs[0].Path)
			}
		})
	}, d.busy.Get)
	return core.View{Style: row.Merge(core.Style{Gap: 4}), Children: []core.Node{
		ui.Input{TestID: id, Label: label, Value: path.Get, OnChange: path.Set, Disabled: d.busy.Get, Style: fill}, browse,
	}}
}

func (w *workbench) gitPatchApplyForm(cx *core.Scope, d *gitPatchDialog) core.Node {
	tr, tree := locales.For(cx), d.tree
	roots := core.NewMemoFunc(cx, func() []workspace.GitRoot { return gitEffectiveRoots(tree) }, slices.Equal)
	selectedRoot := core.NewSignal(cx, w.initialGitRoot(tree, core.Untracked(cx, roots.Get)))
	staging := tree.git.useStagingArea()
	useChangelist := func() bool { return !staging && selectedRoot.Get() == "." }
	var initialList string
	cx.Untrack(func() {
		lists := tree.git.changelists.Get()
		initialList = lists.Find(lists.Active).Name
	})
	listName := core.NewSignal(cx, initialList)
	mappings := core.NewSignalFunc(cx, map[string]workspace.GitPatchMapping(nil), maps.Equal)
	encoding := core.NewSignal(cx, "")
	needsEncoding := core.NewSignal(cx, false)
	reload := core.NewSignal(cx, uint64(0))
	type reviewedPatch struct {
		repo     *workspace.Folder
		relative string
		review   workspace.GitPatchReview
	}
	review := core.NewSignal(cx, (*reviewedPatch)(nil))
	loading := core.NewSignal(cx, true)
	ready := core.NewSignal(cx, false)
	selectRoot := func(rel string) {
		if rel == selectedRoot.Get() {
			return
		}
		cx.Batch(func() {
			selectedRoot.Set(rel)
			mappings.Set(nil)
			review.Set(nil)
			ready.Set(false)
			d.message.Set("")
		})
	}
	cx.Effect(func() {
		rel := selectedRoot.Get()
		options := workspace.GitPatchOptions{Strip: 1, Mappings: mappings.Get(), Discover: true}
		charset := encoding.Get()
		reload.Get()
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		d.message.Set("")
		loading.Set(true)
		ready.Set(false)
		go func() {
			repo, err := tree.root.GitRootFolder(rel)
			var patch string
			if err == nil {
				patch, err = workspace.DecodeGitPatch(d.patch, charset)
			}
			var info workspace.GitPatchReview
			if err == nil {
				info, err = repo.GitReviewPatch(ctx, patch, options)
			}
			cx.Post(func() {
				if ctx.Err() != nil || !w.currentGitPatch(d) || selectedRoot.Get() != rel {
					return
				}
				loading.Set(false)
				if err != nil {
					if errors.Is(err, workspace.ErrGitPatchEncoding) {
						needsEncoding.Set(true)
						d.message.Set(tr.GitPatchEncodingError())
					} else {
						d.message.Set(w.gitError(err))
					}
				} else {
					review.Set(&reviewedPatch{repo: repo, relative: rel, review: info})
					ready.Set(true)
				}
			})
		}()
	})
	files := core.NewMemoFunc(cx, func() []string {
		var paths []string
		if info := review.Get(); info != nil {
			for _, file := range info.review.Files() {
				paths = append(paths, file.Source)
			}
		}
		return paths
	}, slices.Equal)
	byPath := core.NewMemoFunc(cx, func() map[string]workspace.GitPatchFile {
		if info := review.Get(); info != nil {
			files := make(map[string]workspace.GitPatchFile)
			for _, file := range info.review.Files() {
				files[file.Source] = file
			}
			return files
		}
		return nil
	}, maps.Equal)
	checklist := newPatchFileList(cx, files.Get)
	checklist.eligible = func(path string) bool { return byPath.Get()[path].Problem == "" }
	checklist.label = func(path string) string { return byPath.Get()[path].Path }
	mappingItems := func(path string) []desktop.MenuItem {
		if info := review.Get(); info != nil {
			return w.gitPatchMappingItems(cx, d, info.repo, byPath.Get()[path], info.review.DirectoryMatches(path), mappings)
		}
		return nil
	}
	checklist.contextMenu = func(path string, event core.ContextMenuEvent) {
		checklist.active.Set(path)
		showPopupMenu(cx, mappingItems(path), event.PagePosition, nil)
	}
	included := core.NewMemoFunc(cx, checklist.included, slices.Equal)
	available := core.NewMemo(cx, func() int {
		n := 0
		for _, file := range byPath.Get() {
			if file.Problem == "" {
				n++
			}
		}
		return n
	})
	merging := core.NewMemo(cx, func() int {
		n := 0
		for _, path := range included.Get() {
			if byPath.Get()[path].NeedsMerge {
				n++
			}
		}
		return n
	})
	showDiff := func(path string) {
		if info := review.Get(); info != nil && ready.Get() {
			w.openGitPatchDiff(cx, d, info.repo, &info.review, path)
		}
	}
	reloadPreview := func() { reload.Update(func(v uint64) uint64 { return v + 1 }) }
	unavailable := func() bool { return loading.Get() || d.busy.Get() || tree.git.busy.Get() || !tree.trusted.Get() }
	canApply := func() bool {
		return !unavailable() && ready.Get() && len(included.Get()) != 0 && (!useChangelist() || strings.TrimSpace(listName.Get()) != "")
	}
	submit := func() {
		loaded, paths := review.Get(), included.Get()
		if !canApply() || loaded == nil {
			return
		}
		changelist := ""
		if useChangelist() {
			changelist = strings.TrimSpace(listName.Get())
		}
		w.applyReviewedGitPatch(d, loaded.repo, &loaded.review, paths, changelist, func() bool { return review.Get() == loaded })
	}
	pathOptions := mergeButton(cx, "git-patch.path-options", tr.GitPatchChangePaths(), icons.Folder, nil,
		func() bool { return unavailable() || checklist.selected() == "" })
	currentRepoPath := func() string {
		rel := selectedRoot.Get()
		for _, root := range roots.Get() {
			if root.Relative == rel {
				return root.Path
			}
		}
		return tree.root.Path
	}
	repositoryField := core.Show{
		When: func() bool { return len(roots.Get()) > 1 },
		Then: func(cx *core.Scope) core.Node {
			return gitPatchField(tr.GitPatchRepository(), ui.Select[string]{
				TestID: "git-patch.repository", Label: tr.GitPatchRepository(), Placeholder: tr.GitSelectRepository(),
				OptionsFunc: func() []ui.Option[string] { return gitRootOptions(tree, roots.Get()) },
				Style:       fill, Disabled: d.busy.Get, Value: selectedRoot.Get, OnChange: selectRoot,
			})
		},
		Else: func(cx *core.Scope) core.Node {
			return gitPatchField(tr.GitPatchRepository(), ui.Input{TestID: "git-patch.repository", Label: tr.GitPatchRepository(), Value: currentRepoPath, Readonly: true, Style: fill})
		},
	}
	targetList := core.Show{When: useChangelist, Then: func(cx *core.Scope) core.Node {
		return gitPatchField(tr.GitPatchChangelist(), gitChangelistNameField(cx, tree, ui.Input{
			TestID: "git-patch.changelist", Label: tr.GitPatchChangelist(), Value: listName.Get, OnChange: listName.Set,
			Invalid: func() bool { return strings.TrimSpace(listName.Get()) == "" }, Disabled: d.busy.Get, NoAutoCorrect: true,
		}, ""))
	}}
	return core.View{Style: core.Style{Gap: 8, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{
		gitPatchField(tr.GitPatchSource(), ui.Input{TestID: "git-patch.source", Label: tr.GitPatchSource(), Value: func() string { return d.source }, Readonly: true, Style: fill}),
		repositoryField,
		targetList,
		core.Show{When: needsEncoding.Get, Then: func(cx *core.Scope) core.Node {
			return gitPatchEncodingField(cx, "git-patch.import-encoding", encoding, d.busy.Get)
		}},
		notice(cx, "git-patch.error", d.message),
		core.View{Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(106), Borders: core.All(1), CornerRadius: 4, Overflow: core.Hidden},
			StyleFunc: func() core.Style {
				return core.Style{Height: core.Pt(d.size.Get().Height), BorderColor: role(cx, "line")()}
			},
			Children: []core.Node{
				core.View{TestID: "git-patch.apply-header", Style: row.Merge(core.Style{Gap: 5, Padding: core.Symmetric(0, 12), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
					StyleFunc: func() core.Style {
						return core.Style{MinHeight: core.Pt(w.metrics().control), BorderColor: role(cx, "line")()}
					},
					Children: []core.Node{
						ui.Checkbox{TestID: "git-patch.include-all", Label: tr.GitPatchIncludeAll(),
							Disabled:      func() bool { return unavailable() || available.Get() == 0 },
							Checked:       func() bool { return available.Get() > 0 && len(included.Get()) == available.Get() },
							Indeterminate: func() bool { return len(included.Get()) > 0 && len(included.Get()) < available.Get() },
							OnChange:      checklist.includeAll},
						core.Text{Role: core.RoleHeader, Content: tr.GitPatchFiles(), Style: core.Style{FontWeight: ui.Semibold}},
						mergeButton(cx, "git-patch.show-diff", tr.ShowGitDiff(), icons.Diff, func() { showDiff(checklist.selected()) }, func() bool { return !ready.Get() || checklist.selected() == "" }),
						popupButton(pathOptions, func() []desktop.MenuItem { return mappingItems(checklist.selected()) }),
						core.Show{When: func() bool { return d.message.Get() != "" }, Then: func(cx *core.Scope) core.Node {
							return mergeButton(cx, "git-patch.reload", tr.Reload(), icons.Refresh, reloadPreview, d.busy.Get)
						}},
						core.View{Style: fill},
						core.Text{TestID: "git-patch.count", ContentFunc: func() string {
							total, count := len(files.Get()), len(included.Get())
							if count != total {
								return tr.GitPatchSelectedFiles(strconv.Itoa(count), strconv.Itoa(total))
							}
							if total == 1 {
								return tr.GitPatchOneFile()
							}
							return tr.GitPatchFileCount(strconv.Itoa(total))
						}, MaxLines: 1, Style: core.Style{FontSize: labelSize, Color: core.ColorTextMuted}},
					}},
				w.gitPatchChecklist(cx, checklist, "git-patch.apply-files", unavailable, showDiff,
					func(path string) core.Node { return gitPatchFileStats(cx, byPath.Get()[path]) }, func() string {
						if loading.Get() {
							return tr.Loading()
						}
						return tr.GitPatchNoFiles()
					}),
				core.Show{When: func() bool { return merging.Get() > 0 }, Then: func(cx *core.Scope) core.Node {
					return core.View{Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 12), Borders: core.Edges{Top: 1}}),
						StyleFunc: func() core.Style {
							return core.Style{BorderColor: role(cx, "warning")(), Background: role(cx, "warning")().Faded(.10)}
						},
						Children: []core.Node{
							icons.View(icons.Warning, 14, nil),
							core.Text{TestID: "git-patch.merge-warning", Role: core.RoleStatus, Style: core.Style{FlexShrink: core.Shrink(1)},
								ContentFunc: func() string {
									if merging.Get() == 1 {
										return tr.GitPatchMergeOne()
									}
									return tr.GitPatchMergeCount(strconv.Itoa(merging.Get()))
								}},
						}}
				}},
			}},
		gitDialogButtons(
			ui.Button{TestID: "git-patch.cancel", Text: tr.Cancel(), Variant: ui.ButtonOutline, AutoFocus: true, Disabled: d.busy.Get,
				OnPress: func() { w.closeGitPatch(d) }},
			ui.Button{TestID: "git-patch.apply", Text: tr.Apply(), Variant: ui.ButtonPrimary,
				Disabled: func() bool { return !canApply() }, OnPress: submit},
		),
	}}
}

func gitPatchField(label string, field core.Node) core.Node {
	return core.View{Style: core.Style{Gap: 3, FlexShrink: core.NoShrink}, Children: []core.Node{
		core.Text{Content: label}, field,
	}}
}

func gitPatchEncodingField(cx *core.Scope, id string, selected *core.Signal[string], disabled func() bool) core.Node {
	label := locales.GitPatchEncoding(cx)
	var options []ui.Option[string]
	for _, name := range workspace.GitPatchEncodings() {
		options = append(options, ui.Option[string]{Value: name, Label: name})
	}
	return gitPatchField(label, ui.Select[string]{TestID: id, Label: label, Placeholder: label, Options: options,
		Value: selected.Get, OnChange: selected.Set, Disabled: disabled})
}

func gitPatchFileStats(cx *core.Scope, file workspace.GitPatchFile) core.Node {
	tr := locales.For(cx)
	var status core.Node = core.View{Style: core.Style{Width: core.Pt(16)}}
	if file.NeedsMerge || file.Problem != "" {
		label := tr.GitPatchDoesNotApply()
		if file.Problem != "" {
			label = tr.GitPatchCannotApply()
		}
		status = core.View{Label: label, Role: core.RoleImage, Style: core.Style{Width: core.Pt(16)},
			Children: []core.Node{icons.View(icons.Warning, 14, nil)}}
	}
	var counts core.Node
	if file.Binary {
		counts = core.Text{Content: tr.HexBinaryFile(), MaxLines: 1, Style: core.Style{Color: core.ColorTextMuted}}
	} else {
		counts = core.Text{Content: "+" + strconv.Itoa(file.Added) + " −" + strconv.Itoa(file.Removed), MaxLines: 1,
			Style: core.Style{FontSize: labelSize, Color: core.ColorTextMuted}}
	}
	return core.View{Style: row.Merge(core.Style{Width: core.Pt(74), FlexShrink: core.NoShrink, Gap: 4}), Children: []core.Node{status, counts}}
}

func (w *workbench) applyReviewedGitPatch(d *gitPatchDialog, repo *workspace.Folder, review *workspace.GitPatchReview, selected []string, changelist string, stillReviewed func() bool) {
	tree := d.tree
	if repo == nil {
		repo = tree.root
	}
	d.message.Set("")
	d.busy.Set(true)
	affected := make(map[string]bool)
	var destinations, added []string
	for _, file := range review.Files() {
		if slices.Contains(selected, file.Source) {
			affected[gitProjectPathForRepo(tree, repo, file.Path)] = true
			destinations = append(destinations, file.Path)
			if file.AddsFile || file.Original != "" {
				added = append(added, file.Path)
			}
			if file.Original != "" {
				affected[gitProjectPathForRepo(tree, repo, file.Original)] = true
				destinations = append(destinations, file.Original)
			}
		}
	}
	tabs := slices.DeleteFunc(w.allTabs(), func(tab *buffer) bool {
		return !affected[tab.path.Get()]
	})
	w.saveBeforeClose(tabs, func(clean bool) {
		if !clean || !w.currentGitPatch(d) || !stillReviewed() || tree.git.busy.Get() || !tree.trusted.Get() {
			d.busy.Set(false)
			return
		}
		var result workspace.GitPatchResult
		var markErr error
		w.gitMutation(tree, func(ctx context.Context) error {
			var err error
			result, err = repo.GitApplyPatch(ctx, *review, selected)
			if err == nil && changelist != "" && len(added) > 0 {
				markErr = repo.GitMarkIntentToAdd(ctx, added)
			}
			return err
		}, func(err error) {
			d.busy.Set(false)
			if !w.currentGitPatch(d) {
				return
			}
			if err != nil {
				d.message.Set(w.gitError(err))
				return
			}
			if changelist != "" && repo == tree.root {
				w.assignGitPatchChangelist(tree, changelist, destinations)
			}
			w.closeGitPatch(d)
			w.syncProject(tree)
			if markErr != nil {
				w.notify(tree, icons.Warning, locales.GitMarkAddedFailed(w.cx), w.gitError(markErr))
			}
			if len(result.Conflicts) != 0 {
				w.showGitConflictsFor(tree, repo, "")
				return
			}
			w.notify(tree, icons.Info, locales.GitPatchApplied(w.cx), "")
		})
	})
}

type patchFileList struct {
	paths       func() []string
	active      *core.Signal[string]
	excluded    *core.Signal[map[string]bool]
	eligible    func(string) bool
	label       func(string) string
	contextMenu func(string, core.ContextMenuEvent)
}

func newPatchFileList(cx *core.Scope, paths func() []string) patchFileList {
	return patchFileList{paths: paths, active: core.NewSignal(cx, ""), excluded: core.NewSignalFunc(cx, map[string]bool(nil), nil), label: filepath.ToSlash}
}

func (list patchFileList) included() []string {
	excluded := list.excluded.Get()
	paths := slices.Clone(list.paths())
	return slices.DeleteFunc(paths, func(path string) bool {
		return excluded[path] || list.eligible != nil && !list.eligible(path)
	})
}

func (list patchFileList) selected() string {
	path, files := list.active.Get(), list.paths()
	if len(files) != 0 && !slices.Contains(files, path) {
		return files[0]
	}
	if len(files) == 0 {
		return ""
	}
	return path
}

func (list patchFileList) includeAll(include bool) {
	excluded := make(map[string]bool)
	if !include {
		for _, path := range list.paths() {
			excluded[path] = true
		}
	}
	list.excluded.Set(excluded)
}

func (list patchFileList) include(path string, include bool) {
	next := maps.Clone(list.excluded.Get())
	if next == nil {
		next = make(map[string]bool)
	}
	next[path] = !include
	list.excluded.Set(next)
	list.active.Set(path)
}

func (w *workbench) gitPatchChecklist(cx *core.Scope, list patchFileList, id string, disabled func() bool, activate func(string), detail func(string) core.Node, empty func() string) core.Node {
	tr := locales.For(cx)
	tree := base.Tree{TestID: id, Label: tr.GitPatchFiles(), Style: fill, EstimatedSize: w.metrics().row,
		Items: func() []base.TreeItem {
			var items []base.TreeItem
			for _, path := range list.paths() {
				items = append(items, base.TreeItem{ID: path, Label: list.label(path)})
			}
			return items
		},
		Selected: func() *string {
			path := list.selected()
			if path == "" {
				return nil
			}
			return &path
		},
		OnSelectedChange: list.active.Set, OnAction: activate,
		Empty: core.Text{ContentFunc: empty, Style: core.Style{Padding: core.All(4), Color: core.ColorTextMuted}},
		RenderItem: func(item base.TreeEntry) core.Node {
			path := item.ID
			directory := filepath.ToSlash(filepath.Dir(item.Label))
			if directory == "." {
				directory = ""
			}
			eligible := func() bool { return list.eligible == nil || list.eligible(path) }
			parts := []core.Node{
				ui.Checkbox{Label: tr.GitShelfInclude(item.Label), Disabled: func() bool { return disabled() || !eligible() },
					Checked: func() bool { return eligible() && !list.excluded.Get()[path] }, OnChange: func(include bool) { list.include(path, include) }},
				w.fileIconView(cx, "", func() string { return item.Label }, 16, nil),
				core.Text{Content: filepath.Base(item.Label), MaxLines: 1, Style: core.Style{FlexShrink: core.Shrink(1)}},
				core.Text{Content: directory, MaxLines: 1, Style: fill.Merge(core.Style{Color: core.ColorTextMuted})},
			}
			if detail != nil {
				parts = append(parts, core.Dynamic(func(cx *core.Scope) core.Node { return detail(path) }))
			}
			view := core.View{Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(0, 4)}), Children: parts}
			if list.contextMenu != nil {
				view.OnContextMenu = func(event core.ContextMenuEvent) { list.contextMenu(path, event) }
			}
			return view
		},
	}
	if activate == nil {
		return tree
	}
	return core.View{Style: fill, OnKeyDown: func(e core.KeyEvent) bool {
		path := list.selected()
		if path == "" {
			return false
		}
		if e.Key == "space" && !e.Modifiers.Platform && !e.Modifiers.Control && !e.Modifiers.Shift && !e.Modifiers.Alt {
			if !disabled() && (list.eligible == nil || list.eligible(path)) {
				list.include(path, list.excluded.Get()[path])
			}
			return true
		}
		apple := core.Untracked(cx, cx.Env().AppleKeys)
		if e.Key == "d" && primaryModifierHeld(apple, e.Modifiers) && !nonPrimaryCommandModifierHeld(apple, e.Modifiers) && !e.Modifiers.Shift && !e.Modifiers.Alt {
			activate(path)
			return true
		}
		return false
	}, Children: []core.Node{tree}}
}
