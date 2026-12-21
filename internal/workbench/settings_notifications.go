package workbench

import (
	"maps"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const notificationSettingsPage = "notifications"

type notificationPopup uint8

const (
	notificationBalloon notificationPopup = iota
	notificationSticky
	notificationSilent
)

type notificationGroup string

const (
	notificationSystem          notificationGroup = "system"
	notificationLanguageServers notificationGroup = "lsp"
	notificationVersionControl  notificationGroup = "vcs"
	notificationRun             notificationGroup = "run"
	notificationTools           notificationGroup = "tools"
	notificationSearch          notificationGroup = "search"
	notificationDistractionFree notificationGroup = "distractionFree"
	notificationTerminal        notificationGroup = "terminal"
)

type notificationGroupSpec struct {
	id    notificationGroup
	label func(locales.Messages) string
}

var notificationGroups = []notificationGroupSpec{
	{notificationSystem, locales.Messages.SettingsNotificationGroupSystem},
	{notificationLanguageServers, locales.Messages.SettingsNotificationGroupLanguageServers},
	{notificationVersionControl, locales.Messages.VersionControlSettings},
	{notificationRun, locales.Messages.SettingsNotificationGroupRun},
	{notificationTools, locales.Messages.SettingsNotificationGroupExternalTools},
	{notificationSearch, locales.Messages.SettingsNotificationGroupFind},
	{notificationPlugins, locales.Messages.WelcomePlugins},
	{notificationTerminal, locales.Messages.Terminal},
	{notificationUpdates, locales.Messages.SettingsNotificationGroupUpdates},
	{notificationDistractionFree, locales.Messages.SettingsNotificationGroupDistractionFree},
}

type notificationGroupPreferences struct {
	Popup   notificationPopup
	HideLog bool
}

type notificationPreferences struct {
	HideBalloons, Sound, DisableSystem bool
	HideGitLog                         bool                                               `json:",omitempty"`
	GitPopup                           notificationPopup                                  `json:",omitempty"`
	Groups                             map[notificationGroup]notificationGroupPreferences `json:",omitempty"`
	TerminalCompletion                 terminalCompletionMode
	TerminalThreshold                  int
}

type terminalCompletionMode uint8

const (
	terminalNotifyLong terminalCompletionMode = iota
	terminalNotifyOff
	terminalNotifyAll
)

func (p notificationPreferences) terminalThreshold() int {
	if p.TerminalThreshold == 0 {
		return 10
	}
	return min(86_400, max(1, p.TerminalThreshold))
}

func (p notificationPreferences) group(id notificationGroup) notificationGroupPreferences {
	if group, ok := p.Groups[id]; ok {
		return group
	}
	if id == notificationVersionControl {
		return notificationGroupPreferences{Popup: p.GitPopup, HideLog: p.HideGitLog}
	}
	return notificationGroupPreferences{}
}

func (p notificationPreferences) same(other notificationPreferences) bool {
	return p.HideBalloons == other.HideBalloons && p.Sound == other.Sound && p.DisableSystem == other.DisableSystem &&
		p.GitPopup == other.GitPopup && p.HideGitLog == other.HideGitLog && maps.Equal(p.Groups, other.Groups) &&
		p.TerminalCompletion == other.TerminalCompletion && p.terminalThreshold() == other.terminalThreshold()
}

func (p notificationPreferences) withGroup(id notificationGroup, change func(*notificationGroupPreferences)) notificationPreferences {
	group := p.group(id)
	change(&group)
	if id == notificationVersionControl {
		p.GitPopup, p.HideGitLog = 0, false
	}
	groups := make(map[notificationGroup]notificationGroupPreferences, len(p.Groups)+1)
	maps.Copy(groups, p.Groups)
	if group == (notificationGroupPreferences{}) {
		delete(groups, id)
	} else {
		groups[id] = group
	}
	p.Groups = groups
	return p
}

func notificationSettingsSearchTerms(tr, en locales.Messages) []string {
	terms := []string{tr.Notifications(), en.Notifications(), tr.SettingsNotificationBalloons(), en.SettingsNotificationBalloons(),
		tr.SettingsNotificationSound(), en.SettingsNotificationSound(), tr.SettingsNotificationSystem(), en.SettingsNotificationSystem(),
		tr.SettingsNotificationPopup(), en.SettingsNotificationPopup(), tr.SettingsNotificationSticky(), en.SettingsNotificationSticky(),
		tr.SettingsNotificationNoPopup(), en.SettingsNotificationNoPopup(), tr.SettingsNotificationLog(), en.SettingsNotificationLog(),
		tr.SettingsNotifyTerminalCompletion(), en.SettingsNotifyTerminalCompletion(), tr.SettingsNotifyTerminalMinimum(), en.SettingsNotifyTerminalMinimum()}
	for _, group := range notificationGroups {
		terms = append(terms, group.label(tr), group.label(en))
	}
	return terms
}

func (w *workbench) notificationSettingsView(cx *core.Scope, draft *core.Signal[notificationPreferences]) core.Node {
	tr := locales.For(cx)
	check := func(id string, label func() string, field func(*notificationPreferences) *bool, inverted bool) core.Node {
		return editorSettingsRow(cx, label, settingsCheckbox(cx, "settings.notifications."+id, label, func() bool {
			value := draft.Get()
			return *field(&value) != inverted
		}, func(checked bool) {
			draft.Update(func(p notificationPreferences) notificationPreferences {
				*field(&p) = checked != inverted
				return p
			})
		}))
	}
	checks := core.View{Style: core.Style{AlignSelf: core.AlignStretch}, Children: []core.Node{
		check("balloons", tr.SettingsNotificationBalloons, func(p *notificationPreferences) *bool { return &p.HideBalloons }, true),
		check("sound", tr.SettingsNotificationSound, func(p *notificationPreferences) *bool { return &p.Sound }, false),
		check("system", tr.SettingsNotificationSystem, func(p *notificationPreferences) *bool { return &p.DisableSystem }, true),
	}}
	return paddedSettingsPage("settings.notifications", settingsBreadcrumb(cx, tr.AppearanceAndBehavior, tr.Notifications),
		core.Edges{Top: 4, Left: 39, Right: 59, Bottom: 20}, checks,
		editorSettingsSection(cx, tr.SettingsNotificationGroups, false, w.notificationGroupSettings(cx, draft)),
		w.terminalNotificationSettings(cx, draft),
	)
}

func (w *workbench) terminalNotificationSettings(cx *core.Scope, draft *core.Signal[notificationPreferences]) core.Node {
	const id = "settings.notifications.terminal"
	tr := locales.For(cx)
	modes := [...]terminalCompletionMode{terminalNotifyOff, terminalNotifyLong, terminalNotifyAll}
	selectMode := w.welcomeSelect(cx, welcomePicker{id: id + ".completion", label: tr.SettingsNotifyTerminalCompletion, minWidth: 190,
		options: []func() string{tr.SettingsNotifyTerminalOff, tr.SettingsNotifyTerminalLong, tr.SettingsNotifyTerminalAll},
		selected: func() int {
			for index, mode := range modes {
				if draft.Get().TerminalCompletion == mode {
					return index
				}
			}
			return 1
		}, choose: func(index int) {
			draft.Update(func(p notificationPreferences) notificationPreferences { p.TerminalCompletion = modes[index]; return p })
		},
	})
	threshold := settingsInteger(cx, id+".threshold", tr.SettingsNotifyTerminalMinimum, 1, 86_400,
		func() int { return draft.Get().terminalThreshold() }, func(value int) {
			draft.Update(func(p notificationPreferences) notificationPreferences { p.TerminalThreshold = value; return p })
		}, nil)
	hint := core.Text{ContentFunc: tr.SettingsNotifyTerminalHint, Style: core.Style{FontSize: labelSize, MaxWidth: core.Pt(365)},
		StyleFunc: ui.Colored(role(cx, "textMuted"))}
	narrow := core.NewSignal(cx, false)
	field := func(label func() string, content core.Node) core.Node {
		return settingsSearchRow(cx, label, core.View{Style: core.Style{AlignItems: core.AlignStart, Gap: 5}, StyleFunc: func() core.Style {
			if narrow.Get() {
				return core.Style{Direction: core.Column}
			}
			return core.Style{Direction: core.Row}
		}, Children: []core.Node{
			core.Text{ContentFunc: settingsLabelWithColon(cx, label), Style: core.Style{FlexShrink: core.NoShrink}, StyleFunc: func() core.Style {
				if narrow.Get() {
					return core.Style{}
				}
				return core.Style{Width: core.Pt(291), Padding: core.Edges{Top: 6}}
			}}, content,
		}})
	}
	section := editorSettingsSection(cx, tr.Terminal, false,
		field(tr.SettingsNotifyTerminalCompletion, core.View{Style: core.Style{Gap: 4, AlignItems: core.AlignStart, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
			Children: []core.Node{selectMode, hint}}),
		field(tr.SettingsNotifyTerminalMinimum, core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
			threshold, core.Text{ContentFunc: tr.SettingsNotifyTerminalSeconds, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}}),
	).(core.View)
	section.OnLayout = func(bounds core.Bounds) { narrow.Set(bounds.Size.Width < 530) }
	return section
}

func (w *workbench) notificationGroupSettings(cx *core.Scope, draft *core.Signal[notificationPreferences]) core.Node {
	tr, en := locales.For(cx), locales.In("en")
	selection := base.NewSelection(cx, false)
	selection.Set(0)
	ref := new(core.Ref)
	narrow := core.NewSignal(cx, false)
	focused := core.NewSignal(cx, false)
	cx.Effect(func() {
		for index, group := range notificationGroups {
			if settingsSearchMatches(cx, group.label(tr)) || settingsSearchMatches(cx, group.label(en)) {
				selection.Set(index)
				cx.Post(func() { ref.ScrollToIndex(index, false) })
				return
			}
		}
	})
	rowHeight := w.metrics().row
	list := base.List{
		Ref: ref, TestID: "settings.notifications.groups", Label: tr.SettingsNotificationGroupList(), Selection: selection,
		Count: func() int { return len(notificationGroups) }, EstimatedSize: rowHeight,
		Style: core.Style{BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden, MinWidth: core.Pt(0)},
		StyleFunc: func() core.Style {
			rows := len(notificationGroups)
			if narrow.Get() {
				rows = 5
			}
			return core.Style{Height: core.Pt(core.Points(rows)*rowHeight + 2), BorderColor: role(cx, "fieldBorder")()}
		},
		ListStyle: core.Style{Padding: core.Symmetric(0, 6)},
		ItemStyle: core.Style{Height: core.Pt(rowHeight), CornerRadius: 5},
		ItemStyleFunc: func() core.Style {
			p := cx.Palette()
			selected := p.SurfaceHover
			if focused.Get() {
				selected = p.Selection
			}
			return core.Style{AriaSelected: &core.Style{Background: selected}, Hover: &core.Style{Background: p.Colors["treeHover"]}}
		},
		RowLabel: func(index int) string { return notificationGroups[index].label(tr) },
		Row: func(cx *core.Scope, cell core.ListRow) core.Node {
			return core.View{Style: row.Merge(core.Style{Height: core.Pct(100), Padding: core.Edges{Left: 8, Right: 6}}),
				Children: []core.Node{core.Text{SpansFunc: func() []core.Span {
					return settingsMatchSpans(cx, notificationGroups[cell.Index()].label(tr))
				}, MaxLines: 1, Style: fill}},
			}
		},
	}
	return core.View{Style: core.Style{Gap: 16, AlignSelf: core.AlignStretch, AlignItems: core.AlignStart},
		StyleFunc: func() core.Style {
			if narrow.Get() {
				return core.Style{Direction: core.Column, AlignItems: core.AlignStretch}
			}
			return core.Style{Direction: core.Row}
		}, OnLayout: func(bounds core.Bounds) { narrow.Set(bounds.Size.Width < 440) }, Children: []core.Node{
			core.View{StyleFunc: func() core.Style {
				if narrow.Get() {
					return core.Style{Width: core.Pct(100)}
				}
				return core.Style{FlexGrow: 2, FlexBasis: core.Pt(0), MinWidth: core.Pt(0)}
			}, OnFocusIn: func() { focused.Set(true) }, OnFocusOut: func() { focused.Set(false) }, Children: []core.Node{list}},
			core.View{Style: core.Style{FlexGrow: 3, FlexBasis: core.Pt(0), MinWidth: core.Pt(0)}, Children: []core.Node{
				core.Dynamic(func(cx *core.Scope) core.Node {
					index, _ := selection.Cursor().(int)
					return w.notificationGroupDetails(cx, draft, notificationGroups[index])
				}),
			}},
		}}
}

func (w *workbench) notificationGroupDetails(cx *core.Scope, draft *core.Signal[notificationPreferences], group notificationGroupSpec) core.Node {
	tr := locales.For(cx)
	id := "settings.notifications." + string(group.id)
	label := func() string { return group.label(tr) }
	update := func(change func(*notificationGroupPreferences)) {
		draft.Update(func(p notificationPreferences) notificationPreferences { return p.withGroup(group.id, change) })
	}
	popup := w.welcomeSelect(cx, welcomePicker{
		id: id + ".popup", label: func() string { return tr.SettingsNotificationGroupPopup(label()) }, minWidth: 180,
		options:  []func() string{tr.SettingsNotificationBalloon, tr.SettingsNotificationSticky, tr.SettingsNotificationNoPopup},
		selected: func() int { return int(min(notificationSilent, draft.Get().group(group.id).Popup)) },
		choose:   func(index int) { update(func(p *notificationGroupPreferences) { p.Popup = notificationPopup(index) }) },
	})
	log := settingsCheckbox(cx, id+".log", tr.SettingsNotificationLog,
		func() bool { return !draft.Get().group(group.id).HideLog },
		func(visible bool) { update(func(p *notificationGroupPreferences) { p.HideLog = !visible }) })
	log.LabelFunc = func() string { return tr.SettingsNotificationGroupLog(label()) }
	popupLabel := settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsNotificationPopup))
	popupLabel.Style = core.Style{Width: core.Pt(76), FlexShrink: core.NoShrink}
	popupRow := core.View{Style: row.Merge(core.Style{Wrap: core.Wrap, Gap: 6}), Children: []core.Node{popupLabel, popup}}
	return core.View{Role: core.RoleGroup, LabelFunc: label, Style: core.Style{Gap: 8}, Children: []core.Node{
		core.Text{Role: core.RoleHeader, SpansFunc: func() []core.Span { return settingsMatchSpans(cx, label()) },
			Style: core.Style{FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "strong"))},
		settingsSearchRow(cx, tr.SettingsNotificationPopup, popupRow),
		log,
	}}
}
