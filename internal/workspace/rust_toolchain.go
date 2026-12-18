package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

const rustToolchainFileMaxBytes = 64 << 10

// RustCheckCommand selects the Cargo command rust-analyzer runs on save.
type RustCheckCommand string

const (
	RustCheckCommandCheck  RustCheckCommand = "check"
	RustCheckCommandClippy RustCheckCommand = "clippy"
)

// RustAnalyzerSettings configures rust-analyzer behavior for global or project scope.
type RustAnalyzerSettings struct {
	ExecutablePath       string
	CheckOnSave          bool
	CheckCommand         RustCheckCommand
	CheckAllTargets      bool
	AllFeatures          bool
	Features             string
	ProcMacroEnable      bool
	InlayHintsEnable     bool
	MacroExpansionEnable bool
}

// RustSettings configures the Rust toolchain, standard library and rust-analyzer.
type RustSettings struct {
	ToolchainLocation string
	StandardLibrary   string
	RustfmtArgs       string
	Analyzer          RustAnalyzerSettings
}

// DefaultRustSettings returns the default Rust toolchain and analyzer preferences.
func DefaultRustSettings() RustSettings {
	return RustSettings{
		Analyzer: RustAnalyzerSettings{
			CheckOnSave:          true,
			CheckCommand:         RustCheckCommandCheck,
			CheckAllTargets:      true,
			ProcMacroEnable:      true,
			InlayHintsEnable:     true,
			MacroExpansionEnable: true,
		},
	}
}

// NormalizeRustSettings cleans paths, command names and feature lists.
func NormalizeRustSettings(settings RustSettings) RustSettings {
	settings.ToolchainLocation = strings.TrimSpace(settings.ToolchainLocation)
	settings.StandardLibrary = strings.TrimSpace(settings.StandardLibrary)
	settings.Analyzer.ExecutablePath = strings.TrimSpace(settings.Analyzer.ExecutablePath)
	switch RustCheckCommand(strings.ToLower(strings.TrimSpace(string(settings.Analyzer.CheckCommand)))) {
	case RustCheckCommandClippy:
		settings.Analyzer.CheckCommand = RustCheckCommandClippy
	default:
		settings.Analyzer.CheckCommand = RustCheckCommandCheck
	}
	settings.Analyzer.Features = strings.Join(ParseRustFeatures(settings.Analyzer.Features), ", ")
	return settings
}

// ParseRustFeatures splits a comma- or whitespace-separated list of Cargo features.
func ParseRustFeatures(raw string) []string {
	var out []string
	for part := range strings.FieldsFuncSeq(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	}) {
		part = strings.TrimSpace(part)
		if part != "" && !slices.Contains(out, part) {
			out = append(out, part)
		}
	}
	return out
}

// RustToolchainHint captures channel metadata from rust-toolchain.toml or rust-toolchain.
type RustToolchainHint struct {
	Channel string
	Source  string
}

// RustToolchainInfo reports discovered Rust binaries, toolchains, sysroot and analyzer details.
type RustToolchainInfo struct {
	CargoPath       string
	CargoVersion    string
	RustcPath       string
	RustcVersion    string
	RustupPath      string
	ActiveToolchain string
	Toolchains      []string
	ChannelHint     RustToolchainHint
	Sysroot         string
	StdlibPath      string
	AnalyzerPath    string
	AnalyzerVersion string
	Warnings        []string
}

// ReadRustToolchainHint reads rust-toolchain.toml or rust-toolchain from the project root
// using os.Root without executing any external process. Safe in Restricted Mode.
func (f *Folder) ReadRustToolchainHint() (RustToolchainHint, error) {
	if f == nil || f.project == nil {
		return RustToolchainHint{}, nil
	}
	root, err := f.project.open()
	if err != nil {
		return RustToolchainHint{}, err
	}
	defer root.Close()

	for _, name := range []string{"rust-toolchain.toml", "rust-toolchain"} {
		info, err := root.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return RustToolchainHint{}, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		file, err := root.Open(name)
		if err != nil {
			return RustToolchainHint{}, err
		}
		data, readErr := io.ReadAll(io.LimitReader(file, rustToolchainFileMaxBytes))
		file.Close()
		if readErr != nil {
			return RustToolchainHint{}, readErr
		}
		if channel := parseRustToolchainFile(string(data), name == "rust-toolchain.toml"); channel != "" {
			return RustToolchainHint{Channel: channel, Source: name}, nil
		}
	}
	return RustToolchainHint{}, nil
}

func parseRustToolchainFile(content string, tomlOnly bool) string {
	inToolchainSection := false
	hasSectionHeader := false
	for rawLine := range strings.SplitSeq(content, "\n") {
		line := strings.TrimSpace(stripTOMLComment(rawLine))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			hasSectionHeader = true
			section := strings.TrimSpace(line[1 : len(line)-1])
			inToolchainSection = section == "toolchain"
			continue
		}
		if key, val, ok := strings.Cut(line, "="); ok {
			key = strings.TrimSpace(key)
			if key == "channel" && (!hasSectionHeader || inToolchainSection) {
				return strings.TrimSpace(unquoteTOMLString(strings.TrimSpace(val)))
			}
		}
	}
	if tomlOnly || hasSectionHeader {
		return ""
	}
	for rawLine := range strings.SplitSeq(content, "\n") {
		line := strings.TrimSpace(stripTOMLComment(rawLine))
		if line != "" {
			return line
		}
	}
	return ""
}

func stripTOMLComment(line string) string {
	var quote rune
	escaped := false
	for i, r := range line {
		if quote != 0 {
			if quote == '"' && !escaped && r == '\\' {
				escaped = true
				continue
			}
			if !escaped && r == quote {
				quote = 0
			}
			escaped = false
			continue
		}
		if r == '"' || r == '\'' {
			quote = r
			continue
		}
		if r == '#' {
			return line[:i]
		}
	}
	return line
}

func unquoteTOMLString(value string) string {
	if len(value) >= 2 {
		if (value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'') {
			return value[1 : len(value)-1]
		}
	}
	return value
}

// DetectRustToolchain detects Rust binaries, rustup toolchains, sysroot/stdlib and rust-analyzer
// for a trusted project. Returns ErrRestricted if the project is not trusted.
func (f *Folder) DetectRustToolchain(ctx context.Context, settings RustSettings) (RustToolchainInfo, error) {
	if err := f.RequireTrust(); err != nil {
		return RustToolchainInfo{}, err
	}
	dir, err := f.taskDirectory(".")
	if err != nil {
		return RustToolchainInfo{}, err
	}
	hint, _ := f.ReadRustToolchainHint()
	return detectRustToolchain(ctx, dir, hint, settings)
}

// DetectRustToolchainGlobal probes global Rust settings when no project is open.
func DetectRustToolchainGlobal(ctx context.Context, settings RustSettings) (RustToolchainInfo, error) {
	settings = NormalizeRustSettings(settings)
	for _, path := range []string{settings.ToolchainLocation, settings.StandardLibrary, settings.Analyzer.ExecutablePath} {
		if path != "" && !filepath.IsAbs(expandUserHome(path)) && filepath.Base(path) != path {
			return RustToolchainInfo{}, fs.ErrInvalid
		}
	}
	return detectRustToolchain(ctx, "", RustToolchainHint{}, settings)
}

func detectRustToolchain(ctx context.Context, projectDir string, hint RustToolchainHint, settings RustSettings) (RustToolchainInfo, error) {
	settings = NormalizeRustSettings(settings)
	info := RustToolchainInfo{ChannelHint: hint}

	for _, candidate := range []string{settings.ToolchainLocation, settings.StandardLibrary, settings.Analyzer.ExecutablePath} {
		if strings.ContainsAny(candidate, "\x00\r\n") {
			return info, fs.ErrInvalid
		}
	}

	var customDirs []string
	if settings.ToolchainLocation != "" {
		resolved := resolveToolPath(projectDir, settings.ToolchainLocation)
		stat, err := os.Stat(resolved)
		if err != nil {
			return info, fmt.Errorf("rust toolchain location %q: %w", settings.ToolchainLocation, err)
		}
		if stat.IsDir() {
			customDirs = append(customDirs, resolved, filepath.Join(resolved, "bin"))
		} else {
			customDirs = append(customDirs, filepath.Dir(resolved))
		}
	}

	standardDirs := rustStandardBinDirs()
	searchDirs := append(slices.Clone(customDirs), standardDirs...)

	info.RustcPath = findToolBinary("rustc", customDirs, standardDirs)
	info.CargoPath = findToolBinary("cargo", customDirs, standardDirs)
	info.RustupPath = findToolBinary("rustup", customDirs, standardDirs)

	if settings.ToolchainLocation != "" && info.RustcPath == "" && info.CargoPath == "" {
		return info, fmt.Errorf("no rustc or cargo executable found in %q", settings.ToolchainLocation)
	}

	if info.RustcPath != "" {
		if out, err := runProbeCommand(ctx, projectDir, info.RustcPath, "--version"); err == nil {
			info.RustcVersion = firstLine(out)
		} else {
			return info, fmt.Errorf("rustc --version: %w", err)
		}
		if out, err := runProbeCommand(ctx, projectDir, info.RustcPath, "--print", "sysroot"); err == nil {
			info.Sysroot = firstLine(out)
		}
	} else {
		info.Warnings = append(info.Warnings, "rustc not found")
	}

	if info.CargoPath != "" {
		if out, err := runProbeCommand(ctx, projectDir, info.CargoPath, "--version"); err == nil {
			info.CargoVersion = firstLine(out)
		} else {
			info.Warnings = append(info.Warnings, fmt.Sprintf("cargo --version failed: %v", err))
		}
	} else {
		info.Warnings = append(info.Warnings, "cargo not found")
	}

	if info.RustupPath != "" {
		if out, err := runProbeCommand(ctx, projectDir, info.RustupPath, "toolchain", "list"); err == nil {
			info.Toolchains, info.ActiveToolchain = parseRustupToolchainList(out)
		}
	}
	if info.ActiveToolchain == "" && hint.Channel != "" {
		info.ActiveToolchain = hint.Channel
	}

	if settings.StandardLibrary != "" {
		resolvedStdlib := resolveToolPath(projectDir, settings.StandardLibrary)
		stat, err := os.Stat(resolvedStdlib)
		if err != nil || !stat.IsDir() {
			return info, fmt.Errorf("rust standard library path %q is not an accessible directory", settings.StandardLibrary)
		}
		info.StdlibPath = resolvedStdlib
	} else if info.Sysroot != "" {
		info.StdlibPath = detectRustStdlib(info.Sysroot)
	}

	if settings.Analyzer.ExecutablePath != "" {
		resolved := resolveExecutableCandidate(projectDir, settings.Analyzer.ExecutablePath, "rust-analyzer")
		if resolved == "" {
			return info, fmt.Errorf("rust-analyzer executable %q was not found", settings.Analyzer.ExecutablePath)
		}
		info.AnalyzerPath = resolved
	} else {
		info.AnalyzerPath = findToolBinary("rust-analyzer", customDirs, standardDirs)
		if info.AnalyzerPath == "" && info.RustupPath != "" {
			if out, err := runProbeCommand(ctx, projectDir, info.RustupPath, "which", "rust-analyzer"); err == nil {
				candidate := firstLine(out)
				if isExecutableFile(candidate) {
					info.AnalyzerPath = candidate
				}
			}
		}
	}

	if info.AnalyzerPath != "" {
		if out, err := runProbeCommand(ctx, projectDir, info.AnalyzerPath, "--version"); err == nil {
			info.AnalyzerVersion = firstLine(out)
		} else if settings.Analyzer.ExecutablePath != "" {
			return info, fmt.Errorf("rust-analyzer --version: %w", err)
		} else {
			info.Warnings = append(info.Warnings, fmt.Sprintf("rust-analyzer --version failed: %v", err))
		}
	} else if len(searchDirs) > 0 {
		info.Warnings = append(info.Warnings, "rust-analyzer not found")
	}

	if info.RustcPath == "" && info.CargoPath == "" && info.AnalyzerPath == "" {
		return info, exec.ErrNotFound
	}
	return info, nil
}

func rustStandardBinDirs() []string {
	var dirs []string
	if cargoHome := strings.TrimSpace(os.Getenv("CARGO_HOME")); cargoHome != "" {
		dirs = append(dirs, filepath.Join(cargoHome, "bin"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs, filepath.Join(home, ".cargo", "bin"))
	}
	return dirs
}

func detectRustStdlib(sysroot string) string {
	candidates := []string{
		filepath.Join(sysroot, "lib", "rustlib", "src", "rust", "library"),
		filepath.Join(sysroot, "lib", "rustlib", "src", "rust", "src"),
	}
	for _, candidate := range candidates {
		if stat, err := os.Stat(candidate); err == nil && stat.IsDir() {
			return candidate
		}
	}
	return ""
}

func parseRustupToolchainList(output string) (toolchains []string, active string) {
	var fallbackDefault string
	for rawLine := range strings.SplitSeq(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "no installed toolchains") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		name := fields[0]
		toolchains = append(toolchains, name)
		rest := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, name)))
		if strings.Contains(rest, "override") || strings.Contains(rest, "active") {
			active = name
		} else if fallbackDefault == "" && strings.Contains(rest, "default") {
			fallbackDefault = name
		}
	}
	if active == "" {
		active = fallbackDefault
	}
	return toolchains, active
}

// RustAnalyzerInitializationOptions converts RustSettings to rust-analyzer initialization options.
func RustAnalyzerInitializationOptions(settings RustSettings) map[string]any {
	settings = NormalizeRustSettings(settings)
	cargo := map[string]any{
		"allFeatures": settings.Analyzer.AllFeatures,
	}
	if !settings.Analyzer.AllFeatures {
		if features := ParseRustFeatures(settings.Analyzer.Features); len(features) > 0 {
			cargo["features"] = features
		}
	}
	if settings.StandardLibrary != "" {
		cargo["sysrootSrc"] = settings.StandardLibrary
	}
	return map[string]any{
		"checkOnSave": settings.Analyzer.CheckOnSave,
		"check": map[string]any{
			"command":    string(settings.Analyzer.CheckCommand),
			"allTargets": settings.Analyzer.CheckAllTargets,
		},
		"cargo": cargo,
		"procMacro": map[string]any{
			"enable": settings.Analyzer.ProcMacroEnable,
			"attributes": map[string]any{
				"enable": settings.Analyzer.MacroExpansionEnable,
			},
		},
		"inlayHints": map[string]any{
			"enable": settings.Analyzer.InlayHintsEnable,
		},
	}
}

func executableFileName(name string) string {
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(name), ".exe") {
		return name + ".exe"
	}
	return name
}

func expandUserHome(path string) string {
	path = strings.TrimSpace(path)
	if path == "~" || strings.HasPrefix(path, "~/") || (runtime.GOOS == "windows" && strings.HasPrefix(path, `~\`)) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			trimmed := strings.TrimPrefix(path, "~")
			trimmed = strings.TrimPrefix(trimmed, "/")
			trimmed = strings.TrimPrefix(trimmed, `\`)
			return filepath.Join(home, trimmed)
		}
	}
	return path
}

func resolveToolPath(projectDir, value string) string {
	value = expandUserHome(value)
	if value == "" {
		return ""
	}
	if filepath.IsAbs(value) {
		return filepath.Clean(value)
	}
	if projectDir != "" {
		return filepath.Join(projectDir, value)
	}
	return filepath.Clean(value)
}

func resolveExecutableCandidate(projectDir, configured, toolName string) string {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		return ""
	}
	expanded := expandUserHome(configured)
	if filepath.Base(expanded) == expanded && !filepath.IsAbs(expanded) {
		if found, err := exec.LookPath(expanded); err == nil {
			return found
		}
		if projectDir != "" {
			candidate := filepath.Join(projectDir, expanded)
			if isExecutableFile(candidate) {
				return candidate
			}
		}
		return ""
	}
	resolved := resolveToolPath(projectDir, configured)
	stat, err := os.Stat(resolved)
	if err != nil {
		return ""
	}
	if stat.IsDir() {
		binName := executableFileName(toolName)
		for _, candidate := range []string{
			filepath.Join(resolved, binName),
			filepath.Join(resolved, "bin", binName),
		} {
			if isExecutableFile(candidate) {
				return candidate
			}
		}
		return ""
	}
	if isExecutableFile(resolved) {
		return resolved
	}
	return ""
}

func findToolBinary(name string, priorityDirs, fallbackDirs []string) string {
	binName := executableFileName(name)
	for _, dir := range priorityDirs {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, binName)
		if isExecutableFile(candidate) {
			return candidate
		}
	}
	if found, err := exec.LookPath(name); err == nil {
		return found
	}
	for _, dir := range fallbackDirs {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, binName)
		if isExecutableFile(candidate) {
			return candidate
		}
	}
	return ""
}

func isExecutableFile(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode()&0o111 != 0
}

func runProbeCommand(ctx context.Context, dir, binary string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg != "" {
			return "", fmt.Errorf("%w: %s", err, msg)
		}
		return "", err
	}
	return stdout.String(), nil
}

func firstLine(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	for line := range strings.SplitSeq(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}
