package workspace

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const (
	frameworkMaxFileBytes = 2 << 20 // 2 MiB per scanned source/config file
	frameworkMaxFiles     = 4000
)

// WebFrameworkSettings configures Web facet discovery, dialects, and dev server preferences.
type WebFrameworkSettings struct {
	HTMLDialect       string `json:"htmlDialect,omitempty"`       // "html5", "xhtml", "html4"
	CSSDialect        string `json:"cssDialect,omitempty"`        // "css", "scss", "less", "postcss"
	EnableValidation  bool   `json:"enableValidation"`            // HTML/CSS/template validation hints
	TemplateRoots     string `json:"templateRoots,omitempty"`     // comma/semicolon-separated relative asset/template roots
	DevServerURL      string `json:"devServerURL,omitempty"`      // e.g. http://localhost
	DevServerPort     int    `json:"devServerPort,omitempty"`     // e.g. 5173 or 3000
	PackageManagerBin string `json:"packageManagerBin,omitempty"` // optional override binary (default inferred: npm/pnpm/yarn/bun)
}

// CucumberFrameworkSettings configures Gherkin feature scanning and runner invocation.
type CucumberFrameworkSettings struct {
	FeatureDirs    string `json:"featureDirs,omitempty"`    // comma-separated feature dirs, e.g. "features,src/test/resources/features"
	GluePaths      string `json:"gluePaths,omitempty"`      // comma-separated glue/step-definition dirs or packages
	RunnerCommand  string `json:"runnerCommand,omitempty"`  // e.g. "cucumber", "bundle exec cucumber", "npx cucumber-js"
	TagsFilter     string `json:"tagsFilter,omitempty"`     // e.g. "not @wip"
	AutoDetectGlue bool   `json:"autoDetectGlue"`           // scan standard step-definition file patterns automatically
}

// RailsFrameworkSettings configures Ruby on Rails facet discovery and CLI invocation.
type RailsFrameworkSettings struct {
	RailsRoot       string `json:"railsRoot,omitempty"`       // project-relative Rails root, default "."
	Environment     string `json:"environment,omitempty"`     // "development", "test", "production"
	UseBundleExec   bool   `json:"useBundleExec"`             // prefer "bundle exec rails" over "bin/rails"
	PreferBinRails  bool   `json:"preferBinRails"`            // use bin/rails when present
	AutoRefresh     bool   `json:"autoRefresh"`               // auto-refresh routes/models/controllers on tree changes
	RunnerCommand   string `json:"runnerCommand,omitempty"`   // optional executable override for tests or custom installations
}

// ThymeleafFrameworkSettings configures Spring/Thymeleaf template resolution and static checks.
type ThymeleafFrameworkSettings struct {
	TemplatePrefix string `json:"templatePrefix,omitempty"` // default "src/main/resources/templates/"
	TemplateSuffix string `json:"templateSuffix,omitempty"` // default ".html"
	EnableChecks   bool   `json:"enableChecks"`             // enable fragment/expression static validation hints
	DialectVersion string `json:"dialectVersion,omitempty"` // "3.1", "3.0", "2.1"
}

// FrameworkSettings aggregates configuration for Web, Cucumber, Rails, and Thymeleaf.
type FrameworkSettings struct {
	Web       WebFrameworkSettings
	Cucumber  CucumberFrameworkSettings
	Rails     RailsFrameworkSettings
	Thymeleaf ThymeleafFrameworkSettings
}

// DefaultWebFrameworkSettings returns default Web framework settings.
func DefaultWebFrameworkSettings() WebFrameworkSettings {
	return WebFrameworkSettings{
		HTMLDialect:      "html5",
		CSSDialect:       "css",
		EnableValidation: true,
		DevServerURL:     "http://localhost",
		DevServerPort:    5173,
	}
}

// DefaultCucumberFrameworkSettings returns default Cucumber settings.
func DefaultCucumberFrameworkSettings() CucumberFrameworkSettings {
	return CucumberFrameworkSettings{
		FeatureDirs:    "features",
		RunnerCommand:  "cucumber",
		AutoDetectGlue: true,
	}
}

// DefaultRailsFrameworkSettings returns default Ruby on Rails settings.
func DefaultRailsFrameworkSettings() RailsFrameworkSettings {
	return RailsFrameworkSettings{
		RailsRoot:      ".",
		Environment:    "development",
		PreferBinRails: true,
		AutoRefresh:    true,
	}
}

// DefaultThymeleafFrameworkSettings returns default Thymeleaf settings.
func DefaultThymeleafFrameworkSettings() ThymeleafFrameworkSettings {
	return ThymeleafFrameworkSettings{
		TemplatePrefix: "src/main/resources/templates/",
		TemplateSuffix: ".html",
		EnableChecks:   true,
		DialectVersion: "3.1",
	}
}

// DefaultFrameworkSettings returns defaults for all four frameworks.
func DefaultFrameworkSettings() FrameworkSettings {
	return FrameworkSettings{
		Web:       DefaultWebFrameworkSettings(),
		Cucumber:  DefaultCucumberFrameworkSettings(),
		Rails:     DefaultRailsFrameworkSettings(),
		Thymeleaf: DefaultThymeleafFrameworkSettings(),
	}
}

// NormalizeWebFrameworkSettings cleans and defaults WebFrameworkSettings.
func NormalizeWebFrameworkSettings(s WebFrameworkSettings) WebFrameworkSettings {
	s.HTMLDialect = strings.ToLower(strings.TrimSpace(s.HTMLDialect))
	switch s.HTMLDialect {
	case "html5", "xhtml", "html4":
	default:
		s.HTMLDialect = "html5"
	}
	s.CSSDialect = strings.ToLower(strings.TrimSpace(s.CSSDialect))
	switch s.CSSDialect {
	case "css", "scss", "less", "postcss":
	default:
		s.CSSDialect = "css"
	}
	s.TemplateRoots = strings.TrimSpace(s.TemplateRoots)
	s.DevServerURL = strings.TrimSpace(s.DevServerURL)
	if s.DevServerURL == "" {
		s.DevServerURL = "http://localhost"
	}
	if s.DevServerPort < 0 || s.DevServerPort > 65535 {
		s.DevServerPort = 5173
	}
	s.PackageManagerBin = strings.TrimSpace(s.PackageManagerBin)
	return s
}

// NormalizeCucumberFrameworkSettings cleans and defaults CucumberFrameworkSettings.
func NormalizeCucumberFrameworkSettings(s CucumberFrameworkSettings) CucumberFrameworkSettings {
	s.FeatureDirs = strings.TrimSpace(s.FeatureDirs)
	s.GluePaths = strings.TrimSpace(s.GluePaths)
	s.RunnerCommand = strings.TrimSpace(s.RunnerCommand)
	if s.RunnerCommand == "" {
		s.RunnerCommand = "cucumber"
	}
	s.TagsFilter = strings.TrimSpace(s.TagsFilter)
	return s
}

// NormalizeRailsFrameworkSettings cleans and defaults RailsFrameworkSettings.
func NormalizeRailsFrameworkSettings(s RailsFrameworkSettings) RailsFrameworkSettings {
	s.RailsRoot = strings.TrimSpace(s.RailsRoot)
	if s.RailsRoot == "" {
		s.RailsRoot = "."
	}
	s.Environment = strings.ToLower(strings.TrimSpace(s.Environment))
	switch s.Environment {
	case "development", "test", "production":
	default:
		s.Environment = "development"
	}
	s.RunnerCommand = strings.TrimSpace(s.RunnerCommand)
	return s
}

// NormalizeThymeleafFrameworkSettings cleans and defaults ThymeleafFrameworkSettings.
func NormalizeThymeleafFrameworkSettings(s ThymeleafFrameworkSettings) ThymeleafFrameworkSettings {
	s.TemplatePrefix = strings.TrimSpace(s.TemplatePrefix)
	if s.TemplatePrefix == "" {
		s.TemplatePrefix = "src/main/resources/templates/"
	}
	s.TemplateSuffix = strings.TrimSpace(s.TemplateSuffix)
	if s.TemplateSuffix == "" {
		s.TemplateSuffix = ".html"
	}
	s.DialectVersion = strings.TrimSpace(s.DialectVersion)
	switch s.DialectVersion {
	case "3.1", "3.0", "2.1":
	default:
		s.DialectVersion = "3.1"
	}
	return s
}

// NormalizeFrameworkSettings normalizes all four framework settings.
func NormalizeFrameworkSettings(s FrameworkSettings) FrameworkSettings {
	return FrameworkSettings{
		Web:       NormalizeWebFrameworkSettings(s.Web),
		Cucumber:  NormalizeCucumberFrameworkSettings(s.Cucumber),
		Rails:     NormalizeRailsFrameworkSettings(s.Rails),
		Thymeleaf: NormalizeThymeleafFrameworkSettings(s.Thymeleaf),
	}
}

// FrameworkSnapshot holds the read-only detected project facets for Web, Cucumber, Rails, and Thymeleaf.
type FrameworkSnapshot struct {
	Web       *WebFacet
	Cucumber  *CucumberFacet
	Rails     *RailsFacet
	Thymeleaf *ThymeleafFacet
}

// Any reports whether at least one of the four frameworks was detected.
func (s FrameworkSnapshot) Any() bool {
	return s.Web != nil || s.Cucumber != nil || s.Rails != nil || s.Thymeleaf != nil
}

// Count returns how many of the four frameworks were detected.
func (s FrameworkSnapshot) Count() int {
	n := 0
	if s.Web != nil {
		n++
	}
	if s.Cucumber != nil {
		n++
	}
	if s.Rails != nil {
		n++
	}
	if s.Thymeleaf != nil {
		n++
	}
	return n
}

// DetectedNames returns the canonical names of detected frameworks in display order.
func (s FrameworkSnapshot) DetectedNames() []string {
	var names []string
	if s.Web != nil {
		names = append(names, "Web")
	}
	if s.Cucumber != nil {
		names = append(names, "Cucumber")
	}
	if s.Rails != nil {
		names = append(names, "Rails")
	}
	if s.Thymeleaf != nil {
		names = append(names, "Thymeleaf")
	}
	return names
}

type frameworkScan struct {
	root  *os.Root
	files []string // slash-separated relative paths of regular files
	dirs  map[string]bool
	cache map[string]string
}

func (sc *frameworkScan) readText(rel string) (string, bool) {
	rel = path.Clean(filepath.ToSlash(rel))
	if rel == "." || rel == "" || strings.HasPrefix(rel, "..") || strings.HasPrefix(rel, "/") {
		return "", false
	}
	if text, ok := sc.cache[rel]; ok {
		return text, true
	}
	file, err := sc.root.Open(filepath.FromSlash(rel))
	if err != nil {
		return "", false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > frameworkMaxFileBytes {
		return "", false
	}
	data, err := io.ReadAll(io.LimitReader(file, frameworkMaxFileBytes+1))
	if err != nil || len(data) > frameworkMaxFileBytes {
		return "", false
	}
	text := string(data)
	sc.cache[rel] = text
	return text, true
}

func frameworkSkipDir(name string) bool {
	switch name {
	case ".git", ".hg", ".svn", ".idea", ".vscode", ".nativeidea",
		"node_modules", "vendor", "dist", "build", "target", "out",
		".next", ".nuxt", ".svelte-kit", ".astro", ".turbo", ".cache",
		"tmp", "log", ".bundle", "coverage", "__pycache__":
		return true
	}
	return false
}

// DiscoverFrameworks performs a read-only, zero-exec scan of the project for Web, Cucumber,
// Ruby on Rails, and Thymeleaf facets. Safe to run in Restricted/Untrusted Mode.
func (f *Folder) DiscoverFrameworks(ctx context.Context, settings FrameworkSettings) (FrameworkSnapshot, error) {
	settings = NormalizeFrameworkSettings(settings)
	root, err := f.project.open()
	if err != nil {
		return FrameworkSnapshot{}, err
	}
	defer root.Close()

	rules := f.project.fileRules()
	scan := &frameworkScan{
		root:  root,
		dirs:  make(map[string]bool),
		cache: make(map[string]string),
	}
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if walkErr != nil {
			if name != "." && (errors.Is(walkErr, fs.ErrPermission) || errors.Is(walkErr, fs.ErrNotExist)) {
				return nil
			}
			return walkErr
		}
		if name == "." {
			return nil
		}
		if rules.hiddenEntry(name) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			if frameworkSkipDir(entry.Name()) {
				return fs.SkipDir
			}
			scan.dirs[name] = true
			return nil
		}
		if entry.Type().IsRegular() {
			scan.files = append(scan.files, name)
			if len(scan.files) >= frameworkMaxFiles {
				return fs.SkipAll
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, fs.SkipAll) {
		return FrameworkSnapshot{}, err
	}
	slices.Sort(scan.files)

	var snap FrameworkSnapshot
	snap.Web = detectWebFacet(scan, settings.Web)
	snap.Cucumber = detectCucumberFacet(scan, settings.Cucumber)
	snap.Rails = detectRailsFacet(scan, settings.Rails)
	snap.Thymeleaf = detectThymeleafFacet(scan, settings.Thymeleaf)
	return snap, nil
}

func splitListSetting(raw string) []string {
	var out []string
	for part := range strings.FieldsFuncSeq(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n'
	}) {
		part = strings.TrimSpace(part)
		if part != "" && !slices.Contains(out, part) {
			out = append(out, part)
		}
	}
	return out
}

func splitCommandTokens(line string) []string {
	var tokens []string
	var cur strings.Builder
	var quote rune
	escaped := false
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}
	for _, r := range line {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		switch r {
		case '\'', '"':
			quote = r
		case ' ', '\t', '\r', '\n':
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return tokens
}

func isPathUnderDir(rel, dir string) bool {
	rel = path.Clean(filepath.ToSlash(rel))
	dir = strings.TrimSuffix(path.Clean(filepath.ToSlash(dir)), "/")
	if dir == "" || dir == "." {
		return true
	}
	return rel == dir || strings.HasPrefix(rel, dir+"/")
}
