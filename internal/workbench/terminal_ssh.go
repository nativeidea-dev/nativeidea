package workbench

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) terminalSSHDialog(cx *core.Scope, tree *projectTree, group *terminalGroup) core.Node {
	tr, pane := locales.For(cx), tree.terminals
	profiles := workspace.NormalizeSSHConfigurations(w.sshConfigurations.Get())
	value := core.NewSignal(cx, "")
	selectedProfile := core.NewSignal(cx, "")
	credential := core.NewSignal(cx, "")
	connecting := core.NewSignal(cx, false)
	message := core.NewSignal(cx, "")
	trustFingerprint := core.NewSignal(cx, "")
	destination := func() string { return strings.TrimSpace(value.Get()) }
	selectedConfiguration := func() (workspace.SSHConfiguration, bool) {
		id := selectedProfile.Get()
		for _, configuration := range profiles {
			if configuration.ID == id {
				return configuration, true
			}
		}
		return workspace.SSHConfiguration{}, false
	}
	manualHostInvalid := func() bool {
		host := destination()
		return host == "" || strings.HasPrefix(host, "-") || strings.ContainsFunc(host, func(c rune) bool {
			return unicode.IsSpace(c) || unicode.IsControl(c)
		})
	}
	disabled := func() bool {
		_, profileSelected := selectedConfiguration()
		return !tree.trusted.Get() || connecting.Get() || (!profileSelected && (pane.ssh.Get() == "" || manualHostInvalid()))
	}
	cancel := func() {
		if operation := pane.sshConnect.Get(); operation != nil {
			operation.cancel()
			pane.sshConnect.Set(nil)
		}
		pane.connect.Set(nil)
		if tab := group.selected.Get(); tab != nil {
			w.cx.Post(tab.ref.Focus)
		}
	}
	startManual := func() {
		if disabled() || w.project.Get() != tree {
			return
		}
		host := destination()
		if tab := w.newTerminalTab(tree, group, "", host, []string{pane.ssh.Get(), "-t", "--", host}); tab != nil {
			pane.connect.Set(nil)
			pane.selectTab(tab)
			w.launchTerminal(tree, tab, "", nil)
		}
	}
	finishFailure := func(err error) {
		connecting.Set(false)
		pane.sshConnect.Set(nil)
		message.Set(tr.SettingsSSHConnectionFailed(w.reason(err)))
	}
	finishConnectionError := func(err error) {
		connecting.Set(false)
		pane.sshConnect.Set(nil)
		var hostKeyError *workspace.SSHConnectionError
		if errors.As(err, &hostKeyError) && hostKeyError.Trustable {
			trustFingerprint.Set(hostKeyError.Fingerprint)
		}
		message.Set(tr.SettingsSSHConnectionFailed(w.reason(err)))
	}
	connectProfile := func(trustUnknown bool, expectedFingerprint string) {}
	connectProfile = func(trustUnknown bool, expectedFingerprint string) {
		configuration, ok := selectedConfiguration()
		if !ok || disabled() || w.project.Get() != tree {
			return
		}
		if operation := pane.sshConnect.Get(); operation != nil {
			operation.cancel()
		}
		connecting.Set(true)
		message.Set(tr.TerminalSSHConnecting())
		trustFingerprint.Set("")
		secret := credential.Get()
		ctx, cancel := context.WithTimeout(tree.tools, 20*time.Second)
		pane.sshConnect.Set(&terminalSSHConnect{cancel: cancel})
		go func() {
			if secret == "" && configuration.Auth != workspace.SSHAuthenticationOpenSSH {
				stored, found, err := w.cx.Secrets().Get(sshSecretAccount(configuration.ID, configuration.Auth))
				if err != nil {
					cancel()
					cx.Post(func() { finishFailure(err) })
					return
				}
				if found {
					secret = stored
				}
			}
			var connection *workspace.SSHConnection
			var err error
			if trustUnknown {
				connection, err = workspace.ConnectSSHTrustHostAndRetry(ctx, configuration, secret, expectedFingerprint)
			} else {
				connection, err = workspace.ConnectSSH(ctx, configuration, secret)
			}
			if err != nil {
				cancel()
				cx.Post(func() { finishConnectionError(err) })
				return
			}
			if ctx.Err() != nil {
				_ = connection.Close()
				return
			}
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree || pane.connect.Get() != group {
					_ = connection.Close()
					return
				}
				cancel()
				tab := w.newSSHTerminalTab(tree, group, configuration, secret, connection)
				if tab == nil {
					finishFailure(errors.New("could not create an SSH terminal"))
					return
				}
				pane.sshConnect.Set(nil)
				pane.connect.Set(nil)
				pane.selectTab(tab)
				w.launchTerminal(tree, tab, "", nil)
			})
		}()
	}
	connect := func() {
		if _, profileSelected := selectedConfiguration(); profileSelected {
			connectProfile(false, "")
			return
		}
		startManual()
	}
	dialog := centeredDialog(cx, 440)
	dialog.TestID, dialog.DefaultOpen, dialog.LabelFunc = "terminal.ssh", true, tr.TerminalStartSSH
	dialog.OnCancel = cancel
	children := []core.Node{centeredDialogTitle(cx, tr.TerminalStartSSH, cancel, nil)}
	fields := []core.Node{}
	if len(profiles) > 0 {
		options := []func() string{tr.TerminalSSHUseHost}
		details := []func() string{nil}
		for _, configuration := range profiles {
			profile := configuration
			options = append(options, func() string {
				if profile.Name != "" {
					return profile.Name
				}
				return workspace.SSHConfigurationLabel(profile)
			})
			details = append(details, func() string { return workspace.SSHConfigurationLabel(profile) })
		}
		profilePicker := w.welcomeSelect(cx, welcomePicker{
			id: "terminal.ssh.profile", label: tr.TerminalSSHConfiguration, options: options, details: details, minWidth: 260,
			selected: func() int {
				if id := selectedProfile.Get(); id != "" {
					for index, profile := range profiles {
						if profile.ID == id {
							return index + 1
						}
					}
				}
				return 0
			},
			choose: func(index int) {
				selectedProfile.Set("")
				credential.Set("")
				message.Set("")
				trustFingerprint.Set("")
				if index > 0 {
					selectedProfile.Set(profiles[index-1].ID)
					value.Set("")
				}
			},
		})
		fields = append(fields, labeledField(150, tr.TerminalSSHConfiguration, profilePicker))
	}
	fields = append(fields, core.Show{When: func() bool { _, selected := selectedConfiguration(); return !selected }, Then: func(cx *core.Scope) core.Node {
		return ui.Input{TestID: "terminal.ssh.host", AutoFocus: true, LabelFunc: tr.TerminalSSHHost, PlaceholderFunc: tr.TerminalSSHHost,
			Disabled: func() bool { return pane.ssh.Get() == "" }, Value: value.Get, OnChange: value.Set,
			OnSubmit: func(string) { connect() }, NoAutoCorrect: true}
	}})
	fields = append(fields, core.Show{When: func() bool {
		configuration, selected := selectedConfiguration()
		return selected && configuration.Auth != workspace.SSHAuthenticationOpenSSH
	}, Then: func(cx *core.Scope) core.Node {
		return ui.Input{TestID: "terminal.ssh.credential", LabelFunc: tr.TerminalSSHCredential, Masked: true,
			Value: credential.Get, OnChange: credential.Set, NoAutoCorrect: true}
	}})
	fields = append(fields,
		core.Text{TestID: "terminal.ssh.status", Role: core.RoleStatus, ContentFunc: message.Get, MaxLines: 3,
			Style: core.Style{Color: core.ColorTextMuted}},
		core.Show{When: func() bool { return trustFingerprint.Get() != "" }, Then: func(cx *core.Scope) core.Node {
			return core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
				ui.Button{TestID: "terminal.ssh.trust", TextFunc: tr.TerminalSSHTrustHost, Variant: ui.ButtonOutline,
					Disabled: func() bool { return connecting.Get() }, OnPress: func() { connectProfile(true, trustFingerprint.Get()) }},
			}}
		}},
		core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd}), Children: []core.Node{
			ui.Button{LabelFunc: tr.Cancel, OnPress: cancel},
			ui.Button{TestID: "terminal.ssh.connect", LabelFunc: tr.TerminalConnect, Variant: ui.ButtonPrimary,
				Disabled: disabled, OnPress: connect},
		}},
	)
	children = append(children, core.View{Style: core.Style{Padding: core.Edges{Top: 6, Right: 14, Bottom: 12, Left: 14}, Gap: 12}, Children: fields})
	dialog.Children = children
	return dialog
}
