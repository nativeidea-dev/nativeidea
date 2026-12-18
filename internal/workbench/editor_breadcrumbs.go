package workbench

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) codeBreadcrumbs(cx *core.Scope, b *buffer, top bool) core.Node {
	if !breadcrumbLanguage(b.fileType) {
		return nil
	}
	chain := core.NewMemoFunc(cx, func() []symbolCrumb {
		prefs := w.breadcrumbPreferences.Get()
		if w.focusedViewMode() || prefs.Top != top || !prefs.shows(b.fileType) || b.markdown != nil && b.markdown.mode.Get() == markdownPreview {
			return nil
		}
		outline := b.outline.Get()
		if outline == nil || outline.path != b.path.Get() || outline.language != b.fileType || outline.version != b.version.Get() {
			return nil
		}
		return breadcrumbChain(outline.symbols, b.caret.Get())
	}, slices.Equal)
	return core.Show{When: func() bool { return len(chain.Get()) != 0 }, Then: func(cx *core.Scope) core.Node {
		return core.Scroll{Horizontal: true, HideIndicator: true, TestID: "editor-breadcrumbs",
			Role: core.RoleNavigation, LabelFunc: locales.For(cx).CodeBreadcrumbs,
			Style: core.Style{Height: core.Pt(24), FlexShrink: core.NoShrink},
			Children: []core.Node{
				core.View{Style: row.Merge(core.Style{Height: core.Pct(100), Padding: core.Symmetric(0, 8), Gap: 2}),
					StyleFunc: func() core.Style {
						font := w.currentEditorFont.Get()
						return core.Style{FontFamily: codeFont, FontSize: bodySize, FontFeatures: font.fontFeatures(), Color: role(cx, "textMuted")()}
					},
					Children: []core.Node{core.Each(chain.Get, func(crumb symbolCrumb) symbolCrumb { return crumb },
						func(cx *core.Scope, item func() symbolCrumb, index func() int) core.Node {
							label := func() string { return item().name }
							return core.Group{
								core.Show{When: func() bool { return index() > 0 }, Then: func(cx *core.Scope) core.Node {
									return icons.View(icons.ChevronRight, 10, role(cx, "textMuted"))
								}},
								base.Button{TestID: "editor-breadcrumbs.symbol", LabelFunc: label, Style: core.Style{Padding: core.Symmetric(2, 4), CornerRadius: 4},
									StyleFunc: func() core.Style { return hoverStyle(cx) }, OnPress: func(core.PressEvent) {
										if b != w.active.Get() {
											w.activateTab(b, false)
										}
										if b == w.active.Get() {
											w.jumpTo(b, item().at, true)
										}
									},
									Children: []core.Node{core.Text{ContentFunc: label}}},
							}
						})},
				},
			},
		}
	}}
}

type symbolCrumb struct {
	name string
	kind workspace.SymbolKind
	at   editor.Position
}

func breadcrumbChain(symbols []workspace.Symbol, caret editor.Position) []symbolCrumb {
	for _, symbol := range symbols {
		next := breadcrumbChain(symbol.Children, caret)
		contains := comparePosition(editor.Position(symbol.Start), caret) <= 0 &&
			comparePosition(caret, editor.Position(symbol.End)) < 0
		// Go's receiver methods appear under their type even when their
		// declarations are written below the type declaration.
		if contains || len(next) != 0 {
			return append([]symbolCrumb{{name: symbol.Name, kind: symbol.Kind, at: editor.Position(symbol.NameAt)}}, next...)
		}
	}
	return nil
}

func statusBreadcrumbChain(outline *fileOutline, path, language string, version uint64, caret editor.Position) []symbolCrumb {
	if outline == nil || outline.path != path || outline.language != language || outline.version != version {
		return nil
	}
	chain := breadcrumbChain(outline.symbols, caret)
	stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if len(chain) != 0 && chain[0].name == stem {
		chain = chain[1:]
	}
	return chain
}
