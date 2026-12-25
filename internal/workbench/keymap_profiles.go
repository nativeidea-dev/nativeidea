package workbench

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

const (
	keymapProfileSetting        = "\x00keymap-profile"
	keymapCustomProfilesSetting = "\x00keymap-custom-profiles"
)

const (
	keymapIntelliJMacOS       = "intellij-macos"
	keymapIntelliJWindows     = "intellij-windows"
	keymapVSCodeMacOS         = "vscode-macos"
	keymapVSCodeWindows       = "vscode-windows"
	keymapEclipseMacOS        = "eclipse-macos"
	keymapEclipseWindows      = "eclipse-windows"
	keymapVisualStudioMacOS   = "visual-studio-macos"
	keymapVisualStudioWindows = "visual-studio-windows"
	keymapReSharperMacOS      = "resharper-macos"
	keymapReSharperWindows    = "resharper-windows"
	keymapNetBeansMacOS       = "netbeans-macos"
	keymapNetBeansWindows     = "netbeans-windows"
)

type keymapCustomProfile struct {
	Name      string              `json:"name"`
	Parent    string              `json:"parent"`
	Overrides map[string][]string `json:"overrides"`
}

func (profile *keymapCustomProfile) UnmarshalJSON(data []byte) error {
	var raw struct {
		Name      string                     `json:"name"`
		Parent    string                     `json:"parent"`
		Overrides map[string]json.RawMessage `json:"overrides"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	profile.Name, profile.Parent = raw.Name, raw.Parent
	profile.Overrides = make(map[string][]string, len(raw.Overrides))
	for id, encoded := range raw.Overrides {
		var keys []string
		if err := json.Unmarshal(encoded, &keys); err == nil {
			profile.Overrides[id] = keys
			continue
		}
		var key string
		if err := json.Unmarshal(encoded, &key); err != nil {
			return err
		}
		if key == "" {
			profile.Overrides[id] = []string{}
		} else {
			profile.Overrides[id] = []string{key}
		}
	}
	return nil
}

var keymapActionAliases = map[string]string{
	"build.project": "build.buildProject",
	"build.rebuild": "build.rebuildProject",
}

func defaultKeymapProfile(macOS bool) string {
	if macOS {
		return keymapIntelliJMacOS
	}
	return keymapIntelliJWindows
}

func selectedKeymapProfile(settings map[string]string, macOS bool) string {
	return selectedKeymapProfileWithCustom(settings, keymapCustomProfiles(settings), macOS)
}

func selectedKeymapProfileWithCustom(settings map[string]string, customProfiles map[string]keymapCustomProfile, macOS bool) string {
	profile := settings[keymapProfileSetting]
	if knownKeymapProfile(profile) {
		return profile
	}
	if custom, ok := customProfiles[profile]; ok && knownKeymapProfile(custom.Parent) {
		return profile
	}
	return defaultKeymapProfile(macOS)
}

func switchKeymapProfile(settings map[string]string, profile string, actions actionCatalog, macOS bool) map[string]string {
	next := cloneKeymapSettings(settings)
	profiles := keymapCustomProfiles(settings)
	previous := selectedKeymapProfileWithCustom(settings, profiles, macOS)
	if previous == profile {
		return settings
	}
	if profile == defaultKeymapProfile(macOS) {
		delete(next, keymapProfileSetting)
	} else {
		next[keymapProfileSetting] = profile
	}
	_, fromCustom := profiles[previous]
	_, toCustom := profiles[profile]
	if !fromCustom && !toCustom {
		for _, action := range actions {
			if value, modified := settings[action.id]; modified {
				next = action.withKeymapBindings(next, keymapOverrideBindings(value), macOS)
			}
		}
	}
	return next
}

func keymapCustomProfiles(settings map[string]string) map[string]keymapCustomProfile {
	raw := settings[keymapCustomProfilesSetting]
	if raw == "" {
		return map[string]keymapCustomProfile{}
	}
	var profiles map[string]keymapCustomProfile
	if json.Unmarshal([]byte(raw), &profiles) != nil || profiles == nil {
		return map[string]keymapCustomProfile{}
	}
	for id, profile := range profiles {
		if !strings.HasPrefix(id, "custom.") || strings.TrimSpace(profile.Name) == "" || !knownKeymapProfile(profile.Parent) {
			delete(profiles, id)
			continue
		}
		if profile.Overrides == nil {
			profile.Overrides = map[string][]string{}
			profiles[id] = profile
		}
	}
	return profiles
}

func storeKeymapCustomProfiles(settings map[string]string, profiles map[string]keymapCustomProfile) {
	if len(profiles) == 0 {
		delete(settings, keymapCustomProfilesSetting)
		return
	}
	encoded, _ := json.Marshal(profiles)
	settings[keymapCustomProfilesSetting] = string(encoded)
}

func knownKeymapProfile(profile string) bool {
	switch profile {
	case keymapIntelliJMacOS, keymapIntelliJWindows,
		keymapVSCodeMacOS, keymapVSCodeWindows,
		keymapEclipseMacOS, keymapEclipseWindows,
		keymapVisualStudioMacOS, keymapVisualStudioWindows,
		keymapReSharperMacOS, keymapReSharperWindows,
		keymapNetBeansMacOS, keymapNetBeansWindows:
		return true
	default:
		return false
	}
}

func keymapProfileShortcuts(profile, action string) ([]string, bool) {
	// Escape dismisses NSGo overlays before it is available to tool-window actions,
	// so Focus Editor cannot claim it globally without intercepting an anchored popup.
	if action == focusEditorID {
		return nil, false
	}
	shortcuts, ok := keymapPresetBindings[profile]
	if !ok {
		return nil, false
	}
	keys, ok := shortcuts[action]
	if !ok {
		if source := keymapActionAliases[action]; source != "" {
			keys, ok = shortcuts[source]
		}
	}
	if profile == keymapIntelliJMacOS || profile == keymapVSCodeMacOS || profile == keymapEclipseMacOS ||
		profile == keymapVisualStudioMacOS || profile == keymapReSharperMacOS || profile == keymapNetBeansMacOS {
		keys = slices.Clone(keys)
		for i, key := range keys {
			keys[i] = strings.ReplaceAll(key, "mod+", "meta+")
		}
	}
	return keys, ok
}

func duplicateKeymapProfile(settings map[string]string, macOS bool, name string) (map[string]string, string) {
	next := maps.Clone(settings)
	if next == nil {
		next = make(map[string]string)
	}
	profiles := keymapCustomProfiles(next)
	selected := selectedKeymapProfile(next, macOS)
	parent := selected
	overrides := make(map[string][]string)
	if custom, ok := profiles[selected]; ok {
		parent = custom.Parent
		for action, keys := range custom.Overrides {
			overrides[action] = slices.Clone(keys)
		}
	} else {
		for action, shortcut := range next {
			if action != keymapProfileSetting && action != keymapCustomProfilesSetting {
				overrides[action] = keymapOverrideBindings(shortcut)
			}
		}
	}
	id := keymapCustomID(name, profiles)
	profiles[id] = keymapCustomProfile{Name: strings.TrimSpace(name), Parent: parent, Overrides: overrides}
	storeKeymapCustomProfiles(next, profiles)
	next[keymapProfileSetting] = id
	return next, id
}

func renameKeymapProfile(settings map[string]string, id, name string) map[string]string {
	next := maps.Clone(settings)
	profiles := keymapCustomProfiles(next)
	profile, ok := profiles[id]
	if !ok {
		return settings
	}
	profile.Name = strings.TrimSpace(name)
	profiles[id] = profile
	storeKeymapCustomProfiles(next, profiles)
	return next
}

func deleteKeymapProfile(settings map[string]string, id string, macOS bool) map[string]string {
	next := maps.Clone(settings)
	profiles := keymapCustomProfiles(next)
	profile, ok := profiles[id]
	if !ok {
		return settings
	}
	delete(profiles, id)
	storeKeymapCustomProfiles(next, profiles)
	if next[keymapProfileSetting] == id {
		if knownKeymapProfile(profile.Parent) {
			next[keymapProfileSetting] = profile.Parent
		} else {
			delete(next, keymapProfileSetting)
		}
	}
	return next
}

func resetKeymapProfile(settings map[string]string, macOS bool) map[string]string {
	next := maps.Clone(settings)
	selected := selectedKeymapProfile(next, macOS)
	profiles := keymapCustomProfiles(next)
	if custom, ok := profiles[selected]; ok {
		custom.Overrides = map[string][]string{}
		profiles[selected] = custom
		storeKeymapCustomProfiles(next, profiles)
		return next
	}
	for action := range next {
		if action != keymapProfileSetting && action != keymapCustomProfilesSetting {
			delete(next, action)
		}
	}
	return next
}

func updateKeymapOverride(settings map[string]string, profile, action string, shortcuts []string, reset bool) map[string]string {
	next := maps.Clone(settings)
	if next == nil {
		next = make(map[string]string)
	}
	profiles := keymapCustomProfiles(next)
	if custom, ok := profiles[profile]; ok {
		delete(custom.Overrides, keymapActionAliases[action])
		if reset {
			delete(custom.Overrides, action)
		} else {
			custom.Overrides[action] = append([]string{}, shortcuts...)
		}
		profiles[profile] = custom
		storeKeymapCustomProfiles(next, profiles)
		return next
	}
	if reset {
		delete(next, action)
	} else {
		switch len(shortcuts) {
		case 0:
			next[action] = ""
		case 1:
			next[action] = shortcuts[0]
		default:
			encoded, _ := json.Marshal(shortcuts)
			next[action] = string(encoded)
		}
	}
	return next
}

// Root settings keep legacy scalar overrides and encode alternative bindings as a JSON array.
func keymapOverrideBindings(value string) []string {
	if value == "" {
		return []string{}
	}
	var bindings []string
	if strings.HasPrefix(value, "[") && json.Unmarshal([]byte(value), &bindings) == nil {
		return bindings
	}
	return []string{value}
}

func keymapCustomNameExists(name string, profiles map[string]keymapCustomProfile, ownID string, builtInNames []string) bool {
	name = strings.TrimSpace(name)
	for _, builtIn := range builtInNames {
		if name == builtIn {
			return true
		}
	}
	for id, profile := range profiles {
		if id != ownID && name == profile.Name {
			return true
		}
	}
	return false
}

func keymapCustomID(name string, profiles map[string]keymapCustomProfile) string {
	stem := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return unicode.ToLower(r)
		}
		if r == '-' || r == '_' {
			return '-'
		}
		return -1
	}, strings.TrimSpace(name))
	stem = strings.Trim(stem, "-")
	if stem == "" {
		stem = "keymap"
	}
	base := "custom." + stem
	if _, exists := profiles[base]; !exists {
		return base
	}
	for suffix := 2; ; suffix++ {
		id := base + "-" + strconv.Itoa(suffix)
		if _, exists := profiles[id]; !exists {
			return id
		}
	}
}
