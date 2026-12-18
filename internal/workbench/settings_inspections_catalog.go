package workbench

import (
	"fmt"
	"slices"
	"strings"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type inspectionOption struct {
	Key     string
	Name    func(locales.Messages) string
	Default bool
}

type inspectionDefinition struct {
	ID, Producer, Group string
	Name, Description   func(locales.Messages) string
	DefaultEnabled      bool
	DefaultLevel        inspectionSeverity
	ByCode              bool
	Options             []inspectionOption
}

type inspectionNode struct {
	Key, ID, Name, Description string
	Children                   []inspectionNode
	Options                    []inspectionOption
}

// The settings catalog follows v0.1.53. Language adapters supply the runtime diagnostics.
var inspectionDefinitions = []inspectionDefinition{
	{
		ID:             "builtin:merge-conflict-markers",
		Producer:       "merge-conflict-markers",
		Group:          "Version control",
		Name:           locales.Messages.SettingsInspectionConflictName,
		Description:    locales.Messages.SettingsInspectionConflictDescription,
		DefaultEnabled: true,
		DefaultLevel:   inspectionError,
	},
	{
		ID:             "builtin:dependency-versions",
		Producer:       "dependency-versions",
		Group:          "Cargo",
		Name:           locales.Messages.SettingsInspectionDependencyName,
		Description:    locales.Messages.SettingsInspectionDependencyDescription,
		DefaultEnabled: true,
		DefaultLevel:   inspectionWeakWarning,
	},
	{
		ID:             "builtin:python-requirements",
		Producer:       "python-requirements",
		Group:          "Python",
		Name:           locales.Messages.SettingsInspectionRequirementsName,
		Description:    locales.Messages.SettingsInspectionRequirementsDescription,
		DefaultEnabled: true,
		DefaultLevel:   inspectionWarning,
	},
	{
		ID:             "builtin:syntax",
		Producer:       "syntax",
		Group:          "General",
		Name:           locales.Messages.SettingsInspectionSyntaxName,
		Description:    locales.Messages.SettingsInspectionSyntaxDescription,
		DefaultEnabled: true,
		DefaultLevel:   inspectionError,
	},
	{
		ID:             "builtin:file-references",
		Producer:       "file-references",
		Group:          "General",
		Name:           locales.Messages.SettingsInspectionFileReferencesName,
		Description:    locales.Messages.SettingsInspectionFileReferencesDescription,
		DefaultEnabled: true,
	},
	{
		ID:             "builtin:build",
		Producer:       "build",
		Group:          "General",
		Name:           locales.Messages.SettingsInspectionBuildName,
		Description:    locales.Messages.SettingsInspectionBuildDescription,
		DefaultEnabled: true,
	},
	{
		ID:             "java:missing-serial-version",
		Producer:       "jdt-serial-version",
		Group:          "Java",
		Name:           locales.Messages.SettingsInspectionJavaSerialName,
		Description:    locales.Messages.SettingsInspectionJavaSerialDescription,
		DefaultEnabled: false,
		DefaultLevel:   inspectionWarning,
	},
	{
		ID:             "builtin:phpstan",
		Producer:       "phpstan",
		Group:          "PHP",
		Name:           locales.Messages.SettingsInspectionPHPStanName,
		Description:    locales.Messages.SettingsInspectionPHPStanDescription,
		DefaultEnabled: true,
		DefaultLevel:   inspectionWarning,
		ByCode:         true,
	},
	{
		ID:             "builtin:cucumber-undefined-step",
		Producer:       "cucumber-undefined-step",
		Group:          "Gherkin",
		Name:           locales.Messages.SettingsInspectionUndefinedStepName,
		Description:    locales.Messages.SettingsInspectionUndefinedStepDescription,
		DefaultEnabled: true,
		DefaultLevel:   inspectionWarning,
	},
	{
		ID:             "builtin:python-circular-bases",
		Producer:       "python-circular-bases",
		Group:          "Python",
		Name:           locales.Messages.SettingsInspectionCircularBasesName,
		Description:    locales.Messages.SettingsInspectionCircularBasesDescription,
		DefaultEnabled: true,
		DefaultLevel:   inspectionError,
	},
	{
		ID:             "builtin:python-override",
		Producer:       "python-override",
		Group:          "Python",
		Name:           locales.Messages.SettingsInspectionOverrideName,
		Description:    locales.Messages.SettingsInspectionOverrideDescription,
		DefaultEnabled: true,
		DefaultLevel:   inspectionWarning,
	},
	{
		ID:             "builtin:python-abstract-method",
		Producer:       "python-abstract-method",
		Group:          "Python",
		Name:           locales.Messages.SettingsInspectionAbstractMethodName,
		Description:    locales.Messages.SettingsInspectionAbstractMethodDescription,
		DefaultEnabled: true,
		DefaultLevel:   inspectionWarning,
	},
	{
		ID:             "builtin:python-redundant-override",
		Producer:       "python-redundant-override",
		Group:          "Python",
		Name:           locales.Messages.SettingsInspectionRedundantOverrideName,
		Description:    locales.Messages.SettingsInspectionRedundantOverrideDescription,
		DefaultEnabled: true,
		DefaultLevel:   inspectionWeakWarning,
	},
	{
		ID:             "builtin:python-method-may-be-static",
		Producer:       "python-method-may-be-static",
		Group:          "Python",
		Name:           locales.Messages.SettingsInspectionMethodStaticName,
		Description:    locales.Messages.SettingsInspectionMethodStaticDescription,
		DefaultEnabled: true,
		DefaultLevel:   inspectionWeakWarning,
	},
	{
		ID:             "builtin:spelling",
		Producer:       "spelling",
		Group:          "Proofreading",
		Name:           locales.Messages.SettingsInspectionSpellingName,
		Description:    locales.Messages.SettingsInspectionSpellingDescription,
		DefaultEnabled: true,
		DefaultLevel:   inspectionTypo,
		Options: []inspectionOption{
			{Key: "processCode", Name: locales.Messages.SettingsInspectionProcessCode, Default: true},
			{Key: "processLiterals", Name: locales.Messages.SettingsInspectionProcessLiterals, Default: true},
			{Key: "processComments", Name: locales.Messages.SettingsInspectionProcessComments, Default: true},
		},
	},
}

var inspectionLanguages = []struct {
	Name    string
	Servers []string
}{
	{"Arduino", []string{"arduino-language-server"}},
	{"Astro", []string{"astro-ls", "oxlint", "eslint", "tailwindcss-language-server"}},
	{"Avalonia XAML", []string{"axsg-lsp", "lemminx"}},
	{"C", []string{"clangd"}},
	{"C#", []string{"csharp-ls"}},
	{"C++", []string{"clangd"}},
	{"CMake", []string{"neocmakelsp", "cmake-language-server"}},
	{"CSS", []string{"vscode-css-language-server", "biome", "stylelint", "tailwindcss-language-server"}},
	{"Clojure", []string{"clojure-lsp"}},
	{"D", []string{"serve-d"}},
	{"Dart", []string{"dart"}},
	{"Django Template", []string{"vscode-html-language-server", "djlsp"}},
	{"Dockerfile", []string{"dockerfile-language-server"}},
	{"Elixir", []string{"elixir-ls"}},
	{"Erlang", []string{"elp"}},
	{"F#", []string{"fsautocomplete"}},
	{"GDScript", []string{"godot"}},
	{"Go", []string{"gopls"}},
	{"Go Module", []string{"gopls"}},
	{"Go Template", []string{"gopls"}},
	{"Go Workspace", []string{"gopls"}},
	{"GraphQL", []string{"graphql-lsp", "biome"}},
	{"Groovy", []string{"groovy-language-server"}},
	{"HTML", []string{"angular-language-server", "vscode-html-language-server", "tailwindcss-language-server"}},
	{"Haskell", []string{"haskell-language-server"}},
	{"Helm Template", []string{"helm-ls"}},
	{"JSON", []string{"vscode-json-language-server", "biome"}},
	{"JSON with Comments", []string{"vscode-json-language-server", "biome"}},
	{"Java", []string{"jdtls", "java-analyzer", "kmp-lsp"}},
	{"JavaScript", []string{"vtsls", "typescript-language-server", "oxlint", "eslint", "biome", "tailwindcss-language-server"}},
	{"JavaScript JSX", []string{"vtsls", "typescript-language-server", "oxlint", "eslint", "biome", "tailwindcss-language-server"}},
	{"Julia", []string{"julia-languageserver"}},
	{"Kotlin", []string{"kotlin-lsp", "kotlin-language-server", "kmp-lsp"}},
	{"LaTeX", []string{"texlab"}},
	{"Less", []string{"vscode-css-language-server", "stylelint"}},
	{"Lua", []string{"lua-language-server"}},
	{"Markdown", []string{"marksman"}},
	{"Nix", []string{"nil", "nixd"}},
	{"OCaml", []string{"ocamllsp"}},
	{"OCaml Interface", []string{"ocamllsp"}},
	{"Objective-C", []string{"clangd"}},
	{"Objective-C++", []string{"clangd"}},
	{"PHP", []string{"intelephense", "phpactor", "phoxite", "devsense-php-ls", "laravel-lsp"}},
	{"Perl", []string{"perlnavigator"}},
	{"PowerShell", []string{"powershell-editor-services"}},
	{"Prisma", []string{"prisma-language-server"}},
	{"Protocol Buffers", []string{"buf"}},
	{"Python", []string{"basedpyright", "pyright", "ty", "pyrefly", "ruff", "pylsp"}},
	{"R", []string{"r-languageserver"}},
	{"Ruby", []string{"ruby-lsp", "solargraph"}},
	{"Rust", []string{"rust-analyzer"}},
	{"SCSS", []string{"vscode-css-language-server", "stylelint"}},
	{"Scala", []string{"metals"}},
	{"Shell Script", []string{"bash-language-server"}},
	{"Slint", []string{"slint-lsp"}},
	{"Svelte", []string{"svelte-language-server", "oxlint", "eslint", "tailwindcss-language-server"}},
	{"Swift", []string{"sourcekit-lsp"}},
	{"TOML", []string{"taplo"}},
	{"Terraform", []string{"terraform-ls"}},
	{"Terraform Variables", []string{"terraform-ls"}},
	{"TypeScript", []string{"vtsls", "typescript-language-server", "angular-language-server", "oxlint", "eslint", "biome", "tailwindcss-language-server"}},
	{"TypeScript JSX", []string{"vtsls", "typescript-language-server", "oxlint", "eslint", "biome", "tailwindcss-language-server"}},
	{"Typst", []string{"tinymist"}},
	{"Vue", []string{"vue-language-server", "vtsls", "oxlint", "eslint", "tailwindcss-language-server"}},
	{"XML", []string{"lemminx"}},
	{"YAML", []string{"yaml-language-server"}},
	{"Zig", []string{"zls"}},
}

var spellingInspection, _ = inspectionDefinitionByID("builtin:spelling")

func inspectionDefinitionByID(id string) (inspectionDefinition, bool) {
	for _, definition := range inspectionDefinitions {
		if definition.ID == id {
			return definition, true
		}
	}
	return inspectionDefinition{}, false
}

func inspectionProducerID(producer string) string {
	for _, definition := range inspectionDefinitions {
		if definition.Producer == producer {
			return definition.ID
		}
	}
	return "lsp:" + producer
}

func inspectionGroupName(tr locales.Messages, name string) string {
	switch name {
	case "Proofreading":
		return tr.SettingsInspectionGroupProofreading()
	case "General":
		return tr.SettingsInspectionGroupGeneral()
	case "Version control":
		return tr.SettingsInspectionGroupVersionControl()
	case "Other":
		return tr.SettingsInspectionGroupOther()
	case "Plugins":
		return tr.SettingsInspectionGroupPlugins()
	default:
		return name
	}
}

func inspectionTreeWithOverrides(d inspectionDraft, seen []inspectionSeenCode, tr locales.Messages) []inspectionNode {
	order := collate.New(language.English, collate.Numeric)
	codes := make(map[string]map[string]inspectionSeenCode)
	addCode := func(code inspectionSeenCode) {
		if codes[code.Producer] == nil {
			codes[code.Producer] = map[string]inspectionSeenCode{}
		}
		if code.Code != "" {
			if _, exists := codes[code.Producer][code.Code]; !exists {
				codes[code.Producer][code.Code] = code
			}
		}
	}
	for _, code := range seen {
		addCode(code)
	}
	for _, overrides := range inspectionOverrideMaps(d) {
		for id := range overrides {
			if producer, code, ok := inspectionParseLSPID(id); ok {
				addCode(inspectionSeenCode{Producer: producer, Code: code})
			}
			for _, definition := range inspectionDefinitions {
				if definition.ByCode && strings.HasPrefix(id, definition.ID+":") {
					addCode(inspectionSeenCode{Producer: definition.Producer, Code: strings.TrimPrefix(id, definition.ID+":")})
				}
			}
		}
	}
	codeNodes := func(group, producer, owner string) []inspectionNode {
		base := inspectionProducerID(producer)
		var nodes []inspectionNode
		for code, info := range codes[producer] {
			description := tr.SettingsInspectionCodeDescription(owner, code)
			if info.Source != "" && info.Source != owner {
				description = tr.SettingsInspectionCodeSourceDescription(owner, code, info.Source)
			}
			if info.Sample != "" {
				description = tr.SettingsInspectionCodeExample(description, info.Sample)
			}
			id := base + ":" + code
			nodes = append(nodes, inspectionNode{Key: group + "/" + id, ID: id, Name: code, Description: description})
		}
		slices.SortFunc(nodes, func(a, b inspectionNode) int { return order.CompareString(a.Name, b.Name) })
		return nodes
	}
	groups := map[string]*inspectionNode{}
	group := func(name string) *inspectionNode {
		if groups[name] == nil {
			groups[name] = &inspectionNode{Key: "group:" + name, Name: inspectionGroupName(tr, name)}
		}
		return groups[name]
	}
	servedBy := map[string][]string{}
	groupHasServer := map[string]map[string]bool{}
	languageEntries := make([]struct {
		Name    string
		Servers []string
	}, 0, len(inspectionLanguages)+16)
	langIndex := make(map[string]int, len(inspectionLanguages)+16)
	addLanguageServer := func(langName, serverID string) {
		if langName == "" || serverID == "" {
			return
		}
		if groupHasServer[langName] == nil {
			groupHasServer[langName] = map[string]bool{}
		}
		if groupHasServer[langName][serverID] {
			return
		}
		groupHasServer[langName][serverID] = true
		idx, ok := langIndex[langName]
		if !ok {
			idx = len(languageEntries)
			langIndex[langName] = idx
			languageEntries = append(languageEntries, struct {
				Name    string
				Servers []string
			}{Name: langName})
		}
		languageEntries[idx].Servers = append(languageEntries[idx].Servers, serverID)
		servedBy[serverID] = append(servedBy[serverID], langName)
	}
	for _, lang := range inspectionLanguages {
		for _, server := range lang.Servers {
			addLanguageServer(lang.Name, server)
		}
	}
	// Ensure all 70 built-in internal/lsp servers appear in the Inspections catalog.
	for _, spec := range lsp.DefaultCatalog() {
		if len(spec.Languages) == 0 {
			continue
		}
		for _, langID := range spec.Languages {
			groupName := inspectionLanguageGroupName(langID)
			if groupName == "" {
				continue
			}
			addLanguageServer(groupName, spec.ID)
		}
	}
	serverNode := func(category, producer string) inspectionNode {
		name := producer
		description := tr.SettingsInspectionOtherServerDescription(producer)
		if languages := servedBy[producer]; len(languages) > 0 {
			description = tr.SettingsInspectionServerDescription(producer, strings.Join(languages, ", "))
		}
		if strings.HasPrefix(producer, "plugin:") {
			name = strings.TrimPrefix(producer, "plugin:")
			description = tr.SettingsInspectionPluginDescription(name)
		}
		id := inspectionProducerID(producer)
		return inspectionNode{Key: category + "/" + id, ID: id, Name: name, Description: description, Children: codeNodes(category, producer, name)}
	}
	for _, lang := range languageEntries {
		for _, server := range lang.Servers {
			g := group(lang.Name)
			g.Children = append(g.Children, serverNode(lang.Name, server))
		}
	}
	builtinProducers := map[string]bool{}
	for _, definition := range inspectionDefinitions {
		builtinProducers[definition.Producer] = true
		g := group(definition.Group)
		node := inspectionNode{Key: definition.Group + "/" + definition.ID, ID: definition.ID, Name: definition.Name(tr), Description: definition.Description(tr), Options: definition.Options}
		if definition.ByCode {
			node.Children = codeNodes(definition.Group, definition.Producer, node.Name)
		}
		g.Children = append(g.Children, node)
	}
	var others []string
	for producer := range codes {
		if len(servedBy[producer]) == 0 && !builtinProducers[producer] {
			others = append(others, producer)
		}
	}
	slices.Sort(others)
	for _, producer := range others {
		category := "Other"
		if strings.HasPrefix(producer, "plugin:") {
			category = "Plugins"
		}
		g := group(category)
		g.Children = append(g.Children, serverNode(category, producer))
	}
	var nodes []inspectionNode
	for _, g := range groups {
		g.Description = tr.SettingsInspectionGroupCount(fmt.Sprint(len(g.Children)))
		if len(g.Children) == 1 {
			g.Description = tr.SettingsInspectionGroupSingle()
		}
		nodes = append(nodes, *g)
	}
	// Sort source names before translation, as in the reference catalog.
	slices.SortFunc(nodes, func(a, b inspectionNode) int {
		return order.CompareString(strings.TrimPrefix(a.Key, "group:"), strings.TrimPrefix(b.Key, "group:"))
	})
	return nodes
}

func inspectionLanguageGroupName(langID string) string {
	switch strings.ToLower(strings.TrimSpace(langID)) {
	case "arduino":
		return "Arduino"
	case "astro":
		return "Astro"
	case "avalonia-xaml", "xaml":
		return "Avalonia XAML"
	case "c":
		return "C"
	case "csharp":
		return "C#"
	case "cpp":
		return "C++"
	case "cmake":
		return "CMake"
	case "css":
		return "CSS"
	case "clojure":
		return "Clojure"
	case "d":
		return "D"
	case "dart":
		return "Dart"
	case "django-html":
		return "Django Template"
	case "dockerfile":
		return "Dockerfile"
	case "elixir":
		return "Elixir"
	case "erlang":
		return "Erlang"
	case "fsharp":
		return "F#"
	case "gdscript":
		return "GDScript"
	case "go":
		return "Go"
	case "go.mod":
		return "Go Module"
	case "gotmpl":
		return "Go Template"
	case "go.work":
		return "Go Workspace"
	case "graphql":
		return "GraphQL"
	case "groovy":
		return "Groovy"
	case "html":
		return "HTML"
	case "haskell":
		return "Haskell"
	case "helm":
		return "Helm Template"
	case "json":
		return "JSON"
	case "jsonc":
		return "JSON with Comments"
	case "java":
		return "Java"
	case "javascript":
		return "JavaScript"
	case "javascriptreact":
		return "JavaScript JSX"
	case "julia":
		return "Julia"
	case "kotlin":
		return "Kotlin"
	case "latex":
		return "LaTeX"
	case "less":
		return "Less"
	case "lua":
		return "Lua"
	case "markdown", "mdx":
		return "Markdown"
	case "nix":
		return "Nix"
	case "ocaml":
		return "OCaml"
	case "ocaml.interface":
		return "OCaml Interface"
	case "objective-c":
		return "Objective-C"
	case "objective-cpp":
		return "Objective-C++"
	case "php":
		return "PHP"
	case "perl":
		return "Perl"
	case "powershell":
		return "PowerShell"
	case "prisma":
		return "Prisma"
	case "protobuf", "proto":
		return "Protocol Buffers"
	case "python":
		return "Python"
	case "r":
		return "R"
	case "ruby":
		return "Ruby"
	case "rust":
		return "Rust"
	case "scss":
		return "SCSS"
	case "sass":
		return "Sass"
	case "scala":
		return "Scala"
	case "shellscript", "bash", "sh":
		return "Shell Script"
	case "slint":
		return "Slint"
	case "sql":
		return "SQL"
	case "svelte":
		return "Svelte"
	case "swift":
		return "Swift"
	case "toml":
		return "TOML"
	case "terraform", "hcl":
		return "Terraform"
	case "terraform-vars":
		return "Terraform Variables"
	case "typescript":
		return "TypeScript"
	case "typescriptreact":
		return "TypeScript JSX"
	case "typst":
		return "Typst"
	case "vue":
		return "Vue"
	case "xml":
		return "XML"
	case "yaml":
		return "YAML"
	case "zig":
		return "Zig"
	}
	if lang := filetypes.ByID(langID); lang.Name != "" {
		return lang.Name
	}
	return strings.TrimSpace(langID)
}

func inspectionParseLSPID(id string) (producer, code string, ok bool) {
	if !strings.HasPrefix(id, "lsp:") {
		return "", "", false
	}
	producer, code, _ = strings.Cut(strings.TrimPrefix(id, "lsp:"), ":")
	if producer == "plugin" {
		plugin, rule, _ := strings.Cut(code, ":")
		producer, code = "plugin:"+plugin, rule
	}
	return producer, code, producer != ""
}

// Option labels come from fixed definitions. Comparing function values would
// invalidate an unchanged tree on every severity or option edit.
func inspectionNodesEqual(a, b []inspectionNode) bool {
	return slices.EqualFunc(a, b, func(a, b inspectionNode) bool {
		return a.Key == b.Key && a.ID == b.ID && a.Name == b.Name && a.Description == b.Description &&
			slices.EqualFunc(a.Options, b.Options, func(a, b inspectionOption) bool { return a.Key == b.Key && a.Default == b.Default }) &&
			inspectionNodesEqual(a.Children, b.Children)
	})
}
