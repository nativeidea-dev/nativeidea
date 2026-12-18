package workbench

import (
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestMenuBarParityStructureAndLabels(t *testing.T) {
	for _, tc := range []struct {
		locale   string
		os       core.OS
		wantTop  []string
		wantApp  []string
		wantHelp []string
	}{
		{
			locale: "en",
			os:     core.OSMacOS,
			wantTop: []string{
				"NativeIDEA", "File", "Edit", "View", "Navigate", "Code",
				"Refactor", "Build", "Run", "Git", "Tools", "Window", "Help",
			},
			wantApp: []string{
				"About NativeIDEA", "Check for Updates…", "Settings…",
				"Hide NativeIDEA", "Hide Others", "Show All", "Quit NativeIDEA",
			},
			wantHelp: []string{
				"Find Action…", "Keymap Reference", "Show Log in Finder",
				"Check for Updates…", "About NativeIDEA",
			},
		},
		{
			locale: "zh-Hans",
			os:     core.OSMacOS,
			wantTop: []string{
				"NativeIDEA", "文件", "编辑", "视图", "导航", "代码",
				"重构", "构建", "运行", "Git", "工具", "窗口", "帮助",
			},
			wantApp: []string{
				"关于 NativeIDEA", "检查更新…", "设置…",
				"隐藏 NativeIDEA", "隐藏其他", "全部显示", "退出 NativeIDEA",
			},
			wantHelp: []string{
				"查找操作…", "快捷键参考", "在访达中显示日志",
				"检查更新…", "关于 NativeIDEA",
			},
		},
		{
			locale: "en",
			os:     core.OSWindows,
			wantTop: []string{
				"File", "Edit", "View", "Navigate", "Code",
				"Refactor", "Build", "Run", "Git", "Tools", "Window", "Help",
			},
			wantHelp: []string{
				"Find Action…", "Keymap Reference", "Show Log in Explorer",
				"Check for Updates…", "About NativeIDEA",
			},
		},
	} {
		t.Run(tc.locale+"_"+string(tc.os), func(t *testing.T) {
			var menus []desktop.MenuItem
			nsgotest.Start(t, func(cx *core.Scope) core.Node {
				cx.ProvideStorage(t.Name(), 0)
				cx.Storage().Clear()
				cx.SetLocale(tc.locale)
				w := newWorkbench(cx)
				menus = w.applicationMenus(cx)
				return w.view()
			}, nsgotest.Environment(core.Environment{OS: tc.os, Idiom: core.IdiomDesktop, Locale: tc.locale}), nsgotest.Size(1120, 760))

			var gotTop []string
			for _, m := range menus {
				gotTop = append(gotTop, m.Label)
			}
			if !slices.Equal(gotTop, tc.wantTop) {
				t.Fatalf("top-level menus = %q, want %q", gotTop, tc.wantTop)
			}

			// Verify zero lowercase "nativeidea" leaks anywhere in the menu tree,
			// and verify every leaf item has either a Role, a real OnSelect handler, or is explicitly a disabled placeholder (No Recent Projects).
			var walk func(path string, items []desktop.MenuItem)
			walk = func(path string, items []desktop.MenuItem) {
				for _, it := range items {
					if it.Separator {
						continue
					}
					if strings.Contains(it.Label, "nativeidea") {
						t.Errorf("lowercase app name leak at %s > %q", path, it.Label)
					}
					if len(it.Items) > 0 || it.Role == desktop.MenuServices {
						walk(path+" > "+it.Label, it.Items)
						continue
					}
					if it.Role == desktop.MenuRoleNone && it.OnSelect == nil && !it.Disabled {
						t.Errorf("enabled menu item %s > %q has nil OnSelect and no Role", path, it.Label)
					}
				}
			}
			for _, m := range menus {
				walk(m.Label, m.Items)
			}

			if len(tc.wantApp) > 0 {
				var gotApp []string
				hasServices := false
				for _, it := range menus[0].Items {
					if it.Separator {
						continue
					}
					if it.Role == desktop.MenuServices {
						hasServices = true
						continue
					}
					gotApp = append(gotApp, it.Label)
				}
				if !hasServices {
					t.Errorf("macOS app menu missing Services role item")
				}
				if !slices.Equal(gotApp, tc.wantApp) {
					t.Errorf("app menu items = %q, want %q", gotApp, tc.wantApp)
				}
			}

			help := menus[len(menus)-1]
			var gotHelp []string
			for _, it := range help.Items {
				if !it.Separator {
					gotHelp = append(gotHelp, it.Label)
				}
			}
			if !slices.Equal(gotHelp, tc.wantHelp) {
				t.Errorf("help menu items = %q, want %q", gotHelp, tc.wantHelp)
			}
		})
	}
}

func TestMenuBarNewActionsBehavior(t *testing.T) {
	app, _, input := editorFixture(t)
	// Test View > Appearance > Toggle Light/Dark Theme
	beforeBg := app.Find("id:editor-island").Style.Background
	app.ChooseMenu("View", "Appearance", "Toggle Light/Dark Theme")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:editor-island").Style.Background != beforeBg
	})
	app.ChooseMenu("View", "Appearance", "Toggle Light/Dark Theme")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:editor-island").Style.Background == beforeBg
	})

	// Test View > Appearance > Toolbar toggle
	app.ChooseMenu("View", "Appearance", "Toolbar")
	app.WaitFor("id:project-window-title", uiWait)
	app.ChooseMenu("View", "Appearance", "Toolbar")
	app.WaitFor("id:project.menu", uiWait)

	// Test View > Appearance > Status Bar toggle
	app.ChooseMenu("View", "Appearance", "Status Bar")
	app.WaitForGone("id:status-bar", uiWait)
	app.ChooseMenu("View", "Appearance", "Status Bar")
	app.WaitFor("id:status-bar", uiWait)

	// Test Edit > Copy Path & Copy Reference
	app.Focus(input)
	app.ChooseMenu("Edit", "Copy Path")
	app.ChooseMenu("Edit", "Copy Reference")

	// Test Code > Duplicate Line or Selection & Delete Line
	app.ChooseMenu("Code", "Duplicate Line or Selection")
	app.ChooseMenu("Code", "Delete Line")

	// Test Edit > Reverse Lines & Sort Lines
	app.ChooseMenu("Edit", "Reverse Lines")
	app.ChooseMenu("Edit", "Sort Lines")

	// Test Help > Keymap Reference opens Settings > Keymap
	app.ChooseMenu("Help", "Keymap Reference")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 2 })
	settings := app.Surface("index:1")
	settings.WaitFor("id:settings.keymap", uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// Test Tools > SSH Configurations… opens Settings > SSH Configurations
	app.ChooseMenu("Tools", "SSH Configurations…")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 2 })
	settings = app.Surface("index:1")
	settings.WaitFor("id:settings.cancel", uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestWelcomeManageMenuAllItemsWired(t *testing.T) {
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		return Root(cx)
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(960, 640))

	app.WaitFor("id:welcome.appearance", uiWait)
	app.Press("id:welcome.appearance")
	for _, label := range []string{
		"Settings…", "Keymap…", "Install Plugin from Disk…",
		"Keymap Reference", "Show Log in Finder", "Check for Updates…", "About NativeIDEA",
	} {
		item := app.WaitFor(`role:menuitem "`+label+`"`, uiWait)
		if item.Props.Disabled {
			t.Errorf("welcome manage menu item %q is disabled (expected wired handler)", label)
		}
	}
	app.Press(`role:menuitem "Keymap…"`)
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 2 })
	settings := app.Surface("index:1")
	settings.WaitFor("id:settings.keymap", uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func chooseActionByID(t *testing.T, app *nsgotest.App, id string) {
	t.Helper()
	app.Key("mod+shift+a")
	app.WaitFor(actionQuery, uiWait)
	app.Type(actionQuery, id)
	app.Key("Enter")
	app.WaitForGone(actionQuery, uiWait)
}
