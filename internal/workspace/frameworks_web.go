package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// WebConfigFile describes a detected web bundler/framework configuration file.
type WebConfigFile struct {
	Path string
	Kind string // "vite", "webpack", "next", "astro", "nuxt", "svelte", "angular", "tailwind", "postcss"
}

// WebScript describes an npm/yarn/pnpm/bun script entry in package.json.
type WebScript struct {
	Name    string
	Command string
	Path    string // relative path to package.json
	Line    int    // 0-based line in package.json
}

// WebEntryFile describes an HTML, CSS, route, or JS/TS entry file in a Web project.
type WebEntryFile struct {
	Path string
	Kind string // "html", "css", "route", "entry"
}

// WebFacet summarizes detected Web framework signals (HTML/CSS/JS/Vite/Webpack/Next/Astro/Vue/React/Svelte).
type WebFacet struct {
	Frameworks     []string
	PackageJSON    string
	PackageManager string
	ConfigFiles    []WebConfigFile
	Scripts        []WebScript
	AssetRoots     []string
	EntryFiles     []WebEntryFile
	DevServerURL   string
}

type webPackageManifest struct {
	Name            string            `json:"name"`
	PackageManager  string            `json:"packageManager"`
	Scripts         map[string]string `json:"scripts"`
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
}

func detectWebFacet(scan *frameworkScan, settings WebFrameworkSettings) *WebFacet {
	var facet WebFacet
	frameworkSet := make(map[string]bool)
	addFramework := func(name string) {
		if name != "" && !frameworkSet[name] {
			frameworkSet[name] = true
			facet.Frameworks = append(facet.Frameworks, name)
		}
	}

	// Infer package manager from lockfiles.
	facet.PackageManager = "npm"
	for _, rel := range scan.files {
		switch rel {
		case "pnpm-lock.yaml":
			facet.PackageManager = "pnpm"
		case "yarn.lock":
			if facet.PackageManager == "npm" {
				facet.PackageManager = "yarn"
			}
		case "bun.lockb", "bun.lock":
			facet.PackageManager = "bun"
		}
	}

	// Inspect package.json (root first, then shallowest if needed).
	pkgPath := ""
	for _, rel := range scan.files {
		if rel == "package.json" {
			pkgPath = rel
			break
		}
	}
	if pkgPath == "" {
		for _, rel := range scan.files {
			if path.Base(rel) == "package.json" && strings.Count(rel, "/") <= 1 {
				pkgPath = rel
				break
			}
		}
	}
	if pkgPath != "" {
		if text, ok := scan.readText(pkgPath); ok {
			var manifest webPackageManifest
			if json.Unmarshal([]byte(text), &manifest) == nil {
				facet.PackageJSON = pkgPath
				if pm, _, _ := strings.Cut(strings.TrimSpace(manifest.PackageManager), "@"); pm != "" {
					switch pm {
					case "npm", "pnpm", "yarn", "bun":
						facet.PackageManager = pm
					}
				}
				allDeps := make(map[string]bool, len(manifest.Dependencies)+len(manifest.DevDependencies))
				for k := range manifest.Dependencies {
					allDeps[strings.ToLower(k)] = true
				}
				for k := range manifest.DevDependencies {
					allDeps[strings.ToLower(k)] = true
				}
				for _, dep := range []struct {
					pkg   string
					label string
				}{
					{"next", "Next.js"},
					{"nuxt", "Nuxt"},
					{"astro", "Astro"},
					{"vite", "Vite"},
					{"webpack", "Webpack"},
					{"react", "React"},
					{"vue", "Vue"},
					{"svelte", "Svelte"},
					{"@sveltejs/kit", "SvelteKit"},
					{"@angular/core", "Angular"},
					{"solid-js", "Solid"},
					{"tailwindcss", "Tailwind CSS"},
				} {
					if allDeps[dep.pkg] {
						addFramework(dep.label)
					}
				}
				if len(manifest.Scripts) > 0 {
					lines := strings.Split(text, "\n")
					names := make([]string, 0, len(manifest.Scripts))
					for name := range manifest.Scripts {
						names = append(names, name)
					}
					slices.Sort(names)
					for _, name := range names {
						facet.Scripts = append(facet.Scripts, WebScript{
							Name:    name,
							Command: manifest.Scripts[name],
							Path:    pkgPath,
							Line:    findJSONKeyLine(lines, name),
						})
					}
				}
			}
		}
	}

	// Detect config files and entry/route/HTML/CSS files.
	hasThymeleafTemplate := false
	for _, rel := range scan.files {
		base := strings.ToLower(path.Base(rel))
		switch {
		case strings.HasPrefix(base, "vite.config."):
			facet.ConfigFiles = append(facet.ConfigFiles, WebConfigFile{Path: rel, Kind: "vite"})
			addFramework("Vite")
		case strings.HasPrefix(base, "webpack.config."):
			facet.ConfigFiles = append(facet.ConfigFiles, WebConfigFile{Path: rel, Kind: "webpack"})
			addFramework("Webpack")
		case strings.HasPrefix(base, "next.config."):
			facet.ConfigFiles = append(facet.ConfigFiles, WebConfigFile{Path: rel, Kind: "next"})
			addFramework("Next.js")
		case strings.HasPrefix(base, "astro.config."):
			facet.ConfigFiles = append(facet.ConfigFiles, WebConfigFile{Path: rel, Kind: "astro"})
			addFramework("Astro")
		case strings.HasPrefix(base, "nuxt.config."):
			facet.ConfigFiles = append(facet.ConfigFiles, WebConfigFile{Path: rel, Kind: "nuxt"})
			addFramework("Nuxt")
		case strings.HasPrefix(base, "svelte.config."):
			facet.ConfigFiles = append(facet.ConfigFiles, WebConfigFile{Path: rel, Kind: "svelte"})
			addFramework("Svelte")
		case base == "angular.json":
			facet.ConfigFiles = append(facet.ConfigFiles, WebConfigFile{Path: rel, Kind: "angular"})
			addFramework("Angular")
		case strings.HasPrefix(base, "tailwind.config."):
			facet.ConfigFiles = append(facet.ConfigFiles, WebConfigFile{Path: rel, Kind: "tailwind"})
			addFramework("Tailwind CSS")
		case strings.HasPrefix(base, "postcss.config."):
			facet.ConfigFiles = append(facet.ConfigFiles, WebConfigFile{Path: rel, Kind: "postcss"})
		}

		ext := strings.ToLower(path.Ext(base))
		if ext == ".html" || ext == ".htm" {
			// Avoid counting pure Spring Thymeleaf templates as standalone Web facet when there is no web project.
			if strings.HasPrefix(rel, "src/main/resources/templates/") {
				hasThymeleafTemplate = true
			} else if len(facet.EntryFiles) < 64 {
				facet.EntryFiles = append(facet.EntryFiles, WebEntryFile{Path: rel, Kind: "html"})
			}
		} else if ext == ".css" || ext == ".scss" || ext == ".less" {
			if !strings.HasPrefix(rel, "src/main/resources/") && len(facet.EntryFiles) < 64 {
				facet.EntryFiles = append(facet.EntryFiles, WebEntryFile{Path: rel, Kind: "css"})
			}
		} else if isWebRouteFile(rel) && len(facet.EntryFiles) < 64 {
			facet.EntryFiles = append(facet.EntryFiles, WebEntryFile{Path: rel, Kind: "route"})
		} else if isWebEntryFile(rel) && len(facet.EntryFiles) < 64 {
			facet.EntryFiles = append(facet.EntryFiles, WebEntryFile{Path: rel, Kind: "entry"})
		}
	}

	// Collect asset/template roots (detected + user configured).
	assetSet := make(map[string]bool)
	addAssetRoot := func(dir string) {
		dir = strings.TrimSuffix(path.Clean(filepath.ToSlash(dir)), "/")
		if dir == "" || dir == "." || assetSet[dir] {
			return
		}
		assetSet[dir] = true
		facet.AssetRoots = append(facet.AssetRoots, dir)
	}
	for _, candidate := range []string{"public", "static", "assets", "src/assets", "src/static", "app/assets"} {
		if scan.dirs[candidate] {
			addAssetRoot(candidate)
		}
	}
	for _, configured := range splitListSetting(settings.TemplateRoots) {
		addAssetRoot(configured)
	}
	slices.Sort(facet.AssetRoots)

	// Decide whether a Web facet is actually present.
	hasHTML := slices.ContainsFunc(facet.EntryFiles, func(e WebEntryFile) bool { return e.Kind == "html" })
	hasCSS := slices.ContainsFunc(facet.EntryFiles, func(e WebEntryFile) bool { return e.Kind == "css" })
	if len(facet.Frameworks) == 0 && len(facet.ConfigFiles) == 0 && len(facet.Scripts) == 0 && !hasHTML && !(hasCSS && facet.PackageJSON != "") {
		_ = hasThymeleafTemplate
		return nil
	}
	if len(facet.Frameworks) == 0 && (hasHTML || hasCSS) {
		addFramework("HTML/CSS")
	}

	url := settings.DevServerURL
	if settings.DevServerPort > 0 && !strings.Contains(strings.TrimPrefix(strings.TrimPrefix(url, "https://"), "http://"), ":") {
		url = fmt.Sprintf("%s:%d", strings.TrimRight(url, "/"), settings.DevServerPort)
	}
	facet.DevServerURL = url
	return &facet
}

func isWebRouteFile(rel string) bool {
	lower := strings.ToLower(rel)
	base := path.Base(lower)
	ext := path.Ext(base)
	switch ext {
	case ".js", ".jsx", ".ts", ".tsx", ".vue", ".svelte", ".astro", ".mdx":
	default:
		return false
	}
	if strings.HasPrefix(lower, "pages/") || strings.HasPrefix(lower, "src/pages/") || strings.HasPrefix(lower, "src/routes/") {
		return true
	}
	if strings.HasPrefix(lower, "app/") || strings.HasPrefix(lower, "src/app/") {
		stem := strings.TrimSuffix(base, ext)
		return stem == "page" || stem == "layout" || stem == "route"
	}
	return false
}

func isWebEntryFile(rel string) bool {
	switch strings.ToLower(rel) {
	case "src/main.ts", "src/main.tsx", "src/main.js", "src/main.jsx",
		"src/index.ts", "src/index.tsx", "src/index.js", "src/index.jsx",
		"src/app.tsx", "src/app.jsx", "src/app.vue", "src/app.svelte":
		return true
	}
	return false
}

func findJSONKeyLine(lines []string, key string) int {
	needle := `"` + key + `"`
	inScripts := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, `"scripts"`) && strings.Contains(trimmed, ":") {
			inScripts = true
			continue
		}
		if inScripts {
			if strings.HasPrefix(trimmed, "}") {
				inScripts = false
				continue
			}
			if strings.HasPrefix(trimmed, needle) && strings.Contains(trimmed, ":") {
				return i
			}
		}
	}
	for i, line := range lines {
		if strings.Contains(line, needle) {
			return i
		}
	}
	return 0
}

// BuildWebScriptCommand resolves the executable and arguments for running a package.json script.
func BuildWebScriptCommand(settings WebFrameworkSettings, packageManager, scriptName string) (executable string, args []string, err error) {
	settings = NormalizeWebFrameworkSettings(settings)
	scriptName = strings.TrimSpace(scriptName)
	if scriptName == "" || strings.ContainsRune(scriptName, 0) {
		return "", nil, fs.ErrInvalid
	}
	pm := settings.PackageManagerBin
	if pm == "" {
		pm = strings.TrimSpace(packageManager)
	}
	if pm == "" {
		pm = "npm"
	}
	tokens := splitCommandTokens(pm)
	if len(tokens) == 0 {
		return "", nil, fs.ErrInvalid
	}
	executable = tokens[0]
	args = append(args, tokens[1:]...)
	args = append(args, "run", scriptName)
	return executable, args, nil
}

// RunWebScript executes a Web project script via the configured or inferred package manager.
// Project trust is enforced before launching any process.
func (f *Folder) RunWebScript(ctx context.Context, settings WebFrameworkSettings, packageManager, scriptName, workDir, encoding string, emit func(GoEvent)) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	executable, args, err := BuildWebScriptCommand(settings, packageManager, scriptName)
	if err != nil {
		return err
	}
	if strings.TrimSpace(workDir) == "" {
		workDir = "."
	}
	var env []string
	if settings.DevServerPort > 0 {
		env = append(env, "PORT="+strconv.Itoa(settings.DevServerPort))
	}
	return f.RunExecutableWithEncoding(ctx, executable, args, workDir, env, encoding, emit)
}
