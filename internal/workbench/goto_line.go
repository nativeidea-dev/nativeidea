package workbench

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

var lineCoordinates = regexp.MustCompile(`^([0-9]+)(?:\s*[:,]\s*([0-9]+))?$`)

func displayPosition(p editor.Position) string {
	return fmt.Sprintf("%d:%d", p.Line+1, p.Column+1)
}

func parsePosition(text string) (editor.Position, bool) {
	fields := lineCoordinates.FindStringSubmatch(strings.TrimSpace(text))
	if fields == nil {
		return editor.Position{}, false
	}
	if fields[2] == "" {
		fields[2] = "1"
	}
	// Both fields contain only digits. Atoi saturates on overflow, and the
	// editor clamps the resulting position to the document.
	line, _ := strconv.Atoi(fields[1])
	column, _ := strconv.Atoi(fields[2])
	if line == 0 || column == 0 {
		return editor.Position{}, false
	}
	return editor.Position{Line: line - 1, Column: column - 1}, true
}

type lineJump struct {
	document  *buffer
	invoker   *core.Ref
	target    *editor.Position
	composing *core.Signal[bool]
}

func (w *workbench) showGoToLine() {
	document := w.active.Get()
	if document == nil || w.lineJump != nil {
		return
	}
	w.lineJump = &lineJump{document: document, invoker: core.FocusedRef(w.cx), composing: core.NewSignal(w.cx, false)}
	w.openDialog.Set(gotoLineID)
}

func (w *workbench) goToLineDialog(cx *core.Scope) core.Node {
	return base.Dialog{Animation: core.ModalNone, TestID: "goto-line", LabelFunc: func() string { return locales.GoToLineTitle(cx) },
		Open: func() bool { return w.openDialog.Get() == gotoLineID },
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				w.openDialog.Set("")
			}
		},
		NoCloseOnEscape: true,
		OnCancel: func() {
			if jump := w.lineJump; jump != nil && !jump.composing.Get() {
				w.openDialog.Set("")
			}
		},
		OnClose: func() {
			jump := w.lineJump
			w.lineJump = nil
			if jump == nil || w.active.Get() != jump.document {
				return
			}
			if jump.target == nil {
				if jump.invoker != nil {
					jump.invoker.Focus()
				}
				return
			}
			w.jumpTo(jump.document, *jump.target, true)
		},
		LayerStyle:    core.Style{JustifyContent: core.JustifyStart},
		BackdropStyle: core.Style{Background: core.Transparent},
		PopupStyle:    core.Style{Width: core.Pt(340), BorderWidth: 1, CornerRadius: 10, Padding: core.All(16), Gap: 12},
		PopupStyleFunc: func() core.Style {
			p, size := cx.Palette(), cx.Env().Window()
			return core.Style{MaxWidth: core.Pt(max(0, size.Width-24)), Margin: core.Edges{Top: max(w.metrics().header, size.Height*.1)},
				Background: p.Colors["raised"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{core.Dynamic(w.goToLineForm)},
	}
}

func (w *workbench) goToLineForm(cx *core.Scope) core.Node {
	jump := w.lineJump
	if jump == nil {
		return nil
	}
	tr := locales.For(cx)
	entry := core.NewSignal(cx, displayPosition(jump.document.caret.GetUntracked()))
	field := new(core.Ref)
	cx.Effect(func() {
		if !jump.composing.Get() {
			cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() { w.openDialog.Set("") })
		}
	})
	invalid := func() bool { _, ok := parsePosition(entry.Get()); return !ok }
	submit := func(text string) {
		if p, ok := parsePosition(text); ok && !jump.composing.Get() {
			jump.target = &p
			w.openDialog.Set("")
		}
	}
	typeStyle := w.textStyle(bodySize)
	buttonStyle := core.Style{Height: core.Pt(w.metrics().control), MinWidth: core.Pt(72), CornerRadius: 4}
	return core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
		core.Text{Role: core.RoleHeader, Content: tr.GoToLineTitle(), Style: typeStyle.Merge(core.Style{FontWeight: ui.Semibold})},
		core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
			core.View{LabelFor: field, Style: core.Style{MaxWidth: core.Pct(50)}, Children: []core.Node{core.Text{Content: tr.LineAndColumn(), Style: typeStyle}}},
			ui.Input{Ref: field, TestID: "goto-line.coordinates", Label: tr.LineAndColumn(), AutoFocus: true, NoAutoCorrect: true,
				Placeholder: tr.LineColumnFormat(), Value: entry.Get, OnChange: entry.Set,
				OnFocus:             func() { field.SetSelection(0, core.UTF16Len(entry.GetUntracked())) },
				OnCompositionChange: func(e core.Composition) { jump.composing.Set(e.Composing) },
				OnSubmit:            submit, SubmitBehavior: core.SubmitBehaviorSubmit,
				Invalid: func() bool { return entry.Get() != "" && invalid() },
				Style:   fill.Merge(typeStyle).Merge(core.Style{Height: buttonStyle.Height, CornerRadius: 4}),
				StyleFunc: func() core.Style {
					return core.Style{AriaInvalid: &core.Style{BorderColor: cx.Palette().Colors["danger"]}}
				}},
		}},
		core.View{Style: row.Merge(core.Style{JustifyContent: core.JustifyEnd, Gap: 8}), Children: []core.Node{
			ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, Style: buttonStyle, TextStyle: typeStyle, OnPress: func() { w.openDialog.Set("") }},
			ui.Button{TestID: "goto-line.ok", Text: tr.Ok(), Style: buttonStyle, TextStyle: typeStyle, Disabled: invalid, OnPress: func() { submit(entry.Get()) }},
		}},
	}}
}
