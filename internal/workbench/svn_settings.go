package workbench

import (
	"context"
	"maps"
	"path/filepath"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const svnSettingsPage = "vcs.subversion"

type svnSettingsValues struct {
	Executable        gitPreference[string]
	NonInteractive    gitPreference[bool]
	TrustServerCert   gitPreference[bool]
	UseCustomConfig   gitPreference[bool]
	CustomConfigDir   gitPreference[string]
}

type svnPreferences struct {
	Global   svnSettingsValues
	Projects map[string]svnSettingsValues
}

type svnSettingsDraft struct {
	global, project svnSettingsValues
	scoped          bool
}

func (p svnPreferences) draft(root string) svnSettingsDraft {
	return svnSettingsDraft{
		global:  p.Global,
		project: p.Projects[root],
	}
}

func (d svnSettingsDraft) changed(saved svnSettingsDraft) bool {
	d.scoped = saved.scoped
	return d != saved
}

func readSVNPreference[T comparable](d svnSettingsDraft, field func(*svnSettingsValues) *gitPreference[T], fallback T) T {
	global := field(&d.global).or(fallback)
	if d.scoped {
		return field(&d.project).or(global)
	}
	return global
}

func changeSVNPreference[T comparable](d *core.Signal[svnSettingsDraft], field func(*svnSettingsValues) *gitPreference[T], fallback, value T) {
	d.Update(func(draft svnSettingsDraft) svnSettingsDraft {
		target := field(&draft.global)
		if draft.scoped {
			fallback = target.or(fallback)
			target = field(&draft.project)
		}
		*target = gitPreference[T]{}
		if value != fallback {
			*target = gitPreference[T]{Value: value, Set: true}
		}
		return draft
	})
}

func svnExecutableField(p *svnSettingsValues) *gitPreference[string]   { return &p.Executable }
func svnNonInteractiveField(p *svnSettingsValues) *gitPreference[bool] { return &p.NonInteractive }
func svnTrustCertField(p *svnSettingsValues) *gitPreference[bool]      { return &p.TrustServerCert }
func svnUseCustomConfigField(p *svnSettingsValues) *gitPreference[bool] {
	return &p.UseCustomConfig
}
func svnCustomConfigDirField(p *svnSettingsValues) *gitPreference[string] {
	return &p.CustomConfigDir
}

func (d svnSettingsDraft) useCustomConfigDir() bool {
	return readSVNPreference(d, svnUseCustomConfigField, false)
}

func (d svnSettingsDraft) customConfigDir() string {
	return readSVNPreference(d, svnCustomConfigDirField, "")
}

func (d svnSettingsDraft) executable() string {
	return readSVNPreference(d, svnExecutableField, "")
}

func (d svnSettingsDraft) nonInteractive() bool {
	return readSVNPreference(d, svnNonInteractiveField, true)
}

func (d svnSettingsDraft) trustServerCert() bool {
	return readSVNPreference(d, svnTrustCertField, false)
}

func (d svnSettingsDraft) toolSettings() workspace.SVNSettings {
	return workspace.SVNSettings{
		Executable:      d.executable(),
		NonInteractive:  d.nonInteractive(),
		TrustServerCert: d.trustServerCert(),
	}
}

func (w *workbench) svnProjectSettings(root string) svnSettingsDraft {
	d := w.svnPreferences.Get().draft(root)
	d.scoped = root != ""
	return d
}

func (w *workbench) applySVNSettings(d *settingsDialog) error {
	next, saved := d.svn.Get(), d.savedSVN
	if !next.changed(saved) {
		return nil
	}
	err := w.svnPreferences.Update(func(p svnPreferences) svnPreferences {
		if next.global != saved.global {
			p.Global = next.global
		}
		if d.projectRoot != "" && next.project != saved.project {
			projects := make(map[string]svnSettingsValues, len(p.Projects)+1)
			maps.Copy(projects, p.Projects)
			if next.project == (svnSettingsValues{}) {
				delete(projects, d.projectRoot)
			} else {
				projects[d.projectRoot] = next.project
			}
			p.Projects = projects
		}
		return p
	})
	if err == nil {
		d.savedSVN = next
	}
	return err
}

func (w *workbench) watchSVNSettings(cx *core.Scope, tree *projectTree) {
	cx.Effect(func() {
		prefs := w.svnProjectSettings(tree.root.Path).toolSettings()
		if prefs != tree.root.SVNSettings() {
			tree.root.SetSVNSettings(prefs)
			if tree.svn != nil {
				tree.svn.refresh.Update(func(n uint64) uint64 { return n + 1 })
			}
		}
	})
}

func svnSettingsSearchTerms(tr, en locales.Messages) []string {
	terms := []string{"svn", "subversion", "executable", "ssl", "certificate", "working copy", "svn:ignore"}
	for _, label := range []func(locales.Messages) string{
		locales.Messages.SettingsSubversion,
		locales.Messages.SettingsSvnExecutable,
		locales.Messages.SettingsSvnNonInteractive,
		locales.Messages.SettingsSvnTrustServerCert,
		locales.Messages.SettingsSvnUseCustomConfigDir,
		locales.Messages.SettingsSvnConfigDir,
	} {
		terms = append(terms, label(tr), label(en))
	}
	return terms
}

func (w *workbench) svnSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.svn", func() bool { return d.svn.Get().scoped }, func(project bool) {
			d.svn.Update(func(p svnSettingsDraft) svnSettingsDraft { p.scoped = project; return p })
		})
	}
	path := core.NewMemo(cx, func() string { return d.svn.Get().executable() })
	detected := core.NewSignal(cx, "")
	go func() {
		execPath, _ := workspace.DetectSVNExecutable()
		cx.Post(func() { detected.Set(execPath) })
	}()
	type testOutcome struct {
		text string
		bad  bool
	}
	result := core.NewSignal(cx, testOutcome{})
	busy := core.NewSignal(cx, false)
	runTest := func() {
		if busy.Get() {
			return
		}
		selected := strings.TrimSpace(path.Get())
		tree := w.project.Get()
		if d.projectRoot != "" && (tree == nil || tree.root.Path != d.projectRoot || !tree.trusted.Get()) {
			result.Set(testOutcome{text: tr.ProjectRestricted(), bad: true})
			return
		}
		dir := d.projectRoot
		baseCtx := cx.Context()
		busy.Set(true)
		result.Set(testOutcome{})
		go func() {
			ctx, cancel := context.WithTimeout(baseCtx, 5*time.Second)
			defer cancel()
			ver, execFound, err := workspace.SVNVersion(ctx, selected, dir)
			cx.Post(func() {
				busy.Set(false)
				if err != nil {
					result.Set(testOutcome{text: err.Error(), bad: true})
					return
				}
				result.Set(testOutcome{text: "svn " + ver + " (" + execFound + ")", bad: false})
			})
		}()
	}

	execInput := gitSettingsInput(cx, "settings.svn.executable", tr.SettingsSvnExecutable, func() string {
		if found := detected.Get(); found != "" {
			return found
		}
		return tr.SettingsSvnExecutablePlaceholder()
	}, path.Get, func(v string) {
		changeSVNPreference(d.svn, svnExecutableField, "", v)
	})
	execInput.Style.FontFamily = codeFont

	browse := ui.Button{
		TestID: "settings.svn.browse", TextFunc: tr.SettingsSvnBrowse, Variant: ui.ButtonOutline,
		OnPress: func() {
			start := filepath.Dir(strings.TrimSpace(path.Get()))
			if start == "." {
				start = ""
			}
			cx.PickFiles(core.PickFilesOptions{Title: tr.SettingsSvnChooseExecutable(), Start: start}, func(files []core.File, err error) {
				if err == nil && len(files) > 0 && files[0].Path != "" {
					changeSVNPreference(d.svn, svnExecutableField, "", files[0].Path)
				}
			})
		},
	}
	testBtn := ui.Button{
		TestID: "settings.svn.test", TextFunc: tr.SettingsSvnTest, Variant: ui.ButtonOutline,
		Disabled: busy.Get, OnPress: runTest,
	}

	nonInteractive := settingsCheckbox(cx, "settings.svn.nonInteractive", tr.SettingsSvnNonInteractive,
		func() bool { return d.svn.Get().nonInteractive() },
		func(on bool) { changeSVNPreference(d.svn, svnNonInteractiveField, true, on) })
	trustCert := settingsCheckbox(cx, "settings.svn.trustServerCert", tr.SettingsSvnTrustServerCert,
		func() bool { return d.svn.Get().trustServerCert() },
		func(on bool) { changeSVNPreference(d.svn, svnTrustCertField, false, on) })
	useCustomConfig := settingsCheckbox(cx, "settings.svn.useCustomConfigDir", tr.SettingsSvnUseCustomConfigDir,
		func() bool { return d.svn.Get().useCustomConfigDir() },
		func(on bool) { changeSVNPreference(d.svn, svnUseCustomConfigField, false, on) })
	configDirDisabled := func() bool { return !d.svn.Get().useCustomConfigDir() }
	configDirInput := gitSettingsInput(cx, "settings.svn.configDir", tr.SettingsSvnConfigDir,
		func() string { return "~/.subversion" },
		func() string { return d.svn.Get().customConfigDir() },
		func(v string) { changeSVNPreference(d.svn, svnCustomConfigDirField, "", v) })
	configDirInput.Style.FontFamily = codeFont
	configDirInput.Disabled = configDirDisabled
	configDirBrowse := ui.Button{
		TestID: "settings.svn.configDirBrowse", TextFunc: tr.SettingsSvnBrowse, Variant: ui.ButtonOutline,
		Disabled: configDirDisabled,
		OnPress: func() {
			cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.SettingsSvnConfigDir(), Start: strings.TrimSpace(d.svn.Get().customConfigDir())}, func(dirs []core.Directory, err error) {
				if err == nil && len(dirs) > 0 && dirs[0].Path != "" {
					changeSVNPreference(d.svn, svnCustomConfigDirField, "", dirs[0].Path)
				}
			})
		},
	}

	return paddedSettingsPage("settings.svn", settingsBreadcrumbWithActions(cx, scope, tr.VersionControlSettings, tr.SettingsSubversion),
		core.Edges{Top: 4, Left: 21, Right: 59, Bottom: 20},
		gitSettingsSection(cx, nil,
			gitSettingsField(cx, d, tr.SettingsSvnExecutable, nil,
				core.View{Style: row.Merge(core.Style{Gap: 6, AlignSelf: core.AlignStretch}), Children: []core.Node{
					core.View{Style: fill, Children: []core.Node{execInput}},
					browse,
					testBtn,
				}},
				core.Show{When: func() bool { return result.Get().text != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Text{
						TestID:      "settings.svn.testResult",
						ContentFunc: func() string { return result.Get().text },
						Style:       core.Style{FontSize: labelSize},
						StyleFunc: func() core.Style {
							if result.Get().bad {
								return core.Style{Color: role(cx, "danger")()}
							}
							return core.Style{Color: role(cx, "success")()}
						},
					}
				}}),
			gitSettingsToggle(cx, tr.SettingsSvnNonInteractive, nil, nonInteractive),
			gitSettingsToggle(cx, tr.SettingsSvnTrustServerCert, tr.SettingsSvnTrustServerCertHint, trustCert),
			gitSettingsToggle(cx, tr.SettingsSvnUseCustomConfigDir, nil, useCustomConfig),
			gitSettingsField(cx, d, tr.SettingsSvnConfigDir, nil,
				core.View{Style: row.Merge(core.Style{Gap: 6, AlignSelf: core.AlignStretch}), Children: []core.Node{
					core.View{Style: fill, Children: []core.Node{configDirInput}},
					configDirBrowse,
				}}),
		),
	)
}
