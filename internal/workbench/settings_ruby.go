package workbench

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const rubySettingsPage = "languages.ruby"

type rubySettingsStore struct {
	Global   workspace.RubySettings            `json:"global"`
	Projects map[string]workspace.RubySettings `json:"projects,omitempty"`
}

type rubySettingsDraft struct {
	Global, Project               workspace.RubySettings
	ProjectScope, ProjectOverride bool
}

func cloneRubySettingsStore(store rubySettingsStore) rubySettingsStore {
	store.Global = workspace.NormalizeRubySettings(store.Global)
	projects := make(map[string]workspace.RubySettings, len(store.Projects))
	for root, prefs := range store.Projects {
		projects[root] = workspace.NormalizeRubySettings(prefs)
	}
	store.Projects = projects
	return store
}

func (draft rubySettingsDraft) active() workspace.RubySettings {
	if draft.ProjectScope {
		return draft.Project
	}
	return draft.Global
}

func (draft rubySettingsDraft) dirty(saved rubySettingsDraft) bool {
	return draft.Global != saved.Global ||
		draft.ProjectOverride != saved.ProjectOverride ||
		draft.ProjectOverride && draft.Project != saved.Project
}

func rubySettingsDraftEqual(a, b rubySettingsDraft) bool {
	return a.Global == b.Global && a.Project == b.Project &&
		a.ProjectScope == b.ProjectScope && a.ProjectOverride == b.ProjectOverride
}

func (w *workbench) rubySettingsDraft(root string) rubySettingsDraft {
	store := cloneRubySettingsStore(w.rubySettings.Get())
	project, overridden := store.Projects[root]
	if !overridden {
		project = store.Global
	}
	return rubySettingsDraft{
		Global:          store.Global,
		Project:         project,
		ProjectScope:    root != "",
		ProjectOverride: overridden,
	}
}

func (w *workbench) effectiveRubyPreferences(root string) workspace.RubySettings {
	store := cloneRubySettingsStore(w.rubySettings.Get())
	if prefs, ok := store.Projects[root]; root != "" && ok {
		return prefs
	}
	return store.Global
}

func (w *workbench) applyRubySettings(d *settingsDialog) error {
	next, saved := d.ruby.Get(), d.savedRuby
	if !next.dirty(saved) {
		return nil
	}
	store := cloneRubySettingsStore(w.rubySettings.Get())
	if next.Global != saved.Global {
		store.Global = workspace.NormalizeRubySettings(next.Global)
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		next.ProjectOverride && next.Project != saved.Project) {
		prefs := workspace.NormalizeRubySettings(next.Project)
		if !next.ProjectOverride || prefs == store.Global {
			delete(store.Projects, d.projectRoot)
		} else {
			store.Projects[d.projectRoot] = prefs
		}
	}
	if store.Projects == nil {
		store.Projects = map[string]workspace.RubySettings{}
	} else {
		store.Projects = maps.Clone(store.Projects)
	}
	if err := w.rubySettings.Set(store); err != nil {
		return err
	}
	scope := next.ProjectScope
	reloaded := w.rubySettingsDraft(d.projectRoot)
	reloaded.ProjectScope = scope
	d.savedRuby = reloaded
	d.ruby.Set(reloaded)
	w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
	return nil
}

func (w *workbench) rubySettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	preferences := func() workspace.RubySettings { return d.ruby.Get().active() }
	change := func(update func(*workspace.RubySettings)) {
		d.ruby.Update(func(draft rubySettingsDraft) rubySettingsDraft {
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

	discovered := core.NewSignalFunc(cx, []workspace.RubyInterpreterCandidate(nil), func(a, b []workspace.RubyInterpreterCandidate) bool {
		return slices.Equal(a, b)
	})
	projectHints := core.NewSignal(cx, workspace.RubyProjectHints{})
	go func() {
		candidates := workspace.DiscoverRubyInterpreters("")
		var hints workspace.RubyProjectHints
		if tree := w.project.GetUntracked(); tree != nil && tree.root != nil && tree.root.Path == d.projectRoot {
			hints = tree.root.ReadRubyProjectHints()
		}
		cx.Post(func() {
			if w.settings != d {
				return
			}
			discovered.Set(candidates)
			projectHints.Set(hints)
		})
	}()

	type probeResult struct {
		text string
		bad  bool
	}
	status := core.NewSignal(cx, probeResult{})
	validating := core.NewSignal(cx, false)
	var cancelProbe context.CancelFunc
	var probeRequest uint64
	stopProbe := func() {
		probeRequest++
		if cancelProbe != nil {
			cancelProbe()
			cancelProbe = nil
		}
	}
	cx.Cleanup(stopProbe)

	cx.Effect(func() {
		d.ruby.Get()
		stopProbe()
		validating.Set(false)
	})

	validate := func() {
		tree := w.project.Get()
		if tree == nil || tree.root == nil || (d.projectRoot != "" && tree.root.Path != d.projectRoot) {
			status.Set(probeResult{text: tr.RequiresProject(), bad: true})
			return
		}
		if !tree.trusted.Get() || tree.root.RequireTrust() != nil {
			status.Set(probeResult{text: tr.ProjectRestricted(), bad: true})
			return
		}
		prefs := preferences()
		ctx, finish := context.WithTimeout(cx.Context(), 10*time.Second)
		stopProbe()
		req := probeRequest
		cancelProbe = finish
		validating.Set(true)
		status.Set(probeResult{})
		folder := tree.root
		go func() {
			defer finish()
			info, err := folder.ProbeRubyInterpreter(ctx, prefs)
			cx.Post(func() {
				if req != probeRequest || w.settings != d {
					return
				}
				cancelProbe = nil
				validating.Set(false)
				if err != nil {
					status.Set(probeResult{text: w.reason(err), bad: true})
					return
				}
				parts := []string{tr.SettingsRubyDetectedVersion(info.Engine, info.Version, info.Path)}
				if info.Tools.BundlerVersion != "" {
					parts = append(parts, tr.SettingsRubyDetectedBundler(info.Tools.BundlerVersion))
				}
				if info.Tools.LSPKind != "" {
					parts = append(parts, info.Tools.LSPKind)
				}
				status.Set(probeResult{text: strings.Join(parts, " • ")})
			})
		}()
	}

	var scope core.Node
	if d.projectRoot != "" {
		scope = settingsScopeButtons(cx, "settings.ruby", func() bool { return d.ruby.Get().ProjectScope }, func(project bool) {
			d.ruby.Update(func(draft rubySettingsDraft) rubySettingsDraft {
				draft.ProjectScope = project
				return draft
			})
		})
	}

	fieldRow := func(label func() string, control, hint core.Node) core.Node {
		children := []core.Node{control}
		if hint != nil {
			children = append(children, hint)
		}
		right := core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), MinWidth: core.Pt(0), Gap: 4}, Children: children}
		return core.View{Style: core.Style{Direction: core.Row, Gap: 12, Width: core.Pct(100), AlignItems: core.AlignStart,
			Padding: core.Symmetric(2, 6), Margin: core.Edges{Left: -6, Right: -6}, CornerRadius: 5},
			Children: []core.Node{
				core.View{Style: core.Style{Width: core.Pt(180), FlexShrink: core.NoShrink, Padding: core.Edges{Top: 6}},
					Children: []core.Node{settingsLabel(cx, settingsLabelWithColon(cx, label))}},
				right,
			}}
	}

	filePathControl := func(id string, label, placeholder func() string, read func() string, write func(string), title func() string, extra ...core.Node) core.Node {
		input := core.Input{
			TestID: "settings.ruby." + id, LabelFunc: label, PlaceholderFunc: placeholder,
			Value: read, NoAutoCorrect: true, OnChange: write,
			Style:     core.Style{Height: core.Pt(28), FontFamily: codeFont, FlexGrow: 1, FlexBasis: core.Pt(220), MinWidth: core.Pt(140), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		}
		browse := iconButton(cx, "settings.ruby."+id+".browse", title, icons.Folder, 28, func() {
			cx.PickFiles(core.PickFilesOptions{Title: title(), Start: read()}, func(files []core.File, err error) {
				if err == nil && len(files) == 1 && files[0].Path != "" {
					write(files[0].Path)
				}
			})
		})
		children := append([]core.Node{input, browse}, extra...)
		return core.View{Style: core.Style{Direction: core.Row, Gap: 6, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), AlignItems: core.AlignCenter},
			Children: children}
	}

	validateBtn := ui.Button{
		TestID: "settings.ruby.validate", TextFunc: tr.SettingsRubyValidate, Variant: ui.ButtonOutline,
		Style:    core.Style{Height: core.Pt(28), MinWidth: core.Pt(76), CornerRadius: 4, FlexShrink: core.NoShrink},
		Disabled: func() bool { return validating.Get() || d.busy.Get() }, OnPress: validate,
	}

	discoveredRow := core.Dynamic(func(cx *core.Scope) core.Node {
		items := discovered.Get()
		if len(items) == 0 {
			return nil
		}
		options := make([]runConfigOption[string], 0, len(items)+1)
		options = append(options, runConfigOption[string]{value: "", label: tr.SettingsAutomatic})
		for _, item := range items {
			item := item
			options = append(options, runConfigOption[string]{
				value: item.Path,
				label: func() string { return fmt.Sprintf("%s (%s)", item.Path, item.Source) },
			})
		}
		picker := runConfigSelect(cx, "settings.ruby.discovered", tr.SettingsRubyDiscoveredInterpreters,
			func() string {
				current := preferences().InterpreterPath
				for _, item := range items {
					if item.Path == current {
						return current
					}
				}
				return ""
			},
			func(val string) { change(func(p *workspace.RubySettings) { p.InterpreterPath = val }) },
			options...)
		return fieldRow(tr.SettingsRubyDiscoveredInterpreters, picker, nil)
	})

	hintText := func() string {
		h := projectHints.Get()
		var parts []string
		if h.RubyVersionFile != "" {
			parts = append(parts, ".ruby-version: "+h.RubyVersionFile)
		}
		if h.GemfileRubyVersion != "" {
			parts = append(parts, "Gemfile: "+h.GemfileRubyVersion)
		} else if h.HasGemfile {
			parts = append(parts, "Gemfile")
		}
		if h.HasRuboCopConfig {
			parts = append(parts, ".rubocop.yml")
		}
		if len(parts) == 0 {
			return ""
		}
		return tr.SettingsRubyVersionHint(strings.Join(parts, ", "))
	}

	projectHintNode := core.Show{When: func() bool { return hintText() != "" }, Then: func(cx *core.Scope) core.Node {
		return core.Text{
			TestID:      "settings.ruby.projectHint",
			ContentFunc: hintText,
			Style:       core.Style{FontSize: labelSize},
			StyleFunc:   ui.Colored(role(cx, "textMuted")),
		}
	}}

	statusNode := core.Show{When: func() bool { return status.Get().text != "" }, Then: func(cx *core.Scope) core.Node {
		return core.Text{
			TestID:      "settings.ruby.status",
			Role:        core.RoleStatus,
			ContentFunc: func() string { return status.Get().text },
			Style:       core.Style{FontSize: labelSize},
			StyleFunc: func() core.Style {
				if status.Get().bad {
					return core.Style{Color: role(cx, "danger")()}
				}
				return core.Style{Color: role(cx, "success")()}
			},
		}
	}}

	useBundleExec := settingsCheckbox(cx, "settings.ruby.useBundleExec", tr.SettingsRubyUseBundleExec,
		func() bool { return preferences().UseBundleExec },
		func(on bool) { change(func(p *workspace.RubySettings) { p.UseBundleExec = on }) })

	lspSelect := runConfigSelect(cx, "settings.ruby.lspServer", tr.SettingsRubyLSPServer,
		func() string { return preferences().LSPServer },
		func(val string) { change(func(p *workspace.RubySettings) { p.LSPServer = val }) },
		runConfigOption[string]{value: "auto", label: tr.SettingsRubyLSPAuto},
		runConfigOption[string]{value: "ruby-lsp", label: func() string { return "ruby-lsp" }},
		runConfigOption[string]{value: "solargraph", label: func() string { return "solargraph" }},
		runConfigOption[string]{value: "disabled", label: tr.SettingsDisabled})

	heading := settingsSectionTitle(cx, tr.SettingsRubySDK)
	heading.Style.Margin.Top = 1
	return settingsPageWithHeader(rubySettingsPage,
		settingsBreadcrumbWithActions(cx, scope, tr.LanguagesFrameworks, tr.SettingsRuby),
		heading,
		discoveredRow,
		fieldRow(tr.SettingsRubyInterpreterPath,
			filePathControl("interpreter", tr.SettingsRubyInterpreterPath, tr.SettingsRubyInterpreterPlaceholder,
				func() string { return preferences().InterpreterPath },
				func(s string) { change(func(p *workspace.RubySettings) { p.InterpreterPath = s }) },
				tr.SettingsRubyChooseInterpreter, validateBtn),
			core.View{Style: core.Style{Gap: 4}, Children: []core.Node{statusNode, projectHintNode}}),
		settingsSectionTitle(cx, tr.SettingsRubyProjectTools),
		useBundleExec,
		fieldRow(tr.SettingsRubyBundlerPath,
			filePathControl("bundler", tr.SettingsRubyBundlerPath, tr.SettingsRubyBundlerPlaceholder,
				func() string { return preferences().BundlerPath },
				func(s string) { change(func(p *workspace.RubySettings) { p.BundlerPath = s }) },
				tr.SettingsRubyChooseBundler),
			nil),
		fieldRow(tr.SettingsRubyRakePath,
			filePathControl("rake", tr.SettingsRubyRakePath, tr.SettingsRubyRakePlaceholder,
				func() string { return preferences().RakePath },
				func(s string) { change(func(p *workspace.RubySettings) { p.RakePath = s }) },
				tr.SettingsRubyChooseRake),
			nil),
		fieldRow(tr.SettingsRubyRuboCopPath,
			filePathControl("rubocop", tr.SettingsRubyRuboCopPath, tr.SettingsRubyRuboCopPlaceholder,
				func() string { return preferences().RuboCopPath },
				func(s string) { change(func(p *workspace.RubySettings) { p.RuboCopPath = s }) },
				tr.SettingsRubyChooseRuboCop),
			nil),
		settingsSectionTitle(cx, tr.SettingsRubyLanguageServer),
		fieldRow(tr.SettingsRubyLSPServer, lspSelect, nil),
		fieldRow(tr.SettingsRubyLSPPath,
			filePathControl("lspPath", tr.SettingsRubyLSPPath, tr.SettingsRubyLSPPathPlaceholder,
				func() string { return preferences().LSPPath },
				func(s string) { change(func(p *workspace.RubySettings) { p.LSPPath = s }) },
				tr.SettingsRubyChooseLSP),
			nil),
	)
}

func rubyPageSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{
		tr.SettingsRuby(), en.SettingsRuby(),
		tr.SettingsRubySDK(), en.SettingsRubySDK(),
		tr.SettingsRubyProjectTools(), en.SettingsRubyProjectTools(),
		tr.SettingsRubyUseBundleExec(), en.SettingsRubyUseBundleExec(),
		tr.SettingsRubyBundlerPath(), en.SettingsRubyBundlerPath(),
		tr.SettingsRubyRakePath(), en.SettingsRubyRakePath(),
		tr.SettingsRubyRuboCopPath(), en.SettingsRubyRuboCopPath(),
		tr.SettingsRubyLSPServer(), en.SettingsRubyLSPServer(),
		"ruby", "rbenv", "rvm", "chruby", "bundler", "bundle exec", "rake", "rubocop", "ruby-lsp", "solargraph", "gemfile",
	}
}
