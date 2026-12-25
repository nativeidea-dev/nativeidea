package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/toolpath"
)

// RubyLSPServerChoices lists supported Ruby language server selection modes.
var RubyLSPServerChoices = []string{"auto", "ruby-lsp", "solargraph", "disabled"}

// RubySettings stores Ruby interpreter, Bundler, and project tool settings.
type RubySettings struct {
	InterpreterPath string `json:"interpreterPath"`
	UseBundleExec   bool   `json:"useBundleExec"`
	BundlerPath     string `json:"bundlerPath"`
	RakePath        string `json:"rakePath"`
	RuboCopPath     string `json:"rubocopPath"`
	LSPServer       string `json:"lspServer"` // "auto", "ruby-lsp", "solargraph", "disabled"
	LSPPath         string `json:"lspPath"`
}

// RubyInterpreterCandidate describes a discovered Ruby interpreter on disk.
type RubyInterpreterCandidate struct {
	Path   string
	Source string
}

// RubyProjectTools holds discovered project tool executable paths and versions.
type RubyProjectTools struct {
	BundlerPath    string
	BundlerVersion string
	RakePath       string
	RuboCopPath    string
	LSPPath        string
	LSPKind        string
}

// RubyInterpreterInfo reports validated Ruby interpreter and project tool metadata.
type RubyInterpreterInfo struct {
	Path      string
	Engine    string
	Version   string
	RawOutput string
	Tools     RubyProjectTools
}

// RubyProjectHints holds non-executing metadata read from .ruby-version, Gemfile, and .rubocop.yml.
type RubyProjectHints struct {
	RubyVersionFile    string
	HasGemfile         bool
	GemfileRubyVersion string
	HasRuboCopConfig   bool
}

func DefaultRubySettings() RubySettings {
	return RubySettings{
		UseBundleExec: true,
		LSPServer:     "auto",
	}
}

func NormalizeRubySettings(s RubySettings) RubySettings {
	s.InterpreterPath = strings.TrimSpace(s.InterpreterPath)
	s.BundlerPath = strings.TrimSpace(s.BundlerPath)
	s.RakePath = strings.TrimSpace(s.RakePath)
	s.RuboCopPath = strings.TrimSpace(s.RuboCopPath)
	s.LSPPath = strings.TrimSpace(s.LSPPath)
	s.LSPServer = strings.TrimSpace(s.LSPServer)
	if !slices.Contains(RubyLSPServerChoices, s.LSPServer) {
		s.LSPServer = "auto"
	}
	return s
}

// DiscoverRubyInterpreters locates candidate Ruby binaries from custom path, PATH,
// rbenv, rvm, chruby, asdf, mise, and Homebrew without executing any binaries.
func DiscoverRubyInterpreters(customPath string) []RubyInterpreterCandidate {
	var candidates []RubyInterpreterCandidate
	seen := make(map[string]struct{})
	add := func(path, source string) {
		path = expandUserPath(strings.TrimSpace(path))
		if path == "" || !isExecutableFile(path) || toolpath.IsThirdPartyIDEToolPath(path, "") {
			return
		}
		key := canonicalPathKey(path)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		candidates = append(candidates, RubyInterpreterCandidate{Path: filepath.Clean(path), Source: source})
	}

	if custom := strings.TrimSpace(customPath); custom != "" {
		add(custom, "custom")
	}
	rubyBin := exeName("ruby")
	if path, err := toolpath.LookPathIsolated("ruby", ""); err == nil {
		add(path, "path")
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir != "" {
			add(filepath.Join(dir, rubyBin), "path")
		}
	}
	// rbenv
	rbenvRoot := os.Getenv("RBENV_ROOT")
	if rbenvRoot == "" {
		rbenvRoot = expandUserPath("~/.rbenv")
	}
	if rbenvRoot != "" {
		for _, match := range globSortedDesc(filepath.Join(rbenvRoot, "versions", "*", "bin", rubyBin)) {
			add(match, "rbenv")
		}
		add(filepath.Join(rbenvRoot, "shims", rubyBin), "rbenv")
	}
	// rvm
	if myRuby := os.Getenv("MY_RUBY_HOME"); myRuby != "" {
		add(filepath.Join(myRuby, "bin", rubyBin), "rvm")
	}
	rvmPath := os.Getenv("rvm_path")
	if rvmPath == "" {
		rvmPath = expandUserPath("~/.rvm")
	}
	if rvmPath != "" {
		for _, match := range globSortedDesc(filepath.Join(rvmPath, "rubies", "*", "bin", rubyBin)) {
			add(match, "rvm")
		}
	}
	// chruby
	for _, base := range []string{expandUserPath("~/.rubies"), "/opt/rubies"} {
		if base == "" {
			continue
		}
		for _, match := range globSortedDesc(filepath.Join(base, "*", "bin", rubyBin)) {
			add(match, "chruby")
		}
	}
	// asdf
	asdfRoot := os.Getenv("ASDF_DATA_DIR")
	if asdfRoot == "" {
		asdfRoot = expandUserPath("~/.asdf")
	}
	if asdfRoot != "" {
		for _, match := range globSortedDesc(filepath.Join(asdfRoot, "installs", "ruby", "*", "bin", rubyBin)) {
			add(match, "asdf")
		}
	}
	// mise
	miseRoot := os.Getenv("MISE_DATA_DIR")
	if miseRoot == "" {
		miseRoot = expandUserPath("~/.local/share/mise")
	}
	if miseRoot != "" {
		for _, match := range globSortedDesc(filepath.Join(miseRoot, "installs", "ruby", "*", "bin", rubyBin)) {
			add(match, "mise")
		}
	}
	// Homebrew
	for _, prefix := range []string{"/opt/homebrew", "/usr/local"} {
		add(filepath.Join(prefix, "opt", "ruby", "bin", rubyBin), "homebrew")
		add(filepath.Join(prefix, "bin", rubyBin), "homebrew")
	}
	return candidates
}

// DiscoverRubyProjectTools locates Bundler, Rake, RuboCop, and ruby-lsp/solargraph without executing them.
func DiscoverRubyProjectTools(projectRoot, interpreterPath string, settings RubySettings) RubyProjectTools {
	settings = NormalizeRubySettings(settings)
	binDir := ""
	if interpreterPath != "" {
		binDir = filepath.Dir(interpreterPath)
	}
	findTool := func(configured string, names ...string) (string, string) {
		if configured != "" {
			if resolved, err := resolveToolExecutable(projectRoot, configured, nil); err == nil {
				return resolved, filepath.Base(resolved)
			}
		}
		for _, name := range names {
			if projectRoot != "" {
				binstub := filepath.Join(projectRoot, "bin", exeName(name))
				if isExecutableFile(binstub) {
					return binstub, name
				}
			}
			if binDir != "" {
				sibling := filepath.Join(binDir, exeName(name))
				if isExecutableFile(sibling) {
					return sibling, name
				}
			}
			if path, err := toolpath.LookPathIsolated(name, ""); err == nil {
				return filepath.Clean(path), name
			}
		}
		return "", ""
	}

	var tools RubyProjectTools
	tools.BundlerPath, _ = findTool(settings.BundlerPath, "bundle", "bundler")
	tools.RakePath, _ = findTool(settings.RakePath, "rake")
	tools.RuboCopPath, _ = findTool(settings.RuboCopPath, "rubocop")
	switch settings.LSPServer {
	case "disabled":
		// intentionally empty
	case "ruby-lsp":
		tools.LSPPath, _ = findTool(settings.LSPPath, "ruby-lsp")
		if tools.LSPPath != "" {
			tools.LSPKind = "ruby-lsp"
		}
	case "solargraph":
		tools.LSPPath, _ = findTool(settings.LSPPath, "solargraph")
		if tools.LSPPath != "" {
			tools.LSPKind = "solargraph"
		}
	default: // "auto"
		if settings.LSPPath != "" {
			tools.LSPPath, tools.LSPKind = findTool(settings.LSPPath, "ruby-lsp", "solargraph")
		} else {
			tools.LSPPath, tools.LSPKind = findTool("", "ruby-lsp", "solargraph")
		}
	}
	return tools
}

// ReadRubyProjectHints reads .ruby-version, Gemfile, and .rubocop.yml through the project root without executing anything.
func (f *Folder) ReadRubyProjectHints() RubyProjectHints {
	var hints RubyProjectHints
	if data, ok := readRootRegularFile(f, ".ruby-version", 4096); ok {
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "#") {
				hints.RubyVersionFile = line
				break
			}
		}
	}
	if data, ok := readRootRegularFile(f, "Gemfile", maxToolchainConfigBytes); ok {
		hints.HasGemfile = true
		hints.GemfileRubyVersion = ParseGemfileRubyVersion(string(data))
	}
	hints.HasRuboCopConfig = rootEntryExists(f, ".rubocop.yml")
	return hints
}

var (
	rubyVersionPattern    = regexp.MustCompile(`(?i)\b(ruby|jruby|truffleruby|mruby)\s+([0-9]+\.[0-9]+(?:\.[0-9]+)?(?:p[0-9]+|-[^\s]+)?)`)
	bundlerVersionPattern = regexp.MustCompile(`(?i)Bundler\s+version\s+([0-9]+\.[0-9]+(?:\.[0-9]+)?(?:[^\s]*)?)`)
	gemfileRubyPattern    = regexp.MustCompile(`(?m)^\s*ruby\s+(?:file:\s*["'][^"']+["']|["']([^"']+)["'])`)
)

// ParseRubyVersionOutput extracts engine and version from `ruby -v`.
func ParseRubyVersionOutput(output string) (engine, version string) {
	if match := rubyVersionPattern.FindStringSubmatch(output); len(match) >= 3 {
		return strings.ToLower(match[1]), match[2]
	}
	return "", ""
}

// ParseBundlerVersionOutput extracts the Bundler version from `bundle --version`.
func ParseBundlerVersionOutput(output string) string {
	if match := bundlerVersionPattern.FindStringSubmatch(output); len(match) >= 2 {
		return match[1]
	}
	return ""
}

// ParseGemfileRubyVersion extracts a `ruby "..."` declaration from a Gemfile.
func ParseGemfileRubyVersion(content string) string {
	if match := gemfileRubyPattern.FindStringSubmatch(content); len(match) >= 2 {
		return strings.TrimSpace(match[1])
	}
	return ""
}

// ProbeRubyInterpreter validates a Ruby interpreter and project tools for a trusted project.
// It strictly enforces RequireTrust before invoking any external binary.
func (f *Folder) ProbeRubyInterpreter(ctx context.Context, settings RubySettings) (RubyInterpreterInfo, error) {
	if f == nil {
		return RubyInterpreterInfo{}, ErrRestricted
	}
	if err := f.RequireTrust(); err != nil {
		return RubyInterpreterInfo{}, err
	}
	settings = NormalizeRubySettings(settings)
	resolved, err := resolveToolExecutable(f.Path, settings.InterpreterPath, func() string {
		if list := DiscoverRubyInterpreters(""); len(list) > 0 {
			return list[0].Path
		}
		return ""
	})
	if err != nil {
		return RubyInterpreterInfo{}, fmt.Errorf("Ruby interpreter not found: %w", err)
	}
	out, err := runToolCommand(ctx, f.Path, resolved, "-v")
	if err != nil {
		return RubyInterpreterInfo{}, fmt.Errorf("failed to run Ruby interpreter %s: %w", resolved, err)
	}
	engine, version := ParseRubyVersionOutput(out)
	if version == "" {
		return RubyInterpreterInfo{}, fmt.Errorf("could not parse Ruby version from %s", resolved)
	}
	tools := DiscoverRubyProjectTools(f.Path, resolved, settings)
	if tools.BundlerPath != "" {
		if bout, berr := runToolCommand(ctx, f.Path, tools.BundlerPath, "--version"); berr == nil {
			tools.BundlerVersion = ParseBundlerVersionOutput(bout)
		}
	}
	return RubyInterpreterInfo{
		Path:      resolved,
		Engine:    engine,
		Version:   version,
		RawOutput: strings.TrimSpace(out),
		Tools:     tools,
	}, nil
}
