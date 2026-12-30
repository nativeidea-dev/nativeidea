package workbench

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

// isDedicatedLSPFileType reports languages that have dedicated in-process
// language-service sessions (gols for Go, dartls for Dart closing labels) so
// the unified LSP router never spawns duplicate language server processes.
func isDedicatedLSPFileType(languageID string) bool {
	switch strings.ToLower(strings.TrimSpace(languageID)) {
	case "go", "go.mod", "go.work", "dart":
		return true
	default:
		return false
	}
}

type lspSessionCustomization struct {
	Args        []string
	Env         []string
	InitOptions map[string]any
	Config      map[string]any
}

// lspBridgeInputs captures the pure in-memory language settings values on the UI
// goroutine so filesystem path resolution for bridged LSP overrides can run safely
// in a background goroutine without touching reactive signals off-thread.
type lspBridgeInputs struct {
	managedToolsDir string
	ruffPrefs       pythonRuffPreferences
	tsPrefs         workspace.TypeScriptSettings
	jsRuntime       workspace.JSRuntimeSettings
	jsFmt           workspace.JSFormattersSettings
	rustPrefs       workspace.RustSettings
	zigPrefs        workspace.ZigSettings
	rubyPrefs       workspace.RubySettings
	dartPrefs       workspace.FlutterDartSettings
	cppPrefs        workspace.CppSettings
	javaPrefs       javaSDKPreferences
	ktPrefs         workspace.KotlinSettings
	swiftPrefs      workspace.SwiftSettings
	phpPrefs        workspace.PHPSettings
}

func (w *workbench) snapshotLSPBridgeInputs(root string) lspBridgeInputs {
	return lspBridgeInputs{
		managedToolsDir: w.toolchainManager().ToolsDir(),
		ruffPrefs:       w.effectivePythonRuffPreferences(root),
		tsPrefs:         w.effectiveTypeScriptPreferences(root),
		jsRuntime:       w.effectiveJSRuntimePreferences(root),
		jsFmt:           w.effectiveJSFormattersPreferences(root),
		rustPrefs:       w.effectiveRustSettings(root),
		zigPrefs:        w.effectiveZigSettings(root),
		rubyPrefs:       w.effectiveRubyPreferences(root),
		dartPrefs:       w.effectiveFlutterDartPreferences(root),
		cppPrefs:        w.effectiveCppSettings(root),
		javaPrefs:       w.effectiveJavaPreferences(root),
		ktPrefs:         w.effectiveKotlinSettings(root),
		swiftPrefs:      w.effectiveSwiftSettings(root),
		phpPrefs:        w.effectivePHPPreferences(root),
	}
}

func resolveBridgedLSPSelection(
	root, languageID string,
	in lspBridgeInputs,
	projectPrimary map[string]string,
	projectOverrides map[string]lsp.ServerConfig,
) (map[string]string, map[string]lsp.ServerConfig) {
	setCustomPath := func(serverID, path string) {
		path = cleanOptionalPath(path)
		if path == "" || toolchain.IsThirdPartyIDEToolPath(path, in.managedToolsDir) {
			return
		}
		if existing, ok := projectOverrides[serverID]; ok && existing.CustomPath != "" {
			return
		}
		if projectOverrides == nil {
			projectOverrides = make(map[string]lsp.ServerConfig)
		}
		cfg := projectOverrides[serverID]
		cfg.Mode = toolchain.ModeCustom
		cfg.CustomPath = path
		projectOverrides[serverID] = cfg
	}
	setDisabled := func(serverID string) {
		if existing, ok := projectOverrides[serverID]; ok && existing.Disabled != nil {
			return
		}
		if projectOverrides == nil {
			projectOverrides = make(map[string]lsp.ServerConfig)
		}
		cfg := projectOverrides[serverID]
		disabled := true
		cfg.Disabled = &disabled
		projectOverrides[serverID] = cfg
	}
	setPrimaryIfUnset := func(lang, serverID string) {
		if lang == "" || serverID == "" {
			return
		}
		if projectPrimary != nil && strings.TrimSpace(projectPrimary[lang]) != "" {
			return
		}
		if projectPrimary == nil {
			projectPrimary = make(map[string]string)
		} else {
			projectPrimary = maps.Clone(projectPrimary)
		}
		projectPrimary[lang] = serverID
	}

	// Python (Ruff)
	if languageID == "" || languageID == "python" {
		if !in.ruffPrefs.Enabled {
			setDisabled("ruff")
		} else if in.ruffPrefs.Source == pythonToolSourceCustom && in.ruffPrefs.ExecutablePath != "" {
			setCustomPath("ruff", in.ruffPrefs.ExecutablePath)
		}
	}

	// JavaScript / TypeScript / Vue / Deno / Biome
	switch languageID {
	case "", "typescript", "typescriptreact", "javascript", "javascriptreact", "vue", "json", "jsonc", "css":
		if in.tsPrefs.VueServerPath != "" {
			setCustomPath("vue-language-server", in.tsPrefs.VueServerPath)
		}
		if in.jsRuntime.RuntimeKind == workspace.JSRuntimeDeno {
			if languageID == "typescript" || languageID == "typescriptreact" || languageID == "javascript" || languageID == "javascriptreact" {
				setPrimaryIfUnset(languageID, "deno")
			}
			if in.jsRuntime.RuntimePath != "" {
				setCustomPath("deno", in.jsRuntime.RuntimePath)
			}
		}
		if !in.tsPrefs.Enabled {
			setDisabled("vtsls")
			setDisabled("typescript-language-server")
		}
		if in.tsPrefs.ServerPath != "" {
			base := strings.ToLower(filepath.Base(in.tsPrefs.ServerPath))
			if strings.Contains(base, "typescript-language-server") || strings.Contains(base, "tsserver") {
				setCustomPath("typescript-language-server", in.tsPrefs.ServerPath)
				if languageID == "typescript" || languageID == "typescriptreact" || languageID == "javascript" || languageID == "javascriptreact" {
					if !hasDenoMarker(root) {
						setPrimaryIfUnset(languageID, "typescript-language-server")
					}
				}
			} else {
				setCustomPath("vtsls", in.tsPrefs.ServerPath)
			}
		}
		if in.jsFmt.Biome.Mode == workspace.JSFormatterManual && in.jsFmt.Biome.ExecutablePath != "" {
			setCustomPath("biome", in.jsFmt.Biome.ExecutablePath)
		}
	}

	// Rust (rust-analyzer)
	if languageID == "" || languageID == "rust" {
		if in.rustPrefs.Analyzer.ExecutablePath != "" {
			setCustomPath("rust-analyzer", in.rustPrefs.Analyzer.ExecutablePath)
		} else if in.rustPrefs.ToolchainLocation != "" {
			if cand := findBinaryInToolchainDir(in.rustPrefs.ToolchainLocation, "rust-analyzer"); cand != "" {
				setCustomPath("rust-analyzer", cand)
			}
		}
	}

	// Zig (zls)
	if languageID == "" || languageID == "zig" {
		if in.zigPrefs.ZLS.ExecutablePath != "" {
			setCustomPath("zls", in.zigPrefs.ZLS.ExecutablePath)
		}
	}

	// Ruby (ruby-lsp / solargraph)
	if languageID == "" || languageID == "ruby" {
		switch in.rubyPrefs.LSPServer {
		case "disabled":
			setDisabled("ruby-lsp")
			setDisabled("solargraph")
		case "ruby-lsp":
			setPrimaryIfUnset("ruby", "ruby-lsp")
			if in.rubyPrefs.LSPPath != "" {
				setCustomPath("ruby-lsp", in.rubyPrefs.LSPPath)
			}
		case "solargraph":
			setPrimaryIfUnset("ruby", "solargraph")
			if in.rubyPrefs.LSPPath != "" {
				setCustomPath("solargraph", in.rubyPrefs.LSPPath)
			}
		default:
			if in.rubyPrefs.LSPPath != "" {
				base := strings.ToLower(filepath.Base(in.rubyPrefs.LSPPath))
				if strings.Contains(base, "solargraph") {
					setPrimaryIfUnset("ruby", "solargraph")
					setCustomPath("solargraph", in.rubyPrefs.LSPPath)
				} else {
					setPrimaryIfUnset("ruby", "ruby-lsp")
					setCustomPath("ruby-lsp", in.rubyPrefs.LSPPath)
				}
			}
		}
	}

	// Flutter / Dart (dart-language-server)
	if languageID == "" || languageID == "dart" {
		if !in.dartPrefs.EnableDartSupport || !in.dartPrefs.AnalysisServerEnabled {
			setDisabled("dart-language-server")
		} else if in.dartPrefs.FlutterSDKPath != "" || in.dartPrefs.DartSDKPath != "" {
			if dartBin := workspace.ResolveDartExecutable(root, in.dartPrefs.FlutterSDKPath, in.dartPrefs.DartSDKPath); dartBin != "" {
				setCustomPath("dart-language-server", dartBin)
			}
		}
	}

	// C / C++ / Objective-C (clangd)
	switch languageID {
	case "", "c", "cpp", "objective-c", "objective-cpp":
		if in.cppPrefs.ClangdPath != "" {
			setCustomPath("clangd", in.cppPrefs.ClangdPath)
		}
	}

	// Java (java-analyzer preferred primary, jdtls selectable fallback)
	if languageID == "" || languageID == "java" {
		if in.javaPrefs.LanguageServer == "java-analyzer" || in.javaPrefs.LanguageServer == "jdtls" {
			setPrimaryIfUnset("java", in.javaPrefs.LanguageServer)
		}
	}

	// Kotlin (kotlin-language-server)
	if languageID == "" || languageID == "kotlin" {
		if in.ktPrefs.LanguageServerPath != "" {
			setCustomPath("kotlin-language-server", in.ktPrefs.LanguageServerPath)
		}
	}

	// Swift (sourcekit-lsp)
	if languageID == "" || languageID == "swift" {
		if in.swiftPrefs.SourceKitLSPPath != "" {
			setCustomPath("sourcekit-lsp", in.swiftPrefs.SourceKitLSPPath)
		} else if in.swiftPrefs.ToolchainPath != "" {
			if sk := workspace.ResolveSourceKitLSPExecutable(in.swiftPrefs); sk != "" {
				setCustomPath("sourcekit-lsp", sk)
			}
		}
	}

	// PHP (intelephense / phpactor / phpantom)
	if languageID == "" || languageID == "php" || languageID == "blade" {
		switch in.phpPrefs.LSPServer {
		case "intelephense", "phpactor", "phpantom":
			setPrimaryIfUnset("php", in.phpPrefs.LSPServer)
		}
	}

	return projectPrimary, projectOverrides
}

// applyLanguageSettingsToLSPSelection bridges per-language Settings pages
// (Python, JS/TS/Biome, Rust, Zig, Ruby, Flutter/Dart, C/C++, Kotlin, Swift)
// into unified internal/lsp selection overrides without overriding explicit
// Language Servers page overrides.
func (w *workbench) applyLanguageSettingsToLSPSelection(
	root, languageID string,
	projectPrimary map[string]string,
	projectOverrides map[string]lsp.ServerConfig,
) (map[string]string, map[string]lsp.ServerConfig) {
	return resolveBridgedLSPSelection(root, languageID, w.snapshotLSPBridgeInputs(root), projectPrimary, projectOverrides)
}

// lspSessionCustomizationFor builds per-server CLI args, environment variables,
// initializationOptions, and workspace/configuration payloads from the unified
// language Settings pages.
func (w *workbench) lspSessionCustomizationFor(tree *projectTree, spec lsp.ServerSpec) lspSessionCustomization {
	out := lspSessionCustomization{
		Args: slices.Clone(spec.Args),
	}
	if spec.InitOptions != nil {
		out.InitOptions = maps.Clone(spec.InitOptions)
	}
	if tree == nil || tree.root == nil {
		return out
	}
	root := tree.root.Path
	mergeInit := func(m map[string]any) {
		if len(m) == 0 {
			return
		}
		if out.InitOptions == nil {
			out.InitOptions = make(map[string]any, len(m))
		}
		maps.Copy(out.InitOptions, m)
	}

	switch spec.ID {
	case "basedpyright", "pyright":
		if pyCfg := w.pythonLSPConfig(tree); len(pyCfg) > 0 {
			mergeInit(pyCfg)
			out.Config = pyCfg
		}

	case "ruff":
		ruffPrefs := w.effectivePythonRuffPreferences(root)
		if cfgPath := strings.TrimSpace(ruffPrefs.ConfigPath); cfgPath != "" {
			if !filepath.IsAbs(cfgPath) {
				cfgPath = filepath.Join(root, cfgPath)
			}
			settingsMap := map[string]any{"configuration": cfgPath}
			mergeInit(map[string]any{"settings": settingsMap})
			out.Config = map[string]any{"ruff": settingsMap}
		}

	case "java-analyzer", "jdtls":
		javaPrefs := w.effectiveJavaPreferences(root)
		javaHome := strings.TrimSpace(javaPrefs.JDKHome)
		mavenPrefs := w.effectiveMavenPreferences(root)
		gradlePrefs := w.effectiveGradlePreferences(root)
		javaFmt := w.effectiveJavaFormatOptions(root)
		effectiveLocalRepo, _ := workspace.ResolveEffectiveMavenLocalRepository(root, w.effectiveMavenExecutionSettings(root))
		javaCfg := map[string]any{
			"import": map[string]any{
				"maven": map[string]any{"enabled": true},
				"gradle": map[string]any{
					"enabled":          true,
					"isolatedProjects": gradlePrefs.IsolatedProjects,
					"wrapper":          map[string]any{"enabled": gradlePrefs.Distribution != "local"},
				},
			},
			"sources": map[string]any{
				"organizeImports": map[string]any{
					"starThreshold":       javaFmt.ClassCountToUseImportOnDemand,
					"staticStarThreshold": javaFmt.NamesCountToUseImportOnDemand,
				},
			},
		}
		configSection := map[string]any{}
		jdtLS := map[string]any{}
		if javaHome != "" {
			out.Env = append(out.Env, "JAVA_HOME="+javaHome)
			jdtLS["java"] = map[string]any{"home": javaHome}
			configSection["runtimes"] = []map[string]any{
				{"name": "ProjectJDK", "path": javaHome, "default": true},
			}
		}
		if spec.ID == "jdtls" && tree.trusted != nil && tree.trusted.GetUntracked() && (tree.lsp == nil || tree.lsp.trusted.Load()) {
			if lombokState := w.cachedProjectLombokState(tree); lombokState.Injected && lombokState.JARPath != "" {
				if !lsp.HasLombokJavaAgentArg(out.Args) {
					out.Args = lsp.InjectJDTLSLombokArg(out.Args, lombokState.JARPath)
				}
				jdtLS["lombokSupport"] = map[string]any{"enabled": true}
			}
		}
		if len(jdtLS) > 0 {
			javaCfg["jdt"] = map[string]any{"ls": jdtLS}
		}
		if len(javaPrefs.AttachedSources) > 0 {
			javaCfg["project"] = map[string]any{
				"referencedLibraries": map[string]any{
					"sources": slices.Clone(javaPrefs.AttachedSources),
				},
			}
		}
		mavenSection := map[string]any{}
		if mavenPrefs.UserSettings != "" {
			mavenSection["userSettings"] = mavenPrefs.UserSettings
		}
		if mavenPrefs.LocalRepository != "" {
			mavenSection["localRepository"] = mavenPrefs.LocalRepository
		} else if effectiveLocalRepo != "" {
			mavenSection["localRepository"] = effectiveLocalRepo
		}
		if len(mavenSection) > 0 {
			configSection["maven"] = mavenSection
		}
		if len(configSection) > 0 {
			javaCfg["configuration"] = configSection
		}
		gradleImport := javaCfg["import"].(map[string]any)["gradle"].(map[string]any)
		if gradlePrefs.Home != "" {
			gradleImport["home"] = gradlePrefs.Home
		}
		if gradlePrefs.UserHome != "" {
			gradleImport["user"] = map[string]any{"home": gradlePrefs.UserHome}
		}
		if gradlePrefs.JVM != "" {
			gradleImport["java"] = map[string]any{"home": gradlePrefs.JVM}
		}
		cfg := map[string]any{"java": javaCfg}
		if spec.ID == "java-analyzer" {
			cfg["java-analyzer"] = map[string]any{
				"jdkHome":          javaHome,
				"localRepository":  effectiveLocalRepo,
				"attachedSources":  slices.Clone(javaPrefs.AttachedSources),
				"isolatedProjects": gradlePrefs.IsolatedProjects,
				"starThreshold":    javaFmt.ClassCountToUseImportOnDemand,
			}
		}
		initOpts := map[string]any{"settings": cfg}
		if spec.ID == "jdtls" {
			if bundleJar := w.cachedJavaDebugBundleJAR(); bundleJar != "" {
				initOpts["bundles"] = []string{bundleJar}
			}
		}
		mergeInit(initOpts)
		out.Config = cfg

	case "vtsls", "typescript-language-server":
		tsPrefs := w.effectiveTypeScriptPreferences(root)
		jsRuntime := w.effectiveJSRuntimePreferences(root)
		tsStyle := w.effectiveTSCodeStyle()
		autoImportMode := "off"
		if tsPrefs.AutoImports {
			autoImportMode = "auto"
		}
		semicolons := "remove"
		if tsStyle.UseSemicolons {
			semicolons = "insert"
		}
		tsFormatSection := map[string]any{
			"semicolons": semicolons,
			"insertSpaceAfterOpeningAndBeforeClosingNonemptyBraces": tsStyle.SpacesWithinBraces,
			"insertSpaceBeforeFunctionParenthesis":                  tsStyle.SpaceBeforeFunctionParen,
			"insertSpaceAfterCommaDelimiter":                        tsStyle.SpaceAfterComma,
			"insertSpaceBeforeAndAfterBinaryOperators":              tsStyle.SpacesAroundOperators,
		}
		tsSection := map[string]any{
			"preferences": map[string]any{
				"includePackageJsonAutoImports": autoImportMode,
				"quoteStyle":                    tsStyle.QuoteStyle,
			},
			"format": tsFormatSection,
			"inlayHints": map[string]any{
				"parameterNames":          map[string]any{"enabled": boolToOnOff(tsPrefs.InlayHints, "literals", "none")},
				"variableTypes":           map[string]any{"enabled": tsPrefs.InlayHints},
				"functionLikeReturnTypes": map[string]any{"enabled": tsPrefs.InlayHints},
			},
		}
		if tsPrefs.PackagePath != "" {
			tsdk := tsPrefs.PackagePath
			if info, err := os.Stat(filepath.Join(tsdk, "lib")); err == nil && info.IsDir() {
				tsdk = filepath.Join(tsdk, "lib")
			}
			tsSection["tsdk"] = tsdk
		}
		if tsPrefs.TSConfigPath != "" {
			tsSection["tsconfigPath"] = tsPrefs.TSConfigPath
		}
		cfg := map[string]any{
			"typescript": tsSection,
			"javascript": map[string]any{
				"preferences": tsSection["preferences"],
				"format":      tsFormatSection,
				"inlayHints":  tsSection["inlayHints"],
			},
			"vtsls": map[string]any{
				"autoUseWorkspaceTsdk": true,
				"packageManager":       jsRuntime.PackageManager,
			},
		}
		if jsRuntime.RuntimePath != "" {
			out.Env = prependPathEnv(out.Env, filepath.Dir(jsRuntime.RuntimePath))
		}
		mergeInit(cfg)
		out.Config = cfg

	case "vue-language-server":
		tsPrefs := w.effectiveTypeScriptPreferences(root)
		vueCfg := map[string]any{}
		if tsPrefs.PackagePath != "" {
			tsdk := tsPrefs.PackagePath
			if info, err := os.Stat(filepath.Join(tsdk, "lib")); err == nil && info.IsDir() {
				tsdk = filepath.Join(tsdk, "lib")
			}
			vueCfg["typescript"] = map[string]any{"tsdk": tsdk}
		}
		if tsPrefs.VueServerVersion != "" {
			vueCfg["serverVersion"] = tsPrefs.VueServerVersion
			out.Env = append(out.Env, "VUE_LANGUAGE_SERVER_VERSION="+tsPrefs.VueServerVersion)
		}
		if len(vueCfg) > 0 {
			mergeInit(vueCfg)
			out.Config = map[string]any{"vue": vueCfg}
		}

	case "deno":
		tsPrefs := w.effectiveTypeScriptPreferences(root)
		denoCfg := map[string]any{
			"enable": true,
			"inlayHints": map[string]any{
				"parameterNames": map[string]any{"enabled": boolToOnOff(tsPrefs.InlayHints, "literals", "none")},
				"variableTypes":  map[string]any{"enabled": tsPrefs.InlayHints},
			},
		}
		mergeInit(denoCfg)
		out.Config = map[string]any{"deno": denoCfg}

	case "rust-analyzer":
		rustPrefs := w.effectiveRustSettings(root)
		cargoCfg := map[string]any{
			"allFeatures": rustPrefs.Analyzer.AllFeatures,
		}
		if feats := workspace.ParseRustFeatures(rustPrefs.Analyzer.Features); len(feats) > 0 {
			cargoCfg["features"] = feats
		}
		if rustPrefs.StandardLibrary != "" {
			cargoCfg["sysrootSrc"] = rustPrefs.StandardLibrary
		}
		raCfg := map[string]any{
			"checkOnSave": rustPrefs.Analyzer.CheckOnSave,
			"check": map[string]any{
				"command":    string(rustPrefs.Analyzer.CheckCommand),
				"allTargets": rustPrefs.Analyzer.CheckAllTargets,
			},
			"cargo": cargoCfg,
			"procMacro": map[string]any{
				"enable": rustPrefs.Analyzer.ProcMacroEnable,
			},
			"inlayHints": map[string]any{
				"enable": rustPrefs.Analyzer.InlayHintsEnable,
			},
			"diagnostics": map[string]any{
				"experimental": map[string]any{"enable": rustPrefs.Analyzer.MacroExpansionEnable},
			},
		}
		if rustPrefs.ToolchainLocation != "" {
			out.Env = prependPathEnv(out.Env, rustPrefs.ToolchainLocation)
		}
		mergeInit(raCfg)
		out.Config = map[string]any{"rust-analyzer": raCfg}

	case "zls":
		zigPrefs := w.effectiveZigSettings(root)
		zlsCfg := map[string]any{
			"enable_build_on_save": zigPrefs.ZLS.BuildOnSave,
			"semantic_tokens":      string(zigPrefs.ZLS.SemanticTokens),
			"enable_inlay_hints":   zigPrefs.ZLS.InlayHints,
		}
		if zigPrefs.ExecutablePath != "" {
			zlsCfg["zig_exe_path"] = zigPrefs.ExecutablePath
		}
		if zigPrefs.ZLS.ZigLibPath != "" {
			zlsCfg["zig_lib_path"] = zigPrefs.ZLS.ZigLibPath
		}
		mergeInit(zlsCfg)
		out.Config = map[string]any{"zls": zlsCfg}

	case "roslyn", "omnisharp", "fsautocomplete":
		dotnetPrefs := w.effectiveDotnetSettings(root)
		dotnetCfg := map[string]any{
			"buildConfiguration": string(dotnetPrefs.BuildConfiguration),
			"restoreOnLoad":      dotnetPrefs.RestoreOnLoad,
		}
		if dotnetPrefs.CLIPath != "" {
			dotnetCfg["cliPath"] = dotnetPrefs.CLIPath
			out.Env = append(out.Env, "DOTNET_ROOT="+filepath.Dir(dotnetPrefs.CLIPath))
		}
		if dotnetPrefs.SDKVersion != "" {
			dotnetCfg["sdkVersion"] = dotnetPrefs.SDKVersion
		}
		cfg := map[string]any{
			"dotnet": dotnetCfg,
			"MsBuild": map[string]any{
				"Configuration": string(dotnetPrefs.BuildConfiguration),
			},
		}
		mergeInit(cfg)
		out.Config = cfg

	case "intelephense", "phpactor", "phpantom":
		phpPrefs := w.effectivePHPPreferences(root)
		envCfg := map[string]any{}
		if phpPrefs.LanguageLevel != "" {
			envCfg["phpVersion"] = phpPrefs.LanguageLevel
		}
		phpCfg := map[string]any{}
		if phpPrefs.InterpreterPath != "" {
			phpCfg["executablePath"] = phpPrefs.InterpreterPath
			phpCfg["bin"] = phpPrefs.InterpreterPath
		}
		if phpPrefs.ComposerPath != "" {
			phpCfg["composerPath"] = phpPrefs.ComposerPath
		}
		cfg := map[string]any{
			"intelephense": map[string]any{
				"environment": envCfg,
				"runtime":     phpPrefs.InterpreterPath,
			},
			"php": phpCfg,
		}
		mergeInit(cfg)
		out.Config = cfg

	case "ruby-lsp", "solargraph":
		rubyPrefs := w.effectiveRubyPreferences(root)
		rubyCfg := map[string]any{
			"useBundleExec": rubyPrefs.UseBundleExec,
		}
		if rubyPrefs.InterpreterPath != "" {
			rubyCfg["interpreterPath"] = rubyPrefs.InterpreterPath
			out.Env = prependPathEnv(out.Env, filepath.Dir(rubyPrefs.InterpreterPath))
		}
		if rubyPrefs.BundlerPath != "" {
			rubyCfg["bundlerPath"] = rubyPrefs.BundlerPath
		}
		if rubyPrefs.RuboCopPath != "" {
			rubyCfg["rubocopPath"] = rubyPrefs.RuboCopPath
		}
		cfg := map[string]any{"ruby": rubyCfg}
		mergeInit(cfg)
		out.Config = cfg

	case "clangd":
		cppPrefs := w.effectiveCppSettings(root)
		if cppPrefs.ClangdArgs != "" {
			if parsed, err := parseRunArguments(cppPrefs.ClangdArgs); err == nil {
				out.Args = append(out.Args, parsed...)
			}
		}
		compileCommandsDir := ""
		if cppPrefs.CompileCommandsDir != "" {
			compileCommandsDir = cppPrefs.CompileCommandsDir
			if !filepath.IsAbs(compileCommandsDir) {
				compileCommandsDir = filepath.Join(root, compileCommandsDir)
			}
		} else if tree.root != nil {
			cmakeDraft := w.cmakeSettingsDraft(root)
			profiles := cmakeDraft.Global
			if cmakeDraft.ProjectScope && cmakeDraft.ProjectOverride {
				profiles = cmakeDraft.Project
			}
			compileCommandsDir = tree.root.ResolveCompileCommandsDir(cppPrefs, profiles, 0)
		}
		if compileCommandsDir != "" {
			out.Args = append(out.Args, "--compile-commands-dir="+compileCommandsDir)
		}
		clangdInit := map[string]any{
			"clangdFileStatus": true,
		}
		if cppPrefs.FallbackFlags != "" {
			if flags, err := parseRunArguments(cppPrefs.FallbackFlags); err == nil && len(flags) > 0 {
				clangdInit["fallbackFlags"] = flags
			}
		}
		clangdCfg := map[string]any{
			"inlayHints": map[string]any{"enabled": cppPrefs.InlayHints},
		}
		mergeInit(clangdInit)
		out.Config = map[string]any{"clangd": clangdCfg}

	case "kotlin-language-server":
		ktPrefs := w.effectiveKotlinSettings(root)
		ktCfg := map[string]any{
			"inlayHints": map[string]any{
				"typeHints":      ktPrefs.InlayHints,
				"parameterHints": ktPrefs.InlayHints,
			},
		}
		if ktPrefs.JVMTarget != "" {
			ktCfg["compiler"] = map[string]any{"jvm": map[string]any{"target": ktPrefs.JVMTarget}}
		}
		if ktPrefs.ToolchainPath != "" {
			out.Env = append(out.Env, "KOTLIN_HOME="+ktPrefs.ToolchainPath)
			ktCfg["toolchainPath"] = ktPrefs.ToolchainPath
		}
		cfg := map[string]any{"kotlin": ktCfg}
		mergeInit(cfg)
		out.Config = cfg

	case "sourcekit-lsp":
		swiftPrefs := w.effectiveSwiftSettings(root)
		if swiftPrefs.BuildSystem != "" && swiftPrefs.BuildSystem != "auto" {
			out.Args = append(out.Args, "--default-workspace-type", swiftPrefs.BuildSystem)
		}
		swiftCfg := map[string]any{
			"buildSystem": swiftPrefs.BuildSystem,
			"inlayHints":  map[string]any{"enabled": swiftPrefs.InlayHints},
		}
		if swiftPrefs.ToolchainPath != "" {
			swiftCfg["toolchainPath"] = swiftPrefs.ToolchainPath
			out.Env = prependPathEnv(out.Env, swiftPrefs.ToolchainPath)
		}
		cfg := map[string]any{"swift": swiftCfg}
		mergeInit(cfg)
		out.Config = cfg

	case "vscode-json-language-server":
		if schemas := w.jsonLSPSchemaSettings(root); len(schemas) > 0 {
			cfg := map[string]any{
				"json": map[string]any{
					"schemas": schemas,
				},
			}
			mergeInit(cfg)
			out.Config = cfg
		}

	case "yaml-language-server":
		if schemas := w.yamlLSPSchemaSettings(root); len(schemas) > 0 {
			cfg := map[string]any{
				"yaml": map[string]any{
					"schemas": schemas,
				},
			}
			mergeInit(cfg)
			out.Config = cfg
		}
	}

	return out
}

// lookupConfigSection resolves dotted configuration sections (e.g. "rust-analyzer",
// "java.import.gradle", "python.analysis") inside a nested config map.
func lookupConfigSection(cfg map[string]any, section string) any {
	if len(cfg) == 0 {
		return nil
	}
	if section == "" {
		return cfg
	}
	if direct, ok := cfg[section]; ok {
		return direct
	}
	parts := strings.Split(section, ".")
	var cur any = cfg
	for _, part := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		next, exists := m[part]
		if !exists {
			return nil
		}
		cur = next
	}
	return cur
}

func hasDenoMarker(root string) bool {
	if root == "" {
		return false
	}
	for _, name := range []string{"deno.json", "deno.jsonc"} {
		if info, err := os.Stat(filepath.Join(root, name)); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

func findBinaryInToolchainDir(dir, binary string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	names := []string{binary}
	if runtime.GOOS == "windows" {
		names = []string{binary + ".exe", binary + ".cmd", binary}
	}
	for _, sub := range []string{"", "bin"} {
		for _, name := range names {
			cand := filepath.Join(dir, sub, name)
			if isExecutableBinary(cand) {
				return cand
			}
		}
	}
	return ""
}

func prependPathEnv(env []string, dir string) []string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return env
	}
	if info, err := os.Stat(filepath.Join(dir, "bin")); err == nil && info.IsDir() {
		dir = filepath.Join(dir, "bin")
	}
	cur := os.Getenv("PATH")
	if cur != "" {
		return append(env, "PATH="+dir+string(os.PathListSeparator)+cur)
	}
	return append(env, "PATH="+dir)
}

func boolToOnOff(v bool, onVal, offVal string) string {
	if v {
		return onVal
	}
	return offVal
}
