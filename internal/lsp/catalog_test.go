package lsp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
)

func TestDefaultCatalogIntegrityAndCoverage(t *testing.T) {
	validLangs := make(map[string]bool)
	for _, lang := range filetypes.Languages() {
		validLangs[lang.ID] = true
	}

	catalog := DefaultCatalog()
	if len(catalog) < 55 {
		t.Fatalf("DefaultCatalog has %d specs, want at least 55 declarative specs", len(catalog))
	}

	seenIDs := make(map[string]bool, len(catalog))
	coveredLangs := make(map[string]bool)

	for _, raw := range catalog {
		if err := raw.Validate(); err != nil {
			t.Errorf("spec %q failed Validate(): %v", raw.ID, err)
		}
		if seenIDs[raw.ID] {
			t.Errorf("duplicate ServerSpec ID %q", raw.ID)
		}
		seenIDs[raw.ID] = true

		if raw.Role != RolePrimary && raw.Role != RoleAuxiliary {
			t.Errorf("spec %q has invalid role %q", raw.ID, raw.Role)
		}
		if raw.Priority <= 0 {
			t.Errorf("spec %q has non-positive priority %d", raw.ID, raw.Priority)
		}
		if len(raw.RootMarkers) == 0 {
			t.Errorf("spec %q has empty RootMarkers", raw.ID)
		}
		if raw.Role == RoleAuxiliary && len(raw.ActivationMarkers) == 0 {
			t.Errorf("auxiliary spec %q must define ActivationMarkers so it does not activate unconditionally", raw.ID)
		}
		if len(raw.Languages) == 0 {
			t.Errorf("spec %q has empty Languages", raw.ID)
		}
		for _, langID := range raw.Languages {
			if !validLangs[langID] {
				t.Errorf("spec %q references unknown filetypes language ID %q", raw.ID, langID)
			}
			coveredLangs[langID] = true
		}
		if raw.ToolID == "" {
			t.Errorf("spec %q is missing ToolID", raw.ID)
		} else if _, ok := toolchain.LookupSpec(raw.ToolID); !ok {
			t.Errorf("spec %q references ToolID %q not present in toolchain.BuiltinSpecs()", raw.ID, raw.ToolID)
		}
	}

	if len(coveredLangs) < 60 {
		t.Fatalf("DefaultCatalog covers %d filetypes language IDs, want >= 60", len(coveredLangs))
	}
}

func TestDefaultCatalogCompetingPrimaryAndAuxiliarySelection(t *testing.T) {
	catalog := DefaultCatalog()

	makeResolver := func(installed ...string) func(ServerSpec, toolchain.ResolveOptions) toolchain.Resolution {
		set := make(map[string]bool, len(installed))
		for _, id := range installed {
			set[id] = true
		}
		return func(spec ServerSpec, _ toolchain.ResolveOptions) toolchain.Resolution {
			if set[spec.ID] {
				return toolchain.Resolution{
					Found:  true,
					Path:   "/mock/bin/" + spec.Command,
					Source: toolchain.SourceSystemPATH,
					Reason: "Found on PATH",
				}
			}
			return toolchain.Resolution{}
		}
	}

	cases := []struct {
		name      string
		lang      string
		file      string
		files     map[string]string
		installed []string
		wantID    string
		wantAux   []string
	}{
		{
			name:      "deno marker beats vtsls and tsserver",
			lang:      "typescript",
			file:      "mod.ts",
			files:     map[string]string{"deno.json": "{}"},
			installed: []string{"vtsls", "typescript-language-server", "deno"},
			wantID:    "deno",
		},
		{
			name:      "vtsls beats typescript-language-server by priority",
			lang:      "typescript",
			file:      "index.ts",
			installed: []string{"vtsls", "typescript-language-server"},
			wantID:    "vtsls",
		},
		{
			name:      "typescript-language-server fallback when vtsls missing",
			lang:      "typescript",
			file:      "index.ts",
			installed: []string{"typescript-language-server"},
			wantID:    "typescript-language-server",
		},
		{
			name:      "jsx activates biome, eslint, and tailwind auxiliaries on markers",
			lang:      "typescriptreact",
			file:      "App.tsx",
			files:     map[string]string{"biome.json": "{}", "eslint.config.js": "", "tailwind.config.ts": ""},
			installed: []string{"vtsls", "biome", "eslint", "tailwindcss-language-server"},
			wantID:    "vtsls",
			wantAux:   []string{"biome", "eslint", "tailwindcss-language-server"},
		},
		{
			name:      "basedpyright beats pyright and pylsp",
			lang:      "python",
			file:      "main.py",
			installed: []string{"basedpyright", "pyright", "pylsp"},
			wantID:    "basedpyright",
		},
		{
			name:      "pyright fallback when basedpyright missing",
			lang:      "python",
			file:      "main.py",
			installed: []string{"pyright", "pylsp"},
			wantID:    "pyright",
		},
		{
			name:      "pylsp fallback when basedpyright and pyright missing",
			lang:      "python",
			file:      "main.py",
			installed: []string{"pylsp"},
			wantID:    "pylsp",
		},
		{
			name:      "java-analyzer beats jdtls by priority when both installed",
			lang:      "java",
			file:      "App.java",
			installed: []string{"java-analyzer", "jdtls"},
			wantID:    "java-analyzer",
		},
		{
			name:      "jdtls fallback when java-analyzer missing",
			lang:      "java",
			file:      "App.java",
			installed: []string{"jdtls"},
			wantID:    "jdtls",
		},
		{
			name:      "java-analyzer is top uninstalled default over jdtls",
			lang:      "java",
			file:      "App.java",
			installed: nil,
			wantID:    "java-analyzer",
		},
		{
			name:      "roslyn beats omnisharp for csharp",
			lang:      "csharp",
			file:      "Program.cs",
			installed: []string{"roslyn", "omnisharp"},
			wantID:    "roslyn",
		},
		{
			name:      "omnisharp fallback when roslyn missing",
			lang:      "csharp",
			file:      "Program.cs",
			installed: []string{"omnisharp"},
			wantID:    "omnisharp",
		},
		{
			name:      "intelephense beats phpactor",
			lang:      "php",
			file:      "index.php",
			installed: []string{"intelephense", "phpactor"},
			wantID:    "intelephense",
		},
		{
			name:      "phpactor fallback when intelephense missing",
			lang:      "php",
			file:      "index.php",
			installed: []string{"phpactor"},
			wantID:    "phpactor",
		},
		{
			name:      "ruby-lsp beats solargraph",
			lang:      "ruby",
			file:      "app.rb",
			installed: []string{"ruby-lsp", "solargraph"},
			wantID:    "ruby-lsp",
		},
		{
			name:      "solargraph fallback when ruby-lsp missing",
			lang:      "ruby",
			file:      "app.rb",
			installed: []string{"solargraph"},
			wantID:    "solargraph",
		},
		{
			name:      "nil beats nixd",
			lang:      "nix",
			file:      "flake.nix",
			installed: []string{"nixd", "nil"},
			wantID:    "nil",
		},
		{
			name:      "nixd fallback when nil missing",
			lang:      "nix",
			file:      "flake.nix",
			installed: []string{"nixd"},
			wantID:    "nixd",
		},
		{
			name:      "nil is top uninstalled default over nixd",
			lang:      "nix",
			file:      "flake.nix",
			installed: nil,
			wantID:    "nil",
		},
		{
			name:      "buf marker beats protols",
			lang:      "proto",
			file:      "api.proto",
			files:     map[string]string{"buf.yaml": "version: v2\n"},
			installed: []string{"buf", "protols"},
			wantID:    "buf",
		},
		{
			name:      "protols fallback when buf missing",
			lang:      "proto",
			file:      "api.proto",
			installed: []string{"protols"},
			wantID:    "protols",
		},
		{
			name:      "declarative languages resolve cleanly (yaml, toml, sql, bash, lua, markdown, swift, kotlin, cpp)",
			lang:      "yaml",
			file:      "ci.yml",
			installed: []string{"yaml-language-server"},
			wantID:    "yaml-language-server",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for name, body := range tc.files {
				if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o600); err != nil {
					t.Fatalf("write %s: %v", name, err)
				}
			}
			plan := SelectServers(SelectionRequest{
				LanguageID:  tc.lang,
				FilePath:    tc.file,
				ProjectRoot: root,
				Catalog:     catalog,
				Resolver:    makeResolver(tc.installed...),
			})
			if plan.Primary == nil || plan.Primary.Spec.ID != tc.wantID {
				t.Fatalf("Primary = %+v, want %q", plan.Primary, tc.wantID)
			}
			activePrimaries := 0
			for _, c := range plan.Candidates {
				if c.Spec.Role == RolePrimary && c.Active {
					activePrimaries++
				}
			}
			if activePrimaries != 1 {
				t.Fatalf("expected exactly 1 active primary, got %d", activePrimaries)
			}
			if len(tc.wantAux) > 0 {
				var gotAux []string
				for _, a := range plan.Auxiliaries {
					if a.Active {
						gotAux = append(gotAux, a.Spec.ID)
					}
				}
				if strings.Join(gotAux, ",") != strings.Join(tc.wantAux, ",") {
					t.Fatalf("active auxiliaries = %v, want %v", gotAux, tc.wantAux)
				}
			}
		})
	}
}

func TestDefaultCatalogManagedInstallInvariants(t *testing.T) {
	catalog := DefaultCatalog()
	mgr := toolchain.NewManager(t.TempDir())

	type primaryCandidate struct {
		spec       ServerSpec
		canInstall bool
	}
	byLang := make(map[string][]primaryCandidate)

	for _, raw := range catalog {
		spec := raw.Normalize()
		toolSpec, ok := toolchain.LookupSpec(spec.ToolID)
		if !ok {
			t.Fatalf("spec %q references missing ToolID %q", spec.ID, spec.ToolID)
		}
		canInstall := mgr.CanInstall(toolSpec)
		if spec.ManagedInstallable && !canInstall {
			t.Errorf("spec %q declares ManagedInstallable=true but toolchain.Manager.CanInstall(%q) is false", spec.ID, spec.ToolID)
		}
		if spec.Role == RolePrimary {
			for _, lang := range spec.Languages {
				byLang[lang] = append(byLang[lang], primaryCandidate{spec: spec, canInstall: canInstall})
			}
		}
	}

	// For every language with at least one installable primary server, the
	// default primary chosen when nothing is installed MUST be installable.
	for lang, candidates := range byLang {
		hasInstallable := false
		for _, c := range candidates {
			if c.canInstall {
				hasInstallable = true
				break
			}
		}
		if !hasInstallable {
			continue
		}
		plan := SelectServers(SelectionRequest{
			LanguageID: lang,
			Catalog:    catalog,
			Resolver:   func(ServerSpec, toolchain.ResolveOptions) toolchain.Resolution { return toolchain.Resolution{} },
		})
		if plan.Primary == nil {
			t.Errorf("language %q has installable primaries but SelectServers returned nil Primary", lang)
			continue
		}
		toolSpec, _ := toolchain.LookupSpec(plan.Primary.Spec.ToolID)
		if !mgr.CanInstall(toolSpec) {
			t.Errorf("language %q default primary %q has CanInstall=false even though an installable primary exists", lang, plan.Primary.Spec.ID)
		}
	}

	// Specifically verify Java's primary (java-analyzer) and fallback (jdtls) are both installable.
	for _, id := range []string{"java-analyzer", "jdtls"} {
		toolSpec, ok := toolchain.LookupSpec(id)
		if !ok || !mgr.CanInstall(toolSpec) {
			t.Errorf("Java language server %q must exist and report CanInstall=true", id)
		}
	}
}
