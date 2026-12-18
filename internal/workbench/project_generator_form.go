package workbench

import (
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
	"unicode"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type projectGeneratorFieldKind string

const (
	projectGeneratorText     projectGeneratorFieldKind = "text"
	projectGeneratorChoice   projectGeneratorFieldKind = "choice"
	projectGeneratorSDK      projectGeneratorFieldKind = "sdk"
	projectGeneratorCheckbox projectGeneratorFieldKind = "checkbox"
)

type projectGeneratorOption struct {
	Value    string `json:"value"`
	Label    string `json:"label"`
	LabelKey string `json:"labelKey"`
}

type projectGeneratorField struct {
	ID             string                    `json:"id"`
	Label          string                    `json:"label"`
	LabelKey       string                    `json:"labelKey"`
	Kind           projectGeneratorFieldKind `json:"type"`
	Default        string                    `json:"default"`
	Options        []projectGeneratorOption  `json:"options"`
	Segmented      bool                      `json:"segmented"`
	Visible        map[string][]string       `json:"visible"`
	PlaceholderKey string                    `json:"placeholderKey"`
	Placeholder    string                    `json:"placeholder"`
	HintKey        string                    `json:"hintKey"`
	Hint           string                    `json:"hint"`
}

type projectGeneratorDefinition struct {
	ID             workspace.ProjectTemplate `json:"id"`
	DescriptionKey string                    `json:"descriptionKey"`
	Git            bool                      `json:"git"`
	Fields         []projectGeneratorField   `json:"fields"`
}

//go:embed project_generators.json
var projectGeneratorCatalogData []byte

var projectGeneratorCatalog = loadProjectGeneratorCatalog()

func loadProjectGeneratorCatalog() map[workspace.ProjectTemplate]projectGeneratorDefinition {
	var definitions []projectGeneratorDefinition
	if err := json.Unmarshal(projectGeneratorCatalogData, &definitions); err != nil {
		panic(err)
	}
	catalog := make(map[workspace.ProjectTemplate]projectGeneratorDefinition, len(definitions))
	for _, definition := range definitions {
		catalog[definition.ID] = definition
	}
	return catalog
}

func projectGeneratorDescription(template workspace.ProjectTemplate, tr locales.Messages) string {
	definition, ok := projectGeneratorCatalog[template]
	if !ok || definition.DescriptionKey == "" {
		return ""
	}
	return projectGeneratorCatalogText(tr, definition.DescriptionKey)
}

func projectGeneratorFormFields(template workspace.ProjectTemplate, tr locales.Messages) []projectGeneratorField {
	definition, ok := projectGeneratorCatalog[template]
	if !ok {
		return nil
	}
	fields := make([]projectGeneratorField, 0, len(definition.Fields))
	for _, source := range definition.Fields {
		// Go's module path has validation and defaults shared with project creation.
		if template == workspace.GoProjectTemplate && source.ID == "module" {
			continue
		}
		field := source
		field.Label = projectGeneratorCatalogText(tr, field.LabelKey)
		field.Placeholder = projectGeneratorCatalogText(tr, field.PlaceholderKey)
		field.Hint = projectGeneratorCatalogText(tr, field.HintKey)
		field.Options = append([]projectGeneratorOption(nil), source.Options...)
		for i := range field.Options {
			field.Options[i].Label = projectGeneratorCatalogText(tr, field.Options[i].LabelKey)
		}
		fields = append(fields, field)
	}
	return fields
}

func projectGeneratorFieldVisible(field projectGeneratorField, values map[string]string) bool {
	for dependency, allowed := range field.Visible {
		if !slices.Contains(allowed, values[dependency]) {
			return false
		}
	}
	return true
}

func (d *projectWizard) generatorFieldValues(template workspace.ProjectTemplate, fields []projectGeneratorField) map[string]string {
	values := map[string]string{"name": strings.TrimSpace(d.name.Get())}
	edited := d.generatorValues.Get()[template]
	for _, field := range fields {
		value, ok := edited[field.ID]
		if !ok {
			value = renderProjectGeneratorDefault(field.Default, values)
		}
		values[field.ID] = value
	}
	return values
}

func (d *projectWizard) setGeneratorFieldValue(template workspace.ProjectTemplate, field, value string) {
	values := d.generatorValues.Get()
	next := make(map[workspace.ProjectTemplate]map[string]string, len(values)+1)
	for key, fields := range values {
		next[key] = fields
	}
	fields := make(map[string]string, len(values[template])+1)
	for key, previous := range values[template] {
		fields[key] = previous
	}
	fields[field] = value
	next[template] = fields
	d.generatorValues.Set(next)
}

func renderProjectGeneratorDefault(template string, values map[string]string) string {
	var result strings.Builder
	for len(template) > 0 {
		start := strings.Index(template, "{{")
		if start < 0 {
			result.WriteString(template)
			break
		}
		result.WriteString(template[:start])
		template = template[start+2:]
		end := strings.Index(template, "}}")
		if end < 0 {
			result.WriteString("{{")
			result.WriteString(template)
			break
		}
		result.WriteString(renderProjectGeneratorExpression(template[:end], values))
		template = template[end+2:]
	}
	return result.String()
}

func renderProjectGeneratorExpression(expression string, values map[string]string) string {
	parts := strings.Split(expression, "|")
	value := values[strings.TrimSpace(parts[0])]
	for _, filter := range parts[1:] {
		switch strings.TrimSpace(filter) {
		case "kebab":
			value = strings.Join(projectGeneratorWords(value), "-")
		case "snake":
			value = strings.Join(projectGeneratorWords(value), "_")
		case "pascal":
			value = projectGeneratorPascal(value)
		case "ident":
			value = projectGeneratorIdentifier(value)
		case "lower":
			value = strings.ToLower(value)
		}
	}
	return value
}

func projectGeneratorWords(value string) []string {
	var words []string
	var word strings.Builder
	previousLower := false
	flush := func() {
		if word.Len() > 0 {
			words = append(words, strings.ToLower(word.String()))
			word.Reset()
		}
		previousLower = false
	}
	for _, r := range value {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if unicode.IsUpper(r) && previousLower && word.Len() > 0 {
			flush()
		}
		word.WriteRune(r)
		previousLower = !unicode.IsUpper(r) || unicode.IsDigit(r)
	}
	flush()
	return words
}

func projectGeneratorPascal(value string) string {
	var result strings.Builder
	for _, word := range projectGeneratorWords(value) {
		runes := []rune(word)
		if len(runes) == 0 {
			continue
		}
		runes[0] = unicode.ToUpper(runes[0])
		result.WriteString(string(runes))
	}
	return result.String()
}

func projectGeneratorIdentifier(value string) string {
	var identifier strings.Builder
	for _, r := range strings.ToLower(value) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' {
			identifier.WriteRune(r)
		}
	}
	result := identifier.String()
	if len(result) > 0 && result[0] >= '0' && result[0] <= '9' {
		result = "_" + result
	}
	return result
}
