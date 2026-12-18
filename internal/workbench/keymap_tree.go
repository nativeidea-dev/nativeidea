package workbench

import (
	"slices"
	"strings"
	"unicode"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

var keymapRootOrder = []string{"Main Menu", "Editor Actions", "Tool Windows", "Other", "Plugins"}
var keymapMenuOrder = []string{"File", "Edit", "View", "Navigate", "Code", "Refactor", "Run", "Tools", "Git", "Window", "Help"}

func keymapGroupPath(action workbenchAction) []string {
	category := keymapActionMetadata[action.id].category
	if strings.HasPrefix(action.id, externalToolActionPrefix) {
		category = action.menu(locales.In("en"))
	}
	if category == "" && strings.HasPrefix(action.id, "toolwindow.") {
		category = "Tool Windows"
	}
	if strings.HasPrefix(action.id, "terminal.") {
		category = "Terminal"
	}
	if category == "" && action.menu != nil {
		category = action.menu(locales.In("en"))
	}
	if strings.HasPrefix(action.id, "plugin.") {
		if category == "" {
			category = "Other"
		}
		return []string{"Plugins", category}
	}
	switch category {
	case "Find":
		return []string{"Main Menu", "Edit", "Find"}
	case "Bookmarks":
		return []string{"Main Menu", "Navigate", "Bookmarks"}
	case "Folding", "Code Completion":
		return []string{"Main Menu", "Code", category}
	case "Debug":
		return []string{"Main Menu", "Run", "Debugging Actions"}
	case "Test":
		return []string{"Main Menu", "Run", "Testing"}
	case "VCS":
		return []string{"Main Menu", "Git"}
	case "Editor", "Editor Actions":
		return []string{"Editor Actions"}
	case "Tool Windows", "Plugins":
		return []string{category}
	case "Terminal":
		return []string{"Plugins", "Terminal"}
	case "Project View":
		return []string{"Other", "Project View Popup Menu"}
	case "":
		if strings.HasPrefix(action.id, "editor.") {
			return []string{"Editor Actions"}
		}
		return []string{"Other"}
	}
	if slices.Contains(keymapMenuOrder, category) {
		return []string{"Main Menu", category}
	}
	return []string{"Other", category}
}

func keymapGroupLabel(tr locales.Messages, group string) string {
	labels := map[string]func() string{
		"Main Menu": tr.KeymapMainMenu, "Editor Actions": tr.KeymapEditorActions,
		"Tool Windows": tr.ToolWindows, "Other": tr.KeymapOther, "Plugins": tr.WelcomePlugins,
		"File": tr.FileMenu, "Edit": tr.EditMenu, "View": tr.ViewMenu, "Navigate": tr.NavigateMenu,
		"Code": tr.CodeMenu, "Refactor": tr.RefactorMenu, "Run": tr.RunMenu, "Tools": tr.ToolsMenu,
		"Git": tr.Git, "Window": tr.WindowMenu, "Help": tr.HelpMenu, "Find": tr.FindMenu,
		"Bookmarks": tr.Bookmarks, "Terminal": tr.Terminal, "Build": tr.BuildMenu,
		"Debugging Actions": tr.KeymapDebuggingActions, "Testing": tr.KeymapTesting,
		"Folding": tr.KeymapFolding, "Code Completion": tr.KeymapCodeCompletion,
		"Project View Popup Menu": tr.KeymapProjectViewPopup, "Diff": tr.KeymapDiff, "Project": tr.Project,
	}
	if label := labels[group]; label != nil {
		return label()
	}
	return group
}

func (w *workbench) keymapTreeRow(cx *core.Scope, item base.TreeRow, query func() string, modified func(string) bool) core.Node {
	return core.View{Style: row.Merge(core.Style{FlexGrow: 1, Gap: 6}),
		StyleFunc: func() core.Style {
			return core.Style{Padding: core.Edges{Left: 8 + 16*core.Points(item.Entry().Depth)}}
		},
		Children: []core.Node{
			workbenchTreeDisclosure(cx, item, ""),
			core.View{Style: core.Style{Width: core.Pt(14), FlexShrink: core.NoShrink}, Children: []core.Node{
				icons.ViewOf(func() icons.Name {
					entry := item.Entry()
					if entry.Folder {
						return keymapGroupIcon(entry.ID)
					}
					if strings.HasPrefix(entry.ID, externalToolActionPrefix) {
						return icons.Run
					}
					if glyph := keymapActionMetadata[entry.ID].icon; glyph != "" {
						return glyph
					}
					for _, tool := range toolWindows {
						if tool.action == entry.ID {
							return tool.icon
						}
					}
					return ""
				}, 14, role(cx, "textMuted")),
			}},
			core.Text{SpansFunc: func() []core.Span { return keymapLabelSpans(cx, item.Entry().Label, query()) },
				MaxLines: 1, Style: core.Style{FlexGrow: 1, FlexShrink: core.NoShrink}, StyleFunc: func() core.Style {
					entry := item.Entry()
					if entry.Folder {
						return core.Style{Color: role(cx, "strong")()}
					}
					if modified(entry.ID) {
						return core.Style{Color: role(cx, "accent")()}
					}
					return core.Style{}
				}},
		}}
}

func keymapActionPath(tr locales.Messages, action workbenchAction) string {
	path := keymapGroupPath(action)
	for i, part := range path {
		path[i] = keymapGroupLabel(tr, part)
	}
	return strings.Join(path, " › ")
}

func keymapGroupIcon(id string) icons.Name {
	switch id {
	case "group:Main Menu":
		return "expui/general/listFiles"
	case "group:Editor Actions":
		return icons.Edit
	case "group:Tool Windows":
		return "expui/general/layout"
	case "group:Plugins":
		return icons.Plugin
	default:
		return icons.Folder
	}
}

func buildKeymapTree(actions actionCatalog, settings map[string]string, tr locales.Messages, query, shortcut string, macOS bool) []base.TreeItem {
	type group struct {
		item   base.TreeItem
		path   []string
		groups []*group
	}
	root := new(group)
	groups := make(map[string]*group)
	query = strings.TrimSpace(query)
	parsed, typedShortcut := parseKeymapShortcutQuery(query, macOS)
	var profiles map[string]keymapCustomProfile
	needBindings := shortcut != "" || typedShortcut
	if needBindings {
		profiles = keymapCustomProfiles(settings)
	}
	for _, action := range actions {
		var bindings []string
		if shortcut != "" {
			bindings = action.shortcutsWithProfiles(settings, profiles, macOS)
			if !slices.ContainsFunc(bindings, func(binding string) bool {
				return keymapBindingLabel(binding, macOS) == keymapBindingLabel(shortcut, macOS)
			}) {
				continue
			}
		}
		label := action.label(tr)
		if query != "" && !action.matchesKeymapName(label, query) {
			if !typedShortcut {
				continue
			}
			if bindings == nil {
				bindings = action.shortcutsWithProfiles(settings, profiles, macOS)
			}
			if !keymapShortcutQueryMatches(bindings, parsed, macOS) {
				continue
			}
		}
		parent := root
		path := keymapGroupPath(action)
		for depth, name := range path {
			id := "group:" + strings.Join(path[:depth+1], "/")
			child := groups[id]
			if child == nil {
				child = &group{item: base.TreeItem{ID: id, Label: keymapGroupLabel(tr, name)}, path: path[:depth+1]}
				groups[id] = child
				parent.groups = append(parent.groups, child)
			}
			parent = child
		}
		parent.item.Children = append(parent.item.Children, base.TreeItem{ID: action.id, Label: label})
	}
	var sorted func(*group) []base.TreeItem
	sorted = func(parent *group) []base.TreeItem {
		children := parent.item.Children
		slices.SortFunc(children, func(a, b base.TreeItem) int {
			return strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label))
		})
		order := []string(nil)
		if len(parent.path) == 0 {
			order = keymapRootOrder
		} else if slices.Equal(parent.path, []string{"Main Menu"}) {
			order = keymapMenuOrder
		}
		rank := func(group *group) int {
			index := slices.Index(order, group.path[len(group.path)-1])
			if index < 0 {
				return len(order)
			}
			return index
		}
		slices.SortFunc(parent.groups, func(a, b *group) int {
			if diff := rank(a) - rank(b); diff != 0 {
				return diff
			}
			return strings.Compare(strings.ToLower(a.item.Label), strings.ToLower(b.item.Label))
		})
		for _, child := range parent.groups {
			child.item.Children = sorted(child)
			children = append(children, child.item)
		}
		return children
	}
	return sorted(root)
}

func (a workbenchAction) matchesKeymapName(label, query string) bool {
	lower := strings.ToLower(query)
	return keymapWordMatch(label, query) != nil ||
		strings.Contains(strings.ToLower(a.id), lower) ||
		slices.ContainsFunc(a.keywords, func(keyword string) bool {
			return strings.Contains(strings.ToLower(keyword), lower)
		}) ||
		slices.ContainsFunc(keymapActionMetadata[a.id].keywords, func(keyword string) bool {
			return strings.Contains(strings.ToLower(keyword), lower)
		})
}

func (actions actionCatalog) matchesKeymapSearch(tr locales.Messages, query string) bool {
	lower := strings.ToLower(query)
	return slices.ContainsFunc(actions, func(action workbenchAction) bool {
		return strings.Contains(strings.ToLower(action.label(tr)), lower) || slices.ContainsFunc(action.keywords, func(keyword string) bool {
			return strings.Contains(strings.ToLower(keyword), lower)
		})
	})
}

// keymapWordMatch follows the reference's substring and word/camel-hump search.
// Indices are rune indices for the native text spans.
func keymapWordMatch(text, query string) []int {
	label, needle := []rune(text), []rune(strings.ToLower(query))
	if len(needle) == 0 {
		return []int{}
	}
	lower := []rune(strings.ToLower(text))
	for start := 0; start+len(needle) <= len(lower); start++ {
		if slices.Equal(lower[start:start+len(needle)], needle) {
			indices := make([]int, len(needle))
			for i := range indices {
				indices[i] = start + i
			}
			return indices
		}
	}
	var indices []int
	for i, letter := range lower {
		wordStart := i == 0 || strings.ContainsRune(" \t\n_-.\\/:", label[max(0, i-1)]) ||
			unicode.IsUpper(label[i]) && unicode.IsLower(label[max(0, i-1)])
		adjacent := len(indices) > 0 && indices[len(indices)-1] == i-1
		if letter == needle[len(indices)] && (wordStart || adjacent) {
			indices = append(indices, i)
			if len(indices) == len(needle) {
				return indices
			}
		}
	}
	return nil
}

func keymapLabelSpans(cx *core.Scope, label, query string) []core.Span {
	indices := keymapWordMatch(label, strings.TrimSpace(query))
	if len(indices) == 0 {
		return []core.Span{{Content: label}}
	}
	highlight := core.Style{Background: role(cx, "warning")().Faded(.28), Color: role(cx, "strong")()}
	var spans []core.Span
	for i, letter := range []rune(label) {
		span := core.Span{Content: string(letter)}
		if slices.Contains(indices, i) {
			span.Style = highlight
		}
		spans = append(spans, span)
	}
	return spans
}
