package toolchain

import (
	"runtime"
	"slices"
	"strings"
	"sync"
)

var (
	pythonVenvRelPaths = []string{
		".venv/bin",
		".venv/Scripts",
		"venv/bin",
		"venv/Scripts",
	}
	nodeBinRelPaths = []string{
		"node_modules/.bin",
	}
	composerBinRelPaths = []string{
		"vendor/bin",
	}
	rubyBinRelPaths = []string{
		"bin",
		".bundle/bin",
	}
)

// BuiltinSpecs returns the catalog of built-in language servers, formatters,
// and developer tools managed or discovered by NativeIDEA.
func BuiltinSpecs() []ToolSpec {
	specs := []ToolSpec{
		// --- Python ---
		{
			ID:                 "basedpyright",
			Name:               "basedpyright",
			BinaryName:         "basedpyright-langserver",
			Homepage:           "https://docs.basedpyright.com/",
			GitHubRepo:         "DetachHead/basedpyright",
			PackageInstall:     &PackageInstallSpec{PipPackages: []string{"basedpyright"}, NPMPackages: []string{"basedpyright"}, PreferPackage: true},
			ProjectEnvRelPaths: append(slices.Clone(pythonVenvRelPaths), "node_modules/.bin"),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "pyright",
			Name:               "Pyright",
			BinaryName:         "pyright-langserver",
			Homepage:           "https://github.com/microsoft/pyright",
			GitHubRepo:         "microsoft/pyright",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"pyright"}, PipPackages: []string{"pyright"}, PreferPackage: true},
			ProjectEnvRelPaths: append(slices.Clone(pythonVenvRelPaths), "node_modules/.bin"),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "pylsp",
			Name:               "Python LSP Server",
			BinaryName:         "pylsp",
			Homepage:           "https://github.com/python-lsp/python-lsp-server",
			GitHubRepo:         "python-lsp/python-lsp-server",
			PackageInstall:     &PackageInstallSpec{PipPackages: []string{"python-lsp-server"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(pythonVenvRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "ruff",
			Name:               "Ruff",
			BinaryName:         "ruff",
			Homepage:           "https://docs.astral.sh/ruff/",
			GitHubRepo:         "astral-sh/ruff",
			ProjectEnvRelPaths: slices.Clone(pythonVenvRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "black",
			Name:               "Black",
			BinaryName:         "black",
			Homepage:           "https://black.readthedocs.io/",
			GitHubRepo:         "psf/black",
			PackageInstall:     &PackageInstallSpec{PipPackages: []string{"black"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(pythonVenvRelPaths),
			VersionArgs:        []string{"--version"},
		},

		// --- JavaScript / TypeScript / Web ---
		{
			ID:                 "vtsls",
			Name:               "vtsls",
			BinaryName:         "vtsls",
			Homepage:           "https://github.com/yioneko/vtsls",
			GitHubRepo:         "yioneko/vtsls",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"@vtsls/language-server"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "typescript-language-server",
			Name:               "TypeScript Language Server",
			BinaryName:         "typescript-language-server",
			Homepage:           "https://github.com/typescript-language-server/typescript-language-server",
			GitHubRepo:         "typescript-language-server/typescript-language-server",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"typescript-language-server", "typescript"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:          "deno",
			Name:        "Deno",
			BinaryName:  "deno",
			Homepage:    "https://deno.com/",
			GitHubRepo:  "denoland/deno",
			VersionArgs: []string{"--version"},
		},
		{
			ID:                 "biome",
			Name:               "Biome",
			BinaryName:         "biome",
			Homepage:           "https://biomejs.dev/",
			GitHubRepo:         "biomejs/biome",
			AssetPrefix:        "biome",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"@biomejs/biome"}},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "eslint",
			Name:               "ESLint Language Server",
			BinaryName:         "vscode-eslint-language-server",
			Homepage:           "https://eslint.org/",
			GitHubRepo:         "Microsoft/vscode-eslint",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"vscode-langservers-extracted"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "tailwindcss-language-server",
			Name:               "Tailwind CSS Language Server",
			BinaryName:         "tailwindcss-language-server",
			Homepage:           "https://tailwindcss.com/",
			GitHubRepo:         "tailwindlabs/tailwindcss-intellisense",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"@tailwindcss/language-server"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "prettier",
			Name:               "Prettier",
			BinaryName:         "prettier",
			Homepage:           "https://prettier.io/",
			GitHubRepo:         "prettier/prettier",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"prettier"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "oxfmt",
			Name:               "oxfmt",
			BinaryName:         "oxfmt",
			Homepage:           "https://oxc.rs/",
			GitHubRepo:         "oxc-project/oxc",
			ReleaseTagPrefix:   "oxfmt_v",
			AssetPrefix:        "oxfmt",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"oxfmt"}},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "vue-language-server",
			Name:               "Vue Language Server",
			BinaryName:         "vue-language-server",
			Homepage:           "https://github.com/vuejs/language-tools",
			GitHubRepo:         "vuejs/language-tools",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"@vue/language-server"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "svelteserver",
			Name:               "Svelte Language Server",
			BinaryName:         "svelteserver",
			Homepage:           "https://github.com/sveltejs/language-tools",
			GitHubRepo:         "sveltejs/language-tools",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"svelte-language-server"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "astro-ls",
			Name:               "Astro Language Server",
			BinaryName:         "astro-ls",
			Homepage:           "https://github.com/withastro/language-tools",
			GitHubRepo:         "withastro/language-tools",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"@astrojs/language-server"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "vscode-html-language-server",
			Name:               "HTML Language Server",
			BinaryName:         "vscode-html-language-server",
			Homepage:           "https://github.com/hrsh7th/vscode-langservers-extracted",
			GitHubRepo:         "hrsh7th/vscode-langservers-extracted",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"vscode-langservers-extracted"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "vscode-css-language-server",
			Name:               "CSS Language Server",
			BinaryName:         "vscode-css-language-server",
			Homepage:           "https://github.com/hrsh7th/vscode-langservers-extracted",
			GitHubRepo:         "hrsh7th/vscode-langservers-extracted",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"vscode-langservers-extracted"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "vscode-json-language-server",
			Name:               "JSON Language Server",
			BinaryName:         "vscode-json-language-server",
			Homepage:           "https://github.com/hrsh7th/vscode-langservers-extracted",
			GitHubRepo:         "hrsh7th/vscode-langservers-extracted",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"vscode-langservers-extracted"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},

		// --- Go ---
		{
			ID:             "gopls",
			Name:           "gopls",
			BinaryName:     "gopls",
			Homepage:       "https://pkg.go.dev/golang.org/x/tools/gopls",
			GitHubRepo:     "golang/tools",
			PackageInstall: &PackageInstallSpec{GoPackage: "golang.org/x/tools/gopls@latest", PreferPackage: true},
			VersionArgs:    []string{"version"},
		},

		// --- Java & Kotlin ---
		{
			ID:          "java-analyzer",
			Name:        "java-analyzer",
			BinaryName:  "java-analyzer",
			Homepage:    "https://github.com/l0ng-ai/java-analyzer",
			GitHubRepo:  "l0ng-ai/java-analyzer",
			AssetPrefix: "java-analyzer",
			VersionArgs: []string{"--version"},
		},
		{
			ID:               "jdtls",
			Name:             "Eclipse JDT.LS",
			BinaryName:       "jdtls",
			Homepage:         "https://github.com/eclipse-jdtls/eclipse.jdt.ls",
			EclipseJDTLS:     true,
			PythonEntryPoint: "bin/jdtls",
			VersionArgs:      []string{"--version"},
		},
		{
			ID:               "google-java-format",
			Name:             "google-java-format",
			BinaryName:       "google-java-format",
			Homepage:         "https://github.com/google/google-java-format",
			GitHubRepo:       "google/google-java-format",
			AllowJarFallback: true,
			JarEntryPattern:  "all-deps",
			VersionArgs:      []string{"--version"},
		},
		{
			ID:          "kotlin-language-server",
			Name:        "Kotlin Language Server",
			BinaryName:  "kotlin-language-server",
			Homepage:    "https://github.com/fwcd/kotlin-language-server",
			GitHubRepo:  "fwcd/kotlin-language-server",
			VersionArgs: []string{"--version"},
		},
		{
			ID:               "ktfmt",
			Name:             "ktfmt",
			BinaryName:       "ktfmt",
			Homepage:         "https://github.com/facebook/ktfmt",
			GitHubRepo:       "facebook/ktfmt",
			AllowJarFallback: true,
			JarEntryPattern:  "with-dependencies",
			VersionArgs:      []string{"--version"},
		},
		{
			ID:          "ktlint",
			Name:        "ktlint",
			BinaryName:  "ktlint",
			Homepage:    "https://pinterest.github.io/ktlint/",
			GitHubRepo:  "pinterest/ktlint",
			VersionArgs: []string{"--version"},
		},

		// --- Rust ---
		{
			ID:          "rust-analyzer",
			Name:        "rust-analyzer",
			BinaryName:  "rust-analyzer",
			Homepage:    "https://rust-analyzer.github.io/",
			GitHubRepo:  "rust-lang/rust-analyzer",
			VersionArgs: []string{"--version"},
		},
		{
			ID:          "rustfmt",
			Name:        "rustfmt",
			BinaryName:  "rustfmt",
			Homepage:    "https://github.com/rust-lang/rustfmt",
			VersionArgs: []string{"--version"},
		},

		// --- C / C++ / Objective-C ---
		{
			ID:          "clangd",
			Name:        "clangd",
			BinaryName:  "clangd",
			Homepage:    "https://clangd.llvm.org/",
			GitHubRepo:  "clangd/clangd",
			AssetPrefix: "clangd",
			VersionArgs: []string{"--version"},
		},
		{
			ID:             "clang-format",
			Name:           "clang-format",
			BinaryName:     "clang-format",
			Homepage:       "https://clang.llvm.org/docs/ClangFormat.html",
			GitHubRepo:     "llvm/llvm-project",
			PackageInstall: &PackageInstallSpec{PipPackages: []string{"clang-format"}, PreferPackage: true},
			VersionArgs:    []string{"--version"},
		},

		// --- Zig ---
		{
			ID:          "zls",
			Name:        "ZLS",
			BinaryName:  "zls",
			Homepage:    "https://github.com/zigtools/zls",
			GitHubRepo:  "zigtools/zls",
			VersionArgs: []string{"--version"},
		},
		{
			ID:               "zig",
			Name:             "Zig",
			BinaryName:       "zig",
			Homepage:         "https://ziglang.org/",
			ZigDownloadIndex: true,
			VersionArgs:      []string{"version"},
		},

		// --- .NET ---
		{
			ID:            "roslyn",
			Name:          "Roslyn (C#)",
			BinaryName:    "roslyn-language-server",
			Homepage:      "https://github.com/dotnet/roslyn",
			GitHubRepo:    "Crashdummyy/roslynLanguageServer",
			BinaryAliases: []string{"Microsoft.CodeAnalysis.LanguageServer"},
			VersionArgs:   []string{"--version"},
		},
		{
			ID:            "omnisharp",
			Name:          "OmniSharp",
			BinaryName:    "omnisharp",
			Homepage:      "https://github.com/OmniSharp/omnisharp-roslyn",
			GitHubRepo:    "OmniSharp/omnisharp-roslyn",
			AssetPrefix:   "omnisharp",
			BinaryAliases: []string{"OmniSharp", "run"},
			VersionArgs:   []string{"--version"},
		},
		{
			ID:             "fsautocomplete",
			Name:           "FsAutoComplete",
			BinaryName:     "fsautocomplete",
			Homepage:       "https://github.com/ionide/FsAutoComplete",
			GitHubRepo:     "ionide/FsAutoComplete",
			PackageInstall: &PackageInstallSpec{DotnetTool: "fsautocomplete", PreferPackage: true},
			VersionArgs:    []string{"--version"},
		},
		{
			ID:          "dotnet",
			Name:        ".NET CLI",
			BinaryName:  "dotnet",
			Homepage:    "https://dotnet.microsoft.com/",
			VersionArgs: []string{"--version"},
		},

		// --- PHP ---
		{
			ID:                 "intelephense",
			Name:               "Intelephense",
			BinaryName:         "intelephense",
			Homepage:           "https://intelephense.com/",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"intelephense"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "phpactor",
			Name:               "Phpactor",
			BinaryName:         "phpactor",
			Homepage:           "https://phpactor.readthedocs.io/",
			GitHubRepo:         "phpactor/phpactor",
			AllowPhar:          true,
			ProjectEnvRelPaths: slices.Clone(composerBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "php-cs-fixer",
			Name:               "PHP-CS-Fixer",
			BinaryName:         "php-cs-fixer",
			Homepage:           "https://cs.symfony.com/",
			GitHubRepo:         "PHP-CS-Fixer/PHP-CS-Fixer",
			AllowPhar:          true,
			ProjectEnvRelPaths: slices.Clone(composerBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "pint",
			Name:               "Laravel Pint",
			BinaryName:         "pint",
			Homepage:           "https://laravel.com/docs/pint",
			GitHubRepo:         "laravel/pint",
			AllowPhar:          true,
			ProjectEnvRelPaths: slices.Clone(composerBinRelPaths),
			VersionArgs:        []string{"--version"},
		},

		// --- Ruby ---
		{
			ID:                 "ruby-lsp",
			Name:               "Ruby LSP",
			BinaryName:         "ruby-lsp",
			Homepage:           "https://shopify.github.io/ruby-lsp/",
			GitHubRepo:         "Shopify/ruby-lsp",
			PackageInstall:     &PackageInstallSpec{GemPackages: []string{"ruby-lsp"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(rubyBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "solargraph",
			Name:               "Solargraph",
			BinaryName:         "solargraph",
			Homepage:           "https://solargraph.org/",
			GitHubRepo:         "castwide/solargraph",
			PackageInstall:     &PackageInstallSpec{GemPackages: []string{"solargraph"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(rubyBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "rubocop",
			Name:               "RuboCop",
			BinaryName:         "rubocop",
			Homepage:           "https://rubocop.org/",
			GitHubRepo:         "rubocop/rubocop",
			PackageInstall:     &PackageInstallSpec{GemPackages: []string{"rubocop"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(rubyBinRelPaths),
			VersionArgs:        []string{"--version"},
		},

		// --- Dart / Flutter ---
		{
			ID:          "dart-language-server",
			Name:        "Dart Language Server",
			BinaryName:  "dart",
			Homepage:    "https://dart.dev/",
			VersionArgs: []string{"--version"},
		},

		// --- Swift ---
		{
			ID:          "sourcekit-lsp",
			Name:        "SourceKit-LSP",
			BinaryName:  "sourcekit-lsp",
			Homepage:    "https://github.com/swiftlang/sourcekit-lsp",
			VersionArgs: []string{"--version"},
		},
		{
			ID:          "swift-format",
			Name:        "swift-format",
			BinaryName:  "swift-format",
			Homepage:    "https://github.com/swiftlang/swift-format",
			VersionArgs: []string{"--version"},
		},

		// --- Additional Declarative Language Servers ---
		{
			ID:                 "bash-language-server",
			Name:               "Bash Language Server",
			BinaryName:         "bash-language-server",
			Homepage:           "https://github.com/bash-lsp/bash-language-server",
			GitHubRepo:         "bash-lsp/bash-language-server",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"bash-language-server"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "yaml-language-server",
			Name:               "YAML Language Server",
			BinaryName:         "yaml-language-server",
			Homepage:           "https://github.com/redhat-developer/yaml-language-server",
			GitHubRepo:         "redhat-developer/yaml-language-server",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"yaml-language-server"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:          "taplo",
			Name:        "Taplo",
			BinaryName:  "taplo",
			Homepage:    "https://taplo.tamasfe.dev/",
			GitHubRepo:  "tamasfe/taplo",
			VersionArgs: []string{"--version"},
		},
		{
			ID:             "sqls",
			Name:           "sqls",
			BinaryName:     "sqls",
			Homepage:       "https://github.com/sqls-server/sqls",
			GitHubRepo:     "sqls-server/sqls",
			PackageInstall: &PackageInstallSpec{GoPackage: "github.com/sqls-server/sqls@latest"},
			VersionArgs:    []string{"-v"},
		},
		{
			ID:                 "docker-langserver",
			Name:               "Dockerfile Language Server",
			BinaryName:         "docker-langserver",
			Homepage:           "https://github.com/rcjsuen/dockerfile-language-server-nodejs",
			GitHubRepo:         "rcjsuen/dockerfile-language-server-nodejs",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"dockerfile-language-server-nodejs"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:               "terraform-ls",
			Name:             "Terraform LS",
			BinaryName:       "terraform-ls",
			Homepage:         "https://github.com/hashicorp/terraform-ls",
			HashiCorpProduct: "terraform-ls",
			VersionArgs:      []string{"version"},
		},
		{
			ID:          "buf",
			Name:        "Buf",
			BinaryName:  "buf",
			Homepage:    "https://buf.build/",
			GitHubRepo:  "bufbuild/buf",
			AssetPrefix: "buf",
			VersionArgs: []string{"--version"},
		},
		{
			ID:             "protols",
			Name:           "protols",
			BinaryName:     "protols",
			Homepage:       "https://github.com/coder3101/protols",
			GitHubRepo:     "coder3101/protols",
			PackageInstall: &PackageInstallSpec{CargoPackage: "protols"},
			VersionArgs:    []string{"--version"},
		},
		{
			ID:          "lua-language-server",
			Name:        "Lua Language Server",
			BinaryName:  "lua-language-server",
			Homepage:    "https://luals.github.io/",
			GitHubRepo:  "LuaLS/lua-language-server",
			VersionArgs: []string{"--version"},
		},
		{
			ID:            "elixir-ls",
			Name:          "ElixirLS",
			BinaryName:    "elixir-ls",
			Homepage:      "https://github.com/elixir-lsp/elixir-ls",
			GitHubRepo:    "elixir-lsp/elixir-ls",
			BinaryAliases: []string{"language_server.sh", "language_server.bat"},
			VersionArgs:   []string{"--version"},
		},
		{
			ID:          "erlang_ls",
			Name:        "Erlang LS",
			BinaryName:  "erlang_ls",
			Homepage:    "https://erlang-ls.github.io/",
			GitHubRepo:  "erlang-ls/erlang_ls",
			VersionArgs: []string{"--version"},
		},
		{
			ID:          "haskell-language-server",
			Name:        "Haskell Language Server",
			BinaryName:  "haskell-language-server-wrapper",
			Homepage:    "https://haskell-language-server.readthedocs.io/",
			GitHubRepo:  "haskell/haskell-language-server",
			VersionArgs: []string{"--version"},
		},
		{
			ID:          "metals",
			Name:        "Metals",
			BinaryName:  "metals",
			Homepage:    "https://scalameta.org/metals/",
			VersionArgs: []string{"--version"},
		},
		{
			ID:          "ocamllsp",
			Name:        "OCaml LSP",
			BinaryName:  "ocamllsp",
			Homepage:    "https://github.com/ocaml/ocaml-lsp",
			VersionArgs: []string{"--version"},
		},
		{
			ID:               "clojure-lsp",
			Name:             "Clojure LSP",
			BinaryName:       "clojure-lsp",
			Homepage:         "https://clojure-lsp.io/",
			GitHubRepo:       "clojure-lsp/clojure-lsp",
			AllowJarFallback: true,
			JarEntryPattern:  "clojure-lsp-standalone",
			VersionArgs:      []string{"--version"},
		},
		{
			ID:          "nixd",
			Name:        "nixd",
			BinaryName:  "nixd",
			Homepage:    "https://github.com/nix-community/nixd",
			VersionArgs: []string{"--version"},
		},
		{
			ID:             "nil",
			Name:           "nil",
			BinaryName:     "nil",
			Homepage:       "https://github.com/oxalica/nil",
			GitHubRepo:     "oxalica/nil",
			PackageInstall: &PackageInstallSpec{CargoGitURL: "https://github.com/oxalica/nil", CargoPackage: "nil", PreferPackage: true},
			VersionArgs:    []string{"--version"},
		},
		{
			ID:          "languageserver-jl",
			Name:        "Julia LanguageServer.jl",
			BinaryName:  "julia",
			Homepage:    "https://github.com/julia-vscode/LanguageServer.jl",
			VersionArgs: []string{"--version"},
		},
		{
			ID:          "r-languageserver",
			Name:        "R Language Server",
			BinaryName:  "R",
			Homepage:    "https://github.com/REditorSupport/languageserver",
			VersionArgs: []string{"--version"},
		},
		{
			ID:                 "perlnavigator",
			Name:               "Perl Navigator",
			BinaryName:         "perlnavigator",
			Homepage:           "https://github.com/bscan/PerlNavigator",
			GitHubRepo:         "bscan/PerlNavigator",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"perlnavigator-server"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:          "powershell-editor-services",
			Name:        "PowerShell Editor Services",
			BinaryName:  "pwsh",
			Homepage:    "https://github.com/PowerShell/PowerShellEditorServices",
			VersionArgs: []string{"--version"},
		},
		{
			ID:               "groovy-language-server",
			Name:             "Groovy Language Server",
			BinaryName:       "groovy-language-server",
			Homepage:         "https://github.com/GroovyLanguageServer/groovy-language-server",
			OpenVSXExtension: "cosven/easy-groovy",
			JarEntryPattern:  "groovy-language-server",
			VersionArgs:      []string{"--version"},
		},
		{
			ID:          "neocmakelsp",
			Name:        "neocmakelsp",
			BinaryName:  "neocmakelsp",
			Homepage:    "https://github.com/Decodetalkers/neocmakelsp",
			GitHubRepo:  "Decodetalkers/neocmakelsp",
			VersionArgs: []string{"--version"},
		},
		{
			ID:                 "graphql-lsp",
			Name:               "GraphQL LSP",
			BinaryName:         "graphql-lsp",
			Homepage:           "https://github.com/graphql/graphiql",
			GitHubRepo:         "graphql/graphiql",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"graphql-language-service-cli"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "prisma-language-server",
			Name:               "Prisma Language Server",
			BinaryName:         "prisma-language-server",
			Homepage:           "https://github.com/prisma/language-tools",
			GitHubRepo:         "prisma/language-tools",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"@prisma/language-server"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:             "lemminx",
			Name:           "LemMinX",
			BinaryName:     "lemminx",
			Homepage:       "https://github.com/eclipse-lemminx/lemminx",
			GitHubRepo:     "redhat-developer/vscode-xml",
			AssetPrefix:    "lemminx",
			BinaryPrefixes: []string{"lemminx"},
			VersionArgs:    []string{"--version"},
		},
		{
			ID:          "tinymist",
			Name:        "Tinymist",
			BinaryName:  "tinymist",
			Homepage:    "https://myriad-dreamin.github.io/tinymist/",
			GitHubRepo:  "Myriad-Dreamin/tinymist",
			AssetPrefix: "tinymist",
			VersionArgs: []string{"--version"},
		},
		{
			ID:          "marksman",
			Name:        "Marksman",
			BinaryName:  "marksman",
			Homepage:    "https://github.com/artempyanykh/marksman",
			GitHubRepo:  "artempyanykh/marksman",
			VersionArgs: []string{"--version"},
		},
		{
			ID:          "godot",
			Name:        "Godot GDScript LSP",
			BinaryName:  "gdscript-lsp",
			Homepage:    "https://godotengine.org/",
			VersionArgs: []string{"--version"},
		},
		{
			ID:          "slint-lsp",
			Name:        "Slint LSP",
			BinaryName:  "slint-lsp",
			Homepage:    "https://slint.dev/",
			GitHubRepo:  "slint-ui/slint",
			AssetPrefix: "slint-lsp",
			VersionArgs: []string{"--version"},
		},
		{
			ID:             "arduino-language-server",
			Name:           "Arduino Language Server",
			BinaryName:     "arduino-language-server",
			Homepage:       "https://github.com/arduino/arduino-language-server",
			GitHubRepo:     "arduino/arduino-language-server",
			PackageInstall: &PackageInstallSpec{GoPackage: "github.com/arduino/arduino-language-server@latest"},
			VersionArgs:    []string{"--version"},
		},
		{
			ID:          "serve-d",
			Name:        "serve-d",
			BinaryName:  "serve-d",
			Homepage:    "https://github.com/Pure-D/serve-d",
			GitHubRepo:  "Pure-D/serve-d",
			VersionArgs: []string{"--version"},
		},
		{
			ID:          "texlab",
			Name:        "TexLab",
			BinaryName:  "texlab",
			Homepage:    "https://github.com/latex-lsp/texlab",
			GitHubRepo:  "latex-lsp/texlab",
			VersionArgs: []string{"--version"},
		},
		{
			ID:             "helm-ls",
			Name:           "Helm LS",
			BinaryName:     "helm_ls",
			Homepage:       "https://github.com/mrjosh/helm-ls",
			GitHubRepo:     "mrjosh/helm-ls",
			PackageInstall: &PackageInstallSpec{GoPackage: "github.com/mrjosh/helm-ls@latest"},
			VersionArgs:    []string{"version"},
		},
		{
			ID:                 "cucumber-language-server",
			Name:               "Cucumber Language Server",
			BinaryName:         "cucumber-language-server",
			Homepage:           "https://github.com/cucumber/language-server",
			GitHubRepo:         "cucumber/language-server",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"@cucumber/language-server"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "esbonio",
			Name:               "Esbonio",
			BinaryName:         "esbonio",
			Homepage:           "https://github.com/swyddfa/esbonio",
			GitHubRepo:         "swyddfa/esbonio",
			PackageInstall:     &PackageInstallSpec{PipPackages: []string{"esbonio"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(pythonVenvRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:          "asciidoc-ls",
			Name:        "AsciiDoc Language Server",
			BinaryName:  "asciidoc-ls",
			Homepage:    "https://asciidoc.org/",
			VersionArgs: []string{"--version"},
		},
		{
			ID:                 "autotools-language-server",
			Name:               "Autotools / Make LSP",
			BinaryName:         "autotools-language-server",
			Homepage:           "https://github.com/Freed-Wu/autotools-language-server",
			GitHubRepo:         "Freed-Wu/autotools-language-server",
			PackageInstall:     &PackageInstallSpec{PipPackages: []string{"autotools-language-server"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(pythonVenvRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "dotenv-language-server",
			Name:               "Dotenv Language Server",
			BinaryName:         "dotenv-language-server",
			Homepage:           "https://github.com/dotenv-linter/dotenv-linter",
			PackageInstall:     &PackageInstallSpec{NPMPackages: []string{"dotenv-language-server"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},

		// --- Debug Adapters (DAP) ---
		{
			ID:             "dlv",
			Name:           "Delve (Go Debugger)",
			BinaryName:     "dlv",
			Homepage:       "https://github.com/go-delve/delve",
			GitHubRepo:     "go-delve/delve",
			PackageInstall: &PackageInstallSpec{GoPackage: "github.com/go-delve/delve/cmd/dlv@latest", PreferPackage: true},
			VersionArgs:    []string{"version"},
		},
		{
			ID:                 "debugpy",
			Name:               "debugpy (Python Debugger)",
			BinaryName:         "debugpy",
			Homepage:           "https://github.com/microsoft/debugpy",
			GitHubRepo:         "microsoft/debugpy",
			PackageInstall:     &PackageInstallSpec{PipPackages: []string{"debugpy"}, PythonModule: "debugpy", PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(pythonVenvRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "js-debug",
			Name:               "js-debug (JavaScript / Node Debugger)",
			BinaryName:         "js-debug-adapter",
			Homepage:           "https://github.com/microsoft/vscode-js-debug",
			GitHubRepo:         "microsoft/vscode-js-debug",
			AssetPrefix:        "js-debug-dap",
			NodeEntryPoint:     "js-debug/src/dapDebugServer.js",
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:          "codelldb",
			Name:        "CodeLLDB",
			BinaryName:  "codelldb",
			Homepage:    "https://github.com/vadimcn/codelldb",
			GitHubRepo:  "vadimcn/codelldb",
			AllowVSIX:   true,
			VersionArgs: []string{"--version"},
		},
		{
			ID:          "lldb-dap",
			Name:        "LLDB-DAP",
			BinaryName:  "lldb-dap",
			Homepage:    "https://lldb.llvm.org/",
			GitHubRepo:  "llvm/llvm-project",
			VersionArgs: []string{"--version"},
		},
		{
			ID:          "gdb",
			Name:        "GDB (GNU Debugger DAP)",
			BinaryName:  "gdb",
			Homepage:    "https://www.sourceware.org/gdb/",
			VersionArgs: []string{"--version"},
		},
		// --- Odin, PHPantom, CSharpier ---
		{
			ID:          "ols",
			Name:        "Odin Language Server (ols)",
			BinaryName:  "ols",
			Homepage:    "https://github.com/DanielGavin/ols",
			GitHubRepo:  "DanielGavin/ols",
			VersionArgs: []string{"--version"},
		},
		{
			ID:                 "phpantom",
			Name:               "PHPantom LSP",
			BinaryName:         "phpantom_lsp",
			Homepage:           "https://github.com/AJenbo/phpantom_lsp",
			GitHubRepo:         "AJenbo/phpantom_lsp",
			ProjectEnvRelPaths: slices.Clone(composerBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:             "csharpier",
			Name:           "CSharpier",
			BinaryName:     "csharpier",
			Homepage:       "https://csharpier.com/",
			GitHubRepo:     "belav/csharpier",
			PackageInstall: &PackageInstallSpec{DotnetTool: "csharpier", PreferPackage: true},
			VersionArgs:    []string{"--version"},
		},
		{
			ID:               "java-debug",
			Name:             "Java Debug Adapter",
			BinaryName:       "java-debug-adapter",
			Homepage:         "https://github.com/microsoft/java-debug",
			OpenVSXExtension: "vscjava/vscode-java-debug",
			MavenCoordinate:  "com.microsoft.java:com.microsoft.java.debug.plugin",
			JarEntryPattern:  "com.microsoft.java.debug.plugin",
			OSGiBundle:       true,
			VersionArgs:      []string{"--version"},
		},
		{
			ID:          "netcoredbg",
			Name:        "netcoredbg (.NET Debugger)",
			BinaryName:  "netcoredbg",
			Homepage:    "https://github.com/Samsung/netcoredbg",
			GitHubRepo:  "Samsung/netcoredbg",
			VersionArgs: []string{"--version"},
		},
		{
			ID:                 "php-debug",
			Name:               "PHP Debug Adapter (Xdebug)",
			BinaryName:         "php-debug-adapter",
			Homepage:           "https://github.com/xdebug/vscode-php-debug",
			GitHubRepo:         "xdebug/vscode-php-debug",
			AllowVSIX:          true,
			NodeEntryPoint:     "extension/out/phpDebug.js",
			ProjectEnvRelPaths: slices.Clone(nodeBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:                 "rdbg",
			Name:               "rdbg (Ruby Debugger)",
			BinaryName:         "rdbg",
			Homepage:           "https://github.com/ruby/debug",
			GitHubRepo:         "ruby/debug",
			PackageInstall:     &PackageInstallSpec{GemPackages: []string{"debug"}, PreferPackage: true},
			ProjectEnvRelPaths: slices.Clone(rubyBinRelPaths),
			VersionArgs:        []string{"--version"},
		},
		{
			ID:          "dart-debug",
			Name:        "Dart Debug Adapter",
			BinaryName:  "dart",
			Homepage:    "https://dart.dev/",
			VersionArgs: []string{"--version"},
		},
		{
			ID:          "flutter-debug",
			Name:        "Flutter Debug Adapter",
			BinaryName:  "flutter",
			Homepage:    "https://flutter.dev/",
			VersionArgs: []string{"--version"},
		},

		DevContainerSpec(),
	}
	applyBuiltinHealthProbeDefaults(specs)
	return specs
}

func applyBuiltinHealthProbeDefaults(specs []ToolSpec) {
	type probeCfg struct {
		kind      HealthProbeKind
		transport HealthProbeTransport
		args      []string
	}
	cfgByID := map[string]probeCfg{
		// LSP servers (reuse exact catalog stdio launch args).
		"basedpyright":                {HealthProbeLSP, ProbeTransportStdio, []string{"--stdio"}},
		"pyright":                     {HealthProbeLSP, ProbeTransportStdio, []string{"--stdio"}},
		"pylsp":                       {HealthProbeLSP, ProbeTransportStdio, nil},
		"ruff":                        {HealthProbeLSP, ProbeTransportStdio, []string{"server"}},
		"vtsls":                       {HealthProbeLSP, ProbeTransportStdio, []string{"--stdio"}},
		"typescript-language-server":  {HealthProbeLSP, ProbeTransportStdio, []string{"--stdio"}},
		"tailwindcss-language-server": {HealthProbeLSP, ProbeTransportStdio, []string{"--stdio"}},
		"vue-language-server":         {HealthProbeLSP, ProbeTransportStdio, []string{"--stdio"}},
		"svelteserver":                {HealthProbeLSP, ProbeTransportStdio, []string{"--stdio"}},
		"astro-ls":                    {HealthProbeLSP, ProbeTransportStdio, []string{"--stdio"}},
		"vscode-html-language-server": {HealthProbeLSP, ProbeTransportStdio, []string{"--stdio"}},
		"vscode-css-language-server":  {HealthProbeLSP, ProbeTransportStdio, []string{"--stdio"}},
		"vscode-json-language-server": {HealthProbeLSP, ProbeTransportStdio, []string{"--stdio"}},
		"gopls":                       {HealthProbeLSP, ProbeTransportStdio, nil},
		"fsautocomplete":              {HealthProbeLSP, ProbeTransportStdio, nil},
		"intelephense":                {HealthProbeLSP, ProbeTransportStdio, []string{"--stdio"}},
		"ruby-lsp":                    {HealthProbeLSP, ProbeTransportStdio, nil},
		"solargraph":                  {HealthProbeLSP, ProbeTransportStdio, []string{"stdio"}},
		"bash-language-server":        {HealthProbeLSP, ProbeTransportStdio, []string{"start"}},
		"yaml-language-server":        {HealthProbeLSP, ProbeTransportStdio, []string{"--stdio"}},
		"sqls":                        {HealthProbeLSP, ProbeTransportStdio, nil},
		"docker-langserver":           {HealthProbeLSP, ProbeTransportStdio, []string{"--stdio"}},
		"protols":                     {HealthProbeLSP, ProbeTransportStdio, nil},
		"nil":                         {HealthProbeLSP, ProbeTransportStdio, nil},
		"perlnavigator":               {HealthProbeLSP, ProbeTransportStdio, []string{"--stdio"}},
		"graphql-lsp":                 {HealthProbeLSP, ProbeTransportStdio, []string{"server", "-m", "stream"}},
		"prisma-language-server":      {HealthProbeLSP, ProbeTransportStdio, []string{"--stdio"}},
		"arduino-language-server":     {HealthProbeLSP, ProbeTransportStdio, nil},
		"helm-ls":                     {HealthProbeLSP, ProbeTransportStdio, []string{"serve"}},
		"cucumber-language-server":    {HealthProbeLSP, ProbeTransportStdio, []string{"--stdio"}},
		"esbonio":                     {HealthProbeLSP, ProbeTransportStdio, nil},
		"autotools-language-server":   {HealthProbeLSP, ProbeTransportStdio, nil},
		"dotenv-language-server":      {HealthProbeLSP, ProbeTransportStdio, []string{"--stdio"}},
		// DAP adapters (Delve uses loopback TCP DAP transport; others use stdio).
		"dlv":        {HealthProbeDAP, ProbeTransportTCPDAP, []string{"dap"}},
		"debugpy":    {HealthProbeDAP, ProbeTransportStdio, nil},
		"codelldb":   {HealthProbeDAP, ProbeTransportStdio, nil},
		"lldb-dap":   {HealthProbeDAP, ProbeTransportStdio, nil},
		"netcoredbg": {HealthProbeDAP, ProbeTransportStdio, []string{"--interpreter=vscode"}},
		"gdb":        {HealthProbeDAP, ProbeTransportStdio, []string{"--interpreter=dap"}},
		// Non-server CLI tools.
		"black":        {HealthProbeCLI, ProbeTransportCLI, nil},
		"eslint":       {HealthProbeCLI, ProbeTransportCLI, nil},
		"prettier":     {HealthProbeCLI, ProbeTransportCLI, nil},
		"clang-format": {HealthProbeCLI, ProbeTransportCLI, nil},
		"rubocop":      {HealthProbeCLI, ProbeTransportCLI, nil},
		"csharpier":    {HealthProbeCLI, ProbeTransportCLI, nil},
		"rdbg":         {HealthProbeCLI, ProbeTransportCLI, nil},
		"devcontainer": {HealthProbeCLI, ProbeTransportCLI, nil},
	}
	for i := range specs {
		if cfg, ok := cfgByID[specs[i].ID]; ok {
			if specs[i].HealthProbe == "" {
				specs[i].HealthProbe = cfg.kind
			}
			if specs[i].ProbeTransport == "" {
				specs[i].ProbeTransport = cfg.transport
			}
			if len(specs[i].LaunchArgs) == 0 && len(cfg.args) > 0 {
				specs[i].LaunchArgs = slices.Clone(cfg.args)
			}
		}
	}
}

// DevContainerSpec returns the tool specification for the Dev Containers CLI.
// Matching ROADMAP.md, NativeIDEA prefers an IDE-managed installation and falls
// back to an executable on PATH.
func DevContainerSpec() ToolSpec {
	return ToolSpec{
		ID:             "devcontainer",
		Name:           "Dev Containers CLI",
		BinaryName:     "devcontainer",
		Homepage:       "https://containers.dev/",
		GitHubRepo:     "devcontainers/cli",
		PackageInstall: &PackageInstallSpec{NPMPackages: []string{"@devcontainers/cli"}, PreferPackage: true},
		PreferManaged:  true,
		VersionArgs:    []string{"--version"},
	}
}

var (
	builtinSpecsOnce  sync.Once
	builtinSpecsIndex map[string]ToolSpec
)

// LookupSpec returns the built-in ToolSpec for id, if present.
func LookupSpec(id string) (ToolSpec, bool) {
	builtinSpecsOnce.Do(func() {
		specs := BuiltinSpecs()
		builtinSpecsIndex = make(map[string]ToolSpec, len(specs))
		for _, s := range specs {
			builtinSpecsIndex[s.ID] = s
		}
	})
	spec, ok := builtinSpecsIndex[id]
	return spec, ok
}

func platformBinaryName(name string) string {
	if runtime.GOOS == "windows" && name != "" && !strings.HasSuffix(strings.ToLower(name), ".exe") {
		return name + ".exe"
	}
	return name
}
