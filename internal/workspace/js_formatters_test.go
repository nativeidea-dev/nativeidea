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

func TestMatchJSFormatterGlob(t *testing.T) {
	cases := []struct {
		pattern string
		path    string
		want    bool
	}{
		{DefaultPrettierGlob, "index.ts", true},
		{DefaultPrettierGlob, "src/components/App.tsx", true},
		{DefaultPrettierGlob, "docs/README.md", true},
		{DefaultPrettierGlob, "main.go", false},
		{DefaultOxfmtGlob, "src/app.mjs", true},
		{DefaultOxfmtGlob, "config/settings.jsonc", true},
		{DefaultBiomeGlob, "src/schema.graphql", true},
		{DefaultBiomeGlob, "README.md", false},
		{"src/**/*.{js,ts}", "src/a/b/c.ts", true},
		{"src/**/*.{js,ts}", "test/a.ts", false},
		{"{unclosed", "a.js", false},
		{"*.js", "../escape.js", false},
	}
	for _, tc := range cases {
		if got := MatchJSFormatterGlob(tc.pattern, tc.path); got != tc.want {
			t.Errorf("MatchJSFormatterGlob(%q, %q) = %v, want %v", tc.pattern, tc.path, got, tc.want)
		}
	}
}

func TestDetectJSFormatterConfigs(t *testing.T) {
	dir := t.TempDir()
	if got := DetectPrettierConfig(dir); got != "" {
		t.Fatalf("empty dir prettier config = %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"prettier":{"semi":false}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := DetectPrettierConfig(dir); got != "package.json" {
		t.Fatalf("package.json prettier config = %q, want package.json", got)
	}
	if err := os.WriteFile(filepath.Join(dir, ".prettierrc.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := DetectPrettierConfig(dir); got != ".prettierrc.json" {
		t.Fatalf(".prettierrc.json config = %q", got)
	}

	if err := os.WriteFile(filepath.Join(dir, ".oxfmtrc.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := DetectOxfmtConfig(dir); got != ".oxfmtrc.json" {
		t.Fatalf("oxfmt config = %q", got)
	}

	if err := os.WriteFile(filepath.Join(dir, "biome.jsonc"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := DetectBiomeConfig(dir, ""); got != "biome.jsonc" {
		t.Fatalf("biome config = %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "custom-biome.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := DetectBiomeConfig(dir, "custom-biome.json"); got != "custom-biome.json" {
		t.Fatalf("configured biome config = %q", got)
	}
}

func TestJSFormattersRequireTrustAndExecuteStubs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub scripts")
	}
	dir := t.TempDir()
	// Create project-local node_modules/.bin stubs that record argv and transform stdin.
	prettierStub := filepath.Join(dir, "node_modules", ".bin", "prettier")
	oxfmtStub := filepath.Join(dir, "node_modules", ".bin", "oxfmt")
	biomeStub := filepath.Join(dir, "node_modules", ".bin", "biome")
	writeFakeExecutable(t, prettierStub, "#!/bin/sh\nprintf 'PRETTIER:%s\\n' \"$*\"\ncat\n")
	writeFakeExecutable(t, oxfmtStub, "#!/bin/sh\nprintf 'OXFMT:%s\\n' \"$*\"\ncat\n")
	writeFakeExecutable(t, biomeStub, "#!/bin/sh\nprintf 'BIOME:%s\\n' \"$*\"\ncat\n")
	if err := os.WriteFile(filepath.Join(dir, "biome.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}

	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}

	req := JSFormatRequest{RelativePath: "src/app.ts", Content: "const x=1;\n", Trigger: JSFormatTriggerReformat}

	// Untrusted project must reject every formatter with ErrRestricted.
	folder.SetRestricted(true)
	if _, err := folder.FormatWithPrettier(context.Background(), PrettierSettings{Mode: JSFormatterAutomatic, RunOnReformat: true}, req); !errors.Is(err, ErrRestricted) {
		t.Fatalf("untrusted Prettier = %v, want ErrRestricted", err)
	}
	if _, err := folder.FormatWithOxfmt(context.Background(), OxfmtSettings{Mode: JSFormatterAutomatic, RunOnReformat: true}, req); !errors.Is(err, ErrRestricted) {
		t.Fatalf("untrusted oxfmt = %v, want ErrRestricted", err)
	}
	if _, err := folder.FormatWithBiome(context.Background(), BiomeSettings{Mode: JSFormatterAutomatic, FormatOnAction: true, RunOnReformat: true}, req); !errors.Is(err, ErrRestricted) {
		t.Fatalf("untrusted Biome = %v, want ErrRestricted", err)
	}

	// Trusted execution runs local node_modules/.bin stubs with explicit argv.
	folder.SetRestricted(false)
	pRes, err := folder.FormatWithPrettier(context.Background(), PrettierSettings{Mode: JSFormatterAutomatic, RunOnReformat: true}, req)
	if err != nil {
		t.Fatalf("Prettier failed: %v", err)
	}
	if !pRes.Changed || !strings.Contains(pRes.Formatted, "PRETTIER:--stdin-filepath "+filepath.Join(dir, "src", "app.ts")) || !strings.Contains(pRes.Formatted, "const x=1;") {
		t.Fatalf("Prettier unexpected output: %+v", pRes)
	}

	oRes, err := folder.FormatWithOxfmt(context.Background(), OxfmtSettings{Mode: JSFormatterAutomatic, RunOnReformat: true}, req)
	if err != nil {
		t.Fatalf("oxfmt failed: %v", err)
	}
	if !oRes.Changed || !strings.Contains(oRes.Formatted, "OXFMT:--stdin-filepath "+filepath.Join(dir, "src", "app.ts")) {
		t.Fatalf("oxfmt unexpected output: %+v", oRes)
	}

	bRes, err := folder.FormatWithBiome(context.Background(), BiomeSettings{
		Mode:            JSFormatterManual,
		ExecutablePath:  biomeStub,
		ConfigPath:      "biome.json",
		FormatOnAction:  true,
		OrganizeImports: true,
		RunOnReformat:   true,
	}, req)
	if err != nil {
		t.Fatalf("Biome failed: %v", err)
	}
	for _, want := range []string{"BIOME:check --write --linter-enabled=false --formatter-enabled=true --organize-imports-enabled=true", "--config-path " + filepath.Join(dir, "biome.json"), "--stdin-file-path " + filepath.Join(dir, "src", "app.ts")} {
		if !strings.Contains(bRes.Formatted, want) {
			t.Fatalf("Biome output %q missing %q", bRes.Formatted, want)
		}
	}

	// Trigger check: RunOnSave=false skips save trigger cleanly.
	skipRes, err := folder.FormatWithPrettier(context.Background(), PrettierSettings{Mode: JSFormatterAutomatic, RunOnReformat: true, RunOnSave: false}, JSFormatRequest{
		RelativePath: "src/app.ts",
		Content:      "const x=1;\n",
		Trigger:      JSFormatTriggerSave,
	})
	if err != nil || !skipRes.Skipped {
		t.Fatalf("expected save-trigger skip, got %+v, err=%v", skipRes, err)
	}

	// Cancellation check.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := folder.FormatWithPrettier(cancelledCtx, PrettierSettings{Mode: JSFormatterAutomatic, RunOnReformat: true}, req); err == nil {
		t.Fatal("expected cancelled context error")
	}
}
