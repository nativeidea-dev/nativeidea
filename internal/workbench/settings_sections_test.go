package workbench

import (
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/base"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestSettingsEditorNavigationOrderAndPostfixNesting(t *testing.T) {
	sections := settingsSections(locales.In("en"), "", true, fileIconThemeSettings{}, actionCatalog{})
	var find func([]base.TreeItem, string) *base.TreeItem
	find = func(items []base.TreeItem, id string) *base.TreeItem {
		for i := range items {
			if items[i].ID == id {
				return &items[i]
			}
			if item := find(items[i].Children, id); item != nil {
				return item
			}
		}
		return nil
	}
	editor := find(sections, "editor")
	if editor == nil {
		t.Fatal("Editor settings section is missing")
	}
	got := make([]string, len(editor.Children))
	for i, item := range editor.Children {
		got[i] = item.ID
	}
	want := []string{
		editorGeneralSettingsPage,
		codeEditingSettingsPage,
		editorFontPage,
		editorColorSchemeSettingsPage,
		codeStyleSettingsPage,
		inspectionsSettingsPage,
		fileAndCodeTemplatesSettingsPage,
		naturalLanguagesSettingsPage,
		fileEncodingsSettingsPage,
		liveTemplatesSettingsPage,
		fileTypesSettingsPage,
		inlayHintsSettingsPage,
		todoSettingsID,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Editor settings pages = %v, want %v", got, want)
	}
	if find(editor.Children, "editor.vim") != nil {
		t.Fatal("Static built-in Vim page appeared in Settings > Editor navigation")
	}
	if find(editor.Children, macrosSettingsPage) != nil {
		t.Fatal("Macros appeared in the Settings > Editor navigation")
	}
	for _, child := range editor.Children {
		if child.ID == postfixCompletionSettingsPage {
			t.Fatal("Postfix Completion appeared as a direct Editor child")
		}
	}
	general := find(editor.Children, editorGeneralSettingsPage)
	if general == nil || find(general.Children, postfixCompletionSettingsPage) == nil {
		t.Fatal("Postfix Completion is missing from Editor > General")
	}
}

func TestSettingsExpandedAncestorsFollowSelectedPage(t *testing.T) {
	sections := settingsSections(locales.In("en"), "", true, fileIconThemeSettings{}, actionCatalog{})
	ancestors, found := settingsExpandedAncestors(sections, debuggerDataViewsSettingsPage)
	if !found {
		t.Fatal("Data Views is missing from the Settings navigation")
	}
	want := []string{buildExecutionDeploymentSettingsPage, debuggerSettingsPage}
	if !slices.Equal(ancestors, want) {
		t.Fatalf("Data Views ancestors = %v, want %v", ancestors, want)
	}
	if ancestors, found := settingsExpandedAncestors(sections, "missing-page"); found || len(ancestors) != 0 {
		t.Fatalf("missing page ancestors = %v, found %t", ancestors, found)
	}
}

func TestSettingsReferenceOrderAndNestedPages(t *testing.T) {
	sections := settingsSections(locales.In("en"), "", true, fileIconThemeSettings{}, actionCatalog{})
	position := func(id string) int {
		return slices.IndexFunc(sections, func(item base.TreeItem) bool { return item.ID == id })
	}
	ordered := []string{"version-control", buildExecutionDeploymentSettingsPage, "languages", "tools"}
	for index := 1; index < len(ordered); index++ {
		if position(ordered[index-1]) < 0 || position(ordered[index]) <= position(ordered[index-1]) {
			t.Fatalf("Settings sections are not in reference order: %v", ordered)
		}
	}

	build := findSettingsTreeItem(sections, buildExecutionDeploymentSettingsPage)
	if build == nil {
		t.Fatal("Build, Execution, Deployment section is missing")
	}
	buildIDs := make([]string, len(build.Children))
	for index, item := range build.Children {
		buildIDs[index] = item.ID
	}
	wantBuild := []string{
		compilerSettingsPage, toolchainsSettingsPage, cmakeSettingsPage, gradleSettingsPage, mavenSettingsPage, consoleSettingsPage,
		debuggerSettingsPage, pythonDebuggerSettingsPage, runSettingsPage, runTargetsSettingsPage, deploymentSettingsPage,
	}
	if !slices.Equal(buildIDs, wantBuild) {
		t.Fatalf("Build, Execution, Deployment pages = %v, want %v", buildIDs, wantBuild)
	}
	deployment := findSettingsTreeItem(build.Children, deploymentSettingsPage)
	if deployment == nil || len(deployment.Children) != 1 || deployment.Children[0].ID != deploymentOptionsSettingsPage {
		t.Fatalf("Deployment options are not nested under Deployment: %#v", deployment)
	}

	tools := findSettingsTreeItem(sections, "tools")
	if tools == nil {
		t.Fatal("Tools section is missing")
	}
	toolIDs := make([]string, len(tools.Children))
	for index, item := range tools.Children {
		toolIDs[index] = item.ID
	}
	wantTools := []string{downloadMirrorsSettingsPage, terminalSettingsPage, saveActionsSettingsPage, externalToolsSettingsPage,
		sshSettingsPage, remoteDevelopmentSettingsPage, externalDiffSettingsPage}
	if !slices.Equal(toolIDs, wantTools) {
		t.Fatalf("implemented Tools pages = %v, want %v", toolIDs, wantTools)
	}
	if agents := findSettingsTreeItem(sections, "agents"); agents != nil {
		t.Fatalf("Agents section should be removed from Settings navigation, got %#v", agents)
	}
	if mcp := findSettingsTreeItem(sections, mcpServerSettingsPage); mcp != nil {
		t.Fatalf("IDE MCP Server page should be removed from Settings navigation, got %#v", mcp)
	}
	stepping := findSettingsTreeItem(settingsSections(locales.In("zh-Hans"), "", true, fileIconThemeSettings{}, actionCatalog{}), debuggerSteppingSettingsPage)
	if stepping == nil || stepping.Label != "单步执行" {
		t.Fatalf("Chinese Stepping label = %#v, want 单步执行", stepping)
	}
}

func TestSettingsTreeNavigationParity(t *testing.T) {
	enSections := settingsSections(locales.In("en"), "", true, fileIconThemeSettings{}, actionCatalog{})
	zhSections := settingsSections(locales.In("zh-Hans"), "", true, fileIconThemeSettings{}, actionCatalog{})

	// Exact top-level order (no invented Security, no leaked top-level Settings Sync)
	gotTop := make([]string, len(enSections))
	for i, s := range enSections {
		gotTop[i] = s.ID
	}
	wantTop := []string{
		"appearance-and-behavior",
		keymapSettingsPage,
		"editor",
		fileIconThemesPage,
		"version-control",
		buildExecutionDeploymentSettingsPage,
		"languages",
		"tools",
	}
	if !slices.Equal(gotTop, wantTop) {
		t.Fatalf("top-level settings = %v, want %v", gotTop, wantTop)
	}
	if sec := findSettingsTreeItem(enSections, "security"); sec != nil {
		t.Fatalf("invented top-level Security node still exists: %#v", sec)
	}

	// Appearance & Behavior children
	behavior := findSettingsTreeItem(enSections, "appearance-and-behavior")
	if behavior == nil {
		t.Fatal("Appearance & Behavior missing")
	}
	gotBehavior := make([]string, len(behavior.Children))
	for i, c := range behavior.Children {
		gotBehavior[i] = c.ID
	}
	wantBehavior := []string{
		appearanceSettingsPage,
		systemSettingsPage,
		fileColorsSettingsPage,
		scopesSettingsPage,
		projectTrustPage,
		notificationSettingsPage,
	}
	if !slices.Equal(gotBehavior, wantBehavior) {
		t.Fatalf("Appearance & Behavior children = %v, want %v", gotBehavior, wantBehavior)
	}

	// System Settings children (exact order: Language and Region, Date Formats, HTTP Proxy, Updates, Settings Sync)
	system := findSettingsTreeItem(behavior.Children, systemSettingsPage)
	if system == nil {
		t.Fatal("System Settings missing")
	}
	gotSystem := make([]string, len(system.Children))
	for i, c := range system.Children {
		gotSystem[i] = c.ID
	}
	wantSystem := []string{
		languageSettingsPage,
		dateFormatsPage,
		proxySettingsPage,
		updatesSettingsPage,
		settingsSyncPage,
	}
	if !slices.Equal(gotSystem, wantSystem) {
		t.Fatalf("System Settings children = %v, want %v", gotSystem, wantSystem)
	}

	// Ancestor chains for moved pages
	if anc, ok := settingsExpandedAncestors(enSections, settingsSyncPage); !ok || !slices.Equal(anc, []string{"appearance-and-behavior", systemSettingsPage}) {
		t.Fatalf("Settings Sync ancestors = %v (ok=%t), want [appearance-and-behavior system-settings]", anc, ok)
	}
	if anc, ok := settingsExpandedAncestors(enSections, projectTrustPage); !ok || !slices.Equal(anc, []string{"appearance-and-behavior"}) {
		t.Fatalf("Project Trust ancestors = %v (ok=%t), want [appearance-and-behavior]", anc, ok)
	}

	// Language Servers stays first under Languages & Frameworks
	langs := findSettingsTreeItem(enSections, "languages")
	if langs == nil || len(langs.Children) == 0 || langs.Children[0].ID != languageServersSettingsPage {
		t.Fatalf("Language Servers must be first under Languages & Frameworks, got %#v", langs)
	}

	// Verify key zh-Hans labels
	wantZh := map[string]string{
		"appearance-and-behavior":   "外观与行为",
		systemSettingsPage:          "系统设置",
		proxySettingsPage:           "HTTP 代理",
		settingsSyncPage:            "设置同步",
		projectTrustPage:            "项目信任",
		languageServersSettingsPage: "语言服务器",
		saveActionsSettingsPage:     "保存时操作",
	}
	for id, wantLabel := range wantZh {
		item := findSettingsTreeItem(zhSections, id)
		if item == nil || item.Label != wantLabel {
			t.Fatalf("zh-Hans label for %s = %#v, want %q", id, item, wantLabel)
		}
	}

	// Verify search still routes cleanly to Settings Sync, HTTP Proxy, and Project Trust
	for _, tc := range []struct {
		query  string
		wantID string
	}{
		{"Settings Sync", settingsSyncPage},
		{"设置同步", settingsSyncPage},
		{"HTTP Proxy", proxySettingsPage},
		{"代理", proxySettingsPage},
		{"Project Trust", projectTrustPage},
		{"Security", projectTrustPage},
	} {
		filtered := settingsSections(locales.In("zh-Hans"), tc.query, true, fileIconThemeSettings{}, actionCatalog{})
		if findSettingsTreeItem(filtered, tc.wantID) == nil {
			t.Errorf("settings search %q did not match %q", tc.query, tc.wantID)
		}
	}
}

func findSettingsTreeItem(items []base.TreeItem, id string) *base.TreeItem {
	for index := range items {
		if items[index].ID == id {
			return &items[index]
		}
		if found := findSettingsTreeItem(items[index].Children, id); found != nil {
			return found
		}
	}
	return nil
}
