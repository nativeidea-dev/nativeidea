package workbench

import (
	"maps"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	codeStyleSettingsPage       = "editor.code-style"
	codeStyleGeneralPage        = codeStyleSettingsPage + ".general"
	codeStyleFormatterPage      = codeStyleSettingsPage + ".formatter"
	codeStyleOtherFilesPage     = codeStyleSettingsPage + ".other-file-types"
	codeStyleLanguagePagePrefix = codeStyleSettingsPage + ".language."
)

type codeStyleLanguage struct {
	UseTab                   bool
	TabSize                  int
	IndentSize               int
	ContinuationIndentSize   int
	HardWrapAt               int
	LineCommentAtFirstColumn bool
	LineCommentAddSpace      bool
	Formatter                string
}

type codeStyleGeneralPreferences struct {
	LineSeparator string
	HardWrapAt    int
	VisualGuides  string
	DetectIndents bool
	EditorConfig  bool
}

type codeStyleFormatterPreferences struct {
	DoNotFormat string
	TagsEnabled bool
	OffTag      string
	OnTag       string
	UseRegexp   bool
	TagsRegexp  string
}

type codeStylePreferences struct {
	General         codeStyleGeneralPreferences
	Formatter       codeStyleFormatterPreferences
	Languages       map[string]codeStyleLanguage
	Other           codeStyleLanguage
	JavaFormatter   workspace.JavaFormatOptions
	TypeScriptStyle workspace.TypeScriptCodeStyle
}

type codeStyleDraft struct {
	Global          codeStylePreferences
	Project         codeStylePreferences
	ProjectScope    bool
	ProjectOverride bool
}

var codeStyleLanguageIDs = []string{
	"go", "markdown", "json", "yaml", "toml", "xml", "shell", "javascript", "typescript",
	"html", "css", "python", "rust", "java", "dockerfile",
}

func defaultCodeStyleLanguage(useTab bool, tabSize int) codeStyleLanguage {
	return codeStyleLanguage{UseTab: useTab, TabSize: tabSize, IndentSize: tabSize,
		ContinuationIndentSize: tabSize, HardWrapAt: 120, LineCommentAddSpace: true}
}

func defaultCodeStylePreferences() codeStylePreferences {
	javaLang := defaultCodeStyleLanguage(false, 4)
	javaLang.ContinuationIndentSize = 8
	langs := map[string]codeStyleLanguage{
		"go":         defaultCodeStyleLanguage(true, 4),
		"markdown":   defaultCodeStyleLanguage(false, 2),
		"json":       defaultCodeStyleLanguage(false, 2),
		"yaml":       defaultCodeStyleLanguage(false, 2),
		"toml":       defaultCodeStyleLanguage(false, 2),
		"xml":        defaultCodeStyleLanguage(false, 2),
		"shell":      defaultCodeStyleLanguage(false, 2),
		"javascript": defaultCodeStyleLanguage(false, 2),
		"typescript": defaultCodeStyleLanguage(false, 2),
		"html":       defaultCodeStyleLanguage(false, 2),
		"css":        defaultCodeStyleLanguage(false, 2),
		"python":     defaultCodeStyleLanguage(false, 4),
		"rust":       defaultCodeStyleLanguage(false, 4),
		"java":       javaLang,
		"dockerfile": defaultCodeStyleLanguage(false, 4),
	}
	return codeStylePreferences{
		General:         codeStyleGeneralPreferences{LineSeparator: "Auto", HardWrapAt: 120, VisualGuides: "120", DetectIndents: true, EditorConfig: true},
		Formatter:       codeStyleFormatterPreferences{TagsEnabled: true, OffTag: "formatter:off", OnTag: "formatter:on", TagsRegexp: `(?i)formatter:(off|on)`},
		Languages:       langs,
		Other:           defaultCodeStyleLanguage(false, 4),
		JavaFormatter:   workspace.DefaultJavaFormatOptions(),
		TypeScriptStyle: workspace.DefaultTypeScriptCodeStyle(),
	}
}

func normalizeCodeStyle(p codeStylePreferences) codeStylePreferences {
	d := defaultCodeStylePreferences()
	if p.General.LineSeparator == "" {
		p.General.LineSeparator = d.General.LineSeparator
	}
	if p.General.HardWrapAt <= 0 {
		p.General.HardWrapAt = d.General.HardWrapAt
	}
	if p.Formatter.OffTag == "" {
		p.Formatter.OffTag = d.Formatter.OffTag
	}
	if p.Formatter.OnTag == "" {
		p.Formatter.OnTag = d.Formatter.OnTag
	}
	if p.Formatter.TagsRegexp == "" {
		p.Formatter.TagsRegexp = d.Formatter.TagsRegexp
	}
	if p.Languages == nil {
		p.Languages = map[string]codeStyleLanguage{}
	}
	for id, value := range d.Languages {
		current, ok := p.Languages[id]
		if !ok {
			p.Languages[id] = value
			continue
		}
		p.Languages[id] = normalizeCodeStyleLanguage(current, value)
	}
	p.Other = normalizeCodeStyleLanguage(p.Other, d.Other)
	p.JavaFormatter = mergedJavaFormatOptions(p.Languages["java"], p.JavaFormatter)
	if p.TypeScriptStyle == (workspace.TypeScriptCodeStyle{}) {
		p.TypeScriptStyle = workspace.DefaultTypeScriptCodeStyle()
	} else {
		p.TypeScriptStyle = workspace.NormalizeTypeScriptCodeStyle(p.TypeScriptStyle)
	}
	return p
}

func normalizeCodeStyleLanguage(p, fallback codeStyleLanguage) codeStyleLanguage {
	if p.TabSize <= 0 {
		p.TabSize = fallback.TabSize
	}
	if p.IndentSize <= 0 {
		p.IndentSize = fallback.IndentSize
	}
	if p.ContinuationIndentSize <= 0 {
		p.ContinuationIndentSize = fallback.ContinuationIndentSize
	}
	if p.HardWrapAt <= 0 {
		p.HardWrapAt = fallback.HardWrapAt
	}
	return p
}

func cloneCodeStyle(p codeStylePreferences) codeStylePreferences {
	p = normalizeCodeStyle(p)
	p.Languages = maps.Clone(p.Languages)
	return p
}

func (p codeStylePreferences) language(id string) codeStyleLanguage {
	p = normalizeCodeStyle(p)
	if language, ok := p.Languages[id]; ok {
		return language
	}
	return p.Other
}

func codeStyleRulers(general codeStyleGeneralPreferences) []int {
	values := make(map[int]bool)
	if general.HardWrapAt > 0 {
		values[general.HardWrapAt] = true
	}
	for _, value := range strings.FieldsFunc(general.VisualGuides, func(r rune) bool { return r == ',' || r == ';' || r == ' ' }) {
		if column, err := strconv.Atoi(value); err == nil && column > 0 {
			values[column] = true
		}
	}
	columns := make([]int, 0, len(values))
	for column := range values {
		columns = append(columns, column)
	}
	sort.Ints(columns)
	return columns
}

func (d codeStyleDraft) prefs() codeStylePreferences {
	if d.ProjectScope {
		return cloneCodeStyle(d.Project)
	}
	return cloneCodeStyle(d.Global)
}

func (d codeStyleDraft) dirty(saved codeStyleDraft) bool {
	return !reflect.DeepEqual(d.Global, saved.Global) || d.ProjectOverride != saved.ProjectOverride ||
		(d.ProjectOverride && !reflect.DeepEqual(d.Project, saved.Project))
}

func codeStyleLanguagePage(id string) string { return codeStyleLanguagePagePrefix + id }

func codeStyleLanguageID(page string) string {
	return strings.TrimPrefix(page, codeStyleLanguagePagePrefix)
}

func codeStyleLanguageLabel(tr locales.Messages, id string) func() string {
	switch id {
	case "go":
		return tr.SettingsCodeStyleGo
	case "markdown":
		return tr.SettingsCodeStyleMarkdown
	case "json":
		return tr.SettingsCodeStyleJSON
	case "yaml":
		return tr.SettingsCodeStyleYAML
	case "toml":
		return tr.SettingsCodeStyleTOML
	case "xml":
		return tr.SettingsCodeStyleXML
	case "shell":
		return tr.SettingsCodeStyleShell
	case "javascript":
		return tr.SettingsCodeStyleJavaScript
	case "typescript":
		return tr.SettingsCodeStyleTypeScript
	case "html":
		return tr.SettingsCodeStyleHTML
	case "css":
		return tr.SettingsCodeStyleCSS
	case "python":
		return tr.SettingsCodeStylePython
	case "rust":
		return tr.SettingsCodeStyleRust
	case "java":
		return tr.SettingsCodeStyleJava
	case "dockerfile":
		return tr.SettingsCodeStyleDockerfile
	default:
		return func() string { return id }
	}
}

func codeStyleLanguagePageIDs() []string {
	return append([]string(nil), codeStyleLanguageIDs...)
}

func codeStyleLanguageSearchTerms(tr, en locales.Messages) []string {
	terms := make([]string, 0, len(codeStyleLanguageIDs)*2+10)
	for _, id := range codeStyleLanguageIDs {
		terms = append(terms, codeStyleLanguageLabel(tr, id)(), codeStyleLanguageLabel(en, id)())
	}
	terms = append(terms, "java formatter", "google-java-format", "brace style", "blank lines", "import layout", "star import")
	return terms
}

func (w *workbench) effectiveCodeStyle() codeStylePreferences {
	prefs := cloneCodeStyle(w.codeStylePreferences.Get())
	if tree := w.project.Get(); tree != nil {
		if project, ok := w.codeStyleProjects.Get()[tree.root.Path]; ok {
			prefs = cloneCodeStyle(project)
		}
	}
	return prefs
}

func (w *workbench) codeStyleForFile(fileType string) codeStyleLanguage {
	return w.effectiveCodeStyle().language(editorLanguage(fileType))
}

func (w *workbench) goFormatterStrict() bool {
	formatter := w.effectiveCodeStyle().language("go").Formatter
	if formatter == "gofumpt" {
		return true
	}
	if formatter == "gofmt" {
		return false
	}
	if tree := w.project.Get(); tree != nil {
		return tree.root.GoSettings().Gofumpt
	}
	return false
}

func (w *workbench) applyCodeStyle(d *settingsDialog) error {
	next, saved := d.codeStyle.Get(), d.savedCodeStyle
	if !next.dirty(saved) {
		return nil
	}
	if !reflect.DeepEqual(next.Global, saved.Global) {
		if err := w.codeStylePreferences.Set(cloneCodeStyle(next.Global)); err != nil {
			return err
		}
		d.savedCodeStyle.Global = cloneCodeStyle(next.Global)
	}
	if d.projectRoot != "" && (next.ProjectOverride != saved.ProjectOverride ||
		(next.ProjectOverride && !reflect.DeepEqual(next.Project, saved.Project))) {
		if err := w.codeStyleProjects.Update(func(old map[string]codeStylePreferences) map[string]codeStylePreferences {
			projects := maps.Clone(old)
			if !next.ProjectOverride || reflect.DeepEqual(next.Project, next.Global) {
				delete(projects, d.projectRoot)
			} else {
				projects[d.projectRoot] = cloneCodeStyle(next.Project)
			}
			return projects
		}); err != nil {
			return err
		}
		d.savedCodeStyle.Project = cloneCodeStyle(next.Project)
		d.savedCodeStyle.ProjectOverride = next.ProjectOverride && !reflect.DeepEqual(next.Project, next.Global)
	}
	d.savedCodeStyle.Global = cloneCodeStyle(next.Global)
	if d.projectRoot == "" {
		d.savedCodeStyle.ProjectOverride = false
	}
	w.refreshEditorTabs(func(b *buffer) bool {
		return b.input == nil && b.image == nil && b.hex == nil
	})
	d.refocusEditor = w.active.Get() != nil
	return nil
}

func (w *workbench) codeStyleSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	return w.codeStyleSettingsViewWithTab(cx, d, "general")
}

func (w *workbench) codeStyleSettingsViewWithTab(cx *core.Scope, d *settingsDialog, initialTab string) core.Node {
	tr := locales.For(cx)
	activeTab := core.NewSignal(cx, initialTab)
	if initialTab != "formatter" {
		activeTab.Set("general")
	}
	if settingsQuery := settingsQueryValue.Use(cx); settingsQuery != nil {
		cx.Effect(func() {
			q := strings.ToLower(strings.TrimSpace(settingsQuery()))
			if q == "" {
				return
			}
			if strings.Contains(q, "formatter") || strings.Contains(q, "do not format") || strings.Contains(q, "格式化") {
				activeTab.Set("formatter")
			}
		})
	}
	schemeOptions := []func() string{tr.SettingsCodeStyleSchemeDefault}
	if d.projectRoot != "" {
		schemeOptions = append(schemeOptions, tr.SettingsCodeStyleSchemeProject)
	}
	schemeSelect := w.welcomeSelect(cx, welcomePicker{
		id:       "settings.codeStyle.scheme",
		label:    tr.SettingsCodeStyleScheme,
		minWidth: 180,
		options:  schemeOptions,
		selected: func() int {
			if d.projectRoot != "" && d.codeStyle.Get().ProjectScope {
				return 1
			}
			return 0
		},
		choose: func(index int) {
			d.codeStyle.Update(func(p codeStyleDraft) codeStyleDraft {
				p.ProjectScope = index == 1 && d.projectRoot != ""
				return p
			})
		},
	})
	copyScheme := func() {
		d.codeStyle.Update(func(p codeStyleDraft) codeStyleDraft {
			if p.ProjectScope {
				p.Global = cloneCodeStyle(p.Project)
				p.ProjectScope = false
				p.ProjectOverride = false
			} else {
				p.Project = cloneCodeStyle(p.Global)
				p.ProjectScope = true
				p.ProjectOverride = true
			}
			return p
		})
	}
	schemeControls := []core.Node{schemeSelect}
	if d.projectRoot != "" {
		schemeControls = append(schemeControls, ui.Button{
			TestID: "settings.codeStyle.copyScheme",
			TextFunc: func() string {
				if d.codeStyle.Get().ProjectScope {
					return tr.SettingsCodeStyleCopyToIDE()
				}
				return tr.SettingsCodeStyleCopyToProject()
			},
			Variant: ui.ButtonOutline,
			Style:   core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 10), CornerRadius: 4},
			OnPress: copyScheme,
		})
	}
	schemeHint := func() string {
		if d.projectRoot != "" && d.codeStyle.Get().ProjectScope {
			return tr.SettingsCodeStyleSchemeProjectHint()
		}
		return tr.SettingsCodeStyleSchemeIDEHint()
	}
	schemeRow := labeledField(90, settingsLabelWithColon(cx, tr.SettingsCodeStyleScheme),
		core.View{Style: core.Style{Gap: 4, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 8, Wrap: core.Wrap}), Children: schemeControls},
			core.Text{ContentFunc: schemeHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}})

	tabButton := func(id string, label func() string) core.Node {
		selected := func() bool { return activeTab.Get() == id }
		return base.Tab{
			TestID:    "settings.codeStyle.tab." + id,
			LabelFunc: label,
			Selected:  selected,
			OnPress:   func(core.PressEvent) { activeTab.Set(id) },
			Style:     core.Style{Padding: core.Symmetric(5, 10), CornerRadius: 4},
			StyleFunc: func() core.Style {
				style := hoverStyle(cx)
				if selected() {
					style.Background = cx.Palette().Colors["tabFill"]
				}
				return style
			},
			Children: []core.Node{core.Text{ContentFunc: label}},
		}
	}
	tabsBar := core.View{
		Style:     core.Style{AlignSelf: core.AlignStretch, Borders: core.Edges{Bottom: 1}},
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
		Children: []core.Node{
			base.Tabs{
				TestID: "settings.codeStyle.tabs",
				Label:  tr.SettingsCodeStyle(),
				Style:  row.Merge(core.Style{Gap: 4, Padding: core.Edges{Bottom: 6}, Wrap: core.Wrap}),
				Children: []core.Node{
					tabButton("general", tr.GeneralSettings),
					tabButton("formatter", tr.SettingsCodeStyleFormatter),
				},
			},
		},
	}

	tabBody := core.Dynamic(func(cx *core.Scope) core.Node {
		if activeTab.Get() == "formatter" {
			return w.codeStyleFormatterTabContent(cx, d)
		}
		return w.codeStyleGeneralTabContent(cx, d)
	})

	return settingsPageWithHeader("settings.codeStyle", settingsBreadcrumb(cx, tr.EditorSettings, tr.SettingsCodeStyle),
		schemeRow,
		tabsBar,
		tabBody,
	)
}

func (w *workbench) codeStyleGeneralTabContent(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	change := func(fn func(*codeStyleGeneralPreferences)) {
		d.codeStyle.Update(func(p codeStyleDraft) codeStyleDraft {
			target := &p.Global
			if p.ProjectScope {
				if !p.ProjectOverride {
					p.Project = cloneCodeStyle(p.Global)
					p.ProjectOverride = true
				}
				target = &p.Project
			}
			fn(&target.General)
			if p.ProjectScope {
				p.ProjectOverride = !reflect.DeepEqual(p.Project, p.Global)
			}
			return p
		})
	}
	read := func() codeStyleGeneralPreferences { return d.codeStyle.Get().prefs().General }
	picker := func(id string, label func() string, options []func() string, values []string, value func(codeStyleGeneralPreferences) string, update func(string)) core.Node {
		return labeledField(142, settingsLabelWithColon(cx, label), w.welcomeSelect(cx, welcomePicker{
			id: "settings.codeStyle.general." + id, label: label, minWidth: 180, options: options,
			selected: func() int { return max(0, slicesIndex(values, value(read()))) },
			choose:   func(index int) { update(values[index]) },
		}))
	}
	lineValues := []string{"Auto", "LF", "CRLF", "CR"}
	lineLabels := []func() string{tr.SettingsCodeStyleAuto, tr.SettingsCodeStyleLF, tr.SettingsCodeStyleCRLF, tr.SettingsCodeStyleCR}
	return core.View{
		TestID: "settings.codeStyle.general",
		Style:  core.Style{Direction: core.Column, Gap: 10, AlignSelf: core.AlignStretch},
		Children: []core.Node{
			picker("lineSeparator", tr.SettingsCodeStyleLineSeparator, lineLabels, lineValues, func(p codeStyleGeneralPreferences) string { return p.LineSeparator }, func(value string) { change(func(p *codeStyleGeneralPreferences) { p.LineSeparator = value }) }),
			labeledField(142, settingsLabelWithColon(cx, tr.SettingsCodeStyleHardWrap), settingsInteger(cx, "settings.codeStyle.general.hardWrap", tr.SettingsCodeStyleHardWrap, 20, 500, func() int { return read().HardWrapAt }, func(value int) { change(func(p *codeStyleGeneralPreferences) { p.HardWrapAt = value }) }, nil)),
			labeledField(142, settingsLabelWithColon(cx, tr.SettingsCodeStyleVisualGuides), codeStyleInput(cx, "settings.codeStyle.general.visualGuides", tr.SettingsCodeStyleVisualGuides, func() string { return read().VisualGuides }, func(value string) { change(func(p *codeStyleGeneralPreferences) { p.VisualGuides = value }) })),
			settingsCheckboxHint(cx, settingsCheckbox(cx, "settings.codeStyle.general.detectIndents", tr.SettingsCodeStyleDetectIndents, func() bool { return read().DetectIndents }, func(value bool) { change(func(p *codeStyleGeneralPreferences) { p.DetectIndents = value }) }), tr.SettingsCodeStyleDetectIndentsHint),
			settingsCheckboxHint(cx, settingsCheckbox(cx, "settings.codeStyle.general.editorConfig", tr.SettingsCodeStyleEditorConfig, func() bool { return read().EditorConfig }, func(value bool) { change(func(p *codeStyleGeneralPreferences) { p.EditorConfig = value }) }), tr.SettingsCodeStyleEditorConfigHint),
		},
	}
}

func codeStyleScopeButtons(cx *core.Scope, d *settingsDialog) core.Node {
	if d.projectRoot == "" {
		return nil
	}
	return settingsScopeButtons(cx, "settings.codeStyle", func() bool { return d.codeStyle.Get().ProjectScope }, func(project bool) {
		d.codeStyle.Update(func(p codeStyleDraft) codeStyleDraft { p.ProjectScope = project; return p })
	})
}

func parseCodeStyleGlobs(raw string) []string {
	var out []string
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ';' || r == '\n' }) {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func formatCodeStyleGlobs(globs []string) string {
	return strings.Join(globs, "; ")
}

func codeStyleGlobListEditor(cx *core.Scope, id string, label, hint func() string, placeholder string, read func() []string, write func([]string)) core.Node {
	tr := locales.For(cx)
	draft := core.NewSignal(cx, "")
	selected := core.NewSignal(cx, -1)
	add := func() {
		pattern := strings.TrimSpace(draft.Get())
		if pattern == "" {
			return
		}
		list := slices.Clone(read())
		if !slices.Contains(list, pattern) {
			list = append(list, pattern)
			write(list)
			selected.Set(len(list) - 1)
		}
		draft.Set("")
	}
	remove := func() {
		list := slices.Clone(read())
		idx := selected.Get()
		if idx < 0 || idx >= len(list) {
			return
		}
		list = slices.Delete(list, idx, idx+1)
		write(list)
		if len(list) == 0 {
			selected.Set(-1)
		} else {
			selected.Set(min(idx, len(list)-1))
		}
	}
	addBtn := iconButton(cx, id+".add", tr.AddConfiguration, icons.Plus, 24, add)
	addBtn.Disabled = func() bool { return strings.TrimSpace(draft.Get()) == "" }
	removeBtn := iconButton(cx, id+".remove", tr.RemoveConfiguration, icons.Minus, 24, remove)
	removeBtn.Disabled = func() bool { idx := selected.Get(); return idx < 0 || idx >= len(read()) }
	border := func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }
	return core.View{
		TestID: id,
		Style:  core.Style{Direction: core.Column, Gap: 4, AlignSelf: core.AlignStretch, MaxWidth: core.Pt(520)},
		Children: []core.Node{
			settingsLabel(cx, settingsLabelWithColon(cx, label)),
			core.View{
				Style:     core.Style{BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden},
				StyleFunc: border,
				Children: []core.Node{
					core.View{
						Style:     row.Merge(core.Style{Gap: 4, Padding: core.Symmetric(4, 6), Borders: core.Edges{Bottom: 1}}),
						StyleFunc: border,
						Children: []core.Node{
							core.Input{
								TestID: id + ".input", LabelFunc: label, Placeholder: placeholder, NoAutoCorrect: true,
								Value: draft.Get, OnChange: draft.Set, OnSubmit: func(string) { add() },
								Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Height: core.Pt(24), Padding: core.Symmetric(0, 6),
									BorderWidth: 1, CornerRadius: 3, FontFamily: codeFont},
								StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
							},
							addBtn,
							removeBtn,
						},
					},
					core.Dynamic(func(cx *core.Scope) core.Node {
						items := read()
						if len(items) == 0 {
							return core.Text{
								Content:   placeholder,
								Style:     core.Style{Padding: core.Symmetric(6, 10), FontSize: labelSize},
								StyleFunc: ui.Colored(role(cx, "faint")),
							}
						}
						rows := make([]core.Node, 0, len(items))
						for i, item := range items {
							idx, text := i, item
							rows = append(rows, core.View{
								TestID: id + ".item." + strconv.Itoa(idx), Role: core.RoleOption,
								Selected:      func() bool { return selected.Get() == idx },
								SelectionItem: func() bool { return true },
								OnPress:       func(core.PressEvent) { selected.Set(idx) },
								Style:         row.Merge(core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 8)}),
								StyleFunc: func() core.Style {
									return core.Style{
										Hover:        &core.Style{Background: role(cx, "treeHover")()},
										AriaSelected: &core.Style{Background: role(cx, "selection")()},
									}
								},
								Children: []core.Node{core.Text{Content: text, Style: core.Style{FontFamily: codeFont, FontSize: labelSize}}},
							})
						}
						return core.View{Style: core.Style{Direction: core.Column}, Children: rows}
					}),
				},
			},
			core.Text{ContentFunc: hint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		},
	}
}

func (w *workbench) codeStyleFormatterTabContent(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	change := func(fn func(*codeStyleFormatterPreferences)) {
		d.codeStyle.Update(func(p codeStyleDraft) codeStyleDraft {
			target := &p.Global
			if p.ProjectScope {
				if !p.ProjectOverride {
					p.Project = cloneCodeStyle(p.Global)
					p.ProjectOverride = true
				}
				target = &p.Project
			}
			fn(&target.Formatter)
			if p.ProjectScope {
				p.ProjectOverride = !reflect.DeepEqual(p.Project, p.Global)
			}
			return p
		})
	}
	read := func() codeStyleFormatterPreferences { return d.codeStyle.Get().prefs().Formatter }
	tagsDisabled := func() bool { return !read().TagsEnabled }
	markerField := func(id string, label func() string, value func(codeStyleFormatterPreferences) string, update func(string)) core.Node {
		return labeledField(122, settingsLabelWithColon(cx, label), core.Input{
			TestID: "settings.codeStyle.formatter." + id, LabelFunc: label,
			Value: func() string { return value(read()) }, OnChange: update,
			Disabled: tagsDisabled, NoAutoCorrect: true,
			Style:     core.Style{Width: core.Pt(260), MaxWidth: core.Pct(100), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		})
	}
	var pluginFormatterNodes []core.Node
	if w.plugins != nil && w.plugins.manager != nil {
		for _, p := range w.plugins.manager.List() {
			if !p.State.Enabled || p.Manifest == nil {
				continue
			}
			if strings.EqualFold(p.Manifest.Category, "formatters") || strings.EqualFold(p.Manifest.Category, "linters") {
				pluginFormatterNodes = append(pluginFormatterNodes, core.Text{
					Content: p.Manifest.Name,
					Style:   core.Style{FontSize: labelSize},
				})
			}
		}
	}
	if len(pluginFormatterNodes) == 0 {
		pluginFormatterNodes = append(pluginFormatterNodes, core.Text{
			TestID:      "settings.codeStyle.formatter.pluginFormatters.empty",
			ContentFunc: tr.SettingsCodeStylePluginFormattersEmpty,
			Style:       core.Style{FontSize: labelSize},
			StyleFunc:   ui.Colored(role(cx, "textMuted")),
		})
	}
	return core.View{
		TestID: "settings.codeStyle.formatter",
		Style:  core.Style{Direction: core.Column, Gap: 10, AlignSelf: core.AlignStretch},
		Children: []core.Node{
			codeStyleGlobListEditor(cx, "settings.codeStyle.formatter.doNotFormat",
				tr.SettingsCodeStyleDoNotFormat, tr.SettingsCodeStyleDoNotFormatHint, "*.min.js",
				func() []string { return parseCodeStyleGlobs(read().DoNotFormat) },
				func(globs []string) { change(func(p *codeStyleFormatterPreferences) { p.DoNotFormat = formatCodeStyleGlobs(globs) }) }),
			settingsCheckbox(cx, "settings.codeStyle.formatter.tagsEnabled", tr.SettingsCodeStyleFormatterTags,
				func() bool { return read().TagsEnabled },
				func(value bool) { change(func(p *codeStyleFormatterPreferences) { p.TagsEnabled = value }) }),
			core.View{
				Style: core.Style{Padding: core.Edges{Left: 20}, Gap: 8, AlignSelf: core.AlignStretch},
				Children: []core.Node{
					markerField("offTag", tr.SettingsCodeStyleFormatterOff, func(p codeStyleFormatterPreferences) string { return p.OffTag }, func(value string) { change(func(p *codeStyleFormatterPreferences) { p.OffTag = value }) }),
					markerField("onTag", tr.SettingsCodeStyleFormatterOn, func(p codeStyleFormatterPreferences) string { return p.OnTag }, func(value string) { change(func(p *codeStyleFormatterPreferences) { p.OnTag = value }) }),
					settingsDependentCheckbox(cx,
						settingsCheckbox(cx, "settings.codeStyle.formatter.useRegexp", tr.SettingsCodeStyleEnableRegexpMarkers,
							func() bool { return read().UseRegexp },
							func(value bool) { change(func(p *codeStyleFormatterPreferences) { p.UseRegexp = value }) }),
						tagsDisabled),
					core.Show{
						When: func() bool {
							f := read()
							if !f.TagsEnabled || !f.UseRegexp {
								return false
							}
							if expr := strings.TrimSpace(f.OffTag); expr != "" {
								if _, err := regexp.Compile(expr); err != nil {
									return true
								}
							}
							if expr := strings.TrimSpace(f.OnTag); expr != "" {
								if _, err := regexp.Compile(expr); err != nil {
									return true
								}
							}
							return false
						},
						Then: func(cx *core.Scope) core.Node {
							return core.Text{
								TestID: "settings.codeStyle.formatter.regexpError",
								Role:   core.RoleStatus,
								ContentFunc: func() string {
									f := read()
									if expr := strings.TrimSpace(f.OffTag); expr != "" {
										if _, err := regexp.Compile(expr); err != nil {
											return tr.SettingsCodeStyleRegexpInvalid(err.Error())
										}
									}
									if expr := strings.TrimSpace(f.OnTag); expr != "" {
										if _, err := regexp.Compile(expr); err != nil {
											return tr.SettingsCodeStyleRegexpInvalid(err.Error())
										}
									}
									return ""
								},
								Style:     core.Style{FontSize: labelSize, MaxWidth: core.Pt(460)},
								StyleFunc: ui.Colored(role(cx, "danger")),
							}
						},
					},
				},
			},
			settingsSectionTitle(cx, tr.SettingsCodeStylePluginFormatters),
			core.View{
				TestID:   "settings.codeStyle.formatter.pluginFormatters",
				Style:    core.Style{Direction: core.Column, Gap: 4},
				Children: pluginFormatterNodes,
			},
		},
	}
}

func (w *workbench) codeStyleOtherFilesSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	return w.codeStyleLanguageSettingsView(cx, d, "other", tr.SettingsCodeStyleOtherFileTypes, true)
}

func (w *workbench) codeStyleLanguageSettingsView(cx *core.Scope, d *settingsDialog, id string, label func() string, other bool) core.Node {
	if !other && id == "java" {
		return w.javaFormatterSettingsView(cx, d)
	}
	tr := locales.For(cx)
	change := func(fn func(*codeStyleLanguage)) {
		d.codeStyle.Update(func(p codeStyleDraft) codeStyleDraft {
			target := &p.Global
			if p.ProjectScope {
				if !p.ProjectOverride {
					p.Project = cloneCodeStyle(p.Global)
					p.ProjectOverride = true
				}
				target = &p.Project
			}
			if other {
				fn(&target.Other)
			} else {
				languages := maps.Clone(normalizeCodeStyle(*target).Languages)
				language := normalizeCodeStyle(*target).Languages[id]
				fn(&language)
				languages[id] = language
				target.Languages = languages
			}
			if p.ProjectScope {
				p.ProjectOverride = !reflect.DeepEqual(p.Project, p.Global)
			}
			return p
		})
	}
	read := func() codeStyleLanguage {
		prefs := d.codeStyle.Get().prefs()
		if other {
			return prefs.Other
		}
		return prefs.language(id)
	}
	field := func(name string, title func() string, value func(codeStyleLanguage) int, update func(*codeStyleLanguage, int)) core.Node {
		return labeledField(170, settingsLabelWithColon(cx, title), settingsInteger(cx, "settings.codeStyle."+id+"."+name, title, 1, 32, func() int { return value(read()) }, func(value int) { change(func(p *codeStyleLanguage) { update(p, value) }) }, nil))
	}
	formatter := func() core.Node {
		if other || (id != "go" && id != "python") {
			return nil
		}
		values := []string{"", "gofmt", "gofumpt"}
		labels := []func() string{tr.SettingsCodeStyleFormatterInherited, tr.SettingsCodeStyleGofmt, tr.SettingsCodeStyleGofumpt}
		if id == "python" {
			values = []string{"", "ruff", "black"}
			labels = []func() string{tr.SettingsCodeStyleAuto, tr.SettingsCodeStyleRuff, tr.SettingsCodeStyleBlack}
		}
		return labeledField(170, settingsLabelWithColon(cx, tr.SettingsCodeStyleFormatter), w.welcomeSelect(cx, welcomePicker{
			id: "settings.codeStyle." + id + ".formatter", label: tr.SettingsCodeStyleFormatter, minWidth: 180, options: labels,
			selected: func() int { return max(0, slicesIndex(values, read().Formatter)) },
			choose:   func(index int) { change(func(p *codeStyleLanguage) { p.Formatter = values[index] }) },
		}))
	}
	var tsStyleSection []core.Node
	if !other && (id == "typescript" || id == "javascript") {
		readTS := func() workspace.TypeScriptCodeStyle {
			return workspace.NormalizeTypeScriptCodeStyle(d.codeStyle.Get().prefs().TypeScriptStyle)
		}
		changeTS := func(fn func(*workspace.TypeScriptCodeStyle)) {
			d.codeStyle.Update(func(p codeStyleDraft) codeStyleDraft {
				target := &p.Global
				if p.ProjectScope {
					if !p.ProjectOverride {
						p.Project = cloneCodeStyle(p.Global)
						p.ProjectOverride = true
					}
					target = &p.Project
				}
				ts := workspace.NormalizeTypeScriptCodeStyle(target.TypeScriptStyle)
				fn(&ts)
				target.TypeScriptStyle = ts
				if p.ProjectScope {
					p.ProjectOverride = !reflect.DeepEqual(p.Project, p.Global)
				}
				return p
			})
		}
		quoteValues := []string{"double", "single"}
		quoteLabels := []func() string{tr.SettingsTSCodeStyleQuoteDouble, tr.SettingsTSCodeStyleQuoteSingle}
		importPathValues := []string{"shortest", "relative", "non-relative"}
		importPathLabels := []func() string{tr.SettingsCodeStyleImportPathAuto, tr.SettingsCodeStyleImportPathRelative, tr.SettingsCodeStyleImportPathNonRelative}
		importEndingValues := []string{"auto", "minimal", "index", "js"}
		importEndingLabels := []func() string{tr.SettingsCodeStyleImportEndingAuto, tr.SettingsCodeStyleImportEndingMinimal, tr.SettingsCodeStyleImportEndingIndex, tr.SettingsCodeStyleImportEndingJS}
		tsStyleSection = []core.Node{
			settingsSectionTitle(cx, tr.SettingsTSCodeStyleSection),
			settingsCheckbox(cx, "settings.codeStyle."+id+".semicolons", tr.SettingsTSCodeStyleSemicolons,
				func() bool { return readTS().UseSemicolons },
				func(v bool) { changeTS(func(s *workspace.TypeScriptCodeStyle) { s.UseSemicolons = v }) }),
			labeledField(170, settingsLabelWithColon(cx, tr.SettingsTSCodeStyleQuoteStyle), w.welcomeSelect(cx, welcomePicker{
				id: "settings.codeStyle." + id + ".quoteStyle", label: tr.SettingsTSCodeStyleQuoteStyle, minWidth: 180, options: quoteLabels,
				selected: func() int { return max(0, slicesIndex(quoteValues, readTS().QuoteStyle)) },
				choose:   func(index int) { changeTS(func(s *workspace.TypeScriptCodeStyle) { s.QuoteStyle = quoteValues[index] }) },
			})),
			settingsCheckbox(cx, "settings.codeStyle."+id+".spacesBraces", tr.SettingsTSCodeStyleSpacesBraces,
				func() bool { return readTS().SpacesWithinBraces },
				func(v bool) { changeTS(func(s *workspace.TypeScriptCodeStyle) { s.SpacesWithinBraces = v }) }),
			settingsCheckbox(cx, "settings.codeStyle."+id+".spaceBeforeParen", tr.SettingsTSCodeStyleSpaceBeforeParen,
				func() bool { return readTS().SpaceBeforeFunctionParen },
				func(v bool) { changeTS(func(s *workspace.TypeScriptCodeStyle) { s.SpaceBeforeFunctionParen = v }) }),
			settingsCheckbox(cx, "settings.codeStyle."+id+".spaceAfterComma", tr.SettingsTSCodeStyleSpaceAfterComma,
				func() bool { return readTS().SpaceAfterComma },
				func(v bool) { changeTS(func(s *workspace.TypeScriptCodeStyle) { s.SpaceAfterComma = v }) }),
			settingsCheckbox(cx, "settings.codeStyle."+id+".spacesOperators", tr.SettingsTSCodeStyleSpacesOperators,
				func() bool { return readTS().SpacesAroundOperators },
				func(v bool) { changeTS(func(s *workspace.TypeScriptCodeStyle) { s.SpacesAroundOperators = v }) }),
			settingsSectionTitle(cx, tr.SettingsCodeStyleImports),
			labeledField(170, settingsLabelWithColon(cx, tr.SettingsCodeStyleImportPaths),
				core.View{Style: core.Style{Gap: 4, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, Children: []core.Node{
					w.welcomeSelect(cx, welcomePicker{
						id: "settings.codeStyle." + id + ".importPaths", label: tr.SettingsCodeStyleImportPaths, minWidth: 180, options: importPathLabels,
						selected: func() int { return max(0, slicesIndex(importPathValues, readTS().ImportModuleSpecifier)) },
						choose:   func(index int) { changeTS(func(s *workspace.TypeScriptCodeStyle) { s.ImportModuleSpecifier = importPathValues[index] }) },
					}),
					core.Text{ContentFunc: tr.SettingsCodeStyleImportPathsHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				}}),
			labeledField(170, settingsLabelWithColon(cx, tr.SettingsCodeStyleImportPathEnding), w.welcomeSelect(cx, welcomePicker{
				id: "settings.codeStyle." + id + ".importPathEnding", label: tr.SettingsCodeStyleImportPathEnding, minWidth: 180, options: importEndingLabels,
				selected: func() int { return max(0, slicesIndex(importEndingValues, readTS().ImportModuleSpecifierEnding)) },
				choose:   func(index int) { changeTS(func(s *workspace.TypeScriptCodeStyle) { s.ImportModuleSpecifierEnding = importEndingValues[index] }) },
			})),
			codeStyleGlobListEditor(cx, "settings.codeStyle."+id+".doNotAutoImport",
				tr.SettingsCodeStyleDoNotAutoImportFrom, tr.SettingsCodeStyleDoNotAutoImportFromHint, "**/index.ts",
				func() []string { return parseCodeStyleGlobs(readTS().AutoImportFileExclude) },
				func(globs []string) { changeTS(func(s *workspace.TypeScriptCodeStyle) { s.AutoImportFileExclude = formatCodeStyleGlobs(globs) }) }),
		}
	}
	pageNodes := []core.Node{
		settingsSectionTitle(cx, tr.SettingsCodeStyleTabsAndIndents),
		settingsCheckbox(cx, "settings.codeStyle."+id+".useTab", tr.SettingsCodeStyleUseTab, func() bool { return read().UseTab }, func(value bool) { change(func(p *codeStyleLanguage) { p.UseTab = value }) }),
		field("tabSize", tr.SettingsCodeStyleTabSize, func(p codeStyleLanguage) int { return p.TabSize }, func(p *codeStyleLanguage, value int) { p.TabSize = value }),
		field("indentSize", tr.SettingsCodeStyleIndent, func(p codeStyleLanguage) int { return p.IndentSize }, func(p *codeStyleLanguage, value int) { p.IndentSize = value }),
		field("continuationIndent", tr.SettingsCodeStyleContinuationIndent, func(p codeStyleLanguage) int { return p.ContinuationIndentSize }, func(p *codeStyleLanguage, value int) { p.ContinuationIndentSize = value }),
		field("hardWrap", tr.SettingsCodeStyleHardWrap, func(p codeStyleLanguage) int { return p.HardWrapAt }, func(p *codeStyleLanguage, value int) { p.HardWrapAt = value }),
		settingsCheckbox(cx, "settings.codeStyle."+id+".lineCommentAtFirstColumn", tr.SettingsCodeStyleLineCommentFirstColumn, func() bool { return read().LineCommentAtFirstColumn }, func(value bool) { change(func(p *codeStyleLanguage) { p.LineCommentAtFirstColumn = value }) }),
		settingsCheckbox(cx, "settings.codeStyle."+id+".lineCommentAddSpace", tr.SettingsCodeStyleLineCommentSpace, func() bool { return read().LineCommentAddSpace }, func(value bool) { change(func(p *codeStyleLanguage) { p.LineCommentAddSpace = value }) }),
		formatter(),
	}
	pageNodes = append(pageNodes, tsStyleSection...)
	return settingsPageWithHeader(codeStyleSettingsPageFor(id, other), settingsBreadcrumbWithActions(cx, codeStyleScopeButtons(cx, d), tr.EditorSettings, tr.SettingsCodeStyle, label),
		pageNodes...,
	)
}

func codeStyleSettingsPageFor(id string, other bool) string {
	if other {
		return codeStyleOtherFilesPage
	}
	return codeStyleLanguagePage(id)
}

func codeStyleInput(cx *core.Scope, id string, label func() string, value func() string, change func(string)) core.Node {
	return core.Input{TestID: id, LabelFunc: label, Value: value, OnChange: change, NoAutoCorrect: true,
		Style:     core.Style{Width: core.Pt(280), MaxWidth: core.Pct(100), Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
		StyleFunc: func() core.Style { return settingsFieldStyle(cx) }}
}

func slicesIndex(values []string, value string) int {
	for i, candidate := range values {
		if candidate == value {
			return i
		}
	}
	return 0
}

func (w *workbench) codeStyleReset(d *settingsDialog) settingsReset {
	return settingsReset{pending: func() bool { return d.codeStyle.Get().dirty(d.savedCodeStyle) }, discard: func() {
		saved := d.savedCodeStyle
		saved.Global = cloneCodeStyle(saved.Global)
		saved.Project = cloneCodeStyle(saved.Project)
		d.codeStyle.Set(saved)
	}}
}
