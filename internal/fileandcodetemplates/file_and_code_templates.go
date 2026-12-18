// Package fileandcodetemplates models and renders File and Code Templates.
package fileandcodetemplates

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

type NameStyle string

const (
	NameAsTyped NameStyle = "asis"
	NameSnake   NameStyle = "snake"
	NamePascal  NameStyle = "pascal"
	NameKebab   NameStyle = "kebab"
)

type PackageStyle string

const (
	PackageGo     PackageStyle = "go"
	PackageJVM    PackageStyle = "jvm"
	PackagePHP    PackageStyle = "php"
	PackageCSharp PackageStyle = "csharp"
)

type Kind struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Body      string `json:"body"`
	Extension string `json:"extension,omitempty"`
}

type Variable struct {
	Name   string `json:"name"`
	Prompt string `json:"prompt"`
}

type Template struct {
	ID             string       `json:"id"`
	Name           string       `json:"name"`
	Icon           string       `json:"icon,omitempty"`
	Extension      string       `json:"extension"`
	NameStyle      NameStyle    `json:"nameStyle"`
	PackageStyle   PackageStyle `json:"packageStyle,omitempty"`
	DottedPackages bool         `json:"dottedPackages,omitempty"`
	Kinds          []Kind       `json:"kinds"`
	Enabled        bool         `json:"enabled"`
	DefaultName    string       `json:"defaultName,omitempty"`
	FileName       string       `json:"fileName,omitempty"`
	Variables      []Variable   `json:"variables,omitempty"`
	Reformat       *bool        `json:"reformat,omitempty"`
}

type Fragment struct {
	Name        string `json:"name"`
	Body        string `json:"body"`
	Description string `json:"description,omitempty"`
}

// Preferences stores user edits over the built-in templates.
type Preferences struct {
	Templates       map[string]Template `json:"templates,omitempty"`
	Deleted         []string            `json:"deleted,omitempty"`
	Includes        map[string]Fragment `json:"includes,omitempty"`
	DeletedIncludes []string            `json:"deletedIncludes,omitempty"`
	Code            map[string]string   `json:"code,omitempty"`
}

type Scheme string

const (
	SchemeDefault Scheme = "default"
	SchemeProject Scheme = "project"
)

type PersistentSettings struct {
	Default  Preferences            `json:"default"`
	Projects map[string]Preferences `json:"projects,omitempty"`
	Schemes  map[string]Scheme      `json:"schemes,omitempty"`
}

type Draft struct {
	Default            Preferences
	Project            Preferences
	ProjectInitialized bool
	Scheme             Scheme
}

type Plan struct {
	Path      string
	Directory string
	Name      string
	FileName  string
}

type Variables struct {
	Name        string
	FileName    string
	PackageName string
	ProjectName string
	User        string
	Values      map[string]string
	Now         time.Time
}

type Rendered struct {
	Text  string
	Caret int
}

func CloneDraft(draft Draft) Draft {
	draft.Default = ClonePreferences(draft.Default)
	draft.Project = ClonePreferences(draft.Project)
	return draft
}

var (
	ErrInvalidName = errors.New("invalid file name")
	parseLine      = regexp.MustCompile(`^([ \t]*)#parse\(\s*"([^"]+)"\s*\)[ \t]*$`)
	parseInline    = regexp.MustCompile(`#parse\(\s*"([^"]+)"\s*\)`)
	dottedPackage  = regexp.MustCompile(`^[\w$]+(\.[\w$]+)+$`)
)

func BuiltinIncludes() []Fragment {
	return []Fragment{{Name: "File Header", Body: ""}}
}

func BuiltinCodeTemplates() []Fragment {
	return []Fragment{
		{Name: "JUnit5 Test Method", Description: "Java Class › JUnit 5 Test", Body: "@Test\nvoid test() {\n    $END$\n}\n"},
		{Name: "Kotlin JUnit5 Test Method", Description: "Kotlin Class/File › JUnit 5 Test", Body: "@Test\nfun test() {\n    $END$\n}\n"},
		{Name: "Go Test Function", Description: "Go File › Test file", Body: "func Test$NAME$(t *testing.T) {\n\t$END$\n}\n"},
		{Name: "Zig Test Function", Description: "Zig File › Test file", Body: "test \"$NAME$\" {\n    $END$\n}\n"},
		{Name: "Rust Test Function", Description: "Rust File › Test module", Body: "#[test]\nfn it_works() {\n    $END$\n}\n"},
		{Name: "Vitest Test", Description: "TypeScript File › Test", Body: "it(\"works\", () => {\n  $END$\n});\n"},
		{Name: "PHPUnit Test Method", Description: "PHP Class › PHPUnit Test", Body: "public function testSomething(): void\n{\n    $END$\n}\n"},
		{Name: "pytest Test Function", Description: "Python File › Test (pytest)", Body: "def test_$NAME$():\n    $END$\n"},
	}
}

func BuiltinTemplates() []Template {
	return []Template{
		{ID: "file", Name: "File", Icon: "file", NameStyle: NameAsTyped, Enabled: true,
			Kinds: []Kind{{ID: "file", Label: "File", Body: "$END$"}}},
		{ID: "rust", Name: "Rust File", Icon: "file-rust", Extension: "rs", NameStyle: NameSnake, Enabled: true,
			Kinds: []Kind{
				{ID: "module", Label: "Module", Body: "$END$\n"},
				{ID: "struct", Label: "Struct", Body: "pub struct $NAME$ {\n    $END$\n}\n"},
				{ID: "test", Label: "Test module", Body: "#[cfg(test)]\nmod tests {\n    use super::*;\n\n    #parse(\"Rust Test Function\")\n}\n"},
			}},
		{ID: "typescript", Name: "TypeScript File", Icon: "file-ts", Extension: "ts", NameStyle: NameAsTyped, Enabled: true,
			Kinds: []Kind{
				{ID: "file", Label: "File", Body: "$END$\n"},
				{ID: "class", Label: "Class", Body: "export class $NAME$ {\n  $END$\n}\n"},
				{ID: "test", Label: "Test", Body: "import { describe, expect, it } from \"vitest\";\n\ndescribe(\"$NAME$\", () => {\n  #parse(\"Vitest Test\")\n});\n"},
			}},
		{ID: "tsx", Name: "React Component", Icon: "file-tsx", Extension: "tsx", NameStyle: NamePascal, Enabled: true,
			Kinds: []Kind{
				{ID: "component", Label: "Function component", Body: "export interface $NAME$Props {}\n\nexport function $NAME$(props: $NAME$Props) {\n  return <div>$END$</div>;\n}\n"},
				{ID: "styled", Label: "Component with CSS module", Body: "import styles from \"./$NAME$.module.css\";\n\nexport function $NAME$() {\n  return <div className={styles.root}>$END$</div>;\n}\n"},
			}},
		{ID: "svelte", Name: "Svelte Component", Icon: "file-svelte", Extension: "svelte", NameStyle: NameAsTyped, Enabled: true,
			Kinds: []Kind{{ID: "component", Label: "Svelte Component", Body: "<script>\n  $END$\n</script>\n"}}},
		{ID: "javascript", Name: "JavaScript File", Icon: "file-js", Extension: "js", NameStyle: NameAsTyped, Enabled: true,
			Kinds: []Kind{{ID: "file", Label: "File", Body: "$END$\n"}}},
		{ID: "python", Name: "Python File", Icon: "file-python", Extension: "py", NameStyle: NameSnake, Enabled: true,
			Kinds: []Kind{
				{ID: "module", Label: "Module", Body: "\"\"\"$NAME$ module.\"\"\"\n\n$END$\n"},
				{ID: "class", Label: "Class", Body: "class $NAME$:\n    def __init__(self):\n        $END$\n"},
				{ID: "test", Label: "Test (pytest)", Body: "#parse(\"pytest Test Function\")\n"},
				{ID: "script", Label: "Script", Body: "def main():\n    $END$\n\n\nif __name__ == \"__main__\":\n    main()\n"},
			}},
		{ID: "jupyter", Name: "Jupyter Notebook", Icon: "file-jupyter", Extension: "ipynb", NameStyle: NameAsTyped, Enabled: true,
			Kinds: []Kind{
				{ID: "notebook", Label: "Notebook", Body: "{\n \"cells\": [],\n \"metadata\": {\n  \"kernelspec\": {\n   \"display_name\": \"Python 3\",\n   \"language\": \"python\",\n   \"name\": \"python3\"\n  },\n  \"language_info\": {\n   \"name\": \"python\"\n  }\n },\n \"nbformat\": 4,\n \"nbformat_minor\": 5\n}\n"},
				{ID: "titled", Label: "Notebook with a title", Body: "{\n \"cells\": [\n  {\n   \"cell_type\": \"markdown\",\n   \"id\": \"cell-title\",\n   \"metadata\": {},\n   \"source\": [\n    \"# $NAME$\"\n   ]\n  }\n ],\n \"metadata\": {\n  \"kernelspec\": {\n   \"display_name\": \"Python 3\",\n   \"language\": \"python\",\n   \"name\": \"python3\"\n  },\n  \"language_info\": {\n   \"name\": \"python\"\n  }\n },\n \"nbformat\": 4,\n \"nbformat_minor\": 5\n}\n"},
			}},
		{ID: "go", Name: "Go File", Icon: "file-go", Extension: "go", NameStyle: NameSnake, PackageStyle: PackageGo, Enabled: true,
			Kinds: []Kind{
				{ID: "file", Label: "Empty file", Body: "package $PACKAGE$\n\n$END$\n"},
				{ID: "test", Label: "Test file", Body: "package $PACKAGE$\n\nimport \"testing\"\n\n#parse(\"Go Test Function\")\n"},
				{ID: "main", Label: "Main", Body: "package main\n\nfunc main() {\n\t$END$\n}\n"},
			}},
		{ID: "go-mod", Name: "Go Module", Icon: "file-gomod", Extension: "mod", NameStyle: NameAsTyped, Enabled: true, DefaultName: "go",
			Kinds: []Kind{{ID: "module", Label: "Module", Body: "module $PROJECT_NAME$\n\ngo 1.20\n"}}},
		{ID: "zig", Name: "Zig File", Icon: "file-zig", Extension: "zig", NameStyle: NameSnake, Enabled: true,
			Kinds: []Kind{
				{ID: "file", Label: "Empty file", Body: "$END$\n"},
				{ID: "main", Label: "Main", Body: "pub fn main() !void {\n    $END$\n}\n"},
				{ID: "test", Label: "Test file", Body: "#parse(\"Zig Test Function\")\n"},
				{ID: "struct", Label: "Struct", Body: "pub const $NAME$ = struct {\n    $END$\n};\n"},
			}},
		{ID: "php", Name: "PHP File", Icon: "file-php", Extension: "php", NameStyle: NameAsTyped, Enabled: true,
			Kinds: []Kind{{ID: "file", Label: "File", Body: "<?php\n\n$END$\n"}}},
		{ID: "php-class", Name: "PHP Class", Icon: "class", Extension: "php", NameStyle: NamePascal, PackageStyle: PackagePHP, Enabled: true,
			Kinds: []Kind{
				{ID: "class", Label: "Class", Body: "<?php\n\nnamespace $PACKAGE$;\n\n#parse(\"File Header\")\nclass $NAME$\n{\n    $END$\n}\n"},
				{ID: "interface", Label: "Interface", Body: "<?php\n\nnamespace $PACKAGE$;\n\n#parse(\"File Header\")\ninterface $NAME$\n{\n    $END$\n}\n"},
				{ID: "trait", Label: "Trait", Body: "<?php\n\nnamespace $PACKAGE$;\n\n#parse(\"File Header\")\ntrait $NAME$\n{\n    $END$\n}\n"},
				{ID: "enum", Label: "Enum", Body: "<?php\n\nnamespace $PACKAGE$;\n\n#parse(\"File Header\")\nenum $NAME$\n{\n    $END$\n}\n"},
				{ID: "test", Label: "PHPUnit Test", Body: "<?php\n\nnamespace $PACKAGE$;\n\nuse PHPUnit\\Framework\\TestCase;\n\n#parse(\"File Header\")\nfinal class $NAME$ extends TestCase\n{\n    #parse(\"PHPUnit Test Method\")\n}\n"},
			}},
		{ID: "java", Name: "Java Class", Icon: "class", Extension: "java", NameStyle: NamePascal, PackageStyle: PackageJVM, DottedPackages: true, Enabled: true,
			Kinds: []Kind{
				{ID: "class", Label: "Class", Body: "package $PACKAGE$;\n\n#parse(\"File Header\")\npublic class $NAME$ {\n    $END$\n}\n"},
				{ID: "interface", Label: "Interface", Body: "package $PACKAGE$;\n\n#parse(\"File Header\")\npublic interface $NAME$ {\n    $END$\n}\n"},
				{ID: "enum", Label: "Enum", Body: "package $PACKAGE$;\n\n#parse(\"File Header\")\npublic enum $NAME$ {\n    $END$\n}\n"},
				{ID: "record", Label: "Record", Body: "package $PACKAGE$;\n\n#parse(\"File Header\")\npublic record $NAME$($END$) {\n}\n"},
				{ID: "annotation", Label: "Annotation", Body: "package $PACKAGE$;\n\n#parse(\"File Header\")\npublic @interface $NAME$ {\n    $END$\n}\n"},
				{ID: "test", Label: "JUnit 5 Test", Body: "package $PACKAGE$;\n\nimport org.junit.jupiter.api.Test;\n\nimport static org.junit.jupiter.api.Assertions.*;\n\n#parse(\"File Header\")\nclass $NAME$ {\n\n    #parse(\"JUnit5 Test Method\")\n}\n"},
			}},
		{ID: "csharp", Name: "C# Class", Icon: "class", Extension: "cs", NameStyle: NamePascal, PackageStyle: PackageCSharp, Enabled: true,
			Kinds: []Kind{
				{ID: "class", Label: "Class", Body: "namespace $PACKAGE$;\n\n#parse(\"File Header\")\npublic class $NAME$\n{\n    $END$\n}\n"},
				{ID: "interface", Label: "Interface", Body: "namespace $PACKAGE$;\n\n#parse(\"File Header\")\npublic interface $NAME$\n{\n    $END$\n}\n"},
				{ID: "struct", Label: "Struct", Body: "namespace $PACKAGE$;\n\n#parse(\"File Header\")\npublic struct $NAME$\n{\n    $END$\n}\n"},
				{ID: "enum", Label: "Enum", Body: "namespace $PACKAGE$;\n\n#parse(\"File Header\")\npublic enum $NAME$\n{\n    $END$\n}\n"},
				{ID: "record", Label: "Record", Body: "namespace $PACKAGE$;\n\n#parse(\"File Header\")\npublic record $NAME$\n{\n    $END$\n}\n"},
			}},
		{ID: "kotlin", Name: "Kotlin Class/File", Icon: "class", Extension: "kt", NameStyle: NamePascal, PackageStyle: PackageJVM, DottedPackages: true, Enabled: true,
			Kinds: []Kind{
				{ID: "class", Label: "Class", Body: "package $PACKAGE$\n\n#parse(\"File Header\")\nclass $NAME$ {\n    $END$\n}\n"},
				{ID: "file", Label: "File", Body: "package $PACKAGE$\n\n$END$\n"},
				{ID: "interface", Label: "Interface", Body: "package $PACKAGE$\n\n#parse(\"File Header\")\ninterface $NAME$ {\n    $END$\n}\n"},
				{ID: "data", Label: "Data class", Body: "package $PACKAGE$\n\n#parse(\"File Header\")\ndata class $NAME$($END$)\n"},
				{ID: "enum", Label: "Enum class", Body: "package $PACKAGE$\n\n#parse(\"File Header\")\nenum class $NAME$ {\n    $END$\n}\n"},
				{ID: "object", Label: "Object", Body: "package $PACKAGE$\n\n#parse(\"File Header\")\nobject $NAME$ {\n    $END$\n}\n"},
				{ID: "test", Label: "JUnit 5 Test", Body: "package $PACKAGE$\n\nimport org.junit.jupiter.api.Test\nimport org.junit.jupiter.api.Assertions.*\n\n#parse(\"File Header\")\nclass $NAME$ {\n\n    #parse(\"Kotlin JUnit5 Test Method\")\n}\n"},
			}},
		{ID: "html", Name: "HTML File", Icon: "file-html", Extension: "html", NameStyle: NameAsTyped, Enabled: true,
			Kinds: []Kind{
				{ID: "html5", Label: "HTML 5 file", Body: "<!doctype html>\n<html lang=\"en\">\n<head>\n  <meta charset=\"UTF-8\">\n  <meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n  <title>$NAME$</title>\n</head>\n<body>\n$END$\n</body>\n</html>\n"},
				{ID: "fragment", Label: "Fragment", Body: "$END$\n"},
			}},
		{ID: "markdown", Name: "Markdown File", Icon: "file-md", Extension: "md", NameStyle: NameAsTyped, Enabled: true,
			Kinds: []Kind{{ID: "md", Label: "Markdown file", Body: "# $NAME$\n\n$END$\n"}}},
		{ID: "stylesheet", Name: "Stylesheet", Icon: "file-css", Extension: "css", NameStyle: NameAsTyped, Enabled: true,
			Kinds: []Kind{
				{ID: "css", Label: "CSS File", Body: "$END$\n"},
				{ID: "scss", Label: "SCSS File", Body: "$END$\n", Extension: "scss"},
				{ID: "sass", Label: "Sass File", Body: "$END$\n", Extension: "sass"},
				{ID: "less", Label: "Less File", Body: "$END$\n", Extension: "less"},
			}},
		{ID: "json", Name: "JSON File", Icon: "file-json", Extension: "json", NameStyle: NameAsTyped, Enabled: true,
			Kinds: []Kind{{ID: "json", Label: "JSON file", Body: "{\n  $END$\n}\n"}}},
		{ID: "yaml", Name: "YAML File", Icon: "file-yaml", Extension: "yaml", NameStyle: NameAsTyped, Enabled: true,
			Kinds: []Kind{{ID: "yaml", Label: "YAML file", Body: "$END$\n"}}},
		{ID: "toml", Name: "TOML File", Icon: "file-toml", Extension: "toml", NameStyle: NameAsTyped, Enabled: true,
			Kinds: []Kind{{ID: "toml", Label: "TOML file", Body: "$END$\n"}}},
		{ID: "shell", Name: "Shell Script", Icon: "file-shell", Extension: "sh", NameStyle: NameAsTyped, Enabled: true,
			Kinds: []Kind{
				{ID: "bash", Label: "Bash script", Body: "#!/usr/bin/env bash\nset -euo pipefail\n\n$END$\n"},
				{ID: "sh", Label: "POSIX sh script", Body: "#!/bin/sh\n\n$END$\n"},
				{ID: "zsh", Label: "Zsh script", Body: "#!/usr/bin/env zsh\n\n$END$\n", Extension: "zsh"},
			}},
		{ID: "dockerfile", Name: "Dockerfile", Icon: "file-docker", NameStyle: NameAsTyped, Enabled: true, DefaultName: "Dockerfile",
			Kinds: []Kind{{ID: "dockerfile", Label: "Dockerfile", Body: "FROM $END$\n"}}},
		{ID: "editorconfig", Name: "EditorConfig File", Icon: "file-config", NameStyle: NameAsTyped, Enabled: true, DefaultName: ".editorconfig",
			Kinds: []Kind{
				{ID: "default", Label: "Default properties", Body: "root = true\n\n[*]\ncharset = utf-8\nend_of_line = lf\nindent_style = space\nindent_size = 4\ninsert_final_newline = true\ntrim_trailing_whitespace = true\n$END$"},
				{ID: "root", Label: "Root only", Body: "root = true\n\n[*]\n$END$\n"},
			}},
		{ID: "gitignore", Name: ".gitignore File", Icon: "file-git", NameStyle: NameAsTyped, Enabled: true, DefaultName: ".gitignore",
			Kinds: []Kind{{ID: "gitignore", Label: ".gitignore file", Body: "$END$\n"}}},
		{ID: "tomcat-context", Name: "Tomcat Context Descriptor", Icon: "file-config", Extension: "xml", NameStyle: NameAsTyped, Enabled: true, DefaultName: "context",
			Kinds: []Kind{{ID: "context", Label: "Tomcat Context Descriptor (context.xml)", Body: "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<Context antiJARLocking=\"true\" path=\"$END$\">\n</Context>\n"}}},
	}
}

func Normalize(preferences Preferences) Preferences {
	if preferences.Templates == nil {
		preferences.Templates = map[string]Template{}
	}
	if preferences.Includes == nil {
		preferences.Includes = map[string]Fragment{}
	}
	if preferences.Code == nil {
		preferences.Code = map[string]string{}
	}
	preferences.Deleted = slices.Compact(slices.Clone(preferences.Deleted))
	preferences.DeletedIncludes = slices.Compact(slices.Clone(preferences.DeletedIncludes))
	return preferences
}

func ClonePreferences(preferences Preferences) Preferences {
	preferences = Normalize(preferences)
	clone := Preferences{
		Templates:       make(map[string]Template, len(preferences.Templates)),
		Deleted:         slices.Clone(preferences.Deleted),
		Includes:        make(map[string]Fragment, len(preferences.Includes)),
		DeletedIncludes: slices.Clone(preferences.DeletedIncludes),
		Code:            make(map[string]string, len(preferences.Code)),
	}
	for id, template := range preferences.Templates {
		clone.Templates[id] = CloneTemplate(template)
	}
	for name, fragment := range preferences.Includes {
		clone.Includes[name] = fragment
	}
	for name, body := range preferences.Code {
		clone.Code[name] = body
	}
	return clone
}

func CloneTemplate(template Template) Template {
	template.Kinds = slices.Clone(template.Kinds)
	template.Variables = slices.Clone(template.Variables)
	if template.Reformat != nil {
		reformat := *template.Reformat
		template.Reformat = &reformat
	}
	return template
}

func ClonePersistent(settings PersistentSettings) PersistentSettings {
	clone := PersistentSettings{Default: ClonePreferences(settings.Default)}
	if settings.Projects != nil {
		clone.Projects = make(map[string]Preferences, len(settings.Projects))
		for root, preferences := range settings.Projects {
			clone.Projects[root] = ClonePreferences(preferences)
		}
	}
	if settings.Schemes != nil {
		clone.Schemes = make(map[string]Scheme, len(settings.Schemes))
		for root, scheme := range settings.Schemes {
			clone.Schemes[root] = scheme
		}
	}
	return clone
}

func MergeTemplates(preferences Preferences) []Template {
	preferences = Normalize(preferences)
	deleted := make(map[string]bool, len(preferences.Deleted))
	for _, id := range preferences.Deleted {
		deleted[id] = true
	}
	builtins := BuiltinTemplates()
	baseIDs := make(map[string]bool, len(builtins))
	result := make([]Template, 0, len(builtins)+len(preferences.Templates))
	for _, template := range builtins {
		baseIDs[template.ID] = true
		if deleted[template.ID] {
			continue
		}
		if customized, ok := preferences.Templates[template.ID]; ok {
			template = CloneTemplate(customized)
		}
		result = append(result, template)
	}
	var custom []Template
	for id, template := range preferences.Templates {
		if !baseIDs[id] && !deleted[id] {
			custom = append(custom, CloneTemplate(template))
		}
	}
	slices.SortFunc(custom, func(a, b Template) int { return strings.Compare(a.ID, b.ID) })
	return append(result, custom...)
}

func MergeIncludes(preferences Preferences) []Fragment {
	preferences = Normalize(preferences)
	deleted := make(map[string]bool, len(preferences.DeletedIncludes))
	for _, name := range preferences.DeletedIncludes {
		deleted[name] = true
	}
	builtins := BuiltinIncludes()
	baseNames := make(map[string]bool, len(builtins))
	result := make([]Fragment, 0, len(builtins)+len(preferences.Includes))
	for _, fragment := range builtins {
		baseNames[fragment.Name] = true
		if deleted[fragment.Name] {
			continue
		}
		if customized, ok := preferences.Includes[fragment.Name]; ok {
			fragment = customized
		}
		result = append(result, fragment)
	}
	var custom []Fragment
	for name, fragment := range preferences.Includes {
		if !baseNames[name] && !deleted[name] {
			custom = append(custom, fragment)
		}
	}
	slices.SortFunc(custom, func(a, b Fragment) int { return strings.Compare(a.Name, b.Name) })
	return append(result, custom...)
}

func MergeCodeTemplates(preferences Preferences) []Fragment {
	preferences = Normalize(preferences)
	result := BuiltinCodeTemplates()
	for index := range result {
		if body, ok := preferences.Code[result[index].Name]; ok {
			result[index].Body = body
		}
	}
	return result
}

func WithKind(template Template, kind Kind) Template {
	if kind.Extension != "" {
		template.Extension = kind.Extension
	}
	return template
}

func PlanFile(template Template, directory, input string) (Plan, error) {
	if template.FileName != "" {
		if !validFileName(template.FileName) {
			return Plan{}, ErrInvalidName
		}
		fileName := template.FileName
		name := fileName
		if dot := strings.LastIndexByte(fileName, '.'); dot > 0 {
			name = fileName[:dot]
		}
		return Plan{Path: path.Join(directory, fileName), Directory: cleanDirectory(directory), Name: name, FileName: fileName}, nil
	}
	raw := strings.TrimSpace(strings.ReplaceAll(input, "\\", "/"))
	raw = strings.Trim(raw, "/")
	if raw == "" {
		return Plan{}, ErrInvalidName
	}
	if template.Extension != "" {
		extension := "." + strings.TrimPrefix(template.Extension, ".")
		if strings.HasSuffix(strings.ToLower(raw), strings.ToLower(extension)) {
			raw = raw[:len(raw)-len(extension)]
		}
	}
	parts := strings.Split(raw, "/")
	parts = slices.DeleteFunc(parts, func(part string) bool { return part == "" })
	if template.DottedPackages && len(parts) == 1 && dottedPackage.MatchString(parts[0]) {
		parts = strings.Split(parts[0], ".")
	}
	if len(parts) == 0 {
		return Plan{}, ErrInvalidName
	}
	for _, part := range parts[:len(parts)-1] {
		if !validPathPart(part) {
			return Plan{}, ErrInvalidName
		}
	}
	name := StyleName(parts[len(parts)-1], template.NameStyle)
	if !validFileName(name) {
		return Plan{}, ErrInvalidName
	}
	fileName := name
	if extension := strings.TrimPrefix(template.Extension, "."); extension != "" {
		fileName += "." + extension
	}
	parent := cleanDirectory(directory)
	for _, part := range parts[:len(parts)-1] {
		parent = path.Join(parent, part)
	}
	return Plan{Path: path.Join(parent, fileName), Directory: parent, Name: name, FileName: fileName}, nil
}

func cleanDirectory(directory string) string {
	directory = strings.Trim(strings.ReplaceAll(directory, "\\", "/"), "/")
	if directory == "" || directory == "." {
		return "."
	}
	return path.Clean(directory)
}

func validPathPart(part string) bool {
	if part == "" || part == "." || part == ".." || part != strings.TrimSpace(part) || part == ".git" {
		return false
	}
	if len(part) > 255 || strings.ContainsAny(part, "/\\<>:\"|?*") || strings.HasSuffix(part, ".") {
		return false
	}
	for _, character := range part {
		if unicode.IsControl(character) {
			return false
		}
	}
	return true
}

func validFileName(name string) bool {
	if !validPathPart(name) {
		return false
	}
	stem := name
	if dot := strings.IndexByte(stem, '.'); dot >= 0 {
		stem = stem[:dot]
	}
	switch strings.ToLower(stem) {
	case "con", "prn", "aux", "nul", "com1", "com2", "com3", "com4", "com5", "com6", "com7", "com8", "com9", "lpt1", "lpt2", "lpt3", "lpt4", "lpt5", "lpt6", "lpt7", "lpt8", "lpt9":
		return false
	}
	return true
}

func StyleName(name string, style NameStyle) string {
	words := nameWords(name)
	if len(words) == 0 {
		return name
	}
	switch style {
	case NameSnake:
		return strings.Join(words, "_")
	case NameKebab:
		return strings.Join(words, "-")
	case NamePascal:
		var result strings.Builder
		for _, word := range words {
			first := true
			for _, character := range word {
				if first {
					result.WriteRune(unicode.ToUpper(character))
					first = false
				} else {
					result.WriteRune(character)
				}
			}
		}
		return result.String()
	default:
		return name
	}
}

func nameWords(name string) []string {
	runes := []rune(name)
	var words []string
	var current []rune
	flush := func() {
		if len(current) == 0 {
			return
		}
		words = append(words, strings.ToLower(string(current)))
		current = current[:0]
	}
	for index, character := range runes {
		if !unicode.IsLetter(character) && !unicode.IsDigit(character) {
			flush()
			continue
		}
		if len(current) > 0 && unicode.IsUpper(character) {
			previous := current[len(current)-1]
			nextLower := index+1 < len(runes) && unicode.IsLower(runes[index+1])
			if unicode.IsLower(previous) || unicode.IsDigit(previous) || unicode.IsUpper(previous) && nextLower {
				flush()
			}
		}
		current = append(current, character)
	}
	flush()
	return words
}

func Render(body string, variables Variables, includes, code []Fragment) Rendered {
	resolver := fragmentResolver(includes, code)
	if variables.Now.IsZero() {
		variables.Now = time.Now()
	}
	values := make(map[string]string, len(variables.Values)+8)
	for name, value := range variables.Values {
		values[name] = value
	}
	values["NAME"] = variables.Name
	values["FILE_NAME"] = variables.FileName
	values["PACKAGE"] = variables.PackageName
	values["PACKAGE_NAME"] = variables.PackageName
	values["PROJECT_NAME"] = variables.ProjectName
	values["USER"] = variables.User
	values["DATE"] = variables.Now.Format("2006-01-02")
	values["TIME"] = variables.Now.Format("15:04")
	values["YEAR"] = fmt.Sprint(variables.Now.Year())

	source := strings.Split(expandIncludes(strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\r", "\n"), resolver, 0), "\n")
	if variables.PackageName == "" {
		lines := make([]string, 0, len(source))
		for index := 0; index < len(source); index++ {
			if strings.Contains(source[index], "$PACKAGE$") || strings.Contains(source[index], "${PACKAGE}") ||
				strings.Contains(source[index], "$PACKAGE_NAME$") || strings.Contains(source[index], "${PACKAGE_NAME}") {
				if index+1 < len(source) && strings.TrimSpace(source[index+1]) == "" {
					index++
				}
				continue
			}
			lines = append(lines, source[index])
		}
		source = lines
	}
	text, caret := renderVariables(strings.Join(source, "\n"), values)
	return Rendered{Text: text, Caret: caret}
}

func fragmentResolver(groups ...[]Fragment) func(string) (string, bool) {
	return func(name string) (string, bool) {
		for _, group := range groups {
			for _, fragment := range group {
				if fragment.Name == name || strings.HasPrefix(name, fragment.Name+".") {
					return fragment.Body, true
				}
			}
		}
		return "", false
	}
}

func expandIncludes(body string, resolve func(string) (string, bool), depth int) string {
	if depth > 4 || !strings.Contains(body, "#parse") {
		return body
	}
	lines := strings.Split(body, "\n")
	output := make([]string, 0, len(lines))
	for _, line := range lines {
		if match := parseLine.FindStringSubmatch(line); match != nil {
			include, ok := resolve(match[2])
			if !ok {
				output = append(output, line)
				continue
			}
			include = expandIncludes(strings.TrimSuffix(include, "\n"), resolve, depth+1)
			if include == "" {
				continue
			}
			for _, includeLine := range strings.Split(include, "\n") {
				if includeLine == "" {
					output = append(output, "")
				} else {
					output = append(output, match[1]+includeLine)
				}
			}
			continue
		}
		line = parseInline.ReplaceAllStringFunc(line, func(directive string) string {
			match := parseInline.FindStringSubmatch(directive)
			if match == nil {
				return directive
			}
			include, ok := resolve(match[1])
			if !ok {
				return directive
			}
			return expandIncludes(strings.TrimSuffix(include, "\n"), resolve, depth+1)
		})
		output = append(output, line)
	}
	return strings.Join(output, "\n")
}

func renderVariables(source string, values map[string]string) (string, int) {
	var output strings.Builder
	caret := -1
	for index := 0; index < len(source); {
		if source[index] != '$' {
			output.WriteByte(source[index])
			index++
			continue
		}
		if index+1 < len(source) && source[index+1] == '$' {
			output.WriteByte('$')
			index += 2
			continue
		}
		braced := index+1 < len(source) && source[index+1] == '{'
		start := index + 1
		if braced {
			start++
		}
		terminator := '$'
		if braced {
			terminator = '}'
		}
		end := strings.IndexByte(source[start:], byte(terminator))
		if end < 0 {
			output.WriteByte('$')
			index++
			continue
		}
		end += start
		key := source[start:end]
		if key == "END" {
			if caret < 0 {
				caret = output.Len()
			}
			index = end + 1
			continue
		}
		if value, ok := values[key]; ok {
			output.WriteString(value)
			index = end + 1
			continue
		}
		output.WriteString(source[index : end+1])
		index = end + 1
	}
	if caret < 0 {
		caret = output.Len()
	}
	return output.String(), caret
}

func Reformats(template Template) bool {
	return template.Reformat == nil || *template.Reformat
}

func CaretAfterReformat(before string, caret int, after string) int {
	caret = min(max(caret, 0), len(before))
	tokens, lastToken := 0, -1
	for index := 0; index < caret; index++ {
		if !isWhitespace(before[index]) {
			tokens++
			lastToken = index
		}
	}
	gap := before[lastToken+1 : caret]
	newlines := strings.Count(gap, "\n")
	position, seen := 0, 0
	for position < len(after) && seen < tokens {
		if !isWhitespace(after[position]) {
			seen++
		}
		position++
	}
	if tokens > 0 && position >= len(after) {
		return len(after)
	}
	if newlines == 0 {
		for count := len(gap); count > 0 && position < len(after) && (after[position] == ' ' || after[position] == '\t'); count-- {
			position++
		}
		return position
	}
	lineStart := position
	for count := 0; count < newlines; count++ {
		newline := strings.IndexByte(after[lineStart:], '\n')
		if newline < 0 || strings.Trim(after[lineStart:lineStart+newline], " \t\r") != "" {
			return position
		}
		lineStart += newline + 1
	}
	for lineStart < len(after) && (after[lineStart] == ' ' || after[lineStart] == '\t') {
		lineStart++
	}
	return lineStart
}

func isWhitespace(character byte) bool {
	return character == ' ' || character == '\t' || character == '\r' || character == '\n'
}
