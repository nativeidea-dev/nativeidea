package workbench

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestReloadAllFromDisk(t *testing.T) {
	app, path, input := editorFixture(t)
	if err := os.WriteFile(path, []byte("outside edit\nend"), 0600); err != nil {
		t.Fatal(err)
	}
	newPath := filepath.Join(filepath.Dir(path), "added.go")
	if err := os.WriteFile(newPath, []byte("package added\n"), 0600); err != nil {
		t.Fatal(err)
	}
	app.ChooseMenu("File", "Reload All from Disk")
	app.WaitFor("id:document-editor >> text:outside edit", uiWait)
	app.WaitFor("id:folder-entries >> text:added.go", uiWait)
	app.Commit(input, "draft ")
	if err := os.WriteFile(path, []byte("second outside edit"), 0600); err != nil {
		t.Fatal(err)
	}
	app.ChooseMenu("File", "Reload All from Disk")
	app.WaitFor("id:document-conflict", uiWait)
	app.Find("id:document-editor >> text:draft outside edit")
	diskEquals(t, path, "second outside edit")
}

func TestSynchronizeOnActivation(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("the headless host controls lifecycle events")
	}
	app, path, _ := editorFixture(t)
	activate := func() {
		app.SetWindowEnvironment("", func(env *core.Environment) { env.Lifecycle = core.LifecycleInactive })
		app.SetWindowEnvironment("", func(env *core.Environment) { env.Lifecycle = core.LifecycleActive })
		app.Advance(250 * time.Millisecond)
	}
	if err := os.WriteFile(path, []byte("focus update"), 0600); err != nil {
		t.Fatal(err)
	}
	activate()
	app.WaitFor("id:document-editor >> text:focus update", uiWait)
	chooseActionByID(t, app, syncOnFocusID)
	if err := os.WriteFile(path, []byte("manual update"), 0600); err != nil {
		t.Fatal(err)
	}
	activate()
	app.Find("id:document-editor >> text:focus update")
	app.ChooseMenu("File", "Reload All from Disk")
	app.WaitFor("id:document-editor >> text:manual update", uiWait)
}
