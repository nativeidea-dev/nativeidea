// Package postfix contains the built-in postfix completion catalog and settings.
package postfix

import (
	"slices"
	"strings"
)

type Group struct {
	ID       string
	Language string
	Title    string
}

type Template struct {
	ID           string
	Key          string
	Description  string
	Languages    []string
	Body         string
	Variables    []string
	Statement    bool
	WrapCompound bool
	Action       string
}

type Settings struct {
	Enabled          bool     `json:"enabled"`
	ExpandWithTab    bool     `json:"expandWithTab"`
	ShowInCompletion bool     `json:"showInCompletion"`
	Disabled         []string `json:"disabled,omitempty"`
}

type Target struct {
	Dot        int
	End        int
	Key        string
	Expression string
	Start      int
	Statement  bool
}

var groups = []Group{
	{ID: "ts", Language: "typescript", Title: "JavaScript / TypeScript"},
	{ID: "rust", Language: "rust", Title: "Rust"},
	{ID: "py", Language: "python", Title: "Python"},
	{ID: "go", Language: "go", Title: "Go"},
	{ID: "zig", Language: "zig", Title: "Zig"},
	{ID: "java", Language: "java", Title: "Java"},
	{ID: "kt", Language: "kotlin", Title: "Kotlin"},
}

func DefaultSettings() Settings {
	return Settings{Enabled: true, ExpandWithTab: true, ShowInCompletion: true}
}

func CloneSettings(settings Settings) Settings {
	settings.Disabled = slices.Clone(settings.Disabled)
	return settings
}

func EqualSettings(a, b Settings) bool {
	return a.Enabled == b.Enabled && a.ExpandWithTab == b.ExpandWithTab &&
		a.ShowInCompletion == b.ShowInCompletion && slices.Equal(a.Disabled, b.Disabled)
}

func NormalizeSettings(settings Settings) Settings {
	settings = CloneSettings(settings)
	slices.Sort(settings.Disabled)
	settings.Disabled = slices.Compact(settings.Disabled)
	return settings
}

func Groups() []Group {
	return slices.Clone(groups)
}

func Templates() []Template {
	result := make([]Template, len(templates))
	for i, template := range templates {
		result[i] = cloneTemplate(template)
	}
	return result
}

func TemplateByID(id string) (Template, bool) {
	for _, template := range templates {
		if template.ID == id {
			return cloneTemplate(template), true
		}
	}
	return Template{}, false
}

func ForLanguage(language string, settings Settings) []Template {
	if !settings.Enabled {
		return nil
	}
	result := make([]Template, 0)
	for _, template := range templates {
		if !slices.Contains(template.Languages, language) || slices.Contains(settings.Disabled, template.ID) {
			continue
		}
		result = append(result, cloneTemplate(template))
	}
	return result
}

func HasLanguage(language string) bool {
	return slices.ContainsFunc(templates, func(template Template) bool {
		return slices.Contains(template.Languages, language)
	})
}

func SetTemplateEnabled(settings Settings, id string, enabled bool) Settings {
	settings = CloneSettings(settings)
	if _, exists := TemplateByID(id); !exists {
		return settings
	}
	disabled := slices.Contains(settings.Disabled, id)
	if enabled && disabled {
		settings.Disabled = slices.DeleteFunc(settings.Disabled, func(candidate string) bool { return candidate == id })
	} else if !enabled && !disabled {
		settings.Disabled = append(settings.Disabled, id)
	}
	return NormalizeSettings(settings)
}

func TemplateEnabled(settings Settings, id string) bool {
	return settings.Enabled && !slices.Contains(settings.Disabled, id)
}

func cloneTemplate(template Template) Template {
	template.Languages = slices.Clone(template.Languages)
	template.Variables = slices.Clone(template.Variables)
	return template
}

func ExpandBody(template Template, expression string) string {
	if template.WrapCompound && isCompound(expression) {
		expression = "(" + expression + ")"
	}
	return strings.ReplaceAll(template.Body, "$EXPR$", expression)
}

func Preview(template Template) (string, string) {
	expression := "expr"
	before := expression + "." + template.Key
	after := ExpandBody(template, expression)
	for _, variable := range template.Variables {
		placeholder := strings.ToLower(variable)
		switch variable {
		case "I":
			placeholder = "i"
		case "TYPE":
			placeholder = "Type"
		case "PAT":
			placeholder = "pattern"
		}
		after = strings.ReplaceAll(after, "$"+variable+"$", placeholder)
	}
	after = strings.ReplaceAll(after, "$END$", "")
	return before, after
}
