package workbench

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/nsgo-dev/nsgo/core"
)

const maxIdeaKeymapBytes = 8 << 20

var errNotIdeaKeymap = errors.New("not an IntelliJ IDEA keymap file")

type importedIdeaKeymap struct {
	Name           string
	Parent         string
	Overrides      map[string][]string
	Applied        int
	UnknownActions []string
	Skipped        int
}

type ideaKeymapXML struct {
	XMLName xml.Name
	Name    string          `xml:"name,attr"`
	Parent  string          `xml:"parent,attr"`
	Actions []ideaActionXML `xml:"action"`
}

type ideaActionXML struct {
	ID      string            `xml:"id,attr"`
	Strokes []ideaShortcutXML `xml:",any"`
}

type ideaShortcutXML struct {
	XMLName         xml.Name
	FirstKeystroke  string `xml:"first-keystroke,attr"`
	SecondKeystroke string `xml:"second-keystroke,attr"`
	Keystroke       string `xml:"keystroke,attr"`
}

func parseIdeaKeymap(data []byte, available map[string]struct{}, macOS bool) (importedIdeaKeymap, error) {
	if len(data) > maxIdeaKeymapBytes {
		return importedIdeaKeymap{}, errors.New("keymap file exceeds 8 MiB")
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var doc ideaKeymapXML
	if err := decoder.Decode(&doc); err != nil || doc.XMLName.Local != "keymap" {
		return importedIdeaKeymap{}, errNotIdeaKeymap
	}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return importedIdeaKeymap{}, errNotIdeaKeymap
		}
		switch value := token.(type) {
		case xml.CharData:
			if strings.TrimSpace(string(value)) == "" {
				continue
			}
		case xml.Comment, xml.ProcInst:
			continue
		}
		return importedIdeaKeymap{}, errNotIdeaKeymap
	}
	parent := ideaKeymapParent(doc.Parent, macOS)
	imported := importedIdeaKeymap{
		Name: strings.TrimSpace(doc.Name), Parent: parent, Overrides: make(map[string][]string),
	}
	if imported.Name == "" {
		imported.Name = "Imported keymap"
	}
	for _, action := range doc.Actions {
		ideaID := strings.TrimSpace(action.ID)
		mappedID, known := ideaKeymapActions[ideaID]
		nativeID := nativeKeymapActionID(mappedID, available)
		if !known || nativeID == "" {
			if ideaID != "" {
				imported.UnknownActions = append(imported.UnknownActions, ideaID)
			}
			continue
		}
		imported.Applied++
		if _, collected := imported.Overrides[nativeID]; !collected {
			imported.Overrides[nativeID] = []string{}
		}
		for _, stroke := range action.Strokes {
			var binding string
			var ok bool
			switch stroke.XMLName.Local {
			case "keyboard-shortcut":
				binding, ok = fromIdeaKeystroke(stroke.FirstKeystroke, macOS)
				if strings.TrimSpace(stroke.SecondKeystroke) != "" {
					second, valid := fromIdeaKeystroke(stroke.SecondKeystroke, macOS)
					if !valid || !ok {
						ok = false
					} else {
						binding += " " + second
					}
				}
			case "mouse-shortcut":
				binding, ok = fromIdeaMouseStroke(stroke.Keystroke, macOS)
			default:
				continue
			}
			if !ok {
				imported.Skipped++
			} else if !slices.Contains(imported.Overrides[nativeID], binding) {
				imported.Overrides[nativeID] = append(imported.Overrides[nativeID], binding)
			}
		}
	}
	for id, bindings := range imported.Overrides {
		defaults, _ := keymapProfileShortcuts(parent, id)
		if slices.EqualFunc(bindings, defaults, func(a, b string) bool {
			return keymapBindingLabel(a, macOS) == keymapBindingLabel(b, macOS)
		}) {
			delete(imported.Overrides, id)
		}
	}
	return imported, nil
}

func readIdeaKeymapFile(file core.File) ([]byte, error) {
	if file.Size > maxIdeaKeymapBytes {
		return nil, errors.New("keymap file exceeds 8 MiB")
	}
	if file.Path != "" {
		info, err := os.Stat(file.Path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("keymap selection is not a regular file")
		}
		if info.Size() > maxIdeaKeymapBytes {
			return nil, errors.New("keymap file exceeds 8 MiB")
		}
	}
	input, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer input.Close()
	data, err := io.ReadAll(io.LimitReader(input, maxIdeaKeymapBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxIdeaKeymapBytes {
		return nil, errors.New("keymap file exceeds 8 MiB")
	}
	return data, nil
}

func ideaKeymapParent(parent string, macOS bool) string {
	name := strings.ToLower(strings.TrimSpace(parent))
	sourceMac := strings.Contains(name, "mac")
	switch {
	case strings.HasPrefix(name, "eclipse"):
		if sourceMac {
			return keymapEclipseMacOS
		}
		return keymapEclipseWindows
	case strings.HasPrefix(name, "vs code"), strings.HasPrefix(name, "vscode"), strings.HasPrefix(name, "visual studio code"):
		if sourceMac {
			return keymapVSCodeMacOS
		}
		return keymapVSCodeWindows
	case sourceMac:
		return keymapIntelliJMacOS
	case name == "$default" || strings.HasPrefix(name, "default for"):
		return keymapIntelliJWindows
	}
	return defaultKeymapProfile(macOS)
}

func nativeKeymapActionID(mappedID string, available map[string]struct{}) string {
	if _, ok := available[mappedID]; ok {
		return mappedID
	}
	for nativeID, sourceID := range keymapActionAliases {
		if sourceID == mappedID {
			if _, ok := available[nativeID]; ok {
				return nativeID
			}
		}
	}
	return ""
}

func fromIdeaKeystroke(stroke string, macOS bool) (string, bool) {
	words := strings.Fields(stroke)
	filtered := words[:0]
	for _, word := range words {
		switch strings.ToLower(word) {
		case "pressed", "released", "typed":
			continue
		default:
			filtered = append(filtered, word)
		}
	}
	if len(filtered) == 0 {
		return "", false
	}
	key := ideaKeyName(filtered[len(filtered)-1], macOS)
	if key == "" {
		return "", false
	}
	modifiers := make(map[string]struct{}, 4)
	for _, word := range filtered[:len(filtered)-1] {
		switch strings.ToLower(word) {
		case "ctrl", "control":
			modifiers["ctrl"] = struct{}{}
		case "meta", "cmd", "command":
			modifiers["meta"] = struct{}{}
		case "alt", "option":
			modifiers["alt"] = struct{}{}
		case "shift":
			modifiers["shift"] = struct{}{}
		default:
			return "", false
		}
	}
	var parts []string
	for _, modifier := range []string{"ctrl", "alt", "shift", "meta"} {
		if _, ok := modifiers[modifier]; ok {
			parts = append(parts, modifier)
		}
	}
	return strings.Join(append(parts, key), "+"), true
}

func ideaKeyName(key string, macOS bool) string {
	key = strings.ToUpper(strings.TrimSpace(key))
	if len(key) == 1 && (key[0] >= 'A' && key[0] <= 'Z' || key[0] >= '0' && key[0] <= '9') {
		return strings.ToLower(key)
	}
	if strings.HasPrefix(key, "F") && len(key) <= 3 {
		last := 24
		if macOS {
			last = 12
		}
		if number, err := strconv.Atoi(key[1:]); err == nil && number >= 1 && number <= last {
			return strings.ToLower(key)
		}
	}
	keys := map[string]string{
		"ENTER": "enter", "ESCAPE": "escape", "TAB": "tab", "SPACE": "space", "BACK_SPACE": "backspace",
		"DELETE": "delete", "INSERT": "insert", "HOME": "home", "END": "end", "PAGE_UP": "pageup", "PAGE_DOWN": "pagedown",
		"UP": "up", "DOWN": "down", "LEFT": "left", "RIGHT": "right", "OPEN_BRACKET": "[", "CLOSE_BRACKET": "]",
		"COMMA": ",", "PERIOD": ".", "SLASH": "/", "BACK_SLASH": "\\", "SEMICOLON": ";", "QUOTE": "'",
		"BACK_QUOTE": "`", "MINUS": "-", "EQUALS": "=",
	}
	return keys[key]
}

func fromIdeaMouseStroke(stroke string, macOS bool) (string, bool) {
	words := strings.Fields(stroke)
	if len(words) == 0 {
		return "", false
	}
	button := strings.ToLower(words[len(words)-1])
	switch button {
	case "button1", "button2", "button4", "button5":
	case "button143":
		button = "wheelup"
	case "button142":
		button = "wheeldown"
	default:
		return "", false
	}
	// Reuse the modifier conversion of keyboard strokes with a known key.
	words[len(words)-1] = "A"
	keyboard, ok := fromIdeaKeystroke(strings.Join(words, " "), macOS)
	if !ok {
		return "", false
	}
	return strings.TrimSuffix(keyboard, "a") + button, true
}

func importedKeymapProfile(settings map[string]string, imported importedIdeaKeymap, builtInNames []string) (map[string]string, string, string) {
	name := strings.TrimSpace(imported.Name)
	if name == "" {
		name = "Imported keymap"
	}
	profiles := keymapCustomProfiles(settings)
	if keymapCustomNameExists(name, profiles, "", builtInNames) {
		base := name + " copy"
		name = base
		for suffix := 2; keymapCustomNameExists(name, profiles, "", builtInNames); suffix++ {
			name = base + " " + strconv.Itoa(suffix)
		}
	}
	id := keymapCustomID(name, profiles)
	profiles[id] = keymapCustomProfile{Name: name, Parent: imported.Parent, Overrides: cloneKeymapBindings(imported.Overrides)}
	next := cloneKeymapSettings(settings)
	storeKeymapCustomProfiles(next, profiles)
	next[keymapProfileSetting] = id
	return next, id, name
}

func cloneKeymapSettings(settings map[string]string) map[string]string {
	next := make(map[string]string, len(settings))
	for key, value := range settings {
		next[key] = value
	}
	return next
}

func cloneKeymapBindings(bindings map[string][]string) map[string][]string {
	cloned := make(map[string][]string, len(bindings))
	for action, shortcuts := range bindings {
		cloned[action] = slices.Clone(shortcuts)
	}
	return cloned
}

type exportedIdeaKeymap struct {
	Name    string              `json:"name"`
	BasedOn string              `json:"basedOn"`
	Actions map[string][]string `json:"actions"`
}

func exportIdeaKeymapJSON(name, basedOn string, actions actionCatalog, settings map[string]string,
	customProfiles map[string]keymapCustomProfile, macOS bool) ([]byte, error) {
	exported := exportedIdeaKeymap{Name: name, BasedOn: basedOn, Actions: make(map[string][]string)}
	for _, action := range actions {
		for _, binding := range action.shortcutsWithProfiles(settings, customProfiles, macOS) {
			exported.Actions[action.id] = append(exported.Actions[action.id], keymapBindingLabel(binding, macOS))
		}
	}
	encoded, err := json.MarshalIndent(exported, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode keymap: %w", err)
	}
	return append(encoded, '\n'), nil
}

func keymapExportFilename(name string) string {
	stem := strings.Map(func(char rune) rune {
		if unicode.IsControl(char) || strings.ContainsRune(`/\\:*?"<>|`, char) {
			return '_'
		}
		return char
	}, strings.TrimSpace(name))
	stem = strings.TrimSpace(strings.TrimRight(stem, "."))
	if stem == "" {
		stem = "keymap"
	}
	return stem + ".json"
}
