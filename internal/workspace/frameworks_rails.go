package workspace

import (
	"context"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// RailsRoute represents one parsed route declaration in config/routes.rb.
type RailsRoute struct {
	Verb     string // "GET", "POST", "PUT", "PATCH", "DELETE", "ROOT", "RESOURCES", "RESOURCE", "MATCH"
	Path     string
	Target   string // e.g. "users#index"
	File     string
	Line     int // 0-based line number
}

// RailsAction represents an action method inside a Rails controller.
type RailsAction struct {
	Name string
	Line int // 0-based line number
}

// RailsComponent represents a Rails controller or model file.
type RailsComponent struct {
	Name         string
	Path         string
	Line         int // 0-based line number
	Actions      []RailsAction
	Associations []string
}

// RailsMigration represents a migration file in db/migrate/.
type RailsMigration struct {
	Version string
	Name    string
	Path    string
	Line    int // 0-based line number
}

// RailsFacet summarizes detected Ruby on Rails project artifacts.
type RailsFacet struct {
	Root         string
	HasGemfile   bool
	HasBinRails  bool
	RailsVersion string
	Routes       []RailsRoute
	Controllers  []RailsComponent
	Models       []RailsComponent
	Migrations   []RailsMigration
}

var (
	railsGemRe           = regexp.MustCompile(`(?m)^\s*gem\s+['"]rails['"](?:\s*,\s*['"]([^'"]+)['"])?`)
	railsRootRouteRe     = regexp.MustCompile(`^\s*root\s+(?:to:\s*)?['"]([^'"]+)['"]`)
	railsVerbRouteRe     = regexp.MustCompile(`^\s*(get|post|put|patch|delete|match)\s+['"]([^'"]+)['"](?:.*?(?:to:|=>)\s*['"]([^'"]+)['"])?`)
	railsResourceRouteRe = regexp.MustCompile(`^\s*(resources|resource)\s+:([a-zA-Z0-9_]+)`)
	railsNamespaceRe     = regexp.MustCompile(`^\s*(namespace|scope)\s+(?::([a-zA-Z0-9_]+)|['"]([^'"]+)['"]).*\bdo\b`)
	railsClassRe         = regexp.MustCompile(`^\s*class\s+([A-Za-z0-9_:]+)`)
	railsDefRe           = regexp.MustCompile(`^\s*def\s+([a-zA-Z0-9_?!]+)`)
	railsAssocRe         = regexp.MustCompile(`^\s*(has_many|has_one|belongs_to|has_and_belongs_to_many)\s+:([a-zA-Z0-9_]+)`)
	railsMigrationFileRe = regexp.MustCompile(`^(\d+)_(.+)\.rb$`)
)

func detectRailsFacet(scan *frameworkScan, settings RailsFrameworkSettings) *RailsFacet {
	railsRoot := strings.TrimSuffix(path.Clean(filepath.ToSlash(settings.RailsRoot)), "/")
	if railsRoot == "" {
		railsRoot = "."
	}
	joinRoot := func(rel string) string {
		if railsRoot == "." {
			return rel
		}
		return railsRoot + "/" + rel
	}

	facet := &RailsFacet{Root: railsRoot}

	// Check Gemfile for rails gem.
	gemfilePath := joinRoot("Gemfile")
	hasRailsGem := false
	if text, ok := scan.readText(gemfilePath); ok {
		facet.HasGemfile = true
		if m := railsGemRe.FindStringSubmatch(text); len(m) >= 1 {
			hasRailsGem = true
			if len(m) >= 2 {
				facet.RailsVersion = strings.TrimSpace(m[1])
			}
		}
	}

	binRailsPath := joinRoot("bin/rails")
	if slices.Contains(scan.files, binRailsPath) {
		facet.HasBinRails = true
	}

	routesPath := joinRoot("config/routes.rb")
	hasRoutes := false
	if text, ok := scan.readText(routesPath); ok {
		hasRoutes = true
		facet.Routes = ParseRailsRoutes(routesPath, text)
	}

	controllersPrefix := joinRoot("app/controllers") + "/"
	modelsPrefix := joinRoot("app/models") + "/"
	migrationsPrefix := joinRoot("db/migrate") + "/"

	for _, rel := range scan.files {
		if strings.HasPrefix(rel, controllersPrefix) && strings.HasSuffix(rel, "_controller.rb") {
			if text, ok := scan.readText(rel); ok {
				facet.Controllers = append(facet.Controllers, parseRailsController(rel, text))
			}
		} else if strings.HasPrefix(rel, modelsPrefix) && strings.HasSuffix(rel, ".rb") {
			if text, ok := scan.readText(rel); ok {
				facet.Models = append(facet.Models, parseRailsModel(rel, text))
			}
		} else if strings.HasPrefix(rel, migrationsPrefix) && strings.HasSuffix(rel, ".rb") {
			facet.Migrations = append(facet.Migrations, parseRailsMigration(rel, scan))
		}
	}

	hasMVC := len(facet.Controllers) > 0 || len(facet.Models) > 0 || scan.dirs[joinRoot("app/views")]
	if !hasRailsGem && !facet.HasBinRails && !(hasRoutes && hasMVC) {
		return nil
	}
	return facet
}

// ParseRailsRoutes parses common Rails route declarations from config/routes.rb with 0-based line numbers.
func ParseRailsRoutes(relPath, content string) []RailsRoute {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	var routes []RailsRoute
	var prefixStack []string
	blockDepth := 0
	var namespaceDepths []int

	currentPrefix := func() string {
		if len(prefixStack) == 0 {
			return ""
		}
		return "/" + strings.Join(prefixStack, "/")
	}

	for lineNum, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if trimmed == "end" {
			if blockDepth > 0 {
				blockDepth--
			}
			for len(namespaceDepths) > 0 && namespaceDepths[len(namespaceDepths)-1] > blockDepth {
				namespaceDepths = namespaceDepths[:len(namespaceDepths)-1]
				if len(prefixStack) > 0 {
					prefixStack = prefixStack[:len(prefixStack)-1]
				}
			}
			continue
		}
		if m := railsNamespaceRe.FindStringSubmatch(trimmed); len(m) == 4 {
			seg := m[2]
			if seg == "" {
				seg = strings.Trim(m[3], "/")
			}
			blockDepth++
			if seg != "" {
				prefixStack = append(prefixStack, seg)
				namespaceDepths = append(namespaceDepths, blockDepth)
			}
			continue
		}
		if strings.HasSuffix(trimmed, " do") || strings.Contains(trimmed, " do |") {
			blockDepth++
		}
		if m := railsRootRouteRe.FindStringSubmatch(trimmed); len(m) == 2 {
			p := currentPrefix()
			if p == "" {
				p = "/"
			}
			routes = append(routes, RailsRoute{
				Verb:   "ROOT",
				Path:   p,
				Target: m[1],
				File:   relPath,
				Line:   lineNum,
			})
			continue
		}
		if m := railsVerbRouteRe.FindStringSubmatch(trimmed); len(m) >= 3 {
			routePath := m[2]
			if !strings.HasPrefix(routePath, "/") {
				routePath = "/" + routePath
			}
			if pref := currentPrefix(); pref != "" {
				routePath = pref + routePath
			}
			target := ""
			if len(m) >= 4 {
				target = m[3]
			}
			routes = append(routes, RailsRoute{
				Verb:   strings.ToUpper(m[1]),
				Path:   routePath,
				Target: target,
				File:   relPath,
				Line:   lineNum,
			})
			continue
		}
		if m := railsResourceRouteRe.FindStringSubmatch(trimmed); len(m) == 3 {
			routePath := "/" + m[2]
			if pref := currentPrefix(); pref != "" {
				routePath = pref + routePath
			}
			routes = append(routes, RailsRoute{
				Verb:   strings.ToUpper(m[1]),
				Path:   routePath,
				Target: m[2] + "#*",
				File:   relPath,
				Line:   lineNum,
			})
		}
	}
	return routes
}

func parseRailsController(relPath, content string) RailsComponent {
	comp := RailsComponent{
		Name: strings.TrimSuffix(path.Base(relPath), ".rb"),
		Path: relPath,
	}
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	inPrivate := false
	for lineNum, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "private" || trimmed == "protected" {
			inPrivate = true
			continue
		}
		if comp.Line == 0 {
			if m := railsClassRe.FindStringSubmatch(raw); len(m) == 2 {
				comp.Name = m[1]
				comp.Line = lineNum
				continue
			}
		}
		if !inPrivate {
			if m := railsDefRe.FindStringSubmatch(raw); len(m) == 2 {
				comp.Actions = append(comp.Actions, RailsAction{Name: m[1], Line: lineNum})
			}
		}
	}
	return comp
}

func parseRailsModel(relPath, content string) RailsComponent {
	comp := RailsComponent{
		Name: strings.TrimSuffix(path.Base(relPath), ".rb"),
		Path: relPath,
	}
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	for lineNum, raw := range lines {
		if comp.Line == 0 {
			if m := railsClassRe.FindStringSubmatch(raw); len(m) == 2 {
				comp.Name = m[1]
				comp.Line = lineNum
				continue
			}
		}
		if m := railsAssocRe.FindStringSubmatch(raw); len(m) == 3 {
			comp.Associations = append(comp.Associations, m[1]+" :"+m[2])
		}
	}
	return comp
}

func parseRailsMigration(relPath string, scan *frameworkScan) RailsMigration {
	base := path.Base(relPath)
	mig := RailsMigration{Name: strings.TrimSuffix(base, ".rb"), Path: relPath}
	if m := railsMigrationFileRe.FindStringSubmatch(base); len(m) == 3 {
		mig.Version = m[1]
		mig.Name = m[2]
	}
	if text, ok := scan.readText(relPath); ok {
		lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
		for lineNum, raw := range lines {
			if m := railsClassRe.FindStringSubmatch(raw); len(m) == 2 {
				mig.Name = m[1]
				mig.Line = lineNum
				break
			}
		}
	}
	return mig
}

// BuildRailsCommand builds the executable, arguments, working directory, and environment
// for supported Rails commands ("routes", "db:migrate:status", "test", "rspec", "server", "console").
func BuildRailsCommand(settings RailsFrameworkSettings, hasBinRails bool, command string, extraArgs []string) (executable string, args []string, workDir string, env []string, err error) {
	settings = NormalizeRailsFrameworkSettings(settings)
	command = strings.TrimSpace(command)
	if command == "" {
		return "", nil, "", nil, fs.ErrInvalid
	}
	workDir = settings.RailsRoot
	if workDir == "" {
		workDir = "."
	}
	env = []string{"RAILS_ENV=" + settings.Environment}

	if settings.RunnerCommand != "" {
		tokens := splitCommandTokens(settings.RunnerCommand)
		if len(tokens) == 0 {
			return "", nil, "", nil, fs.ErrInvalid
		}
		executable = tokens[0]
		args = append(args, tokens[1:]...)
		args = append(args, command)
		args = append(args, extraArgs...)
		return executable, args, workDir, env, nil
	}

	if command == "rspec" {
		if settings.UseBundleExec {
			executable = "bundle"
			args = append([]string{"exec", "rspec"}, extraArgs...)
		} else {
			executable = "rspec"
			args = append([]string(nil), extraArgs...)
		}
		return executable, args, workDir, env, nil
	}

	switch {
	case settings.UseBundleExec:
		executable = "bundle"
		args = append([]string{"exec", "rails", command}, extraArgs...)
	case settings.PreferBinRails && hasBinRails:
		executable = filepath.FromSlash("bin/rails")
		args = append([]string{command}, extraArgs...)
	default:
		executable = "rails"
		args = append([]string{command}, extraArgs...)
	}
	return executable, args, workDir, env, nil
}

// RunRailsCommand executes a trust-gated Rails CLI command ("routes", "db:migrate:status",
// "test", "rspec", "server", "console") in the configured Rails root and RAILS_ENV.
func (f *Folder) RunRailsCommand(ctx context.Context, settings RailsFrameworkSettings, hasBinRails bool, command string, extraArgs []string, encoding string, emit func(GoEvent)) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	executable, args, workDir, env, err := BuildRailsCommand(settings, hasBinRails, command, extraArgs)
	if err != nil {
		return err
	}
	return f.RunExecutableWithEncoding(ctx, executable, args, workDir, env, encoding, emit)
}
