package workbench

import (
	"slices"
	"testing"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestKeymapTypedShortcutSearch(t *testing.T) {
	bindings := []string{"ctrl+shift+f", "meta+shift+o", "f8", "ctrl+enter"}
	for _, test := range []struct {
		query string
		want  bool
	}{
		{query: "control + shift + f", want: true},
		{query: "ctl shift", want: true},
		{query: "⇧⌘O", want: true},
		{query: "Ctrl+Return", want: true},
		{query: "F8", want: true},
		{query: "ctrl+f"},
		{query: "Ctrl+Alt"},
		{query: "Go to File"},
	} {
		query, ok := parseKeymapShortcutQuery(test.query, true)
		if got := ok && keymapShortcutQueryMatches(bindings, query, true); got != test.want {
			t.Errorf("shortcut search %q = %t, want %t", test.query, got, test.want)
		}
	}
}

func TestKeymapTreeGroupsAndGlyphs(t *testing.T) {
	tr := locales.In("en")
	actions := actionCatalog{
		{id: "editor.sample", label: locales.Messages.KeymapEditorActions},
		{id: "find.inPath", label: func(locales.Messages) string { return "Find in Files" }},
		{id: "toolwindow.hideAll", label: func(locales.Messages) string { return "Hide All Tool Windows" }},
	}
	tree := buildKeymapTree(actions, nil, tr, "", "", true)
	if len(tree) != 2 || tree[0].ID != "group:Main Menu" || tree[1].ID != "group:Editor Actions" {
		t.Fatalf("root groups = %#v", tree)
	}
	menu := tree[0].Children
	if menu[0].ID != "group:Main Menu/Edit" || menu[0].Children[0].ID != "group:Main Menu/Edit/Find" ||
		menu[1].ID != "group:Main Menu/Window" {
		t.Fatalf("menu groups = %#v", menu)
	}
	if got := keymapWordMatch("查找HTTP请求", "http"); !slices.Equal(got, []int{2, 3, 4, 5}) {
		t.Fatalf("Unicode search offsets = %v", got)
	}
	for id, item := range keymapActionMetadata {
		if item.icon != "" && item.icon.SVG(false, 14) == nil {
			t.Errorf("missing action icon for %s", id)
		}
	}
}
