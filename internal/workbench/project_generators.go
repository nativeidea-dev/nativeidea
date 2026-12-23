package workbench

import (
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type projectGenerator struct {
	id   workspace.ProjectTemplate
	name string
	icon glyph
}

func (g projectGenerator) label(tr locales.Messages) string {
	switch g.id {
	case workspace.EmptyProjectTemplate:
		return tr.NewProjectEmpty()
	case "html":
		return tr.NewProjectStaticWebsite()
	case "ruby":
		return tr.NewProjectRuby()
	default:
		return g.name
	}
}

type generatorGroup struct {
	name       string
	generators []projectGenerator
}

func (g generatorGroup) label(tr locales.Messages) string {
	switch g.name {
	case "New Project":
		return tr.WelcomeNewProject()
	case "Ruby":
		return tr.NewProjectRuby()
	default:
		return g.name
	}
}

// The order and glyph names follow the v0.1.53 generator catalog.
var projectGenerators = []generatorGroup{
	{"New Project", []projectGenerator{{workspace.EmptyProjectTemplate, "Empty Project", icons.Folder}}},
	{"Java", []projectGenerator{
		{"java", "Java", icons.JavaBrand},
		{"spring-boot", "Spring Boot", "brands/spring-boot"},
		{"quarkus", "Quarkus", "brands/quarkus"},
		{"micronaut", "Micronaut", "expui/fileTypes/java"},
	}},
	{"Kotlin", []projectGenerator{
		{"kotlin", "Kotlin", "brands/kotlin"},
		{"ktor", "Ktor", "brands/ktor"},
	}},
	{"Scala", []projectGenerator{{"scala", "Scala", "brands/scala"}}},
	{"Python", []projectGenerator{
		{"python", "Python", "brands/python"},
		{"django", "Django", "brands/django"},
		{"fastapi", "FastAPI", "brands/fastapi"},
		{"flask", "Flask", "brands/flask"},
	}},
	{"JavaScript", []projectGenerator{
		{"node", "Node.js", "brands/node"},
		{"vite", "Vite", "brands/vite"},
		{"nextjs", "Next.js", "brands/nextjs"},
		{"nuxt", "Nuxt", "brands/nuxt"},
		{"angular", "Angular", "brands/angular"},
		{"sveltekit", "SvelteKit", "brands/sveltekit"},
		{"astro", "Astro", "brands/astro"},
		{"nestjs", "NestJS", "brands/nestjs"},
		{"express", "Express", "brands/express"},
		{workspace.FastifyProjectTemplate, "Fastify", "brands/node"},
		{workspace.HonoProjectTemplate, "Hono", "brands/node"},
		{workspace.ElysiaProjectTemplate, "Elysia", "brands/node"},
		{"html", "Static Website", "brands/html"},
	}},
	{"Go", []projectGenerator{{workspace.GoProjectTemplate, "Go", "brands/go"}}},
	{"Rust", []projectGenerator{{"rust", "Rust", "brands/rust"}}},
	{"C/C++", []projectGenerator{{"cpp", "C/C++", "brands/cpp"}}},
	{"Zig", []projectGenerator{{"zig", "Zig", "brands/zig"}}},
	{".NET", []projectGenerator{{"dotnet", ".NET", "brands/dotnet"}}},
	{"PHP", []projectGenerator{
		{"php", "PHP", "brands/php"},
		{"laravel", "Laravel", "brands/laravel"},
		{"symfony", "Symfony", "brands/symfony"},
		{"cakephp", "CakePHP", "brands/php"},
		{"codeigniter", "CodeIgniter", "brands/php"},
	}},
	{"Ruby", []projectGenerator{
		{"ruby", "Ruby", "brands/ruby"},
		{"rails", "Ruby on Rails", "brands/rails"},
	}},
	{"Dart", []projectGenerator{
		{"dart", "Dart", "brands/dart"},
		{"flutter", "Flutter", "brands/flutter"},
	}},
	{"Swift", []projectGenerator{{"swift", "Swift", "brands/swift"}}},
	{"Elixir", []projectGenerator{
		{"elixir", "Elixir", "brands/elixir"},
		{"phoenix", "Phoenix", "brands/phoenix"},
	}},
	{"Haskell", []projectGenerator{{"haskell", "Haskell", "brands/haskell"}}},
}

func canCreateProject(template workspace.ProjectTemplate) bool {
	return template == workspace.GoProjectTemplate ||
		template == workspace.EmptyProjectTemplate ||
		workspace.IsWebBackendTemplate(template)
}

func filterProjectGenerators(tr locales.Messages, query string) []generatorGroup {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return projectGenerators
	}
	var filtered []generatorGroup
	for _, group := range projectGenerators {
		var entries []projectGenerator
		for _, g := range group.generators {
			if projectGeneratorMatches(query, g.name, g.label(tr), string(g.id), group.name, group.label(tr)) {
				entries = append(entries, g)
			}
		}
		if len(entries) > 0 {
			filtered = append(filtered, generatorGroup{group.name, entries})
		}
	}
	return filtered
}

func projectGeneratorMatches(query string, labels ...string) bool {
	for _, label := range labels {
		if strings.Contains(strings.ToLower(label), query) {
			return true
		}
	}
	return false
}
