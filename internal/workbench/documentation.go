package workbench

import (
	"context"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/base/textview/highlight"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/gols"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/markdown"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type documentationEntry struct {
	content     string
	path        string
	language    string
	externalURL string
	source      workspace.SourceLocation
}

type documentationHistory struct {
	entries []documentationEntry
	index   int
}

func newDocumentationHistory() documentationHistory {
	return documentationHistory{index: -1}
}

func documentationHistoryEqual(a, b documentationHistory) bool {
	return a.index == b.index && slices.Equal(a.entries, b.entries)
}

func (history documentationHistory) current() (documentationEntry, bool) {
	if history.index < 0 || history.index >= len(history.entries) {
		return documentationEntry{}, false
	}
	return history.entries[history.index], true
}

func (history documentationHistory) push(entry documentationEntry) documentationHistory {
	end := min(len(history.entries), max(0, history.index+1))
	entries := append(slices.Clone(history.entries[:end]), entry)
	if len(entries) > 100 {
		entries = entries[len(entries)-100:]
	}
	return documentationHistory{entries: entries, index: len(entries) - 1}
}

func (history documentationHistory) step(delta int) documentationHistory {
	if len(history.entries) == 0 {
		return history
	}
	index := min(len(history.entries)-1, max(0, history.index+delta))
	return documentationHistory{entries: history.entries, index: index}
}

type documentationPopup struct {
	tab      *buffer
	position editor.Position
	version  uint64
	anchor   core.Bounds
	history  *core.Signal[documentationHistory]
	ref      core.Ref
	focused  *core.Signal[bool]
}

func lookupDocumentation(client *gols.Client, ctx context.Context, path string, position workspace.Position) (documentationEntry, error) {
	content, err := client.Hover(ctx, path, position)
	entry := documentationEntry{content: strings.TrimSpace(content), path: path, language: "go"}
	if err != nil || entry.content == "" {
		return entry, err
	}
	if targets, _ := client.Definition(ctx, path, position); len(targets) > 0 {
		entry.source = targets[0]
	}
	return entry, nil
}

func (w *workbench) showGoDocumentation() {
	tree, tab := w.project.Get(), w.active.Get()
	if tree == nil || tab == nil || tree.tools == nil {
		return
	}
	if popup := tree.docPopup.Get(); popup != nil {
		if popup.focused.Get() {
			w.moveDocumentationToWindow(tree, popup.history.Get(), func() { tree.docPopup.Set(nil) })
		} else {
			popup.ref.Focus()
		}
		return
	}
	if w.usesUnifiedLSP(tree, tab) {
		w.showLSPDocumentation(tree, tab)
		return
	}
	if !goFile(tab.path.Get()) {
		pluginHovers := w.matchingPluginHoverProviders(tab.fileType)
		if len(pluginHovers) == 0 {
			return
		}
		tree.docRequest++
		request, position := tree.docRequest, tab.caret.Get()
		version := tab.version.Get()
		path, lang, text := bufferPluginPath(tab), tab.fileType, tab.text
		hoverReq := pluginapi.HoverProviderRequest{
			Path:       filepath.ToSlash(path),
			LanguageID: lang,
			Version:    version,
			Line:       position.Line,
			Column:     position.Column,
			Text:       text,
		}
		stale := func() bool {
			return w.disposed || tree.docRequest != request || w.project.Get() != tree || w.active.Get() != tab || tab.version.Get() != version || tab.caret.Get() != position || w.openDialog.Get() != ""
		}
		parentCtx := tree.tools
		w.clearStatusMessage()
		go func() {
			ctx, cancel := context.WithTimeout(parentCtx, 10*time.Second)
			defer cancel()
			pluginMD, _, pluginHandled := invokePluginHoverProviders(ctx, w.cx, false, stale, pluginHovers, hoverReq)
			w.cx.Post(func() {
				if stale() {
					return
				}
				tr := locales.For(w.cx)
				if !pluginHandled || pluginMD == "" {
					w.showStatusMessage(tr.DocumentationAtCaretMissing())
					return
				}
				entry := documentationEntry{content: pluginMD, path: path, language: editorLanguage(lang)}
				if tree.docks.visible(documentationPaneID) {
					tree.documentation.Set(tree.documentation.Get().push(entry))
					return
				}
				bounds, _ := tab.ref.CaretBounds()
				history := core.NewSignalFunc(w.cx, newDocumentationHistory().push(entry), documentationHistoryEqual)
				tree.docPopup.Set(&documentationPopup{tab: tab, version: version, position: position,
					anchor: bounds.Page, history: history, focused: core.NewSignal(w.cx, false)})
			})
		}()
		return
	}
	tree.docRequest++
	request, position := tree.docRequest, tab.caret.Get()
	version := tab.version.Get()
	pluginHovers := w.matchingPluginHoverProviders(tab.fileType)
	if len(pluginHovers) > 0 {
		path, lang, text := bufferPluginPath(tab), tab.fileType, tab.text
		hoverReq := pluginapi.HoverProviderRequest{
			Path:       filepath.ToSlash(path),
			LanguageID: lang,
			Version:    version,
			Line:       position.Line,
			Column:     position.Column,
			Text:       text,
		}
		stale := func() bool {
			return w.disposed || tree.docRequest != request || w.project.Get() != tree || w.active.Get() != tab || tab.version.Get() != version || tab.caret.Get() != position || w.openDialog.Get() != ""
		}
		session, snapshot, toolsCtx := w.startGoSession(tree), w.goDocuments(tree), tree.tools
		w.clearStatusMessage()
		go func() {
			ctx, cancel := context.WithTimeout(toolsCtx, 25*time.Second)
			defer cancel()
			var (
				entry documentationEntry
				goErr error
			)
			if client, err := session.wait(ctx); err != nil {
				goErr = err
			} else if err := snapshot.sync(ctx, client); err != nil {
				goErr = err
			} else {
				entry, goErr = lookupDocumentation(client, ctx, path, workspace.Position(position))
			}
			pluginMD, _, pluginHandled := invokePluginHoverProviders(ctx, w.cx, false, stale, pluginHovers, hoverReq)
			if pluginHandled {
				entry.content = mergeHoverMarkdown(entry.content, pluginMD)
				if entry.path == "" {
					entry.path = path
				}
				if entry.language == "" {
					entry.language = editorLanguage(lang)
				}
				goErr = nil
			}
			w.cx.Post(func() {
				if stale() {
					return
				}
				tr := locales.For(w.cx)
				if goErr != nil {
					w.showWorkbenchError("", w.goLanguageError(tr, goErr))
					return
				}
				if entry.content == "" {
					w.showStatusMessage(tr.DocumentationAtCaretMissing())
					return
				}
				if tree.docks.visible(documentationPaneID) {
					tree.documentation.Set(tree.documentation.Get().push(entry))
					return
				}
				bounds, _ := tab.ref.CaretBounds()
				history := core.NewSignalFunc(w.cx, newDocumentationHistory().push(entry), documentationHistoryEqual)
				tree.docPopup.Set(&documentationPopup{tab: tab, version: version, position: position,
					anchor: bounds.Page, history: history, focused: core.NewSignal(w.cx, false)})
			})
		}()
		return
	}
	withGoDocument(w, tab, func(client *gols.Client, ctx context.Context, path string) (documentationEntry, error) {
		return lookupDocumentation(client, ctx, path, workspace.Position(position))
	}, func(entry documentationEntry, err error) {
		if tree.docRequest != request || tab.caret.Get() != position || w.openDialog.Get() != "" {
			return
		}
		tr := locales.For(w.cx)
		if err != nil {
			w.showWorkbenchError("", w.goLanguageError(tr, err))
			return
		}
		if entry.content == "" {
			w.showStatusMessage(tr.DocumentationAtCaretMissing())
			return
		}
		if tree.docks.visible(documentationPaneID) {
			tree.documentation.Set(tree.documentation.Get().push(entry))
			return
		}
		bounds, _ := tab.ref.CaretBounds()
		history := core.NewSignalFunc(w.cx, newDocumentationHistory().push(entry), documentationHistoryEqual)
		tree.docPopup.Set(&documentationPopup{tab: tab, version: version, position: position,
			anchor: bounds.Page, history: history, focused: core.NewSignal(w.cx, false)})
	})
}

func (w *workbench) moveDocumentationToWindow(tree *projectTree, history documentationHistory, close func()) {
	if _, ok := history.current(); !ok {
		return
	}
	w.cx.Batch(func() {
		tree.documentation.Set(history)
		close()
		tree.docks.show(documentationPaneID)
	})
	w.focusDock(tree, documentationPaneID, tree.docks.contentRefs[documentationPaneID].Focus)
}

func (w *workbench) quickDocumentationPopup(cx *core.Scope, tree *projectTree) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		popup := tree.docPopup.Get()
		if popup == nil {
			return nil
		}
		close := func() { tree.docPopup.Set(nil) }
		cx.Effect(func() {
			if w.active.Get() != popup.tab || popup.tab.version.Get() != popup.version ||
				popup.tab.caret.Get() != popup.position || w.openDialog.Get() != "" {
				close()
			}
		})
		tr := locales.For(cx)
		return core.Overlay{TestID: "documentation.popup", Role: core.RoleRegion, LabelFunc: tr.SettingsQuickDocumentation,
			AnchorBounds: func() core.Bounds { return popup.anchor }, Placement: core.PlaceBottom,
			Align: core.AlignStart, Offset: 4, Margin: 8, HoldToRoom: true, PointerEvents: core.PointerEventsAuto,
			OnPressOutside: func(core.Point) { close() },
			OnCancel: func() {
				close()
				w.focusActiveEditor()
			},
			Style:     core.Style{MinWidth: core.Pt(300), MaxWidth: core.Pt(500), MaxHeight: core.Pt(500), CornerRadius: 8, BorderWidth: 1, Overflow: core.Hidden},
			StyleFunc: func() core.Style { return documentationSurface(cx) },
			Children: []core.Node{
				core.View{Ref: &popup.ref, TestID: "documentation.popup-focus", Focusable: func() bool { return true },
					OnFocusIn: func() { popup.focused.Set(true) }, OnFocusOut: func() { popup.focused.Set(false) },
					Children: []core.Node{w.documentationContent(cx, tree, popup.history, close, true)}},
			}}
	})
}

func documentationSurface(cx *core.Scope) core.Style {
	p := cx.Palette()
	bg := p.Colors["popup"]
	if bg == 0 {
		bg = p.Colors["raised"]
	}
	return core.Style{Background: bg, BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
}

func (w *workbench) documentationView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	return core.View{TestID: "documentation.tool-window", Role: core.RoleRegion, LabelFunc: tr.Documentation,
		Style: fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{CornerRadius: w.metrics().radius, Background: w.toolWindowSurface(cx)}
		},
		Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Padding: core.Symmetric(0, 12)}),
				StyleFunc: func() core.Style { return core.Style{Height: core.Pt(w.metrics().header)} },
				Children: []core.Node{
					core.Text{ContentFunc: tr.Documentation, MaxLines: 1, Style: core.Style{FontWeight: ui.Semibold},
						StyleFunc: func() core.Style { return w.textStyle(bodySize) }},
					core.View{Style: fill},
					w.dockControls(cx, tree, documentationPaneID, "documentation.hide", tr.HideToolWindow),
				}},
			core.Show{When: func() bool { _, ok := tree.documentation.Get().current(); return ok },
				Then: func(cx *core.Scope) core.Node {
					return w.documentationContent(cx, tree, tree.documentation, nil, false)
				},
				Else: func(cx *core.Scope) core.Node {
					return core.View{TestID: "documentation.empty", Style: core.Style{Padding: core.All(16)},
						Children: []core.Node{core.Text{ContentFunc: tr.NoDocumentation, Style: core.Style{Color: core.ColorTextMuted}}}}
				},
			},
		}}
}

func (w *workbench) documentationContent(cx *core.Scope, tree *projectTree, history *core.Signal[documentationHistory],
	close func(), quick bool) core.Node {
	tr := locales.For(cx)
	step := func(delta int) { history.Set(history.Get().step(delta)) }
	canBack := func() bool { return history.Get().index > 0 }
	canForward := func() bool {
		history := history.Get()
		return history.index >= 0 && history.index < len(history.entries)-1
	}
	hasSource := func() bool {
		entry, _ := history.Get().current()
		return entry.source.Path != ""
	}
	externalURL := func() string {
		entry, _ := history.Get().current()
		raw := strings.TrimSpace(entry.externalURL)
		if raw == "" {
			return ""
		}
		if u, err := url.Parse(raw); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
			return raw
		}
		return ""
	}
	editSource := func() {
		if entry, ok := history.Get().current(); ok && entry.source.Path != "" {
			if close != nil {
				close()
			}
			w.openSourceLocation(tree, entry.source)
		}
	}
	openExternal := func() {
		if target := externalURL(); target != "" {
			w.cx.OpenURL(target, nil)
		}
	}
	transfer := func() { w.moveDocumentationToWindow(tree, history.Get(), close) }
	cx.Effect(func() {
		focused := close == nil && w.pane.Get() == documentationPaneID
		if quick {
			popup := tree.docPopup.Get()
			focused = popup != nil && popup.history == history && popup.focused.Get()
		}
		if focused && w.openDialog.Get() == "" {
			cx.OnKeyWith("left", core.KeyOptions{When: core.KeyAlways}, func() { step(-1) })
			cx.OnKeyWith("right", core.KeyOptions{When: core.KeyAlways}, func() { step(1) })
			cx.OnKeyWith("f4", core.KeyOptions{When: core.KeyAlways}, editSource)
		}
	})
	back := iconButton(cx, "documentation.back", tr.DocumentationBack, icons.Left, 24, func() { step(-1) })
	back.Disabled = func() bool { return !canBack() }
	forward := iconButton(cx, "documentation.forward", tr.DocumentationForward, icons.Right, 24, func() { step(1) })
	forward.Disabled = func() bool { return !canForward() }
	edit := iconButton(cx, "documentation.edit-source", tr.DocumentationEditSource, icons.Edit, 24, editSource)
	source := core.Show{When: hasSource, Then: func(*core.Scope) core.Node { return edit }}
	extBtn := core.Show{When: func() bool { return externalURL() != "" }, Then: func(*core.Scope) core.Node {
		return iconButton(cx, "documentation.external", tr.DeploymentOpenInBrowser, icons.ExternalLink, 24, openExternal)
	}}
	buttons := []core.Node{back, forward, core.View{Style: fill}, source, extBtn}
	if quick {
		more := iconButton(cx, "documentation.more", tr.WelcomeMoreActions, icons.More, 24, nil)
		buttons = []core.Node{core.View{Style: fill}, source,
			menuButton(more, func() []desktop.MenuItem {
				icon := func(name icons.Name) desktop.MenuIcon { return desktop.MenuIcon{SVG: name.SVG(cx.Dark(), 16)} }
				items := []desktop.MenuItem{
					{Label: tr.ShowInDocumentationToolWindow(), Icon: icon(icons.OpenInToolWindow), Shortcut: w.primaryShortcut(w.actions.byID(quickDocumentationID)), OnSelect: transfer},
				}
				if externalURL() != "" {
					items = append(items, desktop.MenuItem{Label: tr.DeploymentOpenInBrowser(), Icon: icon(icons.ExternalLink), OnSelect: openExternal})
				}
				items = append(items,
					desktop.MenuItem{Separator: true},
					desktop.MenuItem{Label: tr.DocumentationBack(), Icon: icon(icons.Left), Disabled: !canBack(), OnSelect: func() { step(-1) }},
					desktop.MenuItem{Label: tr.DocumentationForward(), Icon: icon(icons.Right), Disabled: !canForward(), OnSelect: func() { step(1) }},
				)
				return items
			}, core.AlignEnd, nil),
		}
	} else if close != nil {
		buttons = append(buttons, iconButton(cx, "editor.quickDocumentation.open", tr.ShowInDocumentationToolWindow, icons.OpenInToolWindow, 24, transfer))
	}

	document := core.NewMemoFunc(cx, func() textview.Document {
		entry, _ := history.Get().current()
		return markdown.Parse(entry.content).Content
	}, nil)
	entryLanguage := func() string {
		entry, _ := history.Get().current()
		if entry.language != "" {
			return entry.language
		}
		if entry.path != "" {
			return editorLanguage(w.detectFileType(entry.path, ""))
		}
		return ""
	}
	fallbackHighlighter := highlight.New(cx)
	docHighlighter := func(code textview.CodeBlock) []textview.Highlight {
		return w.highlightDocumentationCode(cx, code, entryLanguage(), fallbackHighlighter)
	}

	bodyStyle := fill
	scrollStyle := fill
	contentStyle := core.Style{Padding: core.Edges{Top: 10, Right: 14, Bottom: 8, Left: 14}}
	if quick {
		contentStyle = core.Style{Padding: core.Edges{Top: 8, Right: 14, Bottom: 4, Left: 14}}
	}
	if close != nil {
		height := core.Points(290)
		if quick {
			height = 456
		}
		bodyStyle = core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}
		scrollStyle = core.Style{FlexShrink: core.Shrink(1), MaxHeight: core.Pt(height)}
	}
	return core.View{Style: bodyStyle, Children: []core.Node{
		core.Scroll{TestID: "documentation.scroll", Style: scrollStyle,
			Children: []core.Node{
				ui.TextView{TestID: "documentation.content", DocumentFunc: document.Get,
					Selectable: true, Highlighter: docHighlighter,
					StyleOf: func(part textview.Part) core.Style {
						p := cx.Palette()
						font := w.currentEditorFont.Get()
						codeBg := p.Colors["raised"]
						if codeBg == 0 {
							codeBg = p.Surface
						}
						switch part {
						case textview.PartRoot:
							return contentStyle.Merge(core.Style{
								FontFamily: uiFont, FontSize: bodySize, LineHeight: bodySize * 1.5,
								Color: p.Colors["strong"], Gap: 6,
							})
						case textview.PartParagraph:
							return core.Style{}
						case textview.PartHeading, textview.PartHeading1, textview.PartHeading2, textview.PartHeading3, textview.PartHeading4:
							return core.Style{
								FontFamily: uiFont, FontSize: bodySize, FontWeight: ui.Semibold,
								Color: p.Colors["strong"], Margin: core.Edges{Top: 4, Bottom: 0},
							}
						case textview.PartCodeBlock:
							return core.Style{
								Background:   codeBg,
								CornerRadius: 4,
								BorderWidth:  1,
								BorderColor:  p.Colors["popupBorder"],
							}
						case textview.PartCodeBlockScroll:
							return core.Style{
								Padding: core.Symmetric(6, 10),
							}
						case textview.PartCodeBlockCode:
							return core.Style{
								FontFamily:   font.fontFamily(),
								FontWeight:   core.FontWeight(font.MainWeight),
								FontFeatures: font.fontFeatures(),
								FontSize:     bodySize,
								LineHeight:   bodySize * 1.45,
								Color:        p.Colors["editorText"],
							}
						case textview.PartCode:
							return core.Style{
								FontFamily:   font.fontFamily(),
								FontWeight:   core.FontWeight(font.MainWeight),
								FontFeatures: font.fontFeatures(),
								FontSize:     labelSize,
								Color:        p.Colors["editorText"],
								Background:   codeBg,
							}
						case textview.PartRule:
							return core.Style{
								Height:     core.Pt(1),
								Background: p.Colors["popupBorder"],
								Margin:     core.Symmetric(4, 0),
							}
						case textview.PartLink:
							return core.Style{Color: p.Colors["link"]}
						default:
							return core.Style{}
						}
					},
					OnLinkPress: func(event textview.LinkPressEvent) { w.openDocumentationLink(cx, tree, history, close, event.URL) },
					RenderImage: func(_ *core.Scope, image textview.Image) core.Node { return core.Text{Content: image.Alt} },
				},
			}},
		core.View{Role: core.RoleToolbar, LabelFunc: tr.Documentation,
			Style: row.Merge(core.Style{Gap: 2, Padding: core.Symmetric(3, 6), FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				if quick {
					return core.Style{Padding: core.Edges{Top: 0, Right: 8, Bottom: 4, Left: 8}}
				}
				bg := p.Colors["popup"]
				if bg == 0 {
					bg = p.Colors["raised"]
				}
				return core.Style{
					Background:  bg,
					Borders:     core.Edges{Top: 1},
					BorderColor: p.Colors["popupBorder"],
				}
			}, Children: buttons},
	}}
}

func (w *workbench) openDocumentationLink(cx *core.Scope, tree *projectTree, history *core.Signal[documentationHistory],
	close func(), target string) {
	current, ok := history.Get().current()
	if !ok {
		return
	}
	u, err := url.Parse(strings.TrimSpace(target))
	if err != nil {
		return
	}
	switch u.Scheme {
	case "https", "http", "mailto":
		w.cx.OpenURL(target, nil)
		return
	}
	source := current.path
	if current.source.Path != "" {
		source = current.source.Path
	}
	path, anchor, ok := markdown.LocalPath(tree.root.Path, source, target)
	if !ok {
		return
	}
	var position *editor.Position
	if match := markdownLineFragment.FindStringSubmatch(anchor); len(match) > 0 {
		line, err := strconv.ParseUint(match[1], 10, 31)
		if err == nil && line > 0 {
			position = &editor.Position{Line: int(line - 1)}
		}
	}
	open := func() {
		if close != nil {
			close()
		}
		w.openEditor(tree.root, path, editorOpening{position: position})
	}
	if position == nil || !goFile(path) || tree.tools == nil {
		open()
		return
	}
	owner, snapshot, session := cx.Context(), w.goDocuments(tree), w.startGoSession(tree)
	go func() {
		ctx, cancel := context.WithTimeout(owner, 10*time.Second)
		defer cancel()
		client, err := session.wait(ctx)
		if err == nil {
			err = snapshot.sync(ctx, client)
		}
		var entry documentationEntry
		if err == nil {
			at := workspace.Position(*position)
			source := snapshot.files[path]
			if source == "" {
				if doc, readErr := tree.root.OpenDocument(path); readErr == nil {
					source = doc.Text
				}
			}
			for _, symbol := range workspace.Outline("go", source).Symbols {
				if symbol.NameAt.Line == at.Line {
					at = symbol.NameAt
					break
				}
			}
			entry, _ = lookupDocumentation(client, ctx, path, at)
		}
		cx.Post(func() {
			if owner.Err() != nil || w.project.Get() != tree {
				return
			}
			h := history.Get()
			if latest, ok := h.current(); !ok || latest != current {
				return
			}
			if entry.content == "" {
				open()
				return
			}
			history.Set(h.push(entry))
		})
	}()
}

var (
	reJavaSigStaticField = regexp.MustCompile(`^\s*(?:@[A-Za-z0-9_.]+\s+)*(?:(?:private|protected|public|final|transient|volatile)\s+)*static\s+(?:(?:final|transient|volatile)\s+)*[A-Za-z0-9_<>,\[\].?]+\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:$|[=;])`)
	reJavaSigField       = regexp.MustCompile(`^\s*(?:@[A-Za-z0-9_.]+\s+)*(?:private|protected|public)\s+(?:final\s+)?[A-Za-z0-9_<>,\[\].?]+\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:$|[=;])`)
	reJavaSigMethod      = regexp.MustCompile(`\b([a-zA-Z_][a-zA-Z0-9_]*)\s*\(`)
)

func normalizeDocumentationCodeLanguage(blockLang, fallbackLang string) string {
	lang := strings.ToLower(strings.TrimSpace(blockLang))
	if lang == "" {
		lang = strings.ToLower(strings.TrimSpace(fallbackLang))
	}
	switch lang {
	case "golang":
		return "go"
	case "py":
		return "python"
	case "ts", "tsx", "typescriptreact":
		return "typescript"
	case "js", "jsx", "javascriptreact":
		return "javascript"
	case "rs":
		return "rust"
	case "kt", "kts":
		return "kotlin"
	case "cs", "c#":
		return "csharp"
	case "c++", "cc", "cxx":
		return "cpp"
	case "sh", "bash", "zsh", "shellscript":
		return "shell"
	case "yml":
		return "yaml"
	case "md":
		return "markdown"
	}
	return lang
}

// applyJavaSignatureSemanticRoles enriches standalone Java/Kotlin hover signature
// snippets (which typically omit trailing semicolons or method bodies, such as
// `private static Logger LOGGER` or `public void execute(int count)`) so static
// fields, constants, instance fields, methods, and types receive the same color
// scheme roles as the editor.
func applyJavaSignatureSemanticRoles(source string, lines [][]editorSyntaxSpan) {
	sourceLines := strings.Split(source, "\n")
	for lineIdx, text := range sourceLines {
		if lineIdx >= len(lines) {
			break
		}
		spans := lines[lineIdx]
		markWord := func(word, roleName string, italic bool) {
			if word == "" {
				return
			}
			for _, loc := range reJavaIdentToken.FindAllStringIndex(text, -1) {
				if text[loc[0]:loc[1]] != word {
					continue
				}
				startCol := workspace.UTF16Len(text[:loc[0]])
				endCol := startCol + workspace.UTF16Len(word)
				replaced := false
				skip := false
				for i := range spans {
					sp := &spans[i]
					if sp.end <= startCol || sp.start >= endCol {
						continue
					}
					if sp.role == "syntaxKeyword" || sp.role == "syntaxString" || sp.role == "syntaxComment" || sp.role == "syntaxDocComment" {
						skip = true
						break
					}
					if sp.start == startCol && sp.end == endCol {
						sp.role = roleName
						if italic {
							sp.italic = true
						}
						replaced = true
						break
					}
				}
				if !skip && !replaced {
					spans = append(spans, editorSyntaxSpan{start: startCol, end: endCol, role: roleName, italic: italic})
				}
			}
		}
		if m := reJavaSigStaticField.FindStringSubmatch(text); len(m) >= 2 {
			name := m[1]
			roleName := "syntaxStaticField"
			if isAllUpperIdentifier(name) {
				roleName = "syntaxConstant"
			}
			markWord(name, roleName, true)
		} else if m := reJavaSigField.FindStringSubmatch(text); len(m) >= 2 {
			markWord(m[1], "syntaxProperty", false)
		}
		for _, m := range reJavaSigMethod.FindAllStringSubmatch(text, -1) {
			if len(m) >= 2 && !hoverNonNavigableKeywords[m[1]] {
				markWord(m[1], "syntaxFunction", false)
			}
		}
		lines[lineIdx] = spans
	}
}

func isAllUpperIdentifier(s string) bool {
	hasLetter := false
	for _, r := range s {
		if unicode.IsLetter(r) {
			hasLetter = true
			if !unicode.IsUpper(r) {
				return false
			}
		}
	}
	return hasLetter
}

func (w *workbench) highlightDocumentationCode(cx *core.Scope, code textview.CodeBlock, fallbackLang string, fallback textview.Highlighter) []textview.Highlight {
	if code.Code == "" {
		return nil
	}
	lang := normalizeDocumentationCodeLanguage(code.Language, fallbackLang)
	if lang == "" {
		if fallback != nil {
			return fallback(code)
		}
		return nil
	}
	var lines [][]editorSyntaxSpan
	switch lang {
	case "go":
		lines = lexGoSyntaxFast(code.Code, goLexStateNormal)
	case "go.mod", "go.work":
		lines = lexGoModuleSyntax(context.Background(), code.Code)
	default:
		lexer := lexers.Get(lang)
		if lexer == nil {
			lexer = lexers.Match(lang)
		}
		if lexer == nil {
			if fallback != nil {
				return fallback(code)
			}
			return nil
		}
		lines = lexEditorSyntax(context.Background(), chroma.Coalesce(lexer), code.Code, lang)
		if lang == "java" || lang == "kotlin" {
			applyJavaSignatureSemanticRoles(code.Code, lines)
		}
	}
	if len(lines) == 0 {
		if fallback != nil {
			return fallback(code)
		}
		return nil
	}
	colors := cx.Palette().Colors
	dark := cx.Dark()
	schemeID := w.editorColorSchemeID.Get()
	customSchemes := w.customEditorColorSchemes.Get()
	customScheme, hasCustom := customSchemes[schemeID]
	themeIdx := editorSyntaxThemeIndex(colors, dark)
	plainTextColor := colors["editorText"]
	return documentationSpansToHighlights(code.Code, lang, lines, colors, themeIdx, plainTextColor, hasCustom, customScheme)
}

func documentationSpansToHighlights(
	source, language string,
	lines [][]editorSyntaxSpan,
	colors map[string]core.Color,
	themeIdx int,
	plainTextColor core.Color,
	hasCustom bool,
	customScheme importedEditorScheme,
) []textview.Highlight {
	var out []textview.Highlight
	lineStartByte := 0
	for _, lineSpans := range lines {
		lineEndByte := len(source)
		if nl := strings.IndexByte(source[lineStartByte:], '\n'); nl >= 0 {
			lineEndByte = lineStartByte + nl
		}
		lineText := source[lineStartByte:lineEndByte]
		for _, span := range lineSpans {
			if span.end <= span.start {
				continue
			}
			style := resolveEditorSyntaxStyle(colors, language, span, themeIdx, hasCustom, customScheme)
			if !hasCustom && style.Color == plainTextColor && style.FontWeight == 0 && style.FontStyle == 0 && style.TextDecoration == 0 && style.Background == 0 {
				continue
			}
			sb := utf16ColumnToByte(lineText, span.start)
			eb := utf16ColumnToByte(lineText, span.end)
			if eb <= sb {
				continue
			}
			out = append(out, textview.Highlight{
				Start: lineStartByte + sb,
				End:   lineStartByte + eb,
				Style: style,
			})
		}
		if lineEndByte >= len(source) {
			break
		}
		lineStartByte = lineEndByte + 1
	}
	return out
}
