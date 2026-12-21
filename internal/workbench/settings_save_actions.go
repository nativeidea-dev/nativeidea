package workbench

import (
	"context"
	"encoding/json"
	"maps"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const saveActionsSettingsPage = "tools.actionsOnSave"

type saveActionPreferences struct {
	Reformat, OrganizeImports, Cleanup, RearrangeCode bool
	Projects                                          map[string]saveActionValues `json:",omitempty"`
	ProjectScope                                      bool                        `json:"-"`
}

type saveActionValues struct {
	Reformat, OrganizeImports, Cleanup, RearrangeCode bool
}

func (v *saveActionValues) UnmarshalJSON(data []byte) error {
	var stored struct {
		Reformat        *bool
		ReformatGo      *bool
		OrganizeImports bool
		Cleanup         bool
		RearrangeCode   bool
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		return err
	}
	v.Reformat = stored.Reformat != nil && *stored.Reformat
	if stored.Reformat == nil && stored.ReformatGo != nil {
		v.Reformat = *stored.ReformatGo
	}
	v.OrganizeImports = stored.OrganizeImports
	v.Cleanup = stored.Cleanup
	v.RearrangeCode = stored.RearrangeCode
	return nil
}

func (p *saveActionPreferences) UnmarshalJSON(data []byte) error {
	var stored struct {
		Reformat        *bool
		ReformatGo      *bool
		OrganizeImports bool
		Cleanup         bool
		RearrangeCode   bool
		Projects        map[string]saveActionValues
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		return err
	}
	p.Reformat = stored.Reformat != nil && *stored.Reformat
	if stored.Reformat == nil && stored.ReformatGo != nil {
		p.Reformat = *stored.ReformatGo
	}
	p.OrganizeImports = stored.OrganizeImports
	p.Cleanup = stored.Cleanup
	p.RearrangeCode = stored.RearrangeCode
	p.Projects = stored.Projects
	return nil
}

func (p saveActionPreferences) globalValues() saveActionValues {
	return saveActionValues{Reformat: p.Reformat, OrganizeImports: p.OrganizeImports, Cleanup: p.Cleanup, RearrangeCode: p.RearrangeCode}
}

func (p saveActionPreferences) values(root string) saveActionValues {
	if project, ok := p.Projects[root]; root != "" && ok {
		return project
	}
	return p.globalValues()
}

func (p saveActionPreferences) valuesForScope(root string, projectScope bool) saveActionValues {
	if projectScope && root != "" {
		return p.values(root)
	}
	return p.globalValues()
}

func (p *saveActionPreferences) setValues(root string, projectScope bool, values saveActionValues) {
	if projectScope && root != "" {
		p.Projects = maps.Clone(p.Projects)
		if p.Projects == nil {
			p.Projects = make(map[string]saveActionValues)
		}
		p.Projects[root] = values
		return
	}
	p.Reformat, p.OrganizeImports, p.Cleanup, p.RearrangeCode = values.Reformat, values.OrganizeImports, values.Cleanup, values.RearrangeCode
}

func (p saveActionPreferences) clone() saveActionPreferences {
	p.Projects = maps.Clone(p.Projects)
	return p
}

func (o editorGeneralOverrides) legacyReformatOnSave() (bool, bool) {
	for _, key := range []string{"ReformatOnSave", "ReformatGo"} {
		data, ok := o[key]
		if !ok {
			continue
		}
		var value bool
		if err := json.Unmarshal(data, &value); err == nil {
			return value, true
		}
	}
	return false, false
}

func saveActionPreferencesEqual(a, b saveActionPreferences) bool {
	return a.Reformat == b.Reformat && a.OrganizeImports == b.OrganizeImports && a.Cleanup == b.Cleanup &&
		a.RearrangeCode == b.RearrangeCode && reflect.DeepEqual(a.Projects, b.Projects)
}

func saveActionDraftEqual(a, b saveActionPreferences) bool {
	return a.ProjectScope == b.ProjectScope && saveActionPreferencesEqual(a, b)
}

func (w *workbench) storedSaveActionPreferences() saveActionPreferences {
	prefs := w.saveActionPreferences.Get().clone()
	if !prefs.Reformat && !prefs.OrganizeImports && !prefs.Cleanup && !prefs.RearrangeCode && len(prefs.Projects) == 0 {
		if _, stored := w.cx.Storage().GetItem("saveActionPreferences"); !stored || w.saveActionPreferences.Err() != nil {
			prefs.Reformat = w.editorGeneralPreferences.Get().ReformatOnSave
		}
	}
	for root, overrides := range w.editorGeneralProjects.Get() {
		if _, exists := prefs.Projects[root]; exists {
			continue
		}
		if reformat, exists := overrides.legacyReformatOnSave(); exists {
			project := prefs.globalValues()
			project.Reformat = reformat
			prefs.setValues(root, true, project)
		}
	}
	return prefs
}

func saveActionReformatReset(d *settingsDialog) settingsReset {
	root := d.projectRoot
	projectScope := d.editorGeneral.Get().projectScope
	return settingsReset{
		pending: func() bool {
			return d.saveActions.Get().valuesForScope(root, projectScope).Reformat != d.savedSaveActions.valuesForScope(root, projectScope).Reformat
		},
		discard: func() {
			d.saveActions.Update(func(current saveActionPreferences) saveActionPreferences {
				values := current.valuesForScope(root, projectScope)
				values.Reformat = d.savedSaveActions.valuesForScope(root, projectScope).Reformat
				current.setValues(root, projectScope, values)
				return current
			})
		},
	}
}

func (w *workbench) saveActionPreferencesDraft(root string) saveActionPreferences {
	prefs := w.storedSaveActionPreferences()
	prefs.ProjectScope = root != ""
	return prefs
}

func (w *workbench) effectiveSaveActionValues(root string) saveActionValues {
	return w.storedSaveActionPreferences().values(root)
}

func (w *workbench) applySaveActionPreferences(d *settingsDialog) error {
	next := d.saveActions.Get().clone()
	if err := w.saveActionPreferences.Set(next); err != nil {
		return err
	}
	next.ProjectScope = d.saveActions.Get().ProjectScope
	d.savedSaveActions = next
	d.saveActions.Set(next)
	return nil
}

func saveActionsSettingsView(cx *core.Scope, draft *core.Signal[saveActionPreferences], root string) core.Node {
	tr := locales.For(cx)
	activationWidth := core.NewSignal[core.Points](cx, 168)
	values := func() saveActionValues { prefs := draft.Get(); return prefs.valuesForScope(root, prefs.ProjectScope) }
	change := func(update func(*saveActionValues)) {
		draft.Update(func(p saveActionPreferences) saveActionPreferences {
			current := p.valuesForScope(root, p.ProjectScope)
			update(&current)
			p.setValues(root, p.ProjectScope, current)
			return p
		})
	}
	cell := func(label func() string) core.Node {
		return core.Text{ContentFunc: label, Style: core.Style{FontSize: labelSize, FontWeight: core.FontWeightNormal,
			Color: role(cx, "textMuted")(), Padding: core.Symmetric(0, 8), Height: core.Pt(32)}}
	}
	rowNode := func(id string, action, activation core.Node) core.Node {
		return base.TableRow{TestID: id,
			Style: row.Merge(core.Style{Width: core.Pct(100), MinWidth: core.Pt(0), Padding: core.Symmetric(4, 0)}),
			Children: []core.Node{
				base.TableCell{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Padding: core.Symmetric(0, 8)}, Children: []core.Node{action}},
				base.TableCell{StyleFunc: func() core.Style {
					return core.Style{Width: core.Pt(activationWidth.Get()), MinHeight: core.Pt(32),
						AlignSelf: core.AlignStart, FlexShrink: core.NoShrink, Padding: core.Symmetric(0, 8)}
				}, Children: []core.Node{activation}},
			}}
	}
	toggle := func(id string, label, hint func() string, field func(*saveActionValues) *bool) core.Node {
		checked := func() bool { p := values(); return *field(&p) }
		check := welcomeCheckbox(cx, "settings.saveActions."+id, label, checked, func(value bool) {
			change(func(p *saveActionValues) { *field(p) = value })
		})
		return rowNode("settings.saveActions.row."+id, settingsCheckboxHint(cx, check, hint),
			core.Show{When: checked, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: tr.SettingsSaveActivation, Style: core.Style{FontSize: labelSize, Padding: core.Edges{Top: 2}},
					StyleFunc: ui.Colored(role(cx, "textMuted"))}
			}})
	}
	var scope core.Node
	if root != "" {
		scope = settingsScopeButtons(cx, "settings.saveActions", func() bool { return draft.Get().ProjectScope }, func(project bool) {
			draft.Update(func(p saveActionPreferences) saveActionPreferences { p.ProjectScope = project; return p })
		})
	}
	link := base.Button{TestID: "settings.saveActions.editorGeneral", Role: core.RoleLink,
		LabelFunc: func() string { return tr.EditorSettings() + " › " + tr.GeneralSettings() },
		OnPress: func(core.PressEvent) {
			if history := settingsNavigation.Use(cx); history != nil {
				history.selectPage(editorGeneralSettingsPage)
			}
		}, Style: core.Style{MinHeight: core.Pt(20)},
		StyleFunc: func() core.Style {
			return core.Style{Color: role(cx, "link")(), Hover: &core.Style{Color: role(cx, "strong")()}}
		},
		Children: []core.Node{core.Text{ContentFunc: func() string { return tr.EditorSettings() + " › " + tr.GeneralSettings() }}}}
	note := core.View{TestID: "settings.saveActions.note", Style: row.Merge(core.Style{Gap: 2, Wrap: core.Wrap, AlignItems: core.AlignCenter}), Children: []core.Node{
		core.Text{ContentFunc: tr.SettingsSaveActionsNote, Style: core.Style{MaxWidth: core.Pct(100), MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)}},
		link, core.Text{Content: "."},
	}}
	header := base.TableRow{TestID: "settings.saveActions.header",
		Style:     row.Merge(core.Style{Width: core.Pct(100), MinWidth: core.Pt(0), Borders: core.Edges{Bottom: 1}}),
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
		Children: []core.Node{
			base.TableHead{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Height: core.Pt(32), Background: role(cx, "field")()}, Children: []core.Node{cell(tr.SettingsSaveAction)}},
			base.TableHead{StyleFunc: func() core.Style {
				return core.Style{Width: core.Pt(activationWidth.Get()), FlexShrink: core.NoShrink,
					Height: core.Pt(32), Background: role(cx, "field")()}
			}, Children: []core.Node{cell(tr.SettingsActivatedOn)}},
		},
	}
	table := core.View{TestID: "settings.saveActions.table", Role: core.RoleTable, LabelFunc: tr.SettingsActionsOnSave,
		Style:     core.Style{Width: core.Pct(100), BorderWidth: 1, CornerRadius: 4, Overflow: core.Hidden},
		StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "fieldBorder")()} },
		Children: []core.Node{
			base.TableHeader{Children: []core.Node{header}},
			base.TableBody{Children: []core.Node{
				toggle("reformat", tr.SettingsReformatOnSave, tr.SettingsReformatOnSaveHint, func(p *saveActionValues) *bool { return &p.Reformat }),
				toggle("imports", tr.SettingsOptimizeImports, tr.SettingsOptimizeImportsHint, func(p *saveActionValues) *bool { return &p.OrganizeImports }),
				toggle("rearrange", tr.SettingsRearrangeOnSave, tr.SettingsRearrangeOnSaveHint, func(p *saveActionValues) *bool { return &p.RearrangeCode }),
				toggle("cleanup", tr.SettingsCleanupOnSave, tr.SettingsCleanupOnSaveHint, func(p *saveActionValues) *bool { return &p.Cleanup }),
			}},
		},
	}
	tableBox := core.View{Style: core.Style{Width: core.Pct(100)}, OnLayout: func(bounds core.Bounds) {
		width := core.Points(168)
		if bounds.Size.Width < 560 {
			width = 120
		}
		activationWidth.Set(width)
	}, Children: []core.Node{table}}
	content := core.View{Style: core.Style{Direction: core.Column, Gap: 12, Width: core.Pct(100)}, Children: []core.Node{tableBox, note}}
	return settingsPageWithHeader("settings.saveActions", settingsBreadcrumbWithActions(cx, scope, tr.ToolsMenu, tr.SettingsActionsOnSave), content)
}

func (w *workbench) prepareSaveText(b *buffer) func(string) string {
	root := ""
	if tree := w.project.Get(); tree != nil {
		root = tree.root.Path
	}
	values := w.effectiveSaveActionValues(root)
	if b.disk == nil || b.disk.Kind != workspace.TextFile {
		return nil
	}
	path, tree := b.path.Get(), w.project.Get()
	codeStyle := w.effectiveCodeStyle()
	language := editorLanguage(b.fileType)
	if !codeStylePathAllowed(path, codeStyle.Formatter) {
		return nil
	}
	if language != "go" {
		baseFn := w.prepareFormatSavePipeline(tree, b, values, codeStyle)
		if !values.RearrangeCode {
			return baseFn
		}
		return func(text string) string {
			if baseFn != nil {
				text = baseFn(text)
			}
			if !formatterMarkersDisable(text, codeStyle.Formatter) {
				text = workspace.RearrangeCode(path, language, text)
			}
			return text
		}
	}
	if values == (saveActionValues{}) {
		return nil
	}
	if b.isReadOnly() {
		return nil
	}
	strict := w.goFormatterStrict()
	rawLang := b.fileType
	version := b.version.Get()
	var pluginFormatters []pluginFormattingProvider
	var goFormatOpts workspace.FormatOptions
	var goToolsOwner context.Context
	if values.Reformat && tree != nil && tree.trusted.Get() && tree.tools != nil && b.input == nil {
		pluginFormatters = w.matchingPluginFormattingProviders(rawLang)
		if len(pluginFormatters) > 0 {
			goFormatOpts = w.buildFormatOptions(tree, path, language, codeStyle, w.effectivePythonRuffPreferences(root), w.effectivePythonBlackPreferences(root))
			goToolsOwner = tree.tools
		}
	}
	var organize func(string) string
	if tree != nil && tree.tools != nil && filepath.IsLocal(path) &&
		(values.OrganizeImports || values.Cleanup) && b.disk != nil && !b.isReadOnly() && b.input == nil && language == "go" {
		session, snapshot, owner := w.startGoSession(tree), w.goDocuments(tree), tree.tools
		organize = func(text string) string {
			ctx, cancel := context.WithTimeout(owner, 4*time.Second)
			defer cancel()
			client, err := session.wait(ctx)
			if err != nil || snapshot.sync(ctx, client) != nil {
				return text
			}
			var edits []workspace.TextEdit
			if values.OrganizeImports {
				edits = append(edits, client.SourceActionEdits(ctx, path, text, "source.organizeImports")...)
			}
			if values.Cleanup {
				edits = append(edits, client.SourceActionEdits(ctx, path, text, "source.fixAll")...)
			}
			if len(edits) != 0 {
				if changed, err := workspace.ApplyTextEdits(text, edits); err == nil {
					return changed
				}
			}
			return text
		}
	}
	return func(text string) string {
		if organize != nil {
			text = organize(text)
		}
		if values.RearrangeCode && !formatterMarkersDisable(text, codeStyle.Formatter) {
			text = workspace.RearrangeCode(path, language, text)
		}
		if values.Reformat && language == "go" && !formatterMarkersDisable(text, codeStyle.Formatter) {
			if len(pluginFormatters) > 0 && goToolsOwner != nil {
				ctx, cancel := context.WithTimeout(goToolsOwner, 8*time.Second)
				defer cancel()
				stale := func() bool {
					return goToolsOwner.Err() != nil || w.disposed || w.project.Get() != tree || b.isReadOnly() || b.version.Get() != version
				}
				fmtReq := pluginapi.FormattingProviderRequest{
					Path:         filepath.ToSlash(path),
					LanguageID:   rawLang,
					Version:      version,
					Text:         text,
					TabSize:      goFormatOpts.TabSize,
					InsertSpaces: goFormatOpts.InsertSpaces,
				}
				_, after, handled, err := invokePluginFormattingProviders(ctx, w.cx, false, stale, pluginFormatters, fmtReq)
				if handled {
					if err == nil {
						return after
					}
					return text
				}
			}
			if formatted, err := workspace.FormatGoSource(text, strict); err == nil {
				return formatted
			}
		}
		return text
	}
}

func codeStylePathAllowed(path string, formatter codeStyleFormatterPreferences) bool {
	patterns := strings.FieldsFunc(formatter.DoNotFormat, func(r rune) bool { return r == ';' || r == ',' || r == '\n' })
	base := filepath.Base(path)
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}
		matched, _ := filepath.Match(pattern, base)
		if matched || strings.Contains(path, strings.TrimPrefix(pattern, "**/")) {
			return false
		}
	}
	return true
}

func formatterMarkersDisable(text string, formatter codeStyleFormatterPreferences) bool {
	if !formatter.TagsEnabled {
		return false
	}
	type markerEvent struct {
		pos     int
		disable bool
	}
	resolveEvents := func(events []markerEvent) bool {
		if len(events) == 0 {
			return false
		}
		slices.SortFunc(events, func(a, b markerEvent) int {
			if a.pos != b.pos {
				return a.pos - b.pos
			}
			// If off and on somehow match at the same index, treat off as taking precedence.
			if a.disable != b.disable {
				if a.disable {
					return -1
				}
				return 1
			}
			return 0
		})
		disabled := false
		for _, ev := range events {
			disabled = ev.disable
		}
		return disabled
	}
	if formatter.UseRegexp {
		offExpr, onExpr := strings.TrimSpace(formatter.OffTag), strings.TrimSpace(formatter.OnTag)
		if offExpr != "" {
			if offRe, err := regexp.Compile(offExpr); err == nil {
				var events []markerEvent
				for _, loc := range offRe.FindAllStringIndex(text, -1) {
					events = append(events, markerEvent{pos: loc[0], disable: true})
				}
				if len(events) == 0 {
					return false
				}
				if onExpr == "" {
					return true
				}
				if onRe, err := regexp.Compile(onExpr); err == nil {
					for _, loc := range onRe.FindAllStringIndex(text, -1) {
						events = append(events, markerEvent{pos: loc[0], disable: false})
					}
					return resolveEvents(events)
				}
				return true
			}
		}
	}
	if expression := strings.TrimSpace(formatter.TagsRegexp); expression != "" {
		if pattern, err := regexp.Compile(expression); err == nil {
			disabled, found := false, false
			for _, match := range pattern.FindAllStringSubmatch(text, -1) {
				marker := strings.ToLower(match[0])
				if len(match) > 1 {
					marker = strings.ToLower(strings.TrimSpace(match[1]))
				}
				switch {
				case marker == "off" || strings.Contains(marker, "off"):
					disabled, found = true, true
				case marker == "on" || strings.Contains(marker, "on"):
					disabled, found = false, true
				}
			}
			if found {
				return disabled
			}
		}
	}
	off, on := strings.TrimSpace(formatter.OffTag), strings.TrimSpace(formatter.OnTag)
	if off == "" {
		return false
	}
	var events []markerEvent
	for pos := 0; pos < len(text); {
		idx := strings.Index(text[pos:], off)
		if idx < 0 {
			break
		}
		events = append(events, markerEvent{pos: pos + idx, disable: true})
		pos += idx + len(off)
	}
	if len(events) == 0 {
		return false
	}
	if on == "" {
		return true
	}
	for pos := 0; pos < len(text); {
		idx := strings.Index(text[pos:], on)
		if idx < 0 {
			break
		}
		events = append(events, markerEvent{pos: pos + idx, disable: false})
		pos += idx + len(on)
	}
	return resolveEvents(events)
}
