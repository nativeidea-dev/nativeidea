package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

const (
	DefaultPHPXdebugPort       = 9003
	DefaultPHPZendDebuggerPort = 10137
	DefaultPHPMaxConnections   = 3
	maxToolchainConfigBytes    = 1 << 20 // 1 MiB
	maxToolchainOutputBytes    = 256 << 10
)

// PHPLanguageLevels lists the selectable PHP language levels in ascending order.
var PHPLanguageLevels = []string{"5.6", "7.0", "7.1", "7.2", "7.3", "7.4", "8.0", "8.1", "8.2", "8.3", "8.4", "8.5"}

// PHPPathMapping maps a local project path to a remote/server path during PHP debugging.
type PHPPathMapping struct {
	LocalPath  string `json:"localPath"`
	RemotePath string `json:"remotePath"`
}

// PHPSettings stores PHP CLI interpreter, language level, LSP server, Composer, Docker Compose, and debugger settings.
type PHPSettings struct {
	InterpreterPath            string           `json:"interpreterPath"`
	LanguageLevel              string           `json:"languageLevel"`
	LSPServer                  string           `json:"lspServer,omitempty"`
	ComposerPath               string           `json:"composerPath"`
	DockerComposeFile          string           `json:"dockerComposeFile,omitempty"`
	DockerService              string           `json:"dockerService,omitempty"`
	XdebugPort                 int              `json:"xdebugPort"`
	ZendDebuggerPort           int              `json:"zendDebuggerPort"`
	BreakAtFirstLine           bool             `json:"breakAtFirstLine"`
	MaxSimultaneousConnections int              `json:"maxSimultaneousConnections"`
	PathMappings               []PHPPathMapping `json:"pathMappings,omitempty"`
	IncludePaths               []string         `json:"includePaths,omitempty"`
	AdditionalStubs            []string         `json:"additionalStubs,omitempty"`
	PHPStanConfig              string           `json:"phpstanConfig,omitempty"`
	RunTarget                  string           `json:"runTarget,omitempty"`
}

// PHPInterpreterCandidate describes a discovered PHP interpreter on disk.
type PHPInterpreterCandidate struct {
	Path   string
	Source string
}

// PHPInterpreterInfo reports validated PHP interpreter, debugger extension, and Composer metadata.
type PHPInterpreterInfo struct {
	Path            string
	Version         string
	LanguageLevel   string
	DebuggerKind    string // "xdebug", "zend", or ""
	DebuggerVersion string
	ComposerPath    string
	ComposerVersion string
	RawOutput       string
}

// PHPProjectHints holds non-executing metadata read from composer.json.
type PHPProjectHints struct {
	HasComposerJSON        bool
	PHPConstraint          string
	SuggestedLanguageLevel string
}

func DefaultPHPSettings() PHPSettings {
	return PHPSettings{
		LSPServer:                  "auto",
		XdebugPort:                 DefaultPHPXdebugPort,
		ZendDebuggerPort:           DefaultPHPZendDebuggerPort,
		MaxSimultaneousConnections: DefaultPHPMaxConnections,
	}
}

func NormalizePHPSettings(s PHPSettings) PHPSettings {
	s.InterpreterPath = strings.TrimSpace(s.InterpreterPath)
	s.ComposerPath = strings.TrimSpace(s.ComposerPath)
	s.LanguageLevel = strings.TrimSpace(s.LanguageLevel)
	s.LSPServer = strings.ToLower(strings.TrimSpace(s.LSPServer))
	if !slices.Contains(PHPLSPServers, s.LSPServer) {
		s.LSPServer = "auto"
	}
	s.DockerComposeFile = strings.TrimSpace(s.DockerComposeFile)
	s.DockerService = strings.TrimSpace(s.DockerService)
	s.PHPStanConfig = strings.TrimSpace(s.PHPStanConfig)
	s.RunTarget = strings.TrimSpace(s.RunTarget)
	cleanStrings := func(items []string) []string {
		var out []string
		for _, item := range items {
			if v := strings.TrimSpace(item); v != "" && !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
		return out
	}
	s.IncludePaths = cleanStrings(s.IncludePaths)
	s.AdditionalStubs = cleanStrings(s.AdditionalStubs)
	if s.LanguageLevel != "" && !slices.Contains(PHPLanguageLevels, s.LanguageLevel) {
		s.LanguageLevel = ""
	}
	if s.XdebugPort <= 0 {
		s.XdebugPort = DefaultPHPXdebugPort
	}
	if s.ZendDebuggerPort <= 0 {
		s.ZendDebuggerPort = DefaultPHPZendDebuggerPort
	}
	if s.MaxSimultaneousConnections <= 0 {
		s.MaxSimultaneousConnections = DefaultPHPMaxConnections
	}
	if len(s.PathMappings) > 0 {
		cleaned := make([]PHPPathMapping, 0, len(s.PathMappings))
		for _, mapping := range s.PathMappings {
			local := strings.TrimSpace(mapping.LocalPath)
			remote := strings.TrimSpace(mapping.RemotePath)
			if local == "" && remote == "" {
				continue
			}
			cleaned = append(cleaned, PHPPathMapping{LocalPath: local, RemotePath: remote})
		}
		s.PathMappings = cleaned
	} else {
		s.PathMappings = nil
	}
	return s
}

func ClonePHPSettings(s PHPSettings) PHPSettings {
	s.PathMappings = slices.Clone(s.PathMappings)
	s.IncludePaths = slices.Clone(s.IncludePaths)
	s.AdditionalStubs = slices.Clone(s.AdditionalStubs)
	return s
}

func EqualPHPSettings(a, b PHPSettings) bool {
	return a.InterpreterPath == b.InterpreterPath &&
		a.LanguageLevel == b.LanguageLevel &&
		a.LSPServer == b.LSPServer &&
		a.ComposerPath == b.ComposerPath &&
		a.DockerComposeFile == b.DockerComposeFile &&
		a.DockerService == b.DockerService &&
		a.XdebugPort == b.XdebugPort &&
		a.ZendDebuggerPort == b.ZendDebuggerPort &&
		a.BreakAtFirstLine == b.BreakAtFirstLine &&
		a.MaxSimultaneousConnections == b.MaxSimultaneousConnections &&
		a.PHPStanConfig == b.PHPStanConfig &&
		a.RunTarget == b.RunTarget &&
		slices.Equal(a.IncludePaths, b.IncludePaths) &&
		slices.Equal(a.AdditionalStubs, b.AdditionalStubs) &&
		slices.Equal(a.PathMappings, b.PathMappings)
}

func ValidatePHPSettings(s PHPSettings) error {
	if s.XdebugPort < 1 || s.XdebugPort > 65535 {
		return fmt.Errorf("Xdebug port must be between 1 and 65535")
	}
	if s.ZendDebuggerPort < 1 || s.ZendDebuggerPort > 65535 {
		return fmt.Errorf("Zend Debugger port must be between 1 and 65535")
	}
	if s.MaxSimultaneousConnections < 1 || s.MaxSimultaneousConnections > 100 {
		return fmt.Errorf("max simultaneous connections must be between 1 and 100")
	}
	return nil
}

// DiscoverPHPInterpreters locates candidate PHP CLI binaries from custom path, PATH,
// Homebrew, phpenv, asdf, and mise without executing any binaries.
func DiscoverPHPInterpreters(customPath string) []PHPInterpreterCandidate {
	var candidates []PHPInterpreterCandidate
	seen := make(map[string]struct{})
	add := func(path, source string) {
		path = expandUserPath(strings.TrimSpace(path))
		if path == "" || !isExecutableFile(path) {
			return
		}
		key := canonicalPathKey(path)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		candidates = append(candidates, PHPInterpreterCandidate{Path: filepath.Clean(path), Source: source})
	}

	if custom := strings.TrimSpace(customPath); custom != "" {
		add(custom, "custom")
	}
	phpBin := exeName("php")
	if path, err := exec.LookPath("php"); err == nil {
		add(path, "path")
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		add(filepath.Join(dir, phpBin), "path")
		for _, lvl := range []string{"8.4", "8.3", "8.2", "8.1", "8.0", "7.4"} {
			add(filepath.Join(dir, exeName("php"+lvl)), "path")
		}
	}
	// Homebrew
	for _, prefix := range []string{"/opt/homebrew", "/usr/local"} {
		add(filepath.Join(prefix, "bin", phpBin), "homebrew")
		for _, match := range globSortedDesc(filepath.Join(prefix, "opt", "php*", "bin", phpBin)) {
			add(match, "homebrew")
		}
	}
	// phpenv
	phpenvRoot := os.Getenv("PHPENV_ROOT")
	if phpenvRoot == "" {
		phpenvRoot = expandUserPath("~/.phpenv")
	}
	if phpenvRoot != "" {
		for _, match := range globSortedDesc(filepath.Join(phpenvRoot, "versions", "*", "bin", phpBin)) {
			add(match, "phpenv")
		}
		add(filepath.Join(phpenvRoot, "shims", phpBin), "phpenv")
	}
	// asdf
	asdfRoot := os.Getenv("ASDF_DATA_DIR")
	if asdfRoot == "" {
		asdfRoot = expandUserPath("~/.asdf")
	}
	if asdfRoot != "" {
		for _, match := range globSortedDesc(filepath.Join(asdfRoot, "installs", "php", "*", "bin", phpBin)) {
			add(match, "asdf")
		}
	}
	// mise
	miseRoot := os.Getenv("MISE_DATA_DIR")
	if miseRoot == "" {
		miseRoot = expandUserPath("~/.local/share/mise")
	}
	if miseRoot != "" {
		for _, match := range globSortedDesc(filepath.Join(miseRoot, "installs", "php", "*", "bin", phpBin)) {
			add(match, "mise")
		}
	}
	return candidates
}

// DiscoverComposer locates a Composer binary from custom path, PATH, or Homebrew without executing it.
func DiscoverComposer(customPath string) string {
	if custom := expandUserPath(strings.TrimSpace(customPath)); custom != "" && isExecutableFile(custom) {
		return filepath.Clean(custom)
	}
	for _, name := range []string{"composer", "composer.phar"} {
		if path, err := exec.LookPath(name); err == nil {
			return filepath.Clean(path)
		}
	}
	for _, candidate := range []string{
		"/opt/homebrew/bin/composer",
		"/usr/local/bin/composer",
		"/usr/bin/composer",
	} {
		if isExecutableFile(candidate) {
			return candidate
		}
	}
	return ""
}

// ReadPHPProjectHints reads composer.json through the project root without executing anything.
func (f *Folder) ReadPHPProjectHints() PHPProjectHints {
	var hints PHPProjectHints
	data, ok := readRootRegularFile(f, "composer.json", maxToolchainConfigBytes)
	if !ok {
		return hints
	}
	hints.HasComposerJSON = true
	var manifest struct {
		Require map[string]string `json:"require"`
		Config  struct {
			Platform map[string]string `json:"platform"`
		} `json:"config"`
	}
	if json.Unmarshal(data, &manifest) != nil {
		return hints
	}
	constraint := strings.TrimSpace(manifest.Config.Platform["php"])
	if constraint == "" {
		constraint = strings.TrimSpace(manifest.Require["php"])
	}
	hints.PHPConstraint = constraint
	hints.SuggestedLanguageLevel = SuggestPHPLanguageLevel(constraint)
	return hints
}

var (
	phpVersionPattern      = regexp.MustCompile(`PHP\s+([0-9]+\.[0-9]+(?:\.[0-9]+)?)`)
	phpMajorMinorPattern   = regexp.MustCompile(`([0-9]+)\.([0-9]+)`)
	xdebugVersionPattern   = regexp.MustCompile(`(?i)with\s+Xdebug\s+v?([0-9][^\s,]*)`)
	zendDebuggerPattern    = regexp.MustCompile(`(?i)with\s+Zend\s+Debugger\s+v?([0-9][^\s,]*)`)
	composerVersionPattern = regexp.MustCompile(`(?i)Composer(?:\s+version)?\s+v?([0-9]+\.[0-9]+(?:\.[0-9]+)?(?:-[^\s]+)?)`)
)

// ParsePHPVersionOutput extracts the PHP version, language level, and loaded debugger extension from `php -v`.
func ParsePHPVersionOutput(output string) (version, languageLevel, debuggerKind, debuggerVersion string) {
	if match := phpVersionPattern.FindStringSubmatch(output); len(match) >= 2 {
		version = match[1]
		if mm := phpMajorMinorPattern.FindStringSubmatch(version); len(mm) >= 3 {
			candidate := mm[1] + "." + mm[2]
			if slices.Contains(PHPLanguageLevels, candidate) {
				languageLevel = candidate
			}
		}
	}
	if match := xdebugVersionPattern.FindStringSubmatch(output); len(match) >= 2 {
		debuggerKind = "xdebug"
		debuggerVersion = strings.TrimRight(match[1], ",;")
	} else if match := zendDebuggerPattern.FindStringSubmatch(output); len(match) >= 2 {
		debuggerKind = "zend"
		debuggerVersion = strings.TrimRight(match[1], ",;")
	}
	return version, languageLevel, debuggerKind, debuggerVersion
}

// ParseComposerVersionOutput extracts the Composer version from `composer --version`.
func ParseComposerVersionOutput(output string) string {
	if match := composerVersionPattern.FindStringSubmatch(output); len(match) >= 2 {
		return match[1]
	}
	return ""
}

// SuggestPHPLanguageLevel maps a composer.json PHP constraint (e.g. "^8.2", ">=8.1") to a supported language level.
func SuggestPHPLanguageLevel(constraint string) string {
	matches := phpMajorMinorPattern.FindAllStringSubmatch(constraint, -1)
	best := ""
	bestKey := -1
	for _, match := range matches {
		major, err1 := strconv.Atoi(match[1])
		minor, err2 := strconv.Atoi(match[2])
		if err1 != nil || err2 != nil {
			continue
		}
		level := fmt.Sprintf("%d.%d", major, minor)
		if !slices.Contains(PHPLanguageLevels, level) {
			continue
		}
		key := major*100 + minor
		if key > bestKey {
			bestKey = key
			best = level
		}
	}
	return best
}

// ProbePHPInterpreter validates a PHP interpreter (and optional Composer binary) for a trusted project.
// It strictly enforces RequireTrust before executing any external binary.
func (f *Folder) ProbePHPInterpreter(ctx context.Context, interpreterPath, composerPath string) (PHPInterpreterInfo, error) {
	if f == nil {
		return PHPInterpreterInfo{}, ErrRestricted
	}
	if err := f.RequireTrust(); err != nil {
		return PHPInterpreterInfo{}, err
	}
	resolved, err := resolveToolExecutable(f.Path, interpreterPath, func() string {
		if list := DiscoverPHPInterpreters(""); len(list) > 0 {
			return list[0].Path
		}
		return ""
	})
	if err != nil {
		return PHPInterpreterInfo{}, fmt.Errorf("PHP interpreter not found: %w", err)
	}
	out, err := runToolCommand(ctx, f.Path, resolved, "-v")
	if err != nil {
		return PHPInterpreterInfo{}, fmt.Errorf("failed to run PHP interpreter %s: %w", resolved, err)
	}
	version, level, dbgKind, dbgVersion := ParsePHPVersionOutput(out)
	if version == "" {
		return PHPInterpreterInfo{}, fmt.Errorf("could not parse PHP version from %s", resolved)
	}
	if dbgKind == "" {
		if mods, modErr := runToolCommand(ctx, f.Path, resolved, "-m"); modErr == nil {
			lower := strings.ToLower(mods)
			switch {
			case containsModuleLine(lower, "xdebug"):
				dbgKind = "xdebug"
			case containsModuleLine(lower, "zend debugger"):
				dbgKind = "zend"
			}
		}
	}
	info := PHPInterpreterInfo{
		Path:            resolved,
		Version:         version,
		LanguageLevel:   level,
		DebuggerKind:    dbgKind,
		DebuggerVersion: dbgVersion,
		RawOutput:       strings.TrimSpace(out),
	}
	resolvedComposer := ""
	if strings.TrimSpace(composerPath) != "" {
		if p, cerr := resolveToolExecutable(f.Path, composerPath, nil); cerr == nil {
			resolvedComposer = p
		}
	} else {
		resolvedComposer = DiscoverComposer("")
	}
	if resolvedComposer != "" {
		info.ComposerPath = resolvedComposer
		if cout, cerr := runToolCommand(ctx, f.Path, resolvedComposer, "--version", "--no-ansi"); cerr == nil {
			info.ComposerVersion = ParseComposerVersionOutput(cout)
		}
	}
	return info, nil
}

func containsModuleLine(lowerOutput, name string) bool {
	for _, line := range strings.Split(lowerOutput, "\n") {
		if strings.TrimSpace(line) == name {
			return true
		}
	}
	return false
}

// Shared helpers used across PHP, Ruby, TypeScript, and Flutter/Dart toolchain files.

func exeName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

func expandUserPath(p string) string {
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func canonicalPathKey(path string) string {
	cleaned := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return resolved
	}
	return cleaned
}

func globSortedDesc(pattern string) []string {
	matches, err := filepath.Glob(pattern)
	if err != nil || len(matches) == 0 {
		return nil
	}
	slices.Sort(matches)
	slices.Reverse(matches)
	return matches
}

func readRootRegularFile(f *Folder, relPath string, limit int64) ([]byte, bool) {
	if f == nil || f.project == nil {
		return nil, false
	}
	root, err := f.project.open()
	if err != nil {
		return nil, false
	}
	defer root.Close()
	file, err := root.Open(filepath.ToSlash(relPath))
	if err != nil {
		return nil, false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, false
	}
	return data, true
}

func rootEntryExists(f *Folder, relPath string) bool {
	if f == nil || f.project == nil {
		return false
	}
	root, err := f.project.open()
	if err != nil {
		return false
	}
	defer root.Close()
	_, err = root.Stat(filepath.ToSlash(relPath))
	return err == nil
}

func resolveToolExecutable(projectRoot, configured string, fallback func() string) (string, error) {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		if fallback != nil {
			if detected := fallback(); detected != "" {
				return detected, nil
			}
		}
		return "", errors.New("executable not found")
	}
	if strings.ContainsRune(configured, 0) {
		return "", errors.New("invalid executable path")
	}
	expanded := expandUserPath(configured)
	if filepath.IsAbs(expanded) {
		if isExecutableFile(expanded) {
			return filepath.Clean(expanded), nil
		}
		return "", fmt.Errorf("%s is not an executable file", expanded)
	}
	if projectRoot != "" && (strings.Contains(expanded, "/") || strings.Contains(expanded, `\`)) {
		joined := filepath.Join(projectRoot, expanded)
		if isExecutableFile(joined) {
			return filepath.Clean(joined), nil
		}
		return "", fmt.Errorf("%s is not an executable file", joined)
	}
	if looked, err := exec.LookPath(expanded); err == nil {
		return filepath.Clean(looked), nil
	}
	if projectRoot != "" {
		joined := filepath.Join(projectRoot, expanded)
		if isExecutableFile(joined) {
			return filepath.Clean(joined), nil
		}
	}
	return "", fmt.Errorf("%s not found", configured)
}

func runToolCommand(ctx context.Context, dir, executable string, args ...string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	cmd := procutil.CommandContext(ctx, executable, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.WaitDelay = time.Second
	var buf toolchainLimitedBuffer
	buf.limit = maxToolchainOutputBytes
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	if ctx.Err() != nil {
		return buf.String(), ctx.Err()
	}
	if err != nil {
		out := strings.TrimSpace(buf.String())
		if out != "" {
			return out, fmt.Errorf("%w: %s", err, out)
		}
		return "", err
	}
	return buf.String(), nil
}

type toolchainLimitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *toolchainLimitedBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 || b.buf.Len() >= b.limit {
		return len(p), nil
	}
	remain := b.limit - b.buf.Len()
	if len(p) > remain {
		b.buf.Write(p[:remain])
	} else {
		b.buf.Write(p)
	}
	return len(p), nil
}

func (b *toolchainLimitedBuffer) String() string { return b.buf.String() }
