package workbench

import (
	"cmp"
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/gols"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/spelling"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type selectionMatchState struct {
	selection editor.Selection
	query     string
}

type hoverQuickFix struct {
	title string
	apply func()
}

type hoverDiagnosticItem struct {
	diagnostic editor.Diagnostic
	quickFix   *hoverQuickFix
}

func hoverDiagnosticItemsEqual(a, b []hoverDiagnosticItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].diagnostic.Range != b[i].diagnostic.Range ||
			a[i].diagnostic.Severity != b[i].diagnostic.Severity ||
			a[i].diagnostic.Message != b[i].diagnostic.Message ||
			a[i].diagnostic.Source != b[i].diagnostic.Source ||
			a[i].diagnostic.Code != b[i].diagnostic.Code {
			return false
		}
		if (a[i].quickFix == nil) != (b[i].quickFix == nil) {
			return false
		}
		if a[i].quickFix != nil && a[i].quickFix.title != b[i].quickFix.title {
			return false
		}
	}
	return true
}

func positionInDiagnosticRange(pos editor.Position, rng editor.Range) bool {
	if comparePosition(pos, rng.Start) < 0 {
		return false
	}
	if rng.Start == rng.End {
		return pos.Line == rng.Start.Line && pos.Column == rng.Start.Column
	}
	return comparePosition(pos, rng.End) <= 0
}

func diagnosticsAtHover(event editor.HoverEvent, all func() []editor.Diagnostic) []editor.Diagnostic {
	raw := event.Diagnostics
	if len(raw) == 0 && all != nil {
		for _, d := range all() {
			if positionInDiagnosticRange(event.Position, d.Range) {
				raw = append(raw, d)
			}
		}
	}
	if len(raw) == 0 {
		return nil
	}
	out := slices.Clone(raw)
	slices.SortStableFunc(out, func(a, b editor.Diagnostic) int {
		if c := cmp.Compare(a.Severity, b.Severity); c != 0 {
			return c
		}
		if c := comparePosition(a.Range.Start, b.Range.Start); c != 0 {
			return c
		}
		return strings.Compare(a.Message, b.Message)
	})
	dedup := out[:0]
	for _, d := range out {
		if strings.TrimSpace(d.Message) == "" {
			continue
		}
		dup := false
		for _, prev := range dedup {
			if prev.Range == d.Range && prev.Severity == d.Severity && prev.Message == d.Message {
				dup = true
				break
			}
		}
		if !dup {
			dedup = append(dedup, d)
		}
	}
	return dedup
}

func formatDiagnosticSource(d editor.Diagnostic) string {
	source := strings.TrimSpace(d.Source)
	code := strings.TrimSpace(d.Code)
	switch {
	case source != "" && code != "":
		if strings.Contains(source, code) {
			return source
		}
		return source + " (" + code + ")"
	case source != "":
		return source
	default:
		return code
	}
}

func (b *buffer) textIndex() workspace.TextIndex {
	v := b.version.GetUntracked()
	if b.cachedIndexVersion != v || b.cachedIndex.Text != b.text {
		b.cachedIndex = workspace.IndexText(b.text)
		b.cachedIndexVersion = v
	}
	return b.cachedIndex
}

func (w *workbench) editorInsight(cx *core.Scope, tab *buffer, e *editor.Editor) core.Node {
	prefs := w.codeEditingPreferences.Get
	usages := core.NewSignalFunc(cx, []gols.Range(nil), slices.Equal)
	visibleLines := core.NewMemo(cx, func() [2]int {
		tab.viewChanged.Get()
		r := tab.ref.VisibleRange()
		return [2]int{r.Start.Line, r.End.Line}
	})
	decorate := e.Decorations
	e.Decorations = func() []editor.Decoration {
		marks := decorate()
		if !prefs().HideUsages {
			for _, span := range usages.Get() {
				marks = append(marks, editor.Decoration{
					Range: editor.Range{Start: editor.Position(gols.WorkbenchPosition(span.Start)), End: editor.Position(gols.WorkbenchPosition(span.End))},
					Style: core.Style{Background: role(cx, "matchingBracket")()},
				})
			}
		}
		if w.markdownPreferences.Get().DisableSelectionMatches || tab.find.open.Get() || tab.markdown != nil && tab.markdown.mode.Get() != markdownEditor {
			return marks
		}
		match := tab.selectionMatch.Get()
		if match.query == "" {
			return marks
		}
		visibleLines.Get()
		return selectionOccurrenceMarks(cx, tab.ref.VisibleRange(), tab.textIndex(), match.selection, match.query, marks)
	}
	isGo := goFile(tab.path.GetUntracked())
	isUnifiedLSP := !isGo && w.usesUnifiedLSP(w.project.Get(), tab)
	isActive := core.NewMemo(cx, func() bool { return w.active.Get() == tab })
	if isGo && !e.ReadOnly {
		cx.Effect(func() {
			if len(usages.GetUntracked()) > 0 {
				usages.Set(nil)
			}
			if prefs().HideUsages || !tab.editorFocus.Get() || !isActive.Get() || w.openDialog.Get() != "" {
				return
			}
			position := tab.caret.Get()
			tab.version.Get()
			if tab.selectionMatch.Get().query != "" || tab.ref.SelectedText() != "" {
				return
			}
			ctx := cx.Context()
			cx.AfterFunc(200*time.Millisecond, func() {
				editorGoLookup(cx, w, tab, ctx, func(client *gols.Client, ctx context.Context, path string) ([]gols.Range, error) {
					return client.DocumentHighlights(ctx, path, workspace.Position(position))
				}, usages.Set)
			})
		})
	}
	placement := core.NewSignal(cx, core.Bounds{})
	hoverDiags := core.NewSignalFunc(cx, []hoverDiagnosticItem(nil), hoverDiagnosticItemsEqual)
	documentation := core.NewSignalFunc(cx, newDocumentationHistory(), documentationHistoryEqual)
	overlayHovered := core.NewSignal(cx, false)
	var hoverEndRequest uint64
	var cancel context.CancelFunc
	clear := func() {
		hoverEndRequest++
		if cancel != nil {
			cancel()
			cancel = nil
		}
		hoverDiags.Set(nil)
		documentation.Set(newDocumentationHistory())
	}
	scheduleClose := func() {
		hoverEndRequest++
		request := hoverEndRequest
		cx.AfterFunc(150*time.Millisecond, func() {
			if request == hoverEndRequest && !overlayHovered.Get() {
				clear()
			}
		})
	}
	cx.Effect(func() {
		tab.version.Get()
		w.openDialog.Get()
		isActive.Get()
		if tree := w.project.Get(); tree != nil {
			tree.docPopup.Get()
		}
		prefs()
		if session := w.goDebugSession(); session != nil {
			session.stopped.Get()
			w.currentDebuggerDataViewPreferences()
		}
		clear()
	})
	// Close editor hover when Cmd/Ctrl navigation modifier is pressed unless pointer is inside the hover card.
	modHeld := core.NewMemo(cx, func() bool { return core.KeyHeld(cx, "mod") })
	cx.Effect(func() {
		if modHeld.Get() && !overlayHovered.GetUntracked() {
			clear()
		}
	})
	cx.Cleanup(clear)
	e.OnHoverEnd = scheduleClose
	e.OnHover = func(event editor.HoverEvent) {
		clear()
		overlayHovered.Set(false)
		if isDefinitionHoverModifier(cx.Env().OS(), event.Modifiers) || core.Untracked(cx, func() bool { return core.KeyHeld(cx, "mod") }) {
			return
		}
		if session := w.goDebugSession(); session != nil && session.stopped.Get() != nil &&
			w.currentDebuggerDataViewPreferences().ValueTooltip && !event.Modifiers.Control && !event.Modifiers.Platform {
			return
		}
		tree := w.project.Get()
		if w.active.Get() != tab || w.openDialog.Get() != "" || (tree != nil && tree.docPopup.Get() != nil) {
			return
		}
		diags := diagnosticsAtHover(event, e.Diagnostics)
		hasPluginHover := w.hasPluginHoverProviders(tab.fileType)
		wantDoc := !prefs().HideHover && ((tree != nil && event.Range.Start != event.Range.End && (isGo || isUnifiedLSP || w.hoverDocProvider != nil)) || hasPluginHover)
		if len(diags) == 0 && !wantDoc {
			return
		}
		anchor := event.PageBounds
		if anchor.Size.Width == 0 && anchor.Size.Height == 0 && len(diags) > 0 {
			if boxes := tab.ref.RangeBounds(diags[0].Range); len(boxes) > 0 {
				anchor = boxes[0].Page
			}
		}
		ctx, stop := context.WithCancel(cx.Context())
		cancel = stop
		// NSGo reports hover after the pointer has rested for 150 ms.
		delay := time.Duration(max(0, prefs().hoverDelay()-150)) * time.Millisecond
		cx.AfterFunc(delay, func() {
			if ctx.Err() != nil || w.active.Get() != tab || w.openDialog.Get() != "" {
				return
			}
			if core.Untracked(cx, func() bool { return core.KeyHeld(cx, "mod") }) {
				return
			}
			version := tab.version.Get()
			if len(diags) > 0 {
				items := make([]hoverDiagnosticItem, len(diags))
				for i, d := range diags {
					items[i] = hoverDiagnosticItem{diagnostic: d}
				}
				placement.Set(anchor)
				hoverDiags.Set(items)
				if !e.ReadOnly {
					for i, d := range diags {
						if d.Severity == editor.SeverityHint {
							continue
						}
						w.lookupHoverQuickFix(cx, ctx, tree, tab, isGo, isUnifiedLSP, version, d, func(fix *hoverQuickFix) {
							if ctx.Err() != nil || fix == nil {
								return
							}
							hoverDiags.Update(func(cur []hoverDiagnosticItem) []hoverDiagnosticItem {
								if i >= len(cur) || cur[i].diagnostic.Range != d.Range || cur[i].diagnostic.Message != d.Message {
									return cur
								}
								next := slices.Clone(cur)
								next[i].quickFix = fix
								return next
							})
						})
					}
				}
			}
			if !wantDoc {
				return
			}
			if w.hoverDocProvider != nil {
				if entry, ok := w.hoverDocProvider(tab.path.Get(), tab.fileType, event.Position); ok && entry.content != "" {
					placement.Set(anchor)
					documentation.Set(newDocumentationHistory().push(entry))
				}
				return
			}
			path := bufferPluginPath(tab)
			lang := tab.fileType
			text := tab.text
			pluginHovers := w.matchingPluginHoverProviders(lang)
			hoverReq := pluginapi.HoverProviderRequest{
				Path:       filepath.ToSlash(path),
				LanguageID: lang,
				Version:    version,
				Line:       event.Position.Line,
				Column:     event.Position.Column,
				Text:       text,
			}
			staleHover := func() bool {
				return ctx.Err() != nil || w.disposed || w.project.Get() != tree || w.active.Get() != tab || tab.version.Get() != version || w.openDialog.Get() != ""
			}
			applyHoverEntry := func(entry documentationEntry, pluginRange *editor.Range) {
				if staleHover() || entry.content == "" {
					return
				}
				box := anchor
				if box.Size.Width == 0 && box.Size.Height == 0 && pluginRange != nil {
					if boxes := tab.ref.RangeBounds(*pluginRange); len(boxes) > 0 {
						box = boxes[0].Page
					}
				}
				placement.Set(box)
				documentation.Set(newDocumentationHistory().push(entry))
			}

			if isUnifiedLSP && tree != nil && tree.trusted.Get() && tree.tools != nil && w.active.Get() == tab && w.openDialog.Get() == "" {
				uri := w.lspDocumentURI(tree, path)
				snaps := w.lspSnapshotsForLanguage(tree, lang)
				go func() {
					reqCtx, reqCancel := context.WithTimeout(ctx, 10*time.Second)
					defer reqCancel()
					entry, _ := w.lookupLSPDocumentation(reqCtx, tree, snaps, uri, path, lang, version, event.Position)
					pluginMD, pluginRange, pluginHandled := invokePluginHoverProviders(reqCtx, cx, false, staleHover, pluginHovers, hoverReq)
					if pluginHandled {
						entry.content = mergeHoverMarkdown(entry.content, pluginMD)
						if entry.path == "" {
							entry.path = path
						}
						if entry.language == "" {
							entry.language = editorLanguage(lang)
						}
					}
					if entry.content == "" || ctx.Err() != nil {
						return
					}
					cx.Post(func() {
						applyHoverEntry(entry, pluginRange)
					})
				}()
				return
			}
			if isGo && len(pluginHovers) == 0 {
				editorGoLookup(cx, w, tab, ctx, func(client *gols.Client, ctx context.Context, path string) (documentationEntry, error) {
					return lookupDocumentation(client, ctx, path, workspace.Position(event.Position))
				}, func(entry documentationEntry) {
					if entry.content != "" {
						placement.Set(anchor)
						documentation.Set(newDocumentationHistory().push(entry))
					}
				})
				return
			}
			if isGo && len(pluginHovers) > 0 && tree != nil && tree.trusted.Get() && tree.tools != nil {
				session, snapshot := w.startGoSession(tree), w.goDocuments(tree)
				go func() {
					reqCtx, reqCancel := context.WithTimeout(ctx, 10*time.Second)
					defer reqCancel()
					var entry documentationEntry
					if client, err := session.wait(reqCtx); err == nil && snapshot.sync(reqCtx, client) == nil {
						if goEntry, goErr := lookupDocumentation(client, reqCtx, path, workspace.Position(event.Position)); goErr == nil {
							entry = goEntry
						}
					}
					pluginMD, pluginRange, pluginHandled := invokePluginHoverProviders(reqCtx, cx, false, staleHover, pluginHovers, hoverReq)
					if pluginHandled {
						entry.content = mergeHoverMarkdown(entry.content, pluginMD)
						if entry.path == "" {
							entry.path = path
						}
						if entry.language == "" {
							entry.language = editorLanguage(lang)
						}
					}
					if entry.content == "" || ctx.Err() != nil {
						return
					}
					cx.Post(func() {
						applyHoverEntry(entry, pluginRange)
					})
				}()
				return
			}
			// Fallback hover path: display plugin hover cards even when no LSP/gopls is active.
			if len(pluginHovers) > 0 {
				go func() {
					reqCtx, reqCancel := context.WithTimeout(ctx, 10*time.Second)
					defer reqCancel()
					pluginMD, pluginRange, pluginHandled := invokePluginHoverProviders(reqCtx, cx, false, staleHover, pluginHovers, hoverReq)
					if !pluginHandled || pluginMD == "" || ctx.Err() != nil {
						return
					}
					entry := documentationEntry{
						content:  pluginMD,
						path:     path,
						language: editorLanguage(lang),
					}
					cx.Post(func() {
						applyHoverEntry(entry, pluginRange)
					})
				}()
			}
		})
	}
	hasDoc := func() bool {
		_, ok := documentation.Get().current()
		return ok
	}
	return core.Show{When: func() bool { return len(hoverDiags.Get()) > 0 || hasDoc() }, Then: func(cx *core.Scope) core.Node {
		tr := locales.For(cx)
		return core.Overlay{TestID: "editor.quickDocumentation", Role: core.RoleRegion, LabelFunc: tr.SettingsQuickDocumentation,
			AnchorBounds: placement.Get, Placement: core.PlaceTop, Align: core.AlignStart,
			Offset: 8, Margin: 8, PointerEvents: core.PointerEventsAuto, OnCancel: clear,
			OnMouseEnter: func(core.MouseEvent) {
				hoverEndRequest++
				overlayHovered.Set(true)
			},
			OnMouseLeave: func(core.MouseEvent) {
				overlayHovered.Set(false)
				scheduleClose()
			},
			Style: core.Style{MaxWidth: core.Pt(580), MaxHeight: core.Pt(380), CornerRadius: 8, BorderWidth: 1, Overflow: core.Hidden},
			StyleFunc: func() core.Style {
				s := documentationSurface(cx)
				if hasDoc() {
					s.MinWidth = core.Pt(280)
				}
				return s
			},
			Children: []core.Node{
				core.Show{When: func() bool { return len(hoverDiags.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
					return w.hoverDiagnosticsSection(cx, tab, e.ReadOnly, hoverDiags.Get, hasDoc, clear)
				}},
				core.Show{When: hasDoc, Then: func(cx *core.Scope) core.Node {
					return w.documentationContent(cx, w.project.Get(), documentation, clear, false)
				}},
			},
		}
	}}
}

func (w *workbench) lookupHoverQuickFix(
	cx *core.Scope,
	ctx context.Context,
	tree *projectTree,
	tab *buffer,
	isGo, isUnifiedLSP bool,
	version uint64,
	d editor.Diagnostic,
	apply func(*hoverQuickFix),
) {
	if w.hoverQuickFixProvider != nil && tab != nil {
		if fix, ok := w.hoverQuickFixProvider(tab.path.Get(), tab.fileType, d); ok && fix != nil {
			apply(fix)
			return
		}
	}
	if strings.EqualFold(d.Source, "spelling") && tab != nil && tab.spelling != nil {
		report := tab.spelling.Get()
		if report.text == tab.text {
			at := workspace.IndexText(tab.text).Offset(workspace.Position(d.Range.Start))
			for _, typo := range report.typos {
				if typo.Start >= 0 && typo.Start <= at && at <= typo.End && typo.End <= len(tab.text) && tab.text[typo.Start:typo.End] == typo.Word {
					found := typo
					tr := locales.For(cx)
					title := tr.SpellingChangeTo()
					if found.Kind == spelling.Name {
						title = tr.SpellingRenameTo()
					}
					apply(&hoverQuickFix{
						title: title,
						apply: func() {
							if w.project.Get() == tree && w.active.Get() == tab && tab.version.Get() == version {
								w.showSpellingSuggestions(tab, found, version)
							}
						},
					})
					return
				}
			}
		}
	}
	if tree == nil || tab == nil || tree.tools == nil || !tree.trusted.Get() {
		return
	}
	if isUnifiedLSP {
		path := tab.path.Get()
		lang := tab.fileType
		uri := w.lspDocumentURI(tree, path)
		snaps := w.lspSnapshotsForLanguage(tree, lang)
		diags := w.lspDiagnosticsForRange(tree, tab, d.Range)
		lspRange := lsp.Range{
			Start: lsp.Position{Line: d.Range.Start.Line, Character: d.Range.Start.Column},
			End:   lsp.Position{Line: d.Range.End.Line, Character: d.Range.End.Column},
		}
		go func() {
			reqCtx, reqCancel := context.WithTimeout(ctx, 5*time.Second)
			defer reqCancel()
			if syncLSPSnapshots(reqCtx, tree.lsp.router, snaps) != nil {
				return
			}
			actions, err := tree.lsp.router.CodeActionWithKinds(reqCtx, uri, lang, version, lspRange, diags, []string{"quickfix"})
			if err != nil || len(actions) == 0 || ctx.Err() != nil {
				return
			}
			var chosen *lsp.CodeAction
			for i := range actions {
				if actions[i].Title != "" && actions[i].Edit != nil {
					chosen = &actions[i]
					break
				}
			}
			if chosen == nil {
				return
			}
			act := *chosen
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree || w.active.Get() != tab || tab.version.Get() != version {
					return
				}
				apply(&hoverQuickFix{
					title: act.Title,
					apply: func() {
						if w.project.Get() == tree && w.active.Get() == tab && tab.version.Get() == version {
							w.applyLSPCodeAction(tree, tab, act)
						}
					},
				})
			})
		}()
		return
	}
	if isGo {
		lookup := w.goIntentionLookup(tab, d.Range)
		editorGoLookup(cx, w, tab, ctx, lookup, func(actions []gols.CodeAction) {
			for _, action := range actions {
				if action.Title != "" && strings.HasPrefix(action.Kind, "quickfix") {
					act := action
					apply(&hoverQuickFix{
						title: act.Title,
						apply: func() {
							if w.project.Get() == tree && w.active.Get() == tab && tab.version.Get() == version {
								w.applyGoIntention(tree, tab, act)
							}
						},
					})
					return
				}
			}
		})
	}
}

func (w *workbench) hoverDiagnosticsSection(
	cx *core.Scope,
	tab *buffer,
	readOnly bool,
	items func() []hoverDiagnosticItem,
	hasDoc func() bool,
	close func(),
) core.Node {
	tr := locales.For(cx)
	shortcutText := func() string {
		binding := w.primaryShortcut(w.actions.byID(goIntentionsID))
		if binding == "" {
			return ""
		}
		return cx.KeyLabel(binding)
	}
	linkButton := func(testID, label, shortcut string, onPress func()) core.Node {
		children := []core.Node{
			core.Text{
				Content: label,
				Style:   core.Style{FontFamily: uiFont, FontSize: bodySize, LineHeight: bodySize * 1.4},
			},
		}
		if shortcut != "" {
			children = append(children, core.Text{
				Content:   shortcut,
				Style:     core.Style{FontFamily: uiFont, FontSize: labelSize, LineHeight: bodySize * 1.4},
				StyleFunc: func() core.Style { return core.Style{Color: role(cx, "textMuted")()} },
			})
		}
		return base.Button{
			TestID:  testID,
			Label:   label,
			NoFocus: true,
			Style:   row.Merge(core.Style{Gap: 4, Padding: core.Edges{}, AlignItems: core.AlignBaseline, Cursor: core.CursorPointer}),
			StyleFunc: func() core.Style {
				linkColor := role(cx, "link")()
				return core.Style{
					Color: linkColor,
					Hover: &core.Style{
						Color:          linkColor,
						TextDecoration: core.TextDecorationUnderline,
					},
				}
			},
			OnPress:  func(core.PressEvent) { onPress() },
			Children: children,
		}
	}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		list := items()
		if len(list) == 0 {
			return nil
		}
		showSource := !w.codeEditingPreferences.Get().HideDiagnosticSourceOnHover
		rows := make([]core.Node, 0, len(list))
		for idx, item := range list {
			d := item.diagnostic
			sevIcon := icons.Info
			sevColor := "info"
			switch d.Severity {
			case editor.SeverityError:
				sevIcon = icons.Error
				sevColor = "danger"
			case editor.SeverityWarning:
				sevIcon = icons.Warning
				sevColor = "warning"
			}
			bodyChildren := []core.Node{
				core.Text{
					TestID:  "editor.hover.diagnostic.message",
					Content: d.Message,
					Style: core.Style{
						FontFamily: uiFont,
						FontSize:   bodySize,
						LineHeight: bodySize * 1.4,
					},
					StyleFunc: func() core.Style { return core.Style{Color: role(cx, "strong")()} },
				},
			}
			if showSource {
				if src := formatDiagnosticSource(d); src != "" {
					bodyChildren = append(bodyChildren, core.Text{
						TestID:    "editor.hover.diagnostic.source",
						Content:   src,
						Style:     core.Style{FontFamily: uiFont, FontSize: labelSize, LineHeight: labelSize * 1.35},
						StyleFunc: func() core.Style { return core.Style{Color: role(cx, "textMuted")()} },
					})
				}
			}
			var actionNodes []core.Node
			if item.quickFix != nil && !readOnly {
				fix := item.quickFix
				actionNodes = append(actionNodes, linkButton("editor.hover.diagnostic.quickfix", fix.title, "", func() {
					close()
					tab.ref.Focus()
					fix.apply()
				}))
			}
			if !readOnly {
				diagStart := d.Range.Start
				actionNodes = append(actionNodes, linkButton("editor.hover.diagnostic.more-actions", tr.WelcomeMoreActions()+"…", shortcutText(), func() {
					close()
					tab.ref.SetSelections([]editor.Selection{{Anchor: diagStart, Head: diagStart}})
					tab.caret.Set(diagStart)
					tab.ref.Focus()
					w.runAction(goIntentionsID)
				}))
			}
			if len(actionNodes) > 0 {
				bodyChildren = append(bodyChildren, core.View{
					TestID:   "editor.hover.diagnostic.actions",
					Style:    row.Merge(core.Style{Wrap: core.Wrap, Gap: 12, AlignItems: core.AlignBaseline}),
					Children: actionNodes,
				})
			}
			rowStyle := row.Merge(core.Style{Gap: 8, AlignItems: core.AlignStart})
			if idx > 0 {
				rowStyle.Margin.Top = 8
				rowStyle.Padding.Top = 8
				rowStyle.Borders.Top = 1
			}
			rows = append(rows, core.View{
				TestID: "editor.hover.diagnostic",
				Style:  rowStyle,
				StyleFunc: func() core.Style {
					if idx == 0 {
						return core.Style{}
					}
					return core.Style{BorderColor: cx.Palette().Colors["popupBorder"]}
				},
				Children: []core.Node{
					core.View{
						Style:    core.Style{Width: core.Pt(16), Padding: core.Edges{Top: 1}, FlexShrink: core.NoShrink},
						Children: []core.Node{icons.View(sevIcon, 16, role(cx, sevColor))},
					},
					core.View{
						Style:    core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 4},
						Children: bodyChildren,
					},
				},
			})
		}
		return core.View{
			TestID: "editor.hover.diagnostics",
			Style:  core.Style{Padding: core.Symmetric(10, 14), FlexShrink: core.NoShrink},
			StyleFunc: func() core.Style {
				if !hasDoc() {
					return core.Style{}
				}
				return core.Style{
					Borders:     core.Edges{Bottom: 1},
					BorderColor: cx.Palette().Colors["popupBorder"],
				}
			},
			Children: rows,
		}
	})
}

func selectionOccurrenceMarks(cx *core.Scope, visible editor.Range, index workspace.TextIndex,
	selection editor.Selection, query string, marks []editor.Decoration) []editor.Decoration {
	start, end := index.Offset(workspace.Position(visible.Start)), index.Offset(workspace.Position(visible.End))
	a, b := index.Offset(workspace.Position(selection.Anchor)), index.Offset(workspace.Position(selection.Head))
	selectedStart, selectedEnd := min(a, b), max(a, b)
	style := core.Style{Background: markdownSelectionColor(cx)}
	var found []editor.Decoration
	for start < end {
		at := strings.Index(index.Text[start:end], query)
		if at < 0 {
			break
		}
		from := start + at
		start = from + len(query)
		if from < selectedEnd && selectedStart < start {
			continue
		}
		found = append(found, editor.Decoration{Style: style,
			Range: editor.Range{Start: editor.Position(index.Position(from)), End: editor.Position(index.Position(start))}})
		if len(found) == 500 {
			break
		}
	}
	return append(marks, found...)
}

func plainHoverDocumentation(value string) string {
	lines := strings.Split(value, "\n")
	lines = slices.DeleteFunc(lines, func(line string) bool { return strings.HasPrefix(strings.TrimSpace(line), "```") })
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func editorGoLookup[T any](cx *core.Scope, w *workbench, tab *buffer, ctx context.Context,
	lookup func(*gols.Client, context.Context, string) (T, error), apply func(T)) {
	tree := w.project.Get()
	if ctx.Err() != nil || tree == nil || tree.tools == nil {
		return
	}
	version, path := tab.version.Get(), tab.path.Get()
	session, snapshot := w.startGoSession(tree), w.goDocuments(tree)
	go func() {
		request, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		client, err := session.wait(request)
		if err != nil || snapshot.sync(request, client) != nil {
			return
		}
		value, err := lookup(client, request, path)
		if err != nil || request.Err() != nil {
			return
		}
		cx.Post(func() {
			if ctx.Err() == nil && w.project.Get() == tree && tree.goService.Get() == session && w.active.Get() == tab &&
				tab.path.Get() == path && tab.version.Get() == version {
				apply(value)
			}
		})
	}()
}
