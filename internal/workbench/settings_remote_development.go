package workbench

import (
	"errors"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const remoteDevelopmentSettingsPage = "tools.remoteDevelopment"

const (
	remoteDevelopmentSSH          = "ssh"
	remoteDevelopmentWSL          = "wsl"
	remoteDevelopmentDevContainer = "devContainer"
	defaultRemoteIdleTimeoutMin   = 180
	maxRemoteIdleTimeoutMin       = 65535
)

// remoteDevelopmentPreferences contains connection defaults. Credentials stay
// in the SSH configuration's scoped secret store and are never copied here.
type remoteDevelopmentPreferences struct {
	HostKind              string `json:"hostKind"`
	SSHConfigurationID    string `json:"sshConfigurationID"`
	WSLDistro             string `json:"wslDistro"`
	ProjectPath           string `json:"projectPath"`
	ReconnectOnDisconnect bool   `json:"reconnectOnDisconnect"`
	IdleTimeoutMinutes    int    `json:"idleTimeoutMinutes"`
	CloseWindowAction     string `json:"closeWindowAction,omitempty"` // "", "ask", "keep", "stop"
}

func defaultRemoteDevelopmentPreferences() remoteDevelopmentPreferences {
	return remoteDevelopmentPreferences{
		HostKind:              remoteDevelopmentSSH,
		ProjectPath:           "~",
		ReconnectOnDisconnect: true,
		IdleTimeoutMinutes:    defaultRemoteIdleTimeoutMin,
	}
}

func normalizeRemoteDevelopmentPreferences(p remoteDevelopmentPreferences, configurations []workspace.SSHConfiguration) remoteDevelopmentPreferences {
	defaults := defaultRemoteDevelopmentPreferences()
	if p.HostKind != remoteDevelopmentSSH && p.HostKind != remoteDevelopmentWSL && p.HostKind != remoteDevelopmentDevContainer {
		p.HostKind = defaults.HostKind
	}
	p.SSHConfigurationID = strings.TrimSpace(p.SSHConfigurationID)
	if p.HostKind == remoteDevelopmentSSH && p.SSHConfigurationID != "" {
		found := false
		for _, configuration := range configurations {
			if configuration.ID == p.SSHConfigurationID {
				found = true
				break
			}
		}
		if !found {
			p.SSHConfigurationID = ""
		}
	}
	p.WSLDistro = strings.TrimSpace(p.WSLDistro)
	if p.HostKind == remoteDevelopmentWSL && workspace.ValidateWSLDistroName(p.WSLDistro) != nil {
		p.WSLDistro = ""
	}
	p.ProjectPath = strings.TrimSpace(p.ProjectPath)
	if p.ProjectPath == "" {
		p.ProjectPath = defaults.ProjectPath
	}
	if strings.ContainsAny(p.ProjectPath, "\x00\r\n") {
		p.ProjectPath = defaults.ProjectPath
	}
	if p.IdleTimeoutMinutes < 0 || p.IdleTimeoutMinutes > maxRemoteIdleTimeoutMin {
		p.IdleTimeoutMinutes = defaults.IdleTimeoutMinutes
	}
	if p.CloseWindowAction != "ask" && p.CloseWindowAction != "keep" && p.CloseWindowAction != "stop" {
		p.CloseWindowAction = "ask"
	}
	return p
}

func equalRemoteDevelopmentPreferences(a, b remoteDevelopmentPreferences) bool {
	return a == b
}

func (p remoteDevelopmentPreferences) validate() error {
	if p.HostKind != remoteDevelopmentSSH && p.HostKind != remoteDevelopmentWSL && p.HostKind != remoteDevelopmentDevContainer {
		return errors.New("invalid remote host type")
	}
	if p.HostKind == remoteDevelopmentWSL && workspace.ValidateWSLDistroName(p.WSLDistro) != nil {
		return errors.New("WSL distribution is invalid")
	}
	if strings.TrimSpace(p.ProjectPath) == "" || strings.ContainsAny(p.ProjectPath, "\x00\r\n") {
		return errors.New("remote project directory is invalid")
	}
	if p.IdleTimeoutMinutes < 0 || p.IdleTimeoutMinutes > maxRemoteIdleTimeoutMin {
		return errors.New("remote idle timeout must be between 0 and 65535 minutes")
	}
	return nil
}

func (w *workbench) applyRemoteDevelopmentSettings(d *settingsDialog) error {
	next := d.remoteDevelopment.Get()
	next.ProjectPath = d.remoteProjectPath.Get()
	next = normalizeRemoteDevelopmentPreferences(next, d.sshConfigurations.Get())
	if err := next.validate(); err != nil {
		return err
	}
	if !equalRemoteDevelopmentPreferences(next, d.savedRemoteDevelopment) {
		if err := w.remoteDevelopment.Set(next); err != nil {
			return err
		}
		d.savedRemoteDevelopment = next
		d.remoteDevelopment.Set(next)
	}
	d.remoteProjectPath.Set(next.ProjectPath)
	return nil
}

func (w *workbench) remoteDevelopmentSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	edit := func(fn func(*remoteDevelopmentPreferences)) {
		d.remoteDevelopment.Update(func(p remoteDevelopmentPreferences) remoteDevelopmentPreferences {
			fn(&p)
			// Keep the draft value exactly as entered. Normalizing on every
			// keystroke makes it impossible to clear a controlled text field,
			// because an empty project path is immediately replaced with "~".
			// Apply performs the persisted-value normalization once the draft is
			// complete.
			return p
		})
	}
	hostKinds := []string{remoteDevelopmentSSH}
	hostLabels := []func() string{tr.SettingsRemoteHostSSH}
	if cx.Env().OS() == core.OSWindows {
		hostKinds = append(hostKinds, remoteDevelopmentWSL)
		hostLabels = append(hostLabels, tr.SettingsRemoteHostWSL)
	}
	hostKinds = append(hostKinds, remoteDevelopmentDevContainer)
	hostLabels = append(hostLabels, tr.SettingsRemoteHostDevContainer)
	hostPicker := w.welcomeSelect(cx, welcomePicker{
		id:       "settings.remoteDevelopment.hostKind",
		label:    tr.SettingsRemoteHostType,
		options:  hostLabels,
		minWidth: 220,
		selected: func() int { return indexOfString(hostKinds, d.remoteDevelopment.Get().HostKind) },
		choose: func(index int) {
			hostKind := hostKinds[index]
			edit(func(p *remoteDevelopmentPreferences) { p.HostKind = hostKind })
			if hostKind == remoteDevelopmentWSL {
				w.refreshWSLDistros()
			}
		},
	})
	sshOptions := make([]func() string, 0, len(d.sshConfigurations.Get()))
	sshDetails := make([]func() string, 0, len(d.sshConfigurations.Get()))
	sshIDs := make([]string, 0, len(d.sshConfigurations.Get()))
	for _, configuration := range workspace.NormalizeSSHConfigurations(d.sshConfigurations.Get()) {
		configuration := configuration
		sshIDs = append(sshIDs, configuration.ID)
		sshOptions = append(sshOptions, func() string {
			if name := strings.TrimSpace(configuration.Name); name != "" {
				return name
			}
			return workspace.SSHConfigurationLabel(configuration)
		})
		sshDetails = append(sshDetails, func() string { return workspace.SSHConfigurationLabel(configuration) })
	}
	sshPicker := w.welcomeSelect(cx, welcomePicker{
		id:         "settings.remoteDevelopment.sshConfiguration",
		label:      tr.SettingsRemoteSSHConfiguration,
		options:    sshOptions,
		details:    sshDetails,
		minWidth:   220,
		allowEmpty: true,
		selected:   func() int { return indexOfString(sshIDs, d.remoteDevelopment.Get().SSHConfigurationID) },
		choose: func(index int) {
			if index < 0 || index >= len(sshIDs) {
				return
			}
			edit(func(p *remoteDevelopmentPreferences) { p.SSHConfigurationID = sshIDs[index] })
		},
		disabled: func() bool {
			return d.remoteDevelopment.Get().HostKind != remoteDevelopmentSSH || len(sshOptions) == 0
		},
	})
	sshHint := tr.SettingsRemoteNoSSHConfigurations
	if len(sshOptions) > 0 {
		sshHint = tr.SettingsRemoteSSHHint
	}
	wslDistroPicker := func(cx *core.Scope) core.Node {
		distros := w.wslDistros.Get()
		options := make([]func() string, 0, len(distros))
		for _, distro := range distros {
			value := distro
			options = append(options, func() string { return value })
		}
		return labeledField(160, tr.SettingsRemoteWSLDistro, w.welcomeSelect(cx, welcomePicker{
			id: "settings.remoteDevelopment.wslDistro", label: tr.SettingsRemoteWSLDistro,
			options: options, minWidth: 220,
			allowEmpty: true,
			selected:   func() int { return indexOfString(w.wslDistros.Get(), d.remoteDevelopment.Get().WSLDistro) },
			choose: func(index int) {
				distros := w.wslDistros.Get()
				if index >= 0 && index < len(distros) {
					edit(func(p *remoteDevelopmentPreferences) { p.WSLDistro = distros[index] })
				}
			},
			disabled: func() bool { return w.wslLoading.Get() || len(w.wslDistros.Get()) == 0 },
		}))
	}
	projectPath := core.Input{TestID: "settings.remoteDevelopment.projectPath", LabelFunc: tr.SettingsRemoteProjectDirectory,
		PlaceholderFunc: tr.SettingsRemoteProjectDirectoryPlaceholder, NoAutoCorrect: true,
		Value: func() string { return d.remoteProjectPath.Get() }, OnChange: func(value string) { d.remoteProjectPath.Set(value) },
		OnBlur:    func() { edit(func(p *remoteDevelopmentPreferences) { p.ProjectPath = d.remoteProjectPath.Get() }) },
		Style:     core.Style{Width: core.Pt(320), MaxWidth: core.Pct(100), Height: core.Pt(28), FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) }}

	idle := remoteIdleTimeoutView(w, cx, d, edit)
	fields := []core.Node{
		settingsSectionTitle(cx, tr.SettingsRemoteTarget),
		labeledField(160, tr.SettingsRemoteHostType, hostPicker),
		core.Show{When: func() bool { return d.remoteDevelopment.Get().HostKind == remoteDevelopmentSSH }, Then: func(cx *core.Scope) core.Node {
			return core.Group{
				labeledField(160, tr.SettingsRemoteSSHConfiguration, sshPicker),
				core.Text{ContentFunc: sshHint, Style: core.Style{FontSize: labelSize, Margin: core.Edges{Left: 172}}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}
		}},
		core.Show{When: func() bool { return d.remoteDevelopment.Get().HostKind == remoteDevelopmentWSL }, Then: func(cx *core.Scope) core.Node {
			return core.Group{core.Dynamic(wslDistroPicker),
				notice(cx, "settings.remoteDevelopment.wslError", w.wslError),
				core.Show{When: func() bool { return w.wslError.Get() == "" && !w.wslLoading.Get() && len(w.wslDistros.Get()) == 0 }, Then: func(cx *core.Scope) core.Node {
					return core.Text{ContentFunc: tr.SettingsRemoteNoWSLDistros,
						Style: core.Style{FontSize: labelSize, Margin: core.Edges{Left: 172}}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
				}},
			}
		}},
		labeledField(160, tr.SettingsRemoteProjectDirectory, projectPath),
		core.Show{When: func() bool { return d.remoteDevelopment.Get().HostKind == remoteDevelopmentWSL }, Then: func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: tr.SettingsRemoteWSLPathHint,
				Style: core.Style{FontSize: labelSize, Margin: core.Edges{Left: 172}}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
		}},
		core.Show{When: func() bool { return d.remoteDevelopment.Get().HostKind == remoteDevelopmentDevContainer }, Then: func(cx *core.Scope) core.Node {
			return core.Text{TestID: "settings.remoteDevelopment.containerHint", ContentFunc: tr.SettingsRemoteContainerProjectHint,
				Style: core.Style{FontSize: labelSize, Margin: core.Edges{Left: 172}}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
		}},
		welcomeCheckbox(cx, "settings.remoteDevelopment.reconnect", tr.SettingsRemoteReconnect,
			func() bool { return d.remoteDevelopment.Get().ReconnectOnDisconnect }, func(value bool) { edit(func(p *remoteDevelopmentPreferences) { p.ReconnectOnDisconnect = value }) }),
		settingsSectionTitle(cx, tr.SettingsRemoteBackend),
		idle,
		labeledField(160, tr.SettingsRemoteCloseWindow, w.welcomeSelect(cx, welcomePicker{
			id:       "settings.remoteDevelopment.closeWindowAction",
			label:    tr.SettingsRemoteCloseWindow,
			minWidth: 240,
			options:  []func() string{tr.SettingsGitAsk, tr.SettingsRemoteCloseKeep, tr.SettingsRemoteCloseStop},
			selected: func() int {
				switch d.remoteDevelopment.Get().CloseWindowAction {
				case "keep":
					return 1
				case "stop":
					return 2
				default:
					return 0
				}
			},
			choose: func(index int) {
				actions := []string{"ask", "keep", "stop"}
				edit(func(p *remoteDevelopmentPreferences) { p.CloseWindowAction = actions[index] })
			},
		})),
		core.Text{ContentFunc: tr.SettingsRemoteLifecycleHint, Style: core.Style{FontSize: labelSize, Margin: core.Edges{Top: 2}}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
	}
	return settingsPage(cx, remoteDevelopmentSettingsPage, []func() string{tr.ToolsMenu, tr.SettingsRemoteDevelopment}, fields...)
}

func indexOfString(values []string, value string) int {
	for index, candidate := range values {
		if candidate == value {
			return index
		}
	}
	return -1
}

type remoteDurationUnit struct {
	name  string
	scale int
	label func() string
}

func remoteIdleTimeoutView(w *workbench, cx *core.Scope, d *settingsDialog, edit func(func(*remoteDevelopmentPreferences))) core.Node {
	tr := locales.For(cx)
	units := []remoteDurationUnit{{"minutes", 1, tr.SettingsRemoteMinutes}, {"hours", 60, tr.SettingsRemoteHours}, {"days", 1440, tr.SettingsRemoteDays}}
	unitIndex := core.NewSignal(cx, 0)
	draft := core.NewSignal(cx, "")
	customSelected := core.NewSignal(cx, remoteIdleOptionIndex(d.remoteDevelopment.Get().IdleTimeoutMinutes) == 5)
	value := func() int { return d.remoteDevelopment.Get().IdleTimeoutMinutes }
	format := func(minutes int) string {
		unit := units[unitIndex.Get()]
		return formatRemoteDuration(minutes, unit.scale)
	}
	parse := func(text string) (int, bool) {
		value, ok := parseRemoteDuration(text, units[unitIndex.Get()].scale)
		if !ok {
			return 0, false
		}
		return value, value >= 1 && value <= maxRemoteIdleTimeoutMin
	}
	invalid := func() bool {
		text := draft.Get()
		if text == "" {
			return false
		}
		_, ok := parse(text)
		return !ok
	}
	amount := core.Input{TestID: "settings.remoteDevelopment.customDuration", LabelFunc: tr.SettingsRemoteCustomDuration,
		Value: func() string {
			if text := draft.Get(); text != "" {
				return text
			}
			return format(value())
		}, OnChange: func(text string) {
			draft.Set(text)
			if next, ok := parse(text); ok {
				edit(func(p *remoteDevelopmentPreferences) { p.IdleTimeoutMinutes = next })
			}
		}, OnBlur: func() { draft.Set("") }, NoAutoCorrect: true,
		Style: core.Style{Width: core.Pt(92), Height: core.Pt(28), Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1},
		StyleFunc: func() core.Style {
			style := settingsFieldStyle(cx)
			if invalid() {
				style.BorderColor = role(cx, "danger")()
			}
			return style
		}}
	unit := w.welcomeSelect(cx, welcomePicker{
		id:       "settings.remoteDevelopment.durationUnit",
		label:    tr.SettingsRemoteDurationUnit,
		options:  []func() string{units[0].label, units[1].label, units[2].label},
		minWidth: 110,
		selected: unitIndex.Get,
		choose:   func(index int) { unitIndex.Set(index); draft.Set("") },
	})
	custom := core.Show{When: func() bool { return customSelected.Get() && d.remoteDevelopment.Get().IdleTimeoutMinutes != 0 }, Then: func(cx *core.Scope) core.Node {
		return core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{amount, unit}}
	}}
	return core.Group{
		labeledField(160, tr.SettingsRemoteStopBackend, w.welcomeSelect(cx, welcomePicker{
			id:       "settings.remoteDevelopment.idleTimeout",
			label:    tr.SettingsRemoteStopBackend,
			options:  remoteIdleOptions(tr),
			minWidth: 240,
			selected: func() int { return remoteIdleOptionIndex(value()) },
			choose: func(index int) {
				minutes := remoteIdleOptionMinutes(index)
				if minutes < 0 {
					customSelected.Set(true)
					minutes = value()
				} else {
					customSelected.Set(false)
				}
				edit(func(p *remoteDevelopmentPreferences) { p.IdleTimeoutMinutes = minutes })
				draft.Set("")
			},
		})),
		core.Show{When: invalid, Then: func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: tr.SettingsRemoteDurationInvalid, Style: core.Style{FontSize: labelSize, Margin: core.Edges{Left: 172}}, StyleFunc: ui.Colored(role(cx, "danger"))}
		}},
		custom,
	}
}

func formatRemoteDuration(minutes, scale int) string {
	value := float64(minutes) / float64(scale)
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func parseRemoteDuration(text string, scale int) (int, bool) {
	text = strings.TrimSpace(strings.ReplaceAll(text, ",", "."))
	if text == "" {
		return 0, false
	}
	decimal, err := strconv.ParseFloat(text, 64)
	if err != nil || decimal <= 0 {
		return 0, false
	}
	value := decimal * float64(scale)
	rounded := int(value + 0.5)
	if value < 1 || rounded < 1 || rounded > maxRemoteIdleTimeoutMin || float64(rounded) != value {
		return 0, false
	}
	return rounded, true
}

func remoteIdleOptions(tr locales.Messages) []func() string {
	return []func() string{
		func() string { return tr.SettingsRemoteAfter(remoteDurationLabel(30, tr.SettingsRemoteMinutes)) },
		func() string { return tr.SettingsRemoteAfter(remoteDurationLabel(1, tr.SettingsRemoteHours)) },
		func() string { return tr.SettingsRemoteAfterDefault(remoteDurationLabel(3, tr.SettingsRemoteHours)) },
		func() string { return tr.SettingsRemoteAfter(remoteDurationLabel(8, tr.SettingsRemoteHours)) },
		func() string { return tr.SettingsRemoteAfter(remoteDurationLabel(1, tr.SettingsRemoteDays)) },
		tr.SettingsRemoteCustom,
		tr.SettingsRemoteNever,
	}
}

func remoteDurationLabel(value int, unit func() string) string {
	label := strings.ToLower(unit())
	if value == 1 {
		label = strings.TrimSuffix(label, "s")
	}
	separator := " "
	if strings.ContainsAny(label, "分钟小时天") {
		separator = ""
	}
	return strconv.Itoa(value) + separator + label
}

func remoteIdleOptionIndex(minutes int) int {
	switch minutes {
	case 30:
		return 0
	case 60:
		return 1
	case 180:
		return 2
	case 480:
		return 3
	case 1440:
		return 4
	case 0:
		return 6
	default:
		return 5
	}
}

func remoteIdleOptionMinutes(index int) int {
	switch index {
	case 0:
		return 30
	case 1:
		return 60
	case 2:
		return 180
	case 3:
		return 480
	case 4:
		return 1440
	case 6:
		return 0
	default:
		return -1
	}
}
