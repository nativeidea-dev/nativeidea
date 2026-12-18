package workbench

import "maps"

func init() {
	vsWin := clonePresetMap(keymapPresetBindings[keymapIntelliJWindows])
	maps.Copy(vsWin, map[string][]string{
		"navigate.declaration":      {"f12"},
		"find.usages":               {"shift+f12"},
		"refactor.rename":           {"f2", "ctrl+r ctrl+r"},
		"build.buildProject":        {"ctrl+shift+b"},
		"build.rebuildProject":      {"ctrl+alt+f7"},
		"run.debug":                 {"f5"},
		"debug.resume":              {"f5"},
		"debug.stepOver":            {"f10"},
		"debug.stepInto":            {"f11"},
		"debug.stepOut":             {"shift+f11"},
		"debug.toggleBreakpoint":    {"f9"},
		"run.stop":                  {"shift+f5"},
		"code.commentLine":          {"ctrl+k ctrl+c"},
		"code.reformat":             {"ctrl+k ctrl+d"},
		"code.showIntentions":       {"ctrl+.", "alt+enter"},
		"navigate.gotoLine":         {"ctrl+g"},
		"navigate.gotoFile":         {"ctrl+,", "ctrl+1 ctrl+f"},
		"navigate.gotoClass":        {"ctrl+t"},
		"navigate.gotoSymbol":       {"ctrl+1 ctrl+s"},
		"find.inFile":               {"ctrl+f"},
		"find.replaceInFile":        {"ctrl+h"},
		"find.inPath":               {"ctrl+shift+f"},
		"find.replaceInPath":        {"ctrl+shift+h"},
		"navigate.back":             {"ctrl+-"},
		"navigate.forward":          {"ctrl+shift+-"},
		"code.completion":           {"ctrl+space"},
		"code.parameterInfo":        {"ctrl+shift+space"},
		"code.quickDocumentation":   {"ctrl+k ctrl+i"},
		"code.optimizeImports":      {"ctrl+r ctrl+g"},
		"code.pasteFromHistory":     {"ctrl+shift+v"},
		"editor.closeTab":           {"ctrl+f4"},
		"file.save":                 {"ctrl+shift+s"},
		"document.save":             {"ctrl+s"},
	})

	vsMac := clonePresetMap(keymapPresetBindings[keymapIntelliJMacOS])
	maps.Copy(vsMac, map[string][]string{
		"navigate.declaration":      {"f12", "mod+d"},
		"code.duplicateLine":        {},
		"find.usages":               {"shift+f12"},
		"refactor.rename":           {"mod+r"},
		"debug.rerun":               {},
		"run.rerun":                 {},
		"build.buildProject":        {"mod+b"},
		"run.debug":                 {"f5", "mod+enter"},
		"code.splitLine":            {},
		"debug.resume":              {"f5"},
		"debug.stepOver":            {"f10"},
		"debug.stepInto":            {"f11"},
		"debug.stepOut":             {"shift+f11"},
		"debug.toggleBreakpoint":    {"f9"},
		"run.stop":                  {"shift+f5"},
		"code.commentLine":          {"mod+/"},
		"code.reformat":             {"ctrl+i", "mod+alt+l"},
		"code.showIntentions":       {"alt+enter", "mod+."},
		"code.foldSelection":        {},
		"navigate.gotoLine":         {"mod+l"},
		"navigate.gotoFile":         {"mod+shift+o"},
		"navigate.gotoClass":        {"mod+t"},
		"find.inFile":               {"mod+f"},
		"find.replaceInFile":        {"mod+alt+f"},
		"find.inPath":               {"mod+shift+f"},
		"find.replaceInPath":        {"mod+alt+shift+f"},
		"navigate.back":             {"ctrl+-"},
		"navigate.forward":          {"ctrl+shift+-"},
		"code.completion":           {"ctrl+space"},
		"code.pasteFromHistory":     {"mod+shift+v"},
		"editor.closeTab":           {"mod+w"},
		"file.save":                 {"mod+s"},
	})

	resharperWin := clonePresetMap(vsWin)
	maps.Copy(resharperWin, map[string][]string{
		"navigate.gotoFile":       {"ctrl+shift+t"},
		"navigate.gotoClass":      {"ctrl+t"},
		"navigate.gotoSymbol":     {"alt+shift+t"},
		"navigate.fileStructure":  {"ctrl+f11"},
		"navigate.nextError":      {"alt+pagedown"},
		"navigate.prevError":      {"alt+pageup"},
		"refactor.rename":         {"ctrl+r ctrl+r", "f2"},
		"code.commentLine":        {"ctrl+alt+/"},
		"code.commentBlock":       {"ctrl+shift+/"},
		"code.reformat":           {"ctrl+alt+enter", "ctrl+k ctrl+d"},
		"code.cleanup":            {"ctrl+e ctrl+c"},
		"code.optimizeImports":    {"ctrl+e ctrl+f"},
		"code.rearrange":          {"ctrl+e ctrl+r"},
		"code.showIntentions":     {"alt+enter"},
		"code.quickDocumentation": {"ctrl+shift+f1"},
		"code.extendSelection":    {"ctrl+alt+right"},
		"code.shrinkSelection":    {"ctrl+alt+left"},
		"code.duplicateLine":      {"ctrl+d"},
		"code.deleteLine":         {"ctrl+l"},
		"find.next":               {"f3"},
	})

	resharperMac := clonePresetMap(vsMac)
	maps.Copy(resharperMac, map[string][]string{
		"navigate.declaration":    {"f12", "mod+b"},
		"build.buildProject":      {"mod+f9"},
		"navigate.gotoFile":       {"mod+shift+t"},
		"navigate.gotoClass":      {"mod+t"},
		"navigate.gotoSymbol":     {"alt+shift+t"},
		"navigate.fileStructure":  {"mod+f11"},
		"navigate.nextError":      {"alt+pagedown"},
		"navigate.prevError":      {"alt+pageup"},
		"refactor.rename":         {"mod+r", "shift+f6"},
		"code.commentLine":        {"mod+/"},
		"code.commentBlock":       {"mod+alt+/"},
		"code.reformat":           {"mod+alt+enter", "mod+alt+l"},
		"code.cleanup":            {"mod+alt+c"},
		"code.rearrange":          {"mod+alt+shift+r"},
		"code.showIntentions":     {"alt+enter"},
		"code.quickDocumentation": {"ctrl+q", "f1"},
		"code.extendSelection":    {"alt+up"},
		"code.shrinkSelection":    {"alt+down"},
		"code.duplicateLine":      {"mod+d"},
	})

	keymapPresetBindings[keymapVisualStudioWindows] = vsWin
	keymapPresetBindings[keymapVisualStudioMacOS] = vsMac
	keymapPresetBindings[keymapReSharperWindows] = resharperWin
	keymapPresetBindings[keymapReSharperMacOS] = resharperMac
}

func clonePresetMap(src map[string][]string) map[string][]string {
	dst := make(map[string][]string, len(src))
	for k, v := range src {
		cp := make([]string, len(v))
		copy(cp, v)
		dst[k] = cp
	}
	return dst
}
