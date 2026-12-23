package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// FormatActionKind identifies a code formatting or source cleanup operation.
type FormatActionKind string

const (
	FormatActionReformat        FormatActionKind = "reformat"
	FormatActionRangeReformat   FormatActionKind = "range-reformat"
	FormatActionOrganizeImports FormatActionKind = "organize-imports"
	FormatActionCleanup         FormatActionKind = "cleanup"
)

// FormatBackendKind identifies how a FormatProvider executes.
type FormatBackendKind string

const (
	FormatBackendNone      FormatBackendKind = ""
	FormatBackendLSP       FormatBackendKind = "lsp"
	FormatBackendCLI       FormatBackendKind = "cli"
	FormatBackendInProcess FormatBackendKind = "in-process"
)

// Well-known language-neutral formatter provider IDs.
const (
	FormatProviderRuff         = "ruff"
	FormatProviderBlack        = "black"
	FormatProviderBasedPyright = "basedpyright"
	FormatProviderGofmt        = "gofmt"
	FormatProviderGofumpt      = "gofumpt"
	FormatProviderPrettier     = "prettier"
	FormatProviderBiome        = "biome"
	FormatProviderOxfmt        = "oxfmt"
	FormatProviderDprint       = "dprint"
)

// FormatRange describes a 0-based line and UTF-16 column selection range.
type FormatRange struct {
	StartLine int
	StartCol  int
	EndLine   int
	EndCol    int
}

// FormatOptions carries language-neutral and formatter-specific options.
type FormatOptions struct {
	TabSize                int
	InsertSpaces           bool
	LineLength             int
	TrimTrailingWhitespace bool
	InsertFinalNewline     bool
	ConfigPath             string
	ExtraArgs              []string
}

// FormatRequest describes a formatting / import-organization / cleanup invocation.
type FormatRequest struct {
	LanguageID  string
	ProjectRoot string
	FilePath    string
	Text        string
	Range       *FormatRange
	Action      FormatActionKind
	Trusted     bool
	Options     FormatOptions
}

// FormatResult is returned by a FormatProvider execution.
type FormatResult struct {
	Text       string
	Changed    bool
	ProviderID string
	Backend    FormatBackendKind
	Reason     string
}

// FormatProvider is the language-neutral contract implemented by LSP, CLI, and
// in-process formatters (Python Ruff/Black, Go, and future Prettier/oxfmt/Biome/Java).
type FormatProvider interface {
	ID() string
	Languages() []string
	Supports(action FormatActionKind) bool
	Backend() FormatBackendKind
	Format(ctx context.Context, req FormatRequest) (FormatResult, error)
}

// FormatPlanStep represents a concrete execution attempt in priority order.
type FormatPlanStep struct {
	ProviderID string
	Backend    FormatBackendKind
	LSPServer  string
	CLIPath    string
	Reason     string
}

// FormatPlan holds the chosen provider step and ordered fallbacks.
type FormatPlan struct {
	Primary   FormatPlanStep
	Fallbacks []FormatPlanStep
	Reason    string
}

// Steps returns Primary followed by Fallbacks (omitting empty steps).
func (p FormatPlan) Steps() []FormatPlanStep {
	var out []FormatPlanStep
	if p.Primary.ProviderID != "" {
		out = append(out, p.Primary)
	}
	for _, fb := range p.Fallbacks {
		if fb.ProviderID != "" {
			out = append(out, fb)
		}
	}
	return out
}

// FormatResolutionInput supplies project, global, config, LSP, and CLI state
// to resolve the deterministic formatter priority chain.
type FormatResolutionInput struct {
	LanguageID        string
	ProjectRoot       string
	FilePath          string
	Action            FormatActionKind
	Trusted           bool
	ProjectPreference string // explicit project formatter preference ("ruff", "black", "")
	GlobalPreference  string // explicit global formatter preference ("ruff", "black", "")
	RuffEnabled       bool
	RuffFormat        bool
	RuffOrganize      bool
	RuffLint          bool
	BlackEnabled      bool
	BlackForAction    bool
	ActiveLSPServers  []string // active/configured LSP server IDs for the file (e.g. ["ruff", "basedpyright"])
	RuffCLIPath       string
	BlackCLIPath      string
}

// DetectPythonProjectFormatter inspects read-only project config files to
// determine whether the project configures Ruff or Black.
func DetectPythonProjectFormatter(projectRoot string) (string, string) {
	if projectRoot == "" {
		return "", ""
	}
	for _, name := range []string{"ruff.toml", ".ruff.toml"} {
		if info, err := os.Stat(filepath.Join(projectRoot, name)); err == nil && !info.IsDir() {
			return FormatProviderRuff, "Matched " + name
		}
	}
	pyproject := filepath.Join(projectRoot, "pyproject.toml")
	data, err := os.ReadFile(pyproject)
	if err != nil {
		return "", ""
	}
	content := string(data)
	hasRuff := containsTOMLTable(content, "tool.ruff")
	hasBlack := containsTOMLTable(content, "tool.black")
	hasRuffFormat := containsTOMLTable(content, "tool.ruff.format")
	switch {
	case hasRuffFormat:
		return FormatProviderRuff, "Matched pyproject.toml [tool.ruff.format]"
	case hasRuff && !hasBlack:
		return FormatProviderRuff, "Matched pyproject.toml [tool.ruff]"
	case hasBlack && !hasRuff:
		return FormatProviderBlack, "Matched pyproject.toml [tool.black]"
	case hasRuff && hasBlack:
		return FormatProviderRuff, "Matched pyproject.toml [tool.ruff]"
	default:
		return "", ""
	}
}

func containsTOMLTable(content, table string) bool {
	target := "[" + strings.ToLower(table)
	for line := range strings.SplitSeq(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, target+"]") || strings.HasPrefix(lower, target+".") {
			return true
		}
	}
	return false
}

// ResolvePythonFormatPlan computes the ordered FormatProvider execution plan for Python:
//  1. Explicit project formatter preference
//  2. Project config detection (ruff.toml / .ruff.toml / pyproject.toml [tool.ruff] vs [tool.black])
//  3. Global preference
//  4. Active LSP (ruff / basedpyright)
//  5. CLI subprocess fallback (ruff / black)
//
// Within Ruff, long-lived LSP (`ruff server`) is always preferred ahead of cold-starting the CLI.
func ResolvePythonFormatPlan(in FormatResolutionInput) FormatPlan {
	action := in.Action
	if action == "" {
		action = FormatActionReformat
	}

	ruffAllowedForAction := in.RuffEnabled && func() bool {
		switch action {
		case FormatActionOrganizeImports:
			return in.RuffOrganize
		case FormatActionCleanup:
			return in.RuffLint
		default:
			return in.RuffFormat
		}
	}()
	blackAllowedForAction := in.BlackEnabled && in.BlackForAction &&
		(action == FormatActionReformat || action == FormatActionRangeReformat)

	hasLSP := func(id string) bool {
		return slices.Contains(in.ActiveLSPServers, id)
	}

	stepsForTool := func(tool, reason string) []FormatPlanStep {
		switch tool {
		case FormatProviderRuff:
			if !ruffAllowedForAction {
				return nil
			}
			var steps []FormatPlanStep
			if hasLSP(FormatProviderRuff) {
				steps = append(steps, FormatPlanStep{
					ProviderID: FormatProviderRuff,
					Backend:    FormatBackendLSP,
					LSPServer:  FormatProviderRuff,
					Reason:     reason + " (LSP)",
				})
			}
			if in.RuffCLIPath != "" {
				steps = append(steps, FormatPlanStep{
					ProviderID: FormatProviderRuff,
					Backend:    FormatBackendCLI,
					CLIPath:    in.RuffCLIPath,
					Reason:     reason + " (CLI)",
				})
			}
			return steps
		case FormatProviderBlack:
			if !blackAllowedForAction || in.BlackCLIPath == "" {
				return nil
			}
			return []FormatPlanStep{{
				ProviderID: FormatProviderBlack,
				Backend:    FormatBackendCLI,
				CLIPath:    in.BlackCLIPath,
				Reason:     reason + " (CLI)",
			}}
		case FormatProviderBasedPyright:
			if hasLSP(FormatProviderBasedPyright) {
				return []FormatPlanStep{{
					ProviderID: FormatProviderBasedPyright,
					Backend:    FormatBackendLSP,
					LSPServer:  FormatProviderBasedPyright,
					Reason:     reason + " (LSP)",
				}}
			}
			return nil
		default:
			return nil
		}
	}

	type toolChoice struct {
		id     string
		reason string
	}
	var ordered []toolChoice
	addChoice := func(id, reason string) {
		id = strings.ToLower(strings.TrimSpace(id))
		if id == "" || id == "auto" {
			return
		}
		if slices.ContainsFunc(ordered, func(c toolChoice) bool { return c.id == id }) {
			return
		}
		ordered = append(ordered, toolChoice{id: id, reason: reason})
	}

	// 1. Explicit project formatter preference
	if pref := strings.ToLower(strings.TrimSpace(in.ProjectPreference)); pref != "" && pref != "auto" {
		addChoice(pref, "Explicit project preference")
	}

	// 2. Project config detection
	if detected, reason := DetectPythonProjectFormatter(in.ProjectRoot); detected != "" {
		// If Black is detected in pyproject.toml and Ruff isn't explicitly preferred, Black is enabled automatically when CLI exists if user hasn't disabled it;
		// however we still respect explicit enable toggles above.
		addChoice(detected, reason)
	}

	// 3. Global preference
	if pref := strings.ToLower(strings.TrimSpace(in.GlobalPreference)); pref != "" && pref != "auto" {
		addChoice(pref, "Global formatter preference")
	}

	// 4. Active LSP servers (ruff first, then basedpyright)
	for _, srv := range in.ActiveLSPServers {
		addChoice(srv, "Active language server")
	}

	// 5. CLI fallbacks
	if ruffAllowedForAction && in.RuffCLIPath != "" {
		addChoice(FormatProviderRuff, "Ruff CLI fallback")
	}
	if blackAllowedForAction && in.BlackCLIPath != "" {
		addChoice(FormatProviderBlack, "Black CLI fallback")
	}

	var allSteps []FormatPlanStep
	seen := make(map[string]bool)
	for _, choice := range ordered {
		for _, step := range stepsForTool(choice.id, choice.reason) {
			key := step.ProviderID + ":" + string(step.Backend)
			if seen[key] {
				continue
			}
			seen[key] = true
			allSteps = append(allSteps, step)
		}
	}
	if len(allSteps) == 0 {
		return FormatPlan{Reason: "No Python formatter available"}
	}
	return FormatPlan{
		Primary:   allSteps[0],
		Fallbacks: allSteps[1:],
		Reason:    allSteps[0].Reason,
	}
}

const defaultFormatCLITimeout = 10 * time.Second

// RuffCLIProvider runs Ruff as a bounded CLI subprocess over stdin/stdout.
type RuffCLIProvider struct {
	Executable string
}

func (p RuffCLIProvider) ID() string          { return FormatProviderRuff }
func (p RuffCLIProvider) Languages() []string { return []string{"python"} }
func (p RuffCLIProvider) Backend() FormatBackendKind {
	return FormatBackendCLI
}
func (p RuffCLIProvider) Supports(action FormatActionKind) bool {
	switch action {
	case FormatActionReformat, FormatActionRangeReformat, FormatActionOrganizeImports, FormatActionCleanup:
		return true
	default:
		return false
	}
}

func (p RuffCLIProvider) Format(ctx context.Context, req FormatRequest) (FormatResult, error) {
	return RunRuffCLI(ctx, p.Executable, req)
}

// BlackCLIProvider runs Black as a bounded CLI subprocess over stdin/stdout.
type BlackCLIProvider struct {
	Executable string
}

func (p BlackCLIProvider) ID() string          { return FormatProviderBlack }
func (p BlackCLIProvider) Languages() []string { return []string{"python"} }
func (p BlackCLIProvider) Backend() FormatBackendKind {
	return FormatBackendCLI
}
func (p BlackCLIProvider) Supports(action FormatActionKind) bool {
	return action == FormatActionReformat || action == FormatActionRangeReformat
}

func (p BlackCLIProvider) Format(ctx context.Context, req FormatRequest) (FormatResult, error) {
	return RunBlackCLI(ctx, p.Executable, req)
}

// RunRuffCLI invokes Ruff directly without a shell, strictly gated by Project Trust.
func RunRuffCLI(ctx context.Context, exePath string, req FormatRequest) (FormatResult, error) {
	if !req.Trusted {
		return FormatResult{}, ErrRestricted
	}
	if strings.TrimSpace(exePath) == "" {
		return FormatResult{}, errors.New("ruff executable path is empty")
	}
	filename := req.FilePath
	if filename == "" {
		filename = "stdin.py"
	}
	var args []string
	switch req.Action {
	case FormatActionOrganizeImports:
		args = []string{"check", "--select", "I", "--fix", "--exit-zero", "--stdin-filename", filename}
		if cfg := strings.TrimSpace(req.Options.ConfigPath); cfg != "" {
			args = append(args, "--config", cfg)
		}
		args = append(args, "-")
	case FormatActionCleanup:
		args = []string{"check", "--fix", "--exit-zero", "--stdin-filename", filename}
		if cfg := strings.TrimSpace(req.Options.ConfigPath); cfg != "" {
			args = append(args, "--config", cfg)
		}
		args = append(args, "-")
	case FormatActionRangeReformat:
		args = []string{"format", "--stdin-filename", filename}
		if req.Range != nil {
			startLine := max(1, req.Range.StartLine+1)
			startCol := max(1, req.Range.StartCol+1)
			endLine := max(startLine, req.Range.EndLine+1)
			endCol := max(1, req.Range.EndCol+1)
			args = append(args, "--range", fmt.Sprintf("%d:%d-%d:%d", startLine, startCol, endLine, endCol))
		}
		if cfg := strings.TrimSpace(req.Options.ConfigPath); cfg != "" {
			args = append(args, "--config", cfg)
		}
		if req.Options.LineLength > 0 {
			args = append(args, "--line-length", strconv.Itoa(req.Options.LineLength))
		}
		args = append(args, "-")
	default:
		args = []string{"format", "--stdin-filename", filename}
		if cfg := strings.TrimSpace(req.Options.ConfigPath); cfg != "" {
			args = append(args, "--config", cfg)
		}
		if req.Options.LineLength > 0 {
			args = append(args, "--line-length", strconv.Itoa(req.Options.LineLength))
		}
		args = append(args, "-")
	}
	out, err := runFormatProviderCommand(ctx, exePath, args, req.ProjectRoot, req.Text)
	if err != nil {
		return FormatResult{}, err
	}
	return FormatResult{
		Text:       out,
		Changed:    out != req.Text,
		ProviderID: FormatProviderRuff,
		Backend:    FormatBackendCLI,
		Reason:     "Ruff CLI",
	}, nil
}

// RunRuffFixOnlyCLI runs `ruff check --fix-only` over stdin/stdout on Python code,
// gated by Project Trust. Unlike `ruff check --fix`, `--fix-only` applies safe fixes
// and exits 0 without failing on unfixable lint diagnostics.
func RunRuffFixOnlyCLI(ctx context.Context, exePath string, req FormatRequest) (FormatResult, error) {
	if !req.Trusted {
		return FormatResult{}, ErrRestricted
	}
	if strings.TrimSpace(exePath) == "" {
		return FormatResult{}, errors.New("ruff executable path is empty")
	}
	if strings.ContainsRune(req.FilePath, 0) || strings.ContainsRune(req.Options.ConfigPath, 0) {
		return FormatResult{}, fs.ErrInvalid
	}
	filename := req.FilePath
	if filename == "" {
		filename = "stdin.py"
	}
	args := []string{"check", "--fix-only", "--exit-zero", "--stdin-filename=" + filename}
	if cfg := strings.TrimSpace(req.Options.ConfigPath); cfg != "" {
		args = append(args, "--config="+cfg)
	}
	args = append(args, "-")
	out, err := runFormatProviderCommand(ctx, exePath, args, req.ProjectRoot, req.Text)
	if err != nil {
		return FormatResult{}, err
	}
	return FormatResult{
		Text:       out,
		Changed:    out != req.Text,
		ProviderID: FormatProviderRuff,
		Backend:    FormatBackendCLI,
		Reason:     "Ruff CLI (fix-only)",
	}, nil
}

// RunBlackCLI invokes Black directly without a shell, strictly gated by Project Trust.
func RunBlackCLI(ctx context.Context, exePath string, req FormatRequest) (FormatResult, error) {
	if !req.Trusted {
		return FormatResult{}, ErrRestricted
	}
	if strings.TrimSpace(exePath) == "" {
		return FormatResult{}, errors.New("black executable path is empty")
	}
	if req.Action != "" && req.Action != FormatActionReformat && req.Action != FormatActionRangeReformat {
		return FormatResult{}, fmt.Errorf("black does not support action %q", req.Action)
	}
	filename := req.FilePath
	if filename == "" {
		filename = "stdin.py"
	}
	args := []string{"--quiet", "--stdin-filename", filename}
	if req.Options.LineLength > 0 {
		args = append(args, "--line-length", strconv.Itoa(req.Options.LineLength))
	}
	if req.Action == FormatActionRangeReformat && req.Range != nil {
		startLine := max(1, req.Range.StartLine+1)
		endLine := max(startLine, req.Range.EndLine+1)
		args = append(args, "--line-ranges", fmt.Sprintf("%d-%d", startLine, endLine))
	}
	for _, extra := range req.Options.ExtraArgs {
		extra = strings.TrimSpace(extra)
		if extra == "" || strings.ContainsRune(extra, 0) {
			continue
		}
		args = append(args, extra)
	}
	args = append(args, "-")
	out, err := runFormatProviderCommand(ctx, exePath, args, req.ProjectRoot, req.Text)
	if err != nil {
		return FormatResult{}, err
	}
	return FormatResult{
		Text:       out,
		Changed:    out != req.Text,
		ProviderID: FormatProviderBlack,
		Backend:    FormatBackendCLI,
		Reason:     "Black CLI",
	}, nil
}

func runFormatProviderCommand(ctx context.Context, exePath string, args []string, dir, input string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultFormatCLITimeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, exePath, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return "", fmt.Errorf("%s failed: %s: %w", filepath.Base(exePath), msg, err)
		}
		return "", fmt.Errorf("%s failed: %w", filepath.Base(exePath), err)
	}
	return stdout.String(), nil
}
