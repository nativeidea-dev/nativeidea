package workbench

import (
	"maps"
	"slices"
	"strings"

	"github.com/google/go-dap"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) evaluateDebugDialog(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	return core.Show{When: func() bool { return w.openDialog.Get() == debugEvaluateID }, Then: func(cx *core.Scope) core.Node {
		tree, session := w.project.GetUntracked(), w.goDebugSession()
		if tree == nil || session == nil {
			return nil
		}
		closeDialog := func() { w.openDialog.Set("") }
		var initial string
		if b := w.active.GetUntracked(); b != nil {
			initial = b.ref.SelectedText()
		}
		expression, result := core.NewSignal(cx, initial), core.NewSignal[*dap.Variable](cx, nil)
		field := new(core.Ref)
		paused := func() bool { return session.stopped.Get() != nil && session.frame.Get() != 0 }
		hasText := func() bool { return strings.TrimSpace(expression.Get()) != "" }
		history := func() []string { return w.debugEvaluateHistory.Get()[tree.root.Path] }
		revision := 0
		cx.Effect(func() {
			session.stopped.Get()
			session.frame.Get()
			result.Set(nil)
		})
		evaluate := func() {
			text := strings.TrimSpace(expression.Get())
			if text == "" || !paused() {
				return
			}
			entries := slices.DeleteFunc(slices.Clone(history()), func(entry string) bool { return entry == text })
			entries = append([]string{text}, entries...)
			all := maps.Clone(w.debugEvaluateHistory.Get())
			all[tree.root.Path] = entries[:min(len(entries), 20)]
			w.storeSetting(w.debugEvaluateHistory.Set(all))
			revision++
			request := revision
			session.evaluate(cx, text, "repl", func(value dap.Variable, err error) {
				if revision == request {
					if err != nil {
						value.Value = err.Error()
					}
					result.Set(&value)
				}
			})
		}
		input := core.Input{TestID: "debug.evaluate.expression", Ref: field, Value: expression.Get, OnChange: expression.Set,
			LabelFunc: tr.DebugExpression, PlaceholderFunc: func() string {
				if paused() {
					return tr.DebugEvaluatePrompt()
				}
				return tr.DebuggerRunningRequired()
			}, AutoFocus: true, Multiline: true, MaxLength: 4096, NoAutoCorrect: true,
			Style: fill.Merge(core.Style{FontFamily: codeFont, FontSize: bodySize, Padding: core.Symmetric(5, 8),
				MinHeight: core.Pt(28), MaxHeight: core.Pt(152)}), StyleFunc: func() core.Style {
				return core.Style{Color: role(cx, "text")(), PlaceholderColor: role(cx, "textMuted")()}
			}}
		input = debugExpressionField(cx, input, evaluate)
		historyButton := iconButton(cx, "debug.evaluate.history", tr.DebugExpressionHistory, icons.ChevronDown, 24, nil)
		historyButton.Disabled = func() bool { return len(history()) == 0 }
		footerButton := func(id string, name func() string, action func(), primary bool, disabled func() bool) core.Node {
			button := recentRemovalButton(cx, id, name, action, primary).(base.Button)
			button.Disabled = disabled
			return button
		}
		dialog := centeredDialog(cx, 620)
		dialog.PopupStyle = dialog.PopupStyle.Merge(core.Style{Height: core.Pt(440), Overflow: core.Hidden})
		dialog.TestID, dialog.LabelFunc, dialog.DefaultOpen, dialog.Animation = "debug.evaluate.dialog", tr.DebugEvaluate, true, core.ModalNone
		dialog.OnCancel = closeDialog
		dialog.OnOpen = func() {
			field.Focus()
			field.SetSelection(0, core.UTF16Len(initial))
		}
		dialog.Children = []core.Node{
			centeredDialogTitle(cx, tr.DebugEvaluateTitle, closeDialog, nil),
			core.View{Style: fill.Merge(core.Style{Gap: 7, Padding: core.Edges{Left: 14, Right: 14, Top: 8, Bottom: 12}}), Children: []core.Node{
				core.Text{ContentFunc: tr.DebugExpression},
				core.View{Style: row.Merge(core.Style{BorderWidth: 1, CornerRadius: 5, FlexShrink: core.NoShrink}), StyleFunc: func() core.Style {
					return core.Style{BorderColor: role(cx, "fieldBorder")(), Background: role(cx, "field")()}
				}, Children: []core.Node{input, menuButton(historyButton, func() []desktop.MenuItem {
					var items []desktop.MenuItem
					for _, entry := range history() {
						items = append(items, desktop.MenuItem{Label: strings.Join(strings.Fields(entry), " "), OnSelect: func() {
							expression.Set(entry)
							cx.Post(func() {
								field.Focus()
								end := core.UTF16Len(entry)
								field.SetSelection(end, end)
							})
						}})
					}
					return items
				}, core.AlignEnd, nil)}},
				core.Text{ContentFunc: tr.DebugEvaluationResult},
				core.View{Style: fill.Merge(core.Style{Overflow: core.Hidden, BorderWidth: 1, CornerRadius: 5}), StyleFunc: func() core.Style {
					return core.Style{BorderColor: role(cx, "fieldBorder")()}
				}, Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
					value := result.Get()
					if value != nil {
						return w.debugValueTree(cx, tree, session, "debug.evaluate.result", tr.DebugEvaluationResult,
							func() *dap.Variable { return value }, nil, nil)
					}
					return core.Text{ContentFunc: func() string {
						if paused() {
							return tr.DebugEvaluateHint()
						}
						return tr.DebugVariablesWhileSuspended()
					}, Style: core.Style{Padding: core.All(8)}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
				})}},
				core.View{Style: row.Merge(core.Style{Gap: 8, Padding: core.Edges{Top: 4}}), Children: []core.Node{
					footerButton("debug.evaluate.watch", tr.DebugAddWatch, func() {
						w.addDebugWatch(strings.TrimSpace(expression.Get()))
						closeDialog()
					}, false, func() bool { return !hasText() }),
					core.View{Style: fill},
					footerButton("debug.evaluate.run", tr.DebugEvaluateTitle, evaluate, true, func() bool { return !paused() || !hasText() }),
					footerButton("debug.evaluate.close", tr.Close, closeDialog, false, nil),
				}},
			}},
		}
		return dialog
	}}
}
