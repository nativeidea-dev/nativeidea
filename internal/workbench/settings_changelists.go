package workbench

import (
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const changelistsSettingsPage = "vcs.changelists"

func changelistsSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	option := settingsCheckbox(cx, "settings.changelists.auto", tr.SettingsAutoChangelists, d.autoChangelists.Get, d.autoChangelists.Set)
	return paddedSettingsPage("settings.changelists", settingsBreadcrumb(cx, tr.VersionControlSettings, tr.SettingsChangelists),
		core.Edges{Top: 4, Left: 39, Right: 59, Bottom: 20},
		editorSettingsRow(cx, tr.SettingsAutoChangelists, settingsDependentCheckbox(cx, option, d.busy.Get)),
	)
}
