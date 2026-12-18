package workbench

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/vim"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) vimBeginEx(cx *core.Scope, b *buffer) {
	b.vimExText.Set("")
	b.vimExError.Set("")
	b.vimExActive.Set(true)
	cx.Post(func() {
		if !w.disposed && w.active.Get() == b && b.vimExActive.Get() {
			b.vimExRef.Focus()
		}
	})
}

func (w *workbench) vimExPrompt(cx *core.Scope, b *buffer) core.Node {
	return core.Show{When: b.vimExActive.Get, Then: func(cx *core.Scope) core.Node {
		cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() {
			b.vimExActive.Set(false)
			b.vimExError.Set("")
			b.ref.Focus()
		})
		return core.View{
			TestID: "vim.ex",
			Style:  core.Style{Position: core.Absolute, Left: core.Pt(0), Right: core.Pt(0), Bottom: core.Pt(0), Height: core.Pt(w.metrics().control + 10), ZIndex: 8},
			StyleFunc: func() core.Style {
				return core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, Padding: core.Symmetric(4, 8),
					Background: cx.Palette().Colors["editorSurface"], BorderWidth: 1,
					BorderColor: cx.Palette().Colors["line"]}
			},
			Children: []core.Node{
				core.Text{TestID: "vim.ex.prefix", Content: ":", StyleFunc: func() core.Style {
					font := w.currentEditorFont.Get()
					size, _ := editorFontLayout(font, b.fontZoom)
					return core.Style{FontFamily: font.fontFamily(), FontSize: size}
				}},
				ui.Input{Ref: &b.vimExRef, TestID: "vim.ex.input", Label: locales.For(cx).VimExCommandPrompt(),
					Value: b.vimExText.Get, OnChange: func(text string) {
						cx.Batch(func() {
							b.vimExText.Set(text)
							b.vimExError.Set("")
						})
					},
					NoAutoCorrect: true, HideIndicator: true, MaxLength: 10000,
					SubmitBehavior: core.SubmitBehaviorSubmit,
					OnSubmit:       func(string) { w.vimCommitEx(b) },
					Style:          fill,
					StyleFunc: func() core.Style {
						font := w.currentEditorFont.Get()
						size, _ := editorFontLayout(font, b.fontZoom)
						return core.Style{FontFamily: font.fontFamily(), FontSize: size, Height: core.Pct(100), MinWidth: core.Pt(0)}
					},
				},
				core.Text{TestID: "vim.ex.error", ContentFunc: b.vimExError.Get,
					StyleFunc: func() core.Style { return core.Style{Color: cx.Palette().Danger, FontSize: 12} }},
			},
		}
	}}
}

func (w *workbench) vimCommitEx(b *buffer) {
	command := strings.TrimSpace(b.vimExText.Get())
	if command == "" {
		b.vimExActive.Set(false)
		b.ref.Focus()
		return
	}
	w.vimRegisters.Set(":", vim.Register{Text: command})
	b.vimExActive.Set(false)
	b.ref.Focus()
	if !w.vimExecuteEx(b, command) {
		b.vimExError.Set(locales.VimExCommandUnknown(w.cx, command))
		b.vimExActive.Set(true)
		w.cx.Post(func() {
			if b.vimExActive.Get() && w.active.Get() == b {
				b.vimExRef.Focus()
			}
		})
	}
}

func (w *workbench) vimRepeatExCommand(b *buffer) {
	if command := w.vimRegisters.Get(":").Text; command != "" {
		w.vimExecuteEx(b, command)
	}
}

func (w *workbench) vimExecuteEx(b *buffer, command string) bool {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return true
	}
	switch fields[0] {
	case "w", "write", "wa", "wall":
		w.saveAll()
		return true
	case "q", "quit":
		w.runTabAction(closeTabID, b)
		return true
	case "qa", "qall":
		return w.runActionIn(closeAllTabsID, "editor")
	case "wq", "x", "xit":
		if b == nil {
			return false
		}
		w.saveBeforeClose(w.allTabs(), func(saved bool) {
			if saved && !w.disposed {
				w.runTabAction(closeTabID, b)
			}
		})
		return true
	case "action":
		if len(fields) < 2 {
			return false
		}
		id := fields[1]
		if mapped, ok := ideaKeymapActions[id]; ok {
			id = mapped
		}
		if !slices.ContainsFunc(w.actions, func(action workbenchAction) bool { return action.id == id }) {
			return false
		}
		return w.runActionIn(id, "editor")
	default:
		return false
	}
}
