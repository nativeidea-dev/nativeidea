package workbench

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestExternalToolCommandMacrosAndWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	context := externalToolMacroContext{
		ProjectRoot: root, ProjectName: "example", FilePath: filepath.Join(root, "src", "note file.go"),
		FileDir: filepath.Join(root, "src"), FileName: "note file.go", FileNameWithoutExtension: "note file",
		FileExt: "go", FileRelativePath: "src/note file.go", FileDirRelativeToProjectRoot: "src",
		LineNumber: "3", ColumnNumber: "8", SelectedText: "two words",
	}
	tool := externalTool{Name: "Echo", Program: "/usr/bin/env", Arguments: `"$FilePath$" "$FileDir$" "$FileName$" "$FileNameWithoutExtension$" "$FileExt$" "$FileRelativePath$" "$FileDirRelativeToProjectRoot$" "$ProjectName$" $LineNumber$:$ColumnNumber$ "$SelectedText$" $Unknown$`,
		WorkingDirectory: "$ProjectFileDir$/src"}
	command, err := prepareExternalToolCommand(tool, context, "")
	if err != nil {
		t.Fatal(err)
	}
	wantArgs := []string{context.FilePath, context.FileDir, "note file.go", "note file", "go", "src/note file.go", "src", "example", "3:8", "two words", "$Unknown$"}
	if !slices.Equal(command.Arguments, wantArgs) {
		t.Fatalf("expanded arguments = %#v, want %#v", command.Arguments, wantArgs)
	}
	if command.WorkingDirectory != "src" {
		t.Fatalf("working directory = %q, want src", command.WorkingDirectory)
	}

	tool.WorkingDirectory = filepath.Dir(root)
	if _, err := prepareExternalToolCommand(tool, context, ""); err == nil {
		t.Fatal("accepted a working directory outside the project")
	}
	tool.WorkingDirectory = "../outside"
	if _, err := prepareExternalToolCommand(tool, context, ""); err == nil {
		t.Fatal("accepted a relative working directory outside the project")
	}
}

func TestExternalToolProjectSelectionDistinguishesDirectories(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "folder"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "note.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	tree := &projectTree{dirs: map[string]*workspace.Folder{".": {Path: root, Dir: ".", Entries: entries}}}
	if !projectTreeEntryIsDirectory(tree, "folder") {
		t.Fatal("the project tree treated a selected directory as a file")
	}
	if projectTreeEntryIsDirectory(tree, "note.txt") {
		t.Fatal("the project tree treated a selected file as a directory")
	}
}

func TestExternalToolSettingsSearchLifecycleAndMacros(t *testing.T) {
	items := settingsSections(locales.In("en"), "External Tools", true, fileIconThemeSettings{}, actionCatalog{})
	if !settingsContainsPage(items, externalToolsSettingsPage) {
		t.Fatal("External Tools search did not return its Settings page")
	}
	chinese := settingsSections(locales.In("zh-Hans"), "外部工具", true, fileIconThemeSettings{}, actionCatalog{})
	if page := findSettingsTreeItem(chinese, externalToolsSettingsPage); page == nil || page.Label != "外部工具" {
		t.Fatalf("Chinese External Tools page = %#v", page)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.settingsPage = externalToolsSettingsPage
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(982, 720))
	app.Key("mod+,")
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.externalTools.empty", uiWait)
	settings.Press("id:settings.externalTools.add")
	settings.WaitFor("id:settings.externalTools.name", uiWait)
	if got := settings.Find("id:settings.externalTools.name").Text; got != "Tool 1" {
		t.Fatalf("new external tool name = %q, want Tool 1", got)
	}
	for _, id := range []string{"program", "arguments", "workingDirectory"} {
		if !settings.Exists("id:settings.externalTools." + id + ".insertMacro") {
			t.Fatalf("macro insertion is missing from the %s field", id)
		}
	}
	settings.Clear("id:settings.externalTools.name")
	settings.Type("id:settings.externalTools.name", "Echo current file")
	settings.Type("id:settings.externalTools.description", "Run a tool with project file context")
	settings.Type("id:settings.externalTools.program", "/bin/echo")
	settings.Type("id:settings.externalTools.arguments", "begin")
	settings.Press("id:settings.externalTools.arguments.insertMacro")
	settings.WaitFor("id:workbench-menu", uiWait)
	settings.Press(`id:workbench-menu >> role:menuitem "$FilePath$"`)
	if got := settings.Find("id:settings.externalTools.arguments").Text; got != "begin $FilePath$" {
		t.Fatalf("macro insertion produced %q", got)
	}
	settings.Press("id:settings.externalTools.advanced.toggle")
	settings.WaitFor("id:settings.externalTools.synchronizeAfterExecution", uiWait)
	settings.Press("id:settings.externalTools.synchronizeAfterExecution")
	settings.Press("id:settings.apply")
	var saved []externalTool
	app.Post(func() { saved = cloneExternalTools(w.externalTools.Get()) })
	app.Settle()
	if len(saved) != 1 || saved[0].Name != "Echo current file" || saved[0].Description != "Run a tool with project file context" ||
		saved[0].Program != "/bin/echo" || saved[0].Arguments != "begin $FilePath$" || saved[0].SynchronizeAfter {
		t.Fatalf("applied external tools = %#v", saved)
	}
	if !slices.ContainsFunc(w.actions, func(action workbenchAction) bool { return action.id == externalToolActionID(saved[0].ID) }) {
		t.Fatal("Apply did not register the external tool action")
	}
	if !slices.ContainsFunc(buildKeymapTree(w.actions, nil, locales.In("en"), "", "", true), func(item base.TreeItem) bool {
		return settingsTreeContainsID([]base.TreeItem{item}, externalToolActionID(saved[0].ID))
	}) {
		t.Fatal("the external tool action is missing from Keymap")
	}
	if !settingsTreeContainsID(buildKeymapTree(w.actions, nil, locales.In("en"), "project file context", "", true),
		externalToolActionID(saved[0].ID)) {
		t.Fatal("the external tool description is not searchable in Keymap")
	}
	settings.Press("id:settings.externalTools.enabled." + saved[0].ID)
	settings.Press("id:settings.apply")
	app.Post(func() {
		if slices.ContainsFunc(w.actions, func(action workbenchAction) bool { return action.id == externalToolActionID(saved[0].ID) }) {
			t.Error("disabling an external tool left its action registered")
		}
	})
	app.Settle()
	settings.Press("id:settings.externalTools.enabled." + saved[0].ID)
	settings.Press("id:settings.apply")
	app.Post(func() {
		if !slices.ContainsFunc(w.actions, func(action workbenchAction) bool { return action.id == externalToolActionID(saved[0].ID) }) {
			t.Error("re-enabling an external tool did not register its action")
		}
	})
	app.Settle()
	settings.Press("id:settings.externalTools.copy")
	readDraft := func() []externalTool {
		var draft []externalTool
		app.Post(func() { draft = cloneExternalTools(w.settings.externalTools.Get()) })
		app.Settle()
		return draft
	}
	draft := readDraft()
	if len(draft) != 2 || draft[1].Name != "Echo current file (copy)" {
		t.Fatalf("copied external tool draft = %#v", draft)
	}
	settings.Press("id:settings.externalTools.moveUp")
	if draft = readDraft(); len(draft) != 2 || draft[0].Name != "Echo current file (copy)" {
		t.Fatalf("moving the selected external tool up produced %#v", draft)
	}
	settings.Press("id:settings.externalTools.moveDown")
	if draft = readDraft(); len(draft) != 2 || draft[1].Name != "Echo current file (copy)" {
		t.Fatalf("moving the selected external tool down produced %#v", draft)
	}
	settings.Press("id:settings.externalTools.remove")
	if draft = readDraft(); len(draft) != 1 || draft[0].ID != saved[0].ID {
		t.Fatalf("removing the copied tool produced %#v", draft)
	}

	settings.Type("id:settings.externalTools.description", "discard this description")
	settings.Press("id:settings.reset")
	if got := settings.Find("id:settings.externalTools.description").Text; got != saved[0].Description {
		t.Fatalf("Reset left external tool description %q, want %q", got, saved[0].Description)
	}
	settings.Type("id:settings.externalTools.description", "cancel this description")
	settings.Press("id:settings.cancel")
	app.Key("mod+,")
	settings = app.Surface("id:settings.window")
	settings.WaitFor("id:settings.externalTools.name", uiWait)
	if got := settings.Find("id:settings.externalTools.name").Text; got != "Echo current file" {
		t.Fatalf("Cancel changed the saved tool name to %q", got)
	}
	if got := settings.Find("id:settings.externalTools.description").Text; got != saved[0].Description {
		t.Fatalf("Cancel persisted the external tool description %q", got)
	}
}

func TestExternalToolRunsFromFindActionWithPromptAndFileMacros(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "pkg"), 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "pkg", "note.txt")
	if err := os.WriteFile(file, []byte("selected words\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		tools := []externalTool{{ID: "prompt-echo", Name: "Echo file and prompt", Description: "Run a tool with project file context",
			Group: "External Tools", Enabled: true,
			Program: "/bin/echo", Arguments: `"$FileName$:$Prompt$"`, WorkingDirectory: "$ProjectFileDir$", OpenConsole: true}}
		tools = append(tools, externalTool{ID: "create-file", Name: "Create generated file", Group: "External Tools", Enabled: true,
			Program: "/usr/bin/touch", Arguments: "generated-by-tool.txt", WorkingDirectory: "$ProjectFileDir$",
			SynchronizeAfter: true, OpenConsole: false})
		if err := w.externalTools.Set(tools); err != nil {
			panic(err)
		}
		w.actions = w.registerActions()
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(982, 720))
	app.WaitFor("id:folder-entries >> text:pkg", uiWait)
	app.DoublePress("id:folder-entries >> text:pkg")
	app.WaitFor("id:folder-entries >> text:note.txt", uiWait)
	app.DoublePress("id:folder-entries >> text:note.txt")
	app.WaitFor("id:document-editor", uiWait)
	app.ChooseMenu("Help", "Find Action…")
	app.Type("id:find-action.query", "project file context")
	app.Press(`role:option "Echo file and prompt"`)
	app.WaitFor("id:external-tool.prompt.value", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:external-tool.prompt.value", uiWait)
	if app.Exists("id:run-output") {
		t.Fatal("cancelling the external tool prompt started a Run session")
	}
	app.ChooseMenu("Help", "Find Action…")
	app.Type("id:find-action.query", "Echo file and prompt")
	app.Press(`role:option "Echo file and prompt"`)
	app.WaitFor("id:external-tool.prompt.value", uiWait)
	app.Type("id:external-tool.prompt.value", "argument with spaces")
	app.Submit("id:external-tool.prompt.value")
	app.WaitUntil(executionWait, func() bool {
		return app.Exists("id:run-output.text.1") && app.Find("id:run-output.text.1").Text == "note.txt:argument with spaces"
	})
	app.WaitFor("id:run-output >> text:Process finished with exit code 0", executionWait)
	app.Post(func() { w.runExternalTool("create-file") })
	app.WaitFor("id:folder-entries >> text:generated-by-tool.txt", executionWait)

	var action workbenchAction
	app.Post(func() { action = w.actions.byID(externalToolActionID("prompt-echo")) })
	app.Settle()
	if action.menu(locales.In("en")) != "External Tools" || action.label(locales.In("en")) != "Echo file and prompt" {
		t.Fatalf("Find Action entry metadata = %q in %q", action.label(locales.In("en")), action.menu(locales.In("en")))
	}
}

func TestNormalizeExternalToolsPreservesEmptyDraftsAndUniqueIDs(t *testing.T) {
	got := normalizeExternalTools([]externalTool{{ID: "same", Group: " "}, {ID: "same", Name: " Tool "}})
	if len(got) != 2 || got[0].Name != "" || got[0].Group != "External Tools" || got[1].ID != "same_" || got[1].Name != "Tool" {
		t.Fatalf("normalized external tools = %#v", got)
	}
}

func settingsTreeContainsID(items []base.TreeItem, id string) bool {
	for _, item := range items {
		if item.ID == id || settingsTreeContainsID(item.Children, id) {
			return true
		}
	}
	return false
}
