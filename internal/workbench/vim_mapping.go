package workbench

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/vim"
)

const maxVimMappingDepth = 24

type vimKeyBindingEntry struct {
	binding string
	key     string
	mapping vim.Mapping
}

func (w *workbench) vimMappingBindings(mode string) []vimKeyBindingEntry {
	var bindings []vimKeyBindingEntry
	seen := make(map[string]bool)
	for _, mapping := range w.vimRC.Get().Mappings {
		if !mapping.Applies(mode) {
			continue
		}
		keys := strings.Fields(mapping.LHS)
		if len(keys) != 1 {
			continue
		}
		binding, key, conflict, ok := vimMappingKeyBinding(keys[0])
		if !ok || conflict || seen[binding] {
			continue
		}
		seen[binding] = true
		bindings = append(bindings, vimKeyBindingEntry{binding: binding, key: key, mapping: mapping})
	}
	return bindings
}

func (w *workbench) vimMappingSequences(mode string) []vim.Mapping {
	var mappings []vim.Mapping
	for _, mapping := range w.vimRC.Get().Mappings {
		if mapping.Applies(mode) && len(strings.Fields(mapping.LHS)) > 1 {
			mappings = append(mappings, mapping)
		}
	}
	return mappings
}

func (w *workbench) vimMappingFor(mode, key string) (vim.Mapping, bool) {
	key = vimMappingLookupKey(key)
	mappings := w.vimRC.Get().Mappings
	for i := len(mappings) - 1; i >= 0; i-- {
		mapping := mappings[i]
		if mapping.LHS == key && mapping.Applies(mode) {
			return mapping, true
		}
	}
	return vim.Mapping{}, false
}

func (w *workbench) hasVimMapping(mode, key string) bool {
	_, ok := w.vimMappingFor(mode, key)
	return ok
}

func vimMappingLookupKey(key string) string {
	if strings.EqualFold(key, "escape") {
		return "escape"
	}
	lower := strings.ToLower(key)
	if strings.HasPrefix(lower, "ctrl+") {
		return lower
	}
	if strings.HasPrefix(lower, "shift+") && len(lower) == len("shift+")+1 {
		return strings.ToUpper(lower[len("shift+"):])
	}
	return key
}

func vimMappingKeyBinding(key string) (binding, eventKey string, conflict, ok bool) {
	if strings.HasPrefix(key, "ctrl+") {
		name := key[len("ctrl+"):]
		if len(name) == 1 && name[0] >= 'a' && name[0] <= 'z' {
			eventKey = "Ctrl+" + strings.ToUpper(name)
		} else if vimMappingNamedKey(name) || len(name) == 1 && strings.ContainsRune("[]\\`-;/'", rune(name[0])) {
			eventKey = "Ctrl+" + name
		} else {
			return "", "", false, false
		}
		return key, eventKey, vimMappingConflicts(eventKey), true
	}
	if strings.HasPrefix(key, "shift+") {
		name := key[len("shift+"):]
		if vimMappingNamedKey(name) || len(name) == 1 {
			return key, key, vimMappingConflicts(key), true
		}
		return "", "", false, false
	}
	switch key {
	case "escape":
		return "escape", "escape", true, true
	case " ":
		return "space", " ", false, true
	case "enter", "tab", "backspace", "delete", "left", "right", "up", "down":
		return key, key, false, true
	}
	if utf8.RuneCountInString(key) != 1 {
		return "", "", false, false
	}
	char, _ := utf8.DecodeRuneInString(key)
	if char >= 'A' && char <= 'Z' {
		binding = "shift+" + strings.ToLower(key)
		eventKey = key
		if char == 'V' {
			eventKey = "shift+v"
		}
		return binding, eventKey, false, true
	}
	if shifted, ok := vimShiftedBase(char); ok {
		return "shift+" + shifted, key, false, true
	}
	if unicode.IsControl(char) {
		return "", "", false, false
	}
	return key, key, false, true
}

func vimMappingNamedKey(name string) bool {
	switch name {
	case "esc", "escape", "space", "cr", "enter", "return", "tab", "bs", "backspace", "del", "delete", "left", "right", "up", "down":
		return true
	default:
		return false
	}
}

func vimShiftedBase(character rune) (string, bool) {
	base := map[rune]string{
		'!': "1", '@': "2", '#': "3", '$': "4", '%': "5", '^': "6", '&': "7", '*': "8", '(': "9", ')': "0",
		'_': "-", '+': "=", '{': "[", '}': "]", '|': "\\", ':': ";", '"': "'", '<': ",", '>': ".", '?': "/", '~': "`",
	}
	value, ok := base[character]
	return value, ok
}

func vimMappingConflicts(eventKey string) bool {
	for _, conflict := range vim.Conflicts {
		if vim.NormalizeStroke(conflict.Stroke) == vim.NormalizeStroke(eventKey) {
			return true
		}
	}
	return false
}

func vimMappingRuntimeKey(key string) string {
	if len(key) == 1 && key[0] >= 'A' && key[0] <= 'Z' {
		if key == "V" {
			return "shift+v"
		}
	}
	return key
}

func vimMappingConflictStroke(key string) (string, bool) {
	if !strings.HasPrefix(key, "ctrl+") || len(key) != len("ctrl+")+1 {
		return "", false
	}
	return "Ctrl+" + strings.ToUpper(key[len("ctrl+"):]), true
}

func (w *workbench) vimRunMapping(cx *core.Scope, b *buffer, mapping vim.Mapping, depth int) {
	if depth >= maxVimMappingDepth {
		return
	}
	for _, key := range mapping.RHS {
		if b.vimExActive.Get() {
			w.vimMappingExKey(b, key)
			continue
		}
		if b.vimMode.Get() == "insert" {
			switch key {
			case "escape":
				w.vimKeyWithMapping(cx, b, key, depth+1, mapping.Recursive)
			case "enter":
				b.ref.Insert("\n")
			case "tab":
				b.ref.Insert("\t")
			case "left":
				b.ref.Run(editor.MoveLeft)
			case "right":
				b.ref.Run(editor.MoveRight)
			case "up":
				b.ref.Run(editor.MoveUp)
			case "down":
				b.ref.Run(editor.MoveDown)
			case "backspace":
				b.ref.Run(editor.DeleteBackward)
			case "delete":
				b.ref.Run(editor.DeleteForward)
			default:
				if stroke, ok := vimMappingConflictStroke(key); ok {
					w.vimConflictKeyWithMapping(cx, b, stroke, depth+1, mapping.Recursive)
				} else if len(key) == 1 && mapping.Recursive {
					if nested, ok := w.vimMappingFor("insert", key); ok {
						w.vimRunMapping(cx, b, nested, depth+1)
					} else {
						b.ref.Insert(key)
					}
				} else if len(key) == 1 {
					b.ref.Insert(key)
				} else {
					w.vimKeyWithMapping(cx, b, vimMappingRuntimeKey(key), depth+1, mapping.Recursive)
				}
			}
			continue
		}
		if stroke, ok := vimMappingConflictStroke(key); ok {
			w.vimConflictKeyWithMapping(cx, b, stroke, depth+1, mapping.Recursive)
		} else {
			runtimeKey := vimMappingRuntimeKey(key)
			switch runtimeKey {
			case "left":
				runtimeKey = "h"
			case "right":
				runtimeKey = "l"
			case "up":
				runtimeKey = "k"
			case "down":
				runtimeKey = "j"
			case "backspace":
				runtimeKey = "h"
			case "delete":
				runtimeKey = "x"
			case "enter":
				w.vimMoveLines(b, 1)
				continue
			}
			w.vimKeyWithMapping(cx, b, runtimeKey, depth+1, mapping.Recursive)
		}
	}
}

func (w *workbench) vimMappingExKey(b *buffer, key string) {
	switch key {
	case "enter":
		w.vimCommitEx(b)
	case "escape":
		b.vimExActive.Set(false)
		b.vimExError.Set("")
		b.ref.Focus()
	case "backspace":
		text := b.vimExText.Get()
		if text != "" {
			_, size := utf8.DecodeLastRuneInString(text)
			b.vimExText.Set(text[:len(text)-size])
		}
	default:
		if len(key) == 1 {
			b.vimExText.Update(func(text string) string { return text + key })
		}
	}
}

func (w *workbench) vimClipboardUnnamed() bool {
	return w.vimRC.Get().Clipboard.UsesUnnamedRegister()
}

func (w *workbench) vimClipboardRegister(name string) bool {
	if name == "+" || name == "*" {
		return true
	}
	return (name == "" || name == "\"") && w.vimClipboardUnnamed()
}
