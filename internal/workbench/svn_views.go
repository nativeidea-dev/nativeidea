package workbench

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/diff"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) svnLocalChangesView(cx *core.Scope, tree *projectTree, s *projectSVN) core.Node {
	tr := locales.For(cx)
	cx.Effect(func() {
		target := s.activePath.Get()
		propOnly := s.propDiffMode.Get()
		s.refresh.Get()
		if !s.available.Get() || target == "" {
			s.diffText.Set("")
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		ctx = tree.root.SVNOperationContext(ctx)
		go func() {
			var out string
			var err error
			if propOnly {
				out, err = tree.root.SVNPropDiff(ctx, target)
			} else {
				out, err = tree.root.SVNDiff(ctx, target, "")
			}
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree {
					return
				}
				if err != nil {
					s.diffText.Set(err.Error())
					return
				}
				s.diffText.Set(out)
			})
		}()
	})

	canWrite := func() bool { return tree.trusted.Get() && !s.busy.Get() }
	doCommit := func() {
		paths := svnCheckedPaths(s)
		msg := strings.TrimSpace(s.commitMessage.Get())
		if len(paths) == 0 || msg == "" {
			return
		}
		w.runSVNWrite(tree, s, func(ctx context.Context) (string, error) {
			return tree.root.SVNCommit(ctx, paths, msg)
		}, func() {
			s.commitMessage.Set("")
		})
	}
	doShelve := func() {
		paths := svnCheckedPaths(s)
		if len(paths) == 0 {
			return
		}
		msg := strings.TrimSpace(s.commitMessage.Get())
		w.runSVNWrite(tree, s, func(ctx context.Context) (string, error) {
			shelf, err := tree.root.SVNShelveChanges(ctx, msg, msg, paths)
			if err != nil {
				return "", err
			}
			w.cx.Post(func() {
				w.storeSetting(s.shelves.Update(func(list []workspace.SVNShelf) []workspace.SVNShelf {
					return append([]workspace.SVNShelf{shelf}, list...)
				}))
			})
			return tr.SvnShelvedFiles(strconv.Itoa(len(shelf.Files))), nil
		}, nil)
	}
	doRevert := func() {
		paths := svnCheckedPaths(s)
		if len(paths) == 0 {
			return
		}
		w.runSVNWrite(tree, s, func(ctx context.Context) (string, error) {
			return tree.root.SVNRevert(ctx, paths)
		}, nil)
	}

	leftPane := core.View{Style: fill, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Padding: core.All(6), Gap: 6, Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink, Wrap: core.Wrap}),
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
			Children: []core.Node{
				iconButton(cx, "svn.refresh", tr.RefreshGit, icons.Refresh, 22, func() {
					s.refresh.Update(func(n uint64) uint64 { return n + 1 })
				}),
				ui.Button{TestID: "svn.update-btn", TextFunc: tr.SvnUpdate, Variant: ui.ButtonOutline,
					Disabled: func() bool { return !canWrite() }, OnPress: func() { s.updateOpen.Set(true) }},
				ui.Button{TestID: "svn.shelve-btn", TextFunc: tr.SvnShelve, Variant: ui.ButtonOutline,
					Disabled: func() bool { return !canWrite() || len(svnCheckedPaths(s)) == 0 }, OnPress: doShelve},
				ui.Button{TestID: "svn.revert-btn", TextFunc: tr.SvnRevert, Variant: ui.ButtonGhost,
					Disabled: func() bool { return !canWrite() || len(svnCheckedPaths(s)) == 0 }, OnPress: doRevert},
			}},
		core.Scroll{Style: fill.Merge(core.Style{Padding: core.All(6)}), Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				changes := s.changes.Get()
				if len(changes) == 0 {
					return core.Text{Content: tr.GitStagingNoDiff(), StyleFunc: ui.Colored(role(cx, "textMuted"))}
				}
				selMap := s.selectedPaths.Get()
				active := s.activePath.Get()
				rows := make([]core.Node, 0, len(changes))
				for _, ch := range changes {
					c := ch
					checked := selMap[c.Path]
					isSelected := c.Path == active
					rows = append(rows, core.View{
						TestID: "svn.change." + c.Path,
						Style:  row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(2, 6), CornerRadius: 4}),
						StyleFunc: func() core.Style {
							if isSelected {
								return core.Style{Background: role(cx, "selection")()}
							}
							return core.Style{}
						},
						Children: []core.Node{
							welcomeCheckbox(cx, "svn.check."+c.Path, func() string { return "" }, func() bool { return checked }, func(on bool) {
								next := maps.Clone(s.selectedPaths.Get())
								if next == nil {
									next = map[string]bool{}
								}
								next[c.Path] = on
								s.selectedPaths.Set(next)
							}),
							base.Button{
								Label: c.Path, Style: row.Merge(fill).Merge(core.Style{Gap: 6}),
								OnPress: func(core.PressEvent) { s.activePath.Set(c.Path) },
								Children: []core.Node{
									core.Text{Content: c.Path, MaxLines: 1, Style: fill},
									core.Text{Content: c.ItemStatus, Style: core.Style{FontSize: labelSize, FontFamily: codeFont}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
								},
							},
						},
					})
				}
				return core.View{TestID: "svn.changes-list", Style: core.Style{Gap: 2}, Children: rows}
			}),
		}},
		core.View{Style: core.Style{Padding: core.All(8), Gap: 6, Borders: core.Edges{Top: 1}, FlexShrink: core.NoShrink},
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
			Children: []core.Node{
				ui.Input{TestID: "svn.commit-message", LabelFunc: tr.SvnCommitMessagePlaceholder,
					PlaceholderFunc: tr.SvnCommitMessagePlaceholder, Value: s.commitMessage.Get, OnChange: s.commitMessage.Set},
				core.View{Style: row.Merge(core.Style{JustifyContent: core.JustifyEnd}), Children: []core.Node{
					ui.Button{TestID: "svn.commit-btn", TextFunc: tr.SvnCommit, Variant: ui.ButtonPrimary,
						Disabled: func() bool {
							return !canWrite() || strings.TrimSpace(s.commitMessage.Get()) == "" || len(svnCheckedPaths(s)) == 0
						},
						OnPress: doCommit},
				}},
			}},
	}}

	rightPane := core.View{Style: fill, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Padding: core.Symmetric(4, 8), Gap: 8, Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
			Children: []core.Node{
				core.Text{ContentFunc: func() string {
					if p := s.activePath.Get(); p != "" {
						return p
					}
					return tr.SvnDiff()
				}, MaxLines: 1, Style: fill.Merge(core.Style{FontSize: labelSize, FontWeight: ui.Semibold})},
				settingsCheckbox(cx, "svn.prop-diff-toggle", tr.SvnPropertiesDiff, s.propDiffMode.Get, s.propDiffMode.Set),
			}},
		func() core.Node {
			isUnifiedDiff := core.NewMemo(cx, func() bool { return strings.Contains(s.diffText.Get(), "\n@@ ") })
			return core.Dynamic(func(cx *core.Scope) core.Node {
				if !isUnifiedDiff.Get() {
					return core.Scroll{TestID: "svn.diff-view", Style: fill.Merge(core.Style{Padding: core.All(8)}), Children: []core.Node{
						core.Text{ContentFunc: s.diffText.Get, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}},
					}}
				}
				return diff.View{TestID: "svn.diff-view", Patch: s.diffText.Get, UnifiedFunc: func() bool { return true }, Selectable: true, SoftWrap: true,
					StylesFunc: w.gitDiffStyles(cx), FontFamily: codeFont, FontSize: labelSize, Style: fill}
			})
		}(),
	}}

	return base.ResizablePanelGroup{Axis: base.Horizontal, Style: fill, HandleLabel: tr.ResizeGitDiff(),
		HandleStyleFunc: ui.Filled(role(cx, "line")),
		Panels: []base.ResizablePanel{
			{MinSize: 240, Size: func() core.Points { return 320 }, Children: []core.Node{leftPane}},
			{MinSize: 260, Children: []core.Node{rightPane}},
		}}
}

func (w *workbench) svnLogView(cx *core.Scope, tree *projectTree, s *projectSVN) core.Node {
	tr := locales.For(cx)
	targetInput := core.NewSignal(cx, "")
	cx.Effect(func() {
		target := targetInput.Get()
		s.refresh.Get()
		if !s.available.Get() {
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		ctx = tree.root.SVNOperationContext(ctx)
		go func() {
			entries, err := tree.root.SVNLog(ctx, target, 50)
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree {
					return
				}
				if err != nil {
					s.errorMessage.Set(err.Error())
					return
				}
				s.logEntries.Set(entries)
				if len(entries) > 0 && s.selectedLogRev.Get() == "" {
					s.selectedLogRev.Set(entries[0].Revision)
				}
			})
		}()
	})
	cx.Effect(func() {
		rev := s.selectedLogRev.Get()
		if rev == "" || !s.available.Get() {
			s.logDiffText.Set("")
			return
		}
		n, err := strconv.Atoi(rev)
		if err != nil || n <= 1 {
			s.logDiffText.Set("")
			return
		}
		target := targetInput.Get()
		revRange := strconv.Itoa(n-1) + ":" + rev
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		ctx = tree.root.SVNOperationContext(ctx)
		go func() {
			out, dErr := tree.root.SVNDiff(ctx, target, revRange)
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree {
					return
				}
				if dErr == nil {
					s.logDiffText.Set(out)
				}
			})
		}()
	})

	return base.ResizablePanelGroup{Axis: base.Horizontal, Style: fill, HandleLabel: tr.ResizeGitLog(),
		HandleStyleFunc: ui.Filled(role(cx, "line")),
		Panels: []base.ResizablePanel{
			{MinSize: 220, Size: func() core.Points { return 300 }, Children: []core.Node{
				core.View{Style: fill, Children: []core.Node{
					core.View{Style: row.Merge(core.Style{Padding: core.All(6), Gap: 6}), Children: []core.Node{
						ui.Input{TestID: "svn.log-target", LabelFunc: tr.SvnBlameTargetPlaceholder,
							PlaceholderFunc: tr.SvnBlameTargetPlaceholder, Value: targetInput.Get, OnChange: targetInput.Set, Style: fill},
					}},
					base.Tree{
						TestID: "svn.log-list", Label: tr.SvnLog(), Style: fill, EstimatedSize: 42,
						Items: func() []base.TreeItem {
							var items []base.TreeItem
							for _, e := range s.logEntries.Get() {
								items = append(items, base.TreeItem{ID: e.Revision, Label: "r" + e.Revision + " " + e.Message})
							}
							return items
						},
						Selected: func() *string {
							if r := s.selectedLogRev.Get(); r != "" {
								return &r
							}
							return nil
						},
						OnSelectedChange: s.selectedLogRev.Set,
						RenderItem: func(item base.TreeEntry) core.Node {
							var entry workspace.SVNLogEntry
							for _, e := range s.logEntries.Get() {
								if e.Revision == item.ID {
									entry = e
									break
								}
							}
							return core.View{Style: core.Style{Padding: core.Symmetric(4, 8), Gap: 2}, Children: []core.Node{
								core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
									core.Text{Content: "r" + entry.Revision, Style: core.Style{FontFamily: codeFont, FontSize: labelSize, FontWeight: ui.Semibold}},
									core.Text{Content: entry.Message, MaxLines: 1, Style: fill},
								}},
								core.Text{Content: entry.Author + " · " + entry.Date, MaxLines: 1, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
							}}
						},
					},
				}},
			}},
			{MinSize: 260, Children: []core.Node{
				core.Scroll{TestID: "svn.log-detail", Style: fill.Merge(core.Style{Padding: core.All(8)}), Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						rev := s.selectedLogRev.Get()
						var entry *workspace.SVNLogEntry
						for _, e := range s.logEntries.Get() {
							if e.Revision == rev {
								cp := e
								entry = &cp
								break
							}
						}
						if entry == nil {
							return core.Text{Content: tr.NoGitCommits(), StyleFunc: ui.Colored(role(cx, "textMuted"))}
						}
						pathNodes := make([]core.Node, 0, len(entry.Paths))
						for _, p := range entry.Paths {
							pathNodes = append(pathNodes, core.Text{Content: p.Action + "  " + p.Path, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}})
						}
						return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{
							core.Text{Content: "r" + entry.Revision + " · " + entry.Author + " · " + entry.Date, Style: core.Style{FontWeight: ui.Semibold}},
							core.Text{Content: entry.Message},
							core.View{Style: core.Style{Gap: 2}, Children: pathNodes},
							core.Text{ContentFunc: s.logDiffText.Get, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}},
						}}
					}),
				}},
			}},
		}}
}

func (w *workbench) svnBlameView(cx *core.Scope, tree *projectTree, s *projectSVN) core.Node {
	tr := locales.For(cx)
	if s.blameTarget.Get() == "" {
		if active := w.active.Get(); active != nil && active.disk != nil {
			s.blameTarget.Set(active.path.Get())
		}
	}
	runBlame := func() {
		target := strings.TrimSpace(s.blameTarget.Get())
		if target == "" {
			return
		}
		ctx := tree.root.SVNOperationContext(cx.Context())
		go func() {
			lines, err := tree.root.SVNBlame(ctx, target)
			cx.Post(func() {
				if err != nil {
					s.errorMessage.Set(err.Error())
					return
				}
				s.errorMessage.Set("")
				s.blameLines.Set(lines)
			})
		}()
	}
	return core.View{Style: fill, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Padding: core.All(6), Gap: 6, Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
			Children: []core.Node{
				ui.Input{TestID: "svn.blame-target", LabelFunc: tr.SvnBlameTargetPlaceholder,
					PlaceholderFunc: tr.SvnBlameTargetPlaceholder, Value: s.blameTarget.Get, OnChange: s.blameTarget.Set, Style: fill},
				ui.Button{TestID: "svn.blame-run", TextFunc: tr.SvnRunBlame, Variant: ui.ButtonPrimary, OnPress: runBlame},
			}},
		core.Scroll{TestID: "svn.blame-lines", Style: fill.Merge(core.Style{Padding: core.All(8)}), Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				lines := s.blameLines.Get()
				if len(lines) == 0 {
					return core.Text{Content: tr.GitBlameNoData(), StyleFunc: ui.Colored(role(cx, "textMuted"))}
				}
				rows := make([]core.Node, 0, len(lines))
				for _, l := range lines {
					rows = append(rows, core.View{Style: row.Merge(core.Style{Gap: 10}), Children: []core.Node{
						core.Text{Content: strconv.Itoa(l.Line), Style: core.Style{Width: core.Pt(36), FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						core.Text{Content: "r" + l.Revision, Style: core.Style{Width: core.Pt(54), FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "accent"))},
						core.Text{Content: l.Author, MaxLines: 1, Style: core.Style{Width: core.Pt(96), FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						core.Text{Content: l.Content, MaxLines: 1, Style: fill.Merge(core.Style{FontFamily: codeFont, FontSize: labelSize})},
					}})
				}
				return core.View{Style: core.Style{Gap: 1}, Children: rows}
			}),
		}},
	}}
}

func (w *workbench) svnShelfView(cx *core.Scope, tree *projectTree, s *projectSVN) core.Node {
	tr := locales.For(cx)
	canWrite := func() bool { return tree.trusted.Get() && !s.busy.Get() }
	return base.ResizablePanelGroup{Axis: base.Horizontal, Style: fill, HandleLabel: tr.ResizeGitDiff(),
		HandleStyleFunc: ui.Filled(role(cx, "line")),
		Panels: []base.ResizablePanel{
			{MinSize: 200, Size: func() core.Points { return 260 }, Children: []core.Node{
				core.Scroll{TestID: "svn.shelf-list", Style: fill.Merge(core.Style{Padding: core.All(6)}), Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						list := s.shelves.Get()
						if len(list) == 0 {
							return core.Text{Content: tr.GitStagingNoDiff(), StyleFunc: ui.Colored(role(cx, "textMuted"))}
						}
						sel := s.selectedShelf.Get()
						nodes := make([]core.Node, 0, len(list))
						for _, item := range list {
							sh := item
							nodes = append(nodes, base.Button{
								TestID: "svn.shelf." + sh.ID, Label: sh.Name,
								Style: core.Style{Padding: core.All(6), CornerRadius: 4},
								StyleFunc: func() core.Style {
									if sh.ID == sel {
										return core.Style{Background: role(cx, "selection")()}
									}
									return hoverStyle(cx)
								},
								OnPress: func(core.PressEvent) { s.selectedShelf.Set(sh.ID) },
								Children: []core.Node{
									core.Text{Content: sh.Name, MaxLines: 1, Style: core.Style{FontWeight: ui.Semibold}},
									core.Text{Content: strings.Join(sh.Files, ", "), MaxLines: 1, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
								},
							})
						}
						return core.View{Style: core.Style{Gap: 4}, Children: nodes}
					}),
				}},
			}},
			{MinSize: 260, Children: []core.Node{
				core.Dynamic(func(cx *core.Scope) core.Node {
					sel := s.selectedShelf.Get()
					var active *workspace.SVNShelf
					for _, sh := range s.shelves.Get() {
						if sh.ID == sel {
							cp := sh
							active = &cp
							break
						}
					}
					if active == nil {
						return gitPanelEmpty(cx, tr.GitStagingNoDiff)
					}
					return core.View{Style: fill, Children: []core.Node{
						core.View{Style: row.Merge(core.Style{Padding: core.All(6), Gap: 6, Borders: core.Edges{Bottom: 1}}),
							StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
							Children: []core.Node{
								core.Text{Content: active.Name, Style: fill.Merge(core.Style{FontWeight: ui.Semibold})},
								ui.Button{TestID: "svn.shelf.unshelve", TextFunc: tr.SvnUnshelve, Variant: ui.ButtonPrimary,
									Disabled: func() bool { return !canWrite() },
									OnPress: func() {
										patch := active.Patch
										id := active.ID
										w.runSVNWrite(tree, s, func(ctx context.Context) (string, error) {
											return tree.root.SVNUnshelvePatch(ctx, patch)
										}, func() {
											w.storeSetting(s.shelves.Update(func(list []workspace.SVNShelf) []workspace.SVNShelf {
												return slices.DeleteFunc(slices.Clone(list), func(x workspace.SVNShelf) bool { return x.ID == id })
											}))
											s.selectedShelf.Set("")
										})
									}},
								ui.Button{TestID: "svn.shelf.delete", TextFunc: tr.SettingsGitHubRemoveAccount, Variant: ui.ButtonGhost,
									OnPress: func() {
										id := active.ID
										w.storeSetting(s.shelves.Update(func(list []workspace.SVNShelf) []workspace.SVNShelf {
											return slices.DeleteFunc(slices.Clone(list), func(x workspace.SVNShelf) bool { return x.ID == id })
										}))
										s.selectedShelf.Set("")
									}},
							}},
						core.Scroll{Style: fill.Merge(core.Style{Padding: core.All(8)}), Children: []core.Node{
							core.Text{Content: active.Patch, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}},
						}},
					}}
				}),
			}},
		}}
}

func (w *workbench) svnRepoBrowserView(cx *core.Scope, tree *projectTree, s *projectSVN) core.Node {
	tr := locales.For(cx)
	browse := func(targetURL string) {
		ctx := tree.root.SVNOperationContext(cx.Context())
		go func() {
			entries, err := tree.root.SVNList(ctx, targetURL)
			cx.Post(func() {
				if err != nil {
					s.errorMessage.Set(err.Error())
					return
				}
				s.errorMessage.Set("")
				s.repoEntries.Set(entries)
			})
		}()
	}
	return core.View{Style: fill, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Padding: core.All(6), Gap: 6, Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
			Children: []core.Node{
				ui.Input{TestID: "svn.repo-url", LabelFunc: tr.SvnRepoURLPlaceholder,
					PlaceholderFunc: tr.SvnRepoURLPlaceholder, Value: s.repoURL.Get, OnChange: s.repoURL.Set, Style: fill},
				ui.Button{TestID: "svn.repo-browse", TextFunc: tr.SvnBrowse, Variant: ui.ButtonPrimary,
					OnPress: func() { browse(s.repoURL.Get()) }},
				ui.Button{TestID: "svn.repo-export", TextFunc: tr.SvnExport, Variant: ui.ButtonOutline,
					Disabled: func() bool { return !tree.trusted.Get() || s.busy.Get() },
					OnPress:  func() { s.exportOpen.Set(true) }},
			}},
		core.Scroll{TestID: "svn.repo-entries", Style: fill.Merge(core.Style{Padding: core.All(8)}), Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				entries := s.repoEntries.Get()
				if len(entries) == 0 {
					return core.Text{Content: tr.SvnRepoBrowser(), StyleFunc: ui.Colored(role(cx, "textMuted"))}
				}
				rows := make([]core.Node, 0, len(entries))
				for _, e := range entries {
					entry := e
					ic := icons.FileText
					if entry.Kind == "dir" {
						ic = icons.Folder
					}
					rows = append(rows, base.Button{
						Label:     entry.Name,
						Style:     row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(3, 6), CornerRadius: 4}),
						StyleFunc: func() core.Style { return hoverStyle(cx) },
						OnPress: func(core.PressEvent) {
							if entry.Kind == "dir" {
								next := strings.TrimRight(s.repoURL.Get(), "/") + "/" + entry.Name
								s.repoURL.Set(next)
								browse(next)
							}
						},
						Children: []core.Node{
							icons.View(ic, 14, role(cx, "textMuted")),
							core.Text{Content: entry.Name, MaxLines: 1, Style: fill},
							core.Text{Content: "r" + entry.Revision, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
							core.Text{Content: entry.Author, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						},
					})
				}
				return core.View{Style: core.Style{Gap: 2}, Children: rows}
			}),
		}},
	}}
}

func (w *workbench) svnMergePropsView(cx *core.Scope, tree *projectTree, s *projectSVN) core.Node {
	tr := locales.For(cx)
	canWrite := func() bool { return tree.trusted.Get() && !s.busy.Get() }

	fetchEligible := func() {
		src := strings.TrimSpace(s.mergeSourceURL.Get())
		if src == "" {
			return
		}
		ctx := tree.root.SVNOperationContext(cx.Context())
		go func() {
			revs, err := tree.root.SVNMergeEligibleRevisions(ctx, src)
			cx.Post(func() {
				if err != nil {
					s.errorMessage.Set(err.Error())
					return
				}
				s.errorMessage.Set("")
				s.eligibleRevs.Set(revs)
				if len(revs) > 0 && strings.TrimSpace(s.mergeRevsInput.Get()) == "" {
					s.mergeRevsInput.Set(strings.Join(revs, ", "))
				}
			})
		}()
	}

	runMerge := func() {
		src := strings.TrimSpace(s.mergeSourceURL.Get())
		if src == "" {
			return
		}
		var revs []string
		for r := range strings.SplitSeq(s.mergeRevsInput.Get(), ",") {
			if t := strings.TrimSpace(r); t != "" {
				revs = append(revs, t)
			}
		}
		opts := workspace.SVNMergeOptions{
			SourceURL: src,
			Revisions: revs,
			Reverse:   s.mergeReverse.Get(),
			DryRun:    s.mergeDryRun.Get(),
		}
		w.runSVNWrite(tree, s, func(ctx context.Context) (string, error) {
			return tree.root.SVNMerge(ctx, opts)
		}, nil)
	}

	loadProps := func() {
		target := strings.TrimSpace(s.ignoreTarget.Get())
		ctx := tree.root.SVNOperationContext(cx.Context())
		go func() {
			props, err := tree.root.SVNPropList(ctx, target)
			pdiff, _ := tree.root.SVNPropDiff(ctx, target)
			cx.Post(func() {
				if err != nil {
					s.errorMessage.Set(err.Error())
					return
				}
				s.errorMessage.Set("")
				s.propsMap.Set(props)
				s.ignorePatterns.Set(props["svn:ignore"])
				s.propDiffOutput.Set(pdiff)
			})
		}()
	}

	saveIgnore := func() {
		target := strings.TrimSpace(s.ignoreTarget.Get())
		patterns := strings.Split(strings.ReplaceAll(s.ignorePatterns.Get(), "\r\n", "\n"), "\n")
		w.runSVNWrite(tree, s, func(ctx context.Context) (string, error) {
			if err := tree.root.SVNSetIgnore(ctx, target, patterns); err != nil {
				return "", err
			}
			return "Updated svn:ignore.", nil
		}, loadProps)
	}

	return core.Scroll{Style: fill.Merge(core.Style{Padding: core.All(12)}), Children: []core.Node{
		core.View{Style: core.Style{Gap: 14}, Children: []core.Node{
			// Merge / Reverse Merge
			core.View{Style: core.Style{Gap: 8, Padding: core.All(10), CornerRadius: 6, BorderWidth: 1},
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
				Children: []core.Node{
					core.Text{ContentFunc: tr.SvnMergeSection, Style: core.Style{FontWeight: ui.Semibold}},
					core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
						ui.Input{TestID: "svn.merge-source", LabelFunc: tr.SvnMergeSourceURL,
							PlaceholderFunc: tr.SvnMergeSourceURL, Value: s.mergeSourceURL.Get, OnChange: s.mergeSourceURL.Set, Style: fill},
						ui.Button{TestID: "svn.merge-eligible", TextFunc: tr.SvnMergeFetchEligible, Variant: ui.ButtonOutline, OnPress: fetchEligible},
					}},
					core.Dynamic(func(cx *core.Scope) core.Node {
						revs := s.eligibleRevs.Get()
						if len(revs) == 0 {
							return nil
						}
						chips := make([]core.Node, 0, len(revs))
						for _, rev := range revs {
							r := rev
							chips = append(chips, ui.Button{
								TestID: "svn.merge-rev." + r, Text: "r" + r, Variant: ui.ButtonGhost,
								OnPress: func() {
									cur := strings.TrimSpace(s.mergeRevsInput.Get())
									if cur == "" {
										s.mergeRevsInput.Set(r)
									} else if !strings.Contains(cur, r) {
										s.mergeRevsInput.Set(cur + ", " + r)
									}
								},
							})
						}
						return core.View{Style: row.Merge(core.Style{Gap: 4, Wrap: core.Wrap}), Children: chips}
					}),
					ui.Input{TestID: "svn.merge-revs", LabelFunc: tr.SvnMergeRevisions,
						PlaceholderFunc: tr.SvnMergeRevisions, Value: s.mergeRevsInput.Get, OnChange: s.mergeRevsInput.Set},
					core.View{Style: row.Merge(core.Style{Gap: 12}), Children: []core.Node{
						settingsCheckbox(cx, "svn.merge-reverse", tr.SvnMergeReverse, s.mergeReverse.Get, s.mergeReverse.Set),
						settingsCheckbox(cx, "svn.merge-dryrun", tr.SvnMergeDryRun, s.mergeDryRun.Get, s.mergeDryRun.Set),
						core.View{Style: fill},
						ui.Button{TestID: "svn.merge-run", TextFunc: tr.SvnMergeRun, Variant: ui.ButtonPrimary,
							Disabled: func() bool { return !canWrite() || strings.TrimSpace(s.mergeSourceURL.Get()) == "" },
							OnPress:  runMerge},
					}},
				}},
			// svn:ignore & Properties
			core.View{Style: core.Style{Gap: 8, Padding: core.All(10), CornerRadius: 6, BorderWidth: 1},
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
				Children: []core.Node{
					core.Text{ContentFunc: tr.SvnIgnoreSection, Style: core.Style{FontWeight: ui.Semibold}},
					core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
						ui.Input{TestID: "svn.ignore-target", LabelFunc: tr.SvnIgnoreTarget,
							Value: s.ignoreTarget.Get, OnChange: s.ignoreTarget.Set, Style: fill},
						ui.Button{TestID: "svn.ignore-load", TextFunc: tr.SvnIgnoreLoad, Variant: ui.ButtonOutline, OnPress: loadProps},
						ui.Button{TestID: "svn.ignore-save", TextFunc: tr.SvnIgnoreSave, Variant: ui.ButtonPrimary,
							Disabled: func() bool { return !canWrite() }, OnPress: saveIgnore},
					}},
					ui.Input{TestID: "svn.ignore-patterns", LabelFunc: tr.SvnIgnorePatterns,
						PlaceholderFunc: tr.SvnIgnorePatterns, Value: s.ignorePatterns.Get, OnChange: s.ignorePatterns.Set},
					core.Show{When: func() bool { return strings.TrimSpace(s.propDiffOutput.Get()) != "" }, Then: func(cx *core.Scope) core.Node {
						return core.Text{TestID: "svn.props-diff", ContentFunc: s.propDiffOutput.Get,
							Style: core.Style{FontFamily: codeFont, FontSize: labelSize}}
					}},
				}},
		}},
	}}
}

func (w *workbench) svnUpdateDialog(cx *core.Scope, tree *projectTree, s *projectSVN) core.Node {
	tr := locales.For(cx)
	return core.Show{When: s.updateOpen.Get, Then: func(cx *core.Scope) core.Node {
		rev := core.NewSignal(cx, "HEAD")
		depth := core.NewSignal(cx, "infinity")
		closeDlg := func() { s.updateOpen.Set(false) }
		dialog := centeredDialog(cx, 440)
		dialog.TestID = "svn.update-dialog"
		dialog.LabelFunc = tr.SvnUpdateTitle
		dialog.DefaultOpen = true
		dialog.OnCancel = closeDlg
		dialog.Children = []core.Node{
			centeredDialogTitle(cx, tr.SvnUpdateTitle, closeDlg, s.busy.Get),
			core.View{Style: core.Style{Padding: core.All(14), Gap: 8}, Children: []core.Node{
				ui.Input{TestID: "svn.update-revision", LabelFunc: tr.SvnRevision,
					PlaceholderFunc: tr.SvnRevisionPlaceholder, Value: rev.Get, OnChange: rev.Set, NoAutoCorrect: true},
				ui.Select[string]{TestID: "svn.update-depth", Label: tr.SvnDepth(),
					Options: []ui.Option[string]{
						{Value: "infinity", Label: tr.SvnDepthInfinity()},
						{Value: "immediates", Label: tr.SvnDepthImmediates()},
						{Value: "files", Label: tr.SvnDepthFiles()},
						{Value: "empty", Label: tr.SvnDepthEmpty()},
					},
					Value: depth.Get, OnChange: depth.Set},
				gitDialogButtons(
					ui.Button{TestID: "svn.update-cancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline, OnPress: closeDlg},
					ui.Button{TestID: "svn.update-submit", TextFunc: tr.SvnUpdate, Variant: ui.ButtonPrimary,
						Disabled: func() bool { return s.busy.Get() || !tree.trusted.Get() },
						OnPress: func() {
							opts := workspace.SVNUpdateOptions{Revision: rev.Get(), Depth: depth.Get()}
							closeDlg()
							w.runSVNWrite(tree, s, func(ctx context.Context) (string, error) {
								return tree.root.SVNUpdate(ctx, opts)
							}, nil)
						}},
				),
			}},
		}
		return dialog
	}}
}

func (w *workbench) svnExportDialog(cx *core.Scope, tree *projectTree, s *projectSVN) core.Node {
	tr := locales.For(cx)
	return core.Show{When: s.exportOpen.Get, Then: func(cx *core.Scope) core.Node {
		src := core.NewSignal(cx, s.repoURL.Get())
		dest := core.NewSignal(cx, "")
		rev := core.NewSignal(cx, "HEAD")
		closeDlg := func() { s.exportOpen.Set(false) }
		dialog := centeredDialog(cx, 460)
		dialog.TestID = "svn.export-dialog"
		dialog.LabelFunc = tr.SvnExportTitle
		dialog.DefaultOpen = true
		dialog.OnCancel = closeDlg
		dialog.Children = []core.Node{
			centeredDialogTitle(cx, tr.SvnExportTitle, closeDlg, s.busy.Get),
			core.View{Style: core.Style{Padding: core.All(14), Gap: 8}, Children: []core.Node{
				ui.Input{TestID: "svn.export-source", LabelFunc: tr.SvnRepoURLPlaceholder, Value: src.Get, OnChange: src.Set, NoAutoCorrect: true},
				ui.Input{TestID: "svn.export-dest", LabelFunc: tr.SvnExportDestination, Value: dest.Get, OnChange: dest.Set, NoAutoCorrect: true},
				ui.Input{TestID: "svn.export-rev", LabelFunc: tr.SvnRevision, Value: rev.Get, OnChange: rev.Set, NoAutoCorrect: true},
				gitDialogButtons(
					ui.Button{TestID: "svn.export-cancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline, OnPress: closeDlg},
					ui.Button{TestID: "svn.export-submit", TextFunc: tr.SvnExport, Variant: ui.ButtonPrimary,
						Disabled: func() bool {
							return s.busy.Get() || !tree.trusted.Get() || strings.TrimSpace(src.Get()) == "" || strings.TrimSpace(dest.Get()) == ""
						},
						OnPress: func() {
							sVal, dVal, rVal := src.Get(), dest.Get(), rev.Get()
							closeDlg()
							w.runSVNWrite(tree, s, func(ctx context.Context) (string, error) {
								return tree.root.SVNExport(ctx, sVal, dVal, rVal, true)
							}, nil)
						}},
				),
			}},
		}
		return dialog
	}}
}
