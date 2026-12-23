package workbench

import (
	"cmp"
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type editorCompletion struct {
	position        editor.Position
	start           editor.Position
	version         uint64
	items           []editor.CompletionItem
	additionalEdits map[string][]editor.Edit
}

func (w *workbench) liveTemplateCompletion(b *buffer, request editor.CompletionRequest) {
	if w.active.Get() != b || b.composing.Get() || w.openDialog.Get() != "" {
		return
	}
	sequence, prefs, enabled := w.beginCompletion(b, request)
	if !enabled {
		return
	}
	items := w.liveTemplateCompletionItems(b, request)
	items = append(items, w.postfixCompletionItems(b, request)...)
	items = append(items, w.webCompletionItems(b, request)...)
	items = append(items, javaVariableNameCompletionItems(b, request)...)

	pluginProviders := w.matchingPluginCompletionProviders(b.fileType)
	if len(pluginProviders) == 0 {
		w.showCompletions(b, request, sequence, prefs, items)
		return
	}
	tree := w.project.Get()
	version := b.version.Get()
	from := completionQueryStartPosition(b.text, request)
	defaultRange := editor.Range{Start: from, End: request.Position}
	pluginReq := pluginapi.CompletionProviderRequest{
		Path:        filepath.ToSlash(bufferPluginPath(b)),
		LanguageID:  b.fileType,
		Version:     version,
		Line:        request.Position.Line,
		Column:      request.Position.Column,
		Query:       request.Query,
		TriggerKind: pluginCompletionTriggerKind(request.Trigger),
		TriggerChar: request.Character,
		Text:        b.text,
	}
	parentCtx := context.Background()
	if tree != nil {
		parentCtx = tree.ctx
	}
	stale := func() bool {
		return w.disposed || w.project.Get() != tree || w.active.Get() != b || b.version.Get() != version ||
			b.completionRequest != sequence || b.composing.Get() || w.openDialog.Get() != ""
	}
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 5*time.Second)
		defer cancel()
		pluginItems, pluginAddEdits := invokePluginCompletionProviders(ctx, w.cx, false, stale, pluginProviders, pluginReq, defaultRange)
		w.cx.Post(func() {
			if stale() {
				return
			}
			combined := make([]editor.CompletionItem, 0, len(pluginItems)+len(items))
			combined = append(combined, pluginItems...)
			combined = append(combined, items...)
			w.showCompletionsWithAdditional(b, request, sequence, prefs, combined, pluginAddEdits)
		})
	}()
}

func (w *workbench) beginCompletion(b *buffer, request editor.CompletionRequest) (uint64, completionPreferences, bool) {
	b.completionRequest++
	b.completion.Set(nil)
	prefs := w.completionPreferences.Get()
	if prefs.Manual && request.Trigger != editor.CompletionInvoked {
		return 0, prefs, false
	}
	return b.completionRequest, prefs, true
}

func (w *workbench) showCompletions(b *buffer, request editor.CompletionRequest, sequence uint64, prefs completionPreferences, items []editor.CompletionItem) {
	w.showCompletionsWithAdditional(b, request, sequence, prefs, items, nil)
}

func (w *workbench) showCompletionsWithAdditional(b *buffer, request editor.CompletionRequest, sequence uint64, prefs completionPreferences, items []editor.CompletionItem, additional map[string][]editor.Edit) {
	if b.completionRequest != sequence || w.completionPreferences.Get() != prefs ||
		b.caret.Get() != request.Position || !b.editorFocus.Get() || b.composing.Get() || w.openDialog.Get() != "" || w.settings != nil {
		return
	}
	items = slices.DeleteFunc(items, func(item editor.CompletionItem) bool {
		label := item.FilterText
		if label == "" {
			label = item.Label
		}
		return !completionMatches(label, request.Query, prefs)
	})
	if len(items) == 0 {
		return
	}
	sortCompletionItems(items, prefs.Alphabetical)
	if request.Trigger == editor.CompletionInvoked && len(items) == 1 && !prefs.KeepSingle {
		applyEditorCompletionWithAdditional(b, request.Position, items[0], prefs, "", additional[completionItemAdditionalKey(items[0])])
		return
	}
	start := completionQueryStartPosition(b.text, request)
	b.completion.Set(&editorCompletion{position: request.Position, start: start, version: b.version.Get(), items: items, additionalEdits: additional})
}

func completionQueryStartPosition(text string, request editor.CompletionRequest) editor.Position {
	if request.QueryStart >= 0 && request.Offset >= request.QueryStart && request.Offset <= len(text) {
		return editor.Position{
			Line:   request.Position.Line,
			Column: max(0, request.Position.Column-workspace.UTF16Len(text[request.QueryStart:request.Offset])),
		}
	}
	if request.Query != "" {
		return editor.Position{
			Line:   request.Position.Line,
			Column: max(0, request.Position.Column-workspace.UTF16Len(request.Query)),
		}
	}
	return editor.Position{
		Line:   request.Position.Line,
		Column: max(0, request.Position.Column-(request.Offset-request.QueryStart)),
	}
}

func completionMatches(label, query string, prefs completionPreferences) bool {
	if query == "" {
		return true
	}
	if !prefs.IgnoreCase && !prefs.MatchAll {
		want, _ := utf8.DecodeRuneInString(query)
		got, _ := utf8.DecodeRuneInString(label)
		if unicode.ToLower(want) == unicode.ToLower(got) && want != got {
			return false
		}
	}
	if prefs.IgnoreCase || !prefs.MatchAll {
		label, query = strings.ToLower(label), strings.ToLower(query)
	}
	for _, ch := range label {
		want, size := utf8.DecodeRuneInString(query)
		if ch == want {
			query = query[size:]
			if query == "" {
				return true
			}
		}
	}
	return false
}

func sortCompletionItems(items []editor.CompletionItem, alphabetically bool) {
	key := func(item editor.CompletionItem) string {
		if alphabetically || item.SortText == "" {
			return item.Label
		}
		return item.SortText
	}
	slices.SortStableFunc(items, func(a, b editor.CompletionItem) int {
		return cmp.Or(strings.Compare(strings.ToLower(key(a)), strings.ToLower(key(b))), strings.Compare(a.Label, b.Label))
	})
}

func applyEditorCompletion(b *buffer, position editor.Position, item editor.CompletionItem, prefs completionPreferences, typed string) {
	var addEdits []editor.Edit
	if cur := b.completion.GetUntracked(); cur != nil && len(cur.additionalEdits) > 0 {
		addEdits = cur.additionalEdits[completionItemAdditionalKey(item)]
	}
	applyEditorCompletionWithAdditional(b, position, item, prefs, typed, addEdits)
}

func applyEditorCompletionWithAdditional(b *buffer, position editor.Position, item editor.CompletionItem, prefs completionPreferences, typed string, addEdits []editor.Edit) {
	if templateID, ok := strings.CutPrefix(item.InsertText, postfixCompletionPrefix); ok && b.owner != nil {
		b.owner.expandPostfixCompletion(b, templateID, position)
		return
	}
	if item.Range == nil {
		return
	}
	if templateID, ok := strings.CutPrefix(item.InsertText, liveTemplateCompletionPrefix); ok && b.owner != nil {
		if template, exists := b.owner.liveTemplateByID(templateID); exists {
			b.owner.expandLiveTemplate(b, template, *item.Range, true, "")
			return
		}
	}
	index := workspace.IndexText(b.text)
	start, end := index.Offset(workspace.Position(item.Range.Start)), index.Offset(workspace.Position(item.Range.End))
	insert := item.InsertText
	if insert == "" {
		insert = item.Label
	}
	function := item.Kind == "function" || item.Kind == "method"
	inside := false
	if function && !prefs.NoParentheses && !strings.HasPrefix(b.text[end:], "(") {
		if !strings.HasSuffix(insert, "()") {
			insert += "()"
		}
		inside = !strings.Contains(item.Detail, "func()") && typed != "."
		if typed == "(" {
			typed = ""
		}
	}
	if position != b.caret.Get() {
		return
	}
	insertAt := len(insert)
	if inside {
		insertAt--
	}
	primaryEdit := editor.Edit{Range: *item.Range, Text: insert[:insertAt] + typed + insert[insertAt:]}
	allEdits := make([]editor.Edit, 0, 1+len(addEdits))
	allEdits = append(allEdits, primaryEdit)
	deltaBefore := 0
	for _, ae := range addEdits {
		aeStart := index.Offset(workspace.Position(ae.Range.Start))
		aeEnd := index.Offset(workspace.Position(ae.Range.End))
		if aeEnd <= start {
			deltaBefore += len(ae.Text) - (aeEnd - aeStart)
		}
		allEdits = append(allEdits, ae)
	}
	b.completion.Set(nil)
	b.ref.HideCompletions()
	b.ref.Edit(allEdits)
	caret := editor.Position(workspace.IndexText(b.text).Position(max(0, start+deltaBefore+insertAt+len(typed))))
	b.ref.SetSelections([]editor.Selection{{Anchor: caret, Head: caret}})
}

func (w *workbench) editorCompletionPopup(cx *core.Scope, b *buffer) core.Node {
	valid := func() bool {
		result := b.completion.Get()
		return result != nil && w.active.Get() == b && b.editorFocus.Get() && !b.composing.Get() &&
			b.version.Get() == result.version && b.caret.Get() == result.position && w.openDialog.Get() == ""
	}
	cx.Effect(func() {
		if !valid() && b.completion.Get() != nil {
			b.completion.Set(nil)
		}
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		result := b.completion.Get()
		if result == nil {
			return nil
		}
		return core.Func(func(cx *core.Scope) core.Node { return w.editorCompletionList(cx, b, result) })
	})
}

func (w *workbench) editorCompletionList(cx *core.Scope, b *buffer, result *editorCompletion) core.Node {
	tr := locales.For(cx)
	prefs := w.completionPreferences.Get
	initial := slices.Clone(result.items)
	items := core.NewMemoFunc(cx, func() []editor.CompletionItem {
		list := slices.Clone(initial)
		sortCompletionItems(list, prefs().Alphabetical)
		return list
	}, nil)
	const rowHeight = 24
	selected := core.NewSignal(cx, 0)
	var scroll core.Ref
	menuRef := new(core.Ref)
	rowRefs := newActiveRefTracker(cx)
	b.completionListbox.Set(menuRef)
	cx.Effect(func() {
		b.completionActive.Set(rowRefs.ref(strconv.Itoa(selected.Get())))
	})
	cx.Cleanup(func() {
		if b.completionListbox.GetUntracked() == menuRef {
			b.completionListbox.Set(nil)
			b.completionActive.Set(nil)
		}
	})
	scrollToSelection := func() {
		if size, ok := scroll.Bounds(); ok {
			scroll.ScrollTo(core.Point{Y: max(0, core.Points((selected.Get()+1)*rowHeight)-size.Size.Height)}, false)
		}
	}
	choose := func(i int, typed string) {
		if b.completion.Get() == result && b.version.Get() == result.version && b.caret.Get() == result.position {
			applyEditorCompletion(b, result.position, items.Get()[i], prefs(), typed)
		}
	}
	bind := func(key string, run func()) {
		cx.OnKeyWith(key, core.KeyOptions{When: core.KeyAlways, Repeat: true}, run)
	}
	bind("up", func() {
		selected.Update(func(i int) int { return (i + len(items.Get()) - 1) % len(items.Get()) })
		scrollToSelection()
	})
	bind("down", func() {
		selected.Update(func(i int) int { return (i + 1) % len(items.Get()) })
		scrollToSelection()
	})
	bind("enter", func() { choose(selected.Get(), "") })
	bind("tab", func() { choose(selected.Get(), "") })
	bind("escape", func() { b.completion.Set(nil); b.ref.HideCompletions(); b.ref.Focus() })
	doc := core.NewSignal(cx, "")
	cx.Effect(func() {
		p := prefs()
		item := items.Get()[selected.Get()]
		doc.Set("")
		if p.Documentation && item.Documentation != "" {
			cx.AfterFunc(p.docsDelay(), func() { doc.Set(item.Documentation) })
		}
	})
	keys := core.Show{When: func() bool { return prefs().CommitPunctuation }, Then: func(cx *core.Scope) core.Node {
		for _, commit := range []struct{ key, text string }{{"space", " "}, {".", "."}, {",", ","}} {
			cx.OnKeyWith(commit.key, core.KeyOptions{When: core.KeyAlways}, func() { choose(selected.Get(), commit.text) })
		}
		return nil
	}}
	sort := iconButton(cx, "editor.completion.sort", tr.EditorSortCompletion, icons.SortAlphabetically, 22, func() {
		w.storeSetting(w.completionPreferences.Update(func(p completionPreferences) completionPreferences {
			p.Alphabetical = !p.Alphabetical
			return p
		}))
		selected.Set(0)
		scroll.ScrollTo(core.Point{}, false)
	})
	sort.Selected = func() bool { return prefs().Alphabetical }
	sort.StyleFunc = func() core.Style {
		s := hoverStyle(cx)
		s.AriaSelected = &core.Style{Background: role(cx, "toolbarSelected")()}
		return s
	}
	sort.NoFocus = true
	return core.Overlay{Ref: menuRef, TestID: "editor.completion", Role: core.RoleMenu, LabelFunc: tr.EditorCompletionSuggestions,
		AnchorBounds: func() core.Bounds {
			b.viewChanged.Get()
			frame, _ := b.ref.CaretBounds()
			if spans := b.ref.RangeBounds(editor.Range{Start: result.start, End: result.position}); len(spans) > 0 {
				frame.Page.Origin.X = spans[len(spans)-1].Page.Origin.X
			}
			return frame.Page
		}, Placement: core.PlaceBottom, Align: core.AlignStart, Offset: 2, Margin: 6,
		OnCancel: func() { b.completion.Set(nil); b.ref.HideCompletions(); b.ref.Focus() },
		Children: []core.Node{keys,
			core.View{Style: row.Merge(core.Style{Gap: 4, AlignItems: core.AlignStart}), Children: []core.Node{
				core.View{Style: core.Style{MinWidth: core.Pt(220), MaxWidth: core.Pt(420), Padding: core.All(4), BorderWidth: 1, CornerRadius: 8},
					StyleFunc: func() core.Style { return editorSuggestionPopupStyle(cx) },
					Children: []core.Node{
						core.View{Style: row.Merge(core.Style{JustifyContent: core.JustifyEnd}), Children: []core.Node{sort}},
						core.List{
							Ref:           &scroll,
							Count:         func() int { return len(items.Get()) },
							EstimatedSize: rowHeight,
							Key: func(i int) any {
								list := items.Get()
								if i < 0 || i >= len(list) {
									return i
								}
								return list[i].Label + "\x00" + list[i].Detail
							},
							RowType: func(i int) any {
								list := items.Get()
								if i >= 0 && i < len(list) {
									if _, ok := completionSwatchColor(list[i]); ok {
										return "swatch"
									}
								}
								return "icon"
							},
							StyleFunc: func() core.Style {
								n := min(len(items.Get()), 10)
								return core.Style{Height: core.Pt(core.Points(max(1, n) * rowHeight))}
							},
							Row: func(cx *core.Scope, listRow core.ListRow) core.Node {
								get := func() editor.CompletionItem {
									list := items.Get()
									i := listRow.Index()
									if i < 0 || i >= len(list) {
										return editor.CompletionItem{}
									}
									return list[i]
								}
								isSelected := core.NewMemo(cx, func() bool { return selected.Get() == listRow.Index() })
								rowRef := new(core.Ref)
								rowRefs.bind(cx, func() string { return strconv.Itoa(listRow.Index()) }, rowRef)
								var leading core.Node
								if listRow.Type() == "swatch" {
									leading = core.View{
										TestID: "editor.completion.colorSwatch",
										Style:  core.Style{Width: core.Pt(12), Height: core.Pt(12), CornerRadius: 3, BorderWidth: 1, FlexShrink: core.NoShrink},
										StyleFunc: func() core.Style {
											swatch, _ := completionSwatchColor(get())
											return core.Style{Background: swatch, BorderColor: role(cx, "fieldBorder")()}
										},
									}
								} else {
									leading = icons.ViewOf(func() icons.Name { return completionItemGlyph(get().Kind) }, 14, nil)
								}
								return core.View{Ref: rowRef, Role: core.RoleMenuItem, NoFocus: true, Selected: isSelected.Get,
									OnMouseEnter: func(core.MouseEvent) { selected.Set(listRow.Index()) },
									OnPressDown:  func(core.PressEvent) { choose(listRow.Index(), "") },
									Style:        row.Merge(core.Style{Height: core.Pt(rowHeight), Padding: core.Symmetric(0, 8), Gap: 8, CornerRadius: 4}),
									StyleFunc: func() core.Style {
										if isSelected.Get() {
											return core.Style{Background: cx.Palette().Selection}
										}
										return core.Style{}
									},
									Children: []core.Node{
										leading,
										core.Text{ContentFunc: func() string { return get().Label }, MaxLines: 1, Style: core.Style{FontFamily: codeFont, FlexShrink: core.Shrink(1)}},
										core.View{Style: fill},
										core.Text{ContentFunc: func() string { return get().Detail }, MaxLines: 1,
											Style: core.Style{FlexShrink: core.Shrink(1)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
									}}
							},
						},
					}},
				core.Show{When: func() bool { return doc.Get() != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Scroll{TestID: "editor.completion.documentation", Style: core.Style{MaxWidth: core.Pt(320), MaxHeight: core.Pt(260),
						BorderWidth: 1, CornerRadius: 8}, StyleFunc: func() core.Style { return editorSuggestionPopupStyle(cx) },
						Children: []core.Node{core.View{Style: core.Style{Padding: core.All(10)}, Children: []core.Node{core.Text{ContentFunc: doc.Get}}}}}
				}},
			}},
		}}
}

func completionItemGlyph(kind editor.CompletionKind) icons.Name {
	switch kind {
	case "method", "function":
		return icons.Function
	case "field":
		return icons.Field
	case "variable", "constant":
		return icons.Variable
	case "struct", "interface":
		return icons.Class
	default:
		return icons.FileCode
	}
}

func editorSuggestionPopupStyle(cx *core.Scope) core.Style {
	palette := cx.Palette()
	return core.Style{Background: palette.Colors["raised"], BorderColor: palette.Colors["popupBorder"], Shadows: dialogShadows(palette)}
}
