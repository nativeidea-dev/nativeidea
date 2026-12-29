package workspace

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
	"github.com/nativeidea-dev/nativeidea/internal/toolpath"
)

// --- C / C++ Settings & Toolchain Discovery ---

var (
	CppClangFormatStyles = []string{"file", "LLVM", "Google", "Chromium", "Mozilla", "WebKit", "Microsoft", "GNU"}
	CppDebuggerBackends  = []string{"auto", "lldb-dap", "codelldb", "gdb"}
)

// CppSettings configures clangd, clang-format, debuggers (GDB / lldb-dap), and compile_commands.json behavior.
type CppSettings struct {
	ClangdPath         string `json:"clangdPath"`
	ClangdArgs         string `json:"clangdArgs"`
	ClangFormatPath    string `json:"clangFormatPath"`
	ClangFormatStyle   string `json:"clangFormatStyle"`
	CompileCommandsDir string `json:"compileCommandsDir"`
	FallbackFlags      string `json:"fallbackFlags"`
	GDBPath            string `json:"gdbPath"`
	LLDBDAPPath        string `json:"lldbDapPath"`
	PreferredDebugger  string `json:"preferredDebugger"`
	InlayHints         bool   `json:"inlayHints"`
}

func DefaultCppSettings() CppSettings {
	return CppSettings{
		ClangFormatStyle:  "file",
		PreferredDebugger: "auto",
		InlayHints:        true,
	}
}

func NormalizeCppSettings(s CppSettings) CppSettings {
	s.ClangdPath = strings.TrimSpace(s.ClangdPath)
	s.ClangdArgs = strings.TrimSpace(s.ClangdArgs)
	s.ClangFormatPath = strings.TrimSpace(s.ClangFormatPath)
	s.CompileCommandsDir = strings.TrimSpace(s.CompileCommandsDir)
	s.FallbackFlags = strings.TrimSpace(s.FallbackFlags)
	s.GDBPath = strings.TrimSpace(s.GDBPath)
	s.LLDBDAPPath = strings.TrimSpace(s.LLDBDAPPath)
	style := strings.TrimSpace(s.ClangFormatStyle)
	matched := false
	for _, valid := range CppClangFormatStyles {
		if strings.EqualFold(style, valid) {
			s.ClangFormatStyle = valid
			matched = true
			break
		}
	}
	if !matched {
		s.ClangFormatStyle = "file"
	}
	s.PreferredDebugger = strings.ToLower(strings.TrimSpace(s.PreferredDebugger))
	if !slices.Contains(CppDebuggerBackends, s.PreferredDebugger) {
		s.PreferredDebugger = "auto"
	}
	return s
}

// CppToolchainInfo reports detected clangd, clang-format, GDB, and lldb-dap versions.
type CppToolchainInfo struct {
	ClangdPath         string
	ClangdVersion      string
	ClangFormatPath    string
	ClangFormatVersion string
	GDBPath            string
	GDBVersion         string
	LLDBDAPPath        string
	LLDBDAPVersion     string
}

// ResolveGDBExecutable returns the configured or isolated PATH-discovered gdb executable.
func ResolveGDBExecutable(settings CppSettings) string {
	settings = NormalizeCppSettings(settings)
	if settings.GDBPath != "" {
		return resolveSingleExecutable(settings.GDBPath, "gdb")
	}
	if p, err := toolpath.LookPathIsolated("gdb", ""); err == nil {
		return p
	}
	return ""
}

// ResolveLLDBDAPExecutable returns the configured or isolated PATH-discovered lldb-dap executable.
func ResolveLLDBDAPExecutable(settings CppSettings) string {
	settings = NormalizeCppSettings(settings)
	if settings.LLDBDAPPath != "" {
		return resolveSingleExecutable(settings.LLDBDAPPath, "lldb-dap")
	}
	for _, name := range []string{"lldb-dap", "lldb-vscode"} {
		if p, err := toolpath.LookPathIsolated(name, ""); err == nil {
			return p
		}
	}
	return ""
}

// ResolveClangdExecutable returns the configured or isolated PATH-discovered clangd executable.
func ResolveClangdExecutable(settings CppSettings) string {
	settings = NormalizeCppSettings(settings)
	if settings.ClangdPath != "" {
		return resolveSingleExecutable(settings.ClangdPath, "clangd")
	}
	if p, err := toolpath.LookPathIsolated("clangd", ""); err == nil {
		return p
	}
	return ""
}

// ResolveClangFormatExecutable returns the configured or isolated PATH-discovered clang-format executable.
func ResolveClangFormatExecutable(settings CppSettings) string {
	settings = NormalizeCppSettings(settings)
	if settings.ClangFormatPath != "" {
		return resolveSingleExecutable(settings.ClangFormatPath, "clang-format")
	}
	if p, err := toolpath.LookPathIsolated("clang-format", ""); err == nil {
		return p
	}
	return ""
}

// DetectCppToolchain probes clangd and clang-format versions in a trusted folder.
func (f *Folder) DetectCppToolchain(ctx context.Context, settings CppSettings) (CppToolchainInfo, error) {
	if err := f.RequireTrust(); err != nil {
		return CppToolchainInfo{}, err
	}
	return DetectCppToolchainGlobal(ctx, f.Path, settings)
}

// DetectCppToolchainGlobal probes clangd and clang-format versions without a project folder.
func DetectCppToolchainGlobal(ctx context.Context, dir string, settings CppSettings) (CppToolchainInfo, error) {
	settings = NormalizeCppSettings(settings)
	var info CppToolchainInfo
	info.ClangdPath = ResolveClangdExecutable(settings)
	if info.ClangdPath != "" {
		if ver, err := probeFirstLine(ctx, dir, info.ClangdPath, "--version"); err == nil {
			info.ClangdVersion = ver
		}
	}
	info.ClangFormatPath = ResolveClangFormatExecutable(settings)
	if info.ClangFormatPath != "" {
		if ver, err := probeFirstLine(ctx, dir, info.ClangFormatPath, "--version"); err == nil {
			info.ClangFormatVersion = ver
		}
	}
	info.GDBPath = ResolveGDBExecutable(settings)
	if info.GDBPath != "" {
		if ver, err := probeFirstLine(ctx, dir, info.GDBPath, "--version"); err == nil {
			info.GDBVersion = ver
		}
	}
	info.LLDBDAPPath = ResolveLLDBDAPExecutable(settings)
	if info.LLDBDAPPath != "" {
		if ver, err := probeFirstLine(ctx, dir, info.LLDBDAPPath, "--version"); err == nil {
			info.LLDBDAPVersion = ver
		}
	}
	if info.ClangdPath == "" && info.ClangFormatPath == "" && info.GDBPath == "" && info.LLDBDAPPath == "" {
		return info, fmt.Errorf("clangd, clang-format, gdb, and lldb-dap not found")
	}
	return info, nil
}

// --- Kotlin Settings & Toolchain Discovery ---

var (
	KotlinFormatterEngines = []string{"auto", "ktfmt", "ktlint", "lsp"}
	KotlinKtfmtStyles      = []string{"kotlinlang", "google", "dropbox"}
	KotlinJVMTargets       = []string{"", "11", "17", "21"}
)

// KotlinSettings configures the Kotlin toolchain, kotlin-language-server, and formatter.
type KotlinSettings struct {
	ToolchainPath      string `json:"toolchainPath"`
	LanguageServerPath string `json:"languageServerPath"`
	FormatterEngine    string `json:"formatterEngine"`
	FormatterPath      string `json:"formatterPath"`
	KtfmtStyle         string `json:"ktfmtStyle"`
	JVMTarget          string `json:"jvmTarget"`
	InlayHints         bool   `json:"inlayHints"`
}

func DefaultKotlinSettings() KotlinSettings {
	return KotlinSettings{
		FormatterEngine: "auto",
		KtfmtStyle:      "kotlinlang",
		InlayHints:      true,
	}
}

func NormalizeKotlinSettings(s KotlinSettings) KotlinSettings {
	s.ToolchainPath = strings.TrimSpace(s.ToolchainPath)
	s.LanguageServerPath = strings.TrimSpace(s.LanguageServerPath)
	s.FormatterPath = strings.TrimSpace(s.FormatterPath)
	s.FormatterEngine = strings.ToLower(strings.TrimSpace(s.FormatterEngine))
	if !slices.Contains(KotlinFormatterEngines, s.FormatterEngine) {
		s.FormatterEngine = "auto"
	}
	s.KtfmtStyle = strings.ToLower(strings.TrimSpace(s.KtfmtStyle))
	if !slices.Contains(KotlinKtfmtStyles, s.KtfmtStyle) {
		s.KtfmtStyle = "kotlinlang"
	}
	s.JVMTarget = strings.TrimSpace(s.JVMTarget)
	if !slices.Contains(KotlinJVMTargets, s.JVMTarget) {
		s.JVMTarget = ""
	}
	return s
}

// KotlinToolchainInfo reports detected kotlinc, kotlin-language-server, and formatter metadata.
type KotlinToolchainInfo struct {
	KotlincPath      string
	KotlincVersion   string
	ServerPath       string
	ServerVersion    string
	FormatterKind    string
	FormatterPath    string
	FormatterVersion string
}

// ResolveKotlinLSPExecutable returns the configured or isolated PATH-discovered kotlin-language-server.
func ResolveKotlinLSPExecutable(settings KotlinSettings) string {
	settings = NormalizeKotlinSettings(settings)
	if settings.LanguageServerPath != "" {
		return resolveSingleExecutable(settings.LanguageServerPath, "kotlin-language-server")
	}
	if p, err := toolpath.LookPathIsolated("kotlin-language-server", ""); err == nil {
		return p
	}
	return ""
}

// ResolveKotlinFormatterExecutable resolves the active Kotlin CLI formatter (ktfmt or ktlint).
func ResolveKotlinFormatterExecutable(settings KotlinSettings) (kind, path string) {
	settings = NormalizeKotlinSettings(settings)
	if settings.FormatterEngine == "lsp" {
		return "", ""
	}
	if settings.FormatterPath != "" {
		base := strings.ToLower(filepath.Base(settings.FormatterPath))
		if settings.FormatterEngine == "ktlint" || strings.Contains(base, "ktlint") {
			if p := resolveSingleExecutable(settings.FormatterPath, "ktlint"); p != "" {
				return "ktlint", p
			}
		}
		if p := resolveSingleExecutable(settings.FormatterPath, "ktfmt"); p != "" {
			if settings.FormatterEngine == "ktlint" {
				return "ktlint", p
			}
			return "ktfmt", p
		}
	}
	order := []string{"ktfmt", "ktlint"}
	if settings.FormatterEngine == "ktlint" {
		order = []string{"ktlint"}
	} else if settings.FormatterEngine == "ktfmt" {
		order = []string{"ktfmt"}
	}
	for _, candidate := range order {
		if p, err := exec.LookPath(candidate); err == nil {
			return candidate, p
		}
	}
	return "", ""
}

// DetectKotlinToolchain probes kotlinc, kotlin-language-server, and formatter in a trusted folder.
func (f *Folder) DetectKotlinToolchain(ctx context.Context, settings KotlinSettings) (KotlinToolchainInfo, error) {
	if err := f.RequireTrust(); err != nil {
		return KotlinToolchainInfo{}, err
	}
	return DetectKotlinToolchainGlobal(ctx, f.Path, settings)
}

// DetectKotlinToolchainGlobal probes Kotlin tools without requiring a project folder.
func DetectKotlinToolchainGlobal(ctx context.Context, dir string, settings KotlinSettings) (KotlinToolchainInfo, error) {
	settings = NormalizeKotlinSettings(settings)
	var info KotlinToolchainInfo
	if settings.ToolchainPath != "" {
		info.KotlincPath = resolveSingleExecutable(settings.ToolchainPath, "kotlinc")
	} else if p, err := exec.LookPath("kotlinc"); err == nil {
		info.KotlincPath = p
	}
	if info.KotlincPath != "" {
		if ver, err := probeFirstLine(ctx, dir, info.KotlincPath, "-version"); err == nil {
			info.KotlincVersion = ver
		}
	}
	info.ServerPath = ResolveKotlinLSPExecutable(settings)
	if info.ServerPath != "" {
		if ver, err := probeFirstLine(ctx, dir, info.ServerPath, "--version"); err == nil {
			info.ServerVersion = ver
		}
	}
	info.FormatterKind, info.FormatterPath = ResolveKotlinFormatterExecutable(settings)
	if info.FormatterPath != "" {
		if ver, err := probeFirstLine(ctx, dir, info.FormatterPath, "--version"); err == nil {
			info.FormatterVersion = ver
		}
	}
	if info.KotlincPath == "" && info.ServerPath == "" && info.FormatterPath == "" {
		return info, fmt.Errorf("kotlinc and kotlin-language-server not found")
	}
	return info, nil
}

// --- Swift Settings & Toolchain Discovery ---

var SwiftBuildSystems = []string{"auto", "swiftpm", "compilation-database"}

// SwiftSettings configures the Swift toolchain, sourcekit-lsp, swift-format, and Xcode options.
type SwiftSettings struct {
	ToolchainPath    string `json:"toolchainPath"`
	SourceKitLSPPath string `json:"sourceKitLSPPath"`
	SwiftFormatPath  string `json:"swiftFormatPath"`
	BuildSystem      string `json:"buildSystem"`
	XcodeScheme      string `json:"xcodeScheme,omitempty"`
	XcodeDestination string `json:"xcodeDestination,omitempty"`
	InlayHints       bool   `json:"inlayHints"`
}

func DefaultSwiftSettings() SwiftSettings {
	return SwiftSettings{
		BuildSystem:      "auto",
		XcodeDestination: "platform=macOS",
		InlayHints:       true,
	}
}

func NormalizeSwiftSettings(s SwiftSettings) SwiftSettings {
	s.ToolchainPath = strings.TrimSpace(s.ToolchainPath)
	s.SourceKitLSPPath = strings.TrimSpace(s.SourceKitLSPPath)
	s.SwiftFormatPath = strings.TrimSpace(s.SwiftFormatPath)
	s.XcodeScheme = strings.TrimSpace(s.XcodeScheme)
	s.XcodeDestination = strings.TrimSpace(s.XcodeDestination)
	if s.XcodeDestination == "" {
		s.XcodeDestination = "platform=macOS"
	}
	s.BuildSystem = strings.ToLower(strings.TrimSpace(s.BuildSystem))
	if !slices.Contains(SwiftBuildSystems, s.BuildSystem) {
		s.BuildSystem = "auto"
	}
	return s
}

// SwiftToolchainInfo reports detected swift, sourcekit-lsp, and swift-format metadata.
type SwiftToolchainInfo struct {
	SwiftPath          string
	SwiftVersion       string
	SourceKitLSPPath   string
	SourceKitVersion   string
	SwiftFormatPath    string
	SwiftFormatVersion string
}

// ResolveSourceKitLSPExecutable returns the configured, toolchain-derived, or isolated PATH sourcekit-lsp binary.
func ResolveSourceKitLSPExecutable(settings SwiftSettings) string {
	settings = NormalizeSwiftSettings(settings)
	if settings.SourceKitLSPPath != "" {
		return resolveSingleExecutable(settings.SourceKitLSPPath, "sourcekit-lsp")
	}
	if settings.ToolchainPath != "" {
		if p := resolveSingleExecutable(settings.ToolchainPath, "sourcekit-lsp"); p != "" {
			return p
		}
	}
	if p, err := toolpath.LookPathIsolated("sourcekit-lsp", ""); err == nil {
		return p
	}
	return ""
}

// ResolveSwiftFormatExecutable returns the configured, toolchain-derived, or PATH swift-format binary.
func ResolveSwiftFormatExecutable(settings SwiftSettings) string {
	settings = NormalizeSwiftSettings(settings)
	if settings.SwiftFormatPath != "" {
		return resolveSingleExecutable(settings.SwiftFormatPath, "swift-format")
	}
	if settings.ToolchainPath != "" {
		if p := resolveSingleExecutable(settings.ToolchainPath, "swift-format"); p != "" {
			return p
		}
	}
	if p, err := toolpath.LookPathIsolated("swift-format", ""); err == nil {
		return p
	}
	return ""
}

// DetectSwiftToolchain probes swift, sourcekit-lsp, and swift-format in a trusted folder.
func (f *Folder) DetectSwiftToolchain(ctx context.Context, settings SwiftSettings) (SwiftToolchainInfo, error) {
	if err := f.RequireTrust(); err != nil {
		return SwiftToolchainInfo{}, err
	}
	return DetectSwiftToolchainGlobal(ctx, f.Path, settings)
}

// DetectSwiftToolchainGlobal probes Swift tools without requiring a project folder.
func DetectSwiftToolchainGlobal(ctx context.Context, dir string, settings SwiftSettings) (SwiftToolchainInfo, error) {
	settings = NormalizeSwiftSettings(settings)
	var info SwiftToolchainInfo
	if settings.ToolchainPath != "" {
		info.SwiftPath = resolveSingleExecutable(settings.ToolchainPath, "swift")
	} else if p, err := exec.LookPath("swift"); err == nil {
		info.SwiftPath = p
	}
	if info.SwiftPath != "" {
		if ver, err := probeFirstLine(ctx, dir, info.SwiftPath, "--version"); err == nil {
			info.SwiftVersion = ver
		}
	}
	info.SourceKitLSPPath = ResolveSourceKitLSPExecutable(settings)
	if info.SourceKitLSPPath != "" {
		if ver, err := probeFirstLine(ctx, dir, info.SourceKitLSPPath, "--version"); err == nil {
			info.SourceKitVersion = ver
		}
	}
	info.SwiftFormatPath = ResolveSwiftFormatExecutable(settings)
	if info.SwiftFormatPath != "" {
		if ver, err := probeFirstLine(ctx, dir, info.SwiftFormatPath, "--version"); err == nil {
			info.SwiftFormatVersion = ver
		}
	}
	if info.SwiftPath == "" && info.SourceKitLSPPath == "" && info.SwiftFormatPath == "" {
		return info, fmt.Errorf("swift and sourcekit-lsp not found")
	}
	return info, nil
}

// --- Shared helpers ---

func resolveSingleExecutable(configured, binaryName string) string {
	configured = strings.TrimSpace(configured)
	if configured == "" || strings.ContainsRune(configured, 0) {
		return ""
	}
	names := []string{binaryName}
	if runtime.GOOS == "windows" {
		names = []string{binaryName + ".exe", binaryName + ".bat", binaryName + ".cmd", binaryName}
	}
	if info, err := os.Stat(configured); err == nil {
		if !info.IsDir() {
			if isRegularExecutable(configured) && !toolpath.IsThirdPartyIDEToolPath(configured, "") {
				return configured
			}
			return ""
		}
		for _, sub := range []string{"", "bin", filepath.Join("usr", "bin")} {
			for _, name := range names {
				cand := filepath.Join(configured, sub, name)
				if isRegularExecutable(cand) && !toolpath.IsThirdPartyIDEToolPath(cand, "") {
					return cand
				}
			}
		}
		return ""
	}
	if !strings.ContainsAny(configured, `/\`) {
		if p, err := toolpath.LookPathIsolated(configured, ""); err == nil && isRegularExecutable(p) {
			return p
		}
	}
	return ""
}

func probeFirstLine(ctx context.Context, dir, exe string, args ...string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
	}
	cmd := procutil.CommandContext(ctx, exe, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return "", err
	}
	text := strings.TrimSpace(out.String())
	if text == "" {
		text = strings.TrimSpace(errBuf.String())
	}
	if idx := strings.IndexByte(text, '\n'); idx >= 0 {
		text = strings.TrimSpace(text[:idx])
	}
	return text, nil
}
