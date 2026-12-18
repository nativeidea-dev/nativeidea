package toolchain

import (
	"strings"
	"testing"
)

func TestBuiltinSpecsIntegrity(t *testing.T) {
	specs := BuiltinSpecs()
	if len(specs) < 60 {
		t.Fatalf("BuiltinSpecs has %d specs, want >= 60", len(specs))
	}
	seen := make(map[string]bool, len(specs))
	for _, spec := range specs {
		if strings.TrimSpace(spec.ID) == "" {
			t.Errorf("ToolSpec has empty ID: %+v", spec)
		}
		if seen[spec.ID] {
			t.Errorf("duplicate ToolSpec ID %q", spec.ID)
		}
		seen[spec.ID] = true
		if strings.TrimSpace(spec.Name) == "" {
			t.Errorf("ToolSpec %q has empty Name", spec.ID)
		}
		if strings.TrimSpace(spec.BinaryName) == "" {
			t.Errorf("ToolSpec %q has empty BinaryName", spec.ID)
		}
		if found, ok := LookupSpec(spec.ID); !ok || found.ID != spec.ID {
			t.Errorf("LookupSpec(%q) failed", spec.ID)
		}
	}

	// Verify key formatters and language servers are present.
	required := []string{
		"basedpyright", "pyright", "pylsp", "ruff", "black",
		"vtsls", "typescript-language-server", "deno", "biome", "eslint", "tailwindcss-language-server",
		"prettier", "oxfmt", "gopls", "java-analyzer", "jdtls", "google-java-format",
		"kotlin-language-server", "ktfmt", "ktlint",
		"rust-analyzer", "rustfmt", "clangd", "clang-format",
		"zls", "zig", "roslyn", "omnisharp", "fsautocomplete", "dotnet",
		"intelephense", "phpactor", "php-cs-fixer", "pint",
		"ruby-lsp", "solargraph", "rubocop",
		"dart-language-server", "sourcekit-lsp", "swift-format",
		"bash-language-server", "yaml-language-server", "taplo", "sqls",
		"docker-langserver", "terraform-ls", "buf", "protols", "lua-language-server",
		"neocmakelsp", "marksman", "tinymist", "lemminx", "devcontainer",
		"dlv", "debugpy", "js-debug", "codelldb", "lldb-dap", "java-debug",
		"netcoredbg", "php-debug", "rdbg", "dart-debug", "flutter-debug",
	}
	for _, id := range required {
		if !seen[id] {
			t.Errorf("missing required ToolSpec %q", id)
		}
	}
}
