package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	aboutActionID             = "app.about"
	keymapReferenceActionID   = "help.keymapReference"
	showLogActionID           = "help.showLog"
	manageProjectsActionID    = "welcome.recentProjects"
	lineSeparatorCRLFActionID = "file.lineSeparators.crLf"
	lineSeparatorLFActionID   = "file.lineSeparators.lf"
	lineSeparatorCRActionID   = "file.lineSeparators.cr"
	toggleReadOnlyActionID    = "file.toggleReadOnly"
	pasteAsPlainTextActionID  = "code.pasteAsPlainText"
	copyPathActionID          = "editor.copyPath"
	copyReferenceActionID     = "editor.copyReference"
	sortLinesActionID         = "code.sortLines"
	reverseLinesActionID      = "code.reverseLines"
	toggleFullScreenActionID  = "window.toggleFullScreen"
	toggleThemeActionID       = "view.toggleTheme"
	toggleToolbarActionID     = "view.toggleToolbar"
	toggleToolBarsActionID    = "view.toggleToolWindowBars"
	navBarTopActionID         = "view.navigationBarTop"
	navBarStatusBarActionID   = "view.navigationBarStatusBar"
	navBarHiddenActionID      = "view.navigationBarHidden"
	toggleStatusBarActionID   = "view.toggleStatusBar"
	toggleSoftWrapActionID    = "editor.toggleSoftWrap"
	toggleRenderedDocsID      = "editor.toggleRenderedDocs"
	toggleWhitespacesActionID = "editor.toggleLocalWhitespaces"
	toggleLineNumbersActionID = "editor.toggleLocalLineNumbers"
	toggleGutterIconsActionID = "editor.toggleLocalGutterIcons"
	toggleIndentGuidesID      = "editor.toggleLocalIndentGuides"
	commentLineActionID       = "code.commentLine"
	commentBlockActionID      = "code.commentBlock"
	duplicateLineActionID     = "code.duplicateLine"
	deleteLineActionID        = "code.deleteLine"
	moveLineUpActionID        = "code.moveLineUp"
	moveLineDownActionID      = "code.moveLineDown"
	foldToggleActionID        = "code.foldToggle"
	foldAllActionID           = "code.foldAll"
	unfoldAllActionID         = "code.unfoldAll"
	sshConfigurationsActionID = "ssh.configurations"
	newWindowActionID         = "window.new"
)

func (w *workbench) menuBarActions(fileRequired, editorRequired, editableRequired, idleFile func(locales.Messages) string) actionCatalog {
	file, edit, view, code, tools, window, help := locales.Messages.FileMenu, locales.Messages.EditMenu, locales.Messages.ViewMenu, locales.Messages.CodeMenu, locales.Messages.ToolsMenu, locales.Messages.WindowMenu, locales.Messages.HelpMenu
	showLogLabel := func(tr locales.Messages) string {
		switch w.cx.Env().OS() {
		case core.OSMacOS:
			return tr.WelcomeShowLogMac()
		case core.OSWindows:
			return tr.WelcomeShowLogWindows()
		default:
			return tr.WelcomeShowLog()
		}
	}
	setLineSeparator := func(sep string) func() {
		return func() {
			b := w.active.Get()
			if b == nil || b.disk == nil || b.disk.ReadOnly || b.saving.Get() {
				return
			}
			if b.endings.Get() == sep {
				return
			}
			b.endings.Set(sep)
			b.dirty.Set(true)
		}
	}
	lineSeparatorChecked := func(sep string) func() bool {
		return func() bool {
			b := w.active.Get()
			return b != nil && b.endings.Get() == sep
		}
	}
	updateChrome := func(fn func(*chromePreferences)) {
		prefs := w.chromePreferences.Get()
		fn(&prefs)
		w.storeSetting(w.chromePreferences.Set(prefs))
	}
	updateEditorAppearance := func(fn func(*editorAppearancePreferences)) {
		prefs := w.editorAppearancePreferences.Get()
		fn(&prefs)
		w.storeSetting(w.editorAppearancePreferences.Set(prefs))
	}
	runEditorCommand := func(cmd editor.Command) func() {
		return func() {
			b := w.active.Get()
			if b == nil {
				return
			}
			b.ref.Run(cmd)
		}
	}
	return actionCatalog{
		{id: aboutActionID, label: locales.Messages.WelcomeAbout, menu: help, run: func() { w.showAboutDialog(w.cx) }},
		{id: keymapReferenceActionID, label: locales.Messages.WelcomeKeymapReference, menu: help, run: func() { w.showSettingsPage(keymapSettingsPage) }},
		{id: showLogActionID, label: showLogLabel, menu: help, run: w.revealLogDirectory},
		{id: manageProjectsActionID, label: locales.Messages.MenuManageProjects, menu: file, run: w.openNewWindow},
		{id: lineSeparatorCRLFActionID, label: locales.Messages.MenuLineSeparatorCRLF, menu: file, radio: true,
			reason: editableRequired, checked: lineSeparatorChecked("CRLF"), run: setLineSeparator("CRLF")},
		{id: lineSeparatorLFActionID, label: locales.Messages.MenuLineSeparatorLF, menu: file, radio: true,
			reason: editableRequired, checked: lineSeparatorChecked("LF"), run: setLineSeparator("LF")},
		{id: lineSeparatorCRActionID, label: locales.Messages.MenuLineSeparatorCR, menu: file, radio: true,
			reason: editableRequired, checked: lineSeparatorChecked("CR"), run: setLineSeparator("CR")},
		{id: toggleReadOnlyActionID, label: locales.Messages.MenuToggleReadOnly, menu: file,
			reason: idleFile, run: w.toggleActiveFileReadOnly},
		{id: pasteAsPlainTextActionID, label: locales.Messages.MenuPasteAsPlainText, menu: edit,
			editorOnly: true, reason: editableRequired, run: w.pasteActivePlainText},
		{id: copyPathActionID, label: locales.Messages.WelcomeCopyPath, menu: edit,
			reason: fileRequired, run: func() { w.copyTabPath(copyAbsolutePathID, w.active.Get()) }},
		{id: copyReferenceActionID, label: locales.Messages.MenuCopyReference, menu: edit,
			reason: fileRequired, run: w.copyActiveReference},
		{id: sortLinesActionID, label: locales.Messages.MenuSortLines, menu: edit,
			editorOnly: true, reason: editableRequired, run: runEditorCommand(editor.SortLinesAscending)},
		{id: reverseLinesActionID, label: locales.Messages.MenuReverseLines, menu: edit,
			editorOnly: true, reason: editableRequired, run: w.reverseActiveLines},
		{id: toggleThemeActionID, label: locales.Messages.MenuToggleTheme, menu: view, run: func() {
			next := w.preferredThemes.Get().theme(!w.cx.Dark())
			w.setAppearance(next)
		}},
		{id: toggleToolbarActionID, label: locales.Messages.MenuToolbar, menu: view,
			checked: func() bool { return w.chromePreferences.Get().MainToolbar },
			run:     func() { updateChrome(func(p *chromePreferences) { p.MainToolbar = !p.MainToolbar }) }},
		{id: toggleToolBarsActionID, label: locales.Messages.MenuToolWindowBars, menu: view,
			checked: func() bool { return w.chromePreferences.Get().ToolWindowBars },
			run:     func() { updateChrome(func(p *chromePreferences) { p.ToolWindowBars = !p.ToolWindowBars }) }},
		{id: navBarTopActionID, label: locales.Messages.MenuNavigationBarTop, menu: view, radio: true,
			checked: func() bool { return w.chromePreferences.Get().Navigation == navigationAtTop },
			run:     func() { updateChrome(func(p *chromePreferences) { p.Navigation = navigationAtTop }) }},
		{id: navBarStatusBarActionID, label: locales.Messages.MenuNavigationBarStatusBar, menu: view, radio: true,
			checked: func() bool { return w.chromePreferences.Get().Navigation == navigationInStatusBar },
			run:     func() { updateChrome(func(p *chromePreferences) { p.Navigation = navigationInStatusBar }) }},
		{id: navBarHiddenActionID, label: locales.Messages.MenuNavigationBarHidden, menu: view, radio: true,
			checked: func() bool { return w.chromePreferences.Get().Navigation == navigationHidden },
			run:     func() { updateChrome(func(p *chromePreferences) { p.Navigation = navigationHidden }) }},
		{id: toggleStatusBarActionID, label: locales.Messages.MenuStatusBar, menu: view,
			checked: func() bool { return w.chromePreferences.Get().StatusBar },
			run:     func() { updateChrome(func(p *chromePreferences) { p.StatusBar = !p.StatusBar }) }},
		{id: toggleSoftWrapActionID, label: locales.Messages.MenuSoftWrap, menu: view,
			checked: func() bool { return w.editorGeneralPreferences.Get().SoftWrap },
			run: func() {
				prefs := w.editorGeneralPreferences.Get()
				prefs.SoftWrap = !prefs.SoftWrap
				w.storeSetting(w.editorGeneralPreferences.Set(prefs))
			}},
		{id: toggleRenderedDocsID, label: locales.Messages.MenuRenderDocComments, menu: view,
			checked: func() bool { return w.editorAppearancePreferences.Get().RenderDocComments },
			run: func() {
				updateEditorAppearance(func(p *editorAppearancePreferences) { p.RenderDocComments = !p.RenderDocComments })
			}},
		{id: toggleWhitespacesActionID, label: locales.Messages.MenuShowWhitespaces, menu: view,
			checked: func() bool { return w.editorAppearancePreferences.Get().Whitespaces },
			run: func() {
				updateEditorAppearance(func(p *editorAppearancePreferences) { p.Whitespaces = !p.Whitespaces })
			}},
		{id: toggleLineNumbersActionID, label: locales.Messages.MenuShowLineNumbers, menu: view,
			checked: func() bool { return !w.editorAppearancePreferences.Get().NoNumbers },
			run:     func() { updateEditorAppearance(func(p *editorAppearancePreferences) { p.NoNumbers = !p.NoNumbers }) }},
		{id: toggleGutterIconsActionID, label: locales.Messages.MenuShowGutterIcons, menu: view,
			checked: func() bool { return !w.gutterIconPreferences.Get().Hidden },
			run: func() {
				prefs := w.gutterIconPreferences.Get()
				prefs.Hidden = !prefs.Hidden
				w.storeSetting(w.gutterIconPreferences.Set(prefs))
			}},
		{id: toggleIndentGuidesID, label: locales.Messages.MenuShowIndentGuides, menu: view,
			checked: func() bool { return !w.editorAppearancePreferences.Get().NoGuides },
			run:     func() { updateEditorAppearance(func(p *editorAppearancePreferences) { p.NoGuides = !p.NoGuides }) }},
		{id: commentLineActionID, label: locales.Messages.MenuCommentLine, menu: code,
			editorOnly: true, reason: editableRequired, run: runEditorCommand(editor.ToggleComment)},
		{id: commentBlockActionID, label: locales.Messages.MenuCommentBlock, menu: code,
			editorOnly: true, reason: editableRequired, run: runEditorCommand(editor.ToggleBlockComment)},
		{id: duplicateLineActionID, label: locales.Messages.MenuDuplicateLine, menu: code,
			editorOnly: true, reason: editableRequired, run: runEditorCommand(editor.DuplicateLinesDown)},
		{id: deleteLineActionID, label: locales.Messages.MenuDeleteLine, menu: code,
			editorOnly: true, reason: editableRequired, run: runEditorCommand(editor.DeleteLine)},
		{id: moveLineUpActionID, label: locales.Messages.MenuMoveLineUp, menu: code,
			editorOnly: true, reason: editableRequired, run: runEditorCommand(editor.MoveLinesUp)},
		{id: moveLineDownActionID, label: locales.Messages.MenuMoveLineDown, menu: code,
			editorOnly: true, reason: editableRequired, run: runEditorCommand(editor.MoveLinesDown)},
		{id: foldToggleActionID, label: locales.Messages.MenuFoldToggle, menu: code,
			editorOnly: true, reason: editorRequired, run: w.toggleFoldAtCaret},
		{id: foldAllActionID, label: locales.Messages.MenuFoldAll, menu: code,
			editorOnly: true, reason: editorRequired, run: runEditorCommand(editor.FoldAll)},
		{id: unfoldAllActionID, label: locales.Messages.MenuUnfoldAll, menu: code,
			editorOnly: true, reason: editorRequired, run: runEditorCommand(editor.UnfoldAll)},
		{id: sshConfigurationsActionID, label: locales.Messages.MenuSSHConfigurations, menu: tools,
			run: func() { w.showSettingsPage(sshSettingsPage) }},
		{id: newWindowActionID, label: locales.Messages.MenuNewWindow, menu: window, run: w.openNewWindow},
	}
}

func (w *workbench) revealLogDirectory() {
	dir := w.cx.LogsDir()
	if dir == "" {
		dir = w.cx.DataDir()
	}
	if dir == "" {
		return
	}
	cx := w.cx
	go func() {
		_ = os.MkdirAll(dir, 0o755)
		cx.Post(func() {
			if cx.Disposed() || w.disposed {
				return
			}
			cx.RevealFile(dir, func(err error) {
				if err != nil {
					w.reportFolderError(w.reason(err))
				}
			})
		})
	}()
}

func (w *workbench) openNewWindow() {
	owner := w.windowOwner
	if owner == nil {
		return
	}
	size := w.cx.Env().Window()
	width, height := size.Width, size.Height
	if width <= 0 || height <= 0 {
		width, height = 1120, 760
	}
	locale := w.cx.Env().Language()
	win := desktop.OpenWindow(owner, desktop.WindowOptions{
		Title: "NativeIDEA", Width: width, Height: height,
	}, func(cx *core.Scope) core.Node {
		cx.SetLocale(locale)
		next := newSecondaryWorkbench(cx)
		next.windowOwner = owner
		next.joinWorkbenchWindows(w)
		return next.view()
	})
	if win != nil {
		win.Focus()
	}
}

func (w *workbench) openRecentMenu(tr locales.Messages) []desktop.MenuItem {
	recent := w.recent.Get()
	items := make([]desktop.MenuItem, 0, len(recent)+3)
	limit := min(len(recent), 10)
	for _, path := range recent[:limit] {
		target := path
		name := filepath.Base(target)
		if name == "" || name == "." || name == string(filepath.Separator) {
			name = target
		}
		items = append(items, desktop.MenuItem{
			Label:    name,
			OnSelect: func() { w.openRecentProject(target, false) },
		})
	}
	if len(items) == 0 {
		items = append(items, desktop.MenuItem{Label: tr.MenuNoRecentProjects(), Disabled: true})
	}
	items = append(items, desktop.MenuItem{Separator: true}, w.menuAction(tr, manageProjectsActionID))
	return items
}

func (w *workbench) toggleActiveFileReadOnly() {
	b := w.active.Get()
	if b == nil || b.disk == nil || b.saving.Get() {
		return
	}
	abs := b.disk.AbsolutePath()
	makeReadOnly := !b.disk.ReadOnly
	ctx := w.cx.Context()
	go func() {
		info, err := os.Stat(abs)
		if err == nil {
			mode := info.Mode().Perm()
			if makeReadOnly {
				mode &^= 0o222
			} else {
				mode |= 0o200
			}
			err = os.Chmod(abs, mode)
		}
		w.cx.Post(func() {
			if ctx.Err() != nil || w.active.Get() != b || b.disk == nil {
				return
			}
			if err != nil {
				b.message.Set(w.reason(err))
				return
			}
			b.disk.ReadOnly = makeReadOnly
			b.reload.Update(func(n uint64) uint64 { return n + 1 })
		})
	}()
}

func (w *workbench) pasteActivePlainText() {
	b := w.active.Get()
	if b == nil || b.composing.Get() {
		return
	}
	path, version := b.path.Get(), b.version.Get()
	w.cx.ReadClipboard(func(value string) {
		if value == "" || w.active.Get() != b || b.path.Get() != path || b.version.Get() != version || b.composing.Get() {
			return
		}
		b.ref.Insert(strings.ReplaceAll(strings.ReplaceAll(value, "\r\n", "\n"), "\r", "\n"))
	})
}

func (w *workbench) copyActiveReference() {
	b := w.active.Get()
	if b == nil || b.disk == nil {
		return
	}
	rel := filepath.ToSlash(b.path.Get())
	line := b.caret.Get().Line + 1
	w.cx.SetClipboard(fmt.Sprintf("%s:%d", rel, line))
}

func (w *workbench) reverseActiveLines() {
	b := w.active.Get()
	if b == nil {
		return
	}
	lines := strings.Split(b.text, "\n")
	if len(lines) < 2 {
		return
	}
	startLine, endLine := 0, len(lines)-1
	if sels := b.ref.Selections(); len(sels) > 0 {
		s := sels[0]
		a, h := s.Anchor.Line, s.Head.Line
		if a > h {
			a, h = h, a
		}
		if a != h {
			startLine = max(0, a)
			endLine = min(len(lines)-1, h)
		}
	}
	if startLine >= endLine {
		return
	}
	updated := slices.Clone(lines)
	slices.Reverse(updated[startLine : endLine+1])
	next := strings.Join(updated, "\n")
	if next != b.text {
		b.ref.Edit([]editor.Edit{editorReplacement(b.text, next)})
	}
}

func (w *workbench) toggleFoldAtCaret() {
	b := w.active.Get()
	if b == nil {
		return
	}
	line := b.caret.Get().Line
	for _, fold := range b.ref.Folds() {
		if line >= fold.StartLine && line <= fold.EndLine {
			b.ref.Unfold(fold.StartLine)
			return
		}
	}
	b.ref.Fold(line)
}

var _ = workspace.TextFile
