package workbench

import (
	"context"
	"maps"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const kotlinSettingsPage = "languages.kotlin"

type kotlinSettingsState struct {
	Global   workspace.KotlinSettings            `json:"global"`
	Projects map[string]workspace.KotlinSettings `json:"projects,omitempty"`
}

type kotlinSettingsDraft struct {
	Global, Project               workspace.KotlinSettings
	ProjectScope, ProjectOverride bool
}

func defaultKotlinSettingsState() kotlinSettingsState {
	return kotlinSettingsState{
		Global:   workspace.DefaultKotlinSettings(),
		Projects: make(map[string]workspace.KotlinSettings),
	}
}

func cloneKotlinSettingsState(settings kotlinSettingsState) kotlinSettingsState {
	settings.Global = workspace.NormalizeKotlinSettings(settings.Global)
	settings.Projects = maps.Clone(settings.Projects)
	if settings.Projects == nil {
		settings.Projects = make(map[string]workspace.KotlinSettings)
	}
	for root, prefs := range settings.Projects {
		settings.Projects[root] = workspace.NormalizeKotlinSettings(prefs)
	}
	return settings
}

func (w *workbench) kotlinSettingsDraft(root string) kotlinSettingsDraft {
	settings := cloneKotlinSettingsState(w.kotlinPreferences.Get())
	project, overridden := settings.Projects[root]
	if !overridden {
		project = settings.Global
	}
	return kotlinSettingsDraft{
		Global:          settings.Global,
		Project:         project,
		ProjectScope:    root != "",
		ProjectOverride: overridden,
	}
}

func (draft kotlinSettingsDraft) dirty(saved kotlinSettingsDraft) bool {
	return draft.Global != saved.Global || draft.ProjectOverride != saved.ProjectOverride ||
		draft.ProjectOverride && draft.Project != saved.Project
}

func kotlinSettingsDraftEqual(a, b kotlinSettingsDraft) bool {
	return a.Global == b.Global && a.Project == b.Project &&
		a.ProjectScope == b.ProjectScope && a.ProjectOverride == b.ProjectOverride
}

func (w *workbench) effectiveKotlinSettings(root string) workspace.KotlinSettings {
	settings := cloneKotlinSettingsState(w.kotlinPreferences.Get())
	if prefs, ok := settings.Projects[root]; root != "" && ok {
		return prefs
	}
	return settings.Global
}

func (w *workbench) applyKotlinSettings(d *settingsDialog) error {
	next, saved := d.kotlin.Get(), d.savedKotlin
	if !next.dirty(saved) {
		return nil
	}
	settings := cloneKotlinSettingsState(w.kotlinPreferences.Get())
	if next.Global != saved.Global {
		settings.Global = workspace.NormalizeKotlinSettings(next.Global)
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		next.ProjectOverride && next.Project != saved.Project) {
		prefs := workspace.NormalizeKotlinSettings(next.Project)
		if !next.ProjectOverride || prefs == settings.Global {
			delete(settings.Projects, d.projectRoot)
		} else {
			settings.Projects[d.projectRoot] = prefs
		}
	}
	if err := w.kotlinPreferences.Set(settings); err != nil {
		return err
	}
	scope := next.ProjectScope
	reloaded := w.kotlinSettingsDraft(d.projectRoot)
	reloaded.ProjectScope = scope
	d.savedKotlin = reloaded
	d.kotlin.Set(reloaded)
	w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
	return nil
}

func kotlinSettingsSearchTerms(tr, en locales.Messages) []string {
	return []string{
		tr.SettingsKotlin(), en.SettingsKotlin(),
		tr.SettingsKotlinToolchainPath(), en.SettingsKotlinToolchainPath(),
		tr.SettingsKotlinServerPath(), en.SettingsKotlinServerPath(),
		tr.SettingsKotlinFormatterEngine(), en.SettingsKotlinFormatterEngine(),
		tr.SettingsKotlinFormatterPath(), en.SettingsKotlinFormatterPath(),
		tr.SettingsKotlinKtfmtStyle(), en.SettingsKotlinKtfmtStyle(),
		tr.SettingsKotlinJVMTarget(), en.SettingsKotlinJVMTarget(),
		"kotlin", "kotlinc", "kotlin-language-server", "ktfmt", "ktlint", "jvm", "gradle",
	}
}

func (w *workbench) kotlinSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read := func() workspace.KotlinSettings {
		draft := d.kotlin.Get()
		if draft.ProjectScope {
			return draft.Project
		}
		return draft.Global
	}
	change := func(update func(*workspace.KotlinSettings)) {
		d.kotlin.Update(func(draft kotlinSettingsDraft) kotlinSettingsDraft {
			if draft.ProjectScope {
				if !draft.ProjectOverride {
					draft.Project = draft.Global
					draft.ProjectOverride = true
				}
				update(&draft.Project)
				if draft.Project == draft.Global {
					draft.ProjectOverride = false
					draft.Project = draft.Global
				}
				return draft
			}
			update(&draft.Global)
			if !draft.ProjectOverride {
				draft.Project = draft.Global
			}
			return draft
		})
	}

	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.kotlin", func() bool { return d.kotlin.Get().ProjectScope }, func(project bool) {
			d.kotlin.Update(func(draft kotlinSettingsDraft) kotlinSettingsDraft {
				draft.ProjectScope = project
				return draft
			})
		})
	}

	type probeState struct {
		text string
		bad  bool
	}
	status := core.NewSignal(cx, probeState{})
	probing := core.NewSignal(cx, false)
	var cancelProbe context.CancelFunc
	var probeSeq uint64
	stopProbe := func() {
		probeSeq++
		if cancelProbe != nil {
			cancelProbe()
			cancelProbe = nil
		}
	}
	cx.Cleanup(stopProbe)

	detect := func() {
		tree := w.project.Get()
		if d.projectRoot != "" && (tree == nil || tree.root.Path != d.projectRoot || !tree.trusted.Get()) {
			status.Set(probeState{text: tr.ProjectRestricted(), bad: true})
			return
		}
		ctx, finish := context.WithTimeout(cx.Context(), 5*time.Second)
		stopProbe()
		seq := probeSeq
		cancelProbe = finish
		probing.Set(true)
		status.Set(probeState{})
		snapshot := read()
		var folder *workspace.Folder
		if tree != nil && tree.root.Path == d.projectRoot {
			folder = tree.root
		}
		go func() {
			defer finish()
			var info workspace.KotlinToolchainInfo
			var err error
			if folder != nil {
				info, err = folder.DetectKotlinToolchain(ctx, snapshot)
			} else {
				info, err = workspace.DetectKotlinToolchainGlobal(ctx, "", snapshot)
			}
			if ctx.Err() != nil {
				return
			}
			cx.Post(func() {
				if seq != probeSeq || w.settings != d {
					return
				}
				probing.Set(false)
				if err != nil {
					status.Set(probeState{text: err.Error(), bad: true})
					return
				}
				var parts []string
				if info.KotlincVersion != "" {
					parts = append(parts, info.KotlincVersion)
				} else if info.KotlincPath != "" {
					parts = append(parts, "kotlinc: "+info.KotlincPath)
				}
				if info.ServerVersion != "" {
					parts = append(parts, info.ServerVersion)
				} else if info.ServerPath != "" {
					parts = append(parts, "kotlin-language-server: "+info.ServerPath)
				}
				if info.FormatterVersion != "" {
					parts = append(parts, info.FormatterVersion)
				} else if info.FormatterPath != "" {
					parts = append(parts, info.FormatterKind+": "+info.FormatterPath)
				}
				status.Set(probeState{text: strings.Join(parts, " • ")})
			})
		}()
	}

	fieldRow := func(label func() string, control core.Node) core.Node {
		return core.View{
			Style: core.Style{
				Direction: core.Row, Gap: 12, Width: core.Pct(100), AlignItems: core.AlignCenter,
				Padding: core.Symmetric(2, 6), Margin: core.Edges{Left: -6, Right: -6}, CornerRadius: 5,
			},
			Children: []core.Node{
				core.View{
					Style:    core.Style{Width: core.Pt(170), FlexShrink: core.NoShrink},
					Children: []core.Node{settingsLabel(cx, settingsLabelWithColon(cx, label))},
				},
				core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0)}, Children: []core.Node{control}},
			},
		}
	}

	pathRow := func(id string, label, placeholder, browseTitle func() string, get func() string, set func(string)) core.Node {
		input := core.Input{
			TestID: "settings.kotlin." + id, LabelFunc: label, PlaceholderFunc: placeholder,
			Value: get, NoAutoCorrect: true, OnChange: set,
			Style:     core.Style{Height: core.Pt(28), FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(220), MinWidth: core.Pt(140), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		}
		browse := iconButton(cx, "settings.kotlin."+id+".browse", browseTitle, icons.Folder, 28, func() {
			cx.PickFiles(core.PickFilesOptions{Title: browseTitle(), Start: get()}, func(files []core.File, err error) {
				if err == nil && len(files) == 1 {
					set(files[0].Path)
				}
			})
		})
		return fieldRow(label, core.View{
			Style:    core.Style{Direction: core.Row, Gap: 6, FlexGrow: 1, MinWidth: core.Pt(0), AlignItems: core.AlignCenter},
			Children: []core.Node{input, browse},
		})
	}

	jvmPicker := runConfigSelect(cx, "settings.kotlin.jvmTarget", tr.SettingsKotlinJVMTarget,
		func() string { return read().JVMTarget },
		func(val string) { change(func(p *workspace.KotlinSettings) { p.JVMTarget = val }) },
		runConfigOption[string]{value: "", label: tr.SettingsKotlinJVMTargetAuto},
		runConfigOption[string]{value: "11", label: func() string { return "JVM 11" }},
		runConfigOption[string]{value: "17", label: func() string { return "JVM 17" }},
		runConfigOption[string]{value: "21", label: func() string { return "JVM 21" }},
	)

	enginePicker := runConfigSelect(cx, "settings.kotlin.formatterEngine", tr.SettingsKotlinFormatterEngine,
		func() string { return read().FormatterEngine },
		func(val string) { change(func(p *workspace.KotlinSettings) { p.FormatterEngine = val }) },
		runConfigOption[string]{value: "auto", label: tr.SettingsKotlinFormatterAuto},
		runConfigOption[string]{value: "ktfmt", label: tr.SettingsKotlinFormatterKtfmt},
		runConfigOption[string]{value: "ktlint", label: tr.SettingsKotlinFormatterKtlint},
		runConfigOption[string]{value: "lsp", label: tr.SettingsKotlinFormatterLSP},
	)

	ktfmtStylePicker := runConfigSelect(cx, "settings.kotlin.ktfmtStyle", tr.SettingsKotlinKtfmtStyle,
		func() string { return read().KtfmtStyle },
		func(val string) { change(func(p *workspace.KotlinSettings) { p.KtfmtStyle = val }) },
		runConfigOption[string]{value: "kotlinlang", label: tr.SettingsKotlinKtfmtStyleKotlinlang},
		runConfigOption[string]{value: "google", label: tr.SettingsKotlinKtfmtStyleGoogle},
		runConfigOption[string]{value: "dropbox", label: tr.SettingsKotlinKtfmtStyleDropbox},
	)

	inlayHints := settingsCheckbox(cx, "settings.kotlin.inlayHints", tr.SettingsKotlinInlayHints,
		func() bool { return read().InlayHints },
		func(on bool) { change(func(p *workspace.KotlinSettings) { p.InlayHints = on }) })

	detectBtn := ui.Button{
		TestID: "settings.kotlin.detect", TextFunc: tr.SettingsKotlinDetect, Variant: ui.ButtonOutline,
		Style:    core.Style{Height: core.Pt(28), MinWidth: core.Pt(96), CornerRadius: 4},
		Disabled: func() bool { return probing.Get() || d.busy.Get() }, OnPress: detect,
	}

	statusNode := core.Show{When: func() bool { return status.Get().text != "" }, Then: func(cx *core.Scope) core.Node {
		return core.Text{
			TestID:      "settings.kotlin.status",
			Role:        core.RoleStatus,
			ContentFunc: func() string { return status.Get().text },
			Style:       core.Style{FontSize: labelSize, MaxWidth: core.Pt(560)},
			StyleFunc: func() core.Style {
				if status.Get().bad {
					return core.Style{Color: role(cx, "danger")()}
				}
				return core.Style{Color: role(cx, "success")()}
			},
		}
	}}

	return settingsPageWithHeader(
		kotlinSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsKotlin),
		settingsSectionTitle(cx, tr.SettingsKotlinSection),
		pathRow("toolchainPath", tr.SettingsKotlinToolchainPath, tr.SettingsKotlinToolchainPathPlaceholder, tr.SettingsKotlinChooseToolchain,
			func() string { return read().ToolchainPath }, func(v string) { change(func(p *workspace.KotlinSettings) { p.ToolchainPath = v }) }),
		pathRow("serverPath", tr.SettingsKotlinServerPath, tr.SettingsKotlinServerPathPlaceholder, tr.SettingsKotlinChooseServer,
			func() string { return read().LanguageServerPath }, func(v string) { change(func(p *workspace.KotlinSettings) { p.LanguageServerPath = v }) }),
		fieldRow(tr.SettingsKotlinJVMTarget, jvmPicker),
		inlayHints,
		settingsSectionTitle(cx, tr.SettingsKotlinFormatterSection),
		fieldRow(tr.SettingsKotlinFormatterEngine, enginePicker),
		pathRow("formatterPath", tr.SettingsKotlinFormatterPath, tr.SettingsKotlinFormatterPathPlaceholder, tr.SettingsKotlinChooseFormatter,
			func() string { return read().FormatterPath }, func(v string) { change(func(p *workspace.KotlinSettings) { p.FormatterPath = v }) }),
		fieldRow(tr.SettingsKotlinKtfmtStyle, ktfmtStylePicker),
		detectBtn,
		statusNode,
	)
}
