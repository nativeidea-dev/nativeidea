package workbench

import (
	"context"
	"path/filepath"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/dartls"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

type dartSession struct {
	ready  chan struct{}
	client *dartls.Client
	err    error
}

func (w *workbench) startDartSession(tree *projectTree) *dartSession {
	if tree == nil || tree.tools == nil {
		return nil
	}
	owner, root := tree.tools, tree.root.Path
	if active := tree.dartService.GetUntracked(); active != nil {
		select {
		case <-active.ready:
			if active.client == nil {
				tree.dartService.Set(nil)
			} else {
				select {
				case <-active.client.Done():
				default:
					return active
				}
			}
		default:
			return active
		}
	}
	dartPrefs := w.effectiveFlutterDartPreferences(root)
	if !dartPrefs.EnableDartSupport || !dartPrefs.AnalysisServerEnabled {
		return nil
	}
	configuredDart := ""
	if dartPrefs.FlutterSDKPath != "" || dartPrefs.DartSDKPath != "" {
		configuredDart = workspace.ResolveDartExecutable(root, dartPrefs.FlutterSDKPath, dartPrefs.DartSDKPath)
	}
	session := &dartSession{ready: make(chan struct{})}
	tree.dartService.Set(session)
	go func() {
		client, err := dartls.StartWithExecutable(owner, root, configuredDart, func(published dartls.PublishedDocument) {
			w.receiveDartClosingLabels(tree, session, published)
		})
		session.client, session.err = client, err
		close(session.ready)
		if err != nil {
			w.cx.Post(func() {
				if w.project.Get() == tree && tree.dartService.Get() == session {
					tree.dartService.Set(nil)
				}
			})
			return
		}
		<-client.Done()
		w.cx.Post(func() {
			if w.project.Get() == tree && tree.dartService.Get() == session {
				for _, tab := range w.allTabs() {
					if tab.disk != nil && tab.disk.Folder().Path == tree.root.Path {
						tab.dartClosingLabels.Set(dartls.ClosingLabelSnapshot{})
					}
				}
			}
		})
	}()
	return session
}

func (s *dartSession) wait(ctx context.Context) (*dartls.Client, error) {
	if s == nil {
		return nil, workspace.ErrRestricted
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.ready:
		return s.client, s.err
	}
}

func (w *workbench) receiveDartClosingLabels(tree *projectTree, session *dartSession, published dartls.PublishedDocument) {
	w.cx.Post(func() {
		if w.project.Get() != tree || tree.dartService.Get() != session || tree.tools == nil || !tree.trusted.Get() || session.client == nil {
			return
		}
		path, ok := session.client.RelativePath(published.URI)
		if !ok {
			return
		}
		dartPrefs := w.effectiveFlutterDartPreferences(tree.root.Path)
		preferences := normalizeInlayHintPreferences(w.inlayHintPreferences.Get())
		if !dartPrefs.EnableDartSupport || !dartPrefs.AnalysisServerEnabled ||
			!preferences.Enabled || !preferences.ClosingLabels || !preferences.inlayHintsLanguageEnabled("dart") {
			return
		}
		hints := dartls.ClosingLabelHints(published.Text, published.Labels)
		for _, tab := range w.allTabs() {
			if tab.disk != nil && tab.disk.Folder().Path == tree.root.Path && tab.fileType == "dart" &&
				tab.path.Get() == path && tab.version.Get() == published.Revision && !tab.disk.ReadOnly {
				tab.dartClosingLabels.Set(dartls.ClosingLabelSnapshot{Path: path, Revision: published.Revision, Hints: hints})
			}
		}
	})
}

func (w *workbench) bindDartClosingLabels(cx *core.Scope, tab *buffer, e *editor.Editor) {
	if e.Language != "dart" || tab.isSystemReadOnly() || tab.disk == nil {
		return
	}
	var requestCancel context.CancelFunc
	var openedSession *dartSession
	var openedTree *projectTree
	var openedPath string
	var openedRevision uint64
	closeDocument := func(session *dartSession, tree *projectTree, path string, revision uint64) {
		if session == nil || tree == nil || path == "" {
			return
		}
		owner := tree.tools
		if owner == nil {
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(owner, 2*time.Second)
			defer cancel()
			client, err := session.wait(ctx)
			if err == nil && client != nil {
				_ = client.CloseDocument(ctx, path, revision)
			}
		}()
	}
	cx.Cleanup(func() {
		if requestCancel != nil {
			requestCancel()
		}
		closeDocument(openedSession, openedTree, openedPath, openedRevision)
	})
	cx.Effect(func() {
		if requestCancel != nil {
			requestCancel()
		}
		path, revision, source := tab.path.Get(), tab.version.Get(), tab.text
		tab.dartClosingLabels.Set(dartls.ClosingLabelSnapshot{Path: path, Revision: revision})
		tree := w.project.Get()
		var dartPrefs workspace.FlutterDartSettings
		if tree != nil {
			dartPrefs = w.effectiveFlutterDartPreferences(tree.root.Path)
		} else {
			w.flutterDartSettings.Get()
		}
		preferences := normalizeInlayHintPreferences(w.inlayHintPreferences.Get())
		active := tree != nil && tree.trusted.Get() && tree.tools != nil && tab.group.active.Get() == tab &&
			tab.disk.Folder().Path == tree.root.Path && filepath.IsLocal(path) &&
			dartPrefs.EnableDartSupport && dartPrefs.AnalysisServerEnabled &&
			preferences.Enabled && preferences.ClosingLabels && preferences.inlayHintsLanguageEnabled("dart")
		if !active {
			closeDocument(openedSession, openedTree, openedPath, openedRevision)
			openedSession, openedTree, openedPath, openedRevision = nil, nil, "", 0
			return
		}
		session := w.startDartSession(tree)
		if session == nil {
			return
		}
		if openedSession != nil && (openedSession != session || openedTree != tree || openedPath != path) {
			closeDocument(openedSession, openedTree, openedPath, openedRevision)
		}
		openedSession, openedTree, openedPath, openedRevision = session, tree, path, revision
		ctx, cancel := context.WithCancel(cx.Context())
		requestCancel = cancel
		cx.AfterFunc(250*time.Millisecond, func() {
			if ctx.Err() != nil {
				return
			}
			go func() {
				request, cancel := context.WithTimeout(ctx, 20*time.Second)
				defer cancel()
				client, err := session.wait(request)
				if err != nil || request.Err() != nil {
					return
				}
				_ = client.SyncDocument(request, path, revision, source)
			}()
		})
	})
	decorations := e.Decorations
	e.Decorations = func() []editor.Decoration {
		marks := decorations()
		snapshot := tab.dartClosingLabels.Get()
		if snapshot.Path != tab.path.Get() || snapshot.Revision != tab.version.Get() {
			return marks
		}
		for _, hint := range snapshot.Hints {
			at := editor.Position{Line: hint.Line, Column: hint.Column}
			marks = append(marks, editor.Decoration{
				Range: editor.Range{Start: at, End: at}, Inlay: hint.Label, InlaySide: editor.InlayAfter,
				Style: core.Style{Color: role(cx, "editorUsageHint")(), Padding: core.Edges{Left: 3}},
			})
		}
		return marks
	}
}
