package workbench

import (
	"regexp"
	"slices"
	"strings"
)

type keymapQueryStroke struct {
	modifiers uint8
	key       string
}

const (
	keymapControl uint8 = 1 << iota
	keymapAlt
	keymapShift
	keymapMeta
)

var keymapFunctionQuery = regexp.MustCompile(`^f\d{1,2}$`)

func keymapModifier(name string, macOS bool) uint8 {
	switch strings.ToLower(name) {
	case "ctrl", "control", "ctl", "⌃":
		return keymapControl
	case "alt", "option", "opt", "⌥":
		return keymapAlt
	case "shift", "⇧":
		return keymapShift
	case "meta", "cmd", "command", "super", "win", "⌘":
		return keymapMeta
	case "mod":
		if macOS {
			return keymapMeta
		}
		return keymapControl
	}
	return 0
}

func keymapQueryKey(key string) string {
	key = strings.ToLower(key)
	aliases := map[string]string{
		"esc": "escape", "return": "enter", "↵": "enter", "↩": "enter",
		"del": "delete", "ins": "insert", "pgup": "pageup", "pgdn": "pagedown",
		"↑": "up", "↓": "down", "←": "left", "→": "right",
	}
	if name := aliases[key]; name != "" {
		return name
	}
	return key
}

func parseKeymapShortcutQuery(query string, macOS bool) ([]keymapQueryStroke, bool) {
	for _, glyph := range []string{"⌃", "⌥", "⇧", "⌘"} {
		query = strings.ReplaceAll(query, glyph, " "+glyph+"+")
	}
	query = strings.ReplaceAll(strings.TrimSpace(query), " +", "+")
	query = strings.ReplaceAll(query, "+ ", "+")
	var strokes []keymapQueryStroke
	var pending keymapQueryStroke
	for _, word := range strings.FieldsFunc(query, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		for _, token := range strings.Split(word, "+") {
			if token == "" {
				continue
			}
			if modifier := keymapModifier(token, macOS); modifier != 0 {
				pending.modifiers |= modifier
			} else if pending.key == "" {
				pending.key = keymapQueryKey(token)
			} else {
				return nil, false
			}
		}
		if pending.key != "" {
			strokes = append(strokes, pending)
			pending = keymapQueryStroke{}
		}
	}
	if pending.modifiers != 0 {
		strokes = append(strokes, pending)
	}
	hasModifier := slices.ContainsFunc(strokes, func(stroke keymapQueryStroke) bool { return stroke.modifiers != 0 })
	functionKey := len(strokes) == 1 && keymapFunctionQuery.MatchString(strokes[0].key)
	return strokes, hasModifier || functionKey
}

func keymapShortcutQueryMatches(bindings []string, query []keymapQueryStroke, macOS bool) bool {
	return slices.ContainsFunc(bindings, func(binding string) bool {
		parts := strings.Fields(binding)
		if len(query) > len(parts) {
			return false
		}
		for i, expected := range query {
			actual := parseKeymapStroke(parts[i], macOS)
			if expected.key == "" && i == len(query)-1 {
				if actual.modifiers&expected.modifiers != expected.modifiers {
					return false
				}
			} else if actual != expected {
				return false
			}
		}
		return true
	})
}

func parseKeymapStroke(binding string, macOS bool) keymapQueryStroke {
	parts := strings.Split(strings.TrimSpace(binding), "+")
	stroke := keymapQueryStroke{key: keymapQueryKey(parts[len(parts)-1])}
	for _, part := range parts[:len(parts)-1] {
		stroke.modifiers |= keymapModifier(part, macOS)
	}
	return stroke
}
