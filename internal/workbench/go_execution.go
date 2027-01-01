package workbench

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func cmakeProjectPresent(tree *projectTree) bool {
	if tree == nil {
		return false
	}
	if directory := tree.dirs["."]; directory != nil {
		for _, entry := range directory.Entries {
			if entry.Name() == "CMakeLists.txt" {
				return true
			}
		}
	}
	return false
}

const (
	goBuildID        = "build.project"
	buildModuleID    = "build.module"
	rebuildProjectID = "build.rebuild"
	buildArtifactsID = "build.artifacts"
	stopBuildID      = "build.stop"
	goRunID          = "run.run"
	goTestID         = "run.goTest"
	goStopID         = "run.stop"
	goRerunID        = "run.rerun"
	goConfigureID    = "run.editConfigurations"
	goChooseConfigID = "run.chooseConfig"
	goChooseDebugID  = "run.chooseDebugConfig"
	goRunContextID   = "run.runContext"
	goDebugContextID = "run.debugContext"
	cmakeConfigureID = "build.cmakeConfigure"
	cmakeBuildID     = "build.cmakeBuild"
	runPaneID        = "run"
	buildPaneID      = "build"
)

type runBeforeLaunchTask struct {
	Kind       string `json:"kind"`
	Target     string `json:"target,omitempty"`
	ProjectDir string `json:"projectDir,omitempty"`
}

type goRunConfig struct {
	ID, Name, Folder                       string
	TypeID, Executable, ArgumentsText      string                `json:",omitempty"`
	BuildTool                              string                `json:",omitempty"`
	BuildToolProfile                       int                   `json:",omitempty"`
	BuildToolBuild                         bool                  `json:",omitempty"`
	ModuleDir                              string                `json:",omitempty"`
	WorkingDirectory, GenericEnvironment   string                `json:",omitempty"`
	Params                                 map[string]string     `json:",omitempty"`
	PythonTargetMode, PythonTarget         string                `json:",omitempty"`
	PythonTestRunner, PythonTestPattern    string                `json:",omitempty"`
	PythonInterpreter                      string                `json:",omitempty"`
	DjangoSettingsModule                   string                `json:",omitempty"`
	PythonFrameworkNoReload                bool                  `json:",omitempty"`
	RemoteHost, RemotePort                 string                `json:",omitempty"`
	DebugURL                               string                `json:",omitempty"`
	AutoReconnect                          bool                  `json:",omitempty"`
	WatchMode                              bool                  `json:",omitempty"`
	JSTestTarget, JSTestPattern            string                `json:",omitempty"`
	SkipFiles                              []string              `json:",omitempty"`
	LocalRoot, RemoteRoot                  string                `json:",omitempty"`
	Target                                 string                `json:",omitempty"`
	CompoundIDs                            []string              `json:",omitempty"`
	AllowParallel                          bool                  `json:",omitempty"`
	StdinFile                              string                `json:",omitempty"`
	EnvFiles                               []string              `json:",omitempty"`
	OutputFile                             string                `json:",omitempty"`
	ShowOnStdout                           bool                  `json:",omitempty"`
	ShowOnStderr                           bool                  `json:",omitempty"`
	EmulateTerminal                        bool                  `json:",omitempty"`
	IsTest                                 bool                  `json:",omitempty"`
	BuildPolicy                            string                `json:",omitempty"`
	DebugAdapter                           string                `json:",omitempty"`
	BeforeLaunch                           []runBeforeLaunchTask `json:",omitempty"`
	Task                                   workspace.GoTask
	Custom, Pinned                         bool
	Shared, LocalTarget, NoDebug           bool
	HideToolWindow, FocusToolWindow        bool
	ProgramText, ToolText, EnvironmentText *string
	skipRerunConfirm                       bool
	keepDashboardSelection                 bool
	onLaunch                               func(*goExecution)
}

func isBuildOnlyRunConfig(config goRunConfig) bool {
	if config.Task.Kind == workspace.GoBuild || config.BuildTool == "cmake" || isJavaBuildTool(config.BuildTool) || config.BuildTool == "xcode" || config.BuildTool == "swift" || config.BuildTool == "cocoapods" {
		return true
	}
	if config.BuildTool == "dotnet" && config.TypeID != "dotnet-test" {
		return true
	}
	return false
}

func cloneRunConfig(c goRunConfig) goRunConfig {
	if c.Params != nil {
		cp := make(map[string]string, len(c.Params))
		for k, v := range c.Params {
			cp[k] = v
		}
		c.Params = cp
	}
	c.CompoundIDs = slices.Clone(c.CompoundIDs)
	c.SkipFiles = slices.Clone(c.SkipFiles)
	c.EnvFiles = slices.Clone(c.EnvFiles)
	c.BeforeLaunch = slices.Clone(c.BeforeLaunch)
	c.Task.Arguments = slices.Clone(c.Task.Arguments)
	c.Task.ToolArguments = slices.Clone(c.Task.ToolArguments)
	c.Task.Environment = slices.Clone(c.Task.Environment)
	if c.ProgramText != nil {
		v := *c.ProgramText
		c.ProgramText = &v
	}
	if c.ToolText != nil {
		v := *c.ToolText
		c.ToolText = &v
	}
	if c.EnvironmentText != nil {
		v := *c.EnvironmentText
		c.EnvironmentText = &v
	}
	c.skipRerunConfirm = false
	c.keepDashboardSelection = false
	c.onLaunch = nil
	return c
}

func cloneRunConfigs(items []goRunConfig) []goRunConfig {
	if items == nil {
		return nil
	}
	out := make([]goRunConfig, len(items))
	for i, c := range items {
		out[i] = cloneRunConfig(c)
	}
	return out
}

type projectRunConfigs struct {
	Items       []goRunConfig
	Selected    int
	CurrentFile bool
	Recent      []string
	Folders     []string
	Templates   []goRunConfig
}

type projectExecutions struct {
	run, build *core.Signal[*goExecution]
	tabs       *core.Signal[[]*goExecution]
	shared     *core.Signal[*sharedRunConfigFile]
}

type executionOutcome uint32

const (
	executionOutcomeRunning executionOutcome = iota
	executionOutcomeSucceeded
	executionOutcomeFailed
	executionOutcomeStopped
)

type goExecution struct {
	executionConsole
	config            goRunConfig
	rerun             func()
	cancel            context.CancelFunc
	done              chan struct{}
	cmdPID            atomic.Int64 // Controlled subprocess PID from GoEvent{Action:"pid"} ONLY; cleared on exit.
	jvmPID            atomic.Int64 // Read-only JVM PID parsed from stdout banner (for jstack/jcmd ONLY; NEVER killed).
	finished          atomic.Bool
	gracefulExiting   atomic.Bool
	outcome           atomic.Uint32
	managedInServices bool
	active            *core.Signal[bool]
	stopping          *core.Signal[bool]
	failed            *core.Signal[bool]
	pinned            *core.Signal[bool]
	status            *core.Signal[string]
	change            *core.Signal[uint64]
	selectedTest      *core.Signal[string]
	tests             map[string]*goTestResult
	order             []string
	build             *core.Signal[*goBuildResult]
}

// processID returns the controlled subprocess PID while the process is still running.
// It never returns a stdout-parsed banner PID.
func (s *goExecution) processID() int {
	if s == nil || s.finished.Load() {
		return 0
	}
	return int(s.cmdPID.Load())
}

// jvmProcessID returns the best PID for read-only diagnostics (e.g. jstack/jcmd),
// preferring a banner-reported child JVM PID and falling back to the controlled process PID.
func (s *goExecution) jvmProcessID() int {
	if s == nil || s.finished.Load() {
		return 0
	}
	if pid := int(s.jvmPID.Load()); pid > 0 {
		return pid
	}
	return int(s.cmdPID.Load())
}

func (s *goExecution) markFinished() {
	if s == nil {
		return
	}
	s.finished.Store(true)
	s.cmdPID.Store(0)
	s.jvmPID.Store(0)
	s.gracefulExiting.Store(false)
}

func (s *goExecution) stopOrForceKill() {
	if s == nil || !s.active.Get() {
		return
	}
	if s.stopping != nil && s.stopping.Get() {
		// Only ever force-kill the IDE-launched controlled cmdPID, never a stdout banner PID.
		pid := s.processID()
		if pid > 0 {
			go func() { _ = workspace.ForceKillProcess(pid) }()
		}
		if s.cancel != nil {
			s.cancel()
		}
		return
	}
	if s.stopping != nil {
		s.stopping.Set(true)
	}
	if s.cancel != nil {
		s.cancel()
	}
}

func (s *goExecution) gracefulExit(ownerCtx context.Context, baseURL string, onNotice func(string)) {
	if s == nil || !s.active.Get() {
		return
	}
	if !s.gracefulExiting.CompareAndSwap(false, true) {
		return
	}
	if s.stopping != nil {
		s.stopping.Set(true)
	}
	if baseURL != "" && workspace.IsLoopbackURL(baseURL) {
		cancel := s.cancel
		parent := ownerCtx
		if parent == nil {
			parent = context.Background()
		}
		go func() {
			defer s.gracefulExiting.Store(false)
			reqCtx, reqCancel := context.WithTimeout(parent, 2*time.Second)
			defer reqCancel()
			if err := workspace.RequestActuatorShutdown(reqCtx, baseURL); err != nil {
				if onNotice != nil {
					onNotice(fmt.Sprintf("Graceful shutdown fallback (%v); sending termination signal…\n", err))
				}
				if cancel != nil {
					cancel()
				}
			}
		}()
		return
	}
	s.gracefulExiting.Store(false)
	if s.cancel != nil {
		s.cancel()
	}
}

type runOutput struct {
	stream workspace.GoOutputStream
	text   string
}

type goTestResult struct {
	name, pkg, action string
	elapsed           float64
	path              string
	line              int
	snapshotFailed    bool
	output            []runOutput
}

func newProjectExecutions(cx *core.Scope) *projectExecutions {
	return &projectExecutions{
		run: core.NewSignal(cx, (*goExecution)(nil)), build: core.NewSignal(cx, (*goExecution)(nil)),
		tabs:   core.NewSignalFunc(cx, []*goExecution(nil), slices.Equal),
		shared: core.NewSignal(cx, (*sharedRunConfigFile)(nil)),
	}
}

func (w *workbench) executionActions(projectRequired func(locales.Messages) string) actionCatalog {
	active := func(tr locales.Messages) string {
		if why := projectRequired(tr); why != "" {
			return why
		}
		if w.currentExecution() == nil {
			return tr.NoExecution()
		}
		return ""
	}
	contextRequired := func(tr locales.Messages) string {
		if reason := projectRequired(tr); reason != "" {
			return reason
		}
		if !w.hasContextRunConfig() {
			return tr.RequiresRunnableFile()
		}
		return ""
	}
	buildRequired := func(tr locales.Messages) string {
		if why := projectRequired(tr); why != "" {
			return why
		}
		if session := w.project.Get().executions.build.Get(); session != nil && session.active.Get() {
			return tr.BuildInProgress()
		}
		return ""
	}
	cmakeRequired := func(tr locales.Messages) string {
		if reason := projectRequired(tr); reason != "" {
			return reason
		}
		tree := w.project.Get()
		if !cmakeProjectPresent(tree) {
			return tr.SettingsCMakeNeedsProject()
		}
		settings := w.cmakeSettingsDraft(tree.root.Path)
		profiles := settings.Global
		if settings.ProjectScope && settings.ProjectOverride {
			profiles = settings.Project
		}
		if len(profiles) == 0 {
			return tr.SettingsCMakeNoProfiles()
		}
		if session := w.project.Get().executions.build.Get(); session != nil && session.active.Get() {
			return tr.BuildInProgress()
		}
		return ""
	}
	buildAction := func(id, key string, label func(locales.Messages) string, current, rebuild bool) workbenchAction {
		return workbenchAction{id: id, label: label, menu: locales.Messages.BuildMenu, shortcut: key,
			reason: buildRequired, keyWhen: core.KeyAlways, run: func() { w.startGoBuild(current, rebuild) }}
	}
	return append(actionCatalog{
		{id: runAnythingID, label: locales.Messages.RunAnythingAction, menu: locales.Messages.RunMenu, reason: projectRequired, run: w.showRunAnything},
		buildAction(goBuildID, "mod+f9", locales.Messages.BuildProject, false, false),
		{id: cmakeConfigureID, label: locales.Messages.SettingsCMakeConfigure, menu: locales.Messages.BuildMenu, reason: cmakeRequired,
			run: func() { w.startCMakeExecution(false) }},
		{id: cmakeBuildID, label: locales.Messages.SettingsCMakeBuild, menu: locales.Messages.BuildMenu, reason: cmakeRequired,
			run: func() { w.startCMakeExecution(true) }},
		{id: javaBuildID, label: locales.Messages.JavaBuildProject, menu: locales.Messages.BuildMenu, reason: buildRequired,
			run: func() { w.startJavaBuild(w.project.Get(), false) }},
		w.dependencyAnalyzerAction(projectRequired),
		buildAction(buildModuleID, "", locales.Messages.BuildModule, true, false),
		buildAction(rebuildProjectID, "", locales.Messages.RebuildProject, false, true),
		buildAction(buildArtifactsID, "", locales.Messages.BuildArtifacts, true, false),
		{id: stopBuildID, label: locales.Messages.StopBuild, menu: locales.Messages.BuildMenu, reason: func(tr locales.Messages) string {
			if why := projectRequired(tr); why != "" {
				return why
			}
			if s := w.project.Get().executions.build.Get(); s == nil || !s.active.Get() {
				return tr.NoActiveExecution()
			}
			return ""
		}, run: func() { w.project.Get().executions.build.Get().cancel() }},
		{id: goRunID, label: locales.Messages.Run, menu: locales.Messages.RunMenu, shortcut: "ctrl+r", reason: w.selectedRunConfigurationRunnable, keyWhen: core.KeyAlways,
			run: func() {
				tree := w.project.Get()
				w.startExecution(tree, w.selectedRunConfig(tree))
			}},
		{id: goTestID, label: locales.Messages.RunGoTests, menu: locales.Messages.RunMenu, reason: projectRequired,
			run: func() {
				w.startExecution(w.project.Get(), goRunConfig{Name: locales.RunGoTests(w.cx), Task: workspace.GoTask{Kind: workspace.GoTest, Directory: "."}})
			}},
		{id: goStopID, label: locales.Messages.StopExecution, menu: locales.Messages.RunMenu, shortcut: "mod+f2", keyWhen: core.KeyAlways,
			reason: func(tr locales.Messages) string {
				if s := w.goDebugSession(); s != nil && s.active.Get() && w.activeDock(w.project.Get()) == debugPaneID {
					return ""
				}
				if why := active(tr); why != "" {
					return why
				}
				if !w.currentExecution().active.Get() {
					return tr.NoActiveExecution()
				}
				return ""
			},
			run: func() {
				if s := w.goDebugSession(); s != nil && s.active.Get() && w.activeDock(w.project.Get()) == debugPaneID {
					s.cancel()
				} else {
					w.currentExecution().cancel()
				}
			}},
		{id: goRerunID, label: locales.Messages.Rerun, menu: locales.Messages.RunMenu,
			reason: active, run: func() { w.currentExecution().rerun() }},
		{id: goChooseConfigID, label: locales.Messages.ChooseRunConfiguration, menu: locales.Messages.RunMenu,
			shortcut: w.runConfigShortcut("ctrl+alt+r", "alt+shift+f10"), keyWhen: core.KeyAlways,
			reason: projectRequired, run: func() { w.toggleRunChooser(runChooserRun) }},
		{id: goChooseDebugID, label: locales.Messages.ChooseDebugConfiguration, menu: locales.Messages.RunMenu,
			shortcut: w.runConfigShortcut("ctrl+alt+d", "alt+shift+f9"), keyWhen: core.KeyAlways,
			reason: projectRequired, run: func() { w.toggleRunChooser(runChooserDebug) }},
		{id: goConfigureID, label: locales.Messages.EditRunConfigurations, menu: locales.Messages.RunMenu,
			shortcut: w.runConfigShortcut("ctrl+alt+shift+r", ""), keyWhen: core.KeyAlways,
			reason: projectRequired, run: w.showRunConfig},
		{id: goRunContextID, label: locales.Messages.RunContextConfiguration, menu: locales.Messages.RunMenu,
			shortcut: "ctrl+shift+r", reason: contextRequired, run: func() {
				config, _ := w.contextRunConfig()
				w.startExecution(w.project.Get(), config)
			}},
		{id: goDebugContextID, label: locales.Messages.DebugContextConfiguration, menu: locales.Messages.RunMenu,
			shortcut: "ctrl+shift+d", reason: contextRequired, run: func() {
				config, _ := w.contextRunConfig()
				w.debugGoConfig(w.project.Get(), config)
			}},
	}, w.dotnetExecutionActions(projectRequired)...)
}

func (w *workbench) hasContextRunConfig() bool {
	tab := w.active.Get()
	if _, ok := goRunConfigForTab(tab); ok {
		return true
	}
	if pythonContextRunAvailable(tab) {
		return true
	}
	if _, ok := w.javaContextRunConfigForTab(w.project.Get(), tab); ok {
		return true
	}
	_, ok := multiLangContextRunConfigForTab(tab)
	return ok
}

func (w *workbench) contextRunConfig() (goRunConfig, bool) {
	tab := w.active.Get()
	if cfg, ok := goRunConfigForTab(tab); ok {
		return cfg, true
	}
	if cfg, ok := w.pythonRunConfigForTab(w.project.Get(), tab); ok {
		return cfg, true
	}
	if cfg, ok := w.javaContextRunConfigForTab(w.project.Get(), tab); ok {
		return cfg, true
	}
	return multiLangContextRunConfigForTab(tab)
}

func goRunConfigForTab(tab *buffer) (goRunConfig, bool) {
	if tab == nil || tab.input != nil {
		return goRunConfig{}, false
	}
	path := tab.path.Get()
	if !filepath.IsLocal(path) || filepath.Ext(path) != ".go" {
		return goRunConfig{}, false
	}
	config := goRunConfig{Name: filepath.Base(path), Task: workspace.GoTask{
		Kind: workspace.GoRun, Directory: filepath.Dir(path), Package: ".",
	}}
	if strings.HasSuffix(path, "_test.go") {
		config.Task.Kind = workspace.GoTest
	}
	return config, true
}

func projectHasGoProject(tree *projectTree) bool {
	if tree == nil || tree.root == nil {
		return false
	}
	return projectHasGoBuild(tree) || tree.hasGoFiles()
}

func isStaleDefaultGoRunConfig(c goRunConfig) bool {
	return !c.Custom && c.TypeID == "" && (c.ID == "go:run" || c.ID == "go:test")
}

func (w *workbench) defaultProjectRunConfigs(tree *projectTree) []goRunConfig {
	if tree == nil || tree.root == nil {
		return nil
	}
	hasGo := projectHasGoProject(tree)
	hasJava := mavenProjectPresent(tree) || gradleProjectPresent(tree)
	hasDotnet := dotnetProjectPresent(tree)
	hasSwift := swiftProjectPresent(tree)

	var items []goRunConfig
	if hasGo {
		items = append(items,
			goRunConfig{ID: "go:run", Name: "go run .", Task: workspace.GoTask{Kind: workspace.GoRun, Directory: "."}},
			goRunConfig{ID: "go:test", Name: "go test ./...", Task: workspace.GoTask{Kind: workspace.GoTest, Directory: ".", Package: "./..."}},
		)
	}
	if hasJava {
		items = append(items, w.defaultJavaRunConfigs(tree)...)
	}
	if hasDotnet {
		items = append(items, w.defaultDotnetRunConfigs(tree)...)
	}
	if hasSwift {
		items = append(items, w.defaultSwiftRunConfigs(tree)...)
	}
	if len(items) > 0 {
		return items
	}
	if fileExistsAt(filepath.Join(tree.root.Path, "Cargo.toml")) {
		return []goRunConfig{
			{ID: "cargo:run", Name: "cargo run", TypeID: "cargo-run", Executable: "cargo", ArgumentsText: "run", WorkingDirectory: "."},
			{ID: "cargo:test", Name: "cargo test", TypeID: "cargo-test", Executable: "cargo", ArgumentsText: "test", WorkingDirectory: "."},
		}
	}
	if fileExistsAt(filepath.Join(tree.root.Path, "build.zig")) {
		return []goRunConfig{
			{ID: "zig:run", Name: "zig build run", TypeID: "zig-run", Executable: "zig", ArgumentsText: "build run", WorkingDirectory: "."},
			{ID: "zig:test", Name: "zig build test", TypeID: "zig-test", Executable: "zig", ArgumentsText: "build test", WorkingDirectory: "."},
		}
	}
	if unreal, hasUnreal := tree.root.DiscoverUnrealProject(); hasUnreal {
		for _, target := range unreal.BuildTargets {
			args := workspace.UnrealBuildToolArgs(unreal.Path, target.Name, workspace.UnrealPlatformName(), "Development")
			items = append(items, goRunConfig{
				ID: "unreal:build:" + target.Name, Name: "Unreal Build: " + target.Name,
				TypeID: "unreal-build", Executable: "UnrealBuildTool", ArgumentsText: strings.Join(args, " "),
			})
		}
		items = append(items, goRunConfig{
			ID: "unreal:editor", Name: "Unreal Editor: " + unreal.Name,
			TypeID: "unreal-editor", Executable: "UnrealEditor", ArgumentsText: unreal.Path,
		})
		return items
	}
	if tree.root.HasSymfonyProject() {
		return []goRunConfig{
			{ID: "symfony:server", Name: "Symfony Server", TypeID: "symfony-server", Executable: "symfony", ArgumentsText: "server:start"},
			{ID: "php:phpunit", Name: "PHPUnit", TypeID: "phpunit", Executable: "phpunit"},
		}
	}
	if tree.isPythonProject() {
		return defaultPythonRunConfigs(tree.root.Path)
	}
	if jsItems := defaultPackageJSONRunConfigs(tree.root.Path); len(jsItems) > 0 {
		return jsItems
	}
	return nil
}

func defaultPackageJSONRunConfigs(root string) []goRunConfig {
	pkgPath := filepath.Join(root, "package.json")
	if !fileExistsAt(pkgPath) {
		return nil
	}
	scripts := workspace.ReadPackageJSONScripts(root)
	var items []goRunConfig
	preferred := []string{"dev", "start", "build", "test"}
	seen := make(map[string]bool)
	for _, name := range preferred {
		if _, ok := scripts[name]; ok {
			seen[name] = true
			items = append(items, goRunConfig{
				ID:               "npm:" + name,
				Name:             "npm " + name,
				TypeID:           "npm",
				Executable:       "npm",
				ArgumentsText:    "run " + name,
				WorkingDirectory: ".",
			})
		}
	}
	return items
}

func (w *workbench) runConfigs(tree *projectTree) projectRunConfigs {
	hasGo := projectHasGoProject(tree)
	configs, ok := w.runConfigurations.Get()[tree.root.Path]
	if ok {
		configs.Items = slices.Clone(configs.Items)
		for i := range configs.Items {
			if configs.Items[i].ID == "" {
				configs.Items[i].ID = "saved:" + strconv.Itoa(i)
				configs.Items[i].Custom = true
			}
		}
		if !hasGo {
			hadStaleGo := false
			filtered := configs.Items[:0]
			for _, item := range configs.Items {
				if isStaleDefaultGoRunConfig(item) {
					hadStaleGo = true
					continue
				}
				filtered = append(filtered, item)
			}
			configs.Items = filtered
			if hadStaleGo && len(configs.Items) == 0 {
				configs.Items = slices.Clone(w.cachedDefaultRunConfigs(tree))
			}
		}
	} else {
		configs.Items = slices.Clone(w.cachedDefaultRunConfigs(tree))
	}
	if len(configs.Items) == 0 {
		configs.Selected = -1
	} else {
		configs.Selected = min(max(configs.Selected, 0), len(configs.Items)-1)
	}
	return configs
}

func (w *workbench) cachedDefaultRunConfigs(tree *projectTree) []goRunConfig {
	rev := tree.revision.Get()
	hasGo := projectHasGoProject(tree)
	hasJava := mavenProjectPresent(tree) || gradleProjectPresent(tree)
	hasDotnet := dotnetProjectPresent(tree)
	hasSwift := swiftProjectPresent(tree)
	if hasJava && tree.javaRunTargets != nil {
		// Subscribe reactive callers to background Java target discovery updates.
		tree.javaRunTargets.Get()
	}
	if tree.defaultRunConfigsValid &&
		tree.defaultRunConfigsRevision == rev &&
		tree.defaultRunConfigsHasGo == hasGo &&
		tree.defaultRunConfigsHasJava == hasJava &&
		tree.defaultRunConfigsHasDotnet == hasDotnet &&
		tree.defaultRunConfigsHasSwift == hasSwift {
		return tree.defaultRunConfigsItems
	}
	items := w.defaultProjectRunConfigs(tree)
	tree.defaultRunConfigsValid = true
	tree.defaultRunConfigsRevision = rev
	tree.defaultRunConfigsHasGo = hasGo
	tree.defaultRunConfigsHasJava = hasJava
	tree.defaultRunConfigsHasDotnet = hasDotnet
	tree.defaultRunConfigsHasSwift = hasSwift
	tree.defaultRunConfigsItems = items
	return items
}

func (w *workbench) selectedRunConfig(tree *projectTree) goRunConfig {
	c := w.runConfigs(tree)
	if c.CurrentFile || c.Selected < 0 {
		if config, ok := w.contextRunConfig(); ok {
			return config
		}
		return goRunConfig{}
	}
	return c.Items[c.Selected]
}

func (w *workbench) selectedRunConfigRequired(tr locales.Messages) string {
	tree := w.project.Get()
	if tree == nil {
		return tr.RequiresProject()
	}
	config := w.selectedRunConfig(tree)
	if config.TypeID == "unity-editor" {
		return tr.RunConfigUnityUnavailable()
	}
	if config.TypeID == "compound" && len(config.CompoundIDs) == 0 {
		return tr.RunConfigCompoundEmpty()
	}
	if config.Name == "" {
		return tr.RequiresRunnableFile()
	}
	return ""
}

func (w *workbench) selectedRunConfigurationRunnable(tr locales.Messages) string {
	if reason := w.selectedRunConfigRequired(tr); reason != "" {
		return reason
	}
	if option, ok := runConfigTypeOption(w.selectedRunConfig(w.project.Get()).TypeID); ok && option.debugOnly {
		return tr.RunConfigDebugOnly()
	}
	return ""
}

func (w *workbench) storeRunConfigs(tree *projectTree, configs projectRunConfigs) {
	if tree != nil && tree.services != nil && !tree.services.showNewConfigs.GetUntracked() {
		prev := w.runConfigs(tree).Items
		prevIDs := make(map[string]bool, len(prev))
		for _, c := range prev {
			if cid := firstNonEmpty(c.ID, c.Name); cid != "" {
				prevIDs[cid] = true
			}
		}
		for _, c := range configs.Items {
			cid := firstNonEmpty(c.ID, c.Name)
			if cid != "" && !prevIDs[cid] {
				tree.services.hideConfig(cid)
			}
		}
	}
	w.storeSetting(w.runConfigurations.Update(func(previous map[string]projectRunConfigs) map[string]projectRunConfigs {
		next := maps.Clone(previous)
		if next == nil {
			next = make(map[string]projectRunConfigs)
		}
		next[tree.root.Path] = configs
		return next
	}))
}

func (w *workbench) recordRunConfiguration(tree *projectTree, config goRunConfig) {
	if config.ID == "" {
		return
	}
	configs := w.runConfigs(tree)
	if len(configs.Recent) > 0 && configs.Recent[0] == config.ID {
		return
	}
	recent := slices.DeleteFunc(slices.Clone(configs.Recent), func(id string) bool { return id == config.ID })
	configs.Recent = append([]string{config.ID}, recent[:min(len(recent), 4)]...)
	w.storeRunConfigs(tree, configs)
}
func (w *workbench) startGoBuild(current, rebuild bool) {
	tree := w.project.Get()
	task := workspace.GoTask{Kind: workspace.GoBuild, Directory: ".", Rebuild: rebuild}
	if current {
		if tab := w.active.Get(); tab != nil && goFile(tab.path.Get()) {
			task.Directory = filepath.Dir(tab.path.Get())
		}
	}
	w.startExecution(tree, goRunConfig{Name: filepath.Base(tree.root.Path), Task: task})
}

func (w *workbench) startCMakeExecution(build bool) {
	w.startCMakeExecutionProfile(0, build)
}

func (w *workbench) startCMakeExecutionProfile(index int, build bool) {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	settings := w.cmakeSettingsDraft(tree.root.Path)
	profiles := settings.Global
	if settings.ProjectScope && settings.ProjectOverride {
		profiles = settings.Project
	}
	if index < 0 || index >= len(profiles) {
		return
	}
	profile := cloneCMakeProfiles(profiles)[index]
	config := goRunConfig{Name: filepath.Base(tree.root.Path) + " — " + profile.Name, BuildTool: "cmake",
		BuildToolProfile: index, BuildToolBuild: build}
	w.startExecution(tree, config)
}

func (w *workbench) currentExecution() *goExecution {
	tree := w.project.Get()
	if tree == nil {
		return nil
	}
	if w.pane.Get() == servicesPaneID && tree.services != nil {
		if svcExec := tree.services.selectedRunSession(); svcExec != nil {
			return svcExec
		}
	}
	if w.pane.Get() == buildPaneID || tree.docks.visible(buildPaneID) && !tree.docks.visible(runPaneID) {
		return tree.executions.build.Get()
	}
	if which := tree.executions.run.Get(); which != nil {
		return which
	}
	if tree.services != nil {
		if svcExec := tree.services.selectedRunSession(); svcExec != nil {
			return svcExec
		}
	}
	return tree.executions.build.Get()
}

func (w *workbench) startExecution(tree *projectTree, config goRunConfig) {
	if option, ok := runConfigTypeOption(config.TypeID); ok && option.debugOnly {
		w.notifyGroup(tree, notificationRun, icons.Info, config.Name, locales.RunConfigDebugOnly(w.cx))
		return
	}
	if config.TypeID == "unity-editor" {
		w.notifyGroup(tree, notificationRun, icons.Info, config.Name, locales.For(w.cx).RunConfigUnityUnavailable())
		return
	}
	if config.TypeID == "compound" {
		w.recordRunConfiguration(tree, config)
		items := w.runConfigs(tree).Items
		for _, child := range compoundRunConfigurations(config, items) {
			w.startExecution(tree, child)
		}
		return
	}
	if tree.remote != nil {
		if config.TypeID != "" || config.BuildTool != "" {
			w.rejectUnsupportedRunTarget(tree, config)
			return
		}
		if config.Task.Kind == workspace.GoRun {
			config.Task.OutputEncoding = w.effectiveConsolePreferences(tree.root.Path).Encoding
		}
		w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			return nil, tree.remote.runGo(ctx, config.Task, emit)
		})
		return
	}
	target, remote, targetErr := w.runTargetForConfig(tree.root.Path, config)
	if targetErr != nil {
		w.notifyGroup(tree, notificationRun, icons.Warning, config.Name, targetErr.Error())
		return
	}
	if remote {
		if config.TypeID != "" || config.BuildTool != "" {
			w.rejectUnsupportedRunTarget(tree, config)
			return
		}
		w.startGoTargetExecution(tree, config, target)
		return
	}
	if config.BuildTool == "cmake" {
		profile := w.effectiveCMakeProfile(tree.root.Path, config.BuildToolProfile)
		w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			return nil, tree.root.RunCMake(ctx, profile, config.BuildToolBuild, emit)
		})
		return
	}
	if config.BuildTool == "dotnet" || config.TypeID == "dotnet-project" || config.TypeID == "dotnet-test" || config.TypeID == "dotnet-watch" || config.TypeID == "dotnet-publish" {
		w.startDotnetExecution(tree, config)
		return
	}
	if config.TypeID == "gradle" {
		settings := w.effectiveGradleExecutionSettings(tree.root.Path)
		encoding := w.effectiveConsolePreferences(tree.root.Path).Encoding
		beforeSnap := w.snapshotBeforeLaunch(tree, config)
		w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			if err := runBeforeLaunchTasks(ctx, tree.root, config, beforeSnap, emit); err != nil {
				return nil, err
			}
			exe, arguments, workDir, err := resolveGradleLaunch(config)
			if err != nil {
				return nil, err
			}
			environment, err := resolveRunConfigEnv(tree.root.Path, config)
			if err != nil {
				return nil, err
			}
			return nil, tree.root.RunGradle(ctx, settings, exe, arguments, workDir, environment, encoding, emit)
		})
		return
	}
	if w.startJavaRunConfiguration(tree, config) {
		return
	}
	if config.TypeID == "maven" || config.TypeID == "junit" || config.TypeID == "spring-boot" {
		preferences := w.effectiveMavenExecutionSettings(tree.root.Path)
		encoding := w.effectiveConsolePreferences(tree.root.Path).Encoding
		beforeSnap := w.snapshotBeforeLaunch(tree, config)
		w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			if err := runBeforeLaunchTasks(ctx, tree.root, config, beforeSnap, emit); err != nil {
				return nil, err
			}
			exe, arguments, workDir, err := resolveMavenLaunch(config)
			if err != nil {
				return nil, err
			}
			environment, err := resolveRunConfigEnv(tree.root.Path, config)
			if err != nil {
				return nil, err
			}
			return nil, tree.root.RunMaven(ctx, preferences, exe, arguments, workDir, environment, encoding, emit)
		})
		return
	}
	if config.TypeID == "shell" {
		encoding := w.effectiveConsolePreferences(tree.root.Path).Encoding
		beforeSnap := w.snapshotBeforeLaunch(tree, config)
		w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			if err := runBeforeLaunchTasks(ctx, tree.root, config, beforeSnap, emit); err != nil {
				return nil, err
			}
			exe, arguments, err := resolveShellLaunch(config)
			if err != nil {
				return nil, err
			}
			environment, err := resolveRunConfigEnv(tree.root.Path, config)
			if err != nil {
				return nil, err
			}
			dir := firstNonEmpty(strings.TrimSpace(config.WorkingDirectory), ".")
			return nil, tree.root.RunExecutableWithEncoding(ctx, exe, arguments, dir, environment, encoding, emit)
		})
		return
	}
	if isPythonRunConfig(config) || isPythonTestConfig(config) {
		w.startPythonExecution(tree, config)
		return
	}
	if isNodeRunConfig(config) {
		w.startNodeExecution(tree, config)
		return
	}
	if isJSTestConfig(config) {
		w.startJSTestExecution(tree, config)
		return
	}
	if isMultiLangRunConfig(config) {
		w.startMultiLangExecution(tree, config)
		return
	}
	if config.TypeID != "" {
		encoding := w.effectiveConsolePreferences(tree.root.Path).Encoding
		beforeSnap := w.snapshotBeforeLaunch(tree, config)
		w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
			if err := runBeforeLaunchTasks(ctx, tree.root, config, beforeSnap, emit); err != nil {
				return nil, err
			}
			arguments, err := parseRunArguments(config.ArgumentsText)
			if err != nil {
				return nil, err
			}
			environment, err := resolveRunConfigEnv(tree.root.Path, config)
			if err != nil {
				return nil, err
			}
			dir := firstNonEmpty(strings.TrimSpace(config.WorkingDirectory), ".")
			return nil, tree.root.RunExecutableWithEncoding(ctx, config.Executable, arguments, dir, environment, encoding, emit)
		})
		return
	}
	if config.Task.Kind == workspace.GoRun {
		config.Task.OutputEncoding = w.effectiveConsolePreferences(tree.root.Path).Encoding
	}
	w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
		return nil, tree.root.RunGo(ctx, config.Task, emit)
	})
}

// The worker may return a completion callback. It runs on the UI scope
// only while this execution still owns the selected Run or Build session.
func (w *workbench) startExecutionTask(tree *projectTree, config goRunConfig, run func(context.Context, func(workspace.GoEvent)) (func(), error)) {
	if config.Task.Kind == workspace.GoRun {
		preferences := w.effectiveConsolePreferences(tree.root.Path)
		config.Task.OutputEncoding = preferences.Encoding
	}
	w.launchExecution(tree, config, run, nil)
}

func (w *workbench) launchExecution(tree *projectTree, config goRunConfig, run func(context.Context, func(workspace.GoEvent)) (func(), error), reuse *goExecution) {
	if tree == nil || w.project.Get() != tree || tree.tools == nil {
		return
	}
	build := config.Task.Kind == workspace.GoBuild || config.BuildTool == "cmake" || isJavaBuildTool(config.BuildTool) || config.BuildTool == "dotnet" || config.BuildTool == "xcode" || config.BuildTool == "swift" || config.BuildTool == "cocoapods"
	if !build && !config.skipRerunConfirm && w.confirmRunRerun(tree, config, true, func() {
		w.launchExecutionNow(tree, config, run, reuse)
	}) {
		return
	}
	w.launchExecutionNow(tree, config, run, reuse)
}

func (w *workbench) launchExecutionNow(tree *projectTree, config goRunConfig,
	run func(context.Context, func(workspace.GoEvent)) (func(), error), reuse *goExecution) {
	w.recordRunConfiguration(tree, config)
	cx, tr := w.cx, locales.For(w.cx)
	executions := tree.executions
	build := config.Task.Kind == workspace.GoBuild || config.BuildTool == "cmake" || isJavaBuildTool(config.BuildTool) || config.BuildTool == "dotnet" || config.BuildTool == "xcode" || config.BuildTool == "swift" || config.BuildTool == "cocoapods"
	runPreferences := w.effectiveRunPreferences(tree.root.Path)
	managedInServices := !build && w.isManagedInServices(tree, config)
	pane := runPaneID
	if managedInServices {
		pane = servicesPaneID
	}
	processOwner := workspace.WithProcessTerminationTimeout(tree.tools,
		time.Duration(runPreferences.TerminationTimeout)*time.Millisecond)
	ctx, cancel := context.WithCancel(processOwner)
	console := newExecutionConsole(cx)
	console.applyPreferences(w.effectiveConsolePreferences(tree.root.Path))
	console.onOutput = w.pluginRunOutputTap(config)
	session := &goExecution{
		config: config, cancel: cancel, done: make(chan struct{}), managedInServices: managedInServices,
		active: core.NewSignal(cx, true), stopping: core.NewSignal(cx, false), status: core.NewSignal(cx, tr.ExecutionRunning()),
		executionConsole: console, failed: core.NewSignal(cx, false), pinned: core.NewSignal(cx, runPreferences.PinTabs),
		change: core.NewSignal(cx, uint64(0)), selectedTest: core.NewSignal(cx, ""), tests: make(map[string]*goTestResult),
	}
	session.rerun = func() { w.launchExecution(tree, config, run, session) }
	sessionID := config.ID
	if sessionID == "" {
		sessionID = config.Name
	}
	w.notifyPluginRunLifecycle(pluginapi.RunLifecycleEvent{
		Event:      "started",
		SessionID:  sessionID,
		ConfigID:   config.ID,
		ConfigName: config.Name,
		TypeID:     config.TypeID,
		BuildTool:  config.BuildTool,
	})
	if build {
		session.build = core.NewSignal[*goBuildResult](cx, nil)
		w.invokePluginBuildHooks(pluginapi.BuildHookEvent{
			Phase:       "pre_build",
			ProjectPath: tree.root.Path,
			ConfigName:  config.Name,
			BuildTool:   config.BuildTool,
			TypeID:      config.TypeID,
		})
	}
	cx.Batch(func() {
		if build {
			pane = buildPaneID
			if previous := executions.build.Get(); previous != nil {
				previous.cancel()
			}
			executions.build.Set(session)
		} else if managedInServices && tree.services != nil {
			tree.services.attachRunSession(session)
			if (!config.keepDashboardSelection || tree.services.alwaysSelectActive.GetUntracked()) && !tree.services.isConfigHidden(sessionID) {
				tree.services.selectNode(servicesRunNodeID(sessionID))
			}
		} else {
			executions.openRunTab(session, reuse)
		}
		if build {
			w.showBuildToolWindow(tree, false)
		} else if !config.HideToolWindow && (config.FocusToolWindow || runPreferences.ShowOnStart) {
			tree.docks.show(pane)
			if config.FocusToolWindow || managedInServices {
				w.focusDockContent(tree, pane)
			}
		}
	})
	if config.onLaunch != nil {
		config.onLaunch(session)
	}
	valid := func() bool {
		if tree.ctx != nil && tree.ctx.Err() != nil {
			return false
		}
		if build {
			return executions.build.Get() == session
		}
		if managedInServices && tree.services != nil {
			return tree.services.runSession(sessionID) == session
		}
		return slices.Contains(executions.tabs.Get(), session)
	}
	go func() {
		defer close(session.done)
		defer session.markFinished()
		defer cancel()
		started := time.Now()
		var compilerMu sync.Mutex
		var compilerOutput strings.Builder
		batcher := newConsoleBatcher(cx.Post, func(events []workspace.GoEvent) {
			if valid() {
				session.update(events)
				if config.TypeID == "spring-boot" && tree.services != nil {
					var chunk strings.Builder
					for _, ev := range events {
						chunk.WriteString(ev.Output)
					}
					if chunk.Len() > 0 {
						tree.services.recordSpringBootOutput(sessionID, chunk.String(), true)
					}
				}
			}
		})
		completed, err := run(ctx, func(event workspace.GoEvent) {
			if event.Action == "pid" && event.PID > 0 && !session.finished.Load() {
				session.cmdPID.Store(int64(event.PID))
			}
			if event.Output != "" && !session.finished.Load() {
				if bannerPID := workspace.ExtractSpringBootPID(event.Output); bannerPID > 0 {
					session.jvmPID.Store(int64(bannerPID))
				}
			}
			if build && (event.Stream == workspace.GoStderr || (config.BuildTool == "cmake" || isJavaBuildTool(config.BuildTool) || config.BuildTool == "dotnet") && event.Stream == workspace.GoStdout) {
				compilerMu.Lock()
				if compilerOutput.Len() < 256<<10 {
					compilerOutput.WriteString(event.Output[:min(len(event.Output), 256<<10-compilerOutput.Len())])
				}
				compilerMu.Unlock()
			}
			batcher.Add(event)
		})
		stopped := ctx.Err() != nil
		switch {
		case stopped:
			session.outcome.Store(uint32(executionOutcomeStopped))
		case err == nil:
			session.outcome.Store(uint32(executionOutcomeSucceeded))
		default:
			session.outcome.Store(uint32(executionOutcomeFailed))
		}
		var result *goBuildResult
		if build {
			result = &goBuildResult{elapsed: time.Since(started), cancelled: stopped, failed: !stopped && err != nil}
			if !stopped && err != nil {
				if config.BuildTool == "cmake" {
					result.messages = tree.root.CMakeBuildMessages(compilerOutput.String())
				} else if config.BuildTool == "xcode" {
					result.messages = tree.root.XcodeBuildMessages(compilerOutput.String())
				} else if isJavaBuildTool(config.BuildTool) {
					result.messages = tree.root.JavaBuildMessages(config.WorkingDirectory, compilerOutput.String())
				} else if config.BuildTool == "dotnet" {
					result.messages = tree.root.DotnetBuildMessages(compilerOutput.String())
				} else {
					result.messages = tree.root.GoBuildMessages(config.Task.Directory, compilerOutput.String())
				}
				hasError := slices.ContainsFunc(result.messages, func(msg workspace.GoBuildMessage) bool {
					return msg.IsError()
				})
				if !hasError {
					message := strings.TrimSpace(compilerOutput.String())
					if message == "" {
						message = err.Error()
					}
					result.messages = append(result.messages, workspace.GoBuildMessage{Text: message, Severity: "error"})
				}
			}
		}
		cx.Post(func() {
			defer batcher.Stop()
			batcher.Flush()
			if !valid() {
				return
			}
			session.active.Set(false)
			session.stopping.Set(false)
			if tree.services != nil {
				if config.TypeID == "spring-boot" {
					tree.services.syncSpringBootActive(sessionID)
				} else if managedInServices {
					tree.services.bumpRevision()
				}
			}
			if build {
				session.build.Set(result)
				if !stopped && err != nil {
					w.showBuildToolWindow(tree, true)
				}
			}
			if !stopped && completed != nil {
				completed()
			}
			if result != nil && len(result.messages) > 0 && result.messages[0].Path != "" {
				w.openSourceLocation(tree, result.messages[0].SourceLocation)
			}
			switch {
			case stopped:
				session.status.Set(tr.ExecutionStopped())
				session.finishOutput(tr.ExecutionStopped(), workspace.GoSystem)
				w.notifyPluginRunLifecycle(pluginapi.RunLifecycleEvent{
					Event: "stopped", SessionID: sessionID, ConfigID: config.ID, ConfigName: config.Name,
					TypeID: config.TypeID, BuildTool: config.BuildTool, DurationMs: time.Since(started).Milliseconds(),
				})
			case err == nil:
				session.status.Set(tr.ExecutionSucceeded())
				session.finishOutput(tr.RunProcessExited("0"), workspace.GoSystem)
				w.notifyPluginRunLifecycle(pluginapi.RunLifecycleEvent{
					Event: "succeeded", SessionID: sessionID, ConfigID: config.ID, ConfigName: config.Name,
					TypeID: config.TypeID, BuildTool: config.BuildTool, DurationMs: time.Since(started).Milliseconds(),
				})
			default:
				session.failed.Set(true)
				exitCode := 1
				if code, ok := workspace.GoTaskExit(err); ok {
					exitCode = code
					session.status.Set(tr.ExecutionExitCode(strconv.Itoa(code)))
					session.finishOutput(tr.RunProcessExited(strconv.Itoa(code)), workspace.GoSystem)
				} else {
					message := tr.ExecutionFailed(w.reason(err))
					session.status.Set(message)
					session.finishOutput(message, workspace.GoStderr)
				}
				w.notifyPluginRunLifecycle(pluginapi.RunLifecycleEvent{
					Event: "failed", SessionID: sessionID, ConfigID: config.ID, ConfigName: config.Name,
					TypeID: config.TypeID, BuildTool: config.BuildTool, ExitCode: exitCode,
					DurationMs: time.Since(started).Milliseconds(), Error: err.Error(),
				})
			}
			if build {
				w.invokePluginBuildHooks(pluginapi.BuildHookEvent{
					Phase:       "post_build",
					ProjectPath: tree.root.Path,
					ConfigName:  config.Name,
					BuildTool:   config.BuildTool,
					TypeID:      config.TypeID,
					Succeeded:   !stopped && err == nil,
				})
			}
			if shouldRefreshProjectTreeAfterExecution(build, config) {
				w.refreshProjectTreeAfterBuild(tree, config)
			}
		})
	}()
}

func shouldRefreshProjectTreeAfterExecution(build bool, config goRunConfig) bool {
	if build {
		return true
	}
	if hasBuildBeforeLaunchTask(config.BeforeLaunch) {
		return true
	}
	switch config.TypeID {
	case "application":
		if config.BuildTool == "java-single-file" || strings.HasSuffix(strings.ToLower(strings.TrimSpace(config.ArgumentsText)), ".java") {
			return false
		}
		launch, err := resolveJavaAppLaunch(config)
		return err == nil && launch.BuildBeforeRun
	case "spring-boot":
		execLower := strings.ToLower(strings.TrimSpace(config.Executable))
		isExplicitMavenGoal := execLower == "mvn" || execLower == "mvnw" || execLower == "./mvnw" || execLower == ".\\mvnw" ||
			strings.Contains(config.ArgumentsText, "spring-boot:run")
		if isExplicitMavenGoal {
			if args, err := parseRunArguments(config.ArgumentsText); err == nil {
				return mavenArgsRunBuild(args)
			}
			return true
		}
		launch, err := resolveJavaAppLaunch(config)
		return err == nil && launch.BuildBeforeRun
	case "junit":
		return config.BuildPolicy != "noBuild"
	case "maven":
		_, args, _, err := resolveMavenLaunch(config)
		if err != nil {
			return false
		}
		return mavenArgsRunBuild(args)
	case "gradle":
		_, args, _, err := resolveGradleLaunch(config)
		if err != nil {
			return false
		}
		return gradleArgsRunBuild(args)
	case "npm", "bun":
		return npmConfigRunsBuild(config)
	case "dotnet-project", "dotnet-test", "dotnet-publish":
		args, err := parseRunArguments(config.ArgumentsText)
		if err != nil {
			return false
		}
		return !hasRunFlag(args, "--no-build")
	case "cargo-run", "cargo-test":
		args, err := parseRunArguments(config.ArgumentsText)
		if err != nil {
			return false
		}
		if len(args) == 0 {
			return true
		}
		return cargoArgsRunBuild(args)
	case "zig-run", "zig-test":
		args, err := parseRunArguments(config.ArgumentsText)
		if err != nil {
			return false
		}
		if len(args) == 0 {
			return true
		}
		return zigArgsRunBuild(args)
	case "swift-run", "swift-test":
		args, err := parseRunArguments(config.ArgumentsText)
		if err != nil {
			return false
		}
		if len(args) == 0 {
			return true
		}
		return swiftArgsRunBuild(args)
	case "xcode-build":
		args, err := parseRunArguments(config.ArgumentsText)
		if err != nil {
			return false
		}
		if len(args) == 0 {
			return true
		}
		return xcodeArgsRunBuild(args)
	case "unreal-build":
		return true
	case "kotlin", "kotlin-test":
		args, err := parseRunArguments(config.ArgumentsText)
		if err != nil {
			return false
		}
		if len(args) == 0 {
			return true
		}
		return gradleArgsRunBuild(args)
	case "odin-run", "odin-test":
		args, err := parseRunArguments(config.ArgumentsText)
		if err != nil {
			return false
		}
		if len(args) == 0 {
			return true
		}
		return odinArgsRunBuild(args)
	case "shell":
		exe, args, err := resolveShellLaunch(config)
		if err != nil {
			return false
		}
		return commandRunsBuild(exe, args)
	}
	switch config.BuildTool {
	case "maven-java", "gradle-java", "java-app", "java-test":
		return config.BuildPolicy != "noBuild"
	}
	if strings.TrimSpace(config.Executable) != "" {
		if args, err := parseRunArguments(config.ArgumentsText); err == nil {
			return commandRunsBuild(config.Executable, args)
		}
	}
	return false
}

func hasBuildBeforeLaunchTask(tasks []runBeforeLaunchTask) bool {
	for _, task := range tasks {
		switch task.Kind {
		case "build", "buildModule", "maven", "gradle":
			return true
		}
	}
	return false
}

func hasRunFlag(args []string, flag string) bool {
	for _, arg := range args {
		if strings.EqualFold(arg, flag) {
			return true
		}
	}
	return false
}

func commandRunsBuild(executable string, args []string) bool {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(executable)))
	switch base {
	case "mvn", "mvnw", "mvnw.cmd", "mvn.cmd":
		return mavenArgsRunBuild(args)
	case "gradle", "gradlew", "gradlew.bat":
		return gradleArgsRunBuild(args)
	case "cargo", "cargo.exe":
		return cargoArgsRunBuild(args)
	case "zig", "zig.exe":
		return zigArgsRunBuild(args)
	case "dotnet", "dotnet.exe":
		return dotnetArgsRunBuild(args)
	case "swift", "swift.exe":
		return swiftArgsRunBuild(args)
	case "go", "go.exe":
		return goArgsRunBuild(args)
	case "npm", "npm.cmd", "pnpm", "pnpm.cmd", "yarn", "yarn.cmd", "bun", "bun.exe":
		return npmArgsRunBuild(args)
	case "xcodebuild":
		return xcodeArgsRunBuild(args)
	case "odin", "odin.exe":
		return odinArgsRunBuild(args)
	case "cmake", "cmake.exe":
		return cmakeArgsRunBuild(args)
	}
	return false
}

func mavenArgsRunBuild(args []string) bool {
	if len(args) == 0 {
		return true
	}
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		if arg == "" {
			continue
		}
		switch arg {
		case "-f", "--file", "-pl", "--projects", "-s", "--settings", "-gs", "--global-settings",
			"-t", "--toolchains", "-P", "--activate-profiles", "-T", "--threads", "-rf", "--resume-from", "-l", "--log-file":
			i++
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		return true
	}
	return false
}

func gradleArgsRunBuild(args []string) bool {
	if len(args) == 0 {
		return true
	}
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		if arg == "" {
			continue
		}
		switch arg {
		case "-p", "--project-dir", "-b", "--build-file", "-c", "--settings-file", "-g", "--gradle-user-home",
			"-I", "--init-script", "-x", "--exclude-task", "--console", "--warning-mode", "--max-workers", "--priority":
			i++
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		task := strings.ToLower(arg)
		if idx := strings.LastIndexByte(task, ':'); idx >= 0 {
			task = task[idx+1:]
		}
		switch task {
		case "tasks", "projects", "properties", "dependencies", "dependencyinsight", "help", "components", "model", "outgoingvariants":
			continue
		}
		return true
	}
	return false
}

func cargoArgsRunBuild(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		if arg == "" {
			continue
		}
		if strings.HasPrefix(arg, "+") {
			continue
		}
		switch arg {
		case "-C", "--color", "--config", "-Z":
			i++
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		switch strings.ToLower(arg) {
		case "build", "b", "check", "c", "run", "r", "test", "t", "bench", "doc",
			"clean", "install", "package", "publish", "clippy", "rustc", "rustdoc", "fix", "nextest":
			return true
		}
		return false
	}
	return false
}

func dotnetArgsRunBuild(args []string) bool {
	if hasRunFlag(args, "--no-build") {
		return false
	}
	for _, raw := range args {
		arg := strings.TrimSpace(raw)
		if arg == "" || strings.HasPrefix(arg, "-") {
			continue
		}
		switch strings.ToLower(arg) {
		case "build", "run", "test", "publish", "pack", "clean", "restore", "msbuild":
			return true
		}
		return false
	}
	return false
}

func goArgsRunBuild(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		if arg == "" || strings.HasPrefix(arg, "-") {
			continue
		}
		switch strings.ToLower(arg) {
		case "build", "install", "generate":
			return true
		case "mod":
			for j := i + 1; j < len(args); j++ {
				sub := strings.TrimSpace(args[j])
				if sub == "" || strings.HasPrefix(sub, "-") {
					continue
				}
				return strings.EqualFold(sub, "vendor") || strings.EqualFold(sub, "tidy")
			}
			return false
		}
		return false
	}
	return false
}

func zigArgsRunBuild(args []string) bool {
	for _, raw := range args {
		arg := strings.TrimSpace(raw)
		if arg == "" || strings.HasPrefix(arg, "-") {
			continue
		}
		switch strings.ToLower(arg) {
		case "build", "build-exe", "build-lib", "build-obj", "test", "run", "cc", "c++", "translate-c":
			return true
		}
		return false
	}
	return false
}

func swiftArgsRunBuild(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		if arg == "" || strings.HasPrefix(arg, "-") {
			continue
		}
		switch strings.ToLower(arg) {
		case "build", "run", "test":
			return true
		case "package":
			for j := i + 1; j < len(args); j++ {
				sub := strings.TrimSpace(args[j])
				if sub == "" || strings.HasPrefix(sub, "-") {
					continue
				}
				switch strings.ToLower(sub) {
				case "clean", "resolve", "update", "reset", "generate-xcodeproj":
					return true
				}
				return false
			}
			return false
		}
		return false
	}
	return false
}

func odinArgsRunBuild(args []string) bool {
	for _, raw := range args {
		arg := strings.TrimSpace(raw)
		if arg == "" || strings.HasPrefix(arg, "-") {
			continue
		}
		switch strings.ToLower(arg) {
		case "build", "run", "test", "check":
			return true
		}
		return false
	}
	return false
}

func xcodeArgsRunBuild(args []string) bool {
	if len(args) == 0 {
		return true
	}
	infoOnly := false
	for _, raw := range args {
		arg := strings.ToLower(strings.TrimSpace(raw))
		switch arg {
		case "-version", "-showsdks", "-list", "-help", "-h", "-usage":
			infoOnly = true
		case "build", "test", "clean", "archive", "install", "analyze", "build-for-testing":
			return true
		}
	}
	return !infoOnly
}

func cmakeArgsRunBuild(args []string) bool {
	for _, raw := range args {
		arg := strings.ToLower(strings.TrimSpace(raw))
		if arg == "--build" || arg == "--install" || arg == "-b" || strings.HasPrefix(arg, "-b") {
			return true
		}
	}
	return false
}

func isBuildScriptName(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return false
	}
	return name == "build" || strings.HasPrefix(name, "build:") || strings.HasPrefix(name, "build-") ||
		strings.HasSuffix(name, ":build") || strings.HasSuffix(name, "-build") ||
		name == "compile" || name == "bundle" || name == "dist" ||
		name == "generate" || name == "codegen" || name == "clean"
}

func npmConfigRunsBuild(config goRunConfig) bool {
	p := hydrateRunConfigParams(config)
	cmd := strings.ToLower(strings.TrimSpace(p["command"]))
	script := strings.ToLower(strings.TrimSpace(p["script"]))
	switch cmd {
	case "", "run", "run-script":
		if script != "" {
			return isBuildScriptName(script)
		}
	case "build", "install", "i", "ci", "pack", "compile":
		return true
	default:
		return false
	}
	if args, err := parseRunArguments(config.ArgumentsText); err == nil {
		return npmArgsRunBuild(args)
	}
	return false
}

func npmArgsRunBuild(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		if arg == "" || strings.HasPrefix(arg, "-") {
			continue
		}
		switch strings.ToLower(arg) {
		case "run", "run-script":
			for j := i + 1; j < len(args); j++ {
				script := strings.TrimSpace(args[j])
				if script == "" || strings.HasPrefix(script, "-") {
					continue
				}
				return isBuildScriptName(script)
			}
			return false
		case "build", "install", "i", "ci", "pack", "compile":
			return true
		default:
			return false
		}
	}
	return false
}

// refreshProjectTreeAfterBuild re-reads only the project root, the build target's
// module/working directory chain, and currently expanded directories in a single
// batched readDirsBatch pass so newly generated build output folders (e.g.
// target/, build/, out/) appear immediately without triggering a full-project
// Git/TODO/index rescan storm or per-directory revision churn.
func (w *workbench) refreshProjectTreeAfterBuild(tree *projectTree, config goRunConfig) {
	if tree == nil || w.disposed || w.cx.Disposed() || w.project.Get() != tree || w.closing.Get() {
		return
	}
	seen := make(map[string]bool)
	var dirs []string
	addDir := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		if filepath.IsAbs(raw) {
			rel, err := filepath.Rel(tree.root.Path, filepath.Clean(raw))
			if err != nil {
				return
			}
			raw = rel
		}
		clean := filepath.Clean(filepath.FromSlash(raw))
		if clean == "." {
			if !seen["."] {
				seen["."] = true
				dirs = append(dirs, ".")
			}
			return
		}
		if !filepath.IsLocal(clean) {
			return
		}
		for cur := clean; cur != "." && cur != ""; cur = filepath.Dir(cur) {
			if !seen[cur] {
				seen[cur] = true
				dirs = append(dirs, cur)
			}
		}
		if !seen["."] {
			seen["."] = true
			dirs = append(dirs, ".")
		}
	}

	addDir(".")
	addDir(config.ModuleDir)
	addDir(config.WorkingDirectory)
	addDir(config.Task.Directory)
	for _, expanded := range tree.expanded.Get() {
		if isVirtualProjectTreeID(expanded) || expanded == externalLibrariesRootID || expanded == scratchRootID || strings.HasPrefix(expanded, externalJarPrefix) || filepath.IsAbs(expanded) {
			continue
		}
		clean := filepath.Clean(expanded)
		if (clean == "." || filepath.IsLocal(clean)) && !seen[clean] {
			seen[clean] = true
			dirs = append(dirs, clean)
		}
	}
	tree.readDirsBatch(dirs)
}

var (
	testSourceLine       = regexp.MustCompile(`([[:alnum:]_.-]+\.(?:go|java)):([0-9]+):?`)
	dotnetTestSourceLine = regexp.MustCompile(`\bin\s+(.+\.(?:cs|fs|vb)):line\s+([0-9]+)\b`)
)

func (s *goExecution) update(events []workspace.GoEvent) {
	var output []runOutput
	testsChanged := false
	for _, event := range events {
		if event.Action == "pid" && event.PID > 0 {
			if !s.finished.Load() {
				s.cmdPID.Store(int64(event.PID))
			}
			continue
		}
		if event.Output != "" {
			if !s.finished.Load() {
				if bannerPID := workspace.ExtractSpringBootPID(event.Output); bannerPID > 0 {
					s.jvmPID.Store(int64(bannerPID))
				}
			}
			output = append(output, runOutput{stream: event.Stream, text: event.Output})
		}
		if event.Action == "watch-reset" {
			s.tests = make(map[string]*goTestResult)
			s.order = nil
			s.selectedTest.Set("")
			testsChanged = true
			continue
		}
		if event.Test == "" {
			continue
		}
		key := event.Package + "\x00" + event.Test
		item := s.tests[key]
		if item == nil {
			initialAction := "run"
			if event.Action == "pending" {
				initialAction = "pending"
			}
			item = &goTestResult{name: event.Test, pkg: event.Package, action: initialAction}
			s.tests[key] = item
			s.order = append(s.order, key)
			testsChanged = true
		}
		switch event.Action {
		case "pending":
			if item.action == "" {
				item.action = "pending"
				testsChanged = true
			}
		case "run":
			if item.action != "run" {
				item.action = "run"
				testsChanged = true
			}
		case "pass", "fail", "skip", "ignored", "error":
			item.action, item.elapsed = event.Action, event.Elapsed
			if event.Action == "pass" {
				item.snapshotFailed = false
			}
			testsChanged = true
		case "output":
			if event.Output != "" {
				item.output = append(item.output, runOutput{stream: event.Stream, text: event.Output})
				if isJSWatchableTestConfig(s.config) && workspace.IsJSSnapshotFailure(event.Output) {
					item.snapshotFailed = true
				}
				testsChanged = true
			}
			if match := testSourceLine.FindStringSubmatch(event.Output); match != nil {
				item.path = match[1]
				item.line, _ = strconv.Atoi(match[2])
				testsChanged = true
			} else if match := dotnetTestSourceLine.FindStringSubmatch(event.Output); match != nil {
				item.path = strings.TrimSpace(match[1])
				item.line, _ = strconv.Atoi(match[2])
				testsChanged = true
			} else if link, ok := workspace.ParsePythonSourceLink(event.Output); ok {
				item.path = link.Path
				item.line = link.Line
				testsChanged = true
			} else if loc, ok := workspace.ExtractJSSourceLocation(event.Output); ok {
				item.path = loc.Path
				item.line = loc.Line
				testsChanged = true
			}
		}
	}
	if testsChanged {
		s.change.Update(func(n uint64) uint64 { return n + 1 })
	}
	if len(output) != 0 {
		s.appendOutput(output)
	}
}

func (s *goExecution) finishOutput(message string, stream workspace.GoOutputStream) {
	s.appendOutput([]runOutput{{stream: stream, text: "\n" + message + "\n"}})
}

func (s *executionConsole) appendOutput(chunks []runOutput) {
	if len(chunks) == 0 {
		return
	}
	if s.onOutput != nil {
		s.onOutput(chunks)
	}
	output := slices.Clone(s.output.Get())
	tail := strings.Builder{}
	for _, chunk := range chunks {
		chunk.text = strings.ReplaceAll(chunk.text, "\r\n", "\n")
		if len(output) == 0 || output[len(output)-1].stream != chunk.stream {
			if len(output) != 0 {
				output[len(output)-1].text += tail.String()
				if !strings.HasSuffix(output[len(output)-1].text, "\n") {
					output[len(output)-1].text += "\n"
				}
				tail.Reset()
			}
			output = append(output, runOutput{stream: chunk.stream})
		}
		tail.WriteString(chunk.text)
	}
	output[len(output)-1].text += tail.String()
	s.output.Set(trimRunOutput(output, s.outputLimit()))
}

func (e *projectExecutions) openRunTab(session, reuse *goExecution) {
	tabs := slices.Clone(e.tabs.Get())
	idx := slices.Index(tabs, reuse)
	if idx < 0 {
		idx = slices.IndexFunc(tabs, func(s *goExecution) bool {
			return !s.active.Get() && !s.pinned.Get() && sameRunConfig(s.config, session.config)
		})
	}
	if idx < 0 {
		active := e.run.Get()
		if active != nil && !active.active.Get() && !active.pinned.Get() {
			idx = slices.Index(tabs, active)
		}
	}
	if idx < 0 {
		idx = slices.IndexFunc(tabs, func(s *goExecution) bool { return !s.active.Get() && !s.pinned.Get() })
	}
	if idx < 0 {
		tabs = append(tabs, session)
	} else {
		previous := tabs[idx]
		previous.cancel()
		if previous == reuse {
			session.pinned.Set(previous.pinned.Get())
			if previous.softWrapOverride.Get() {
				session.softWrapOverride.Set(true)
				session.softWrap.Set(previous.softWrap.Get())
			}
			session.follow.Set(previous.follow.Get())
		}
		tabs[idx] = session
	}
	e.tabs.Set(tabs)
	e.run.Set(session)
}

func sameRunConfig(a, b goRunConfig) bool {
	if a.ID != "" && b.ID != "" {
		return a.ID == b.ID
	}
	if a.TypeID != "" || b.TypeID != "" {
		return a.TypeID == b.TypeID && a.Executable == b.Executable && a.ArgumentsText == b.ArgumentsText &&
			a.ModuleDir == b.ModuleDir &&
			a.WorkingDirectory == b.WorkingDirectory && a.GenericEnvironment == b.GenericEnvironment &&
			a.PythonTargetMode == b.PythonTargetMode && a.PythonTarget == b.PythonTarget &&
			a.PythonTestRunner == b.PythonTestRunner && a.PythonTestPattern == b.PythonTestPattern &&
			a.PythonInterpreter == b.PythonInterpreter &&
			a.RemoteHost == b.RemoteHost && a.RemotePort == b.RemotePort && a.LocalRoot == b.LocalRoot && a.RemoteRoot == b.RemoteRoot
	}
	return a.Name == b.Name && a.Task.Kind == b.Task.Kind && a.Task.Directory == b.Task.Directory &&
		a.Task.Package == b.Task.Package && a.Task.Test == b.Task.Test && a.Task.Rebuild == b.Task.Rebuild &&
		a.Target == b.Target && a.LocalTarget == b.LocalTarget && slices.Equal(a.Task.Arguments, b.Task.Arguments)
}

func (w *workbench) executionButton(cx *core.Scope, tree *projectTree) core.Node {
	return core.Show{
		When: func() bool { return w.mainToolbarItems.Get().Run },
		Then: func(cx *core.Scope) core.Node { return w.executionButtonContent(cx, tree) },
	}
}

func (w *workbench) executionButtonContent(cx *core.Scope, tree *projectTree) core.Node {
	selected := func() goRunConfig { return w.selectedRunConfig(tree) }
	running := func() *goExecution {
		sel := selected()
		tabs := tree.executions.tabs.Get()
		for _, session := range slices.Backward(tabs) {
			if session.active.Get() && sameRunConfig(session.config, sel) {
				return session
			}
		}
		if tree.services != nil {
			tree.services.sessionBindRevision.Get()
			for _, session := range tree.services.allRunSessions() {
				if session.active.Get() && sameRunConfig(session.config, sel) {
					return session
				}
			}
		}
		return nil
	}
	debugging := func() *goDebugSession {
		tabs := tree.debug.tabs.Get()
		for _, session := range slices.Backward(tabs) {
			if session.active.Get() && sameRunConfig(session.config, selected()) {
				return session
			}
		}
		return nil
	}
	chooseOpen := func() bool { return w.runChooser.Get() != runChooserClosed }
	selectConfig := base.Button{TestID: "run.configurations", LabelFunc: func() string { return locales.For(cx).RunDebugConfigurations() }, Ref: tree.ensureRunChooserAnchor(),
		Expanded: chooseOpen, OnPress: func(core.PressEvent) { w.toggleRunChooser(runChooserSelect) },
		Style: row.Merge(core.Style{
			Padding:      core.Edges{Left: 8, Right: 6},
			Gap:          5,
			Height:       core.Pt(toolbarButtonSize),
			MinWidth:     core.Pt(48),
			MaxWidth:     core.Pt(196),
			CornerRadius: 6,
			FlexShrink:   core.Shrink(1),
		}),
		StyleFunc: func() core.Style {
			style := hoverStyle(cx)
			style.Color = role(cx, "strong")()
			if w.compact.Get() {
				style.Height, style.CornerRadius = core.Pt(toolbarButtonCompactSize), 4
			}
			if chooseOpen() {
				style.Background = cx.Palette().SurfaceHover
			}
			if cx.Env().Window().Width <= 480 {
				style.Padding, style.Gap = core.Symmetric(0, 4), 2
			}
			return style
		}, Children: []core.Node{
			core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{
				icons.ViewOf(func() glyph {
					c := w.runConfigs(tree)
					if c.CurrentFile || c.Selected < 0 {
						return icons.File("")
					}
					return runConfigGlyph(c.Items[c.Selected])
				}, toolbarIconCompactSize, nil),
				core.Show{When: func() bool { return running() != nil || debugging() != nil }, Then: func(cx *core.Scope) core.Node {
					return core.View{Style: core.Style{Position: core.Absolute, Right: core.Pt(-2), Top: core.Pt(-2),
						Height: core.Pt(7), Width: core.Pt(7), CornerRadius: 4, PointerEvents: core.PointerEventsNone},
						StyleFunc: func() core.Style { return core.Style{Background: role(cx, "success")()} }}
				}},
			}},
			core.Text{ContentFunc: func() string {
				configs := w.runConfigs(tree)
				if configs.CurrentFile || configs.Selected < 0 {
					return locales.For(cx).RunCurrentFile()
				}
				return selected().Name
			}, MaxLines: 1, Style: core.Style{MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)}, StyleFunc: func() core.Style { return w.textStyle(bodySize) }},
			core.Show{When: func() bool { return cx.Env().Window().Width > 480 }, Then: func(cx *core.Scope) core.Node {
				return core.View{TestID: "run.configurations.chevron", Style: center.Merge(core.Style{FlexShrink: core.NoShrink}), Children: []core.Node{
					icons.View(icons.ChevronDown, 12, role(cx, "textMuted")),
				}}
			}},
		}}
	toolbarGap := func() core.Style { return w.toolbarItemGapStyle(cx) }
	actions := core.Dynamic(func(cx *core.Scope) core.Node {
		run, debug := running(), debugging()
		style := row.Merge(core.Style{Gap: toolbarItemGap, FlexShrink: core.NoShrink})
		if run == nil && debug == nil {
			runButton := iconButton(cx, "run.start", func() string { return locales.For(cx).Run() }, icons.Run, toolbarButtonSize, func() { w.runAction(goRunID) })
			debugButton := iconButton(cx, "debug.start", func() string { return locales.For(cx).Debug() }, icons.Debug, toolbarButtonSize, func() { w.runAction(debugGoID) })
			runButton.Children = []core.Node{w.toolbarIcon(icons.Run)}
			debugButton.Children = []core.Node{w.toolbarIcon(icons.Debug)}
			runButton.StyleFunc = func() core.Style { return w.toolbarIconStyle(cx) }
			debugButton.StyleFunc = func() core.Style { return w.toolbarIconStyle(cx) }
			runButton.Disabled = func() bool { return w.actions.byID(goRunID).unavailable(locales.For(cx), w.pane.Get()) != "" }
			debugButton.Disabled = func() bool { return w.actions.byID(debugGoID).unavailable(locales.For(cx), w.pane.Get()) != "" }
			return core.View{Style: style, StyleFunc: toolbarGap, Children: []core.Node{
				runButton, debugButton,
			}}
		}
		restartIcon, restart := icons.RerunFilled, func() {
			run.rerun()
		}
		var resume core.Node
		stop := func() {}
		if run != nil {
			stop = run.cancel
		}
		if debug != nil {
			restartIcon = icons.RestartDebugFilled
			stop = debug.cancel
			restart = func() { w.launchGoDebug(tree, debug.config, debug) }
			if debug.stopped.Get() != nil {
				resume = iconButton(cx, "debug.widget.resume", func() string { return locales.For(cx).Resume() }, icons.Resume, toolbarButtonSize, func() {
					tree.debug.session.Set(debug)
					w.runAction(debugContinueID)
				})
				resumeBtn := resume.(base.Button)
				resumeBtn.Children = []core.Node{w.toolbarIcon(icons.Resume)}
				resumeBtn.StyleFunc = func() core.Style { return w.toolbarIconStyle(cx) }
				resume = resumeBtn
			}
		}
		filled := func(id string, label func() string, icon glyph, tone string, action func()) core.Node {
			b := iconButton(cx, id, label, icon, toolbarButtonSize, action)
			b.Children = []core.Node{icons.View(icon, toolbarIconCompactSize, nil)}
			b.StyleFunc = func() core.Style {
				style := w.toolbarIconStyle(cx)
				style.Background, style.Color = role(cx, tone)(), role(cx, "accentText")()
				style.Hover = &core.Style{Background: style.Background, Color: style.Color}
				return style
			}
			return b
		}
		return core.View{Style: style, StyleFunc: toolbarGap, Children: []core.Node{resume,
			filled("run.widget.rerun", func() string { return locales.For(cx).Rerun() }, restartIcon, "success", restart),
			filled("run.widget.stop", func() string { return locales.For(cx).StopExecution() }, icons.StopFilled, "danger", stop),
		}}
	})
	moreMenu := toolbarMenu(cx, "run.more", func() string { return locales.For(cx).WelcomeMoreActions() }, w.toolbarIcon(icons.MoreVertical), toolbarButtonSize, 280,
		core.Show{When: func() bool { return w.selectedRunConfig(tree).Task.Kind == workspace.GoTest }, Then: func(cx *core.Scope) core.Node {
			label := func() string { return locales.For(cx).RunConfigurationWithCoverage(w.selectedRunConfig(tree).Name) }
			return core.Group{w.toolbarMenuAction(cx, goCoverageID, label, icons.RunCoverage), welcomeMenuSeparator(cx)}
		}},
		core.Show{When: func() bool { return isProfilableRunConfig(w.selectedRunConfig(tree)) }, Then: func(cx *core.Scope) core.Node {
			return w.toolbarMenuAction(cx, profilerRunID, nil, icons.Sliders)
		}},
		w.toolbarMenuAction(cx, goRunContextID, nil, icons.Run),
		w.toolbarMenuAction(cx, goDebugContextID, nil, icons.Debug),
		welcomeMenuSeparator(cx),
		w.toolbarMenuAction(cx, goConfigureID, nil, icons.Settings),
		toolbarMenuItem(cx, "toolbar.run.reload", func() string { return locales.For(cx).ReloadRunConfigurations() }, icons.Refresh, "", func() { w.loadSharedRunConfigs(w.cx, tree) }, nil, nil),
	)
	moreMenu.StyleFunc = func() core.Style { return w.toolbarIconStyle(cx) }
	actionsAndMore := core.View{
		Style:     row.Merge(core.Style{Gap: toolbarItemGap, FlexShrink: core.NoShrink}),
		StyleFunc: toolbarGap,
		Children:  []core.Node{actions, moreMenu},
	}
	return core.View{
		Desktop:   core.DesktopViewProps{WindowDrag: core.WindowDragOff},
		Style:     row.Merge(core.Style{Gap: toolbarConfigGap, MinWidth: core.Pt(0), FlexShrink: core.Shrink(1)}),
		StyleFunc: func() core.Style { return w.toolbarConfigGapStyle(cx) },
		Children:  []core.Node{selectConfig, actionsAndMore},
	}
}

func (w *workbench) goTestTree(cx *core.Scope, tree *projectTree, s *goExecution) core.Node {
	tr := locales.For(cx)
	type results struct {
		items       []base.TreeItem
		folders     []string
		groupStatus map[string]string
	}
	model := core.NewMemo(cx, func() *results {
		s.change.Get()
		out := &results{groupStatus: make(map[string]string)}
		paths := make(map[string][]string)
		var order []string
		for _, key := range s.order {
			test := s.tests[key]
			if _, seen := paths[test.pkg]; !seen {
				order = append(order, test.pkg)
			}
			paths[test.pkg] = append(paths[test.pkg], key)
		}
		mergeStatus := func(cur, next string) string {
			rank := func(a string) int {
				switch a {
				case "error":
					return 6
				case "fail":
					return 5
				case "run":
					return 4
				case "pass":
					return 3
				case "skip", "ignored":
					return 2
				case "pending":
					return 1
				default:
					return 0
				}
			}
			if rank(next) > rank(cur) {
				return next
			}
			return cur
		}
		for _, pkg := range order {
			id := "pkg:" + pkg
			out.folders = append(out.folders, id)
			explicit := make(map[string]string)
			for _, key := range paths[pkg] {
				explicit[s.tests[key].name] = key
			}
			var children func(string) ([]base.TreeItem, string)
			children = func(parent string) ([]base.TreeItem, string) {
				var rows []base.TreeItem
				seenGroups := make(map[string]bool)
				aggStatus := ""
				for _, key := range paths[pkg] {
					test := s.tests[key]
					var rel string
					if parent != "" {
						var ok bool
						rel, ok = strings.CutPrefix(test.name, parent+"/")
						if !ok {
							continue
						}
					} else {
						rel = test.name
					}
					part, _, hasChild := strings.Cut(rel, "/")
					fullName := part
					if parent != "" {
						fullName = parent + "/" + part
					}
					if hasChild {
						// Only synthesize a group if no explicit test node exists for fullName.
						if _, hasExplicit := explicit[fullName]; hasExplicit {
							continue
						}
						if seenGroups[fullName] {
							continue
						}
						seenGroups[fullName] = true
						groupID := "grp:" + pkg + "\x00" + fullName
						nested, subStatus := children(fullName)
						out.folders = append(out.folders, groupID)
						out.groupStatus[groupID] = subStatus
						aggStatus = mergeStatus(aggStatus, subStatus)
						rows = append(rows, base.TreeItem{ID: groupID, Label: part, Children: nested})
						continue
					}
					nested, subStatus := children(test.name)
					if len(nested) > 0 {
						out.folders = append(out.folders, key)
					}
					aggStatus = mergeStatus(aggStatus, mergeStatus(test.action, subStatus))
					rows = append(rows, base.TreeItem{ID: key, Label: part, Children: nested})
				}
				return rows, aggStatus
			}
			pkgChildren, pkgStatus := children("")
			out.groupStatus[id] = pkgStatus
			out.items = append(out.items, base.TreeItem{ID: id, Label: pkg, Children: pkgChildren})
		}
		return out
	})
	expanded := core.NewSignalFunc(cx, []string(nil), slices.Equal[[]string])
	cx.Effect(func() { expanded.Set(model.Get().folders) })
	return base.Tree{TestID: "go-test-tree", Label: tr.TestResults(), Style: fill, EstimatedSize: w.metrics().row,
		Items: func() []base.TreeItem { return model.Get().items }, Expanded: expanded.Get, OnExpandedChange: expanded.Set,
		Selected: func() *string {
			sel := s.selectedTest.Get()
			if sel == "" {
				return nil
			}
			return &sel
		},
		OnSelectedChange: func(id string) {
			if s.tests[id] != nil {
				s.selectedTest.Set(id)
			} else {
				s.selectedTest.Set("")
			}
		},
		OnAction: func(id string) {
			item := s.tests[id]
			if item == nil {
				return
			}
			if item.path != "" {
				if isPythonTestConfig(s.config) {
					w.openPythonSourceLink(tree, s.config.WorkingDirectory, workspace.PythonSourceLink{Path: item.path, Line: item.line})
					return
				}
				if isJSTestConfig(s.config) {
					w.openJSSourceLocation(tree, s.config.WorkingDirectory, item.path, item.line)
					return
				}
				dir := s.config.Task.Directory
				path, line := item.path, item.line
				go func() {
					file := filepath.Join(dir, path)
					if _, err := tree.root.OpenDocument(file); err != nil {
						return
					}
					cx.Post(func() {
						if w.project.Get() == tree {
							at := editor.Position{Line: max(0, line-1)}
							w.openEditor(tree.root, file, editorOpening{position: &at})
						}
					})
				}()
				return
			}
			if isPythonTestConfig(s.config) {
				w.openPythonTestDefinition(tree, s.config.WorkingDirectory, item)
			}
		},
		ItemStyleFunc: func() core.Style {
			return core.Style{Height: core.Pt(w.metrics().row), CornerRadius: 4, AriaSelected: &core.Style{Background: cx.Palette().Selection}}
		},
		Row: func(cx *core.Scope, info base.TreeRow) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				s.change.Get()
				entry := info.Entry()
				if entry.ID == "" {
					return nil
				}
				p := cx.Palette()
				icon, color, state := icons.Package, p.TextMuted, tr.TestResults()
				elapsed := ""
				var updateSnapshotBtn core.Node
				if test := s.tests[entry.ID]; test != nil {
					icon, color, state = goTestStatusPresentation(test.action, tr, p)
					if test.action != "run" && test.action != "pending" && test.action != "" {
						elapsed = fmt.Sprintf("%.2fs", test.elapsed)
					}
					if test.snapshotFailed && isJSWatchableTestConfig(s.config) {
						targetTest := test
						updateSnapshotBtn = ui.Button{
							TestID:   "run.test.update-snapshot",
							TextFunc: tr.RunUpdateSnapshot,
							Variant:  ui.ButtonGhost,
							Size:     ui.SizeSmall,
							Disabled: s.active.Get,
							OnPress:  func() { w.updateJSSnapshotForTest(tree, s, targetTest) },
						}
					}
				} else if grpAction := model.Get().groupStatus[entry.ID]; grpAction != "" {
					icon, color, state = goTestStatusPresentation(grpAction, tr, p)
				}
				var arrow core.Node = core.View{Style: core.Style{Width: core.Pt(16)}}
				if entry.Folder {
					arrow = iconButton(cx, "", tr.ToggleFolder, icons.ChevronDown, 16, info.Toggle)
				}
				rowChildren := []core.Node{
					arrow, core.View{TestID: "go-test-status", Role: core.RoleImage, Label: state, Children: []core.Node{icons.View(icon, 14, func() core.Color { return color })}},
					core.Text{Content: entry.Label, MaxLines: 1, Style: fill, StyleFunc: func() core.Style { return w.textStyle(bodySize) }},
				}
				if updateSnapshotBtn != nil {
					rowChildren = append(rowChildren, updateSnapshotBtn)
				}
				rowChildren = append(rowChildren, core.Text{Content: elapsed, Style: core.Style{MinWidth: core.Pt(46), TextAlign: core.TextAlignEnd}, StyleFunc: func() core.Style { return w.textStyle(labelSize) }})
				return core.View{Style: row.Merge(core.Style{Gap: 5, Padding: core.Edges{Left: core.Points(entry.Depth) * 12, Right: 6}}), Children: rowChildren}
			})
		},
	}
}

func goTestStatusPresentation(action string, tr locales.Messages, p core.Palette) (icons.Name, core.Color, string) {
	switch action {
	case "pass":
		return icons.TestPassed, p.Success, tr.TestPassed()
	case "fail":
		return icons.TestFailed, p.Danger, tr.TestFailed()
	case "error":
		return icons.Error, p.Danger, tr.TestError()
	case "skip", "ignored":
		return icons.TestIgnored, p.TextMuted, tr.TestSkipped()
	case "run":
		return icons.Run, p.Accent, tr.ExecutionRunning()
	case "pending", "":
		return icons.TestPending, p.TextMuted, tr.TestPending()
	default:
		return icons.TestPending, p.TextMuted, tr.TestPending()
	}
}
