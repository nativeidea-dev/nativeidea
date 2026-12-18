package workbench

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestApplicationMenuPlatformLayout(t *testing.T) {
	cases := []struct {
		name           string
		os             core.OS
		wantFirstMenu  string
		wantFileHasQuit bool
		wantHelpHasAbout bool
		wantReveal     string
	}{
		{"macos", core.OSMacOS, "NativeIDEA", false, true, "Reveal in Finder"},
		{"windows", core.OSWindows, "File", true, true, "Show in Explorer"},
		{"linux", core.OSLinux, "File", true, true, "Show in Files"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var menus []desktop.MenuItem
			var revealLabel string
			nsgotest.Start(t, func(cx *core.Scope) core.Node {
				cx.ProvideStorage(t.Name(), 0)
				cx.Storage().Clear()
				cx.SetLocale("en")
				w := newWorkbench(cx)
				menus = w.applicationMenus(cx)
				revealLabel = revealInFileManagerLabel(cx)
				return w.view()
			}, nsgotest.Environment(core.Environment{OS: tc.os, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 760))

			if len(menus) == 0 || menus[0].Label != tc.wantFirstMenu {
				t.Fatalf("first menu = %q, want %q", menus[0].Label, tc.wantFirstMenu)
			}
			if revealLabel != tc.wantReveal {
				t.Fatalf("revealInFileManagerLabel = %q, want %q", revealLabel, tc.wantReveal)
			}
			var fileMenu, helpMenu desktop.MenuItem
			for _, m := range menus {
				if m.Label == "File" {
					fileMenu = m
				}
				if m.Role == desktop.MenuHelpMenu {
					helpMenu = m
				}
			}
			hasQuit := slices.ContainsFunc(fileMenu.Items, func(i desktop.MenuItem) bool { return i.Role == desktop.MenuQuit })
			if hasQuit != tc.wantFileHasQuit {
				t.Fatalf("File menu has Quit = %v, want %v", hasQuit, tc.wantFileHasQuit)
			}
			hasSettingsInFile := slices.ContainsFunc(fileMenu.Items, func(i desktop.MenuItem) bool { return i.Label == "Settings…" })
			if hasSettingsInFile != tc.wantFileHasQuit {
				t.Fatalf("File menu has Settings = %v, want %v", hasSettingsInFile, tc.wantFileHasQuit)
			}
			hasAboutInHelp := slices.ContainsFunc(helpMenu.Items, func(i desktop.MenuItem) bool { return i.Label == "About NativeIDEA" })
			if hasAboutInHelp != tc.wantHelpHasAbout {
				t.Fatalf("Help menu has About = %v, want %v", hasAboutInHelp, tc.wantHelpHasAbout)
			}
		})
	}
}

func TestEditorFontFoldersWindowsAndLinux(t *testing.T) {
	if got := editorFontFolders("windows", "", "", "", ""); len(got) != 0 {
		t.Fatalf("windows font folders with empty env = %v, want empty", got)
	}
	winFolders := editorFontFolders("windows", "", `C:\Windows`, `C:\Users\dev\AppData\Local`, "")
	if len(winFolders) != 2 {
		t.Fatalf("windows font folders = %v, want 2 entries", winFolders)
	}
	linuxFolders := editorFontFolders("linux", "/home/dev", "", "", "/home/dev/.xdg-data")
	wantXDG := filepath.Join("/home/dev/.xdg-data", "fonts")
	if !slices.Contains(linuxFolders, wantXDG) {
		t.Fatalf("linux font folders %v missing XDG_DATA_HOME fonts dir %q", linuxFolders, wantXDG)
	}
}
