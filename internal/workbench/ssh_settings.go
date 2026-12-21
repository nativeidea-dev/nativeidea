package workbench

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type sshSecretChange struct {
	account string
	value   string
	remove  bool
}

type sshSecretSnapshot struct {
	value  string
	found  bool
	change sshSecretChange
}

type sshConnectionResult struct {
	running     bool
	message     string
	trust       bool
	address     string
	fingerprint string
	failure     error
}

func sshSecretAccount(id string, auth workspace.SSHAuthentication) string {
	return "ssh-configuration:" + id + ":" + string(auth)
}

func sshCredentialChanges(previous, next []workspace.SSHConfiguration, staged map[string]string) []sshSecretChange {
	previousByID := make(map[string]workspace.SSHConfiguration, len(previous))
	nextByID := make(map[string]workspace.SSHConfiguration, len(next))
	for _, configuration := range previous {
		previousByID[configuration.ID] = configuration
	}
	for _, configuration := range next {
		nextByID[configuration.ID] = configuration
	}
	changes := make(map[string]sshSecretChange)
	for _, configuration := range previous {
		nextConfiguration, exists := nextByID[configuration.ID]
		if !exists || nextConfiguration.Auth != configuration.Auth {
			for _, auth := range []workspace.SSHAuthentication{workspace.SSHAuthenticationPassword, workspace.SSHAuthenticationKeyPair} {
				account := sshSecretAccount(configuration.ID, auth)
				changes[account] = sshSecretChange{account: account, remove: true}
			}
		}
	}
	for _, configuration := range next {
		if configuration.Auth == workspace.SSHAuthenticationOpenSSH {
			continue
		}
		account := sshSecretAccount(configuration.ID, configuration.Auth)
		secret := staged[configuration.ID]
		if configuration.SaveSecret && secret != "" {
			changes[account] = sshSecretChange{account: account, value: secret}
			continue
		}
		if !configuration.SaveSecret {
			if previousConfiguration, exists := previousByID[configuration.ID]; !exists || previousConfiguration.Auth == configuration.Auth && previousConfiguration.SaveSecret {
				changes[account] = sshSecretChange{account: account, remove: true}
			}
		}
	}
	result := make([]sshSecretChange, 0, len(changes))
	for _, change := range changes {
		result = append(result, change)
	}
	slices.SortFunc(result, func(a, b sshSecretChange) int { return strings.Compare(a.account, b.account) })
	return result
}

func persistSSHSecretChanges(secrets core.Secrets, changes []sshSecretChange) (func() error, error) {
	if len(changes) == 0 {
		return func() error { return nil }, nil
	}
	snapshots := make([]sshSecretSnapshot, 0, len(changes))
	skipped := make(map[string]bool)
	for _, change := range changes {
		value, found, err := secrets.Get(change.account)
		if errors.Is(err, core.ErrSecretsUnavailable) && change.remove {
			skipped[change.account] = true
			continue
		}
		if err != nil {
			return nil, err
		}
		snapshots = append(snapshots, sshSecretSnapshot{value: value, found: found, change: change})
	}
	rollback := func() error {
		var rollbackErrors []error
		for index := len(snapshots) - 1; index >= 0; index-- {
			snapshot := snapshots[index]
			var err error
			if snapshot.found {
				err = secrets.Set(snapshot.change.account, snapshot.value)
			} else {
				err = secrets.Delete(snapshot.change.account)
			}
			if err != nil && !errors.Is(err, core.ErrSecretsUnavailable) {
				rollbackErrors = append(rollbackErrors, err)
			}
		}
		return errors.Join(rollbackErrors...)
	}
	for _, change := range changes {
		if skipped[change.account] {
			continue
		}
		var err error
		if change.remove {
			err = secrets.Delete(change.account)
		} else {
			err = secrets.Set(change.account, change.value)
		}
		if err != nil {
			return nil, errors.Join(err, rollback())
		}
	}
	return rollback, nil
}

func nextSSHConfigurationID(configurations ...[]workspace.SSHConfiguration) string {
	used := make(map[string]bool)
	for _, group := range configurations {
		for _, configuration := range group {
			used[configuration.ID] = true
		}
	}
	for index := 1; ; index++ {
		id := "ssh-" + strconv.Itoa(index)
		if !used[id] {
			return id
		}
	}
}

func (w *workbench) sshSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	const prefix = "settings.ssh."
	selected := core.NewSignal(cx, "")
	storedCredential := core.NewSignal(cx, false)
	testResult := core.NewSignal(cx, sshConnectionResult{})
	var testGeneration uint64
	var cancelTest context.CancelFunc
	cancelActiveTest := func() {
		if cancelTest != nil {
			cancelTest()
			cancelTest = nil
		}
		testGeneration++
		testResult.Set(sshConnectionResult{})
	}
	configurations := d.sshConfigurations.GetUntracked()
	if len(configurations) > 0 {
		selected.Set(configurations[0].ID)
	}
	cx.Effect(func() {
		configurations := d.sshConfigurations.Get()
		id := selected.Get()
		if len(configurations) == 0 {
			if id != "" {
				selected.Set("")
			}
			return
		}
		if !slices.ContainsFunc(configurations, func(configuration workspace.SSHConfiguration) bool { return configuration.ID == id }) {
			selected.Set(configurations[0].ID)
		}
	})
	current := func() (workspace.SSHConfiguration, bool) {
		for _, configuration := range d.sshConfigurations.Get() {
			if configuration.ID == selected.Get() {
				return configuration, true
			}
		}
		return workspace.SSHConfiguration{}, false
	}
	updateCurrent := func(update func(*workspace.SSHConfiguration)) {
		cancelActiveTest()
		id := selected.Get()
		d.sshConfigurations.Update(func(previous []workspace.SSHConfiguration) []workspace.SSHConfiguration {
			next := workspace.CloneSSHConfigurations(previous)
			if at := slices.IndexFunc(next, func(configuration workspace.SSHConfiguration) bool { return configuration.ID == id }); at >= 0 {
				update(&next[at])
			}
			return workspace.NormalizeSSHConfigurations(next)
		})
	}
	add := func(copyExisting bool) {
		cancelActiveTest()
		configurations := workspace.CloneSSHConfigurations(d.sshConfigurations.Get())
		configuration := workspace.DefaultSSHConfiguration()
		configuration.ID = nextSSHConfigurationID(configurations, d.savedSSHConfigurations)
		if copyExisting {
			if source, ok := current(); ok {
				configuration = source
				configuration.ID = nextSSHConfigurationID(configurations, d.savedSSHConfigurations)
				name := strings.TrimSpace(configuration.Name)
				if name == "" {
					name = workspace.SSHConfigurationLabel(configuration)
				}
				if name == "" {
					name = configuration.ID
				}
				configuration.Name = name + " (copy)"
				configuration.SaveSecret = false
			}
		} else {
			configuration.Name = tr.SettingsSSHConfigurationNumber(strconv.Itoa(len(configurations) + 1))
		}
		d.sshConfigurations.Set(append(configurations, configuration))
		selected.Set(configuration.ID)
		storedCredential.Set(false)
		testResult.Set(sshConnectionResult{})
	}
	remove := func() {
		cancelActiveTest()
		id := selected.Get()
		configurations := workspace.CloneSSHConfigurations(d.sshConfigurations.Get())
		at := slices.IndexFunc(configurations, func(configuration workspace.SSHConfiguration) bool { return configuration.ID == id })
		if at < 0 {
			return
		}
		configurations = slices.Delete(configurations, at, at+1)
		d.sshConfigurations.Set(configurations)
		if len(configurations) == 0 {
			selected.Set("")
		} else {
			selected.Set(configurations[min(at, len(configurations)-1)].ID)
		}
		d.sshSecrets.Update(func(previous map[string]string) map[string]string {
			next := maps.Clone(previous)
			delete(next, id)
			return next
		})
		d.sshPortText.Update(func(previous map[string]string) map[string]string {
			next := maps.Clone(previous)
			delete(next, id)
			return next
		})
		storedCredential.Set(false)
		testResult.Set(sshConnectionResult{})
	}
	selectConfiguration := func(id string) {
		cancelActiveTest()
		selected.Set(id)
		storedCredential.Set(false)
		testResult.Set(sshConnectionResult{})
	}

	cx.Effect(func() {
		configuration, ok := current()
		if !ok || configuration.Auth == workspace.SSHAuthenticationOpenSSH {
			storedCredential.Set(false)
			return
		}
		id, auth := configuration.ID, configuration.Auth
		go func() {
			_, found, err := w.cx.Secrets().Get(sshSecretAccount(id, auth))
			cx.Post(func() {
				if w.settings == d && d.page.Get() == sshSettingsPage && selected.Get() == id {
					storedCredential.Set(err == nil && found)
				}
			})
		}()
	})

	startTest := func(trustUnknown bool) {
		configuration, ok := current()
		if !ok || strings.TrimSpace(configuration.Host) == "" {
			return
		}
		if cancelTest != nil {
			cancelTest()
		}
		testGeneration++
		generation, id := testGeneration, configuration.ID
		expectedFingerprint := testResult.Get().fingerprint
		testResult.Set(sshConnectionResult{running: true})
		secret := d.sshSecrets.Get()[id]
		ctx, cancel := context.WithTimeout(cx.Context(), 20*time.Second)
		cancelTest = cancel
		go func() {
			defer cancel()
			var err error
			if secret == "" && configuration.Auth != workspace.SSHAuthenticationOpenSSH {
				secret, _, err = w.cx.Secrets().Get(sshSecretAccount(configuration.ID, configuration.Auth))
			}
			var message string
			if err == nil {
				if trustUnknown {
					message, err = workspace.SSHTrustHostAndRetry(ctx, configuration, secret, expectedFingerprint)
				} else {
					message, err = workspace.SSHTestConnection(ctx, configuration, secret)
				}
			}
			cx.Post(func() {
				if w.settings != d || d.page.Get() != sshSettingsPage || selected.Get() != id || generation != testGeneration {
					return
				}
				result := sshConnectionResult{}
				if err != nil {
					result.message = tr.SettingsSSHConnectionFailed(w.reason(err))
					result.failure = err
					var hostKeyError *workspace.SSHConnectionError
					result.trust = errors.As(err, &hostKeyError) && hostKeyError.Trustable
					if errors.As(err, &hostKeyError) {
						result.address = hostKeyError.Address + " · " + hostKeyError.Fingerprint
						result.fingerprint = hostKeyError.Fingerprint
					}
				} else {
					result.message = tr.SettingsSSHConnected(message)
				}
				cancelTest = nil
				testResult.Set(result)
			})
		}()
	}

	addButton := iconButton(cx, prefix+"add", tr.SettingsSSHAdd, icons.Plus, 22, func() { add(false) })
	removeButton := iconButton(cx, prefix+"remove", tr.SettingsSSHRemove, icons.Minus, 22, remove)
	removeButton.Disabled = func() bool { return selected.Get() == "" }
	copyButton := iconButton(cx, prefix+"copy", tr.SettingsSSHCopy, icons.Copy, 22, func() { add(true) })
	copyButton.Disabled = func() bool { _, ok := current(); return !ok }
	toolbar := core.View{Role: core.RoleToolbar, LabelFunc: tr.SettingsSSHConfigurationsActions,
		Style:     row.Merge(core.Style{Gap: 2, Padding: core.Symmetric(2, 4), Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "border")()} },
		Children:  []core.Node{addButton, removeButton, copyButton}}

	list := core.View{TestID: prefix + "list", Role: core.RoleListbox, Style: fill, Children: []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node {
			configurations := d.sshConfigurations.Get()
			if len(configurations) == 0 {
				return core.Text{TestID: prefix + "empty", ContentFunc: tr.SettingsSSHConfigurationsEmpty,
					Style: core.Style{Padding: core.All(8)}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
			}
			rows := make([]core.Node, 0, len(configurations))
			for at := range configurations {
				position := at
				configuration := configurations[position]
				rows = append(rows, core.View{
					TestID: prefix + "row." + strconv.Itoa(position), Role: core.RoleOption,
					Selected: func() bool { return selected.Get() == configuration.ID }, SelectionItem: func() bool { return true },
					OnPress: func(core.PressEvent) { selectConfiguration(configuration.ID) },
					Style:   row.Merge(core.Style{Height: core.Pt(34), Padding: core.Symmetric(0, 8), CornerRadius: 4}),
					StyleFunc: func() core.Style {
						return core.Style{Hover: &core.Style{Background: role(cx, "treeHover")()}, AriaSelected: &core.Style{Background: role(cx, "selection")()}}
					},
					Children: []core.Node{
						core.View{Style: core.Style{MinWidth: core.Pt(0), FlexGrow: 1, FlexShrink: core.Shrink(1)}, Children: []core.Node{
							core.Text{TestID: prefix + "row." + strconv.Itoa(position) + ".name", ContentFunc: func() string {
								name := strings.TrimSpace(configuration.Name)
								if name == "" {
									name = workspace.SSHConfigurationLabel(configuration)
								}
								if name == "" {
									name = configuration.ID
								}
								return name
							}, MaxLines: 1, Style: core.Style{TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(role(cx, "strong"))},
							core.Text{ContentFunc: func() string { return workspace.SSHConfigurationLabel(configuration) }, MaxLines: 1,
								Style: core.Style{FontSize: labelSize, TextOverflow: core.EllipsizeTail}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						}},
					},
				})
			}
			return core.Scroll{TestID: prefix + "scroll", Style: fill, Children: []core.Node{core.View{Style: core.Style{Gap: 2, Padding: core.Symmetric(4, 4)}, Children: rows}}}
		}),
	}}
	left := core.View{TestID: prefix + "pane", Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(620), Height: core.Pt(156), FlexShrink: core.NoShrink, BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden},
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "border")()} }, Children: []core.Node{toolbar, list}}

	field := func(id string, label func() string, value func() string, change func(string), placeholder func() string, masked bool) core.Node {
		input := core.Input{TestID: prefix + id, LabelFunc: label, Value: value, PlaceholderFunc: placeholder, NoAutoCorrect: true, Masked: masked,
			Style:     core.Style{Width: core.Pt(320), MaxWidth: core.Pct(100), Height: core.Pt(28), FlexShrink: core.Shrink(1), MinWidth: core.Pt(120), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) }, OnChange: change}
		return labeledField(160, label, input)
	}
	currentID := func() string {
		configuration, ok := current()
		if !ok {
			return ""
		}
		return configuration.ID
	}
	update := func(change func(*workspace.SSHConfiguration)) {
		updateCurrent(change)
		d.message.Set("")
	}
	nameField := field("name", tr.SettingsSSHName, func() string { value, _ := current(); return value.Name },
		func(value string) {
			update(func(configuration *workspace.SSHConfiguration) { configuration.Name = value })
		}, nil, false)
	hostField := field("host", tr.SettingsSSHHost, func() string { value, _ := current(); return value.Host },
		func(value string) {
			update(func(configuration *workspace.SSHConfiguration) { configuration.Host = value })
		},
		func() string {
			configuration, _ := current()
			if configuration.Auth == workspace.SSHAuthenticationOpenSSH {
				return "host or ~/.ssh/config alias"
			}
			return "example.com"
		}, false)
	userField := field("user", tr.SettingsSSHUserName, func() string { value, _ := current(); return value.User },
		func(value string) {
			update(func(configuration *workspace.SSHConfiguration) { configuration.User = value })
		},
		func() string {
			configuration, _ := current()
			if configuration.Auth == workspace.SSHAuthenticationOpenSSH {
				return tr.SettingsSSHUserFromConfig()
			}
			return ""
		}, false)
	portValue := func() string {
		id := currentID()
		if value, ok := d.sshPortText.Get()[id]; ok {
			return value
		}
		configuration, ok := current()
		if !ok || configuration.Port == 0 {
			return ""
		}
		return strconv.Itoa(configuration.Port)
	}
	updatePort := func(value string) {
		id := currentID()
		if id == "" {
			return
		}
		d.sshPortText.Update(func(previous map[string]string) map[string]string {
			next := maps.Clone(previous)
			next[id] = value
			return next
		})
		if strings.TrimSpace(value) == "" {
			update(func(configuration *workspace.SSHConfiguration) { configuration.Port = 0 })
			return
		}
		port, err := strconv.Atoi(strings.TrimSpace(value))
		if err == nil && port > 0 && port <= 65535 {
			update(func(configuration *workspace.SSHConfiguration) { configuration.Port = port })
		}
	}
	hostInput := core.Input{
		TestID: prefix + "host", LabelFunc: tr.SettingsSSHHost,
		Value: func() string { value, _ := current(); return value.Host },
		PlaceholderFunc: func() string {
			configuration, _ := current()
			if configuration.Auth == workspace.SSHAuthenticationOpenSSH {
				return "host or ~/.ssh/config alias"
			}
			return "example.com"
		},
		NoAutoCorrect: true,
		Style:         core.Style{Width: core.Pt(240), MaxWidth: core.Pct(100), Height: core.Pt(28), FlexShrink: core.Shrink(1), MinWidth: core.Pt(120), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1},
		StyleFunc:     func() core.Style { return settingsFieldStyle(cx) },
		OnChange: func(value string) {
			update(func(configuration *workspace.SSHConfiguration) { configuration.Host = value })
		},
	}
	portInput := core.Input{TestID: prefix + "port", LabelFunc: tr.SettingsSSHPort, Value: portValue,
		PlaceholderFunc: func() string { return "22" }, NoAutoCorrect: true,
		Style: core.Style{Width: core.Pt(76), Height: core.Pt(28), FlexShrink: core.NoShrink, Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1},
		StyleFunc: func() core.Style {
			style := settingsFieldStyle(cx)
			if hasInvalidSSHPortDraft(d) {
				style.BorderColor = role(cx, "error")()
			}
			return style
		}, OnChange: updatePort}
	hostAndPortField := core.View{Style: core.Style{Gap: 3}, Children: []core.Node{
		labeledField(160, tr.SettingsSSHHost,
			core.View{Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignCenter}), Children: []core.Node{
				hostInput,
				settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsSSHPort)),
				portInput,
			}}),
		core.Text{TestID: prefix + "port.error", ContentFunc: func() string {
			if value, ok := d.sshPortText.Get()[currentID()]; ok && invalidSSHPort(value) {
				return tr.SettingsSSHInvalidPort()
			}
			return ""
		}, Style: core.Style{Padding: core.Edges{Left: 160}}, StyleFunc: ui.Colored(role(cx, "error"))},
	}}
	_ = hostField
	authentications := []workspace.SSHAuthentication{workspace.SSHAuthenticationPassword, workspace.SSHAuthenticationKeyPair, workspace.SSHAuthenticationOpenSSH}
	authLabels := []func() string{tr.SettingsSSHPassword, tr.SettingsSSHAuthKeyPair, tr.SettingsSSHAuthOpenSSH}
	authPicker := w.welcomeSelect(cx, welcomePicker{
		id: prefix + "authentication", label: tr.SettingsSSHAuthenticationType, minWidth: 250,
		options: authLabels,
		selected: func() int {
			configuration, _ := current()
			return max(0, slices.Index(authentications, configuration.Auth))
		},
		choose: func(index int) {
			id := currentID()
			if id == "" {
				return
			}
			updateCurrent(func(configuration *workspace.SSHConfiguration) {
				configuration.Auth = authentications[index]
				if configuration.Auth == workspace.SSHAuthenticationOpenSSH {
					configuration.SaveSecret = false
				}
			})
			d.sshSecrets.Update(func(previous map[string]string) map[string]string {
				next := maps.Clone(previous)
				delete(next, id)
				return next
			})
			storedCredential.Set(false)
			testResult.Set(sshConnectionResult{})
		},
	})
	keyPairFields := core.Show{When: func() bool {
		configuration, ok := current()
		return ok && configuration.Auth == workspace.SSHAuthenticationKeyPair
	}, Then: func(cx *core.Scope) core.Node {
		keyField := field("keyFile", tr.SettingsSSHPrivateKeyFile, func() string { value, _ := current(); return value.KeyFile },
			func(value string) {
				update(func(configuration *workspace.SSHConfiguration) { configuration.KeyFile = value })
			},
			func() string { return "~/.ssh/id_ed25519" }, false)
		browse := iconButton(cx, prefix+"keyFile.browse", tr.SettingsSSHBrowse, icons.Folder, 28, func() {
			cx.PickFiles(core.PickFilesOptions{Title: tr.SettingsSSHPrivateKeyFile(), Multiple: false}, func(files []core.File, err error) {
				if err == nil && len(files) == 1 {
					update(func(configuration *workspace.SSHConfiguration) { configuration.KeyFile = files[0].Path })
				}
			})
		})
		return core.View{Style: row.Merge(core.Style{Gap: 6, FlexGrow: 1}), Children: []core.Node{keyField, browse}}
	}}
	secretFields := core.Show{When: func() bool {
		configuration, ok := current()
		return ok && configuration.Auth != workspace.SSHAuthenticationOpenSSH
	}, Then: func(cx *core.Scope) core.Node {
		secretLabel := func() string {
			configuration, _ := current()
			if configuration.Auth == workspace.SSHAuthenticationKeyPair {
				return tr.SettingsSSHPassphrase()
			}
			return tr.SettingsSSHPassword()
		}
		saveLabel := func() string {
			configuration, _ := current()
			if configuration.Auth == workspace.SSHAuthenticationKeyPair {
				return tr.SettingsSSHSavePassphrase()
			}
			return tr.SettingsSSHSavePassword()
		}
		secretField := field("secret", secretLabel, func() string { return d.sshSecrets.Get()[currentID()] }, func(value string) {
			id := currentID()
			if id == "" {
				return
			}
			cancelActiveTest()
			d.sshSecrets.Update(func(previous map[string]string) map[string]string {
				next := maps.Clone(previous)
				if value == "" {
					delete(next, id)
				} else {
					next[id] = value
				}
				return next
			})
			d.message.Set("")
		}, func() string {
			if storedCredential.Get() {
				return tr.SettingsSSHCredentialStored()
			}
			return ""
		}, true)
		saveSecret := settingsCheckbox(cx, prefix+"saveSecret", saveLabel,
			func() bool { configuration, _ := current(); return configuration.SaveSecret },
			func(enabled bool) {
				update(func(configuration *workspace.SSHConfiguration) { configuration.SaveSecret = enabled })
			})
		return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{secretField, saveSecret}}
	}}
	openSSHHint := core.Show{When: func() bool {
		configuration, ok := current()
		return ok && configuration.Auth == workspace.SSHAuthenticationOpenSSH
	}, Then: func(cx *core.Scope) core.Node {
		return core.Text{ContentFunc: tr.SettingsSSHOpenSSHHint, Style: core.Style{MaxWidth: core.Pt(490)}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
	}}
	statusMuted := ui.Colored(role(cx, "textMuted"))
	statusError := ui.Colored(role(cx, "error"))
	statusSuccess := ui.Colored(role(cx, "success"))
	testButton := ui.Button{TestID: prefix + "test", TextFunc: tr.SettingsSSHTestConnection, Variant: ui.ButtonOutline,
		Disabled: func() bool {
			value, ok := current()
			return !ok || strings.TrimSpace(value.Host) == "" || hasInvalidSSHPortDraft(d) || testResult.Get().running
		},
		OnPress: func() { startTest(false) }}
	status := core.Text{TestID: prefix + "status", LiveRegion: core.LiveRegionPolite, ContentFunc: func() string {
		if testResult.Get().running {
			return tr.SettingsSSHConnecting()
		}
		return testResult.Get().message
	}, MaxLines: 3, StyleFunc: func() core.Style {
		result := testResult.Get()
		if result.failure != nil {
			return statusError()
		}
		if result.message != "" {
			return statusSuccess()
		}
		return statusMuted()
	}}
	trustPrompt := core.Show{When: func() bool { return testResult.Get().trust }, Then: func(cx *core.Scope) core.Node {
		return core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
			core.Text{ContentFunc: tr.SettingsSSHTrustUnknownHost, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			core.Text{TestID: prefix + "fingerprint", ContentFunc: func() string { return testResult.Get().address }, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			ui.Button{TestID: prefix + "trust", TextFunc: tr.SettingsSSHTrustHostAndRetry, Variant: ui.ButtonOutline,
				Disabled: func() bool { return testResult.Get().running }, OnPress: func() { startTest(true) }},
		}}
	}}
	configurationFields := func(cx *core.Scope) core.Node {
		return core.View{Style: core.Style{Direction: core.Column, Gap: 8, AlignSelf: core.AlignStretch}, Children: []core.Node{
			settingsSectionTitle(cx, tr.SettingsDeploymentConnection), nameField, hostAndPortField, userField,
			labeledField(160, tr.SettingsSSHAuthenticationType, authPicker), keyPairFields, secretFields, openSSHHint,
			core.View{Style: row.Merge(core.Style{Gap: 8, AlignItems: core.AlignCenter, Padding: core.Edges{Top: 6}}), Children: []core.Node{testButton, status}},
			trustPrompt,
		}}
	}
	form := core.View{TestID: prefix + "form", Style: core.Style{AlignSelf: core.AlignStretch}, Children: []core.Node{
		core.Show{When: func() bool { _, ok := current(); return !ok }, Then: func(cx *core.Scope) core.Node {
			return core.View{TestID: prefix + "form.empty", Style: core.Style{Padding: core.Symmetric(12, 0)},
				Children: []core.Node{core.Text{ContentFunc: tr.SettingsSSHConfigurationSelect, StyleFunc: ui.Colored(role(cx, "textMuted"))}}}
		}},
		core.Show{When: func() bool { _, ok := current(); return ok }, Then: configurationFields},
	}}

	content := core.View{
		TestID: prefix + "content",
		Style:  core.Style{Direction: core.Column, AlignSelf: core.AlignStretch, Gap: 12},
		Children: []core.Node{
			left,
			form,
			core.Text{ContentFunc: tr.SettingsSSHSharedNote, Style: core.Style{MaxWidth: core.Pt(650)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		},
	}
	return settingsPage(cx, prefix+"page", []func() string{tr.ToolsMenu, tr.SettingsSSHConfigurations}, content)
}

func hasInvalidSSHPortDraft(d *settingsDialog) bool {
	for _, value := range d.sshPortText.Get() {
		if invalidSSHPort(value) {
			return true
		}
	}
	return false
}

func invalidSSHPort(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	port, err := strconv.Atoi(value)
	return err != nil || port < 1 || port > 65535
}

func (w *workbench) commitSSHConfigurationDraft(d *settingsDialog, configurations []workspace.SSHConfiguration) error {
	next := workspace.NormalizeSSHConfigurations(configurations)
	if !slices.Equal(next, d.savedSSHConfigurations) {
		if err := w.sshConfigurations.Set(next); err != nil {
			return err
		}
	}
	d.sshConfigurations.Set(workspace.CloneSSHConfigurations(next))
	d.savedSSHConfigurations = workspace.CloneSSHConfigurations(next)
	d.sshPortText.Set(map[string]string{})
	d.sshSecrets.Set(map[string]string{})
	d.savedSSHSecrets = map[string]string{}
	return nil
}
