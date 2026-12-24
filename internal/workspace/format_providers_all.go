package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Additional language-neutral formatter provider IDs covering all major ecosystems.
const (
	FormatProviderJavaBuiltin      = "java-builtin"
	FormatProviderGoogleJavaFormat = "google-java-format"
	FormatProviderRustfmt          = "rustfmt"
	FormatProviderZigFmt           = "zig-fmt"
	FormatProviderDartFormat       = "dart-format"
	FormatProviderClangFormat      = "clang-format"
	FormatProviderSwiftFormat      = "swift-format"
	FormatProviderKtfmt            = "ktfmt"
	FormatProviderKtlint           = "ktlint"
	FormatProviderDotnetFormat     = "dotnet-format"
	FormatProviderCSharpier        = "csharpier"
	FormatProviderPHPCSFixer       = "php-cs-fixer"
	FormatProviderPint             = "pint"
	FormatProviderRuboCop          = "rubocop"
	FormatProviderGenericLSP       = "lsp"
)

// IsJSWebFormatLanguage reports whether languageID participates in the
// JS/TS/Web formatter chain (Biome / oxfmt / Prettier + LSP fallback).
func IsJSWebFormatLanguage(languageID string) bool {
	switch strings.ToLower(strings.TrimSpace(languageID)) {
	case "javascript", "javascriptreact", "typescript", "typescriptreact",
		"json", "jsonc", "css", "scss", "less", "sass",
		"html", "vue", "svelte", "astro", "markdown", "yaml", "graphql":
		return true
	default:
		return false
	}
}

// DetectJSProjectFormatter inspects read-only project config files to determine
// the highest-priority JS/Web formatter: Biome -> dprint -> oxfmt -> Prettier.
func DetectJSProjectFormatter(projectRoot, biomeConfigPath string) (string, string) {
	if projectRoot == "" {
		return "", ""
	}
	if cfg := DetectBiomeConfig(projectRoot, biomeConfigPath); cfg != "" {
		return FormatProviderBiome, "Matched " + cfg
	}
	if cfg := DetectDprintConfig(projectRoot, ""); cfg != "" {
		return FormatProviderDprint, "Matched " + cfg
	}
	if cfg := DetectOxfmtConfig(projectRoot); cfg != "" {
		return FormatProviderOxfmt, "Matched " + cfg
	}
	if cfg := DetectPrettierConfig(projectRoot); cfg != "" {
		return FormatProviderPrettier, "Matched " + cfg
	}
	return "", ""
}

// LanguageFormatResolutionInput supplies all settings, project state, CLI paths,
// and active LSP servers to compute a deterministic FormatPlan for any language.
type LanguageFormatResolutionInput struct {
	LanguageID        string
	ProjectRoot       string
	FilePath          string
	Action            FormatActionKind
	OnSave            bool
	Trusted           bool
	ProjectPreference string
	GlobalPreference  string
	ActiveLSPServers  []string

	// Language-specific settings & resolved CLI executables
	JSFormatters     JSFormattersSettings
	JavaOptions      JavaFormatOptions
	GoogleJavaPath   string
	RustfmtPath      string
	ZigPath          string
	DartPath         string
	ClangFormatPath  string
	ClangFormatStyle string
	SwiftFormatPath  string
	KotlinSettings   KotlinSettings
	KotlinFmtKind    string // "ktfmt" or "ktlint"
	KotlinFmtPath    string
	DotnetPath       string
	CSharpierPath    string
	PHPCSFixerPath   string
	PintPath         string
	RuboCopPath      string
}

// ResolveLanguageFormatPlan computes the unified ordered FormatProvider plan
// across all supported languages, falling back to generic LSP formatting for
// every other language in the 60+ catalog.
func ResolveLanguageFormatPlan(in LanguageFormatResolutionInput) FormatPlan {
	lang := strings.ToLower(strings.TrimSpace(in.LanguageID))
	action := in.Action
	if action == "" {
		action = FormatActionReformat
	}
	var steps []FormatPlanStep
	seen := make(map[string]bool)
	addStep := func(step FormatPlanStep) {
		if step.ProviderID == "" {
			return
		}
		key := step.ProviderID + ":" + string(step.Backend) + ":" + step.LSPServer
		if seen[key] {
			return
		}
		seen[key] = true
		steps = append(steps, step)
	}
	addActiveLSPs := func(reason string) {
		for _, srv := range in.ActiveLSPServers {
			addStep(FormatPlanStep{
				ProviderID: srv,
				Backend:    FormatBackendLSP,
				LSPServer:  srv,
				Reason:     reason,
			})
		}
	}
	addGenericLSP := func() {
		if len(in.ActiveLSPServers) > 0 {
			addActiveLSPs("Active language server")
			return
		}
		addStep(FormatPlanStep{
			ProviderID: FormatProviderGenericLSP,
			Backend:    FormatBackendLSP,
			Reason:     "Language server fallback",
		})
	}

	switch lang {
	case "go":
		addStep(FormatPlanStep{
			ProviderID: FormatProviderGofmt,
			Backend:    FormatBackendInProcess,
			Reason:     "Go formatter",
		})

	case "java":
		javaOpts := NormalizeJavaFormatOptions(in.JavaOptions)
		if javaOpts.FormatterMode == "google-java-format" && action == FormatActionReformat && in.GoogleJavaPath != "" {
			addStep(FormatPlanStep{
				ProviderID: FormatProviderGoogleJavaFormat,
				Backend:    FormatBackendCLI,
				CLIPath:    in.GoogleJavaPath,
				Reason:     "google-java-format (CLI)",
			})
		}
		addActiveLSPs("Active language server")
		if action == FormatActionReformat || action == FormatActionOrganizeImports {
			addStep(FormatPlanStep{
				ProviderID: FormatProviderJavaBuiltin,
				Backend:    FormatBackendInProcess,
				Reason:     "Built-in Java formatter",
			})
		}

	case "rust":
		if action == FormatActionReformat && in.RustfmtPath != "" {
			addStep(FormatPlanStep{
				ProviderID: FormatProviderRustfmt,
				Backend:    FormatBackendCLI,
				CLIPath:    in.RustfmtPath,
				Reason:     "rustfmt (CLI)",
			})
		}
		addActiveLSPs("Active language server")
		if action != FormatActionReformat && in.RustfmtPath != "" && action == FormatActionRangeReformat {
			addStep(FormatPlanStep{
				ProviderID: FormatProviderRustfmt,
				Backend:    FormatBackendCLI,
				CLIPath:    in.RustfmtPath,
				Reason:     "rustfmt (CLI)",
			})
		}

	case "zig":
		if action == FormatActionReformat && in.ZigPath != "" {
			addStep(FormatPlanStep{
				ProviderID: FormatProviderZigFmt,
				Backend:    FormatBackendCLI,
				CLIPath:    in.ZigPath,
				Reason:     "zig fmt (CLI)",
			})
		}
		addActiveLSPs("Active language server")

	case "dart":
		if action == FormatActionReformat && in.DartPath != "" {
			addStep(FormatPlanStep{
				ProviderID: FormatProviderDartFormat,
				Backend:    FormatBackendCLI,
				CLIPath:    in.DartPath,
				Reason:     "dart format (CLI)",
			})
		}

	case "c", "cpp", "objective-c", "objective-cpp", "arduino":
		if (action == FormatActionReformat || action == FormatActionRangeReformat) && in.ClangFormatPath != "" {
			addStep(FormatPlanStep{
				ProviderID: FormatProviderClangFormat,
				Backend:    FormatBackendCLI,
				CLIPath:    in.ClangFormatPath,
				Reason:     "clang-format (CLI)",
			})
		}
		addActiveLSPs("Active language server")

	case "swift":
		if action == FormatActionReformat && in.SwiftFormatPath != "" {
			addStep(FormatPlanStep{
				ProviderID: FormatProviderSwiftFormat,
				Backend:    FormatBackendCLI,
				CLIPath:    in.SwiftFormatPath,
				Reason:     "swift-format (CLI)",
			})
		}
		addActiveLSPs("Active language server")

	case "kotlin":
		kt := NormalizeKotlinSettings(in.KotlinSettings)
		if kt.FormatterEngine == "lsp" {
			addActiveLSPs("Kotlin LSP formatter")
		} else {
			if action == FormatActionReformat && in.KotlinFmtPath != "" {
				pid := FormatProviderKtfmt
				if in.KotlinFmtKind == FormatProviderKtlint {
					pid = FormatProviderKtlint
				}
				addStep(FormatPlanStep{
					ProviderID: pid,
					Backend:    FormatBackendCLI,
					CLIPath:    in.KotlinFmtPath,
					Reason:     pid + " (CLI)",
				})
			}
			addActiveLSPs("Active language server")
		}

	case "csharp", "fsharp":
		// Prefer CSharpier for C# when configured/installed, then active Roslyn/OmniSharp/FsAutoComplete LSP, then dotnet format CLI.
		if lang == "csharp" && action == FormatActionReformat && in.CSharpierPath != "" {
			addStep(FormatPlanStep{
				ProviderID: FormatProviderCSharpier,
				Backend:    FormatBackendCLI,
				CLIPath:    in.CSharpierPath,
				Reason:     "CSharpier (CLI)",
			})
		}
		addActiveLSPs("Active language server")
		if action == FormatActionReformat && in.DotnetPath != "" {
			addStep(FormatPlanStep{
				ProviderID: FormatProviderDotnetFormat,
				Backend:    FormatBackendCLI,
				CLIPath:    in.DotnetPath,
				Reason:     "dotnet format (CLI)",
			})
		}

	case "php":
		if action == FormatActionReformat || action == FormatActionCleanup {
			if in.PintPath != "" {
				addStep(FormatPlanStep{
					ProviderID: FormatProviderPint,
					Backend:    FormatBackendCLI,
					CLIPath:    in.PintPath,
					Reason:     "Laravel Pint (CLI)",
				})
			}
			if in.PHPCSFixerPath != "" {
				addStep(FormatPlanStep{
					ProviderID: FormatProviderPHPCSFixer,
					Backend:    FormatBackendCLI,
					CLIPath:    in.PHPCSFixerPath,
					Reason:     "PHP-CS-Fixer (CLI)",
				})
			}
		}
		addActiveLSPs("Active language server")

	case "ruby":
		if (action == FormatActionReformat || action == FormatActionCleanup) && in.RuboCopPath != "" {
			addStep(FormatPlanStep{
				ProviderID: FormatProviderRuboCop,
				Backend:    FormatBackendCLI,
				CLIPath:    in.RuboCopPath,
				Reason:     "RuboCop (CLI)",
			})
		}
		addActiveLSPs("Active language server")

	default:
		if IsJSWebFormatLanguage(lang) {
			return resolveJSWebFormatPlan(in)
		}
		addGenericLSP()
	}

	if len(steps) == 0 && IsJSWebFormatLanguage(lang) {
		return resolveJSWebFormatPlan(in)
	}
	if len(steps) == 0 {
		return FormatPlan{Reason: "No formatter available for " + lang}
	}
	return FormatPlan{
		Primary:   steps[0],
		Fallbacks: steps[1:],
		Reason:    steps[0].Reason,
	}
}

func resolveJSWebFormatPlan(in LanguageFormatResolutionInput) FormatPlan {
	action := in.Action
	if action == "" {
		action = FormatActionReformat
	}
	settings := NormalizeJSFormattersSettings(in.JSFormatters)
	trigger := JSFormatTriggerReformat
	if in.OnSave {
		trigger = JSFormatTriggerSave
	}

	hasLSP := func(id string) bool {
		return slices.Contains(in.ActiveLSPServers, id)
	}

	biomeMatches := func() bool {
		if settings.Biome.Mode == JSFormatterDisabled {
			return false
		}
		if ok, _ := checkFormatterTrigger(trigger, settings.Biome.RunOnReformat, settings.Biome.RunOnSave); !ok {
			return false
		}
		if in.FilePath != "" && !MatchJSFormatterGlob(settings.Biome.FileGlob, in.FilePath) {
			return false
		}
		switch action {
		case FormatActionOrganizeImports:
			return settings.Biome.OrganizeImports
		case FormatActionCleanup:
			return settings.Biome.FormatOnAction || settings.Biome.OrganizeImports
		case FormatActionReformat:
			return settings.Biome.FormatOnAction || settings.Biome.OrganizeImports
		default:
			return false
		}
	}
	dprintMatches := func() bool {
		if action != FormatActionReformat || settings.Dprint.Mode == JSFormatterDisabled {
			return false
		}
		if ok, _ := checkFormatterTrigger(trigger, settings.Dprint.RunOnReformat, settings.Dprint.RunOnSave); !ok {
			return false
		}
		return in.FilePath == "" || MatchJSFormatterGlob(settings.Dprint.FileGlob, in.FilePath)
	}
	oxfmtMatches := func() bool {
		if action != FormatActionReformat || settings.Oxfmt.Mode == JSFormatterDisabled {
			return false
		}
		if ok, _ := checkFormatterTrigger(trigger, settings.Oxfmt.RunOnReformat, settings.Oxfmt.RunOnSave); !ok {
			return false
		}
		return in.FilePath == "" || MatchJSFormatterGlob(settings.Oxfmt.FileGlob, in.FilePath)
	}
	prettierMatches := func() bool {
		if action != FormatActionReformat || settings.Prettier.Mode == JSFormatterDisabled {
			return false
		}
		if ok, _ := checkFormatterTrigger(trigger, settings.Prettier.RunOnReformat, settings.Prettier.RunOnSave); !ok {
			return false
		}
		return in.FilePath == "" || MatchJSFormatterGlob(settings.Prettier.FileGlob, in.FilePath)
	}

	type choice struct {
		id     string
		reason string
	}
	var ordered []choice
	addChoice := func(id, reason string) {
		id = strings.ToLower(strings.TrimSpace(id))
		if id == "" || id == "auto" {
			return
		}
		if slices.ContainsFunc(ordered, func(c choice) bool { return c.id == id }) {
			return
		}
		ordered = append(ordered, choice{id: id, reason: reason})
	}

	// 1. Explicit project preference
	if pref := strings.ToLower(strings.TrimSpace(in.ProjectPreference)); pref != "" && pref != "auto" {
		addChoice(pref, "Explicit project preference")
	}
	// 2. Project config priority: biome.json -> .oxfmtrc -> .prettierrc
	if detected, reason := DetectJSProjectFormatter(in.ProjectRoot, settings.Biome.ConfigPath); detected != "" {
		addChoice(detected, reason)
	}
	// 3. Global preference
	if pref := strings.ToLower(strings.TrimSpace(in.GlobalPreference)); pref != "" && pref != "auto" {
		addChoice(pref, "Global formatter preference")
	}
	// 4. Configured JS formatters in canonical priority order
	addChoice(FormatProviderBiome, "Configured Biome formatter")
	addChoice(FormatProviderDprint, "Configured dprint formatter")
	addChoice(FormatProviderOxfmt, "Configured oxfmt formatter")
	addChoice(FormatProviderPrettier, "Configured Prettier formatter")

	var steps []FormatPlanStep
	seen := make(map[string]bool)
	addStep := func(s FormatPlanStep) {
		key := s.ProviderID + ":" + string(s.Backend) + ":" + s.LSPServer
		if seen[key] {
			return
		}
		seen[key] = true
		steps = append(steps, s)
	}

	for _, c := range ordered {
		switch c.id {
		case FormatProviderBiome:
			if hasLSP(FormatProviderBiome) {
				addStep(FormatPlanStep{
					ProviderID: FormatProviderBiome,
					Backend:    FormatBackendLSP,
					LSPServer:  FormatProviderBiome,
					Reason:     c.reason + " (LSP)",
				})
			}
			if biomeMatches() {
				addStep(FormatPlanStep{
					ProviderID: FormatProviderBiome,
					Backend:    FormatBackendCLI,
					Reason:     c.reason + " (CLI)",
				})
			}
		case FormatProviderDprint:
			if dprintMatches() {
				addStep(FormatPlanStep{
					ProviderID: FormatProviderDprint,
					Backend:    FormatBackendCLI,
					Reason:     c.reason + " (CLI)",
				})
			}
		case FormatProviderOxfmt:
			if oxfmtMatches() {
				addStep(FormatPlanStep{
					ProviderID: FormatProviderOxfmt,
					Backend:    FormatBackendCLI,
					Reason:     c.reason + " (CLI)",
				})
			}
		case FormatProviderPrettier:
			if prettierMatches() {
				addStep(FormatPlanStep{
					ProviderID: FormatProviderPrettier,
					Backend:    FormatBackendCLI,
					Reason:     c.reason + " (CLI)",
				})
			}
		}
	}

	// 5. Active LSP servers fallback (vtsls, typescript-language-server, deno, vue, html, css, json, etc.)
	for _, srv := range in.ActiveLSPServers {
		addStep(FormatPlanStep{
			ProviderID: srv,
			Backend:    FormatBackendLSP,
			LSPServer:  srv,
			Reason:     "Active language server",
		})
	}
	if len(steps) == 0 {
		return FormatPlan{Reason: "No JS/Web formatter available"}
	}
	return FormatPlan{
		Primary:   steps[0],
		Fallbacks: steps[1:],
		Reason:    steps[0].Reason,
	}
}

// --- Built-in & CLI FormatProvider Implementations ---

// GoFormatProvider formats Go source in-process using gofmt or gofumpt.
type GoFormatProvider struct {
	Strict bool
}

func (p GoFormatProvider) ID() string {
	if p.Strict {
		return FormatProviderGofumpt
	}
	return FormatProviderGofmt
}
func (p GoFormatProvider) Languages() []string          { return []string{"go"} }
func (p GoFormatProvider) Backend() FormatBackendKind   { return FormatBackendInProcess }
func (p GoFormatProvider) Supports(a FormatActionKind) bool {
	return a == "" || a == FormatActionReformat
}
func (p GoFormatProvider) Format(_ context.Context, req FormatRequest) (FormatResult, error) {
	out, err := FormatGoSource(req.Text, p.Strict)
	if err != nil {
		return FormatResult{}, err
	}
	return FormatResult{
		Text:       out,
		Changed:    out != req.Text,
		ProviderID: p.ID(),
		Backend:    FormatBackendInProcess,
		Reason:     p.ID(),
	}, nil
}

// FormatJavaBuiltin provides safe, deterministic in-process Java formatting
// and import organization using JavaFormatOptions without spawning any process.
func FormatJavaBuiltin(source string, action FormatActionKind, opts JavaFormatOptions) string {
	opts = NormalizeJavaFormatOptions(opts)
	normalized := strings.ReplaceAll(source, "\r\n", "\n")
	if action == FormatActionOrganizeImports {
		return organizeJavaImportsInSource(normalized, opts)
	}
	text := organizeJavaImportsInSource(normalized, opts)
	indentUnit := strings.Repeat(" ", opts.IndentSize)
	if opts.UseTab {
		indentUnit = "\t"
	}
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	depth := 0
	inBlockComment := false
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			out = append(out, "")
			continue
		}
		leadClose := 0
		if !inBlockComment {
			for _, r := range trimmed {
				if r == '}' {
					leadClose++
				} else {
					break
				}
			}
		}
		lineDepth := max(0, depth-leadClose)
		out = append(out, strings.Repeat(indentUnit, lineDepth)+trimmed)
		delta, nextComment := countJavaBraceDelta(trimmed, inBlockComment)
		inBlockComment = nextComment
		depth = max(0, depth+delta)
	}
	result := strings.Join(out, "\n")
	if !strings.HasSuffix(result, "\n") && result != "" {
		result += "\n"
	}
	return result
}

func organizeJavaImportsInSource(source string, opts JavaFormatOptions) string {
	lines := strings.Split(source, "\n")
	firstImport, lastImport := -1, -1
	var normal, statics []string
	seenNormal := make(map[string]bool)
	seenStatic := make(map[string]bool)

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "import static ") && strings.HasSuffix(trimmed, ";") {
			if firstImport < 0 {
				firstImport = i
			}
			lastImport = i
			sym := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "import static "), ";"))
			if sym != "" && !seenStatic[sym] {
				seenStatic[sym] = true
				statics = append(statics, sym)
			}
			continue
		}
		if strings.HasPrefix(trimmed, "import ") && strings.HasSuffix(trimmed, ";") {
			if firstImport < 0 {
				firstImport = i
			}
			lastImport = i
			sym := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "import "), ";"))
			if sym != "" && !seenNormal[sym] {
				seenNormal[sym] = true
				normal = append(normal, sym)
			}
			continue
		}
		if firstImport >= 0 && trimmed != "" {
			break
		}
	}
	if firstImport < 0 || (len(normal) == 0 && len(statics) == 0) {
		return source
	}
	block := strings.TrimRight(formatJavaImportBlock(normal, statics, opts), "\n")
	var rebuilt []string
	rebuilt = append(rebuilt, lines[:firstImport]...)
	rebuilt = append(rebuilt, strings.Split(block, "\n")...)
	rebuilt = append(rebuilt, lines[lastImport+1:]...)
	return strings.Join(rebuilt, "\n")
}

func countJavaBraceDelta(line string, inBlockComment bool) (int, bool) {
	delta := 0
	inStr := false
	inChar := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if inBlockComment {
			if ch == '*' && i+1 < len(line) && line[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}
		if inStr {
			if ch == '\\' && i+1 < len(line) {
				i++
				continue
			}
			if ch == '"' {
				inStr = false
			}
			continue
		}
		if inChar {
			if ch == '\\' && i+1 < len(line) {
				i++
				continue
			}
			if ch == '\'' {
				inChar = false
			}
			continue
		}
		if ch == '/' && i+1 < len(line) {
			if line[i+1] == '/' {
				break
			}
			if line[i+1] == '*' {
				inBlockComment = true
				i++
				continue
			}
		}
		switch ch {
		case '"':
			inStr = true
		case '\'':
			inChar = true
		case '{':
			delta++
		case '}':
			delta--
		}
	}
	return delta, inBlockComment
}

// RunCSharpierCLI runs `csharpier --write-stdout` over stdin/stdout, strictly trust-gated.
func RunCSharpierCLI(ctx context.Context, exePath string, req FormatRequest) (FormatResult, error) {
	if !req.Trusted {
		return FormatResult{}, ErrRestricted
	}
	if strings.TrimSpace(exePath) == "" {
		return FormatResult{}, errors.New("csharpier executable path is empty")
	}
	args := []string{"format", "--write-stdout"}
	if req.FilePath != "" {
		args = append(args, "--stdin-path", req.FilePath)
	}
	out, err := runFormatProviderCommand(ctx, exePath, args, req.ProjectRoot, req.Text)
	if err != nil {
		// Fallback to CSharpier v0.x CLI flags (`--write-stdout`) if `format` subcommand is unsupported.
		out, err = runFormatProviderCommand(ctx, exePath, []string{"--write-stdout"}, req.ProjectRoot, req.Text)
		if err != nil {
			return FormatResult{}, err
		}
	}
	return FormatResult{
		Text:       out,
		Changed:    out != req.Text,
		ProviderID: FormatProviderCSharpier,
		Backend:    FormatBackendCLI,
		Reason:     "CSharpier (CLI)",
	}, nil
}

// RunRustfmtCLI runs `rustfmt --emit stdout` over stdin/stdout, strictly trust-gated.
func RunRustfmtCLI(ctx context.Context, exePath string, req FormatRequest) (FormatResult, error) {
	if !req.Trusted {
		return FormatResult{}, ErrRestricted
	}
	if strings.TrimSpace(exePath) == "" {
		return FormatResult{}, errors.New("rustfmt executable path is empty")
	}
	args := []string{"--emit", "stdout"}
	out, err := runFormatProviderCommand(ctx, exePath, args, req.ProjectRoot, req.Text)
	if err != nil {
		return FormatResult{}, err
	}
	return FormatResult{
		Text:       out,
		Changed:    out != req.Text,
		ProviderID: FormatProviderRustfmt,
		Backend:    FormatBackendCLI,
		Reason:     "rustfmt (CLI)",
	}, nil
}

// RunZigFmtCLI runs `zig fmt --stdin` over stdin/stdout, strictly trust-gated.
func RunZigFmtCLI(ctx context.Context, exePath string, req FormatRequest) (FormatResult, error) {
	if !req.Trusted {
		return FormatResult{}, ErrRestricted
	}
	if strings.TrimSpace(exePath) == "" {
		return FormatResult{}, errors.New("zig executable path is empty")
	}
	out, err := runFormatProviderCommand(ctx, exePath, []string{"fmt", "--stdin"}, req.ProjectRoot, req.Text)
	if err != nil {
		return FormatResult{}, err
	}
	return FormatResult{
		Text:       out,
		Changed:    out != req.Text,
		ProviderID: FormatProviderZigFmt,
		Backend:    FormatBackendCLI,
		Reason:     "zig fmt (CLI)",
	}, nil
}

// RunDartFormatCLI runs `dart format` over stdin/stdout, strictly trust-gated.
func RunDartFormatCLI(ctx context.Context, exePath string, req FormatRequest) (FormatResult, error) {
	if !req.Trusted {
		return FormatResult{}, ErrRestricted
	}
	if strings.TrimSpace(exePath) == "" {
		return FormatResult{}, errors.New("dart executable path is empty")
	}
	out, err := runFormatProviderCommand(ctx, exePath, []string{"format"}, req.ProjectRoot, req.Text)
	if err != nil {
		return FormatResult{}, err
	}
	return FormatResult{
		Text:       out,
		Changed:    out != req.Text,
		ProviderID: FormatProviderDartFormat,
		Backend:    FormatBackendCLI,
		Reason:     "dart format (CLI)",
	}, nil
}

// RunClangFormatCLI runs `clang-format` over stdin/stdout, strictly trust-gated.
func RunClangFormatCLI(ctx context.Context, exePath, style string, req FormatRequest) (FormatResult, error) {
	if !req.Trusted {
		return FormatResult{}, ErrRestricted
	}
	if strings.TrimSpace(exePath) == "" {
		return FormatResult{}, errors.New("clang-format executable path is empty")
	}
	filename := req.FilePath
	if filename == "" {
		filename = "stdin.cpp"
	}
	args := []string{"--assume-filename=" + filename}
	if s := strings.TrimSpace(style); s != "" {
		args = append(args, "--style="+s)
	}
	if req.Action == FormatActionRangeReformat && req.Range != nil {
		startLine := max(1, req.Range.StartLine+1)
		endLine := max(startLine, req.Range.EndLine+1)
		args = append(args, fmt.Sprintf("--lines=%d:%d", startLine, endLine))
	}
	out, err := runFormatProviderCommand(ctx, exePath, args, req.ProjectRoot, req.Text)
	if err != nil {
		return FormatResult{}, err
	}
	return FormatResult{
		Text:       out,
		Changed:    out != req.Text,
		ProviderID: FormatProviderClangFormat,
		Backend:    FormatBackendCLI,
		Reason:     "clang-format (CLI)",
	}, nil
}

// RunSwiftFormatCLI runs `swift-format format` over stdin/stdout, strictly trust-gated.
func RunSwiftFormatCLI(ctx context.Context, exePath string, req FormatRequest) (FormatResult, error) {
	if !req.Trusted {
		return FormatResult{}, ErrRestricted
	}
	if strings.TrimSpace(exePath) == "" {
		return FormatResult{}, errors.New("swift-format executable path is empty")
	}
	filename := req.FilePath
	if filename == "" {
		filename = "stdin.swift"
	}
	args := []string{"format", "--assume-filename", filename}
	out, err := runFormatProviderCommand(ctx, exePath, args, req.ProjectRoot, req.Text)
	if err != nil {
		return FormatResult{}, err
	}
	return FormatResult{
		Text:       out,
		Changed:    out != req.Text,
		ProviderID: FormatProviderSwiftFormat,
		Backend:    FormatBackendCLI,
		Reason:     "swift-format (CLI)",
	}, nil
}

// RunKtfmtCLI runs `ktfmt` over stdin/stdout, strictly trust-gated.
func RunKtfmtCLI(ctx context.Context, exePath, style string, req FormatRequest) (FormatResult, error) {
	if !req.Trusted {
		return FormatResult{}, ErrRestricted
	}
	if strings.TrimSpace(exePath) == "" {
		return FormatResult{}, errors.New("ktfmt executable path is empty")
	}
	var args []string
	switch strings.ToLower(strings.TrimSpace(style)) {
	case "google":
		args = append(args, "--google-style")
	case "dropbox":
		args = append(args, "--dropbox-style")
	default:
		args = append(args, "--kotlinlang-style")
	}
	args = append(args, "-")
	out, err := runFormatProviderCommand(ctx, exePath, args, req.ProjectRoot, req.Text)
	if err != nil {
		return FormatResult{}, err
	}
	return FormatResult{
		Text:       out,
		Changed:    out != req.Text,
		ProviderID: FormatProviderKtfmt,
		Backend:    FormatBackendCLI,
		Reason:     "ktfmt (CLI)",
	}, nil
}

// RunKtlintCLI runs `ktlint --format --stdin` over stdin/stdout, strictly trust-gated.
func RunKtlintCLI(ctx context.Context, exePath string, req FormatRequest) (FormatResult, error) {
	if !req.Trusted {
		return FormatResult{}, ErrRestricted
	}
	if strings.TrimSpace(exePath) == "" {
		return FormatResult{}, errors.New("ktlint executable path is empty")
	}
	filename := req.FilePath
	if filename == "" {
		filename = "stdin.kt"
	}
	args := []string{"--format", "--stdin", "--stdin-path=" + filename}
	out, err := runFormatProviderCommand(ctx, exePath, args, req.ProjectRoot, req.Text)
	if err != nil {
		return FormatResult{}, err
	}
	return FormatResult{
		Text:       out,
		Changed:    out != req.Text,
		ProviderID: FormatProviderKtlint,
		Backend:    FormatBackendCLI,
		Reason:     "ktlint (CLI)",
	}, nil
}

// RunDotnetFormatCLI runs `dotnet format` for a trusted project without leaving
// unintended workspace mutations when formatting in-memory buffers.
func RunDotnetFormatCLI(ctx context.Context, exePath string, req FormatRequest) (FormatResult, error) {
	if !req.Trusted {
		return FormatResult{}, ErrRestricted
	}
	if strings.TrimSpace(exePath) == "" {
		return FormatResult{}, errors.New("dotnet executable path is empty")
	}
	args := []string{"format", "whitespace", "--no-restore"}
	if req.FilePath != "" {
		args = append(args, "--include", req.FilePath)
	}
	out, err := runFormatProviderCommand(ctx, exePath, args, req.ProjectRoot, req.Text)
	if err != nil {
		return FormatResult{}, err
	}
	// Support both stdout-returning wrappers and in-place dotnet format invocations.
	if out != "" {
		return FormatResult{
			Text:       out,
			Changed:    out != req.Text,
			ProviderID: FormatProviderDotnetFormat,
			Backend:    FormatBackendCLI,
			Reason:     "dotnet format (CLI)",
		}, nil
	}
	if req.ProjectRoot != "" && req.FilePath != "" && filepath.IsLocal(req.FilePath) {
		if data, readErr := os.ReadFile(filepath.Join(req.ProjectRoot, req.FilePath)); readErr == nil {
			formatted := string(data)
			return FormatResult{
				Text:       formatted,
				Changed:    formatted != req.Text,
				ProviderID: FormatProviderDotnetFormat,
				Backend:    FormatBackendCLI,
				Reason:     "dotnet format (CLI)",
			}, nil
		}
	}
	return FormatResult{
		Text:       req.Text,
		Changed:    false,
		ProviderID: FormatProviderDotnetFormat,
		Backend:    FormatBackendCLI,
		Reason:     "dotnet format (CLI)",
	}, nil
}

// RunPHPCSFixerCLI formats PHP source using a temporary file so unsaved buffers
// never touch project files on disk. Strictly trust-gated.
func RunPHPCSFixerCLI(ctx context.Context, exePath string, req FormatRequest) (FormatResult, error) {
	if !req.Trusted {
		return FormatResult{}, ErrRestricted
	}
	if strings.TrimSpace(exePath) == "" {
		return FormatResult{}, errors.New("php-cs-fixer executable path is empty")
	}
	formatted, err := runTempFileFormatter(ctx, exePath, func(tmp string) []string {
		return []string{"fix", "--using-cache=no", "--quiet", tmp}
	}, req.ProjectRoot, ".php", req.Text)
	if err != nil {
		return FormatResult{}, err
	}
	return FormatResult{
		Text:       formatted,
		Changed:    formatted != req.Text,
		ProviderID: FormatProviderPHPCSFixer,
		Backend:    FormatBackendCLI,
		Reason:     "PHP-CS-Fixer (CLI)",
	}, nil
}

// RunPintCLI formats PHP source with Laravel Pint using an isolated temporary file.
// Strictly trust-gated.
func RunPintCLI(ctx context.Context, exePath string, req FormatRequest) (FormatResult, error) {
	if !req.Trusted {
		return FormatResult{}, ErrRestricted
	}
	if strings.TrimSpace(exePath) == "" {
		return FormatResult{}, errors.New("pint executable path is empty")
	}
	formatted, err := runTempFileFormatter(ctx, exePath, func(tmp string) []string {
		return []string{"--quiet", tmp}
	}, req.ProjectRoot, ".php", req.Text)
	if err != nil {
		return FormatResult{}, err
	}
	return FormatResult{
		Text:       formatted,
		Changed:    formatted != req.Text,
		ProviderID: FormatProviderPint,
		Backend:    FormatBackendCLI,
		Reason:     "Laravel Pint (CLI)",
	}, nil
}

// RunRuboCopCLI runs `rubocop --autocorrect --stdin <file> --stderr`, strictly trust-gated.
func RunRuboCopCLI(ctx context.Context, exePath string, req FormatRequest) (FormatResult, error) {
	if !req.Trusted {
		return FormatResult{}, ErrRestricted
	}
	if strings.TrimSpace(exePath) == "" {
		return FormatResult{}, errors.New("rubocop executable path is empty")
	}
	filename := req.FilePath
	if filename == "" {
		filename = "stdin.rb"
	}
	flag := "--autocorrect"
	if req.Action == FormatActionCleanup {
		flag = "--autocorrect-all"
	}
	args := []string{flag, "--stdin", filename, "--stderr"}
	out, err := runFormatProviderCommand(ctx, exePath, args, req.ProjectRoot, req.Text)
	if err != nil {
		return FormatResult{}, err
	}
	// RuboCop prints offenses followed by "====================\n<formatted source>".
	if _, after, found := strings.Cut(out, "====================\n"); found {
		out = after
	}
	return FormatResult{
		Text:       out,
		Changed:    out != req.Text,
		ProviderID: FormatProviderRuboCop,
		Backend:    FormatBackendCLI,
		Reason:     "RuboCop (CLI)",
	}, nil
}

func runTempFileFormatter(ctx context.Context, exePath string, buildArgs func(tmpFile string) []string, dir, ext, input string) (string, error) {
	tmpDir, err := os.MkdirTemp("", "nativeidea-fmt-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)
	tmpFile := filepath.Join(tmpDir, "buffer"+ext)
	if err := os.WriteFile(tmpFile, []byte(input), 0o600); err != nil {
		return "", err
	}
	args := buildArgs(tmpFile)
	if _, err := runFormatProviderCommand(ctx, exePath, args, dir, ""); err != nil {
		return "", err
	}
	data, err := os.ReadFile(tmpFile)
	if err != nil {
		return "", err
	}
	return string(data), nil
}
