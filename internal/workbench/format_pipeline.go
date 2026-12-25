package workbench

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/gols"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	optimizeImportsID       = "code.optimizeImports"
	codeCleanupID           = "code.cleanup"
	pythonInsertDocstringID = "python.insertDocstringStub"
)

func pythonFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".py" || ext == ".pyi"
}

func (w *workbench) isFormatSupportedFile(tree *projectTree, tab *buffer) bool {
	if tab == nil {
		return false
	}
	path := tab.path.Get()
	lang := editorLanguage(tab.fileType)
	if goFile(path) || pythonFile(path) || lang == "python" || lang == "dart" || lang == "java" ||
		lang == "rust" || lang == "zig" || lang == "c" || lang == "cpp" || lang == "objective-c" ||
		lang == "objective-cpp" || lang == "swift" || lang == "kotlin" || lang == "csharp" ||
		lang == "fsharp" || lang == "php" || lang == "ruby" || workspace.IsJSWebFormatLanguage(lang) ||
		w.hasPluginFormattingProviders(tab.fileType) {
		return true
	}
	return w.usesUnifiedLSP(tree, tab)
}

func (w *workbench) formatActions(editableRequired func(locales.Messages) string) actionCatalog {
	formatReason := func(tr locales.Messages) string {
		if why := editableRequired(tr); why != "" {
			return why
		}
		if !w.isFormatSupportedFile(w.project.Get(), w.active.Get()) {
			return tr.RequiresFormatFile()
		}
		return ""
	}
	pythonReason := func(tr locales.Messages) string {
		if why := editableRequired(tr); why != "" {
			return why
		}
		tab := w.active.Get()
		if !pythonFile(tab.path.Get()) && editorLanguage(tab.fileType) != "python" {
			return tr.RequiresPythonFile()
		}
		return ""
	}
	return actionCatalog{
		{
			id: optimizeImportsID, label: locales.Messages.CodeOptimizeImports, menu: locales.Messages.CodeMenu,
			shortcut: "ctrl+alt+o", keyWhen: core.KeyAlways, editorOnly: true,
			reason: formatReason, run: w.optimizeImportsActive,
		},
		{
			id: codeCleanupID, label: locales.Messages.CodeCleanup, menu: locales.Messages.CodeMenu,
			keyWhen: core.KeyAlways, editorOnly: true,
			reason: formatReason, run: w.codeCleanupActive,
		},
		{
			id: pythonInsertDocstringID, label: locales.Messages.PythonInsertDocstringStub, menu: locales.Messages.CodeMenu,
			keyWhen: core.KeyAlways, editorOnly: true,
			reason: pythonReason, run: w.insertPythonDocstringStubActive,
		},
	}
}

func (w *workbench) resolvePythonToolExecutable(root, toolID, source, customPath string) string {
	source = normalizePythonToolSource(source)
	customPath = cleanOptionalPath(customPath)
	spec, ok := toolchain.LookupSpec(toolID)
	if !ok {
		spec = toolchain.ToolSpec{
			ID:         toolID,
			Name:       toolID,
			BinaryName: toolID,
			ProjectEnvRelPaths: []string{
				".venv/bin", ".venv/Scripts", "venv/bin", "venv/Scripts",
			},
		}
	}

	if source == pythonToolSourceCustom {
		if customPath != "" && isExecutableBinary(customPath) {
			return customPath
		}
		return ""
	}

	// Check active Python interpreter's bin directory for project-env and auto modes.
	checkInterpreterBin := func() string {
		if root == "" {
			return ""
		}
		interp := w.effectivePythonInterpreter(root)
		if interp.Path == "" {
			return ""
		}
		binName := spec.BinaryName
		if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(binName), ".exe") {
			binName += ".exe"
		}
		cand := filepath.Join(filepath.Dir(interp.Path), binName)
		if isExecutableBinary(cand) {
			return cand
		}
		return ""
	}

	if source == pythonToolSourceProjectEnv {
		if p := checkInterpreterBin(); p != "" {
			return p
		}
		for _, rel := range spec.ProjectEnvRelPaths {
			binName := spec.BinaryName
			if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(binName), ".exe") {
				binName += ".exe"
			}
			cand := filepath.Join(root, filepath.FromSlash(rel), binName)
			if isExecutableBinary(cand) {
				return cand
			}
		}
		return ""
	}

	opts := toolchain.ResolveOptions{
		ProjectRoot: root,
		Mode:        toolchain.ModeAuto,
	}
	if source == pythonToolSourceManaged {
		opts.Mode = toolchain.ModeManagedOnly
	}
	if source == pythonToolSourceAuto {
		if p := checkInterpreterBin(); p != "" {
			return p
		}
	}
	res := w.toolchainManager().Resolve(spec, opts)
	if res.Found {
		return res.Path
	}
	return ""
}

func isExecutableBinary(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode()&0o111 != 0
}

func (w *workbench) buildFormatOptions(tree *projectTree, path, language string, codeStyle codeStylePreferences, ruffPrefs pythonRuffPreferences, blackPrefs pythonBlackPreferences) workspace.FormatOptions {
	langStyle := codeStyle.language(language)
	opts := workspace.FormatOptions{
		TabSize:      langStyle.TabSize,
		InsertSpaces: !langStyle.UseTab,
		LineLength:   langStyle.HardWrapAt,
	}
	if language == "python" && blackPrefs.LineLength > 0 {
		opts.LineLength = blackPrefs.LineLength
	}
	if tree != nil && codeStyle.General.EditorConfig && filepath.IsLocal(path) {
		ec := tree.root.EditorConfigFormatSettings(path)
		if ec.HasIndentStyle {
			opts.InsertSpaces = !ec.UseTabs
		}
		if ec.IndentSize > 0 {
			opts.TabSize = ec.IndentSize
		} else if ec.TabWidth > 0 {
			opts.TabSize = ec.TabWidth
		}
		if ec.MaxLineLength > 0 {
			opts.LineLength = ec.MaxLineLength
		}
		if ec.HasTrimTrailingWhitespace {
			opts.TrimTrailingWhitespace = ec.TrimTrailingWhitespace
		}
		if ec.HasInsertFinalNewline {
			opts.InsertFinalNewline = ec.InsertFinalNewline
		}
	}
	if language == "python" {
		if cfg := strings.TrimSpace(ruffPrefs.ConfigPath); cfg != "" {
			if tree != nil && !filepath.IsAbs(cfg) {
				cfg = filepath.Join(tree.root.Path, cfg)
			}
			opts.ConfigPath = cfg
		}
		if extra := strings.TrimSpace(blackPrefs.ExtraArgs); extra != "" {
			if parsed, err := parseRunArguments(extra); err == nil {
				opts.ExtraArgs = parsed
			}
		}
	}
	if opts.TabSize <= 0 {
		opts.TabSize = 4
	}
	return opts
}

func (w *workbench) pythonFormatPlan(tree *projectTree, path string, action workspace.FormatActionKind, onSave bool) workspace.FormatPlan {
	root := ""
	trusted := false
	if tree != nil {
		root = tree.root.Path
		trusted = tree.trusted.Get()
	}
	globalCS := cloneCodeStyle(w.codeStylePreferences.Get())
	globalPref := globalCS.language("python").Formatter
	projectPref := ""
	if root != "" {
		if projCS, ok := w.codeStyleProjects.Get()[root]; ok {
			projectPref = cloneCodeStyle(projCS).language("python").Formatter
		}
	}

	ruffPrefs := w.effectivePythonRuffPreferences(root)
	blackPrefs := w.effectivePythonBlackPreferences(root)

	// Determine whether the user explicitly disabled Black at project scope.
	blackExplicitlyDisabledInProject := false
	if root != "" {
		if ov, ok := w.pythonBlack.Get().Projects[root]; ok {
			if raw, hasEnabled := ov["enabled"]; hasEnabled && strings.TrimSpace(string(raw)) == "false" {
				blackExplicitlyDisabledInProject = true
			}
		}
	}

	blackEnabled := blackPrefs.Enabled
	blackForAction := blackPrefs.UseOnReformat
	if onSave {
		blackForAction = blackPrefs.UseOnSave || (w.effectiveSaveActionValues(root).Reformat && blackPrefs.UseOnReformat)
	}
	if !blackEnabled && !blackExplicitlyDisabledInProject {
		if detected, _ := workspace.DetectPythonProjectFormatter(root); detected == workspace.FormatProviderBlack {
			blackEnabled = true
		}
		if strings.EqualFold(projectPref, workspace.FormatProviderBlack) || strings.EqualFold(globalPref, workspace.FormatProviderBlack) {
			blackEnabled = true
		}
	}

	var activeLSP []string
	if tree != nil && tree.lsp != nil && trusted {
		var needCap lsp.Capability
		switch action {
		case workspace.FormatActionRangeReformat:
			needCap = lsp.CapRangeFormatting
		case workspace.FormatActionOrganizeImports, workspace.FormatActionCleanup:
			needCap = lsp.CapCodeAction
		default:
			needCap = lsp.CapFormatting
		}
		uri := w.lspDocumentURI(tree, path)
		activeLSP = tree.lsp.router.ActiveServerIDs("python", uri, needCap)
		// Also include resolvable LSPs from current selection plan so on-demand sessions start.
		plan := w.selectLSPForFile(tree, "python", path)
		for _, entry := range plan.ActiveServers() {
			if !entry.Missing && !entry.Disabled && entry.Resolution.Path != "" && entry.Spec.Capabilities.Permits(needCap) {
				if !slices.Contains(activeLSP, entry.Spec.ID) {
					activeLSP = append(activeLSP, entry.Spec.ID)
				}
			}
		}
	}

	ruffCLI := w.resolvePythonToolExecutable(root, "ruff", ruffPrefs.Source, ruffPrefs.ExecutablePath)
	blackCLI := w.resolvePythonToolExecutable(root, "black", blackPrefs.Source, blackPrefs.ExecutablePath)

	return workspace.ResolvePythonFormatPlan(workspace.FormatResolutionInput{
		LanguageID:        "python",
		ProjectRoot:       root,
		FilePath:          path,
		Action:            action,
		Trusted:           trusted,
		ProjectPreference: projectPref,
		GlobalPreference:  globalPref,
		RuffEnabled:       ruffPrefs.Enabled,
		RuffFormat:        ruffPrefs.Format,
		RuffOrganize:      ruffPrefs.OrganizeImports,
		RuffLint:          ruffPrefs.Lint,
		BlackEnabled:      blackEnabled,
		BlackForAction:    blackForAction,
		ActiveLSPServers:  activeLSP,
		RuffCLIPath:       ruffCLI,
		BlackCLIPath:      blackCLI,
	})
}

// formatExecutionContext snapshots UI-thread language formatter settings so
// background FormatProvider execution never touches reactive signals off-thread.
type formatExecutionContext struct {
	GoStrict         bool
	JSFormatters     workspace.JSFormattersSettings
	JavaOptions      workspace.JavaFormatOptions
	ClangFormatStyle string
	KotlinKtfmtStyle string
	OnSave           bool
}

func (w *workbench) snapshotFormatExecutionContext(root string, onSave bool) formatExecutionContext {
	return formatExecutionContext{
		GoStrict:         w.goFormatterStrict(),
		JSFormatters:     w.effectiveJSFormattersPreferences(root),
		JavaOptions:      w.effectiveJavaFormatOptions(root),
		ClangFormatStyle: w.effectiveCppSettings(root).ClangFormatStyle,
		KotlinKtfmtStyle: w.effectiveKotlinSettings(root).KtfmtStyle,
		OnSave:           onSave,
	}
}

func (w *workbench) resolveToolBinary(root, toolID, customPath string) string {
	customPath = cleanOptionalPath(customPath)
	spec, ok := toolchain.LookupSpec(toolID)
	if !ok {
		spec = toolchain.ToolSpec{ID: toolID, Name: toolID, BinaryName: toolID}
	}
	opts := toolchain.ResolveOptions{
		ProjectRoot: root,
		Mode:        toolchain.ModeAuto,
	}
	if customPath != "" {
		opts.Mode = toolchain.ModeCustom
		opts.ProjectCustomPath = customPath
	}
	res := w.toolchainManager().Resolve(spec, opts)
	if res.Found {
		return res.Path
	}
	if customPath != "" && isExecutableBinary(customPath) {
		return customPath
	}
	return ""
}

func (w *workbench) activeLSPServersForFormat(tree *projectTree, language, path string, action workspace.FormatActionKind) []string {
	if tree == nil || tree.lsp == nil || !tree.trusted.Get() || isDedicatedLSPFileType(language) {
		return nil
	}
	var needCap lsp.Capability
	switch action {
	case workspace.FormatActionRangeReformat:
		needCap = lsp.CapRangeFormatting
	case workspace.FormatActionOrganizeImports, workspace.FormatActionCleanup:
		needCap = lsp.CapCodeAction
	default:
		needCap = lsp.CapFormatting
	}
	uri := w.lspDocumentURI(tree, path)
	jsBiomeCLIEnabled := workspace.IsJSWebFormatLanguage(language) &&
		w.effectiveJSFormattersPreferences(tree.root.Path).Biome.Mode != workspace.JSFormatterDisabled
	isBiomeLSPRunning := func() bool {
		sess := tree.lsp.router.Session(workspace.FormatProviderBiome)
		if sess == nil {
			return false
		}
		st, _ := sess.State()
		return st == lsp.StateRunning
	}
	var activeLSP []string
	for _, id := range tree.lsp.router.ActiveServerIDs(language, uri, needCap) {
		if id == workspace.FormatProviderBiome && jsBiomeCLIEnabled && !isBiomeLSPRunning() {
			continue
		}
		activeLSP = append(activeLSP, id)
	}
	plan := w.selectLSPForFile(tree, language, path)
	for _, entry := range plan.ActiveServers() {
		if entry.Missing || entry.Disabled || entry.Resolution.Path == "" || !entry.Spec.Capabilities.Permits(needCap) {
			continue
		}
		// Only prefer Biome LSP over configured Biome CLI if the LSP session is already running.
		if entry.Spec.ID == workspace.FormatProviderBiome && jsBiomeCLIEnabled && !isBiomeLSPRunning() {
			continue
		}
		if !slices.Contains(activeLSP, entry.Spec.ID) {
			activeLSP = append(activeLSP, entry.Spec.ID)
		}
	}
	return activeLSP
}

func (w *workbench) formatPlanForLanguage(tree *projectTree, language, path string, action workspace.FormatActionKind, onSave bool) workspace.FormatPlan {
	if language == "python" {
		return w.pythonFormatPlan(tree, path, action, onSave)
	}
	root := ""
	trusted := false
	if tree != nil {
		root = tree.root.Path
		trusted = tree.trusted.Get()
	}
	globalCS := cloneCodeStyle(w.codeStylePreferences.Get())
	globalPref := globalCS.language(language).Formatter
	projectPref := ""
	if root != "" {
		if projCS, ok := w.codeStyleProjects.Get()[root]; ok {
			projectPref = cloneCodeStyle(projCS).language(language).Formatter
		}
	}

	in := workspace.LanguageFormatResolutionInput{
		LanguageID:        language,
		ProjectRoot:       root,
		FilePath:          path,
		Action:            action,
		OnSave:            onSave,
		Trusted:           trusted,
		ProjectPreference: projectPref,
		GlobalPreference:  globalPref,
		ActiveLSPServers:  w.activeLSPServersForFormat(tree, language, path, action),
		JSFormatters:      w.effectiveJSFormattersPreferences(root),
		JavaOptions:       w.effectiveJavaFormatOptions(root),
		KotlinSettings:    w.effectiveKotlinSettings(root),
	}

	switch language {
	case "java":
		in.GoogleJavaPath = w.resolveToolBinary(root, "google-java-format", in.JavaOptions.ExternalFormatterPath)
	case "rust":
		rustPrefs := w.effectiveRustSettings(root)
		custom := ""
		if rustPrefs.ToolchainLocation != "" {
			custom = findBinaryInToolchainDir(rustPrefs.ToolchainLocation, "rustfmt")
		}
		in.RustfmtPath = w.resolveToolBinary(root, "rustfmt", custom)
	case "zig":
		zigPrefs := w.effectiveZigSettings(root)
		in.ZigPath = w.resolveToolBinary(root, "zig", zigPrefs.ExecutablePath)
	case "dart":
		dartPrefs := w.effectiveFlutterDartPreferences(root)
		custom := ""
		if dartPrefs.FlutterSDKPath != "" || dartPrefs.DartSDKPath != "" {
			custom = workspace.ResolveDartExecutable(root, dartPrefs.FlutterSDKPath, dartPrefs.DartSDKPath)
		}
		in.DartPath = w.resolveToolBinary(root, "dart-language-server", custom)
	case "c", "cpp", "objective-c", "objective-cpp", "arduino":
		cppPrefs := w.effectiveCppSettings(root)
		in.ClangFormatStyle = cppPrefs.ClangFormatStyle
		in.ClangFormatPath = w.resolveToolBinary(root, "clang-format", cppPrefs.ClangFormatPath)
	case "swift":
		swiftPrefs := w.effectiveSwiftSettings(root)
		custom := swiftPrefs.SwiftFormatPath
		if custom == "" && swiftPrefs.ToolchainPath != "" {
			custom = workspace.ResolveSwiftFormatExecutable(swiftPrefs)
		}
		in.SwiftFormatPath = w.resolveToolBinary(root, "swift-format", custom)
	case "kotlin":
		ktPrefs := in.KotlinSettings
		if ktPrefs.FormatterPath != "" {
			base := strings.ToLower(filepath.Base(ktPrefs.FormatterPath))
			if ktPrefs.FormatterEngine == "ktlint" || strings.Contains(base, "ktlint") {
				in.KotlinFmtKind = workspace.FormatProviderKtlint
				in.KotlinFmtPath = w.resolveToolBinary(root, "ktlint", ktPrefs.FormatterPath)
			} else {
				in.KotlinFmtKind = workspace.FormatProviderKtfmt
				in.KotlinFmtPath = w.resolveToolBinary(root, "ktfmt", ktPrefs.FormatterPath)
			}
		} else {
			order := []string{workspace.FormatProviderKtfmt, workspace.FormatProviderKtlint}
			if ktPrefs.FormatterEngine == "ktlint" {
				order = []string{workspace.FormatProviderKtlint}
			} else if ktPrefs.FormatterEngine == "ktfmt" {
				order = []string{workspace.FormatProviderKtfmt}
			}
			for _, cand := range order {
				if p := w.resolveToolBinary(root, cand, ""); p != "" {
					in.KotlinFmtKind = cand
					in.KotlinFmtPath = p
					break
				}
			}
		}
	case "csharp", "fsharp":
		dotnetPrefs := w.effectiveDotnetSettings(root)
		in.DotnetPath = w.resolveToolBinary(root, "dotnet", dotnetPrefs.CLIPath)
		if in.LanguageID == "csharp" {
			in.CSharpierPath = w.resolveToolBinary(root, "csharpier", "")
		}
	case "php":
		in.PintPath = w.resolveToolBinary(root, "pint", "")
		in.PHPCSFixerPath = w.resolveToolBinary(root, "php-cs-fixer", "")
	case "ruby":
		rubyPrefs := w.effectiveRubyPreferences(root)
		in.RuboCopPath = w.resolveToolBinary(root, "rubocop", rubyPrefs.RuboCopPath)
	}

	return workspace.ResolveLanguageFormatPlan(in)
}

func (w *workbench) executeFormatPlan(ctx context.Context, tree *projectTree, plan workspace.FormatPlan, req workspace.FormatRequest, fctx formatExecutionContext, uri string, revision uint64, snaps []lspDocSnapshot) (workspace.FormatResult, error) {
	if !req.Trusted {
		return workspace.FormatResult{}, workspace.ErrRestricted
	}
	steps := plan.Steps()
	if len(steps) == 0 {
		return workspace.FormatResult{Text: req.Text}, nil
	}
	trigger := workspace.JSFormatTriggerReformat
	if fctx.OnSave {
		trigger = workspace.JSFormatTriggerSave
	}
	var lastErr error
	for _, step := range steps {
		switch step.Backend {
		case workspace.FormatBackendLSP:
			if tree == nil || tree.lsp == nil {
				continue
			}
			res, err := executeLSPFormatStep(ctx, tree.lsp.router, step, req, uri, revision, snaps)
			if err == nil {
				return res, nil
			}
			lastErr = err

		case workspace.FormatBackendInProcess:
			switch step.ProviderID {
			case workspace.FormatProviderGofmt, workspace.FormatProviderGofumpt:
				prov := workspace.GoFormatProvider{Strict: fctx.GoStrict}
				res, err := prov.Format(ctx, req)
				if err == nil {
					return res, nil
				}
				lastErr = err
			case workspace.FormatProviderJavaBuiltin:
				out := workspace.FormatJavaBuiltin(req.Text, req.Action, fctx.JavaOptions)
				return workspace.FormatResult{
					Text:       out,
					Changed:    out != req.Text,
					ProviderID: workspace.FormatProviderJavaBuiltin,
					Backend:    workspace.FormatBackendInProcess,
					Reason:     step.Reason,
				}, nil
			}

		case workspace.FormatBackendCLI:
			var res workspace.FormatResult
			var err error
			switch step.ProviderID {
			case workspace.FormatProviderRuff:
				res, err = workspace.RunRuffCLI(ctx, step.CLIPath, req)
			case workspace.FormatProviderBlack:
				res, err = workspace.RunBlackCLI(ctx, step.CLIPath, req)
			case workspace.FormatProviderBiome:
				if tree == nil || tree.root == nil {
					continue
				}
				biomeCfg := fctx.JSFormatters.Biome
				if req.Action == workspace.FormatActionOrganizeImports {
					biomeCfg.OrganizeImports = true
					biomeCfg.FormatOnAction = false
				} else if req.Action == workspace.FormatActionCleanup {
					biomeCfg.OrganizeImports = true
				}
				jsRes, jsErr := tree.root.FormatWithBiome(ctx, biomeCfg, workspace.JSFormatRequest{
					RelativePath: req.FilePath, Content: req.Text, Trigger: trigger,
				})
				if jsErr == nil && !jsRes.Skipped {
					return workspace.FormatResult{
						Text: jsRes.Formatted, Changed: jsRes.Changed,
						ProviderID: workspace.FormatProviderBiome, Backend: workspace.FormatBackendCLI, Reason: step.Reason,
					}, nil
				}
				err = jsErr
			case workspace.FormatProviderDprint:
				if tree == nil || tree.root == nil {
					continue
				}
				jsRes, jsErr := tree.root.FormatWithDprint(ctx, fctx.JSFormatters.Dprint, workspace.JSFormatRequest{
					RelativePath: req.FilePath, Content: req.Text, Trigger: trigger,
				})
				if jsErr == nil && !jsRes.Skipped {
					return workspace.FormatResult{
						Text: jsRes.Formatted, Changed: jsRes.Changed,
						ProviderID: workspace.FormatProviderDprint, Backend: workspace.FormatBackendCLI, Reason: step.Reason,
					}, nil
				}
				err = jsErr
			case workspace.FormatProviderOxfmt:
				if tree == nil || tree.root == nil {
					continue
				}
				jsRes, jsErr := tree.root.FormatWithOxfmt(ctx, fctx.JSFormatters.Oxfmt, workspace.JSFormatRequest{
					RelativePath: req.FilePath, Content: req.Text, Trigger: trigger,
				})
				if jsErr == nil && !jsRes.Skipped {
					return workspace.FormatResult{
						Text: jsRes.Formatted, Changed: jsRes.Changed,
						ProviderID: workspace.FormatProviderOxfmt, Backend: workspace.FormatBackendCLI, Reason: step.Reason,
					}, nil
				}
				err = jsErr
			case workspace.FormatProviderPrettier:
				if tree == nil || tree.root == nil {
					continue
				}
				jsRes, jsErr := tree.root.FormatWithPrettier(ctx, fctx.JSFormatters.Prettier, workspace.JSFormatRequest{
					RelativePath: req.FilePath, Content: req.Text, Trigger: trigger,
				})
				if jsErr == nil && !jsRes.Skipped {
					return workspace.FormatResult{
						Text: jsRes.Formatted, Changed: jsRes.Changed,
						ProviderID: workspace.FormatProviderPrettier, Backend: workspace.FormatBackendCLI, Reason: step.Reason,
					}, nil
				}
				err = jsErr
			case workspace.FormatProviderGoogleJavaFormat:
				if tree == nil || tree.root == nil {
					continue
				}
				javaOpts := fctx.JavaOptions
				if step.CLIPath != "" {
					javaOpts.ExternalFormatterPath = step.CLIPath
				}
				out, jErr := tree.root.FormatJavaExternal(ctx, javaOpts, req.Text)
				if jErr == nil {
					return workspace.FormatResult{
						Text: out, Changed: out != req.Text,
						ProviderID: workspace.FormatProviderGoogleJavaFormat, Backend: workspace.FormatBackendCLI, Reason: step.Reason,
					}, nil
				}
				err = jErr
			case workspace.FormatProviderRustfmt:
				res, err = workspace.RunRustfmtCLI(ctx, step.CLIPath, req)
			case workspace.FormatProviderZigFmt:
				res, err = workspace.RunZigFmtCLI(ctx, step.CLIPath, req)
			case workspace.FormatProviderDartFormat:
				res, err = workspace.RunDartFormatCLI(ctx, step.CLIPath, req)
			case workspace.FormatProviderClangFormat:
				res, err = workspace.RunClangFormatCLI(ctx, step.CLIPath, fctx.ClangFormatStyle, req)
			case workspace.FormatProviderSwiftFormat:
				res, err = workspace.RunSwiftFormatCLI(ctx, step.CLIPath, req)
			case workspace.FormatProviderKtfmt:
				res, err = workspace.RunKtfmtCLI(ctx, step.CLIPath, fctx.KotlinKtfmtStyle, req)
			case workspace.FormatProviderKtlint:
				res, err = workspace.RunKtlintCLI(ctx, step.CLIPath, req)
			case workspace.FormatProviderCSharpier:
				res, err = workspace.RunCSharpierCLI(ctx, step.CLIPath, req)
			case workspace.FormatProviderDotnetFormat:
				res, err = workspace.RunDotnetFormatCLI(ctx, step.CLIPath, req)
			case workspace.FormatProviderPHPCSFixer:
				res, err = workspace.RunPHPCSFixerCLI(ctx, step.CLIPath, req)
			case workspace.FormatProviderPint:
				res, err = workspace.RunPintCLI(ctx, step.CLIPath, req)
			case workspace.FormatProviderRuboCop:
				res, err = workspace.RunRuboCopCLI(ctx, step.CLIPath, req)
			default:
				continue
			}
			if err == nil {
				return res, nil
			}
			lastErr = err
		}
	}
	if lastErr != nil {
		return workspace.FormatResult{Text: req.Text}, lastErr
	}
	return workspace.FormatResult{Text: req.Text}, nil
}

func executeLSPFormatStep(ctx context.Context, router *lsp.Router, step workspace.FormatPlanStep, req workspace.FormatRequest, uri string, revision uint64, snaps []lspDocSnapshot) (workspace.FormatResult, error) {
	// Ensure the server has the exact current buffer text before requesting edits.
	synced := false
	for i := range snaps {
		if snaps[i].uri == uri {
			snaps[i].text = req.Text
			snaps[i].revision = revision
			synced = true
		}
	}
	if !synced {
		snaps = append(snaps, lspDocSnapshot{
			uri: uri, path: req.FilePath, languageID: req.LanguageID, revision: revision, text: req.Text,
		})
	}
	if err := syncLSPSnapshots(ctx, router, snaps); err != nil {
		return workspace.FormatResult{}, err
	}

	lspOpts := lsp.FormattingOptions{
		TabSize:                req.Options.TabSize,
		InsertSpaces:           req.Options.InsertSpaces,
		TrimTrailingWhitespace: req.Options.TrimTrailingWhitespace,
		InsertFinalNewline:     req.Options.InsertFinalNewline,
	}

	switch req.Action {
	case workspace.FormatActionRangeReformat:
		if req.Range == nil {
			return workspace.FormatResult{}, errors.New("range formatting requires a selection range")
		}
		r := lsp.Range{
			Start: lsp.Position{Line: req.Range.StartLine, Character: req.Range.StartCol},
			End:   lsp.Position{Line: req.Range.EndLine, Character: req.Range.EndCol},
		}
		edits, serverID, err := router.RangeFormattingWithPreferred(ctx, uri, req.LanguageID, revision, step.LSPServer, r, lspOpts)
		if err != nil {
			return workspace.FormatResult{}, err
		}
		changed, err := lsp.ApplyTextEdits(req.Text, edits, lsp.EncodingUTF16)
		if err != nil {
			return workspace.FormatResult{}, err
		}
		return workspace.FormatResult{
			Text:       changed,
			Changed:    changed != req.Text,
			ProviderID: serverID,
			Backend:    workspace.FormatBackendLSP,
			Reason:     step.Reason,
		}, nil

	case workspace.FormatActionOrganizeImports, workspace.FormatActionCleanup:
		kinds := []string{"source.organizeImports", "source.organizeImports.ruff"}
		if req.Action == workspace.FormatActionCleanup {
			kinds = []string{"source.fixAll", "source.fixAll.ruff"}
		}
		actions, err := router.CodeActionWithKinds(ctx, uri, req.LanguageID, revision, lspFullDocumentRange(req.Text), nil, kinds)
		if err != nil {
			return workspace.FormatResult{}, err
		}
		text := req.Text
		applied := false
		for _, act := range actions {
			if step.LSPServer != "" && act.ServerID != "" && act.ServerID != step.LSPServer {
				continue
			}
			if !matchesSourceActionKind(act.Kind, kinds) || act.Edit == nil {
				continue
			}
			edits := editsForDocumentURI(act.Edit, uri)
			if len(edits) == 0 {
				continue
			}
			next, applyErr := lsp.ApplyTextEdits(text, edits, lsp.EncodingUTF16)
			if applyErr == nil {
				text = next
				applied = true
				break
			}
		}
		if !applied {
			// Also accept matching actions from any server if preferred server returned none.
			for _, act := range actions {
				if !matchesSourceActionKind(act.Kind, kinds) || act.Edit == nil {
					continue
				}
				edits := editsForDocumentURI(act.Edit, uri)
				if len(edits) == 0 {
					continue
				}
				next, applyErr := lsp.ApplyTextEdits(text, edits, lsp.EncodingUTF16)
				if applyErr == nil {
					text = next
					applied = true
					break
				}
			}
		}
		if !applied && len(actions) == 0 {
			// If the server doesn't advertise any source actions of this kind, return cleanly
			// so CLI fallback can run if needed only when unsupported; if server responded []
			// it means nothing to fix.
			return workspace.FormatResult{
				Text:       text,
				Changed:    false,
				ProviderID: step.ProviderID,
				Backend:    workspace.FormatBackendLSP,
				Reason:     step.Reason,
			}, nil
		}
		return workspace.FormatResult{
			Text:       text,
			Changed:    text != req.Text,
			ProviderID: step.ProviderID,
			Backend:    workspace.FormatBackendLSP,
			Reason:     step.Reason,
		}, nil

	default:
		edits, serverID, err := router.FormattingWithPreferred(ctx, uri, req.LanguageID, revision, step.LSPServer, lspOpts)
		if err != nil {
			return workspace.FormatResult{}, err
		}
		changed, err := lsp.ApplyTextEdits(req.Text, edits, lsp.EncodingUTF16)
		if err != nil {
			return workspace.FormatResult{}, err
		}
		return workspace.FormatResult{
			Text:       changed,
			Changed:    changed != req.Text,
			ProviderID: serverID,
			Backend:    workspace.FormatBackendLSP,
			Reason:     step.Reason,
		}, nil
	}
}

func lspFullDocumentRange(text string) lsp.Range {
	end := lsp.OffsetToPosition(text, len(text), lsp.EncodingUTF16)
	return lsp.Range{
		Start: lsp.Position{Line: 0, Character: 0},
		End:   end,
	}
}

func matchesSourceActionKind(kind string, wanted []string) bool {
	if kind == "" {
		return true
	}
	for _, w := range wanted {
		if kind == w || strings.HasPrefix(kind, w+".") {
			return true
		}
	}
	return false
}

func editsForDocumentURI(edit *lsp.WorkspaceEdit, targetURI string) []lsp.TextEdit {
	if edit == nil {
		return nil
	}
	all := edit.AllChanges()
	if edits, ok := all[targetURI]; ok {
		return edits
	}
	targetPath, okTarget := lsp.LocalPathFromURI(targetURI)
	for uri, edits := range all {
		if okTarget {
			if p, ok := lsp.LocalPathFromURI(uri); ok && filepath.Clean(p) == filepath.Clean(targetPath) {
				return edits
			}
		}
	}
	return nil
}

// --- Actions on Save integration (Language-neutral FormatProvider Pipeline) ---

func (w *workbench) prepareFormatSavePipeline(tree *projectTree, b *buffer, values saveActionValues, codeStyle codeStylePreferences) func(string) string {
	if tree == nil || b == nil || b.disk == nil || b.isReadOnly() || b.input != nil || !tree.trusted.Get() || tree.tools == nil {
		return nil
	}
	path := b.path.Get()
	rawLang := b.fileType
	language := editorLanguage(rawLang)
	if !w.isFormatSupportedFile(tree, b) {
		return nil
	}
	if !codeStylePathAllowed(path, codeStyle.Formatter) {
		return nil
	}

	root := tree.root.Path
	ruffPrefs := w.effectivePythonRuffPreferences(root)
	blackPrefs := w.effectivePythonBlackPreferences(root)
	jsFmtPrefs := w.effectiveJSFormattersPreferences(root)

	wantOrganize := values.OrganizeImports
	wantCleanup := values.Cleanup
	wantReformat := values.Reformat
	if language == "python" {
		if ruffPrefs.Enabled && ruffPrefs.FixOnSave {
			wantCleanup = true
		}
		if blackPrefs.Enabled && blackPrefs.UseOnSave {
			wantReformat = true
		}
	} else if workspace.IsJSWebFormatLanguage(language) {
		if jsFmtPrefs.Biome.Mode != workspace.JSFormatterDisabled && jsFmtPrefs.Biome.RunOnSave &&
			workspace.MatchJSFormatterGlob(jsFmtPrefs.Biome.FileGlob, path) {
			if jsFmtPrefs.Biome.OrganizeImports {
				wantOrganize = true
			}
			if jsFmtPrefs.Biome.FormatOnAction {
				wantReformat = true
			}
		}
		if jsFmtPrefs.Dprint.Mode != workspace.JSFormatterDisabled && jsFmtPrefs.Dprint.RunOnSave &&
			workspace.MatchJSFormatterGlob(jsFmtPrefs.Dprint.FileGlob, path) {
			wantReformat = true
		}
		if jsFmtPrefs.Oxfmt.Mode != workspace.JSFormatterDisabled && jsFmtPrefs.Oxfmt.RunOnSave &&
			workspace.MatchJSFormatterGlob(jsFmtPrefs.Oxfmt.FileGlob, path) {
			wantReformat = true
		}
		if jsFmtPrefs.Prettier.Mode != workspace.JSFormatterDisabled && jsFmtPrefs.Prettier.RunOnSave &&
			workspace.MatchJSFormatterGlob(jsFmtPrefs.Prettier.FileGlob, path) {
			wantReformat = true
		}
	}
	if !wantOrganize && !wantCleanup && !wantReformat {
		return nil
	}

	// Ensure active LSP sessions are reconciled on the UI thread before handing off.
	if w.usesUnifiedLSP(tree, b) {
		plan := w.selectLSPForFile(tree, b.fileType, path)
		w.reconcileLSPSessions(tree, plan)
	}

	opts := w.buildFormatOptions(tree, path, language, codeStyle, ruffPrefs, blackPrefs)
	fctx := w.snapshotFormatExecutionContext(root, true)
	uri := w.lspDocumentURI(tree, path)
	version := b.version.Get()
	snaps := w.lspSnapshotsForLanguage(tree, b.fileType)
	owner := tree.tools

	var organizePlan, cleanupPlan, reformatPlan workspace.FormatPlan
	var pluginFormatters []pluginFormattingProvider
	if wantOrganize {
		organizePlan = w.formatPlanForLanguage(tree, language, path, workspace.FormatActionOrganizeImports, true)
	}
	if wantCleanup {
		cleanupPlan = w.formatPlanForLanguage(tree, language, path, workspace.FormatActionCleanup, true)
	}
	if wantReformat {
		pluginFormatters = w.matchingPluginFormattingProviders(rawLang)
		reformatPlan = w.formatPlanForLanguage(tree, language, path, workspace.FormatActionReformat, true)
	}

	return func(text string) string {
		ctx, cancel := context.WithTimeout(owner, 8*time.Second)
		defer cancel()
		current := text

		runStep := func(action workspace.FormatActionKind, plan workspace.FormatPlan) {
			if len(plan.Steps()) == 0 {
				return
			}
			req := workspace.FormatRequest{
				LanguageID:  language,
				ProjectRoot: root,
				FilePath:    path,
				Text:        current,
				Action:      action,
				Trusted:     true,
				Options:     opts,
			}
			res, err := w.executeFormatPlan(ctx, tree, plan, req, fctx, uri, version, slices.Clone(snaps))
			if err == nil && res.Changed {
				current = res.Text
			}
		}

		if wantOrganize {
			runStep(workspace.FormatActionOrganizeImports, organizePlan)
		}
		if wantCleanup {
			runStep(workspace.FormatActionCleanup, cleanupPlan)
		}
		if wantReformat && !formatterMarkersDisable(current, codeStyle.Formatter) {
			handledByPlugin := false
			if len(pluginFormatters) > 0 {
				stale := func() bool {
					return owner.Err() != nil || w.disposed || w.project.Get() != tree || b.isReadOnly() || b.version.Get() != version
				}
				fmtReq := pluginapi.FormattingProviderRequest{
					Path:         filepath.ToSlash(path),
					LanguageID:   rawLang,
					Version:      version,
					Text:         current,
					TabSize:      opts.TabSize,
					InsertSpaces: opts.InsertSpaces,
				}
				_, after, handled, err := invokePluginFormattingProviders(ctx, w.cx, false, stale, pluginFormatters, fmtReq)
				if handled {
					handledByPlugin = true
					if err == nil {
						current = after
					}
				}
			}
			if !handledByPlugin {
				runStep(workspace.FormatActionReformat, reformatPlan)
			}
		}
		return current
	}
}

// --- Interactive Editor Actions: Reformat Code, Optimize Imports, Code Cleanup ---

func (w *workbench) reformatActive() {
	tab, tree := w.active.Get(), w.project.Get()
	if tab == nil || tab.isReadOnly() {
		return
	}
	if tab.virtualDoc == nil && (tree == nil || tree.tools == nil || !tree.trusted.Get()) {
		return
	}
	if goFile(tab.path.Get()) && !w.hasPluginFormattingProviders(tab.fileType) {
		w.reformatGo()
		return
	}
	sel := editorSelection(tab)
	var rng *workspace.FormatRange
	action := workspace.FormatActionReformat
	if sel.Start != sel.End {
		action = workspace.FormatActionRangeReformat
		rng = &workspace.FormatRange{
			StartLine: sel.Start.Line, StartCol: sel.Start.Column,
			EndLine: sel.End.Line, EndCol: sel.End.Column,
		}
	}
	w.runFormatProviderAction(tree, tab, action, rng)
}

func (w *workbench) optimizeImportsActive() {
	tab, tree := w.active.Get(), w.project.Get()
	if tab == nil || tree == nil || tree.tools == nil || !tree.trusted.Get() {
		return
	}
	if goFile(tab.path.Get()) {
		w.runGoSourceAction(tree, tab, "source.organizeImports")
		return
	}
	w.runFormatProviderAction(tree, tab, workspace.FormatActionOrganizeImports, nil)
}

func (w *workbench) codeCleanupActive() {
	tab, tree := w.active.Get(), w.project.Get()
	if tab == nil || tree == nil || tree.tools == nil || !tree.trusted.Get() {
		return
	}
	if goFile(tab.path.Get()) {
		w.runGoSourceAction(tree, tab, "source.fixAll")
		return
	}
	w.runFormatProviderAction(tree, tab, workspace.FormatActionCleanup, nil)
}

func (w *workbench) runGoSourceAction(tree *projectTree, tab *buffer, kind string) {
	text, path, version := tab.text, tab.path.Get(), tab.version.Get()
	session, snapshot, owner := w.startGoSession(tree), w.goDocuments(tree), tree.tools
	go func() {
		ctx, cancel := context.WithTimeout(owner, 10*time.Second)
		defer cancel()
		client, err := session.wait(ctx)
		if err != nil || snapshot.sync(ctx, client) != nil {
			return
		}
		edits := client.SourceActionEdits(ctx, path, text, kind)
		if len(edits) == 0 {
			return
		}
		changed, err := workspace.ApplyTextEdits(text, edits)
		if err != nil || changed == text {
			return
		}
		w.cx.Post(func() {
			if owner.Err() != nil || w.project.Get() != tree || w.active.Get() != tab ||
				tab.version.Get() != version || tab.text != text || tab.composing.Get() || w.closing.Get() || w.confirming {
				return
			}
			tab.ref.Edit([]editor.Edit{editorReplacement(text, changed)})
		})
	}()
}

func (w *workbench) runFormatProviderAction(tree *projectTree, tab *buffer, action workspace.FormatActionKind, rng *workspace.FormatRange) {
	if tab == nil || tab.isReadOnly() {
		return
	}
	if tab.virtualDoc == nil && (tree == nil || tree.tools == nil || !tree.trusted.Get()) {
		return
	}
	codeStyle := w.effectiveCodeStyle()
	path := bufferPluginPath(tab)
	if tab.virtualDoc == nil && !codeStylePathAllowed(path, codeStyle.Formatter) {
		return
	}
	if (action == workspace.FormatActionReformat || action == workspace.FormatActionRangeReformat) && formatterMarkersDisable(tab.text, codeStyle.Formatter) {
		return
	}
	language := editorLanguage(tab.fileType)
	if tree != nil && w.usesUnifiedLSP(tree, tab) {
		plan := w.selectLSPForFile(tree, tab.fileType, path)
		w.reconcileLSPSessions(tree, plan)
	}
	root := ""
	if tree != nil && tree.root != nil {
		root = tree.root.Path
	}
	ruffPrefs := w.effectivePythonRuffPreferences(root)
	blackPrefs := w.effectivePythonBlackPreferences(root)
	opts := w.buildFormatOptions(tree, path, language, codeStyle, ruffPrefs, blackPrefs)
	fctx := w.snapshotFormatExecutionContext(root, false)

	var pluginFormatters []pluginFormattingProvider
	if action == workspace.FormatActionReformat || action == workspace.FormatActionRangeReformat {
		pluginFormatters = w.matchingPluginFormattingProviders(tab.fileType)
	}
	var plan workspace.FormatPlan
	if tree != nil && tree.tools != nil && tree.trusted.Get() {
		plan = w.formatPlanForLanguage(tree, language, path, action, false)
	}
	if len(plan.Steps()) == 0 && len(pluginFormatters) == 0 {
		return
	}

	text, version := tab.text, tab.version.Get()
	rawLang := tab.fileType
	uri := ""
	var snaps []lspDocSnapshot
	if tree != nil {
		uri = w.lspDocumentURI(tree, path)
		snaps = w.lspSnapshotsForLanguage(tree, tab.fileType)
	}
	owner := context.Background()
	if tree != nil && tree.tools != nil {
		owner = tree.tools
	}
	w.fileError.Set("")

	stale := func() bool {
		return owner.Err() != nil || w.disposed || w.project.Get() != tree || w.active.Get() != tab ||
			tab.isReadOnly() || tab.version.Get() != version || tab.text != text || tab.composing.Get() || w.closing.Get() || w.confirming
	}

	go func() {
		ctx, cancel := context.WithTimeout(owner, 15*time.Second)
		defer cancel()
		if len(pluginFormatters) > 0 {
			fmtReq := pluginapi.FormattingProviderRequest{
				Path:         filepath.ToSlash(path),
				LanguageID:   rawLang,
				Version:      version,
				Text:         text,
				TabSize:      opts.TabSize,
				InsertSpaces: opts.InsertSpaces,
			}
			if rng != nil {
				fmtReq.Range = &pluginapi.EditorRange{
					Start: pluginapi.EditorPosition{Line: rng.StartLine, Column: rng.StartCol},
					End:   pluginapi.EditorPosition{Line: rng.EndLine, Column: rng.EndCol},
				}
			}
			pluginRawEdits, _, handled, pluginErr := invokePluginFormattingProviders(ctx, w.cx, false, stale, pluginFormatters, fmtReq)
			if handled {
				w.cx.Post(func() {
					if stale() {
						return
					}
					if pluginErr != nil {
						w.fileError.Set(pluginErr.Error())
						return
					}
					if _, applyErr := w.applyPluginFormattingEdits(tree, tab, version, text, pluginRawEdits); applyErr != nil && !errors.Is(applyErr, workspace.ErrChanged) {
						w.fileError.Set(applyErr.Error())
					}
				})
				return
			}
		}
		if len(plan.Steps()) == 0 {
			return
		}
		req := workspace.FormatRequest{
			LanguageID:  language,
			ProjectRoot: root,
			FilePath:    path,
			Text:        text,
			Range:       rng,
			Action:      action,
			Trusted:     true,
			Options:     opts,
		}
		res, err := w.executeFormatPlan(ctx, tree, plan, req, fctx, uri, version, snaps)
		w.cx.Post(func() {
			if stale() {
				return
			}
			if err != nil {
				w.fileError.Set(w.lspLanguageError(locales.For(w.cx), plan.Primary.ProviderID, err))
				return
			}
			if res.Changed && res.Text != text {
				tab.ref.Edit([]editor.Edit{editorReplacement(text, res.Text)})
			}
		})
	}()
}

// --- Python Docstring Stub Generation (Action, Intention, and Smart Enter) ---

func (w *workbench) pythonDocstringOptionsForCurrentProject() workspace.PythonDocstringOptions {
	root := ""
	if tree := w.project.Get(); tree != nil {
		root = tree.root.Path
	}
	return w.effectivePythonDocstringsPreferences(root).options()
}

func (w *workbench) smartPythonDocStub(b *buffer, offset int) (smartKeyEdit, bool) {
	if editorLanguage(b.fileType) != "python" {
		return smartKeyEdit{}, false
	}
	opts := w.pythonDocstringOptionsForCurrentProject()
	start, end, replacement, caretRel, ok := workspace.PythonDocstringStubForTrigger(b.text, offset, opts)
	if !ok {
		return smartKeyEdit{}, false
	}
	edit := smartKeyReplacement(start, end, replacement)
	edit.anchor, edit.head = caretRel, caretRel
	return edit, true
}

func (w *workbench) insertPythonDocstringStubActive() {
	tab := w.active.Get()
	if tab == nil || (tab.disk != nil && tab.disk.ReadOnly) {
		return
	}
	w.insertPythonDocstringStub(tab)
}

func (w *workbench) insertPythonDocstringStub(tab *buffer) bool {
	if tab == nil || (editorLanguage(tab.fileType) != "python" && !pythonFile(tab.path.Get())) {
		return false
	}
	index := workspace.IndexText(tab.text)
	offset := index.Offset(workspace.Position(tab.caret.Get()))
	opts := w.pythonDocstringOptionsForCurrentProject()
	insertAt, replacement, caretRel, ok := workspace.PythonDocstringStubForDeclaration(tab.text, offset, opts)
	if !ok {
		return false
	}
	edit := smartKeyReplacement(insertAt, insertAt, replacement)
	edit.anchor, edit.head = caretRel, caretRel
	return tab.applySmartKeyEdits(index, []smartKeyEdit{edit})
}

func (w *workbench) pythonDocstringIntentionItem(tab *buffer) (desktop.MenuItem, bool) {
	if tab == nil || (tab.disk != nil && tab.disk.ReadOnly) {
		return desktop.MenuItem{}, false
	}
	if editorLanguage(tab.fileType) != "python" && !pythonFile(tab.path.Get()) {
		return desktop.MenuItem{}, false
	}
	index := workspace.IndexText(tab.text)
	offset := index.Offset(workspace.Position(tab.caret.Get()))
	info, ok := workspace.FindPythonDeclarationAt(tab.text, offset)
	if !ok || info.HasExistingDocs {
		return desktop.MenuItem{}, false
	}
	tr := locales.For(w.cx)
	version := tab.version.Get()
	return desktop.MenuItem{
		Label: tr.PythonInsertDocstringStub(),
		OnSelect: func() {
			if w.active.Get() == tab && tab.version.Get() == version {
				w.insertPythonDocstringStub(tab)
			}
		},
	}, true
}

// Keep unused gols import clean if needed via helper
var _ = (*gols.Client)(nil)
