package workbench

import (
	"maps"
	"reflect"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) effectiveJavaFormatOptions(root string) workspace.JavaFormatOptions {
	prefs := cloneCodeStyle(w.codeStylePreferences.Get())
	if root != "" {
		if project, ok := w.codeStyleProjects.Get()[root]; ok {
			prefs = cloneCodeStyle(project)
		}
	}
	return mergedJavaFormatOptions(prefs.language("java"), prefs.JavaFormatter)
}

func mergedJavaFormatOptions(lang codeStyleLanguage, fmtOpts workspace.JavaFormatOptions) workspace.JavaFormatOptions {
	fmtOpts = workspace.NormalizeJavaFormatOptions(fmtOpts)
	fmtOpts.UseTab = lang.UseTab
	fmtOpts.TabSize = lang.TabSize
	fmtOpts.IndentSize = lang.IndentSize
	fmtOpts.ContinuationIndentSize = lang.ContinuationIndentSize
	fmtOpts.HardWrapAt = lang.HardWrapAt
	return workspace.NormalizeJavaFormatOptions(fmtOpts)
}

func (w *workbench) javaFormatterSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	changeLang := func(fn func(*codeStyleLanguage)) {
		d.codeStyle.Update(func(p codeStyleDraft) codeStyleDraft {
			target := &p.Global
			if p.ProjectScope {
				if !p.ProjectOverride {
					p.Project = cloneCodeStyle(p.Global)
					p.ProjectOverride = true
				}
				target = &p.Project
			}
			normalized := normalizeCodeStyle(*target)
			languages := maps.Clone(normalized.Languages)
			lang := languages["java"]
			fn(&lang)
			languages["java"] = lang
			target.Languages = languages
			target.JavaFormatter = mergedJavaFormatOptions(lang, target.JavaFormatter)
			if p.ProjectScope {
				p.ProjectOverride = !reflect.DeepEqual(p.Project, p.Global)
			}
			return p
		})
	}
	changeFmt := func(fn func(*workspace.JavaFormatOptions)) {
		d.codeStyle.Update(func(p codeStyleDraft) codeStyleDraft {
			target := &p.Global
			if p.ProjectScope {
				if !p.ProjectOverride {
					p.Project = cloneCodeStyle(p.Global)
					p.ProjectOverride = true
				}
				target = &p.Project
			}
			opts := workspace.NormalizeJavaFormatOptions(target.JavaFormatter)
			fn(&opts)
			target.JavaFormatter = workspace.NormalizeJavaFormatOptions(opts)
			if p.ProjectScope {
				p.ProjectOverride = !reflect.DeepEqual(p.Project, p.Global)
			}
			return p
		})
	}

	readLang := func() codeStyleLanguage { return d.codeStyle.Get().prefs().language("java") }
	readFmt := func() workspace.JavaFormatOptions {
		prefs := d.codeStyle.Get().prefs()
		return mergedJavaFormatOptions(prefs.language("java"), prefs.JavaFormatter)
	}

	intField := func(id string, title func() string, minVal, maxVal int, get func() int, set func(int)) core.Node {
		return labeledField(210, settingsLabelWithColon(cx, title),
			settingsInteger(cx, "settings.codeStyle.java."+id, title, minVal, maxVal, get, set, nil))
	}

	formatterValues := []string{"builtin", "google-java-format"}
	formatterLabels := []func() string{tr.SettingsJavaFormatterBuiltin, tr.SettingsJavaFormatterGoogleJavaFormat}
	formatterPicker := labeledField(210, settingsLabelWithColon(cx, tr.SettingsJavaFormatterEngine),
		w.welcomeSelect(cx, welcomePicker{
			id: "settings.codeStyle.java.formatterMode", label: tr.SettingsJavaFormatterEngine, minWidth: 220,
			options:  formatterLabels,
			selected: func() int { return max(0, slicesIndex(formatterValues, readFmt().FormatterMode)) },
			choose:   func(index int) { changeFmt(func(o *workspace.JavaFormatOptions) { o.FormatterMode = formatterValues[index] }) },
		}))

	googleStyleValues := []string{"google", "aosp"}
	googleStyleLabels := []func() string{tr.SettingsJavaFormatterGoogleStyleDefault, tr.SettingsJavaFormatterGoogleStyleAOSP}
	googleStylePicker := labeledField(210, settingsLabelWithColon(cx, tr.SettingsJavaFormatterGoogleStyle),
		w.welcomeSelect(cx, welcomePicker{
			id: "settings.codeStyle.java.googleStyle", label: tr.SettingsJavaFormatterGoogleStyle, minWidth: 220,
			options:  googleStyleLabels,
			selected: func() int { return max(0, slicesIndex(googleStyleValues, readFmt().GoogleJavaFormatStyle)) },
			choose:   func(index int) { changeFmt(func(o *workspace.JavaFormatOptions) { o.GoogleJavaFormatStyle = googleStyleValues[index] }) },
		}))

	externalPathInput := core.Input{
		TestID: "settings.codeStyle.java.externalPath", LabelFunc: tr.SettingsJavaFormatterExternalPath,
		PlaceholderFunc: tr.SettingsJavaFormatterExternalPathHint,
		Value:           func() string { return readFmt().ExternalFormatterPath },
		OnChange:        func(val string) { changeFmt(func(o *workspace.JavaFormatOptions) { o.ExternalFormatterPath = val }) },
		NoAutoCorrect:   true,
		Style:           core.Style{Width: core.Pt(240), MaxWidth: core.Pct(100), Height: core.Pt(28), FontFamily: codeFont, Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4},
		StyleFunc:       func() core.Style { return settingsFieldStyle(cx) },
	}
	externalPathBrowse := iconButton(cx, "settings.codeStyle.java.externalPath.browse", tr.SettingsJavaFormatterChooseExecutable, icons.Folder, 28, func() {
		cx.PickFiles(core.PickFilesOptions{Title: tr.SettingsJavaFormatterChooseExecutable(), Start: readFmt().ExternalFormatterPath}, func(files []core.File, err error) {
			if err == nil && len(files) == 1 {
				changeFmt(func(o *workspace.JavaFormatOptions) { o.ExternalFormatterPath = files[0].Path })
			}
		})
	})
	externalSection := core.View{
		Style: core.Style{Gap: 8},
		StyleFunc: func() core.Style {
			if readFmt().FormatterMode != "google-java-format" {
				return core.Style{Display: core.DisplayNone}
			}
			return core.Style{}
		},
		Children: []core.Node{
			googleStylePicker,
			labeledField(210, settingsLabelWithColon(cx, tr.SettingsJavaFormatterExternalPath), externalPathInput, externalPathBrowse),
		},
	}

	braceValues := []string{"end_of_line", "next_line", "next_line_shifted"}
	braceLabels := []func() string{
		tr.SettingsJavaFormatterBraceEndOfLine,
		tr.SettingsJavaFormatterBraceNextLine,
		tr.SettingsJavaFormatterBraceNextLineShifted,
	}
	bracePicker := labeledField(210, settingsLabelWithColon(cx, tr.SettingsJavaFormatterBraceStyle),
		w.welcomeSelect(cx, welcomePicker{
			id: "settings.codeStyle.java.braceStyle", label: tr.SettingsJavaFormatterBraceStyle, minWidth: 220,
			options:  braceLabels,
			selected: func() int { return max(0, slicesIndex(braceValues, readFmt().BraceStyle)) },
			choose:   func(index int) { changeFmt(func(o *workspace.JavaFormatOptions) { o.BraceStyle = braceValues[index] }) },
		}))

	importLayoutValues := []string{"intellij", "google", "alphabetical"}
	importLayoutLabels := []func() string{
		tr.SettingsJavaFormatterImportLayoutIntelliJ,
		tr.SettingsJavaFormatterImportLayoutGoogle,
		tr.SettingsJavaFormatterImportLayoutAlpha,
	}
	importLayoutPicker := labeledField(210, settingsLabelWithColon(cx, tr.SettingsJavaFormatterImportLayout),
		w.welcomeSelect(cx, welcomePicker{
			id: "settings.codeStyle.java.importLayout", label: tr.SettingsJavaFormatterImportLayout, minWidth: 280,
			options:  importLayoutLabels,
			selected: func() int { return max(0, slicesIndex(importLayoutValues, readFmt().ImportLayout)) },
			choose:   func(index int) { changeFmt(func(o *workspace.JavaFormatOptions) { o.ImportLayout = importLayoutValues[index] }) },
		}))

	preview := core.View{
		TestID: "settings.codeStyle.java.preview.box",
		Style: core.Style{
			Width: core.Pct(100), MaxWidth: core.Pt(660),
			Padding: core.All(10), CornerRadius: 6, BorderWidth: 1,
		},
		StyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Background: p.Surface, BorderColor: p.Border}
		},
		Children: []core.Node{
			core.Text{
				TestID:      "settings.codeStyle.java.preview",
				ContentFunc: func() string { return workspace.FormatJavaPreview(readFmt()) },
				Style:       core.Style{FontFamily: codeFont, FontSize: labelSize, LineHeight: 17},
				StyleFunc:   ui.Colored(role(cx, "strong")),
			},
		},
	}

	return settingsPageWithHeader(
		codeStyleLanguagePage("java"),
		settingsBreadcrumbWithActions(cx, codeStyleScopeButtons(cx, d), tr.EditorSettings, tr.SettingsCodeStyle, tr.SettingsCodeStyleJava),
		settingsSectionTitle(cx, tr.SettingsJavaFormatterEngine),
		formatterPicker,
		externalSection,
		settingsSectionTitle(cx, tr.SettingsCodeStyleTabsAndIndents),
		settingsCheckbox(cx, "settings.codeStyle.java.useTab", tr.SettingsCodeStyleUseTab,
			func() bool { return readLang().UseTab },
			func(value bool) { changeLang(func(p *codeStyleLanguage) { p.UseTab = value }) }),
		intField("tabSize", tr.SettingsCodeStyleTabSize, 1, 32,
			func() int { return readLang().TabSize },
			func(v int) { changeLang(func(p *codeStyleLanguage) { p.TabSize = v }) }),
		intField("indentSize", tr.SettingsCodeStyleIndent, 1, 32,
			func() int { return readLang().IndentSize },
			func(v int) { changeLang(func(p *codeStyleLanguage) { p.IndentSize = v }) }),
		intField("continuationIndent", tr.SettingsCodeStyleContinuationIndent, 1, 32,
			func() int { return readLang().ContinuationIndentSize },
			func(v int) { changeLang(func(p *codeStyleLanguage) { p.ContinuationIndentSize = v }) }),
		intField("hardWrap", tr.SettingsCodeStyleHardWrap, 20, 500,
			func() int { return readLang().HardWrapAt },
			func(v int) { changeLang(func(p *codeStyleLanguage) { p.HardWrapAt = v }) }),
		settingsSectionTitle(cx, tr.SettingsJavaFormatterBraces),
		bracePicker,
		settingsCheckbox(cx, "settings.codeStyle.java.keepSimpleBlocks", tr.SettingsJavaFormatterKeepSimpleBlocks,
			func() bool { return readFmt().KeepSimpleBlocksInOneLine },
			func(v bool) { changeFmt(func(o *workspace.JavaFormatOptions) { o.KeepSimpleBlocksInOneLine = v }) }),
		settingsSectionTitle(cx, tr.SettingsJavaFormatterBlankLines),
		intField("blankAfterPackage", tr.SettingsJavaFormatterBlankAfterPackage, 0, 10,
			func() int { return readFmt().BlankLinesAfterPackage },
			func(v int) { changeFmt(func(o *workspace.JavaFormatOptions) { o.BlankLinesAfterPackage = v }) }),
		intField("blankAfterImports", tr.SettingsJavaFormatterBlankAfterImports, 0, 10,
			func() int { return readFmt().BlankLinesAfterImports },
			func(v int) { changeFmt(func(o *workspace.JavaFormatOptions) { o.BlankLinesAfterImports = v }) }),
		intField("blankAroundField", tr.SettingsJavaFormatterBlankAroundField, 0, 10,
			func() int { return readFmt().BlankLinesAroundField },
			func(v int) { changeFmt(func(o *workspace.JavaFormatOptions) { o.BlankLinesAroundField = v }) }),
		intField("blankAroundMethod", tr.SettingsJavaFormatterBlankAroundMethod, 0, 10,
			func() int { return readFmt().BlankLinesAroundMethod },
			func(v int) { changeFmt(func(o *workspace.JavaFormatOptions) { o.BlankLinesAroundMethod = v }) }),
		settingsSectionTitle(cx, tr.SettingsJavaFormatterImports),
		importLayoutPicker,
		intField("classStarThreshold", tr.SettingsJavaFormatterClassStarThreshold, 1, 999,
			func() int { return readFmt().ClassCountToUseImportOnDemand },
			func(v int) { changeFmt(func(o *workspace.JavaFormatOptions) { o.ClassCountToUseImportOnDemand = v }) }),
		intField("staticStarThreshold", tr.SettingsJavaFormatterStaticStarThreshold, 1, 999,
			func() int { return readFmt().NamesCountToUseImportOnDemand },
			func(v int) { changeFmt(func(o *workspace.JavaFormatOptions) { o.NamesCountToUseImportOnDemand = v }) }),
		settingsSectionTitle(cx, tr.SettingsJavaFormatterPreview),
		preview,
	)
}
