package workbench

import (
	"maps"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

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
	tr := locales.For(cx)
	state := d.codeStyle
	changeScope := func(project bool) {
		state.Update(func(p codeStyleDraft) codeStyleDraft {
			p.ProjectScope = project
			return p
		})
	}
	scope := func() core.Node {
		if d.projectRoot == "" {
			return nil
		}
		return settingsScopeButtons(cx, "settings.codeStyle", func() bool { return state.Get().ProjectScope }, changeScope)
	}
	return settingsPageWithHeader("settings.codeStyle", settingsBreadcrumbWithActions(cx, scope(), tr.EditorSettings, tr.SettingsCodeStyle),
		settingsSectionTitle(cx, tr.SettingsCodeStyleScheme),
		core.Text{ContentFunc: tr.SettingsCodeStyleSchemeHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		settingsSectionTitle(cx, tr.SettingsCodeStylePages),
		core.Text{ContentFunc: tr.SettingsCodeStylePagesHint, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
	)
}

func (w *workbench) codeStyleGeneralSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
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
	return settingsPageWithHeader("settings.codeStyle.general", settingsBreadcrumbWithActions(cx, codeStyleScopeButtons(cx, d), tr.EditorSettings, tr.SettingsCodeStyle, tr.GeneralSettings),
		picker("lineSeparator", tr.SettingsCodeStyleLineSeparator, lineLabels, lineValues, func(p codeStyleGeneralPreferences) string { return p.LineSeparator }, func(value string) { change(func(p *codeStyleGeneralPreferences) { p.LineSeparator = value }) }),
		labeledField(142, settingsLabelWithColon(cx, tr.SettingsCodeStyleHardWrap), settingsInteger(cx, "settings.codeStyle.general.hardWrap", tr.SettingsCodeStyleHardWrap, 20, 500, func() int { return read().HardWrapAt }, func(value int) { change(func(p *codeStyleGeneralPreferences) { p.HardWrapAt = value }) }, nil)),
		labeledField(142, settingsLabelWithColon(cx, tr.SettingsCodeStyleVisualGuides), codeStyleInput(cx, "settings.codeStyle.general.visualGuides", tr.SettingsCodeStyleVisualGuides, func() string { return read().VisualGuides }, func(value string) { change(func(p *codeStyleGeneralPreferences) { p.VisualGuides = value }) })),
		settingsCheckboxHint(cx, settingsCheckbox(cx, "settings.codeStyle.general.detectIndents", tr.SettingsCodeStyleDetectIndents, func() bool { return read().DetectIndents }, func(value bool) { change(func(p *codeStyleGeneralPreferences) { p.DetectIndents = value }) }), tr.SettingsCodeStyleDetectIndentsHint),
		settingsCheckboxHint(cx, settingsCheckbox(cx, "settings.codeStyle.general.editorConfig", tr.SettingsCodeStyleEditorConfig, func() bool { return read().EditorConfig }, func(value bool) { change(func(p *codeStyleGeneralPreferences) { p.EditorConfig = value }) }), tr.SettingsCodeStyleEditorConfigHint),
	)
}

func codeStyleScopeButtons(cx *core.Scope, d *settingsDialog) core.Node {
	if d.projectRoot == "" {
		return nil
	}
	return settingsScopeButtons(cx, "settings.codeStyle", func() bool { return d.codeStyle.Get().ProjectScope }, func(project bool) {
		d.codeStyle.Update(func(p codeStyleDraft) codeStyleDraft { p.ProjectScope = project; return p })
	})
}

func (w *workbench) codeStyleFormatterSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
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
	field := func(id string, label func() string, value func(codeStyleFormatterPreferences) string, update func(string)) core.Node {
		return labeledField(142, settingsLabelWithColon(cx, label), codeStyleInput(cx, "settings.codeStyle.formatter."+id, label, func() string { return value(read()) }, update))
	}
	return settingsPageWithHeader("settings.codeStyle.formatter", settingsBreadcrumbWithActions(cx, codeStyleScopeButtons(cx, d), tr.EditorSettings, tr.SettingsCodeStyle, tr.SettingsCodeStyleFormatter),
		field("doNotFormat", tr.SettingsCodeStyleDoNotFormat, func(p codeStyleFormatterPreferences) string { return p.DoNotFormat }, func(value string) { change(func(p *codeStyleFormatterPreferences) { p.DoNotFormat = value }) }),
		settingsCheckbox(cx, "settings.codeStyle.formatter.tagsEnabled", tr.SettingsCodeStyleFormatterTags, func() bool { return read().TagsEnabled }, func(value bool) { change(func(p *codeStyleFormatterPreferences) { p.TagsEnabled = value }) }),
		field("offTag", tr.SettingsCodeStyleFormatterOff, func(p codeStyleFormatterPreferences) string { return p.OffTag }, func(value string) { change(func(p *codeStyleFormatterPreferences) { p.OffTag = value }) }),
		field("onTag", tr.SettingsCodeStyleFormatterOn, func(p codeStyleFormatterPreferences) string { return p.OnTag }, func(value string) { change(func(p *codeStyleFormatterPreferences) { p.OnTag = value }) }),
		field("tagsRegexp", tr.SettingsCodeStyleFormatterRegexp, func(p codeStyleFormatterPreferences) string { return p.TagsRegexp }, func(value string) { change(func(p *codeStyleFormatterPreferences) { p.TagsRegexp = value }) }),
	)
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
