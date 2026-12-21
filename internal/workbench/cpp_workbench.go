package workbench

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	cppSwitchHeaderSourceID  = "cpp.switchHeaderSource"
	cmakeReloadID            = "build.cmakeReload"
	cmakeResetCacheID        = "build.cmakeResetCacheReload"
	cppGenerateConstructorID = "cpp.generateConstructor"
	cppGenerateGettersID     = "cpp.generateGettersSetters"
	cppGenerateEqualityID    = "cpp.generateEquality"
	cppGenerateStreamOpID    = "cpp.generateStreamOperator"
	cppNavigateJNIID         = "cpp.navigateJNI"
)

func (w *workbench) cppActions(projectRequired, editableRequired, editorRequired func(locales.Messages) string) actionCatalog {
	cppFileRequired := func(tr locales.Messages) string {
		if reason := editorRequired(tr); reason != "" {
			return reason
		}
		tab := w.active.Get()
		if tab == nil {
			return tr.RequiresFile()
		}
		p := tab.path.Get()
		if !workspace.IsCppHeaderPath(p) && !workspace.IsCppSourcePath(p) {
			return tr.CppRequiresCppFile()
		}
		return ""
	}
	cppEditableRequired := func(tr locales.Messages) string {
		if reason := editableRequired(tr); reason != "" {
			return reason
		}
		return cppFileRequired(tr)
	}
	cmakeActionRequired := func(tr locales.Messages) string {
		if reason := projectRequired(tr); reason != "" {
			return reason
		}
		tree := w.project.Get()
		if !cmakeProjectPresent(tree) {
			return tr.SettingsCMakeNeedsProject()
		}
		if session := tree.executions.build.Get(); session != nil && session.active.Get() {
			return tr.BuildInProgress()
		}
		return ""
	}
	jniRequired := func(tr locales.Messages) string {
		if reason := editorRequired(tr); reason != "" {
			return reason
		}
		tab := w.active.Get()
		if tab == nil {
			return tr.RequiresFile()
		}
		p := tab.path.Get()
		ext := strings.ToLower(filepath.Ext(p))
		if ext != ".java" && !workspace.IsCppHeaderPath(p) && !workspace.IsCppSourcePath(p) {
			return tr.CppRequiresJNIFile()
		}
		return ""
	}

	return actionCatalog{
		{
			id: cppSwitchHeaderSourceID, label: locales.Messages.CppSwitchHeaderSource,
			menu: locales.Messages.NavigateMenu, shortcut: "f10", keyWhen: core.KeyAlways,
			editorOnly: true, reason: cppFileRequired,
			keywords: []string{"header", "source", "cpp", "c++", "switch", "h", "hpp"},
			run:      w.switchCppHeaderSource,
		},
		{
			id: cmakeReloadID, label: locales.Messages.CmakeReloadProject,
			menu: locales.Messages.BuildMenu, reason: cmakeActionRequired,
			keywords: []string{"cmake", "reload", "compile_commands", "presets"},
			run:      func() { w.reloadCMakeProject(false) },
		},
		{
			id: cmakeResetCacheID, label: locales.Messages.CmakeResetCacheAndReload,
			menu: locales.Messages.BuildMenu, reason: cmakeActionRequired,
			keywords: []string{"cmake", "reset", "cache", "reload", "clean"},
			run:      func() { w.reloadCMakeProject(true) },
		},
		{
			id: cppGenerateConstructorID, label: locales.Messages.CppGenerateConstructor,
			menu: locales.Messages.CodeMenu, editorOnly: true, reason: cppEditableRequired,
			keywords: []string{"cpp", "c++", "generate", "constructor"},
			run:      func() { w.generateCppCode("constructor") },
		},
		{
			id: cppGenerateGettersID, label: locales.Messages.CppGenerateGettersSetters,
			menu: locales.Messages.CodeMenu, editorOnly: true, reason: cppEditableRequired,
			keywords: []string{"cpp", "c++", "generate", "getters", "setters"},
			run:      func() { w.generateCppCode("getters") },
		},
		{
			id: cppGenerateEqualityID, label: locales.Messages.CppGenerateEquality,
			menu: locales.Messages.CodeMenu, editorOnly: true, reason: cppEditableRequired,
			keywords: []string{"cpp", "c++", "generate", "operator==", "equality"},
			run:      func() { w.generateCppCode("equality") },
		},
		{
			id: cppGenerateStreamOpID, label: locales.Messages.CppGenerateStreamOperator,
			menu: locales.Messages.CodeMenu, editorOnly: true, reason: cppEditableRequired,
			keywords: []string{"cpp", "c++", "generate", "operator<<", "ostream"},
			run:      func() { w.generateCppCode("stream") },
		},
		{
			id: cppNavigateJNIID, label: locales.Messages.CppNavigateJNI,
			menu: locales.Messages.NavigateMenu, editorOnly: true, reason: jniRequired,
			keywords: []string{"jni", "java", "native", "cpp", "c++"},
			run:      w.navigateJNIActive,
		},
	}
}

func (w *workbench) switchCppHeaderSource() {
	tree, tab := w.project.Get(), w.active.Get()
	if tree == nil || tab == nil {
		return
	}
	target, ok := tree.root.SwitchHeaderSource(tab.path.Get())
	if !ok {
		tr := locales.For(w.cx)
		w.notifyGroup(tree, notificationSystem, icons.Info, tr.CppSwitchHeaderSource(), tr.CppPeerFileNotFound(filepath.Base(tab.path.Get())))
		return
	}
	w.openEditor(tree.root, target, editorOpening{})
}

func (w *workbench) reloadCMakeProject(resetCache bool) {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	profile := w.effectiveCMakeProfile(tree.root.Path, 0)
	// If CMakePresets.json exists and user has default single profile, use first preset.
	if presets, err := tree.root.ReadCMakePresets(); err == nil && len(presets.ConfigurePresets) > 0 && profile.BuildDir == "" && profile.Preset == "" {
		profile = presets.ConfigurePresets[0].ToCMakeProfile()
	}
	tr := locales.For(w.cx)
	name := tr.CmakeReloadProject()
	if resetCache {
		name = tr.CmakeResetCacheAndReload()
	}
	if profile.Name != "" {
		name += " — " + profile.Name
	}
	config := goRunConfig{
		Name:             name,
		BuildTool:        "cmake",
		BuildToolProfile: 0,
		BuildToolBuild:   false,
	}
	w.startExecutionTask(tree, config, func(ctx context.Context, emit func(workspace.GoEvent)) (func(), error) {
		if resetCache {
			if err := tree.root.ResetCMakeCache(profile); err != nil {
				return nil, err
			}
		}
		err := tree.root.RunCMake(ctx, profile, false, emit)
		return func() {
			// Refresh clangd so it picks up the newly generated compile_commands.json.
			w.lspRevision.Update(func(n uint64) uint64 { return n + 1 })
		}, err
	})
}

func (w *workbench) generateCppCode(kind string) {
	tree, tab := w.project.Get(), w.active.Get()
	if tab == nil {
		return
	}
	caret := tab.caret.Get()
	info, ok := workspace.ParseCppClassAtLine(tab.text, caret.Line)
	if !ok {
		if tree != nil {
			tr := locales.For(w.cx)
			w.notifyGroup(tree, notificationSystem, icons.Info, tr.CppGenerateNoClassTitle(), tr.CppGenerateNoClassBody())
		}
		return
	}
	var snippet string
	switch kind {
	case "constructor":
		snippet = workspace.GenerateCppConstructor(info)
	case "getters":
		snippet = workspace.GenerateCppGettersSetters(info)
	case "equality":
		snippet = workspace.GenerateCppEqualityOperators(info)
	case "stream":
		snippet = workspace.GenerateCppStreamOperator(info)
	}
	if snippet == "" {
		return
	}
	insertPos := editor.Position{Line: caret.Line, Column: caret.Column}
	tab.ref.Edit([]editor.Edit{{
		Range: editor.Range{Start: insertPos, End: insertPos},
		Text:  "\n" + snippet,
	}})
}

func (w *workbench) navigateJNIActive() {
	tree, tab := w.project.Get(), w.active.Get()
	if tree == nil || tab == nil {
		return
	}
	loc, ok := tree.root.FindJNITarget(tab.path.Get(), tab.text, tab.caret.Get().Line)
	if !ok {
		tr := locales.For(w.cx)
		w.notifyGroup(tree, notificationSystem, icons.Info, tr.CppNavigateJNI(), tr.CppJNITargetNotFound())
		return
	}
	w.openSourceLocation(tree, loc)
}
