package workbench

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) recentRowMenu(tr locales.Messages, item recentProjectRow, details workspace.RecentProjectDetails, invoker *core.Ref) []contextMenuItem {
	if item.path == "" {
		return []contextMenuItem{
			{label: tr.WelcomeRenameGroup(), icon: icons.Edit, run: func() { w.editRecentGroup(item.name, "", invoker) }},
			{label: tr.WelcomeCreateGroup(), icon: icons.Plus, run: func() { w.editRecentGroup("", "", invoker) }},
			{},
			{label: tr.WelcomeRemoveGroup(), icon: icons.Close, danger: true, run: func() {
				w.storeSetting(w.recentGroups.Update(func(groups []recentProjectGroup) []recentProjectGroup {
					return slices.DeleteFunc(slices.Clone(groups), func(group recentProjectGroup) bool { return group.Name == item.name })
				}))
			}},
		}
	}

	path := item.path
	reveal := tr.WelcomeShowInFileManager()
	if w.cx.Env().OS() == core.OSMacOS {
		reveal = tr.WelcomeRevealInFinder()
	}
	var move []contextMenuItem
	var current string
	for _, group := range w.recentGroups.Get() {
		if slices.Contains(group.Paths, path) {
			current = group.Name
		} else {
			move = append(move, contextMenuItem{label: group.Name, run: func() { w.moveRecentToGroup(path, group.Name) }})
		}
	}
	if len(move) != 0 {
		move = append(move, contextMenuItem{})
	}
	move = append(move, contextMenuItem{label: tr.WelcomeNewGroup(), run: func() { w.editRecentGroup("", path, invoker) }})
	if current != "" {
		move = append(move, contextMenuItem{label: tr.WelcomeUngroup(current), run: func() { w.moveRecentToGroup(path, "") }})
	}

	items := []contextMenuItem{
		{label: tr.OpenAction(), icon: icons.OpenFolder, run: func() { w.openRecentProject(path, false) }},
	}
	if w.project.Get() != nil {
		items = append(items, contextMenuItem{label: tr.WelcomeOpenInNewTab(), icon: icons.OpenFolder, run: func() { w.openRecentProjectInTab(path) }})
	}
	items = append(items,
		contextMenuItem{label: tr.WelcomeOpenInNewWindow(), icon: icons.OpenFolder, run: func() { w.openRecentProject(path, true) }},
		contextMenuItem{label: reveal, icon: icons.ExternalLink, disabled: details.Missing, run: func() {
			w.cx.RevealFile(path, func(err error) {
				if err != nil {
					w.reportFolderError(tr.OpenFailed(w.reason(err)))
				}
			})
		}},
		contextMenuItem{label: tr.WelcomeCopyPath(), icon: icons.Copy, run: func() { w.cx.SetClipboard(path) }},
		contextMenuItem{},
	)
	for _, entry := range w.projectAppearanceMenu(path) {
		items = append(items, contextMenuItem{label: entry.Label, run: entry.OnSelect, disabled: entry.Disabled})
	}
	return append(items, contextMenuItem{},
		contextMenuItem{label: tr.WelcomeMoveToGroup(), icon: icons.Folder, children: move},
		contextMenuItem{},
		contextMenuItem{label: tr.WelcomeRemoveFromRecent(), icon: icons.Close, danger: true, run: func() { w.confirmRemoveRecent(path, false, invoker) }},
	)
}

type recentMenuRequest struct {
	at      core.Point
	invoker *core.Ref
	label   string
	items   []contextMenuItem
}
