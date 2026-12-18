package workbench

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) recordShortcutView(cx *core.Scope, id string, mouse bool, draft *core.Signal[map[string]string],
	close func(), accept func(string, []keymapConflict, bool)) core.Node {
	tr := locales.For(cx)
	macOS := cx.Env().OS() == core.OSMacOS
	action := w.actions.byID(id)
	key := core.NewSignal(cx, "")
	secondKey := core.NewSignal(cx, "")
	secondEnabled := core.NewSignal(cx, false)
	binding := func() string {
		first := key.Get()
		if first != "" && secondEnabled.Get() && secondKey.Get() != "" {
			return first + " " + secondKey.Get()
		}
		return first
	}
	warning := core.NewSignal(cx, false)
	recorder := new(core.Ref)
	cx.Post(recorder.Focus)
	cancelWarning := func() {
		warning.Set(false)
	}
	conflicts := core.NewMemoFunc(cx, func() []keymapConflict {
		if binding() == "" {
			return nil
		}
		found := w.actions.keymapConflicts(draft.Get(), id, binding(), macOS)
		slices.SortFunc(found, func(a, b keymapConflict) int {
			return strings.Compare(a.action.label(tr), b.action.label(tr))
		})
		return found
	}, nil)
	already := core.NewMemo(cx, func() bool {
		return binding() != "" && action.hasKeymapBinding(draft.Get(), binding(), macOS)
	})
	disabled := func() bool {
		return key.Get() == "" || secondEnabled.Get() && secondKey.Get() == "" || already.Get()
	}
	save := func() {
		if disabled() {
			return
		}
		if len(conflicts.Get()) > 0 {
			warning.Set(true)
		} else {
			accept(binding(), nil, false)
		}
	}
	title := tr.KeymapKeyboardShortcut
	if mouse {
		title = tr.KeymapMouseShortcut
	}
	zoomConflict := func() bool {
		return mouse && w.currentEditorGeneral.Get().WheelZoom &&
			(strings.HasSuffix(key.Get(), "+wheelup") || strings.HasSuffix(key.Get(), "+wheeldown")) &&
			(strings.Contains(key.Get(), "ctrl+") || strings.Contains(key.Get(), "meta+"))
	}
	dialog := centeredDialog(cx, 352)
	dialog.TestID, dialog.LabelFunc = "settings.keymap.record", func() string { return title() + ": " + action.label(tr) }
	dialog.Open = func() bool { return true }
	dialog.OnCancel = close
	dialog.NoCloseOnEscape = true
	dialog.Children = []core.Node{
		centeredDialogTitle(cx, title, close, nil),
		core.View{Style: core.Style{Gap: 8, Padding: core.Edges{Left: 12, Right: 12, Top: 8}}, Children: []core.Node{
			core.View{Style: core.Style{Gap: 2}, Children: []core.Node{
				core.Text{Content: action.label(tr), Style: core.Style{FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "strong"))},
				core.Text{Content: keymapActionPath(tr, action), Style: core.Style{FontSize: 12}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}},
			core.Func(func(cx *core.Scope) core.Node {
				if mouse {
					return keymapMouseRecorder(cx, id, key, recorder)
				}
				second := keymapStrokeField(cx, "settings.keymap.secondStroke", tr.KeymapSecondStroke, tr.KeymapPressShortcut, secondKey, nil)
				second.Disabled = func() bool { return !secondEnabled.Get() || key.Get() == "" }
				second.Style = second.Style.Merge(core.Style{FlexGrow: 1})
				return core.Group{
					keymapStrokeField(cx, "settings.keymap.stroke", tr.KeymapFirstStroke, tr.KeymapPressShortcut, key, recorder),
					core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
						ui.Checkbox{TestID: "settings.keymap.secondStrokeEnabled", LabelFunc: tr.KeymapSecondStroke,
							Checked: secondEnabled.Get, OnChange: func(on bool) {
								secondEnabled.Set(on)
								if !on {
									secondKey.Set("")
								}
							}}, second,
					}},
					core.Text{ContentFunc: tr.KeymapRecordHint, Style: core.Style{FontSize: 12}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				}
			}),
			core.Show{When: func() bool {
				return mouse && id == rectangleMouseID && cx.Env().OS() == core.OSLinux && parseKeymapStroke(key.Get(), macOS).key == "button2"
			}, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: tr.KeymapLinuxMiddleSelection, Style: core.Style{FontSize: 12}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
			}},
			core.Show{When: func() bool { return binding() != "" && (already.Get() || len(conflicts.Get()) == 0 && !zoomConflict()) }, Then: func(cx *core.Scope) core.Node {
				return core.Text{TestID: "settings.keymap.status", Role: core.RoleStatus, ContentFunc: func() string {
					if already.Get() {
						return tr.KeymapAlreadyAssigned()
					}
					return tr.KeymapNoConflicts()
				}, Style: core.Style{FontSize: 12}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
			}},
			core.Show{When: func() bool { return len(conflicts.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
				return core.View{TestID: "settings.keymap.conflict", Role: core.RoleStatus, Style: core.Style{Gap: 4}, Children: []core.Node{
					core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
						icons.View(icons.Warning, 14, role(cx, "warning")),
						core.Text{ContentFunc: func() string { return tr.KeymapConflictAssignments(formatKeymapBinding(cx, binding())) },
							Style: core.Style{FontWeight: ui.Semibold}},
					}},
					keymapConflictList(cx, conflicts.Get),
				}}
			}},
			core.Show{When: zoomConflict, Then: func(cx *core.Scope) core.Node {
				return core.View{Style: row.Merge(core.Style{Gap: 6, AlignItems: core.AlignStart}), Children: []core.Node{
					icons.View(icons.Warning, 14, role(cx, "warning")),
					core.Text{TestID: "settings.keymap.zoomConflict", ContentFunc: tr.KeymapWheelZoomConflict, Style: core.Style{FlexShrink: core.Shrink(1)}},
				}}
			}},
		}},
		core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd, Padding: core.Symmetric(12, 16)}), Children: []core.Node{
			ui.Button{TestID: "settings.keymap.recordCancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline, OnPress: close,
				Style: core.Style{MinWidth: core.Pt(72), CornerRadius: 4}},
			ui.Button{TestID: "settings.keymap.assign", TextFunc: tr.Ok, Variant: ui.ButtonPrimary, Disabled: disabled, OnPress: save,
				Style: core.Style{MinWidth: core.Pt(72), CornerRadius: 4}},
		}},
		core.Func(func(cx *core.Scope) core.Node {
			remove := func() { accept(binding(), conflicts.Get(), true) }
			confirm := centeredDialog(cx, 460)
			confirm.TestID, confirm.LabelFunc = "settings.keymap.conflictDialog", tr.KeymapConflictTitle
			confirm.Role = core.RoleAlertDialog
			confirm.Open = warning.Get
			confirm.OnCancel, confirm.OnConfirm = cancelWarning, remove
			confirm.OnClose = func() { cx.Post(recorder.Focus) }
			confirm.Children = []core.Node{
				centeredDialogTitle(cx, tr.KeymapConflictTitle, cancelWarning, nil),
				core.View{Style: row.Merge(core.Style{AlignItems: core.AlignStart, Gap: 12, Padding: core.Symmetric(8, 16)}), Children: []core.Node{
					icons.View(icons.Warning, 32, role(cx, "warning")),
					core.View{Style: fill.Merge(core.Style{Gap: 8}), Children: []core.Node{
						core.Text{ContentFunc: tr.KeymapConflictConfirm},
						keymapConflictList(cx, conflicts.Get),
					}},
				}},
				core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd, Padding: core.Symmetric(12, 16)}), Children: []core.Node{
					ui.Button{TestID: "settings.keymap.conflictCancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline, OnPress: cancelWarning},
					ui.Button{TestID: "settings.keymap.conflictLeave", TextFunc: tr.KeymapConflictLeave, Variant: ui.ButtonOutline,
						OnPress: func() { accept(binding(), conflicts.Get(), false) }},
					ui.Button{TestID: "settings.keymap.conflictRemove", TextFunc: tr.KeymapRemove, Variant: ui.ButtonPrimary, OnPress: remove},
				}},
			}
			return confirm
		}),
	}
	return dialog
}

func keymapConflictList(cx *core.Scope, conflicts func() []keymapConflict) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		var rows []core.Node
		for _, conflict := range conflicts() {
			rows = append(rows, core.View{Style: row.Merge(core.Style{AlignItems: core.AlignStart, Gap: 8, Padding: core.Symmetric(4, 0)}), Children: []core.Node{
				core.View{Style: fill, Children: []core.Node{
					core.Text{Content: conflict.action.label(tr)},
					core.Text{Content: keymapActionPath(tr, conflict.action), Style: core.Style{FontSize: 12}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				}},
				core.Text{Content: formatKeymapBinding(cx, conflict.binding), Style: core.Style{MaxWidth: core.Pct(42)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}})
		}
		return core.Scroll{Style: core.Style{MaxHeight: core.Pt(132)}, Children: []core.Node{core.View{Children: rows}}}
	})
}

func keymapStrokeField(cx *core.Scope, id string, label, placeholder func() string, value *core.Signal[string], ref *core.Ref) core.View {
	return core.View{TestID: id, Ref: ref, Role: core.RoleTextField, LabelFunc: label,
		Focusable: func() bool { return true },
		OnKeyDown: func(event core.KeyEvent) bool {
			if !event.Repeat {
				if stroke := event.Shortcut(); stroke != "" {
					value.Set(stroke)
				}
			}
			return true
		}, Style: core.Style{Height: core.Pt(28), JustifyContent: core.JustifyCenter, Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
		StyleFunc: func() core.Style {
			style := settingsFieldStyle(cx)
			style.Focus = &core.Style{BorderColor: role(cx, "accent")()}
			return style
		},
		Children: []core.Node{core.Text{TestID: id + "Value", MaxLines: 1, ContentFunc: func() string {
			if value.Get() != "" {
				return formatKeymapBinding(cx, value.Get())
			}
			return placeholder()
		}, StyleFunc: func() core.Style {
			if value.Get() == "" {
				return core.Style{Color: role(cx, "faint")()}
			}
			return core.Style{}
		}}},
	}
}

func keymapMouseRecorder(cx *core.Scope, action string, value *core.Signal[string], ref *core.Ref) core.Node {
	tr := locales.For(cx)
	wheel := action != rectangleMouseID && action != addMouseCaretID
	sideButtons := wheel
	return core.View{TestID: "settings.keymap.mousePad", Ref: ref, Role: core.RoleTextField, LabelFunc: tr.KeymapMouseShortcut,
		Focusable: func() bool { return true }, OnKeyDown: func(core.KeyEvent) bool { return true },
		OnPress: func(core.PressEvent) { ref.Focus() }, OnContextMenu: func(core.ContextMenuEvent) {},
		OnMouseDown: func(event core.MouseButtonEvent) {
			if action == addMouseCaretID && event.Button != core.MouseButtonLeft {
				return
			}
			if !sideButtons && event.Button != core.MouseButtonLeft && event.Button != core.MouseButtonMiddle {
				return
			}
			if stroke := keymapMouseStroke(event); stroke != "" {
				value.Set(stroke)
			}
		}, OnWheel: func(event core.WheelEvent) {
			if wheel {
				if stroke := keymapWheelStroke(cx.Env().OS(), event); stroke != "" {
					value.Set(stroke)
				}
			}
		}, Style: core.Style{Height: core.Pt(72), Padding: core.Symmetric(0, 12), BorderWidth: 1, CornerRadius: 4,
			AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
		StyleFunc: func() core.Style {
			return core.Style{BorderColor: role(cx, "fieldBorder")(), Color: role(cx, "strong")()}
		},
		Children: []core.Node{core.Text{TestID: "settings.keymap.strokeValue", ContentFunc: func() string {
			if value.Get() != "" {
				return formatKeymapBinding(cx, value.Get())
			}
			if wheel {
				return tr.KeymapMouseWheelHint()
			}
			if action == addMouseCaretID {
				return tr.KeymapMouseCaretHint()
			}
			return tr.KeymapMouseMiddleHint()
		}, Style: core.Style{TextAlign: core.TextAlignCenter}, StyleFunc: func() core.Style {
			if value.Get() == "" {
				return core.Style{Color: role(cx, "faint")()}
			}
			return core.Style{}
		}}},
	}
}
