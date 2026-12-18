package workbench

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) sshProfilePicker(cx *core.Scope, id string, label func() string, selectedID func() string, choose func(string)) core.Node {
	tr := locales.For(cx)
	profiles := workspace.NormalizeSSHConfigurations(w.sshConfigurations.Get())
	options := []func() string{tr.SettingsRunTargetsUseHostOrAlias}
	for _, profile := range profiles {
		configuration := profile
		options = append(options, func() string {
			name := configuration.Name
			if name == "" {
				name = workspace.SSHConfigurationLabel(configuration)
			}
			return name + " · " + workspace.SSHConfigurationLabel(configuration)
		})
	}

	missingID := selectedID()
	missing := missingID != "" && !slices.ContainsFunc(profiles, func(profile workspace.SSHConfiguration) bool { return profile.ID == missingID })
	if missing {
		options = append(options, func() string { return tr.SettingsRunTargetsMissingSSHProfile(missingID) })
	}

	return w.welcomeSelect(cx, welcomePicker{
		id: id, label: label, options: options, minWidth: 220,
		selected: func() int {
			id := selectedID()
			if id == "" {
				return 0
			}
			for index, profile := range profiles {
				if profile.ID == id {
					return index + 1
				}
			}
			if missing {
				return len(profiles) + 1
			}
			return 0
		},
		choose: func(index int) {
			if index == 0 {
				choose("")
				return
			}
			if index <= len(profiles) {
				choose(profiles[index-1].ID)
			}
		},
	})
}
