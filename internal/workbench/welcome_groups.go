package workbench

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const recentGroupDialogID = "recent.group"

type recentProjectGroup struct {
	Name     string
	Expanded bool
	Paths    []string
}

type recentGroupDialog struct {
	original, path string
	invoker        *core.Ref
}

func (w *workbench) openRecentProject(path string, newWindow bool) {
	if w.openDialog.Get() != "" || w.confirming || w.closing.Get() {
		return
	}
	if newWindow {
		w.openProjectWindow(path)
	} else if w.openingRecentProject.Get() != path {
		w.requestProject(path, true, nil)
	}
}

func (w *workbench) expandRecentGroup(name string, expanded bool) {
	w.storeSetting(w.recentGroups.Update(func(groups []recentProjectGroup) []recentProjectGroup {
		groups = slices.Clone(groups)
		for i := range groups {
			if groups[i].Name == name {
				groups[i].Expanded = expanded
				break
			}
		}
		return groups
	}))
}

func assignRecentGroup(groups []recentProjectGroup, path, name string) []recentProjectGroup {
	groups = slices.Clone(groups)
	for i := range groups {
		group := &groups[i]
		group.Paths = slices.DeleteFunc(slices.Clone(group.Paths), func(other string) bool { return other == path })
		if group.Name == name {
			group.Paths = append(group.Paths, path)
		}
	}
	return groups
}

func (w *workbench) moveRecentToGroup(path, name string) {
	w.storeSetting(w.recentGroups.Update(func(groups []recentProjectGroup) []recentProjectGroup {
		return assignRecentGroup(groups, path, name)
	}))
}

func (w *workbench) editRecentGroup(original, path string, invoker *core.Ref) {
	if w.openDialog.Get() == "" && !w.confirming && !w.closing.Get() {
		w.recentGroup = &recentGroupDialog{original: original, path: path, invoker: invoker}
		w.openDialog.Set(recentGroupDialogID)
	}
}

func (w *workbench) recentGroupView(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if w.openDialog.Get() != recentGroupDialogID || w.recentGroup == nil {
			return nil
		}
		tr, request := locales.For(cx), w.recentGroup
		name := core.NewSignal(cx, request.original)
		close := func() {
			w.recentGroup = nil
			w.openDialog.Set("")
			if request.invoker != nil {
				w.cx.Post(request.invoker.Focus)
			}
		}
		duplicate := func() bool {
			next := strings.TrimSpace(name.Get())
			return next != request.original && slices.ContainsFunc(w.recentGroups.Get(), func(group recentProjectGroup) bool { return group.Name == next })
		}
		disabled := func() bool { return strings.TrimSpace(name.Get()) == "" || duplicate() }
		save := func() {
			if disabled() {
				return
			}
			next := strings.TrimSpace(name.Get())
			groups := slices.Clone(w.recentGroups.Get())
			if request.original == "" {
				groups = append(groups, recentProjectGroup{Name: next, Expanded: true})
				if request.path != "" {
					groups = assignRecentGroup(groups, request.path, next)
				}
			} else {
				for i := range groups {
					if groups[i].Name == request.original {
						groups[i].Name = next
						break
					}
				}
			}
			if err := w.recentGroups.Set(groups); err != nil {
				w.storeSetting(err)
				return
			}
			close()
		}
		title, apply := tr.WelcomeNewGroupTitle(), tr.CreateProject()
		if request.original != "" {
			title, apply = tr.WelcomeRenameGroupTitle(), tr.RenameTitle()
		}
		return ui.Dialog{TestID: "recent-group-dialog", Title: title, TitleStyle: core.Style{FontSize: bodySize, FontWeight: ui.Semibold},
			Open: func() bool { return true }, NoCloseOnBackdropPress: true, OnOpenChange: func(open bool, _ base.Reason) {
				if !open {
					close()
				}
			}, StyleFunc: func() core.Style { return gitReferenceDialogStyle(cx, 400) },
			Children: []core.Node{
				core.Text{ContentFunc: tr.WelcomeGroupName},
				ui.Input{TestID: "recent.group.name", LabelFunc: tr.WelcomeGroupName, Value: name.Get, OnChange: name.Set, NoAutoCorrect: true,
					AutoFocus: true, Invalid: duplicate, OnSubmit: func(string) { save() }},
				core.Show{When: duplicate, Then: func(cx *core.Scope) core.Node {
					return core.Text{Role: core.RoleStatus, ContentFunc: func() string { return tr.WelcomeDuplicateGroup(strings.TrimSpace(name.Get())) },
						Style: core.Style{Color: core.ColorDanger}}
				}},
				gitDialogButtons(ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, OnPress: close},
					ui.Button{TestID: "recent.group.apply", Text: apply, Variant: ui.ButtonPrimary, Disabled: disabled, OnPress: save}),
			}}
	})
}
