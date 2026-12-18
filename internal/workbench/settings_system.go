package workbench

import (
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const systemSettingsPage = "system-settings"

type systemPreferences struct {
	directory                 string
	reopenProjects, syncFiles bool
	save                      fileSavePreferences
	exit                      exitPreferences
	openIn                    projectOpenPolicy
	history                   workspace.LocalHistoryLimit
}

func (w *workbench) systemSettings() systemPreferences {
	save := w.fileSavePreferences.Get()
	save.IdleSeconds = save.idleSeconds()
	return systemPreferences{
		directory: w.defaultProjectDirectory.Get(), reopenProjects: w.reopenLastProject.Get(),
		syncFiles: w.syncOnFocus.Get(), save: save, exit: w.exitPreferences.Get(), openIn: w.projectOpenPolicy.Get(),
		history: w.historyLimit.Get(),
	}
}

func (w *workbench) applySystemSettings(d *settingsDialog) error {
	next := d.system.Get()
	if next.directory != d.savedSystem.directory {
		if err := w.defaultProjectDirectory.Set(next.directory); err != nil {
			return err
		}
		d.savedSystem.directory = next.directory
	}
	if next.reopenProjects != d.savedSystem.reopenProjects {
		if err := w.reopenLastProject.Set(next.reopenProjects); err != nil {
			return err
		}
		d.savedSystem.reopenProjects = next.reopenProjects
	}
	if next.syncFiles != d.savedSystem.syncFiles {
		if err := w.syncOnFocus.Set(next.syncFiles); err != nil {
			return err
		}
		d.savedSystem.syncFiles = next.syncFiles
	}
	if next.save != d.savedSystem.save {
		if err := w.fileSavePreferences.Set(next.save); err != nil {
			return err
		}
		d.savedSystem.save = next.save
	}
	if next.exit != d.savedSystem.exit {
		if err := w.exitPreferences.Set(next.exit); err != nil {
			return err
		}
		d.savedSystem.exit = next.exit
	}
	if next.openIn != d.savedSystem.openIn {
		if err := w.projectOpenPolicy.Set(next.openIn); err != nil {
			return err
		}
		d.savedSystem.openIn = next.openIn
	}
	if next.history != d.savedSystem.history {
		if err := w.historyLimit.Set(next.history); err != nil {
			return err
		}
		d.savedSystem.history = next.history
		if tree := w.project.Get(); tree != nil {
			w.pruneLocalHistory(tree, next.history)
		}
	}
	return nil
}

func (w *workbench) systemSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	exitToggle := func(id string, label, hint func() string, field func(*exitPreferences) *bool) core.Node {
		check := welcomeCheckbox(cx, "settings.system."+id, label, func() bool {
			prefs := d.system.Get().exit
			return *field(&prefs)
		}, func(value bool) {
			d.system.Update(func(p systemPreferences) systemPreferences { *field(&p.exit) = value; return p })
		})
		if hint == nil {
			return check
		}
		return core.View{Style: core.Style{Gap: 3, MaxWidth: core.Pct(100)}, Children: []core.Node{
			check, core.Text{ContentFunc: hint, Style: core.Style{FontSize: labelSize, Margin: core.Edges{Left: 24}},
				StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}}
	}
	directory := func() string { return d.system.Get().directory }
	changeDirectory := func(path string) {
		d.system.Update(func(p systemPreferences) systemPreferences { p.directory = path; return p })
	}
	browse := func() {
		cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.SettingsDefaultDirectory(), Start: directory()}, func(dirs []core.Directory, err error) {
			if w.settings != d {
				return
			}
			if err != nil {
				d.message.Set(tr.OpenFailed(w.reason(err)))
			} else if len(dirs) > 0 {
				changeDirectory(dirs[0].Path)
			}
		})
	}
	fields := []core.Node{
		exitToggle("confirmExit", tr.SettingsConfirmExit, nil, func(p *exitPreferences) *bool { return &p.Confirm }),
		settingsSectionTitle(cx, tr.SettingsProject),
		welcomeCheckbox(cx, "settings.system.reopen", tr.SettingsReopenProjects,
			func() bool { return d.system.Get().reopenProjects }, func(value bool) {
				d.system.Update(func(p systemPreferences) systemPreferences { p.reopenProjects = value; return p })
			}),
		settingsOpenProjectField(cx, d.system),
		labeledField(92, tr.SettingsDefaultDirectory,
			core.View{Style: core.Style{Gap: 4, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{
				core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
					core.Input{TestID: "settings.system.directory", LabelFunc: tr.SettingsDefaultDirectory,
						PlaceholderFunc: tr.SettingsSystemDefault, Value: directory, OnChange: changeDirectory, NoAutoCorrect: true,
						Style: core.Style{Width: core.Pt(320), Height: core.Pt(28), FlexShrink: core.Shrink(1), MinWidth: core.Pt(0),
							Padding: core.Symmetric(0, 8), CornerRadius: 4, BorderWidth: 1},
						StyleFunc: func() core.Style { return settingsFieldStyle(cx) }},
					iconButton(cx, "settings.system.browse", tr.BrowseDirectory, icons.OpenFolder, 24, browse),
				}},
				core.Text{ContentFunc: tr.SettingsDefaultDirectoryHint, Style: core.Style{FontSize: labelSize},
					StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}}),
		settingsSectionTitle(cx, tr.SettingsFiles),
		settingsFileSaveFields(cx, d.system),
		core.View{Style: core.Style{Gap: 8, MaxWidth: core.Pct(100)}, Children: []core.Node{
			core.Text{ContentFunc: tr.SettingsSynchronization},
			core.View{Style: core.Style{Padding: core.Edges{Left: 24}}, Children: []core.Node{
				welcomeCheckbox(cx, "settings.system.syncFiles", tr.SettingsSyncExternalChanges,
					func() bool { return d.system.Get().syncFiles }, func(value bool) {
						d.system.Update(func(p systemPreferences) systemPreferences { p.syncFiles = value; return p })
					}),
			}},
		}},
	}
	fields = append(fields, w.settingsToolCacheFields(cx, d)...)
	fields = append(fields,
		settingsSectionTitle(cx, tr.SettingsLocalHistory),
		labeledField(194, tr.SettingsHistoryDays, settingsInteger(cx, "settings.system.historyDays", tr.SettingsHistoryDays, 1, 365,
			func() int { return d.system.Get().history.Days }, func(days int) {
				d.system.Update(func(p systemPreferences) systemPreferences { p.history.Days = days; return p })
			}, nil), core.Text{ContentFunc: tr.SettingsWorkingDays, StyleFunc: ui.Colored(role(cx, "textMuted"))}),
		core.Text{ContentFunc: tr.SettingsHistoryDaysHint, Style: core.Style{FontSize: labelSize, Margin: core.Edges{Left: 206}},
			StyleFunc: ui.Colored(role(cx, "textMuted"))},
		labeledField(194, tr.SettingsHistorySize, settingsInteger(cx, "settings.system.historySize", tr.SettingsHistorySize, 16, 16384,
			func() int { return d.system.Get().history.Megabytes }, func(size int) {
				d.system.Update(func(p systemPreferences) systemPreferences { p.history.Megabytes = size; return p })
			}, nil), core.Text{Content: "MB", StyleFunc: ui.Colored(role(cx, "textMuted"))}),
		settingsSectionTitle(cx, tr.SettingsExit),
		exitToggle("closeWithoutWelcome", tr.SettingsCloseWithoutWelcome, tr.SettingsCloseWithoutWelcomeHint,
			func(p *exitPreferences) *bool { return &p.CloseWithoutWelcome }),
		exitToggle("closeTabs", tr.SettingsCloseTabs, tr.SettingsCloseTabsHint,
			func(p *exitPreferences) *bool { return &p.CloseTabs }),
	)
	return settingsPage(cx, "settings.system", []func() string{tr.AppearanceAndBehavior, tr.SystemSettings}, fields...)
}

func settingsOpenProjectField(cx *core.Scope, draft *core.Signal[systemPreferences]) core.Node {
	tr := locales.For(cx)
	options := []struct {
		policy projectOpenPolicy
		label  func() string
	}{{openProjectNew, tr.SettingsOpenNewWindow}, {openProjectTab, tr.SettingsOpenNewTab}, {openProjectCurrent, tr.SettingsOpenCurrentWindow}, {openProjectAsk, tr.SettingsOpenAsk}}
	radios := make([]core.Node, 0, len(options))
	for _, option := range options {
		checked := func() bool { return draft.Get().openIn == option.policy }
		radios = append(radios, base.Radio{TestID: "settings.system.openIn." + string(option.policy), LabelFunc: option.label,
			Style: row.Merge(core.Style{Gap: 6, FlexShrink: core.NoShrink}), StyleFunc: func() core.Style {
				return core.Style{FocusVisible: hoverStyle(cx).FocusVisible}
			}, Checked: checked, OnChange: func(bool) {
				draft.Update(func(p systemPreferences) systemPreferences { p.openIn = option.policy; return p })
			}, Children: []core.Node{
				core.View{Style: center.Merge(core.Style{Width: core.Pt(16), Height: core.Pt(16), CornerRadius: 8, BorderWidth: 1}),
					StyleFunc: func() core.Style {
						p := cx.Palette()
						if checked() {
							return core.Style{Background: p.Accent, BorderColor: p.Accent}
						}
						return core.Style{BorderColor: p.Colors["checkboxBorder"]}
					},
					Children: []core.Node{core.Show{When: checked, Then: func(cx *core.Scope) core.Node {
						return core.View{Style: core.Style{Width: core.Pt(6), Height: core.Pt(6), CornerRadius: 3},
							StyleFunc: ui.Filled(role(cx, "accentText"))}
					}}},
				},
				core.Text{ContentFunc: option.label},
			}})
	}
	return labeledField(92, tr.SettingsOpenProjectIn,
		base.RadioGroup{TestID: "settings.system.openIn", Label: tr.SettingsOpenProjectIn(),
			Style:    row.Merge(core.Style{Gap: 16, RowGap: 6, Wrap: core.Wrap, MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)}),
			Children: radios})
}

func settingsFileSaveFields(cx *core.Scope, draft *core.Signal[systemPreferences]) core.Node {
	tr := locales.For(cx)
	return core.Group{
		core.View{Style: row.Merge(core.Style{Gap: 8, RowGap: 4, Wrap: core.Wrap, MaxWidth: core.Pct(100)}), Children: []core.Node{
			welcomeCheckbox(cx, "settings.system.saveIdle", tr.SettingsSaveWhenIdle,
				func() bool { return draft.Get().save.OnIdle }, func(value bool) {
					draft.Update(func(p systemPreferences) systemPreferences { p.save.OnIdle = value; return p })
				}),
			core.View{Style: row.Merge(core.Style{Gap: 8, FlexShrink: core.NoShrink}), Children: []core.Node{
				settingsInteger(cx, "settings.system.idleSeconds", tr.SettingsIdleSeconds, minIdleSeconds, maxIdleSeconds,
					func() int { return draft.Get().save.IdleSeconds }, func(value int) {
						draft.Update(func(p systemPreferences) systemPreferences { p.save.IdleSeconds = value; return p })
					}, nil),
				core.Text{ContentFunc: tr.SettingsSeconds, StyleFunc: func() core.Style {
					if !draft.Get().save.OnIdle {
						return core.Style{Color: role(cx, "textMuted")()}
					}
					return core.Style{}
				}},
			}},
		}},
		welcomeCheckbox(cx, "settings.system.saveOnSwitch", tr.SettingsSaveOnSwitch,
			func() bool { return draft.Get().save.OnSwitch }, func(value bool) {
				draft.Update(func(p systemPreferences) systemPreferences { p.save.OnSwitch = value; return p })
			}),
	}
}
