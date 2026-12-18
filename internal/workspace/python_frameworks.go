package workspace

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// DjangoURLPattern describes a named URL route discovered in a Django urls.py file.
type DjangoURLPattern struct {
	Name      string
	Namespace string
	FullName  string
	Path      string // project-relative path to urls.py
	Line      int    // 0-based line
	Column    int    // 0-based UTF-16 column
}

// DjangoProjectInfo captures static metadata discovered from a Django project.
type DjangoProjectInfo struct {
	ManagePy        string // project-relative path to manage.py
	SettingsModule  string // e.g. "mysite.settings"
	SettingsPath    string // project-relative path to settings.py
	TemplateDirs    []string
	ManagementTasks []string // built-in + custom manage.py subcommands
	URLPatterns     []DjangoURLPattern
	HasModels       bool
	HasDjangoTypes  bool
}

// PythonWebFrameworks summarizes detected Python web frameworks and async workers.
type PythonWebFrameworks struct {
	Django         *DjangoProjectInfo
	FlaskApp       string // e.g. "app.py" or "app:create_app"
	FlaskTemplates []string
	FastAPIApp     string // e.g. "main:app"
	CeleryApp      string // e.g. "proj.celery" or "tasks"
}

// PythonFrameworkCompletion is a completion candidate for Django URL names or template paths.
type PythonFrameworkCompletion struct {
	Label  string
	Detail string
	Kind   string // "url" or "template"
}

var (
	djangoSettingsDefaultRE = regexp.MustCompile(`DJANGO_SETTINGS_MODULE["']\s*,\s*["']([A-Za-z0-9_.]+)["']`)
	djangoAppNameRE         = regexp.MustCompile(`(?m)^\s*app_name\s*=\s*["']([A-Za-z0-9_\-]+)["']`)
	djangoURLNameRE         = regexp.MustCompile(`\bname\s*=\s*["']([A-Za-z0-9_\-:]+)["']`)
	djangoTemplateDirsRE    = regexp.MustCompile(`['"]DIRS['"]\s*:\s*\[([^\]]*)\]`)
	quotedStringLiteralRE   = regexp.MustCompile(`["']([^"']+)["']`)

	flaskAppInstRE   = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*)\s*=\s*Flask\s*\(`)
	flaskFactoryRE   = regexp.MustCompile(`def\s+(create_app)\s*\(`)
	fastAPIAppInstRE = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*)\s*=\s*FastAPI\s*\(`)
	celeryAppInstRE  = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*)\s*=\s*Celery\s*\(`)

	djangoReverseCallRE    = regexp.MustCompile(`\b(?:reverse|reverse_lazy|redirect)\s*\(\s*(?:viewname\s*=\s*)?["']([^"']*)["']`)
	djangoRenderCallRE     = regexp.MustCompile(`\brender\s*\([^,\n]+,\s*(?:template_name\s*=\s*)?["']([^"']*)["']`)
	flaskRenderTemplateRE  = regexp.MustCompile(`\brender_template\s*\(\s*(?:template_name_or_list\s*=\s*)?["']([^"']*)["']`)
	templateNameAttrRE     = regexp.MustCompile(`\btemplate_name\s*=\s*["']([^"']*)["']`)
	templateTagURLRE       = regexp.MustCompile(`\{%\s*url\s+["']([^"']+)["']`)
	templateTagExtendsRE   = regexp.MustCompile(`\{%\s*(?:extends|include)\s+["']([^"']+)["']`)
	djangoModelsBaseRE     = regexp.MustCompile(`\bmodels\.Model\b`)
	pythonTemplateExtsList = []string{".html", ".htm", ".djhtml", ".jinja", ".jinja2", ".j2"}
)

var standardDjangoManageTasks = []string{
	"runserver",
	"migrate",
	"makemigrations",
	"test",
	"check",
	"shell",
	"createsuperuser",
	"collectstatic",
	"showmigrations",
	"dbshell",
	"flush",
}

// IsPythonTemplateFile reports whether path is a Django or Jinja2/Flask template file.
func IsPythonTemplateFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(path)))
	return slices.Contains(pythonTemplateExtsList, ext)
}

func skipFrameworkWalkDir(name string) bool {
	switch name {
	case ".git", ".venv", "venv", ".conda", "env", "__pycache__", "node_modules", ".pytest_cache", ".mypy_cache", ".ruff_cache", "dist", "build", ".tox":
		return true
	}
	return false
}

// DetectDjangoProject inspects root for manage.py, settings.py, templates, URLs, and management tasks.
func DetectDjangoProject(root string) *DjangoProjectInfo {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	manageRel := ""
	if info, err := os.Stat(filepath.Join(root, "manage.py")); err == nil && !info.IsDir() {
		manageRel = "manage.py"
	} else {
		// Check one level deep (e.g. src/manage.py or backend/manage.py)
		if entries, err := os.ReadDir(root); err == nil {
			for _, e := range entries {
				if !e.IsDir() || skipFrameworkWalkDir(e.Name()) {
					continue
				}
				cand := filepath.Join(e.Name(), "manage.py")
				if st, sErr := os.Stat(filepath.Join(root, cand)); sErr == nil && !st.IsDir() {
					manageRel = filepath.ToSlash(cand)
					break
				}
			}
		}
	}

	var settingsModule string
	if manageRel != "" {
		if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(manageRel))); err == nil {
			if m := djangoSettingsDefaultRE.FindSubmatch(data); len(m) > 1 {
				settingsModule = string(m[1])
			}
		}
	}

	var settingsRel string
	if settingsModule != "" {
		parts := strings.Split(settingsModule, ".")
		baseDir := filepath.Dir(filepath.FromSlash(manageRel))
		cand := filepath.Join(append([]string{baseDir}, parts...)...) + ".py"
		if st, err := os.Stat(filepath.Join(root, cand)); err == nil && !st.IsDir() {
			settingsRel = filepath.ToSlash(filepath.Clean(cand))
		} else {
			pkgCand := filepath.Join(append([]string{baseDir}, append(parts, "__init__.py")...)...)
			if st, err := os.Stat(filepath.Join(root, pkgCand)); err == nil && !st.IsDir() {
				settingsRel = filepath.ToSlash(filepath.Clean(pkgCand))
			}
		}
	}

	var templateDirs []string
	var customTasks []string
	var urlPatterns []DjangoURLPattern
	hasModels := false
	foundSettings := settingsRel != ""

	_ = filepath.WalkDir(root, func(fullPath string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if fullPath != root && skipFrameworkWalkDir(d.Name()) {
				return filepath.SkipDir
			}
			rel, rErr := filepath.Rel(root, fullPath)
			if rErr == nil && d.Name() == "templates" {
				templateDirs = append(templateDirs, filepath.ToSlash(rel))
			}
			return nil
		}
		rel, rErr := filepath.Rel(root, fullPath)
		if rErr != nil {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		base := d.Name()

		if base == "settings.py" && !foundSettings {
			if data, rErr := os.ReadFile(fullPath); rErr == nil {
				text := string(data)
				if strings.Contains(text, "INSTALLED_APPS") || strings.Contains(text, "ROOT_URLCONF") || strings.Contains(text, "MIDDLEWARE") {
					settingsRel = slashRel
					foundSettings = true
					if settingsModule == "" {
						mod := strings.TrimSuffix(slashRel, ".py")
						settingsModule = strings.ReplaceAll(mod, "/", ".")
					}
				}
			}
		}
		if base == "urls.py" {
			if data, rErr := os.ReadFile(fullPath); rErr == nil {
				urlPatterns = append(urlPatterns, parseDjangoURLPatterns(slashRel, string(data))...)
			}
		}
		if base == "models.py" || strings.Contains(slashRel, "/models/") && strings.HasSuffix(base, ".py") {
			if !hasModels {
				if data, rErr := os.ReadFile(fullPath); rErr == nil && djangoModelsBaseRE.Match(data) {
					hasModels = true
				}
			}
		}
		// Discover custom management commands: <app>/management/commands/<cmd>.py
		if strings.Contains(slashRel, "/management/commands/") && strings.HasSuffix(base, ".py") && !strings.HasPrefix(base, "_") {
			cmdName := strings.TrimSuffix(base, ".py")
			if !slices.Contains(customTasks, cmdName) {
				customTasks = append(customTasks, cmdName)
			}
		}
		return nil
	})

	if manageRel == "" && settingsRel == "" {
		return nil
	}

	// Also parse TEMPLATES DIRS from settings.py if present.
	if settingsRel != "" {
		if data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(settingsRel))); err == nil {
			for _, m := range djangoTemplateDirsRE.FindAllStringSubmatch(string(data), -1) {
				for _, lit := range quotedStringLiteralRE.FindAllStringSubmatch(m[1], -1) {
					cand := strings.Trim(lit[1], "/\\")
					if cand == "" {
						continue
					}
					if st, sErr := os.Stat(filepath.Join(root, filepath.FromSlash(cand))); sErr == nil && st.IsDir() {
						if !slices.Contains(templateDirs, cand) {
							templateDirs = append(templateDirs, cand)
						}
					}
				}
			}
		}
	}

	sort.Strings(templateDirs)
	sort.Strings(customTasks)
	tasks := make([]string, 0, len(standardDjangoManageTasks)+len(customTasks))
	tasks = append(tasks, standardDjangoManageTasks...)
	for _, ct := range customTasks {
		if !slices.Contains(tasks, ct) {
			tasks = append(tasks, ct)
		}
	}

	return &DjangoProjectInfo{
		ManagePy:        manageRel,
		SettingsModule:  settingsModule,
		SettingsPath:    settingsRel,
		TemplateDirs:    templateDirs,
		ManagementTasks: tasks,
		URLPatterns:     urlPatterns,
		HasModels:       hasModels,
	}
}

// DjangoHasTypesPackage reports whether django-types or django-stubs is installed in sitePackages.
func DjangoHasTypesPackage(sitePackages []string) bool {
	pkgs, err := ScanPythonPackages(sitePackages)
	if err != nil {
		return false
	}
	for _, pkg := range pkgs {
		if pkg.NormalizedName == "django-types" || pkg.NormalizedName == "django-stubs" {
			return true
		}
	}
	return false
}

func parseDjangoURLPatterns(relPath, source string) []DjangoURLPattern {
	var namespace string
	if m := djangoAppNameRE.FindStringSubmatch(source); len(m) > 1 {
		namespace = m[1]
	}
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	var out []DjangoURLPattern
	for lineIdx, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		for _, loc := range djangoURLNameRE.FindAllStringSubmatchIndex(line, -1) {
			name := line[loc[2]:loc[3]]
			full := name
			if namespace != "" && !strings.Contains(name, ":") {
				full = namespace + ":" + name
			}
			out = append(out, DjangoURLPattern{
				Name:      name,
				Namespace: namespace,
				FullName:  full,
				Path:      relPath,
				Line:      lineIdx,
				Column:    utf16Column(line, loc[2]),
			})
		}
	}
	return out
}

// DetectPythonWebFrameworks inspects root for Django, Flask, FastAPI, and Celery apps.
func DetectPythonWebFrameworks(root string) PythonWebFrameworks {
	var out PythonWebFrameworks
	if strings.TrimSpace(root) == "" {
		return out
	}
	out.Django = DetectDjangoProject(root)

	if st, err := os.Stat(filepath.Join(root, "templates")); err == nil && st.IsDir() {
		out.FlaskTemplates = append(out.FlaskTemplates, "templates")
	}

	candidates := []string{
		"app.py", "main.py", "wsgi.py", "asgi.py", "run.py", "server.py", "celery.py", "tasks.py", "worker.py",
	}
	// Also scan one subdirectory deep for app/main.py, src/main.py, <pkg>/celery.py, etc.
	if entries, err := os.ReadDir(root); err == nil {
		for _, e := range entries {
			if !e.IsDir() || skipFrameworkWalkDir(e.Name()) {
				continue
			}
			for _, base := range []string{"__init__.py", "app.py", "main.py", "celery.py", "tasks.py"} {
				rel := filepath.ToSlash(filepath.Join(e.Name(), base))
				candidates = append(candidates, rel)
			}
			if st, sErr := os.Stat(filepath.Join(root, e.Name(), "templates")); sErr == nil && st.IsDir() {
				rel := filepath.ToSlash(filepath.Join(e.Name(), "templates"))
				if !slices.Contains(out.FlaskTemplates, rel) {
					out.FlaskTemplates = append(out.FlaskTemplates, rel)
				}
			}
		}
	}

	for _, rel := range candidates {
		full := filepath.Join(root, filepath.FromSlash(rel))
		data, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		text := string(data)
		modName := pythonModuleNameFromRelPath(rel)

		if out.FlaskApp == "" && (strings.Contains(text, "from flask") || strings.Contains(text, "import flask")) {
			if m := flaskAppInstRE.FindStringSubmatch(text); len(m) > 1 {
				out.FlaskApp = modName + ":" + m[1]
			} else if flaskFactoryRE.MatchString(text) {
				out.FlaskApp = modName + ":create_app"
			}
		}
		if out.FastAPIApp == "" && (strings.Contains(text, "from fastapi") || strings.Contains(text, "import fastapi")) {
			if m := fastAPIAppInstRE.FindStringSubmatch(text); len(m) > 1 {
				out.FastAPIApp = modName + ":" + m[1]
			}
		}
		if out.CeleryApp == "" && (strings.Contains(text, "from celery") || strings.Contains(text, "import celery")) {
			if m := celeryAppInstRE.FindStringSubmatch(text); len(m) > 1 {
				out.CeleryApp = modName
			}
		}
	}

	// Check .flaskenv for explicit FLASK_APP.
	if data, err := os.ReadFile(filepath.Join(root, ".flaskenv")); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if k, v, ok := strings.Cut(line, "="); ok && strings.TrimSpace(k) == "FLASK_APP" {
				v = strings.Trim(strings.TrimSpace(v), `"'`)
				if v != "" {
					out.FlaskApp = v
				}
			}
		}
	}

	return out
}

func pythonModuleNameFromRelPath(rel string) string {
	slash := filepath.ToSlash(filepath.Clean(rel))
	slash = strings.TrimPrefix(slash, "./")
	if strings.HasSuffix(slash, "/__init__.py") {
		slash = strings.TrimSuffix(slash, "/__init__.py")
	} else {
		slash = strings.TrimSuffix(slash, ".py")
	}
	return strings.ReplaceAll(slash, "/", ".")
}

// DiscoverPythonTemplateFiles returns project-relative template lookup names (e.g. "blog/detail.html")
// mapped to their project-relative file path (e.g. "blog/templates/blog/detail.html").
func DiscoverPythonTemplateFiles(root string, extraDirs []string) map[string]string {
	result := make(map[string]string)
	if strings.TrimSpace(root) == "" {
		return result
	}
	dirs := slices.Clone(extraDirs)
	_ = filepath.WalkDir(root, func(fullPath string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if fullPath != root && skipFrameworkWalkDir(d.Name()) {
				return filepath.SkipDir
			}
			if d.Name() == "templates" {
				if rel, rErr := filepath.Rel(root, fullPath); rErr == nil {
					slash := filepath.ToSlash(rel)
					if !slices.Contains(dirs, slash) {
						dirs = append(dirs, slash)
					}
				}
			}
		}
		return nil
	})
	sort.Strings(dirs)
	for _, dir := range dirs {
		absDir := filepath.Join(root, filepath.FromSlash(dir))
		_ = filepath.WalkDir(absDir, func(fullPath string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if !IsPythonTemplateFile(fullPath) {
				return nil
			}
			tplName, rErr := filepath.Rel(absDir, fullPath)
			if rErr != nil {
				return nil
			}
			projRel, pErr := filepath.Rel(root, fullPath)
			if pErr != nil {
				return nil
			}
			key := filepath.ToSlash(tplName)
			if _, exists := result[key]; !exists {
				result[key] = filepath.ToSlash(projRel)
			}
			return nil
		})
	}
	return result
}

type frameworkStringContext struct {
	kind  string // "url" or "template"
	value string
}

func frameworkStringAtPosition(source string, pos Position) (frameworkStringContext, bool) {
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	if pos.Line < 0 || pos.Line >= len(lines) {
		return frameworkStringContext{}, false
	}
	line := lines[pos.Line]
	byteCol := utf16ColToByteOffset(line, pos.Column)

	matchIn := func(re *regexp.Regexp, kind string) (frameworkStringContext, bool) {
		for _, m := range re.FindAllStringSubmatchIndex(line, -1) {
			if len(m) < 4 {
				continue
			}
			// Include quote boundaries so caret right inside or at end of string matches.
			if byteCol >= m[2]-1 && byteCol <= m[3]+1 {
				return frameworkStringContext{kind: kind, value: line[m[2]:m[3]]}, true
			}
		}
		return frameworkStringContext{}, false
	}

	if ctx, ok := matchIn(djangoReverseCallRE, "url"); ok {
		return ctx, true
	}
	if ctx, ok := matchIn(templateTagURLRE, "url"); ok {
		return ctx, true
	}
	if ctx, ok := matchIn(djangoRenderCallRE, "template"); ok {
		return ctx, true
	}
	if ctx, ok := matchIn(flaskRenderTemplateRE, "template"); ok {
		return ctx, true
	}
	if ctx, ok := matchIn(templateNameAttrRE, "template"); ok {
		return ctx, true
	}
	if ctx, ok := matchIn(templateTagExtendsRE, "template"); ok {
		return ctx, true
	}
	return frameworkStringContext{}, false
}

// ResolvePythonFrameworkNavigation resolves Go-to-Definition for Django reverse()/render()
// and Flask render_template() calls, as well as template {% url %}/{% extends %}/{% include %} tags.
func ResolvePythonFrameworkNavigation(root, filePath, source string, pos Position) []SourceLocation {
	ctx, ok := frameworkStringAtPosition(source, pos)
	if !ok || strings.TrimSpace(ctx.value) == "" {
		return nil
	}
	switch ctx.kind {
	case "url":
		info := DetectDjangoProject(root)
		if info == nil {
			return nil
		}
		var out []SourceLocation
		for _, pat := range info.URLPatterns {
			if pat.FullName == ctx.value || pat.Name == ctx.value {
				out = append(out, SourceLocation{
					Path:  pat.Path,
					Start: Position{Line: pat.Line, Column: pat.Column},
					End:   Position{Line: pat.Line, Column: pat.Column + len(pat.Name)},
				})
			}
		}
		return out
	case "template":
		var extraDirs []string
		if info := DetectDjangoProject(root); info != nil {
			extraDirs = info.TemplateDirs
		}
		templates := DiscoverPythonTemplateFiles(root, extraDirs)
		if rel, found := templates[ctx.value]; found {
			return []SourceLocation{{Path: rel, Start: Position{Line: 0, Column: 0}, End: Position{Line: 0, Column: 0}}}
		}
		// Fallback: direct relative path inside project
		clean := filepath.Clean(filepath.FromSlash(ctx.value))
		if filepath.IsLocal(clean) {
			if st, err := os.Stat(filepath.Join(root, clean)); err == nil && !st.IsDir() {
				return []SourceLocation{{Path: filepath.ToSlash(clean), Start: Position{Line: 0, Column: 0}, End: Position{Line: 0, Column: 0}}}
			}
		}
	}
	return nil
}

// CompletePythonFrameworkStrings returns URL name or template name completions at pos.
func CompletePythonFrameworkStrings(root, filePath, source string, pos Position) []PythonFrameworkCompletion {
	ctx, ok := frameworkStringAtPosition(source, pos)
	if !ok {
		return nil
	}
	prefix := strings.ToLower(ctx.value)
	var out []PythonFrameworkCompletion
	switch ctx.kind {
	case "url":
		info := DetectDjangoProject(root)
		if info == nil {
			return nil
		}
		seen := make(map[string]bool)
		for _, pat := range info.URLPatterns {
			label := pat.FullName
			if label == "" {
				label = pat.Name
			}
			if seen[label] {
				continue
			}
			if prefix == "" || strings.Contains(strings.ToLower(label), prefix) {
				seen[label] = true
				out = append(out, PythonFrameworkCompletion{
					Label:  label,
					Detail: pat.Path,
					Kind:   "url",
				})
			}
		}
	case "template":
		var extraDirs []string
		if info := DetectDjangoProject(root); info != nil {
			extraDirs = info.TemplateDirs
		}
		templates := DiscoverPythonTemplateFiles(root, extraDirs)
		keys := make([]string, 0, len(templates))
		for k := range templates {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if prefix == "" || strings.Contains(strings.ToLower(k), prefix) {
				out = append(out, PythonFrameworkCompletion{
					Label:  k,
					Detail: templates[k],
					Kind:   "template",
				})
			}
		}
	}
	return out
}

// PythonTemplateDAPMapping returns the resolved absolute template path and the debugpy
// template debugging flags (django / jinja) needed to hit breakpoints in Django/Jinja2/Flask templates.
func PythonTemplateDAPMapping(projectRoot, relPath, framework string) (absPath string, django, jinja bool) {
	if filepath.IsAbs(relPath) {
		absPath = filepath.Clean(relPath)
	} else if projectRoot != "" {
		absPath = filepath.Clean(filepath.Join(projectRoot, filepath.FromSlash(relPath)))
	} else {
		absPath = filepath.Clean(relPath)
	}
	ext := strings.ToLower(filepath.Ext(absPath))
	switch strings.ToLower(strings.TrimSpace(framework)) {
	case "django", "django-server", "django-test":
		django = true
	case "flask", "fastapi", "jinja", "jinja2":
		jinja = true
	default:
		if ext == ".djhtml" {
			django = true
		} else if IsPythonTemplateFile(absPath) {
			if DetectDjangoProject(projectRoot) != nil {
				django = true
			} else {
				jinja = true
			}
		}
	}
	return absPath, django, jinja
}

func utf16Column(line string, byteOffset int) int {
	if byteOffset > len(line) {
		byteOffset = len(line)
	}
	col := 0
	for _, r := range line[:byteOffset] {
		if r > 0xFFFF {
			col += 2
		} else {
			col++
		}
	}
	return col
}

func utf16ColToByteOffset(line string, col int) int {
	if col <= 0 {
		return 0
	}
	cur := 0
	for i, r := range line {
		if cur >= col {
			return i
		}
		if r > 0xFFFF {
			cur += 2
		} else {
			cur++
		}
	}
	return len(line)
}
