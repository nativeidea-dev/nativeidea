package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	JSFormatterDisabled  = "disabled"
	JSFormatterAutomatic = "automatic"
	JSFormatterManual    = "manual"

	JSFormatTriggerReformat = "reformat"
	JSFormatTriggerSave     = "save"

	DefaultPrettierGlob = "{**/*,*}.{js,ts,jsx,tsx,mjs,cjs,mts,cts,json,css,scss,less,html,vue,md,yaml,yml}"
	DefaultOxfmtGlob    = "{**/*,*}.{js,ts,jsx,tsx,mjs,cjs,mts,cts,json,jsonc,css,html,md,yaml,yml}"
	DefaultBiomeGlob    = "{**/*,*}.{js,ts,jsx,tsx,mjs,cjs,mts,cts,json,jsonc,css,graphql}"
	DefaultDprintGlob   = "{**/*,*}.{js,ts,jsx,tsx,mjs,cjs,mts,cts,json,jsonc,css,scss,less,html,md,toml,yaml,yml}"

	DefaultPrettierLanguages = "markdown,yaml,css,scss,less,html,graphql,javascript,javascriptreact,typescript,typescriptreact,json,jsonc,vue"
	DefaultOxfmtLanguages    = DefaultPrettierLanguages
	DefaultBiomeLanguages    = "css,graphql,javascript,javascriptreact,typescript,typescriptreact,json,jsonc"

	jsFormatterMaxOutputBytes = 16 << 20 // 16 MiB
)

// PrettierSettings configures the Prettier formatter.
type PrettierSettings struct {
	Mode             string
	PackagePath      string
	FileGlob         string
	RunOnReformat    bool
	RunOnSave        bool
	Prefer           bool
	EnabledLanguages string
}

// OxfmtSettings configures the oxfmt formatter.
type OxfmtSettings struct {
	Mode             string
	ExecutablePath   string
	FileGlob         string
	RunOnReformat    bool
	RunOnSave        bool
	Prefer           bool
	EnabledLanguages string
}

// BiomeSettings configures the Biome formatter and import organizer.
type BiomeSettings struct {
	Mode             string
	ExecutablePath   string
	FileGlob         string
	ConfigPath       string
	FormatOnAction   bool
	OrganizeImports  bool
	RunOnReformat    bool
	RunOnSave        bool
	Prefer           bool
	EnabledLanguages string
}

// DprintSettings configures the dprint formatter.
type DprintSettings struct {
	Mode             string
	ExecutablePath   string
	ConfigPath       string
	FileGlob         string
	RunOnReformat    bool
	RunOnSave        bool
	Prefer           bool
}

// JSFormattersSettings groups settings for Prettier, oxfmt, Biome, and dprint.
type JSFormattersSettings struct {
	Prettier PrettierSettings
	Oxfmt    OxfmtSettings
	Biome    BiomeSettings
	Dprint   DprintSettings
}

// JSFormatRequest describes a single-document formatting invocation.
type JSFormatRequest struct {
	RelativePath string
	Content      string
	Trigger      string // optional: "", "reformat", or "save"
}

// JSFormatResult holds the output of a JS formatter run.
type JSFormatResult struct {
	Formatter  string
	Formatted  string
	Changed    bool
	Skipped    bool
	SkipReason string
}

func DefaultPrettierSettings() PrettierSettings {
	return PrettierSettings{
		Mode:             JSFormatterDisabled,
		FileGlob:         DefaultPrettierGlob,
		RunOnReformat:    true,
		EnabledLanguages: DefaultPrettierLanguages,
	}
}

func DefaultOxfmtSettings() OxfmtSettings {
	return OxfmtSettings{
		Mode:             JSFormatterDisabled,
		FileGlob:         DefaultOxfmtGlob,
		RunOnReformat:    true,
		EnabledLanguages: DefaultOxfmtLanguages,
	}
}

func DefaultBiomeSettings() BiomeSettings {
	return BiomeSettings{
		Mode:             JSFormatterDisabled,
		FileGlob:         DefaultBiomeGlob,
		FormatOnAction:   true,
		RunOnReformat:    true,
		EnabledLanguages: DefaultBiomeLanguages,
	}
}

func DefaultDprintSettings() DprintSettings {
	return DprintSettings{
		Mode:          JSFormatterDisabled,
		FileGlob:      DefaultDprintGlob,
		RunOnReformat: true,
	}
}

func DefaultJSFormattersSettings() JSFormattersSettings {
	return JSFormattersSettings{
		Prettier: DefaultPrettierSettings(),
		Oxfmt:    DefaultOxfmtSettings(),
		Biome:    DefaultBiomeSettings(),
		Dprint:   DefaultDprintSettings(),
	}
}

func normalizeJSFormatterMode(mode string) string {
	switch strings.TrimSpace(strings.ToLower(mode)) {
	case JSFormatterAutomatic:
		return JSFormatterAutomatic
	case JSFormatterManual:
		return JSFormatterManual
	default:
		return JSFormatterDisabled
	}
}

func NormalizePrettierSettings(s PrettierSettings) PrettierSettings {
	s.Mode = normalizeJSFormatterMode(s.Mode)
	s.PackagePath = strings.TrimSpace(s.PackagePath)
	s.FileGlob = strings.TrimSpace(s.FileGlob)
	if s.FileGlob == "" {
		s.FileGlob = DefaultPrettierGlob
	}
	return s
}

func NormalizeOxfmtSettings(s OxfmtSettings) OxfmtSettings {
	s.Mode = normalizeJSFormatterMode(s.Mode)
	s.ExecutablePath = strings.TrimSpace(s.ExecutablePath)
	s.FileGlob = strings.TrimSpace(s.FileGlob)
	if s.FileGlob == "" {
		s.FileGlob = DefaultOxfmtGlob
	}
	return s
}

func NormalizeBiomeSettings(s BiomeSettings) BiomeSettings {
	s.Mode = normalizeJSFormatterMode(s.Mode)
	s.ExecutablePath = strings.TrimSpace(s.ExecutablePath)
	s.ConfigPath = strings.TrimSpace(s.ConfigPath)
	s.FileGlob = strings.TrimSpace(s.FileGlob)
	if s.FileGlob == "" {
		s.FileGlob = DefaultBiomeGlob
	}
	return s
}

func NormalizeDprintSettings(s DprintSettings) DprintSettings {
	s.Mode = normalizeJSFormatterMode(s.Mode)
	s.ExecutablePath = strings.TrimSpace(s.ExecutablePath)
	s.ConfigPath = strings.TrimSpace(s.ConfigPath)
	s.FileGlob = strings.TrimSpace(s.FileGlob)
	if s.FileGlob == "" {
		s.FileGlob = DefaultDprintGlob
	}
	return s
}

func NormalizeJSFormattersSettings(s JSFormattersSettings) JSFormattersSettings {
	return JSFormattersSettings{
		Prettier: NormalizePrettierSettings(s.Prettier),
		Oxfmt:    NormalizeOxfmtSettings(s.Oxfmt),
		Biome:    NormalizeBiomeSettings(s.Biome),
		Dprint:   NormalizeDprintSettings(s.Dprint),
	}
}

// ValidateJSFormatterGlob checks whether pattern has balanced braces and is non-empty.
func ValidateJSFormatterGlob(pattern string) error {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return errors.New("file glob pattern cannot be empty")
	}
	if strings.ContainsRune(pattern, 0) {
		return errors.New("file glob pattern contains invalid character")
	}
	depth := 0
	for _, r := range pattern {
		switch r {
		case '{':
			depth++
			if depth > 6 {
				return errors.New("file glob brace nesting is too deep")
			}
		case '}':
			depth--
			if depth < 0 {
				return errors.New("unmatched '}' in file glob pattern")
			}
		}
	}
	if depth != 0 {
		return errors.New("unclosed '{' in file glob pattern")
	}
	return nil
}

// MatchJSFormatterGlob matches a project-relative path against a glob pattern
// supporting brace expansion ({a,b}), recursive **, *, and ?.
func MatchJSFormatterGlob(pattern, relPath string) bool {
	if ValidateJSFormatterGlob(pattern) != nil {
		return false
	}
	normalized := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(relPath)), "./")
	if normalized == "" || normalized == "." || strings.HasPrefix(normalized, "../") {
		return false
	}
	expanded := expandGlobBraces(strings.TrimSpace(pattern), 256)
	for _, candidate := range expanded {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		if matchGlobSegments(strings.Split(candidate, "/"), strings.Split(normalized, "/")) {
			return true
		}
	}
	return false
}

func expandGlobBraces(pattern string, limit int) []string {
	results := []string{pattern}
	for i := 0; i < len(results); {
		current := results[i]
		openIdx := -1
		closeIdx := -1
		depth := 0
		for j := 0; j < len(current); j++ {
			switch current[j] {
			case '{':
				if depth == 0 {
					openIdx = j
				}
				depth++
			case '}':
				depth--
				if depth == 0 && openIdx >= 0 {
					closeIdx = j
				}
			}
			if closeIdx >= 0 {
				break
			}
		}
		if openIdx < 0 || closeIdx < 0 {
			i++
			continue
		}
		prefix := current[:openIdx]
		suffix := current[closeIdx+1:]
		body := current[openIdx+1 : closeIdx]
		parts := splitTopLevelCommas(body)
		replacement := make([]string, 0, len(parts))
		for _, part := range parts {
			replacement = append(replacement, prefix+part+suffix)
		}
		next := make([]string, 0, len(results)-1+len(replacement))
		next = append(next, results[:i]...)
		next = append(next, replacement...)
		next = append(next, results[i+1:]...)
		if len(next) > limit {
			next = next[:limit]
		}
		results = next
	}
	return results
}

func splitTopLevelCommas(s string) []string {
	var parts []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, s[start:])
	return parts
}

func matchGlobSegments(patternSegs, pathSegs []string) bool {
	if len(patternSegs) == 0 {
		return len(pathSegs) == 0
	}
	if patternSegs[0] == "**" {
		// ** matches zero or more path segments.
		for skip := 0; skip <= len(pathSegs); skip++ {
			if matchGlobSegments(patternSegs[1:], pathSegs[skip:]) {
				return true
			}
		}
		return false
	}
	if len(pathSegs) == 0 {
		return false
	}
	if !matchSingleSegment(patternSegs[0], pathSegs[0]) {
		return false
	}
	return matchGlobSegments(patternSegs[1:], pathSegs[1:])
}

func matchSingleSegment(pattern, value string) bool {
	matched, err := filepath.Match(pattern, value)
	return err == nil && matched
}

// DetectPrettierConfig inspects root for standard Prettier config files or a
// "prettier" key in package.json without executing any code.
func DetectPrettierConfig(root string) string {
	if root == "" {
		return ""
	}
	candidates := []string{
		".prettierrc",
		".prettierrc.json",
		".prettierrc.yml",
		".prettierrc.yaml",
		".prettierrc.json5",
		".prettierrc.js",
		".prettierrc.cjs",
		".prettierrc.mjs",
		"prettier.config.js",
		"prettier.config.cjs",
		"prettier.config.mjs",
		".prettierrc.toml",
	}
	for _, name := range candidates {
		if fileExists(filepath.Join(root, name)) {
			return name
		}
	}
	if data, err := readBoundedRegularFile(filepath.Join(root, "package.json"), jsMaxConfigBytes); err == nil {
		var pkg map[string]json.RawMessage
		if json.Unmarshal(data, &pkg) == nil {
			if _, ok := pkg["prettier"]; ok {
				return "package.json"
			}
		}
	}
	return ""
}

// DetectOxfmtConfig inspects root for oxfmt configuration files without executing code.
func DetectOxfmtConfig(root string) string {
	if root == "" {
		return ""
	}
	candidates := []string{
		".oxfmtrc.json",
		".oxfmtrc.jsonc",
		"oxfmt.config.json",
		"oxfmt.config.ts",
		"oxfmt.config.js",
		"oxfmt.config.mjs",
	}
	for _, name := range candidates {
		if fileExists(filepath.Join(root, name)) {
			return name
		}
	}
	return ""
}

// DetectDprintConfig inspects root or the configured path for dprint.json / .dprint.json / dprint.jsonc.
func DetectDprintConfig(root, configured string) string {
	configured = strings.TrimSpace(configured)
	if configured != "" && !strings.ContainsRune(configured, 0) {
		target := configured
		if !filepath.IsAbs(target) && root != "" {
			target = filepath.Join(root, target)
		}
		if info, err := os.Stat(target); err == nil {
			if info.IsDir() {
				for _, name := range []string{"dprint.json", ".dprint.json", "dprint.jsonc", ".dprint.jsonc"} {
					if fileExists(filepath.Join(target, name)) {
						return filepath.Join(configured, name)
					}
				}
			} else {
				return configured
			}
		}
		return ""
	}
	if root == "" {
		return ""
	}
	for _, name := range []string{"dprint.json", ".dprint.json", "dprint.jsonc", ".dprint.jsonc"} {
		if fileExists(filepath.Join(root, name)) {
			return name
		}
	}
	return ""
}

// DetectBiomeConfig inspects root or the configured path for biome.json / biome.jsonc.
func DetectBiomeConfig(root, configured string) string {
	configured = strings.TrimSpace(configured)
	if configured != "" && !strings.ContainsRune(configured, 0) {
		target := configured
		if !filepath.IsAbs(target) && root != "" {
			target = filepath.Join(root, target)
		}
		if info, err := os.Stat(target); err == nil {
			if info.IsDir() {
				for _, name := range []string{"biome.json", "biome.jsonc"} {
					if fileExists(filepath.Join(target, name)) {
						return filepath.Join(configured, name)
					}
				}
			} else {
				return configured
			}
		}
		return ""
	}
	if root == "" {
		return ""
	}
	for _, name := range []string{"biome.json", "biome.jsonc"} {
		if fileExists(filepath.Join(root, name)) {
			return name
		}
	}
	return ""
}

func jsLocalNodeBin(root, tool string) string {
	if root == "" {
		return ""
	}
	binDir := filepath.Join(root, "node_modules", ".bin")
	for _, name := range jsExecutableNames(tool) {
		candidate := filepath.Join(binDir, name)
		if isRegularExecutable(candidate) {
			return candidate
		}
	}
	return ""
}

func resolveJSFormatterBinary(root, mode, configured, tool string) (string, error) {
	if strings.ContainsRune(configured, 0) {
		return "", fs.ErrInvalid
	}
	resolveConfigured := func(p string) (string, error) {
		if p == "" {
			return "", fmt.Errorf("%s executable path is not configured", tool)
		}
		candidate := p
		if !filepath.IsAbs(candidate) {
			if strings.ContainsAny(candidate, `/\`) {
				candidate = filepath.Join(root, candidate)
			} else if looked, err := exec.LookPath(candidate); err == nil {
				candidate = looked
			} else {
				candidate = filepath.Join(root, candidate)
			}
		}
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			// Support package directory (e.g. node_modules/prettier) by resolving bin.
			for _, rel := range []string{
				filepath.Join("bin", tool+".cjs"),
				filepath.Join("bin", tool+".js"),
				filepath.Join("bin", tool),
				filepath.Join("..", ".bin", tool),
			} {
				alt := filepath.Join(candidate, rel)
				if isRegularExecutable(alt) {
					return alt, nil
				}
			}
			return "", fmt.Errorf("%s path is a directory without an executable: %s", tool, candidate)
		}
		if !isRegularExecutable(candidate) {
			return "", fmt.Errorf("%s executable not found or not executable: %s", tool, candidate)
		}
		return candidate, nil
	}

	switch mode {
	case JSFormatterManual:
		return resolveConfigured(configured)
	case JSFormatterAutomatic:
		if local := jsLocalNodeBin(root, tool); local != "" {
			return local, nil
		}
		if configured != "" {
			if resolved, err := resolveConfigured(configured); err == nil {
				return resolved, nil
			}
		}
		if looked, err := exec.LookPath(tool); err == nil && isRegularExecutable(looked) {
			return looked, nil
		}
		return "", fmt.Errorf("%s executable not found in project node_modules/.bin or PATH", tool)
	default:
		return "", fmt.Errorf("%s is disabled", tool)
	}
}

func checkFormatterTrigger(trigger string, runOnReformat, runOnSave bool) (bool, string) {
	switch trigger {
	case JSFormatTriggerReformat:
		if !runOnReformat {
			return false, "run on reformat disabled"
		}
	case JSFormatTriggerSave:
		if !runOnSave {
			return false, "run on save disabled"
		}
	}
	return true, ""
}

func runFormatterCommand(ctx context.Context, dir, binary string, args []string, content string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.ContainsRune(binary, 0) {
		return "", fs.ErrInvalid
	}
	for _, arg := range args {
		if strings.ContainsRune(arg, 0) {
			return "", fs.ErrInvalid
		}
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(content)
	var stdout, stderr limitedBuffer
	stdout.limit = jsFormatterMaxOutputBytes
	stderr.limit = 1 << 20
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if stdout.overflow {
		return "", fmt.Errorf("%s output exceeded %d bytes", filepath.Base(binary), jsFormatterMaxOutputBytes)
	}
	if err != nil {
		msg := strings.TrimSpace(stderr.buf.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("%s failed: %s", filepath.Base(binary), msg)
	}
	return stdout.buf.String(), nil
}

type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 || b.buf.Len()+len(p) <= b.limit {
		return b.buf.Write(p)
	}
	b.overflow = true
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		_, _ = b.buf.Write(p[:remaining])
	}
	return len(p), io.ErrShortWrite
}

func (f *Folder) validateFormatRequest(req JSFormatRequest) (string, error) {
	if err := f.RequireTrust(); err != nil {
		return "", err
	}
	rel := strings.TrimSpace(req.RelativePath)
	if rel == "" || strings.ContainsRune(rel, 0) || !filepath.IsLocal(rel) {
		return "", fs.ErrInvalid
	}
	return filepath.Join(f.Path, rel), nil
}

// FormatWithPrettier runs Prettier over stdin/stdout for a trusted project.
func (f *Folder) FormatWithPrettier(ctx context.Context, settings PrettierSettings, req JSFormatRequest) (JSFormatResult, error) {
	absPath, err := f.validateFormatRequest(req)
	if err != nil {
		return JSFormatResult{}, err
	}
	settings = NormalizePrettierSettings(settings)
	if settings.Mode == JSFormatterDisabled {
		return JSFormatResult{Formatter: "prettier", Formatted: req.Content, Skipped: true, SkipReason: "disabled"}, nil
	}
	if ok, reason := checkFormatterTrigger(req.Trigger, settings.RunOnReformat, settings.RunOnSave); !ok {
		return JSFormatResult{Formatter: "prettier", Formatted: req.Content, Skipped: true, SkipReason: reason}, nil
	}
	if !MatchJSFormatterGlob(settings.FileGlob, req.RelativePath) {
		return JSFormatResult{Formatter: "prettier", Formatted: req.Content, Skipped: true, SkipReason: "glob mismatch"}, nil
	}
	binary, err := resolveJSFormatterBinary(f.Path, settings.Mode, settings.PackagePath, "prettier")
	if err != nil {
		return JSFormatResult{}, err
	}
	out, err := runFormatterCommand(ctx, f.Path, binary, []string{"--stdin-filepath", absPath}, req.Content)
	if err != nil {
		return JSFormatResult{}, err
	}
	return JSFormatResult{
		Formatter: "prettier",
		Formatted: out,
		Changed:   out != req.Content,
	}, nil
}

// FormatWithOxfmt runs oxfmt over stdin/stdout for a trusted project.
func (f *Folder) FormatWithOxfmt(ctx context.Context, settings OxfmtSettings, req JSFormatRequest) (JSFormatResult, error) {
	absPath, err := f.validateFormatRequest(req)
	if err != nil {
		return JSFormatResult{}, err
	}
	settings = NormalizeOxfmtSettings(settings)
	if settings.Mode == JSFormatterDisabled {
		return JSFormatResult{Formatter: "oxfmt", Formatted: req.Content, Skipped: true, SkipReason: "disabled"}, nil
	}
	if ok, reason := checkFormatterTrigger(req.Trigger, settings.RunOnReformat, settings.RunOnSave); !ok {
		return JSFormatResult{Formatter: "oxfmt", Formatted: req.Content, Skipped: true, SkipReason: reason}, nil
	}
	if !MatchJSFormatterGlob(settings.FileGlob, req.RelativePath) {
		return JSFormatResult{Formatter: "oxfmt", Formatted: req.Content, Skipped: true, SkipReason: "glob mismatch"}, nil
	}
	binary, err := resolveJSFormatterBinary(f.Path, settings.Mode, settings.ExecutablePath, "oxfmt")
	if err != nil {
		return JSFormatResult{}, err
	}
	out, err := runFormatterCommand(ctx, f.Path, binary, []string{"--stdin-filepath", absPath}, req.Content)
	if err != nil {
		return JSFormatResult{}, err
	}
	return JSFormatResult{
		Formatter: "oxfmt",
		Formatted: out,
		Changed:   out != req.Content,
	}, nil
}

// FormatWithBiome runs Biome format/organize-imports over stdin/stdout for a trusted project.
func (f *Folder) FormatWithBiome(ctx context.Context, settings BiomeSettings, req JSFormatRequest) (JSFormatResult, error) {
	absPath, err := f.validateFormatRequest(req)
	if err != nil {
		return JSFormatResult{}, err
	}
	settings = NormalizeBiomeSettings(settings)
	if settings.Mode == JSFormatterDisabled {
		return JSFormatResult{Formatter: "biome", Formatted: req.Content, Skipped: true, SkipReason: "disabled"}, nil
	}
	if !settings.FormatOnAction && !settings.OrganizeImports {
		return JSFormatResult{Formatter: "biome", Formatted: req.Content, Skipped: true, SkipReason: "no biome actions enabled"}, nil
	}
	if ok, reason := checkFormatterTrigger(req.Trigger, settings.RunOnReformat, settings.RunOnSave); !ok {
		return JSFormatResult{Formatter: "biome", Formatted: req.Content, Skipped: true, SkipReason: reason}, nil
	}
	if !MatchJSFormatterGlob(settings.FileGlob, req.RelativePath) {
		return JSFormatResult{Formatter: "biome", Formatted: req.Content, Skipped: true, SkipReason: "glob mismatch"}, nil
	}
	binary, err := resolveJSFormatterBinary(f.Path, settings.Mode, settings.ExecutablePath, "biome")
	if err != nil {
		return JSFormatResult{}, err
	}

	var args []string
	if settings.OrganizeImports {
		formatterFlag := "--formatter-enabled=false"
		if settings.FormatOnAction {
			formatterFlag = "--formatter-enabled=true"
		}
		args = []string{"check", "--write", "--linter-enabled=false", formatterFlag, "--organize-imports-enabled=true"}
	} else {
		args = []string{"format"}
	}
	if settings.ConfigPath != "" {
		if strings.ContainsRune(settings.ConfigPath, 0) {
			return JSFormatResult{}, fs.ErrInvalid
		}
		configTarget := settings.ConfigPath
		if !filepath.IsAbs(configTarget) {
			configTarget = filepath.Join(f.Path, configTarget)
		}
		// Biome --config-path accepts a file or directory; pass as explicit argument.
		args = append(args, "--config-path", configTarget)
	}
	args = append(args, "--stdin-file-path", absPath)

	out, err := runFormatterCommand(ctx, f.Path, binary, args, req.Content)
	if err != nil {
		return JSFormatResult{}, err
	}
	return JSFormatResult{
		Formatter: "biome",
		Formatted: out,
		Changed:   out != req.Content,
	}, nil
}

// FormatWithDprint runs `dprint fmt --stdin <path>` over stdin/stdout for a trusted project.
func (f *Folder) FormatWithDprint(ctx context.Context, settings DprintSettings, req JSFormatRequest) (JSFormatResult, error) {
	absPath, err := f.validateFormatRequest(req)
	if err != nil {
		return JSFormatResult{}, err
	}
	settings = NormalizeDprintSettings(settings)
	if settings.Mode == JSFormatterDisabled {
		return JSFormatResult{Formatter: FormatProviderDprint, Formatted: req.Content, Skipped: true, SkipReason: "disabled"}, nil
	}
	if ok, reason := checkFormatterTrigger(req.Trigger, settings.RunOnReformat, settings.RunOnSave); !ok {
		return JSFormatResult{Formatter: FormatProviderDprint, Formatted: req.Content, Skipped: true, SkipReason: reason}, nil
	}
	if !MatchJSFormatterGlob(settings.FileGlob, req.RelativePath) {
		return JSFormatResult{Formatter: FormatProviderDprint, Formatted: req.Content, Skipped: true, SkipReason: "glob mismatch"}, nil
	}
	binary, err := resolveJSFormatterBinary(f.Path, settings.Mode, settings.ExecutablePath, "dprint")
	if err != nil {
		return JSFormatResult{}, err
	}
	args := []string{"fmt"}
	if settings.ConfigPath != "" {
		if strings.ContainsRune(settings.ConfigPath, 0) {
			return JSFormatResult{}, fs.ErrInvalid
		}
		configTarget := settings.ConfigPath
		if !filepath.IsAbs(configTarget) {
			configTarget = filepath.Join(f.Path, configTarget)
		}
		args = append(args, "--config", configTarget)
	}
	args = append(args, "--stdin", absPath)

	out, err := runFormatterCommand(ctx, f.Path, binary, args, req.Content)
	if err != nil {
		return JSFormatResult{}, err
	}
	return JSFormatResult{
		Formatter: FormatProviderDprint,
		Formatted: out,
		Changed:   out != req.Content,
	}, nil
}

// FormatJavaScript runs the first enabled and matching JS formatter (Biome, dprint, oxfmt, or Prettier).
func (f *Folder) FormatJavaScript(ctx context.Context, settings JSFormattersSettings, req JSFormatRequest) (JSFormatResult, error) {
	if err := f.RequireTrust(); err != nil {
		return JSFormatResult{}, err
	}
	settings = NormalizeJSFormattersSettings(settings)
	if settings.Biome.Mode != JSFormatterDisabled && MatchJSFormatterGlob(settings.Biome.FileGlob, req.RelativePath) {
		res, err := f.FormatWithBiome(ctx, settings.Biome, req)
		if err != nil || !res.Skipped {
			return res, err
		}
	}
	if settings.Dprint.Mode != JSFormatterDisabled && MatchJSFormatterGlob(settings.Dprint.FileGlob, req.RelativePath) {
		res, err := f.FormatWithDprint(ctx, settings.Dprint, req)
		if err != nil || !res.Skipped {
			return res, err
		}
	}
	if settings.Oxfmt.Mode != JSFormatterDisabled && MatchJSFormatterGlob(settings.Oxfmt.FileGlob, req.RelativePath) {
		res, err := f.FormatWithOxfmt(ctx, settings.Oxfmt, req)
		if err != nil || !res.Skipped {
			return res, err
		}
	}
	if settings.Prettier.Mode != JSFormatterDisabled && MatchJSFormatterGlob(settings.Prettier.FileGlob, req.RelativePath) {
		res, err := f.FormatWithPrettier(ctx, settings.Prettier, req)
		if err != nil || !res.Skipped {
			return res, err
		}
	}
	return JSFormatResult{Formatted: req.Content, Skipped: true, SkipReason: "no matching formatter enabled"}, nil
}

func isWindowsHost() bool {
	return runtime.GOOS == "windows"
}
