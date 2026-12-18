package workspace

import (
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// PHPLSPServers lists selectable PHP language servers (including PHPantom).
var PHPLSPServers = []string{"auto", "intelephense", "phpactor", "phpantom"}

// --- Blade & Twig Template Navigation ---

var (
	bladeDirectiveRe = regexp.MustCompile(`@(?:extends|include|includeIf|includeWhen|includeUnless|includeFirst|each|component)\s*\(\s*['"]([^'"]+)['"]`)
	bladeComponentRe = regexp.MustCompile(`<x-([a-zA-Z0-9_.:-]+)`)
	twigTagRe        = regexp.MustCompile(`\{%-?\s*(?:extends|include|embed|use|import|from)\s+['"]([^'"]+)['"]`)
)

// ResolveBladeTemplatePath resolves a Blade view name (e.g. "layouts.app" or "components.alert")
// to candidate project-relative paths.
func ResolveBladeTemplatePath(viewName string) []string {
	viewName = strings.TrimSpace(viewName)
	if viewName == "" {
		return nil
	}
	// Strip namespace prefix like "mail::header" -> "header"
	if _, after, ok := strings.Cut(viewName, "::"); ok {
		viewName = after
	}
	rel := strings.ReplaceAll(viewName, ".", "/")
	if !strings.HasSuffix(strings.ToLower(rel), ".blade.php") {
		rel += ".blade.php"
	}
	return []string{
		path.Clean("resources/views/" + rel),
		path.Clean("views/" + rel),
		path.Clean(rel),
	}
}

// ResolveTwigTemplatePath resolves a Twig template reference (e.g. "base.html.twig" or "@App/home.html.twig")
// to candidate project-relative paths.
func ResolveTwigTemplatePath(templateRef, currentDir string) []string {
	templateRef = strings.TrimSpace(templateRef)
	if templateRef == "" {
		return nil
	}
	if strings.HasPrefix(templateRef, "@") {
		if _, after, ok := strings.Cut(templateRef[1:], "/"); ok {
			templateRef = after
		}
	}
	var candidates []string
	add := func(p string) {
		p = path.Clean(strings.ReplaceAll(p, `\`, "/"))
		if p != "" && p != "." && !strings.HasPrefix(p, "../") && !slices.Contains(candidates, p) {
			candidates = append(candidates, p)
		}
	}
	if currentDir != "" && currentDir != "." {
		add(path.Join(currentDir, templateRef))
	}
	add(path.Join("templates", templateRef))
	add(path.Join("views", templateRef))
	add(path.Join("app/Resources/views", templateRef))
	add(templateRef)
	return candidates
}

// FindPHPTemplateTarget resolves a Blade or Twig template reference on line (zero-based)
// to an existing project file.
func (f *Folder) FindPHPTemplateTarget(relPath, source string, line int) (string, bool) {
	if f == nil || f.project == nil {
		return "", false
	}
	lines := strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")
	if line < 0 || line >= len(lines) {
		return "", false
	}
	text := lines[line]
	lower := strings.ToLower(relPath)
	var candidates []string

	if strings.HasSuffix(lower, ".blade.php") || strings.HasSuffix(lower, ".php") {
		if m := bladeDirectiveRe.FindStringSubmatch(text); m != nil {
			candidates = append(candidates, ResolveBladeTemplatePath(m[1])...)
		} else if m := bladeComponentRe.FindStringSubmatch(text); m != nil {
			comp := strings.ReplaceAll(m[1], ".", "/")
			candidates = append(candidates, ResolveBladeTemplatePath("components."+comp)...)
		}
	}
	if strings.HasSuffix(lower, ".twig") || strings.HasSuffix(lower, ".php") {
		if m := twigTagRe.FindStringSubmatch(text); m != nil {
			curDir := path.Dir(strings.ReplaceAll(relPath, `\`, "/"))
			candidates = append(candidates, ResolveTwigTemplatePath(m[1], curDir)...)
		}
	}
	if len(candidates) == 0 {
		return "", false
	}

	root, err := f.project.open()
	if err != nil {
		return "", false
	}
	defer root.Close()
	for _, cand := range candidates {
		info, statErr := root.Lstat(filepath.FromSlash(cand))
		if statErr == nil && info.Mode().IsRegular() {
			return cand, true
		}
	}
	return "", false
}

// HasSymfonyProject reports whether symfony.lock or bin/console exists in the folder.
func (f *Folder) HasSymfonyProject() bool {
	if f == nil || f.project == nil {
		return false
	}
	if _, ok := readRootRegularFile(f, "symfony.lock", 64); ok {
		return true
	}
	if _, ok := readRootRegularFile(f, "bin/console", 64); ok {
		return true
	}
	return false
}

// PHPDockerCommand describes a direct-argv Docker Compose command for PHP tooling.
type PHPDockerCommand struct {
	Executable string
	Args       []string
}

// BuildPHPDockerCommand builds a `docker compose run --rm` or `docker compose exec`
// command for running Xdebug-enabled PHP, PHPStan, or PHP-CS-Fixer inside a Compose service.
func BuildPHPDockerCommand(settings PHPSettings, tool string, extraArgs []string) (PHPDockerCommand, bool) {
	service := strings.TrimSpace(settings.DockerService)
	if service == "" {
		return PHPDockerCommand{}, false
	}
	args := []string{"compose"}
	if composeFile := strings.TrimSpace(settings.DockerComposeFile); composeFile != "" {
		args = append(args, "-f", composeFile)
	}
	args = append(args, "run", "--rm")

	switch strings.ToLower(strings.TrimSpace(tool)) {
	case "xdebug", "php-xdebug":
		port := settings.XdebugPort
		if port <= 0 {
			port = DefaultPHPXdebugPort
		}
		args = append(args,
			"-e", "XDEBUG_MODE=debug",
			"-e", "XDEBUG_CONFIG=client_host=host.docker.internal client_port="+strconvItoa(port),
			service, "php",
		)
	case "phpstan":
		args = append(args, service, "vendor/bin/phpstan", "analyse")
	case "php-cs-fixer":
		args = append(args, service, "vendor/bin/php-cs-fixer", "fix")
	default:
		args = append(args, service, tool)
	}
	args = append(args, extraArgs...)
	return PHPDockerCommand{Executable: "docker", Args: args}, true
}

func strconvItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [20]byte
	i := len(digits)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		digits[i] = '-'
	}
	return string(digits[i:])
}
