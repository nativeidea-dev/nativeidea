package workbench

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/dragdrop"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const gitChangelistGroupPrefix = "changelist:"

type gitChangelistDrag struct {
	tree      *projectTree
	paths     []string
	ids       []string
	primaryID string
}

type gitChangelistDrop struct {
	itemID     string
	listID     string
	targetPath string
	after      bool
}

func (w *workbench) gitChangesTree(cx *core.Scope, tree *projectTree, forCommit bool, controls *gitLocalChangesControls) core.Node {
	g, tr := tree.git, locales.For(cx)
	const stagedGroup = "staged:"
	const changedGroup = "changed:"
	const untrackedGroup = "untracked:"
	const conflictsGroup = "conflicts:"
	type gitRows struct {
		items   []base.TreeItem
		rows    map[string]trackedGitSelection
		groups  map[string][]workspace.GitChange
		rowList map[string]string
	}
	listsEnabled := func() bool {
		if forCommit {
			return !w.commitUsesIndex(g)
		}
		return !g.useStagingArea()
	}
	model := core.NewMemo(cx, func() *gitRows {
		data := &gitRows{
			rows:    make(map[string]trackedGitSelection),
			groups:  make(map[string][]workspace.GitChange),
			rowList: make(map[string]string),
		}
		lists, useLists := g.changelists.Get(), listsEnabled()
		separateUntracked, groupByStage, groupByDir := true, false, false
		if controls != nil {
			options := g.localChanges.Get()
			separateUntracked, groupByStage = !options.IncludeUnversioned, options.GroupByStaging
			groupByDir = options.GroupByDirectory
		}
		if g.useStagingArea() {
			groupByStage = true
		}
		type listEntry struct {
			change workspace.GitChange
			index  bool
		}
		byListChanges := make(map[string][]workspace.GitChange)
		byListEntries := make(map[string]map[string]listEntry)
		var staged, changed, untracked, conflicts []base.TreeItem
		if info := g.status.Get(); info != nil {
			w.fileTypes.Get()
			for _, change := range info.Changes {
				if change.Untracked() && tree.root.IgnoredName(filepath.Base(change.Path)) {
					continue
				}
				appendRow := func(items []base.TreeItem, prefix string, index bool) []base.TreeItem {
					key := prefix + change.Path
					data.rows[key] = trackedGitSelection{change: change, index: index}
					return append(items, base.TreeItem{ID: key, Label: filepath.ToSlash(change.Path)})
				}
				appendListChange := func(listID string, index bool) {
					byListChanges[listID] = append(byListChanges[listID], change)
					if byListEntries[listID] == nil {
						byListEntries[listID] = make(map[string]listEntry)
					}
					byListEntries[listID][change.Path] = listEntry{change: change, index: index}
				}
				list := lists.ForFile(change.Path)
				if change.Conflicted() {
					conflicts = appendRow(conflicts, conflictsGroup, false)
					continue
				}
				if useLists && !groupByStage {
					switch {
					case gitCanceledAddition(change):
					case change.Untracked() && separateUntracked:
						untracked = appendRow(untracked, untrackedGroup, false)
					default:
						appendListChange(list, change.Staged() && !change.Modified())
					}
					continue
				}
				if change.Staged() {
					staged = appendRow(staged, stagedGroup, true)
				}
				if change.Modified() || change.Untracked() {
					switch {
					case useLists && !change.Untracked():
						appendListChange(list, false)
					case change.Untracked() && separateUntracked:
						untracked = appendRow(untracked, untrackedGroup, false)
					default:
						changed = appendRow(changed, changedGroup, false)
					}
				}
			}
		}
		group := func(id, label string, children []base.TreeItem) {
			if len(children) != 0 {
				for _, child := range children {
					data.groups[id] = append(data.groups[id], data.rows[child.ID].change)
				}
				if groupByDir {
					children = organizeGitChangeFolders(id, children)
				}
				data.items = append(data.items, base.TreeItem{ID: id, Label: label, Children: children})
			}
		}
		group(conflictsGroup, tr.GitMergeConflicts(), conflicts)
		group(stagedGroup, tr.StagedChanges(), staged)
		group(changedGroup, tr.UnstagedChanges(), changed)
		if useLists {
			for _, list := range lists.Lists {
				ordered := lists.OrderedChanges(list.ID, byListChanges[list.ID])
				files := make([]base.TreeItem, 0, len(ordered))
				for _, change := range ordered {
					entry := byListEntries[list.ID][change.Path]
					key := changedGroup + change.Path
					data.rows[key] = trackedGitSelection{change: change, index: entry.index}
					data.rowList[key] = list.ID
					files = append(files, base.TreeItem{ID: key, Label: filepath.ToSlash(change.Path)})
				}
				label := list.Name
				if list.ID == workspace.DefaultGitChangelist && label == workspace.DefaultGitChangelistName {
					label = tr.GitChanges()
				}
				if len(files) > 0 {
					group(gitChangelistGroupPrefix+list.ID, label, files)
				} else if len(lists.Lists) > 1 {
					data.items = append(data.items, base.TreeItem{ID: gitChangelistGroupPrefix + list.ID, Label: label})
				}
			}
		}
		group(untrackedGroup, tr.UnversionedFiles(), untracked)
		return data
	})
	id := "git-changes"
	ref := &g.ref
	if forCommit {
		id = "commit-changes"
		if controls != nil {
			ref = &g.commitRef
		} else {
			ref = nil
		}
	}
	startExpanded := []string{stagedGroup, changedGroup, conflictsGroup}
	if forCommit {
		startExpanded = append(startExpanded, untrackedGroup)
	}
	expanded := core.NewSignalFunc(cx, startExpanded, slices.Equal)
	drop := core.NewSignal(cx, gitChangelistDrop{})
	seenLists := make(map[string]bool)
	cx.Effect(func() {
		lists := g.changelists.Get()
		var newGroups []string
		for _, list := range lists.Lists {
			if !seenLists[list.ID] {
				newGroups = append(newGroups, gitChangelistGroupPrefix+list.ID)
				seenLists[list.ID] = true
			}
		}
		if len(newGroups) != 0 {
			expanded.Update(func(keys []string) []string { return append(slices.Clone(keys), newGroups...) })
		}
	})
	setSelection := func(primary string, all []string) trackedGitSelection {
		w.storeSetting(g.selectedRow.Set(primary))
		w.storeSetting(g.selectedRows.Set(all))
		selection := model.Get().rows[primary]
		g.selected.Set(selection)
		return selection
	}
	selectRow := func(id string) trackedGitSelection {
		var all []string
		if id != "" {
			all = []string{id}
		}
		return setSelection(id, all)
	}
	toggleSelectRow := func(id string) {
		current := slices.Clone(g.selectedRows.Get())
		if len(current) == 0 {
			if prev := g.selectedRow.Get(); prev != "" {
				current = []string{prev}
			}
		}
		if at := slices.Index(current, id); at >= 0 {
			current = slices.Delete(current, at, at+1)
			primary := ""
			if len(current) > 0 {
				primary = current[len(current)-1]
			}
			setSelection(primary, current)
			return
		}
		current = append(current, id)
		setSelection(id, current)
	}
	canDragChangelists := func() bool {
		return listsEnabled() && !g.busy.Get() && tree.trusted.Get() && w.project.Get() == tree
	}
	dragPayload := func(itemID string, change workspace.GitChange) gitChangelistDrag {
		if change.Path == "" || change.Untracked() || change.Conflicted() {
			return gitChangelistDrag{}
		}
		selected := g.selectedRows.Get()
		if slices.Contains(selected, itemID) && len(selected) > 1 {
			data := model.Get()
			selectedSet := make(map[string]bool, len(selected))
			for _, sid := range selected {
				selectedSet[sid] = true
			}
			var paths, ids []string
			lists := g.changelists.Get()
			for _, list := range lists.Lists {
				for _, ch := range data.groups[gitChangelistGroupPrefix+list.ID] {
					rowID := changedGroup + ch.Path
					if selectedSet[rowID] && !ch.Untracked() && !ch.Conflicted() {
						paths = append(paths, ch.Path)
						ids = append(ids, rowID)
					}
				}
			}
			if len(paths) > 0 {
				return gitChangelistDrag{tree: tree, paths: paths, ids: ids, primaryID: itemID}
			}
		}
		return gitChangelistDrag{tree: tree, paths: []string{change.Path}, ids: []string{itemID}, primaryID: itemID}
	}
	dropTargetForRow := func(itemID string, data *gitRows) (listID, targetPath string, ok bool) {
		if rest, isList := strings.CutPrefix(itemID, gitChangelistGroupPrefix); isList {
			listID, _, _ = strings.Cut(rest, "\x00")
			if listID != "" {
				return listID, "", true
			}
		}
		if listID = data.rowList[itemID]; listID != "" {
			ch := data.rows[itemID].change
			if ch.Path != "" && !ch.Untracked() && !ch.Conflicted() {
				return listID, ch.Path, true
			}
		}
		return "", "", false
	}
	computeDropAfter := func(drag gitChangelistDrag, listID, targetPath string, localY core.Points) bool {
		rowHeight := core.Points(w.metrics().row)
		if rowHeight <= 0 {
			rowHeight = 24
		}
		if localY < rowHeight*0.4 {
			return false
		}
		if localY > rowHeight*0.6 {
			return true
		}
		if len(drag.paths) > 0 {
			groupChanges := model.Get().groups[gitChangelistGroupPrefix+listID]
			srcIdx := slices.IndexFunc(groupChanges, func(c workspace.GitChange) bool { return c.Path == drag.paths[0] })
			dstIdx := slices.IndexFunc(groupChanges, func(c workspace.GitChange) bool { return c.Path == targetPath })
			if srcIdx >= 0 && dstIdx >= 0 {
				return srcIdx < dstIdx
			}
		}
		return localY >= rowHeight/2
	}
	acceptDrop := func(data any, listID, targetPath string) bool {
		if !canDragChangelists() {
			return false
		}
		drag, ok := data.(gitChangelistDrag)
		if !ok || drag.tree != tree || len(drag.paths) == 0 {
			return false
		}
		if targetPath != "" {
			return !slices.Contains(drag.paths, targetPath)
		}
		lists := g.changelists.Get()
		return slices.ContainsFunc(drag.paths, func(p string) bool { return lists.ForFile(p) != listID })
	}
	applyChangelistDrop := func(drag gitChangelistDrag, listID, targetPath string, after bool) {
		if !canDragChangelists() || drag.tree != tree || len(drag.paths) == 0 {
			return
		}
		status := g.status.Get()
		if status == nil {
			return
		}
		validByPath := make(map[string]workspace.GitChange, len(status.Changes))
		for _, ch := range status.Changes {
			if !ch.Untracked() && !ch.Conflicted() && !gitCanceledAddition(ch) {
				validByPath[ch.Path] = ch
			}
		}
		var validPaths, validIDs []string
		for _, p := range drag.paths {
			if _, ok := validByPath[p]; ok {
				validPaths = append(validPaths, p)
				validIDs = append(validIDs, changedGroup+p)
			}
		}
		if len(validPaths) == 0 {
			return
		}
		next := g.changelists.Get().MoveAt(validPaths, listID, targetPath, after)
		w.storeSetting(g.changelists.Set(next))
		groupID := gitChangelistGroupPrefix + listID
		if !slices.Contains(expanded.Get(), groupID) {
			expanded.Update(func(keys []string) []string { return append(slices.Clone(keys), groupID) })
		}
		primary := drag.primaryID
		if !slices.Contains(validIDs, primary) {
			primary = validIDs[0]
		}
		setSelection(primary, validIDs)
	}
	var suppressNextSelect bool
	if controls != nil {
		controls.expandAll = func() {
			var ids []string
			var collect func([]base.TreeItem)
			collect = func(items []base.TreeItem) {
				for _, item := range items {
					if len(item.Children) > 0 {
						ids = append(ids, item.ID)
						collect(item.Children)
					}
				}
			}
			collect(model.Get().items)
			expanded.Set(ids)
		}
		controls.collapseAll = func() { expanded.Set(nil) }
		controls.reveal = func(path string) {
			data := model.Get()
			var find func([]base.TreeItem, []string) (string, []string)
			find = func(items []base.TreeItem, parents []string) (string, []string) {
				for _, item := range items {
					if len(item.Children) > 0 {
						if id, keys := find(item.Children, append(parents, item.ID)); id != "" {
							return id, keys
						}
					} else if data.rows[item.ID].change.Path == path {
						return item.ID, parents
					}
				}
				return "", nil
			}
			if id, parents := find(data.items, nil); id != "" {
				selectRow(id)
				keys := slices.Clone(expanded.Get())
				for _, parent := range parents {
					if !slices.Contains(keys, parent) {
						keys = append(keys, parent)
					}
				}
				expanded.Set(keys)
				cx.Post(func() {
					if ref != nil {
						ref.RevealItem(id)
						ref.Focus()
					}
				})
			}
		}
	}
	treeHeight := core.NewSignal(cx, core.Points(0))
	emptyState := core.View{
		Style: center.Merge(core.Style{Width: core.Pct(100), Padding: core.All(16)}),
		StyleFunc: func() core.Style {
			if h := treeHeight.Get(); h > 0 {
				return core.Style{MinHeight: core.Pt(max(48, h-8))}
			}
			return core.Style{MinHeight: core.Pt(120)}
		},
		Children: []core.Node{
			core.Text{
				Content:   tr.GitNoLocalChanges(),
				Style:     core.Style{FontSize: bodySize, TextAlign: core.TextAlignCenter},
				StyleFunc: ui.Colored(role(cx, "subtle")),
			},
		},
	}
	return core.View{
		Style:    fill,
		OnLayout: func(b core.Bounds) { treeHeight.Set(b.Size.Height) },
		Children: []core.Node{
			base.Tree{TestID: id, Label: tr.GitChanges(), Ref: ref, Style: fill, EstimatedSize: w.metrics().row,
				Items: func() []base.TreeItem { return model.Get().items }, Expanded: expanded.Get, OnExpandedChange: expanded.Set,
				Selected: func() *string { selected := g.selectedRow.Get(); return &selected },
				OnSelectedChange: func(id string) {
					if suppressNextSelect {
						suppressNextSelect = false
						return
					}
					selectRow(id)
				}, OnAction: func(id string) {
					selection := selectRow(id)
					if selection.change.Conflicted() {
						w.showGitConflicts(tree, "")
					} else if selection.change.Path != "" {
						if w.nonModalCommit(tree) || controls != nil && g.localChanges.Get().DoubleClickDiff {
							w.openGitChangeDiff(tree, selection)
						} else if selection.change.Index != 'D' && selection.change.Worktree != 'D' {
							w.openFile(tree.root, selection.change.Path, false)
						}
					}
				},
				ListStyle: core.Style{Padding: core.Symmetric(2, 6)},
				Empty:     emptyState,
				ItemStyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Height: core.Pt(w.metrics().row), CornerRadius: 4, Hover: &core.Style{Background: p.SurfaceHover}, AriaSelected: &core.Style{Background: p.Selection}}
				},
				Row: func(cx *core.Scope, info base.TreeRow) core.Node {
					type rowShape struct {
						id, label  string
						depth      int
						folder     bool
						path       string
						listID     string
						isList     bool
						draggable  bool
						droppable  bool
						targetList string
						targetPath string
					}
					shape := core.NewMemo(cx, func() rowShape {
						item := info.Entry()
						if item.ID == "" {
							return rowShape{}
						}
						data := model.Get()
						list, isList := strings.CutPrefix(item.ID, gitChangelistGroupPrefix)
						if strings.ContainsRune(list, '\x00') {
							isList = false
						}
						selection := data.rows[item.ID]
						canDrag := canDragChangelists()
						targetList, targetPath, ok := dropTargetForRow(item.ID, data)
						return rowShape{
							id:         item.ID,
							label:      item.Label,
							depth:      item.Depth,
							folder:     item.Folder,
							path:       selection.change.Path,
							listID:     list,
							isList:     isList,
							draggable:  canDrag && data.rowList[item.ID] != "" && selection.change.Path != "" && !selection.change.Untracked() && !selection.change.Conflicted(),
							droppable:  canDrag && ok,
							targetList: targetList,
							targetPath: targetPath,
						}
					})
					return core.Dynamic(func(cx *core.Scope) core.Node {
						s := shape.Get()
						if s.id == "" {
							return nil
						}
						var icon core.Node = core.View{Style: core.Style{Width: core.Pt(16)}}
						if s.folder {
							icon = core.Dynamic(func(cx *core.Scope) core.Node {
								chevron := icons.ChevronRight
								if info.Expanded() {
									chevron = icons.ChevronDown
								}
								return iconButton(cx, "", tr.ToggleFolder, chevron, 16, info.Toggle)
							})
						} else if s.path != "" {
							icon = w.fileIconView(cx, "", func() string { return s.path }, 15, role(cx, "secondary"))
						}
						var check core.Node
						if forCommit {
							check = core.Dynamic(func(cx *core.Scope) core.Node {
								if !listsEnabled() {
									return nil
								}
								data := model.Get()
								changes := data.groups[s.id]
								if sel := data.rows[s.id]; sel.change.Path != "" {
									changes = []workspace.GitChange{sel.change}
								}
								if len(changes) > 0 && !changes[0].Conflicted() {
									return gitCommitCheckbox(cx, g, base.TreeEntry{ID: s.id, Label: s.label}, changes)
								}
								return core.View{Style: core.Style{Width: core.Pt(16)}}
							})
						}
						indent := 6 + core.Points(s.depth)*14
						gap := core.Points(5)
						if !forCommit && controls != nil {
							if s.path != "" {
								indent += 24
							} else {
								indent, gap = 4+16*core.Points(s.depth), 4
							}
						}
						leadA, leadB := icon, check
						if !s.folder && check != nil {
							leadA, leadB = check, icon
						}
						rowView := core.View{
							Style: row.Merge(core.Style{Gap: gap, Width: core.Pct(100), Height: core.Pct(100), Padding: core.Edges{Left: indent}}),
							StyleFunc: func() core.Style {
								p := cx.Palette()
								var style core.Style
								if slices.Contains(g.selectedRows.Get(), s.id) && g.selectedRow.Get() != s.id {
									style.Background = p.Selection
									style.CornerRadius = 4
								}
								if d := drop.Get(); d.itemID == s.id {
									if d.targetPath == "" {
										style.Background = p.Accent.Faded(.16)
										style.Borders = core.All(1)
										style.BorderColor = p.Accent
										style.CornerRadius = 4
									} else if !d.after {
										style.Borders = core.Edges{Top: 2}
										style.BorderColor = p.Accent
									} else {
										style.Borders = core.Edges{Bottom: 2}
										style.BorderColor = p.Accent
									}
								}
								return style
							},
							OnMouseDown: func(event core.MouseButtonEvent) {
								if event.Button == core.MouseButtonLeft && (event.Modifiers.Platform || event.Modifiers.Control) && model.Get().rowList[s.id] != "" {
									suppressNextSelect = true
									toggleSelectRow(s.id)
								} else {
									suppressNextSelect = false
								}
							},
							OnContextMenu: func(event core.ContextMenuEvent) {
								if s.isList {
									showPopupMenu(cx, w.gitChangelistItems(tr, tree, s.listID, model.Get().groups[s.id]), event.PagePosition, nil)
									return
								}
								selection := model.Get().rows[s.id]
								if selection.change.Path == "" {
									return
								}
								selected := selectRow(s.id)
								if selected.change.Conflicted() {
									showPopupMenu(cx, []desktop.MenuItem{w.menuAction(tr, gitResolveConflictsID)}, event.PagePosition, nil)
									return
								}
								source := gitPatchOrigin{path: selected.change.Path, side: workspace.GitPatchUnstagedChanges}
								if selected.index {
									source.side = workspace.GitPatchStagedChanges
								}
								writeDisabled := w.gitWriteReason(tr) != ""
								rollbackPaths := []string{selected.change.Path}
								if rows := g.selectedRows.Get(); len(rows) > 1 {
									var multi []string
									for _, rowID := range rows {
										if p := gitRollbackRowPath(rowID); p != "" && !slices.Contains(multi, p) {
											multi = append(multi, p)
										}
									}
									if len(multi) > 0 {
										rollbackPaths = multi
									}
								}
								items := []desktop.MenuItem{
									w.menuAction(tr, gitShowDiffID),
									w.menuAction(tr, gitThreeSideDiffID),
									{Label: tr.GitJumpToSource(), OnSelect: func() { w.openFile(tree.root, selected.change.Path, false) }},
									{Label: tr.MenuShowHistory(), Disabled: selected.change.Untracked(), OnSelect: func() { w.showGitFileHistory(tree, selected.change.Path) }},
									{Separator: true},
									{Label: tr.GitRollbackAction(), Shortcut: w.primaryShortcut(w.actions.byID(gitRollbackID)), Disabled: writeDisabled,
										OnSelect: func() { w.openGitRollbackDialog(tree, rollbackPaths) }},
									w.menuAction(tr, gitShelveID),
									w.menuAction(tr, gitShelveSilentlyID),
									{Separator: true},
									{Label: tr.GitCreatePatch(), OnSelect: func() { w.openGitPatch(tree, source) }},
									{Label: tr.GitCopyPatch(), OnSelect: func() { w.copyGitPatch(tree, source) }},
								}
								if selected.change.Untracked() {
									items = append(items,
										desktop.MenuItem{Separator: true},
										desktop.MenuItem{Label: tr.GitAddAction(), Shortcut: w.primaryShortcut(w.actions.byID(gitAddToVcsID)), Disabled: writeDisabled,
											OnSelect: func() { w.addPathsToGit(tree, []string{selected.change.Path}) }},
										desktop.MenuItem{Label: tr.GitAddToGitignore(), Disabled: writeDisabled, Items: []desktop.MenuItem{
											{Label: tr.GitIgnoreShared(), Disabled: writeDisabled, OnSelect: func() { w.addPathsToGitIgnore(tree, []string{selected.change.Path}, false) }},
											{Label: tr.GitIgnoreLocal(), Disabled: writeDisabled, OnSelect: func() { w.addPathsToGitIgnore(tree, []string{selected.change.Path}, true) }},
										}},
									)
								}
								if listsEnabled() {
									items = append(items, desktop.MenuItem{Separator: true}, w.menuAction(tr, gitMoveChangelistID), w.menuAction(tr, gitNewChangelistID))
									if !selected.change.Untracked() {
										items = append([]desktop.MenuItem{{Label: tr.GitCommitFile(), OnSelect: func() {
											w.includeChangelist(tree, []workspace.GitChange{selected.change})
										}}}, items...)
									}
								} else {
									items = append([]desktop.MenuItem{w.menuAction(tr, gitStageID), w.menuAction(tr, gitUnstageID), {Separator: true}}, items...)
								}
								if controls != nil && listsEnabled() {
									items = append(items, desktop.MenuItem{Separator: true}, w.menuAction(tr, gitStageID), w.menuAction(tr, gitUnstageID))
								}
								items = append(items, w.deploymentContextMenuItems(tr, tree, selected.change.Path)...)
								showPopupMenu(cx, items, event.PagePosition, nil)
							}, Children: []core.Node{
								leadA, leadB, core.Dynamic(func(cx *core.Scope) core.Node {
									data := model.Get()
									return gitChangesRowLabel(cx, s.label, data.rows[s.id].change, len(data.groups[s.id]), true, func() bool {
										return controls != nil && g.localChanges.Get().GroupByDirectory
									}, func() core.Style {
										style := w.textStyle(bodySize)
										if s.isList && s.listID != g.changelists.Get().Active {
											style.Color = role(cx, "textMuted")()
										}
										return style
									})
								}),
							}}
						var node core.Node = rowView
						if s.draggable {
							node = dragdrop.Source{
								View: rowView,
								Data: func() any { return dragPayload(s.id, model.Get().rows[s.id].change) },
								Preview: func(raw any) core.Node {
									drag, _ := raw.(gitChangelistDrag)
									label := filepath.Base(s.path)
									if len(drag.paths) > 1 {
										label = tr.GitLocalFileCount(strconv.Itoa(len(drag.paths)))
									}
									return core.View{
										TestID: "git-changelist.drag-preview",
										Style:  row.Merge(core.Style{Gap: 5, Padding: core.Symmetric(4, 8), BorderWidth: 1, CornerRadius: 6}),
										StyleFunc: func() core.Style {
											return core.Style{
												Background:  role(cx, "raised")(),
												BorderColor: role(cx, "popupBorder")(),
												Color:       role(cx, "text")(),
												Shadows:     dialogShadows(cx.Palette()),
											}
										},
										Children: []core.Node{
											w.fileIconView(cx, "", func() string { return s.path }, 14, role(cx, "secondary")),
											core.Text{Content: label, MaxLines: 1, Style: core.Style{FontSize: bodySize}},
										},
									}
								},
								OnStart: func(raw any) {
									if drag, ok := raw.(gitChangelistDrag); ok && len(drag.ids) > 0 {
										setSelection(drag.primaryID, drag.ids)
									}
								},
								OnEnd: func(dragdrop.Result) {
									drop.Set(gitChangelistDrop{})
								},
							}
						}
						if s.droppable {
							updateHover := func(e dragdrop.Event) {
								drag, ok := e.Data.(gitChangelistDrag)
								if !ok {
									return
								}
								after := false
								if s.targetPath != "" {
									after = computeDropAfter(drag, s.targetList, s.targetPath, e.Position.Y)
								}
								drop.Set(gitChangelistDrop{itemID: s.id, listID: s.targetList, targetPath: s.targetPath, after: after})
							}
							node = dragdrop.Target{
								View: core.View{
									Style:    core.Style{Width: core.Pct(100), Height: core.Pct(100)},
									Children: []core.Node{node},
								},
								Accept:  func(raw any) bool { return acceptDrop(raw, s.targetList, s.targetPath) },
								OnEnter: updateHover,
								OnMove:  updateHover,
								OnLeave: func(dragdrop.Event) {
									if drop.Get().itemID == s.id {
										drop.Set(gitChangelistDrop{})
									}
								},
								OnDrop: func(e dragdrop.Event) {
									drop.Set(gitChangelistDrop{})
									drag, ok := e.Data.(gitChangelistDrag)
									if !ok {
										return
									}
									after := false
									if s.targetPath != "" {
										after = computeDropAfter(drag, s.targetList, s.targetPath, e.Position.Y)
									}
									applyChangelistDrop(drag, s.targetList, s.targetPath, after)
								},
							}
						}
						return node
					})
				},
			},
		},
	}
}

func gitChangesRowLabel(cx *core.Scope, label string, change workspace.GitChange, count int, local bool, byDirectory func() bool, style func() core.Style) core.Node {
	tr := locales.For(cx)
	suffix, color := "", ""
	if change.Path != "" {
		if local {
			label = filepath.Base(change.Path)
			if parent := filepath.Dir(change.Path); parent != "." && !byDirectory() {
				suffix = filepath.ToSlash(parent)
			}
		}
		color = gitLocalFileColor(change)
	} else if count == 1 {
		suffix = tr.GitLocalOneFile()
	} else if count > 1 {
		suffix = tr.GitLocalFileCount(strconv.Itoa(count))
	}
	return core.View{Style: row.Merge(fill).Merge(core.Style{Gap: 4}), Children: []core.Node{
		core.Text{Content: label, MaxLines: 1, Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, StyleFunc: func() core.Style {
			s := style()
			if color != "" {
				s.Color = role(cx, color)()
			}
			return s
		}},
		core.Text{Content: suffix, MaxLines: 1, Style: core.Style{FlexShrink: core.Shrink(2), MinWidth: core.Pt(0)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
	}}
}

func organizeGitChangeFolders(group string, files []base.TreeItem) []base.TreeItem {
	var items []base.TreeItem
	arrange := func(children *[]base.TreeItem, id, label string) *[]base.TreeItem {
		for i := range *children {
			if (*children)[i].ID == id {
				return &(*children)[i].Children
			}
		}
		*children = append(*children, base.TreeItem{ID: id, Label: label})
		return &(*children)[len(*children)-1].Children
	}
	for _, file := range files {
		children := &items
		directory := filepath.Dir(file.Label)
		if directory != "." {
			id := group + "\x00"
			for component := range strings.SplitSeq(filepath.ToSlash(directory), "/") {
				id += "/" + component
				children = arrange(children, id, component)
			}
		}
		*children = append(*children, file)
	}
	return items
}

func gitLocalFileColor(change workspace.GitChange) string {
	switch {
	case change.Conflicted():
		return "vcsConflict"
	case change.Untracked():
		return "vcsUntracked"
	case change.Index == 'D' || change.Worktree == 'D':
		return "vcsDeleted"
	case change.Index == 'A':
		return "vcsAdded"
	default:
		return "vcsModified"
	}
}

func gitCommitCheckbox(cx *core.Scope, g *projectGit, item base.TreeEntry, changes []workspace.GitChange) core.Node {
	type counts struct{ whole, partial int }
	selection := core.NewMemo(cx, func() counts {
		var selected counts
		for _, change := range changes {
			switch g.commitInclusion(change) {
			case gitCommitWorkingTree:
				selected.whole++
			case gitCommitIndex:
				selected.partial++
			}
		}
		return selected
	})
	return ui.Checkbox{Label: locales.GitIncludeInCommit(cx, item.Label), Disabled: g.busy.Get,
		Checked: func() bool { return selection.Get().whole == len(changes) },
		Indeterminate: func() bool {
			selected := selection.Get()
			return selected.partial > 0 || selected.whole > 0 && selected.whole < len(changes)
		}, OnChange: func(included bool) {
			if len(changes) == 1 {
				included = g.commitInclusion(changes[0]) == gitCommitExcluded
			}
			g.setCommitIncludes(changes, included)
		}}
}
