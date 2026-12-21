package workbench

import (
	"strings"

	"github.com/nsgo-dev/nsgo/base"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	editorColorSchemeGeneralPage          = editorColorSchemeSettingsPage + ".general"
	editorColorSchemeLanguageDefaultsPage = editorColorSchemeSettingsPage + ".language-defaults"
	editorColorSchemeDebuggerPage         = editorColorSchemeSettingsPage + ".debugger"
	editorColorSchemeConsoleColorsPage    = editorColorSchemeSettingsPage + ".console-colors"
	editorColorSchemeGitPage              = editorColorSchemeSettingsPage + ".git"
	editorColorSchemeDiffMergePage        = editorColorSchemeSettingsPage + ".diff-merge"
	editorColorSchemeLanguagePagePrefix   = editorColorSchemeSettingsPage + ".language."
)

// These pages mirror the language groups that the IntelliJ scheme parser
// understands. Keeping the order stable makes the Settings tree and its
// keyboard navigation deterministic across imported schemes.
var editorColorSchemeLanguages = []string{
	"C", "C#", "C++", "CSS", "Dart", "Go", "Groovy", "HTML", "Java", "JavaScript", "JSON",
	"Kotlin", "Markdown", "Odin", "PHP", "Plain Text", "Properties", "Python", "Ruby", "Rust", "SQL",
	"Shell Script", "Swift", "TOML", "TypeScript", "XML", "YAML",
}

func editorColorSchemeLanguagePageID(language string) string {
	id := strings.ToLower(strings.TrimSpace(language))
	id = strings.ReplaceAll(id, "#", "-sharp")
	id = strings.ReplaceAll(id, "+", "-plus")
	id = strings.ReplaceAll(id, " ", "-")
	return editorColorSchemeLanguagePagePrefix + id
}

func editorColorSchemeLanguageLabel(tr locales.Messages, language string) string {
	switch language {
	case "Plain Text":
		return tr.SettingsEditorSchemePlainText()
	case "Shell Script":
		return tr.SettingsEditorSchemeShellScript()
	default:
		return language
	}
}

func editorColorSchemeSubpages(tr locales.Messages) []base.TreeItem {
	children := []base.TreeItem{
		{ID: editorColorSchemeGeneralPage, Label: tr.GeneralSettings()},
		{ID: editorColorSchemeLanguageDefaultsPage, Label: tr.SettingsEditorSchemeLanguageDefaults()},
		{ID: editorColorSchemeDebuggerPage, Label: tr.SettingsEditorSchemeDebugger()},
		{ID: editorColorSchemeConsoleColorsPage, Label: tr.SettingsEditorSchemeConsoleColors()},
		{ID: editorColorSchemeGitPage, Label: tr.SettingsEditorSchemeGit()},
		{ID: editorColorSchemeDiffMergePage, Label: tr.SettingsEditorSchemeDiffMerge()},
	}
	for _, language := range editorColorSchemeLanguages {
		children = append(children, base.TreeItem{ID: editorColorSchemeLanguagePageID(language), Label: editorColorSchemeLanguageLabel(tr, language)})
	}
	return children
}

func editorColorSchemeScopeForPage(page string) string {
	switch page {
	case editorColorSchemeGeneralPage:
		return "General"
	case editorColorSchemeLanguageDefaultsPage:
		return "Language Defaults"
	case editorColorSchemeDebuggerPage:
		return "Debugger"
	case editorColorSchemeConsoleColorsPage:
		return "Console Colors"
	case editorColorSchemeGitPage:
		return "Git"
	case editorColorSchemeDiffMergePage:
		return "Diff & Merge"
	}
	for _, language := range editorColorSchemeLanguages {
		if editorColorSchemeLanguagePageID(language) == page {
			return language
		}
	}
	return ""
}

func editorColorSchemeScopeLabel(tr locales.Messages, scope string) string {
	switch scope {
	case "General":
		return tr.GeneralSettings()
	case "Language Defaults":
		return tr.SettingsEditorSchemeLanguageDefaults()
	case "Debugger":
		return tr.SettingsEditorSchemeDebugger()
	case "Console Colors":
		return tr.SettingsEditorSchemeConsoleColors()
	case "Git":
		return tr.SettingsEditorSchemeGit()
	case "Diff & Merge":
		return tr.SettingsEditorSchemeDiffMerge()
	default:
		return editorColorSchemeLanguageLabel(tr, scope)
	}
}

func editorColorSchemePageLabel(tr locales.Messages, page string) func() string {
	if scope := editorColorSchemeScopeForPage(page); scope != "" {
		return func() string { return editorColorSchemeScopeLabel(tr, scope) }
	}
	return nil
}

func editorColorSchemePageIsSubpage(page string) bool {
	switch page {
	case editorColorSchemeGeneralPage, editorColorSchemeLanguageDefaultsPage,
		editorColorSchemeDebuggerPage, editorColorSchemeConsoleColorsPage,
		editorColorSchemeGitPage, editorColorSchemeDiffMergePage:
		return true
	}
	return strings.HasPrefix(page, editorColorSchemeLanguagePagePrefix)
}
