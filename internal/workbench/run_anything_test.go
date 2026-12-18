package workbench

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestRunAnythingCompletionAndExecution(t *testing.T) {
	app, path, input := editorFixture(t)
	root := filepath.Dir(filepath.Dir(path))
	writeSearchFixture(t, root, "package.json", `{"scripts":{"verify-fixture":"printf ok"}}`)
	if err := os.MkdirAll(filepath.Join(root, "node_modules", ".bin"), 0700); err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "node_modules/.bin/vite", "")
	const query = "id:run-anything.query"
	app.ChooseMenu("Run", "Run Anything…")
	app.WaitFor(query, uiWait)
	app.Type(query, "npx ")
	app.WaitFor("role:option npx vite", uiWait)
	app.Key("Down")
	app.WaitUntil(uiWait, func() bool { return app.Find(query).Text == "npx vite" })
	app.Key("Tab")
	app.WaitUntil(uiWait, func() bool { return app.Find(query).Text == "npx vite" && app.Find(query).Focused })
	app.Clear(query)
	app.Type(query, "npm run ver")
	app.WaitFor("role:option npm run verify-fixture", uiWait)
	app.Key("Escape")
	app.WaitUntil(uiWait, func() bool { return !app.Exists(query) && app.Find(input).Focused })

	app.ChooseMenu("Run", "Run Anything…")
	const line = "printf 'run marker\\n'; pwd"
	app.Type(query, line)
	app.Key("Enter")
	app.WaitForGone(query, uiWait)
	app.WaitFor("id:run-output >> text:run marker >> nth=0", uiWait)
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:run-output >> text:" + strconv.Quote(resolved))
	})
	app.WaitUntil(uiWait, func() bool { return app.Find("id:run-status").Props.Label == "Finished successfully" })
	app.Press("id:run.rerun")
	app.WaitFor("id:run-output >> text:run marker >> nth=0", uiWait)

	app.ChooseMenu("Run", "Run Anything…")
	app.WaitFor("role:option run marker", uiWait)
	app.Press("id:run-anything.clear")
	app.WaitForGone("role:option run marker", uiWait)
	if !app.Find(query).Focused {
		t.Fatal("clearing history lost the command field's focus")
	}
	app.Type(query, "sleep 60")
	app.Key("Enter")
	app.WaitForGone(query, uiWait)
	app.Press("id:run.stop")
	app.WaitUntil(uiWait, func() bool { return app.Find("id:run-status").Props.Label == "Stopped" })
}

func TestRunAnythingDoubleControl(t *testing.T) {
	if nsgotest.Target() == "macos" && os.Getenv("NSGO_TEST_ACTIVATE") != "1" {
		t.Skip("modifier taps need an active macOS test window")
	}
	app, _, input := editorFixture(t)
	if nsgotest.Target() == "" {
		app.Key("mod+1")
		app.WaitUntil(uiWait, func() bool { return !app.Find(input).Focused })
	}
	app.Advance(150 * time.Millisecond)
	for range 2 {
		app.KeyDown("ctrl")
		app.KeyUp("ctrl")
	}
	app.WaitFor("id:run-anything.query", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:run-anything", uiWait)
}
