package workbench

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

func canonicalKeymapKey(key string) string {
	switch key {
	case "pageup":
		return "PageUp"
	case "pagedown":
		return "PageDown"
	case "wheelup":
		return "WheelUp"
	case "wheeldown":
		return "WheelDown"
	}
	if key == "" {
		return ""
	}
	first, size := utf8.DecodeRuneInString(key)
	return string(unicode.ToUpper(first)) + key[size:]
}

func keymapBindingLabel(binding string, macOS bool) string {
	strokes := strings.Fields(binding)
	if len(strokes) == 0 {
		return ""
	}
	labels := make([]string, len(strokes))
	for i, stroke := range strokes {
		labels[i] = keymapStrokeLabel(stroke, macOS)
	}
	return strings.Join(labels, " ")
}

func keymapStrokeLabel(binding string, macOS bool) string {
	stroke := parseKeymapStroke(binding, macOS)
	var parts []string
	for _, modifier := range []struct {
		mask uint8
		name string
	}{{keymapControl, "Ctrl"}, {keymapAlt, "Alt"}, {keymapShift, "Shift"}, {keymapMeta, "Meta"}} {
		if stroke.modifiers&modifier.mask != 0 {
			parts = append(parts, modifier.name)
		}
	}
	return strings.Join(append(parts, canonicalKeymapKey(stroke.key)), "+")
}

func (a workbenchAction) hasKeymapBinding(settings map[string]string, binding string, macOS bool) bool {
	label := keymapBindingLabel(binding, macOS)
	return slices.ContainsFunc(a.shortcuts(settings, macOS), func(other string) bool {
		return keymapBindingLabel(other, macOS) == label
	})
}

func (a workbenchAction) withKeymapBindings(settings map[string]string, bindings []string, macOS bool) map[string]string {
	profile := selectedKeymapProfile(settings, macOS)
	parent := profile
	if custom, ok := keymapCustomProfiles(settings)[profile]; ok {
		parent = custom.Parent
	}
	var keys, labels []string
	for _, key := range bindings {
		if key == "" {
			continue
		}
		label := keymapBindingLabel(key, macOS)
		if !slices.Contains(labels, label) {
			keys = append(keys, key)
			labels = append(labels, label)
		}
	}
	defaults := a.defaultShortcuts(parent)
	defaultLabels := make([]string, len(defaults))
	for i, key := range defaults {
		defaultLabels[i] = keymapBindingLabel(key, macOS)
	}
	return updateKeymapOverride(settings, profile, a.id, keys, slices.Equal(labels, defaultLabels))
}

func (a workbenchAction) addKeymapBinding(settings map[string]string, binding string, macOS bool) map[string]string {
	keys := append(slices.Clone(a.shortcuts(settings, macOS)), binding)
	return a.withKeymapBindings(settings, keys, macOS)
}

func (a workbenchAction) removeKeymapBinding(settings map[string]string, binding string, macOS bool) map[string]string {
	label := keymapBindingLabel(binding, macOS)
	keys := slices.DeleteFunc(slices.Clone(a.shortcuts(settings, macOS)), func(other string) bool {
		return keymapBindingLabel(other, macOS) == label
	})
	return a.withKeymapBindings(settings, keys, macOS)
}

type keymapConflict struct {
	action  workbenchAction
	binding string
}

func (actions actionCatalog) keymapConflicts(settings map[string]string, action, binding string, macOS bool) []keymapConflict {
	profiles := keymapCustomProfiles(settings)
	label := keymapBindingLabel(binding, macOS)
	var conflicts []keymapConflict
	for _, other := range actions {
		if other.id == action {
			continue
		}
		for _, key := range other.shortcutsWithProfiles(settings, profiles, macOS) {
			if keymapBindingLabel(key, macOS) == label {
				conflicts = append(conflicts, keymapConflict{action: other, binding: key})
			}
		}
	}
	return conflicts
}

func removeKeymapConflicts(settings map[string]string, conflicts []keymapConflict, macOS bool) map[string]string {
	for _, conflict := range conflicts {
		settings = conflict.action.removeKeymapBinding(settings, conflict.binding, macOS)
	}
	return settings
}
