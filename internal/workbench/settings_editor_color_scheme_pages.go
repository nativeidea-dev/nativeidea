package workbench

import (
	"strings"

	"github.com/nsgo-dev/nsgo/base"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	editorColorSchemeGeneralPage          = editorColorSchemeSettingsPage + ".general"
	editorColorSchemeLanguageDefaultsPage = editorColorSchemeSettingsPage + ".language-defaults"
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
	}
	for _, language := range editorColorSchemeLanguages {
		if editorColorSchemeLanguagePageID(language) == page {
			return language
		}
	}
	return ""
}

func editorColorSchemePageIsSubpage(page string) bool {
	return page == editorColorSchemeGeneralPage || page == editorColorSchemeLanguageDefaultsPage ||
		strings.HasPrefix(page, editorColorSchemeLanguagePagePrefix)
}
