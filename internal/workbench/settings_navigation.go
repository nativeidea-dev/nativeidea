package workbench

import (
	"regexp"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

var settingsNavigation = core.NewKey[*settingsHistory]("settings history", nil)
var settingsSearchPattern = core.NewKey[*core.Memo[*regexp.Regexp]]("settings search pattern", nil)
var settingsQueryValue = core.NewKey[func() string]("settings query", nil)
var settingsQuerySetter = core.NewKey[func(string)]("settings query setter", nil)
var settingsBreadcrumbTargets = core.NewKey[func() []string]("settings breadcrumb targets", nil)

func settingsSearchMatches(cx *core.Scope, label string) bool {
	memo := settingsSearchPattern.Use(cx)
	return memo != nil && memo.Get() != nil && memo.Get().MatchString(label)
}

func filterSettingsSections(items []base.TreeItem, matches map[string]bool, query string) []base.TreeItem {
	var filtered []base.TreeItem
	for _, item := range items {
		titleMatches := strings.Contains(strings.ToLower(item.Label), query)
		if !titleMatches {
			item.Children = filterSettingsSections(item.Children, matches, query)
		}
		if titleMatches || matches[item.ID] || len(item.Children) != 0 {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

func settingsContainsPage(items []base.TreeItem, id string) bool {
	return slices.ContainsFunc(items, func(item base.TreeItem) bool {
		return item.ID == id || settingsContainsPage(item.Children, id)
	})
}

func settingsExpandedAncestors(items []base.TreeItem, id string) ([]string, bool) {
	for _, item := range items {
		if item.ID == id {
			return nil, true
		}
		if ancestors, found := settingsExpandedAncestors(item.Children, id); found {
			return append([]string{item.ID}, ancestors...), true
		}
	}
	return nil, false
}

func expandedSettingsSections(items []base.TreeItem) []string {
	var expanded []string
	for _, item := range items {
		if len(item.Children) != 0 {
			expanded = append(expanded, item.ID)
			expanded = append(expanded, expandedSettingsSections(item.Children)...)
		}
	}
	return expanded
}

func settingsQueryPattern(query string) *regexp.Regexp {
	terms := strings.Fields(query)
	if len(terms) == 0 {
		return nil
	}
	for i, term := range terms {
		terms[i] = regexp.QuoteMeta(term)
	}
	words, _ := regexp.Compile("(?i)" + strings.Join(terms, "|"))
	return words
}

func settingsMatchSpans(cx *core.Scope, label string) []core.Span {
	pattern := settingsSearchPattern.Use(cx)
	if pattern == nil || pattern.Get() == nil {
		return []core.Span{{Content: label}}
	}
	highlight := core.Style{Background: role(cx, "warning")().Faded(.28), Color: role(cx, "strong")()}
	var spans []core.Span
	end := 0
	for _, match := range pattern.Get().FindAllStringIndex(label, -1) {
		if start := match[0]; start > end {
			spans = append(spans, core.Span{Content: label[end:start]})
		}
		spans = append(spans, core.Span{Content: label[match[0]:match[1]], Style: highlight})
		end = match[1]
	}
	if end < len(label) {
		spans = append(spans, core.Span{Content: label[end:]})
	}
	return spans
}

type settingsHistory struct {
	pages *core.Signal[[]string]
	index *core.Signal[int]
	show  func(string)
}

func (h *settingsHistory) selectPage(id string) {
	pages, index := h.pages.Get(), h.index.Get()
	if pages[index] == id {
		return
	}
	h.pages.Set(append(slices.Clone(pages[:index+1]), id))
	h.index.Set(index + 1)
	h.show(id)
}

func (h *settingsHistory) controls(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	button := func(id string, label func() string, glyph icons.Name, offset int) base.Button {
		b := iconButton(cx, id, label, glyph, 22, func() {
			index := h.index.Get() + offset
			h.index.Set(index)
			h.show(h.pages.Get()[index])
		})
		b.Disabled = func() bool {
			index := h.index.Get() + offset
			return index < 0 || index >= len(h.pages.Get())
		}
		b.StyleFunc = func() core.Style {
			style := hoverStyle(cx)
			style.Disabled = &core.Style{Color: role(cx, "faint")()}
			return style
		}
		return b
	}
	return core.View{Style: row.Merge(core.Style{FlexShrink: core.NoShrink}), Children: []core.Node{
		button("settings.back", tr.SettingsBack, icons.Left, -1),
		button("settings.forward", tr.SettingsForward, icons.Right, 1),
	}}
}
