package workbench

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
)

const launchPayloadVersion = 1

type launchFileTarget struct {
	Path   string `json:"path"`
	Line   int    `json:"line,omitempty"`
	Column int    `json:"column,omitempty"`
}

type launchPayload struct {
	Version   int                `json:"v"`
	Targets   []launchFileTarget `json:"targets,omitempty"`
	NewWindow bool               `json:"new_window,omitempty"`
}

func parseCLILaunchData(args []string) ([]byte, error) {
	cwd, _ := os.Getwd()
	payload, err := parseLaunchArgs(args, cwd)
	if err != nil {
		return nil, err
	}
	if len(payload.Targets) == 0 && !payload.NewWindow {
		return nil, nil
	}
	return json.Marshal(payload)
}

func parseCLILaunchFiles(args []string) []string {
	// Structured CLI paths are carried by nsgo.LaunchData / desktop.OnLaunchData
	// so we suppress duplicate command-line file delivery here. Platform file
	// opens (macOS Finder/Dock application:openURLs:) still reach OnOpenFiles.
	cwd, _ := os.Getwd()
	if payload, err := parseLaunchArgs(args, cwd); err == nil && (len(payload.Targets) > 0 || payload.NewWindow) {
		return nil
	}
	return nil
}

func parseLaunchArgs(args []string, cwd string) (launchPayload, error) {
	var payload launchPayload
	payload.Version = launchPayloadVersion
	var pendingLine, pendingCol int
	afterDash := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "" {
			continue
		}
		if !afterDash {
			if arg == "--" {
				afterDash = true
				continue
			}
			switch {
			case arg == "-n" || arg == "--new-window":
				payload.NewWindow = true
				continue
			case arg == "-l" || arg == "--line":
				if i+1 >= len(args) {
					return launchPayload{}, fmt.Errorf("missing line number after %s", arg)
				}
				i++
				n, err := parsePositiveLaunchInt(args[i], arg)
				if err != nil {
					return launchPayload{}, err
				}
				pendingLine = n
				continue
			case strings.HasPrefix(arg, "--line="):
				n, err := parsePositiveLaunchInt(strings.TrimPrefix(arg, "--line="), "--line")
				if err != nil {
					return launchPayload{}, err
				}
				pendingLine = n
				continue
			case arg == "-c" || arg == "--column":
				if i+1 >= len(args) {
					return launchPayload{}, fmt.Errorf("missing column number after %s", arg)
				}
				i++
				n, err := parsePositiveLaunchInt(args[i], arg)
				if err != nil {
					return launchPayload{}, err
				}
				pendingCol = n
				continue
			case strings.HasPrefix(arg, "--column="):
				n, err := parsePositiveLaunchInt(strings.TrimPrefix(arg, "--column="), "--column")
				if err != nil {
					return launchPayload{}, err
				}
				pendingCol = n
				continue
			case strings.HasPrefix(arg, "-"):
				// Ignore OS launcher flags (such as macOS -psn_*) and unknown flags.
				continue
			}
		}

		// Leave non-file URL schemes to desktop.OnOpenLinks.
		if isNonFileLaunchURL(arg) {
			continue
		}

		target, ok := resolveLaunchTarget(arg, cwd, pendingLine, pendingCol)
		if !ok {
			continue
		}
		pendingLine, pendingCol = 0, 0
		if idx := slices.IndexFunc(payload.Targets, func(existing launchFileTarget) bool {
			return existing.Path == target.Path
		}); idx >= 0 {
			if target.Line > 0 {
				payload.Targets[idx].Line = target.Line
				payload.Targets[idx].Column = target.Column
			}
			continue
		}
		payload.Targets = append(payload.Targets, target)
	}
	return payload, nil
}

func parsePositiveLaunchInt(raw, flagName string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid %s value %q: must be a positive integer", flagName, raw)
	}
	return n, nil
}

func isNonFileLaunchURL(arg string) bool {
	scheme, _, ok := strings.Cut(arg, "://")
	if !ok || scheme == "" {
		return false
	}
	if strings.EqualFold(scheme, "file") {
		return false
	}
	for _, r := range scheme {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '+' || r == '-' || r == '.') {
			return false
		}
	}
	return true
}

func resolveLaunchTarget(raw, cwd string, flagLine, flagCol int) (launchFileTarget, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return launchFileTarget{}, false
	}
	if strings.HasPrefix(strings.ToLower(raw), "file://") {
		if u, err := url.Parse(raw); err == nil && u.Path != "" {
			if p, err := url.PathUnescape(u.Path); err == nil {
				raw = filepath.FromSlash(p)
			}
		}
	}

	pathStr, line, col := splitLaunchPathPosition(raw, cwd)
	if flagLine > 0 {
		line = flagLine
		if flagCol > 0 {
			col = flagCol
		}
	} else if flagCol > 0 && line > 0 {
		col = flagCol
	}

	abs := resolveLaunchAbsPath(pathStr, cwd)
	if abs == "" {
		return launchFileTarget{}, false
	}
	return launchFileTarget{Path: abs, Line: line, Column: col}, true
}

func resolveLaunchAbsPath(pathStr, cwd string) string {
	pathStr = strings.TrimSpace(pathStr)
	if pathStr == "" {
		return ""
	}
	if filepath.IsAbs(pathStr) {
		return filepath.Clean(pathStr)
	}
	if cwd != "" {
		return filepath.Clean(filepath.Join(cwd, pathStr))
	}
	if abs, err := filepath.Abs(pathStr); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(pathStr)
}

// splitLaunchPathPosition extracts optional :line or :line:col suffixes when the
// literal unsplit path does not exist on disk.
func splitLaunchPathPosition(raw, cwd string) (path string, line, col int) {
	if _, err := os.Stat(resolveLaunchAbsPath(raw, cwd)); err == nil {
		return raw, 0, 0
	}
	rest, lastNum, ok := cutTrailingPositiveInt(raw)
	if !ok {
		return raw, 0, 0
	}
	// Avoid splitting a Windows drive letter like "C:".
	if len(rest) == 1 && ((rest[0] >= 'a' && rest[0] <= 'z') || (rest[0] >= 'A' && rest[0] <= 'Z')) {
		return raw, 0, 0
	}
	if before, prevNum, ok2 := cutTrailingPositiveInt(rest); ok2 {
		if !(len(before) == 1 && ((before[0] >= 'a' && before[0] <= 'z') || (before[0] >= 'A' && before[0] <= 'Z'))) {
			return before, prevNum, lastNum
		}
	}
	return rest, lastNum, 0
}

func cutTrailingPositiveInt(s string) (prefix string, value int, ok bool) {
	idx := strings.LastIndexByte(s, ':')
	if idx <= 0 || idx+1 >= len(s) {
		return "", 0, false
	}
	n, err := strconv.Atoi(s[idx+1:])
	if err != nil || n <= 0 {
		return "", 0, false
	}
	return s[:idx], n, true
}

func decodeLaunchPayload(data []byte) (launchPayload, bool) {
	if len(data) == 0 {
		return launchPayload{}, false
	}
	var payload launchPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return launchPayload{}, false
	}
	if len(payload.Targets) == 0 && !payload.NewWindow {
		return launchPayload{}, false
	}
	return payload, true
}

func (t launchFileTarget) editorPosition() *editor.Position {
	if t.Line <= 0 {
		return nil
	}
	col := 0
	if t.Column > 0 {
		col = t.Column - 1
	}
	return &editor.Position{Line: t.Line - 1, Column: col}
}

func (w *workbench) handleLaunchData(data []byte) bool {
	if w == nil || w.disposed {
		return false
	}
	payload, ok := decodeLaunchPayload(data)
	if !ok {
		return false
	}
	w.openLaunchPayload(payload)
	return true
}

func (w *workbench) openLaunchPayload(payload launchPayload) {
	if w == nil || w.disposed {
		return
	}
	if len(payload.Targets) == 0 {
		if payload.NewWindow {
			w.openWelcomeWindow()
		}
		return
	}
	targets := slices.Clone(payload.Targets)
	newWindow := payload.NewWindow
	go func() {
		var dirs []string
		var files []launchFileTarget
		for _, target := range targets {
			p := filepath.Clean(strings.TrimSpace(target.Path))
			if p == "" {
				continue
			}
			info, err := os.Stat(p)
			if err != nil {
				continue
			}
			if info.IsDir() {
				if !slices.Contains(dirs, p) {
					dirs = append(dirs, p)
				}
			} else if info.Mode().IsRegular() {
				target.Path = p
				files = append(files, target)
			}
		}
		if len(dirs) == 0 && len(files) == 0 {
			if newWindow {
				w.cx.Post(func() {
					if !w.disposed && !w.closing.Get() {
						w.openWelcomeWindow()
					}
				})
			}
			return
		}
		w.cx.Post(func() {
			if w.disposed || w.closing.Get() {
				return
			}
			w.routeLaunchPayload(dirs, files, newWindow)
		})
	}()
}

func (w *workbench) openWelcomeWindow() {
	if w == nil || w.disposed || w.windowOwner == nil {
		return
	}
	owner := w.windowOwner
	opts := mainWindowOptions(owner, "NativeIDEA")
	// Open additional welcome windows centered rather than stacked directly on
	// top of the main window, while preserving the user's preferred size.
	opts.Frame = desktop.WindowFrame{}
	opts.Maximized = false
	desktop.OpenWindow(owner, opts,
		func(cx *core.Scope) core.Node {
			next := newSecondaryWorkbench(cx)
			next.windowOwner = owner
			next.workbenches = w.workbenches
			if w.workbenches != nil {
				*w.workbenches = append(*w.workbenches, next)
			}
			return next.view()
		})
}

func (w *workbench) routeLaunchPayload(dirs []string, files []launchFileTarget, newWindow bool) {
	findOpenProject := func(dir string) (*workbench, *projectTab, *projectTree) {
		for _, candidate := range w.liveWorkbenches() {
			for _, tab := range candidate.projectTabs.Get() {
				if tab != nil && tab.tree != nil && sameCanonicalPath(tab.tree.root.Path, dir) {
					return candidate, tab, tab.tree
				}
			}
			if tree := candidate.project.Get(); tree != nil && sameCanonicalPath(tree.root.Path, dir) {
				return candidate, nil, tree
			}
		}
		return nil, nil, nil
	}

	findIdleWorkbench := func() *workbench {
		for _, candidate := range w.liveWorkbenches() {
			if candidate.project.Get() == nil && !candidate.lightEdit.Get() && !candidate.auxiliaryEditor &&
				candidate.openingStartupProject.Get() == "" {
				return candidate
			}
		}
		return nil
	}

	type dirFileEntry struct {
		rel      string
		position *editor.Position
	}
	dirFiles := make(map[string][]dirFileEntry, len(dirs))
	var remainingFiles []launchFileTarget
	for _, file := range files {
		matchedDir, matchedRel := "", ""
		for _, dir := range dirs {
			if rel, ok := projectRelativeFilePath(dir, file.Path); ok && len(dir) > len(matchedDir) {
				matchedDir, matchedRel = dir, rel
			}
		}
		if matchedDir != "" {
			dirFiles[matchedDir] = append(dirFiles[matchedDir], dirFileEntry{rel: matchedRel, position: file.editorPosition()})
		} else {
			remainingFiles = append(remainingFiles, file)
		}
	}

	// 1. Open or focus directories.
	for _, dir := range dirs {
		queued := dirFiles[dir]
		var afterOpen func(*workbench, *projectTree)
		if len(queued) > 0 {
			afterOpen = func(target *workbench, tree *projectTree) {
				for _, entry := range queued {
					target.openEditor(tree.root, entry.rel, editorOpening{inEditor: true, position: entry.position})
				}
			}
		}
		if !newWindow {
			if candidate, tab, tree := findOpenProject(dir); candidate != nil {
				if tab != nil && candidate.project.Get() != tab.tree {
					candidate.switchProjectTab(tab)
				}
				if win := candidate.cx.CurrentWindow(); win != nil {
					win.Focus()
				}
				if afterOpen != nil {
					afterOpen(candidate, tree)
				}
				continue
			}
			if idle := findIdleWorkbench(); idle != nil {
				if win := idle.cx.CurrentWindow(); win != nil {
					win.Focus()
				}
				idle.loadProject(dir, false, afterOpen, false)
				continue
			}
		}
		w.openProjectInWindow(dir, afterOpen)
	}

	// 2. Route remaining files to matching open projects or LightEdit.
	var standalone []launchFileTarget
	for _, file := range remainingFiles {
		var bestWB *workbench
		var bestTab *projectTab
		var bestTree *projectTree
		var bestRel string
		bestRootLen := -1
		for _, candidate := range w.liveWorkbenches() {
			checkTree := func(tab *projectTab, tree *projectTree) {
				if tree == nil {
					return
				}
				if rel, ok := projectRelativeFilePath(tree.root.Path, file.Path); ok && len(tree.root.Path) > bestRootLen {
					bestWB, bestTab, bestTree, bestRel, bestRootLen = candidate, tab, tree, rel, len(tree.root.Path)
				}
			}
			for _, tab := range candidate.projectTabs.Get() {
				if tab != nil {
					checkTree(tab, tab.tree)
				}
			}
			checkTree(nil, candidate.project.Get())
		}
		if bestWB != nil && bestTree != nil {
			if bestTab != nil && bestWB.project.Get() != bestTab.tree {
				bestWB.switchProjectTab(bestTab)
			}
			if win := bestWB.cx.CurrentWindow(); win != nil {
				win.Focus()
			}
			bestWB.openEditor(bestTree.root, bestRel, editorOpening{inEditor: true, position: file.editorPosition()})
			continue
		}
		standalone = append(standalone, file)
	}

	if len(standalone) == 0 {
		return
	}
	openStandalone := func(target *workbench) {
		for _, file := range standalone {
			target.openLightFiles([]string{file.Path}, editorOpening{position: file.editorPosition()})
		}
	}
	if !newWindow {
		for _, candidate := range w.liveWorkbenches() {
			if candidate.lightEdit.Get() && !candidate.auxiliaryEditor {
				if win := candidate.cx.CurrentWindow(); win != nil {
					win.Focus()
				}
				openStandalone(candidate)
				return
			}
		}
		if idle := findIdleWorkbench(); idle != nil {
			if win := idle.cx.CurrentWindow(); win != nil {
				win.Focus()
			}
			openStandalone(idle)
			return
		}
	}
	w.lightEditWindow(openStandalone)
}

type desktopLaunchCoordinator struct {
	app               *core.Scope
	main              *core.Window
	primary           *workbench
	pendingOpen       []string
	pendingLaunch     [][]byte
	restoreFullScreen bool
	openWindow        func(cx *core.Scope) core.Node
}

func newDesktopLaunchCoordinator(app *core.Scope) *desktopLaunchCoordinator {
	c := &desktopLaunchCoordinator{app: app}
	c.openWindow = func(cx *core.Scope) core.Node {
		c.main = cx.CurrentWindow()
		registerWorkbenchFonts(cx)
		return c.startupView(cx)
	}
	return c
}

func (c *desktopLaunchCoordinator) applySavedWindowBounds() {
	restored, ok := loadSavedMainWindowBounds(c.app)
	if !ok {
		return
	}
	applyMainWindowBoundsToRuntime(c.app, restored)
	c.restoreFullScreen = restored.FullScreen
}

func (c *desktopLaunchCoordinator) takeRestoreFullScreen() bool {
	restore := c.restoreFullScreen
	c.restoreFullScreen = false
	return restore
}

func (c *desktopLaunchCoordinator) startupView(cx *core.Scope) core.Node {
	return startupViewWithLaunchOptions(cx, c.app, c.takePendingOpen, c.takePendingLaunch, c.takeRestoreFullScreen(), func(w *workbench) {
		c.primary = w
	})
}

func (c *desktopLaunchCoordinator) takePendingOpen() []string {
	out := c.pendingOpen
	c.pendingOpen = nil
	return out
}

func (c *desktopLaunchCoordinator) takePendingLaunch() [][]byte {
	out := c.pendingLaunch
	c.pendingLaunch = nil
	return out
}

func (c *desktopLaunchCoordinator) activeWorkbench() *workbench {
	if c.primary != nil {
		for _, candidate := range c.primary.liveWorkbenches() {
			return candidate
		}
	}
	return nil
}

func (c *desktopLaunchCoordinator) ensureWindowOpen() {
	if c.main != nil && c.main.Closed() {
		restored, ok := loadSavedMainWindowBounds(c.app)
		if ok {
			c.restoreFullScreen = restored.FullScreen
		}
		c.main = desktop.OpenWindow(c.app, mainWindowOptionsFrom(restored, ok, "NativeIDEA"), c.startupView)
		if c.main != nil {
			desktop.SetMainWindow(c.app, c.main)
		}
	}
}

func (c *desktopLaunchCoordinator) wire() {
	desktop.OnLaunchData(c.app, func(data []byte) {
		if len(data) == 0 {
			return
		}
		if target := c.activeWorkbench(); target != nil {
			target.handleLaunchData(data)
			return
		}
		c.pendingLaunch = append(c.pendingLaunch, slices.Clone(data))
		c.ensureWindowOpen()
	})
	desktop.OnOpenFiles(c.app, func(paths []string) {
		if len(paths) == 0 {
			return
		}
		if target := c.activeWorkbench(); target != nil {
			target.openSystemPaths(paths)
			return
		}
		c.pendingOpen = append(c.pendingOpen, paths...)
		c.ensureWindowOpen()
	})
	if c.app.Env().OS() == core.OSMacOS {
		desktop.SetShutdownMode(c.app, desktop.ShutdownOnExplicit)
		desktop.OnReopen(c.app, func() {
			c.ensureWindowOpen()
		})
	}
}
