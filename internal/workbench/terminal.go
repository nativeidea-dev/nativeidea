package workbench

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/base/terminal"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	terminalToolID = "toolwindow.terminal"
	newTerminalID  = "terminal.newTab"
	terminalPaneID = "terminal"
)

type projectTerminal struct {
	tabs       *core.Signal[[]*terminalTab]
	active     *core.Signal[*terminalTab]
	layout     *core.Signal[*terminalLayout]
	shells     *core.Signal[[]string]
	ssh        *core.Signal[string]
	connect    *core.Signal[*terminalGroup]
	sshConnect *core.Signal[*terminalSSHConnect]
	loaded     bool
	next       uint64
}

type terminalSSHConnect struct {
	cancel context.CancelFunc
}

type terminalTab struct {
	name            string
	key             string
	shell           string
	directory       string
	command         []string
	sshConfig       *workspace.SSHConfiguration
	sshSecret       string
	sshConnection   *workspace.SSHConnection
	group           *core.Signal[*terminalGroup]
	cancel          context.CancelFunc
	terminal        *core.Signal[*terminal.Terminal]
	message, title  *core.Signal[string]
	customTitle     *core.Signal[string]
	starting        *core.Signal[bool]
	exited          *core.Signal[bool]
	working         *core.Signal[bool]
	unseenDone      *core.Signal[bool]
	search          *core.Signal[terminal.SearchStatus]
	hasCommandMarks *core.Signal[bool]
	ref             terminal.Ref
	content         *core.Holder
	completionNote  uint64
}

func newProjectTerminal(cx *core.Scope) *projectTerminal {
	return &projectTerminal{
		tabs:       core.NewSignalFunc(cx, []*terminalTab(nil), slices.Equal),
		active:     core.NewSignal[*terminalTab](cx, nil),
		layout:     core.NewSignal(cx, &terminalLayout{group: newTerminalGroup(cx)}),
		shells:     core.NewSignalFunc(cx, []string(nil), slices.Equal),
		ssh:        core.NewSignal(cx, ""),
		connect:    core.NewSignal[*terminalGroup](cx, nil),
		sshConnect: core.NewSignal[*terminalSSHConnect](cx, nil),
	}
}

func (pane *projectTerminal) dispose() {
	if connect := pane.sshConnect.GetUntracked(); connect != nil && connect.cancel != nil {
		connect.cancel()
		pane.sshConnect.Set(nil)
	}
	for _, tab := range pane.tabs.GetUntracked() {
		if tab.cancel != nil {
			tab.cancel()
			tab.cancel = nil
		}
		if tab.sshConnection != nil {
			_ = tab.sshConnection.Close()
			tab.sshConnection = nil
		}
		if session := tab.terminal.GetUntracked(); session != nil {
			_ = session.Close()
		}
		tab.content.Dispose()
	}
}

func (tab *terminalTab) label() string {
	if custom := tab.customTitle.Get(); custom != "" {
		return custom
	}
	if title := tab.title.Get(); title != "" && (tab.working.Get() || len(tab.command) != 0) {
		return title
	}
	return tab.name
}

func (tab *terminalTab) workingDirectory() string {
	if session := tab.terminal.Get(); session != nil {
		if directory := session.Dir(); filepath.IsAbs(directory) {
			return directory
		}
	}
	return tab.directory
}

func (tab *terminalTab) pid() int {
	if session := tab.terminal.Get(); session != nil {
		return session.Pid()
	}
	return 0
}

func (w *workbench) syncTerminalCursorBlink(blink bool) {
	seen := make(map[*terminal.Terminal]struct{})
	apply := func(session *terminal.Terminal) {
		if session == nil {
			return
		}
		if _, ok := seen[session]; ok {
			return
		}
		seen[session] = struct{}{}
		session.SetCursorBlink(blink)
	}
	applyTree := func(tree *projectTree) {
		if tree == nil {
			return
		}
		if tree.terminals != nil {
			for _, tab := range tree.terminals.tabs.GetUntracked() {
				apply(tab.terminal.GetUntracked())
			}
		}
		if tree.pythonConsole != nil {
			apply(tree.pythonConsole.terminal.GetUntracked())
		}
	}
	var targets []*workbench
	if w.workbenches != nil && len(*w.workbenches) > 0 {
		targets = *w.workbenches
	} else {
		targets = []*workbench{w}
	}
	for _, candidate := range targets {
		applyTree(candidate.project.GetUntracked())
		for _, tab := range candidate.projectTabs.GetUntracked() {
			applyTree(tab.tree)
		}
	}
}

func projectRelativeFilePath(rootPath, absPath string) (string, bool) {
	check := func(root, target string) (string, bool) {
		rel, err := filepath.Rel(root, target)
		if err != nil || rel == "." || !filepath.IsLocal(rel) {
			return "", false
		}
		return filepath.ToSlash(rel), true
	}
	if rel, ok := check(rootPath, absPath); ok {
		return rel, true
	}
	evalRoot, errRoot := filepath.EvalSymlinks(rootPath)
	evalAbs, errAbs := filepath.EvalSymlinks(absPath)
	if errRoot == nil && errAbs == nil {
		if rel, ok := check(evalRoot, evalAbs); ok {
			return rel, true
		}
	}
	return absPath, false
}

func (w *workbench) openTerminalLink(tree *projectTree, link terminal.Link) bool {
	if link.Path == "" || tree == nil || w.project.Get() != tree {
		return false
	}
	target := filepath.Clean(link.Path)
	if !filepath.IsAbs(target) {
		target = filepath.Join(tree.root.Path, target)
	}
	info, err := os.Stat(target)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(target)
	if err != nil {
		return false
	}
	_ = f.Close()

	openPath, inProject := projectRelativeFilePath(tree.root.Path, target)
	var pos *editor.Position
	if link.Line > 0 {
		col := 0
		if link.Column > 0 {
			col = link.Column - 1
		}
		pos = &editor.Position{Line: link.Line - 1, Column: col}
	}
	w.openEditor(tree.root, openPath, editorOpening{
		inEditor:         true,
		position:         pos,
		externalReadOnly: !inProject,
	})
	return true
}

func (w *workbench) terminalActions(reason func(locales.Messages) string) actionCatalog {
	return actionCatalog{
		{id: terminalToolID, label: locales.Messages.Terminal, menu: locales.Messages.ViewMenu,
			shortcut: "alt+f12", keyWhen: core.KeyAlways, reason: reason, run: w.toggleTerminal},
		{id: newTerminalID, label: locales.Messages.NewTerminal, menu: locales.Messages.ToolsMenu, reason: reason,
			run: func() {
				if tree := w.project.Get(); tree != nil {
					w.openTerminal(tree)
				}
			}},
	}
}

func (w *workbench) toggleTerminal() {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	if w.hideFocusedDock(tree, terminalPaneID) {
		return
	}
	if tab := tree.terminals.active.Get(); tab != nil {
		tree.docks.show(terminalPaneID)
		w.focusDock(tree, terminalPaneID, tab.ref.Focus)
		return
	}
	w.openTerminal(tree)
}

func (w *workbench) openTerminal(tree *projectTree) {
	w.openTerminalWithCommands(tree, "", nil)
}

func (w *workbench) openTerminalWithCommands(tree *projectTree, relativeDirectory string, lines []string) {
	pane := tree.terminals
	w.addTerminal(tree, pane.activeGroup(), "", relativeDirectory, lines)
}

func (w *workbench) addTerminal(tree *projectTree, group *terminalGroup, shell, relativeDirectory string, lines []string) {
	if group == nil {
		group = tree.terminals.activeGroup()
	}
	if tree.remote != nil {
		if tree.remote.hostKind == remoteDevelopmentWSL || tree.remote.hostKind == remoteDevelopmentDevContainer {
			command, label, ok := tree.remote.terminalCommand(relativeDirectory)
			if !ok {
				return
			}
			tab := w.newTerminalTab(tree, group, "", label, command)
			if tab != nil {
				tree.terminals.selectTab(tab)
				tree.docks.show(terminalPaneID)
				w.launchTerminal(tree, tab, "", nil)
			}
			return
		}
		profile := tree.remote.profile
		tab := w.newSSHTerminalTab(tree, group, profile.Configuration, profile.Secret, nil)
		if tab == nil {
			return
		}
		directory := tree.remote.remotePath
		if relativeDirectory != "" {
			if !filepath.IsLocal(relativeDirectory) {
				return
			}
			directory = path.Join(directory, filepath.ToSlash(relativeDirectory))
		}
		commands := append([]string{remoteTerminalStartLine(directory)}, lines...)
		tree.terminals.selectTab(tab)
		tree.docks.show(terminalPaneID)
		w.launchTerminal(tree, tab, "", commands)
		return
	}
	tab := w.newTerminalTab(tree, group, shell, "", nil)
	if tab != nil {
		tree.terminals.selectTab(tab)
		tree.docks.show(terminalPaneID)
		w.launchTerminal(tree, tab, relativeDirectory, lines)
	}
}

func (w *workbench) newTerminalTab(tree *projectTree, group *terminalGroup, shell, label string, command []string) *terminalTab {
	if tree.tools == nil {
		return nil
	}
	cx, pane := w.cx, tree.terminals
	pane.next++
	tr := locales.For(cx)
	prefs, project := w.effectiveTerminalPreferences(tree.root.Path), w.terminalProjects.Get()[tree.root.Path]
	if label == "" {
		label = strings.TrimSpace(prefs.TabName)
		if label == "" {
			label = tr.SettingsTerminalLocal()
		}
		if shell != "" {
			label = workspace.TerminalShellName(shell)
		}
	}
	name := label
	for n := 2; slices.ContainsFunc(pane.tabs.Get(), func(tab *terminalTab) bool { return tab.name == name }); n++ {
		name = label + " (" + strconv.Itoa(n) + ")"
	}
	directory := strings.TrimSpace(project.Directory)
	if !filepath.IsAbs(directory) {
		directory = filepath.Join(tree.root.Path, directory)
	}
	tab := &terminalTab{
		name: name, key: "terminal:" + strconv.FormatUint(pane.next, 10), shell: shell, command: command,
		directory: directory, group: core.NewSignal(cx, group),
		terminal: core.NewSignal[*terminal.Terminal](cx, nil), message: core.NewSignal(cx, ""),
		title: core.NewSignal(cx, ""), customTitle: core.NewSignal(cx, ""),
		starting: core.NewSignal(cx, true), exited: core.NewSignal(cx, false), working: core.NewSignal(cx, false),
		unseenDone: core.NewSignal(cx, false), search: core.NewSignal(cx, terminal.SearchStatus{}),
		hasCommandMarks: core.NewSignal(cx, false),
	}
	tab.content = core.NewHolder(cx, func(cx *core.Scope) core.Node { return w.terminalScreen(cx, tree, tab) })
	pane.tabs.Update(func(tabs []*terminalTab) []*terminalTab { return append(slices.Clone(tabs), tab) })
	return tab
}

func (w *workbench) newSSHTerminalTab(tree *projectTree, group *terminalGroup, configuration workspace.SSHConfiguration, secret string, connection *workspace.SSHConnection) *terminalTab {
	label := workspace.SSHConfigurationLabel(configuration)
	if name := strings.TrimSpace(configuration.Name); name != "" {
		label = name
	}
	tab := w.newTerminalTab(tree, group, "", label, nil)
	if tab == nil {
		if connection != nil {
			_ = connection.Close()
		}
		return nil
	}
	configuration = workspace.NormalizeSSHConfigurations([]workspace.SSHConfiguration{configuration})[0]
	tab.sshConfig = &configuration
	tab.sshSecret = secret
	tab.sshConnection = connection
	return tab
}

func (w *workbench) launchTerminal(tree *projectTree, tab *terminalTab, relativeDirectory string, lines []string) {
	if tree.tools == nil {
		return
	}
	cx := w.cx
	tr := locales.For(cx)
	prefs, project := w.effectiveTerminalPreferences(tree.root.Path), w.terminalProjects.Get()[tree.root.Path]
	shell, directory := tab.shell, tab.directory
	command := slices.Clone(tab.command)
	remoteConfiguration := tab.sshConfig
	remoteSecret := tab.sshSecret
	remoteConnection := tab.sshConnection
	tab.sshConnection = nil
	if shell == "" && len(command) == 0 {
		configured := strings.TrimSpace(prefs.ShellPath)
		if configured != "" {
			if parsed, parseErr := parseRunArguments(configured); parseErr == nil && len(parsed) != 0 {
				command = parsed
				shell = parsed[0]
			} else {
				shell = configured
			}
		}
	}
	if len(command) != 0 && shell == "" {
		shell = command[0]
	}
	if len(command) == 0 && shell != "" {
		command = []string{shell}
	}
	if tab.cancel != nil {
		tab.cancel()
	}
	ctx, cancel := context.WithCancel(tree.tools)
	tab.cancel = cancel
	cx.Batch(func() {
		tab.starting.Set(true)
		tab.exited.Set(false)
		tab.working.Set(len(tab.command) > 0)
		tab.unseenDone.Set(false)
		tab.message.Set("")
		tab.title.Set("")
		tab.search.Set(terminal.SearchStatus{})
		tab.hasCommandMarks.Set(false)
		tab.terminal.Set(nil)
	})
	go func() {
		var session *terminal.Terminal
		var integration *workspace.TerminalIntegration
		var integrationErr error
		var err error
		if remoteConfiguration != nil {
			// A remote terminal has its own working directory and shell. The
			// local project is only used to select the workbench and trust
			// boundary, so no local filesystem operation is needed here.
			directory = ""
		} else if len(lines) != 0 {
			directory, err = tree.root.CommandDirectory(relativeDirectory)
		} else {
			_, err = tree.root.List(".")
		}
		if err == nil && ctx.Err() == nil {
			env := project.environment()
			if remoteConfiguration != nil {
				if remoteConnection == nil {
					remoteConnection, err = workspace.ConnectSSH(ctx, *remoteConfiguration, remoteSecret)
				}
				if err == nil {
					var remoteSession *workspace.SSHTerminalSession
					remoteSession, err = remoteConnection.StartTerminal(ctx, 80, 24)
					if err == nil {
						options := w.terminalOptions(cx, ctx, tree, tab, prefs)
						options.Conn = remoteSession
						session, err = terminal.New(options)
					}
				}
			} else {
				if !prefs.DisableIntegration && len(tab.command) == 0 {
					integration, integrationErr = workspace.OpenTerminalIntegration(command, env)
					if integration != nil {
						command, env = integration.Command, integration.Env
					}
				}
				options := w.terminalOptions(cx, ctx, tree, tab, prefs)
				options.Dir, options.Env, options.Command = directory, env, command
				session, err = terminal.New(options)
			}
		}
		if err != nil && remoteConnection != nil {
			_ = remoteConnection.Close()
		}
		if err == nil && session != nil && len(lines) != 0 && ctx.Err() == nil {
			session.Send([]byte(strings.Join(lines, "\r") + "\r"))
		}
		cx.Post(func() {
			if ctx.Err() != nil {
				return
			}
			tab.starting.Set(false)
			if err != nil {
				tab.working.Set(false)
				tab.message.Set(tr.TerminalStartFailed(w.reason(err)))
				return
			}
			tab.directory = directory
			tab.terminal.Set(session)
			if integrationErr != nil && w.project.Get() == tree {
				w.notifyGroup(tree, notificationTerminal, icons.Warning, tr.SettingsTerminalShellIntegration(), w.reason(integrationErr))
			}
			cx.Post(func() {
				if ctx.Err() == nil && w.project.Get() == tree && w.isTerminalShowing(tree, tab) {
					tab.ref.Focus()
				}
			})
		})
		if session == nil {
			if integration != nil {
				integration.Close()
			}
			return
		}
		stopClose := context.AfterFunc(ctx, func() { _ = session.Close() })
		defer stopClose()
		if remoteConnection != nil {
			defer func() { _ = remoteConnection.Close() }()
		}
		if integration != nil {
			events, stopEvents := context.WithCancel(context.WithoutCancel(ctx))
			readDone := make(chan struct{})
			go func() {
				defer close(readDone)
				integration.ReadCommands(events, func() {
					cx.Post(func() {
						if ctx.Err() == nil && !tab.exited.Get() {
							tab.working.Set(true)
							tab.unseenDone.Set(false)
						}
					})
				}, func(result workspace.TerminalCommandResult) {
					cx.Post(func() {
						if ctx.Err() == nil && w.project.Get() == tree {
							tab.working.Set(false)
							w.terminalCommandFinished(tree, tab, result)
						}
					})
				})
			}()
			<-session.Done()
			stopEvents()
			<-readDone
			integration.Close()
		} else {
			<-session.Done()
		}
	}()
}

func (w *workbench) terminalOptions(cx *core.Scope, ctx context.Context, tree *projectTree, tab *terminalTab, prefs terminalPreferences) terminal.Options {
	return terminal.Options{
		Cursor: prefs.Cursor, CursorBlink: prefs.CursorBlink,
		OnBell: func() {
			cx.Post(func() {
				if ctx.Err() == nil && w.terminalPreferences.Get().AudibleBell {
					w.playNotificationTone()
				}
			})
		},
		OnExit: func(int) {
			cx.Post(func() {
				if ctx.Err() == nil && w.project.Get() == tree {
					tab.starting.Set(false)
					tab.working.Set(false)
					tab.exited.Set(true)
					if w.terminalPreferences.Get().CloseOnExit {
						w.closeTerminal(tree, tab)
					}
				}
			})
		},
		OnTitle: func(title string) {
			cx.Post(func() {
				if ctx.Err() == nil && w.project.Get() == tree {
					tab.title.Set(title)
				}
			})
		},
		OnSearch: func(status terminal.SearchStatus) {
			if ctx.Err() == nil {
				tab.search.Set(status)
			}
		},
		OnCommandMark: func(mark terminal.CommandMark) {
			if mark.Kind != terminal.CommandPromptStart {
				return
			}
			cx.Post(func() {
				if ctx.Err() == nil && w.project.Get() == tree {
					tab.hasCommandMarks.Set(true)
				}
			})
		},
		OnNotification: func(title, body string) {
			cx.Post(func() {
				if ctx.Err() == nil && w.project.Get() == tree {
					w.terminalOSCNotification(tree, tab, title, body)
				}
			})
		},
	}
}

func (w *workbench) terminalOSCNotification(tree *projectTree, tab *terminalTab, title, body string) {
	title = strings.TrimSpace(title)
	body = strings.TrimSpace(body)
	if title == "" && body == "" {
		return
	}
	if title == "" {
		title = tab.label()
	}
	if body == "" {
		body = title
		title = tab.label()
	}
	pane := tree.terminals
	tr := locales.For(w.cx)
	note := w.notifyGroup(tree, notificationTerminal, icons.Info, title, body, notificationAction{
		label: tr.SettingsGitShow(), disabled: func() bool { return !slices.Contains(pane.tabs.Get(), tab) },
		run: func() {
			if w.project.Get() == tree && slices.Contains(pane.tabs.Get(), tab) {
				if tab.group.Get() == nil {
					w.openInput(terminalEditorInput(tab))
				} else {
					tree.docks.show(terminalPaneID)
					w.focusTerminal(tree, tab)
				}
			}
		},
	})
	if note != 0 && !(w.isTerminalShowing(tree, tab) && w.cx.Env().Lifecycle() == core.LifecycleActive) {
		tab.unseenDone.Set(true)
	}
}

func (w *workbench) isTerminalShowing(tree *projectTree, tab *terminalTab) bool {
	if tab.group.Get() != nil {
		return !w.focusedViewMode() && tree.docks.visible(terminalPaneID) && tree.terminals.active.Get() == tab
	}
	return w.active.Get() != nil && w.active.Get().input != nil && w.active.Get().input.terminal == tab
}

func (w *workbench) terminalCommandFinished(tree *projectTree, tab *terminalTab, result workspace.TerminalCommandResult) {
	pane := tree.terminals
	if w.isTerminalShowing(tree, tab) && w.cx.Env().Lifecycle() == core.LifecycleActive {
		return
	}
	prefs := w.notificationPreferences.Get()
	if prefs.TerminalCompletion == terminalNotifyOff || result.ExitCode == 130 ||
		result.ExitCode == 0 && prefs.TerminalCompletion != terminalNotifyAll && result.Duration < time.Duration(prefs.terminalThreshold())*time.Second {
		return
	}
	tr := locales.For(w.cx)
	icon, message := icons.Info, tr.TerminalCommandFinished()
	if result.ExitCode != 0 {
		icon, message = icons.Warning, tr.TerminalCommandExitCode(strconv.Itoa(result.ExitCode))
	}
	note := w.notifyGroup(tree, notificationTerminal, icon, tab.label(), message, notificationAction{
		label: tr.SettingsGitShow(), disabled: func() bool { return !slices.Contains(pane.tabs.Get(), tab) },
		run: func() {
			if w.project.Get() == tree && slices.Contains(pane.tabs.Get(), tab) {
				if tab.group.Get() == nil {
					w.openInput(terminalEditorInput(tab))
				} else {
					tree.docks.show(terminalPaneID)
					w.focusTerminal(tree, tab)
				}
			}
		},
	})
	if note != 0 {
		tree.notifications.dismiss(tab.completionNote, true)
		tab.completionNote = note
		tab.unseenDone.Set(true)
	}
}

func (w *workbench) closeTerminal(tree *projectTree, tab *terminalTab) {
	pane := tree.terminals
	tabs := pane.tabs.Get()
	i := slices.Index(tabs, tab)
	if i < 0 {
		return
	}
	if tab.cancel != nil {
		tab.cancel()
	}
	tab.content.Dispose()
	group := tab.group.Get()
	groupIndex := slices.Index(pane.groupTabs(group), tab)
	pane.tabs.Set(slices.Delete(slices.Clone(tabs), i, i+1))
	if group == nil {
		if tabs := w.terminalEditorTabs(tab); len(tabs) != 0 {
			w.removeTabs(tabs)
		}
		return
	}
	if next := w.removeTerminalFromGroup(tree, group, tab, groupIndex); next != nil {
		w.focusTerminal(tree, next)
	}
}

func (w *workbench) removeTerminalFromGroup(tree *projectTree, group *terminalGroup, tab *terminalTab, index int) *terminalTab {
	pane := tree.terminals
	tabs := pane.groupTabs(group)
	if group.selected.Get() == tab {
		var next *terminalTab
		if len(tabs) != 0 {
			next = tabs[min(max(index, 0), len(tabs)-1)]
		}
		group.selected.Set(next)
	}
	if len(tabs) == 0 {
		layout := pane.layout.Get().replace(group, nil)
		if layout == nil {
			pane.active.Set(nil)
			pane.layout.Set(&terminalLayout{group: group})
			w.hideDock(tree, terminalPaneID)
			return nil
		}
		pane.layout.Set(layout)
	}
	if pane.active.Get() == tab {
		next := group.selected.Get()
		if next == nil {
			next = pane.layout.Get().firstGroup().selected.Get()
		}
		pane.active.Set(next)
		return next
	}
	return nil
}
