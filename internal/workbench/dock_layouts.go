package workbench

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/docking"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	saveLayoutID           = "layout.save"
	saveCurrentLayoutID    = "layout.saveCurrent"
	restoreLayoutID        = "layout.restore"
	restoreCurrentLayoutID = "layout.restoreCurrent"
	restoreDefaultLayoutID = "layout.restoreDefault"
	renameLayoutID         = "layout.rename"
	deleteLayoutID         = "layout.delete"
)

type savedDockLayouts struct {
	Items  []namedDockLayout
	Active string
}

type namedDockLayout struct {
	Name   string
	Layout docking.Layout
}

func (s savedDockLayouts) index(name string) int {
	return slices.IndexFunc(s.Items, func(item namedDockLayout) bool { return item.Name == name })
}

type dockLayoutPrompt struct {
	tree    *projectTree
	invoker *core.Ref
	id      string
	name    string
}

func (w *workbench) layoutActions(projectRequired func(locales.Messages) string) actionCatalog {
	windowMenu := locales.Messages.WindowMenu
	hasLayouts := func(tr locales.Messages) string {
		if reason := projectRequired(tr); reason != "" {
			return reason
		}
		if len(w.dockLayouts.Get().Items) == 0 {
			return tr.NoSavedToolLayouts()
		}
		return ""
	}
	hasActive := func(tr locales.Messages) string {
		if reason := hasLayouts(tr); reason != "" {
			return reason
		}
		if state := w.dockLayouts.Get(); state.index(state.Active) < 0 {
			return tr.NoActiveToolLayout()
		}
		return ""
	}
	prompt := func(id string) func() { return func() { w.showDockLayoutPrompt(id, "") } }
	return actionCatalog{
		{id: saveLayoutID, label: locales.Messages.SaveToolLayoutAs, menu: windowMenu, reason: projectRequired, run: prompt(saveLayoutID)},
		{id: saveCurrentLayoutID, label: locales.Messages.SaveActiveToolLayout, menu: windowMenu, reason: hasActive,
			run: func() { w.saveDockLayout(w.dockLayouts.Get().Active) }},
		{id: restoreLayoutID, label: locales.Messages.RestoreToolLayout, menu: windowMenu, reason: hasLayouts, run: prompt(restoreLayoutID)},
		{id: restoreCurrentLayoutID, label: locales.Messages.RestoreActiveToolLayout, menu: windowMenu, shortcut: "shift+f12", keyWhen: core.KeyAlways,
			reason: projectRequired, run: func() { w.restoreDockLayout(w.dockLayouts.Get().Active) }},
		{id: restoreDefaultLayoutID, label: locales.Messages.RestoreDefaultToolLayout, menu: windowMenu, reason: projectRequired,
			checked: func() bool { return w.dockLayouts.Get().Active == "" }, run: func() { w.restoreDockLayout("") }},
		{id: renameLayoutID, label: locales.Messages.RenameToolLayout, menu: windowMenu, reason: hasLayouts, run: prompt(renameLayoutID)},
		{id: deleteLayoutID, label: locales.Messages.DeleteToolLayout, menu: windowMenu, reason: hasLayouts, run: prompt(deleteLayoutID)},
	}
}

func (w *workbench) saveDockLayout(name string) {
	state := w.dockLayouts.Get()
	item := namedDockLayout{Name: name, Layout: w.project.Get().docks.layout.Get()}
	state.Items = slices.Clone(state.Items)
	if i := state.index(name); i >= 0 {
		state.Items[i] = item
	} else {
		state.Items = append(state.Items, item)
	}
	state.Active = name
	w.storeSetting(w.dockLayouts.Set(state))
}

func (w *workbench) restoreDockLayout(name string) {
	tree := w.project.Get()
	state := w.dockLayouts.Get()
	layout, active := docking.Default(), ""
	if index := state.index(name); index >= 0 {
		layout, active = state.Items[index].Layout, name
	}
	w.cx.Batch(func() {
		pane := w.pane.Get()
		tree.applyDockLayout(layout)
		state.Active = active
		w.storeSetting(w.dockLayouts.Set(state))
		if tree.docks.visible(pane) {
			w.focusDock(tree, pane, func() { tree.docks.contentRefs[pane].Focus() })
		} else {
			w.focusActiveEditor()
		}
	})
}

func (w *workbench) dockLayoutsMenu(tr locales.Messages) []desktop.MenuItem {
	state := w.dockLayouts.Get()
	items := []desktop.MenuItem{w.menuAction(tr, restoreDefaultLayoutID)}
	if w.project.Get() != nil {
		for _, layout := range state.Items {
			name := layout.Name
			active := name == state.Active
			apply := desktop.MenuItem{Label: tr.Apply(), OnSelect: func() { w.restoreDockLayout(name) }}
			if active {
				apply.Label = tr.RestoreSavedToolLayout()
			}
			commands := []desktop.MenuItem{apply}
			if active {
				commands = append(commands, desktop.MenuItem{Label: tr.SaveToolLayoutChanges(), OnSelect: func() { w.saveDockLayout(name) }})
			}
			commands = append(commands,
				desktop.MenuItem{Label: tr.Rename(), OnSelect: func() { w.showDockLayoutPrompt(renameLayoutID, name) }},
				desktop.MenuItem{Separator: true},
				desktop.MenuItem{Label: tr.DeleteSavedToolLayout() + "…", OnSelect: func() { w.showDockLayoutPrompt(deleteLayoutID, name) }},
			)
			items = append(items, desktop.MenuItem{Label: name, Checkable: true, Checked: active, Items: commands})
		}
	}
	return append(items, desktop.MenuItem{Separator: true}, w.menuAction(tr, restoreCurrentLayoutID),
		w.menuAction(tr, saveCurrentLayoutID), w.menuAction(tr, saveLayoutID))
}

func (w *workbench) showDockLayoutPrompt(id, name string) {
	if tree := w.project.Get(); tree != nil && w.openDialog.Get() == "" {
		w.dockLayoutPrompt = &dockLayoutPrompt{tree: tree, invoker: core.FocusedRef(w.cx), id: id, name: name}
		w.openDialog.Set(id)
	}
}

func (w *workbench) dockLayoutDialog(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	return base.Dialog{Animation: core.ModalNone, TestID: "tool-layout.dialog", Label: tr.ToolWindowLayouts(),
		Open: func() bool {
			return w.openDialog.Get() != "" && w.dockLayoutPrompt != nil && w.openDialog.Get() == w.dockLayoutPrompt.id
		},
		OnCancel: func() { w.openDialog.Set("") },
		OnClose: func() {
			prompt := w.dockLayoutPrompt
			w.dockLayoutPrompt = nil
			if prompt != nil && w.project.Get() == prompt.tree && prompt.invoker != nil {
				prompt.invoker.Focus()
			}
		},
		PopupStyle: core.Style{Width: core.Pt(390), MaxWidth: core.Pct(94), Padding: core.All(16), CornerRadius: 10, BorderWidth: 1},
		PopupStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{core.Func(func(cx *core.Scope) core.Node {
			if prompt := w.dockLayoutPrompt; prompt != nil {
				return w.dockLayoutForm(cx, prompt)
			}
			return nil
		})},
	}
}

func (w *workbench) dockLayoutForm(cx *core.Scope, prompt *dockLayoutPrompt) core.Node {
	tr := locales.For(cx)
	initial := w.dockLayouts.Get()
	selected := prompt.name
	if selected == "" && prompt.id != saveLayoutID && len(initial.Items) > 0 {
		selected = initial.Active
		if initial.index(selected) < 0 {
			selected = initial.Items[0].Name
		}
	}
	current := core.NewSignal(cx, selected)
	text := core.NewSignal(cx, selected)
	if prompt.id == saveLayoutID {
		text.Set(initial.Active)
	}
	composing := core.NewSignal(cx, false)
	errorMessage := func() string {
		name := strings.TrimSpace(text.Get())
		switch prompt.id {
		case saveLayoutID, renameLayoutID:
			if name == "" {
				return tr.EnterToolLayoutName()
			}
			if prompt.id == renameLayoutID && name != current.Get() && w.dockLayouts.Get().index(name) >= 0 {
				return tr.ToolLayoutNameExists()
			}
		}
		return ""
	}
	submit := func() {
		if w.project.Get() != prompt.tree || composing.Get() || errorMessage() != "" {
			return
		}
		name := strings.TrimSpace(text.Get())
		state := w.dockLayouts.Get()
		index := state.index(current.Get())
		if prompt.id != saveLayoutID && index < 0 {
			return
		}
		w.openDialog.Set("")
		switch prompt.id {
		case saveLayoutID:
			w.saveDockLayout(name)
		case restoreLayoutID:
			w.restoreDockLayout(current.Get())
		case renameLayoutID:
			state.Items = slices.Clone(state.Items)
			state.Items[index].Name = name
			if state.Active == current.Get() {
				state.Active = name
			}
			w.storeSetting(w.dockLayouts.Set(state))
		case deleteLayoutID:
			state.Items = slices.Delete(slices.Clone(state.Items), index, index+1)
			if state.Active == current.Get() {
				state.Active = ""
			}
			w.storeSetting(w.dockLayouts.Set(state))
		}
	}
	title := strings.TrimSuffix(w.actions.byID(prompt.id).label(tr), "…")
	button := tr.Save()
	fields := []core.Node{core.Text{Role: core.RoleHeader, Content: title, Style: core.Style{FontWeight: ui.Semibold}}}
	if prompt.name == "" && prompt.id != saveLayoutID {
		fields = append(fields, base.Select{TestID: "tool-layout.selection", Label: tr.ToolWindowLayouts(),
			Value: func() *string { value := current.Get(); return &value },
			Items: func() []base.SelectItem {
				items := make([]base.SelectItem, 0, len(initial.Items))
				for _, item := range initial.Items {
					items = append(items, base.SelectItem{Value: item.Name, Title: item.Name})
				}
				return items
			},
			OnChange: func(value *string) {
				if value != nil {
					current.Set(*value)
					text.Set(*value)
				}
			}})
	}
	switch prompt.id {
	case restoreLayoutID:
		button = tr.RestoreSavedToolLayout()
	case deleteLayoutID:
		button = tr.DeleteSavedToolLayout()
		fields = append(fields, core.Text{ContentFunc: func() string { return tr.DeleteToolLayoutPrompt(current.Get()) }})
	default:
		if prompt.id == renameLayoutID {
			button = strings.TrimSuffix(tr.Rename(), "…")
		}
		fields = append(fields,
			ui.Input{TestID: "tool-layout.name", Label: tr.ToolLayoutName(), Value: text.Get, OnChange: text.Set, AutoFocus: true,
				OnSubmit: func(string) { submit() }, OnCompositionChange: func(event core.Composition) { composing.Set(event.Composing) }},
			core.Show{When: func() bool { return text.Get() != "" && errorMessage() != "" }, Then: func(cx *core.Scope) core.Node {
				return core.Text{Role: core.RoleAlert, ContentFunc: errorMessage, Style: core.Style{Color: core.ColorDanger}}
			}},
		)
	}
	return core.View{Style: core.Style{Gap: 12}, Children: append(fields,
		core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd}), Children: []core.Node{
			ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, OnPress: func() { w.openDialog.Set("") }},
			ui.Button{TestID: "tool-layout.apply", Text: button, Variant: ui.ButtonPrimary,
				Disabled: func() bool { return composing.Get() || errorMessage() != "" }, OnPress: submit},
		}},
	)}
}
