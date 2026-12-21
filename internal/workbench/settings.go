package workbench

import (
	"errors"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/fileandcodetemplates"
	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/livetemplates"
	"github.com/nativeidea-dev/nativeidea/internal/macros"
	"github.com/nativeidea-dev/nativeidea/internal/postfix"
	"github.com/nativeidea-dev/nativeidea/internal/settingsync"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	settingsActionID                     = "file.settings"
	appearanceSettingsPage               = "appearance"
	editorColorSchemeSettingsPage        = "editor.color-scheme"
	proxySettingsPage                    = "http-proxy"
	markdownSettingsPage                 = "markdown"
	stickySettingsPage                   = "sticky-lines"
	fileTypesSettingsPage                = "file-types"
	fileEncodingsSettingsPage            = "editor.fileEncodings"
	fileAndCodeTemplatesSettingsPage     = "editor.fileAndCodeTemplates"
	liveTemplatesSettingsPage            = "editor.liveTemplates"
	postfixCompletionSettingsPage        = "editor.general.postfixCompletion"
	inlayHintsSettingsPage               = "editor.inlayHints"
	macrosSettingsPage                   = "editor.macros"
	nativeToASCIIActionID                = "editor.encodings.toggleNativeToAscii"
	codeEditingSettingsPage              = "code-editing"
	gitSettingsPage                      = "git"
	buildExecutionDeploymentSettingsPage = "build-execution-deployment"
	debuggerSettingsPage                 = "build.debugger"
	debuggerDataViewsSettingsPage        = "build.debugger.dataViews"
	debuggerSteppingSettingsPage         = "build.debugger.stepping"
	pythonDebuggerSettingsPage           = "build.pythonDebugger"
	sshSettingsPage                      = "tools.sshConfigurations"
	downloadMirrorsSettingsPage          = "tools.downloadSources"
	externalToolsSettingsPage            = "tools.externalTools"
	externalDiffSettingsPage             = "tools.externalDiff"
	deploymentSettingsPage               = "build.deployment"
	deploymentOptionsSettingsPage        = "build.deployment.options"
	githubSettingsPage                   = "vcs.github"
	updatesSettingsPage                  = "general.updates"
)

type settingsDialog struct {
	window                              *core.Window
	invoker                             *core.Ref
	page                                *core.Signal[string]
	navigation                          *settingsHistory
	appearance                          *core.Signal[appearancePreferences]
	savedAppearance                     appearancePreferences
	editorSchemes                       *core.Signal[map[string]importedEditorScheme]
	savedEditorSchemes                  map[string]importedEditorScheme
	editorHighlight                     *core.Signal[editorHighlightPreferences]
	savedEditorHighlight                editorHighlightPreferences
	editorSchemeConflict                *core.Signal[*editorSchemeImportConflict]
	editorSchemeDeleteOpen              *core.Signal[bool]
	uiThemes                            *core.Signal[map[string]importedIdeaUITheme]
	savedUIThemes                       map[string]importedIdeaUITheme
	uiThemePlugins                      *core.Signal[map[string]importedIdeaUIThemePlugin]
	savedUIThemePlugins                 map[string]importedIdeaUIThemePlugin
	fileIconThemes                      *core.Signal[fileIconThemeSettings]
	savedFileIconThemes                 fileIconThemeSettings
	pluginsTab                          *core.Signal[string]
	pluginsSplitRatio                   *core.Signal[float32]
	fileColors                          *core.Signal[fileColorsDraft]
	savedFileColors                     fileColorsDraft
	scopes                              *core.Signal[scopesDraft]
	savedScopes                         scopesDraft
	fileIconImportGeneration            uint64
	system                              *core.Signal[systemPreferences]
	savedSystem                         systemPreferences
	dates                               *core.Signal[datePreferences]
	savedDates                          datePreferences
	language                            *core.Signal[string]
	savedLanguage                       string
	terminal                            *core.Signal[terminalSettings]
	savedTerminal                       terminalSettings
	console                             *core.Signal[consoleSettingsDraft]
	savedConsole                        consoleSettingsDraft
	debuggerGeneral                     *core.Signal[debuggerGeneralSettingsDraft]
	savedDebuggerGeneral                debuggerGeneralSettingsDraft
	debuggerDataViews                   *core.Signal[debuggerDataViewSettingsDraft]
	savedDebuggerDataViews              debuggerDataViewSettingsDraft
	debuggerStepping                    *core.Signal[debuggerSteppingSettingsDraft]
	savedDebuggerStepping               debuggerSteppingSettingsDraft
	pythonDebugger                      *core.Signal[pythonDebuggerSettingsDraft]
	savedPythonDebugger                 pythonDebuggerSettingsDraft
	run                                 *core.Signal[runSettingsDraft]
	savedRun                            runSettingsDraft
	runTargets                          *core.Signal[runTargetsSettingsDraft]
	savedRunTargets                     runTargetsSettingsDraft
	sshConfigurations                   *core.Signal[[]workspace.SSHConfiguration]
	savedSSHConfigurations              []workspace.SSHConfiguration
	sshPortText                         *core.Signal[map[string]string]
	sshSecrets                          *core.Signal[map[string]string]
	savedSSHSecrets                     map[string]string
	remoteDevelopment                   *core.Signal[remoteDevelopmentPreferences]
	remoteProjectPath                   *core.Signal[string]
	savedRemoteDevelopment              remoteDevelopmentPreferences
	toolDownloads                       *core.Signal[toolDownloadPreferences]
	savedToolDownloads                  toolDownloadPreferences
	externalTools                       *core.Signal[[]externalTool]
	savedExternalTools                  []externalTool
	externalToolSelected                *core.Signal[string]
	externalDiff                        *core.Signal[externalDiffPreferences]
	savedExternalDiff                   externalDiffPreferences
	runTargetsFlush                     func()
	runTargetsDraftDirty                *core.Signal[bool]
	runTargetsDraftRevision             *core.Signal[uint64]
	deployment                          *core.Signal[deploymentSettingsDraft]
	savedDeployment                     deploymentSettingsDraft
	deploymentTestGeneration            uint64
	cmake                               *core.Signal[cmakeSettingsDraft]
	cmakeEnvironmentDrafts              *core.Signal[map[string]cmakeEnvironmentDraft]
	savedCMake                          cmakeSettingsDraft
	cmakeArgumentErrors                 *core.Signal[int]
	gradle                              *core.Signal[gradleSettingsDraft]
	savedGradle                         gradleSettingsDraft
	maven                               *core.Signal[mavenSettingsDraft]
	savedMaven                          mavenSettingsDraft
	java                                *core.Signal[javaSettingsDraft]
	savedJava                           javaSettingsDraft
	build                               *core.Signal[buildSettingsDraft]
	savedBuild                          buildSettingsDraft
	keymap                              *core.Signal[map[string]string]
	savedKeymap                         map[string]string
	keymapImportGeneration              uint64
	editorSchemeImportGeneration        uint64
	uiThemeImportGeneration             uint64
	saveActions                         *core.Signal[saveActionPreferences]
	savedSaveActions                    saveActionPreferences
	jsonSchemas                         *core.Signal[jsonSchemaMappingsDraft]
	savedJSONSchemas                    jsonSchemaMappingsDraft
	settingsSync                        *core.Signal[settingsync.Config]
	savedSettingsSync                   settingsync.Config
	notifications                       *core.Signal[notificationPreferences]
	savedNotifications                  notificationPreferences
	presentation                        *core.Signal[presentationPreferences]
	savedPresentation                   presentationPreferences
	applied                             *core.Signal[uint64]
	draft                               *core.Signal[workspace.HTTPProxySettings]
	savedProxy                          workspace.HTTPProxySettings
	markdown                            *core.Signal[markdownPreferences]
	savedMarkdown                       markdownPreferences
	editorTabs                          *core.Signal[editorTabPreferences]
	savedEditorTabs                     editorTabPreferences
	breadcrumbs                         *core.Signal[breadcrumbPreferences]
	savedBreadcrumbs                    breadcrumbPreferences
	inlineCompletion                    *core.Signal[inlineCompletionPreferences]
	savedInlineCompletion               inlineCompletionPreferences
	vcsLog                              *core.Signal[vcsLogPreferences]
	savedVCSLog                         vcsLogPreferences
	vcsMappings                         *core.Signal[vcsDirectoryMappings]
	savedVCSMappings                    vcsDirectoryMappings
	toolchains                          *core.Signal[[]toolchainConfig]
	savedToolchains                     []toolchainConfig
	folding                             *core.Signal[foldingPreferences]
	savedFolding                        foldingPreferences
	gutterIcons                         *core.Signal[gutterIconPreferences]
	savedGutterIcons                    gutterIconPreferences
	smartKeys                           *core.Signal[smartKeysPreferences]
	savedSmartKeys                      smartKeysPreferences
	plainClipboard                      *core.Signal[bool]
	savedPlainClipboard                 bool
	codeEditing                         *core.Signal[codeEditingPreferences]
	savedCodeEditing                    codeEditingPreferences
	inlayHints                          *core.Signal[inlayHintPreferences]
	savedInlayHints                     inlayHintPreferences
	editorGeneral                       *core.Signal[editorGeneralDraft]
	savedEditorGeneral                  editorGeneralDraft
	codeStyle                           *core.Signal[codeStyleDraft]
	savedCodeStyle                      codeStyleDraft
	inspections                         *core.Signal[inspectionDraft]
	savedInspections                    inspectionDraft
	inspectionFocus                     *core.Signal[string]
	spelling                            *core.Signal[spellingDraft]
	savedSpelling                       spellingDraft
	finishSpellingEdit                  func(bool)
	fileEncodings                       *core.Signal[fileEncodingDraft]
	savedFileEncodings                  fileEncodingDraft
	fileAndCodeTemplates                *core.Signal[fileandcodetemplates.Draft]
	savedFileAndCodeTemplates           fileandcodetemplates.Draft
	fileAndCodeTemplatesTab             *core.Signal[string]
	fileAndCodeTemplatesSelected        *core.Signal[string]
	fileAndCodeTemplatesKindSelected    *core.Signal[string]
	fileAndCodeTemplatesIncludeSelected *core.Signal[string]
	fileAndCodeTemplatesIncludeName     *core.Signal[string]
	fileAndCodeTemplatesCodeSelected    *core.Signal[string]
	liveTemplates                       *core.Signal[livetemplates.Draft]
	savedLiveTemplates                  livetemplates.Draft
	liveTemplatesSelected               *core.Signal[string]
	liveTemplatesFilter                 *core.Signal[string]
	postfix                             *core.Signal[postfix.Settings]
	savedPostfix                        postfix.Settings
	postfixLanguage                     *core.Signal[string]
	postfixSelected                     *core.Signal[string]
	macros                              *core.Signal[macros.Settings]
	savedMacros                         macros.Settings
	macroSelected                       *core.Signal[string]
	macroName                           *core.Signal[string]
	autoImport                          *core.Signal[autoImportPreferences]
	savedAutoImport                     autoImportPreferences
	completion                          *core.Signal[completionPreferences]
	savedCompletion                     completionPreferences
	todo                                *core.Signal[workspace.TODOSettings]
	savedTODO                           workspace.TODOSettings
	editorAppearance                    *core.Signal[editorAppearancePreferences]
	savedEditorAppearance               editorAppearancePreferences
	editorFont                          *core.Signal[editorFontDraft]
	savedEditorFont                     editorFontDraft
	goSettings                          *core.Signal[goSettingsDraft]
	savedGoSettings                     goSettingsDraft
	jsRuntime                           *core.Signal[jsRuntimeSettingsDraft]
	savedJSRuntime                      jsRuntimeSettingsDraft
	jsFormatters                        *core.Signal[jsFormattersSettingsDraft]
	savedJSFormatters                   jsFormattersSettingsDraft
	rust                                *core.Signal[rustSettingsDraft]
	savedRust                           rustSettingsDraft
	zig                                 *core.Signal[zigSettingsDraft]
	savedZig                            zigSettingsDraft
	dotnet                              *core.Signal[dotnetSettingsDraft]
	savedDotnet                         dotnetSettingsDraft
	cpp                                 *core.Signal[cppSettingsDraft]
	savedCpp                            cppSettingsDraft
	kotlin                              *core.Signal[kotlinSettingsDraft]
	savedKotlin                         kotlinSettingsDraft
	swift                               *core.Signal[swiftSettingsDraft]
	savedSwift                          swiftSettingsDraft
	languageServers                     *core.Signal[languageServersDraft]
	savedLanguageServers                languageServersDraft
	languageServerSelected              *core.Signal[string]
	languageServerFocusSeq              *core.Signal[uint64]
	python                              *core.Signal[pythonSettingsDraft]
	savedPython                         pythonSettingsDraft
	pythonRuff                          *core.Signal[pythonRuffSettingsDraft]
	savedPythonRuff                     pythonRuffSettingsDraft
	pythonBlack                         *core.Signal[pythonBlackSettingsDraft]
	savedPythonBlack                    pythonBlackSettingsDraft
	pythonDocstrings                    *core.Signal[pythonDocstringsSettingsDraft]
	savedPythonDocstrings               pythonDocstringsSettingsDraft
	pythonConsole                       *core.Signal[pythonConsoleSettingsDraft]
	savedPythonConsole                  pythonConsoleSettingsDraft
	php                                 *core.Signal[phpSettingsDraft]
	savedPHP                            phpSettingsDraft
	ruby                                *core.Signal[rubySettingsDraft]
	savedRuby                           rubySettingsDraft
	typescript                          *core.Signal[typescriptSettingsDraft]
	savedTypeScript                     typescriptSettingsDraft
	flutterDart                         *core.Signal[flutterDartSettingsDraft]
	savedFlutterDart                    flutterDartSettingsDraft
	frameworks                          *core.Signal[frameworkSettingsDraft]
	savedFrameworks                     frameworkSettingsDraft
	projectRoot                         string
	associated                          *core.Signal[[]string]
	savedAssociated                     []string
	fileTypes                           *core.Signal[filetypes.Settings]
	savedFileTypes                      filetypes.Settings
	git                                 *core.Signal[gitSettingsDraft]
	savedGit                            gitSettingsDraft
	svn                                 *core.Signal[svnSettingsDraft]
	savedSVN                            svnSettingsDraft
	gitConfirmation                     *core.Signal[gitConfirmationDraft]
	savedGitConfirmation                gitConfirmationDraft
	autoChangelists                     *core.Signal[bool]
	savedAutoChangelists                bool
	commit                              *core.Signal[commitSettingsDraft]
	savedCommit                         commitSettingsDraft
	issueNavigation                     *core.Signal[issueNavigationDraft]
	savedIssueNavigation                issueNavigationDraft
	shelf                               *core.Signal[shelfSettingsDraft]
	savedShelf                          shelfSettingsDraft
	github                              *core.Signal[githubReviewPreferences]
	savedGitHub                         githubReviewPreferences
	updates                             *core.Signal[updatePreferences]
	savedUpdates                        updatePreferences
	refocusEditor                       bool
	busy                                *core.Signal[bool]
	message                             *core.Signal[string]
}

type markdownPreferences struct {
	Axis                    base.Axis
	FontSize                int
	Sticky, StickyMarkdown  bool
	StickyLimit             int
	DisableStickyGo         bool
	DisabledStickyLanguages string
	DisableSelectionMatches bool
	DisableCommands         bool
	CommandDirectory        int
	SoftLineBreaks          int
	MDXExecution            int
}

func (s markdownPreferences) previewFontSize() core.Points {
	if s.FontSize == 0 {
		return bodySize
	}
	return core.Points(min(72, max(8, s.FontSize)))
}

func (w *workbench) showSettings() { w.showSettingsPage("") }

func (w *workbench) showSettingsPage(page string) {
	w.contextMenu.close(false)
	page, focus, _ := strings.Cut(page, "#")
	if page == schemasAndDTDsSettingsPage {
		page = jsonSchemaMappingsSettingsPage
	}
	if page == debuggerSettingsPage && focus != "" && isManagedDebuggerID(focus) {
		page = languageServersSettingsPage
	}
	if d := w.settings; d != nil {
		if page != "" {
			d.navigation.selectPage(page)
		}
		if page == inspectionsSettingsPage {
			d.inspectionFocus.Set(focus)
		}
		if page == consoleSettingsPage && focus != "" {
			w.addConsoleFoldPattern(w.cx, d, focus)
		}
		if page == languageServersSettingsPage && focus != "" {
			d.languageServerSelected.Set(focus)
			d.languageServerFocusSeq.Update(func(n uint64) uint64 { return n + 1 })
		}
		if d.window != nil {
			w.focusSettingsWindow(d)
		}
		return
	}
	cx := w.cx
	proxy, markdown := w.httpProxy.Get(), w.markdownPreferences.Get()
	if proxy.Port == 0 {
		proxy.Port = 80
	}
	if page == "" {
		page = w.settingsPage
	}
	var root string
	if tree := w.project.Get(); tree != nil {
		root = tree.root.Path
	}
	if page == "" || page == "agents" || page == mcpServerSettingsPage {
		page = appearanceSettingsPage
	}
	w.settingsPage = page
	associated := w.associatedFilePatterns(root)
	types := w.fileTypes.Get()[root]
	git := w.gitPreferences.Get().draft(root)
	svn := w.svnPreferences.Get().draft(root)
	confirmationPrefs := w.gitConfirmationPreferences.Get()
	confirmation := gitConfirmationDraft{global: confirmationPrefs.Global, project: confirmationPrefs.Projects[root]}
	autoChangelists := w.autoChangelists.Get()
	commitPrefs := w.commitPreferences.Get()
	commit := commitSettingsDraft{global: commitPrefs.Global, project: commitPrefs.Projects[root]}
	issueSettings := w.issueNavigation.Get()
	issues := issueNavigationDraft{global: issueSettings.Global, project: issueSettings.Projects[root]}
	shelfPrefs := w.shelfPreferences.Get()
	shelfProject, shelfOverride := shelfPrefs.Projects[root]
	shelf := shelfSettingsDraft{global: shelfPrefs.RemoveApplied, project: shelfProject, override: shelfOverride}
	github := w.githubReviewPreferences.Get().clone()
	updates := normalizeUpdatePreferences(w.updatePreferences.Get())
	languageServers := w.languageServersSettingsDraft(root)
	pythonDraft := w.pythonSettingsDraft(root)
	pythonRuffDraft := w.pythonRuffSettingsDraft(root)
	pythonBlackDraft := w.pythonBlackSettingsDraft(root)
	pythonDocstringsDraft := w.pythonDocstringsSettingsDraft(root)
	pythonConsoleDraft := w.pythonConsoleSettingsDraft(root)
	languageServerSelected := ""
	languageServerFocusSeq := uint64(0)
	if page == languageServersSettingsPage && focus != "" {
		languageServerSelected = focus
		languageServerFocusSeq = 1
	}
	appearance := appearancePreferences{
		theme: w.manualAppearance(), sync: w.currentAppearance() == followSystem,
		preferred:      w.preferredThemes.Get(),
		editorScheme:   w.editorColorScheme.Get(),
		editorSchemeID: w.editorColorSchemeID.Get(),
		uiThemeID:      w.uiThemeID.Get(),
		chrome:         w.chromePreferences.Get(), toolNames: w.toolNames.Get(),
		accent: w.accent.Get(), fontSize: w.savedUISize(), font: w.interfaceFont.Get(), compact: w.compact.Get(),
		separateWindow:     w.settingsInSeparateWindow.Get(),
		background:         w.background.Get(),
		contrastScrollbars: w.contrastScrollbars.Get(),
		accessibility:      w.appearanceAccessibility.Get(),
		zoom:               w.zoomPercent(),
	}
	editorSchemes := maps.Clone(w.customEditorColorSchemes.Get())
	if editorSchemes == nil {
		editorSchemes = map[string]importedEditorScheme{}
	}
	for id, scheme := range editorSchemes {
		editorSchemes[id] = normalizeImportedEditorScheme(scheme)
	}
	uiThemes := maps.Clone(w.customUIThemes.Get())
	if uiThemes == nil {
		uiThemes = map[string]importedIdeaUITheme{}
	}
	uiThemePlugins := maps.Clone(w.uiThemePlugins.Get())
	fileIconThemes := w.fileIconThemes.Get()
	colorSettings := w.fileColors.Get()
	fileColors, scopes := colorSettings.draft(root), colorSettings.scopesDraft(root)
	if uiThemePlugins == nil {
		uiThemePlugins = map[string]importedIdeaUIThemePlugin{}
	}
	for themeID, theme := range uiThemes {
		if !ideaUIThemePluginOwnsAny(uiThemePlugins, themeID) {
			pluginID := "idea-ui-legacy:" + themeID
			uiThemePlugins[pluginID] = importedIdeaUIThemePlugin{Name: theme.Name, ThemeIDs: []string{themeID}, Enabled: true}
		}
	}
	system := w.systemSettings()
	dates := w.datePreferences.Get()
	dates.Pattern = dates.pattern()
	language := i18n.Language(cx)
	terminal := terminalSettings{application: w.terminalPreferences.Get(), project: w.terminalProjects.Get()[root]}
	console := w.consoleSettingsDraft(root)
	debuggerGeneral := w.debuggerGeneralSettingsDraft(root)
	debuggerDataViews := w.debuggerDataViewSettingsDraft(root)
	debuggerStepping := w.debuggerSteppingSettingsDraft(root)
	pythonDebugger := w.pythonDebuggerSettingsDraft(root)
	run := w.runSettingsDraft(root)
	runTargets := w.runTargetsSettingsDraft(root)
	sshConfigurations := workspace.NormalizeSSHConfigurations(w.sshConfigurations.Get())
	remoteDevelopment := normalizeRemoteDevelopmentPreferences(w.remoteDevelopment.Get(), sshConfigurations)
	toolDownloads := normalizeToolDownloadPreferences(w.toolDownloads.Get())
	externalTools := normalizeExternalTools(w.externalTools.Get())
	externalDiff := normalizeExternalDiffPreferences(w.externalDiff.Get())
	externalToolSelected := ""
	if len(externalTools) != 0 {
		externalToolSelected = externalTools[0].ID
	}
	deployment := w.deploymentSettingsDraft(root)
	cmake := w.cmakeSettingsDraft(root)
	gradle := w.gradleSettingsDraft(root)
	maven := w.mavenSettingsDraft(root)
	javaSettings := w.javaSettingsDraft(root)
	build := w.buildSettingsDraft(root)
	keymap := w.keymap.Get()
	saveActions := w.saveActionPreferencesDraft(root)
	jsonSchemas := w.jsonSchemaMappingsDraftFor(root)
	syncCfg := w.settingsSyncConfig.Get().Normalize()
	notifications := w.notificationPreferences.Get()
	presentation := w.presentationPreferences.Get()
	editorTabs := w.editorTabPreferences.Get()
	breadcrumbs := w.breadcrumbPreferences.Get()
	inlineCompletion := w.inlineCompletionPreferences.Get()
	vcsLog := w.vcsLogPreferences.Get()
	vcsMappings := normalizeVCSMappings(w.vcsMappingsPreferences.Get().Projects[root])
	toolchains := normalizeToolchainConfigs(w.toolchainsPreferences.Get())
	folding := w.foldingPreferences.Get()
	gutterIcons := w.gutterIconPreferences.Get()
	smartKeys := w.smartKeysPreferences.Get()
	plainClipboard := w.plainEditorClipboard.Get()
	codeEditing := w.codeEditingPreferences.Get()
	inlayHints := normalizeInlayHintPreferences(w.inlayHintPreferences.Get())
	editorGeneral := editorGeneralDraft{global: w.editorGeneralPreferences.Get(), project: w.editorGeneralProjects.Get()[root]}
	editorGeneral.global.ReformatOnSave = saveActions.Reformat
	codeStyleGlobal := cloneCodeStyle(w.codeStylePreferences.Get())
	codeStyleProject, codeStyleProjectOverride := codeStyleGlobal, false
	if stored, ok := w.codeStyleProjects.Get()[root]; ok {
		codeStyleProject, codeStyleProjectOverride = cloneCodeStyle(stored), true
	}
	codeStyle := codeStyleDraft{Global: codeStyleGlobal, Project: codeStyleProject, ProjectOverride: codeStyleProjectOverride}
	autoImport := w.autoImportPreferences.Get()
	completion := w.completionPreferences.Get()
	todo := workspace.NormalizeTODOSettings(w.todoSettings.Get())
	editorAppearance := w.editorAppearancePreferences.Get()
	editorFont := w.editorFontDraft(root)
	goSettings := w.goSettingsDraft(root)
	jsRuntime := w.jsRuntimeSettingsDraft(root)
	jsFormatters := w.jsFormattersSettingsDraft(root)
	rustSettings := w.rustSettingsDraft(root)
	zigSettings := w.zigSettingsDraft(root)
	dotnetSettings := w.dotnetSettingsDraft(root)
	cppSettings := w.cppSettingsDraft(root)
	kotlinSettings := w.kotlinSettingsDraft(root)
	swiftSettings := w.swiftSettingsDraft(root)
	php := w.phpSettingsDraft(root)
	ruby := w.rubySettingsDraft(root)
	typescript := w.typescriptSettingsDraft(root)
	flutterDart := w.flutterDartSettingsDraft(root)
	frameworks := w.frameworkSettingsDraft(root)
	inspections := w.inspectionDraft(root)
	spelling := w.spellingDraft(root)
	fileEncodings := w.fileEncodingDraft(root)
	fileAndCodeTemplates := w.fileAndCodeTemplatesDraft(root)
	liveTemplates := livetemplates.Draft{Settings: livetemplates.CloneSettings(w.liveTemplatesSettings.Get())}
	if liveTemplates.Settings.Custom.Templates == nil {
		liveTemplates.Settings.Custom.Templates = map[string]livetemplates.Template{}
	}
	mergedLiveTemplates := livetemplates.MergeTemplates(liveTemplates.Settings.Custom)
	selectedLiveTemplate := ""
	if len(mergedLiveTemplates) > 0 {
		selectedLiveTemplate = mergedLiveTemplates[0].ID
	}
	postfixSettings := postfix.NormalizeSettings(w.postfixSettings.Get())
	postfixTemplates := postfix.Templates()
	selectedPostfixTemplate := ""
	if len(postfixTemplates) > 0 {
		selectedPostfixTemplate = postfixTemplates[0].ID
	}
	macroSettings := macros.NormalizeSettings(w.macroSettings.Get())
	selectedMacro := ""
	selectedMacroName := ""
	if len(macroSettings.Items) > 0 {
		selectedMacro = macroSettings.Items[0].ID
		selectedMacroName = macroSettings.Items[0].Name
	}
	templatePreferences := fileAndCodeTemplatesDraftPreferences(fileAndCodeTemplates)
	availableFileAndCodeTemplates := fileandcodetemplates.MergeTemplates(templatePreferences)
	fileAndCodeTemplatesIncludes := fileandcodetemplates.MergeIncludes(templatePreferences)
	codeTemplateItems := fileandcodetemplates.MergeCodeTemplates(templatePreferences)
	firstTemplate, firstKind := "", ""
	if len(availableFileAndCodeTemplates) > 0 {
		firstTemplate = availableFileAndCodeTemplates[0].ID
		if len(availableFileAndCodeTemplates[0].Kinds) > 0 {
			firstKind = availableFileAndCodeTemplates[0].Kinds[0].ID
		}
	}
	firstInclude, firstCode := "", ""
	if len(fileAndCodeTemplatesIncludes) > 0 {
		firstInclude = fileAndCodeTemplatesIncludes[0].Name
	}
	if len(codeTemplateItems) > 0 {
		firstCode = codeTemplateItems[0].Name
	}
	d := &settingsDialog{
		invoker: core.FocusedRef(cx), page: core.NewSignal(cx, page),
		inspectionFocus: core.NewSignal(cx, focus),
		refocusEditor: func() bool {
			active := w.active.Get()
			return active != nil && active.editorFocus.Get()
		}(),
		appearance: core.NewSignal(cx, appearance), savedAppearance: appearance, applied: core.NewSignal[uint64](cx, 0),
		editorSchemes: core.NewSignalFunc(cx, editorSchemes, func(a, b map[string]importedEditorScheme) bool {
			return reflect.DeepEqual(a, b)
		}), savedEditorSchemes: maps.Clone(editorSchemes),
		editorHighlight: core.NewSignal(cx, w.editorHighlightPreferences.Get()), savedEditorHighlight: w.editorHighlightPreferences.Get(),
		editorSchemeConflict: core.NewSignal[*editorSchemeImportConflict](cx, nil), editorSchemeDeleteOpen: core.NewSignal(cx, false),
		uiThemes: core.NewSignalFunc(cx, uiThemes, func(a, b map[string]importedIdeaUITheme) bool {
			return reflect.DeepEqual(a, b)
		}), savedUIThemes: maps.Clone(uiThemes),
		uiThemePlugins: core.NewSignalFunc(cx, uiThemePlugins, func(a, b map[string]importedIdeaUIThemePlugin) bool {
			return reflect.DeepEqual(a, b)
		}), savedUIThemePlugins: maps.Clone(uiThemePlugins),
		fileIconThemes:      core.NewSignalFunc(cx, fileIconThemes, func(a, b fileIconThemeSettings) bool { return reflect.DeepEqual(a, b) }),
		savedFileIconThemes: fileIconThemes,
		pluginsTab:          core.NewSignal(cx, "marketplace"),
		pluginsSplitRatio:   core.NewSignal[float32](cx, 0.45),
		fileColors:          core.NewSignalFunc(cx, fileColors, nil), savedFileColors: fileColors,
		scopes: core.NewSignalFunc(cx, scopes, nil), savedScopes: scopes,
		system: core.NewSignal(cx, system), savedSystem: system,
		dates: core.NewSignal(cx, dates), savedDates: dates,
		language: core.NewSignal(cx, language), savedLanguage: language,
		terminal: core.NewSignal(cx, terminal), savedTerminal: terminal,
		console: core.NewSignalFunc(cx, console, consoleSettingsDraftEqual), savedConsole: console,
		debuggerGeneral: core.NewSignalFunc(cx, cloneDebuggerGeneralSettingsDraft(debuggerGeneral), debuggerGeneralSettingsDraftEqual), savedDebuggerGeneral: cloneDebuggerGeneralSettingsDraft(debuggerGeneral),
		debuggerDataViews: core.NewSignalFunc(cx, debuggerDataViews, debuggerDataViewSettingsDraftEqual), savedDebuggerDataViews: debuggerDataViews,
		debuggerStepping: core.NewSignalFunc(cx, debuggerStepping, debuggerSteppingSettingsDraftEqual), savedDebuggerStepping: debuggerStepping,
		pythonDebugger: core.NewSignalFunc(cx, pythonDebugger, pythonDebuggerSettingsDraftEqual), savedPythonDebugger: pythonDebugger,
		run: core.NewSignalFunc(cx, run, runSettingsDraftEqual), savedRun: run,
		runTargets: core.NewSignalFunc(cx, runTargets, runTargetsSettingsDraftEqual), savedRunTargets: cloneRunTargetsSettingsDraft(runTargets),
		sshConfigurations: core.NewSignalFunc(cx, workspace.CloneSSHConfigurations(sshConfigurations), slices.Equal), savedSSHConfigurations: workspace.CloneSSHConfigurations(sshConfigurations),
		sshPortText: core.NewSignalFunc(cx, map[string]string{}, maps.Equal),
		sshSecrets:  core.NewSignalFunc(cx, map[string]string{}, maps.Equal), savedSSHSecrets: map[string]string{},
		remoteDevelopment: core.NewSignal(cx, remoteDevelopment), remoteProjectPath: core.NewSignal(cx, remoteDevelopment.ProjectPath), savedRemoteDevelopment: remoteDevelopment,
		toolDownloads: core.NewSignal(cx, toolDownloads), savedToolDownloads: toolDownloads,
		externalTools: core.NewSignalFunc(cx, cloneExternalTools(externalTools), func(a, b []externalTool) bool {
			return reflect.DeepEqual(a, b)
		}), savedExternalTools: cloneExternalTools(externalTools),
		externalToolSelected: core.NewSignal(cx, externalToolSelected),
		externalDiff:         core.NewSignal(cx, externalDiff), savedExternalDiff: externalDiff,
		runTargetsDraftDirty:    core.NewSignal(cx, false),
		runTargetsDraftRevision: core.NewSignal[uint64](cx, 0),
		deployment:              core.NewSignalFunc(cx, deployment, deploymentSettingsDraftEqual), savedDeployment: cloneDeploymentSettingsDraft(deployment),
		cmake: core.NewSignalFunc(cx, cmake, equalCMakeSettingsDraft),
		cmakeEnvironmentDrafts: core.NewSignalFunc(cx, make(map[string]cmakeEnvironmentDraft),
			func(a, b map[string]cmakeEnvironmentDraft) bool { return maps.Equal(a, b) }),
		savedCMake: cmake, cmakeArgumentErrors: core.NewSignal(cx, 0),
		gradle: core.NewSignalFunc(cx, gradle, gradleSettingsDraftEqual), savedGradle: gradle,
		maven: core.NewSignalFunc(cx, maven, mavenSettingsDraftEqual), savedMaven: maven,
		java: core.NewSignalFunc(cx, cloneJavaSettingsDraft(javaSettings), javaSettingsDraftEqual), savedJava: cloneJavaSettingsDraft(javaSettings),
		build: core.NewSignalFunc(cx, build, buildSettingsDraftEqual), savedBuild: build,
		keymap: core.NewSignalFunc(cx, keymap, maps.Equal), savedKeymap: keymap,
		saveActions: core.NewSignalFunc(cx, saveActions, saveActionDraftEqual), savedSaveActions: saveActions,
		jsonSchemas: core.NewSignalFunc(cx, jsonSchemas, func(a, b jsonSchemaMappingsDraft) bool {
			return reflect.DeepEqual(a, b)
		}), savedJSONSchemas: cloneJSONSchemaMappingsDraft(jsonSchemas),
		settingsSync: core.NewSignal(cx, syncCfg), savedSettingsSync: syncCfg,
		notifications: core.NewSignalFunc(cx, notifications, notificationPreferences.same), savedNotifications: notifications,
		presentation: core.NewSignal(cx, presentation), savedPresentation: presentation,
		draft: core.NewSignal(cx, proxy), savedProxy: proxy,
		markdown: core.NewSignal(cx, markdown), savedMarkdown: markdown,
		editorTabs: core.NewSignal(cx, editorTabs), savedEditorTabs: editorTabs,
		breadcrumbs: core.NewSignal(cx, breadcrumbs), savedBreadcrumbs: breadcrumbs,
		inlineCompletion: core.NewSignal(cx, inlineCompletion), savedInlineCompletion: inlineCompletion,
		vcsLog: core.NewSignal(cx, vcsLog), savedVCSLog: vcsLog,
		vcsMappings: core.NewSignalFunc(cx, cloneVCSMappings(vcsMappings), equalVCSMappings), savedVCSMappings: cloneVCSMappings(vcsMappings),
		toolchains: core.NewSignalFunc(cx, slices.Clone(toolchains), slices.Equal), savedToolchains: slices.Clone(toolchains),
		folding: core.NewSignal(cx, folding), savedFolding: folding,
		gutterIcons: core.NewSignal(cx, gutterIcons), savedGutterIcons: gutterIcons,
		smartKeys: core.NewSignal(cx, smartKeys), savedSmartKeys: smartKeys,
		plainClipboard: core.NewSignal(cx, plainClipboard), savedPlainClipboard: plainClipboard,
		codeEditing: core.NewSignal(cx, codeEditing), savedCodeEditing: codeEditing,
		inlayHints: core.NewSignalFunc(cx, inlayHints, equalInlayHintPreferences), savedInlayHints: cloneInlayHintPreferences(inlayHints),
		editorGeneral: core.NewSignalFunc(cx, editorGeneral, nil), savedEditorGeneral: editorGeneral,
		codeStyle: core.NewSignalFunc(cx, codeStyle, func(a, b codeStyleDraft) bool { return !a.dirty(b) && !b.dirty(a) && a.ProjectScope == b.ProjectScope }), savedCodeStyle: codeStyle,
		autoImport: core.NewSignal(cx, autoImport), savedAutoImport: autoImport,
		completion: core.NewSignal(cx, completion), savedCompletion: completion,
		todo: core.NewSignalFunc(cx, todo, func(a, b workspace.TODOSettings) bool { return reflect.DeepEqual(a, b) }), savedTODO: todo,
		editorAppearance: core.NewSignal(cx, editorAppearance), savedEditorAppearance: editorAppearance,
		editorFont: core.NewSignalFunc(cx, editorFont, nil), savedEditorFont: editorFont,
		goSettings: core.NewSignal(cx, goSettings), savedGoSettings: goSettings,
		jsRuntime: core.NewSignalFunc(cx, jsRuntime, jsRuntimeSettingsDraftEqual), savedJSRuntime: jsRuntime,
		jsFormatters: core.NewSignalFunc(cx, jsFormatters, jsFormattersSettingsDraftEqual), savedJSFormatters: jsFormatters,
		rust: core.NewSignalFunc(cx, rustSettings, rustSettingsDraftEqual), savedRust: rustSettings,
		zig: core.NewSignalFunc(cx, zigSettings, zigSettingsDraftEqual), savedZig: zigSettings,
		dotnet: core.NewSignalFunc(cx, dotnetSettings, dotnetSettingsDraftEqual), savedDotnet: dotnetSettings,
		cpp: core.NewSignalFunc(cx, cppSettings, cppSettingsDraftEqual), savedCpp: cppSettings,
		kotlin: core.NewSignalFunc(cx, kotlinSettings, kotlinSettingsDraftEqual), savedKotlin: kotlinSettings,
		swift: core.NewSignalFunc(cx, swiftSettings, swiftSettingsDraftEqual), savedSwift: swiftSettings,
		languageServers: core.NewSignalFunc(cx, cloneLanguageServersDraft(languageServers), func(a, b languageServersDraft) bool {
			return reflect.DeepEqual(a, b)
		}), savedLanguageServers: cloneLanguageServersDraft(languageServers),
		languageServerSelected: core.NewSignal(cx, languageServerSelected),
		languageServerFocusSeq: core.NewSignal[uint64](cx, languageServerFocusSeq),
		python: core.NewSignalFunc(cx, clonePythonSettingsDraft(pythonDraft), func(a, b pythonSettingsDraft) bool {
			return reflect.DeepEqual(a, b)
		}), savedPython: clonePythonSettingsDraft(pythonDraft),
		pythonRuff:       core.NewSignalFunc(cx, pythonRuffDraft, pythonRuffSettingsDraftEqual), savedPythonRuff: pythonRuffDraft,
		pythonBlack:      core.NewSignalFunc(cx, pythonBlackDraft, pythonBlackSettingsDraftEqual), savedPythonBlack: pythonBlackDraft,
		pythonDocstrings: core.NewSignalFunc(cx, pythonDocstringsDraft, pythonDocstringsSettingsDraftEqual), savedPythonDocstrings: pythonDocstringsDraft,
		pythonConsole:    core.NewSignalFunc(cx, pythonConsoleDraft, pythonConsoleSettingsDraftEqual), savedPythonConsole: pythonConsoleDraft,
		php:              core.NewSignalFunc(cx, php, phpSettingsDraftEqual), savedPHP: clonePHPSettingsDraft(php),
		ruby:             core.NewSignalFunc(cx, ruby, rubySettingsDraftEqual), savedRuby: ruby,
		typescript:       core.NewSignalFunc(cx, typescript, typescriptSettingsDraftEqual), savedTypeScript: typescript,
		flutterDart:      core.NewSignalFunc(cx, flutterDart, flutterDartSettingsDraftEqual), savedFlutterDart: flutterDart,
		frameworks:       core.NewSignalFunc(cx, frameworks, frameworkSettingsDraftEqual), savedFrameworks: frameworks,
		inspections: core.NewSignalFunc(cx, inspections, func(a, b inspectionDraft) bool { return reflect.DeepEqual(a, b) }), savedInspections: inspections,
		spelling: core.NewSignalFunc(cx, spelling, sameSpellingDraft), savedSpelling: spelling,
		fileEncodings: core.NewSignalFunc(cx, fileEncodings, func(a, b fileEncodingDraft) bool {
			return sameFileEncodingPreferences(a.Global, b.Global) && a.ProjectOverride == b.ProjectOverride &&
				(!a.ProjectOverride || sameFileEncodingPreferences(a.Project, b.Project)) && a.ProjectScope == b.ProjectScope
		}), savedFileEncodings: fileEncodings,
		fileAndCodeTemplates: core.NewSignalFunc(cx, fileAndCodeTemplates, func(a, b fileandcodetemplates.Draft) bool { return reflect.DeepEqual(a, b) }), savedFileAndCodeTemplates: fileandcodetemplates.CloneDraft(fileAndCodeTemplates),
		fileAndCodeTemplatesTab: core.NewSignal(cx, "files"), fileAndCodeTemplatesSelected: core.NewSignal(cx, firstTemplate),
		fileAndCodeTemplatesKindSelected: core.NewSignal(cx, firstKind), fileAndCodeTemplatesIncludeSelected: core.NewSignal(cx, firstInclude),
		fileAndCodeTemplatesIncludeName: core.NewSignal(cx, firstInclude), fileAndCodeTemplatesCodeSelected: core.NewSignal(cx, firstCode),
		liveTemplates:         core.NewSignalFunc(cx, liveTemplates, func(a, b livetemplates.Draft) bool { return reflect.DeepEqual(a, b) }),
		savedLiveTemplates:    livetemplates.Draft{Settings: livetemplates.CloneSettings(liveTemplates.Settings)},
		liveTemplatesSelected: core.NewSignal(cx, selectedLiveTemplate), liveTemplatesFilter: core.NewSignal(cx, ""),
		postfix: core.NewSignalFunc(cx, postfixSettings, postfix.EqualSettings), savedPostfix: postfix.CloneSettings(postfixSettings),
		postfixLanguage: core.NewSignal(cx, "ts"),
		postfixSelected: core.NewSignal(cx, selectedPostfixTemplate),
		macros:          core.NewSignalFunc(cx, macroSettings, macros.EqualSettings), savedMacros: macros.CloneSettings(macroSettings),
		macroSelected: core.NewSignal(cx, selectedMacro), macroName: core.NewSignal(cx, selectedMacroName),
		projectRoot: root, associated: core.NewSignalFunc(cx, associated, slices.Equal), savedAssociated: associated,
		fileTypes: core.NewSignalFunc(cx, types, nil), savedFileTypes: types,
		git: core.NewSignal(cx, git), savedGit: git,
		svn: core.NewSignal(cx, svn), savedSVN: svn,
		gitConfirmation: core.NewSignal(cx, confirmation), savedGitConfirmation: confirmation,
		autoChangelists: core.NewSignal(cx, autoChangelists), savedAutoChangelists: autoChangelists,
		commit: core.NewSignalFunc(cx, commit, nil), savedCommit: commit,
		issueNavigation: core.NewSignalFunc(cx, issues, nil), savedIssueNavigation: issues,
		shelf: core.NewSignal(cx, shelf), savedShelf: shelf,
		github: core.NewSignalFunc(cx, github, func(a, b githubReviewPreferences) bool { return reflect.DeepEqual(a, b) }), savedGitHub: github.clone(),
		updates: core.NewSignal(cx, updates), savedUpdates: updates,
		busy: core.NewSignal(cx, proxy.Authenticate || hasDeploymentFTPServers(deployment)), message: core.NewSignal(cx, ""),
	}
	d.navigation = &settingsHistory{pages: core.NewSignalFunc(cx, []string{page}, slices.Equal), index: core.NewSignal(cx, 0),
		show: func(id string) {
			d.page.Set(id)
			w.settingsPage = id
		},
	}
	w.settings = d
	if page == consoleSettingsPage && focus != "" {
		w.addConsoleFoldPattern(cx, d, focus)
	}
	if appearance.separateWindow {
		d.window = w.openSettingsWindow(d)
		if d.window != nil {
			w.settingsWindowOpen.Set(true)
			w.focusSettingsWindow(d)
		}
	}
	if d.window == nil {
		w.openDialog.Set(settingsActionID)
	}
	needsFTPSecrets := hasDeploymentFTPServers(deployment)
	if proxy.Authenticate || needsFTPSecrets {
		secrets := cx.Secrets()
		go func() {
			loadedProxy := proxy
			var err error
			if proxy.Authenticate {
				loadedProxy.Password, _, err = secrets.Get(httpProxyPasswordAccount)
			}
			loadedDeployment := cloneDeploymentSettingsDraft(deployment)
			if err == nil && needsFTPSecrets {
				loadedDeployment, err = loadDeploymentDraftFTPPasswords(secrets, loadedDeployment, root, true)
			}
			cx.Post(func() {
				if w.settings != d {
					return
				}
				d.busy.Set(false)
				if err != nil {
					d.message.Set(w.reason(err))
					return
				}
				if proxy.Authenticate {
					d.savedProxy = loadedProxy
					d.draft.Set(loadedProxy)
				}
				if needsFTPSecrets {
					currentDeployment := mergeLoadedDeploymentDraftFTPPasswords(d.deployment.Get(), deployment, loadedDeployment)
					d.savedDeployment = cloneDeploymentSettingsDraft(loadedDeployment)
					d.deployment.Set(currentDeployment)
				}
			})
		}()
	}
}

func (w *workbench) settingsView(cx *core.Scope) core.Node {
	cx.SetTheme(nil)
	cx.SetSubtreeAppearance(core.AppearanceSystem)
	cx.Effect(func() {
		if w.openDialog.Get() == settingsActionID && w.settings != nil {
			previewSettingsAppearance(cx, w.settings.appearance.Get(), w.settings.uiThemes.Get(), w.settings.uiThemePlugins.Get())
		} else {
			cx.SetTheme(nil)
			cx.SetSubtreeAppearance(core.AppearanceSystem)
		}
	})
	contrast := core.NewMemo(cx, func() bool {
		return w.openDialog.Get() == settingsActionID && w.settings != nil && w.settings.appearance.Get().contrastScrollbars
	})
	cx.Effect(func() { applyScrollbarContrast(cx, contrast.Get(), true) })
	insets := core.All(24)
	if cx.Env().OS() == core.OSMacOS {
		insets.Top = 40
	}
	close := func() {
		if d := w.settings; d != nil && !d.busy.Get() {
			w.openDialog.Set("")
		}
	}
	return base.Dialog{Animation: core.ModalNone, TestID: "settings.dialog", LabelFunc: func() string { return locales.Settings(cx) },
		Open:            func() bool { return w.openDialog.Get() == settingsActionID },
		NoCloseOnEscape: true, NoCloseOnBackdropPress: true, OnCancel: close,
		OnClose:    func() { w.settingsClosed(w.settings) },
		LayerStyle: core.Style{Padding: insets},
		PopupStyle: core.Style{Width: core.Pt(980), Height: core.Pt(720), MaxWidth: core.Pct(100), MaxHeight: core.Pct(100),
			BorderWidth: 1, CornerRadius: 10, Overflow: core.Hidden},
		PopupStyleFunc: func() core.Style {
			p := cx.Palette()
			style := core.Style{Background: p.Colors["dialog"], BorderColor: p.Colors["popupBorder"], Color: p.Text, Shadows: dialogShadows(p)}
			if w.settings != nil {
				style = style.Merge(settingsFontStyle(w.settings.appearance.Get()))
			}
			return style
		},
		Children: []core.Node{core.Func(func(cx *core.Scope) core.Node {
			if d := w.settings; d != nil {
				return core.Group{core.Text{Role: core.RoleHeader, ContentFunc: func() string { return locales.Settings(cx) },
					Style: core.Style{FontWeight: ui.Medium, Padding: core.Symmetric(6, 14)}}, w.settingsForm(cx, d, close)}
			}
			return nil
		})},
	}
}

func (w *workbench) settingsForm(cx *core.Scope, d *settingsDialog, close func()) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		w.language.Get()
		cx.Env().Language()
		return core.Func(func(cx *core.Scope) core.Node { return w.localizedSettingsForm(cx, d, close) })
	})
}

func (w *workbench) localizedSettingsForm(cx *core.Scope, d *settingsDialog, close func()) core.Node {
	tr := locales.For(cx)
	settingsInterfaceSize.Provide(cx, func() core.Points { return settingsFontStyle(d.appearance.Get()).FontSize })
	query := core.NewSignal(cx, "")
	settingsQueryValue.Provide(cx, query.Get)
	settingsQuerySetter.Provide(cx, query.Set)
	settingsSearchPattern.Provide(cx, core.NewMemo(cx, func() *regexp.Regexp {
		return settingsQueryPattern(query.Get())
	}))
	search := new(core.Ref)
	sections := new(base.TreeRef)
	fullSectionItems := core.NewMemoFunc(cx, func() []base.TreeItem {
		w.externalTools.Get()
		var pluginPages []pluginSettingsPageEntry
		if w.plugins != nil {
			pluginPages = w.plugins.sortedSettingsPages()
		}
		sections := settingsSections(tr, "", d.projectRoot != "", d.fileIconThemes.Get(), w.actions)
		return appendPluginSettingsSections(sections, pluginPages, "")
	}, func(a, b []base.TreeItem) bool { return reflect.DeepEqual(a, b) })
	settingsBreadcrumbTargets.Provide(cx, func() []string {
		ancestors, _ := settingsExpandedAncestors(fullSectionItems.Get(), d.page.Get())
		return ancestors
	})
	sectionItems := core.NewMemoFunc(cx, func() []base.TreeItem {
		w.externalTools.Get()
		var pluginPages []pluginSettingsPageEntry
		if w.plugins != nil {
			pluginPages = w.plugins.sortedSettingsPages()
		}
		sections := settingsSections(tr, query.Get(), d.projectRoot != "", d.fileIconThemes.Get(), w.actions)
		return appendPluginSettingsSections(sections, pluginPages, query.Get())
	}, func(a, b []base.TreeItem) bool { return reflect.DeepEqual(a, b) })
	expanded := core.NewSignalFunc(cx, []string{}, slices.Equal)
	filteredExpansion := core.NewMemoFunc(cx, func() []string {
		return expandedSettingsSections(sectionItems.Get())
	}, slices.Equal)
	cx.Effect(func() {
		id := d.page.Get()
		items := sectionItems.Get()
		if settingsContainsPage(items, id) {
			cx.Post(func() { sections.RevealItem(id) })
		}
	})
	clearSearch := func() {
		if ancestors, found := settingsExpandedAncestors(sectionItems.Get(), d.page.Get()); found {
			expanded.Set(ancestors)
		}
	}
	settingsNavigation.Provide(cx, d.navigation)
	d.provideReset(cx)
	cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() {
		if search.HoldsFocus() && query.Get() != "" {
			query.Set("")
			return
		}
		core.TriggerBack(cx)
	})
	choosePage := func(id string) {
		if id == naturalLanguagesSettingsPage || id == spellingSettingsPage {
			d.navigation.selectPage(id)
			return
		}
		if strings.HasPrefix(id, fileIconThemePageBase) || strings.HasPrefix(id, pluginSettingsPagePrefix) {
			d.navigation.selectPage(id)
			return
		}
		switch id {
		case "appearance-and-behavior", "editor", "version-control", buildExecutionDeploymentSettingsPage, "languages", "tools":
			d.navigation.selectPage(id)
		case appearanceSettingsPage, editorColorSchemeSettingsPage, editorColorSchemeGeneralPage, editorColorSchemeLanguageDefaultsPage, systemSettingsPage, languageSettingsPage, dateFormatsPage, proxySettingsPage, updatesSettingsPage, settingsSyncPage, markdownSettingsPage, stickySettingsPage, editorTabsSettingsPage, breadcrumbsSettingsPage, inlineCompletionSettingsPage, foldingSettingsPage, gutterIconsSettingsPage, richCopySettingsPage, smartKeysSettingsPage, fileTypesSettingsPage, fileEncodingsSettingsPage, fileAndCodeTemplatesSettingsPage, liveTemplatesSettingsPage, postfixCompletionSettingsPage, inlayHintsSettingsPage, macrosSettingsPage, codeEditingSettingsPage, editorGeneralSettingsPage, editorAppearanceSettingsPage, editorFontPage, autoImportSettingsPage, completionSettingsPage, todoSettingsID, inspectionsSettingsPage, languageServersSettingsPage, schemasAndDTDsSettingsPage, jsonSchemaMappingsSettingsPage, goSettingsPage, goBuildTagsPage, goModulesPage, javaSettingsPage, jsRuntimeSettingsPage, prettierSettingsPage, oxfmtSettingsPage, biomeSettingsPage, dprintSettingsPage, pythonSettingsPage, pythonDependenciesSettingsPage, pythonInterpretersSettingsPage, pythonTestingSettingsPage, pythonProfilerSettingsPage, pythonRuffSettingsPage, pythonBlackSettingsPage, pythonDocstringsSettingsPage, pythonConsoleSettingsPage, phpSettingsPage, rubySettingsPage, typescriptSettingsPage, flutterDartSettingsPage, rustSettingsPage, zigSettingsPage, dotnetSettingsPage, cppSettingsPage, kotlinSettingsPage, swiftSettingsPage, webFrameworkSettingsPage, cucumberFrameworkSettingsPage, railsFrameworkSettingsPage, thymeleafFrameworkSettingsPage, projectTrustPage, gitSettingsPage, gitConfirmationPage, changelistsSettingsPage, commitSettingsPage, vcsMappingsSettingsPage, vcsLogSettingsPage, issueNavigationPage, shelfSettingsPage, githubSettingsPage, svnSettingsPage, terminalSettingsPage, sshSettingsPage, remoteDevelopmentSettingsPage, downloadMirrorsSettingsPage, externalToolsSettingsPage, externalDiffSettingsPage, consoleSettingsPage, compilerSettingsPage, toolchainsSettingsPage, cmakeSettingsPage, gradleSettingsPage, mavenSettingsPage, debuggerSettingsPage, debuggerDataViewsSettingsPage, debuggerSteppingSettingsPage, pythonDebuggerSettingsPage, runSettingsPage, runTargetsSettingsPage, deploymentSettingsPage, deploymentOptionsSettingsPage, keymapSettingsPage, saveActionsSettingsPage, notificationSettingsPage, presentationSettingsPage, fileIconThemesPage, fileColorsSettingsPage, scopesSettingsPage, codeStyleSettingsPage, codeStyleGeneralPage, codeStyleFormatterPage, codeStyleOtherFilesPage:
			if id == schemasAndDTDsSettingsPage {
				id = jsonSchemaMappingsSettingsPage
			}
			d.navigation.selectPage(id)
		default:
			if editorColorSchemePageIsSubpage(id) || strings.HasPrefix(id, codeStyleLanguagePagePrefix) {
				d.navigation.selectPage(id)
			}
		}
	}
	save := func(andClose bool) {
		if d.finishSpellingEdit != nil {
			d.finishSpellingEdit(false)
		}
		if d.runTargetsFlush != nil {
			d.runTargetsFlush()
		}
		if d.busy.Get() || d.draft.Get().Validate() != nil {
			return
		}
		proxy, markdown, associated := d.draft.Get(), d.markdown.Get(), d.associated.Get()
		deploymentDraft := cloneDeploymentSettingsDraft(d.deployment.Get())
		sshConfigurations := workspace.NormalizeSSHConfigurations(d.sshConfigurations.Get())
		sshSecretsDraft := maps.Clone(d.sshSecrets.Get())
		sshChanges := sshCredentialChanges(d.savedSSHConfigurations, sshConfigurations, sshSecretsDraft)
		sshDraftChanged := !slices.Equal(sshConfigurations, d.savedSSHConfigurations) || !maps.Equal(sshSecretsDraft, d.savedSSHSecrets)
		previousFTPPasswords := deploymentDraftFTPPasswords(d.savedDeployment, d.projectRoot)
		nextFTPPasswords := deploymentDraftFTPPasswords(deploymentDraft, d.projectRoot)
		deploymentFTPPasswordsChanged := !maps.Equal(previousFTPPasswords, nextFTPPasswords)
		d.message.Set("")
		finish := func() {
			defer d.applied.Update(func(revision uint64) uint64 { return revision + 1 })
			if err := w.applyAppearanceSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyFileColorsAndScopes(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applySystemSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyTerminalSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyConsoleSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyDebuggerGeneralSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyDebuggerDataViewSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyDebuggerSteppingSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyPythonDebuggerSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyRunSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyRunTargetsSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyDeploymentSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyRemoteDevelopmentSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyToolDownloadSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyExternalToolsSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyExternalDiffSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyCMakeSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyGradleSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyMavenSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyJavaSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyBuildSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if prefs := d.editorTabs.Get(); prefs != d.savedEditorTabs {
				if err := w.setEditorTabPreferences(prefs); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedEditorTabs = prefs
				d.refocusEditor = w.active.Get() != nil
			}
			if prefs := d.breadcrumbs.Get(); prefs != d.savedBreadcrumbs {
				if err := w.breadcrumbPreferences.Set(prefs); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedBreadcrumbs = prefs
			}
			if prefs := d.inlineCompletion.Get(); prefs != d.savedInlineCompletion {
				if err := w.inlineCompletionPreferences.Set(prefs); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedInlineCompletion = prefs
			}
			if prefs := d.vcsLog.Get(); prefs != d.savedVCSLog {
				if err := w.vcsLogPreferences.Set(prefs); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedVCSLog = prefs
			}
			if err := w.applyVCSMappings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyToolchainsSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if prefs := d.folding.Get(); prefs != d.savedFolding {
				if err := w.foldingPreferences.Set(prefs); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedFolding = prefs
			}
			if prefs := d.gutterIcons.Get(); prefs != d.savedGutterIcons {
				if err := w.gutterIconPreferences.Set(prefs); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedGutterIcons = prefs
			}
			if prefs := d.smartKeys.Get(); prefs != d.savedSmartKeys {
				if err := w.smartKeysPreferences.Set(prefs); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedSmartKeys = prefs
			}
			if plain := d.plainClipboard.Get(); plain != d.savedPlainClipboard {
				if err := w.plainEditorClipboard.Set(plain); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedPlainClipboard = plain
			}
			if prefs := d.codeEditing.Get(); prefs != d.savedCodeEditing {
				if err := w.codeEditingPreferences.Set(prefs); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedCodeEditing = prefs
			}
			if prefs := normalizeInlayHintPreferences(d.inlayHints.Get()); !equalInlayHintPreferences(prefs, d.savedInlayHints) {
				if err := w.inlayHintPreferences.Set(prefs); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedInlayHints = cloneInlayHintPreferences(prefs)
				d.inlayHints.Set(cloneInlayHintPreferences(prefs))
			}
			if err := w.applyEditorGeneral(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyCodeStyle(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyGoSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyJSRuntimeSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyJSFormattersSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyRustSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyZigSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyDotnetSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyCppSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyKotlinSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applySwiftSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyLanguageServersSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyPythonSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyPythonRuffSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyPythonBlackSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyPythonDocstringsSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyPythonConsoleSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyPHPSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyRubySettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyTypeScriptSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyFlutterDartSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyFrameworkSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if !reflect.DeepEqual(d.inspections.Get(), d.savedInspections) {
				if err := w.applyInspectionSettings(d); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
			}
			if err := w.applySpellingSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyFileEncodingSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyFileAndCodeTemplatesSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyLiveTemplatesSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyPostfixSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyMacroSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if prefs := d.autoImport.Get(); prefs != d.savedAutoImport {
				if err := w.autoImportPreferences.Set(prefs); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedAutoImport = prefs
			}
			if prefs := d.completion.Get(); prefs != d.savedCompletion {
				if err := w.completionPreferences.Set(prefs); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedCompletion = prefs
			}
			if prefs := workspace.NormalizeTODOSettings(d.todo.Get()); !reflect.DeepEqual(prefs, d.savedTODO) {
				if err := w.todoSettings.Set(prefs); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedTODO = prefs
				d.todo.Set(prefs)
			}
			if prefs := d.editorAppearance.Get(); prefs != d.savedEditorAppearance {
				if err := w.editorAppearancePreferences.Set(prefs); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				if prefs.NoNumbers != d.savedEditorAppearance.NoNumbers {
					w.refreshEditorTabs(func(b *buffer) bool { return b.input == nil && b.image == nil && b.hex == nil })
					d.refocusEditor = w.active.Get() != nil
				}
				d.savedEditorAppearance = prefs
			}
			if err := w.applyEditorFont(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if keymap := d.keymap.Get(); !maps.Equal(keymap, d.savedKeymap) {
				if err := w.keymap.Set(keymap); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				if !w.currentEditorGeneral.Get().WheelZoom && w.hasKeymapWheel(keymap) != w.hasKeymapWheel(d.savedKeymap) {
					w.refreshEditorTabs(func(b *buffer) bool { return b.input == nil && b.image == nil && b.hex == nil && !b.composing.Get() })
					d.refocusEditor = w.active.Get() != nil
				}
				d.savedKeymap = keymap
			}
			if actions := d.saveActions.Get(); !saveActionPreferencesEqual(actions, d.savedSaveActions) {
				if err := w.applySaveActionPreferences(d); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
			}
			if !equalJSONSchemaMappingsDraft(d.jsonSchemas.Get(), d.savedJSONSchemas) {
				if err := w.applyJSONSchemaMappings(d); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
			}
			if syncCfg := d.settingsSync.Get().Normalize(); syncCfg != d.savedSettingsSync {
				if err := w.settingsSyncConfig.Set(syncCfg); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedSettingsSync = syncCfg
				d.settingsSync.Set(syncCfg)
			}
			if prefs := d.notifications.Get(); !prefs.same(d.savedNotifications) {
				if err := w.notificationPreferences.Set(prefs); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				if !prefs.DisableSystem && d.savedNotifications.DisableSystem {
					w.cx.RequestNotificationPermission(nil)
				}
				d.savedNotifications = prefs
			}
			if prefs := d.presentation.Get(); prefs != d.savedPresentation {
				if err := w.presentationPreferences.Set(prefs); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedPresentation = prefs
			}
			if dates := d.dates.Get(); dates != d.savedDates {
				dates.Pattern = dates.pattern()
				if err := w.datePreferences.Set(dates); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedDates = dates
				d.dates.Set(dates)
			}
			if err := w.applyGitSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applySVNSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyCommitSettings(d); err != nil {
				d.message.Set(w.reason(err))
				return
			}
			if err := w.applyGitConfirmation(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if enabled := d.autoChangelists.Get(); enabled != d.savedAutoChangelists {
				if err := w.autoChangelists.Set(enabled); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedAutoChangelists = enabled
			}
			if err := w.applyIssueNavigation(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if err := w.applyShelfSettings(d); err != nil {
				d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
				return
			}
			if prefs := d.github.Get(); !reflect.DeepEqual(prefs, d.savedGitHub) {
				if err := w.githubReviewPreferences.Set(prefs.clone()); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedGitHub = prefs.clone()
			}
			if prefs := normalizeUpdatePreferences(d.updates.Get()); prefs != d.savedUpdates {
				if err := w.updatePreferences.Set(prefs); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedUpdates = prefs
				d.updates.Set(prefs)
			}
			if types := d.fileTypes.Get(); d.projectRoot != "" && !reflect.DeepEqual(types, d.savedFileTypes) {
				if err := w.setProjectFileTypes(d.projectRoot, types); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedFileTypes = types
				d.refocusEditor = true
			}
			if markdown != d.savedMarkdown {
				if err := w.markdownPreferences.Set(markdown); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedMarkdown = markdown
			}
			if d.projectRoot != "" && !slices.Equal(d.savedAssociated, associated) {
				if err := w.fileAssociations.Update(func(old map[string][]string) map[string][]string {
					next := make(map[string][]string, len(old)+1)
					maps.Copy(next, old)
					next[d.projectRoot] = associated
					return next
				}); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedAssociated = associated
			}
			if language := d.language.Get(); language != d.savedLanguage {
				if err := w.language.Set(language); err != nil {
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.savedLanguage = language
				w.cx.SetLocale(language)
			}
			if andClose {
				close()
			}
		}
		if proxy == d.savedProxy && !deploymentFTPPasswordsChanged && !sshDraftChanged && len(sshChanges) == 0 {
			finish()
			return
		}
		d.busy.Set(true)
		secrets := cx.Secrets()
		go func() {
			var err error
			if proxy != d.savedProxy && proxy.Authenticate {
				err = secrets.Set(httpProxyPasswordAccount, proxy.Password)
			}
			if err == nil && deploymentFTPPasswordsChanged {
				err = persistDeploymentFTPPasswords(secrets, previousFTPPasswords, nextFTPPasswords)
			}
			var rollbackSSH func() error
			if err == nil && (sshDraftChanged || len(sshChanges) > 0) {
				rollbackSSH, err = persistSSHSecretChanges(secrets, sshChanges)
			}
			cx.Post(func() {
				if w.settings != d {
					if rollbackSSH != nil {
						go func() { _ = rollbackSSH() }()
					}
					return
				}
				if err == nil && proxy != d.savedProxy {
					stored := proxy
					stored.Password = ""
					err = w.httpProxy.Set(stored)
				}
				if err == nil && (sshDraftChanged || len(sshChanges) > 0) {
					err = w.commitSSHConfigurationDraft(d, sshConfigurations)
				}
				if err != nil {
					if rollbackSSH != nil {
						go func() {
							rollbackErr := rollbackSSH()
							cx.Post(func() {
								if w.settings != d {
									return
								}
								d.busy.Set(false)
								d.message.Set(tr.SettingsSaveFailed(w.reason(errors.Join(err, rollbackErr))))
							})
						}()
						return
					}
					d.busy.Set(false)
					d.message.Set(tr.SettingsSaveFailed(w.reason(err)))
					return
				}
				d.busy.Set(false)
				d.savedProxy = proxy
				if w.httpProxyRuntime != nil {
					w.httpProxyRuntime.update(proxy)
				}
				w.triggerAutoSettingsSyncOnChange()
				finish()
			})
		}()
	}
	disabled := func() bool {
		return d.busy.Get() || d.draft.Get().Validate() != nil || hasInvalidSSHPortDraft(d) || hasInvalidPHPDraft(d) || d.frameworks.Get().portInvalid() || d.page.Get() == cmakeSettingsPage && d.cmakeArgumentErrors.Get() != 0 || hasInvalidJSFormatterDraft(d)
	}
	pending := func() bool {
		d.applied.Get()
		if d.runTargetsDraftRevision != nil {
			d.runTargetsDraftRevision.Get()
		}
		if d.runTargetsDraftDirty != nil && d.runTargetsDraftDirty.Get() {
			return true
		}
		encodingDraft := d.fileEncodings.Get()
		return !sameFileEncodingPreferences(encodingDraft.Global, d.savedFileEncodings.Global) ||
			encodingDraft.ProjectOverride != d.savedFileEncodings.ProjectOverride ||
			encodingDraft.ProjectOverride && !sameFileEncodingPreferences(encodingDraft.Project, d.savedFileEncodings.Project) ||
			d.appearance.Get() != d.savedAppearance || !reflect.DeepEqual(d.editorSchemes.Get(), d.savedEditorSchemes) ||
			d.editorHighlight.Get() != d.savedEditorHighlight ||
			!reflect.DeepEqual(d.uiThemes.Get(), d.savedUIThemes) || !reflect.DeepEqual(d.uiThemePlugins.Get(), d.savedUIThemePlugins) || d.fileIconThemesPending() || d.fileColors.Get().dirty(d.savedFileColors) ||
			d.scopes.Get().dirty(d.savedScopes) || !sameSpellingDraft(d.spelling.Get(), d.savedSpelling) ||
			d.system.Get() != d.savedSystem || d.dates.Get() != d.savedDates ||
			d.language.Get() != d.savedLanguage || d.terminal.Get().dirty(d.savedTerminal) || d.console.Get().dirty(d.savedConsole) ||
			d.debuggerGeneral.Get().dirty(d.savedDebuggerGeneral) ||
			d.debuggerDataViews.Get().dirty(d.savedDebuggerDataViews) ||
			d.debuggerStepping.Get().dirty(d.savedDebuggerStepping) ||
			d.pythonDebugger.Get().dirty(d.savedPythonDebugger) ||
			d.run.Get().dirty(d.savedRun) ||
			d.runTargets.Get().dirty(d.savedRunTargets) ||
			!slices.Equal(d.sshConfigurations.Get(), d.savedSSHConfigurations) || !maps.Equal(d.sshSecrets.Get(), d.savedSSHSecrets) ||
			!equalRemoteDevelopmentPreferences(d.remoteDevelopment.Get(), d.savedRemoteDevelopment) || d.remoteProjectPath.Get() != d.savedRemoteDevelopment.ProjectPath ||
			d.toolDownloads.Get() != d.savedToolDownloads ||
			!reflect.DeepEqual(d.externalTools.Get(), d.savedExternalTools) ||
			d.externalDiff.Get() != d.savedExternalDiff ||
			d.deployment.Get().dirty(d.savedDeployment) ||
			d.cmake.Get().dirty(d.savedCMake) || d.cmakeEnvironmentDraftsDirty() ||
			d.gradle.Get().dirty(d.savedGradle) ||
			d.maven.Get().dirty(d.savedMaven) ||
			d.java.Get().dirty(d.savedJava) ||
			d.build.Get().dirty(d.savedBuild) ||
			!maps.Equal(d.keymap.Get(), d.savedKeymap) ||
			!saveActionPreferencesEqual(d.saveActions.Get(), d.savedSaveActions) ||
			!equalJSONSchemaMappingsDraft(d.jsonSchemas.Get(), d.savedJSONSchemas) ||
			d.settingsSync.Get().Normalize() != d.savedSettingsSync ||
			!d.notifications.Get().same(d.savedNotifications) || d.presentation.Get() != d.savedPresentation ||
			d.draft.Get() != d.savedProxy || d.markdown.Get() != d.savedMarkdown || d.editorTabs.Get() != d.savedEditorTabs ||
			d.breadcrumbs.Get() != d.savedBreadcrumbs || d.inlineCompletion.Get() != d.savedInlineCompletion ||
			d.vcsLog.Get() != d.savedVCSLog || !equalVCSMappings(normalizeVCSMappings(d.vcsMappings.Get()), d.savedVCSMappings) ||
			!slices.Equal(normalizeToolchainConfigs(d.toolchains.Get()), d.savedToolchains) ||
			d.folding.Get() != d.savedFolding || d.gutterIcons.Get() != d.savedGutterIcons || d.plainClipboard.Get() != d.savedPlainClipboard ||
			d.smartKeys.Get() != d.savedSmartKeys ||
			d.codeEditing.Get() != d.savedCodeEditing || !equalInlayHintPreferences(d.inlayHints.Get(), d.savedInlayHints) || d.editorGeneral.Get().changes(d.savedEditorGeneral) || d.codeStyle.Get().dirty(d.savedCodeStyle) || d.autoImport.Get() != d.savedAutoImport ||
			d.goSettings.Get().changes(d.savedGoSettings) || d.jsRuntime.Get().dirty(d.savedJSRuntime) || d.jsFormatters.Get().dirty(d.savedJSFormatters) || d.rust.Get().dirty(d.savedRust) || d.zig.Get().dirty(d.savedZig) || d.dotnet.Get().dirty(d.savedDotnet) || d.cpp.Get().dirty(d.savedCpp) || d.kotlin.Get().dirty(d.savedKotlin) || d.swift.Get().dirty(d.savedSwift) ||
			d.languageServers.Get().dirty(d.savedLanguageServers) || d.python.Get().dirty(d.savedPython) ||
			d.pythonRuff.Get().dirty(d.savedPythonRuff) || d.pythonBlack.Get().dirty(d.savedPythonBlack) || d.pythonDocstrings.Get().dirty(d.savedPythonDocstrings) || d.pythonConsole.Get().dirty(d.savedPythonConsole) ||
			d.php.Get().dirty(d.savedPHP) || d.ruby.Get().dirty(d.savedRuby) || d.typescript.Get().dirty(d.savedTypeScript) || d.flutterDart.Get().dirty(d.savedFlutterDart) ||
			d.frameworks.Get().dirty(d.savedFrameworks) ||
			!reflect.DeepEqual(d.inspections.Get(), d.savedInspections) || d.completion.Get() != d.savedCompletion || d.editorAppearance.Get() != d.savedEditorAppearance || d.editorFont.Get().dirty(d.savedEditorFont) ||
			!reflect.DeepEqual(workspace.NormalizeTODOSettings(d.todo.Get()), d.savedTODO) || d.git.Get().changed(d.savedGit) || d.svn.Get().changed(d.savedSVN) ||
			d.autoChangelists.Get() != d.savedAutoChangelists || d.commit.Get().changed(d.savedCommit) || d.gitConfirmation.Get().changed(d.savedGitConfirmation) ||
			d.issueNavigation.Get().dirty(d.savedIssueNavigation) || d.shelf.Get().changed(d.savedShelf) ||
			!reflect.DeepEqual(d.github.Get(), d.savedGitHub) || d.updates.Get() != d.savedUpdates ||
			!slices.Equal(d.associated.Get(), d.savedAssociated) || !reflect.DeepEqual(d.fileTypes.Get(), d.savedFileTypes) ||
			!reflect.DeepEqual(d.fileAndCodeTemplates.Get(), d.savedFileAndCodeTemplates) ||
			!reflect.DeepEqual(d.liveTemplates.Get(), d.savedLiveTemplates) ||
			!postfix.EqualSettings(d.postfix.Get(), d.savedPostfix) || !macroSettingsDraftIsSaved(d)
	}
	buttonStyle := core.Style{MinWidth: core.Pt(72), CornerRadius: 4}
	accept := ui.Button{TestID: "settings.ok", Text: tr.Ok(), Style: buttonStyle, Disabled: disabled, OnPress: func() { save(true) }}
	cancel := ui.Button{TestID: "settings.cancel", Text: tr.Cancel(), Style: buttonStyle, Variant: ui.ButtonOutline, Disabled: d.busy.Get, OnPress: close}
	apply := ui.Button{TestID: "settings.apply", Text: tr.Apply(), Style: buttonStyle, Variant: ui.ButtonOutline,
		Disabled: func() bool { return disabled() || !pending() }, OnPress: func() { save(false) }}
	buttons := []core.Node{accept, cancel, apply}
	if cx.Env().OS() == core.OSMacOS {
		buttons = []core.Node{cancel, apply, accept}
	}
	return core.View{Style: fill, Children: []core.Node{
		core.View{Style: row.Merge(fill).Merge(core.Style{AlignItems: core.AlignStretch}), Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pct(29), MinWidth: core.Pt(145), Borders: core.Edges{Right: 1}, FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} }, Children: []core.Node{
					settingsSearch(cx, search, query, clearSearch),
					base.Tree{TestID: "settings.sections", Ref: sections, Label: tr.Settings(), Style: fill, EstimatedSize: w.metrics().row,
						Items: sectionItems.Get,
						Expanded: func() []string {
							if strings.TrimSpace(query.Get()) != "" {
								return filteredExpansion.Get()
							}
							return expanded.Get()
						},
						OnExpandedChange: func(ids []string) {
							if strings.TrimSpace(query.Get()) == "" {
								expanded.Set(ids)
							}
						},
						Row:       settingsTreeRow,
						ItemStyle: core.Style{Height: core.Pt(w.metrics().row)},
						ItemStyleFunc: func() core.Style {
							p := cx.Palette()
							return core.Style{Hover: &core.Style{Background: p.Colors["treeHover"]},
								AriaSelected: &core.Style{Background: p.Selection}}
						},
						Selected:         func() *string { id := d.page.Get(); return &id },
						OnSelectedChange: choosePage, OnAction: choosePage,
					},
				}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				page := d.page.Get()
				if id, ok := strings.CutPrefix(page, fileIconThemePageBase); ok {
					return w.settingsFileIconThemeOptions(cx, d, id)
				}
				if strings.HasPrefix(page, pluginSettingsPagePrefix) {
					return w.pluginSettingsPageView(cx, d, page)
				}
				switch page {
				case "appearance-and-behavior", "editor", "version-control", buildExecutionDeploymentSettingsPage, "languages", "tools":
					return w.settingsGroupOverviewView(cx, d, page, fullSectionItems.Get())
				case appearanceSettingsPage:
					return w.appearanceSettingsView(cx, d)
				case editorColorSchemeSettingsPage, editorColorSchemeGeneralPage, editorColorSchemeLanguageDefaultsPage:
					return w.editorColorSchemeSettingsView(cx, d)
				case fileIconThemesPage:
					return w.pluginsSettingsView(cx, d)
				case fileColorsSettingsPage:
					return w.fileColorsView(cx, d)
				case scopesSettingsPage:
					return w.scopesView(cx, d)
				case systemSettingsPage:
					return w.systemSettingsView(cx, d)
				case dateFormatsPage:
					return dateFormatsView(cx, d.dates)
				case languageSettingsPage:
					return w.languageSettingsView(cx, d.language)
				case markdownSettingsPage:
					return w.markdownSettingsView(cx, d)
				case stickySettingsPage:
					return stickySettingsView(cx, d)
				case codeEditingSettingsPage:
					return codeEditingSettingsView(cx, d)
				case inlayHintsSettingsPage:
					return w.inlayHintsSettingsView(cx, d)
				case editorGeneralSettingsPage:
					return w.editorGeneralSettingsView(cx, d)
				case codeStyleSettingsPage:
					return w.codeStyleSettingsViewWithTab(cx, d, "general")
				case codeStyleGeneralPage:
					return w.codeStyleSettingsViewWithTab(cx, d, "general")
				case codeStyleFormatterPage:
					return w.codeStyleSettingsViewWithTab(cx, d, "formatter")
				case codeStyleOtherFilesPage:
					return w.codeStyleOtherFilesSettingsView(cx, d)
				case inspectionsSettingsPage:
					return w.inspectionsSettingsView(cx, d)
				case naturalLanguagesSettingsPage:
					return naturalLanguagesSettingsView(cx)
				case spellingSettingsPage:
					return w.spellingSettingsView(cx, d)
				case fileEncodingsSettingsPage:
					return w.fileEncodingSettingsView(cx, d)
				case fileAndCodeTemplatesSettingsPage:
					return w.fileAndCodeTemplatesSettingsView(cx, d)
				case liveTemplatesSettingsPage:
					return w.liveTemplatesSettingsView(cx, d)
				case postfixCompletionSettingsPage:
					return w.postfixCompletionSettingsView(cx, d)
				case macrosSettingsPage:
					return w.macrosSettingsView(cx, d)
				case autoImportSettingsPage:
					return w.autoImportSettingsView(cx, d.autoImport)
				case completionSettingsPage:
					return completionSettingsView(cx, d.completion)
				case todoSettingsID:
					return w.todoSettingsView(cx, d.todo)
				case editorAppearanceSettingsPage:
					return w.editorAppearanceSettingsView(cx, d.editorAppearance)
				case editorFontPage:
					return w.editorFontView(cx, d)
				case goSettingsPage:
					return w.goSDKSettingsView(cx, d)
				case goBuildTagsPage:
					return w.goBuildTagsView(cx, d)
				case goModulesPage:
					return goModulesSettingsView(cx, d)
				case jsRuntimeSettingsPage:
					return w.jsRuntimeSettingsView(cx, d)
				case prettierSettingsPage:
					return w.prettierSettingsView(cx, d)
				case oxfmtSettingsPage:
					return w.oxfmtSettingsView(cx, d)
				case biomeSettingsPage:
					return w.biomeSettingsView(cx, d)
				case dprintSettingsPage:
					return w.dprintSettingsView(cx, d)
				case rustSettingsPage:
					return w.rustSettingsView(cx, d)
				case zigSettingsPage:
					return w.zigSettingsView(cx, d)
				case dotnetSettingsPage:
					return w.dotnetSettingsView(cx, d)
				case cppSettingsPage:
					return w.cppSettingsView(cx, d)
				case kotlinSettingsPage:
					return w.kotlinSettingsView(cx, d)
				case swiftSettingsPage:
					return w.swiftSettingsView(cx, d)
				case languageServersSettingsPage:
					return w.languageServersSettingsView(cx, d)
				case pythonSettingsPage:
					return w.settingsGroupOverviewView(cx, d, pythonSettingsPage, fullSectionItems.Get())
				case pythonDependenciesSettingsPage:
					return w.pythonSettingsView(cx, d)
				case pythonInterpretersSettingsPage:
					return w.pythonInterpretersSettingsView(cx, d)
				case pythonTestingSettingsPage:
					return w.pythonTestingSettingsView(cx, d)
				case pythonProfilerSettingsPage:
					return w.pythonProfilerSettingsView(cx, d)
				case pythonRuffSettingsPage:
					return w.pythonRuffSettingsView(cx, d)
				case pythonBlackSettingsPage:
					return w.pythonBlackSettingsView(cx, d)
				case pythonDocstringsSettingsPage:
					return w.pythonDocstringsSettingsView(cx, d)
				case pythonConsoleSettingsPage:
					return w.pythonConsoleSettingsView(cx, d)
				case phpSettingsPage:
					return w.phpSettingsView(cx, d)
				case rubySettingsPage:
					return w.rubySettingsView(cx, d)
				case typescriptSettingsPage:
					return w.typescriptSettingsView(cx, d)
				case flutterDartSettingsPage:
					return w.flutterDartSettingsView(cx, d)
				case webFrameworkSettingsPage:
					return w.webFrameworkSettingsView(cx, d)
				case cucumberFrameworkSettingsPage:
					return w.cucumberFrameworkSettingsView(cx, d)
				case railsFrameworkSettingsPage:
					return w.railsFrameworkSettingsView(cx, d)
				case thymeleafFrameworkSettingsPage:
					return w.thymeleafFrameworkSettingsView(cx, d)
				case editorTabsSettingsPage:
					return w.editorTabsSettingsView(cx, d.editorTabs)
				case breadcrumbsSettingsPage:
					return breadcrumbsSettingsView(cx, d.breadcrumbs)
				case inlineCompletionSettingsPage:
					return inlineCompletionSettingsView(cx, d.inlineCompletion)
				case foldingSettingsPage:
					return w.foldingSettingsView(cx, d.folding)
				case gutterIconsSettingsPage:
					return gutterIconsSettingsView(cx, d.gutterIcons)
				case smartKeysSettingsPage:
					return w.smartKeysSettingsView(cx, d.smartKeys)
				case richCopySettingsPage:
					return richCopySettingsView(cx, d.plainClipboard)
				case fileTypesSettingsPage:
					return fileTypesSettingsView(cx, d)
				case projectTrustPage:
					return w.trustSettingsView(cx)
				case gitSettingsPage:
					return w.gitSettingsView(cx, d)
				case gitConfirmationPage:
					return w.gitConfirmationView(cx, d)
				case changelistsSettingsPage:
					return changelistsSettingsView(cx, d)
				case commitSettingsPage:
					return commitSettingsView(cx, d)
				case vcsMappingsSettingsPage:
					return w.vcsMappingsSettingsView(cx, d)
				case vcsLogSettingsPage:
					return vcsLogSettingsView(cx, d.vcsLog)
				case issueNavigationPage:
					return issueNavigationView(cx, d)
				case shelfSettingsPage:
					return shelfSettingsView(cx, d)
				case githubSettingsPage:
					return w.githubSettingsView(cx, d)
				case svnSettingsPage:
					return w.svnSettingsView(cx, d)
				case updatesSettingsPage:
					return w.updateSettingsView(cx, d)
				case settingsSyncPage:
					return w.settingsSyncView(cx, d)
				case schemasAndDTDsSettingsPage, jsonSchemaMappingsSettingsPage:
					return w.jsonSchemaMappingsSettingsView(cx, d)
				case terminalSettingsPage:
					return w.terminalSettingsView(cx, d)
				case sshSettingsPage:
					return w.sshSettingsView(cx, d)
				case remoteDevelopmentSettingsPage:
					return w.remoteDevelopmentSettingsView(cx, d)
				case downloadMirrorsSettingsPage:
					return w.downloadMirrorsSettingsView(cx, d)
				case externalToolsSettingsPage:
					return w.externalToolsSettingsView(cx, d)
				case externalDiffSettingsPage:
					return w.externalDiffSettingsView(cx, d)
				case consoleSettingsPage:
					return w.consoleSettingsView(cx, d)
				case compilerSettingsPage:
					return w.compilerSettingsView(cx, d)
				case toolchainsSettingsPage:
					return w.toolchainsSettingsView(cx, d)
				case cmakeSettingsPage:
					return w.cmakeSettingsView(cx, d)
				case gradleSettingsPage:
					return w.gradleSettingsView(cx, d)
				case mavenSettingsPage:
					return w.mavenSettingsView(cx, d)
				case javaSettingsPage:
					return w.javaSettingsView(cx, d)
				case debuggerSettingsPage:
					return w.debuggerSettingsView(cx, d)
				case debuggerDataViewsSettingsPage:
					return w.debuggerDataViewsSettingsView(cx, d)
				case debuggerSteppingSettingsPage:
					return w.debuggerSteppingSettingsView(cx, d)
				case pythonDebuggerSettingsPage:
					return w.pythonDebuggerSettingsView(cx, d)
				case runSettingsPage:
					return w.runSettingsView(cx, d)
				case runTargetsSettingsPage:
					return w.runTargetsSettingsView(cx, d)
				case deploymentSettingsPage:
					return w.deploymentSettingsView(cx, d)
				case deploymentOptionsSettingsPage:
					return w.deploymentOptionsSettingsView(cx, d)
				case keymapSettingsPage:
					return w.keymapSettingsView(cx, d)
				case saveActionsSettingsPage:
					return saveActionsSettingsView(cx, d.saveActions, d.projectRoot)
				case notificationSettingsPage:
					return w.notificationSettingsView(cx, d.notifications)
				case presentationSettingsPage:
					return w.presentationSettingsView(cx, d.presentation)
				default:
					if editorColorSchemePageIsSubpage(page) {
						return w.editorColorSchemeSettingsView(cx, d)
					}
					if strings.HasPrefix(page, codeStyleLanguagePagePrefix) {
						id := codeStyleLanguageID(page)
						return w.codeStyleLanguageSettingsView(cx, d, id, codeStyleLanguageLabel(tr, id), false)
					}
					return core.View{Style: fill, Children: []core.Node{
						settingsBreadcrumb(cx, tr.AppearanceAndBehavior, tr.SystemSettings, tr.HttpProxy),
						w.httpProxySettingsForm(cx, d),
					}}
				}
			}),
		}},
		notice(cx, "settings.error", d.message),
		core.View{TestID: "settings.buttons", Style: row.Merge(core.Style{JustifyContent: core.JustifyEnd, Gap: 12, Padding: core.Symmetric(12, 16)}), Children: buttons},
	}}
}

func settingsPage(cx *core.Scope, id string, breadcrumb []func() string, fields ...core.Node) core.Node {
	return settingsPageWithHeader(id, settingsBreadcrumb(cx, breadcrumb...), fields...)
}

func settingsPageWithHeader(id string, header core.Node, fields ...core.Node) core.Node {
	return paddedSettingsPage(id, header, core.Edges{Top: 6, Left: 38, Right: 24, Bottom: 20}, fields...)
}

func paddedSettingsPage(id string, header core.Node, padding core.Edges, fields ...core.Node) core.Node {
	return core.View{TestID: id, Style: fill, Children: []core.Node{
		header,
		core.Scroll{TestID: id + ".scroll", Style: fill, Children: []core.Node{
			core.View{Style: core.Style{Gap: 10, AlignItems: core.AlignStart, Padding: padding}, Children: fields},
		}},
	}}
}

func settingsBreadcrumb(cx *core.Scope, path ...func() string) core.Node {
	return settingsBreadcrumbWithActions(cx, nil, path...)
}

func settingsBreadcrumbWithActionsResponsive(cx *core.Scope, controls core.Node, path ...func() string) core.Node {
	width := core.NewSignal[core.Points](cx, 600)
	history := settingsNavigation.Use(cx)
	var reset, historyControls core.Node
	if history != nil {
		reset = settingsResetButton(cx)
		historyControls = history.controls(cx)
	}
	pathNodes := func(currentOnly bool) []core.Node {
		first := 0
		if currentOnly && len(path) > 0 {
			first = len(path) - 1
		}
		var targets []string
		if fn := settingsBreadcrumbTargets.Use(cx); fn != nil {
			targets = fn()
		}
		var nodes []core.Node
		for i := first; i < len(path); i++ {
			if i > first {
				nodes = append(nodes, icons.View(icons.ChevronRight, 12, role(cx, "textMuted")))
			}
			isCurrent := i == len(path)-1
			if !isCurrent && history != nil && i < len(targets) && targets[i] != "" {
				target := targets[i]
				labelFn := path[i]
				nodes = append(nodes, base.Button{
					TestID:    "settings.breadcrumb.parent." + target,
					Role:      core.RoleLink,
					LabelFunc: labelFn,
					OnPress:   func(core.PressEvent) { history.selectPage(target) },
					Style:     core.Style{MinWidth: core.Pt(0), FlexShrink: core.Shrink(1), Padding: core.Symmetric(1, 2), CornerRadius: 3},
					StyleFunc: func() core.Style {
						return core.Style{Color: role(cx, "textMuted")(), Hover: &core.Style{Color: role(cx, "link")()}}
					},
					Children: []core.Node{core.Text{ContentFunc: labelFn, MaxLines: 1,
						Style: core.Style{FontWeight: ui.Medium, TextOverflow: core.EllipsizeTail}}},
				})
				continue
			}
			testID := ""
			if isCurrent {
				testID = "settings.breadcrumb.current"
			}
			nodes = append(nodes, core.Text{TestID: testID, ContentFunc: path[i], MaxLines: 1,
				Style:     core.Style{FontWeight: ui.Medium, MinWidth: core.Pt(0), FlexShrink: core.Shrink(1), TextOverflow: core.EllipsizeTail},
				StyleFunc: ui.Colored(role(cx, "strong"))})
		}
		return nodes
	}
	return core.View{TestID: "settings.breadcrumb", Role: core.RoleHeader,
		OnLayout: func(bounds core.Bounds) { width.Set(bounds.Size.Width) },
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			if width.Get() <= 420 {
				firstRow := []core.Node{core.View{Style: row.Merge(core.Style{MinWidth: core.Pt(0), FlexGrow: 1, FlexShrink: core.Shrink(1), Gap: 4}),
					Children: pathNodes(true)}}
				if reset != nil {
					firstRow = append(firstRow, reset)
				}
				if historyControls != nil {
					firstRow = append(firstRow, historyControls)
				}
				rows := []core.Node{core.View{Style: row.Merge(core.Style{Gap: 4, MinWidth: core.Pt(0), AlignItems: core.AlignCenter}), Children: firstRow}}
				if controls != nil {
					rows = append(rows, core.View{Style: row.Merge(core.Style{Gap: 4, MinWidth: core.Pt(0), AlignItems: core.AlignCenter}),
						Children: []core.Node{controls}})
				}
				return core.View{Style: core.Style{Width: core.Pct(100), Direction: core.Column, Gap: 4,
					Padding: core.Edges{Left: 4, Right: 4, Top: 4, Bottom: 4}}, Children: rows}
			}
			children := []core.Node{core.View{Style: row.Merge(core.Style{MinWidth: core.Pt(0), FlexShrink: core.Shrink(1), Gap: 4}),
				Children: pathNodes(false)}}
			if history != nil {
				children = append(children, core.View{Style: fill})
				if reset != nil {
					children = append(children, reset)
				}
				if controls != nil {
					children = append(children, controls)
				}
				children = append(children, historyControls)
			}
			return core.View{Style: row.Merge(core.Style{Width: core.Pct(100), MinHeight: core.Pt(40), Padding: core.Edges{Left: 20, Right: 12}, Gap: 4}),
				Children: children}
		})}}
}

func settingsBreadcrumbWithActions(cx *core.Scope, controls core.Node, path ...func() string) core.Node {
	history := settingsNavigation.Use(cx)
	var targets []string
	if fn := settingsBreadcrumbTargets.Use(cx); fn != nil {
		targets = fn()
	}
	var children []core.Node
	for i, label := range path {
		if i > 0 {
			children = append(children, icons.View(icons.ChevronRight, 12, role(cx, "textMuted")))
		}
		isCurrent := i == len(path)-1
		if !isCurrent && history != nil && i < len(targets) && targets[i] != "" {
			target := targets[i]
			labelFn := label
			children = append(children, base.Button{
				TestID:    "settings.breadcrumb.parent." + target,
				Role:      core.RoleLink,
				LabelFunc: labelFn,
				OnPress:   func(core.PressEvent) { history.selectPage(target) },
				Style:     core.Style{MinWidth: core.Pt(0), FlexShrink: core.Shrink(1), Padding: core.Symmetric(1, 2), CornerRadius: 3},
				StyleFunc: func() core.Style {
					return core.Style{Color: role(cx, "textMuted")(), Hover: &core.Style{Color: role(cx, "link")()}}
				},
				Children: []core.Node{core.Text{ContentFunc: labelFn, Style: core.Style{FontWeight: ui.Medium}}},
			})
			continue
		}
		children = append(children, core.Text{ContentFunc: label, Style: core.Style{FontWeight: ui.Medium, MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)},
			StyleFunc: ui.Colored(role(cx, "strong"))})
	}
	if history != nil {
		children = append(children, core.View{Style: fill})
		if reset := settingsResetButton(cx); reset != nil {
			children = append(children, reset)
		}
		if controls != nil {
			children = append(children, controls)
		}
		children = append(children, history.controls(cx))
	}
	return core.View{Role: core.RoleHeader, Style: row.Merge(core.Style{MinHeight: core.Pt(40), Padding: core.Edges{Left: 20, Right: 12}, Gap: 4}),
		Children: children}
}

func (w *workbench) settingsGroupOverviewView(cx *core.Scope, d *settingsDialog, groupID string, tree []base.TreeItem) core.Node {
	tr := locales.For(cx)
	var breadcrumbs []func() string
	var desc func() string
	switch groupID {
	case "appearance-and-behavior":
		breadcrumbs, desc = []func() string{tr.AppearanceAndBehavior}, tr.SettingsGroupDescAppearance
	case "editor":
		breadcrumbs, desc = []func() string{tr.EditorSettings}, tr.SettingsGroupDescEditor
	case "version-control":
		breadcrumbs, desc = []func() string{tr.VersionControlSettings}, tr.SettingsGroupDescVcs
	case buildExecutionDeploymentSettingsPage:
		breadcrumbs, desc = []func() string{tr.SettingsBuildExecutionDeployment}, tr.SettingsGroupDescBuild
	case "languages":
		breadcrumbs, desc = []func() string{tr.LanguagesFrameworks}, tr.SettingsGroupDescLanguages
	case "tools":
		breadcrumbs, desc = []func() string{tr.ToolsMenu}, tr.SettingsGroupDescTools
	case pythonSettingsPage:
		breadcrumbs, desc = []func() string{tr.LanguagesFrameworks, tr.SettingsPython}, tr.SettingsGroupDescPython
	default:
		breadcrumbs = []func() string{func() string { return groupID }}
	}
	var children []base.TreeItem
	var findChildren func([]base.TreeItem) []base.TreeItem
	findChildren = func(items []base.TreeItem) []base.TreeItem {
		for _, item := range items {
			if item.ID == groupID {
				return item.Children
			}
			if found := findChildren(item.Children); found != nil {
				return found
			}
		}
		return nil
	}
	children = findChildren(tree)
	fields := make([]core.Node, 0, len(children)+1)
	if desc != nil {
		fields = append(fields, core.Text{
			TestID:      "settings.group.description",
			ContentFunc: desc,
			Style:       core.Style{MaxWidth: core.Pt(600), LineHeight: 19, Margin: core.Edges{Bottom: 6}},
			StyleFunc:   ui.Colored(role(cx, "textMuted")),
		})
	}
	for _, child := range children {
		childID := child.ID
		childLabel := child.Label
		fields = append(fields, base.Button{
			TestID: "settings.group.link." + childID,
			Role:   core.RoleLink,
			Label:  childLabel,
			OnPress: func(core.PressEvent) {
				d.navigation.selectPage(childID)
			},
			Style: core.Style{Padding: core.Symmetric(3, 4), CornerRadius: 4, AlignSelf: core.AlignStart},
			StyleFunc: func() core.Style {
				return core.Style{Color: role(cx, "link")(), Hover: &core.Style{Background: role(cx, "treeHover")(), Color: role(cx, "strong")()}}
			},
			Children: []core.Node{core.Text{Content: childLabel}},
		})
	}
	return settingsPage(cx, "settings.group."+groupID, breadcrumbs, fields...)
}

func settingsSectionTitle(cx *core.Scope, label func() string) core.View {
	return core.View{Style: row.Merge(core.Style{Gap: 8, AlignSelf: core.AlignStretch, Margin: core.Edges{Top: 18, Left: -18}}), Children: []core.Node{
		core.Text{Role: core.RoleHeader, ContentFunc: label},
		core.View{Style: core.Style{Height: core.Pt(1), FlexGrow: 1}, StyleFunc: ui.Filled(role(cx, "line"))},
	}}
}

func settingsTreeRow(cx *core.Scope, item base.TreeRow) core.Node {
	tr := locales.For(cx)
	return core.View{Style: row.Merge(core.Style{Height: core.Pct(100), Gap: 4}),
		StyleFunc: func() core.Style {
			return core.Style{Padding: core.Edges{Left: 12 + 16*core.Points(item.Entry().Depth), Right: 8}}
		},
		Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pt(12), FlexShrink: core.NoShrink}, Children: []core.Node{
				core.Show{When: func() bool { return item.Entry().Folder }, Then: func(cx *core.Scope) core.Node {
					return base.Button{NoFocus: true, LabelFunc: func() string {
						name := item.Entry().Label
						if item.Expanded() {
							return tr.SettingsCollapseSection(name)
						}
						return tr.SettingsExpandSection(name)
					}, OnPress: func(core.PressEvent) {
						item.Toggle()
						item.TakeKeys()
					}, Children: []core.Node{icons.ViewOf(func() icons.Name {
						if item.Expanded() {
							return icons.ChevronDown
						}
						return icons.ChevronRight
					}, 12, role(cx, "textMuted"))}}
				}},
			}},
			core.Text{SpansFunc: func() []core.Span { return settingsMatchSpans(cx, item.Entry().Label) }, MaxLines: 1, Style: core.Style{FlexShrink: core.Shrink(1)},
				StyleFunc: func() core.Style {
					if item.Entry().Depth == 0 {
						return core.Style{FontWeight: ui.Medium, Color: role(cx, "strong")()}
					}
					return core.Style{}
				}},
		}}
}

func settingsSections(tr locales.Messages, query string, hasProject bool, iconThemes fileIconThemeSettings, actions actionCatalog) []base.TreeItem {
	proxy := base.TreeItem{ID: proxySettingsPage, Label: tr.HttpProxy()}
	presentation := base.TreeItem{ID: presentationSettingsPage, Label: tr.SettingsPresentation()}
	appearance := base.TreeItem{ID: appearanceSettingsPage, Label: tr.Appearance(), Children: []base.TreeItem{presentation}}
	language := base.TreeItem{ID: languageSettingsPage, Label: tr.SettingsLanguageAndRegion()}
	dates := base.TreeItem{ID: dateFormatsPage, Label: tr.SettingsDateFormats()}
	updates := base.TreeItem{ID: updatesSettingsPage, Label: tr.SettingsUpdates()}
	settingsSync := base.TreeItem{ID: settingsSyncPage, Label: tr.SettingsSyncTitle()}
	system := base.TreeItem{ID: systemSettingsPage, Label: tr.SystemSettings(), Children: []base.TreeItem{language, dates, proxy, updates, settingsSync}}
	notifications := base.TreeItem{ID: notificationSettingsPage, Label: tr.Notifications()}
	fileColors := base.TreeItem{ID: fileColorsSettingsPage, Label: tr.SettingsFileColors()}
	scopes := base.TreeItem{ID: scopesSettingsPage, Label: tr.SettingsScopes()}
	trust := base.TreeItem{ID: projectTrustPage, Label: tr.ProjectTrustSettings()}
	behavior := base.TreeItem{ID: "appearance-and-behavior", Label: tr.AppearanceAndBehavior(), Children: []base.TreeItem{appearance, system, fileColors, scopes, trust, notifications}}
	markdown := base.TreeItem{ID: markdownSettingsPage, Label: "Markdown"}
	sticky := base.TreeItem{ID: stickySettingsPage, Label: tr.StickyLines()}
	code := base.TreeItem{ID: codeEditingSettingsPage, Label: tr.CodeEditing()}
	colorScheme := base.TreeItem{ID: editorColorSchemeSettingsPage, Label: tr.SettingsColorScheme(), Children: editorColorSchemeSubpages(tr)}
	codeStyleChildren := []base.TreeItem{
		{ID: codeStyleOtherFilesPage, Label: tr.SettingsCodeStyleOtherFileTypes()},
	}
	for _, id := range codeStyleLanguagePageIDs() {
		codeStyleChildren = append(codeStyleChildren, base.TreeItem{ID: codeStyleLanguagePage(id), Label: codeStyleLanguageLabel(tr, id)()})
	}
	codeStyle := base.TreeItem{ID: codeStyleSettingsPage, Label: tr.SettingsCodeStyle(), Children: codeStyleChildren}
	tabs := base.TreeItem{ID: editorTabsSettingsPage, Label: tr.EditorTabs()}
	breadcrumbs := base.TreeItem{ID: breadcrumbsSettingsPage, Label: tr.SettingsBreadcrumbs()}
	folding := base.TreeItem{ID: foldingSettingsPage, Label: tr.SettingsCodeFolding()}
	gutterIcons := base.TreeItem{ID: gutterIconsSettingsPage, Label: tr.SettingsGutterIcons()}
	richCopy := base.TreeItem{ID: richCopySettingsPage, Label: tr.SettingsRichCopy()}
	smartKeys := base.TreeItem{ID: smartKeysSettingsPage, Label: tr.SettingsSmartKeys()}
	autoImport := base.TreeItem{ID: autoImportSettingsPage, Label: tr.SettingsAutoImport()}
	completion := base.TreeItem{ID: completionSettingsPage, Label: tr.SettingsCodeCompletion()}
	inspections := base.TreeItem{ID: inspectionsSettingsPage, Label: tr.SettingsInspections()}
	spelling := base.TreeItem{ID: spellingSettingsPage, Label: tr.SettingsSpelling()}
	naturalLanguages := base.TreeItem{ID: naturalLanguagesSettingsPage, Label: tr.SettingsNaturalLanguages(), Children: []base.TreeItem{spelling}}
	fileEncodings := base.TreeItem{ID: fileEncodingsSettingsPage, Label: tr.SettingsFileEncodings()}
	fileAndCodeTemplates := base.TreeItem{ID: fileAndCodeTemplatesSettingsPage, Label: tr.SettingsFileAndCodeTemplates()}
	liveTemplates := base.TreeItem{ID: liveTemplatesSettingsPage, Label: tr.SettingsLiveTemplates()}
	postfixCompletion := base.TreeItem{ID: postfixCompletionSettingsPage, Label: tr.SettingsPostfixCompletion()}
	todo := base.TreeItem{ID: todoSettingsID, Label: tr.Todo()}
	editorAppearance := base.TreeItem{ID: editorAppearanceSettingsPage, Label: tr.Appearance()}
	inlineCompletion := base.TreeItem{ID: inlineCompletionSettingsPage, Label: tr.SettingsInlineCompletion()}
	general := base.TreeItem{ID: editorGeneralSettingsPage, Label: tr.GeneralSettings(), Children: []base.TreeItem{
		autoImport, editorAppearance, breadcrumbs, completion, folding, tabs, gutterIcons, inlineCompletion, postfixCompletion, richCopy, smartKeys, sticky,
	}}
	font := base.TreeItem{ID: editorFontPage, Label: tr.SettingsEditorFont()}
	editor := base.TreeItem{ID: "editor", Label: tr.EditorSettings(), Children: []base.TreeItem{
		general, code, font, colorScheme, codeStyle, inspections, fileAndCodeTemplates, naturalLanguages, fileEncodings, liveTemplates,
	}}
	files := base.TreeItem{ID: fileTypesSettingsPage, Label: tr.FileTypes()}
	inlayHints := base.TreeItem{ID: inlayHintsSettingsPage, Label: tr.SettingsInlayHints()}
	editor.Children = append(editor.Children, files, inlayHints, todo)
	buildTags := base.TreeItem{ID: goBuildTagsPage, Label: tr.SettingsGoBuildTags()}
	goModules := base.TreeItem{ID: goModulesPage, Label: tr.SettingsGoModules()}
	goSDK := base.TreeItem{ID: goSettingsPage, Label: tr.SettingsGo(), Children: []base.TreeItem{buildTags, goModules}}
	languageServers := base.TreeItem{ID: languageServersSettingsPage, Label: tr.SettingsLanguageServers()}
	javaSDK := base.TreeItem{ID: javaSettingsPage, Label: tr.SettingsJava()}
	prettier := base.TreeItem{ID: prettierSettingsPage, Label: tr.SettingsPrettier()}
	oxfmt := base.TreeItem{ID: oxfmtSettingsPage, Label: tr.SettingsOxfmt()}
	biome := base.TreeItem{ID: biomeSettingsPage, Label: tr.SettingsBiome()}
	dprint := base.TreeItem{ID: dprintSettingsPage, Label: tr.SettingsDprint()}
	javascript := base.TreeItem{ID: jsRuntimeSettingsPage, Label: tr.SettingsJavaScript()}
	pythonInterpreters := base.TreeItem{ID: pythonInterpretersSettingsPage, Label: tr.SettingsPythonInterpreters()}
	pythonDependencies := base.TreeItem{ID: pythonDependenciesSettingsPage, Label: tr.SettingsPythonDependencies()}
	pythonTesting := base.TreeItem{ID: pythonTestingSettingsPage, Label: tr.SettingsPythonTesting()}
	pythonProfiler := base.TreeItem{ID: pythonProfilerSettingsPage, Label: tr.SettingsPythonProfiler()}
	pythonRuff := base.TreeItem{ID: pythonRuffSettingsPage, Label: tr.SettingsPythonRuff()}
	pythonBlack := base.TreeItem{ID: pythonBlackSettingsPage, Label: tr.SettingsPythonBlack()}
	pythonDocstrings := base.TreeItem{ID: pythonDocstringsSettingsPage, Label: tr.SettingsPythonDocstrings()}
	pythonSDK := base.TreeItem{ID: pythonSettingsPage, Label: tr.SettingsPython(), Children: []base.TreeItem{pythonInterpreters, pythonDependencies, pythonDocstrings, pythonTesting, pythonProfiler, pythonRuff, pythonBlack}}
	flutterDart := base.TreeItem{ID: flutterDartSettingsPage, Label: tr.SettingsFlutterDart()}
	php := base.TreeItem{ID: phpSettingsPage, Label: tr.SettingsPHP()}
	ruby := base.TreeItem{ID: rubySettingsPage, Label: tr.SettingsRuby()}
	typescript := base.TreeItem{ID: typescriptSettingsPage, Label: tr.SettingsTypeScript()}
	rustPage := base.TreeItem{ID: rustSettingsPage, Label: tr.SettingsRust()}
	zigPage := base.TreeItem{ID: zigSettingsPage, Label: tr.SettingsZig()}
	dotnetPage := base.TreeItem{ID: dotnetSettingsPage, Label: tr.SettingsDotnet()}
	swiftPage := base.TreeItem{ID: swiftSettingsPage, Label: tr.SettingsSwift()}
	jsonSchemas := base.TreeItem{ID: jsonSchemaMappingsSettingsPage, Label: tr.SettingsJSONSchemaMappings()}
	languageChildren := []base.TreeItem{
		languageServers,
		dotnetPage,
		flutterDart,
		goSDK,
		javaSDK,
		javascript,
		markdown,
		jsonSchemas,
		pythonSDK,
		php,
		prettier,
		oxfmt,
		biome,
		dprint,
		ruby,
		rustPage,
		swiftPage,
		typescript,
		zigPage,
	}
	languages := base.TreeItem{ID: "languages", Label: tr.LanguagesFrameworks(), Children: languageChildren}
	git := base.TreeItem{ID: gitSettingsPage, Label: tr.Git()}
	changelists := base.TreeItem{ID: changelistsSettingsPage, Label: tr.SettingsChangelists()}
	commit := base.TreeItem{ID: commitSettingsPage, Label: tr.Commit()}
	confirmation := base.TreeItem{ID: gitConfirmationPage, Label: tr.SettingsGitConfirmation()}
	vcsMappings := base.TreeItem{ID: vcsMappingsSettingsPage, Label: tr.SettingsVcsMappings()}
	issues := base.TreeItem{ID: issueNavigationPage, Label: tr.SettingsIssueNavigation()}
	shelf := base.TreeItem{ID: shelfSettingsPage, Label: tr.GitShelf()}
	github := base.TreeItem{ID: githubSettingsPage, Label: tr.SettingsGitHub()}
	subversion := base.TreeItem{ID: svnSettingsPage, Label: tr.SettingsSubversion()}
	vcsLog := base.TreeItem{ID: vcsLogSettingsPage, Label: tr.SettingsVcsLog()}
	vcs := base.TreeItem{ID: "version-control", Label: tr.VersionControlSettings(), Children: []base.TreeItem{changelists, commit, confirmation, vcsMappings, issues, vcsLog, shelf, git, github, subversion}}
	terminal := base.TreeItem{ID: terminalSettingsPage, Label: tr.Terminal()}
	sshConfigs := base.TreeItem{ID: sshSettingsPage, Label: tr.SettingsSSHConfigurations()}
	remoteDevelopment := base.TreeItem{ID: remoteDevelopmentSettingsPage, Label: tr.SettingsRemoteDevelopment()}
	downloadMirrors := base.TreeItem{ID: downloadMirrorsSettingsPage, Label: tr.SettingsDownloadMirrors()}
	externalTools := base.TreeItem{ID: externalToolsSettingsPage, Label: tr.SettingsExternalTools()}
	externalDiff := base.TreeItem{ID: externalDiffSettingsPage, Label: tr.SettingsExternalDiffTools()}
	saveActions := base.TreeItem{ID: saveActionsSettingsPage, Label: tr.SettingsActionsOnSave()}
	tools := base.TreeItem{ID: "tools", Label: tr.ToolsMenu(), Children: []base.TreeItem{downloadMirrors, terminal, saveActions, externalTools, sshConfigs, remoteDevelopment, externalDiff}}
	compiler := base.TreeItem{ID: compilerSettingsPage, Label: tr.SettingsBuildCompiler()}
	toolchains := base.TreeItem{ID: toolchainsSettingsPage, Label: tr.SettingsToolchains()}
	cmake := base.TreeItem{ID: cmakeSettingsPage, Label: tr.SettingsCMake()}
	gradle := base.TreeItem{ID: gradleSettingsPage, Label: tr.SettingsGradle()}
	maven := base.TreeItem{ID: mavenSettingsPage, Label: tr.SettingsMaven()}
	console := base.TreeItem{ID: consoleSettingsPage, Label: tr.SettingsConsole()}
	dataViews := base.TreeItem{ID: debuggerDataViewsSettingsPage, Label: tr.SettingsDataViews()}
	stepping := base.TreeItem{ID: debuggerSteppingSettingsPage, Label: tr.SettingsStepping()}
	pythonDebugger := base.TreeItem{ID: pythonDebuggerSettingsPage, Label: tr.SettingsPythonDebugger()}
	run := base.TreeItem{ID: runSettingsPage, Label: tr.SettingsRunDebug()}
	runTargets := base.TreeItem{ID: runTargetsSettingsPage, Label: tr.SettingsRunTargets()}
	deploymentOptions := base.TreeItem{ID: deploymentOptionsSettingsPage, Label: tr.SettingsDeploymentOptions()}
	deployment := base.TreeItem{ID: deploymentSettingsPage, Label: tr.SettingsDeployment(), Children: []base.TreeItem{deploymentOptions}}
	debugger := base.TreeItem{ID: debuggerSettingsPage, Label: tr.SettingsDebugger(), Children: []base.TreeItem{dataViews, stepping}}
	buildExecutionDeployment := base.TreeItem{ID: buildExecutionDeploymentSettingsPage, Label: tr.SettingsBuildExecutionDeployment(), Children: []base.TreeItem{compiler, toolchains, cmake, gradle, maven, console, debugger, pythonDebugger, run, runTargets, deployment}}
	keymap := base.TreeItem{ID: keymapSettingsPage, Label: tr.WelcomeKeymap()}
	query = strings.ToLower(strings.TrimSpace(query))
	if query != "" && !strings.Contains(query, "scheme") && !strings.Contains(query, "配色") {
		colorScheme.Children = nil
		for i := range editor.Children {
			if editor.Children[i].ID == editorColorSchemeSettingsPage {
				editor.Children[i].Children = nil
				break
			}
		}
	}
	matches := make(map[string]bool)
	plugins := fileIconThemeSections(tr, iconThemes, query, matches)
	sections := []base.TreeItem{behavior, keymap, editor, plugins, vcs, buildExecutionDeployment, languages, tools}
	if query == "" {
		return sections
	}
	en := locales.In("en")
	inlayLanguageTerms := []string{tr.SettingsInlayHintsForLanguages(), en.SettingsInlayHintsForLanguages()}
	for _, language := range inlayHintLanguages() {
		inlayLanguageTerms = append(inlayLanguageTerms, language.Name)
	}
	for _, item := range []struct {
		section base.TreeItem
		terms   []string
	}{
		{appearance, []string{tr.Appearance(), en.Appearance(), tr.Theme(), en.Theme(), tr.SettingsSeparateWindow(), en.SettingsSeparateWindow(),
			tr.WelcomeSyncWithOS(), en.WelcomeSyncWithOS(), tr.SettingsPreferredThemes(), en.SettingsPreferredThemes(),
			tr.SettingsPreferredLightTheme(), en.SettingsPreferredLightTheme(), tr.SettingsPreferredDarkTheme(), en.SettingsPreferredDarkTheme(),
			tr.SettingsShowMainToolbar(), en.SettingsShowMainToolbar(),
			tr.SettingsShowStatusBar(), en.SettingsShowStatusBar(), tr.SettingsNavigationBar(), en.SettingsNavigationBar(),
			tr.SettingsFullWindowPath(), en.SettingsFullWindowPath(), tr.SettingsProjectColors(), en.SettingsProjectColors(),
			tr.SettingsShowToolWindowBars(), en.SettingsShowToolWindowBars(), tr.ShowToolNames(), en.ShowToolNames(),
			tr.SettingsToolWindowBackground(), en.SettingsToolWindowBackground(), tr.SettingsUseCustomFont(), en.SettingsUseCustomFont(),
			tr.SettingsUIFontFamily(), en.SettingsUIFontFamily(), tr.SettingsFallbackFont(), en.SettingsFallbackFont(),
			tr.SettingsBackgroundImage(), en.SettingsBackgroundImage(), tr.SettingsContrastScrollbars(), en.SettingsContrastScrollbars(),
			tr.SettingsRedGreenVision(), en.SettingsRedGreenVision(), tr.SettingsReduceMotion(), en.SettingsReduceMotion(), tr.SettingsZoom(), en.SettingsZoom(),
			tr.SettingsSmallTreeIndents(), en.SettingsSmallTreeIndents(), tr.SettingsToolWindowBadges(), en.SettingsToolWindowBadges(),
			tr.SettingsWidescreenToolWindows(), en.SettingsWidescreenToolWindows(),
			tr.SettingsRememberToolWindowSizes(), en.SettingsRememberToolWindowSizes(),
			tr.SettingsAntialiasing(), en.SettingsAntialiasing(),
			tr.SettingsProjectColorStrength(), en.SettingsProjectColorStrength(),
			tr.SettingsDndWithAltOnly(), en.SettingsDndWithAltOnly(),
			tr.SettingsToggleToolWindowsOnShortcut(), en.SettingsToggleToolWindowsOnShortcut()}},
		{fileColors, []string{tr.SettingsFileColors(), en.SettingsFileColors(), tr.SettingsFileColorsEnable(), en.SettingsFileColorsEnable(),
			tr.SettingsFileColorsTabs(), en.SettingsFileColorsTabs(), tr.SettingsFileColorsProject(), en.SettingsFileColorsProject(),
			tr.SettingsFileColorScope(), en.SettingsFileColorScope(), tr.SettingsFileColorColor(), en.SettingsFileColorColor(),
			"colour", "background", "tests", "non-project", "custom", "hex value"}},
		{scopes, []string{tr.SettingsScopes(), en.SettingsScopes(), tr.SettingsFileColorScope(), en.SettingsFileColorScope(),
			tr.ConfigurationName(), en.ConfigurationName(), tr.SettingsScopePattern(), en.SettingsScopePattern(), "scope", "file set"}},
		{proxy, []string{tr.HttpProxy(), en.HttpProxy(), tr.HttpProxyNone(), en.HttpProxyNone(),
			tr.HttpProxyAuto(), en.HttpProxyAuto(), tr.HttpProxyManual(), en.HttpProxyManual(),
			tr.HttpProxyHost(), en.HttpProxyHost(), tr.HttpProxyPort(), en.HttpProxyPort(),
			tr.HttpProxyExceptions(), en.HttpProxyExceptions(), tr.HttpProxyAuthentication(), en.HttpProxyAuthentication(),
			tr.HttpProxyLogin(), en.HttpProxyLogin(), tr.HttpProxyPassword(), en.HttpProxyPassword(),
			tr.HttpProxyCheckConnection(), en.HttpProxyCheckConnection(),
			"proxy", "network", "socks", "http_proxy", "https_proxy", "no_proxy", "pac", "connection", "代理"}},
		{language, []string{tr.SettingsLanguageAndRegion(), en.SettingsLanguageAndRegion(), "English", "简体中文"}},
		{dates, []string{tr.SettingsDateFormats(), en.SettingsDateFormats(), tr.SettingsDatePattern(), en.SettingsDatePattern(),
			tr.SettingsPrettyDates(), en.SettingsPrettyDates(), tr.SettingsUse24Hour(), en.SettingsUse24Hour()}},
		{updates, []string{tr.SettingsUpdates(), en.SettingsUpdates(), tr.SettingsUpdatesCurrentVersion(), en.SettingsUpdatesCurrentVersion(),
			tr.SettingsUpdatesAutoCheck(), en.SettingsUpdatesAutoCheck(), tr.SettingsUpdatesSource(), en.SettingsUpdatesSource(),
			tr.SettingsUpdatesAutomatic(), en.SettingsUpdatesAutomatic(), tr.SettingsUpdatesGitHub(), en.SettingsUpdatesGitHub(),
			tr.SettingsUpdatesCNB(), en.SettingsUpdatesCNB(), tr.SettingsUpdatesLastChecked(), en.SettingsUpdatesLastChecked(),
			tr.SettingsUpdatesCheckNow(), en.SettingsUpdatesCheckNow(), tr.SettingsUpdatesShowWhatsNew(), en.SettingsUpdatesShowWhatsNew(),
			tr.SettingsUpdatesChannel(), en.SettingsUpdatesChannel(), tr.SettingsUpdatesDownload(), en.SettingsUpdatesDownload(),
			tr.SettingsUpdatesInstall(), en.SettingsUpdatesInstall(),
			"update", "upgrade", "version", "automatic", "github", "cnb", "channel", "stable", "beta", "nightly"}},
		{settingsSync, []string{tr.SettingsSyncTitle(), en.SettingsSyncTitle(), tr.SettingsSyncEnable(), en.SettingsSyncEnable(),
			tr.SettingsSyncRepoURL(), en.SettingsSyncRepoURL(), tr.SettingsSyncBranch(), en.SettingsSyncBranch(),
			tr.SettingsSyncPush(), en.SettingsSyncPush(), tr.SettingsSyncPull(), en.SettingsSyncPull(),
			tr.SettingsSyncSyncNow(), en.SettingsSyncSyncNow(), "settings sync", "git sync", "backup", "设置同步"}},
		{jsonSchemas, []string{tr.SettingsSchemasAndDTDs(), en.SettingsSchemasAndDTDs(), tr.SettingsJSONSchemaMappings(), en.SettingsJSONSchemaMappings(),
			tr.SettingsJSONSchemaFileOrURL(), en.SettingsJSONSchemaFileOrURL(), tr.SettingsJSONSchemaPatterns(), en.SettingsJSONSchemaPatterns(),
			"json schema", "yaml schema", "dtd", "schema mapping", "架构"}},
		{system, []string{tr.SystemSettings(), en.SystemSettings(), tr.SettingsDefaultDirectory(), en.SettingsDefaultDirectory(),
			tr.SettingsReopenProjects(), en.SettingsReopenProjects(), tr.SettingsSyncExternalChanges(), en.SettingsSyncExternalChanges(),
			tr.SettingsSaveWhenIdle(), en.SettingsSaveWhenIdle(), tr.SettingsSaveOnSwitch(), en.SettingsSaveOnSwitch(), "autosave",
			tr.SettingsConfirmExit(), en.SettingsConfirmExit(), tr.SettingsCloseWithoutWelcome(), en.SettingsCloseWithoutWelcome(),
			tr.SettingsCloseTabs(), en.SettingsCloseTabs(), tr.SettingsOpenProjectIn(), en.SettingsOpenProjectIn(),
			tr.SettingsLocalHistory(), en.SettingsLocalHistory(), tr.SettingsHistorySize(), en.SettingsHistorySize(),
			tr.SettingsCaches(), en.SettingsCaches(), tr.SettingsLocalDataDirectory(), en.SettingsLocalDataDirectory()}},
		{sticky, []string{tr.StickyLines(), en.StickyLines(), tr.ShowStickyLines(), "Markdown"}},
		{breadcrumbs, append([]string{tr.SettingsBreadcrumbs(), en.SettingsBreadcrumbs(), tr.SettingsBreadcrumbsShow(),
			en.SettingsBreadcrumbsShow(), tr.SettingsBreadcrumbsLanguages(), en.SettingsBreadcrumbsLanguages()}, settingsLanguageSearchTerms(tr, en)...)},
		{inlineCompletion, append([]string{tr.SettingsInlineCompletion(), en.SettingsInlineCompletion(), tr.SettingsInlineCompletionEnable(),
			en.SettingsInlineCompletionEnable(), tr.SettingsInlineCompletionLanguages(), en.SettingsInlineCompletionLanguages(),
			"ghost text", "inline suggestions"}, settingsLanguageSearchTerms(tr, en)...)},
		{folding, []string{tr.SettingsCodeFolding(), en.SettingsCodeFolding(), tr.SettingsFoldingOutline(), en.SettingsFoldingOutline(),
			tr.SettingsFoldingShortBlocks(), en.SettingsFoldingShortBlocks(), tr.SettingsFoldByDefault(), en.SettingsFoldByDefault()}},
		{gutterIcons, []string{tr.SettingsGutterIcons(), en.SettingsGutterIcons(), tr.SettingsShowGutterIcons(), en.SettingsShowGutterIcons(),
			tr.SettingsGutterRun(), en.SettingsGutterRun(), tr.Bookmarks(), en.Bookmarks(), tr.SettingsGutterInheritors(), en.SettingsGutterInheritors(),
			tr.SettingsGutterSupers(), en.SettingsGutterSupers(), tr.SettingsGutterColorPreview(), en.SettingsGutterColorPreview(),
			"implementations", "subclasses", "inheritors", "super method", "overrides", "implements", "swatch", "colour"}},
		{richCopy, []string{tr.SettingsRichCopy(), en.SettingsRichCopy(), tr.SettingsRichCopyByDefault(), en.SettingsRichCopyByDefault(),
			tr.EditorCopyPlain(), en.EditorCopyPlain(), tr.EditorCopyRich(), en.EditorCopyRich()}},
		{smartKeys, []string{tr.SettingsSmartKeys(), en.SettingsSmartKeys(), tr.SettingsSmartHome(), en.SettingsSmartHome(),
			tr.SettingsPairBrackets(), en.SettingsPairBrackets(), tr.SettingsPairQuotes(), en.SettingsPairQuotes(),
			tr.SettingsCamelHumps(), en.SettingsCamelHumps(), tr.SettingsSurroundSelection(), en.SettingsSurroundSelection(),
			tr.SettingsTabOutOfPair(), en.SettingsTabOutOfPair(), tr.SettingsSmartSemicolon(), en.SettingsSmartSemicolon(),
			tr.SettingsLinkedTags(), en.SettingsLinkedTags(), tr.SettingsSmartIndent(), en.SettingsSmartIndent(),
			tr.SettingsDocumentationStub(), en.SettingsDocumentationStub(), tr.SettingsBackspaceUnindent(), en.SettingsBackspaceUnindent(),
			tr.SettingsReformatPaste(), en.SettingsReformatPaste(), tr.SettingsEscapePaste(), en.SettingsEscapePaste(),
			tr.SettingsSmartLineCopyPaste(), en.SettingsSmartLineCopyPaste(), tr.SettingsSmartCycleCase(), en.SettingsSmartCycleCase()}},
		{tabs, []string{tr.EditorTabs(), en.EditorTabs(), tr.SettingsTabPlacement(), en.SettingsTabPlacement(),
			tr.SettingsTabLimit(), en.SettingsTabLimit(), tr.SettingsTabClosePosition(), en.SettingsTabClosePosition(),
			tr.SettingsTabPreview(), en.SettingsTabPreview(), tr.SettingsTabPinnedRow(), en.SettingsTabPinnedRow(),
			tr.SettingsTabSqueeze(), en.SettingsTabSqueeze(), tr.SettingsTabMultipleRows(), en.SettingsTabMultipleRows()}},
		{code, []string{tr.CodeEditing(), en.CodeEditing(), tr.HighlightSelectedText(), en.HighlightSelectedText(),
			tr.SettingsHighlightSelection(), en.SettingsHighlightSelection(), tr.SettingsHighlightUsages(), en.SettingsHighlightUsages(),
			tr.SettingsHighlightBraces(), en.SettingsHighlightBraces(), tr.SettingsQuickDocumentation(), en.SettingsQuickDocumentation(),
			tr.SettingsHighPriorityErrors(), en.SettingsHighPriorityErrors(), tr.SettingsTooltipDelay(), en.SettingsTooltipDelay()}},
		{colorScheme, []string{tr.SettingsColorScheme(), en.SettingsColorScheme(), tr.EditorColorScheme(), en.EditorColorScheme(),
			tr.SettingsEditorSchemeImport(), en.SettingsEditorSchemeImport(), "scheme", "color scheme", "配色方案"}},
		{codeStyle, append([]string{tr.SettingsCodeStyle(), en.SettingsCodeStyle(), tr.SettingsCodeStyleFormatter(), en.SettingsCodeStyleFormatter(), tr.SettingsCodeStyleGeneral(), en.SettingsCodeStyleGeneral(), tr.SettingsCodeStyleOtherFileTypes(), en.SettingsCodeStyleOtherFileTypes(), tr.SettingsCodeStyleTabsAndIndents(), en.SettingsCodeStyleTabsAndIndents()}, codeStyleLanguageSearchTerms(tr, en)...)},
		{general, []string{tr.GeneralSettings(), en.GeneralSettings(), tr.SettingsEditorSaveFiles(), en.SettingsEditorSaveFiles(),
			tr.SettingsEditorMarkdownImages(), en.SettingsEditorMarkdownImages(), tr.SettingsEditorImageFolder(), en.SettingsEditorImageFolder(),
			tr.SettingsEditorImagePattern(), en.SettingsEditorImagePattern(), tr.SettingsEditorMouseControl(), en.SettingsEditorMouseControl(),
			tr.SettingsEditorWheelZoom(), en.SettingsEditorWheelZoom(), tr.SettingsEditorSoftWrap(), en.SettingsEditorSoftWrap(),
			tr.SettingsEditorScrollPastEnd(), en.SettingsEditorScrollPastEnd(), tr.SettingsEditorScrolling(), en.SettingsEditorScrolling(),
			tr.SettingsEditorTrimTrailing(), en.SettingsEditorTrimTrailing(), tr.SettingsEditorKeepTrailing(), en.SettingsEditorKeepTrailing(),
			tr.SettingsEditorTrailingBlankLines(), en.SettingsEditorTrailingBlankLines(), tr.SettingsEditorFinalNewline(),
			en.SettingsEditorFinalNewline(), tr.SettingsEditorReformatOnSave(), en.SettingsEditorReformatOnSave(),
			tr.SettingsEditorMaxCodeInsightSize(), en.SettingsEditorMaxCodeInsightSize(),
			tr.SettingsEditorHighlightModifiedLines(), en.SettingsEditorHighlightModifiedLines()}},
		{autoImport, []string{tr.SettingsAutoImport(), en.SettingsAutoImport(), tr.SettingsImportsOnPaste(), en.SettingsImportsOnPaste(),
			tr.SettingsUnambiguousImports(), en.SettingsUnambiguousImports(), tr.SettingsOptimizeImportsOnFly(), en.SettingsOptimizeImportsOnFly()}},
		{completion, []string{tr.SettingsCodeCompletion(), en.SettingsCodeCompletion(), tr.SettingsCompletionMatchCase(), en.SettingsCompletionMatchCase(),
			tr.SettingsCompletionAutomatic(), en.SettingsCompletionAutomatic(), tr.SettingsCompletionParentheses(), en.SettingsCompletionParentheses(),
			tr.SettingsParameterInfo(), en.SettingsParameterInfo(), tr.SettingsCompletionDocumentation(), en.SettingsCompletionDocumentation()}},
		{inspections, []string{tr.SettingsInspections(), en.SettingsInspections(), tr.SettingsInspectionProfile(), en.SettingsInspectionProfile(), tr.SettingsInspectionSeverity(), en.SettingsInspectionSeverity(),
			tr.SettingsInspectionSearch(), en.SettingsInspectionSearch(), tr.SettingsInspectionRestoreDefaults(), en.SettingsInspectionRestoreDefaults(), "inspection profile", "diagnostics", "lint", "linter", "staticcheck", "analyzer", "language server", "weak warning", "typo"}},
		{naturalLanguages, []string{tr.SettingsNaturalLanguages(), en.SettingsNaturalLanguages(), "English", "grammar", "proofreading", "自然语言", "校对"}},
		{spelling, []string{tr.SettingsSpelling(), en.SettingsSpelling(), tr.SettingsSpellingAccepted(), en.SettingsSpellingAccepted(), tr.SettingsSpellingDictionaries(), en.SettingsSpellingDictionaries(), "typo", "dictionary", "hunspell", "拼写", "词典"}},
		{todo, []string{tr.Todo(), en.Todo(), tr.TodoSettings(), en.TodoSettings(), tr.TodoCommentsOnly(), en.TodoCommentsOnly(),
			tr.SettingsTodoPatterns(), en.SettingsTodoPatterns(), tr.SettingsTodoFilters(), en.SettingsTodoFilters(), "todo", "fixme", "hack", "xxx", "pattern"}},
		{inlayHints, append([]string{tr.SettingsInlayHints(), en.SettingsInlayHints(), tr.SettingsInlayHintsEnabled(), en.SettingsInlayHintsEnabled(),
			tr.SettingsInlayHintsLanguages(), en.SettingsInlayHintsLanguages(), tr.SettingsInlayHintsTypes(), en.SettingsInlayHintsTypes(),
			tr.SettingsInlayHintsParameterNames(), en.SettingsInlayHintsParameterNames(), tr.SettingsInlayHintsClosingLabels(), en.SettingsInlayHintsClosingLabels(),
			tr.SettingsInlayHintsOther(), en.SettingsInlayHintsOther(), tr.SettingsInlayHintsCodeVision(), en.SettingsInlayHintsCodeVision(),
			tr.SettingsCodeVisionUsages(), en.SettingsCodeVisionUsages(), tr.SettingsCodeVisionNoUsages(), en.SettingsCodeVisionNoUsages(),
			tr.SettingsCodeVisionAuthor(), en.SettingsCodeVisionAuthor(), tr.SettingsCodeVisionPosition(), en.SettingsCodeVisionPosition(),
			"inlay hint", "inlay hints", "code lens"}, inlayLanguageTerms...)},
		{editorAppearance, []string{tr.Appearance(), en.Appearance(), tr.SettingsEditorCaret(), en.SettingsEditorCaret(), tr.SettingsEditorCaretBlink(), en.SettingsEditorCaretBlink(),
			tr.SettingsEditorLineNumbers(), en.SettingsEditorLineNumbers(), tr.SettingsEditorIndentGuides(), en.SettingsEditorIndentGuides(),
			tr.SettingsEditorWhitespaces(), en.SettingsEditorWhitespaces(), tr.SettingsEditorVisualGuides(), en.SettingsEditorVisualGuides(),
			tr.SettingsEditorRenderDocs(), en.SettingsEditorRenderDocs(), tr.SettingsEditorDistractionWidth(), en.SettingsEditorDistractionWidth(),
			tr.SettingsEditorIntentionBulb(), en.SettingsEditorIntentionBulb()}},
		{font, []string{tr.SettingsEditorFont(), en.SettingsEditorFont(), tr.SettingsEditorFontSize(), en.SettingsEditorFontSize(),
			tr.SettingsEditorLineHeight(), en.SettingsEditorLineHeight(), tr.SettingsEditorLigatures(), en.SettingsEditorLigatures(),
			tr.SettingsEditorMainWeight(), en.SettingsEditorMainWeight(), tr.SettingsEditorBoldWeight(), en.SettingsEditorBoldWeight(),
			tr.SettingsFallbackFont(), en.SettingsFallbackFont()}},
		{goSDK, []string{tr.SettingsGo(), tr.SettingsGOROOT(), tr.SettingsGOPATH(), "gopls", "gofumpt"}},
		{languageServers, languageServersSearchTerms(tr, en)},
		{javaSDK, javaPageSearchTerms(tr)},
		{pythonSDK, pythonSettingsSearchTerms(tr, en)},
		{pythonDependencies, append([]string{tr.SettingsPythonDependencies(), en.SettingsPythonDependencies()}, pythonSettingsSearchTerms(tr, en)...)},
		{pythonInterpreters, pythonInterpretersSearchTerms(tr, en)},
		{pythonTesting, pythonTestingSearchTerms(tr, en)},
		{pythonProfiler, pythonProfilerSearchTerms(tr, en)},
		{pythonRuff, pythonRuffSearchTerms(tr, en)},
		{pythonBlack, pythonBlackSearchTerms(tr, en)},
		{pythonDocstrings, pythonDocstringsSearchTerms(tr, en)},
		{buildTags, []string{tr.SettingsGoBuildTags(), en.SettingsGoBuildTags(), tr.SettingsGoCustomTags(), en.SettingsGoCustomTags(),
			tr.SettingsGoOperatingSystem(), en.SettingsGoOperatingSystem(), tr.SettingsGoArchitecture(), en.SettingsGoArchitecture(), "GOOS", "GOARCH", "CGO"}},
		{goModules, append([]string{tr.SettingsGoModules(), en.SettingsGoModules(), tr.SettingsGoAutoVendor(), en.SettingsGoAutoVendor()}, workspace.GoModuleEnvironmentKeys[:]...)},
		{javascript, jsRuntimePageSearchTerms(tr)},
		{prettier, prettierPageSearchTerms(tr)},
		{oxfmt, oxfmtPageSearchTerms(tr)},
		{biome, biomePageSearchTerms(tr)},
		{dprint, dprintPageSearchTerms(tr)},
		{php, phpPageSearchTerms(tr)},
		{ruby, rubyPageSearchTerms(tr)},
		{typescript, typescriptPageSearchTerms(tr)},
		{flutterDart, flutterDartPageSearchTerms(tr)},
		{markdown, []string{"Markdown", tr.MarkdownPreviewLayout(), en.MarkdownPreviewLayout(), tr.MarkdownPreviewFontSize(), en.MarkdownPreviewFontSize(),
			tr.MarkdownDetectCommands(), en.MarkdownDetectCommands(), tr.MarkdownCommandsDirectory(), en.MarkdownCommandsDirectory()}},
		{rustPage, rustSettingsSearchTerms(tr, en)},
		{zigPage, zigSettingsSearchTerms(tr, en)},
		{dotnetPage, dotnetSettingsSearchTerms(tr, en)},
		{swiftPage, swiftSettingsSearchTerms(tr, en)},
		{files, []string{tr.FileTypes(), en.FileTypes(), tr.AssociatedApplications(), en.AssociatedApplications(), tr.HashbangPatterns(), en.HashbangPatterns(), "extension"}},
		{fileAndCodeTemplates, []string{tr.SettingsFileAndCodeTemplates(), en.SettingsFileAndCodeTemplates(), "file and code templates", "code templates", "includes", "template body", "name style", "new file"}},
		{liveTemplates, []string{tr.SettingsLiveTemplates(), en.SettingsLiveTemplates(), tr.SettingsLiveTemplatesExpandTab(), en.SettingsLiveTemplatesExpandTab(),
			tr.SettingsLiveTemplatesCompletion(), en.SettingsLiveTemplatesCompletion(), "abbreviation", "snippet", "template variables", "$END$", "$SELECTION$"}},
		{postfixCompletion, []string{tr.SettingsPostfixCompletion(), en.SettingsPostfixCompletion(), tr.SettingsPostfixEnabled(), en.SettingsPostfixEnabled(),
			tr.SettingsPostfixExpandTab(), en.SettingsPostfixExpandTab(), tr.SettingsPostfixShowInCompletion(), en.SettingsPostfixShowInCompletion(),
			"postfix", "postfix completion", "suffix", "dot completion"}},
		{trust, []string{tr.ProjectTrustSettings(), en.ProjectTrustSettings(), tr.SecuritySettings(), en.SecuritySettings()}},
		{git, gitSettingsSearchTerms(tr, en)},
		{confirmation, []string{tr.SettingsGitConfirmation(), en.SettingsGitConfirmation(), tr.GitShowUpdateOptions(), en.GitShowUpdateOptions(),
			tr.SettingsGitPatchSaved(), en.SettingsGitPatchSaved(), tr.SettingsGitHistoryLimit(), en.SettingsGitHistoryLimit(),
			tr.SettingsGitFileCreated(), en.SettingsGitFileCreated(), tr.SettingsGitFileDeleted(), en.SettingsGitFileDeleted(),
			tr.SettingsGitDirtyDirs(), en.SettingsGitDirtyDirs(), tr.SettingsGitDiffAsTab(), en.SettingsGitDiffAsTab(),
			tr.SettingsGitConfirmDrop(), en.SettingsGitConfirmDrop(), "file history", "rows", "add to git", "remove from git"}},
		{changelists, []string{tr.SettingsChangelists(), en.SettingsChangelists(), tr.SettingsAutoChangelists(), en.SettingsAutoChangelists(), "cherry-pick", "revert", "local changes", "conflict"}},
		{commit, []string{tr.Commit(), en.Commit(), tr.SettingsCommitChecks(), en.SettingsCommitChecks(), tr.SettingsCommitCheckTodo(),
			tr.SettingsCommitAnalyze(), en.SettingsCommitAnalyze(),
			tr.SettingsCommitNonModal(), en.SettingsCommitNonModal(), tr.GitCommitDialogTitle(), en.GitCommitDialogTitle(),
			en.SettingsCommitCheckTodo(), tr.SettingsCommitPostpone(), en.SettingsCommitPostpone(), tr.SettingsCommitIncludeChanges(), en.SettingsCommitIncludeChanges(),
			tr.SettingsCommitClearMessage(), en.SettingsCommitClearMessage(), tr.SettingsCommitMessageInspections(), en.SettingsCommitMessageInspections(),
			tr.SettingsCommitSubjectLimit(), en.SettingsCommitSubjectLimit(), tr.SettingsCommitBodyLimit(), en.SettingsCommitBodyLimit(),
			tr.SettingsCommitBlankLine(), en.SettingsCommitBlankLine(), tr.SettingsCommitRightMargin(), en.SettingsCommitRightMargin(),
			tr.SettingsCommitWrap(), en.SettingsCommitWrap()}},
		{issues, []string{tr.SettingsIssueNavigation(), en.SettingsIssueNavigation(), tr.SettingsIssueID(), en.SettingsIssueID(),
			tr.SettingsIssueLink(), en.SettingsIssueLink(), "issue", "tracker", "jira", "youtrack", "github", "regex"}},
		{vcsMappings, vcsMappingsSettingsSearchTerms(tr, en)},
		{vcsLog, vcsLogSettingsSearchTerms(tr, en)},
		{shelf, []string{tr.GitShelf(), en.GitShelf(), tr.GitUnshelveTitle(), en.GitUnshelveTitle(), tr.GitShelfRemoveApplied(),
			en.GitShelfRemoveApplied(), "shelve", "unshelve"}},
		{github, githubSettingsSearchTerms(tr, en)},
		{subversion, svnSettingsSearchTerms(tr, en)},
		{terminal, []string{tr.Terminal(), en.Terminal(), tr.SettingsTerminalShell(), en.SettingsTerminalShell(),
			tr.SettingsTerminalDirectory(), en.SettingsTerminalDirectory(), tr.SettingsTerminalEnvironment(), en.SettingsTerminalEnvironment(),
			tr.SettingsTerminalFont(), en.SettingsTerminalFont(), tr.SettingsTerminalUseEditorFont(), en.SettingsTerminalUseEditorFont(),
			tr.SettingsFallbackFont(), en.SettingsFallbackFont(), tr.SettingsEditorOnlyMonospaced(), en.SettingsEditorOnlyMonospaced(),
			tr.SettingsTerminalDefaultTabName(), en.SettingsTerminalDefaultTabName(), tr.SettingsTerminalAudibleBell(), en.SettingsTerminalAudibleBell(),
			tr.SettingsTerminalCloseOnExit(), en.SettingsTerminalCloseOnExit(), tr.SettingsTerminalOverrideIDEShortcuts(), en.SettingsTerminalOverrideIDEShortcuts(),
			tr.SettingsTerminalShellIntegration(), en.SettingsTerminalShellIntegration(), tr.SettingsTerminalMouseReporting(), en.SettingsTerminalMouseReporting(),
			tr.SettingsTerminalCopyOnSelection(), en.SettingsTerminalCopyOnSelection(), tr.SettingsTerminalPasteOnMiddle(), en.SettingsTerminalPasteOnMiddle(),
			tr.SettingsTerminalEscape(), en.SettingsTerminalEscape(), tr.SettingsTerminalCursor(), en.SettingsTerminalCursor(),
			tr.SettingsTerminalCursorBlink(), en.SettingsTerminalCursorBlink(),
			tr.SettingsTerminalMaxFPS(), en.SettingsTerminalMaxFPS(),
			tr.SettingsTerminalOSC52(), en.SettingsTerminalOSC52(),
			"pty", "console", "shell", "terminal"}},
		{sshConfigs, []string{tr.SettingsSSHConfigurations(), en.SettingsSSHConfigurations(), tr.SettingsSSHHost(), en.SettingsSSHHost(),
			tr.SettingsSSHAuthenticationType(), en.SettingsSSHAuthenticationType(), tr.SettingsSSHPrivateKeyFile(), en.SettingsSSHPrivateKeyFile(),
			tr.SettingsSSHPassword(), en.SettingsSSHPassword(), tr.SettingsSSHPassphrase(), en.SettingsSSHPassphrase(),
			"ssh", "remote", "known_hosts", "agent", "authentication", "private key", "host", "port"}},
		{remoteDevelopment, []string{tr.SettingsRemoteDevelopment(), en.SettingsRemoteDevelopment(), tr.SettingsRemoteTarget(), en.SettingsRemoteTarget(),
			tr.SettingsRemoteHostType(), en.SettingsRemoteHostType(), tr.SettingsRemoteHostSSH(), en.SettingsRemoteHostSSH(),
			tr.SettingsRemoteHostDevContainer(), en.SettingsRemoteHostDevContainer(), tr.SettingsRemoteSSHConfiguration(), en.SettingsRemoteSSHConfiguration(),
			tr.SettingsRemoteProjectDirectory(), en.SettingsRemoteProjectDirectory(), tr.SettingsRemoteReconnect(), en.SettingsRemoteReconnect(),
			tr.SettingsRemoteBackend(), en.SettingsRemoteBackend(), tr.SettingsRemoteStopBackend(), en.SettingsRemoteStopBackend(),
			tr.SettingsRemoteCustomDuration(), en.SettingsRemoteCustomDuration(), tr.SettingsRemoteNever(), en.SettingsRemoteNever(),
			tr.SettingsRemoteDurationInvalid(), en.SettingsRemoteDurationInvalid(), "idle timeout", "dev container", "disconnect", "shutdown"}},
		{downloadMirrors, []string{tr.SettingsDownloadMirrors(), en.SettingsDownloadMirrors(),
			tr.SettingsDownloadMirrorPrefix(), en.SettingsDownloadMirrorPrefix(),
			tr.SettingsDownloadMirrorHint(), en.SettingsDownloadMirrorHint(), "github", "mirror", "download", "proxy", "language server", "accelerate"}},
		{externalTools, []string{tr.SettingsExternalTools(), en.SettingsExternalTools(), tr.SettingsExternalToolProgram(), en.SettingsExternalToolProgram(),
			tr.SettingsExternalToolArguments(), en.SettingsExternalToolArguments(), tr.SettingsExternalToolWorkingDirectory(), en.SettingsExternalToolWorkingDirectory(),
			tr.SettingsExternalToolAdvancedOptions(), en.SettingsExternalToolAdvancedOptions(), tr.SettingsExternalToolSynchronizeAfterExecution(),
			en.SettingsExternalToolSynchronizeAfterExecution(), tr.SettingsExternalToolOpenConsole(), en.SettingsExternalToolOpenConsole(),
			tr.SettingsExternalToolDescription(), en.SettingsExternalToolDescription(), "external tool", "macro", "command", "program", "arguments", "working directory"}},
		{externalDiff, []string{tr.SettingsExternalDiffTools(), en.SettingsExternalDiffTools(), tr.SettingsExternalDiffEnabled(), en.SettingsExternalDiffEnabled(),
			tr.SettingsExternalDiffPath(), en.SettingsExternalDiffPath(), tr.SettingsExternalDiffParameters(), en.SettingsExternalDiffParameters(),
			tr.SettingsExternalDiffHint(), en.SettingsExternalDiffHint(), "external diff", "compare", "meld", "beyond compare", "kdiff3", "opendiff", "filemerge"}},
		{compiler, compilerPageSearchTerms(tr)},
		{toolchains, toolchainsPageSearchTerms(tr)},
		{cmake, cmakePageSearchTerms(tr)},
		{gradle, gradlePageSearchTerms(tr)},
		{maven, mavenPageSearchTerms(tr)},
		{console, consolePageSearchTerms(tr)},
		{debugger, debuggerGeneralSearchTerms(tr)},
		{dataViews, debuggerDataViewsSearchTerms(tr)},
		{stepping, debuggerSteppingSearchTerms(tr)},
		{pythonDebugger, pythonDebuggerSearchTerms(tr)},
		{run, runSettingsSearchTerms(tr)},
		{runTargets, runTargetsSettingsSearchTerms(tr)},
		{deployment, deploymentSettingsSearchTerms(tr)},
		{deploymentOptions, deploymentOptionsSettingsSearchTerms(tr)},
		{keymap, []string{tr.WelcomeKeymap(), en.WelcomeKeymap(), tr.KeymapAssign(), en.KeymapAssign(), "shortcuts"}},
		{saveActions, []string{tr.SettingsActionsOnSave(), en.SettingsActionsOnSave(), tr.SettingsReformatOnSave(), en.SettingsReformatOnSave(),
			tr.SettingsOptimizeImports(), en.SettingsOptimizeImports(), tr.SettingsCleanupOnSave(), en.SettingsCleanupOnSave()}},
		{notifications, notificationSettingsSearchTerms(tr, en)},
		{presentation, []string{tr.SettingsPresentation(), en.SettingsPresentation(), tr.SettingsPresentationShow(), en.SettingsPresentationShow(), "screencast"}},
	} {
		if slices.ContainsFunc(item.terms, func(term string) bool { return strings.Contains(strings.ToLower(term), query) }) {
			matches[item.section.ID] = true
		}
	}
	if actions.matchesKeymapSearch(tr, query) {
		matches[keymapSettingsPage] = true
	}
	if len(iconThemes.Themes) > 0 && slices.ContainsFunc([]string{tr.SettingsFileIconTheme(), en.SettingsFileIconTheme()},
		func(term string) bool { return strings.Contains(strings.ToLower(term), query) }) {
		matches[appearanceSettingsPage] = true
	}
	return filterSettingsSections(sections, matches, query)
}
