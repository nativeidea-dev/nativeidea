package workbench

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type gitBranchRowKind uint8

const (
	gitBranchRowGroup gitBranchRowKind = iota
	gitBranchRowFolder
	gitBranchRowBranch
	gitBranchRowTag
)

type gitBranchTreeRow struct {
	id         string
	kind       gitBranchRowKind
	group      string
	label      string
	depth      int
	expanded   bool
	hasCurrent bool
	ref        workspace.GitRef
	favorite   bool
}

type gitBranchPopupAction struct {
	testID   string
	group    string
	label    func() string
	icon     glyph
	shortcut string
	disabled func() bool
	run      func()
}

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
	scrollRef := new(core.Ref)
	searchFocused := core.NewSignal(cx, false)
	activeID := core.NewSignal(cx, "")
	navigated := core.NewSignal(cx, false)
	hoveredRowID := core.NewSignal(cx, "")
	rowRefs := make(map[string]*core.Ref)
	type branchMenuTarget struct {
		id  string
		ref workspace.GitRef
	}
	menuTarget := core.NewSignal(cx, branchMenuTarget{})
	var lastScrollOffset core.Point
	var openedMenuAnchor *core.Ref
	var openedMenuAnchorPos core.Point
	var hasOpenedMenuAnchorPos bool
	var dismissGen uint64
	cx.Cleanup(func() { dismissGen++ })
	dismissMenu := func(restoreFocus bool) {
		dismissGen++
		openedMenuAnchor = nil
		hasOpenedMenuAnchorPos = false
		if menuTarget.GetUntracked().ref.FullName == "" {
			return
		}
		menuTarget.Set(branchMenuTarget{})
		if restoreFocus {
			gen := dismissGen
			cx.Post(func() {
				if dismissGen == gen && w.branchDialog == d && w.openDialog.GetUntracked() == gitBranchesID &&
					!optionsOpen.GetUntracked() && menuTarget.GetUntracked().ref.FullName == "" {
					field.Focus()
				}
			})
		}
	}
	busy := d.tree.git.busy.Get
	root := d.tree.root.Path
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

	allActions := w.gitBranchPopupActionSpecs(cx, d)
	visibleActions := core.NewMemoFunc(cx, func() []gitBranchPopupAction {
		text := needle()
		var list []gitBranchPopupAction
		for _, act := range allActions {
			if text == "" || strings.Contains(strings.ToLower(act.label()), text) {
				list = append(list, act)
			}
		}
		return list
	}, nil)

	isExpanded := func(id, group string, depth int, hasCurrent bool) bool {
		if needle() != "" {
			return true
		}
		if saved, ok := w.branchExpansion.Get()[root]; ok {
			return slices.Contains(saved, id)
		}
		return defaultGitBranchExpanded(id, group, depth, hasCurrent)
	}

	treeRows := core.NewMemoFunc(cx, func() []gitBranchTreeRow {
		opts := w.branchPopupOptions.Get()
		text := needle()
		grouped := text == "" && opts.GroupByPrefix
		matched := matches.Get()
		isFav := func(ref workspace.GitRef) bool { return w.isFavoriteGitRef(root, ref) }
		return buildGitBranchTreeRows(
			tr,
			matched,
			w.recentBranches.Get()[root],
			opts.ShowRecent && text == "",
			grouped,
			isFav,
			isExpanded,
		)
	}, nil)

	toggleExpanded := func(id string) {
		if needle() != "" {
			return
		}
		dismissMenu(false)
		currentRows := treeRows.Get()
		w.storeSetting(w.branchExpansion.Update(func(previous map[string][]string) map[string][]string {
			next := maps.Clone(previous)
			if next == nil {
				next = make(map[string][]string)
			}
			var ids []string
			if saved, ok := next[root]; ok {
				ids = slices.Clone(saved)
			} else {
				for _, r := range currentRows {
					if (r.kind == gitBranchRowGroup || r.kind == gitBranchRowFolder) && r.expanded {
						ids = append(ids, r.id)
					}
				}
			}
			if idx := slices.Index(ids, id); idx >= 0 {
				ids = slices.Delete(ids, idx, idx+1)
			} else {
				ids = append(ids, id)
			}
			next[root] = ids
			return next
		}))
	}

	setExpanded := func(id string, open bool) {
		if needle() != "" {
			return
		}
		for _, r := range treeRows.Get() {
			if r.id == id && (r.kind == gitBranchRowGroup || r.kind == gitBranchRowFolder) {
				if r.expanded != open {
					toggleExpanded(id)
				}
				return
			}
		}
	}

	resolveRowAnchor := func(id string, ref workspace.GitRef) *core.Ref {
		if anchor := rowRefs[id]; anchor != nil {
			return anchor
		}
		return rowRefs[ref.FullName]
	}

	showMenu := func(id string, ref workspace.GitRef) {
		dismissGen++
		if ref.FullName == "" || d.composing.Get() || busy() {
			return
		}
		anchor := resolveRowAnchor(id, ref)
		if !refVisibleInScroll(anchor, scrollRef) {
			return
		}
		openedMenuAnchor = anchor
		openedMenuAnchorPos, hasOpenedMenuAnchorPos = refRelativeOrigin(anchor, scrollRef)
		menuTarget.Set(branchMenuTarget{id: id, ref: ref})
	}

	cx.Effect(func() {
		_ = cx.Env().Window()
		_ = w.branchPopupOptions.Get()
		_ = treeRows.Get()
		dismissMenu(true)
	})

	selectableIDs := core.NewMemoFunc(cx, func() []string {
		acts := visibleActions.Get()
		rows := treeRows.Get()
		ids := make([]string, 0, len(acts)+len(rows))
		for _, act := range acts {
			ids = append(ids, "action:"+act.testID)
		}
		for _, r := range rows {
			ids = append(ids, "tree:"+r.id)
		}
		return ids
	}, slices.Equal)

	effectiveActiveID := func() string {
		ids := selectableIDs.Get()
		if len(ids) == 0 {
			return ""
		}
		if cur := activeID.Get(); cur != "" && slices.Contains(ids, cur) {
			return cur
		}
		if text := needle(); text != "" {
			if acts := visibleActions.Get(); len(acts) > 0 {
				return "action:" + acts[0].testID
			}
			for _, r := range treeRows.Get() {
				if r.kind == gitBranchRowBranch || r.kind == gitBranchRowTag {
					return "tree:" + r.id
				}
			}
		}
		return ids[0]
	}

	activateID := func(id string) {
		if id == "" || busy() || d.composing.Get() {
			return
		}
		if actionTestID, ok := strings.CutPrefix(id, "action:"); ok {
			for _, act := range visibleActions.Get() {
				if act.testID == actionTestID {
					if act.disabled == nil || !act.disabled() {
						act.run()
					}
					return
				}
			}
			return
		}
		if treeID, ok := strings.CutPrefix(id, "tree:"); ok {
			for _, r := range treeRows.Get() {
				if r.id == treeID {
					switch r.kind {
					case gitBranchRowGroup, gitBranchRowFolder:
						toggleExpanded(r.id)
					case gitBranchRowBranch, gitBranchRowTag:
						showMenu(r.id, r.ref)
					}
					return
				}
			}
		}
	}

	moveActive := func(delta int) {
		ids := selectableIDs.Get()
		if len(ids) == 0 {
			return
		}
		cur := effectiveActiveID()
		idx := slices.Index(ids, cur)
		if idx < 0 {
			idx = 0
		}
		next := (idx + delta + len(ids)) % len(ids)
		navigated.Set(true)
		activeID.Set(ids[next])
	}

	cx.Effect(func() {
		if !searchFocused.Get() || d.composing.Get() || optionsOpen.Get() || menuTarget.Get().ref.FullName != "" {
			return
		}
		bindings := core.KeyOptions{When: core.KeyAlways, Repeat: true}
		cx.OnKeyWith("down", bindings, func() { moveActive(1) })
		cx.OnKeyWith("up", bindings, func() { moveActive(-1) })
		cx.OnKeyWith("home", bindings, func() {
			if ids := selectableIDs.Get(); len(ids) > 0 {
				navigated.Set(true)
				activeID.Set(ids[0])
			}
		})
		cx.OnKeyWith("end", bindings, func() {
			if ids := selectableIDs.Get(); len(ids) > 0 {
				navigated.Set(true)
				activeID.Set(ids[len(ids)-1])
			}
		})
		cx.OnKeyWith("enter", core.KeyOptions{When: core.KeyAlways}, func() {
			activateID(effectiveActiveID())
		})
		cx.OnKeyWith("right", core.KeyOptions{When: core.KeyAlways}, func() {
			if query.Get() != "" {
				return
			}
			if treeID, ok := strings.CutPrefix(effectiveActiveID(), "tree:"); ok {
				for _, r := range treeRows.Get() {
					if r.id == treeID {
						switch r.kind {
						case gitBranchRowGroup, gitBranchRowFolder:
							setExpanded(r.id, true)
						case gitBranchRowBranch, gitBranchRowTag:
							showMenu(r.id, r.ref)
						}
						return
					}
				}
			}
		})
		cx.OnKeyWith("left", core.KeyOptions{When: core.KeyAlways}, func() {
			if query.Get() != "" {
				return
			}
			if treeID, ok := strings.CutPrefix(effectiveActiveID(), "tree:"); ok {
				for _, r := range treeRows.Get() {
					if r.id == treeID && (r.kind == gitBranchRowGroup || r.kind == gitBranchRowFolder) && r.expanded {
						setExpanded(r.id, false)
						return
					}
				}
			}
		})
	})

	hasActions := func() bool { return len(visibleActions.Get()) > 0 }
	hasEntries := func() bool { return len(treeRows.Get()) > 0 }

	fetchLabel := func() string {
		if busy() {
			return tr.GitFetching()
		}
		return tr.GitFetch()
	}
	fetch := iconButton(cx, "git-branches.fetch", fetchLabel, icons.GitFetch, 24, func() { w.fetchGitRemotes(d.tree, nil, nil) })
	fetch.Disabled = func() bool { return busy() || !d.tree.trusted.Get() }
	options := w.gitBranchOptions(cx, refs)
	options.Open = optionsOpen.Get
	options.OnOpenChange = func(open bool, _ base.Reason) {
		if open {
			dismissMenu(false)
		}
		optionsOpen.Set(open)
		if !open {
			cx.Post(func() { field.Focus() })
		}
	}

	return core.View{
		Style:   core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Padding: core.Edges{Bottom: 5}},
		OnWheel: func(core.WheelEvent) { dismissMenu(true) },
		Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 2, Padding: core.Edges{Top: 6, Left: 12, Right: 5, Bottom: 6},
				Borders: core.Edges{Bottom: 1}}), StyleFunc: func() core.Style {
				return core.Style{BorderColor: role(cx, "popupBorder")()}
			}, Children: []core.Node{
				icons.View(icons.Search, 14, role(cx, "textMuted")),
				core.Input{Ref: field, TestID: "git-branches.search", Role: core.RoleSearchField, LabelFunc: tr.GitBranchesSearch, PlaceholderFunc: tr.GitBranchesSearch,
					Value: query.Get, OnChange: func(value string) {
						dismissMenu(false)
						navigated.Set(false)
						query.Set(value)
						activeID.Set("")
					},
					AutoFocus: true, NoAutoCorrect: true, SubmitBehavior: core.SubmitBehaviorSubmit,
					OnFocus: func() { searchFocused.Set(true) }, OnBlur: func() { searchFocused.Set(false) },
					Style: fill.Merge(core.Style{Height: core.Pt(26), Padding: core.Edges{Left: 6}}),
					StyleFunc: func() core.Style {
						return w.interfaceStyle(bodySize).Merge(core.Style{Color: cx.Palette().Text, PlaceholderColor: role(cx, "faint")(),
							CaretColor: cx.Palette().Accent, SelectionColor: cx.Palette().Selection})
					},
					OnCompositionChange: func(e core.Composition) { d.composing.Set(e.Composing) },
					OnSubmit: func(string) {
						if menuTarget.Get().ref.FullName == "" {
							activateID(effectiveActiveID())
						}
					}},
				fetch, options,
			}},
			core.Scroll{
				Ref:    scrollRef,
				TestID: "git-branches.scroll",
				Style:  core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)},
				StyleFunc: func() core.Style {
					maxH := min(core.Points(440), max(core.Points(160), cx.Env().Window().Height-w.metrics().header-64))
					return core.Style{MaxHeight: core.Pt(maxH)}
				},
				OnScrollDragStart: func(core.ScrollEvent) { dismissMenu(true) },
				OnMomentumStart:   func(core.ScrollEvent) { dismissMenu(true) },
				OnScroll: func(e core.ScrollEvent) {
					if shouldDismissOnScroll(e, &lastScrollOffset, menuTarget.GetUntracked().ref.FullName != "", openedMenuAnchor, scrollRef, openedMenuAnchorPos, hasOpenedMenuAnchorPos) {
						dismissMenu(true)
					}
				},
				Children: []core.Node{
					core.Show{When: hasActions, Then: func(cx *core.Scope) core.Node {
						nodes := make([]core.Node, 0, len(allActions)+2)
						prevGroup := ""
						for _, act := range allActions {
							if prevGroup != "" && act.group != prevGroup {
								nodes = append(nodes, core.Show{
									When: func() bool { return needle() == "" },
									Then: gitBranchPopupSeparator,
								})
							}
							prevGroup = act.group
							act := act
							itemKey := "action:" + act.testID
							matchesAction := func() bool {
								text := needle()
								return text == "" || strings.Contains(strings.ToLower(act.label()), text)
							}
							nodes = append(nodes, core.Show{When: matchesAction, Then: func(cx *core.Scope) core.Node {
								ref := new(core.Ref)
								isActive := func() bool { return effectiveActiveID() == itemKey }
								isDisabled := func() bool { return act.disabled != nil && act.disabled() }
								cx.Effect(func() {
									if isActive() && navigated.Get() {
										cx.Post(func() { ref.Reveal(core.RevealOptions{Vertical: core.ScrollAlignNearest}) })
									}
								})
								textTint := func() core.Color {
									if isDisabled() {
										return role(cx, "faint")()
									}
									return role(cx, "strong")()
								}
								iconTint := func() core.Color {
									if isDisabled() {
										return role(cx, "faint")()
									}
									return role(cx, "icon")()
								}
								rowChildren := []core.Node{
									core.View{Style: center.Merge(core.Style{Width: core.Pt(16), FlexShrink: core.NoShrink}),
										Children: []core.Node{icons.View(act.icon, 14, iconTint)}},
									core.Text{ContentFunc: act.label, Style: fill.Merge(core.Style{TextOverflow: core.EllipsizeTail}),
										StyleFunc: ui.Colored(textTint), MaxLines: 1},
								}
								if act.shortcut != "" {
									rowChildren = append(rowChildren, core.Text{
										Content: cx.KeyLabel(act.shortcut), MaxLines: 1,
										Style:     core.Style{FontFamily: "system-ui", FontSize: labelSize, Margin: core.Edges{Left: 12}, FlexShrink: core.NoShrink},
										StyleFunc: ui.Colored(role(cx, "subtle")),
									})
								}
								return core.View{
									Ref: ref, TestID: act.testID, Role: core.RoleMenuItem, LabelFunc: act.label,
									NoFocus: true, Disabled: isDisabled, Selected: isActive,
									Style: row.Merge(core.Style{
										Height: core.Pt(w.metrics().row), Padding: core.Edges{Left: 6, Right: 8},
										Margin: core.Symmetric(0, 6), Gap: 6, CornerRadius: 5,
									}),
									StyleFunc: func() core.Style {
										p := cx.Palette()
										style := core.Style{Color: p.Colors["strong"], Disabled: &core.Style{Color: p.Colors["faint"]}}
										if isActive() {
											style.Background = p.Selection
										}
										return style
									},
									OnMouseEnter: func(core.MouseEvent) {
										navigated.Set(false)
										activeID.Set(itemKey)
									},
									OnPress: func(core.PressEvent) {
										if !isDisabled() {
											act.run()
										}
									},
									Children: rowChildren,
								}
							}})
						}
						nodes = append(nodes, core.Show{
							When: func() bool { return hasActions() && hasEntries() },
							Then: gitBranchPopupSeparator,
						})
						return core.View{Style: core.Style{Padding: core.Edges{Top: 5}}, Children: nodes}
					}},
					core.Show{When: hasEntries, Then: func(cx *core.Scope) core.Node {
						return core.View{
							TestID: "git-branches.tree", Role: core.RoleTree, Label: tr.Branches(),
							Style: core.Style{Padding: core.Symmetric(2, 0)},
							Children: []core.Node{
								core.Each(treeRows.Get, func(r gitBranchTreeRow) string { return r.id }, func(cx *core.Scope, item func() gitBranchTreeRow, _ func() int) core.Node {
									return core.Dynamic(func(cx *core.Scope) core.Node {
										r := item()
										itemKey := "tree:" + r.id
										rowRef := new(core.Ref)
										isActive := func() bool { return effectiveActiveID() == itemKey }
										cx.Effect(func() {
											if isActive() && navigated.Get() {
												cx.Post(func() { rowRef.Reveal(core.RevealOptions{Vertical: core.ScrollAlignNearest}) })
											}
										})
										indent := 6 + 16*core.Points(r.depth)
										rowBaseStyle := row.Merge(core.Style{
											Height: core.Pt(w.metrics().row), Margin: core.Symmetric(0, 6),
											Padding: core.Edges{Left: indent, Right: 6}, Gap: 6, CornerRadius: 4,
										})
										bgStyle := func() core.Style {
											style := core.Style{}
											if isActive() {
												style.Background = cx.Palette().Selection
											}
											return style
										}

										if r.kind == gitBranchRowGroup || r.kind == gitBranchRowFolder {
											arrow := icons.ChevronRight
											if r.expanded {
												arrow = icons.ChevronDown
											}
											labelRole := "strong"
											if r.kind == gitBranchRowGroup {
												labelRole = "secondary"
											}
											children := []core.Node{icons.View(arrow, 12, role(cx, "icon"))}
											if r.kind == gitBranchRowFolder {
												children = append(children, icons.View(icons.Folder, 14, role(cx, "icon")))
											}
											children = append(children, core.Text{
												Content: r.label, MaxLines: 1,
												Style:     core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail},
												StyleFunc: ui.Colored(role(cx, labelRole)),
											})
											return core.View{
												Ref: rowRef, TestID: "git-branches.row." + r.id, Role: core.RoleTreeItem, Label: r.label, NoFocus: true,
												Selected: isActive, Expanded: func() bool { return r.expanded },
												Disabled: busy, Style: rowBaseStyle, StyleFunc: bgStyle,
												OnMouseEnter: func(core.MouseEvent) {
													navigated.Set(false)
													activeID.Set(itemKey)
												},
												OnPress:  func(core.PressEvent) { toggleExpanded(r.id) },
												Children: children,
											}
										}

										ref := r.ref
										anchor := rowRef
										if r.kind != gitBranchRowTag && !ref.Current {
											anchor = new(core.Ref)
										}
										rowRefs[r.id] = anchor
										cx.Cleanup(func() {
											if rowRefs[r.id] == anchor {
												delete(rowRefs, r.id)
											}
										})

										buildBranchTail := func() []core.Node {
											tail := []core.Node{
												core.Text{
													Content: r.label, MaxLines: 1,
													Style:     core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail},
													StyleFunc: ui.Colored(role(cx, "strong")),
												},
											}
											if ref.Current {
												tail = append(tail, core.Text{
													ContentFunc: tr.GitBranchesCurrent,
													Style:       core.Style{FontSize: tinySize, CornerRadius: 4, Padding: core.Symmetric(1, 5), FlexShrink: core.NoShrink},
													StyleFunc: func() core.Style {
														return core.Style{Color: cx.Palette().Accent, Background: cx.Palette().Accent.Faded(.16)}
													},
												})
											}
											if ref.Kind == workspace.GitLocalBranch && (ref.Behind > 0 || ref.Ahead > 0) {
												var counts []core.Node
												if ref.Behind > 0 {
													label := tr.GitIncomingCommitCount(strconv.Itoa(ref.Behind))
													counts = append(counts, core.View{
														TestID: "git-branches.incoming." + r.id, Role: core.RoleImage, Label: label,
														Tooltip: core.Text{Content: label},
														Style:   row.Merge(core.Style{Gap: 1, FlexShrink: core.NoShrink}),
														Children: []core.Node{
															icons.View(icons.GitIncoming, 12, ui.Inherited),
															core.Text{Content: formatGitCommitCount(ref.Behind),
																Style:     core.Style{FontFamily: codeFont, FontSize: labelSize},
																StyleFunc: ui.Colored(role(cx, "accent"))},
														},
													})
												}
												if ref.Ahead > 0 {
													label := tr.GitOutgoingCommitCount(strconv.Itoa(ref.Ahead))
													counts = append(counts, core.View{
														TestID: "git-branches.outgoing." + r.id, Role: core.RoleImage, Label: label,
														Tooltip: core.Text{Content: label},
														Style:   row.Merge(core.Style{Gap: 1, FlexShrink: core.NoShrink}),
														Children: []core.Node{
															icons.View(icons.GitOutgoing, 12, ui.Inherited),
															core.Text{Content: formatGitCommitCount(ref.Ahead),
																Style:     core.Style{FontFamily: codeFont, FontSize: labelSize},
																StyleFunc: ui.Colored(role(cx, "success"))},
														},
													})
												}
												tail = append(tail, core.View{Style: row.Merge(core.Style{Gap: 4, FlexShrink: core.NoShrink}), Children: counts})
											}
											tail = append(tail, core.View{Style: fill})
											if ref.Kind == workspace.GitLocalBranch && ref.Upstream != "" {
												tail = append(tail, core.View{
													TestID: "git-branches.upstream." + r.id, Tooltip: core.Text{Content: ref.Upstream},
													Style: core.Style{MaxWidth: core.Pct(35), FlexShrink: core.Shrink(4), MinWidth: core.Pt(0)},
													Children: []core.Node{core.Text{
														Content: ref.Upstream, MaxLines: 1,
														Style:     core.Style{TextOverflow: core.EllipsizeTail},
														StyleFunc: ui.Colored(role(cx, "textMuted")),
													}},
												})
											}
											tail = append(tail, icons.View(icons.ChevronRight, 10, role(cx, "faint")))
											return tail
										}

										if r.kind == gitBranchRowTag || ref.Current {
											leadIcon := icons.CurrentBranch
											var leadTint func() core.Color
											if r.kind == gitBranchRowTag {
												leadIcon = icons.Tag
												leadTint = role(cx, "icon")
											}
											children := append([]core.Node{
												core.View{Style: center.Merge(core.Style{Width: core.Pt(16), Height: core.Pt(16), FlexShrink: core.NoShrink}),
													Children: []core.Node{icons.View(leadIcon, 14, leadTint)}},
											}, buildBranchTail()...)
											return core.View{
												Ref: anchor, TestID: "git-branches.row." + r.id, Role: core.RoleTreeItem, Label: r.label, NoFocus: true,
												Selected: isActive, Disabled: busy, Style: rowBaseStyle, StyleFunc: bgStyle,
												OnMouseEnter: func(core.MouseEvent) {
													navigated.Set(false)
													activeID.Set(itemKey)
												},
												OnPress: func(core.PressEvent) {
													navigated.Set(false)
													activeID.Set(itemKey)
													showMenu(r.id, ref)
												},
												Children: children,
											}
										}

										starLabel := tr.GitAddToFavorites
										if r.favorite {
											starLabel = tr.GitRemoveFromFavorites
										}
										starButton := core.View{
											TestID: "git-branches.star." + r.id, Role: core.RoleButton, LabelFunc: starLabel,
											Tooltip: core.Text{ContentFunc: starLabel}, NoFocus: true, Disabled: busy,
											Style: center.Merge(core.Style{Width: core.Pt(16), Height: core.Pt(16), FlexShrink: core.NoShrink}),
											OnPress: func(core.PressEvent) {
												w.toggleFavoriteGitRef(root, ref, refs())
											},
											Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
												if r.favorite {
													return icons.View(icons.Favorite, 14, nil)
												}
												if hoveredRowID.Get() == r.id {
													return icons.View(icons.NotFavorite, 14, role(cx, "subtle"))
												}
												return icons.View(icons.Branch, 14, role(cx, "icon"))
											})},
										}
										rowMain := core.View{
											Ref: rowRef, TestID: "git-branches.row." + r.id, Role: core.RoleTreeItem, Label: r.label, NoFocus: true,
											Selected: isActive, Disabled: busy,
											Style: row.Merge(fill).Merge(core.Style{Gap: 6, Height: core.Pct(100)}),
											OnPress: func(core.PressEvent) {
												navigated.Set(false)
												activeID.Set(itemKey)
												showMenu(r.id, ref)
											},
											Children: buildBranchTail(),
										}
										return core.View{
											Ref: anchor, Style: rowBaseStyle, StyleFunc: bgStyle,
											OnMouseEnter: func(core.MouseEvent) {
												navigated.Set(false)
												activeID.Set(itemKey)
												hoveredRowID.Set(r.id)
											},
											OnMouseLeave: func(core.MouseEvent) {
												if hoveredRowID.Get() == r.id {
													hoveredRowID.Set("")
												}
											},
											Children: []core.Node{starButton, rowMain},
										}
									})
								}),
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
				},
			},
			core.Dynamic(func(cx *core.Scope) core.Node {
				target := menuTarget.Get()
				ref := target.ref
				if ref.FullName == "" {
					return nil
				}
				dismiss := func(run func()) {
					dismissGen++
					openedMenuAnchor = nil
					hasOpenedMenuAnchorPos = false
					menuTarget.Set(branchMenuTarget{})
					if run != nil {
						run()
					} else {
						field.Focus()
					}
				}
				anchor := resolveRowAnchor(target.id, ref)
				if !refVisibleInScroll(anchor, scrollRef) {
					cx.Post(func() {
						if menuTarget.GetUntracked() == target {
							dismissMenu(false)
						}
					})
					return nil
				}
				return contextMenuPopup(cx, core.Overlay{TestID: "git-branches.actions", Label: ref.Name,
					Anchor: anchor, Placement: core.PlaceRight, Align: core.AlignStart, Offset: 2,
					OnCancel: func() { dismiss(nil) }, OnPressOutside: func(core.Point) { dismiss(nil) },
					OnPosition: func(pos core.OverlayPosition) {
						if pos.AnchorHidden || !refVisibleInScroll(anchor, scrollRef) {
							dismissMenu(true)
						}
					},
				}, w.gitBranchMenuItems(cx, d, ref, refs), dismiss, nil)
			}),
		}}
}

func formatGitCommitCount(n int) string {
	if n > 99 {
		return "99+"
	}
	return strconv.Itoa(n)
}

func gitBranchPopupSeparator(cx *core.Scope) core.Node {
	return core.View{Style: core.Style{Height: core.Pt(1), Margin: core.Symmetric(3, 14)}, StyleFunc: ui.Filled(role(cx, "popupBorder"))}
}

func defaultGitBranchExpanded(id, group string, depth int, hasCurrent bool) bool {
	if depth == 0 {
		return group == "recent" || group == "local" || group == "remote"
	}
	if group == "recent" {
		return true
	}
	if group == "remote" && depth == 1 {
		return true
	}
	return hasCurrent
}

func buildGitBranchTreeRows(
	tr locales.Messages,
	matched []workspace.GitRef,
	recentNames []string,
	showRecent bool,
	grouped bool,
	isFav func(workspace.GitRef) bool,
	isExpanded func(id, group string, depth int, hasCurrent bool) bool,
) []gitBranchTreeRow {
	var localRefs, remoteRefs, tagRefs []workspace.GitRef
	for _, ref := range matched {
		switch ref.Kind {
		case workspace.GitLocalBranch:
			localRefs = append(localRefs, ref)
		case workspace.GitRemoteBranch:
			remoteRefs = append(remoteRefs, ref)
		case workspace.GitTag:
			tagRefs = append(tagRefs, ref)
		}
	}

	sortBranches := func(list []workspace.GitRef) {
		slices.SortFunc(list, func(a, b workspace.GitRef) int {
			ra, rb := gitBranchRank(a, isFav(a)), gitBranchRank(b, isFav(b))
			if ra != rb {
				return ra - rb
			}
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		})
	}
	sortBranches(localRefs)
	sortBranches(remoteRefs)
	slices.SortFunc(tagRefs, func(a, b workspace.GitRef) int {
		return compareNaturalDesc(a.Name, b.Name)
	})

	var rows []gitBranchTreeRow

	appendBranchGroup := func(groupID, groupLabel string, list []workspace.GitRef, idPrefix string, preserveOrder bool) {
		if len(list) == 0 {
			return
		}
		hasCurrent := slices.ContainsFunc(list, func(r workspace.GitRef) bool { return r.Current })
		open := isExpanded(groupID, groupID, 0, hasCurrent)
		rows = append(rows, gitBranchTreeRow{
			id:         groupID,
			kind:       gitBranchRowGroup,
			group:      groupID,
			label:      groupLabel,
			depth:      0,
			expanded:   open,
			hasCurrent: hasCurrent,
		})
		if !open {
			return
		}
		if !grouped || preserveOrder {
			for _, ref := range list {
				rows = append(rows, gitBranchTreeRow{
					id:       idPrefix + ref.FullName,
					kind:     gitBranchRowBranch,
					group:    groupID,
					label:    ref.Name,
					depth:    1,
					ref:      ref,
					favorite: isFav(ref),
				})
			}
			return
		}
		type branchEntry struct {
			ref  workspace.GitRef
			rest string
			fav  bool
		}
		var walk func(entries []branchEntry, folderPrefix string, depth int)
		walk = func(entries []branchEntry, folderPrefix string, depth int) {
			folderOrder := make([]string, 0)
			folders := make(map[string][]branchEntry)
			var leaves []branchEntry
			for _, entry := range entries {
				if prefix, rest, ok := strings.Cut(entry.rest, "/"); ok && prefix != "" && rest != "" {
					if _, seen := folders[prefix]; !seen {
						folderOrder = append(folderOrder, prefix)
					}
					folders[prefix] = append(folders[prefix], branchEntry{ref: entry.ref, rest: rest, fav: entry.fav})
				} else {
					leaves = append(leaves, entry)
				}
			}
			slices.SortFunc(folderOrder, func(a, b string) int {
				return strings.Compare(strings.ToLower(a), strings.ToLower(b))
			})
			appendLeaf := func(entry branchEntry) {
				rows = append(rows, gitBranchTreeRow{
					id:       idPrefix + entry.ref.FullName,
					kind:     gitBranchRowBranch,
					group:    groupID,
					label:    entry.rest,
					depth:    depth,
					ref:      entry.ref,
					favorite: entry.fav,
				})
			}
			// Pinned (current + favorite) branches come first, then folders, then remaining branches.
			for _, entry := range leaves {
				if entry.ref.Current || entry.fav {
					appendLeaf(entry)
				}
			}
			for _, folder := range folderOrder {
				sub := folders[folder]
				folderID := folderPrefix + "/" + folder
				folderHasCurrent := slices.ContainsFunc(sub, func(e branchEntry) bool { return e.ref.Current })
				folderOpen := isExpanded(folderID, groupID, depth, folderHasCurrent)
				rows = append(rows, gitBranchTreeRow{
					id:         folderID,
					kind:       gitBranchRowFolder,
					group:      groupID,
					label:      folder,
					depth:      depth,
					expanded:   folderOpen,
					hasCurrent: folderHasCurrent,
				})
				if folderOpen {
					walk(sub, folderID, depth+1)
				}
			}
			for _, entry := range leaves {
				if !entry.ref.Current && !entry.fav {
					appendLeaf(entry)
				}
			}
		}
		entries := make([]branchEntry, len(list))
		for i, ref := range list {
			entries[i] = branchEntry{ref: ref, rest: ref.Name, fav: isFav(ref)}
		}
		walk(entries, groupID, 1)
	}

	if showRecent && len(recentNames) > 0 {
		byName := make(map[string]workspace.GitRef, len(localRefs))
		for _, ref := range localRefs {
			if !ref.Current {
				byName[ref.Name] = ref
			}
		}
		var recentRefs []workspace.GitRef
		for _, name := range recentNames {
			if ref, ok := byName[name]; ok {
				recentRefs = append(recentRefs, ref)
				if len(recentRefs) >= maxVisibleRecentBranches {
					break
				}
			}
		}
		appendBranchGroup("recent", tr.RecentGitBranches(), recentRefs, "recent:", true)
	}

	appendBranchGroup("local", tr.LocalGitBranches(), localRefs, "", false)
	appendBranchGroup("remote", tr.RemoteGitBranches(), remoteRefs, "", false)

	if len(tagRefs) > 0 {
		open := isExpanded("tags", "tags", 0, false)
		rows = append(rows, gitBranchTreeRow{
			id:       "tags",
			kind:     gitBranchRowGroup,
			group:    "tags",
			label:    tr.GitTags(),
			depth:    0,
			expanded: open,
		})
		if open {
			for _, ref := range tagRefs {
				rows = append(rows, gitBranchTreeRow{
					id:    ref.FullName,
					kind:  gitBranchRowTag,
					group: "tags",
					label: ref.Name,
					depth: 1,
					ref:   ref,
				})
			}
		}
	}

	return rows
}

func gitBranchRank(ref workspace.GitRef, favorite bool) int {
	if ref.Current {
		return 0
	}
	if favorite {
		return 1
	}
	return 2
}

func compareNaturalDesc(a, b string) int {
	return -compareNaturalAsc(a, b)
}

func compareNaturalAsc(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	ia, ib := 0, 0
	for ia < len(ra) && ib < len(rb) {
		if unicode.IsDigit(ra[ia]) && unicode.IsDigit(rb[ib]) {
			ja, jb := ia, ib
			for ja < len(ra) && unicode.IsDigit(ra[ja]) {
				ja++
			}
			for jb < len(rb) && unicode.IsDigit(rb[jb]) {
				jb++
			}
			na, _ := strconv.Atoi(string(ra[ia:ja]))
			nb, _ := strconv.Atoi(string(rb[ib:jb]))
			if na != nb {
				if na < nb {
					return -1
				}
				return 1
			}
			if (ja - ia) != (jb - ib) {
				if (ja - ia) < (jb - ib) {
					return -1
				}
				return 1
			}
			ia, ib = ja, jb
			continue
		}
		la, lb := unicode.ToLower(ra[ia]), unicode.ToLower(rb[ib])
		if la != lb {
			if la < lb {
				return -1
			}
			return 1
		}
		ia++
		ib++
	}
	if len(ra) != len(rb) {
		if len(ra) < len(rb) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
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

func (w *workbench) gitBranchPopupActionSpecs(cx *core.Scope, d *gitBranchDialog) []gitBranchPopupAction {
	tr := locales.For(cx)
	action := func(id, testID, group string, icon glyph, run func()) gitBranchPopupAction {
		a := w.actions.byID(id)
		if testID == "" {
			testID = "git-branches." + id
		}
		if run == nil {
			run = func() {
				d.onClose = func() { w.runAction(id) }
				w.openDialog.Set("")
			}
		}
		return gitBranchPopupAction{
			testID:   testID,
			group:    group,
			label:    func() string { return a.label(tr) },
			icon:     icon,
			shortcut: w.primaryShortcut(a),
			disabled: func() bool { return a.unavailable(tr, w.pane.Get()) != "" },
			run:      run,
		}
	}
	return []gitBranchPopupAction{
		action(gitUpdateID, "", "sync", icons.GitPull, nil),
		action(gitCommitID, "", "sync", icons.Commit, nil),
		action(gitPushID, "", "sync", icons.GitPush, nil),
		action(gitSyncCommitsID, "git-branches.incoming-outgoing", "sync", icons.History, nil),
		action(gitNewWorktreeID, "", "branch", icons.OpenFolder, nil),
		action(gitNewBranchID, "git-branches.new", "branch", icons.Plus, func() { d.form.Set(&gitBranchForm{}) }),
		action(gitCheckoutRevisionID, "git-branches.checkout-revision", "branch", icons.Branch, func() { d.revision.Set(true) }),
	}
}

func (w *workbench) gitBranchMenuItems(cx *core.Scope, d *gitBranchDialog, ref workspace.GitRef, refs func() []workspace.GitRef) []contextMenuItem {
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
	}
	if ref.Kind == workspace.GitLocalBranch || ref.Kind == workspace.GitRemoteBranch {
		fav := w.isFavoriteGitRef(d.tree.root.Path, ref)
		favLabel, favIcon := tr.GitAddToFavorites(), icons.Favorite
		if fav {
			favLabel, favIcon = tr.GitRemoveFromFavorites(), icons.NotFavorite
		}
		items = append(items, contextMenuItem{label: favLabel, icon: favIcon, run: func() {
			w.toggleFavoriteGitRef(d.tree.root.Path, ref, refs())
		}})
	}
	if ref.Kind == workspace.GitLocalBranch && !ref.Current {
		items = append(items, contextMenuItem{label: tr.DeleteGitBranch(), icon: icons.Delete, run: func() {
			w.runBranchMutation(d, func(ctx context.Context) error { return d.tree.root.GitDeleteBranch(ctx, ref) })
		}})
	}
	if ref.Kind == workspace.GitTag {
		items = append(items, w.gitTagMenuActions(cx, d, ref)...)
	}
	items = append(items, w.pluginVCSBranchMenuItems(d.tree, ref)...)
	return items
}
