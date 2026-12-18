package workbench

import (
	"slices"
	"strconv"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	workbenchAlertDialogID  = "workbench.alert.dialog"
	workbenchAlertTitleID   = "workbench.alert.title"
	workbenchAlertMessageID = "workbench.alert.message"
)

type workbenchAlertDialog struct {
	title      string
	message    string
	cancelable bool
	actions    []core.AlertAction
	done       func(int)
	invoker    *core.Ref
}

func (w *workbench) openAlertDialog(cfg core.AlertConfig, done func(int)) {
	actions := slices.Clone(cfg.Actions)
	if len(actions) == 0 {
		actions = []core.AlertAction{{Label: locales.For(w.cx).Ok()}}
	}
	w.alertDialog.Set(&workbenchAlertDialog{
		title:      cfg.Title,
		message:    cfg.Message,
		cancelable: cfg.Cancelable,
		actions:    actions,
		done:       done,
		invoker:    core.FocusedRef(w.cx),
	})
}

func (w *workbench) openConfirmDialog(title, message, confirmLabel string, destructive bool, onConfirm func()) {
	action := core.AlertAction{Label: confirmLabel}
	if destructive {
		action.Role = core.AlertDestructive
	}
	w.openAlertDialog(core.AlertConfig{
		Title:      title,
		Message:    message,
		Cancelable: true,
		Actions: []core.AlertAction{
			{Label: locales.Cancel(w.cx), Role: core.AlertCancel},
			action,
		},
	}, func(choice int) {
		if choice == 1 && onConfirm != nil {
			onConfirm()
		}
	})
}

func (w *workbench) openInfoDialog(title, message, okLabel string) {
	if okLabel == "" {
		okLabel = locales.For(w.cx).Ok()
	}
	w.openAlertDialog(core.AlertConfig{
		Title:      title,
		Message:    message,
		Cancelable: true,
		Actions:    []core.AlertAction{{Label: okLabel}},
	}, nil)
}

func alertDialogStyle(cx *core.Scope, width core.Points) core.Style {
	p := cx.Palette()
	window := cx.Env().Window()
	return core.Style{
		Width:        core.Pt(max(0, min(width, window.Width-28))),
		MaxHeight:    core.Pt(max(0, window.Height-35)),
		CornerRadius: 10,
		Padding:      core.Edges{Top: 20, Left: 20, Right: 20, Bottom: 16},
		Gap:          16,
		Background:   p.Colors["dialog"],
		Color:        p.Colors["strong"],
		BorderColor:  p.Colors["popupBorder"],
		Shadows:      dialogShadows(p),
	}
}

func (w *workbench) alertDialogView(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		req := w.alertDialog.Get()
		if req == nil {
			return nil
		}
		cancelIdx := -1
		primaryIdx := -1
		destructiveIdx := -1
		for i, action := range req.actions {
			switch action.Role {
			case core.AlertCancel:
				if cancelIdx < 0 {
					cancelIdx = i
				}
			case core.AlertDestructive:
				if destructiveIdx < 0 {
					destructiveIdx = i
				}
			default:
				if primaryIdx < 0 {
					primaryIdx = i
				}
			}
		}
		confirmIdx := primaryIdx
		if confirmIdx < 0 {
			confirmIdx = destructiveIdx
		}
		if confirmIdx < 0 && len(req.actions) == 1 {
			confirmIdx = 0
		}
		canEscape := req.cancelable || cancelIdx >= 0 || len(req.actions) <= 1
		escapeChoice := cancelIdx
		if escapeChoice < 0 && len(req.actions) == 1 {
			escapeChoice = 0
		}

		settled := false
		finish := func(choice int) {
			if settled || w.alertDialog.Get() != req {
				return
			}
			settled = true
			w.alertDialog.Set(nil)
			if req.done != nil {
				req.done(choice)
			}
			if req.invoker != nil && w.alertDialog.Get() == nil {
				invoker := req.invoker
				w.cx.Post(func() {
					if w.alertDialog.Get() == nil && core.FocusedRef(w.cx) == nil {
						invoker.Focus()
					}
				})
			}
		}

		iconName := icons.MessageQuestion
		iconTone := "info"
		if destructiveIdx >= 0 {
			iconName = icons.Warning
			iconTone = "danger"
		} else if len(req.actions) == 1 {
			iconName = icons.Info
			iconTone = "info"
		}
		badge := core.View{
			Style: center.Merge(core.Style{
				Width:        core.Pt(32),
				Height:       core.Pt(32),
				CornerRadius: 16,
				FlexShrink:   core.NoShrink,
			}),
			StyleFunc: func() core.Style {
				return core.Style{Background: role(cx, iconTone)().Faded(0.14)}
			},
			Children: []core.Node{icons.View(iconName, 18, role(cx, iconTone))},
		}

		textNodes := []core.Node{
			core.Text{
				TestID:     workbenchAlertTitleID,
				Content:    req.title,
				Role:       core.RoleHeader,
				Selectable: core.SelectableOn,
				Style:      core.Style{FontWeight: ui.Semibold, FontSize: bodySize + 1, LineHeightEm: 1.35},
				StyleFunc:  ui.Colored(role(cx, "strong")),
			},
		}
		if req.message != "" {
			textNodes = append(textNodes, core.Text{
				TestID:     workbenchAlertMessageID,
				Content:    req.message,
				Selectable: core.SelectableOn,
				Style:      core.Style{FontSize: bodySize, LineHeightEm: 1.45},
				StyleFunc:  ui.Colored(role(cx, "secondary")),
			})
		}

		body := core.View{
			Style: row.Merge(core.Style{AlignItems: core.AlignStart, Gap: 14}),
			Children: []core.Node{
				badge,
				core.View{
					Style:    core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 6, Padding: core.Edges{Top: 2}},
					Children: textNodes,
				},
			},
		}

		footer := make([]core.Node, 0, len(req.actions))
		for i, action := range req.actions {
			idx := i
			variant := ui.ButtonOutline
			switch {
			case action.Role == core.AlertDestructive:
				variant = ui.ButtonDanger
			case i == primaryIdx:
				variant = ui.ButtonPrimary
			}
			footer = append(footer, ui.Button{
				TestID:    "workbench.alert.action." + strconv.Itoa(idx),
				Text:      action.Label,
				Label:     action.Label,
				Variant:   variant,
				AutoFocus: idx == confirmIdx,
				Style:     core.Style{MinWidth: core.Pt(72), CornerRadius: 4},
				OnPress:   func() { finish(idx) },
			})
		}

		return ui.Dialog{
			TestID:                 workbenchAlertDialogID,
			Role:                   core.RoleAlertDialog,
			Label:                  req.title,
			Open:                   func() bool { return w.alertDialog.Get() == req },
			NoCloseOnBackdropPress: true,
			NoCloseOnEscape:        !canEscape,
			OnOpenChange: func(open bool, _ base.Reason) {
				if !open {
					finish(escapeChoice)
				}
			},
			OnConfirm: func() {
				if confirmIdx >= 0 {
					finish(confirmIdx)
				}
			},
			StyleFunc: func() core.Style { return alertDialogStyle(cx, 440) },
			Children:  []core.Node{body},
			Footer:    footer,
		}
	})
}
