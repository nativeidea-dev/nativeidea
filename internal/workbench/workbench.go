package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	dapclient "github.com/nativeidea-dev/nativeidea/internal/dap"
	"github.com/nativeidea-dev/nativeidea/internal/dartls"
	"github.com/nativeidea-dev/nativeidea/internal/fileandcodetemplates"
	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/livetemplates"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/macros"
	"github.com/nativeidea-dev/nativeidea/internal/plugins"
	"github.com/nativeidea-dev/nativeidea/internal/postfix"
	"github.com/nativeidea-dev/nativeidea/internal/settingsync"
	"github.com/nativeidea-dev/nativeidea/internal/spelling"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type document struct {
	pendingImageImports   map[*pendingMarkdownImageImport]struct{}
	disk                  *workspace.Document
	input                 *editorInput
	virtualDoc            *pluginVirtualDocument
	path                  *core.Signal[string]
	text                  string
	encoding              string
	hasBOM                bool
	nativeToASCII         bool
	lineSeparatorOverride string
	endings               *core.Signal[string]
	userReadOnly          *core.Signal[bool]
	indentOverride        *core.Signal[*codeStyleLanguage]
	dirty                 *core.Signal[bool]
	saving                *core.Signal[bool]
	conflict              *core.Signal[bool]
	message               *core.Signal[string]
	reload                *core.Signal[uint64]
	version               *core.Signal[uint64]
	afterSave             []func(bool)
	undoOwner             *buffer
	syncing               bool
	refreshAfterSave      bool
	sharedWindow          bool
	javaRunCfgValid       bool
	javaRunCfgTree        *projectTree
	javaRunCfgPath        string
	javaRunCfgVersion     uint64
	javaRunCfgTreeRev     int
	javaRunCfgValue       goRunConfig
	javaRunCfgOK          bool
}

type spellingReport struct {
	text   string
	typos  []spelling.Typo
	ranges []baseeditor.Range
}

type buffer struct {
	owner      *workbench
	paste      func()
	focusInput func()
	*document
	fileType                   string
	group                      *editorGroup
	project                    *projectTree
	content                    *core.Holder
	contentRev                 *core.Signal[uint64]
	contentEvicted             bool
	ref                        baseeditor.Ref
	editorMounted              bool
	scrollRef                  *core.Signal[*core.Ref]
	caret                      *core.Signal[baseeditor.Position]
	composing                  *core.Signal[bool]
	editorFocus                *core.Signal[bool]
	smartPairs                 []smartPair
	pinned                     *core.Signal[bool]
	preview                    *core.Signal[bool]
	used                       uint64
	initialView                *editorViewState
	fontZoom                   int
	editorFrame                core.Bounds
	lastScroll                 core.Point
	viewChanged                *core.Signal[uint64]
	selectionRev               *core.Signal[uint64]
	selectionMatch             *core.Signal[selectionMatchState]
	selectionMatchStop         func() bool
	selectionMatchClearing     bool
	cachedIndexVersion         uint64
	cachedIndex                workspace.TextIndex
	pythonRunTargetsValid      bool
	pythonRunTargetsPath       string
	pythonRunTargetsVersion    uint64
	pythonRunTargets           []workspace.PythonRunnableTarget
	dartClosingLabels          *core.Signal[dartls.ClosingLabelSnapshot]
	find                       *editorFindState
	graphqlSent                *core.Signal[[]workspace.ByteRange]
	markdown                   *markdownState
	svgPreview                 *svgPreviewState
	image                      *imageViewerState
	hex                        *hexViewerState
	viewerRef                  core.Ref
	outline                    *core.Signal[*fileOutline]
	completion                 *core.Signal[*editorCompletion]
	completionListbox          *core.Signal[*core.Ref]
	completionActive           *core.Signal[*core.Ref]
	completionRequest          uint64
	spelling                   *core.Signal[spellingReport]
	annotations                *core.Signal[bool]
	annotationHistory          *core.Signal[[]gitAnnotationRevision]
	annotationSelected         *core.Signal[string]
	annotationPopup            *core.Signal[*gitAnnotationPopupState]
	gitGutter                  *core.Signal[editorGitGutterState]
	gitGutterPopup             *core.Signal[*editorGitGutterPopupState]
	viewOverrides              *core.Signal[bufferViewOverrides]
	definitionLink             *core.Signal[baseeditor.Range]
	definitionLinkSeq          uint64
	definitionLinkCacheVersion uint64
	definitionLinkCache        map[baseeditor.Range]definitionHoverCacheEntry
}

// Only the engine goroutine mutates the workbench. Disk workers receive
// immutable snapshots and return their results to the window's scope.
type workbench struct {
	cx                               *core.Scope
	windowOwner                      *core.Scope
	appVersion                       string
	windowTitle                      string
	cancelModifierTaps               func()
	menuBuildCount                   int
	menuApplyCount                   int
	project                          *core.Signal[*projectTree]
	projectTabs                      *core.Signal[[]*projectTab]
	pendingSessionTabs               map[*projectTab]bool
	pendingStartupProjectDirty       bool
	pendingProjectPersistStop        func() bool
	pendingHolderEviction            bool
	lightEdit                        *core.Signal[bool]
	auxiliaryEditor                  bool
	disposed                         bool
	disposedAtomic                   atomic.Bool
	consoleLinkCancel                context.CancelFunc
	consoleLinkBeforeResolve         func(context.Context) // test hook for deterministic async cancellation/race tests
	active                           *core.Memo[*buffer]
	tabs                             *core.Memo[[]*buffer]
	group                            *core.Signal[*editorGroup]
	editorLayout                     *core.Signal[*editorLayout]
	closedTabs                       *core.Signal[[]closedTab]
	tabUse                           uint64
	editorTabPreferences             *core.Persisted[editorTabPreferences]
	breadcrumbPreferences            *core.Persisted[breadcrumbPreferences]
	inlineCompletionPreferences      *core.Persisted[inlineCompletionPreferences]
	vcsLogPreferences                *core.Persisted[vcsLogPreferences]
	vcsMappingsPreferences           *core.Persisted[vcsMappingsPreferences]
	toolchainsPreferences            *core.Persisted[[]toolchainConfig]
	foldingPreferences               *core.Persisted[foldingPreferences]
	gutterIconPreferences            *core.Persisted[gutterIconPreferences]
	smartKeysPreferences             *core.Persisted[smartKeysPreferences]
	plainEditorClipboard             *core.Persisted[bool]
	editorCopySequence               uint64
	codeEditingPreferences           *core.Persisted[codeEditingPreferences]
	hoverDocProvider                 func(path, lang string, pos baseeditor.Position) (documentationEntry, bool)
	hoverQuickFixProvider            func(path, lang string, d baseeditor.Diagnostic) (*hoverQuickFix, bool)
	inlayHintPreferences             *core.Persisted[inlayHintPreferences]
	problemsOptions                  *core.Persisted[problemsOptions]
	problemFiles                     *core.Memo[map[string][]baseeditor.Diagnostic]
	problemErrorCount                *core.Memo[int]
	editorGeneralPreferences         *core.Persisted[editorGeneralPreferences]
	editorGeneralProjects            *core.Persisted[map[string]editorGeneralOverrides]
	currentEditorGeneral             *core.Memo[editorGeneralPreferences]
	customKeymapProfiles             *core.Memo[map[string]keymapCustomProfile]
	codeStylePreferences             *core.Persisted[codeStylePreferences]
	codeStyleProjects                *core.Persisted[map[string]codeStylePreferences]
	inspectionPreferences            *core.Persisted[inspectionPreferences]
	inspectionProjects               *core.Persisted[map[string]inspectionProjectPreferences]
	inspectionSeenCodes              *core.Persisted[[]inspectionSeenCode]
	inspectionPaneRatio              *core.Persisted[float32]
	spellingService                  *spelling.Service
	spellingWords                    *core.Persisted[[]string]
	spellingProjectWords             *core.Persisted[map[string][]string]
	spellingDictionaries             *core.Persisted[[]string]
	spellingDefault                  *core.Persisted[string]
	spellingRevision                 *core.Signal[uint64]
	fileEncodingPreferences          *core.Persisted[fileEncodingPreferences]
	fileEncodingProjects             *core.Persisted[map[string]fileEncodingPreferences]
	fileAndCodeTemplatesSettings     *core.Persisted[fileandcodetemplates.PersistentSettings]
	liveTemplatesSettings            *core.Persisted[livetemplates.PersistentSettings]
	postfixSettings                  *core.Persisted[postfix.Settings]
	autoImportPreferences            *core.Persisted[autoImportPreferences]
	completionPreferences            *core.Persisted[completionPreferences]
	editorAppearancePreferences      *core.Persisted[editorAppearancePreferences]
	editorFonts                      *core.Persisted[editorFontSettings]
	currentEditorFont                *core.Memo[editorFontPreferences]
	distractionFree                  *core.Persisted[bool]
	presentationMode                 *core.Signal[bool]
	zenMode                          *core.Signal[bool]
	zenSnapshot                      *zenModeSnapshot
	fullScreen                       *core.Signal[bool]
	mainToolbarItems                 *core.Persisted[mainToolbarPreferences]
	projectStructureProjects         *core.Persisted[map[string]workspace.ProjectStructureConfig]
	projectStructureCustomSDKs       *core.Persisted[[]workspace.CustomSDK]
	clipboardHistory                 *core.Signal[[]string]
	goSDKPreferences                 *core.Persisted[goSDKPreferences]
	jsRuntimePreferences             *core.Persisted[jsRuntimeSettings]
	jsFormattersPreferences          *core.Persisted[jsFormattersSettings]
	jsDiscoveryOptions               *workspace.JSDiscoveryOptions
	rustPreferences                  *core.Persisted[rustSettings]
	zigPreferences                   *core.Persisted[zigSettings]
	dotnetPreferences                *core.Persisted[dotnetSettings]
	cppPreferences                   *core.Persisted[cppSettingsState]
	kotlinPreferences                *core.Persisted[kotlinSettingsState]
	swiftPreferences                 *core.Persisted[swiftSettingsState]
	phpSettings                      *core.Persisted[phpSettingsStore]
	rubySettings                     *core.Persisted[rubySettingsStore]
	typescriptSettings               *core.Persisted[typescriptSettingsStore]
	flutterDartSettings              *core.Persisted[flutterDartSettingsStore]
	debugFocusOnBreakpoint           *core.Persisted[bool]
	debugWatches                     *core.Persisted[[]string]
	debugEvaluateHistory             *core.Persisted[map[string][]string]
	debuggerGeneral                  *core.Persisted[debuggerGeneralSettings]
	debuggerRevision                 *core.Signal[uint64]
	debuggerDataViews                *core.Persisted[debuggerDataViewSettings]
	debuggerStepping                 *core.Persisted[debuggerSteppingSettings]
	pythonDebugger                   *core.Persisted[pythonDebuggerSettings]
	runPreferences                   *core.Persisted[runSettings]
	runRerunConfirmation             *core.Signal[*runRerunConfirmation]
	goProjects                       *core.Persisted[map[string]goProjectPreferences]
	lspPreferences                   *core.Persisted[languageServersGlobalPreferences]
	lspProjectPreferences            *core.Persisted[map[string]languageServersProjectPreferences]
	lspRevision                      *core.Signal[uint64]
	toolchain                        *toolchain.Manager
	lsToolsCache                     *languageToolsDiscoveryCache
	activeToolSessions               *activeToolSessionTracker
	liveToolPolicy                   *liveToolPolicyState
	activeRoutersMu                  sync.RWMutex
	activeRouters                    map[*lsp.Router]struct{}
	autoToolSyncForTest              bool
	lspAutoInstallDisabled           atomic.Bool
	livePolicyRecomputeHookForTest   func(policyGen uint64)
	onJDTLSResolveForTest            func()
	extraAllowedDownloadHostsForTest []string
	autoToolSyncDebounce             time.Duration
	autoToolSyncWatchInterval        time.Duration
	autoToolSyncRecheckInterval      time.Duration
	gitStatusWatchIntervalForTest    time.Duration
	autoToolSyncOnDone               func(projectToolSyncReport)
	pythonPreferences                *core.Persisted[pythonGlobalPreferences]
	pythonProjectPreferences         *core.Persisted[map[string]pythonProjectPreferences]
	pythonRuff                       *core.Persisted[pythonRuffSettings]
	pythonBlack                      *core.Persisted[pythonBlackSettings]
	pythonDocstrings                 *core.Persisted[pythonDocstringsSettings]
	pythonConsole                    *core.Persisted[pythonConsoleSettings]
	pythonRevision                   *core.Signal[uint64]
	pythonDiscovery                  func(root string, inventory []workspace.PythonInterpreterEntry) workspace.PythonDiscoveryOptions
	pythonProbe                      func(ctx context.Context, path string, trusted bool) (workspace.PythonInterpreter, error)
	syncOnFocus                      *core.Persisted[bool]
	fileSavePreferences              *core.Persisted[fileSavePreferences]
	historyLimit                     *core.Persisted[workspace.LocalHistoryLimit]
	toolCache                        *core.Persisted[toolCachePreferences]
	goCache, goCacheRoot             string
	saveActionPreferences            *core.Persisted[saveActionPreferences]
	datePreferences                  *core.Persisted[datePreferences]
	terminalPreferences              *core.Persisted[terminalPreferences]
	terminalProjectApps              *core.Persisted[map[string]terminalPreferences]
	terminalProjects                 *core.Persisted[map[string]terminalProjectPreferences]
	consolePreferences               *core.Persisted[consoleSettings]
	cmakePreferences                 *core.Persisted[cmakeSettings]
	gradlePreferences                *core.Persisted[gradleSettings]
	mavenPreferences                 *core.Persisted[mavenSettings]
	javaPreferences                  *core.Persisted[javaSettings]
	discoverJavaSDKs                 func(workspace.JavaSDKDiscoveryOptions) []workspace.JavaSDK
	frameworkPreferences             *core.Persisted[frameworkSettingsStore]
	jsonSchemaMappings               *core.Persisted[jsonSchemaMappingsStore]
	settingsSyncConfig               *core.Persisted[settingsync.Config]
	settingsSyncLastAt               *core.Persisted[int64]
	settingsSyncState                *core.Signal[settingsSyncUIState]
	settingsSyncSeq                  uint64
	settingsSyncDir                  string
	deployment                       *core.Persisted[workspace.DeploymentSettingsState]
	deploymentSyncDialog             *deploymentSyncDialog
	deploymentRemoteHostPrompt       *deploymentRemoteHostPrompt
	buildPreferences                 *core.Persisted[buildSettings]
	notificationPreferences          *core.Persisted[notificationPreferences]
	notificationSound                *core.Sound
	loadingNotificationSound         bool
	language                         *core.Persisted[string]
	pane                             *core.Signal[string]
	appearance                       *core.Persisted[appearanceSetting]
	themeBeforeSync                  *core.Persisted[appearanceSetting]
	preferredThemes                  *core.Persisted[preferredThemes]
	uiThemeID                        *core.Persisted[string]
	customUIThemes                   *core.Persisted[map[string]importedIdeaUITheme]
	uiThemePlugins                   *core.Persisted[map[string]importedIdeaUIThemePlugin]
	fileIconThemes                   *core.Persisted[fileIconThemeSettings]
	fileColors                       *core.Persisted[fileColorSettings]
	activeFileIconTheme              *core.Signal[resolvedFileIconTheme]
	editorColorScheme                *core.Persisted[appearanceSetting]
	editorColorSchemeID              *core.Persisted[string]
	customEditorColorSchemes         *core.Persisted[map[string]importedEditorScheme]
	editorHighlightPreferences       *core.Persisted[editorHighlightPreferences]
	chromePreferences                *core.Persisted[chromePreferences]
	background                       *core.Persisted[backgroundPreferences]
	contrastScrollbars               *core.Persisted[bool]
	appearanceAccessibility          *core.Persisted[appearanceAccessibility]
	uiZoom                           *core.Persisted[int]
	presentationPreferences          *core.Persisted[presentationPreferences]
	presentationAction               *core.Signal[*presentedAction]
	stopPresentation                 func() bool
	accent                           *core.Persisted[uint32]
	interfaceFontSize                *core.Persisted[int]
	interfaceFont                    *core.Persisted[interfaceFontPreferences]
	compact                          *core.Persisted[bool]
	toolNames                        *core.Persisted[bool]
	moreToolsRight                   *core.Persisted[bool]
	stripeSizes                      *core.Persisted[[2]stripePreference]
	dockLayouts                      *core.Persisted[savedDockLayouts]
	dockLayoutPrompt                 *dockLayoutPrompt
	projectTrust                     *core.Persisted[workspace.TrustDecisions]
	trustPrompt                      *trustPrompt
	openDialog                       *core.Signal[string]
	contextMenu                      *popupMenu
	actionSearch                     *actionSearch
	seHistory                        map[searchScope][]string
	sePreview                        bool
	seTextCase                       bool
	seTextWords                      bool
	seTextRegex                      bool
	seTextMask                       string
	projectFind                      *projectFind
	replaceConfirmation              *core.Signal[*replaceConfirmation]
	structurePopup                   *structurePopup
	structurePreferences             *core.Persisted[structureOptions]
	runConfigurations                *core.Persisted[map[string]projectRunConfigs]
	runTargets                       *core.Persisted[workspace.RunTargetsSettings]
	sshConfigurations                *core.Persisted[[]workspace.SSHConfiguration]
	remoteDevelopment                *core.Persisted[remoteDevelopmentPreferences]
	toolDownloads                    *core.Persisted[toolDownloadPreferences]
	externalTools                    *core.Persisted[[]externalTool]
	externalDiff                     *core.Persisted[externalDiffPreferences]
	externalToolPrompt               *externalToolPrompt
	runChooser                       *core.Signal[runChooserMode]
	runConfigTarget                  string
	runConfigDraftSeed               *goRunConfig
	runConfigInvoker                 *core.Ref
	commandHistory                   *core.Persisted[map[string][]string]
	httpProxy                        *core.Persisted[workspace.HTTPProxySettings]
	httpProxyRuntime                 *httpProxyRuntime
	settings                         *settingsDialog
	settingsWindowOpen               *core.Signal[bool]
	settingsPage                     string
	focusTransfer                    *buffer
	focusTransferToken               uint64
	liveTemplateSession              *liveTemplateSession
	liveTemplateSurroundRequest      uint64
	macroSettings                    *core.Persisted[macros.Settings]
	macroRecording                   *core.Signal[bool]
	macroRecorder                    *macroRecorder
	macroPlayback                    bool
	settingsInSeparateWindow         *core.Persisted[bool]
	fileAssociations                 *core.Persisted[map[string][]string]
	fileTypes                        *core.Persisted[map[string]filetypes.Settings]
	scratchRecent                    *core.Persisted[[]string]
	markdownDefault                  *core.Persisted[markdownMode]
	markdownPreferences              *core.Persisted[markdownPreferences]
	markdownSizes                    *core.Persisted[[2][2]core.Points]
	imageChessboard                  *core.Persisted[bool]
	graphQLEnvironment               *core.Persisted[map[string]map[string]string]
	graphqlEnvironmentDialog         *graphqlEnvironmentDialog
	runAnything                      *runAnythingDialog
	breakpoints                      *core.Persisted[map[string]map[string][]int]
	breakpointConditions             *core.Persisted[map[string]map[string]string]
	breakpointsExtra                 *core.Persisted[map[string]projectBreakpointsExtra]
	breakpointsDialogPrefill         *core.Signal[*breakpointAddPrefill]
	pythonDebugClientFactory         func(context.Context, godebug.PythonLaunch) (*godebug.Client, error)
	dapRegistry                      *dapclient.Registry
	dapClientFactory                 func(context.Context, dapclient.AdapterSpec, string, dapclient.LaunchOptions) (*dapclient.Client, error)
	renameGo                         *renameGo
	tsRefactor                       *tsRefactorDialogState
	pyChangeSig                      *pythonChangeSignatureDialogState
	pyMoveSymbol                     *pythonMoveSymbolDialogState
	jupyterRemote                    *jupyterRemoteServerDialogState
	entryDialog                      *projectEntryDialog
	cloneDraft                       *cloneDialog
	newProject                       *projectWizard
	clonePreferences                 *core.Persisted[clonePreferences]
	branchDialog                     *gitBranchDialog
	tagDialog                        *gitTagDialog
	resetDialog                      *gitResetDialog
	integrationDialog                *gitIntegrationDialog
	mergeBlockers                    *gitMergeBlockers
	worktreeDialog                   *gitWorktreeDialog
	stashDialog                      *gitStashDialog
	commitDialog                     *gitCommitDialog
	commitIdentityDialog             *gitCommitIdentityDialog
	shelfDialog                      *gitShelfDialog
	patchDialog                      *gitPatchDialog
	changelistDialog                 *gitChangelistDialog
	gitEntryConfirmation             *gitEntryConfirmation
	gitFileDiff                      *fileDiffPresentation
	activeMerge                      *gitMergePanes
	gitAnnotationPrefs               *core.Persisted[gitAnnotationOptions]
	comparisonRequest                uint64
	gitDropDialog                    *gitDropDialog
	gitInteractiveRebaseDialog       *gitInteractiveRebaseDialog
	gitLogPrompt                     *gitLogPromptState
	patchRequest                     uint64
	conflictsDialog                  *gitConflictDialog
	gitMergeAutoApply                *core.Persisted[bool]
	remoteDialog                     *gitRemoteDialog
	gitOpsPopup                      *gitOperationsPopupState
	rollbackDialog                   *gitRollbackDialog
	gitPreferences                   *core.Persisted[gitPreferences]
	gitCredentialHosts               *core.Persisted[[]string]
	svnPreferences                   *core.Persisted[svnPreferences]
	gitConfirmationPreferences       *core.Persisted[gitConfirmationPreferences]
	autoChangelists                  *core.Persisted[bool]
	commitPreferences                *core.Persisted[commitPreferences]
	issueNavigation                  *core.Persisted[issueNavigationSettings]
	shelfPreferences                 *core.Persisted[shelfPreferences]
	githubReviewPreferences          *core.Persisted[githubReviewPreferences]
	githubPRAccount                  *core.Persisted[githubPRAccountPrefs]
	githubShareDialog                *gitHubShareDialog
	githubGistDialog                 *gitHubGistDialog
	annotateRevisionDialog           *gitAnnotateRevisionDialog
	updatePreferences                *core.Persisted[updatePreferences]
	updateLastChecked                *core.Persisted[int64]
	updateSession                    *updateSession
	mcpServerPreferences             *core.Persisted[mcpServerSettings]
	worktreeWindows                  map[string]*core.Window
	workbenches                      *[]*workbench
	exitPreferences                  *core.Persisted[exitPreferences]
	exitPrompt                       *core.Signal[*exitPrompt]
	alertDialog                      *core.Signal[*workbenchAlertDialog]
	projectOpenPolicy                *core.Persisted[projectOpenPolicy]
	projectOpenPrompt                *core.Signal[*projectOpenPrompt]
	branchExpansion                  *core.Persisted[map[string][]string]
	branchPopupOptions               *core.Persisted[gitBranchPopupOptions]
	recentBranches                   *core.Persisted[map[string][]string]
	favoriteBranches                 *core.Persisted[map[string][]string]
	syncCommitsDialog                *gitSyncCommitsDialog
	bookmarks                        *core.Persisted[map[string][]sourceBookmark]
	recentFiles                      *core.Persisted[map[string][]string]
	recentFilesCache                 map[string][]string
	recentFilesDirty                 bool
	recentFilesStop                  func() bool
	lspResolveCache                  map[lspResolveCacheKey]lspResolveCacheEntry
	lspResolvePending                map[lspResolveCacheKey]bool
	javaDebugBundleCacheMu           sync.RWMutex
	javaDebugBundleCacheMgr          *toolchain.Manager
	javaDebugBundleCacheVer          uint64
	javaDebugBundleCachePath         string
	javaDebugBundleCacheLoaded       bool
	javaDebugBundleCachePending      bool
	lineJump                         *lineJump
	actions                          actionCatalog
	pendingActionArgs                json.RawMessage
	actionExecDepth                  int
	keymap                           *core.Persisted[map[string]string]
	recent                           *core.Persisted[[]string]
	recentGroups                     *core.Persisted[[]recentProjectGroup]
	projectAppearance                *core.Persisted[map[string]projectAppearance]
	projectColorTarget               string
	projectIconRequest               uint64
	recentGroup                      *recentGroupDialog
	recentRemoval                    *core.Signal[*recentRemovalDialog]
	startupProject                   *core.Persisted[string]
	reopenLastProject                *core.Persisted[bool]
	defaultProjectDirectory          *core.Persisted[string]
	newProjectPreferences            *core.Persisted[projectWizardPreferences]
	openingStartupProject            *core.Signal[string]
	openingRecentProject             *core.Signal[string]
	remoteConnectCancel              context.CancelFunc
	remoteConnectRequest             uint64
	wslDistros                       *core.Signal[[]string]
	wslLoading                       *core.Signal[bool]
	wslError                         *core.Signal[string]
	wslRequest                       uint64
	recentActions                    *core.Persisted[[]string]
	sessions                         *core.Persisted[map[string]editorSession]
	folderError                      *core.Signal[string]
	statusMessage                    *core.Signal[string]
	statusMessageSeq                 uint64
	statusMessageTimer               func() bool
	windowNotifications              *projectNotifications
	projectRequest, request          uint64
	confirming                       bool
	closing                          *core.Signal[bool]
	movingCaret                      bool
	lastFindQuery                    workspace.TextQuery
	findHistory                      *core.Persisted[map[string]searchHistory]
	scrollToFind                     *core.Persisted[bool]
	todoSettings                     *core.Persisted[workspace.TODOSettings]
	todoPreview                      *core.Persisted[bool]
	todoAutoscroll                   *core.Persisted[bool]
	hierarchyAutoscroll              *core.Persisted[bool]
	duplicateOptions                 *core.Persisted[workspace.DuplicateOptions]
	projectCompactFolders            *core.Persisted[bool]
	projectShowRootPaths             *core.Persisted[bool]
	projectAlwaysSelectOpened        *core.Persisted[bool]
	projectFoldersFirst              *core.Persisted[bool]
	plugins                          *pluginHost
	pluginRegistryURL                *core.Persisted[string]
	pluginDevMode                    *core.Persisted[bool]
	pluginPreferences                *core.Persisted[map[string]map[string]any]
	secondaryWindow                  bool
	mainWindowBounds                 *core.Persisted[savedWindowBounds]
	pendingWindowBounds              *savedWindowBounds
	stopWindowBoundsTimer            func() bool
	windowPresented                  *core.Signal[bool]
	windowPresentedPosted            bool
	restoreFullScreenPending         bool
	restartIDE                       func()
}

// defaultAppVersion is the fallback version when running outside an nsgo build
// bundle. nsgo build stamps core.App().Version from nsgo.yaml.
var defaultAppVersion = "0.1.7"

func resolvedAppVersion() string {
	if v := strings.TrimSpace(core.App().Version); v != "" {
		return v
	}
	return defaultAppVersion
}

func newWorkbench(cx *core.Scope) *workbench {
	return newWorkbenchWithOptions(cx, false)
}

func newSecondaryWorkbench(cx *core.Scope) *workbench {
	return newWorkbenchWithOptions(cx, true)
}

func newWorkbenchWithOptions(cx *core.Scope, secondaryWindow bool) *workbench {
	axis := core.NewPersisted(cx, "markdownAxis", base.Horizontal, core.PersistOptions{}).Get()
	fontSize := core.NewPersisted(cx, "interfaceFontSize", bodySize, core.PersistOptions{})
	editorColorScheme := core.NewPersisted(cx, "editorColorScheme", followSystem, core.PersistOptions{})
	w := &workbench{
		cx:                         cx,
		windowOwner:                cx,
		secondaryWindow:            secondaryWindow,
		appVersion:                 resolvedAppVersion(),
		worktreeWindows:            make(map[string]*core.Window),
		keymap:                     core.NewPersisted(cx, "keymap", map[string]string{}, core.PersistOptions{}),
		exitPreferences:            core.NewPersisted(cx, "exitPreferences", exitPreferences{Confirm: true}, core.PersistOptions{}),
		exitPrompt:                 core.NewSignal(cx, (*exitPrompt)(nil)),
		alertDialog:                core.NewSignal(cx, (*workbenchAlertDialog)(nil)),
		projectOpenPolicy:          core.NewPersisted(cx, "projectOpenPolicy", openProjectAsk, core.PersistOptions{}),
		projectOpenPrompt:          core.NewSignal(cx, (*projectOpenPrompt)(nil)),
		pane:                       core.NewSignal(cx, ""),
		appearance:                 core.NewPersisted(cx, "appearance", islandsLight, core.PersistOptions{}),
		themeBeforeSync:            core.NewPersisted(cx, "themeBeforeSync", islandsLight, core.PersistOptions{}),
		preferredThemes:            core.NewPersisted(cx, "preferredThemes", defaultPreferredThemes, core.PersistOptions{}),
		uiThemeID:                  core.NewPersisted(cx, "uiThemeID", "", core.PersistOptions{}),
		customUIThemes:             core.NewPersisted(cx, "customUIThemes", map[string]importedIdeaUITheme{}, core.PersistOptions{}),
		uiThemePlugins:             core.NewPersisted(cx, "uiThemePlugins", map[string]importedIdeaUIThemePlugin{}, core.PersistOptions{}),
		fileIconThemes:             core.NewPersisted(cx, "fileIconThemes", fileIconThemeSettings{}, core.PersistOptions{}),
		activeFileIconTheme:        core.NewSignal(cx, resolvedFileIconTheme{}),
		fileColors:                 core.NewPersisted(cx, "fileColors", fileColorSettings{Global: workspace.DefaultFileColors()}, core.PersistOptions{}),
		editorColorScheme:          editorColorScheme,
		editorColorSchemeID:        core.NewPersisted(cx, "editorColorSchemeID", editorSchemeID(editorColorScheme.Get()), core.PersistOptions{}),
		customEditorColorSchemes:   core.NewPersisted(cx, "customEditorColorSchemes", map[string]importedEditorScheme{}, core.PersistOptions{}),
		editorHighlightPreferences: core.NewPersisted(cx, "editorHighlightPreferences", defaultEditorHighlightPreferences, core.PersistOptions{}),
		chromePreferences:          core.NewPersisted(cx, "chromePreferences", defaultChromePreferences, core.PersistOptions{}),
		background:                 core.NewPersisted(cx, "backgroundImage", backgroundPreferences{Opacity: 15}, core.PersistOptions{}),
		contrastScrollbars:         core.NewPersisted(cx, "contrastScrollbars", false, core.PersistOptions{}),
		appearanceAccessibility:    core.NewPersisted(cx, "appearanceAccessibility", appearanceAccessibility{}, core.PersistOptions{}),
		uiZoom:                     core.NewPersisted(cx, "uiZoom", 100, core.PersistOptions{}),
		presentationPreferences:    core.NewPersisted(cx, "presentationPreferences", defaultPresentationPreferences, core.PersistOptions{}),
		presentationAction:         core.NewSignal(cx, (*presentedAction)(nil)),
		accent:                     core.NewPersisted(cx, "accent", defaultAccent, core.PersistOptions{}),
		interfaceFontSize:          fontSize,
		interfaceFont:              core.NewPersisted(cx, "interfaceFont", interfaceFontPreferences{Custom: fontSize.Get() != bodySize}, core.PersistOptions{}),
		compact:                    core.NewPersisted(cx, "compact", false, core.PersistOptions{}),
		toolNames:                  core.NewPersisted(cx, "showToolWindowNames", false, core.PersistOptions{}),
		moreToolsRight:             core.NewPersisted(cx, "moreToolWindowsOnRight", false, core.PersistOptions{}),
		stripeSizes:                core.NewPersisted(cx, "toolWindowStripeSizes", [2]stripePreference{}, core.PersistOptions{}),
		dockLayouts:                core.NewPersisted(cx, "toolWindowLayouts", savedDockLayouts{}, core.PersistOptions{}),
		projectTrust:               core.NewPersisted(cx, "projectTrust", workspace.TrustDecisions{}, core.PersistOptions{}),
		openDialog:                 core.NewSignal(cx, ""),
		contextMenu:                newPopupMenu(cx),
		replaceConfirmation:        core.NewSignal(cx, (*replaceConfirmation)(nil)),
		structurePreferences:       core.NewPersisted(cx, "structureOptions", structureOptions{ShowFields: true, ShowPrivate: true, Narrow: true}, core.PersistOptions{}),
		runConfigurations:          core.NewPersisted(cx, "runConfigurations", map[string]projectRunConfigs{}, core.PersistOptions{}),
		runTargets:                 core.NewPersisted(cx, "run.targets.v1", workspace.DefaultRunTargetsSettings(), core.PersistOptions{}),
		sshConfigurations:          core.NewPersisted(cx, "ssh.configurations.v1", []workspace.SSHConfiguration{}, core.PersistOptions{}),
		remoteDevelopment:          core.NewPersisted(cx, "remoteDevelopment.v1", defaultRemoteDevelopmentPreferences(), core.PersistOptions{}),
		wslDistros:                 core.NewSignalFunc(cx, []string(nil), slices.Equal[[]string]),
		wslLoading:                 core.NewSignal(cx, false),
		wslError:                   core.NewSignal(cx, ""),
		toolDownloads:              core.NewPersisted(cx, "toolDownloads", toolDownloadPreferences{}, core.PersistOptions{}),
		externalTools:              core.NewPersisted(cx, "externalTools", []externalTool{}, core.PersistOptions{}),
		externalDiff:               core.NewPersisted(cx, "externalDiff", defaultExternalDiffPreferences, core.PersistOptions{}),
		gitAnnotationPrefs:         core.NewPersisted(cx, "gitAnnotationOptions", defaultGitAnnotationOptions(), core.PersistOptions{}),
		runChooser:                 core.NewSignal(cx, runChooserClosed),
		commandHistory:             core.NewPersisted(cx, "runAnythingHistory", map[string][]string{}, core.PersistOptions{}),
		httpProxy:                  core.NewPersisted(cx, "httpProxy", workspace.HTTPProxySettings{}, core.PersistOptions{}),
		settingsInSeparateWindow:   core.NewPersisted(cx, "settingsInSeparateWindow", true, core.PersistOptions{}),
		settingsWindowOpen:         core.NewSignal(cx, false),
		scratchRecent:              core.NewPersisted(cx, "scratchRecent", []string{}, core.PersistOptions{}),
		fileAssociations:           core.NewPersisted(cx, "fileAssociations", map[string][]string{}, core.PersistOptions{}),
		fileTypes:                  core.NewPersisted(cx, "fileTypes", map[string]filetypes.Settings{}, core.PersistOptions{}),
		markdownDefault:            core.NewPersisted(cx, "markdownMode", markdownSplit, core.PersistOptions{}),
		markdownPreferences: core.NewPersisted(cx, "markdownPreferences", markdownPreferences{
			Axis: axis, Sticky: true, StickyMarkdown: true, StickyLimit: 5,
		}, core.PersistOptions{}),
		markdownSizes:               core.NewPersisted(cx, "markdownSplitSizes", [2][2]core.Points{}, core.PersistOptions{}),
		imageChessboard:             core.NewPersisted(cx, "imageChessboard", true, core.PersistOptions{}),
		gitMergeAutoApply:           core.NewPersisted(cx, "gitMergeAutoApply", false, core.PersistOptions{}),
		gitPreferences:              core.NewPersisted(cx, "gitUpdatePreferences", gitPreferences{}, core.PersistOptions{}),
		gitCredentialHosts:          core.NewPersisted(cx, "gitCredentialHosts", []string{}, core.PersistOptions{}),
		svnPreferences:              core.NewPersisted(cx, "svnPreferences", svnPreferences{}, core.PersistOptions{}),
		gitConfirmationPreferences:  core.NewPersisted(cx, "gitConfirmationPreferences", gitConfirmationPreferences{}, core.PersistOptions{}),
		autoChangelists:             core.NewPersisted(cx, "autoChangelists", false, core.PersistOptions{}),
		commitPreferences:           core.NewPersisted(cx, "commitPreferences", commitPreferences{}, core.PersistOptions{}),
		issueNavigation:             core.NewPersisted(cx, "issueNavigation", issueNavigationSettings{}, core.PersistOptions{}),
		shelfPreferences:            core.NewPersisted(cx, "shelfPreferences", shelfPreferences{}, core.PersistOptions{}),
		githubReviewPreferences:     core.NewPersisted(cx, "githubReviewPreferences", githubReviewPreferences{}, core.PersistOptions{}),
		githubPRAccount:             core.NewPersisted(cx, "githubPRAccount", githubPRAccountPrefs{Host: "github.com"}, core.PersistOptions{}),
		updatePreferences:           core.NewPersisted(cx, "updatePreferences", defaultUpdatePreferences, core.PersistOptions{}),
		updateLastChecked:           core.NewPersisted(cx, "updateLastChecked", int64(0), core.PersistOptions{}),
		updateSession:               newUpdateSession(cx),
		mcpServerPreferences:        core.NewPersisted(cx, "mcpServerPreferences", defaultMCPServerSettings, core.PersistOptions{}),
		graphQLEnvironment:          core.NewPersisted(cx, "graphqlEnvironment", map[string]map[string]string{}, core.PersistOptions{}),
		breakpoints:                 core.NewPersisted(cx, "breakpoints", map[string]map[string][]int{}, core.PersistOptions{}),
		breakpointConditions:        core.NewPersisted(cx, "breakpointConditions", map[string]map[string]string{}, core.PersistOptions{}),
		breakpointsExtra:            core.NewPersisted(cx, "breakpointsExtra", map[string]projectBreakpointsExtra{}, core.PersistOptions{}),
		breakpointsDialogPrefill:    core.NewSignal(cx, (*breakpointAddPrefill)(nil)),
		branchExpansion:             core.NewPersisted(cx, "gitBranchExpansion", map[string][]string{}, core.PersistOptions{}),
		branchPopupOptions:          persistedGitBranchPopupOptions(cx),
		recentBranches:              core.NewPersisted(cx, "gitRecentBranches", map[string][]string{}, core.PersistOptions{}),
		favoriteBranches:            core.NewPersisted(cx, "gitFavoriteBranches", map[string][]string{}, core.PersistOptions{}),
		bookmarks:                   core.NewPersisted(cx, "bookmarks", map[string][]sourceBookmark{}, core.PersistOptions{}),
		recentFiles:                 core.NewPersisted(cx, "recentFiles", map[string][]string{}, core.PersistOptions{}),
		recent:                      core.NewPersisted(cx, "recentProjects", []string{}, core.PersistOptions{}),
		recentGroups:                core.NewPersisted(cx, "recentProjectGroups", []recentProjectGroup{}, core.PersistOptions{}),
		recentRemoval:               core.NewSignal[*recentRemovalDialog](cx, nil),
		projectAppearance:           core.NewPersisted(cx, "projectAppearance", map[string]projectAppearance{}, core.PersistOptions{}),
		startupProject:              core.NewPersisted(cx, "startupProject", "", core.PersistOptions{}),
		reopenLastProject:           core.NewPersisted(cx, "reopenLastProject", true, core.PersistOptions{}),
		defaultProjectDirectory:     core.NewPersisted(cx, "defaultProjectDirectory", "", core.PersistOptions{}),
		newProjectPreferences:       core.NewPersisted(cx, "newProjectWizard", projectWizardPreferences{}, core.PersistOptions{}),
		clonePreferences:            core.NewPersisted(cx, "vcsClonePreferences", clonePreferences{}, core.PersistOptions{}),
		openingStartupProject:       core.NewSignal(cx, ""),
		openingRecentProject:        core.NewSignal(cx, ""),
		recentActions:               core.NewPersisted(cx, "recentActions", []string{}, core.PersistOptions{}),
		findHistory:                 core.NewPersisted(cx, "findHistory", map[string]searchHistory{}, core.PersistOptions{}),
		scrollToFind:                core.NewPersisted(cx, "scrollToFind", true, core.PersistOptions{}),
		todoSettings:                core.NewPersisted(cx, "todoSettings", workspace.NormalizeTODOSettings(workspace.DefaultTODOSettings()), todoPersistOptions()),
		todoPreview:                 core.NewPersisted(cx, "todoPreview", true, core.PersistOptions{}),
		todoAutoscroll:              core.NewPersisted(cx, "todoAutoscroll", false, core.PersistOptions{}),
		hierarchyAutoscroll:         core.NewPersisted(cx, "hierarchyAutoscroll", false, core.PersistOptions{}),
		duplicateOptions:            core.NewPersisted(cx, "duplicateOptions", workspace.DuplicateOptions{MinTokens: 60, AnonymizeIdentifiers: true, AnonymizeLiterals: true}, core.PersistOptions{}),
		projectCompactFolders:       core.NewPersisted(cx, "projectCompactFolders", true, core.PersistOptions{}),
		projectShowRootPaths:        core.NewPersisted(cx, "projectShowRootPaths", true, core.PersistOptions{}),
		projectAlwaysSelectOpened:   core.NewPersisted(cx, "projectAlwaysSelectOpened", false, core.PersistOptions{}),
		projectFoldersFirst:         core.NewPersisted(cx, "projectFoldersFirst", true, core.PersistOptions{}),
		sessions:                    core.NewPersisted(cx, "editorSessions", map[string]editorSession{}, core.PersistOptions{}),
		project:                     core.NewSignal(cx, (*projectTree)(nil)),
		projectTabs:                 core.NewSignalFunc(cx, []*projectTab(nil), slices.Equal[[]*projectTab]),
		lightEdit:                   core.NewSignal(cx, false),
		closedTabs:                  core.NewSignalFunc(cx, []closedTab(nil), slices.Equal[[]closedTab]),
		editorTabPreferences:        persistedEditorTabPreferences(cx),
		breadcrumbPreferences:       core.NewPersisted(cx, "editorBreadcrumbs", breadcrumbPreferences{}, core.PersistOptions{}),
		inlineCompletionPreferences: core.NewPersisted(cx, "editorInlineCompletion", inlineCompletionPreferences{}, core.PersistOptions{}),
		vcsLogPreferences:           core.NewPersisted(cx, "vcsLogPreferences", vcsLogPreferences{}, core.PersistOptions{}),
		vcsMappingsPreferences:      core.NewPersisted(cx, "vcsDirectoryMappings", vcsMappingsPreferences{}, core.PersistOptions{}),
		toolchainsPreferences:       core.NewPersisted(cx, "buildToolchains", []toolchainConfig{defaultToolchainConfig()}, core.PersistOptions{}),
		foldingPreferences:          core.NewPersisted(cx, "editorFolding", foldingPreferences{}, core.PersistOptions{}),
		gutterIconPreferences:       core.NewPersisted(cx, "editorGutterIcons", gutterIconPreferences{}, core.PersistOptions{}),
		smartKeysPreferences:        core.NewPersisted(cx, "editorSmartKeys", smartKeysPreferences{}, core.PersistOptions{}),
		plainEditorClipboard:        core.NewPersisted(cx, "plainEditorClipboard", false, core.PersistOptions{}),
		codeEditingPreferences:      core.NewPersisted(cx, "codeEditingPreferences", codeEditingPreferences{}, core.PersistOptions{}),
		inlayHintPreferences:        core.NewPersisted(cx, "editor.inlayHints.v1", defaultInlayHintPreferences, core.PersistOptions{}),
		problemsOptions:             core.NewPersisted(cx, "problemsOptions", problemsOptions{BySeverity: true}, core.PersistOptions{}),
		editorGeneralPreferences:    core.NewPersisted(cx, "editorGeneralPreferences", defaultEditorGeneralPreferences, core.PersistOptions{}),
		editorGeneralProjects:       core.NewPersisted(cx, "editorGeneralProjects", map[string]editorGeneralOverrides{}, core.PersistOptions{}),
		codeStylePreferences:        core.NewPersisted(cx, "editorCodeStyle", defaultCodeStylePreferences(), core.PersistOptions{}),
		codeStyleProjects:           core.NewPersisted(cx, "editorCodeStyleProjects", map[string]codeStylePreferences{}, core.PersistOptions{}),
		inspectionPreferences:       core.NewPersisted(cx, "editorInspectionSettings", defaultInspectionPreferences(), core.PersistOptions{}),
		inspectionProjects:          core.NewPersisted(cx, "editorInspectionProjects", map[string]inspectionProjectPreferences{}, core.PersistOptions{}),
		inspectionSeenCodes:         core.NewPersisted(cx, "editorInspectionSeenCodes", []inspectionSeenCode{}, core.PersistOptions{}),
		inspectionPaneRatio:         core.NewPersisted(cx, "editorInspectionPaneRatio", float32(0.5), core.PersistOptions{}),
		spellingService:             spelling.NewService(),
		spellingWords:               core.NewPersisted(cx, "spelling.ideWords", []string{}, core.PersistOptions{}),
		spellingProjectWords:        core.NewPersisted(cx, "spelling.projectWords", map[string][]string{}, core.PersistOptions{}),
		spellingDictionaries:        core.NewPersisted(cx, "spelling.customDictionaries", []string{}, core.PersistOptions{}),
		spellingDefault:             core.NewPersisted(cx, "spelling.defaultDictionary", "", core.PersistOptions{}),
		spellingRevision:            core.NewSignal[uint64](cx, 0),
		fileEncodingPreferences:     core.NewPersisted(cx, "editor.fileEncodings", defaultFileEncodingPreferences(), core.PersistOptions{}),
		fileEncodingProjects:        core.NewPersisted(cx, "editor.fileEncodingsProjects", map[string]fileEncodingPreferences{}, core.PersistOptions{}),
		fileAndCodeTemplatesSettings: core.NewPersisted(cx, "editor.fileTemplates.v1", fileandcodetemplates.PersistentSettings{
			Default:  fileandcodetemplates.Normalize(fileandcodetemplates.Preferences{}),
			Projects: map[string]fileandcodetemplates.Preferences{},
			Schemes:  map[string]fileandcodetemplates.Scheme{},
		}, core.PersistOptions{}),
		liveTemplatesSettings:       core.NewPersisted(cx, "editor.liveTemplates.v1", livetemplates.DefaultSettings(), core.PersistOptions{}),
		postfixSettings:             core.NewPersisted(cx, "editor.postfix.v1", postfix.DefaultSettings(), core.PersistOptions{}),
		macroSettings:               core.NewPersisted(cx, "editor.macros.v1", macros.Settings{}, core.PersistOptions{}),
		macroRecording:              core.NewSignal(cx, false),
		autoImportPreferences:       core.NewPersisted(cx, "autoImportPreferences", autoImportPreferences{}, core.PersistOptions{}),
		completionPreferences:       core.NewPersisted(cx, "completionPreferences", defaultCompletionPreferences, core.PersistOptions{}),
		editorAppearancePreferences: core.NewPersisted(cx, "editorAppearancePreferences", defaultEditorAppearancePreferences, core.PersistOptions{}),
		editorFonts:                 core.NewPersisted(cx, "editorFonts", editorFontSettings{Global: defaultEditorFontPreferences}, core.PersistOptions{}),
		distractionFree:             core.NewPersisted(cx, "distractionFree", false, core.PersistOptions{}),
		presentationMode:            core.NewSignal(cx, false),
		zenMode:                     core.NewSignal(cx, false),
		fullScreen:                  core.NewSignal(cx, false),
		mainToolbarItems:            core.NewPersisted(cx, "mainToolbarItems.v1", defaultMainToolbarPreferences, core.PersistOptions{}),
		projectStructureProjects:    core.NewPersisted(cx, "projectStructure.projects.v1", map[string]workspace.ProjectStructureConfig{}, core.PersistOptions{}),
		projectStructureCustomSDKs:  core.NewPersisted(cx, "projectStructure.customSDKs.v1", []workspace.CustomSDK{}, core.PersistOptions{}),
		clipboardHistory:            core.NewSignalFunc(cx, []string(nil), slices.Equal),
		goSDKPreferences:            core.NewPersisted(cx, "goSDKPreferences", goSDKPreferences{}, core.PersistOptions{}),
		jsRuntimePreferences:        core.NewPersisted(cx, "languages.javascript.runtime.v1", defaultJSRuntimeSettings(), core.PersistOptions{}),
		jsFormattersPreferences:     core.NewPersisted(cx, "languages.javascript.formatters.v1", defaultJSFormattersSettings(), core.PersistOptions{}),
		rustPreferences:             core.NewPersisted(cx, "languages.rust.v1", defaultRustSettingsState(), core.PersistOptions{}),
		zigPreferences:              core.NewPersisted(cx, "languages.zig.v1", defaultZigSettingsState(), core.PersistOptions{}),
		dotnetPreferences:           core.NewPersisted(cx, "languages.dotnet.v1", defaultDotnetSettingsState(), core.PersistOptions{}),
		cppPreferences:              core.NewPersisted(cx, "languages.cpp.v1", defaultCppSettingsState(), core.PersistOptions{}),
		kotlinPreferences:           core.NewPersisted(cx, "languages.kotlin.v1", defaultKotlinSettingsState(), core.PersistOptions{}),
		swiftPreferences:            core.NewPersisted(cx, "languages.swift.v1", defaultSwiftSettingsState(), core.PersistOptions{}),
		phpSettings:                 core.NewPersisted(cx, "phpSettings", phpSettingsStore{Global: workspace.DefaultPHPSettings()}, core.PersistOptions{}),
		rubySettings:                core.NewPersisted(cx, "rubySettings", rubySettingsStore{Global: workspace.DefaultRubySettings()}, core.PersistOptions{}),
		typescriptSettings:          core.NewPersisted(cx, "typescriptSettings", typescriptSettingsStore{Global: workspace.DefaultTypeScriptSettings()}, core.PersistOptions{}),
		flutterDartSettings:         core.NewPersisted(cx, "flutterDartSettings", flutterDartSettingsStore{Global: workspace.DefaultFlutterDartSettings()}, core.PersistOptions{}),
		debugFocusOnBreakpoint:      core.NewPersisted(cx, "debugFocusOnBreakpoint", true, core.PersistOptions{}),
		debugWatches:                core.NewPersisted(cx, "debugWatches", []string{}, core.PersistOptions{}),
		debugEvaluateHistory:        core.NewPersisted(cx, "debugEvaluateHistory", map[string][]string{}, core.PersistOptions{}),
		debuggerGeneral:             core.NewPersisted(cx, "debugger.general.v1", defaultDebuggerGeneralSettings(), core.PersistOptions{}),
		debuggerRevision:            core.NewSignal[uint64](cx, 0),
		debuggerDataViews:           core.NewPersisted(cx, "debugger.dataViews.v1", defaultDebuggerDataViewSettings(), core.PersistOptions{}),
		debuggerStepping:            core.NewPersisted(cx, "debugger.stepping.v1", defaultDebuggerSteppingSettings(), core.PersistOptions{}),
		pythonDebugger:              core.NewPersisted(cx, "debugger.python.v1", defaultPythonDebuggerSettings(), core.PersistOptions{}),
		runPreferences:              core.NewPersisted(cx, "run.preferences.v1", defaultRunSettings(), core.PersistOptions{}),
		runRerunConfirmation:        core.NewSignal(cx, (*runRerunConfirmation)(nil)),
		goProjects:                  core.NewPersisted(cx, "goProjectPreferences", map[string]goProjectPreferences{}, core.PersistOptions{}),
		lspPreferences:              core.NewPersisted(cx, "languages.lsp.v1", languageServersGlobalPreferences{}, core.PersistOptions{}),
		lspProjectPreferences:       core.NewPersisted(cx, "languages.lsp.projects.v1", map[string]languageServersProjectPreferences{}, core.PersistOptions{}),
		lspRevision:                 core.NewSignal[uint64](cx, 0),
		lsToolsCache:                newLanguageToolsDiscoveryCache(),
		pythonPreferences:           core.NewPersisted(cx, "languages.python.v1", pythonGlobalPreferences{}, core.PersistOptions{}),
		pythonProjectPreferences:    core.NewPersisted(cx, "languages.python.projects.v1", map[string]pythonProjectPreferences{}, core.PersistOptions{}),
		pythonRuff:                  core.NewPersisted(cx, "languages.python.ruff.v1", defaultPythonRuffSettings(), core.PersistOptions{}),
		pythonBlack:                 core.NewPersisted(cx, "languages.python.black.v1", defaultPythonBlackSettings(), core.PersistOptions{}),
		pythonDocstrings:            core.NewPersisted(cx, "languages.python.docstrings.v1", defaultPythonDocstringsSettings(), core.PersistOptions{}),
		pythonConsole:               core.NewPersisted(cx, "languages.python.console.v1", defaultPythonConsoleSettings(), core.PersistOptions{}),
		pythonRevision:              core.NewSignal[uint64](cx, 0),
		syncOnFocus:                 core.NewPersisted(cx, "syncOnFocus", true, core.PersistOptions{}),
		fileSavePreferences:         core.NewPersisted(cx, "fileSavePreferences", defaultFileSavePreferences, core.PersistOptions{}),
		historyLimit:                core.NewPersisted(cx, "historyLimit", workspace.LocalHistoryLimit{Days: 5, Megabytes: 512}, core.PersistOptions{}),
		toolCache:                   core.NewPersisted(cx, "toolCache", toolCachePreferences{}, core.PersistOptions{}),
		saveActionPreferences:       core.NewPersisted(cx, "saveActionPreferences", saveActionPreferences{}, core.PersistOptions{}),
		datePreferences:             core.NewPersisted(cx, "datePreferences", defaultDatePreferences, core.PersistOptions{}),
		terminalPreferences:         core.NewPersisted(cx, "terminalPreferences", defaultTerminalPreferences, core.PersistOptions{}),
		terminalProjectApps:         core.NewPersisted(cx, "terminalProjectApps", map[string]terminalPreferences{}, core.PersistOptions{}),
		terminalProjects:            core.NewPersisted(cx, "terminalProjects", map[string]terminalProjectPreferences{}, core.PersistOptions{}),
		consolePreferences:          core.NewPersisted(cx, "consolePreferences", defaultConsoleSettings(), core.PersistOptions{}),
		cmakePreferences:            core.NewPersisted(cx, "cmakePreferences", defaultCMakeSettings(), core.PersistOptions{}),
		gradlePreferences:           core.NewPersisted(cx, "gradlePreferences", gradleSettings{Global: defaultGradlePreferences()}, core.PersistOptions{}),
		mavenPreferences:            core.NewPersisted(cx, "mavenPreferences", mavenSettings{Global: defaultMavenPreferences()}, core.PersistOptions{}),
		javaPreferences:             core.NewPersisted(cx, "javaPreferences", javaSettings{Global: defaultJavaSDKPreferences()}, core.PersistOptions{}),
		frameworkPreferences:        core.NewPersisted(cx, "frameworks.settings.v1", defaultFrameworkSettingsStore(), core.PersistOptions{}),
		jsonSchemaMappings:          core.NewPersisted(cx, "languages.jsonSchemaMappings.v1", jsonSchemaMappingsStore{}, core.PersistOptions{}),
		settingsSyncConfig:          core.NewPersisted(cx, "settingsSyncConfig", settingsync.DefaultConfig(), core.PersistOptions{}),
		settingsSyncLastAt:          core.NewPersisted(cx, "settingsSyncLastSynced", int64(0), core.PersistOptions{}),
		settingsSyncState:           core.NewSignal(cx, settingsSyncUIState{}),
		deployment:                  core.NewPersisted(cx, "deploymentSettings", workspace.DefaultDeploymentSettingsState(), core.PersistOptions{}),
		buildPreferences:            core.NewPersisted(cx, "buildPreferences", defaultBuildSettings(), core.PersistOptions{}),
		notificationPreferences:     core.NewPersisted(cx, "notificationPreferences", notificationPreferences{}, core.PersistOptions{}),
		language:                    core.NewPersisted(cx, "language", "", core.PersistOptions{}),
		folderError:                 core.NewSignal(cx, ""),
		statusMessage:               core.NewSignal(cx, ""),
		windowNotifications:         newProjectNotifications(cx),
		closing:                     core.NewSignal(cx, false),
		pluginRegistryURL:           core.NewPersisted(cx, "pluginRegistryURL", plugins.DefaultRegistryURL, core.PersistOptions{}),
		pluginDevMode:               core.NewPersisted(cx, "pluginDevMode", false, core.PersistOptions{}),
		pluginPreferences:           core.NewPersisted(cx, "pluginPreferences", map[string]map[string]any{}, core.PersistOptions{}),
		mainWindowBounds:            core.NewPersisted(cx, mainWindowBoundsKey, savedWindowBounds{}, core.PersistOptions{}),
		windowPresented:             core.NewSignal(cx, false),
	}
	first := w.newEditorGroup()
	w.httpProxyRuntime = newHTTPProxyRuntime(cx, w.httpProxy)
	w.currentEditorGeneral = core.NewMemo(cx, w.effectiveEditorGeneral)
	w.currentEditorFont = core.NewMemo(cx, w.effectiveEditorFont)
	w.customKeymapProfiles = core.NewMemoFunc(cx, func() map[string]keymapCustomProfile {
		return keymapCustomProfiles(w.keymap.Get())
	}, nil)
	w.group = core.NewSignal(cx, first)
	w.editorLayout = core.NewSignal(cx, &editorLayout{group: first})
	w.active = core.NewMemo(cx, func() *buffer { return w.group.Get().active.Get() })
	w.tabs = core.NewMemoFunc(cx, func() []*buffer { return w.group.Get().tabs.Get() }, slices.Equal[[]*buffer])
	w.problemFiles = core.NewMemoFunc(cx, w.collectFileProblems, nil)
	w.problemErrorCount = core.NewMemo(cx, func() int {
		count := 0
		for _, items := range w.problemFiles.Get() {
			for _, item := range items {
				if item.Severity == baseeditor.SeverityError {
					count++
				}
			}
		}
		return count
	})
	// Install the theme before the first render so its styles track theme changes.
	cx.SetTheme(islandsTheme)
	cx.SetSubtreeAppearance(core.AppearanceSystem)
	cx.Effect(func() {
		if language := w.language.Get(); language != "" {
			cx.SetLocale(language)
		}
	})
	cx.Effect(func() { w.applyAppearance(cx) })
	w.watchFileIconTheme(cx)
	icons.ProvideFileIconTheme(cx, w.fileIconTheme)
	cx.Effect(func() {
		w.presentationPreferences.Get()
		w.clearPresentation()
	})
	cx.Effect(func() { applyScrollbarContrast(cx, w.contrastScrollbars.Get(), false) })
	cx.Effect(func() { desktop.SetTitleBar(cx, desktop.TitleBarHidden, w.metrics().header) })
	w.initPlugins(cx)
	w.initNativeUpdater(cx)
	w.actions = w.registerActions()
	cx.Post(w.triggerAutoSettingsSyncOnStartup)
	cx.Post(w.triggerAutoUpdateCheckOnStartup)
	cx.Effect(func() {
		if w.remoteDevelopment.Get().HostKind == remoteDevelopmentWSL {
			w.refreshWSLDistros()
		}
	})
	popupMenuKey.Provide(cx, w.contextMenu)
	cx.Effect(func() {
		w.project.Get()
		w.openDialog.Get()
		w.contextMenu.close(false)
	})
	cx.Effect(func() {
		w.externalTools.Get()
		if w.plugins != nil {
			w.plugins.revision.Get()
		}
		w.bindWorkbenchActionKeys(cx)
	})
	w.lspAutoInstallDisabled.Store(!w.lspPreferences.GetUntracked().autoInstallEnabled())
	cx.Effect(func() {
		w.lspAutoInstallDisabled.Store(!w.lspPreferences.Get().autoInstallEnabled())
	})
	w.installWindowCloseHandlers()
	cx.OnMemoryPressure(w.handleMemoryPressure)
	w.watchMainWindowBounds()
	w.watchEditorSession()
	w.watchWindowActivation()
	w.watchAutoSave()
	w.watchModifierTaps()
	cx.Effect(func() {
		w.windowTitle = w.documentWindowTitle(cx)
		desktop.SetTitle(cx, w.windowTitle)
	})
	return w
}

func (w *workbench) pickProject() {
	if w.confirming || w.closing.Get() {
		return
	}
	w.cx.PickDirectories(core.PickDirectoriesOptions{Title: locales.OpenFolder(w.cx), Start: w.defaultProjectDirectory.Get()}, func(dirs []core.Directory, err error) {
		if err != nil {
			w.reportFolderError(locales.OpenFailed(w.cx, w.reason(err)))
		} else if len(dirs) != 0 {
			w.openProject(dirs[0].Path)
		}
	})
}

func (w *workbench) openProject(path string) {
	w.requestProject(path, false, nil)
}

func (w *workbench) requestProject(path string, recent bool, afterOpen func(*workbench, *projectTree)) {
	if metadataPath, remote := remoteProjectCacheMetadataPath(w.cx.DataDir(), path); remote {
		w.openRemoteProjectCache(path, metadataPath)
		return
	}
	w.loadProject(path, recent, afterOpen, true)
}

func (w *workbench) loadProject(path string, recent bool, afterOpen func(*workbench, *projectTree), usePolicy bool) {
	w.loadProjectWithMode(path, recent, afterOpen, usePolicy, false)
}

func (w *workbench) loadProjectWithMode(path string, recent bool, afterOpen func(*workbench, *projectTree), usePolicy, inNewTab bool) {
	if w.confirming || w.closing.Get() {
		return
	}
	w.cancelRemoteProjectConnect()
	w.projectRequest++
	id := w.projectRequest
	w.clearFolderError()
	if recent {
		w.openingRecentProject.Set(path)
	} else {
		w.openingRecentProject.Set("")
	}
	var legacy []string
	migrate := !w.projectTrust.Get().Initialized && w.projectTrust.Err() == nil
	if migrate {
		legacy = slices.Clone(w.recent.Get())
	}
	go func() {
		next, err := workspace.OpenFolder(path)
		var canonical string
		missing := false
		if err == nil {
			canonical, err = next.CanonicalPath()
		}
		if recent && err != nil {
			info, statErr := os.Stat(path)
			missing = errors.Is(statErr, fs.ErrNotExist) || statErr == nil && !info.IsDir()
		}
		migrated := make(map[string]bool, len(legacy))
		for _, previous := range legacy {
			if canonical, err := filepath.EvalSymlinks(previous); err == nil {
				migrated[canonical] = true
			}
		}
		w.cx.Post(func() {
			if id != w.projectRequest || w.closing.Get() {
				return
			}
			if err != nil {
				w.clearProjectOpening()
				if missing {
					w.confirmRemoveRecent(path, true, core.FocusedRef(w.cx))
				} else {
					w.reportFolderError(locales.OpenFailed(w.cx, w.reason(err)))
				}
				return
			}
			for _, window := range *w.workbenches {
				for _, tab := range window.projectTabs.Get() {
					if tab.tree != nil && tab.tree.root.SameProject(next) {
						w.clearProjectOpening()
						if window.project.Get() != tab.tree {
							window.switchProjectTab(tab)
						}
						window.cx.CurrentWindow().Focus()
						if afterOpen != nil {
							afterOpen(window, tab.tree)
						}
						if window != w && !usePolicy && w.project.Get() == nil {
							w.cx.CurrentWindow().Close()
						}
						return
					}
				}
			}
			if migrate && !w.projectTrust.Get().Initialized {
				trust := w.projectTrust.Get()
				trust.Projects, trust.Initialized = migrated, true
				w.storeSetting(w.projectTrust.Set(trust))
			}
			openWithTrust := func(asTab bool) {
				open := func() { w.readProjectSessionWithMode(id, next, canonical, afterOpen, asTab) }
				if _, decided := w.projectTrust.Get().Decision(canonical); decided {
					open()
				} else {
					w.clearProjectOpening()
					w.trustPromptFor(canonical, open)
				}
			}
			openHere := func() { openWithTrust(false) }
			openInTab := func() { openWithTrust(true) }
			if usePolicy && (w.project.Get() != nil || w.lightEdit.Get()) {
				var tabHandler func()
				if w.project.Get() != nil {
					tabHandler = openInTab
				}
				w.routeProjectOpenWithTab(next.Path, openHere, func() {
					w.clearProjectOpening()
					w.openProjectInWindow(next.Path, afterOpen)
				}, tabHandler)
				return
			}
			openWithTrust(inNewTab && w.project.Get() != nil)
		})
	}()
}

func (w *workbench) clearProjectOpening() {
	w.openingStartupProject.Set("")
	w.openingRecentProject.Set("")
}

func (w *workbench) readProjectSession(id uint64, root *workspace.Folder, canonical string, afterOpen func(*workbench, *projectTree)) {
	w.readProjectSessionWithMode(id, root, canonical, afterOpen, false)
}

func (w *workbench) readProjectSessionWithMode(id uint64, root *workspace.Folder, canonical string, afterOpen func(*workbench, *projectTree), inNewTab bool) {
	session := w.sessions.Get()[root.Path]
	if session.Layout == nil {
		w.finishOpenProject(id, root, canonical, session, nil, afterOpen, inNewTab)
		return
	}
	scratches := w.scratchDirectory()
	encodingOptions := w.fileEncodingOptions(root.Path, "")
	go func() {
		reads := make(map[string]*workspace.Document)
		readSessionDocuments(root, scratches, session.Layout, reads, encodingOptions)
		w.cx.Post(func() { w.finishOpenProject(id, root, canonical, session, reads, afterOpen, inNewTab) })
	}()
}

func (w *workbench) finishOpenProject(id uint64, root *workspace.Folder, canonical string, session editorSession, reads map[string]*workspace.Document, afterOpen func(*workbench, *projectTree), inNewTab bool) {
	if id != w.projectRequest || w.closing.Get() {
		return
	}
	if inNewTab && w.project.Get() != nil {
		w.clearProjectOpening()
		w.saveEditorSession()
		w.syncActiveProjectTab()
		first := w.newEditorGroup()
		tree := newProjectTree(w, root, canonical)
		tab := w.newProjectTab(tree, &editorLayout{group: first}, first)
		w.cx.Batch(func() {
			if w.openDialog.Get() == gotoLineID {
				w.openDialog.Set("")
			}
			w.group.Set(first)
			w.editorLayout.Set(tab.editorLayout)
			w.closedTabs.Set(nil)
			w.clearStatusMessage()
			w.clearFolderError()
			w.clearWindowNotifications()
			w.pane.Set("")
			w.lightEdit.Set(false)
			w.projectTabs.Set(append(slices.Clone(w.projectTabs.Get()), tab))
			w.project.Set(tree)
		})
		tree.readScratches()
		w.restoreEditorSession(tree, session, reads)
		w.syncActiveProjectTab()
		w.rememberRecent(w.recent, root.Path, 0)
		w.cancelPendingProjectTabPersist()
		w.storeSetting(w.startupProject.Set(root.Path))
		if afterOpen != nil {
			w.cx.Post(func() {
				if id == w.projectRequest && w.project.Get() == tree {
					afterOpen(w, tree)
				}
			})
		}
		return
	}
	w.guardClose(w.allTabs(), func(ok bool) {
		w.clearProjectOpening()
		if ok && id == w.projectRequest {
			w.saveEditorSession()
			w.cancelPendingProjectTabPersist()
			previous := w.project.Get()
			tabs := slices.Clone(w.projectTabs.Get())
			var previousTab *projectTab
			for _, existing := range tabs {
				if existing.tree == previous {
					previousTab = existing
					break
				}
			}
			if previousTab != nil {
				previousTab.disposeHolders()
			}
			if previous != nil {
				w.disposeProjectTree(previous)
			}
			w.clearTabs()
			w.lightEdit.Set(false)
			tree := newProjectTree(w, root, canonical)
			tab := w.newProjectTab(tree, w.editorLayout.Get(), w.group.Get())
			replaced := false
			for i, existing := range tabs {
				if existing.tree == previous {
					tabs[i] = tab
					replaced = true
					break
				}
			}
			if !replaced {
				tabs = []*projectTab{tab}
			}
			w.cx.Batch(func() {
				w.projectTabs.Set(tabs)
				w.project.Set(tree)
			})
			tree.readScratches()
			w.restoreEditorSession(tree, session, reads)
			w.syncActiveProjectTab()
			w.rememberRecent(w.recent, root.Path, 0)
			w.storeSetting(w.startupProject.Set(root.Path))
			if afterOpen != nil {
				w.cx.Post(func() {
					if id == w.projectRequest && w.project.Get() == tree {
						afterOpen(w, tree)
					}
				})
			}
		}
	})
}

func (w *workbench) storeSetting(err error) {
	if err != nil {
		w.reportFolderError(err.Error())
	}
}

// A zero limit keeps every entry in the recent-project list.
func (w *workbench) rememberRecent(list *core.Persisted[[]string], entry string, limit int) {
	w.storeSetting(list.Update(func(previous []string) []string {
		recent := []string{entry}
		for _, other := range previous {
			if len(recent) == limit {
				break
			}
			if other != entry {
				recent = append(recent, other)
			}
		}
		return recent
	}))
}

func (w *workbench) currentAppearance() appearanceSetting {
	if s := w.appearance.Get(); s <= solarizedDark {
		return s
	}
	return islandsLight
}

func (w *workbench) activeTheme(cx *core.Scope) appearanceSetting {
	if scheme := w.currentAppearance(); scheme != followSystem {
		return scheme
	}
	return w.preferredThemes.Get().theme(cx.Env().Dark())
}

func (w *workbench) manualAppearance() appearanceSetting {
	if s := w.currentAppearance(); s != followSystem {
		return s
	}
	if s := w.themeBeforeSync.Get(); s >= islandsLight && s <= solarizedDark {
		return s
	}
	return islandsLight
}

func (w *workbench) setAppearance(s appearanceSetting) {
	if err := w.uiThemeID.Set(""); err != nil {
		w.storeSetting(err)
	}
	if s == followSystem && w.currentAppearance() != followSystem {
		w.storeSetting(w.themeBeforeSync.Set(w.currentAppearance()))
	}
	w.storeSetting(w.appearance.Set(s))
}

func (w *workbench) setToolNames(on bool) error {
	prefs := w.stripeSizes.Get()
	for side := range prefs {
		prefs[side].Names = stripeFollowAppearance
	}
	if err := w.stripeSizes.Set(prefs); err != nil {
		return err
	}
	return w.toolNames.Set(on)
}

func (w *workbench) closeProject() {
	if w.confirming || w.closing.Get() {
		return
	}
	if active := w.activeProjectTab(); active != nil && len(w.projectTabs.Get()) >= 2 {
		w.closeProjectTab(active)
		return
	}
	w.cancelRemoteProjectConnect()
	w.projectRequest++
	w.clearProjectOpening()
	w.guardClose(w.allTabs(), func(ok bool) {
		if ok {
			w.leaveProject()
			if w.exitPreferences.Get().CloseWithoutWelcome {
				w.cx.CurrentWindow().Close()
			}
		}
	})
}

func (w *workbench) leaveProject() {
	w.saveClosingEditorSession()
	w.cancelPendingProjectTabPersist()
	for _, tab := range w.projectTabs.GetUntracked() {
		tab.disposeHolders()
	}
	if tree := w.project.Get(); tree != nil {
		w.disposeProjectTree(tree)
		if w.startupProject.Get() == tree.root.Path {
			w.storeSetting(w.startupProject.Set(""))
		}
	}
	w.projectTabs.Set(nil)
	w.clearTabs()
	w.lightEdit.Set(false)
	w.project.Set(nil)
	w.clearStatusMessage()
	w.clearFolderError()
	w.clearWindowNotifications()
}

func (w *workbench) activateProject() {
	if tree := w.project.Get(); tree != nil && !w.hideFocusedDock(tree, projectPaneID) {
		w.focusProject()
	}
}

func (w *workbench) focusProject() {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	tree.docks.show(projectPaneID)
	w.focusDock(tree, projectPaneID, tree.ref.Focus)
}

func (w *workbench) reason(err error) string {
	tr := locales.For(w.cx)
	var mavenErr *workspace.MavenNotFoundError
	if errors.As(err, &mavenErr) {
		checked := strings.Join(mavenErr.Checked, ", ")
		if mavenErr.IsDaemon {
			return tr.MavenDaemonNotFound(checked)
		}
		return tr.MavenNotFound(checked)
	}
	switch {
	case errors.Is(err, workspace.ErrText):
		return tr.Utf8Required()
	case errors.Is(err, workspace.ErrReadOnly):
		return tr.FileReadOnly()
	case errors.Is(err, workspace.ErrFileSize):
		return tr.ViewerSizeLimit()
	case errors.Is(err, workspace.ErrRegular):
		return tr.RegularRequired()
	case errors.Is(err, fs.ErrPermission):
		return tr.PermissionDenied()
	case errors.Is(err, fs.ErrNotExist):
		return tr.FileMissing()
	case errors.Is(err, workspace.ErrChanged):
		return tr.PathChanged()
	case errors.Is(err, workspace.ErrRestricted):
		return tr.ProjectRestricted()
	default:
		return err.Error()
	}
}
