package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestAccessibilityRefsSearchEverywhereAndPopups(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("inspects headless NSGo ActiveDescendant and Controls accessibility refs")
	}

	t.Run("welcomeSelect combobox Controls and ActiveDescendant", func(t *testing.T) {
		app := startWelcomeFixture(t, nil)
		app.Press("id:welcome.customize")

		const themePicker = "id:appearance.theme"
		if got := app.Controls(themePicker); len(got) != 0 {
			t.Fatalf("closed picker Controls = %d, want 0", len(got))
		}
		if got := app.ActiveDescendant(themePicker); got != nil {
			t.Fatalf("closed picker ActiveDescendant = %+v, want nil", got)
		}

		app.Press(themePicker)
		app.WaitFor("id:appearance.theme.options", uiWait)

		controls := app.Controls(themePicker)
		if len(controls) != 1 || controls[0].Props.Role != core.RoleListbox {
			t.Fatalf("open picker Controls = %+v, want [RoleListbox]", controls)
		}
		first := app.ActiveDescendant(themePicker)
		if first == nil || first.Props.Role != core.RoleOption {
			t.Fatalf("open picker ActiveDescendant = %+v, want RoleOption", first)
		}

		app.Key("down")
		next := app.ActiveDescendant(themePicker)
		if next == nil || next.Props.Role != core.RoleOption || next.ID == first.ID {
			t.Fatalf("after down ActiveDescendant = %+v, want different RoleOption from %+v", next, first)
		}
		app.Key("escape")
		app.WaitForGone("id:appearance.theme.options", uiWait)
	})

	t.Run("Search Everywhere, Run Anything, and Editor Completion", func(t *testing.T) {
		dir := t.TempDir()
		writeSearchFixture(t, dir, "main.go", "package main\n\nfunc main() {\n\tfmt.\n}\n")

		var wb *workbench
		app := startWelcomeFixture(t, func(w *workbench) {
			wb = w
			openTrustedFixture(t, w, dir)
		})
		app.WaitFor("id:project-pane", uiWait)
		app.Post(func() {
			tree := wb.project.Get()
			wb.openEditor(tree.root, "main.go", editorOpening{inEditor: true})
		})
		app.WaitFor("id:document-editor", uiWait)

		// 1. Search Everywhere (base.Command v0.7.0 Controls + ActiveDescendant).
		app.Key("mod+shift+a")
		app.WaitFor("id:find-action.query", uiWait)
		app.Type("id:find-action.query", "Zoom")
		app.WaitUntil(uiWait, func() bool {
			return len(app.Controls("id:find-action.query")) == 1 && app.ActiveDescendant("id:find-action.query") != nil
		})
		firstAction := app.ActiveDescendant("id:find-action.query").Props.Label
		app.Key("down")
		app.WaitUntil(uiWait, func() bool {
			ad := app.ActiveDescendant("id:find-action.query")
			return ad != nil && ad.Props.Label != firstAction
		})
		app.Key("escape")
		app.WaitForGone("id:find-action.query", uiWait)

		// 2. Run Anything (core.Input Controls + ActiveDescendant).
		app.Post(func() { wb.runAction(runAnythingID) })
		app.WaitFor("id:run-anything.query", uiWait)
		if controls := app.Controls("id:run-anything.query"); len(controls) != 1 || controls[0].Props.Role != core.RoleListbox {
			t.Fatalf("run-anything Controls = %+v, want [RoleListbox]", controls)
		}
		app.Key("down")
		app.WaitUntil(uiWait, func() bool {
			ad := app.ActiveDescendant("id:run-anything.query")
			return ad != nil && ad.Props.Role == core.RoleOption
		})
		app.Key("escape")
		app.WaitForGone("id:run-anything.query", uiWait)

		// 3. Editor Completion popup (focused editor core.Input Controls + ActiveDescendant).
		app.WaitUntil(uiWait, func() bool { return wb.active.Get() != nil })
		b := wb.active.Get()
		app.Post(func() {
			b.ref.Focus()
			pos := b.caret.Get()
			b.completion.Set(&editorCompletion{
				position: pos,
				start:    pos,
				version:  b.version.Get(),
				items: []editor.CompletionItem{
					{Label: "Println", Detail: "func(a ...any)"},
					{Label: "Printf", Detail: "func(format string, a ...any)"},
				},
			})
		})
		app.WaitFor("id:editor.completion", uiWait)
		const editorInput = "id:document-editor >> role:textbox"
		app.WaitUntil(uiWait, func() bool {
			controls := app.Controls(editorInput)
			ad := app.ActiveDescendant(editorInput)
			return len(controls) == 1 && controls[0].Props.TestID == "editor.completion" && ad != nil && ad.Props.Role == core.RoleMenuItem
		})
		firstItemID := app.ActiveDescendant(editorInput).ID
		app.Key("down")
		app.WaitUntil(uiWait, func() bool {
			ad := app.ActiveDescendant(editorInput)
			return ad != nil && ad.ID != firstItemID
		})
		app.Key("escape")
		app.WaitForGone("id:editor.completion", uiWait)
		if got := app.Controls(editorInput); len(got) != 0 {
			t.Fatalf("closed completion Controls = %d, want 0", len(got))
		}
	})
}
