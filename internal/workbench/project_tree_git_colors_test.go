package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestProjectTreeGitColorsUnit(t *testing.T) {
	status := &workspace.GitStatus{
		Changes: []workspace.GitChange{
			{Path: "pkg/api/handler.go", Index: ' ', Worktree: 'M'},
			{Path: "pkg/renamed/target.go", Original: "pkg/renamed/old.go", Index: 'R', Worktree: ' '},
			{Path: "pkg/added/service.go", Index: 'A', Worktree: ' '},
			{Path: "pkg/stagedmod/new.go", Index: 'A', Worktree: 'M'},
			{Path: "pkg/untracked/draft.txt", Index: '?', Worktree: '?'},
			{Path: "pkg/untrackeddir/", Index: '?', Worktree: '?'},
			{Path: "pkg/addeddeleted/vanished.go", Index: 'A', Worktree: 'D'},
			{Path: "submod", Index: ' ', Worktree: 'M'},
			{Path: "pkg/conflict/merge.go", Index: 'U', Worktree: 'U'},
			{Path: "pkg/conflict/other.go", Index: ' ', Worktree: 'M'},
			{Path: "pkg/deleted/gone.go", Index: ' ', Worktree: 'D'},
		},
		Ignored: []string{
			"dist/",
			"debug.log",
			"logs/app.log",
		},
	}

	colors := gitProjectTreeColors(status, true)
	cases := []struct {
		id     string
		folder bool
		want   string
	}{
		// Modified file + ancestor folders.
		{filepath.FromSlash("pkg/api/handler.go"), false, "vcsModified"},
		{filepath.FromSlash("pkg/api/"), true, "vcsModified"},
		// Renamed file + ancestor folder.
		{filepath.FromSlash("pkg/renamed/target.go"), false, "vcsModified"},
		{filepath.FromSlash("pkg/renamed/"), true, "vcsModified"},
		// Added file + ancestor folder.
		{filepath.FromSlash("pkg/added/service.go"), false, "vcsAdded"},
		{filepath.FromSlash("pkg/added/"), true, "vcsAdded"},
		// Added + modified file.
		{filepath.FromSlash("pkg/stagedmod/new.go"), false, "vcsAdded"},
		// Untracked file + folder + untracked directory subtree inheritance.
		{filepath.FromSlash("pkg/untracked/draft.txt"), false, "vcsUntracked"},
		{filepath.FromSlash("pkg/untracked/"), true, "vcsUntracked"},
		{filepath.FromSlash("pkg/untrackeddir/"), true, "vcsUntracked"},
		{filepath.FromSlash("pkg/untrackeddir/nested.go"), false, "vcsUntracked"},
		{filepath.FromSlash("pkg/untrackeddir/sub/"), true, "vcsUntracked"},
		{filepath.FromSlash("pkg/untrackeddir/sub/deep.go"), false, "vcsUntracked"},
		// Staged added then deleted from working tree (AD) is uncolored and does not dirty its parent.
		{filepath.FromSlash("pkg/addeddeleted/vanished.go"), false, ""},
		{filepath.FromSlash("pkg/addeddeleted/"), true, ""},
		// Dirty submodule / directory change entry directly colors the folder.
		{filepath.FromSlash("submod/"), true, "vcsModified"},
		// Conflict priority over modified in ancestor folders; project root "." stays uncolored.
		{filepath.FromSlash("pkg/conflict/merge.go"), false, "vcsConflict"},
		{filepath.FromSlash("pkg/conflict/other.go"), false, "vcsModified"},
		{filepath.FromSlash("pkg/conflict/"), true, "vcsConflict"},
		{filepath.FromSlash("pkg/"), true, "vcsConflict"},
		{".", true, ""},
		// Deleted file propagates to parent folder.
		{filepath.FromSlash("pkg/deleted/"), true, "vcsDeleted"},
		// Ignored directory (trailing slash trimmed) + descendants + compacted child dir.
		{filepath.FromSlash("dist/"), true, "vcsIgnored"},
		{filepath.FromSlash("dist/bundle.js"), false, "vcsIgnored"},
		{filepath.FromSlash("dist/assets/"), true, "vcsIgnored"},
		{filepath.FromSlash("dist/assets/logo.svg"), false, "vcsIgnored"},
		// Ignored files do NOT dirty non-ignored parent directories.
		{"debug.log", false, "vcsIgnored"},
		{filepath.FromSlash("logs/app.log"), false, "vcsIgnored"},
		{filepath.FromSlash("logs/"), true, ""},
		// Clean entries & virtual nodes stay uncolored.
		{"README.md", false, ""},
		{externalLibrariesRootID, true, ""},
		{"\x00hint", false, ""},
	}
	for _, tc := range cases {
		if got := colors.colorFor(tc.id, tc.folder); got != tc.want {
			t.Errorf("colorFor(%q, folder=%v) = %q, want %q", tc.id, tc.folder, got, tc.want)
		}
	}

	// Even when highlightDirtyDirs is OFF, ignored dirs and files remain colored.
	noDirty := gitProjectTreeColors(status, false)
	if got := noDirty.colorFor(filepath.FromSlash("pkg/api/"), true); got != "" {
		t.Errorf("dirty dir with highlightDirtyDirs=false = %q, want empty", got)
	}
	if got := noDirty.colorFor(filepath.FromSlash("dist/"), true); got != "vcsIgnored" {
		t.Errorf("ignored dir with highlightDirtyDirs=false = %q, want vcsIgnored", got)
	}
	if got := noDirty.colorFor(filepath.FromSlash("dist/bundle.js"), false); got != "vcsIgnored" {
		t.Errorf("file inside ignored dir = %q, want vcsIgnored", got)
	}
	if got := gitStatusFileColor(status, "/repo", "dist/bundle.js"); got != "vcsIgnored" {
		t.Errorf("gitStatusFileColor(dist/bundle.js) = %q, want vcsIgnored", got)
	}

	// Project root "." must never receive a VCS color under any condition:
	// with or without DirtyDirs, with top-level untracked/ignored folders (e.g. .untrackeddir, .idea),
	// or even if root "." were explicitly present in color maps.
	rootEdgeStatus := &workspace.GitStatus{
		Changes: []workspace.GitChange{
			{Path: ".", Index: '?', Worktree: '?'},
			{Path: "./", Index: '?', Worktree: '?'},
			{Path: ".untrackeddir/", Index: '?', Worktree: '?'},
			{Path: ".untrackeddir/.gitignore", Index: '?', Worktree: '?'},
			{Path: "top_untracked.txt", Index: '?', Worktree: '?'},
		},
		Ignored: []string{".", "./", ".idea/", ".nsgo/", "dist/", "visual/", ".untrackeddir/changelists.json"},
	}
	for _, highlightDirty := range []bool{false, true} {
		edge := gitProjectTreeColors(rootEdgeStatus, highlightDirty)
		for _, rootID := range []string{".", "./", ""} {
			if got := edge.colorFor(rootID, true); got != "" {
				t.Errorf("root %q (highlightDirty=%v) = %q, want empty", rootID, highlightDirty, got)
			}
		}
		if got := edge.colorFor(".untrackeddir/", true); got != "vcsUntracked" {
			t.Errorf(".untrackeddir/ (highlightDirty=%v) = %q, want vcsUntracked", highlightDirty, got)
		}
		if got := edge.colorFor(filepath.FromSlash(".untrackeddir/.gitignore"), false); got != "vcsUntracked" {
			t.Errorf(".untrackeddir/.gitignore (highlightDirty=%v) = %q, want vcsUntracked", highlightDirty, got)
		}
		if got := edge.colorFor("top_untracked.txt", false); got != "vcsUntracked" {
			t.Errorf("top_untracked.txt (highlightDirty=%v) = %q, want vcsUntracked", highlightDirty, got)
		}
		for _, ignoredDir := range []string{".idea/", ".nsgo/", "dist/", "visual/"} {
			if got := edge.colorFor(ignoredDir, true); got != "vcsIgnored" {
				t.Errorf("%s (highlightDirty=%v) = %q, want vcsIgnored", ignoredDir, highlightDirty, got)
			}
		}
	}
	defensive := projectTreeGitColors{
		direct:   map[string]string{".": "vcsUntracked"},
		folders:  map[string]string{".": "vcsConflict"},
		subtrees: map[string]string{".": "vcsIgnored"},
	}
	for _, rootID := range []string{".", "./"} {
		if got := defensive.colorFor(rootID, true); got != "" {
			t.Errorf("defensive root colorFor(%q, true) = %q, want empty", rootID, got)
		}
	}
}

func TestProjectTreeGitPaletteAllBuiltInThemes(t *testing.T) {
	roles := []string{"vcsAdded", "vcsModified", "vcsDeleted", "vcsUntracked", "vcsConflict", "vcsIgnored"}
	for idx, scheme := range []appearanceSetting{islandsLight, islandsDark, highContrast, solarizedLight, solarizedDark} {
		theme, appearance := workbenchTheme(scheme, defaultAccent, false)
		palette := &theme.Light
		if appearance == core.AppearanceDark {
			palette = &theme.Dark
		}
		for _, name := range roles {
			c, ok := palette.Color(name)
			if !ok || c == core.Transparent {
				t.Errorf("theme %d missing VCS color role %q", idx, name)
			}
		}
		mod, _ := palette.Color("vcsModified")
		text, _ := palette.Color("text")
		if mod == text {
			t.Errorf("theme %d vcsModified matches plain text color", idx)
		}
		untracked, _ := palette.Color("vcsUntracked")
		conflict, _ := palette.Color("vcsConflict")
		if untracked == conflict {
			t.Errorf("theme %d vcsUntracked should be distinct from vcsConflict", idx)
		}
		ignored, _ := palette.Color("vcsIgnored")
		if ignored == text {
			t.Errorf("theme %d vcsIgnored should be distinct from plain text", idx)
		}
	}

	// Verify exact Islands Light, Islands Dark, and High Contrast VCS palette tokens.
	wantExact := map[appearanceSetting]map[string]uint32{
		islandsLight: {
			"vcsModified":  0x0033b3,
			"vcsAdded":     0x067d17,
			"vcsDeleted":   0x6c707e,
			"vcsUntracked": 0xb23247,
			"vcsIgnored":   0x8c4f00,
			"vcsConflict":  0xde1b2e,
		},
		islandsDark: {
			"vcsModified":  0x70aeff,
			"vcsAdded":     0x73bd79,
			"vcsDeleted":   0x6f737a,
			"vcsUntracked": 0xe88f89,
			"vcsIgnored":   0xd69a6b,
			"vcsConflict":  0xde6a66,
		},
		highContrast: {
			"vcsModified":  0x92c3ff,
			"vcsAdded":     0x8ed694,
			"vcsDeleted":   0xa5a8ae,
			"vcsUntracked": 0xffaaa5,
			"vcsIgnored":   0xe5b48c,
			"vcsConflict":  0xff8f8a,
		},
	}
	for scheme, expected := range wantExact {
		theme, appearance := workbenchTheme(scheme, defaultAccent, false)
		palette := &theme.Light
		if appearance == core.AppearanceDark {
			palette = &theme.Dark
		}
		for roleName, rgb := range expected {
			got, ok := palette.Color(roleName)
			want := core.RGB(rgb)
			if !ok || got != want {
				t.Errorf("scheme %d role %q = %v, want %v", scheme, roleName, got, want)
			}
		}
	}
}

func setupGitColorsFixtureRepo(t *testing.T, root string) {
	t.Helper()
	initGitFixture(t, root)

	// Base commit.
	writeSearchFixture(t, root, ".gitignore", "dist/\n*.log\n")
	writeSearchFixture(t, root, "README.md", "# Project\n")
	writeSearchFixture(t, root, "go.mod", "module demo\n\ngo 1.27\n")
	writeSearchFixture(t, root, "pkg/api/handler.go", "package api\n\nfunc Handle() string {\n\treturn \"v1\"\n}\n")
	writeSearchFixture(t, root, "pkg/api/router.go", "package api\n\nfunc Route() {}\n")
	writeSearchFixture(t, root, "pkg/clean/util.go", "package clean\n\nfunc Clean() int { return 1 }\n")
	writeSearchFixture(t, root, "conflict/config.go", "package conflict\n\nconst Mode = \"base\"\n")
	writeSearchFixture(t, root, "conflict/helper.go", "package conflict\n\nfunc Help() {}\n")
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial commit")

	// Create a real UU merge conflict on conflict/config.go.
	execGit(t, root, "checkout", "-qb", "feature")
	writeSearchFixture(t, root, "conflict/config.go", "package conflict\n\nconst Mode = \"feature\"\n")
	execGit(t, root, "commit", "-qam", "Feature branch change")
	execGit(t, root, "checkout", "-q", "main")
	writeSearchFixture(t, root, "conflict/config.go", "package conflict\n\nconst Mode = \"main\"\n")
	execGit(t, root, "commit", "-qam", "Main branch change")
	// Merge fails with conflict — run without failing the test.
	if err := runGitAllowConflict(root, "merge", "feature"); err != nil {
		t.Fatalf("unexpected error running merge: %v", err)
	}

	// Modified file under nested folders (pkg/api/handler.go) and inside conflict dir (conflict/helper.go).
	writeSearchFixture(t, root, "pkg/api/handler.go", "package api\n\nfunc Handle() string {\n\treturn \"v2\"\n}\n")
	writeSearchFixture(t, root, "conflict/helper.go", "package conflict\n\nfunc Help() { /* modified */ }\n")

	// Staged new file under nested folder.
	writeSearchFixture(t, root, "added/service.go", "package added\n\nfunc Serve() {}\n")
	execGit(t, root, "add", "added/service.go")

	// Untracked file.
	writeSearchFixture(t, root, "scripts/scratch.sh", "#!/bin/sh\necho hi\n")

	// Ignored directory + nested file + top-level ignored file.
	writeSearchFixture(t, root, "dist/bundle.js", "console.log('built');\n")
	writeSearchFixture(t, root, "debug.log", "2026-12-10 debug\n")
}

func runGitAllowConflict(dir string, args ...string) error {
	_, err := runGitRaw(dir, args...)
	return err
}

func runGitRaw(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, _ := cmd.CombinedOutput()
	return string(out), nil
}

func TestProjectTreeGitStatusColorsAndLiveRefresh(t *testing.T) {
	root := t.TempDir()
	setupGitColorsFixtureRepo(t, root)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setProjectCompactFolders(false)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}),
		nsgotest.Size(1024, 720), nsgotest.PendingAlerts())

	// Expand folders to inspect files and parent folders.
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
	app.WaitFor("id:folder-entries >> text:util.go", uiWait)

	colorFor := func(role string) core.Color {
		return core.RGB(schemeColors[role][0])
	}
	assertTreeColor := func(label, wantRole string) {
		t.Helper()
		want := colorFor(wantRole)
		sel := "id:folder-entries >> text:" + label + " >> nth=0"
		app.WaitUntil(uiWait, func() bool {
			return app.Find(sel).TextStyle.Color == want
		})
	}

	// By default DirtyDirs is OFF: files and ignored folders are colored, while
	// the project root and non-ignored parent folders stay default text color ("strong").
	assertTreeColor(filepath.Base(root), "strong")
	assertTreeColor("handler.go", "vcsModified")
	assertTreeColor("api", "strong")
	assertTreeColor("pkg", "strong")
	assertTreeColor("service.go", "vcsAdded")
	assertTreeColor("added", "strong")
	assertTreeColor("config.go", "vcsConflict")
	assertTreeColor("helper.go", "vcsModified")
	assertTreeColor("conflict", "strong")
	assertTreeColor("scratch.sh", "vcsUntracked")
	assertTreeColor("scripts", "strong")
	assertTreeColor("dist", "vcsIgnored")
	assertTreeColor("bundle.js", "vcsIgnored")
	assertTreeColor("debug.log", "vcsIgnored")
	assertTreeColor("util.go", "strong")
	assertTreeColor("clean", "strong")
	assertTreeColor("README.md", "strong")

	// Live refresh test 1: Edit a clean tracked file and save -> file turns blue automatically;
	// parent folder remains clean when DirtyDirs is off.
	app.DoublePress("id:folder-entries >> text:util.go")
	app.WaitFor("id:document-editor", uiWait)
	app.Post(func() {
		tab := w.active.Get()
		if tab == nil {
			t.Fatalf("expected active editor tab for util.go")
		}
		tab.text = "package clean\n\nfunc Clean() int { return 42 }\n"
		tab.dirty.Set(true)
		w.saveActive()
	})
	assertTreeColor("util.go", "vcsModified")
	assertTreeColor("clean", "strong")

	// Enabling DirtyDirs highlights dirty subfolders while keeping the project root uncolored.
	app.Post(func() {
		_ = w.gitConfirmationPreferences.Update(func(p gitConfirmationPreferences) gitConfirmationPreferences {
			p.Global.DirtyDirs = confirmationOn
			return p
		})
	})
	assertTreeColor("clean", "vcsModified")
	assertTreeColor("api", "vcsModified")
	assertTreeColor("pkg", "vcsModified")
	assertTreeColor("added", "vcsAdded")
	assertTreeColor("conflict", "vcsConflict")
	assertTreeColor("scripts", "vcsUntracked")
	assertTreeColor(filepath.Base(root), "strong")

	// Live refresh test 2: Create a new file via os.WriteFile & refresh via git stage -> transitions cleanly.
	if err := os.WriteFile(filepath.Join(root, "pkg", "clean", "fresh.go"), []byte("package clean\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.Post(func() {
		tree := w.project.Get()
		tree.read(filepath.Join("pkg", "clean"))
		w.refreshGitStatus(tree)
	})
	app.WaitFor("id:folder-entries >> text:fresh.go", uiWait)
	assertTreeColor("fresh.go", "vcsUntracked")

	// Stage fresh.go -> becomes vcsAdded green.
	execGit(t, root, "add", "pkg/clean/fresh.go")
	app.Post(func() { w.refreshGitStatus(w.project.Get()) })
	assertTreeColor("fresh.go", "vcsAdded")
}
