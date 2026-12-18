package workbench

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) gitBranchPopup(cx *core.Scope, d *gitBranchDialog, refs func() []workspace.GitRef, loaded func() bool, dismiss func()) core.Node {
	optionsOpen := core.NewSignal(cx, false)
	cx.Effect(func() {
		if !d.composing.Get() {
			cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() {
				if optionsOpen.Get() {
					optionsOpen.Set(false)
				} else {
					core.TriggerBack(cx)
				}
			})
		}
	})
	popup := core.Overlay{TestID: "git-branches", Role: core.RoleDialog, LabelFunc: locales.For(cx).GitBranchesTitle,
		Anchor: d.anchor, Placement: core.PlaceBottom, Align: core.AlignStart, Offset: 4, Margin: 6, HoldToRoom: true,
		OnCancel: dismiss,
		OnPressOutside: func(core.Point) {
			if !d.tree.git.busy.Get() && !d.composing.Get() {
				d.invoker = nil
				dismiss()
			}
		},
		StyleFunc: func() core.Style {
			width := min(380, max(0, cx.Env().Window().Width-12))
			surface := welcomeMenuSurface(cx)
			surface.Width, surface.MinWidth = core.Pt(width), core.Pt(0)
			return surface
		},
		Children: []core.Node{w.gitBranchList(cx, d, refs, loaded, optionsOpen),
			notice(cx, "git-branch-error", d.tree.git.errorMessage)},
	}
	if d.anchor == nil {
		popup.AnchorBounds = func() core.Bounds {
			return core.Bounds{Origin: core.Point{X: max(6, (cx.Env().Window().Width-380)/2), Y: w.metrics().header}}
		}
	}
	return popup
}

func (w *workbench) gitBranchList(cx *core.Scope, d *gitBranchDialog, refs func() []workspace.GitRef, loaded func() bool, optionsOpen *core.Signal[bool]) core.Node {
	tr := locales.For(cx)
	query := core.NewSignal(cx, "")
	field := new(core.Ref)
	searchFocused := core.NewSignal(cx, false)
	rowRefs := make(map[string]*core.Ref)
	type branchMenuTarget struct {
		id  string
		ref workspace.GitRef
	}
	menuTarget := core.NewSignal(cx, branchMenuTarget{})
	busy := d.tree.git.busy.Get
	root := d.tree.root.Path
	groups := []string{"recent", "local", "remote", "tags"}
	needle := func() string { return strings.ToLower(strings.TrimSpace(query.Get())) }
	matches := core.NewMemoFunc(cx, func() []workspace.GitRef {
		text := needle()
		opts := w.branchPopupOptions.Get()
		var results []workspace.GitRef
		for _, ref := range refs() {
			if (ref.Kind != workspace.GitTag || opts.ShowTags) && strings.Contains(strings.ToLower(ref.Name), text) {
				results = append(results, ref)
			}
		}
		return results
	}, slices.Equal)
	item := func(id string) workspace.GitRef {
		fullName := strings.TrimPrefix(id, "recent:")
		for _, ref := range matches.Get() {
			if ref.FullName == fullName {
				return ref
			}
		}
		return workspace.GitRef{}
	}
	showMenu := func(id string, ref workspace.GitRef) {
		if ref.FullName != "" && !d.composing.Get() && !busy() {
			menuTarget.Set(branchMenuTarget{id: id, ref: ref})
		}
	}
	submit := func() {
		if matched := matches.Get(); len(matched) > 0 {
			showMenu(matched[0].FullName, matched[0])
		}
	}
	cx.Effect(func() {
		if searchFocused.Get() && !d.composing.Get() {
			cx.OnKeyWith("enter", core.KeyOptions{When: core.KeyAlways}, submit)
		}
	})
	entries := core.NewMemoFunc(cx, func() []base.TreeItem {
		items := []base.TreeItem{
			{ID: groups[0], Label: tr.RecentGitBranches()},
			{ID: groups[1], Label: tr.LocalGitBranches()},
			{ID: groups[2], Label: tr.RemoteGitBranches()},
			{ID: groups[3], Label: tr.GitTags()},
		}
		opts := w.branchPopupOptions.Get()
		grouped := needle() == "" && opts.GroupByPrefix
		matched := matches.Get()
		if needle() == "" && opts.ShowRecent {
			byName := make(map[string]workspace.GitRef)
			for _, ref := range matched {
				if ref.Kind == workspace.GitLocalBranch && !ref.Current {
					byName[ref.Name] = ref
				}
			}
			added := 0
			for _, name := range w.recentBranches.Get()[root] {
				ref, ok := byName[name]
				if !ok {
					continue
				}
				row := base.TreeItem{ID: "recent:" + ref.FullName, Label: ref.Name}
				if grouped {
					addGitBranchRow(&items[0], row)
				} else {
					items[0].Children = append(items[0].Children, row)
				}
				added++
				if added >= maxVisibleRecentBranches {
					break
				}
			}
		}
		for _, ref := range matched {
			group := &items[int(ref.Kind)+1]
			row := base.TreeItem{ID: ref.FullName, Label: ref.Name}
			switch {
			case ref.Current:
				group.Children = append([]base.TreeItem{row}, group.Children...)
			case grouped && ref.Kind != workspace.GitTag:
				addGitBranchRow(group, row)
			default:
				group.Children = append(group.Children, row)
			}
		}
		return slices.DeleteFunc(items, func(item base.TreeItem) bool { return len(item.Children) == 0 })
	}, nil)
	expanded := func() []string {
		if needle() != "" {
			return groups
		}
		if saved, ok := w.branchExpansion.Get()[root]; ok {
			return saved
		}
		if list := entries.Get(); len(list) > 0 && list[0].ID == groups[0] {
			return groups[:1]
		}
		return groups[1:2]
	}
	hasEntries := func() bool { return len(entries.Get()) > 0 }
	actionsNode, hasActions := w.gitBranchPopupActions(cx, d, needle, hasEntries)
	fetch := iconButton(cx, "git-branches.fetch", tr.GitFetch, icons.GitFetch, 24, func() { w.fetchGitRemotes(d.tree, nil, nil) })
	fetch.Disabled = func() bool { return busy() || !d.tree.trusted.Get() }
	options := w.gitBranchOptions(cx, refs)
	options.Open = optionsOpen.Get
	options.OnOpenChange = func(open bool, _ base.Reason) {
		optionsOpen.Set(open)
		if !open {
			cx.Post(func() { field.Focus() })
		}
	}
	return core.View{Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Padding: core.Edges{Bottom: 5}}, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Gap: 2, Padding: core.Edges{Top: 6, Left: 12, Right: 5, Bottom: 6},
			Borders: core.Edges{Bottom: 1}}), StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "popupBorder")()}
		}, Children: []core.Node{
			icons.View(icons.Search, 14, role(cx, "textMuted")),
			core.Input{Ref: field, TestID: "git-branches.search", Role: core.RoleSearchField, LabelFunc: tr.GitBranchesSearch, PlaceholderFunc: tr.GitBranchesSearch,
				Value: query.Get, OnChange: func(value string) { menuTarget.Set(branchMenuTarget{}); query.Set(value) },
				AutoFocus: true, NoAutoCorrect: true, SubmitBehavior: core.SubmitBehaviorSubmit,
				OnFocus: func() { searchFocused.Set(true) }, OnBlur: func() { searchFocused.Set(false) },
				Style: fill.Merge(core.Style{Height: core.Pt(26), Padding: core.Edges{Left: 6}}),
				StyleFunc: func() core.Style {
					return w.interfaceStyle(bodySize).Merge(core.Style{Color: cx.Palette().Text, PlaceholderColor: role(cx, "faint")(),
						CaretColor: cx.Palette().Accent, SelectionColor: cx.Palette().Selection})
				},
				OnCompositionChange: func(e core.Composition) { d.composing.Set(e.Composing) },
				OnSubmit:            func(string) { submit() }},
			fetch, options,
		}},
		actionsNode,
		core.Show{When: hasEntries, Then: func(cx *core.Scope) core.Node {
			return base.Tree{TestID: "git-branches.tree", Label: tr.Branches(), Items: entries.Get, Expanded: expanded, Disabled: busy,
				EstimatedSize: w.metrics().row, Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Margin: core.Symmetric(0, 6)},
				StyleFunc: func() core.Style {
					height := visibleGitBranchRows(entries.Get(), expanded()) * int(w.metrics().row)
					return core.Style{Height: core.Pt(core.Points(max(height, int(w.metrics().row))))}
				},
				OnExpandedChange: func(ids []string) {
					if needle() == "" {
						w.storeSetting(w.branchExpansion.Update(func(previous map[string][]string) map[string][]string {
							next := maps.Clone(previous)
							next[root] = slices.Clone(ids)
							return next
						}))
					}
				},
				OnAction: func(id string) { showMenu(id, item(id)) },
				ItemStyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Height: core.Pt(w.metrics().row), CornerRadius: 4,
						Hover: &core.Style{Background: p.SurfaceHover}, AriaSelected: &core.Style{Background: p.Selection}}
				},
				Row: func(cx *core.Scope, info base.TreeRow) core.Node {
					return core.Dynamic(func(cx *core.Scope) core.Node {
						entry := info.Entry()
						ref := item(entry.ID)
						icon := icons.Branch
						switch {
						case entry.Folder:
							icon = icons.ChevronRight
							if info.Expanded() {
								icon = icons.ChevronDown
							}
						case ref.Kind == workspace.GitTag:
							icon = icons.Tag
						case ref.Current:
							icon = icons.CurrentBranch
						}
						children := []core.Node{icons.View(icon, 14, role(cx, "textMuted")),
							core.Text{Content: entry.Label, MaxLines: 1, Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
								StyleFunc: ui.Colored(role(cx, "strong"))}}
						if ref.Current {
							children = append(children, core.Text{ContentFunc: tr.GitBranchesCurrent, Style: core.Style{FontSize: tinySize, CornerRadius: 4, Padding: core.Symmetric(1, 5)},
								StyleFunc: func() core.Style {
									return core.Style{Color: cx.Palette().Accent, Background: cx.Palette().Accent.Faded(.16)}
								}})
						}
						if ref.FullName != "" {
							children = append(children, core.View{Style: fill}, icons.View(icons.ChevronRight, 10, role(cx, "textMuted")))
						}
						content := core.View{Style: row.Merge(core.Style{Gap: 6, Padding: core.Edges{Left: 6 + 14*core.Points(entry.Depth), Right: 6}}),
							Children: children}
						if ref.FullName != "" {
							anchor := new(core.Ref)
							rowRefs[entry.ID] = anchor
							cx.Cleanup(func() {
								if rowRefs[entry.ID] == anchor {
									delete(rowRefs, entry.ID)
								}
							})
							content.Ref = anchor
							content.OnPress = func(core.PressEvent) { showMenu(entry.ID, ref) }
						}
						return content
					})
				},
			}
		}},
		core.Show{When: func() bool { return !hasEntries() && !hasActions() }, Then: func(cx *core.Scope) core.Node {
			return core.Text{TestID: "git-branches.empty", ContentFunc: func() string {
				if !loaded() {
					return tr.Loading()
				}
				return tr.NoGitBranchesMatch()
			}, Style: core.Style{Padding: core.Symmetric(6, 12)}, StyleFunc: ui.Colored(role(cx, "faint"))}
		}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			target := menuTarget.Get()
			ref := target.ref
			if ref.FullName == "" {
				return nil
			}
			dismiss := func(run func()) {
				menuTarget.Set(branchMenuTarget{})
				if run != nil {
					run()
				} else {
					field.Focus()
				}
			}
			anchor, placement := rowRefs[target.id], core.PlaceRight
			if anchor == nil {
				anchor = rowRefs[ref.FullName]
			}
			if anchor == nil {
				anchor, placement = field, core.PlaceBottom
			}
			return contextMenuPopup(cx, core.Overlay{TestID: "git-branches.actions", Label: ref.Name,
				Anchor: anchor, Placement: placement, Align: core.AlignStart, Offset: 2,
				OnCancel: func() { dismiss(nil) }, OnPressOutside: func(core.Point) { dismiss(nil) },
			}, w.gitBranchMenuItems(cx, d, ref), dismiss, nil)
		}),
	}}
}

func addGitBranchRow(group *base.TreeItem, leaf base.TreeItem) {
	parts := strings.Split(leaf.Label, "/")
	for _, name := range parts[:len(parts)-1] {
		id := group.ID + "/" + name
		i := slices.IndexFunc(group.Children, func(item base.TreeItem) bool { return item.ID == id })
		if i == -1 {
			i = len(group.Children)
			group.Children = append(group.Children, base.TreeItem{ID: id, Label: name})
		}
		group = &group.Children[i]
	}
	leaf.Label = parts[len(parts)-1]
	group.Children = append(group.Children, leaf)
}

func visibleGitBranchRows(items []base.TreeItem, expanded []string) int {
	n := len(items)
	for _, item := range items {
		if len(item.Children) != 0 && slices.Contains(expanded, item.ID) {
			n += visibleGitBranchRows(item.Children, expanded)
		}
	}
	return n
}

func (w *workbench) gitBranchOptions(cx *core.Scope, refs func() []workspace.GitRef) base.Menu {
	tr := locales.For(cx)
	toggle := func(id string, label func() string, option func(*gitBranchPopupOptions) *bool) core.Node {
		return toolbarMenuItem(cx, id, label, "", "", func() {
			prefs := w.branchPopupOptions.Get()
			value := option(&prefs)
			*value = !*value
			w.storeSetting(w.branchPopupOptions.Set(prefs))
		}, nil, func() bool {
			prefs := w.branchPopupOptions.Get()
			return *option(&prefs)
		})
	}
	return toolbarMenu(cx, "git-branches.options", tr.GitBranchesOptions, icons.View(icons.Settings, 16, role(cx, "icon")), 24, 180,
		toggle("git-branches.group-prefix", tr.GitBranchesGroupByPrefix, func(p *gitBranchPopupOptions) *bool { return &p.GroupByPrefix }),
		toggle("git-branches.show-recent", tr.GitBranchesShowRecent, func(p *gitBranchPopupOptions) *bool { return &p.ShowRecent }),
		core.Show{When: func() bool {
			return slices.ContainsFunc(refs(), func(ref workspace.GitRef) bool { return ref.Kind == workspace.GitTag })
		},
			Then: func(cx *core.Scope) core.Node {
				return toggle("git-branches.show-tags", tr.GitBranchesShowTags, func(p *gitBranchPopupOptions) *bool { return &p.ShowTags })
			}},
	)
}

func (w *workbench) gitBranchPopupActions(cx *core.Scope, d *gitBranchDialog, query func() string, hasEntries func() bool) (core.Node, func() bool) {
	tr := locales.For(cx)
	var labels []func() string
	matches := func(label func() string) bool {
		q := query()
		return q == "" || strings.Contains(strings.ToLower(label()), q)
	}
	actionRow := func(id string, label func() string, icon glyph, run func(), disabled func() bool, shortcut string) core.Node {
		labels = append(labels, label)
		return core.Show{When: func() bool { return matches(label) }, Then: func(cx *core.Scope) core.Node {
			item := toolbarMenuItem(cx, id, label, icon, shortcut, run, disabled, nil)
			if shortcut != "" && len(item.Children) > 2 {
				if key, ok := item.Children[2].(core.Text); ok {
					key.Style.FontSize = labelSize
					key.StyleFunc = ui.Colored(role(cx, "subtle"))
					item.Children[2] = key
				}
			}
			return item
		}}
	}
	action := func(id string, icon glyph) core.Node {
		a := w.actions.byID(id)
		return actionRow("git-branches."+id, func() string { return a.label(tr) }, icon, func() {
			d.onClose = func() { w.runAction(id) }
			w.openDialog.Set("")
		}, func() bool { return a.unavailable(tr, w.pane.Get()) != "" }, w.primaryShortcut(a))
	}
	syncActions := []core.Node{
		action(gitUpdateID, icons.GitPull),
		action(gitCommitID, icons.Commit),
		action(gitPushID, icons.GitPush),
		actionRow("git-branches.incoming-outgoing", tr.GitIncomingOutgoing, icons.History, nil, nil, ""),
	}
	branchActions := []core.Node{
		action(gitNewWorktreeID, icons.OpenFolder),
		actionRow("git-branches.new", tr.NewGitBranch, icons.Plus, func() { d.form.Set(&gitBranchForm{}) },
			func() bool { return w.actions.byID(gitNewBranchID).unavailable(tr, w.pane.Get()) != "" }, w.primaryShortcut(w.actions.byID(gitNewBranchID))),
		actionRow("git-branches.checkout-revision", tr.GitCheckoutRevision, icons.Branch, nil, nil, ""),
	}
	hasActions := func() bool {
		for _, label := range labels {
			if matches(label) {
				return true
			}
		}
		return false
	}
	children := make([]core.Node, 0, len(syncActions)+len(branchActions)+2)
	children = append(children, syncActions...)
	children = append(children, core.Show{When: func() bool { return query() == "" }, Then: welcomeMenuSeparator})
	children = append(children, branchActions...)
	children = append(children, core.Show{When: func() bool { return hasActions() && hasEntries() }, Then: welcomeMenuSeparator})
	return core.Show{When: hasActions, Then: func(*core.Scope) core.Node {
		return core.View{Style: core.Style{Padding: core.Edges{Top: 5}}, Children: children}
	}}, hasActions
}

func (w *workbench) gitBranchMenuItems(cx *core.Scope, d *gitBranchDialog, ref workspace.GitRef) []contextMenuItem {
	tr := locales.For(cx)
	var items []contextMenuItem
	if !ref.Current {
		label := tr.GitCheckout()
		if ref.Kind == workspace.GitTag {
			label = tr.GitCheckoutDetached()
		}
		items = append(items, contextMenuItem{label: label, disabled: !d.tree.trusted.Get(), icon: icons.Branch, run: func() {
			w.checkoutGitBranch(d, ref, workspace.GitCheckoutNormal)
		}})
	}
	items = append(items, contextMenuItem{label: tr.NewGitBranchFrom(ref.Name), icon: icons.Plus, run: func() {
		d.form.Set(&gitBranchForm{source: ref})
	}})
	items = append(items, contextMenuItem{label: tr.NewWorktreeFromRef(ref.Name), icon: icons.OpenFolder, run: func() {
		d.onClose = func() { w.showNewWorktree(ref) }
		w.openDialog.Set("")
	}})
	if !ref.Current {
		label := tr.CompareWithCurrent()
		if head := d.tree.git.head.Get(); head != nil && head.Branch != "" && ref.Kind != workspace.GitTag {
			label = tr.CompareWithGitBranch(head.Branch)
		}
		items = append(items, contextMenuItem{}, contextMenuItem{label: label, icon: icons.Diff, run: func() {
			d.onClose = func() { w.compareGitBranches(d.tree, ref) }
			w.openDialog.Set("")
		}})
	}
	items = append(items, contextMenuItem{label: tr.ShowGitBranchHistory(), run: func() {
		d.onClose = func() { w.showGitTab(d.tree, gitTab{kind: gitBranchHistoryTab, target: ref.FullName, label: ref.Name}) }
		w.openDialog.Set("")
	}})
	items = append(items, contextMenuItem{label: tr.CompareGitWorkingTree(), icon: icons.Diff, run: func() {
		d.onClose = func() { w.compareGitWorkingTree(d.tree, ref) }
		w.openDialog.Set("")
	}})
	if head := d.tree.git.head.Get(); head != nil && head.Branch != "" && !ref.Current {
		disabled := !d.tree.trusted.Get() || d.tree.git.conflicts.Get().context.InProgress()
		items = append(items, contextMenuItem{},
			contextMenuItem{label: tr.GitRebaseOnto(head.Branch, ref.Name), disabled: disabled, run: func() {
				w.integrateGitBranch(d, *head, ref, true)
			}},
			contextMenuItem{label: tr.GitMergeInto(ref.Name, head.Branch), disabled: disabled, run: func() {
				w.integrateGitBranch(d, *head, ref, false)
			}})
	}
	if ref.Kind == workspace.GitLocalBranch {
		items = append(items, contextMenuItem{label: tr.GitPush(), disabled: !d.tree.trusted.Get(), icon: icons.GitPush, run: func() {
			d.onClose = func() {
				w.showGitRemoteDialog(gitPushID)
				w.remoteDialog.source = ref
			}
			w.openDialog.Set("")
		}})
		items = append(items, contextMenuItem{label: tr.Rename(), icon: icons.Edit, run: func() {
			d.form.Set(&gitBranchForm{source: ref, rename: true})
		}})
		if !ref.Current {
			items = append(items, contextMenuItem{label: tr.DeleteGitBranch(), icon: icons.Delete, run: func() {
				w.runBranchMutation(d, func(ctx context.Context) error { return d.tree.root.GitDeleteBranch(ctx, ref) })
			}})
		}
	}
	if ref.Kind == workspace.GitTag {
		items = append(items, w.gitTagMenuActions(cx, d, ref)...)
	}
	items = append(items, w.pluginVCSBranchMenuItems(d.tree, ref)...)
	return items
}
