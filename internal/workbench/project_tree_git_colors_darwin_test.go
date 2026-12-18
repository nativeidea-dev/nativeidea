//go:build darwin

package workbench

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestProjectTreeGitStatusColorsMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("macOS native window verification test")
	}

	shotDir := os.Getenv("NATIVEIDEA_PROJECT_TREE_GIT_SHOT_DIR")

	runVariant := func(name string, scheme appearanceSetting, filename string) {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			setupGitColorsFixtureRepo(t, root)

			var w *workbench
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				cx.ProvideStorage(t.Name(), 0)
				cx.Storage().Clear()
				cx.SetLocale("en")
				w = newWorkbench(cx)
				w.storeSetting(w.appearance.Set(scheme))
				w.setProjectCompactFolders(false)
				openTrustedFixture(t, w, root)
				return w.view()
			}, nsgotest.Size(1120, 740), nsgotest.PendingAlerts())

			for _, folder := range []string{"pkg", "api", "clean", "added", "conflict", "scripts", "dist"} {
				sel := "id:folder-entries >> text:" + folder
				app.WaitFor(sel, uiWait)
				app.DoublePress(sel)
			}
			app.WaitFor("id:folder-entries >> text:handler.go", uiWait)
			app.WaitFor("id:folder-entries >> text:service.go", uiWait)
			app.WaitFor("id:folder-entries >> text:config.go", uiWait)
			app.WaitFor("id:folder-entries >> text:scratch.sh", uiWait)
			app.WaitFor("id:folder-entries >> text:bundle.js", uiWait)
			app.WaitFor("id:folder-entries >> text:debug.log", uiWait)

			// Open modified file in the editor for a realistic IDE view.
			app.DoublePress("id:folder-entries >> text:handler.go")
			app.WaitFor("id:document-editor", uiWait)

			schemeIdx := int(scheme - islandsLight)
			checkColor := func(label, role string) {
				t.Helper()
				want := core.RGB(schemeColors[role][schemeIdx])
				sel := "id:folder-entries >> text:" + label + " >> nth=0"
				app.WaitUntil(uiWait, func() bool {
					return app.Find(sel).TextStyle.Color == want
				})
			}

			// Default behavior: changed files and ignored directories/files are colored;
			// the project root and non-ignored parent directories stay default strong text color.
			checkColor(filepath.Base(root), "strong")
			checkColor("handler.go", "vcsModified")
			checkColor("api", "strong")
			checkColor("pkg", "strong")
			checkColor("service.go", "vcsAdded")
			checkColor("added", "strong")
			checkColor("config.go", "vcsConflict")
			checkColor("helper.go", "vcsModified")
			checkColor("conflict", "strong")
			checkColor("scratch.sh", "vcsUntracked")
			checkColor("scripts", "strong")
			checkColor("dist", "vcsIgnored")
			checkColor("bundle.js", "vcsIgnored")
			checkColor("debug.log", "vcsIgnored")
			checkColor("README.md", "strong")

			// Select handler.go in the tree to verify selected row contrast too.
			app.Press("id:folder-entries >> text:handler.go")
			app.Settle()

			shot := app.Capture()
			if captureIsBlack(shot) {
				window := orderWelcomeCaptureWindow(t, 0, "")
				defer orderWelcomeCaptureWindow(t, window, "")
				app.Settle()
				shot = app.Capture()
			}
			if captureIsBlack(shot) {
				t.Fatalf("captured black bitmap for %s", name)
			}
			app.Screenshot("project-tree-git-colors-" + name)

			if shotDir != "" {
				if err := os.MkdirAll(shotDir, 0o755); err != nil {
					t.Fatalf("mkdir %s: %v", shotDir, err)
				}
				dest := filepath.Join(shotDir, filename)
				f, err := os.Create(dest)
				if err != nil {
					t.Fatalf("create %s: %v", dest, err)
				}
				if err := png.Encode(f, shot); err != nil {
					f.Close()
					t.Fatalf("encode %s: %v", dest, err)
				}
				if err := f.Close(); err != nil {
					t.Fatalf("close %s: %v", dest, err)
				}
			}
		})
	}

	runVariant("dark", islandsDark, "project-tree-git-colors-dark.png")
	runVariant("light", islandsLight, "project-tree-git-colors-light.png")
}
