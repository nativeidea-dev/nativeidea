package workbench

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSettingsFontDropdownPopupStyleAndInteraction(t *testing.T) {
	for _, tc := range []struct {
		name       string
		appearance appearanceSetting
	}{
		{"dark", islandsDark},
		{"light", islandsLight},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := startWelcomeFixture(t, func(w *workbench) {
				w.setAppearance(tc.appearance)
			})
			app.Key("mod+,")
			settings := app.Surface("id:settings.window")
			settings.WaitFor("id:settings.appearance", uiWait)

			assertDropdown := func(anchorID, optionsID string, maxHeight core.Points) {
				t.Helper()
				settings.WaitFor(optionsID, uiWait)
				anchor := settings.Find(anchorID).Bounds()
				popup := settings.Find(optionsID)
				bounds := popup.Bounds()
				if bounds.Size.Width <= 0 || bounds.Size.Height <= 0 {
					t.Fatalf("%s has collapsed bounds: %+v", optionsID, bounds)
				}
				if bounds.Size.Height > maxHeight+1 {
					t.Fatalf("%s height = %v, exceeds max %v (bounds=%+v)", optionsID, bounds.Size.Height, maxHeight, bounds)
				}
				if nsgotest.Target() == "" && bounds.Origin.Y+bounds.Size.Height > 720 {
					t.Fatalf("%s overflows window bottom: %+v", optionsID, bounds)
				}
				if bounds.Origin.Y < anchor.Origin.Y+anchor.Size.Height-1 && bounds.Origin.Y+bounds.Size.Height > anchor.Origin.Y+1 {
					t.Fatalf("%s overlaps anchor %+v: %+v", optionsID, anchor, bounds)
				}
				if popup.Style.Background&0xff != 0xff {
					t.Fatalf("%s background is not opaque: %#08x", optionsID, uint32(popup.Style.Background))
				}
				if popup.Style.BorderColor&0xff == 0 {
					t.Fatalf("%s border color is transparent: %#08x", optionsID, uint32(popup.Style.BorderColor))
				}
				if len(popup.Children) == 0 || len(popup.Children[0].Children) == 0 {
					t.Fatalf("%s has no populated font options", optionsID)
				}
				firstOpt := settings.Find(optionsID + " >> role:option >> nth=0")
				if len(firstOpt.Children) == 0 {
					t.Fatalf("%s first option has no label child", optionsID)
				}
				labelNode := firstOpt.Children[len(firstOpt.Children)-1]
				if labelNode.TextStyle.Color&0xff == 0 {
					t.Fatalf("%s option text color is transparent: %#08x", optionsID, uint32(labelNode.TextStyle.Color))
				}
			}

			// 1. Appearance > Use custom font family & fallback dropdowns.
			const (
				toggle   = "id:settings.appearance.customFont"
				family   = "id:settings.appearance.fontFamily"
				fallback = "id:settings.appearance.fontFallback"
			)
			settings.Press(toggle)
			settings.Focus(family)
			assertDropdown(family, family+".options", 240)
			settings.Press(family + ".options >> role:option Inter")
			settings.WaitForGone(family+".options", uiWait)
			if got := settings.Find(family).Text; got != "Inter" {
				t.Fatalf("appearance font family = %q, want Inter", got)
			}
			// Reopen while already focused using the toggle button, then close with Escape and reopen via Down key.
			settings.Press(family + ".toggle")
			assertDropdown(family, family+".options", 240)
			settings.Key("escape")
			settings.WaitForGone(family+".options", uiWait)
			settings.Key("down")
			assertDropdown(family, family+".options", 240)
			settings.Key("escape")
			settings.WaitForGone(family+".options", uiWait)

			settings.Focus(fallback)
			assertDropdown(fallback, fallback+".options", 240)
			settings.Press(fallback + ".options >> role:option JetBrains Mono")
			settings.WaitForGone(fallback+".options", uiWait)
			if got := settings.Find(fallback).Text; got != "JetBrains Mono" {
				t.Fatalf("appearance fallback font = %q, want JetBrains Mono", got)
			}

			// 2. Editor > Font primary, fallback, and weight dropdowns.
			settings.Clear("id:settings.search")
			settings.Type("id:settings.search", "Font")
			fontItem := "id:settings.sections >> role:treeitem Font"
			settings.WaitFor(fontItem, uiWait)
			settings.Press(fontItem)
			settings.WaitFor("id:settings.editorFont", uiWait)

			const edPrefix = "id:settings.editorFont."
			settings.Focus(edPrefix + "family")
			assertDropdown(edPrefix+"family", edPrefix+"family.options", 240)
			settings.Press(edPrefix + "family.options >> role:option JetBrains Mono")
			settings.WaitForGone(edPrefix+"family.options", uiWait)
			if got := settings.Find(edPrefix + "family").Text; got != "JetBrains Mono" {
				t.Fatalf("editor font family = %q, want JetBrains Mono", got)
			}

			settings.Focus(edPrefix + "fallback")
			assertDropdown(edPrefix+"fallback", edPrefix+"fallback.options", 240)
			settings.Press(edPrefix + "fallback.options >> role:option Inter")
			settings.WaitForGone(edPrefix+"fallback.options", uiWait)
			if got := settings.Find(edPrefix + "fallback").Text; got != "Inter" {
				t.Fatalf("editor fallback font = %q, want Inter", got)
			}

			settings.Press(edPrefix + "mainWeight")
			assertDropdown(edPrefix+"mainWeight", edPrefix+"mainWeight.options", 340)
			settings.Press(edPrefix + "mainWeight.options >> role:option Medium")
			settings.WaitForGone(edPrefix+"mainWeight.options", uiWait)

			// 3. Editor > Color Scheme dropdown.
			settings.Clear("id:settings.search")
			settings.Type("id:settings.search", "Color Scheme")
			schemeItem := `id:settings.sections >> role:treeitem "Color Scheme"`
			settings.WaitFor(schemeItem, uiWait)
			settings.Press(schemeItem)
			settings.WaitFor("id:settings.editorColorScheme.scheme", uiWait)
			settings.Press("id:settings.editorColorScheme.scheme")
			assertDropdown("id:settings.editorColorScheme.scheme", "id:settings.editorColorScheme.scheme.options", 340)
			settings.Key("escape")
			settings.WaitForGone("id:settings.editorColorScheme.scheme.options", uiWait)

			settings.Press("id:settings.cancel")
			waitSettingsWindowClosed(app)
		})
	}
}

func TestSettingsWindowTitleBarAndBackdropLifecycle(t *testing.T) {
	app := startWelcomeFixture(t, nil)
	if app.Exists("id:settings.window.backdrop") {
		t.Fatal("settings backdrop mounted before Settings opened")
	}
	app.Press("id:welcome.appearance")
	app.Press("role:menuitem Settings…")
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.appearance", uiWait)

	cfg := settings.Config()
	if cfg.TitleBar != core.TitleBarHidden || cfg.TitleBarHeight <= 0 {
		t.Fatalf("Settings window did not open with hidden titlebar upfront: TitleBar=%v TitleBarHeight=%v", cfg.TitleBar, cfg.TitleBarHeight)
	}
	app.WaitFor("id:settings.window.backdrop", uiWait)

	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.WaitForGone("id:settings.window.backdrop", uiWait)
}

func TestSettingsWindowOpensFromProjectToolbarMenu(t *testing.T) {
	root := t.TempDir()
	app := startWelcomeFixture(t, func(w *workbench) {
		openTrustedFixture(t, w, root)
	})
	app.WaitFor("id:appearance.menu", uiWait)
	app.Press("id:appearance.menu")
	app.WaitFor("id:toolbar.file.settings", uiWait)
	app.Press("id:toolbar.file.settings")
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.appearance", uiWait)
	if !app.Exists("id:settings.window.backdrop") {
		t.Fatal("settings backdrop missing after opening from toolbar menu")
	}
	// Clicking backdrop keeps Settings open and does not dismiss it.
	app.Press("id:settings.window.backdrop")
	settings.Find("id:settings.appearance")
	// Calling Cmd+, while Settings is already open reuses the existing window.
	id := settings.Config().ID
	app.Key("mod+,")
	if got := app.Surface("id:settings.window").Config().ID; got != id {
		t.Fatalf("Cmd+, replaced existing Settings window: got %d, want %d", got, id)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.WaitForGone("id:settings.window.backdrop", uiWait)
}

// Keep unused nsgotest import check satisfied across build tags.
var _ *nsgotest.App
