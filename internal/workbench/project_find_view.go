package workbench

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) projectFindDialog(cx *core.Scope) core.Node {
	isOpen := func() bool { return w.openDialog.Get() == findInFilesID }
	return base.Dialog{Animation: core.ModalNone, TestID: "project-find", LabelFunc: func() string { return w.projectFindTitle(locales.For(cx)) },
		Open: isOpen, NoCloseOnEscape: true, NoCloseOnBackdropPress: true,
		OnCancel: func() {
			if find := w.projectFind; find != nil && !find.composing.Get() {
				w.dismissProjectFind(nil)
			}
		},
		OnClose: func() {
			find := w.projectFind
			if find == nil {
				return
			}
			w.projectFind = nil
			if find.invoker != nil {
				if _, mounted := find.invoker.Frame(); mounted {
					find.invoker.Focus()
					w.pane.Set(find.pane)
				} else if find.onClose == nil {
					w.focusActiveEditor()
				}
			} else if find.onClose == nil {
				w.focusActiveEditor()
			}
			if find.onClose != nil {
				find.onClose()
			}
		},
		Before: []core.Node{core.View{TestID: "project-find.backdrop", NoFocus: true,
			Style: core.Style{Position: core.Absolute, Top: core.Pt(0), Bottom: core.Pt(0), Left: core.Pt(0), Right: core.Pt(0)},
			OnPress: func(core.PressEvent) {
				if find := w.projectFind; find != nil && !find.pinned.Get() {
					w.dismissProjectFind(nil)
				}
			}}},
		LayerStyle: core.Style{JustifyContent: core.JustifyStart},
		PopupStyle: core.Style{BorderWidth: 1, CornerRadius: 10, Overflow: core.Hidden},
		PopupStyleFunc: func() core.Style {
			p, window := cx.Palette(), cx.Env().Window()
			top := max(w.metrics().header, window.Height*.09)
			return core.Style{Width: core.Pt(min(820, max(0, window.Width-24))),
				Height: core.Pt(min(650, max(0, window.Height-top-18))),
				Margin: core.Edges{Top: top}, Background: p.Colors["popup"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{withPopupMenu(func(cx *core.Scope) core.Node {
			if w.projectFind == nil {
				return nil
			}
			return w.projectFindContent(cx, w.projectFind)
		})},
	}
}

func (w *workbench) projectFindTitle(tr locales.Messages) string {
	if find := w.projectFind; find != nil && find.results.replacement != nil {
		return tr.ReplaceInFilesTitle()
	}
	return tr.FindInFilesTitle()
}

func (w *workbench) projectFindContent(cx *core.Scope, find *projectFind) core.Node {
	tr := locales.For(cx)
	w.watchProjectFind(cx, find)
	query, result := find.query, find.results
	update := func(fn func(*workspace.TextQuery)) {
		current := query.Get()
		fn(&current)
		query.Set(current)
	}
	toggleCase := func() { update(func(q *workspace.TextQuery) { q.Case = !q.Case }) }
	toggleWords := func() { update(func(q *workspace.TextQuery) { q.Words = !q.Words }) }
	toggleRegex := func() { update(func(q *workspace.TextQuery) { q.Regex = !q.Regex }) }
	setQuery := func(text string) { update(func(q *workspace.TextQuery) { q.Text = text }) }
	activate := func(hit workspace.TextHit) { w.dismissProjectFind(func() { w.openTextHit(find.project, hit) }) }
	openSelected := func() {
		if hit, ok := result.selectedHit(); ok {
			activate(hit)
		}
	}
	rep := result.replacement
	doReplace := func(all bool) {
		w.requestProjectReplace(find.project, result, all, func() {
			if all && !find.pinned.Get() && w.projectFind == find {
				w.dismissProjectFind(nil)
			}
		})
	}
	advance := func(dir int) {
		count := len(result.rows.Get())
		if count == 0 {
			return
		}
		i, _ := result.selection.Cursor().(int)
		i = (i + dir + count) % count
		result.selection.Set(i)
		find.listRef.ScrollToIndex(i, false)
	}
	previewFocused := core.NewSignal(cx, false)
	queryFocused := core.NewSignal(cx, false)
	replaceFocused := core.NewSignal(cx, false)
	cx.Effect(func() {
		if find.composing.Get() || previewFocused.Get() {
			return
		}
		key := func(chord string, run func()) { cx.OnKeyWith(chord, core.KeyOptions{When: core.KeyAlways}, run) }
		key("escape", func() { w.dismissProjectFind(nil) })
		key("mod+enter", func() { w.exportProjectFind(find) })
		key("f4", openSelected)
		key("alt+c", toggleCase)
		key("alt+w", toggleWords)
		key("alt+x", toggleRegex)
		key("alt+p", func() { find.scope.Set(findProject) })
		key("alt+m", func() { find.scope.Set(findModule) })
		key("alt+d", func() { find.scope.Set(findDirectory) })
		key("alt+s", func() { find.scope.Set(findNamed) })
		key("alt+b", func() { find.newTab.Set(!find.newTab.Get()) })
		key("alt+k", func() { find.maskEnabled.Set(!find.maskEnabled.Get()) })
		key("mod+g", func() { advance(1) })
		key("mod+shift+g", func() { advance(-1) })
		if rep != nil {
			key("shift+alt+enter", func() { doReplace(true) })
			key("alt+a", func() { doReplace(true) })
			key("shift+enter", openSelected)
		}
		if replaceFocused.Get() {
			key("alt+down", func() { fieldMenu(cx, &find.replaceRef, w.searchHistoryItems(true, rep.text.Set)) })
		}
		if queryFocused.Get() {
			key("alt+down", func() { fieldMenu(cx, &find.queryRef, w.searchHistoryItems(false, setQuery)) })
			if !strings.Contains(query.Get().Text, "\n") {
				key("down", func() { advance(1) })
				key("up", func() { advance(-1) })
			}
		}
	})
	selectedButton := func(id, label string, glyph glyph, selected func() bool, action func()) base.Button {
		b := iconButton(cx, "project-find."+id, func() string { return label }, glyph, 24, action)
		b.Selected = selected
		b.StyleFunc = func() core.Style {
			return hoverStyle(cx).Merge(core.Style{AriaSelected: &core.Style{Background: cx.Palette().Selection}})
		}
		return b
	}
	contextFilter := selectedButton("context", tr.SearchScopeMenu(), icons.Filter,
		func() bool { return query.Get().Context != workspace.SearchAnywhere }, nil)
	contextMenu := popupButton(contextFilter, func() []desktop.MenuItem {
		return searchContextItems(tr, query.Get().Context, func(scope workspace.SearchContext) {
			update(func(q *workspace.TextQuery) { q.Context = scope })
			find.queryRef.Focus()
		})
	})
	caption := core.Text{Content: w.projectFindTitle(tr), MaxLines: 1,
		Style: core.Style{FontWeight: ui.Semibold}, StyleFunc: func() core.Style { return w.textStyle(bodySize) }}
	count := core.Text{TestID: "project-find.count", LiveRegion: core.LiveRegionPolite,
		ContentFunc: func() string { return findResultCount(tr, result) }, MaxLines: 1,
		StyleFunc: func() core.Style { return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().TextMuted}) }}
	header := core.View{Style: row.Merge(core.Style{Gap: 6, Wrap: core.Wrap, Padding: core.Symmetric(6, 10)}),
		StyleFunc: func() core.Style {
			return core.Style{Background: cx.Palette().Background}
		}, Children: []core.Node{
			caption, count, core.View{Style: fill},
			ui.Checkbox{Text: tr.FileMask(), Checked: find.maskEnabled.Get, OnChange: find.maskEnabled.Set},
			ui.Input{TestID: "project-find.mask", Label: tr.FileMask(), NoAutoCorrect: true,
				Value: find.mask.Get, OnChange: func(value string) {
					cx.Batch(func() { find.mask.Set(value); find.maskEnabled.Set(true) })
				},
				OnCompositionChange: func(c core.Composition) { find.composing.Set(c.Composing) },
				Style:               core.Style{Width: core.Pt(145), Height: core.Pt(24), FlexShrink: core.Shrink(1), MinWidth: core.Pt(60)}},
			contextMenu,
			selectedButton("pin", tr.PinWindow(), icons.Pin, find.pinned.Get, func() { find.pinned.Set(!find.pinned.Get()) }),
			iconButton(cx, "project-find.close", tr.Close, icons.Close, 24, func() { w.dismissProjectFind(nil) }),
		}}
	field := core.View{Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(5, 10)}), Children: []core.Node{
		ui.Input{Ref: &find.queryRef, TestID: "project-find.query", Label: tr.TextToFind(), Placeholder: tr.FindText(), Role: core.RoleSearchField,
			AutoFocus: true, Value: func() string { return query.Get().Text }, OnChange: setQuery, NoAutoCorrect: true, MaxLength: 10000,
			OnFocus: func() { queryFocused.Set(true) }, OnBlur: func() { queryFocused.Set(false); find.composing.Set(false) },
			OnCompositionChange: func(c core.Composition) { find.composing.Set(c.Composing) },
			Multiline:           true, HideIndicator: true, SubmitBehavior: core.SubmitBehaviorSubmit,
			OnSubmit: func(string) {
				if !find.composing.Get() {
					if rep == nil {
						openSelected()
					} else {
						doReplace(false)
					}
				}
			}, Style: fill,
			StyleFunc: func() core.Style {
				lines := min(3, strings.Count(query.Get().Text, "\n")+1)
				return w.textStyle(bodySize).Merge(core.Style{Height: core.Pt(w.metrics().control + 16*core.Points(lines-1)), Padding: core.Symmetric(4, 8)})
			}},
		selectedButton("case", tr.MatchCase(), icons.MatchCase, func() bool { return query.Get().Case }, func() { toggleCase(); find.queryRef.Focus() }),
		selectedButton("words", tr.WholeWords(), icons.WholeWord, func() bool { return query.Get().Words }, func() { toggleWords(); find.queryRef.Focus() }),
		selectedButton("regex", tr.RegularExpression(), icons.Regex, func() bool { return query.Get().Regex }, func() { toggleRegex(); find.queryRef.Focus() }),
	}}
	exportVariant := ui.ButtonPrimary
	if rep != nil {
		exportVariant = ui.ButtonOutline
	}
	footer := []core.Node{
		ui.Checkbox{Text: tr.FindNewTab(), Checked: find.newTab.Get, OnChange: find.newTab.Set},
		core.View{Style: fill},
		ui.Button{TestID: "project-find.export", Text: tr.OpenInFindWindow(), Variant: exportVariant,
			Disabled: func() bool {
				return query.Get().Text == "" || result.message.Get() != "" || rep != nil && rep.run.Get() != nil
			},
			OnPress: func() { w.exportProjectFind(find) }},
	}
	children := []core.Node{header, field}
	if rep != nil {
		replaceField := ui.Input{
			Ref: &find.replaceRef, TestID: "project-find.replacement", Label: tr.ReplaceWith(), Placeholder: tr.ReplaceText(),
			Value: rep.text.Get, OnChange: rep.text.Set, NoAutoCorrect: true, MaxLength: 10000,
			OnFocus: func() { replaceFocused.Set(true) }, OnBlur: func() { replaceFocused.Set(false); find.composing.Set(false) },
			OnCompositionChange: func(c core.Composition) { find.composing.Set(c.Composing) },
			Multiline:           true, HideIndicator: true, SubmitBehavior: core.SubmitBehaviorSubmit,
			OnSubmit: func(string) {
				if !find.composing.Get() {
					doReplace(false)
				}
			}, Style: fill,
			StyleFunc: func() core.Style {
				lines := min(3, strings.Count(rep.text.Get(), "\n")+1)
				return w.textStyle(bodySize).Merge(core.Style{Height: core.Pt(w.metrics().control + 16*core.Points(lines-1)), Padding: core.Symmetric(4, 8)})
			},
		}
		children = append(children, core.View{Style: row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(5, 10)}), Children: []core.Node{
			replaceField, selectedButton("preserve-case", tr.PreserveCase(), icons.PreserveCase, rep.preserve.Get, func() {
				rep.preserve.Set(!rep.preserve.Get())
				find.replaceRef.Focus()
			}),
			core.View{Style: core.Style{Width: core.Pt(52)}},
		}})
		footer = append(footer, w.projectReplaceControls(cx, result, "project-find", doReplace)...)
	}
	children = append(children, w.projectFindScope(cx, find),
		w.findResultsBody(cx, find.project, result, &find.listRef, activate, previewFocused.Set, false),
		core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap, Padding: core.Symmetric(6, 10), Borders: core.Edges{Top: 1}}),
			StyleFunc: func() core.Style { return core.Style{BorderColor: cx.Palette().Colors["line"]} },
			Children:  footer})
	return core.View{Style: fill, Children: children}
}

func (w *workbench) projectFindScope(cx *core.Scope, find *projectFind) core.Node {
	tr := locales.For(cx)
	labels := []string{tr.InProject(), tr.SearchModule(), tr.SearchDirectory(), tr.SearchNamedScope()}
	var tabs []core.Node
	for i, label := range labels {
		value := findScope(i)
		tabs = append(tabs, w.findTab(cx, label, func() bool { return find.scope.Get() == value }, func() { find.scope.Set(value) }))
	}
	return core.View{Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(5, 10), Wrap: core.Wrap, Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style { return core.Style{BorderColor: cx.Palette().Colors["line"]} },
		Children: []core.Node{
			core.View{Role: core.RoleTabList, Label: tr.SearchScope(), Style: row.Merge(core.Style{Gap: 3}), Children: tabs},
			core.Dynamic(func(*core.Scope) core.Node {
				switch find.scope.Get() {
				case findDirectory:
					return core.View{Style: row.Merge(fill).Merge(core.Style{Gap: 4, MinWidth: core.Pt(160)}), Children: []core.Node{
						ui.Input{TestID: "project-find.directory", Label: tr.SearchDirectory(), Placeholder: tr.SearchDirectory(),
							Value: find.directory.Get, OnChange: find.directory.Set, NoAutoCorrect: true, Style: fill.Merge(core.Style{Height: core.Pt(26)})},
						iconButton(cx, "project-find.browse", tr.BrowseDirectory, icons.OpenFolder, 24, func() {
							cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.BrowseDirectory()}, func(dirs []core.Directory, err error) {
								if w.projectFind == find && err == nil && len(dirs) > 0 {
									find.directory.Set(relativeSearchDirectory(find.project.root.Path, dirs[0].Path))
								}
							})
						}),
					}}
				case findModule:
					return ui.Select[string]{TestID: "project-find.module", Label: tr.SearchModule(), Value: find.module.Get, OnChange: find.module.Set,
						Style: core.Style{Height: core.Pt(26)}, OptionsFunc: func() []ui.Option[string] {
							var options []ui.Option[string]
							for _, dir := range find.modules.Get() {
								name := filepath.Base(dir)
								if dir == "." {
									name = filepath.Base(find.project.root.Path)
								}
								options = append(options, ui.Option[string]{Value: dir, Label: name})
							}
							return options
						}}
				case findNamed:
					return ui.Select[namedFindScope]{TestID: "project-find.named", Label: tr.SearchNamedScope(), Value: find.named.Get, OnChange: find.named.Set,
						Style: core.Style{Height: core.Pt(26)}, Options: []ui.Option[namedFindScope]{
							{Value: findProjectFiles, Label: tr.SearchProjectFiles()}, {Value: findProduction, Label: tr.SearchProductionFiles()},
							{Value: findTests, Label: tr.SearchTestFiles()}, {Value: findOpenFiles, Label: tr.SearchOpenFiles()},
							{Value: findRecentFiles, Label: tr.SearchRecentFiles()},
						}}
				default:
					return nil
				}
			}),
		}}
}

func (w *workbench) findTab(cx *core.Scope, label string, selected func() bool, run func()) core.Node {
	return base.Button{Role: core.RoleTab, Label: label, Selected: selected, OnPress: func(core.PressEvent) { run() },
		Style: center.Merge(core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1}),
		StyleFunc: func() core.Style {
			p := cx.Palette()
			s := hoverStyle(cx)
			s.BorderColor = core.Transparent
			if selected() {
				s.Background, s.BorderColor = p.Colors["tabFill"], p.Colors["tabEdge"]
			}
			return s
		}, Children: []core.Node{core.Text{Content: label, MaxLines: 1, StyleFunc: func() core.Style { return w.textStyle(labelSize) }}}}
}

func findResultCount(tr locales.Messages, r *findResults) string {
	if r.running.Get() {
		return tr.Searching()
	}
	rows := r.rows.Get()
	if len(rows) == 0 {
		return ""
	}
	files, last := 0, ""
	for _, row := range rows {
		if row.Path != last {
			files++
			last = row.Path
		}
	}
	count := fmt.Sprint(len(rows))
	if r.limited.Get() {
		count += "+"
	}
	return tr.SearchResultCount(count, fmt.Sprint(files))
}

func (w *workbench) findResultsBody(cx *core.Scope, tree *projectTree, results *findResults, ref *core.Ref,
	activate func(workspace.TextHit), previewFocus func(bool), dock bool) core.Node {
	tr := locales.For(cx)
	hitAt := func(index int) workspace.TextHit {
		rows := results.rows.Get()
		if index < 0 || index >= len(rows) {
			return workspace.TextHit{}
		}
		return rows[index]
	}
	resultsList := ui.List{
		Ref: ref, TestID: "find-matches", Label: tr.SearchMatches(), Count: func() int { return len(results.rows.Get()) },
		Selection: results.selection, EstimatedSize: w.metrics().row, Style: fill,
		OnActivate: func(i int) {
			if hit := hitAt(i); hit.Path != "" {
				activate(hit)
			}
		},
		RowLabel: func(i int) string {
			hit := hitAt(i)
			return fmt.Sprintf("%s %s:%d", strings.TrimSpace(hit.Line), filepath.Base(hit.Path), hit.Start.Line+1)
		},
		RowStyle: core.Style{Padding: core.Symmetric(0, 8), Gap: 8},
		Row: func(cx *core.Scope, rowIndex core.ListRow) core.Node {
			hit := func() workspace.TextHit { return hitAt(rowIndex.Index()) }
			view := core.View{TestID: "find-match-line", Style: row.Merge(fill).Merge(core.Style{Gap: 8}), Children: []core.Node{
				core.Text{ContentFunc: func() string { return strings.TrimSpace(hit().Line) },
					Style: fill.Merge(core.Style{FontFamily: codeFont}), MaxLines: 1,
					StyleFunc: func() core.Style {
						s := core.Style{Color: cx.Palette().Text, FontSize: bodySize}
						if rep := results.replacement; rep != nil && rep.excluded.Get()[hit()] {
							s.TextDecoration, s.Color = core.TextDecorationLineThrough, cx.Palette().TextMuted
						}
						return s
					}},
				core.Text{ContentFunc: func() string {
					row := hit()
					return fmt.Sprintf("%s:%d", filepath.ToSlash(row.Path), row.Start.Line+1)
				}, MaxLines: 1, Style: core.Style{FlexShrink: core.Shrink(1), MaxWidth: core.Pct(45)},
					StyleFunc: func() core.Style { return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().TextMuted}) }},
			}}
			if rep := results.replacement; rep != nil {
				view.OnContextMenu = func(e core.ContextMenuEvent) {
					label := tr.ExcludeMatch()
					if rep.excluded.Get()[hit()] {
						label = tr.IncludeMatch()
					}
					index := rowIndex.Index()
					showPopupMenu(cx, []desktop.MenuItem{{Label: label, OnSelect: func() { results.toggleFindExclusions(index) }}}, e.PagePosition, nil)
				}
			}
			return view
		},
		Empty: core.View{Style: fill.Merge(center).Merge(core.Style{Padding: core.All(12)}), Children: []core.Node{
			core.Text{LiveRegion: core.LiveRegionPolite, ContentFunc: func() string {
				if message := results.message.Get(); message != "" {
					return message
				}
				if results.running.Get() {
					return tr.Searching()
				}
				if results.query.Text == "" {
					return tr.TextToFind()
				}
				return tr.NoTextMatches()
			}, StyleFunc: func() core.Style { return w.textStyle(bodySize).Merge(core.Style{Color: cx.Palette().TextMuted}) }},
		}},
	}
	axis := base.Vertical
	if dock {
		axis = base.Horizontal
	}
	return base.ResizablePanelGroup{
		Axis: axis, Style: fill, HandleLabel: tr.ResizeFindPreview(),
		HandleStyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Colors["line"]} },
		Panels: []base.ResizablePanel{
			{Size: func() core.Points {
				if dock {
					return cx.Env().Window().Width / 2
				}
				return max(88, cx.Env().Window().Height/5)
			}, MinSize: 65, Children: []core.Node{resultsList}},
			{MinSize: 72, Visible: func() bool { return len(results.rows.Get()) > 0 },
				Children: []core.Node{w.findCodePreview(cx, tree, results, previewFocus)}},
		},
	}
}

type findPreview struct {
	text, errorMessage string
	path               string
}

func (w *workbench) findCodePreview(cx *core.Scope, tree *projectTree, results *findResults, focus func(bool)) core.Node {
	tr := locales.For(cx)
	path := core.NewMemo(cx, func() string { row, _ := results.selectedHit(); return row.Path })
	content := core.NewSignal(cx, (*findPreview)(nil))
	cx.Effect(func() {
		name := path.Get()
		content.Set(nil)
		if name == "" {
			return
		}
		for _, tab := range w.allTabs() {
			if name == tab.path.Get() {
				tab.version.Get()
				content.Set(&findPreview{text: tab.text, path: name})
				return
			}
		}
		ctx := cx.Context()
		go func() {
			doc, err := tree.root.OpenDocument(name)
			cx.Post(func() {
				if ctx.Err() != nil || tree != w.project.Get() {
					return
				}
				preview := &findPreview{path: name}
				if err != nil {
					preview.errorMessage = tr.OpenFileFailed(name, w.reason(err))
				} else {
					preview.text = doc.Text
				}
				content.Set(preview)
			})
		}()
	})
	return core.View{TestID: "find-preview", Role: core.RoleRegion, Label: tr.SearchPreview(),
		OnFocusIn: func() { focus(true) }, OnFocusOut: func() { focus(false) },
		Style: fill.Merge(core.Style{Overflow: core.Hidden}), Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Padding: core.Symmetric(4, 10), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["line"]}
				},
				Children: []core.Node{
					core.Text{ContentFunc: func() string { return filepath.ToSlash(path.Get()) }, MaxLines: 1,
						StyleFunc: func() core.Style { return w.textStyle(labelSize).Merge(core.Style{Color: cx.Palette().TextMuted}) }},
				}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				doc := content.Get()
				if doc == nil {
					return nil
				}
				if doc.errorMessage != "" {
					return core.Text{Content: doc.errorMessage}
				}
				if rep := results.replacement; rep != nil && rep.preview.Get() {
					return w.projectReplacePreview(cx, results, doc)
				}
				draftChanged := core.NewSignal(cx, false)
				ref := new(baseeditor.Ref)
				cx.Effect(func() {
					if row, ok := results.selectedHit(); ok && row.Path == doc.path {
						at := baseeditor.Position(row.Start)
						cx.Post(func() { ref.RevealPosition(at, true) })
					}
				})
				return editor.Editor{Ref: ref, TestID: "find-preview.editor", Label: tr.SearchPreview(), DefaultValue: doc.text,
					Language: filepath.Base(doc.path), FontFamily: codeFont, FontSize: bodySize, LineHeight: codeLine, Style: fill,
					NoHighlighting: len(doc.text) > 1<<20, NoFolding: len(doc.text) > 1<<20,
					OnChange: func(text string) { draftChanged.Set(text != doc.text) },
					Decorations: func() []baseeditor.Decoration {
						if draftChanged.Get() {
							return nil
						}
						rows := results.rows.Get()
						var spans []baseeditor.Decoration
						for _, row := range rows {
							if row.Path == doc.path {
								spans = append(spans, baseeditor.Decoration{Range: baseeditor.Range{Start: baseeditor.Position(row.Start), End: baseeditor.Position(row.End)},
									Style: core.Style{Background: cx.Palette().Colors["searchMatch"]}})
							}
						}
						return spans
					},
				}
			}),
		}}
}

func (w *workbench) findDockView(cx *core.Scope, tree *projectTree) core.Node {
	return w.findResultsDockView(cx, tree, tree.find, findPaneID, "find-tool-window", locales.For(cx).FindMenu())
}

func (w *workbench) usagesDockView(cx *core.Scope, tree *projectTree) core.Node {
	return w.findResultsDockView(cx, tree, tree.usages, usagesPaneID, "usages-tool-window", locales.For(cx).GoFindUsages())
}

func (w *workbench) findResultsDockView(cx *core.Scope, tree *projectTree, dock *findDock, paneID, testID, title string) core.Node {
	tr := locales.For(cx)
	hideTestID := "find-tool.hide"
	if paneID == usagesPaneID {
		hideTestID = "usages-tool-window.hide"
	}
	close := func(current *findResults) {
		tabs := dock.tabs.Get()
		i := slices.Index(tabs, current)
		if i < 0 {
			return
		}
		tabs = slices.Delete(slices.Clone(tabs), i, i+1)
		dock.tabs.Set(tabs)
		if len(tabs) == 0 {
			dock.active.Set(nil)
			w.removeDockButton(tree, paneID)
		} else if dock.active.Get() == current {
			dock.active.Set(tabs[min(i, len(tabs)-1)])
		}
	}
	return core.View{TestID: testID, Ref: &dock.ref, Role: core.RoleRegion, Label: title, Focusable: func() bool { return true }, Style: fill.Merge(core.Style{Overflow: core.Hidden}), StyleFunc: func() core.Style {
		return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
	}, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 8)}), Children: []core.Node{
			core.Text{Content: title, Style: core.Style{FontWeight: ui.Semibold}, StyleFunc: func() core.Style { return w.textStyle(bodySize) }},
			core.Scroll{Horizontal: true, HideIndicator: true, Style: fill, Children: []core.Node{
				core.View{Role: core.RoleTabList, Label: title, Style: row.Merge(core.Style{Gap: 4}), Children: []core.Node{
					core.Each(dock.tabs.Get, func(r *findResults) *findResults { return r }, func(cx *core.Scope, item func() *findResults, _ func() int) core.Node {
						r := item()
						return w.findTab(cx, strings.ReplaceAll(r.dockTitle, "\n", " ↵ "), func() bool { return dock.active.Get() == r }, func() { dock.active.Set(r) })
					}),
				}},
			}},
			core.Show{When: func() bool { return dock.active.Get() != nil }, Then: func(cx *core.Scope) core.Node {
				return core.Group{
					iconButton(cx, "find-tool.rerun", tr.RerunSearch, icons.Rerun, 24, func() {
						if r := dock.active.Get(); r != nil {
							r.reload.Update(func(n uint64) uint64 { return n + 1 })
						}
					}),
					iconButton(cx, "find-tool.close", tr.CloseFindTab, icons.Close, 24, func() { close(dock.active.Get()) }),
				}
			}},
			w.dockControls(cx, tree, paneID, hideTestID, tr.HideFindWindow),
		}},
		core.Show{When: func() bool { return dock.active.Get() == nil }, Then: func(cx *core.Scope) core.Node {
			if paneID == usagesPaneID {
				return core.View{TestID: "usages-tool.empty", Style: fill.Merge(center).Merge(core.Style{Gap: 8, Padding: core.All(16)}),
					Children: []core.Node{
						icons.View(icons.ToolUsages, 24, role(cx, "textMuted")),
						core.Text{ContentFunc: tr.NoMatchingSymbols, Style: core.Style{FontWeight: ui.Semibold}},
						core.Text{ContentFunc: func() string {
							return tr.UsagesEmptyHint(cx.KeyLabel(w.primaryShortcut(w.actions.byID(goFindUsagesID))))
						}, Style: core.Style{TextAlign: core.TextAlignCenter}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					}}
			}
			return core.View{TestID: "find-tool.empty", Style: fill.Merge(center).Merge(core.Style{Gap: 8, Padding: core.All(16)}),
				Children: []core.Node{
					icons.View(icons.Search, 24, role(cx, "textMuted")),
					core.Text{ContentFunc: tr.FindEmptyTitle, Style: core.Style{FontWeight: ui.Semibold}},
					core.Text{ContentFunc: func() string {
						return tr.FindEmptyHint(cx.KeyLabel(w.primaryShortcut(w.actions.byID(findInFilesID))))
					}, Style: core.Style{TextAlign: core.TextAlignCenter}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				}}
		}},
		core.Each(dock.tabs.Get, func(r *findResults) *findResults { return r }, func(cx *core.Scope, item func() *findResults, _ func() int) core.Node {
			r := item()
			w.watchFindDockTab(cx, tree, r)
			holder := core.NewHolder(cx, func(cx *core.Scope) core.Node {
				return core.View{
					Style: fill,
					Children: []core.Node{
						core.Dynamic(func(cx *core.Scope) core.Node {
							if r.usages != nil || r.endpointUsages != nil {
								return w.goUsagesResults(cx, tree, r)
							}
							return core.Group{
								w.findResultsBody(cx, tree, r, new(core.Ref), func(hit workspace.TextHit) { w.openTextHit(tree, hit) }, func(bool) {}, true),
								core.Group(w.findDockReplaceControls(cx, tree, r)),
							}
						}),
					},
				}
			})
			isActive := core.NewMemo(cx, func() bool { return dock.active.Get() == r })
			return core.Show{When: isActive.Get, Then: func(*core.Scope) core.Node { return holder.Place() }}
		}),
	}}
}

func (w *workbench) goUsagesResults(cx *core.Scope, tree *projectTree, results *findResults) core.Node {
	tr := locales.For(cx)
	return core.View{TestID: "usages.results", Style: fill, Children: []core.Node{
		core.Text{ContentFunc: func() string {
			if results.running.Get() {
				return tr.Searching()
			}
			return findResultCount(tr, results)
		}, Style: core.Style{Padding: core.Symmetric(4, 8)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		base.Tree{
			TestID: "usages.matches", Label: tr.GoFindUsages(), Style: fill, EstimatedSize: w.metrics().row,
			Items: func() []base.TreeItem {
				rows, _ := goUsagesTreeItems(results.rows.Get())
				return rows
			},
			Expanded: func() []string {
				state := results.usageExpanded.Get()
				if state.initialized {
					return state.ids
				}
				items, _ := goUsagesTreeItems(results.rows.Get())
				expanded := make([]string, 0, len(items))
				for _, item := range items {
					expanded = append(expanded, item.ID)
				}
				return expanded
			}, OnExpandedChange: func(ids []string) {
				results.usageExpanded.Set(usageExpansionState{ids: ids, initialized: true})
			},
			Selected: func() *string {
				id := results.usageSelected.Get()
				if id == "" {
					return nil
				}
				return &id
			}, OnSelectedChange: results.usageSelected.Set,
			OnAction: func(id string) {
				_, selected := goUsagesTreeItems(results.rows.Get())
				if hit, ok := selected[id]; ok {
					w.openTextHit(tree, hit)
				}
			},
			Empty: core.Text{
				ContentFunc: func() string {
					if message := results.message.Get(); message != "" {
						return message
					}
					if results.running.Get() {
						return tr.Searching()
					}
					symbol := ""
					if results.usages != nil {
						symbol = filepath.Base(results.usages.symbol)
					} else if results.endpointUsages != nil {
						symbol = results.endpointUsages.label
					}
					return tr.NoUsages(symbol)
				},
				Style: core.Style{Padding: core.Symmetric(6, 8)}, StyleFunc: ui.Colored(role(cx, "textMuted")),
			},
		},
	}}
}

func goUsagesTreeItems(hits []workspace.TextHit) ([]base.TreeItem, map[string]workspace.TextHit) {
	items := make([]base.TreeItem, 0, len(hits))
	selected := make(map[string]workspace.TextHit, len(hits))
	for i := 0; i < len(hits); {
		path := hits[i].Path
		group := base.TreeItem{ID: "file:" + path, Label: filepath.ToSlash(path)}
		for i < len(hits) && hits[i].Path == path {
			hit := hits[i]
			id := fmt.Sprintf("usage:%s:%d:%d", path, hit.Start.Line, hit.Start.Column)
			group.Children = append(group.Children, base.TreeItem{ID: id, Label: fmt.Sprintf("%s:%d  %s", filepath.Base(path), hit.Start.Line+1, strings.TrimSpace(hit.Line))})
			selected[id] = hit
			i++
		}
		items = append(items, group)
	}
	return items, selected
}
