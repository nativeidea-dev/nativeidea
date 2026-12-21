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
		CloseWindowAction:     "ask",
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
			return p
		})
	}
	remoteActive := func() bool {
		tree := w.project.Get()
		return tree != nil && tree.remote != nil
	}
	idle := remoteIdleTimeoutView(w, cx, d, remoteActive, edit)
	fields := []core.Node{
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

func remoteIdleTimeoutView(w *workbench, cx *core.Scope, d *settingsDialog, remoteActive func() bool, edit func(func(*remoteDevelopmentPreferences))) core.Node {
	tr := locales.For(cx)
	units := []remoteDurationUnit{{"minutes", 1, tr.SettingsRemoteMinutes}, {"hours", 60, tr.SettingsRemoteHours}, {"days", 1440, tr.SettingsRemoteDays}}
	unitIndex := core.NewSignal(cx, 0)
	draft := core.NewSignal(cx, "")
	customSelected := core.NewSignal(cx, remoteIdleOptionIndex(d.remoteDevelopment.Get().IdleTimeoutMinutes) == 5)
	value := func() int { return d.remoteDevelopment.Get().IdleTimeoutMinutes }
	disabled := func() bool { return !remoteActive() }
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
	custom := core.Show{When: func() bool { return !disabled() && customSelected.Get() && d.remoteDevelopment.Get().IdleTimeoutMinutes != 0 }, Then: func(cx *core.Scope) core.Node {
		return labeledField(160, tr.SettingsRemoteCustomDuration, core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{amount, unit}})
	}}
	idleHint := func() string {
		if !remoteActive() {
			return tr.SettingsRemoteOpenRemoteWindowHint()
		}
		if value() == 0 {
			return tr.SettingsRemoteIdleOffHint()
		}
		return tr.SettingsRemoteIdleActiveHint()
	}
	return core.Group{
		labeledField(160, tr.SettingsRemoteStopBackend, core.View{
			Style: core.Style{Gap: 4, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
			Children: []core.Node{
				w.welcomeSelect(cx, welcomePicker{
					id:       "settings.remoteDevelopment.idleTimeout",
					label:    tr.SettingsRemoteStopBackend,
					options:  remoteIdleOptions(tr),
					minWidth: 240,
					disabled: disabled,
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
				}),
				core.Text{
					TestID:      "settings.remoteDevelopment.idleHint",
					ContentFunc: idleHint,
					Style:       core.Style{FontSize: labelSize, MaxWidth: core.Pt(460), LineHeight: 16},
					StyleFunc:   ui.Colored(role(cx, "textMuted")),
				},
			},
		}),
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
