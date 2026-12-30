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

const selectionOccurrenceDebounce = 150 * time.Millisecond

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

const editorHoverLeaveGraceDelay = 180 * time.Millisecond

type editorHoverTarget struct {
	valid       bool
	version     uint64
	scroll      core.Point
	rng         editor.Range
	pluginRange *editor.Range
	position    editor.Position
	diags       []editor.Diagnostic
	wantDoc     bool
}

func hoverDiagnosticsEqual(a, b []editor.Diagnostic) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Range != b[i].Range ||
			a[i].Severity != b[i].Severity ||
			a[i].Message != b[i].Message ||
			a[i].Source != b[i].Source ||
			a[i].Code != b[i].Code {
			return false
		}
	}
	return true
}

func effectiveHoverRange(event editor.HoverEvent, diags []editor.Diagnostic) editor.Range {
	if event.Range.Start != event.Range.End {
		return event.Range
	}
	if len(diags) > 0 {
		rng := diags[0].Range
		for _, d := range diags[1:] {
			if comparePosition(d.Range.Start, rng.Start) < 0 {
				rng.Start = d.Range.Start
			}
			if comparePosition(d.Range.End, rng.End) > 0 {
				rng.End = d.Range.End
			}
		}
		return rng
	}
	return editor.Range{Start: event.Position, End: event.Position}
}

func (t editorHoverTarget) sameSymbol(other editorHoverTarget, pos editor.Position) bool {
	if !t.valid || !other.valid {
		return false
	}
	if t.version != other.version || t.scroll != other.scroll || t.wantDoc != other.wantDoc {
		return false
	}
	if t.rng == other.rng {
		if t.rng.Start != t.rng.End {
			return true
		}
		if t.position == other.position {
			return true
		}
	}
	if t.rng.Start != t.rng.End && other.rng.Start != other.rng.End {
		return false
	}
	if t.pluginRange != nil && t.pluginRange.Start != t.pluginRange.End && positionInDiagnosticRange(pos, *t.pluginRange) {
		return true
	}
	return false
}

func boxMatchingPageY(boxes []editor.Bounds, pageY core.Points) (core.Bounds, bool) {
	if len(boxes) == 0 {
		return core.Bounds{}, false
	}
	if pageY > 0 {
		for _, b := range boxes {
			if b.Page.Size.Height > 0 && pageY >= b.Page.Origin.Y && pageY <= b.Page.Origin.Y+b.Page.Size.Height {
				return b.Page, true
			}
		}
	}
	for _, b := range boxes {
		if b.Page.Size.Width > 0 || b.Page.Size.Height > 0 {
			return b.Page, true
		}
	}
	return core.Bounds{}, false
}

func resolveHoverAnchor(tab *buffer, lineHeight core.Points, event editor.HoverEvent, diags []editor.Diagnostic, pluginRange *editor.Range) core.Bounds {
	anchor := event.PageBounds
	if anchor.Size.Width == 0 && anchor.Size.Height == 0 && len(diags) > 0 {
		if b, ok := boxMatchingPageY(tab.ref.RangeBounds(diags[0].Range), event.PagePosition.Y); ok {
			anchor = b
		}
	}
	if anchor.Size.Width == 0 && anchor.Size.Height == 0 && pluginRange != nil && pluginRange.Start != pluginRange.End {
		if b, ok := boxMatchingPageY(tab.ref.RangeBounds(*pluginRange), event.PagePosition.Y); ok {
			anchor = b
		}
	}
	if anchor.Size.Width == 0 && anchor.Size.Height == 0 {
		lineCount := strings.Count(tab.text, "\n") + 1
		if event.Position.Line >= 0 && event.Position.Line < lineCount {
			if b, ok := boxMatchingPageY(editorSingleLineBoxes(&tab.ref, tab.text, lineCount, event.Position.Line), event.PagePosition.Y); ok {
				anchor = b
				if event.PagePosition.X > 0 {
					anchor.Origin.X = event.PagePosition.X
					anchor.Size.Width = 1
				}
			}
		}
	}
	if anchor.Size.Width == 0 && anchor.Size.Height == 0 && (event.PagePosition.X > 0 || event.PagePosition.Y > 0) {
		lh := max(lineHeight, core.Points(16))
		anchor = core.Bounds{
			Origin: core.Point{X: event.PagePosition.X, Y: max(0, event.PagePosition.Y-lh/2)},
			Size:   core.Size{Width: 1, Height: lh},
		}
	}
	return anchor
}

func pointInHoverBounds(pt core.Point, b core.Bounds) bool {
	return b.Size.Width > 0 && b.Size.Height > 0 && pointInBounds(pt, b)
}

func pointInEditorRange(tab *buffer, rng editor.Range, pt core.Point) bool {
	if tab == nil || rng.Start == rng.End {
		return false
	}
	for _, box := range tab.ref.RangeBounds(rng) {
		if pointInHoverBounds(pt, box.Page) {
			return true
		}
	}
	return false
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
	if b == nil || b.document == nil {
		return workspace.IndexText("")
	}
	var v uint64
	if b.version != nil {
		v = b.version.GetUntracked()
	}
	if b.cachedIndexVersion == 0 || b.cachedIndexVersion != v || b.cachedIndex.Text != b.text {
		b.cachedIndex = workspace.IndexText(b.text)
		b.cachedIndexVersion = v
	}
	return b.cachedIndex
}

func (w *workbench) editorInsight(cx *core.Scope, tab *buffer, e *editor.Editor) (core.Node, func(*core.View)) {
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
	if isGo && !tab.isSystemReadOnly() {
		cx.Effect(func() {
			if len(usages.GetUntracked()) > 0 {
				usages.Set(nil)
			}
			if prefs().HideUsages || !tab.editorFocus.Get() || !isActive.Get() || w.openDialog.Get() != "" {
				return
			}
			position := tab.caret.Get()
			tab.selectionRev.Get()
			tab.version.Get()
			if tab.ref.SelectedText() != "" {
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
	editorCtx := cx.Context()
	var hoverEndRequest uint64
	var hoverRequest uint64
	var cancel context.CancelFunc
	var activeCtx context.Context
	var stopDelay func() bool
	var stopClose func() bool
	var activeTarget editorHoverTarget
	var activeAnchor core.Bounds
	var pendingHover bool

	hasDoc := func() bool {
		_, ok := documentation.Get().current()
		return ok
	}
	isOpen := func() bool {
		if len(hoverDiags.GetUntracked()) > 0 {
			return true
		}
		_, ok := documentation.GetUntracked().current()
		return ok
	}
	cancelClose := func() {
		hoverEndRequest++
		if stopClose != nil {
			stopClose()
			stopClose = nil
		}
	}
	cancelPending := func() {
		hoverRequest++
		pendingHover = false
		if stopDelay != nil {
			stopDelay()
			stopDelay = nil
		}
		if cancel != nil {
			cancel()
			cancel = nil
		}
		activeCtx = nil
	}
	clear := func() {
		cancelClose()
		cancelPending()
		activeTarget = editorHoverTarget{}
		activeAnchor = core.Bounds{}
		overlayHovered.Set(false)
		cx.Batch(func() {
			placement.Set(core.Bounds{})
			hoverDiags.Set(nil)
			documentation.Set(newDocumentationHistory())
		})
	}
	scheduleClose := func() {
		if overlayHovered.GetUntracked() {
			return
		}
		if !isOpen() {
			clear()
			return
		}
		cancelClose()
		request := hoverEndRequest
		cx.Run(func() {
			stopClose = cx.AfterFunc(editorHoverLeaveGraceDelay, func() {
				stopClose = nil
				if request == hoverEndRequest && !overlayHovered.GetUntracked() {
					clear()
				}
			})
		})
	}
	lookupQuickFixesForDiags := func(ctx context.Context, reqID uint64, tree *projectTree, version uint64, items []hoverDiagnosticItem) {
		if tab.isReadOnly() || ctx == nil {
			return
		}
		for i, item := range items {
			if item.quickFix != nil || item.diagnostic.Severity == editor.SeverityHint {
				continue
			}
			d := item.diagnostic
			w.lookupHoverQuickFix(cx, ctx, tree, tab, isGo, isUnifiedLSP, version, d, func(fix *hoverQuickFix) {
				if ctx.Err() != nil || reqID != hoverRequest || fix == nil {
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
	cx.Effect(func() {
		tab.version.Get()
		w.openDialog.Get()
		isActive.Get()
		if tree := w.project.Get(); tree != nil {
			tree.docPopup.Get()
			if tree.usagesPopup != nil {
				tree.usagesPopup.Get()
			}
		}
		prefs()
		if session := w.goDebugSession(); session != nil {
			session.stopped.Get()
			w.currentDebuggerDataViewPreferences()
		}
		clear()
	})
	cx.Effect(func() {
		if cx.Env().Lifecycle() != core.LifecycleActive {
			clear()
		}
	})
	cx.Effect(func() {
		tab.viewChanged.Get()
		if (isOpen() || pendingHover) && activeTarget.valid && tab.ref.ScrollOffset() != activeTarget.scroll {
			clear()
		}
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
		if cx.Env().Lifecycle() != core.LifecycleActive {
			clear()
			return
		}
		if overlayHovered.GetUntracked() && isOpen() {
			return
		}
		if isDefinitionHoverModifier(core.Untracked(cx, cx.Env().AppleKeys), event.Modifiers) || core.Untracked(cx, func() bool { return core.KeyHeld(cx, "mod") }) {
			clear()
			return
		}
		if session := w.goDebugSession(); session != nil && session.stopped.Get() != nil &&
			w.currentDebuggerDataViewPreferences().ValueTooltip && !event.Modifiers.Control && !event.Modifiers.Platform {
			clear()
			return
		}
		tree := w.project.Get()
		if w.active.Get() != tab || w.openDialog.Get() != "" || (tree != nil && (tree.docPopup.Get() != nil || (tree.usagesPopup != nil && tree.usagesPopup.Get() != nil))) {
			clear()
			return
		}
		diags := diagnosticsAtHover(event, e.Diagnostics)
		hasPluginHover := w.hasPluginHoverProviders(tab.fileType)
		wantDoc := !prefs().HideHover && ((tree != nil && event.Range.Start != event.Range.End && (isGo || isUnifiedLSP || w.hoverDocProvider != nil)) || hasPluginHover)
		if len(diags) == 0 && !wantDoc {
			if !overlayHovered.GetUntracked() {
				clear()
			}
			return
		}
		version := tab.version.Get()
		scroll := tab.ref.ScrollOffset()
		nextTarget := editorHoverTarget{
			valid:    true,
			version:  version,
			scroll:   scroll,
			rng:      effectiveHoverRange(event, diags),
			position: event.Position,
			diags:    diags,
			wantDoc:  wantDoc,
		}
		// Keep an already open or pending hover for the same symbol/range
		// rock-solid across minor mouse jitter and platform synthetic mouse
		// moves (e.g. Win32 WM_MOUSEMOVE after popup window creation/show).
		if (isOpen() || pendingHover) && activeTarget.sameSymbol(nextTarget, event.Position) {
			cancelClose()
			if !hoverDiagnosticsEqual(activeTarget.diags, diags) {
				activeTarget.diags = diags
				if isOpen() {
					if len(diags) == 0 {
						hoverDiags.Set(nil)
						if !isOpen() && !pendingHover {
							clear()
						}
					} else {
						prevItems := hoverDiags.GetUntracked()
						items := make([]hoverDiagnosticItem, len(diags))
						for i, d := range diags {
							items[i] = hoverDiagnosticItem{diagnostic: d}
							for _, prev := range prevItems {
								if prev.quickFix != nil &&
									prev.diagnostic.Range == d.Range &&
									prev.diagnostic.Severity == d.Severity &&
									prev.diagnostic.Message == d.Message &&
									prev.diagnostic.Source == d.Source &&
									prev.diagnostic.Code == d.Code {
									items[i].quickFix = prev.quickFix
									break
								}
							}
						}
						hoverDiags.Set(items)
						lookupQuickFixesForDiags(activeCtx, hoverRequest, tree, version, items)
					}
				}
			}
			return
		}
		clear()
		activeTarget = nextTarget
		pendingHover = true
		anchor := resolveHoverAnchor(tab, e.LineHeight, event, diags, nil)
		activeAnchor = anchor
		reqID := hoverRequest
		ctx, stop := context.WithCancel(editorCtx)
		cancel = stop
		activeCtx = ctx
		finishPending := func() {
			if reqID == hoverRequest {
				pendingHover = false
				if !isOpen() {
					activeTarget = editorHoverTarget{}
					activeAnchor = core.Bounds{}
				}
			}
		}
		// NSGo reports hover after the pointer has rested for 150 ms.
		delay := time.Duration(max(0, prefs().hoverDelay()-150)) * time.Millisecond
		cx.Run(func() {
			stopDelay = cx.AfterFunc(delay, func() {
				stopDelay = nil
				if ctx.Err() != nil || reqID != hoverRequest || w.active.Get() != tab || w.openDialog.Get() != "" || cx.Env().Lifecycle() != core.LifecycleActive {
					finishPending()
					return
				}
				if tab.version.Get() != version || tab.ref.ScrollOffset() != scroll {
					finishPending()
					return
				}
				if core.Untracked(cx, func() bool { return core.KeyHeld(cx, "mod") }) {
					finishPending()
					return
				}
				currentDiags := activeTarget.diags
				if anchor.Size.Width == 0 && anchor.Size.Height == 0 && len(currentDiags) > 0 {
					anchor = resolveHoverAnchor(tab, e.LineHeight, event, currentDiags, nil)
					activeAnchor = anchor
				}
				if len(currentDiags) > 0 {
					items := make([]hoverDiagnosticItem, len(currentDiags))
					for i, d := range currentDiags {
						items[i] = hoverDiagnosticItem{diagnostic: d}
					}
					cx.Batch(func() {
						placement.Set(anchor)
						hoverDiags.Set(items)
					})
					lookupQuickFixesForDiags(ctx, reqID, tree, version, items)
				}
				if !wantDoc {
					finishPending()
					return
				}
				if w.hoverDocProvider != nil {
					if entry, ok := w.hoverDocProvider(tab.path.Get(), tab.fileType, event.Position); ok && entry.content != "" {
						cx.Batch(func() {
							placement.Set(anchor)
							documentation.Set(newDocumentationHistory().push(entry))
						})
					}
					finishPending()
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
					return ctx.Err() != nil || reqID != hoverRequest || w.disposed || w.project.Get() != tree || w.active.Get() != tab || tab.version.Get() != version || tab.ref.ScrollOffset() != scroll || w.openDialog.Get() != "" || cx.Env().Lifecycle() != core.LifecycleActive
				}
				applyHoverEntry := func(entry documentationEntry, pluginRange *editor.Range) {
					defer finishPending()
					if staleHover() || entry.content == "" {
						return
					}
					if pluginRange != nil && pluginRange.Start != pluginRange.End {
						r := *pluginRange
						activeTarget.pluginRange = &r
					}
					box := anchor
					if box.Size.Width == 0 && box.Size.Height == 0 {
						box = resolveHoverAnchor(tab, e.LineHeight, event, activeTarget.diags, pluginRange)
					}
					if cur := placement.GetUntracked(); cur.Size.Width > 0 && cur.Size.Height > 0 && isOpen() {
						box = cur
					}
					activeAnchor = box
					cx.Batch(func() {
						placement.Set(box)
						documentation.Set(newDocumentationHistory().push(entry))
					})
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
						if ctx.Err() != nil {
							return
						}
						cx.Post(func() {
							applyHoverEntry(entry, pluginRange)
						})
					}()
					return
				}
				if isGo && len(pluginHovers) == 0 {
					if tree == nil || tree.tools == nil {
						finishPending()
						return
					}
					session, snapshot := w.startGoSession(tree), w.goDocuments(tree)
					go func() {
						reqCtx, reqCancel := context.WithTimeout(ctx, 15*time.Second)
						defer reqCancel()
						var entry documentationEntry
						if client, err := session.wait(reqCtx); err == nil && snapshot.sync(reqCtx, client) == nil {
							if goEntry, goErr := lookupDocumentation(client, reqCtx, path, workspace.Position(event.Position)); goErr == nil {
								entry = goEntry
							}
						}
						if ctx.Err() != nil {
							return
						}
						cx.Post(func() {
							applyHoverEntry(entry, nil)
						})
					}()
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
						if ctx.Err() != nil {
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
						if ctx.Err() != nil {
							return
						}
						var entry documentationEntry
						if pluginHandled && pluginMD != "" {
							entry = documentationEntry{
								content:  pluginMD,
								path:     path,
								language: editorLanguage(lang),
							}
						}
						cx.Post(func() {
							applyHoverEntry(entry, pluginRange)
						})
					}()
					return
				}
				finishPending()
			})
		})
	}
	bindPointer := func(text *core.View) {
		if text == nil {
			return
		}
		move, pressDown, mouseDown := text.OnMouseMove, text.OnPressDown, text.OnMouseDown
		text.OnMouseMove = func(event core.MouseEvent) {
			if move != nil {
				move(event)
			}
			if isDefinitionHoverModifier(core.Untracked(cx, cx.Env().AppleKeys), event.Modifiers) && !overlayHovered.GetUntracked() {
				if isOpen() || pendingHover {
					clear()
				}
				return
			}
			if event.PressedButton != core.MouseButtonNone || !activeTarget.valid {
				return
			}
			if stopClose != nil && (pointInHoverBounds(event.PagePosition, activeAnchor) ||
				pointInEditorRange(tab, activeTarget.rng, event.PagePosition) ||
				(activeTarget.pluginRange != nil && pointInEditorRange(tab, *activeTarget.pluginRange, event.PagePosition))) {
				cancelClose()
			}
		}
		text.OnPressDown = func(event core.PressEvent) {
			if isOpen() || pendingHover {
				clear()
			}
			if pressDown != nil {
				pressDown(event)
			}
		}
		text.OnMouseDown = func(event core.MouseButtonEvent) {
			if isOpen() || pendingHover {
				clear()
			}
			if mouseDown != nil {
				mouseDown(event)
			}
		}
	}
	overlay := core.Show{When: func() bool { return len(hoverDiags.Get()) > 0 || hasDoc() }, Then: func(cx *core.Scope) core.Node {
		tr := locales.For(cx)
		return core.Overlay{TestID: "editor.quickDocumentation", Role: core.RoleRegion, LabelFunc: tr.SettingsQuickDocumentation,
			AnchorBounds: placement.Get, Placement: core.PlaceTop, Align: core.AlignStart,
			Offset: 8, Margin: 8, HoldToRoom: true, PointerEvents: core.PointerEventsAuto,
			OnCancel: clear, OnPressOutside: func(core.Point) { clear() },
			OnMouseEnter: func(core.MouseEvent) {
				cancelClose()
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
					return core.Scroll{
						Style: core.Style{FlexShrink: core.Shrink(1), MaxHeight: core.Pt(180)},
						Children: []core.Node{
							w.hoverDiagnosticsSection(cx, tab, hoverDiags.Get, hasDoc, clear),
						},
					}
				}},
				core.Show{When: hasDoc, Then: func(cx *core.Scope) core.Node {
					return w.documentationContent(cx, w.project.Get(), documentation, clear, false)
				}},
			},
		}
	}}
	return overlay, bindPointer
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
			readOnly := tab.isReadOnly()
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
