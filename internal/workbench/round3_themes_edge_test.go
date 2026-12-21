package workbench

import (
	"math"
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func relativeLuminance(c core.Color) float64 {
	rgba := uint32(c)
	ch := func(shift uint) float64 {
		v := float64((rgba>>shift)&0xff) / 255.0
		if v <= 0.03928 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(24) + 0.7152*ch(16) + 0.0722*ch(8)
}

func contrastRatio(a, b core.Color) float64 {
	la, lb := relativeLuminance(a), relativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func TestRound3ThemePalettesContrastAndBorders(t *testing.T) {
	cases := []struct {
		name    string
		setting appearanceSetting
		dark    bool
	}{
		{"high_contrast", highContrast, true},
		{"solarized_light", solarizedLight, false},
		{"solarized_dark", solarizedDark, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			theme, _ := workbenchTheme(tc.setting, defaultAccent, false)
			p := theme.Light
			if tc.dark {
				p = theme.Dark
			}

			// Borders must be visibly distinct from background, raised, and popup surfaces.
			for _, roleName := range []string{"line", "border", "popupBorder"} {
				c, ok := p.Color(roleName)
				if !ok {
					t.Fatalf("missing palette role %q", roleName)
				}
				if c == p.Background || c == p.Colors["raised"] {
					t.Fatalf("%s role %q (%#x) matches background/raised (%#x / %#x)", tc.name, roleName, uint32(c), uint32(p.Background), uint32(p.Colors["raised"]))
				}
			}
			if p.Colors["popupBorder"] == p.Colors["popup"] {
				t.Fatalf("%s popupBorder matches popup fill (%#x)", tc.name, uint32(p.Colors["popup"]))
			}

			// Editor selection must be visually distinct from currentLine and editorSurface.
			if p.Colors["editorSelection"] == p.Colors["currentLine"] {
				t.Fatalf("%s editorSelection matches currentLine (%#x)", tc.name, uint32(p.Colors["currentLine"]))
			}
			if p.Colors["editorSelection"] == p.Colors["editorSurface"] {
				t.Fatalf("%s editorSelection matches editorSurface (%#x)", tc.name, uint32(p.Colors["editorSurface"]))
			}

			// Text ramp must preserve clear hierarchy.
			if p.Colors["strong"] == p.TextMuted || p.Text == p.Colors["faint"] {
				t.Fatalf("%s lacks text hierarchy: strong=%#x text=%#x muted=%#x faint=%#x",
					tc.name, uint32(p.Colors["strong"]), uint32(p.Text), uint32(p.TextMuted), uint32(p.Colors["faint"]))
			}

			// Accent button text contrast must meet WCAG AA (4.5:1) or better.
			if ratio := contrastRatio(p.Accent, p.AccentText); ratio < 4.5 {
				t.Fatalf("%s accent/accentText contrast = %.2f, want >= 4.50", tc.name, ratio)
			}

			// NSGo DefaultTheme auxiliary roles must never leak neutral cool-gray / neutral-dark.
			if p.Colors["inset"] != p.Colors["raised"] {
				t.Fatalf("%s inset (%#x) != raised (%#x)", tc.name, uint32(p.Colors["inset"]), uint32(p.Colors["raised"]))
			}
			if p.Colors["muted"] != p.Colors["raised"] {
				t.Fatalf("%s muted (%#x) != raised (%#x)", tc.name, uint32(p.Colors["muted"]), uint32(p.Colors["raised"]))
			}

			if tc.setting == highContrast {
				if p.Colors["islandBorder"] == core.Transparent {
					t.Fatal("high contrast must define a visible islandBorder")
				}
			} else if p.Colors["islandBorder"] != core.Transparent {
				t.Fatalf("%s unexpected islandBorder %#x", tc.name, uint32(p.Colors["islandBorder"]))
			}
		})
	}
}

func TestRound3UntrustedAlreadyOpenDialogButtons(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("zh-Hans")
		w = newWorkbench(cx)
		trust := w.projectTrust.Get()
		if trust.Projects == nil {
			trust.Projects = map[string]bool{}
		}
		trust.Projects[root] = false
		trust.Initialized = true
		_ = w.projectTrust.Set(trust)
		w.openProject(root)
		return w.view()
	}, nsgotest.Size(1120, 740))

	app.WaitFor("id:project-trust.banner", uiWait)
	app.Press("id:project.trust")
	app.WaitFor("id:project-trust.dialog", uiWait)

	if app.Exists("id:project-trust.preview") {
		t.Fatal("redundant preview button should not appear when project is already open in restricted mode")
	}
	app.WaitFor("id:project-trust.cancel >> text:取消", uiWait)

	app.Press("id:project-trust.accept")
	app.WaitForGone("id:project-trust.dialog", uiWait)
	app.WaitForGone("id:project-trust.banner", uiWait)
}

func TestRound3NarrowViewportGitLogCommitSubjectVisible(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/narrow\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")
	initGitFixture(t, root)
	execGit(t, root, "add", ".")
	execGit(t, root, "commit", "-qm", "Initial commit")
	execGit(t, root, "branch", "feature/chrome-audit")
	execGit(t, root, "branch", "audit-branch")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("zh-Hans")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Size(960, 640))

	app.WaitFor("id:git.head", uiWait)
	app.Post(func() { w.runAction(gitToolID) })
	app.WaitFor("id:git-log-commits >> text:Initial commit", uiWait)

	subj := app.Find("id:git-log-commits >> text:Initial commit")
	if subj.Frame.Size.Width < 80 {
		t.Fatalf("narrow 960x640 git log commit subject crushed to width %.1f pt, want >= 80 pt", subj.Frame.Size.Width)
	}
}

func TestRound3SettingsPolishZhHans(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("zh-Hans")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-Hans"}), nsgotest.Size(1200, 760))

	app.WaitFor("id:folder-entries >> text:main.go", uiWait)
	app.Post(func() { w.showSettingsPage(fileTypesSettingsPage) })
	app.WaitUntil(uiWait, func() bool { return w.settings != nil })
	settings := app.Surface("id:settings.window")

	// File Types page must have breadcrumb header.
	settings.WaitFor("id:settings.file-types", uiWait)
	settings.WaitFor("id:settings.file-types >> text:编辑器", uiWait)

	// Subversion executable browse button must say "浏览…" (not "选择查找目录...").
	app.Post(func() { w.showSettingsPage(svnSettingsPage) })
	settings.WaitFor("id:settings.svn.browse >> text:浏览…", uiWait)

	// Remote Development idle timeout must have clean Chinese spacing ("3小时后（默认）").
	app.Post(func() { w.showSettingsPage(remoteDevelopmentSettingsPage) })
	settings.WaitFor("id:settings.remoteDevelopment.idleTimeout >> text:3小时后（默认）", uiWait)

	// Settings Sync shows single auto-sync checkbox and inline Sync Now hint when empty.
	app.Post(func() { w.showSettingsPage(settingsSyncPage) })
	settings.WaitFor("id:settings.sync.syncNow", uiWait)
	settings.WaitFor("id:settings.sync.syncHint", uiWait)
	if settings.Exists("id:settings.sync.statusCard") {
		t.Fatal("removed Settings Sync statusCard should not render")
	}

	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
