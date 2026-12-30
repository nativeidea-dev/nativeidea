package workbench

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestCompilerSettingsApplyCancelAndReopen(t *testing.T) {
	root := t.TempDir()
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(960, 640))
	waitProjectOpen(t, app, w)
	open := func() *nsgotest.Surface {
		settings := openSettingsSearchResult(t, app, "Open Build tool window", "Compiler")
		settings.WaitFor("id:settings.compiler.openToolWindow", uiWait)
		return settings
	}
	settings := open()
	if got := settings.Find("id:settings.compiler.openToolWindow").Props.Value.Text; got != "Always" {
		t.Fatalf("default Open Build tool window = %q, want Always", got)
	}
	if got := settings.Find("id:settings.compiler.focusToolWindow").Props.Value.Text; got != "Never" {
		t.Fatalf("default Focus Build tool window = %q, want Never", got)
	}
	settings.Press("id:settings.compiler.openToolWindow")
	settings.Press("role:option Only on errors")
	settings.Press("id:settings.compiler.focusToolWindow")
	settings.Press("role:option Always")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if got := w.effectiveBuildPreferences(root); got != defaultBuildPreferences() {
		t.Fatalf("Cancel persisted Compiler preferences: %#v", got)
	}

	settings = open()
	settings.Press("id:settings.compiler.openToolWindow")
	settings.Press("role:option Only on errors")
	settings.Press("id:settings.compiler.focusToolWindow")
	settings.Press("role:option Only on errors")
	settings.Press("id:settings.apply")
	if got := w.effectiveBuildPreferences(root); got != (buildPreferences{
		OpenToolWindow: buildToolWindowOnError, FocusToolWindow: buildToolWindowOnError,
	}) {
		t.Fatalf("Apply persisted Compiler preferences = %#v", got)
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = open()
	if got := settings.Find("id:settings.compiler.openToolWindow").Props.Value.Text; got != "Only on errors" {
		t.Fatalf("reopened Open Build tool window = %q, want Only on errors", got)
	}
	if got := settings.Find("id:settings.compiler.focusToolWindow").Props.Value.Text; got != "Only on errors" {
		t.Fatalf("reopened Focus Build tool window = %q, want Only on errors", got)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestBuildToolWindowPreferences(t *testing.T) {
	tests := []struct {
		name             string
		open, focus      buildToolWindowWhen
		fail             bool
		visibleAtStart   bool
		focusedAtStart   bool
		visibleOnFailure bool
		focusedOnFailure bool
	}{
		{name: "always opens without focus", open: buildToolWindowAlways, focus: buildToolWindowNever,
			visibleAtStart: true, visibleOnFailure: true},
		{name: "opens and focuses on error", open: buildToolWindowOnError, focus: buildToolWindowOnError, fail: true,
			visibleOnFailure: true, focusedOnFailure: true},
		{name: "never opens", open: buildToolWindowNever, focus: buildToolWindowAlways, fail: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			var w *workbench
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				cx.ProvideStorage(t.Name(), 0)
				cx.Storage().Clear()
				cx.SetLocale("en")
				w = newWorkbench(cx)
				openTrustedFixture(t, w, root)
				return w.view()
			}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(960, 640))
			tree := waitProjectOpen(t, app, w)

			started := make(chan struct{})
			release := make(chan struct{})
			var session *goExecution
			app.Post(func() {
				settings := defaultBuildSettings()
				settings.Projects[root] = buildPreferences{OpenToolWindow: test.open, FocusToolWindow: test.focus}
				if err := w.buildPreferences.Set(settings); err != nil {
					t.Errorf("set Compiler preferences: %v", err)
					return
				}
				w.pane.Set("")
				w.launchExecution(tree, goRunConfig{Name: "Compiler fixture", Task: workspace.GoTask{Kind: workspace.GoBuild}},
					func(context.Context, func(workspace.GoEvent)) (func(), error) {
						close(started)
						<-release
						if test.fail {
							return nil, errors.New("compiler fixture failed")
						}
						return nil, nil
					}, nil)
				session = tree.executions.build.Get()
			})
			app.Settle()
			select {
			case <-started:
			case <-time.After(executionWait):
				t.Fatal("build runner did not start")
			}

			readWindow := func() (visible, focused bool) {
				app.Post(func() {
					visible = tree.docks.visible(buildPaneID)
					focused = w.pane.Get() == buildPaneID
				})
				app.Settle()
				return visible, focused
			}
			if visible, focused := readWindow(); visible != test.visibleAtStart || focused != test.focusedAtStart {
				t.Fatalf("build window at start visible=%t focused=%t, want visible=%t focused=%t",
					visible, focused, test.visibleAtStart, test.focusedAtStart)
			}

			close(release)
			app.WaitUntil(executionWait, func() bool {
				finished := false
				app.Post(func() { finished = session != nil && !session.active.Get() })
				app.Settle()
				return finished
			})
			if visible, focused := readWindow(); visible != test.visibleOnFailure || focused != test.focusedOnFailure {
				t.Fatalf("build window after completion visible=%t focused=%t, want visible=%t focused=%t",
					visible, focused, test.visibleOnFailure, test.focusedOnFailure)
			}
		})
	}
}
