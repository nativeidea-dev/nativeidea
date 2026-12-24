package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeFakeFormatterScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub scripts require a Unix-like host")
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatalf("write stub %s: %v", name, err)
	}
	return p
}

func TestDetectJSProjectFormatterPriority(t *testing.T) {
	root := t.TempDir()
	// 1. Prettier only -> prettier
	if err := os.WriteFile(filepath.Join(root, ".prettierrc"), []byte(`{"semi":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if id, _ := DetectJSProjectFormatter(root, ""); id != FormatProviderPrettier {
		t.Fatalf("Prettier only = %q, want %q", id, FormatProviderPrettier)
	}
	// 2. Add .oxfmtrc.json -> oxfmt beats prettier
	if err := os.WriteFile(filepath.Join(root, ".oxfmtrc.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if id, _ := DetectJSProjectFormatter(root, ""); id != FormatProviderOxfmt {
		t.Fatalf("oxfmt + prettier = %q, want %q", id, FormatProviderOxfmt)
	}
	// 3. Add biome.json -> biome beats oxfmt & prettier
	if err := os.WriteFile(filepath.Join(root, "biome.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if id, _ := DetectJSProjectFormatter(root, ""); id != FormatProviderBiome {
		t.Fatalf("biome + oxfmt + prettier = %q, want %q", id, FormatProviderBiome)
	}
}

func TestResolveLanguageFormatPlanAcrossAllEcosystems(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "biome.json"), []byte(`{}`), 0o600)
	_ = os.WriteFile(filepath.Join(root, ".prettierrc"), []byte(`{}`), 0o600)

	// 1. JS/TS with Biome + Prettier automatic -> Biome wins via biome.json, Prettier is fallback, vtsls LSP is fallback.
	jsSettings := DefaultJSFormattersSettings()
	jsSettings.Biome.Mode = JSFormatterAutomatic
	jsSettings.Prettier.Mode = JSFormatterAutomatic
	jsPlan := ResolveLanguageFormatPlan(LanguageFormatResolutionInput{
		LanguageID:       "typescript",
		ProjectRoot:      root,
		FilePath:         "src/app.ts",
		Action:           FormatActionReformat,
		Trusted:          true,
		JSFormatters:     jsSettings,
		ActiveLSPServers: []string{"biome", "vtsls"},
	})
	if jsPlan.Primary.ProviderID != FormatProviderBiome || jsPlan.Primary.Backend != FormatBackendLSP {
		t.Fatalf("JS primary = %+v, want biome LSP", jsPlan.Primary)
	}
	steps := jsPlan.Steps()
	if len(steps) < 3 {
		t.Fatalf("expected Biome LSP -> Biome CLI -> Prettier CLI -> vtsls LSP fallbacks, got %+v", steps)
	}

	// 2. Java google-java-format mode -> google-java-format CLI -> jdtls LSP -> java-builtin.
	javaOpts := DefaultJavaFormatOptions()
	javaOpts.FormatterMode = "google-java-format"
	javaPlan := ResolveLanguageFormatPlan(LanguageFormatResolutionInput{
		LanguageID:       "java",
		FilePath:         "Main.java",
		Action:           FormatActionReformat,
		Trusted:          true,
		JavaOptions:      javaOpts,
		GoogleJavaPath:   "/usr/bin/google-java-format",
		ActiveLSPServers: []string{"jdtls"},
	})
	if javaPlan.Primary.ProviderID != FormatProviderGoogleJavaFormat {
		t.Fatalf("Java primary = %+v, want google-java-format", javaPlan.Primary)
	}
	if len(javaPlan.Fallbacks) != 2 || javaPlan.Fallbacks[0].ProviderID != "jdtls" || javaPlan.Fallbacks[1].ProviderID != FormatProviderJavaBuiltin {
		t.Fatalf("Java fallbacks = %+v", javaPlan.Fallbacks)
	}

	// 3. Rust -> rustfmt CLI -> rust-analyzer LSP.
	rustPlan := ResolveLanguageFormatPlan(LanguageFormatResolutionInput{
		LanguageID:       "rust",
		FilePath:         "src/main.rs",
		Action:           FormatActionReformat,
		Trusted:          true,
		RustfmtPath:      "/usr/bin/rustfmt",
		ActiveLSPServers: []string{"rust-analyzer"},
	})
	if rustPlan.Primary.ProviderID != FormatProviderRustfmt || len(rustPlan.Fallbacks) != 1 || rustPlan.Fallbacks[0].ProviderID != "rust-analyzer" {
		t.Fatalf("Rust plan = %+v", rustPlan)
	}

	// 4. Zig -> zig fmt CLI -> zls LSP.
	zigPlan := ResolveLanguageFormatPlan(LanguageFormatResolutionInput{
		LanguageID:       "zig",
		FilePath:         "src/main.zig",
		Action:           FormatActionReformat,
		Trusted:          true,
		ZigPath:          "/usr/bin/zig",
		ActiveLSPServers: []string{"zls"},
	})
	if zigPlan.Primary.ProviderID != FormatProviderZigFmt || len(zigPlan.Fallbacks) != 1 || zigPlan.Fallbacks[0].ProviderID != "zls" {
		t.Fatalf("Zig plan = %+v", zigPlan)
	}

	// 5. C++ -> clang-format CLI -> clangd LSP.
	cppPlan := ResolveLanguageFormatPlan(LanguageFormatResolutionInput{
		LanguageID:       "cpp",
		FilePath:         "main.cpp",
		Action:           FormatActionReformat,
		Trusted:          true,
		ClangFormatPath:  "/usr/bin/clang-format",
		ActiveLSPServers: []string{"clangd"},
	})
	if cppPlan.Primary.ProviderID != FormatProviderClangFormat || len(cppPlan.Fallbacks) != 1 || cppPlan.Fallbacks[0].ProviderID != "clangd" {
		t.Fatalf("C++ plan = %+v", cppPlan)
	}

	// 6. Kotlin ktfmt -> ktfmt CLI -> kotlin-language-server LSP; LSP mode skips CLI.
	ktPlan := ResolveLanguageFormatPlan(LanguageFormatResolutionInput{
		LanguageID:       "kotlin",
		FilePath:         "Main.kt",
		Action:           FormatActionReformat,
		Trusted:          true,
		KotlinSettings:   DefaultKotlinSettings(),
		KotlinFmtKind:    FormatProviderKtfmt,
		KotlinFmtPath:    "/usr/bin/ktfmt",
		ActiveLSPServers: []string{"kotlin-language-server"},
	})
	if ktPlan.Primary.ProviderID != FormatProviderKtfmt {
		t.Fatalf("Kotlin plan = %+v", ktPlan)
	}
	ktLSPSettings := DefaultKotlinSettings()
	ktLSPSettings.FormatterEngine = "lsp"
	ktLSPPlan := ResolveLanguageFormatPlan(LanguageFormatResolutionInput{
		LanguageID:       "kotlin",
		FilePath:         "Main.kt",
		Action:           FormatActionReformat,
		Trusted:          true,
		KotlinSettings:   ktLSPSettings,
		KotlinFmtKind:    FormatProviderKtfmt,
		KotlinFmtPath:    "/usr/bin/ktfmt",
		ActiveLSPServers: []string{"kotlin-language-server"},
	})
	if ktLSPPlan.Primary.ProviderID != "kotlin-language-server" || ktLSPPlan.Primary.Backend != FormatBackendLSP {
		t.Fatalf("Kotlin LSP-only plan = %+v", ktLSPPlan)
	}

	// 7. Generic LSP fallback for declarative catalog languages (e.g. toml, lua, sql).
	for _, lang := range []string{"toml", "lua", "sql", "nix", "elixir"} {
		plan := ResolveLanguageFormatPlan(LanguageFormatResolutionInput{
			LanguageID:       lang,
			Action:           FormatActionReformat,
			Trusted:          true,
			ActiveLSPServers: []string{lang + "-ls"},
		})
		if plan.Primary.Backend != FormatBackendLSP || plan.Primary.LSPServer != lang+"-ls" {
			t.Fatalf("generic LSP plan for %s = %+v", lang, plan)
		}
	}
}

func TestFormatJavaBuiltinIndentationAndImportOrganization(t *testing.T) {
	raw := "package demo;\n\nimport java.util.List;\nimport com.acme.Alpha;\nimport static java.util.Collections.emptyList;\n\npublic class App {\nvoid run() {\nSystem.out.println(\"hi\");\n}\n}"
	opts := DefaultJavaFormatOptions()
	formatted := FormatJavaBuiltin(raw, FormatActionReformat, opts)
	if !strings.Contains(formatted, "    void run() {\n        System.out.println(\"hi\");\n    }\n}") {
		t.Fatalf("unexpected Java indentation:\n%s", formatted)
	}
	// IntelliJ layout puts third-party before java.* before static.
	idxAcme := strings.Index(formatted, "import com.acme.Alpha;")
	idxJava := strings.Index(formatted, "import java.util.List;")
	idxStatic := strings.Index(formatted, "import static java.util.Collections.emptyList;")
	if idxAcme < 0 || idxJava < 0 || idxStatic < 0 || !(idxAcme < idxJava && idxJava < idxStatic) {
		t.Fatalf("unexpected IntelliJ Java import ordering:\n%s", formatted)
	}
}

func TestCLIFormatProvidersTrustGateAndExecution(t *testing.T) {
	dir := t.TempDir()
	stdinStub := writeFakeFormatterScript(t, dir, "fmt-stdin", `printf "FORMATTED:%s\n" "$1"; cat`)
	fileStub := writeFakeFormatterScript(t, dir, "fmt-file", `for last; do :; done; printf "FILE_FORMATTED\n" > "$last"`)
	rubocopStub := writeFakeFormatterScript(t, dir, "rubocop", `printf "Inspecting 1 file\n====================\n"; printf "# rubocop\n"; cat`)

	reqUntrusted := FormatRequest{ProjectRoot: dir, FilePath: "test.src", Text: "raw\n", Action: FormatActionReformat, Trusted: false}
	reqTrusted := FormatRequest{ProjectRoot: dir, FilePath: "test.src", Text: "raw\n", Action: FormatActionReformat, Trusted: true}

	// Verify Restricted Mode blocks every external CLI formatter.
	untrustedChecks := []struct {
		name string
		fn   func() (FormatResult, error)
	}{
		{"rustfmt", func() (FormatResult, error) { return RunRustfmtCLI(context.Background(), stdinStub, reqUntrusted) }},
		{"zig-fmt", func() (FormatResult, error) { return RunZigFmtCLI(context.Background(), stdinStub, reqUntrusted) }},
		{"dart-format", func() (FormatResult, error) { return RunDartFormatCLI(context.Background(), stdinStub, reqUntrusted) }},
		{"clang-format", func() (FormatResult, error) {
			return RunClangFormatCLI(context.Background(), stdinStub, "LLVM", reqUntrusted)
		}},
		{"swift-format", func() (FormatResult, error) { return RunSwiftFormatCLI(context.Background(), stdinStub, reqUntrusted) }},
		{"ktfmt", func() (FormatResult, error) {
			return RunKtfmtCLI(context.Background(), stdinStub, "google", reqUntrusted)
		}},
		{"ktlint", func() (FormatResult, error) { return RunKtlintCLI(context.Background(), stdinStub, reqUntrusted) }},
		{"dotnet-format", func() (FormatResult, error) { return RunDotnetFormatCLI(context.Background(), stdinStub, reqUntrusted) }},
		{"php-cs-fixer", func() (FormatResult, error) { return RunPHPCSFixerCLI(context.Background(), fileStub, reqUntrusted) }},
		{"pint", func() (FormatResult, error) { return RunPintCLI(context.Background(), fileStub, reqUntrusted) }},
		{"rubocop", func() (FormatResult, error) { return RunRuboCopCLI(context.Background(), rubocopStub, reqUntrusted) }},
	}
	for _, tc := range untrustedChecks {
		if _, err := tc.fn(); !errors.Is(err, ErrRestricted) {
			t.Errorf("%s in untrusted project = %v, want ErrRestricted", tc.name, err)
		}
	}

	// Verify trusted execution for each CLI formatter.
	if res, err := RunRustfmtCLI(context.Background(), stdinStub, reqTrusted); err != nil || !res.Changed || !strings.Contains(res.Text, "FORMATTED:--emit") {
		t.Fatalf("RunRustfmtCLI = %+v, err=%v", res, err)
	}
	if res, err := RunZigFmtCLI(context.Background(), stdinStub, reqTrusted); err != nil || !res.Changed || !strings.Contains(res.Text, "FORMATTED:fmt") {
		t.Fatalf("RunZigFmtCLI = %+v, err=%v", res, err)
	}
	if res, err := RunDartFormatCLI(context.Background(), stdinStub, reqTrusted); err != nil || !res.Changed || !strings.Contains(res.Text, "FORMATTED:format") {
		t.Fatalf("RunDartFormatCLI = %+v, err=%v", res, err)
	}
	if res, err := RunClangFormatCLI(context.Background(), stdinStub, "LLVM", reqTrusted); err != nil || !res.Changed || !strings.Contains(res.Text, "--assume-filename=test.src") {
		t.Fatalf("RunClangFormatCLI = %+v, err=%v", res, err)
	}
	if res, err := RunSwiftFormatCLI(context.Background(), stdinStub, reqTrusted); err != nil || !res.Changed || !strings.Contains(res.Text, "FORMATTED:format") {
		t.Fatalf("RunSwiftFormatCLI = %+v, err=%v", res, err)
	}
	if res, err := RunKtfmtCLI(context.Background(), stdinStub, "google", reqTrusted); err != nil || !res.Changed || !strings.Contains(res.Text, "FORMATTED:--google-style") {
		t.Fatalf("RunKtfmtCLI = %+v, err=%v", res, err)
	}
	if res, err := RunKtlintCLI(context.Background(), stdinStub, reqTrusted); err != nil || !res.Changed || !strings.Contains(res.Text, "FORMATTED:--format") {
		t.Fatalf("RunKtlintCLI = %+v, err=%v", res, err)
	}
	if res, err := RunDotnetFormatCLI(context.Background(), stdinStub, reqTrusted); err != nil || !res.Changed || !strings.Contains(res.Text, "FORMATTED:format") {
		t.Fatalf("RunDotnetFormatCLI = %+v, err=%v", res, err)
	}
	if res, err := RunPHPCSFixerCLI(context.Background(), fileStub, reqTrusted); err != nil || !res.Changed || res.Text != "FILE_FORMATTED\n" {
		t.Fatalf("RunPHPCSFixerCLI = %+v, err=%v", res, err)
	}
	if res, err := RunPintCLI(context.Background(), fileStub, reqTrusted); err != nil || !res.Changed || res.Text != "FILE_FORMATTED\n" {
		t.Fatalf("RunPintCLI = %+v, err=%v", res, err)
	}
	if res, err := RunRuboCopCLI(context.Background(), rubocopStub, reqTrusted); err != nil || !res.Changed || res.Text != "# rubocop\nraw\n" {
		t.Fatalf("RunRuboCopCLI = %+v, err=%v", res, err)
	}
}

func TestNativeLangToolchainDetectionAndTrustGate(t *testing.T) {
	root := t.TempDir()
	binDir := t.TempDir()
	clangd := writeFakeFormatterScript(t, binDir, "clangd", `echo "clangd version 19.1.0"`)
	clangFmt := writeFakeFormatterScript(t, binDir, "clang-format", `echo "clang-format version 19.1.0"`)
	kotlinc := writeFakeFormatterScript(t, binDir, "kotlinc", `echo "info: kotlinc-jvm 2.1.0"`)
	ktLSP := writeFakeFormatterScript(t, binDir, "kotlin-language-server", `echo "kotlin-language-server 1.3.13"`)
	ktfmt := writeFakeFormatterScript(t, binDir, "ktfmt", `echo "ktfmt 0.54"`)
	swift := writeFakeFormatterScript(t, binDir, "swift", `echo "Swift version 6.0.3"`)
	sourcekit := writeFakeFormatterScript(t, binDir, "sourcekit-lsp", `echo "sourcekit-lsp 6.0.3"`)
	swiftFmt := writeFakeFormatterScript(t, binDir, "swift-format", `echo "swift-format 6.0.3"`)

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	// Restricted Mode rejects toolchain detection.
	folder.SetRestricted(true)
	if _, err := folder.DetectCppToolchain(context.Background(), CppSettings{ClangdPath: clangd}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("untrusted DetectCppToolchain = %v, want ErrRestricted", err)
	}
	if _, err := folder.DetectKotlinToolchain(context.Background(), KotlinSettings{ToolchainPath: kotlinc}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("untrusted DetectKotlinToolchain = %v, want ErrRestricted", err)
	}
	if _, err := folder.DetectSwiftToolchain(context.Background(), SwiftSettings{ToolchainPath: swift}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("untrusted DetectSwiftToolchain = %v, want ErrRestricted", err)
	}

	// Trusted mode detects all three toolchains.
	folder.SetRestricted(false)
	cppInfo, err := folder.DetectCppToolchain(context.Background(), CppSettings{ClangdPath: clangd, ClangFormatPath: clangFmt})
	if err != nil || !strings.Contains(cppInfo.ClangdVersion, "19.1.0") || !strings.Contains(cppInfo.ClangFormatVersion, "19.1.0") {
		t.Fatalf("DetectCppToolchain = %+v, err=%v", cppInfo, err)
	}
	ktInfo, err := folder.DetectKotlinToolchain(context.Background(), KotlinSettings{ToolchainPath: kotlinc, LanguageServerPath: ktLSP, FormatterPath: ktfmt})
	if err != nil || !strings.Contains(ktInfo.KotlincVersion, "2.1.0") || !strings.Contains(ktInfo.ServerVersion, "1.3.13") || !strings.Contains(ktInfo.FormatterVersion, "0.54") {
		t.Fatalf("DetectKotlinToolchain = %+v, err=%v", ktInfo, err)
	}
	swInfo, err := folder.DetectSwiftToolchain(context.Background(), SwiftSettings{ToolchainPath: swift, SourceKitLSPPath: sourcekit, SwiftFormatPath: swiftFmt})
	if err != nil || !strings.Contains(swInfo.SwiftVersion, "6.0.3") || !strings.Contains(swInfo.SourceKitVersion, "6.0.3") || !strings.Contains(swInfo.SwiftFormatVersion, "6.0.3") {
		t.Fatalf("DetectSwiftToolchain = %+v, err=%v", swInfo, err)
	}
}
