package workbench

import (
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/vim"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const vimSearchMatchLimit = 2000

type vimSearchMatch struct {
	start int
	end   int
}

func (w *workbench) vimBeginSearch(cx *core.Scope, b *buffer, forward bool) {
	direction := -1
	if forward {
		direction = 1
	}
	b.vimSearchDirection = direction
	b.vimSearchText.Set(w.vimRegisters.Get("/").Text)
	b.vimSearchActive.Set(true)
	cx.Post(func() {
		if !w.disposed && w.active.Get() == b && b.vimSearchActive.Get() {
			b.vimSearchRef.Focus()
		}
	})
}

func (w *workbench) vimSearchPrompt(cx *core.Scope, b *buffer) core.Node {
	return core.Show{When: b.vimSearchActive.Get, Then: func(cx *core.Scope) core.Node {
		cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() {
			b.vimSearchActive.Set(false)
			b.vimSearchError.Set("")
			b.ref.Focus()
		})
		return core.View{
			TestID: "vim.search",
			Style:  core.Style{Position: core.Absolute, Left: core.Pt(0), Right: core.Pt(0), Bottom: core.Pt(0), Height: core.Pt(w.metrics().control + 10), ZIndex: 8},
			StyleFunc: func() core.Style {
				return core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, Padding: core.Symmetric(4, 8),
					Background: cx.Palette().Colors["editorSurface"], BorderWidth: 1,
					BorderColor: cx.Palette().Colors["line"]}
			},
			Children: []core.Node{
				core.Text{TestID: "vim.search.prefix", ContentFunc: func() string { return vimSearchPrefix(b.vimSearchDirection) },
					StyleFunc: func() core.Style {
						font := w.currentEditorFont.Get()
						size, _ := editorFontLayout(font, b.fontZoom)
						return core.Style{FontFamily: font.fontFamily(), FontSize: size}
					}},
				ui.Input{Ref: &b.vimSearchRef, TestID: "vim.search.input", Label: locales.For(cx).FindText(),
					Value: b.vimSearchText.Get, OnChange: func(text string) {
						cx.Batch(func() {
							b.vimSearchText.Set(text)
							b.vimSearchError.Set("")
						})
					},
					NoAutoCorrect: true, HideIndicator: true, MaxLength: 10000,
					SubmitBehavior: core.SubmitBehaviorSubmit,
					OnSubmit:       func(string) { w.vimCommitSearch(b) },
					Style:          fill,
					StyleFunc: func() core.Style {
						font := w.currentEditorFont.Get()
						size, _ := editorFontLayout(font, b.fontZoom)
						return core.Style{FontFamily: font.fontFamily(), FontSize: size, Height: core.Pct(100), MinWidth: core.Pt(0)}
					},
				},
				core.Text{TestID: "vim.search.error", ContentFunc: b.vimSearchError.Get,
					StyleFunc: func() core.Style { return core.Style{Color: cx.Palette().Danger, FontSize: 12} }},
			},
		}
	}}
}

func vimSearchPrefix(direction int) string {
	if direction < 0 {
		return "?"
	}
	return "/"
}

func (w *workbench) vimCommitSearch(b *buffer) {
	query := b.vimSearchText.Get()
	if query == "" {
		query = w.vimRegisters.Get("/").Text
	}
	matches, err := vimFindMatches(b.text, query)
	if err != nil {
		b.vimSearchError.Set(err.Error())
		return
	}
	if query == "" {
		b.vimSearchActive.Set(false)
		b.ref.Focus()
		return
	}
	w.vimRegisters.Set("/", vim.Register{Text: query})
	b.vimSearchText.Set(query)
	b.vimSearchActive.Set(false)
	b.vimSearchError.Set("")
	if match, ok := vimSearchFrom(matches, currentVimOffset(b), b.vimSearchDirection); ok {
		w.vimSelectSearchMatch(b, match)
	} else {
		b.vimSearchCurrent = -1
	}
	b.ref.Focus()
}

func (w *workbench) vimRepeatSearch(b *buffer, sameDirection bool) {
	query := w.vimRegisters.Get("/").Text
	if query == "" {
		return
	}
	matches, err := vimFindMatches(b.text, query)
	if err != nil {
		return
	}
	direction := b.vimSearchDirection
	if !sameDirection {
		direction = -direction
	}
	if match, ok := vimSearchFrom(matches, currentVimOffset(b), direction); ok {
		w.vimSelectSearchMatch(b, match)
	}
}

func vimFindMatches(text, query string) ([]vimSearchMatch, error) {
	if query == "" {
		return nil, nil
	}
	pattern, err := compileVimSearchPattern(query)
	if err != nil {
		return nil, err
	}
	return pattern.findMatches(text, vimSearchMatchLimit), nil
}

func vimSearchFrom(matches []vimSearchMatch, caret, direction int) (vimSearchMatch, bool) {
	if len(matches) == 0 {
		return vimSearchMatch{}, false
	}
	if direction < 0 {
		for i := len(matches) - 1; i >= 0; i-- {
			if matches[i].start < caret {
				return matches[i], true
			}
		}
		return matches[len(matches)-1], true
	}
	for _, match := range matches {
		if match.start > caret {
			return match, true
		}
	}
	return matches[0], true
}

func currentVimOffset(b *buffer) int {
	selections := b.ref.Selections()
	if len(selections) == 0 {
		return 0
	}
	return workspace.IndexText(b.text).Offset(workspace.Position(selections[len(selections)-1].Head))
}

func (w *workbench) vimSelectSearchMatch(b *buffer, match vimSearchMatch) {
	index := workspace.IndexText(b.text)
	position := editor.Position(index.Position(match.start))
	b.vimSearchCurrent = match.start
	b.ref.SetSelections([]editor.Selection{{Anchor: position, Head: position}})
	b.ref.RevealPosition(position, true)
}

func (w *workbench) vimSearchDecorations(cx *core.Scope, b *buffer) []editor.Decoration {
	query := w.vimRegisters.Get("/").Text
	if b.vimSearchActive.Get() {
		query = b.vimSearchText.Get()
	}
	if query == "" {
		return nil
	}
	b.version.Get()
	matches, err := vimFindMatches(b.text, query)
	if err != nil || len(matches) == 0 {
		return nil
	}
	index := workspace.IndexText(b.text)
	decorations := make([]editor.Decoration, 0, len(matches))
	for _, match := range matches {
		role := "searchMatch"
		if match.start == b.vimSearchCurrent {
			role = "currentSearchMatch"
		}
		decorations = append(decorations, editor.Decoration{Range: editor.Range{
			Start: editor.Position(index.Position(match.start)), End: editor.Position(index.Position(match.end)),
		}, Style: core.Style{Background: cx.Palette().Colors[role]}})
	}
	return decorations
}
