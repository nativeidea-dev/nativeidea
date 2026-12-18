package workbench

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestExternalDiffPreferencesNormalizeAndArguments(t *testing.T) {
	got := normalizeExternalDiffPreferences(externalDiffPreferences{Enabled: true, Path: "  /usr/bin/meld  ", Parameters: `--label "%3" %1 %2`})
	if got.Path != "/usr/bin/meld" || !got.Enabled {
		t.Fatalf("normalized external diff settings = %#v", got)
	}
	arguments, err := externalDiffArguments(got.Parameters, "/tmp/left file.txt", "/tmp/right.txt", "Before ↔ After")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--label", "Before ↔ After", "/tmp/left file.txt", "/tmp/right.txt"}
	if !slices.Equal(arguments, want) {
		t.Fatalf("expanded external diff arguments = %#v, want %#v", arguments, want)
	}
	if _, err := externalDiffArguments(`"unterminated`, "left", "right", "title"); err == nil {
		t.Fatal("accepted an unterminated parameter quote")
	}
}

func TestExternalDiffSettingsSearchAndLifecycle(t *testing.T) {
	items := settingsSections(locales.In("en"), "Beyond Compare", true, fileIconThemeSettings{}, actionCatalog{})
	if !settingsContainsPage(items, externalDiffSettingsPage) {
		t.Fatal("diff-tool search did not return External Diff Tools")
	}
	chinese := settingsSections(locales.In("zh-Hans"), "外部差异工具", true, fileIconThemeSettings{}, actionCatalog{})
	if page := findSettingsTreeItem(chinese, externalDiffSettingsPage); page == nil || page.Label != "外部差异工具" {
		t.Fatalf("Chinese External Diff Tools page = %#v", page)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.settingsPage = externalDiffSettingsPage
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(982, 720))
	app.Key("mod+,")
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.externalDiff.path", uiWait)
	if settings.Find("id:settings.externalDiff.enabled").Props.Checked ||
		settings.Find("id:settings.externalDiff.path").Text != "" ||
		settings.Find("id:settings.externalDiff.parameters").Text != "%1 %2 %3" {
		t.Fatal("External Diff Tools did not show its defaults")
	}
	settings.Press("id:settings.externalDiff.enabled")
	settings.Type("id:settings.externalDiff.path", "  /usr/bin/meld  ")
	settings.Clear("id:settings.externalDiff.parameters")
	settings.Type("id:settings.externalDiff.parameters", `--label "%3" %1 %2`)
	settings.Press("id:settings.apply")
	readSaved := func() externalDiffPreferences {
		var preferences externalDiffPreferences
		app.Post(func() { preferences = w.externalDiff.Get() })
		app.Settle()
		return preferences
	}
	want := externalDiffPreferences{Enabled: true, Path: "/usr/bin/meld", Parameters: `--label "%3" %1 %2`}
	if got := readSaved(); got != want {
		t.Fatalf("applied external diff settings = %#v, want %#v", got, want)
	}
	settings.Clear("id:settings.externalDiff.path")
	settings.Type("id:settings.externalDiff.path", "/discarded/tool")
	settings.Press("id:settings.reset")
	if got := settings.Find("id:settings.externalDiff.path").Text; got != want.Path {
		t.Fatalf("Reset restored path %q, want %q", got, want.Path)
	}
	settings.Clear("id:settings.externalDiff.path")
	settings.Type("id:settings.externalDiff.path", "/cancelled/tool")
	settings.Press("id:settings.cancel")
	app.Key("mod+,")
	settings = app.Surface("id:settings.window")
	settings.WaitFor("id:settings.externalDiff.path", uiWait)
	if got := settings.Find("id:settings.externalDiff.path").Text; got != want.Path ||
		settings.Find("id:settings.externalDiff.parameters").Text != want.Parameters ||
		!settings.Find("id:settings.externalDiff.enabled").Props.Checked {
		t.Fatalf("reopened external diff settings did not retain Apply values: %#v", settings.Find("id:settings.externalDiff.path"))
	}
}

func TestExternalDiffToolKeepsTextSnapshotsAvailableToGUIProcess(t *testing.T) {
	app, w, note, _ := comparisonFixture(t)
	projectRoot := filepath.Dir(filepath.Dir(note))
	folder, err := workspace.OpenFolder(projectRoot)
	if err != nil {
		t.Fatal(err)
	}
	leftDocument, err := folder.OpenEditorDocument("pkg/note.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	rightDocument, err := folder.OpenEditorDocument("pkg/other.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	leftSide, err := fileComparisonSource(leftDocument, "pkg/note.txt", nil)
	if err != nil {
		t.Fatal(err)
	}
	rightSide, err := fileComparisonSource(rightDocument, "pkg/other.txt", nil)
	if err != nil {
		t.Fatal(err)
	}
	app.Commit("label:Code editor", "external draft ")
	app.WaitFor("id:editor-text >> text:external draft", uiWait)
	logDir := t.TempDir()
	argsLog := filepath.Join(logDir, "args.txt")
	leftLog := filepath.Join(logDir, "left.txt")
	rightLog := filepath.Join(logDir, "right.txt")
	t.Setenv("NATIVEIDEA_EXTERNAL_DIFF_ARGS", argsLog)
	t.Setenv("NATIVEIDEA_EXTERNAL_DIFF_LEFT", leftLog)
	t.Setenv("NATIVEIDEA_EXTERNAL_DIFF_RIGHT", rightLog)
	script := filepath.Join(filepath.Dir(note), "external-diff.sh")
	scriptText := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$NATIVEIDEA_EXTERNAL_DIFF_ARGS\"\ncat \"$1\" > \"$NATIVEIDEA_EXTERNAL_DIFF_LEFT\"\ncat \"$2\" > \"$NATIVEIDEA_EXTERNAL_DIFF_RIGHT\"\n"
	if err := os.WriteFile(script, []byte(scriptText), 0700); err != nil {
		t.Fatal(err)
	}
	app.Post(func() {
		if err := w.externalDiff.Set(externalDiffPreferences{Enabled: true, Path: script, Parameters: "%1 %2 %3"}); err != nil {
			t.Error(err)
			return
		}
		w.openFileComparison(fileComparison{tree: w.project.Get(), left: leftSide, right: rightSide,
			key: "external-diff-test", title: func(locales.Messages) string { return "note.txt ↔ other.txt" }})
	})
	app.Settle()
	app.WaitFor("role:tab \"note.txt ↔ other.txt\"", uiWait)
	app.WaitFor("id:comparison.editor.left >> text:external draft", uiWait)
	app.WaitFor("id:comparison.editor.right >> text:clipboard version", uiWait)
	app.WaitFor("id:comparison.externalDiff", uiWait)
	app.Press("id:comparison.externalDiff")
	app.WaitUntil(executionWait, func() bool {
		args, argsErr := os.ReadFile(argsLog)
		left, leftErr := os.ReadFile(leftLog)
		right, rightErr := os.ReadFile(rightLog)
		return argsErr == nil && leftErr == nil && rightErr == nil && strings.Contains(string(left), "external draft "+compareDraft) &&
			strings.Contains(string(right), "clipboard version") && strings.Contains(string(args), "other.txt")
	})
	args, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(leftLog); err != nil || !strings.Contains(string(got), "external draft "+compareDraft) {
		t.Fatalf("external diff left snapshot = %q, %v, args %q", got, err, args)
	}
	if got, err := os.ReadFile(rightLog); err != nil || !strings.Contains(string(got), "clipboard version") {
		t.Fatalf("external diff right snapshot = %q, %v, args %q", got, err, args)
	}
	lines := strings.Split(strings.TrimSpace(string(args)), "\n")
	if len(lines) != 3 || filepath.Base(lines[0]) != "note.txt" || filepath.Base(lines[1]) != "other.txt" || lines[2] != "note.txt ↔ other.txt" {
		t.Fatalf("external diff tool arguments = %q", args)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(filepath.Dir(lines[0]))) })
	for _, path := range lines[:2] {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("external diff snapshot %q was removed when its launcher exited: %v", path, err)
		}
	}
}
