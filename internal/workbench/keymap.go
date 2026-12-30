package workbench

import (
	"strings"

	"github.com/nsgo-dev/nsgo/core"
)

func (a workbenchAction) shortcuts(overrides map[string]string, macOS bool) []string {
	return a.shortcutsWithProfiles(overrides, keymapCustomProfiles(overrides), macOS)
}

func (a workbenchAction) shortcutsWithProfiles(overrides map[string]string, customProfiles map[string]keymapCustomProfile, macOS bool) []string {
	profile := selectedKeymapProfileWithCustom(overrides, customProfiles, macOS)
	if custom, ok := customProfiles[profile]; ok {
		if keys, assigned := custom.Overrides[a.id]; assigned {
			return keys
		}
		if source := keymapActionAliases[a.id]; source != "" {
			if keys, assigned := custom.Overrides[source]; assigned {
				return keys
			}
		}
		return a.defaultShortcuts(custom.Parent)
	}
	if key, assigned := overrides[a.id]; assigned {
		return keymapOverrideBindings(key)
	}
	return a.defaultShortcuts(profile)
}

func (a workbenchAction) defaultShortcuts(profile string) []string {
	if keys, assigned := keymapProfileShortcuts(profile, a.id); assigned {
		if a.omitDefaultMiddleClick {
			filtered := make([]string, 0, len(keys))
			for _, key := range keys {
				if key != "button2" {
					filtered = append(filtered, key)
				}
			}
			return filtered
		}
		return keys
	}
	if a.shortcut == "" {
		return a.otherKeys
	}
	return append([]string{a.shortcut}, a.otherKeys...)
}

func (w *workbench) customKeymapProfilesFor(settings map[string]string) map[string]keymapCustomProfile {
	if w.customKeymapProfiles != nil {
		return w.customKeymapProfiles.Get()
	}
	return keymapCustomProfiles(settings)
}

func (w *workbench) primaryShortcut(a workbenchAction) string {
	overrides := w.keymap.Get()
	custom := w.customKeymapProfilesFor(overrides)
	for _, key := range a.shortcutsWithProfiles(overrides, custom, w.cx.Env().OS() == core.OSMacOS) {
		if !isMouseKeymapBinding(key) {
			return key
		}
	}
	return ""
}

func (w *workbench) bindActionKeys(cx *core.Scope, a workbenchAction) {
	if a.mouseSelection {
		return
	}
	for _, key := range a.shortcuts(w.keymap.Get(), cx.Env().OS() == core.OSMacOS) {
		if isMouseKeymapBinding(key) {
			continue
		}
		run := func() { w.runAction(a.id) }
		strokes := strings.Fields(key)
		if len(strokes) > 1 {
			cx.OnKeySequenceWith(strokes, core.KeyOptions{When: a.keyWhen}, run)
			continue
		}
		cx.OnKeyWith(key, core.KeyOptions{When: a.keyWhen}, run)
	}
}

func isTerminalShellControlShortcut(binding string, macOS bool) bool {
	if strings.Contains(binding, " ") {
		return false
	}
	stroke := parseKeymapStroke(binding, macOS)
	// Preserve Ctrl+<key> and Alt+<letter> combinations for interactive shells (bash/zsh/tmux/vim).
	if stroke.modifiers == keymapControl && stroke.key != "" && !strings.HasPrefix(stroke.key, "f") {
		return true
	}
	return false
}

// bindWorkbenchActionKeys binds root workbench shortcuts strictly when keymap
// configuration changes (never on pane/focus/dialog transitions), so component
// scopes such as base.Editor, editor_pane.go, plugin key interceptors,
// Terminal, Find bars, and modal dialogs remain registered after the root scope
// and keep priority.
// Conflicting root actions are grouped by normalized chord and gated
// dynamically at keypress time by active dialog, pane, terminal, and editor
// context.
func (w *workbench) bindWorkbenchActionKeys(cx *core.Scope) {
	macOS := cx.Env().OS() == core.OSMacOS
	settings := w.keymap.Get()
	customProfiles := w.customKeymapProfilesFor(settings)

	type boundGroup struct {
		key        string
		strokes    []string
		when       core.KeyWhen
		editorIDs  []string
		generalIDs []string
	}
	var order []string
	groups := make(map[string]*boundGroup)

	for _, a := range w.actions {
		if a.mouseSelection {
			continue
		}
		switch a.id {
		case findOpenInWindowID, renameEntryID, httpRunID, gitUnshelveSilentlyID, gitToggleAmendID, gitShowMessageHistoryID, duplicateLineActionID,
			gitLogChangesShowDiffID, gitLogCopyCommitSubjectID, gitLogCopyRevisionID, gitLogEditMessageID,
			gitLogGoToChildID, gitLogGoToParentID, gitLogGoToRefID, gitLogNewBranchID,
			gitLogToggleBookmarkID, gitLogToggleBookmarkMnemonicID, gitLogFocusTextFilterID, gitLogRefreshID:
			continue
		case gotoClassID:
			if macOS {
				continue
			}
		}
		for _, key := range a.shortcutsWithProfiles(settings, customProfiles, macOS) {
			if isMouseKeymapBinding(key) {
				continue
			}
			strokes := strings.Fields(key)
			if len(strokes) == 0 {
				continue
			}
			label := keymapBindingLabel(key, macOS)
			if !macOS && a.id == gitOperationsID && label == "Ctrl+V" {
				continue
			}
			g, exists := groups[label]
			if !exists {
				g = &boundGroup{key: key, strokes: strokes, when: a.keyWhen}
				groups[label] = g
				order = append(order, label)
			} else if a.keyWhen == core.KeyAlways || (g.when == core.KeyNotEditing && a.keyWhen == core.KeyAuto) {
				g.when = a.keyWhen
			}
			if a.editorOnly {
				g.editorIDs = append(g.editorIDs, a.id)
			} else {
				g.generalIDs = append(g.generalIDs, a.id)
			}
		}
	}

	for _, label := range order {
		g := groups[label]
		key := g.key
		editorIDs := append([]string(nil), g.editorIDs...)
		generalIDs := append([]string(nil), g.generalIDs...)
		run := func() {
			if w.openDialog.Get() != "" || w.confirming || w.closing.Get() {
				return
			}
			pane := w.pane.Get()
			active := w.active.Get()
			inTerminal := pane == terminalPaneID || (pane == "editor" && active != nil && active.input != nil && active.input.terminal != nil)
			overrideTerminal := inTerminal && w.terminalPreferences.Get().OverrideIDEShortcuts
			inEditorFind := pane == "editor" && active != nil && active.find.focused.Get() != ""
			editorContext := (pane == "" || pane == "editor") && !inTerminal && !inEditorFind

			tryIDs := func(ids []string, allowEditor bool) bool {
				for _, id := range ids {
					if !allowEditor {
						if !(inEditorFind && (id == findInFileID || id == replaceInFileID || id == findNextID || id == findPreviousID)) {
							continue
						}
					}
					if overrideTerminal && id != terminalToolID && isTerminalShellControlShortcut(key, macOS) {
						continue
					}
					if w.runAction(id) {
						return true
					}
				}
				return false
			}
			if editorContext {
				if tryIDs(editorIDs, true) {
					return
				}
				tryIDs(generalIDs, true)
				return
			}
			if inEditorFind && tryIDs(editorIDs, false) {
				return
			}
			tryIDs(generalIDs, true)
		}
		if len(g.strokes) > 1 {
			cx.OnKeySequenceWith(g.strokes, core.KeyOptions{When: g.when}, run)
			continue
		}
		cx.OnKeyWith(g.key, core.KeyOptions{When: g.when}, run)
	}
}

// hasMultiStrokePrefix reports whether any active multi-stroke shortcut in the
// current keymap uses binding as its first stroke.
func (w *workbench) hasMultiStrokePrefix(binding string) bool {
	macOS := w.cx.Env().OS() == core.OSMacOS
	target := keymapBindingLabel(binding, macOS)
	if target == "" {
		return false
	}
	settings := w.keymap.Get()
	customProfiles := w.customKeymapProfilesFor(settings)
	for _, a := range w.actions {
		if a.mouseSelection {
			continue
		}
		for _, key := range a.shortcutsWithProfiles(settings, customProfiles, macOS) {
			if isMouseKeymapBinding(key) {
				continue
			}
			strokes := strings.Fields(key)
			if len(strokes) > 1 && keymapBindingLabel(strokes[0], macOS) == target {
				return true
			}
		}
	}
	return false
}

// hasMappedShortcut reports whether any non-multi-stroke workbench action in
// the active keymap is bound to binding.
func (w *workbench) hasMappedShortcut(binding string) bool {
	macOS := w.cx.Env().OS() == core.OSMacOS
	target := keymapBindingLabel(binding, macOS)
	if target == "" {
		return false
	}
	settings := w.keymap.Get()
	customProfiles := w.customKeymapProfilesFor(settings)
	for _, a := range w.actions {
		if a.mouseSelection {
			continue
		}
		for _, key := range a.shortcutsWithProfiles(settings, customProfiles, macOS) {
			if isMouseKeymapBinding(key) || strings.Contains(key, " ") {
				continue
			}
			if keymapBindingLabel(key, macOS) == target {
				return true
			}
		}
	}
	return false
}

// runEditorMappedShortcut dispatches a chord (such as mod+shift+k) that the
// underlying text editor hardcodes, routing it strictly through the active
// keymap profile and overrides instead of falling through to the hardcoded edit
// command. Editor-scoped actions (e.g. code.deleteLine in VS Code, find.previous
// in Eclipse) take priority before general actions (e.g. vcs.push in IntelliJ).
func (w *workbench) runEditorMappedShortcut(binding string) {
	if w.openDialog.Get() != "" || w.confirming || w.closing.Get() {
		return
	}
	macOS := w.cx.Env().OS() == core.OSMacOS
	target := keymapBindingLabel(binding, macOS)
	if target == "" {
		return
	}
	settings := w.keymap.Get()
	customProfiles := w.customKeymapProfilesFor(settings)
	var editorIDs, generalIDs []string
	for _, a := range w.actions {
		if a.mouseSelection {
			continue
		}
		for _, key := range a.shortcutsWithProfiles(settings, customProfiles, macOS) {
			if isMouseKeymapBinding(key) || strings.Contains(key, " ") {
				continue
			}
			if keymapBindingLabel(key, macOS) != target {
				continue
			}
			if a.editorOnly {
				editorIDs = append(editorIDs, a.id)
			} else {
				generalIDs = append(generalIDs, a.id)
			}
			break
		}
	}
	for _, id := range editorIDs {
		if w.runActionIn(id, "editor") {
			return
		}
	}
	for _, id := range generalIDs {
		if w.runActionIn(id, "editor") {
			return
		}
	}
}
