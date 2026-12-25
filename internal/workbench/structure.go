package workbench

import (
	"cmp"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	structureToolID = "toolwindow.structure"
	fileStructureID = "navigate.fileStructure"
)

type structureOptions struct {
	Alphabetical, ByVisibility bool
	ShowFields, ShowPrivate    bool
	FromSource, ToSource       bool
	Narrow                     bool
}

type structureState struct {
	ref base.TreeRef
}

type fileOutline struct {
	version        uint64
	path, language string
	symbols        []workspace.Symbol
	scopes         []workspace.LineFold
	scopeParents   []int
	lines          []string
}

func buildOutlineScopeParents(scopes []workspace.LineFold) []int {
	if len(scopes) == 0 {
		return nil
	}
	parents := make([]int, len(scopes))
	stack := make([]int, 0, 16)
	for i, s := range scopes {
		for len(stack) > 0 && scopes[stack[len(stack)-1]].End < s.Start {
			stack = stack[:len(stack)-1]
		}
		if len(stack) == 0 {
			parents[i] = -1
		} else {
			parents[i] = stack[len(stack)-1]
		}
		stack = append(stack, i)
	}
	return parents
}

type outlineView struct {
	items             []base.TreeItem
	entries           map[string]workspace.Symbol
	expanded, matches []string
	best              string
}

type structurePopup struct {
	invoker *core.Ref
	tab     *buffer
	target  *editor.Position
	pane    string
}

func (w *workbench) structureActions(projectReason, fileReason func(locales.Messages) string) actionCatalog {
	toolKey, popupKey := "alt+7", "ctrl+f12"
	if w.cx.Env().OS() == core.OSMacOS {
		toolKey, popupKey = "mod+7", "mod+f12"
	}
	return actionCatalog{
		{id: structureToolID, label: locales.Messages.Structure, menu: locales.Messages.ViewMenu, shortcut: toolKey,
			keyWhen: core.KeyAlways, reason: projectReason, run: w.toggleStructure},
		{id: fileStructureID, label: locales.Messages.FileStructure, menu: locales.Messages.NavigateMenu, shortcut: popupKey,
			keyWhen: core.KeyAlways, reason: fileReason, run: w.showStructurePopup},
	}
}

func (w *workbench) toggleStructure() {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	if !w.hideFocusedDock(tree, structurePaneID) {
		tree.docks.show(structurePaneID)
		w.focusDock(tree, structurePaneID, tree.structure.ref.Focus)
	}
}

func (w *workbench) watchEditorOutline(cx *core.Scope, b *buffer) {
	language := b.fileType
	if b.disk == nil || b.disk.ReadOnly || !hasSymbolOutline(language) && !stickyLanguage(language) {
		return
	}
	type outlineRequest struct {
		version      uint64
		path, source string
	}
	var pending chan outlineRequest
	ctx := cx.Context()
	isGroupActive := core.NewMemo(cx, func() bool { return b.group.active.Get() == b })
	isActive := core.NewMemo(cx, func() bool { return w.active.Get() == b })
	cx.Effect(func() {
		tree := w.project.Get()
		needed := isGroupActive.Get() && (w.breadcrumbPreferences.Get().shows(language) ||
			b.markdown == nil && w.markdownPreferences.Get().stickyLines(language) ||
			w.editorAppearancePreferences.Get().MethodSeparators && hasSymbolOutline(language))
		if !needed && tree != nil && isActive.Get() && hasSymbolOutline(language) {
			needed = tree.docks.visible(structurePaneID) || w.openDialog.Get() == fileStructureID ||
				language == "go" && w.goUsageHintsEnabled(tree, b)
		}
		if !needed {
			return
		}
		path, source, version := b.path.Get(), b.text, b.version.Get()
		previous := b.outline.GetUntracked()
		if previous != nil && previous.version == version && previous.path == path && previous.language == language {
			return
		}
		enqueue := func() {
			if pending == nil {
				pending = make(chan outlineRequest, 1)
				go func() {
					for {
						select {
						case <-ctx.Done():
							return
						case req := <-pending:
							parsed := workspace.Outline(language, req.source)
							var lines []string
							if len(parsed.Scopes) != 0 {
								lines = strings.Split(req.source, "\n")
							}
							scopeParents := buildOutlineScopeParents(parsed.Scopes)
							cx.Post(func() {
								if ctx.Err() == nil && b.version.Get() == req.version && b.path.Get() == req.path {
									b.outline.Set(&fileOutline{version: req.version, path: req.path, language: language,
										symbols: parsed.Symbols, scopes: parsed.Scopes, scopeParents: scopeParents, lines: lines})
								}
							})
						}
					}
				}()
			}
			select {
			case <-pending:
			default:
			}
			pending <- outlineRequest{version: version, path: path, source: source}
		}
		if previous != nil && previous.path == path && previous.language == language {
			cx.AfterFunc(120*time.Millisecond, enqueue)
			return
		}
		enqueue()
	})
}

func makeOutlineView(symbols []workspace.Symbol, query string, options structureOptions) outlineView {
	view := outlineView{entries: make(map[string]workspace.Symbol)}
	query = strings.ToLower(strings.TrimSpace(query))
	var needle []rune
	if query != "" {
		needle = []rune(query)
	}
	bestScore := -1
	var nodes func([]workspace.Symbol, string) []base.TreeItem
	nodes = func(symbols []workspace.Symbol, parent string) []base.TreeItem {
		if options.Alphabetical || options.ByVisibility {
			symbols = slices.Clone(symbols)
			slices.SortStableFunc(symbols, func(a, b workspace.Symbol) int {
				if options.ByVisibility && a.Private != b.Private {
					if a.Private {
						return 1
					}
					return -1
				}
				if options.Alphabetical {
					return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
				}
				return 0
			})
		}
		var children []base.TreeItem
		names := make(map[string]int)
		for _, symbol := range symbols {
			if !options.ShowPrivate && symbol.Private || !options.ShowFields && symbol.Kind == workspace.SymbolField {
				continue
			}
			key := parent + "/" + strconv.Itoa(int(symbol.Kind)) + ":" + symbol.Name
			names[key]++
			id := key + "#" + strconv.Itoa(names[key])
			score, match := 0, len(needle) == 0
			if !match {
				score, match = workspace.SymbolMatch(symbol.Name, needle)
			}
			if match {
				view.matches = append(view.matches, id)
				if score > bestScore {
					view.best, bestScore = id, score
				}
			}
			sub := nodes(symbol.Children, id)
			if len(sub) > 0 {
				view.expanded = append(view.expanded, id)
			}
			if match || !options.Narrow || len(sub) > 0 {
				view.entries[id] = symbol
				children = append(children, base.TreeItem{ID: id, Label: symbol.Name, Children: sub})
			}
		}
		return children
	}
	view.items = nodes(symbols, "")
	return view
}

func (w *workbench) showStructurePopup() {
	if b := w.active.Get(); b != nil {
		w.structurePopup = &structurePopup{invoker: core.FocusedRef(w.cx), tab: b, pane: w.pane.Get()}
		w.openDialog.Set(fileStructureID)
	}
}

func (w *workbench) fileStructureDialog(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	return base.Dialog{Animation: core.ModalNone, TestID: "file-structure", Label: tr.FileStructure(),
		Open: func() bool { return w.openDialog.Get() == fileStructureID }, NoCloseOnEscape: true,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				w.openDialog.Set("")
			}
		},
		OnClose: func() {
			popup := w.structurePopup
			w.structurePopup = nil
			if popup == nil {
				return
			}
			if popup.target != nil && w.active.Get() == popup.tab {
				w.jumpTo(popup.tab, *popup.target, true)
			} else if popup.invoker != nil {
				if _, mounted := popup.invoker.Frame(); mounted {
					popup.invoker.Focus()
					w.pane.Set(popup.pane)
				} else {
					w.focusActiveEditor()
				}
			} else {
				w.focusActiveEditor()
			}
		},
		LayerStyle:    core.Style{JustifyContent: core.JustifyStart},
		BackdropStyle: core.Style{Background: core.Transparent},
		PopupStyle:    core.Style{BorderWidth: 1, CornerRadius: 10, Overflow: core.Hidden},
		PopupStyleFunc: func() core.Style {
			p, window := cx.Palette(), cx.Env().Window()
			top := max(w.metrics().header, window.Height*.09)
			return core.Style{Width: core.Pt(max(0, min(540, window.Width-24))), Height: core.Pt(max(0, min(520, window.Height-top-18))),
				Margin: core.Edges{Top: top}, Background: p.Colors["popup"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{core.Func(func(cx *core.Scope) core.Node {
			tree := w.project.Get()
			if tree == nil || w.structurePopup == nil {
				return nil
			}
			return w.structureContent(cx, tree, w.structurePopup)
		})},
	}
}

func (w *workbench) structureContent(cx *core.Scope, tree *projectTree, popup *structurePopup) core.Node {
	tr, state := locales.For(cx), tree.structure
	ref := &state.ref
	label, testID := tr.Structure(), "structure-tree"
	query := core.NewSignal(cx, "")
	if popup != nil {
		ref = new(base.TreeRef)
		label, testID = tr.StructureSymbols(), "file-structure-tree"
	}
	var activeBuf *core.Memo[*buffer]
	if popup == nil && tree != nil {
		activeBuf = w.activeBufferFor(cx, tree)
	}
	currentBuf := func() *buffer {
		if activeBuf != nil {
			return activeBuf.Get()
		}
		return w.active.Get()
	}
	outline := core.NewMemo(cx, func() *fileOutline {
		b := currentBuf()
		if b == nil || popup != nil && b != popup.tab {
			return nil
		}
		result := b.outline.Get()
		if result != nil && result.path == b.path.Get() && result.language == b.fileType {
			return result
		}
		return nil
	})
	view := core.NewMemo(cx, func() *outlineView {
		o := outline.Get()
		if o == nil {
			return &outlineView{}
		}
		v := makeOutlineView(o.symbols, query.Get(), w.structurePreferences.Get())
		if popup == nil && len(v.items) > 0 {
			v.items = []base.TreeItem{{ID: ".", Label: filepath.Base(o.path), Children: v.items}}
			v.expanded = append(v.expanded, ".")
		}
		return &v
	})
	expanded := core.NewSignalFunc(cx, []string(nil), slices.Equal[[]string])
	selected := core.NewSignal(cx, "")
	var caretMode bool
	cx.Effect(func() {
		v := view.Get()
		expanded.Set(v.expanded)
		if popup != nil {
			selected.Set(v.best)
			if v.best != "" {
				cx.Post(func() { ref.RevealItem(v.best) })
			}
		} else {
			s := selected.GetUntracked()
			if _, ok := v.entries[s]; !ok && s != "." {
				selected.Set("")
			}
		}
	})
	if popup == nil {
		cx.Effect(func() {
			o := outline.Get()
			if o == nil || !w.structurePreferences.Get().FromSource {
				return
			}
			b := currentBuf()
			if b == nil {
				return
			}
			p := b.caret.Get()
			v := view.Get()
			current := ""
			var choose func([]base.TreeItem)
			choose = func(items []base.TreeItem) {
				for _, item := range items {
					s, ok := v.entries[item.ID]
					if ok && comparePosition(editor.Position(s.Start), p) <= 0 && comparePosition(p, editor.Position(s.End)) <= 0 {
						current = item.ID
						choose(item.Children)
						return
					}
					// The file root and Go receiver methods can contain nodes
					// whose ranges fall outside their parent declaration.
					choose(item.Children)
				}
			}
			choose(v.items)
			if current != "" && current != selected.GetUntracked() {
				caretMode = true
				selected.Set(current)
				caretMode = false
				cx.Post(func() { ref.RevealItem(current) })
			}
		})
	}
	jump := func(id string, focus bool) {
		o := outline.Get()
		b := w.active.Get()
		symbol, ok := view.Get().entries[id]
		if !ok || o == nil || b == nil || b.version.Get() != o.version || w.project.Get() != tree {
			return
		}
		at := editor.Position(symbol.NameAt)
		if popup != nil {
			popup.target = &at
			w.openDialog.Set("")
		} else if focus {
			w.jumpTo(b, at, true)
		} else {
			w.revealEditorPosition(b, at, true)
		}
	}
	options := iconButton(cx, "structure.view-options", tr.StructureViewOptions, icons.Filter, 24, nil)
	pref := w.structurePreferences
	optionsMenu := popupButton(options, func() []desktop.MenuItem {
		o := pref.Get()
		toggle := func(label string, on bool, update func(*structureOptions)) desktop.MenuItem {
			return desktop.MenuItem{Label: label, Checkable: true, Checked: on, OnSelect: func() {
				w.storeSetting(pref.Update(func(o structureOptions) structureOptions { update(&o); return o }))
			}}
		}
		items := []desktop.MenuItem{
			toggle(tr.SortAlphabetically(), o.Alphabetical, func(o *structureOptions) { o.Alphabetical = !o.Alphabetical }),
			toggle(tr.SortByVisibility(), o.ByVisibility, func(o *structureOptions) { o.ByVisibility = !o.ByVisibility }),
			{Separator: true},
			toggle(tr.ShowStructureFields(), o.ShowFields, func(o *structureOptions) { o.ShowFields = !o.ShowFields }),
			toggle(tr.ShowNonPublic(), o.ShowPrivate, func(o *structureOptions) { o.ShowPrivate = !o.ShowPrivate }),
		}
		if popup != nil {
			items = append(items, toggle(tr.NarrowStructure(), o.Narrow, func(o *structureOptions) { o.Narrow = !o.Narrow }))
		}
		return items
	})
	header := []core.Node{
		core.Text{Content: label, Style: core.Style{FontWeight: ui.Semibold}, StyleFunc: func() core.Style { return w.textStyle(bodySize) }},
		core.View{Style: fill}, optionsMenu,
	}
	var filter core.Node
	if popup != nil {
		header[0] = core.Text{Content: tr.FileStructure(), Style: core.Style{FontWeight: ui.Semibold}, StyleFunc: func() core.Style { return w.textStyle(bodySize) }}
		composing := core.NewSignal(cx, false)
		focused := core.NewSignal(cx, false)
		advance := func(direction int) {
			ids := view.Get().matches
			if len(ids) == 0 {
				return
			}
			index := slices.Index(ids, selected.Get())
			if index < 0 && direction < 0 {
				index = 0
			}
			id := ids[(index+direction+len(ids))%len(ids)]
			selected.Set(id)
			ref.RevealItem(id)
		}
		cx.Effect(func() {
			if composing.Get() {
				return
			}
			cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() {
				if query.Get() != "" {
					query.Set("")
					return
				}
				w.openDialog.Set("")
			})
			if focused.Get() {
				cx.OnKeyWith("down", core.KeyOptions{When: core.KeyAlways}, func() { advance(1) })
				cx.OnKeyWith("up", core.KeyOptions{When: core.KeyAlways}, func() { advance(-1) })
			}
		})
		filter = core.View{Style: core.Style{Gap: 6, Padding: core.Symmetric(8, 10), Borders: core.Edges{Bottom: 1}},
			StyleFunc: func() core.Style { return core.Style{BorderColor: cx.Palette().Colors["line"]} },
			Children: []core.Node{
				ui.Input{TestID: "file-structure.query", Label: tr.FilterSymbols(), Placeholder: tr.FilterSymbols(), AutoFocus: true, NoAutoCorrect: true,
					Value: query.Get, OnChange: query.Set, OnFocus: func() { focused.Set(true) }, OnBlur: func() { focused.Set(false); composing.Set(false) },
					OnCompositionChange: func(c core.Composition) { composing.Set(c.Composing) },
					SubmitBehavior:      core.SubmitBehaviorSubmit, OnSubmit: func(string) {
						if !composing.Get() {
							jump(selected.Get(), true)
						}
					}},
				core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: []core.Node{
					ui.Checkbox{Text: tr.ShowStructureFields(), Checked: func() bool { return pref.Get().ShowFields }, OnChange: func(on bool) {
						w.storeSetting(pref.Update(func(o structureOptions) structureOptions { o.ShowFields = on; return o }))
					}},
					ui.Checkbox{Text: tr.ShowNonPublic(), Checked: func() bool { return pref.Get().ShowPrivate }, OnChange: func(on bool) {
						w.storeSetting(pref.Update(func(o structureOptions) structureOptions { o.ShowPrivate = on; return o }))
					}},
				}},
			}}
	} else {
		menu := iconButton(cx, "structure.options", tr.StructureOptions, icons.Sliders, 24, nil)
		header = append(header, popupButton(menu, func() []desktop.MenuItem {
			o := pref.Get()
			return []desktop.MenuItem{
				{Label: tr.StructureExpandAll(), OnSelect: func() { expanded.Set(view.Get().expanded) }},
				{Label: tr.StructureCollapseAll(), OnSelect: func() { expanded.Set([]string{"."}) }},
				{Separator: true},
				{Label: tr.AutoscrollFromSource(), Checkable: true, Checked: o.FromSource, OnSelect: func() {
					w.storeSetting(pref.Update(func(o structureOptions) structureOptions { o.FromSource = !o.FromSource; return o }))
				}},
				{Label: tr.AutoscrollToSource(), Checkable: true, Checked: o.ToSource, OnSelect: func() {
					w.storeSetting(pref.Update(func(o structureOptions) structureOptions { o.ToSource = !o.ToSource; return o }))
				}},
			}
		}), w.dockControls(cx, tree, structurePaneID, "structure.hide", tr.HideStructure))
	}
	headerView := core.View{TestID: "structure-header", Style: row.Merge(core.Style{Gap: 3, Padding: core.Symmetric(0, 10)}),
		StyleFunc: func() core.Style {
			s := core.Style{Height: core.Pt(w.metrics().header)}
			if popup != nil {
				p := cx.Palette()
				s.Background = p.Background
				s.Shadows = []core.BoxShadow{ui.Inner(0, -1, 0, p.Colors["popupBorder"])}
			}
			return s
		}, Children: header}
	return core.View{TestID: "structure-content", Style: fill.Merge(core.Style{Overflow: core.Hidden}),
		Children: []core.Node{
			headerView,
			filter,
			base.Tree{TestID: testID, Label: label, Ref: ref, Style: fill, EstimatedSize: w.metrics().row,
				Items: func() []base.TreeItem { return view.Get().items }, Expanded: expanded.Get, OnExpandedChange: expanded.Set,
				Selected: func() *string {
					id := selected.Get()
					if id == "" {
						return nil
					}
					return &id
				},
				OnSelectedChange: func(id string) {
					selected.Set(id)
					if popup == nil && !caretMode && w.structurePreferences.Get().ToSource {
						jump(id, false)
					}
				},
				OnAction:  func(id string) { jump(id, true) },
				Empty:     core.Text{Content: tr.NoStructure(), Style: core.Style{Padding: core.Symmetric(6, 8)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				ListStyle: core.Style{Padding: core.Symmetric(0, 4)},
				ItemStyleFunc: func() core.Style {
					p := cx.Palette()
					bg := p.Colors["inactiveRow"]
					if popup != nil || w.pane.Get() == "structure" {
						bg = p.Selection
					}
					return core.Style{Height: core.Pt(w.metrics().row), CornerRadius: 4, Hover: &core.Style{Background: p.Colors["treeHover"]},
						AriaSelected: &core.Style{Background: bg}}
				},
				Row: func(cx *core.Scope, info base.TreeRow) core.Node {
					return core.Dynamic(func(cx *core.Scope) core.Node {
						entry := info.Entry()
						if entry.ID == "" {
							return nil
						}
						icon := outlineIcon(view.Get().entries[entry.ID].Kind)
						var arrow core.Node = core.View{Style: core.Style{Width: core.Pt(16)}}
						if entry.Folder {
							arrow = base.Button{NoFocus: true, Label: tr.ToggleFolder(), Expanded: info.Expanded,
								Style:   center.Merge(core.Style{Width: core.Pt(16), Height: core.Pt(20)}),
								OnPress: func(core.PressEvent) { info.TakeKeys(); info.Toggle() },
								Children: []core.Node{icons.ViewOf(func() icons.Name {
									if info.Expanded() {
										return icons.ChevronDown
									}
									return icons.ChevronRight
								}, 12, role(cx, "secondary"))}}
						}
						return core.View{Style: row.Merge(core.Style{Gap: 4}), StyleFunc: func() core.Style {
							return core.Style{Padding: core.Edges{Left: core.Points(entry.Depth) * w.treeIndent(14)}}
						},
							Children: []core.Node{arrow, icons.View(icon, 14, role(cx, "secondary")),
								core.Text{Content: entry.Label, MaxLines: 1, Style: fill, StyleFunc: func() core.Style { return w.textStyle(bodySize) }}}}
					})
				},
			},
		}}
}

func outlineIcon(kind workspace.SymbolKind) glyph {
	switch kind {
	case workspace.SymbolType:
		return icons.Class
	case workspace.SymbolFunction, workspace.SymbolMethod:
		return icons.Function
	case workspace.SymbolField:
		return icons.Field
	case workspace.SymbolVariable, workspace.SymbolConstant:
		return icons.Variable
	case workspace.SymbolHeading:
		return icons.Heading
	default:
		return icons.FileCode
	}
}
