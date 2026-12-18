package workbench

import (
	"maps"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const shelfSettingsPage = "vcs.shelf"

type shelfPreferences struct {
	RemoveApplied bool
	Projects      map[string]bool
}

func (p shelfPreferences) removeApplied(root string) bool {
	if value, set := p.Projects[root]; set {
		return value
	}
	return p.RemoveApplied
}

type shelfSettingsDraft struct {
	global, project, override, scoped bool
}

func (d shelfSettingsDraft) changed(saved shelfSettingsDraft) bool {
	return d.global != saved.global || d.override != saved.override || d.override && d.project != saved.project
}

func (w *workbench) applyShelfSettings(d *settingsDialog) error {
	next := d.shelf.Get()
	if !next.changed(d.savedShelf) {
		return nil
	}
	err := w.shelfPreferences.Update(func(p shelfPreferences) shelfPreferences {
		p.RemoveApplied = next.global
		if d.projectRoot != "" {
			projects := make(map[string]bool, len(p.Projects)+1)
			maps.Copy(projects, p.Projects)
			if next.override {
				projects[d.projectRoot] = next.project
			} else {
				delete(projects, d.projectRoot)
			}
			p.Projects = projects
		}
		return p
	})
	if err == nil {
		d.savedShelf = next
	}
	return err
}

func shelfSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	const id = "settings.shelf"
	tr := locales.For(cx)
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, id, func() bool { return d.shelf.Get().scoped }, func(project bool) {
			d.shelf.Update(func(p shelfSettingsDraft) shelfSettingsDraft { p.scoped = project; return p })
		})
	}
	remove := settingsCheckbox(cx, id+".removeApplied", tr.GitShelfRemoveApplied, func() bool {
		p := d.shelf.Get()
		if p.scoped && p.override {
			return p.project
		}
		return p.global
	}, func(value bool) {
		d.shelf.Update(func(p shelfSettingsDraft) shelfSettingsDraft {
			if p.scoped {
				p.project, p.override = value, value != p.global
			} else {
				p.global = value
			}
			return p
		})
	})
	return settingsPageWithHeader(id, settingsBreadcrumbWithActions(cx, scope, tr.VersionControlSettings, tr.GitShelf),
		editorSettingsRow(cx, tr.GitShelfRemoveApplied, remove))
}
