package workbench

import (
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

var welcomeTestEnvironment = nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"})

func startWelcomeFixture(t *testing.T, seed func(*workbench)) *nsgotest.App {
	t.Helper()
	options := []nsgotest.Option{nsgotest.Size(1120, 760), nsgotest.PendingAlerts()}
	if nsgotest.Target() == "" {
		options = append(options, welcomeTestEnvironment)
	}
	return nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.SetLocale("en")
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		w := newWorkbench(cx)
		if seed != nil {
			seed(w)
		}
		return w.view()
	}, options...)
}

func TestWelcomeRecentHeaderAndKeyboard(t *testing.T) {
	root := t.TempDir()
	first, second := filepath.Join(root, "Ledger"), filepath.Join(root, "TaskQueue")
	writeSearchFixture(t, first, "main.go", "package ledger\n")
	initGitFixture(t, first)
	execGit(t, first, "add", ".")
	execGit(t, first, "commit", "-qm", "Initial")
	branch := strings.TrimSpace(execGit(t, first, "branch", "--show-current"))
	writeSearchFixture(t, second, "queue.go", "package queue\n")
	app := startWelcomeFixture(t, func(w *workbench) {
		if err := w.recent.Set([]string{first, second}); err != nil {
			panic(err)
		}
	})
	const search = "id:recent.search"
	const open = "id:project.openFolder"
	if got := app.Find("id:welcome-sidebar").Bounds().Size.Width; got != welcomeRecentSidebarWidth(1120) {
		t.Fatalf("recent sidebar width = %v, want %v", got, welcomeRecentSidebarWidth(1120))
	}
	for _, id := range []string{"id:file.newUntitled", "id:file.newProject", open, "id:file.openFile", "id:vcs.clone", "id:welcome.remote"} {
		app.Find("id:welcome-actions >> " + id)
	}
	app.Find("id:welcome-quick-bar >> id:welcome.plugins")
	app.Find("id:welcome-quick-bar >> id:welcome.quickTheme")
	app.Find("id:welcome-quick-bar >> id:welcome.quickKeymap")
	app.WaitFor("label:"+strconv.Quote(first)+" >> text:"+branch, uiWait)

	// Filtering by Git branch matches the repo on that branch.
	app.Type(search, branch)
	app.WaitForGone("label:"+strconv.Quote(second), uiWait)
	app.Find("label:" + strconv.Quote(first))
	app.Clear(search)
	app.WaitFor("label:"+strconv.Quote(second), uiWait)

	app.Resize(440, 620)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:welcome-content").Bounds().Size.Width == 440-welcomeRecentSidebarWidth(440)
	})
	if field := app.Find(search).Bounds(); field.Size.Width <= 64 {
		t.Fatalf("narrow search field = %v", field)
	}
	app.Focus(search)
	app.Key("down")
	if !app.Find("label:" + strconv.Quote(second)).Props.Selected {
		t.Fatal("Down did not select the second project")
	}
	app.Press("id:file.newUntitled")
	app.WaitFor("id:light-edit", uiWait)
	app.Press("id:document.close")
	app.WaitFor(search, uiWait)
	app.Type(search, "taskqueue")
	app.WaitForGone("label:"+strconv.Quote(first), uiWait)
	app.Focus(search)
	app.Submit(search)
	app.WaitFor("id:folder-entries >> text:queue.go", uiWait)
}

func TestWelcomeRemoteDevelopmentOpensRemoteSettings(t *testing.T) {
	app := startWelcomeFixture(t, func(w *workbench) {
		if err := w.settingsInSeparateWindow.Set(false); err != nil {
			panic(err)
		}
	})
	app.Press("id:welcome.remote")
	app.WaitFor("id:settings.dialog", uiWait)
	app.WaitFor("id:tools.remoteDevelopment", uiWait)
	if !app.Find("id:settings.remoteDevelopment.idleTimeout").Props.Disabled {
		t.Fatal("remote connection did not open Remote Development settings with idle timeout disabled outside a remote window")
	}
}

func TestWelcomeProjectAppearance(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses a selected image from the headless host")
	}
	project := t.TempDir()
	picked := filepath.Join(t.TempDir(), "mark.svg")
	writeSearchFixture(t, filepath.Dir(picked), filepath.Base(picked),
		`<svg xmlns="http://www.w3.org/2000/svg" width="32" height="32"><circle cx="16" cy="16" r="12" fill="#955ae0"/></svg>`)
	app := startWelcomeFixture(t, func(w *workbench) {
		if err := w.recent.Set([]string{project}); err != nil {
			panic(err)
		}
	})
	recent := "label:" + strconv.Quote(project)
	app.RightClick(recent)
	app.Press("role:menuitem Change Project Color…")
	app.Type("id:project.color.hex", "#006699")
	app.Key("escape")
	app.RightClick(recent)
	app.Press("role:menuitem Change Project Color…")
	if got := app.Find("id:project.color.hex").Text; got != "#006699" {
		t.Fatalf("reopened project colour = %q", got)
	}
	app.Press("id:project.color.reset")
	app.RightClick(recent)
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Path: picked}} }
	app.Press("role:menuitem Change Project Icon…")
	app.WaitFor(recent+" >> id:project-avatar-icon", uiWait)
	app.Press(recent)
	app.WaitFor("id:project.menu >> id:project-avatar-icon", uiWait)
	app.Press("id:project.menu")
	app.RightClick("id:project-picker.project")
	app.Press("id:project-picker.actions >> role:menuitem Reset Project Icon")
	app.WaitForGone("id:project-avatar-icon", uiWait)
}

func TestWelcomeRecentGroupsAndMissingProject(t *testing.T) {
	root := t.TempDir()
	missing, present := filepath.Join(root, "Missing"), filepath.Join(root, "Present")
	writeSearchFixture(t, present, "main.go", "package main\n")
	var w *workbench
	app := startWelcomeFixture(t, func(wb *workbench) {
		w = wb
		if err := w.recent.Set([]string{missing, present}); err != nil {
			panic(err)
		}
	})
	presentRow, missingRow := "label:"+strconv.Quote(present), "label:"+strconv.Quote(missing)
	app.WaitFor("id:recent.projectActions", uiWait)
	app.RightClick(presentRow)
	app.WaitFor("role:menuitem Move to Group", uiWait)
	app.Press("role:menuitem Move to Group")
	app.WaitFor("role:menuitem New Group…", uiWait)
	app.Press("role:menuitem New Group…")
	app.Type("id:recent.group.name", "Examples")
	app.Press("id:recent.group.apply")
	app.Press("role:option Examples")
	app.WaitForGone(presentRow, uiWait)
	app.Post(func() {
		saved := core.NewPersisted(w.cx, "recentProjectGroups", []recentProjectGroup{}, core.PersistOptions{}).Get()
		if len(saved) != 1 || saved[0].Expanded {
			t.Errorf("stored collapsed group = %+v", saved)
		}
	})
	app.Find("role:option Examples")
	if app.Exists(presentRow) {
		t.Fatal("collapsed group expanded unexpectedly")
	}
	app.RightClick("role:option Examples")
	app.Press("role:menuitem Rename Group…")
	app.Clear("id:recent.group.name")
	app.Type("id:recent.group.name", "Fixtures")
	app.Press("id:recent.group.apply")
	app.Find("role:option Fixtures")
	app.RightClick("role:option Fixtures")
	app.Press("role:menuitem Remove Group")
	app.Find(presentRow)
	app.Press(missingRow)
	app.WaitFor("id:recent.remove.dialog >> text:Project folder not found: Missing", uiWait)
	app.Find("id:recent.remove.dialog >> text:" + strconv.Quote(missing))
	app.Press("role:button Remove from Recent Projects")
	app.WaitForGone("id:recent.remove.dialog", uiWait)
	app.WaitForGone(missingRow, uiWait)
	app.Post(func() {
		saved := core.NewPersisted(w.cx, "recentProjects", []string{}, core.PersistOptions{}).Get()
		if len(saved) != 1 || saved[0] != present {
			t.Errorf("stored recent list = %q", saved)
		}
	})
}

func TestWelcomeRemoveRecentProject(t *testing.T) {
	project := filepath.Join(t.TempDir(), "dj-entity-recognition")
	writeSearchFixture(t, project, "main.go", "package main\n")
	var w *workbench
	app := startWelcomeFixture(t, func(wb *workbench) {
		w = wb
		w.setAppearance(islandsLight)
		w.storeSetting(w.recent.Set([]string{project}))
		w.storeSetting(w.startupProject.Set(project))
	})
	const (
		search  = "id:recent.search"
		dialog  = "id:recent.remove.dialog"
		confirm = "id:recent.remove.confirm"
		cancel  = "id:recent.remove.cancel"
	)
	projectRow := "label:" + strconv.Quote(project)
	app.Focus(search)
	app.Key("shift+f10")
	app.WaitUntil(uiWait, func() bool { return app.Find(`id:recent.actions >> role:menuitem "Open"`).Focused })
	app.Key("end")
	app.Key("enter")
	panel := app.WaitFor(dialog, uiWait).Bounds()
	if panel.Size.Width != 460 || panel.Origin.X != 330 {
		t.Fatalf("dialog bounds = %v in the 1120 pt window", panel)
	}
	app.Find(dialog + " >> text:Remove Recent Project")
	app.Find(dialog + " >> text:Remove 'dj-entity-recognition' from the list of recent projects?")
	app.WaitUntil(uiWait, func() bool { return app.Find(confirm).Focused })
	if color := app.Find(confirm + " >> text:Remove").TextStyle.Color; color != core.RGB(0xffffff) {
		t.Errorf("Remove button text color = %v, want white", color)
	}
	confirmBounds, cancelBounds := app.Find(confirm).Bounds(), app.Find(cancel).Bounds()
	if confirmBounds.Size.Width < 72 || confirmBounds.Size.Height != 28 || confirmBounds.Origin.Y != cancelBounds.Origin.Y ||
		confirmBounds.Origin.X != cancelBounds.Origin.X+cancelBounds.Size.Width+12 {
		t.Fatalf("macOS footer bounds = Cancel %v, Remove %v", cancelBounds, confirmBounds)
	}
	app.PressAt("id:recent.remove.backdrop", core.Point{X: 16, Y: 64})
	app.Find(dialog)
	app.Key("escape")
	app.WaitForGone(dialog, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(search).Focused })
	app.Find(projectRow)

	app.Resize(440, 620)
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:welcome-content").Bounds().Size.Width == 440-welcomeRecentSidebarWidth(440)
	})
	app.Press(projectRow + " >> id:recent.projectActions")
	menu := app.WaitFor("id:recent.actions", uiWait)
	if bounds := menu.Bounds(); bounds.Origin.X < 6 || bounds.Origin.X+bounds.Size.Width > 434 {
		t.Fatalf("project actions menu extends past the 440 pt window: %v", bounds)
	}
	if color := app.Find("role:menuitem Remove from Recent Projects… >> text:Remove from Recent Projects…").TextStyle.Color; color != core.RGB(0xc54e58) {
		t.Fatalf("remove action = %#x, want the light theme danger colour", color)
	}
	app.Press("role:menuitem Remove from Recent Projects…")
	if panel := app.WaitFor(dialog, uiWait).Bounds(); panel.Origin.X != 24 || panel.Size.Width != 392 {
		t.Fatalf("dialog bounds = %v in the 440 pt window", panel)
	}
	app.Press(cancel)
	app.WaitForGone(dialog, uiWait)
	app.Find(projectRow)

	app.Focus(search)
	app.Key("mod+backspace")
	app.WaitFor(dialog, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(confirm).Focused })
	app.Key("enter")
	app.WaitForGone(dialog, uiWait)
	app.WaitForGone(projectRow, uiWait)
	app.Post(func() {
		if got := w.recent.Get(); len(got) != 0 {
			t.Errorf("recent projects = %v, want an empty list", got)
		}
		if got := w.startupProject.Get(); got != "" {
			t.Errorf("startup project = %q, want it cleared", got)
		}
	})
	if _, err := os.Stat(filepath.Join(project, "main.go")); err != nil {
		t.Fatalf("project file after removing the recent entry: %v", err)
	}
}

func TestWelcomeCustomizeAndManage(t *testing.T) {
	app := startWelcomeFixture(t, nil)
	app.Press("id:welcome.appearance")
	app.Press("role:menuitem Settings…")
	app.Surface("id:settings.window").WaitFor("id:settings.appearance", uiWait)
	app.Surface("id:settings.window").Key("escape")
	waitSettingsWindowClosed(app)
	app.Press("id:welcome.customize")
	app.Press("id:appearance.accent.purple")
	if !app.Find("id:appearance.accent.purple").Props.Checked {
		t.Fatal("accent did not become selected")
	}
	app.Press("id:appearance.fontSize")
	app.Press("role:option 16")
	if got := app.Find("id:appearance.fontSize >> text:16").TextStyle.Font.Size; got != 16 {
		t.Fatalf("font size = %v, want 16", got)
	}
	app.Press("id:welcome.reopen")
	app.Press("id:welcome.projects")
	app.Press("id:welcome.customize")
	if app.Find("id:welcome.reopen").Props.Checked {
		t.Fatal("Startup preference reset when returning to Customize")
	}
	app.Press("id:welcome.allSettings")
	app.Surface("id:settings.window").WaitFor("id:settings.appearance", uiWait)
}

func TestWelcomeCustomizePickerLayout(t *testing.T) {
	const (
		font   = "id:appearance.fontSize"
		theme  = "id:appearance.theme"
		keymap = "id:appearance.keymap"
		sync   = "id:appearance.sync"
	)
	var w *workbench
	app := startWelcomeFixture(t, func(wb *workbench) {
		w = wb
		w.cx.SetLocale("zh-Hans")
		w.setAppearance(islandsDark)
	})
	app.Press("id:welcome.customize")
	checkLabel := func(selector string, viewport core.Bounds) {
		t.Helper()
		label := app.Find(selector)
		var width core.Points
		app.Post(func() { width = core.Points(w.cx.MeasureText(label.Text, label.TextStyle.Font).Width) })
		bounds := label.Bounds()
		if bounds.Size.Width+1 < width || bounds.Origin.X < viewport.Origin.X || bounds.Origin.Y < viewport.Origin.Y ||
			bounds.Origin.X+bounds.Size.Width > viewport.Origin.X+viewport.Size.Width ||
			bounds.Origin.Y+bounds.Size.Height > viewport.Origin.Y+viewport.Size.Height {
			t.Errorf("%s clips text of width %.1f: label %v, viewport %v", selector, width, bounds, viewport)
		}
	}
	checkOptions := func(field string, names []string, selected string) {
		t.Helper()
		trigger := app.Find(field).Bounds()
		popup := field + ".options"
		list := app.Find(popup).Bounds()
		if list.Origin.X != trigger.Origin.X || list.Origin.Y != trigger.Origin.Y+trigger.Size.Height+4 || list.Size.Width < trigger.Size.Width {
			t.Errorf("%s options should open below the full trigger: trigger %v, list %v", field, trigger, list)
		}
		for _, name := range names {
			option := popup + " >> role:option " + name
			checkLabel(option+" >> text:"+name, list)
			if got := app.Find(option).Props.Selected; got != (name == selected) {
				t.Errorf("option %s selected = %v", name, got)
			}
		}
	}
	var sizes []string
	for size := 10; size <= 18; size++ {
		sizes = append(sizes, strconv.Itoa(size))
	}
	app.Press(font)
	checkOptions(font, sizes, "13")
	app.Key("escape")
	app.WaitForGone(font+".options", uiWait)
	if !app.Find(font).Focused {
		t.Fatal("Escape did not return focus to the font picker")
	}
	app.Key("down")
	app.WaitFor(font+".options", uiWait)
	app.Key("1")
	app.Key("8")
	app.Key("enter")
	app.WaitForGone(font+".options", uiWait)
	if got := app.Find(font + " >> text:18").TextStyle.Font.Size; got != 18 {
		t.Fatalf("font size from keyboard selection = %v, want 18", got)
	}
	app.Press(sync)
	if !app.Find(theme).Props.Disabled {
		t.Fatal("Sync with OS did not disable the theme picker")
	}
	app.Press(sync)
	app.Press(theme)
	checkOptions(theme, []string{"Islands 浅色", "Islands 深色", "高对比度", "Solarized 浅色", "Solarized 深色"}, "Islands 深色")
	app.Press("id:welcome.customize")
	app.WaitForGone(theme+".options", uiWait)
	app.Resize(440, 620)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:welcome-content").Bounds().Size.Width == 280 })
	page := app.Find("id:welcome-customize-page").Bounds()
	if bounds := app.Find(sync).Bounds(); bounds.Origin.X+bounds.Size.Width > page.Origin.X+page.Size.Width {
		t.Errorf("Sync with OS extends past the narrow page: checkbox %v, page %v", bounds, page)
	}
	checkLabel(keymap+" >> text:macOS", app.Find(keymap).Bounds())
	app.Press(font)
	checkOptions(font, sizes, "18")
}

func TestWelcomeLightEditNewFileAndSave(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("uses a save destination from the headless host")
	}
	app := startWelcomeFixture(t, nil)
	app.Press("id:file.newUntitled")
	editor := "id:document-editor"
	app.WaitFor("id:light-edit", uiWait)
	if got := app.Find("id:document-name").Text; got != "Untitled" {
		t.Fatalf("new tab = %q, want Untitled", got)
	}
	app.Type(editor, "Welcome from LightEdit")
	app.Key("mod+f")
	app.Type("id:editor-find.find", "LightEdit")
	app.Key("escape")
	target := filepath.Join(t.TempDir(), "hello.txt")
	app.SaveFile = func(nsgotest.FileSave) string { return target }
	app.Key("mod+s")
	app.WaitFor("role:tab hello.txt", uiWait)
	diskEquals(t, target, "Welcome from LightEdit")
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:welcome", uiWait)
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Path: target}} }
	app.Press("id:file.openFile")
	app.WaitFor(editor+" >> text:Welcome from LightEdit", uiWait)
	app.Press("id:document.close")
	app.WaitFor("id:welcome", uiWait)
}

func TestWelcomeFileAndFolderDrop(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dropped file.txt")
	if err := os.WriteFile(path, []byte("From a file drop"), 0600); err != nil {
		t.Fatal(err)
	}
	app := startWelcomeFixture(t, nil)
	fileURI := func(path string) string { return (&url.URL{Scheme: "file", Path: path}).String() }
	app.DropFiles("id:welcome", fileURI(path))
	app.WaitFor("id:document-editor >> text:From a file drop", uiWait)
	app.Press("id:document.close")
	app.WaitFor("id:welcome", uiWait)
	app.DropFiles("id:welcome", fileURI(dir))
	app.WaitFor("id:project-trust.accept", uiWait)
	app.Press("id:project-trust.accept")
	app.WaitFor("id:folder-entries >> text:dropped file.txt", uiWait)
}

func TestWelcomeStartupPreference(t *testing.T) {
	project := t.TempDir()
	writeSearchFixture(t, project, "main.go", "package main\n")
	for _, reopen := range []bool{false, true} {
		t.Run(strconv.FormatBool(reopen), func(t *testing.T) {
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				cx.ProvideStorage(t.Name(), 0)
				cx.Storage().Clear()
				if err := core.NewPersisted(cx, "startupProject", "", core.PersistOptions{}).Set(project); err != nil {
					panic(err)
				}
				if err := core.NewPersisted(cx, "reopenLastProject", true, core.PersistOptions{}).Set(reopen); err != nil {
					panic(err)
				}
				if err := core.NewPersisted(cx, "recentProjects", []string{}, core.PersistOptions{}).Set([]string{project}); err != nil {
					panic(err)
				}
				return startupView(cx, cx)
			}, nsgotest.Size(1120, 760), welcomeTestEnvironment)
			if reopen {
				app.WaitFor("id:folder-entries >> text:main.go", uiWait)
			} else {
				app.Find("id:recent.search")
				app.Press("id:welcome.appearance")
				app.Press("role:menuitem Settings…")
				settings := app.Surface("id:settings.window")
				settings.WaitFor("id:settings.appearance", uiWait)
				settings.Press(`role:treeitem "System Settings"`)
				settings.WaitFor("id:settings.system", uiWait)
				if settings.Find("id:settings.system.reopen").Props.Checked {
					t.Fatal("saved startup setting was not loaded")
				}
			}
		})
	}
}

func TestWelcomeAboutDialogDisplaysBrandMark(t *testing.T) {
	app := startWelcomeFixture(t, nil)
	app.Press("id:welcome.appearance")
	app.Press("role:menuitem About NativeIDEA")
	app.WaitFor("id:about.dialog", uiWait)
	logo := app.Find("id:about.logo")
	if b := logo.Bounds(); b.Size.Width < 60 || b.Size.Height < 60 {
		t.Fatalf("about.logo bounds = %v, want at least 60x60", b.Size)
	}
	if got := app.Find("id:about.name").Text; got != "NativeIDEA" {
		t.Fatalf("about.name = %q, want NativeIDEA", got)
	}
	app.Press("id:about.ok")
	app.WaitForGone("id:about.dialog", uiWait)

	// Verify Escape also dismisses the About dialog cleanly.
	app.Press("id:welcome.appearance")
	app.Press("role:menuitem About NativeIDEA")
	app.WaitFor("id:about.dialog", uiWait)
	app.Key("escape")
	app.WaitForGone("id:about.dialog", uiWait)
}

func TestWelcomeNoTaglineAndAboutDialog(t *testing.T) {
	project := filepath.Join(t.TempDir(), "nativeidea")
	writeSearchFixture(t, project, "main.go", "package main\n")
	for _, tc := range []struct {
		locale, aboutItem, tagline string
	}{
		{"en", "About NativeIDEA", "inspired by IntelliJ IDEA"},
		{"zh-Hans", "关于 NativeIDEA", "受 IntelliJ IDEA 启发的开源 IDE"},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			var w *workbench
			app := startWelcomeFixture(t, func(wb *workbench) {
				w = wb
				w.cx.SetLocale(tc.locale)
				w.appVersion = "0.1.0"
			})
			// Empty state must not render the tagline.
			if app.Exists("text:" + strconv.Quote(tc.tagline)) {
				t.Fatalf("empty welcome still renders tagline %q", tc.tagline)
			}
			app.Find("id:welcome-brand >> text:NativeIDEA")
			app.Find("id:welcome-brand >> text:0.1.0")

			// Recent-projects split state must not render the tagline.
			app.Post(func() { w.storeSetting(w.recent.Set([]string{project})) })
			app.WaitFor("id:recent.search", uiWait)
			if app.Exists("text:" + strconv.Quote(tc.tagline)) {
				t.Fatalf("split welcome still renders tagline %q", tc.tagline)
			}
			app.Find("id:welcome-brand >> text:NativeIDEA")
			app.Find("id:welcome-brand >> text:0.1.0")

			// About dialog must not render the tagline.
			app.Press("id:welcome.appearance")
			app.Press("role:menuitem " + strconv.Quote(tc.aboutItem))
			app.WaitFor("id:about.dialog", uiWait)
			if app.Exists("id:about.tagline") || app.Exists("id:about.dialog >> text:"+strconv.Quote(tc.tagline)) {
				t.Fatalf("About dialog still renders tagline %q", tc.tagline)
			}
			if got := app.Find("id:about.name").Text; got != "NativeIDEA" {
				t.Fatalf("about.name = %q, want %q", got, "NativeIDEA")
			}
			if got := app.Find("id:about.version").Text; got != "0.1.0" {
				t.Fatalf("about.version = %q, want %q", got, "0.1.0")
			}
			app.Press("id:about.ok")
			app.WaitForGone("id:about.dialog", uiWait)
		})
	}
}

func TestWelcomeRecentSplitQuickBar(t *testing.T) {
	project := filepath.Join(t.TempDir(), "python-agent")
	writeSearchFixture(t, project, "main.py", "print('hi')\n")
	var w *workbench
	app := startWelcomeFixture(t, func(wb *workbench) {
		w = wb
		w.cx.SetLocale("en")
		w.setAppearance(islandsDark)
		w.storeSetting(w.settingsInSeparateWindow.Set(false))
		w.storeSetting(w.recent.Set([]string{project}))
	})
	app.WaitFor("id:welcome-quick-bar", uiWait)

	// 1. Plugins opens Settings › Plugins cleanly.
	app.Press("id:welcome.plugins")
	app.WaitFor("id:settings.dialog", uiWait)
	app.WaitFor("id:settings.plugins.tab.installed", uiWait)
	app.Press("id:settings.cancel")
	app.WaitForGone("id:settings.dialog", uiWait)

	// 2. Theme dropdown switches theme live.
	app.Find(`id:welcome.quickTheme >> text:"Theme: Islands Dark"`)
	app.Press("id:welcome.quickTheme")
	app.Press(`role:menuitem "Islands Light"`)
	app.WaitFor(`id:welcome.quickTheme >> text:"Theme: Islands Light"`, uiWait)
	if got := app.Find("id:welcome-content").Style.Background; got != core.RGB(0xffffff) {
		t.Fatalf("content fill after switching to Islands Light = %#x, want #ffffff", got)
	}

	// 3. Keymap dropdown switches keymap profile live.
	app.Find(`id:welcome.quickKeymap >> text:"Keymap: IntelliJ (macOS)"`)
	app.Press("id:welcome.quickKeymap")
	app.Press(`role:menuitem "VS Code (macOS)"`)
	app.WaitFor(`id:welcome.quickKeymap >> text:"Keymap: VS Code (macOS)"`, uiWait)
	app.Post(func() {
		if got := selectedKeymapProfile(w.keymap.Get(), true); got != keymapVSCodeMacOS {
			t.Errorf("active keymap profile = %q, want %q", got, keymapVSCodeMacOS)
		}
	})
}
