package workbench

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-dap"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestDebuggerDataViewDefaultsAndVariableOrder(t *testing.T) {
	p := defaultDebuggerDataViewPreferences()
	if p.SortValues || p.LiveWatches || !p.InlineValues || !p.ValueTooltip || !p.ValueTooltipOnSelection || p.ValueTooltipDelay != 700 {
		t.Fatalf("Data Views defaults = %#v", p)
	}
	for _, delay := range []int{-1, 0, 1, 10_000, 10_001} {
		p.ValueTooltipDelay = delay
		want := delay
		if delay < 0 || delay > 10_000 {
			want = 700
		}
		if got := normalizeDebuggerDataViewPreferences(p).ValueTooltipDelay; got != want {
			t.Errorf("delay %d normalized to %d, want %d", delay, got, want)
		}
	}
	values := []dap.Variable{{Name: "z"}, {Name: "item10"}, {Name: "item2"}, {Name: "Álpha"}, {Name: "alpha"}}
	if got := debugVariableOrder(values, true); !slices.Equal(got, []int{3, 4, 2, 1, 0}) {
		t.Fatalf("natural case-insensitive variable order = %v", got)
	}
	if got := debugVariableOrder(values, false); !slices.Equal(got, []int{0, 1, 2, 3, 4}) {
		t.Fatalf("unsorted adapter order = %v", got)
	}
	indices := []dap.Variable{{Name: "[10]"}, {Name: "[2]"}, {Name: "0"}}
	if got := debugVariableOrder(indices, true); !slices.Equal(got, []int{0, 1, 2}) {
		t.Fatalf("array indices were reordered: %v", got)
	}
	settings := defaultDebuggerDataViewSettings()
	settings.Projects["project"] = updateEditorOverride(nil, "SortValues", false, true)
	copy := cloneDebuggerDataViewSettings(settings)
	delete(copy.Projects["project"], "SortValues")
	if len(settings.Projects["project"]) != 1 {
		t.Fatal("cloning Data Views shared project overrides")
	}
}

func TestDebuggerValueExpressions(t *testing.T) {
	for _, test := range []struct {
		source string
		column int
		want   string
	}{
		{"object.field.member", 15, "object.field.member"},
		{"object.field.member", 2, "object"},
		{"object.call().field", 16, "field"},
		{"object.call(arg)", 9, "object.call"},
		{"items[i].field", 12, "field"},
		{"😀变量.字段", 6, "变量.字段"},
		{"12345", 2, ""},
		{"+ -", 1, ""},
	} {
		expr, ok := debugExpressionAt(test.source, editor.Position{Column: test.column}, nil)
		if ok != (test.want != "") || expr.text != test.want {
			t.Errorf("hover %q at %d = %#v, %t, want %q", test.source, test.column, expr, ok, test.want)
		}
	}
	selection := []editor.Selection{{Anchor: editor.Position{Column: 9}, Head: editor.Position{Column: 2}}}
	expr, ok := debugExpressionAt("  a + b  ", editor.Position{Column: 4}, selection)
	if !ok || expr.text != "a + b" || expr.span.Start.Column != 2 || expr.span.End.Column != 9 {
		t.Fatalf("hover over reversed selection = %#v, %t", expr, ok)
	}
	for _, source := range []string{"value + 1", "  ", "a\nb", strings.Repeat("x", 201), strings.Repeat("😀", 100), strings.Repeat("😀", 101)} {
		lines := strings.Split(source, "\n")
		selected := []editor.Selection{{Head: editor.Position{Line: len(lines) - 1, Column: core.UTF16Len(lines[len(lines)-1])}}}
		expr, ok := debugSelectionExpression(source, selected)
		want := strings.TrimSpace(source) != "" && !strings.Contains(source, "\n") && core.UTF16Len(strings.TrimSpace(source)) <= 200
		if ok != want || ok && expr.text != strings.TrimSpace(source) {
			t.Errorf("selection length=%d = %#v, %t, want valid=%t", core.UTF16Len(source), expr, ok, want)
		}
		if _, valid := debugSelectionExpression(source, append(selected, selected...)); valid {
			t.Fatal("multiple selections were evaluated")
		}
	}
}

func TestDebuggerDataViewsSettingsApplyCancelResetAndScopes(t *testing.T) {
	root := t.TempDir()
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))
	const prefix = "id:settings.debugger.dataViews."
	open := func() *nsgotest.Surface {
		s := openSettingsSearchResult(t, app, "Show value tooltip", "Data Views")
		s.WaitFor(prefix+"sortValues", uiWait)
		return s
	}
	s := open()
	s.Clear("id:settings.search")
	appearanceGroup := "id:settings.sections >> role:treeitem \"Appearance & Behavior\""
	buildGroup := "id:settings.sections >> role:treeitem \"Build, Execution, Deployment\""
	debuggerGroup := "id:settings.sections >> role:treeitem \"Debugger\""
	s.WaitUntil(uiWait, func() bool {
		return s.Find(buildGroup).Props.Expanded && s.Find(debuggerGroup).Props.Expanded
	})
	if s.Find(appearanceGroup).Props.Expanded {
		t.Fatal("Settings kept the unrelated Appearance & Behavior group expanded after leaving its page")
	}
	for _, id := range []string{"inlineValues", "valueTooltip", "selection"} {
		if !s.Find(prefix + id).Props.Checked {
			t.Fatalf("default %s is disabled", id)
		}
	}
	if s.Find(prefix+"sortValues").Props.Checked || s.Find(prefix+"liveWatches").Props.Checked ||
		s.Find(prefix+"delay >> role:spinbutton").Props.Value.Text != "700" {
		t.Fatal("Data Views defaults differ from the reference")
	}
	if nsgotest.Target() == "macos" {
		if captureIsBlack(s.Capture()) {
			window := orderWelcomeCaptureWindow(t, 0, "Settings")
			defer orderWelcomeCaptureWindow(t, window, "")
		}
		s.Screenshot("settings-debugger-data-views-default")
	}
	for _, width := range []core.Points{1120, 580, 520} {
		s.Resize(width, 760)
		hover, delay := s.Find(prefix+"valueTooltip").Bounds(), s.Find(prefix+"delay").Bounds()
		if width == 1120 {
			if delay.Origin.X < hover.Origin.X+hover.Size.Width || delay.Origin.Y > hover.Origin.Y+hover.Size.Height {
				t.Fatalf("hover delay is not beside the toggle: hover=%v delay=%v", hover, delay)
			}
		} else if delay.Origin.Y <= hover.Origin.Y+hover.Size.Height || delay.Origin.X < hover.Origin.X {
			t.Fatalf("hover delay did not wrap at %v: hover=%v delay=%v", width, hover, delay)
		}
		if nsgotest.Target() == "macos" && width == 520 {
			s.Screenshot("settings-debugger-data-views-narrow")
		}
	}
	s.Resize(1120, 760)
	s.Press(prefix + "inlineValues")
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if !w.effectiveDebuggerDataViewPreferences(root).InlineValues {
		t.Fatal("Cancel persisted the Data Views draft")
	}
	s = open()
	s.Press(prefix + "global")
	s.Press(prefix + "inlineValues")
	s.Press(prefix + "liveWatches")
	replaceNumberSetting(s, prefix+"delay >> role:spinbutton", 0)
	s.Press("id:settings.apply")
	if p := w.effectiveDebuggerDataViewPreferences(root); p.InlineValues || !p.LiveWatches || p.ValueTooltipDelay != 0 {
		t.Fatalf("global Data Views not inherited after Apply: %#v", p)
	}
	s.Press(prefix + "project")
	s.Press(prefix + "sortValues")
	s.Press(prefix + "valueTooltip")
	if !s.Find(prefix + "delay >> role:spinbutton").Props.Disabled {
		t.Fatal("hover delay stayed enabled with hover tooltips disabled")
	}
	s.Press("id:settings.reset")
	if s.Find(prefix+"sortValues").Props.Checked || !s.Find(prefix+"valueTooltip").Props.Checked || !s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Reset did not restore the saved Data Views draft")
	}
	s.Press(prefix + "sortValues")
	s.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	s = open()
	if !s.Find(prefix+"sortValues").Props.Checked || s.Find(prefix+"inlineValues").Props.Checked ||
		s.Find(prefix+"delay >> role:spinbutton").Props.Value.Text != "0" {
		t.Fatal("reopening Data Views lost the project settings")
	}
	s.Press(prefix + "global")
	if s.Find(prefix + "sortValues").Props.Checked {
		t.Fatal("a project override leaked into global settings")
	}
	s.Press(prefix + "inlineValues")
	s.Press("id:settings.apply")
	if !w.effectiveDebuggerDataViewPreferences(root).InlineValues || !w.effectiveDebuggerDataViewPreferences("other").InlineValues ||
		!w.effectiveDebuggerDataViewPreferences(root).SortValues || w.effectiveDebuggerDataViewPreferences("other").SortValues {
		t.Fatal("global changes did not preserve per-field project inheritance")
	}
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestDebuggerDataViewsRuntime(t *testing.T) {
	const source = "package main\n\nfunc main() {\n\titem10 := 10\n\titem2 := 2\n\tvalues := []int{1, 2}\n\ttotal := item10 + item2 + values[0]\n\tprintln(total)\n\ttotal++\n\tprintln(total)\n}\n"
	for _, key := range []string{"GOWORK", "GOPROXY", "GOTELEMETRY"} {
		t.Setenv(key, "off")
	}
	t.Setenv("GOTOOLCHAIN", "local")
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.org/dataviews\n\ngo 1.22\n")
	writeSearchFixture(t, root, "main.go", source)
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1200, 760))
	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("role:tab main.go", uiWait)
	app.WaitFor("id:editor-text >> text:package main", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			active := w.active.Get()
			return active != nil && active.editorMounted && (w.pane.Get() == "" || w.pane.Get() == "editor")
		})
	})
	goToDebugTestLine(app, "8")
	app.Key("mod+f8")
	app.Press("id:debug.start")
	app.WaitFor("id:debug-frames >> text:main.main:8", executionWait)
	app.WaitFor(`id:debug-variables >> role:treeitem "total = 13"`, uiWait)
	app.WaitFor("id:debug.inline.value >> nth=0", uiWait)
	app.Press(`id:debug-variables >> role:treeitem "values = []int len: 2, cap: 2, [1,2]"`)
	app.WaitFor("id:debug-variables >> text:[0] = ", uiWait)
	const prefix = "id:settings.debugger.dataViews."
	s := openSettingsPage(t, app, "Data Views")
	s.Press(prefix + "sortValues")
	s.Press(prefix + "inlineValues")
	replaceNumberSetting(s, prefix+"delay >> role:spinbutton", 0)
	s.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitForGone("id:debug.inline.value", uiWait)
	app.WaitFor("id:debug-variables >> text:[0] = ", uiWait)
	if a, b := app.Find(`id:debug-variables >> role:treeitem "item2 = 2"`).Bounds(), app.Find(`id:debug-variables >> role:treeitem "item10 = 10"`).Bounds(); a.Origin.Y >= b.Origin.Y {
		t.Fatal("the Variables tree did not consume natural sorting")
	}
	hoverWord := func(line int, word string) {
		t.Helper()
		lines := strings.Split(source, "\n")
		column := core.UTF16Len(lines[line][:strings.Index(lines[line], word)])
		var boxes []editor.Bounds
		app.Post(func() {
			boxes = w.active.Get().ref.RangeBounds(editor.Range{Start: editor.Position{Line: line, Column: column},
				End: editor.Position{Line: line, Column: column + len(word)}})
		})
		app.Settle()
		if len(boxes) == 0 {
			t.Fatalf("no editor bounds for %s on line %d", word, line+1)
		}
		bounds, text := boxes[0].Page, app.Find("id:editor-text").Bounds()
		app.HoverAt("id:editor-text", core.Point{X: bounds.Origin.X + 3 - text.Origin.X, Y: bounds.Origin.Y + bounds.Size.Height/2 - text.Origin.Y})
	}
	hoverWord(7, "total")
	app.Advance(200 * time.Millisecond)
	app.WaitFor("id:debug.value.summary", uiWait)
	if got := app.Find("id:debug.value.summary").Text; got != "total = 13  {int}" {
		t.Fatalf("hover evaluation = %q", got)
	}
	if app.Exists("id:editor.quickDocumentation") {
		t.Fatal("documentation and debugger tooltips were shown together")
	}
	app.HoverOut()
	app.Advance(200 * time.Millisecond)
	app.WaitForGone("id:debug.value.popup", uiWait)
	hoverWord(6, "values")
	app.Advance(200 * time.Millisecond)
	app.WaitFor("id:debug.value.expand", uiWait)
	app.Press("id:debug.value.expand")
	app.WaitFor("id:debug.value.tree >> text:[0] = ", uiWait)
	app.HoverOut()
	app.Advance(250 * time.Millisecond)
	if !app.Exists("id:debug.value.tree") {
		t.Fatal("the expanded value tree disappeared on pointer leave")
	}
	app.Press("id:debug.stepOver")
	app.WaitFor("id:debug-frames >> text:main.main:9", executionWait)
	app.WaitForGone("id:debug.value.popup", uiWait)
	// Selecting an expression exercises the real editor callback and DAP hover context.
	goToDebugTestLine(app, "8:10")
	for range len("total") {
		app.Key("shift+right")
	}
	app.Advance(450 * time.Millisecond)
	app.WaitFor("id:debug.value.summary", uiWait)
	if got := app.Find("id:debug.value.summary").Text; got != "total = 13  {int}" {
		t.Fatalf("selection evaluation = %q", got)
	}
	if nsgotest.Target() == "macos" {
		takeExecutionScreenshot(t, app, "debug-value-selection")
	}
	app.Key("Escape")
	app.WaitForGone("id:debug.value.popup", uiWait)
	app.Key("right")
	s = openSettingsPage(t, app, "Data Views")
	s.Press(prefix + "selection")
	s.Press(prefix + "valueTooltip")
	s.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	goToDebugTestLine(app, "8:10")
	for range len("total") {
		app.Key("shift+right")
	}
	app.Advance(time.Second)
	if app.Exists("id:debug.value.popup") {
		t.Fatal("selection value tooltip ignored its disabled preference")
	}
	app.Key("right")
	hoverWord(7, "total")
	app.Advance(time.Second)
	if app.Exists("id:debug.value.popup") {
		t.Fatal("hover value tooltip ignored its disabled preference")
	}
	s = openSettingsPage(t, app, "Data Views")
	s.Press(prefix + "valueTooltip")
	replaceNumberSetting(s, prefix+"delay >> role:spinbutton", 700)
	s.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	hoverWord(7, "total")
	app.Advance(300 * time.Millisecond)
	if app.Exists("id:debug.value.popup") {
		t.Fatal("hover value appeared before the configured delay")
	}
	app.HoverOut()
	app.Advance(time.Second)
	if app.Exists("id:debug.value.popup") {
		t.Fatal("a cancelled hover published a stale value")
	}
	// The headless host reports held keys while a non-input view has focus.
	app.Press(`id:debug-variables >> role:treeitem "total = 13"`)
	hoverWord(7, "total")
	app.Advance(300 * time.Millisecond)
	app.KeyDown("mod")
	app.Advance(time.Second)
	if app.Exists("id:debug.value.popup") {
		t.Fatal("a pending hover remained active after the navigation modifier was pressed")
	}
	app.KeyUp("mod")
	app.HoverOut()
	app.Advance(200 * time.Millisecond)
	hoverWord(7, "total")
	app.Advance(750 * time.Millisecond)
	app.WaitFor("id:debug.value.popup", uiWait)
	app.Press("id:debug.stepOver")
	app.WaitFor("id:debug-frames >> text:main.main:10", executionWait)
	app.WaitForGone("id:debug.value.popup", uiWait)
	app.Press("id:debug.resume")
	app.WaitForGone("id:debug.stripe-count", executionWait)
}
