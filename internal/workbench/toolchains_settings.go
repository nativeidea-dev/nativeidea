package workbench

import (
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const toolchainsSettingsPage = "build.toolchains"

type toolchainConfig struct {
	Name         string
	Kind         string // "system", "mingw", "visualStudio"
	Environment  string // Toolset (MinGW) or Installation (Visual Studio)
	Architecture string
	CMake        string
	BuildTool    string
	CCompiler    string
	CXXCompiler  string
	Debugger     string
}

func defaultToolchainConfig() toolchainConfig {
	return toolchainConfig{Name: "System", Kind: "system"}
}

func normalizeToolchainConfigs(items []toolchainConfig) []toolchainConfig {
	if len(items) == 0 {
		return []toolchainConfig{defaultToolchainConfig()}
	}
	out := make([]toolchainConfig, len(items))
	for i, item := range items {
		if item.Kind != "system" && item.Kind != "mingw" && item.Kind != "visualStudio" {
			item.Kind = "system"
		}
		out[i] = item
	}
	return out
}

func detectSystemToolchain() toolchainConfig {
	lookup := func(names ...string) string {
		for _, name := range names {
			if p, err := exec.LookPath(name); err == nil {
				return p
			}
		}
		return ""
	}
	return toolchainConfig{
		Name:        "System",
		Kind:        "system",
		CMake:       lookup("cmake"),
		BuildTool:   lookup("ninja", "make"),
		CCompiler:   lookup("clang", "gcc", "cc"),
		CXXCompiler: lookup("clang++", "g++", "c++"),
		Debugger:    lookup("lldb-dap", "lldb", "gdb"),
	}
}

func toolchainsPageSearchTerms(tr locales.Messages) []string {
	en := locales.In("en")
	return []string{
		tr.SettingsToolchains(), en.SettingsToolchains(),
		tr.SettingsToolchainKind(), en.SettingsToolchainKind(),
		tr.SettingsToolchainCMake(), en.SettingsToolchainCMake(),
		tr.SettingsToolchainBuildTool(), en.SettingsToolchainBuildTool(),
		tr.SettingsToolchainCCompiler(), en.SettingsToolchainCCompiler(),
		tr.SettingsToolchainCXXCompiler(), en.SettingsToolchainCXXCompiler(),
		tr.SettingsToolchainDebugger(), en.SettingsToolchainDebugger(),
		"mingw", "msys2", "gcc", "clang", "ninja", "make", "gdb", "lldb", "cmake", "c++",
	}
}

func (w *workbench) applyToolchainsSettings(d *settingsDialog) error {
	next := normalizeToolchainConfigs(d.toolchains.Get())
	if slices.Equal(next, d.savedToolchains) {
		return nil
	}
	if err := w.toolchainsPreferences.Set(next); err != nil {
		return err
	}
	d.savedToolchains = slices.Clone(next)
	d.toolchains.Set(slices.Clone(next))
	return nil
}

func (w *workbench) toolchainsSettingsView(cx *core.Scope, d *settingsDialog) core.Node {
	tr := locales.For(cx)
	const prefix = "settings.toolchains"
	selected := core.NewSignal(cx, 0)
	detecting := core.NewSignal(cx, false)
	items := func() []toolchainConfig { return d.toolchains.Get() }
	current := func() (toolchainConfig, bool) {
		list := items()
		i := selected.Get()
		if i < 0 || i >= len(list) {
			return toolchainConfig{}, false
		}
		return list[i], true
	}
	updateList := func(fn func([]toolchainConfig) []toolchainConfig) {
		d.toolchains.Update(func(list []toolchainConfig) []toolchainConfig {
			return fn(slices.Clone(list))
		})
	}
	change := func(fn func(*toolchainConfig)) {
		updateList(func(list []toolchainConfig) []toolchainConfig {
			if i := selected.Get(); i >= 0 && i < len(list) {
				fn(&list[i])
			}
			return list
		})
	}
	add := iconButton(cx, prefix+".add", tr.AddConfiguration, icons.Plus, 22, func() {
		updateList(func(list []toolchainConfig) []toolchainConfig {
			tc := defaultToolchainConfig()
			tc.Name = tr.SettingsToolchainNumber(strconv.Itoa(len(list) + 1))
			list = append(list, tc)
			selected.Set(len(list) - 1)
			return list
		})
	})
	remove := iconButton(cx, prefix+".remove", tr.RemoveConfiguration, icons.Minus, 22, func() {
		updateList(func(list []toolchainConfig) []toolchainConfig {
			i := selected.Get()
			if i >= 0 && i < len(list) && len(list) > 1 {
				list = slices.Delete(list, i, i+1)
				selected.Set(max(0, min(i, len(list)-1)))
			}
			return list
		})
	})
	remove.Disabled = func() bool { return len(items()) <= 1 }
	copyBtn := iconButton(cx, prefix+".copy", tr.SettingsExternalToolCopy, icons.Copy, 22, func() {
		updateList(func(list []toolchainConfig) []toolchainConfig {
			if i := selected.Get(); i >= 0 && i < len(list) {
				dup := list[i]
				dup.Name = strings.TrimSpace(dup.Name) + " (copy)"
				list = append(list, dup)
				selected.Set(len(list) - 1)
			}
			return list
		})
	})
	copyBtn.Disabled = func() bool { _, ok := current(); return !ok }
	moveUp := iconButton(cx, prefix+".moveUp", tr.SettingsExternalToolMoveUp, icons.Up, 22, func() {
		updateList(func(list []toolchainConfig) []toolchainConfig {
			if i := selected.Get(); i > 0 && i < len(list) {
				list[i-1], list[i] = list[i], list[i-1]
				selected.Set(i - 1)
			}
			return list
		})
	})
	moveUp.Disabled = func() bool { return selected.Get() <= 0 }
	moveDown := iconButton(cx, prefix+".moveDown", tr.SettingsExternalToolMoveDown, icons.Down, 22, func() {
		updateList(func(list []toolchainConfig) []toolchainConfig {
			if i := selected.Get(); i >= 0 && i < len(list)-1 {
				list[i+1], list[i] = list[i], list[i+1]
				selected.Set(i + 1)
			}
			return list
		})
	})
	moveDown.Disabled = func() bool {
		i := selected.Get()
		return i < 0 || i >= len(items())-1
	}
	detectBtn := ui.Button{
		TestID: prefix + ".detect", TextFunc: tr.SettingsToolchainDetect, Variant: ui.ButtonOutline,
		Style: core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 4},
		Disabled: detecting.Get,
		OnPress: func() {
			detecting.Set(true)
			go func() {
				detected := detectSystemToolchain()
				cx.Post(func() {
					detecting.Set(false)
					if w.settings != d {
						return
					}
					change(func(tc *toolchainConfig) {
						if tc.CMake == "" {
							tc.CMake = detected.CMake
						}
						if tc.BuildTool == "" {
							tc.BuildTool = detected.BuildTool
						}
						if tc.CCompiler == "" {
							tc.CCompiler = detected.CCompiler
						}
						if tc.CXXCompiler == "" {
							tc.CXXCompiler = detected.CXXCompiler
						}
						if tc.Debugger == "" {
							tc.Debugger = detected.Debugger
						}
					})
				})
			}()
		},
	}
	listView := core.Dynamic(func(cx *core.Scope) core.Node {
		list := items()
		rows := make([]core.Node, 0, len(list))
		for idx, tc := range list {
			pos, name := idx, tc.Name
			if name == "" {
				name = tr.SettingsToolchainSystem()
			}
			rows = append(rows, core.View{
				TestID: prefix + ".item." + strconv.Itoa(idx), Role: core.RoleOption, Label: name,
				Selected: func() bool { return selected.Get() == pos },
				OnPress:  func(core.PressEvent) { selected.Set(pos) },
				Style:    row.Merge(core.Style{Height: core.Pt(26), Padding: core.Symmetric(0, 8), CornerRadius: 4}),
				StyleFunc: func() core.Style {
					if selected.Get() == pos {
						return core.Style{Background: role(cx, "selection")()}
					}
					return core.Style{Hover: &core.Style{Background: role(cx, "treeHover")()}}
				},
				Children: []core.Node{core.Text{Content: name, MaxLines: 1}},
			})
		}
		return core.View{TestID: prefix + ".list", Role: core.RoleListbox, Style: core.Style{Gap: 2}, Children: rows}
	})
	field := func(id string, label func() string, placeholder func() string, read func(toolchainConfig) string, write func(*toolchainConfig, string)) core.Node {
		return settingsLanguageRow(settingsLabel(cx, settingsLabelWithColon(cx, label)), core.Input{
			TestID: prefix + "." + id, LabelFunc: label, PlaceholderFunc: placeholder,
			Value: func() string {
				tc, ok := current()
				if !ok {
					return ""
				}
				return read(tc)
			},
			Disabled: func() bool { _, ok := current(); return !ok }, NoAutoCorrect: true,
			OnChange:  func(v string) { change(func(tc *toolchainConfig) { write(tc, v) }) },
			Style:     core.Style{Height: core.Pt(28), Padding: core.Symmetric(0, 8), BorderWidth: 1, CornerRadius: 4, FontFamily: codeFont},
			StyleFunc: func() core.Style { return settingsFieldStyle(cx) },
		})
	}
	kinds := []string{"system", "mingw", "visualStudio"}
	kindPicker := settingsLanguageRow(settingsLabel(cx, settingsLabelWithColon(cx, tr.SettingsToolchainKind)),
		w.welcomeSelect(cx, welcomePicker{
			id: prefix + ".kind", label: tr.SettingsToolchainKind, minWidth: 180,
			options: []func() string{
				tr.SettingsToolchainSystem,
				func() string { return "MinGW" },
				func() string { return "Visual Studio" },
			},
			selected: func() int {
				tc, ok := current()
				if !ok {
					return 0
				}
				if idx := slices.Index(kinds, tc.Kind); idx >= 0 {
					return idx
				}
				return 0
			},
			choose: func(idx int) { change(func(tc *toolchainConfig) { tc.Kind = kinds[idx] }) },
		}))
	autoPlaceholder := tr.SettingsDebuggerAutoPlaceholder
	envLabel := func() string {
		if tc, ok := current(); ok && tc.Kind == "mingw" {
			return tr.SettingsToolchainToolset()
		}
		return tr.SettingsToolchainInstallation()
	}
	return settingsPage(cx, prefix, []func() string{tr.SettingsBuildExecutionDeployment, tr.SettingsToolchains},
		settingsSectionTitle(cx, tr.SettingsToolchains),
		core.View{Style: core.Style{Gap: 6, AlignSelf: core.AlignStretch}, Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 4}), Children: []core.Node{add, remove, copyBtn, moveUp, moveDown, detectBtn}},
			listView,
		}},
		settingsSectionTitle(cx, tr.SettingsToolchainSettings),
		field("name", tr.SettingsCMakeName, func() string { return "" },
			func(tc toolchainConfig) string { return tc.Name }, func(tc *toolchainConfig, v string) { tc.Name = v }),
		kindPicker,
		core.Show{When: func() bool { tc, ok := current(); return ok && tc.Kind != "system" }, Then: func(cx *core.Scope) core.Node {
			return core.Group{
				field("environment", envLabel, autoPlaceholder,
					func(tc toolchainConfig) string { return tc.Environment }, func(tc *toolchainConfig, v string) { tc.Environment = v }),
				field("arch", tr.SettingsGoArchitecture, autoPlaceholder,
					func(tc toolchainConfig) string { return tc.Architecture }, func(tc *toolchainConfig, v string) { tc.Architecture = v }),
			}
		}},
		field("cmake", tr.SettingsToolchainCMake, autoPlaceholder,
			func(tc toolchainConfig) string { return tc.CMake }, func(tc *toolchainConfig, v string) { tc.CMake = v }),
		field("buildTool", tr.SettingsToolchainBuildTool, autoPlaceholder,
			func(tc toolchainConfig) string { return tc.BuildTool }, func(tc *toolchainConfig, v string) { tc.BuildTool = v }),
		field("cCompiler", tr.SettingsToolchainCCompiler, autoPlaceholder,
			func(tc toolchainConfig) string { return tc.CCompiler }, func(tc *toolchainConfig, v string) { tc.CCompiler = v }),
		field("cxxCompiler", tr.SettingsToolchainCXXCompiler, autoPlaceholder,
			func(tc toolchainConfig) string { return tc.CXXCompiler }, func(tc *toolchainConfig, v string) { tc.CXXCompiler = v }),
		field("debugger", tr.SettingsToolchainDebugger, autoPlaceholder,
			func(tc toolchainConfig) string { return tc.Debugger }, func(tc *toolchainConfig, v string) { tc.Debugger = v }),
	)
}
