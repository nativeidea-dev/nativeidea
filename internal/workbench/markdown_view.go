package workbench

import (
	"fmt"
	"github.com/nativeidea-dev/nativeidea/internal/markdown"
	"github.com/nativeidea-dev/nativeidea/internal/viewer"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/base/textview/highlight"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nativeidea-dev/nativeidea/internal/icons"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	markdownEditorID     = "markdown.editorOnly"
	markdownSplitID      = "markdown.editorAndPreview"
	markdownPreviewID    = "markdown.previewOnly"
	markdownStackedID    = "markdown.stacked"
	markdownSideID       = "markdown.sideBySide"
	editorIncreaseFontID = "editor.increaseFontSize"
	editorDecreaseFontID = "editor.decreaseFontSize"
	editorResetFontID    = "editor.resetFontSize"
)

type markdownMode string

const (
	markdownEditor  markdownMode = "editor"
	markdownSplit   markdownMode = "split"
	markdownPreview markdownMode = "preview"
)

type markdownState struct {
	mode                 *core.Signal[markdownMode]
	doc                  *core.Signal[*markdown.Document]
	preferPreview        *core.Signal[bool]
	ref, scroll, content core.Ref
	blocks               map[int]*core.Ref
	tableRows            map[markdownTableRow]*core.Ref
	offset               core.Point
	restoreOffset        *core.Point
	previewScrollTarget  *core.Points
	sourceScrollTarget   *core.Points
	lastSourceScroll     core.Points
	pendingPosition      *editor.Position
	search               *textview.Search
	findOpen             *core.Signal[bool]
	findQuery            *core.Signal[string]
	caseSensitive        *core.Signal[bool]
	wholeWord            *core.Signal[bool]
	regex                *core.Signal[bool]
	regexResults         *core.Signal[*markdown.Matches]
	regexIndex           *core.Signal[int]
	findComposing        *core.Signal[bool]
	findRef              core.Ref
	selected             *core.Signal[string]
	sourceSelection      *core.Signal[string]
	zoom                 *core.Signal[core.Points]
}

func newMarkdownState(cx *core.Scope, mode markdownMode) *markdownState {
	if mode != markdownPreview && mode != markdownEditor {
		mode = markdownSplit
	}
	return &markdownState{
		mode: core.NewSignal(cx, mode), doc: core.NewSignal(cx, (*markdown.Document)(nil)),
		preferPreview: core.NewSignal(cx, mode == markdownPreview),
		blocks:        map[int]*core.Ref{}, tableRows: map[markdownTableRow]*core.Ref{}, search: textview.NewSearch(cx),
		findOpen: core.NewSignal(cx, false), findQuery: core.NewSignal(cx, ""),
		caseSensitive: core.NewSignal(cx, false), wholeWord: core.NewSignal(cx, false),
		regex: core.NewSignal(cx, false), regexResults: core.NewSignal(cx, (*markdown.Matches)(nil)),
		regexIndex: core.NewSignal(cx, 0), findComposing: core.NewSignal(cx, false),
		selected: core.NewSignal(cx, ""), sourceSelection: core.NewSignal(cx, ""),
		zoom: core.NewSignal(cx, core.Points(0)),
	}
}

func (w *workbench) markdownActions() actionCatalog {
	reason := func(tr locales.Messages) string {
		if b := w.active.Get(); b == nil || (b.markdown == nil && b.svgPreview == nil) {
			return tr.RequiresMarkdown()
		}
		return ""
	}
	mode := func(id string, label func(locales.Messages) string, value markdownMode) workbenchAction {
		return workbenchAction{id: id, label: label, menu: locales.Messages.ViewMenu, reason: reason, radio: true,
			checked: func() bool {
				b := w.active.Get()
				if b == nil {
					return false
				}
				if b.markdown != nil {
					return b.markdown.mode.Get() == value
				}
				return b.svgPreview != nil && b.svgPreview.mode.Get() == value
			},
			run: func() {
				b := w.active.Get()
				if b == nil {
					return
				}
				if b.svgPreview != nil {
					w.setSVGPreviewMode(b, value)
					return
				}
				w.setMarkdownMode(b, value)
			}}
	}
	axis := func(id string, label func(locales.Messages) string, value base.Axis) workbenchAction {
		return workbenchAction{id: id, label: label, menu: locales.Messages.ViewMenu, radio: true,
			checked: func() bool { return w.markdownPreferences.Get().Axis == value }, run: func() {
				w.storeSetting(w.markdownPreferences.Update(func(s markdownPreferences) markdownPreferences {
					s.Axis = value
					return s
				}))
				w.focusActiveEditor()
			}}
	}
	zoom := func(id, shortcut string, label func(locales.Messages) string, step int) workbenchAction {
		return workbenchAction{id: id, label: label, menu: locales.Messages.ViewMenu, shortcut: shortcut,
			keyWhen: core.KeyAlways, editorOnly: true,
			reason: func(tr locales.Messages) string {
				if b := w.active.Get(); b == nil || b.markdown == nil || !b.markdown.wantsPreviewFind() {
					return tr.FocusMarkdownPreview()
				}
				return ""
			}, run: func() {
				b := w.active.Get()
				if step == 0 {
					b.markdown.zoom.Set(0)
				} else {
					b.markdown.zoom.Update(func(z core.Points) core.Points { return min(36, max(-6, z+core.Points(step))) })
				}
				b.viewChanged.Update(func(n uint64) uint64 { return n + 1 })
			}}
	}
	return actionCatalog{
		mode(markdownEditorID, locales.Messages.MarkdownEditorOnly, markdownEditor),
		mode(markdownSplitID, locales.Messages.MarkdownEditorAndPreview, markdownSplit),
		mode(markdownPreviewID, locales.Messages.MarkdownPreviewOnly, markdownPreview),
		axis(markdownSideID, locales.Messages.MarkdownSideBySide, base.Horizontal),
		axis(markdownStackedID, locales.Messages.MarkdownStacked, base.Vertical),
		zoom(editorIncreaseFontID, "alt+shift+.", locales.Messages.IncreaseFontSize, 1),
		zoom(editorDecreaseFontID, "alt+shift+,", locales.Messages.DecreaseFontSize, -1),
		zoom(editorResetFontID, "", locales.Messages.ResetFontSize, 0),
	}
}

func (w *workbench) setMarkdownMode(b *buffer, mode markdownMode) {
	m := b.markdown
	if m == nil || m.mode.Get() == mode {
		return
	}
	previous := m.mode.Get()
	m.mode.Set(mode)
	w.storeSetting(w.markdownDefault.Set(mode))
	m.preferPreview.Set(mode == markdownPreview)
	if mode == markdownPreview {
		position := b.caret.Get()
		m.pendingPosition = &position
	}
	if previous == markdownPreview && mode != markdownPreview {
		position := b.caret.Get()
		w.cx.Post(func() { b.ref.RevealPosition(position, false) })
	}
	b.viewChanged.Update(func(n uint64) uint64 { return n + 1 })
	w.focusActiveEditor()
}

func (w *workbench) markdownLayoutActions(cx *core.Scope, b *buffer) core.Node {
	controls := []struct {
		id   string
		mode markdownMode
		icon glyph
	}{
		{markdownEditorID, markdownEditor, icons.EditorOnly},
		{markdownSplitID, markdownSplit, icons.EditorPreview},
		{markdownPreviewID, markdownPreview, icons.PreviewOnly},
	}
	var buttons []core.Node
	tr := locales.For(cx)
	for _, ctl := range controls {
		a := w.actions.byID(ctl.id)
		button := iconButton(cx, ctl.id, func() string { return a.label(tr) }, ctl.icon, 24, func() {
			w.activateTab(b, false)
			w.runAction(ctl.id)
		})
		button.Selected = func() bool { return b.markdown.mode.Get() == ctl.mode }
		button.StyleFunc = func() core.Style {
			s := hoverStyle(cx)
			s.AriaSelected = &core.Style{Background: role(cx, "toolbarSelected")()}
			return s
		}
		buttons = append(buttons, button)
	}
	return core.View{Role: core.RoleToolbar, Label: tr.MarkdownLayout(), Style: row, Children: buttons}
}

func (w *workbench) markdownEditor(cx *core.Scope, b *buffer) core.Node {
	m := b.markdown
	source := core.NewHolder(cx, func(cx *core.Scope) core.Node { return w.textBufferEditor(cx, b) })
	preview := core.NewHolder(cx, func(cx *core.Scope) core.Node { return w.markdownPreviewView(cx, b) })
	type parseRequest struct {
		version     uint64
		path, draft string
	}
	pending := make(chan parseRequest, 1)
	ctx := cx.Context()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case req := <-pending:
				parsed := markdown.ParseForPath(req.path, req.draft)
				parsed.Version = req.version
				cx.Post(func() {
					if b.version.Get() == req.version && b.path.Get() == req.path {
						m.doc.Set(parsed)
						if m.pendingPosition != nil {
							position := *m.pendingPosition
							cx.Post(func() { m.revealSource(position) })
						}
					}
				})
			}
		}
	}()
	var enqueued parseRequest
	cx.Effect(func() {
		version, path := b.version.Get(), b.path.Get()
		settings := w.markdownPreferences.Get()
		if m.mode.Get() == markdownEditor && !settings.stickyLines(b.fileType) && settings.DisableCommands {
			return
		}
		if enqueued.version == version && enqueued.path == path {
			return
		}
		select {
		case <-pending:
		default:
		}
		enqueued = parseRequest{version: version, path: path, draft: b.text}
		pending <- enqueued
	})
	orientation := core.NewMemo(cx, func() base.Axis {
		if w.markdownPreferences.Get().Axis == base.Vertical {
			return base.Vertical
		}
		return base.Horizontal
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		axis := orientation.Get()
		size := func(i int) func() core.Points {
			return func() core.Points { return w.markdownSizes.Get()[axis][i] }
		}
		return base.ResizablePanelGroup{
			Axis: axis, TestID: "markdown-split", HandleLabel: locales.ResizeMarkdown(cx), Style: fill,
			HandleStyleFunc: func() core.Style { return core.Style{Background: cx.Palette().Colors["line"]} },
			OnResize: func(sizes []core.Points) {
				if len(sizes) == 2 {
					next := w.markdownSizes.Get()
					next[axis] = [2]core.Points{sizes[0], sizes[1]}
					w.storeSetting(w.markdownSizes.Set(next))
				}
			},
			Panels: []base.ResizablePanel{
				{Visible: func() bool { return m.mode.Get() != markdownPreview }, Size: size(0), Children: []core.Node{source.Place()}},
				{Visible: func() bool { return m.mode.Get() != markdownEditor }, Size: size(1), Children: []core.Node{preview.Place()}},
			},
		}
	})
}

// The native text renderer receives local image bytes through the workspace
// boundary. Mermaid's own image references must not initiate network reads.
type markdownPreviewAccess struct{}

func (markdownPreviewAccess) Allows(req core.AccessRequest) bool {
	return req.Permission != core.AccessNetwork && req.Permission != core.AccessWebView
}
func (markdownPreviewAccess) WebHosts() []string { return nil }

func (w *workbench) markdownPreviewView(cx *core.Scope, b *buffer) core.Node {
	m := b.markdown
	tr := locales.For(cx)
	cx.ProvideAccess(markdownPreviewAccess{})
	selectionMatches := w.watchMarkdownSelection(cx, b)
	selectionColors := func() markdown.MatchColors {
		return markdown.MatchColors{Match: markdownSelectionColor(cx), Selected: -1}
	}
	highlighter := highlight.New(cx)
	var findRequest uint64
	cx.Effect(func() {
		q := b.find.query.Get()
		open := b.find.open.Get()
		if m.findOpen.Get() {
			q = workspace.TextQuery{Text: m.findQuery.Get(), Case: m.caseSensitive.Get(), Words: m.wholeWord.Get(), Regex: m.regex.Get()}
			open = true
		}
		doc := m.doc.Get()
		findRequest++
		request := findRequest
		m.regexResults.Set(nil)
		if !open {
			m.search.Close()
			return
		}
		if q.Regex && q.Text != "" && doc != nil {
			m.search.Close()
			ctx := cx.Context()
			go func() {
				result := markdown.Scan(ctx, doc, q, 1000)
				cx.Post(func() {
					if findRequest == request {
						m.regexIndex.Set(0)
						m.regexResults.Set(result)
					}
				})
			}()
			return
		}
		m.search.SetQuery(q.Text)
		m.search.SetOptions(textview.FindOptions{CaseSensitive: q.Case, WholeWord: q.Words})
		m.search.Open()
	})
	blocks := func() []int {
		if doc := m.doc.Get(); doc != nil {
			n := len(doc.Content.Blocks) + len(doc.Content.Footnotes)
			indices := make([]int, n)
			for i := range indices {
				indices[i] = i
			}
			return indices
		}
		return nil
	}
	return core.View{Ref: &m.ref, TestID: "markdown-preview", Role: core.RoleRegion, Label: tr.MarkdownPreview(),
		Focusable: func() bool { return true }, Style: fill,
		OnFocusIn: func() { m.preferPreview.Set(true) },
		OnMouseDown: w.withMouseKeymap(func(core.MouseButtonEvent) {
			m.preferPreview.Set(true)
		}),
		OnKeyDown: func(e core.KeyEvent) bool {
			if e.Key == "escape" && m.findOpen.Get() {
				m.findOpen.Set(false)
				return true
			}
			return false
		},
		Children: []core.Node{
			core.Show{When: m.findOpen.Get, Then: func(cx *core.Scope) core.Node { return w.markdownFindBar(cx, b) }},
			core.Scroll{Ref: &m.scroll, TestID: "markdown-scroll", Style: fill, ContentOffset: m.offset,
				OnScroll: func(e core.ScrollEvent) {
					if !e.Stale {
						w.markdownScrolled(b, e)
					}
				},
				Children: []core.Node{core.View{Ref: &m.content, TestID: "markdown-preview-content", Selectable: true, Style: core.Style{Padding: core.All(18), Gap: 12},
					OnLayout: func(core.Bounds) {
						if m.restoreOffset != nil && m.doc.Get() != nil {
							cx.Post(func() { m.restorePreviewScroll() })
						}
					},
					OnTextSelection: func(s core.TextSelection) { m.selected.Set(s.Text) },
					Children: []core.Node{
						core.Each(blocks, func(i int) int { return i }, func(cx *core.Scope, index func() int, _ func() int) core.Node {
							i := index()
							ref := new(core.Ref)
							m.blocks[i] = ref
							cx.Cleanup(func() {
								if m.blocks[i] == ref {
									delete(m.blocks, i)
								}
							})
							document := core.NewMemoFunc(cx, func() textview.Document {
								d := m.doc.Get()
								if d == nil {
									return textview.Document{}
								}
								var rendered textview.Document
								if i < len(d.Content.Blocks) {
									rendered.Blocks = []textview.Block{d.Content.Blocks[i]}
								} else if n := i - len(d.Content.Blocks); n < len(d.Content.Footnotes) {
									rendered.Footnotes = []textview.Footnote{d.Content.Footnotes[n]}
								}
								if result := selectionMatches.Get(); result != nil && result.Doc == d {
									rendered = result.MarkDocument(rendered, i, selectionColors())
								}
								if result := m.regexResults.Get(); result != nil && result.Doc == d {
									rendered = result.MarkDocument(rendered, i, markdownFindColors(cx.Palette(), m.regexIndex.Get()))
								}
								if len(rendered.Blocks) == 1 && i < len(d.Spans) && d.Spans[i].Kind == "table" {
									if table, ok := rendered.Blocks[0].(textview.Table); ok && len(table.Rows)+2 == d.Spans[i].End-d.Spans[i].Start {
										rendered.Blocks[0] = markdownTableAnchors(i, table)
									}
								}
								return rendered
							}, nil)
							view := ui.TextView{TestID: "markdown-block", DocumentFunc: document.Get,
								Search: m.search, Selectable: true, Highlighter: func(code textview.CodeBlock) []textview.Highlight {
									highlights := highlighter(code)
									if result := selectionMatches.Get(); result != nil && result.Doc == m.doc.Get() {
										highlights = result.MarkCode(code, i, highlights, selectionColors())
									}
									if result := m.regexResults.Get(); result != nil && result.Doc == m.doc.Get() {
										return result.MarkCode(code, i, highlights, markdownFindColors(cx.Palette(), m.regexIndex.Get()))
									}
									return highlights
								},
								Plugins: []textview.Plugin{
									{RenderMath: func(cx *core.Scope, math textview.Math) core.Node {
										return w.markdownFormulaFallback(cx, m, math)
									}},
									{CodeLanguage: "mermaid", RenderCode: func(cx *core.Scope, code textview.CodeBlock) core.Node {
										return w.markdownDiagram(cx, b, code)
									}},
								},
								CodeBlockActions: []textview.CodeAction{{ID: textview.CopyAction, Label: tr.MarkdownCopyCode()}},
								RenderImage:      func(cx *core.Scope, im textview.Image) core.Node { return w.markdownImage(cx, b, im) },
								CustomSpan:       m.tableAnchorSpan,
								OnLinkPress:      func(e textview.LinkPressEvent) { w.openMarkdownLink(b, e.URL) },
								OnLayout: func(core.Bounds) {
									if position := m.pendingPosition; position != nil {
										cx.Post(func() { m.revealSource(*position) })
									}
								},
								StyleOf: func(part textview.Part) core.Style { return w.markdownPartStyle(cx, m, part) },
							}
							return core.View{Ref: ref, Children: []core.Node{view, markdownFootnoteBacklinks(cx, m, i)}}
						}),
					}}},
			},
		},
	}
}

func (w *workbench) markdownPreviewScale(m *markdownState) core.Points {
	return max(4, w.markdownPreferences.Get().previewFontSize()+m.zoom.Get()) / bodySize
}

func (w *workbench) markdownPartStyle(cx *core.Scope, m *markdownState, part textview.Part) core.Style {
	switch part {
	case textview.PartRoot:
		scale := w.markdownPreviewScale(m)
		return core.Style{FontFamily: uiFont, FontSize: bodySize * scale, LineHeight: codeLine * scale,
			Color: cx.Palette().Colors["editorText"]}
	case textview.PartHeading1, textview.PartHeading2, textview.PartHeading3, textview.PartHeading4, textview.PartHeading5, textview.PartHeading6:
		size := 26 - core.Points(part-textview.PartHeading1)*2
		scale := w.markdownPreviewScale(m)
		return core.Style{FontSize: size * scale, LineHeight: (size + 8) * scale}
	case textview.PartCodeBlockCode:
		return core.Style{FontFamily: codeFont, FontSize: bodySize * w.markdownPreviewScale(m),
			Padding: core.Edges{Top: 32, Left: 14, Right: 14, Bottom: 12}}
	case textview.PartCode:
		return core.Style{FontFamily: codeFont, FontSize: bodySize * w.markdownPreviewScale(m)}
	case textview.PartSearch:
		return core.Style{Background: cx.Palette().Colors["searchMatch"]}
	case textview.PartSearchSelected:
		return core.Style{Background: cx.Palette().Colors["currentSearchMatch"]}
	case textview.PartLink:
		return core.Style{Color: cx.Palette().Colors["link"]}
	}
	return core.Style{}
}

// TODO: switch to github.com/nsgo-dev/nsgo-rich/formula once upstream adapts to
// core.CurrentColor (driver.DeferredColor) in nsgo v0.6.1-nightly.20261216.
func (w *workbench) markdownFormulaFallback(cx *core.Scope, m *markdownState, math textview.Math) core.Node {
	tex := strings.TrimSpace(math.TeX)
	if math.Display {
		return core.View{
			TestID: "markdown-formula",
			StyleFunc: func() core.Style {
				p := cx.Palette().Colors
				return core.Style{
					Background:   p["currentLine"],
					BorderWidth:  1,
					BorderColor:  p["editorGutterBorder"],
					CornerRadius: 6,
					Padding:      core.Symmetric(8, 12),
					Margin:       core.Edges{Top: 6, Bottom: 6},
					AlignItems:   core.AlignCenter,
				}
			},
			Children: []core.Node{
				core.Text{
					Content: tex,
					StyleFunc: func() core.Style {
						scale := w.markdownPreviewScale(m)
						return core.Style{
							FontFamily: codeFont,
							FontSize:   bodySize * scale,
							LineHeight: codeLine * scale,
							FontStyle:  core.FontStyleItalic,
							Color:      cx.Palette().Colors["editorText"],
						}
					},
				},
			},
		}
	}
	return core.View{
		TestID: "markdown-formula",
		StyleFunc: func() core.Style {
			return core.Style{
				Background:   cx.Palette().Colors["currentLine"],
				CornerRadius: 4,
				Padding:      core.Symmetric(1, 5),
				AlignSelf:    core.AlignStart,
			}
		},
		Children: []core.Node{
			core.Text{
				Content: tex,
				StyleFunc: func() core.Style {
					scale := w.markdownPreviewScale(m)
					return core.Style{
						FontFamily: codeFont,
						FontSize:   bodySize * scale,
						LineHeight: codeLine * scale,
						FontStyle:  core.FontStyleItalic,
						Color:      cx.Palette().Colors["editorText"],
					}
				},
			},
		},
	}
}

func (w *workbench) markdownImage(cx *core.Scope, b *buffer, image textview.Image) core.Node {
	folder, source := b.disk.Folder(), b.disk.Path
	path, _, ok := markdown.LocalPath(folder.Path, source, image.Src)
	tr := locales.For(cx)
	var read func() (*viewer.Image, error)
	switch {
	case ok && workspace.IsImagePath(path):
		read = func() (*viewer.Image, error) {
			disk, err := folder.OpenEditorDocument(path, false)
			if err != nil {
				return nil, err
			}
			return viewer.ReadImage(disk)
		}
	case strings.HasPrefix(image.Src, "data:"):
		read = func() (*viewer.Image, error) { return embeddedMarkdownImage(image.Src) }
	default:
		u, err := url.Parse(image.Src)
		alt := core.Text{Content: image.Alt, StyleFunc: ui.Colored(role(cx, "textMuted"))}
		if err == nil && u.Host != "" && (u.Scheme == "" || u.Scheme == "http" || u.Scheme == "https") {
			return core.View{TestID: "markdown-image.blocked", Role: core.RoleImage, Label: tr.MarkdownRemoteImageBlocked(),
				Style: core.Style{AlignSelf: core.AlignStart, MinWidth: core.Pt(16), MinHeight: core.Pt(16),
					BorderWidth: 1, CornerRadius: 3, Padding: core.Symmetric(0, 3)},
				StyleFunc: func() core.Style { return core.Style{BorderColor: cx.Palette().Border} },
				Tooltip:   core.Text{Content: tr.MarkdownRemoteImageBlocked()},
				Children:  []core.Node{alt}}
		}
		return alt
	}
	loaded := core.NewSignal(cx, (*viewer.Image)(nil))
	message := core.NewSignal(cx, "")
	go func() {
		im, err := read()
		cx.Post(func() {
			if err != nil {
				message.Set(tr.ImageReadFailed(w.reason(err)))
				return
			}
			im.Prepare(cx, func(im *viewer.Image, err error) {
				if err != nil {
					message.Set(tr.ImageReadFailed(w.reason(err)))
				} else {
					loaded.Set(im)
				}
			})
		})
	}()
	return core.Dynamic(func(cx *core.Scope) core.Node {
		im := loaded.Get()
		if im == nil {
			return core.View{Tooltip: core.Text{ContentFunc: message.Get}, Children: []core.Node{core.Text{Content: image.Alt}}}
		}
		return w.markdownImageViewport(cx, b.markdown, image, im, func(err error) { message.Set(err.Error()) })
	})
}

var markdownLineFragment = regexp.MustCompile(`^L([0-9]+)`)

func (w *workbench) openMarkdownLink(b *buffer, target string) {
	if w.active.Get() != b {
		return
	}
	target = strings.TrimSpace(target)
	u, err := url.Parse(target)
	if err != nil {
		return
	}
	if u.Scheme == "https" || u.Scheme == "http" || u.Scheme == "mailto" {
		w.cx.OpenURL(target, nil)
		return
	}
	folder := b.disk.Folder()
	name, anchor, ok := markdown.LocalPath(folder.Path, b.disk.Path, target)
	if !ok {
		return
	}
	var position *editor.Position
	if u.Path != "" {
		if match := markdownLineFragment.FindStringSubmatch(anchor); len(match) > 0 {
			line, _ := strconv.ParseUint(match[1], 10, 31)
			position = &editor.Position{Line: max(0, int(line)-1)}
		}
	}
	if name == b.disk.Path && anchor != "" {
		if position != nil {
			w.jumpTo(b, *position, true)
		} else if doc := b.markdown.doc.Get(); doc != nil {
			if line, ok := doc.Anchors[anchor]; ok {
				w.jumpTo(b, editor.Position{Line: line}, true)
			} else if label, ok := strings.CutPrefix(anchor, "footnote-"); ok {
				for i, note := range doc.Content.Footnotes {
					if note.Label == label {
						b.markdown.revealBlock(len(doc.Content.Blocks) + i)
						break
					}
				}
			}
		}
		return
	}
	tree := w.project.Get()
	if filepath.IsAbs(b.path.Get()) {
		name = filepath.Join(folder.Path, name)
	}
	if position != nil {
		w.openEditor(tree.root, name, editorOpening{position: position})
		return
	}
	w.openEditor(tree.root, name, editorOpening{onReady: func(next *buffer) {
		if anchor == "" || next.markdown == nil {
			return
		}
		version, draft, request := next.version.Get(), next.text, w.request
		go func() {
			line, found := markdown.Parse(draft).Anchors[anchor]
			w.cx.Post(func() {
				if found && next == w.active.Get() && next.version.Get() == version && request == w.request {
					w.jumpTo(next, editor.Position{Line: line}, true)
				}
			})
		}()
	}})
}

func (m *markdownState) wantsPreviewFind() bool {
	return m.mode.Get() == markdownPreview || m.mode.Get() == markdownSplit && m.preferPreview.Get()
}

func (m *markdownState) stepFind(direction int) {
	if m.findComposing.Get() {
		return
	}
	if m.regex.Get() {
		if result := m.regexResults.Get(); result != nil && len(result.Hits) > 0 {
			index := (m.regexIndex.Get() + direction + len(result.Hits)) % len(result.Hits)
			m.regexIndex.Set(index)
			if ref := m.blocks[result.Hits[index].Row]; ref != nil {
				ref.Reveal(core.RevealOptions{Vertical: core.ScrollAlignNearest})
			}
		}
		return
	}
	if direction > 0 {
		m.search.Next()
	} else {
		m.search.Previous()
	}
}

func (w *workbench) showMarkdownFind(b *buffer) {
	m := b.markdown
	if q := strings.TrimSpace(m.selected.Get()); q != "" && !strings.Contains(q, "\n") {
		m.findQuery.Set(q)
	} else if m.findQuery.Get() == "" {
		m.findQuery.Set(w.lastFindQuery.Text)
		m.caseSensitive.Set(w.lastFindQuery.Case)
		m.wholeWord.Set(w.lastFindQuery.Words)
		m.regex.Set(w.lastFindQuery.Regex)
	}
	m.findOpen.Set(true)
	w.cx.Post(func() {
		if b == w.active.Get() && m.findOpen.Get() {
			m.findRef.Focus()
			m.findRef.SetSelection(0, core.UTF16Len(m.findQuery.Get()))
		}
	})
}

func (w *workbench) markdownFindBar(cx *core.Scope, b *buffer) core.Node {
	m, tr := b.markdown, locales.For(cx)
	close := func() {
		if m.findComposing.Get() {
			return
		}
		w.lastFindQuery = workspace.TextQuery{Text: m.findQuery.Get(), Case: m.caseSensitive.Get(), Words: m.wholeWord.Get(), Regex: m.regex.Get()}
		w.rememberSearch(m.findQuery.Get(), nil)
		m.findOpen.Set(false)
		m.ref.Focus()
	}
	cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, close)
	cx.OnKeyWith("enter", core.KeyOptions{When: core.KeyAlways}, func() { m.stepFind(1) })
	cx.OnKeyWith("shift+enter", core.KeyOptions{When: core.KeyAlways}, func() { m.stepFind(-1) })
	button := func(id string, label func() string, icon glyph, run func()) base.Button {
		return iconButton(cx, id, label, icon, 24, run)
	}
	matchCase := button("markdown-find.case", tr.MatchCase, icons.MatchCase, func() { m.caseSensitive.Set(!m.caseSensitive.Get()) })
	matchCase.Selected = m.caseSensitive.Get
	words := button("markdown-find.words", tr.WholeWords, icons.WholeWord, func() { m.wholeWord.Set(!m.wholeWord.Get()) })
	words.Selected = m.wholeWord.Get
	regex := button("markdown-find.regex", tr.RegularExpression, icons.Regex, func() { m.regex.Set(!m.regex.Get()) })
	regex.Selected = m.regex.Get
	return core.View{TestID: "markdown-find-bar", Style: row.Merge(core.Style{Padding: core.Symmetric(3, 6), Gap: 4}), Children: []core.Node{
		ui.Input{Ref: &m.findRef, TestID: "markdown-find-input", Label: tr.FindInFile(), Value: m.findQuery.Get, OnChange: m.findQuery.Set,
			OnCompositionChange: func(e core.Composition) { m.findComposing.Set(e.Composing) }, Style: fill},
		matchCase, words, regex,
		core.Text{TestID: "markdown-find-count", ContentFunc: func() string {
			if m.regex.Get() {
				if r := m.regexResults.Get(); r != nil {
					if r.Invalid {
						return tr.InvalidRegularExpression()
					}
					if len(r.Hits) > 0 {
						return fmt.Sprintf("%d/%d", m.regexIndex.Get()+1, len(r.Hits))
					}
				}
				return "0/0"
			}
			return fmt.Sprintf("%d/%d", m.search.Selected(), m.search.Count())
		}, Style: core.Style{FontSize: labelSize}},
		button("markdown-find.previous", tr.FindPreviousOccurrence, icons.Up, func() { m.stepFind(-1) }),
		button("markdown-find.next", tr.FindNextOccurrence, icons.Down, func() { m.stepFind(1) }),
		button("markdown-find.close", tr.Close, icons.Close, close),
	}}
}

func markdownFindColors(palette core.Palette, selected int) markdown.MatchColors {
	return markdown.MatchColors{Match: palette.Colors["searchMatch"], Current: palette.Colors["currentSearchMatch"], Selected: selected}
}
