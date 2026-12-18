package workbench

import (
	"maps"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const javaSettingsPage = "languages.java"

type javaSDKPreferences struct {
	JDKHome           string
	LanguageLevel     string
	CustomJDKs        []string
	LanguageServer    string // "", "java-analyzer", "jdtls"
	ShareJDTLS        bool
	LanguageServerJDK string
	JVMOptions        string
	AttachedSources   []string
}

type javaSettings struct {
	Global   javaSDKPreferences
	Projects map[string]javaSDKPreferences
}

type javaSettingsDraft struct {
	Global, Project               javaSDKPreferences
	ProjectScope, ProjectOverride bool
}

func defaultJavaSDKPreferences() javaSDKPreferences {
	return javaSDKPreferences{}
}

func normalizeJavaSDKPreferences(p javaSDKPreferences) javaSDKPreferences {
	p.JDKHome = strings.TrimSpace(p.JDKHome)
	p.LanguageLevel = strings.TrimSpace(p.LanguageLevel)
	p.LanguageServerJDK = strings.TrimSpace(p.LanguageServerJDK)
	p.JVMOptions = strings.TrimSpace(p.JVMOptions)
	switch strings.TrimSpace(p.LanguageServer) {
	case "java-analyzer", "jdtls":
		p.LanguageServer = strings.TrimSpace(p.LanguageServer)
	default:
		p.LanguageServer = ""
	}
	cleanList := func(src []string) []string {
		seen := make(map[string]bool, len(src))
		cleaned := make([]string, 0, len(src))
		for _, entry := range src {
			entry = strings.TrimSpace(entry)
			if entry == "" || seen[entry] {
				continue
			}
			seen[entry] = true
			cleaned = append(cleaned, entry)
		}
		if len(cleaned) == 0 {
			return nil
		}
		return cleaned
	}
	p.CustomJDKs = cleanList(p.CustomJDKs)
	p.AttachedSources = cleanList(p.AttachedSources)
	return p
}

func equalJavaSDKPreferences(a, b javaSDKPreferences) bool {
	return a.JDKHome == b.JDKHome &&
		a.LanguageLevel == b.LanguageLevel &&
		a.LanguageServer == b.LanguageServer &&
		a.ShareJDTLS == b.ShareJDTLS &&
		a.LanguageServerJDK == b.LanguageServerJDK &&
		a.JVMOptions == b.JVMOptions &&
		slices.Equal(a.CustomJDKs, b.CustomJDKs) &&
		slices.Equal(a.AttachedSources, b.AttachedSources)
}

func cloneJavaSDKPreferences(p javaSDKPreferences) javaSDKPreferences {
	p = normalizeJavaSDKPreferences(p)
	p.CustomJDKs = slices.Clone(p.CustomJDKs)
	p.AttachedSources = slices.Clone(p.AttachedSources)
	return p
}

func cloneJavaSettings(settings javaSettings) javaSettings {
	settings.Global = cloneJavaSDKPreferences(settings.Global)
	next := make(map[string]javaSDKPreferences, len(settings.Projects))
	for root, prefs := range settings.Projects {
		next[root] = cloneJavaSDKPreferences(prefs)
	}
	settings.Projects = next
	return settings
}

func (w *workbench) javaSettingsDraft(root string) javaSettingsDraft {
	settings := cloneJavaSettings(w.javaPreferences.Get())
	project, overridden := settings.Projects[root]
	if !overridden {
		project = cloneJavaSDKPreferences(settings.Global)
	}
	return javaSettingsDraft{
		Global:          settings.Global,
		Project:         project,
		ProjectScope:    root != "",
		ProjectOverride: overridden,
	}
}

func (draft javaSettingsDraft) dirty(saved javaSettingsDraft) bool {
	return !equalJavaSDKPreferences(draft.Global, saved.Global) ||
		draft.ProjectOverride != saved.ProjectOverride ||
		(draft.ProjectOverride && !equalJavaSDKPreferences(draft.Project, saved.Project))
}

func javaSettingsDraftEqual(a, b javaSettingsDraft) bool {
	return equalJavaSDKPreferences(a.Global, b.Global) &&
		equalJavaSDKPreferences(a.Project, b.Project) &&
		a.ProjectScope == b.ProjectScope &&
		a.ProjectOverride == b.ProjectOverride
}

func cloneJavaSettingsDraft(d javaSettingsDraft) javaSettingsDraft {
	d.Global = cloneJavaSDKPreferences(d.Global)
	d.Project = cloneJavaSDKPreferences(d.Project)
	return d
}

func (w *workbench) effectiveJavaPreferences(root string) javaSDKPreferences {
	settings := cloneJavaSettings(w.javaPreferences.Get())
	if prefs, ok := settings.Projects[root]; root != "" && ok {
		return prefs
	}
	return settings.Global
}

func (w *workbench) effectiveJavaHome(root string) string {
	return strings.TrimSpace(w.effectiveJavaPreferences(root).JDKHome)
}

func (w *workbench) applyJavaSettings(d *settingsDialog) error {
	next, saved := d.java.Get(), d.savedJava
	if !next.dirty(saved) {
		return nil
	}
	settings := cloneJavaSettings(w.javaPreferences.Get())
	if !equalJavaSDKPreferences(next.Global, saved.Global) {
		settings.Global = cloneJavaSDKPreferences(next.Global)
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		(next.ProjectOverride && !equalJavaSDKPreferences(next.Project, saved.Project))) {
		prefs := cloneJavaSDKPreferences(next.Project)
		if !next.ProjectOverride || equalJavaSDKPreferences(prefs, settings.Global) {
			delete(settings.Projects, d.projectRoot)
		} else {
			settings.Projects[d.projectRoot] = prefs
		}
	}
	if err := w.javaPreferences.Set(settings); err != nil {
		return err
	}
	d.savedJava = w.javaSettingsDraft(d.projectRoot)
	d.java.Set(cloneJavaSettingsDraft(d.savedJava))
	w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
	return nil
}

func (w *workbench) discoverJavaSDKList(extras []string) []workspace.JavaSDK {
	opts := workspace.JavaSDKDiscoveryOptions{ExtraHomes: extras}
	if w.discoverJavaSDKs != nil {
		return w.discoverJavaSDKs(opts)
	}
	return workspace.DiscoverJavaSDKs(opts)
}

func (w *workbench) javaSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	read := func() javaSDKPreferences {
		draft := d.java.Get()
		if draft.ProjectScope {
			return draft.Project
		}
		return draft.Global
	}
	change := func(update func(*javaSDKPreferences)) {
		d.java.Update(func(draft javaSettingsDraft) javaSettingsDraft {
			draft = cloneJavaSettingsDraft(draft)
			if draft.ProjectScope {
				if !draft.ProjectOverride {
					draft.Project = cloneJavaSDKPreferences(draft.Global)
					draft.ProjectOverride = true
				}
				update(&draft.Project)
				draft.Project = normalizeJavaSDKPreferences(draft.Project)
				if equalJavaSDKPreferences(draft.Project, draft.Global) {
					draft.ProjectOverride = false
					draft.Project = cloneJavaSDKPreferences(draft.Global)
				}
				return draft
			}
			update(&draft.Global)
			draft.Global = normalizeJavaSDKPreferences(draft.Global)
			if !draft.ProjectOverride {
				draft.Project = cloneJavaSDKPreferences(draft.Global)
			}
			return draft
		})
	}

	discovered := core.NewSignalFunc(cx, []workspace.JavaSDK(nil), nil)
	validationText := core.NewSignal(cx, "")
	validationError := core.NewSignal(cx, false)
	var detectGen, validateGen uint64

	runDetect := func(extras []string) {
		detectGen++
		gen := detectGen
		extraCopy := slices.Clone(extras)
		go func() {
			sdks := w.discoverJavaSDKList(extraCopy)
			cx.Post(func() {
				if w.settings != d || detectGen != gen {
					return
				}
				discovered.Set(sdks)
			})
		}()
	}

	validateHome := func(home string, sdks []workspace.JavaSDK) {
		validateGen++
		gen := validateGen
		home = strings.TrimSpace(home)
		if home == "" {
			if len(sdks) > 0 {
				validationError.Set(false)
				validationText.Set(tr.SettingsJavaSDKValid(sdks[0].Name, sdks[0].Version))
			} else {
				validationError.Set(false)
				validationText.Set(tr.SettingsJavaSDKNotFound())
			}
			return
		}
		go func() {
			sdk, err := workspace.ValidateJavaSDK(home)
			cx.Post(func() {
				if w.settings != d || validateGen != gen {
					return
				}
				if err != nil {
					validationError.Set(true)
					validationText.Set(tr.SettingsJavaSDKInvalid(err.Error()))
					return
				}
				validationError.Set(false)
				version := sdk.Version
				if version == "" {
					version = "detected"
				}
				validationText.Set(tr.SettingsJavaSDKValid(sdk.Name, version))
			})
		}()
	}

	cx.Effect(func() {
		prefs := read()
		extras := slices.Clone(prefs.CustomJDKs)
		if prefs.JDKHome != "" {
			extras = append(extras, prefs.JDKHome)
		}
		runDetect(extras)
	})
	cx.Effect(func() {
		validateHome(read().JDKHome, discovered.Get())
	})

	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.java", func() bool { return d.java.Get().ProjectScope }, func(project bool) {
			d.java.Update(func(draft javaSettingsDraft) javaSettingsDraft {
				draft.ProjectScope = project
				return draft
			})
		})
	}

	settingsRow := func(label func() string, control, hint core.Node) core.Node {
		right := core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0), Gap: 4},
			Children: []core.Node{control, hint}}
		return core.View{Style: core.Style{Direction: core.Row, Gap: 12, Width: core.Pct(100), AlignItems: core.AlignStart,
			Padding: core.Symmetric(2, 6), Margin: core.Edges{Left: -6, Right: -6}, CornerRadius: 5},
			Children: []core.Node{
				core.View{Style: core.Style{Width: core.Pt(150), FlexShrink: core.NoShrink, Padding: core.Edges{Top: 6}},
					Children: []core.Node{settingsLabel(cx, settingsLabelWithColon(cx, label))}},
				right,
			}}
	}

	sdkSelector := core.Dynamic(func(cx *core.Scope) core.Node {
		sdks := discovered.Get()
		options := make([]runConfigOption[string], 0, len(sdks)+2)
		options = append(options, runConfigOption[string]{value: "", label: tr.SettingsJavaSDKAuto})
		seen := map[string]bool{"": true}
		for _, sdk := range sdks {
			if seen[sdk.Home] {
				continue
			}
			seen[sdk.Home] = true
			display := sdk.Name
			if sdk.Source != "" {
				display += " [" + sdk.Source + "]"
			}
			home := sdk.Home
			options = append(options, runConfigOption[string]{
				value: home,
				label: func() string { return display + " — " + home },
			})
		}
		if cur := read().JDKHome; cur != "" && !seen[cur] {
			options = append(options, runConfigOption[string]{
				value: cur,
				label: func() string { return cur },
			})
		}
		return runConfigSelect(cx, "settings.java.sdk", tr.SettingsJavaSDK,
			func() string { return read().JDKHome },
			func(value string) { change(func(p *javaSDKPreferences) { p.JDKHome = value }) },
			options...)
	})

	homeInput := core.Input{
		TestID: "settings.java.home", LabelFunc: tr.SettingsJavaJDKHome, PlaceholderFunc: tr.SettingsJavaJDKHomeHint,
		Value: func() string { return read().JDKHome }, NoAutoCorrect: true,
		OnChange: func(text string) { change(func(p *javaSDKPreferences) { p.JDKHome = text }) },
		Style:     core.Style{Height: core.Pt(28), FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(240), MinWidth: core.Pt(140), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
	}
	browse := iconButton(cx, "settings.java.home.browse", tr.SettingsJavaChooseJDK, icons.Folder, 28, func() {
		cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.SettingsJavaChooseJDK(), Start: read().JDKHome}, func(dirs []core.Directory, err error) {
			if err == nil && len(dirs) == 1 {
				selected := dirs[0].Path
				change(func(p *javaSDKPreferences) {
					p.JDKHome = selected
					p.CustomJDKs = append(p.CustomJDKs, selected)
				})
			}
		})
	})
	addJDK := base.Button{
		TestID: "settings.java.add", LabelFunc: tr.SettingsJavaAddSDK,
		OnPress: func(core.PressEvent) {
			home := strings.TrimSpace(read().JDKHome)
			if home == "" {
				return
			}
			change(func(p *javaSDKPreferences) {
				p.CustomJDKs = append(p.CustomJDKs, home)
			})
		},
		Style:     center.Merge(core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 4, BorderWidth: 1, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style { return settingsFieldStyle(cx).Merge(hoverStyle(cx)) },
		Children:  []core.Node{core.Text{ContentFunc: tr.SettingsJavaAddSDK, Style: core.Style{FontSize: labelSize}}},
	}
	detectBtn := iconButton(cx, "settings.java.detect", tr.SettingsJavaDetectSDKs, icons.Refresh, 28, func() {
		prefs := read()
		extras := slices.Clone(prefs.CustomJDKs)
		if prefs.JDKHome != "" {
			extras = append(extras, prefs.JDKHome)
		}
		runDetect(extras)
	})

	homeRow := core.View{
		Style: core.Style{Direction: core.Row, Gap: 6, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
		Children: []core.Node{homeInput, browse, addJDK, detectBtn},
	}

	statusNode := core.Text{
		TestID:      "settings.java.status",
		ContentFunc: validationText.Get,
		Style:       core.Style{FontSize: labelSize, MaxWidth: core.Pt(560)},
		StyleFunc: func() core.Style {
			if validationError.Get() {
				return ui.Colored(role(cx, "danger"))()
			}
			return ui.Colored(role(cx, "textMuted"))()
		},
	}

	hintNode := core.Text{
		TestID:      "settings.java.hint",
		ContentFunc: tr.SettingsJavaSDKHint,
		Style:       core.Style{FontSize: labelSize, MaxWidth: core.Pt(560)},
		StyleFunc:   ui.Colored(role(cx, "textMuted")),
	}

	lspSelector := runConfigSelect(cx, "settings.java.languageServer", tr.SettingsJavaLanguageServer,
		func() string { return read().LanguageServer },
		func(value string) { change(func(p *javaSDKPreferences) { p.LanguageServer = value }) },
		runConfigOption[string]{value: "", label: tr.SettingsJavaLSPAuto},
		runConfigOption[string]{value: "java-analyzer", label: tr.SettingsJavaLSPJavaAnalyzer},
		runConfigOption[string]{value: "jdtls", label: tr.SettingsJavaLSPJDTLS},
	)
	lspHint := core.Text{
		TestID:      "settings.java.languageServer.hint",
		ContentFunc: tr.SettingsJavaLSPHint,
		Style:       core.Style{FontSize: labelSize, MaxWidth: core.Pt(560)},
		StyleFunc:   ui.Colored(role(cx, "textMuted")),
	}

	sourcesInput := core.Input{
		TestID:          "settings.java.librarySources",
		LabelFunc:       tr.SettingsJavaLibrarySources,
		PlaceholderFunc: tr.SettingsJavaLibrarySourcesPlaceholder,
		Value:           func() string { return strings.Join(read().AttachedSources, ", ") },
		NoAutoCorrect:   true,
		OnChange: func(text string) {
			var entries []string
			for _, part := range strings.Split(text, ",") {
				if p := strings.TrimSpace(part); p != "" {
					entries = append(entries, p)
				}
			}
			change(func(p *javaSDKPreferences) { p.AttachedSources = entries })
		},
		Style:     core.Style{Height: core.Pt(28), FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(240), MinWidth: core.Pt(140), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
	}
	attachSourcesBtn := base.Button{
		TestID: "settings.java.attachSources", LabelFunc: tr.SettingsJavaAttachSources,
		OnPress: func(core.PressEvent) {
			cx.PickFiles(core.PickFilesOptions{Title: tr.SettingsJavaAttachSourcesTitle()}, func(files []core.File, err error) {
				if err == nil && len(files) > 0 {
					change(func(p *javaSDKPreferences) {
						for _, f := range files {
							p.AttachedSources = append(p.AttachedSources, f.Path)
						}
					})
				}
			})
		},
		Style:     center.Merge(core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 4, BorderWidth: 1, FlexShrink: core.NoShrink}),
		StyleFunc: func() core.Style { return settingsFieldStyle(cx).Merge(hoverStyle(cx)) },
		Children:  []core.Node{core.Text{ContentFunc: tr.SettingsJavaAttachSources, Style: core.Style{FontSize: labelSize}}},
	}
	sourcesRow := core.View{
		Style:    core.Style{Direction: core.Row, Gap: 6, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
		Children: []core.Node{sourcesInput, attachSourcesBtn},
	}
	sourcesHint := core.Text{
		TestID:      "settings.java.librarySources.hint",
		ContentFunc: tr.SettingsJavaLibrarySourcesHint,
		Style:       core.Style{FontSize: labelSize, MaxWidth: core.Pt(560)},
		StyleFunc:   ui.Colored(role(cx, "textMuted")),
	}

	levelSelector := runConfigSelect(cx, "settings.java.languageLevel", tr.SettingsJavaLanguageLevel,
		func() string { return read().LanguageLevel },
		func(value string) { change(func(p *javaSDKPreferences) { p.LanguageLevel = value }) },
		runConfigOption[string]{value: "", label: tr.SettingsJavaLanguageLevelDefault},
		runConfigOption[string]{value: "8", label: func() string { return "8" }},
		runConfigOption[string]{value: "11", label: func() string { return "11" }},
		runConfigOption[string]{value: "17", label: func() string { return "17" }},
		runConfigOption[string]{value: "21", label: func() string { return "21" }},
		runConfigOption[string]{value: "25", label: func() string { return "25" }},
	)
	shareJDTLS := settingsCheckbox(cx, "settings.java.shareJdtls", tr.SettingsJavaShareJDTLS,
		func() bool { return read().ShareJDTLS },
		func(on bool) { change(func(p *javaSDKPreferences) { p.ShareJDTLS = on }) })
	lspJDKInput := core.Input{
		TestID:          "settings.java.lspJdk",
		LabelFunc:       tr.SettingsJavaLSPJDK,
		PlaceholderFunc: tr.SettingsJavaSDKAuto,
		Value:           func() string { return read().LanguageServerJDK },
		NoAutoCorrect:   true,
		OnChange:        func(v string) { change(func(p *javaSDKPreferences) { p.LanguageServerJDK = v }) },
		Style:           core.Style{Height: core.Pt(28), FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(240), MinWidth: core.Pt(140), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
		StyleFunc:       func() core.Style { return settingsFieldStyle(cx) },
	}
	lspJDKBrowse := iconButton(cx, "settings.java.lspJdkBrowse", tr.SettingsJavaChooseJDK, icons.OpenFolder, 28, func() {
		cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.SettingsJavaChooseJDK(), Start: read().LanguageServerJDK}, func(dirs []core.Directory, err error) {
			if err == nil && len(dirs) > 0 && dirs[0].Path != "" {
				change(func(p *javaSDKPreferences) { p.LanguageServerJDK = dirs[0].Path })
			}
		})
	})
	lspJDKRow := core.View{
		Style:    core.Style{Direction: core.Row, Gap: 6, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
		Children: []core.Node{lspJDKInput, lspJDKBrowse},
	}
	jvmOptsInput := core.Input{
		TestID:        "settings.java.jvmOptions",
		LabelFunc:     tr.SettingsJavaJVMOptions,
		Placeholder:   "-Xmx4g",
		Value:         func() string { return read().JVMOptions },
		NoAutoCorrect: true,
		OnChange:      func(v string) { change(func(p *javaSDKPreferences) { p.JVMOptions = v }) },
		Style:         core.Style{Height: core.Pt(28), FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(240), MinWidth: core.Pt(140), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
		StyleFunc:     func() core.Style { return settingsFieldStyle(cx) },
	}

	return settingsPageWithHeader(javaSettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsJava),
		settingsSectionTitle(cx, tr.SettingsJavaSDK),
		settingsRow(tr.SettingsJavaSDK, sdkSelector, hintNode),
		settingsRow(tr.SettingsJavaJDKHome, homeRow, statusNode),
		settingsRow(tr.SettingsJavaLanguageLevel, levelSelector, nil),
		settingsSectionTitle(cx, tr.SettingsJavaLanguageServer),
		settingsRow(tr.SettingsJavaLanguageServer, lspSelector, lspHint),
		shareJDTLS,
		settingsRow(tr.SettingsJavaLSPJDK, lspJDKRow, nil),
		settingsRow(tr.SettingsJavaJVMOptions, jvmOptsInput, nil),
		settingsRow(tr.SettingsJavaLibrarySources, sourcesRow, sourcesHint),
	)
}

func javaPageSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{
		tr.SettingsJava(), en.SettingsJava(),
		tr.SettingsJavaSDK(), en.SettingsJavaSDK(),
		tr.SettingsJavaJDKHome(), en.SettingsJavaJDKHome(),
		tr.SettingsJavaLanguageLevel(), en.SettingsJavaLanguageLevel(),
		tr.SettingsJavaShareJDTLS(), en.SettingsJavaShareJDTLS(),
		tr.SettingsJavaLSPJDK(), en.SettingsJavaLSPJDK(),
		tr.SettingsJavaJVMOptions(), en.SettingsJavaJVMOptions(),
		tr.SettingsJavaDetectSDKs(), en.SettingsJavaDetectSDKs(),
		tr.SettingsJavaLanguageServer(), en.SettingsJavaLanguageServer(),
		tr.SettingsJavaLibrarySources(), en.SettingsJavaLibrarySources(),
		"java", "jdk", "sdk", "javac", "jvm", "temurin", "openjdk", "java-analyzer", "jdtls", "attach sources", "vmargs",
	}
}

func copyJavaSettingsMap(src map[string]javaSDKPreferences) map[string]javaSDKPreferences {
	return maps.Clone(src)
}
