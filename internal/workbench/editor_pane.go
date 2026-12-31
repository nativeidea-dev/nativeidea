package workbench

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/postfix"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) editorPane(cx *core.Scope, group *editorGroup) core.Node {
	bar := func(before bool) core.Node {
		return core.Show{When: func() bool {
			position := w.tabPlacement()
			return !w.focusedViewMode() && len(group.tabs.Get()) > 0 && position != tabsHidden &&
				before == (position == tabsTop || position == tabsLeft)
		}, Then: func(cx *core.Scope) core.Node {
			position := core.NewMemo(cx, w.tabPlacement)
			return core.Dynamic(func(cx *core.Scope) core.Node { return w.tabBar(cx, group, position.Get()) })
		}}
	}
	editorBody := core.View{Style: fill.Merge(core.Style{MinWidth: core.Pt(0)}), Children: []core.Node{
		core.Show{When: func() bool { return len(group.tabs.Get()) == 0 }, Then: func(cx *core.Scope) core.Node {
			return core.View{TestID: "empty-editor", Style: fill.Merge(core.Style{AlignItems: core.AlignCenter, Padding: core.All(16)}), Children: []core.Node{
				core.View{Style: core.Style{Height: core.Pct(34)}},
				core.Text{ContentFunc: func() string { return locales.OpenFileHint(cx) }, Style: core.Style{FontSize: 15, Color: core.ColorTextMuted}},
			}}
		}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			b := group.active.Get()
			if b == nil {
				return nil
			}
			return core.View{
				Style: fill,
				Children: []core.Node{
					notice(cx, "document-operation-error", b.message),
					core.Show{When: b.conflict.Get, Then: func(cx *core.Scope) core.Node { return w.conflictBanner(cx, b) }},
					b.content.Place(),
				},
			}
		}),
		core.Show{When: func() bool {
			b := group.warm.Get()
			return b != nil && b != group.active.Get()
		}, Then: func(cx *core.Scope) core.Node {
			b := group.warm.Get()
			return core.View{Style: core.Style{Display: core.DisplayNone}, Children: []core.Node{b.content.Place()}}
		}},
	}}
	return core.View{TestID: "editor-group", Style: fill, StyleFunc: func() core.Style {
		if position := w.tabPlacement(); position == tabsLeft || position == tabsRight {
			return core.Style{Direction: core.Row}
		}
		return core.Style{Direction: core.Column}
	}, OnFocusIn: func() {
		if target := w.focusTransfer; target != nil {
			if target.group == group {
				if target.input != nil || target.disk != nil && target.disk.Kind != workspace.TextFile {
					w.clearEditorFocusTransfer()
				}
			} else {
				return
			}
		}
		w.pane.Set("editor")
		if group != w.group.Get() && group.active.Get() != nil {
			w.activateTab(group.active.Get(), false)
		}
	}, Children: []core.Node{bar(true), editorBody, bar(false)}}
}

func (w *workbench) bufferEditor(cx *core.Scope, b *buffer) core.Node {
	if b.input != nil {
		return core.View{Ref: &b.viewerRef, Style: fill, Focusable: func() bool { return true },
			Children: []core.Node{b.input.view(cx, b)}}
	}
	return core.View{Style: fill, Children: []core.Node{
		w.gitConflictBanner(cx, b),
		w.fileBufferEditor(cx, b),
	}}
}

func (w *workbench) fileBufferEditor(cx *core.Scope, b *buffer) core.Node {
	if b.disk == nil {
		return w.textBufferEditor(cx, b)
	}
	switch b.disk.Kind {
	case workspace.ImageFile:
		return w.imageViewer(cx, b)
	case workspace.HexFile:
		return w.hexViewer(cx, b)
	}
	if b.markdown != nil {
		return w.markdownEditor(cx, b)
	}
	if b.svgPreview != nil {
		return w.svgPreviewEditor(cx, b)
	}
	if isJupyterNotebookFile(b.path.Get()) {
		return w.jupyterNotebookEditor(cx, b)
	}
	return w.textBufferEditor(cx, b)
}

func (b *buffer) clearSelectionMatch() {
	if b == nil {
		return
	}
	if b.selectionMatchStop != nil {
		b.selectionMatchStop()
		b.selectionMatchStop = nil
	}
	b.selectionMatchClearing = false
	if b.selectionMatch != nil && b.selectionMatch.GetUntracked() != (selectionMatchState{}) {
		b.selectionMatch.Set(selectionMatchState{})
	}
}

func (w *workbench) textBufferEditor(cx *core.Scope, b *buffer) core.Node {
	w.watchEditorFind(cx, b)
	w.watchEditorOutline(cx, b)
	w.watchSpelling(cx, b)
	if w.project.GetUntracked() != nil {
		w.watchHTTPBlocks(cx, b)
	}
	largeText := b.disk != nil && b.disk.LargeText()
	layout := core.Untracked(cx, w.currentEditorGeneral.Get).layout(b.path.GetUntracked())
	appearance := core.Untracked(cx, w.editorAppearancePreferences.Get)
	codeStyle := core.Untracked(cx, func() codeStylePreferences { return w.effectiveCodeStyle() })
	languageStyle := core.Untracked(cx, b.effectiveIndentStyle)
	font := core.Untracked(cx, w.currentEditorFont.Get)
	zoom := b.fontZoom
	if core.Untracked(cx, w.presentationMode.Get) {
		zoom += 6
	}
	fontSize, lineHeight := editorFontLayout(font, zoom)
	beyondEnd := -1
	if layout.BeyondEnd {
		beyondEnd = 0
	}
	conflicts := core.NewMemoFunc(cx, func() []baseeditor.Diagnostic {
		b.version.Get()
		return gitMarkerDiagnostics(cx, b.text)
	}, func(a, b []baseeditor.Diagnostic) bool {
		return len(a) == 0 && len(b) == 0
	})
	methodSeparators := w.editorMethodSeparators(cx, b)
	b.clearSelectionMatch()
	cx.Cleanup(func() {
		if b.selectionMatchStop != nil {
			b.selectionMatchStop()
			b.selectionMatchStop = nil
		}
		b.selectionMatchClearing = false
	})
	scheduleSelectionMatch := func(nextMatch selectionMatchState) {
		if nextMatch.query == "" && b.selectionMatchClearing && b.selectionMatchStop != nil {
			return
		}
		if b.selectionMatchStop != nil {
			b.selectionMatchStop()
			b.selectionMatchStop = nil
		}
		b.selectionMatchClearing = false
		if nextMatch == b.selectionMatch.GetUntracked() {
			return
		}
		version := b.version.GetUntracked()
		selRev := b.selectionRev.GetUntracked()
		b.selectionMatchClearing = nextMatch.query == ""
		cx.Run(func() {
			b.selectionMatchStop = cx.AfterFunc(selectionOccurrenceDebounce, func() {
				b.selectionMatchStop = nil
				b.selectionMatchClearing = false
				if w.disposed || cx.Disposed() {
					return
				}
				if nextMatch.query != "" {
					if b.version.GetUntracked() != version || b.selectionRev.GetUntracked() != selRev {
						return
					}
				} else if b.selectionRev.GetUntracked() != selRev {
					sels := b.ref.Selections()
					if len(sels) == 1 && sels[0].Anchor != sels[0].Head && markdownSelectionText(b.ref.SelectedText()) != "" {
						return
					}
				}
				b.selectionMatch.Set(nextMatch)
			})
		})
	}
	return core.View{Style: fill, Children: []core.Node{
		core.Show{When: func() bool { return isHTTPRequestFile(b.path.Get()) && w.bufferProjectTree(b) != nil }, Then: func(cx *core.Scope) core.Node {
			return w.httpToolbar(cx, w.bufferProjectTree(b), b)
		}},
		core.Show{When: func() bool { return workspace.IsGraphQLFile(b.path.Get()) && w.bufferProjectTree(b) != nil }, Then: func(cx *core.Scope) core.Node {
			return w.graphqlEditorToolbar(cx, w.bufferProjectTree(b), b)
		}},
		w.pluginEditorToolbars(cx, b),
		core.Show{When: func() bool { return isJavaClassFile(b.path.Get()) }, Then: func(cx *core.Scope) core.Node {
			tr := locales.For(cx)
			return core.View{
				TestID: "editor-decompiled-banner",
				Style: row.Merge(core.Style{
					Height: core.Pt(26), Padding: core.Symmetric(0, 12), Gap: 6,
					Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink,
				}),
				StyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["line"]}
				},
				Children: []core.Node{
					icons.View(icons.Lock, 12, role(cx, "textMuted")),
					core.Text{
						ContentFunc: tr.DecompiledClassBanner,
						Style:       core.Style{FontSize: labelSize, Color: core.ThemeColor("secondary")},
					},
				},
			}
		}},
		core.Show{When: b.find.open.Get, Then: func(cx *core.Scope) core.Node { return w.editorFindBar(cx, b) }},
		w.codeBreadcrumbs(cx, b, true),
		w.editorWithKeymap(b, editor.Editor{Ref: &b.ref, TestID: "document-editor", Label: locales.CodeEditor(cx), DefaultValue: b.text, Language: editorLanguage(b.fileType),
			TabSize: languageStyle.TabSize, HardTabs: languageStyle.UseTab,
			FontFamily: font.fontFamily(), FontSize: fontSize, LineHeight: lineHeight, Style: fill,
			SoftWrapFunc: func() bool { return w.currentEditorGeneral.Get().layout(b.path.Get()).Wrap }, ScrollBeyondLastLine: beyondEnd,
			NoLineNumbers: appearance.NoNumbers, Rulers: codeStyleRulers(codeStyle.General),
			ReadOnlyFunc: b.isReadOnly, NoHighlighting: largeText, NoFolding: largeText || len(b.text) > 1024*1024,
			OnContextMenu: func(event baseeditor.ContextMenuEvent) { w.showEditorComparisonMenu(cx, b, event.At) },
			Decorations: func() []baseeditor.Decoration {
				decorations := append(w.markdownSourceMatches(cx, b), w.editorFindDecorations(cx, b)...)
				decorations = append(decorations, w.debuggerDecorations(cx, b)...)
				decorations = append(decorations, w.editorTODOs(cx, b)...)
				decorations = append(decorations, w.graphqlSentDecorations(cx, b)...)
				decorations = append(decorations, w.coverageDecorations(cx, b)...)
				return append(decorations, methodSeparators()...)
			},
			OnLineNumberPress: func(line int) {
				if tree := w.project.Get(); tree != nil && goFile(b.path.Get()) {
					w.toggleGoBreakpointAt(tree, b.path.Get(), line)
					return
				}
				if b != w.active.Get() || !w.gutterIconPreferences.Get().shows(gutterRun) {
					return
				}
				for _, block := range b.httpBlocks.Get() {
					if block.Line == line {
						w.runHTTPRequests(b, false, line)
						return
					}
				}
				for _, endpoint := range w.graphqlConfigEndpoints(b) {
					if endpoint.Line == line && !w.project.Get().graphql.discovering.Get() && w.openDialog.Get() == "" {
						w.introspectGraphQL(b, endpoint.Name)
						return
					}
				}
			},
			Diagnostics: func() []baseeditor.Diagnostic {
				return slices.Concat(w.editorProblems(b), w.pluginProblemsForBuffer(b), w.graphqlDiagnostics(b), w.spellingDiagnostics(b), w.filteredInspectionsFor(w.bufferProjectTree(b), "merge-conflict-markers", conflicts.Get()))
			},
			OnChange: func(text string) {
				before := b.text
				b.clearSelectionMatch()
				b.graphqlSent.Set(nil)
				w.clearStatusMessage()
				w.editorChanged(b, text)
				w.liveTemplateDocumentChanged(b, before, text)
			},
			OnLayout: func(bounds core.Bounds) {
				prevSize := b.editorFrame.Size
				b.editorFrame = bounds
				if bounds.Size.Width > 0 && bounds.Size.Height > 0 && bounds.Size != prevSize {
					b.viewChanged.Update(func(n uint64) uint64 { return n + 1 })
				}
			},
			OnFoldChange: func([]baseeditor.FoldRange) {
				b.viewChanged.Update(func(n uint64) uint64 { return n + 1 })
			},
			OnSelectionChange: func(selections []baseeditor.Selection) {
				w.recordMacroSelection(b, selections)
				if b.markdown != nil {
					b.markdown.updateSourceSelection(&b.ref, selections)
				}
				b.selectionRev.Update(func(n uint64) uint64 { return n + 1 })
				if len(selections) > 0 {
					if len(b.graphqlSent.GetUntracked()) > 0 {
						b.graphqlSent.Set(nil)
					}
					head := selections[len(selections)-1].Head
					b.caret.Set(head)
					var nextMatch selectionMatchState
					if len(selections) == 1 && selections[0].Anchor != selections[0].Head {
						if q := markdownSelectionText(b.ref.SelectedText()); q != "" {
							nextMatch = selectionMatchState{selection: selections[0], query: q}
						}
					}
					scheduleSelectionMatch(nextMatch)
					if w.currentEditorGeneral.Get().CenterCaret && b.editorFocus.Get() {
						b.ref.RevealPosition(head, true)
					}
					if scroll := b.ref.ScrollOffset(); scroll != b.lastScroll {
						b.lastScroll = scroll
						b.viewChanged.Update(func(n uint64) uint64 { return n + 1 })
					}
					w.recordNavigation(b, false)
				} else {
					scheduleSelectionMatch(selectionMatchState{})
				}
			},
		}),
		w.codeBreadcrumbs(cx, b, false),
	}}
}

// NSGo binds its editor defaults on focus and rebinds them after
// composition. Mount our IDEA shortcut after those defaults and yield the
// keyboard to the IME for the full composition.
func (w *workbench) editorWithKeymap(b *buffer, e editor.Editor) core.Node {
	return core.Func(func(cx *core.Scope) core.Node {
		e := e
		cx.SetTheme(nil)
		cx.SetSubtreeAppearance(core.AppearanceSystem)
		customScheme := func() bool {
			return editorSchemeHasTheme(w.editorColorSchemeID.Get(), w.customEditorColorSchemes.Get(), w.editorColorScheme.Get())
		}
		cx.Effect(func() {
			theme, look, enabled := editorSchemeTheme(w.editorColorSchemeID.Get(), w.customEditorColorSchemes.Get(),
				w.editorColorScheme.Get(), w.accent.Get(), w.appearanceAccessibility.Get().RedGreenVision)
			if enabled {
				cx.SetTheme(theme)
				cx.SetSubtreeAppearance(look)
			} else {
				cx.SetTheme(nil)
				cx.SetSubtreeAppearance(core.AppearanceSystem)
			}
		})
		charWidth := editorDigitWidth(cx, (*baseeditor.Editor)(&e))
		numberEdge := editorNumberEdge(cx, b, (*baseeditor.Editor)(&e))
		// NSGo includes the fold column in the measured gutter. Reserve the
		// marker space here so it does not also add to the fold column.
		e.GutterDecorationsWidth = 11
		if e.NoFolding || e.NoLineNumbers {
			e.GutterDecorationsWidth = gutterIconWidth
		}
		ownerTree := w.projectTreeForBuffer(b)
		marks := w.editorGutterIcons(cx, b, b.isSystemReadOnly())
		hasGutterStrip := core.NewMemo(cx, func() bool {
			prefs := w.gutterIconPreferences.Get()
			if w.effectiveGutterIconsEnabled(b) {
				prefs.Hidden = false
			} else {
				prefs.Hidden = true
			}
			tree := ownerTree
			if tree == nil {
				tree = w.project.Get()
			}
			goMarks := e.Language == "go" && !b.isReadOnly() && tree != nil && tree.trusted.Get() &&
				(prefs.shows(gutterRun) || prefs.shows(gutterInheritors) || prefs.shows(gutterSupers))
			if goMarks || len(marks()) != 0 {
				return true
			}
			for _, d := range w.coverageDecorations(cx, b) {
				if d.Gutter != nil {
					return true
				}
			}
			return false
		})
		e.StylesFunc = func() baseeditor.Styles {
			styles := w.documentEditorStyles(cx, b, e.FontSize, numberEdge())
			if !e.NoLineNumbers && e.OnLineNumberPress != nil {
				// NSGo base/editor wraps clickable line numbers inside a padded row
				// whose left padding is 12 + stripWidth; offset back to the gutter's
				// left edge so line numbers never collide with gutter icons/breakpoints.
				shift := core.Points(12)
				if hasGutterStrip.Get() {
					shift += e.GutterDecorationsWidth
				}
				styles.LineNumber.Left = core.Pt(-shift)
			}
			return styles
		}
		e.StyleFunc = func() core.Style {
			font := w.currentEditorFont.Get()
			style := core.Style{Background: core.Transparent, FontWeight: core.FontWeight(font.MainWeight), FontFeatures: font.fontFeatures()}
			p := cx.Palette()
			if color := w.resolvedEditorCanvasBackground(cx, e.Language); customScheme() || color != p.Surface {
				style.Background = color
			}
			if scheme, ok := w.customEditorColorSchemes.Get()[w.editorColorSchemeID.Get()]; ok {
				if attribute, found := editorSchemeAttributeFor(normalizeImportedEditorScheme(scheme), "editorText", e.Language); found {
					style = style.Merge(attribute.style())
				}
			}
			if w.distractionFree.Get() || w.zenMode.Get() {
				columns := min(500, max(20, w.editorAppearancePreferences.Get().DistractionFreeWidth))
				style.AlignSelf = core.AlignCenter
				style.Width = core.Pct(100)
				style.MaxWidth = core.Pt(core.Points(columns)*charWidth + e.LineHeight + 4*charWidth + 20)
			}
			return style
		}
		if goFile(b.path.Get()) || editorLanguage(b.fileType) == "go" {
			e.OnDefinitionRequest = func(request baseeditor.DefinitionRequest) { w.goCodeDeclaration(b, request) }
			if goFile(b.path.Get()) {
				e.Completion = true
				e.CompletionTriggerCharacters = w.mergedCompletionTriggerChars(b.fileType, []string{"."})
				e.OnCompletionRequest = func(request baseeditor.CompletionRequest) { w.goCompletion(b, request) }
			} else if w.hasPluginCompletionProviders(b.fileType) {
				e.Completion = true
				e.CompletionTriggerCharacters = w.mergedCompletionTriggerChars(b.fileType, nil)
				e.OnCompletionRequest = func(request baseeditor.CompletionRequest) { w.liveTemplateCompletion(b, request) }
			}
		} else if w.usesUnifiedLSP(w.project.Get(), b) {
			e.Completion = true
			e.CompletionTriggerCharacters = w.mergedCompletionTriggerChars(b.fileType, []string{"."})
			e.OnCompletionRequest = func(request baseeditor.CompletionRequest) { w.lspCompletion(b, request) }
			e.OnDefinitionRequest = func(request baseeditor.DefinitionRequest) { w.lspEditorDeclaration(b, request) }
		} else {
			e.OnDefinitionRequest = func(request baseeditor.DefinitionRequest) { w.fallbackEditorDeclaration(b, request) }
			hasPluginComp := w.hasPluginCompletionProviders(b.fileType)
			if hasPluginComp || w.liveTemplatesSettings.Get().Options.ShowInCompletion ||
				w.postfixSettings.Get().Enabled && w.postfixSettings.Get().ShowInCompletion && postfix.HasLanguage(editorLanguage(b.fileType)) {
				e.Completion = true
				var triggers []string
				if w.postfixSettings.Get().Enabled && w.postfixSettings.Get().ShowInCompletion {
					triggers = []string{"."}
				}
				e.CompletionTriggerCharacters = w.mergedCompletionTriggerChars(b.fileType, triggers)
				e.OnCompletionRequest = func(request baseeditor.CompletionRequest) { w.liveTemplateCompletion(b, request) }
			}
		}
		if isHTTPRequestFile(b.path.Get()) {
			e.Completion = true
			e.CompletionTriggerCharacters = w.mergedCompletionTriggerChars(b.fileType, []string{"/", " ", "}"})
			e.OnCompletionRequest = func(request baseeditor.CompletionRequest) { w.httpCompletion(b, request) }
			e.OnDefinitionRequest = func(request baseeditor.DefinitionRequest) { w.goEditorDeclaration(b, request) }
			e.Highlighter = func(string) baseeditor.Highlighter { return httpHighlighter{} }
		} else {
			bindEditorSyntax(cx, w, b, (*baseeditor.Editor)(&e))
		}
		if workspace.IsGraphQLFile(b.path.Get()) {
			e.Completion = true
			e.OnCompletionRequest = func(request baseeditor.CompletionRequest) { w.graphqlComplete(b, request) }
			e.OnDefinitionRequest = func(request baseeditor.DefinitionRequest) { w.goEditorDeclaration(b, request) }
		}
		focused := b.editorFocus
		b.editorMounted = true
		cx.Cleanup(func() {
			b.editorMounted = false
			focused.Set(false)
		})
		e.OnFocus = func() {
			if target := w.focusTransfer; target != nil {
				if target == b {
					w.clearEditorFocusTransfer()
				} else if target.group != b.group {
					// A stale focus-return event (such as from dismissing a modal) hit another
					// group while a programmatic focus transfer to target is in flight.
					focused.Set(true)
					if w.active.Get() == target && w.openDialog.Get() == "" && target.editorMounted {
						w.focusBuffer(target)
					}
					return
				}
			}
			focused.Set(true)
			if b.markdown != nil {
				b.markdown.preferPreview.Set(false)
				b.markdown.selected.Set("")
			}
			if b.group.active.Get() == b && w.group.Get() != b.group {
				w.activateTab(b, false)
			}
		}
		e.OnBlur = func() { focused.Set(false) }
		applyCaretBlink := w.bindEditorAppearance(cx, b, (*baseeditor.Editor)(&e))
		w.watchEditorBoldWeight(cx, b, (*baseeditor.Editor)(&e))
		w.bindEditorGitGutter(cx, b, (*baseeditor.Editor)(&e))
		annotations := w.bindEditorGitAnnotations(cx, b, (*baseeditor.Editor)(&e))
		var sharedBlame func() []workspace.GitBlameLine
		if annotations != nil {
			sharedBlame = annotations.workingBlame
		}
		codeVision := w.bindEditorCodeVision(cx, b, (*baseeditor.Editor)(&e), sharedBlame)
		w.bindGoInlayHints(cx, b, (*baseeditor.Editor)(&e))
		w.bindLSPInlayHints(cx, b, (*baseeditor.Editor)(&e))
		w.bindDartClosingLabels(cx, b, (*baseeditor.Editor)(&e))
		insight, bindInsightPointer := w.editorInsight(cx, b, (*baseeditor.Editor)(&e))
		debugHints, bindDebugPointer := w.debugValueTooltips(cx, b, (*baseeditor.Editor)(&e))
		imports, markPaste := w.watchGoAutoImports(cx, b)
		editorDecorations := e.Decorations
		e.Decorations = func() []baseeditor.Decoration {
			decorations := editorDecorations()
			decorations = append(decorations, w.editorGitGutterOverviewDecorations(cx, b)...)
			decorations = append(decorations, w.pluginEditorHighlights(cx, b)...)
			decorations = append(decorations, w.inspectionTypoDecorations(cx, b)...)
			decorations = append(decorations, w.definitionLinkDecorations(cx, b)...)
			if hasGutterStrip.Get() {
				decorations = append(decorations, baseeditor.Decoration{Gutter: &baseeditor.GutterMark{}})
			}
			return decorations
		}
		styledEditor := e.Render(cx)
		view := styledEditor.Render(cx).(core.View)
		view.Children = append(view.Children, insight, imports, debugHints)
		if !b.isSystemReadOnly() && e.Language != "" && w.project.Get() != nil {
			view.Children = append(view.Children, w.editorInspection(cx, b, e.Diagnostics))
		}
		if e.Completion {
			view.Children = append(view.Children, w.editorCompletionPopup(cx, b))
		}
		if goFile(b.path.GetUntracked()) && !b.isSystemReadOnly() {
			view.Children = append(view.Children, w.goParameterInfo(cx, b))
		}
		view.Children = append(view.Children, w.editorIntentionBulb(cx, b))
		view.Children = append(view.Children, w.editorGitGutterPopup(cx, b))
		view.Children = append(view.Children, w.editorBuildReloadBar(cx, b))
		view.Children = append(view.Children, w.pluginEditorPrompt(cx, b))
		w.foldNewDocument(cx, b)
		if b.markdown != nil {
			bounds := core.NewSignal(cx, core.Bounds{})
			layout := view.OnLayout
			view.OnLayout = func(frame core.Bounds) {
				if layout != nil {
					layout(frame)
				}
				bounds.Set(frame)
			}
			view.Children = append(view.Children, w.markdownCommandGutter(cx, b, bounds))
		}
		// The two scroll views report their offsets independently.
		if scroll, ok := view.Children[0].(core.Scroll); ok {
			b.scrollRef.Set(scroll.Ref)
			cx.Cleanup(func() {
				if b.scrollRef.GetUntracked() == scroll.Ref {
					b.scrollRef.Set(nil)
				}
			})
			scroll = w.watchEditorScroll(cx, scroll, b)
			if content, ok := scroll.Children[0].(core.View); ok {
				viewport, gutterWidth := editorViewport(cx, &scroll, &content, b)
				appearance := w.editorAppearanceLayers(cx, b)
				if gutter, ok := content.Children[0].(core.View); ok {
					gutter.TestID = "editor-gutter"
					gutter.OnLayout = func(bounds core.Bounds) { gutterWidth.Set(bounds.Size.Width) }
					gutter.Style.Group = foldGutterGroup
					style := gutter.StyleFunc
					gutter.StyleFunc = func() core.Style {
						look := style()
						if w.distractionFree.Get() || w.zenMode.Get() {
							look.Visibility = core.VisibilityHidden
						}
						return look
					}
					gutter.OnContextMenu = func(event core.ContextMenuEvent) { w.gutterSettingsMenu(cx, b, event) }
					gutter.Children = append([]core.Node{gutterCaretRow(cx, b, e.LineHeight)}, gutter.Children...)
					gutter.Children = append(gutter.Children, w.editorLineNumbers(cx, b, (*baseeditor.Editor)(&e), appearance, numberEdge),
						w.editorGutterIconLayer(cx, b, e.LineHeight, numberEdge, marks), w.debugBreakpointLayer(cx, b, (*baseeditor.Editor)(&e), numberEdge),
						editorGutterDivider(cx),
						w.editorGitGutterLayer(cx, b, e.LineHeight, gutterWidth))
					content.Children[0] = gutter
				}
				decorateText := func(node core.Node) core.Node {
					text, ok := w.editorGeneralMouse(cx, b, node).(core.View)
					if !ok || text.Ref == nil {
						return node
					}
					// A ruler outside the document's width must not extend the
					// scroll range. The editor still measures long lines itself.
					text.Style.Overflow = core.Hidden
					style := text.StyleFunc
					text.StyleFunc = func() core.Style {
						return style().Merge(core.Style{MinHeight: core.Pt(viewport.Get().Height)})
					}
					text.OnLayout = func(core.Bounds) { appearance.ready() }
					applyCaretBlink(&text)
					bindInsightPointer(&text)
					bindDebugPointer(&text)
					w.bindEditorDefinitionHover(cx, b, &text)
					text.Children = append(text.Children, w.editorTextAppearance(cx, b, (*baseeditor.Editor)(&e), appearance, text.Ref),
						w.editorDocComments(cx, b, e.Language, text.Ref), w.debugInlineValues(cx, b, (*baseeditor.Editor)(&e), text.Ref),
						codeVision.rightView(cx, text.Ref))
					if goFile(b.path.GetUntracked()) {
						text.Children = append(text.Children, w.debugCursorInlay(cx, b, (*baseeditor.Editor)(&e), &text))
					}
					return text
				}
				idx := len(content.Children) - 1
				switch text := content.Children[idx].(type) {
				case core.Scroll:
					text = w.watchEditorScroll(cx, text, b)
					text.TestID = "editor-horizontal-scroll"
					text.HideIndicator = true
					text.Style.MinWidth = core.Pt(0)
					text.Children[0] = decorateText(text.Children[0])
					content.Children[idx] = text
					view.Children = append(view.Children, w.editorHorizontalScrollbar(cx, text.Ref, viewport, gutterWidth))
				case core.View:
					text.Style.MinWidth = core.Pt(0)
					text.Children[0] = decorateText(text.Children[0])
					content.Children[idx] = text
				}
				scroll.Children[0] = content
			}
			view.Children[0] = scroll
		}
		for i, child := range view.Children {
			input, ok := child.(core.Input)
			if !ok {
				continue
			}
			// The native input exposes composition events. The editor wrapper
			// currently exposes only focus and committed text changes.
			compose := input.OnCompositionChange
			input.OnCompositionChange = func(event core.Composition) {
				compose(event)
				b.composing.Set(event.Composing)
			}
			paste := input.OnPaste
			input.OnPaste = func(event core.PasteEvent) {
				if b.isReadOnly() {
					return
				}
				if b.markdown != nil && w.pasteMarkdownImages(cx, b, event) {
					return
				}
				if isHTTPRequestFile(b.path.Get()) {
					if converted, ok := workspace.HTTPFromCurl(event.Text); ok {
						event.Text = converted
					}
				}
				before, version := b.text, b.version.Get()
				paste(event)
				if markPaste != nil && version != b.version.Get() {
					markPaste(before)
				}
			}
			if !b.isSystemReadOnly() && (b.markdown != nil || markPaste != nil || isHTTPRequestFile(b.path.GetUntracked())) {
				b.paste = func() { w.pasteEditorClipboard(cx, b, input.OnPaste) }
				cx.Cleanup(func() { b.paste = nil })
			}
			input.ControlsFunc = func() []*core.Ref {
				if b.completion.Get() == nil {
					return nil
				}
				if ref := b.completionListbox.Get(); ref != nil {
					return []*core.Ref{ref}
				}
				return nil
			}
			input.ActiveDescendantFunc = func() *core.Ref {
				if b.completion.Get() == nil {
					return nil
				}
				return b.completionActive.Get()
			}
			view.Children[i] = input
			break
		}
		if b.markdown != nil {
			cx.Effect(func() {
				if b.isReadOnly() {
					b.cancelPendingImageImports()
				}
			})
			view.OnFileDrop = func(uris []string) {
				if !b.isReadOnly() && fileDropImages(uris) {
					w.importMarkdownImages(cx, b, nil, uris)
				}
			}
		}
		if stickyLanguage(b.fileType) {
			view.Children = append(view.Children, w.editorStickyLines(cx, b))
		}
		view.Children = append(view.Children, core.Show{
			When: func() bool { return w.active.Get() == b && focused.Get() && !b.composing.Get() },
			Then: func(cx *core.Scope) core.Node {
				w.bindSmartEditorKeys(cx, b, (*baseeditor.Editor)(&e))
				w.bindActionKeys(cx, w.actions.byID(duplicateLineActionID))
				cx.Effect(func() {
					w.keymap.Get()
					macOS := cx.Env().OS() == core.OSMacOS
					shiftK := "ctrl+shift+k"
					gitChords := []string{"ctrl+k", "ctrl+t", "ctrl+alt+k"}
					if macOS {
						shiftK = "mod+shift+k"
						gitChords = []string{"mod+k", "mod+t", "mod+alt+k", "ctrl+k", "ctrl+t"}
					}
					if !w.hasMultiStrokePrefix(shiftK) {
						cx.OnKeyWith(shiftK, core.KeyOptions{When: core.KeyAlways}, func() {
							w.runEditorMappedShortcut(shiftK)
						})
					}
					for _, chord := range gitChords {
						chord := chord
						if !w.hasMultiStrokePrefix(chord) && w.hasMappedShortcut(chord) {
							cx.OnKeyWith(chord, core.KeyOptions{When: core.KeyAlways}, func() {
								w.runEditorMappedShortcut(chord)
							})
						}
					}
				})
				cx.OnKeyWith("shift+tab", core.KeyOptions{When: core.KeyAlways, Repeat: true}, func() {
					if !w.liveTemplateTab(b, true) {
						b.ref.Run(baseeditor.Outdent)
					}
				})
				if cx.Env().OS() == core.OSMacOS && goFile(b.path.Get()) {
					a := w.actions.byID(gotoClassID)
					cx.Effect(func() { w.bindActionKeys(cx, a) })
				}
				if cx.Env().OS() == core.OSMacOS {
					// The editor binds Command+E to Find with Selection on focus.
					a := w.actions.byID(recentFilesID)
					cx.Effect(func() { w.bindActionKeys(cx, a) })
				}
				cx.Effect(func() {
					action := w.actions.byID(gotoLineID)
					action.keyWhen = core.KeyAuto
					w.bindActionKeys(cx, action)
				})
				if e.Completion {
					a := w.actions.byID(goCompletionID)
					cx.Effect(func() { w.bindActionKeys(cx, a) })
				}
				for _, action := range []struct {
					match func(string) bool
					id    string
				}{{isHTTPRequestFile, httpRunID}, {workspace.IsGraphQLFile, graphqlRunID}} {
					if action.match(b.path.Get()) {
						a := w.actions.byID(action.id)
						cx.Effect(func() { w.bindActionKeys(cx, a) })
					}
				}
				for _, id := range []string{navigateBackID, navigateForwardID, findInFileID, replaceInFileID, findNextID, findPreviousID, lastDockID, gitNextChangeID, gitPrevChangeID} {
					a := w.actions.byID(id)
					cx.Effect(func() { w.bindActionKeys(cx, a) })
				}
				cx.OnKeyWith("mod+z", core.KeyOptions{When: core.KeyAlways}, func() { w.editorHistory(b, baseeditor.Undo) })
				cx.OnKeyWith("mod+shift+z", core.KeyOptions{When: core.KeyAlways}, func() { w.editorHistory(b, baseeditor.Redo) })
				cx.OnKeyWith("mod+c", core.KeyOptions{When: core.KeyAlways}, func() {
					w.copyEditorSelection(b, !w.plainEditorClipboard.Get())
				})
				if b.paste != nil {
					cx.OnKeyWith("mod+v", core.KeyOptions{When: core.KeyAlways}, b.paste)
				}
				return core.Group{}
			},
		})
		view.Children = append(view.Children, w.pluginEditorKeys(cx, b, focused))
		wrapped := annotations.wrap(cx, view)
		lfsPointer := core.NewMemo(cx, func() workspace.GitLFSPointer {
			b.version.Get()
			b.reload.Get()
			if b.disk == nil || b.disk.Kind != workspace.TextFile {
				return workspace.GitLFSPointer{}
			}
			ptr, ok := workspace.ParseGitLFSPointer(b.text)
			if !ok {
				return workspace.GitLFSPointer{}
			}
			return ptr
		})
		return core.View{Style: fill, Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				ptr := lfsPointer.Get()
				if ptr.OID == "" {
					return nil
				}
				return w.gitLFSPointerBanner(cx, w.bufferProjectTree(b), "editor.git-lfs-banner", b.path.Get(), ptr)
			}),
			wrapped,
		}}
	})
}

func (w *workbench) watchEditorScroll(cx *core.Scope, scroll core.Scroll, b *buffer) core.Scroll {
	baseScroll := scroll.OnScroll
	scroll.OnScroll = func(event core.ScrollEvent) {
		cx.Batch(func() {
			if baseScroll != nil {
				baseScroll(event)
			}
			if next := b.ref.ScrollOffset(); next != b.lastScroll {
				b.lastScroll = next
				b.viewChanged.Update(func(n uint64) uint64 { return n + 1 })
			}
		})
		if !event.Stale {
			w.markdownSourceScrolled(b)
		}
	}
	return scroll
}

func (w *workbench) tabBar(cx *core.Scope, group *editorGroup, placement int) core.Node {
	vertical := placement == tabsLeft || placement == tabsRight
	wrap := core.NewMemo(cx, func() bool { return !vertical && w.editorTabPreferences.Get().MultipleRows })
	squeeze := core.NewMemo(cx, func() bool { return !vertical && !wrap.Get() && w.editorTabPreferences.Get().Squeeze })
	splitRows := core.NewMemo(cx, func() bool {
		if !w.editorTabPreferences.Get().PinnedRow {
			return false
		}
		tabs := group.tabs.Get()
		pins := pinnedTabs(tabs)
		return pins > 0 && pins < len(tabs)
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		return w.tabBarLayout(cx, group, placement, wrap.Get(), squeeze.Get(), splitRows.Get())
	})
}

func (w *workbench) tabBarLayout(cx *core.Scope, group *editorGroup, placement int, wrap, squeeze, splitRows bool) core.Node {
	vertical := placement == tabsLeft || placement == tabsRight
	barStyle := core.Style{FlexShrink: core.NoShrink, Padding: core.Symmetric(0, 4)}
	rowStyle := row.Merge(core.Style{MinWidth: core.Pt(0)})
	edge := core.Point{Y: -1}
	switch placement {
	case tabsTop:
		barStyle.Padding.Bottom = 1
	case tabsBottom:
		barStyle.Padding.Top = 1
		edge.Y = 1
	case tabsLeft, tabsRight:
		barStyle = barStyle.Merge(core.Style{Width: core.Pt(160), MaxWidth: core.Pct(40), Padding: core.All(6)})
		rowStyle = fill.Merge(core.Style{Gap: 4})
		edge = core.Point{X: -1}
		if placement == tabsRight {
			edge.X = 1
		}
	}
	strip := func(id string, tabs func() []*buffer, actions, pinned bool) core.Node {
		listStyle := row.Merge(core.Style{Gap: 4, Height: core.Pct(100)})
		scrollStyle := fill.Merge(core.Style{Height: core.Pct(100)})
		if vertical {
			listStyle = core.Style{Gap: 4}
			scrollStyle = fill
		} else if wrap {
			listStyle = core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 4, Width: core.Pct(100), Padding: core.Symmetric(3, 0)}
			scrollStyle = core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}
		}
		width := core.NewSignal(cx, core.Points(0))
		scroll := core.Scroll{Horizontal: !vertical && !wrap, HideIndicator: true, Style: scrollStyle, Children: []core.Node{
			core.View{TestID: id, Role: core.RoleTabList, LabelFunc: func() string { return locales.EditorTabs(cx) },
				Style: listStyle,
				StyleFunc: func() core.Style {
					if !squeeze {
						return core.Style{}
					}
					minWidth := core.Points(len(tabs())*48 + max(0, len(tabs())-1)*4)
					return core.Style{Width: core.Pt(max(width.Get(), minWidth))}
				},
				Children: []core.Node{core.Each(tabs, func(b *buffer) *buffer { return b },
					func(cx *core.Scope, tab func() *buffer, _ func() int) core.Node {
						return w.tab(cx, tab(), squeeze, vertical)
					})}},
		}}
		if squeeze {
			scroll.OnLayout = func(bounds core.Bounds) { width.Set(bounds.Size.Width) }
		}
		style := rowStyle
		if vertical && pinned {
			style = core.Style{Gap: 4, MaxHeight: core.Pct(50)}
		}
		rowNode := core.View{Style: style, Children: []core.Node{scroll}, StyleFunc: func() core.Style {
			if !vertical {
				if wrap {
					return core.Style{MaxHeight: core.Pt(w.metrics().tabs * 4), AlignItems: core.AlignStart}
				}
				return core.Style{Height: core.Pt(w.metrics().tabs - 1)}
			}
			return core.Style{}
		}}
		if actions {
			rowNode.Children = append(rowNode.Children, w.tabToolbar(cx, group, vertical))
		}
		return rowNode
	}
	var strips []core.Node
	if splitRows {
		pinned := func() []*buffer {
			tabs := group.tabs.Get()
			return tabs[:pinnedTabs(tabs)]
		}
		unpinned := func() []*buffer {
			tabs := group.tabs.Get()
			return tabs[pinnedTabs(tabs):]
		}
		strips = []core.Node{strip("tabs.pinned", pinned, vertical, true),
			strip("tabs.unpinned", unpinned, !vertical, false)}
	} else {
		strips = []core.Node{strip("tabs.all", group.tabs.Get, true, false)}
	}
	barDropHover := core.NewSignal(cx, false)
	return core.View{TestID: "tab-bar", Style: barStyle,
		Desktop: core.DesktopViewProps{
			DropValueTypes:   []string{editorTabDragType},
			DropValueActions: desktop.DragActionMove,
			OnValueDragEnter: func(e core.ValueDropEvent) {
				if payload := w.editorTabDropPayload(e); payload != nil && payload.tab != nil {
					barDropHover.Set(true)
				}
			},
			OnValueDragLeave: func(core.ValueDropEvent) { barDropHover.Set(false) },
			OnValueDrop: func(e core.ValueDropEvent) {
				barDropHover.Set(false)
				w.dropEditorTabOnGroup(e, group)
			},
		},
		StyleFunc: func() core.Style {
			p := cx.Palette()
			shadowColor := p.Colors["line"]
			if barDropHover.Get() {
				shadowColor = p.Accent
			}
			return core.Style{Shadows: []core.BoxShadow{ui.Inner(edge.X, edge.Y, 0, shadowColor)}}
		}, Children: strips}
}

func tabDirectory(tabs []*buffer, tab *buffer, path string) string {
	base := filepath.Base(path)
	var otherDirs []string
	for _, other := range tabs {
		if other != tab && other.input == nil && filepath.Base(other.path.Get()) == base {
			otherDirs = append(otherDirs, filepath.ToSlash(filepath.Dir(other.path.Get())))
		}
	}
	if len(otherDirs) == 0 {
		return ""
	}
	dir := filepath.ToSlash(filepath.Dir(path))
	for start := strings.LastIndexByte(dir, '/'); start >= 0; start = strings.LastIndexByte(dir[:start], '/') {
		suffix := dir[start+1:]
		if suffix != "" && !slices.ContainsFunc(otherDirs, func(other string) bool {
			return other == suffix || strings.HasSuffix(other, "/"+suffix)
		}) {
			return suffix + "/"
		}
	}
	return strings.TrimSuffix(dir, "/") + "/"
}

func (w *workbench) tab(cx *core.Scope, b *buffer, squeeze, vertical bool) core.Node {
	tr := locales.For(cx)
	selected := core.NewMemo(cx, func() bool { return b.group.active.Get() == b }).Get
	focusedSelected := core.NewMemo(cx, func() bool {
		return selected() && w.pane.Get() == "editor" && w.group.Get() == b.group
	}).Get
	fileName := func() string {
		if b.input != nil {
			return b.input.title(locales.For(cx))
		}
		if b.virtualDoc != nil {
			if title := strings.TrimSpace(b.virtualDoc.title.Get()); title != "" {
				return title
			}
		}
		path := b.path.Get()
		title := filepath.Base(path)
		prefs := w.editorTabPreferences.Get()
		if ext := filepath.Ext(title); prefs.HideExtension && len(ext) < len(title) {
			title = strings.TrimSuffix(title, ext)
		}
		return title
	}
	directory := core.NewMemo(cx, func() string {
		if b.input != nil || b.virtualDoc != nil || w.editorTabPreferences.Get().HideDirectory {
			return ""
		}
		return tabDirectory(b.group.tabs.Get(), b, b.path.Get())
	})
	name := func() string { return directory.Get() + fileName() }
	label := func() string {
		if b.pinned.Get() {
			return tr.PinnedTabName(name())
		}
		return name()
	}
	tabRef := new(core.Ref)
	cx.Effect(func() {
		if selected() {
			tabRef.Reveal(core.RevealOptions{Horizontal: core.ScrollAlignNearest, Vertical: core.ScrollAlignNearest})
		}
	})
	closeButton := iconButton(cx, "document.close", tr.CloseTab, icons.Close, 20, func() { w.runTabAction(closeTabID, b) })
	closeButton.Style.Width = core.Pt(16)
	closeButton.Children = []core.Node{icons.View(icons.Close, 12, nil)}
	closeButton.NoFocus = true
	unpin := iconButton(cx, "document.unpin", tr.UnpinTab, icons.Pin, 16, func() { w.runTabAction(pinTabID, b) })
	unpin.Children = []core.Node{icons.View(icons.Pin, 12, nil)}
	unpin.NoFocus = true
	closeAt := func(position int) core.Node {
		return core.Show{When: func() bool { return !b.pinned.Get() && w.editorTabPreferences.Get().ClosePosition == position },
			Then: func(*core.Scope) core.Node { return closeButton }}
	}
	slotStyle := row.Merge(core.Style{BorderWidth: 1, CornerRadius: 6, MaxWidth: core.Pt(300), FlexShrink: core.NoShrink})
	if squeeze {
		slotStyle = slotStyle.Merge(core.Style{MinWidth: core.Pt(48), FlexShrink: core.Shrink(1)})
	}
	var activatedOnDown bool
	var dragArmed bool
	var dragOrigin core.Point
	dragging := core.NewSignal(cx, false)
	dropSide := core.NewSignal(cx, 0)
	mouseKeymap := w.withMouseKeymap(nil)
	return core.View{Ref: tabRef, TestID: "document-tab-slot", Style: slotStyle,
		Desktop: core.DesktopViewProps{
			DropValueTypes:   []string{editorTabDragType},
			DropValueActions: desktop.DragActionMove,
			OnValueDragEnter: func(e core.ValueDropEvent) {
				if payload := w.editorTabDropPayload(e); payload != nil && payload.tab != nil && payload.tab != b {
					bounds, ok := tabRef.Bounds()
					dropSide.Set(editorTabDropSide(bounds, ok, e.Position, vertical))
				}
			},
			OnValueDragMove: func(e core.ValueDropEvent) {
				if payload := w.editorTabDropPayload(e); payload != nil && payload.tab != nil && payload.tab != b {
					bounds, ok := tabRef.Bounds()
					dropSide.Set(editorTabDropSide(bounds, ok, e.Position, vertical))
				}
			},
			OnValueDragLeave: func(core.ValueDropEvent) { dropSide.Set(0) },
			OnValueDrop: func(e core.ValueDropEvent) {
				bounds, ok := tabRef.Bounds()
				side := editorTabDropSide(bounds, ok, e.Position, vertical)
				dropSide.Set(0)
				w.dropEditorTabOnTab(e, b, side > 0)
			},
		},
		OnContextMenu: func(e core.ContextMenuEvent) { dragArmed = false; w.showTabMenu(cx, b, e.PagePosition) },
		OnMouseDown: func(e core.MouseButtonEvent) {
			if mouseKeymap != nil {
				mouseKeymap(e)
			}
			if e.Button == core.MouseButtonLeft && !e.Modifiers.Shift && !e.Modifiers.Control && !e.Modifiers.Platform {
				dragArmed = true
				dragOrigin = e.PagePosition
			} else {
				dragArmed = false
			}
		},
		OnMouseMove: func(e core.MouseEvent) {
			if !dragArmed {
				return
			}
			dx := e.PagePosition.X - dragOrigin.X
			dy := e.PagePosition.Y - dragOrigin.Y
			if dx*dx+dy*dy < 36 {
				return
			}
			dragArmed = false
			w.startEditorTabDrag(cx, b, dragging)
		},
		OnMouseUp: func(core.MouseButtonEvent) {
			dragArmed = false
		},
		OnAuxClick: func(e core.AuxClickEvent) {
			if e.Button == core.MouseButtonMiddle {
				e.StopPropagation()
				w.runTabAction(closeTabID, b)
			}
		},
		StyleFunc: func() core.Style {
			p := cx.Palette()
			m := w.metrics()
			background, edge := core.Transparent, core.Transparent
			if selected() {
				background, edge = p.Colors["inactiveTabFill"], p.Colors["inactiveTabEdge"]
				if focusedSelected() {
					background, edge = p.Colors["tabFill"], p.Colors["tabEdge"]
				}
			}
			if b.input == nil {
				tree := w.projectTreeForBuffer(b)
				if tree == nil {
					tree = w.project.Get()
				}
				color := w.fileColor(cx, tree, absoluteDocumentPath(tree, b.path.Get()), false, true)
				if color != core.Transparent {
					if selected() {
						background = color.Faded(.09).Over(background)
					} else {
						background = color.Faded(.09)
					}
				}
			}
			hover := p.SurfaceHover
			if background != core.Transparent {
				hover = p.SurfaceHover.Over(background.Over(p.Surface))
			}
			if selected() {
				hover = background
			}
			padding := core.Edges{}
			switch {
			case b.pinned.Get() || w.editorTabPreferences.Get().ClosePosition == closeOnRight:
				padding.Right = 1
			case w.editorTabPreferences.Get().ClosePosition == closeOnLeft:
				padding.Left = 1
			}
			style := core.Style{Background: background, BorderColor: edge, Height: core.Pt(m.tab),
				Padding: padding, Hover: &core.Style{Background: hover}}
			if dragging.Get() {
				style.Opacity = core.Alpha(0.55)
			}
			switch side := dropSide.Get(); side {
			case -1:
				if vertical {
					style.Shadows = []core.BoxShadow{ui.Inner(0, 2, 0, p.Accent)}
				} else {
					style.Shadows = []core.BoxShadow{ui.Inner(2, 0, 0, p.Accent)}
				}
			case 1:
				if vertical {
					style.Shadows = []core.BoxShadow{ui.Inner(0, -2, 0, p.Accent)}
				} else {
					style.Shadows = []core.BoxShadow{ui.Inner(-2, 0, 0, p.Accent)}
				}
			}
			return style
		}, Children: []core.Node{
			closeAt(closeOnLeft),
			base.Button{Role: core.RoleTab, TestID: "document-tab", LabelFunc: label, Selected: selected,
				OnPressDown: func(e core.PressEvent) {
					activatedOnDown = false
					if e.Modifiers.Shift {
						return
					}
					if e.Clicks > 1 {
						w.keepTab(b)
					}
					w.activateTab(b, true)
					activatedOnDown = true
				},
				OnPress: func(e core.PressEvent) {
					wasDown := activatedOnDown
					activatedOnDown = false
					if e.Modifiers.Shift {
						w.runTabAction(closeTabID, b)
						return
					}
					if e.Clicks > 1 {
						w.keepTab(b)
					}
					if !wasDown || e.Keyboard {
						w.activateTab(b, true)
					}
				}, Tooltip: core.Show{When: func() bool {
					return b.input != nil || b.virtualDoc != nil || !w.editorTabPreferences.Get().HideFullPath
				},
					Then: func(*core.Scope) core.Node {
						return core.Text{ContentFunc: func() string {
							if b.input != nil {
								if b.input.tooltip != nil {
									if tip := b.input.tooltip(); tip != "" {
										return tip
									}
								}
								return name()
							}
							if b.virtualDoc != nil {
								if p := strings.TrimSpace(b.virtualDoc.persistPath); p != "" {
									return p
								}
								return name()
							}
							tree := w.projectTreeForBuffer(b)
							if tree == nil {
								tree = w.project.Get()
							}
							return absoluteDocumentPath(tree, b.path.Get())
						}}
					}},
				Style: row.Merge(core.Style{Gap: 6, Height: core.Pct(100), FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}),
				StyleFunc: func() core.Style {
					m := w.metrics()
					padding := core.Edges{Left: max(0, m.tabPadding-1), Right: max(0, m.tabPadding-1)}
					switch {
					case b.pinned.Get() || w.editorTabPreferences.Get().ClosePosition == closeOnRight:
						padding.Right = 2
					case w.editorTabPreferences.Get().ClosePosition == closeOnLeft:
						padding.Left = 2
					}
					return core.Style{Padding: padding, FocusVisible: hoverStyle(cx).FocusVisible}
				},
				Children: []core.Node{
					core.Show{When: func() bool { return !w.editorTabPreferences.Get().HideIcon }, Then: func(cx *core.Scope) core.Node {
						if b.input != nil {
							if b.input.iconView != nil {
								return b.input.iconView(cx)
							}
							return icons.View(b.input.icon, 14, role(cx, "textMuted"))
						}
						return w.fileIconView(cx, "document-tab-icon", func() string {
							if p := b.path.Get(); p != "" {
								return p
							}
							if b.virtualDoc != nil {
								if t := strings.TrimSpace(b.virtualDoc.title.Get()); t != "" {
									return t
								}
							}
							return ""
						}, 14, role(cx, "textMuted"))
					}},
					core.Show{When: func() bool { return directory.Get() != "" }, Then: func(cx *core.Scope) core.Node {
						return core.Text{TestID: "document-directory", ContentFunc: directory.Get, MaxLines: 1,
							Style: core.Style{FlexShrink: core.Shrink(1), MaxWidth: core.Pct(50)}, StyleFunc: func() core.Style {
								return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "textMuted")()})
							}}
					}},
					core.Text{TestID: "document-name", ContentFunc: func() string {
						if b.isDirtyTab() && w.editorTabPreferences.Get().MarkModified {
							return "*" + fileName()
						}
						return fileName()
					}, MaxLines: 1, Style: core.Style{FlexShrink: core.Shrink(1)}, StyleFunc: func() core.Style {
						s := w.textStyle(bodySize)
						if b.preview.Get() {
							s.FontStyle = core.FontStyleItalic
						}
						if b.input == nil {
							tree := w.projectTreeForBuffer(b)
							if tree == nil {
								tree = w.project.Get()
							}
							if tree != nil {
								if tree.isFileDeprecated(b.path.Get()) {
									s.TextDecoration = core.TextDecorationLineThrough
								}
								if color := gitStatusFileColor(tree.git.projectTreeStatus(), tree.root.Path, b.path.Get()); color != "" {
									s.Color = role(cx, color)()
								}
							}
						}
						return s
					}},
					core.Show{When: b.isDirtyTab, Then: func(cx *core.Scope) core.Node {
						return core.View{TestID: "document-dirty", LabelFunc: func() string { return locales.Unsaved(cx) }, Style: core.Style{Width: core.Pt(6), Height: core.Pt(6), CornerRadius: 3, Background: core.ColorTextMuted}}
					}},
				}},
			core.Show{When: b.pinned.Get, Then: func(*core.Scope) core.Node { return unpin }},
			closeAt(closeOnRight),
		}}
}

func (w *workbench) conflictBanner(cx *core.Scope, tab *buffer) core.Node {
	action := func(id string, label func() string) core.Node {
		return base.Button{TestID: id, LabelFunc: label, OnPress: func(core.PressEvent) {
			w.activateTab(tab, false)
			w.runAction(id)
		},
			Disabled: func() bool {
				return tab.saving.Get() || w.closing.Get()
			}, Style: center.Merge(core.Style{BorderWidth: 1, CornerRadius: 4, Padding: core.Symmetric(0, 12)}),
			StyleFunc: func() core.Style {
				s := hoverStyle(cx)
				p := cx.Palette()
				s.Color, s.BorderColor, s.Background = p.Text, p.Border, p.Surface
				s.Height = core.Pt(w.metrics().control)
				return s
			},
			Children: []core.Node{core.Text{ContentFunc: label}}}
	}
	return core.View{Role: core.RoleAlert, Style: row.Merge(core.Style{Wrap: core.Wrap, Gap: 8, Padding: core.Symmetric(6, 10), Background: core.ThemeColor("raised")}),
		Children: []core.Node{
			icons.View(icons.Warning, 16, role(cx, "warning")),
			core.Text{TestID: "document-conflict", ContentFunc: func() string { return locales.DiskChanged(cx) }, Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)}},
			action("document.saveCopy", func() string { return locales.SaveCopy(cx) }), action("document.reload", func() string { return locales.Reload(cx) }),
		}}
}

func (w *workbench) projectBreadcrumbs(cx *core.Scope, t *projectTree) core.Node {
	activeBuf := w.activeBufferFor(cx, t)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		parts := []string{filepath.Base(t.root.Path)}
		b := activeBuf.Get()
		if b != nil && b.disk != nil {
			if p := b.path.Get(); filepath.IsAbs(p) {
				if scratchFilePath(t.scratchDir, p) {
					parts = []string{locales.Scratches(cx), filepath.Base(p)}
				} else {
					parts = []string{locales.ProjectExternalLibraries(cx), filepath.Base(p)}
				}
			} else {
				parts = append(parts, strings.Split(filepath.ToSlash(p), "/")...)
			}
		}
		var layout workspace.JVMProjectLayout
		if t.jvmLayout != nil {
			layout = t.jvmLayout.Get()
		}
		if t.jvmRev != nil {
			t.jvmRev.Get()
		}
		var crumbs []core.Node
		for i, part := range parts {
			var icon core.Node = icons.View(icons.Folder, 13, nil)
			if i == 0 && !(b != nil && b.disk != nil && filepath.IsAbs(b.path.Get())) {
				icon = core.View{TestID: "project-breadcrumb-root-icon", Style: core.Style{Width: core.Pt(12), Height: core.Pt(12)},
					Children: []core.Node{icons.View(icons.Module, 12, nil)}}
			}
			if i > 0 {
				crumbs = append(crumbs, icons.View(icons.ChevronRight, 10, nil))
			}
			if b != nil && b.disk != nil && i == len(parts)-1 {
				icon = w.fileIconView(cx, "project-breadcrumb-file-icon", b.path.Get, 13, nil)
			} else if i > 0 {
				dir := strings.Join(parts[1:i+1], "/")
				if dirIcon, _ := t.projectTreeJVMIcon(dir, true, layout); dirIcon != "" {
					icon = icons.View(dirIcon, 13, nil)
				} else {
					icon = w.pathIcon(cx, "", func(dark bool, size core.Points) *core.SVG {
						return w.folderSVG(part, dir, false, true, dark, size)
					}, 13, false, nil)
				}
			}
			crumbs = append(crumbs, icon, core.Text{Content: part, MaxLines: 1, Style: core.Style{FlexShrink: core.Shrink(1)}})
		}
		if b != nil && b.disk != nil && b.disk.Kind == workspace.TextFile {
			symbolChain := core.NewMemoFunc(cx, func() []symbolCrumb {
				return statusBreadcrumbChain(b.outline.Get(), b.path.Get(), b.fileType, b.version.Get(), b.caret.Get())
			}, slices.Equal)
			crumbs = append(crumbs, core.Dynamic(func(cx *core.Scope) core.Node {
				chain := symbolChain.Get()
				if len(chain) == 0 {
					return nil
				}
				nodes := make([]core.Node, 0, len(chain)*3)
				for _, symbol := range chain {
					nodes = append(nodes, icons.View(icons.ChevronRight, 10, nil))
					icon := outlineIcon(symbol.kind)
					if symbol.kind == workspace.SymbolMethod {
						icon = icons.Method
					}
					nodes = append(nodes, icons.View(icon, 13, nil), core.Text{
						TestID: "project-breadcrumb-symbol", Content: symbol.name, MaxLines: 1,
						Style: core.Style{FlexShrink: core.Shrink(1)},
					})
				}
				return core.Group(nodes)
			}))
		}
		return core.View{TestID: "breadcrumbs", Style: row.Merge(fill).Merge(core.Style{Gap: 4, Overflow: core.Hidden}),
			StyleFunc: func() core.Style { return w.textStyle(labelSize) }, Children: crumbs}
	})
}

func statusBarButtonStyle(cx *core.Scope, barHeight core.Points) core.Style {
	p := cx.Palette()
	return row.Merge(core.Style{
		Height:  core.Pt(max(core.Points(20), barHeight-8)),
		Padding: core.Symmetric(0, 6), CornerRadius: 4, Color: role(cx, "secondary")(),
		FlexShrink:   core.NoShrink,
		Hover:        &core.Style{Background: p.SurfaceHover, Color: role(cx, "strong")()},
		Active:       &core.Style{Background: p.SurfacePressed},
		FocusVisible: &core.Style{OutlineWidth: 2, OutlineOffset: -2, OutlineColor: p.Focus},
	})
}

func (w *workbench) statusBar(cx *core.Scope, t *projectTree) core.Node {
	var activeBuf *core.Memo[*buffer]
	if t != nil {
		activeBuf = w.activeBufferFor(cx, t)
	}
	return core.View{TestID: "status-bar", Style: row.Merge(core.Style{Gap: 10, Padding: core.Edges{Left: 12, Right: 10}, Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			s := w.textStyle(labelSize)
			s.Height = core.Pt(w.metrics().status)
			s.Color = cx.Palette().TextMuted
			return s
		},
		Children: []core.Node{
			core.Show{When: func() bool {
				return t != nil && (t.remote != nil || (t.remoteResources != nil && t.remoteResources.snapshot.Get() != nil))
			},
				Then: func(cx *core.Scope) core.Node { return w.remoteResourceStatusIndicator(cx, t) }},
			core.Show{When: func() bool {
				return w.statusMessage.Get() != "" && (t == nil || w.project.Get() == t)
			},
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						TestID:      "status-bar.message",
						Role:        core.RoleStatus,
						LiveRegion:  core.LiveRegionPolite,
						ContentFunc: w.statusMessage.Get,
						MaxLines:    1,
						Style:       core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail},
						StyleFunc: func() core.Style {
							return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "secondary")()})
						},
					}
				},
				Else: func(cx *core.Scope) core.Node {
					return core.Show{When: func() bool { return t != nil && w.chromePreferences.Get().Navigation == navigationInStatusBar },
						Then: func(cx *core.Scope) core.Node { return w.projectBreadcrumbs(cx, t) },
						Else: func(*core.Scope) core.Node { return core.View{Style: fill} }}
				}},
			w.pluginInstallStatusBar(cx),
			w.pluginStatusBarItems(cx),
			core.Dynamic(func(cx *core.Scope) core.Node {
				var b *buffer
				if activeBuf != nil {
					b = activeBuf.Get()
				} else {
					b = w.active.Get()
				}
				if b == nil || (b.disk == nil && b.input != nil) {
					if t == nil {
						return nil
					}
					return w.lspEditorStatus(cx, t, nil)
				}
				b.reload.Get()
				if b.disk != nil && b.disk.Kind != workspace.TextFile {
					return core.View{Style: row.Merge(core.Style{Gap: 7, FlexShrink: core.NoShrink}), Children: []core.Node{
						core.Show{When: func() bool { return t != nil }, Then: func(cx *core.Scope) core.Node { return w.lspEditorStatus(cx, t, nil) }},
						icons.View(icons.Lock, 13, nil),
						core.Text{Content: locales.FileReadOnly(cx)},
					}}
				}
				coordinates := func() string { return displayPosition(b.caret.Get()) }
				return core.View{Style: row.Merge(core.Style{Gap: 4, Height: core.Pct(100), FlexShrink: core.NoShrink}), Children: []core.Node{
					core.Show{When: func() bool { return b.dirty.Get() || b.saving.Get() }, Then: func(cx *core.Scope) core.Node {
						return core.Text{TestID: "document-status", ContentFunc: func() string {
							if b.saving.Get() {
								return locales.Saving(cx)
							}
							return locales.Unsaved(cx)
						}, Style: core.Style{Margin: core.Edges{Right: 4}}}
					}},
					base.Button{TestID: "goto-line.status", LabelFunc: coordinates, Tooltip: core.Text{ContentFunc: func() string { return locales.GoToLine(cx) }},
						OnPress:   func(core.PressEvent) { w.runActionIn(gotoLineID, "editor") },
						StyleFunc: func() core.Style { return statusBarButtonStyle(cx, w.metrics().status) },
						Children:  []core.Node{core.Text{TestID: "caret-position", ContentFunc: coordinates, StyleFunc: func() core.Style { return w.textStyle(labelSize) }}}},
					core.Show{When: func() bool { return t != nil }, Then: func(cx *core.Scope) core.Node { return w.lspEditorStatus(cx, t, b) }},
					w.lineSeparatorStatus(cx, b),
					w.editorEncodingStatus(cx, b),
					w.indentationStatus(cx, b),
					w.readOnlyStatus(cx, b),
				}}
			}),
		}}
}
