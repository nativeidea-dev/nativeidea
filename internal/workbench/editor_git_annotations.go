package workbench

import (
	"cmp"
	"context"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	gitAnnotateID               = "vcs.annotate"
	gitAnnotateRevisionID       = "vcs.annotateRevision"
	gitAnnotateRevisionDialogID = "git-annotate-revision-dialog"

	blameHoverOpenDelay  = 250 * time.Millisecond
	blameHoverCloseDelay = 150 * time.Millisecond
	blameDetailsCacheMax = 200
)

type gitAnnotateRevisionDialog struct {
	tab     *buffer
	invoker *core.Ref
}

// formatAnnotationDate formats commit dates for the annotation gutter using
// human-friendly "Today" / "Yesterday" labels for recent calendar days.
func formatAnnotationDate(cx *core.Scope, date, now time.Time, prefs datePreferences) string {
	if date.IsZero() {
		return ""
	}
	localDate := date.In(now.Location())
	y1, m1, d1 := localDate.Date()
	y2, m2, d2 := now.Date()
	tr := locales.For(cx)
	if y1 == y2 && m1 == m2 && d1 == d2 {
		return tr.GitBlameToday()
	}
	yesterday := now.AddDate(0, 0, -1)
	y3, m3, d3 := yesterday.Date()
	if y1 == y3 && m1 == m3 && d1 == d3 {
		return tr.GitBlameYesterday()
	}
	return prefs.day(cx, date, true)
}

func (w *workbench) openGitAnnotateRevisionDialog(tab *buffer) {
	if tab == nil || !w.canAnnotateBuffer(tab) || w.openDialog.Get() != "" {
		return
	}
	w.annotateRevisionDialog = &gitAnnotateRevisionDialog{tab: tab, invoker: core.FocusedRef(w.cx)}
	w.openDialog.Set(gitAnnotateRevisionDialogID)
}

func (w *workbench) openFileWithGitBlame(tree *projectTree, rootRel, repoRel, revision string) {
	if tree == nil || repoRel == "" {
		return
	}
	projectRel := repoRel
	if rootRel != "" && rootRel != "." {
		projectRel = filepath.ToSlash(filepath.Join(rootRel, repoRel))
	}
	w.openEditor(tree.root, filepath.FromSlash(projectRel), editorOpening{
		inEditor: true,
		onReady: func(tab *buffer) {
			if tab == nil || !w.canAnnotateBuffer(tab) {
				return
			}
			tab.annotations.Set(true)
			tab.annotationPopup.Set(nil)
			tab.annotationSelected.Set("")
			if revision != "" {
				tab.annotationHistory.Set([]gitAnnotationRevision{{commit: revision, path: repoRel}})
			} else {
				tab.annotationHistory.Set(nil)
			}
			tab.ref.Focus()
		},
	})
}

func (w *workbench) gitAnnotateRevisionDialogView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	return core.Show{When: func() bool { return w.openDialog.Get() == gitAnnotateRevisionDialogID }, Then: func(cx *core.Scope) core.Node {
		d := w.annotateRevisionDialog
		if d == nil || d.tab == nil {
			return nil
		}
		tree := w.project.Get()
		rev := core.NewSignal(cx, "")
		commits := core.NewSignalFunc(cx, []workspace.GitCommit(nil), nil)
		loading := core.NewSignal(cx, true)
		resolving := core.NewSignal(cx, false)
		loadErr := core.NewSignal(cx, "")
		selectedHash := core.NewSignal(cx, "")
		var resolveCancel context.CancelFunc
		closeDlg := func() {
			if resolveCancel != nil {
				resolveCancel()
				resolveCancel = nil
			}
			w.openDialog.Set("")
		}
		cx.Cleanup(func() {
			if resolveCancel != nil {
				resolveCancel()
				resolveCancel = nil
			}
			if w.annotateRevisionDialog == d {
				w.annotateRevisionDialog = nil
			}
			w.cx.Post(func() {
				if d.invoker != nil && w.openDialog.Get() == "" {
					d.invoker.Focus()
				}
			})
		})
		rootRel, repoRel, hasGitRoot := "", "", false
		if tree != nil {
			rootRel, repoRel, hasGitRoot = resolveFileGitRoot(tree, d.tab.path.GetUntracked())
			if hasGitRoot {
				cx.Effect(func() {
					ctx, cancel := context.WithCancel(cx.Context())
					cx.Cleanup(cancel)
					go func() {
						reqCtx, reqCancel := context.WithTimeout(ctx, 10*time.Second)
						defer reqCancel()
						repo, err := tree.root.GitRootFolder(rootRel)
						if err != nil {
							cx.Post(func() {
								if ctx.Err() == nil {
									loading.Set(false)
									loadErr.Set(w.gitError(err))
								}
							})
							return
						}
						history, err := repo.GitLog(reqCtx, "", repoRel, "", 200)
						cx.Post(func() {
							if ctx.Err() != nil {
								return
							}
							loading.Set(false)
							if err != nil {
								msg := err.Error()
								if strings.Contains(msg, "bad revision 'HEAD'") || strings.Contains(msg, "does not have any commits yet") {
									commits.Set(nil)
									return
								}
								loadErr.Set(w.gitError(err))
								return
							}
							commits.Set(history)
							if len(history) > 0 && strings.TrimSpace(rev.GetUntracked()) == "" {
								selectedHash.Set(history[0].Hash)
							}
						})
					}()
				})
			} else {
				loading.Set(false)
			}
		} else {
			loading.Set(false)
		}

		filtered := core.NewMemoFunc(cx, func() []workspace.GitCommit {
			all := commits.Get()
			q := strings.ToLower(strings.TrimSpace(rev.Get()))
			if q == "" {
				return all
			}
			out := make([]workspace.GitCommit, 0, len(all))
			for _, c := range all {
				if strings.Contains(strings.ToLower(c.Hash), q) ||
					strings.Contains(strings.ToLower(c.Short), q) ||
					strings.Contains(strings.ToLower(c.Subject), q) ||
					strings.Contains(strings.ToLower(c.Author), q) {
					out = append(out, c)
				}
			}
			return out
		}, nil)

		applyResolvedCommit := func(resolvedHash string) {
			d.tab.annotations.Set(true)
			d.tab.annotationPopup.Set(nil)
			d.tab.annotationSelected.Set("")
			d.tab.annotationHistory.Update(func(stack []gitAnnotationRevision) []gitAnnotationRevision {
				return append(slices.Clone(stack), gitAnnotationRevision{commit: resolvedHash})
			})
			w.openDialog.Set("")
			d.tab.ref.Focus()
		}
		applyRevision := func(target string) {
			target = strings.TrimSpace(target)
			if target == "" || resolving.GetUntracked() {
				return
			}
			if tree == nil || !hasGitRoot {
				loadErr.Set(tr.NoGitRepository())
				return
			}
			loadErr.Set("")
			if resolveCancel != nil {
				resolveCancel()
			}
			ctx, cancel := context.WithCancel(cx.Context())
			resolveCancel = cancel
			resolving.Set(true)
			go func() {
				reqCtx, reqCancel := context.WithTimeout(ctx, 10*time.Second)
				defer reqCancel()
				repo, err := tree.root.GitRootFolder(rootRel)
				if err == nil {
					target, err = repo.GitResolveCommitRevision(reqCtx, target)
				}
				cx.Post(func() {
					if ctx.Err() != nil || w.annotateRevisionDialog != d {
						return
					}
					resolving.Set(false)
					if err != nil {
						loadErr.Set(tr.GitRevisionNotFound())
						return
					}
					applyResolvedCommit(target)
				})
			}()
		}
		submit := func() {
			target := strings.TrimSpace(rev.Get())
			if target == "" {
				target = strings.TrimSpace(selectedHash.Get())
			}
			applyRevision(target)
		}

		now := cx.WallTime().Local()
		datePrefs := w.datePreferences.Get()
		historyList := core.List{
			TestID:        "git-annotate-revision.list",
			EstimatedSize: 28,
			Style:         core.Style{Height: core.Pt(240), MinHeight: core.Pt(120)},
			Count:         func() int { return len(filtered.Get()) },
			Key: func(i int) any {
				items := filtered.Get()
				if i < 0 || i >= len(items) {
					return i
				}
				return items[i].Hash
			},
			Row: func(rowScope *core.Scope, listRow core.ListRow) core.Node {
				itemAt := func() (workspace.GitCommit, bool) {
					items := filtered.Get()
					i := listRow.Index()
					if i < 0 || i >= len(items) {
						return workspace.GitCommit{}, false
					}
					return items[i], true
				}
				return core.View{
					TestID:  "git-annotate-revision.row",
					Role:    core.RoleOption,
					NoFocus: true,
					LabelFunc: func() string {
						c, ok := itemAt()
						if !ok {
							return ""
						}
						return c.Short + " " + c.Subject
					},
					Selected: func() bool {
						c, ok := itemAt()
						return ok && selectedHash.Get() == c.Hash
					},
					Style: row.Merge(core.Style{
						Gap:          8,
						Height:       core.Pt(28),
						Padding:      core.Symmetric(0, 8),
						CornerRadius: 4,
						Cursor:       core.CursorPointer,
					}),
					StyleFunc: func() core.Style {
						p := rowScope.Palette()
						c, ok := itemAt()
						if ok && selectedHash.Get() == c.Hash {
							return core.Style{Background: p.Selection, Color: p.Colors["strong"]}
						}
						return core.Style{Hover: &core.Style{Background: p.SurfaceHover}}
					},
					OnPress: func(event core.PressEvent) {
						c, ok := itemAt()
						if !ok {
							return
						}
						selectedHash.Set(c.Hash)
						rev.Set(c.Hash)
						if event.Clicks >= 2 {
							applyRevision(c.Hash)
						}
					},
					Children: []core.Node{
						core.Text{
							ContentFunc: func() string {
								if c, ok := itemAt(); ok {
									return c.Short
								}
								return ""
							},
							MaxLines:  1,
							Style:     core.Style{FontFamily: codeFont, FontSize: labelSize, Width: core.Pt(64), FlexShrink: core.NoShrink},
							StyleFunc: ui.Colored(role(rowScope, "link")),
						},
						core.Text{
							ContentFunc: func() string {
								if c, ok := itemAt(); ok {
									return c.Subject
								}
								return ""
							},
							MaxLines: 1,
							Style:    core.Style{FontSize: bodySize, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
						},
						core.Text{
							ContentFunc: func() string {
								if c, ok := itemAt(); ok {
									return c.Author
								}
								return ""
							},
							MaxLines:  1,
							Style:     core.Style{FontSize: labelSize, MaxWidth: core.Pt(110), FlexShrink: core.NoShrink},
							StyleFunc: ui.Colored(role(rowScope, "textMuted")),
						},
						core.Text{
							ContentFunc: func() string {
								if c, ok := itemAt(); ok && !c.Date.IsZero() {
									return formatAnnotationDate(rowScope, c.Date, now, datePrefs)
								}
								return ""
							},
							MaxLines:  1,
							Style:     core.Style{FontSize: labelSize, Width: core.Pt(78), TextAlign: core.TextAlignRight, FlexShrink: core.NoShrink},
							StyleFunc: ui.Colored(role(rowScope, "textMuted")),
						},
					},
				}
			},
		}

		dialog := centeredDialog(cx, 620)
		dialog.TestID = gitAnnotateRevisionDialogID
		dialog.LabelFunc = tr.GitBlameAnnotateRevisionTitle
		dialog.DefaultOpen = true
		dialog.OnCancel = closeDlg
		dialog.Children = []core.Node{
			centeredDialogTitle(cx, tr.GitBlameAnnotateRevisionTitle, closeDlg, nil),
			core.View{Style: core.Style{Padding: core.All(14), Gap: 8}, Children: []core.Node{
				ui.Input{
					TestID:          "git-annotate-revision.input",
					LabelFunc:       tr.GitBlameAnnotateRevisionTitle,
					PlaceholderFunc: tr.GitBlameAnnotateRevisionPlaceholder,
					Value:           rev.Get,
					OnChange: func(v string) {
						rev.Set(v)
						loadErr.Set("")
						if strings.TrimSpace(v) != "" {
							selectedHash.Set("")
						}
					},
					OnSubmit:      func(string) { submit() },
					NoAutoCorrect: true,
				},
				notice(cx, "git-annotate-revision.error", loadErr),
				core.View{
					Role:      core.RoleListbox,
					LabelFunc: tr.GitBlameRevisionHistory,
					Style:     core.Style{CornerRadius: 6, BorderWidth: 1, Overflow: core.Hidden},
					StyleFunc: func() core.Style {
						return core.Style{Background: role(cx, "surface")(), BorderColor: role(cx, "line")()}
					},
					Children: []core.Node{
						core.Show{When: loading.Get, Then: func(cx *core.Scope) core.Node {
							return core.Text{
								ContentFunc: tr.Loading,
								Style:       core.Style{Padding: core.All(12), FontSize: labelSize},
								StyleFunc:   ui.Colored(role(cx, "textMuted")),
							}
						}},
						core.Show{When: func() bool { return !loading.Get() && len(filtered.Get()) == 0 }, Then: func(cx *core.Scope) core.Node {
							return core.Text{
								TestID:      "git-annotate-revision.empty",
								ContentFunc: tr.GitBlameNoRevisions,
								Style:       core.Style{Padding: core.All(12), FontSize: labelSize},
								StyleFunc:   ui.Colored(role(cx, "textMuted")),
							}
						}},
						core.Show{When: func() bool { return !loading.Get() && len(filtered.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
							return historyList
						}},
					},
				},
				gitDialogButtons(
					ui.Button{TestID: "git-annotate-revision.cancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline, OnPress: closeDlg},
					ui.Button{
						TestID:   "git-annotate-revision.submit",
						TextFunc: tr.AnnotateWithGitBlame,
						Variant:  ui.ButtonPrimary,
						Busy:     resolving.Get,
						Disabled: func() bool {
							return resolving.Get() || (strings.TrimSpace(rev.Get()) == "" && strings.TrimSpace(selectedHash.Get()) == "")
						},
						OnPress: submit,
					},
				),
			}},
		}
		return dialog
	}}
}

type gitAnnotationColorMode string

const (
	gitAnnotationColorAge    gitAnnotationColorMode = "age"
	gitAnnotationColorAuthor gitAnnotationColorMode = "author"
	gitAnnotationColorNone   gitAnnotationColorMode = "none"
)

type gitAnnotationNameMode string

const (
	gitAnnotationNameInitials  gitAnnotationNameMode = "initials"
	gitAnnotationNameLastName  gitAnnotationNameMode = "lastName"
	gitAnnotationNameFirstName gitAnnotationNameMode = "firstName"
	gitAnnotationNameFullName  gitAnnotationNameMode = "fullName"
)

type gitAnnotationMovementMode string

const (
	gitAnnotationMovementNone        gitAnnotationMovementMode = "none"
	gitAnnotationMovementWithinFile  gitAnnotationMovementMode = "withinFile"
	gitAnnotationMovementAcrossFiles gitAnnotationMovementMode = "acrossFiles"
)

type gitAnnotationOptions struct {
	ColorMode        gitAnnotationColorMode    `json:"colorMode"`
	ShowDate         *bool                     `json:"showDate,omitempty"`
	ShowAuthor       *bool                     `json:"showAuthor,omitempty"`
	ShowRevision     bool                      `json:"showRevision"`
	NameMode         gitAnnotationNameMode     `json:"nameMode,omitempty"`
	ShortNames       bool                      `json:"shortNames"`
	IgnoreWhitespace bool                      `json:"ignoreWhitespace"`
	Movement         gitAnnotationMovementMode `json:"movement,omitempty"`
}

func defaultGitAnnotationOptions() gitAnnotationOptions {
	return gitAnnotationOptions{
		ColorMode:  gitAnnotationColorAge,
		ShowDate:   boolPtr(true),
		ShowAuthor: boolPtr(true),
		NameMode:   gitAnnotationNameLastName,
		ShortNames: true,
		Movement:   gitAnnotationMovementNone,
	}
}

func normalizeGitAnnotationOptions(opts gitAnnotationOptions) gitAnnotationOptions {
	hadLegacy := opts.ColorMode != "" && opts.NameMode == "" && opts.ShowDate == nil && opts.ShowAuthor == nil
	switch opts.ColorMode {
	case gitAnnotationColorAge, gitAnnotationColorAuthor, gitAnnotationColorNone:
	default:
		opts.ColorMode = gitAnnotationColorAge
	}
	if opts.ShowDate == nil {
		opts.ShowDate = boolPtr(true)
	}
	if opts.ShowAuthor == nil {
		opts.ShowAuthor = boolPtr(true)
	}
	if !*opts.ShowDate && !*opts.ShowAuthor && !opts.ShowRevision {
		opts.ShowDate = boolPtr(true)
		opts.ShowAuthor = boolPtr(true)
	}
	switch opts.NameMode {
	case gitAnnotationNameInitials, gitAnnotationNameLastName, gitAnnotationNameFirstName, gitAnnotationNameFullName:
	default:
		if hadLegacy && !opts.ShortNames {
			opts.NameMode = gitAnnotationNameFullName
		} else {
			opts.NameMode = gitAnnotationNameLastName
		}
	}
	opts.ShortNames = opts.NameMode != gitAnnotationNameFullName
	switch opts.Movement {
	case gitAnnotationMovementNone, gitAnnotationMovementWithinFile, gitAnnotationMovementAcrossFiles:
	default:
		opts.Movement = gitAnnotationMovementNone
	}
	return opts
}

func (o gitAnnotationOptions) showDate() bool {
	return o.ShowDate == nil || *o.ShowDate
}

func (o gitAnnotationOptions) showAuthor() bool {
	return o.ShowAuthor == nil || *o.ShowAuthor
}

func (o gitAnnotationOptions) visibleColumnCount() int {
	n := 0
	if o.showDate() {
		n++
	}
	if o.showAuthor() {
		n++
	}
	if o.ShowRevision {
		n++
	}
	return n
}

type gitAnnotationRevision struct {
	commit string
	path   string
}

func (r gitAnnotationRevision) shortCommit() string {
	if len(r.commit) > 8 {
		return r.commit[:8]
	}
	return r.commit
}

type gitBlameSnapshot struct {
	lines   []workspace.GitBlameLine
	rootRel string
	repoRel string
	rev     gitAnnotationRevision
	loading bool
	err     string
}

type gitAnnotationPopupState struct {
	tree    *projectTree
	rootRel string
	repoRel string
	line    workspace.GitBlameLine
	anchor  core.Bounds
	version uint64
}

type gitAnnotationHoverState struct {
	tree    *projectTree
	rootRel string
	repoRel string
	line    workspace.GitBlameLine
	anchor  core.Bounds
}

type editorGitAnnotations struct {
	w        *workbench
	tab      *buffer
	editor   *editor.Editor
	snapshot func() gitBlameSnapshot
}

func (w *workbench) canAnnotateBuffer(tab *buffer) bool {
	tree := w.project.Get()
	if tree == nil || tab == nil || tab.disk == nil || tab.input != nil || tab.disk.Kind != workspace.TextFile {
		return false
	}
	if tab.disk.Folder().Path != tree.root.Path {
		return false
	}
	_, _, ok := resolveFileGitRoot(tree, tab.path.Get())
	return ok
}

func (w *workbench) gitAnnotateUnavailable(tr locales.Messages) string {
	if why := w.gitAnyRepositoryRequired(tr); why != "" {
		return why
	}
	tab := w.active.Get()
	if tab == nil || tab.disk == nil || tab.input != nil {
		return tr.RequiresFile()
	}
	if tab.disk.Kind != workspace.TextFile {
		return tr.RequiresTextEditor()
	}
	if !w.canAnnotateBuffer(tab) {
		return tr.NoGitRepository()
	}
	return ""
}

func (w *workbench) toggleGitAnnotations(tab *buffer) {
	if !w.canAnnotateBuffer(tab) {
		return
	}
	next := !tab.annotations.Get()
	tab.annotations.Set(next)
	if !next {
		tab.annotationPopup.Set(nil)
		tab.annotationSelected.Set("")
		tab.annotationHistory.Set(nil)
	}
	tab.ref.Focus()
}

func (w *workbench) closeGitAnnotations(tab *buffer) {
	if tab == nil {
		return
	}
	tab.annotations.Set(false)
	tab.annotationPopup.Set(nil)
	tab.annotationSelected.Set("")
	tab.annotationHistory.Set(nil)
	tab.ref.Focus()
}

func (w *workbench) bindEditorGitAnnotations(cx *core.Scope, tab *buffer, e *editor.Editor) *editorGitAnnotations {
	if tab == nil || tab.disk == nil || tab.input != nil || tab.disk.Kind != workspace.TextFile {
		return nil
	}
	state := core.NewSignalFunc(cx, gitBlameSnapshot{}, func(a, b gitBlameSnapshot) bool {
		return a.rootRel == b.rootRel && a.repoRel == b.repoRel && a.rev == b.rev &&
			a.loading == b.loading && a.err == b.err && slices.Equal(a.lines, b.lines)
	})
	wanted := core.NewMemo(cx, func() bool {
		if tab.annotations.Get() {
			return true
		}
		if goFile(tab.path.Get()) && !e.ReadOnly {
			tab.version.Get()
			if isLargeCodeVisionDocument(tab.text) {
				return false
			}
			p := normalizeInlayHintPreferences(w.inlayHintPreferences.Get())
			return w.codeVisionEnabled() && p.CodeVisionAuthor
		}
		return false
	})
	isActive := core.NewMemo(cx, func() bool { return tab.group.active.Get() == tab })
	type blameCacheKey struct {
		tree       *projectTree
		path       string
		version    uint64
		treeRev    int
		gitRefresh uint64
		gitHead    *workspace.GitHead
		rootRel    string
		repoRel    string
		rev        gitAnnotationRevision
		ignoreWS   bool
		movement   gitAnnotationMovementMode
	}
	var cachedKey blameCacheKey
	var cachedValid bool
	cx.Effect(func() {
		if !wanted.Get() {
			cachedValid = false
			state.Set(gitBlameSnapshot{})
			return
		}
		tree, path, version := w.project.Get(), tab.path.Get(), tab.version.Get()
		if tree == nil || tab.disk == nil || tab.disk.Folder().Path != tree.root.Path {
			cachedValid = false
			state.Set(gitBlameSnapshot{})
			return
		}
		if !isActive.Get() {
			// Preserve cached blame snapshot while tab is inactive so switching
			// back to an unchanged file does not re-run git blame or flicker CodeVision.
			return
		}
		treeRev := tree.revision.Get()
		gitRefresh := tree.git.refresh.Get()
		gitHead := tree.git.head.Get()
		tree.git.roots.Get()
		history := tab.annotationHistory.Get()
		var rev gitAnnotationRevision
		if tab.annotations.Get() && len(history) > 0 {
			rev = history[len(history)-1]
		}
		normOpts := normalizeGitAnnotationOptions(w.gitAnnotationPrefs.Get())
		ignoreWS := normOpts.IgnoreWhitespace
		movement := normOpts.Movement
		rootRel, repoRel, ok := resolveFileGitRoot(tree, path)
		if !ok {
			cachedValid = false
			state.Set(gitBlameSnapshot{err: locales.For(cx).NoGitRepository()})
			return
		}
		key := blameCacheKey{
			tree: tree, path: path, version: version, treeRev: treeRev,
			gitRefresh: gitRefresh, gitHead: gitHead, rootRel: rootRel, repoRel: repoRel,
			rev: rev, ignoreWS: ignoreWS, movement: movement,
		}
		if cachedValid && key == cachedKey {
			return
		}
		textCopy := tab.text
		showAnnotations := tab.annotations.Get()
		prev := state.GetUntracked()
		if prev.rootRel != rootRel || prev.repoRel != repoRel || prev.rev != rev {
			state.Set(gitBlameSnapshot{rootRel: rootRel, repoRel: repoRel, rev: rev, loading: true})
		}

		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		run := func() {
			go func() {
				request, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				repo, err := tree.root.GitRootFolder(rootRel)
				if err != nil {
					cx.Post(func() {
						if ctx.Err() == nil && w.project.Get() == tree && tab.path.Get() == path && tab.version.Get() == version {
							cachedValid = false
							state.Set(gitBlameSnapshot{rootRel: rootRel, repoRel: repoRel, rev: rev, err: w.gitError(err)})
						}
					})
					return
				}
				targetPath := repoRel
				opts := workspace.GitBlameOptions{
					IgnoreWhitespace:           ignoreWS,
					DetectMovementsWithinFile:  movement == gitAnnotationMovementWithinFile,
					DetectMovementsAcrossFiles: movement == gitAnnotationMovementAcrossFiles,
				}
				if rev.commit != "" {
					opts.Revision = rev.commit
					if rev.path != "" {
						targetPath = rev.path
					}
				} else {
					opts.Contents = &textCopy
				}
				blame, err := repo.GitBlameWithOptions(request, targetPath, opts)
				cx.Post(func() {
					if ctx.Err() != nil || w.project.Get() != tree || tab.path.Get() != path || tab.version.Get() != version {
						return
					}
					if err != nil {
						cachedValid = false
						state.Set(gitBlameSnapshot{rootRel: rootRel, repoRel: repoRel, rev: rev, err: formatGitBlameError(cx, err)})
						return
					}
					cachedKey = key
					cachedValid = true
					state.Set(gitBlameSnapshot{lines: blame, rootRel: rootRel, repoRel: repoRel, rev: rev})
				})
			}()
		}
		if showAnnotations {
			run()
		} else {
			cx.AfterFunc(250*time.Millisecond, run)
		}
	})
	return &editorGitAnnotations{w: w, tab: tab, editor: e, snapshot: state.Get}
}

func formatGitBlameError(cx *core.Scope, err error) string {
	tr := locales.For(cx)
	msg := err.Error()
	if strings.Contains(msg, "no such path") || strings.Contains(msg, "fatal: cannot stat path") {
		return tr.GitBlameUntracked()
	}
	return msg
}

func (a *editorGitAnnotations) workingBlame() []workspace.GitBlameLine {
	if a == nil {
		return nil
	}
	snap := a.snapshot()
	if snap.rev.commit != "" {
		return nil
	}
	return snap.lines
}

func isDarkSurface(c core.Color) bool {
	r := float64(uint8(c >> 24))
	g := float64(uint8(c >> 16))
	b := float64(uint8(c >> 8))
	return 0.299*r+0.587*g+0.114*b < 128
}

// Nine-stop Islands project color spectrum mixed at 40% over the editor gutter surface.
var blameColorStops = [...]uint32{
	0x3574f0, // blue
	0x955ae0, // violet
	0x3b92b8, // sky
	0x24a394, // teal
	0xc84d8f, // magenta
	0xe08855, // orange
	0xb08b14, // gold
	0x5fad65, // green
	0xa1a359, // olive
}

const blameTintStrength float32 = 0.40

func lerpRGBHex(a, b uint32, t float64) core.Color {
	t = min(max(t, 0), 1)
	ar, ag, ab := float64((a>>16)&0xff), float64((a>>8)&0xff), float64(a&0xff)
	br, bg, bb := float64((b>>16)&0xff), float64((b>>8)&0xff), float64(b&0xff)
	r := uint32(ar + (br-ar)*t + 0.5)
	g := uint32(ag + (bg-ag)*t + 0.5)
	bl := uint32(ab + (bb-ab)*t + 0.5)
	return core.RGB((r << 16) | (g << 8) | bl)
}

type blameCommitAgeIndex struct {
	minTime, maxTime time.Time
	ranks            map[string]int
	authorRanks      map[string]int
	latestCommit     string
	total            int
}

func buildBlameCommitAgeIndex(lines []workspace.GitBlameLine) blameCommitAgeIndex {
	type commitTime struct {
		hash string
		date time.Time
	}
	seen := make(map[string]time.Time)
	authorSet := make(map[string]struct{})
	for _, l := range lines {
		if !l.Committed() {
			continue
		}
		if prev, exists := seen[l.Commit]; !exists || l.Date.After(prev) {
			seen[l.Commit] = l.Date
		}
		authorSet[l.Author] = struct{}{}
	}
	if len(seen) == 0 {
		return blameCommitAgeIndex{}
	}
	ordered := make([]commitTime, 0, len(seen))
	for h, d := range seen {
		ordered = append(ordered, commitTime{hash: h, date: d})
	}
	slices.SortFunc(ordered, func(a, b commitTime) int {
		if c := a.date.Compare(b.date); c != 0 {
			return c
		}
		return cmp.Compare(a.hash, b.hash)
	})
	ranks := make(map[string]int, len(ordered))
	for i, item := range ordered {
		ranks[item.hash] = i
	}
	authors := make([]string, 0, len(authorSet))
	for a := range authorSet {
		authors = append(authors, a)
	}
	slices.Sort(authors)
	authorRanks := make(map[string]int, len(authors))
	for i, a := range authors {
		authorRanks[a] = i
	}
	return blameCommitAgeIndex{
		minTime:      ordered[0].date,
		maxTime:      ordered[len(ordered)-1].date,
		ranks:        ranks,
		authorRanks:  authorRanks,
		latestCommit: ordered[len(ordered)-1].hash,
		total:        len(ordered),
	}
}

func (idx blameCommitAgeIndex) orderPosition(line workspace.GitBlameLine) float64 {
	if idx.total <= 1 {
		return 1
	}
	return float64(idx.ranks[line.Commit]) / float64(idx.total-1)
}

func gitAnnotationRowColor(idx blameCommitAgeIndex, line workspace.GitBlameLine, mode gitAnnotationColorMode, dark bool) (core.Color, bool) {
	surface := core.RGB(0xffffff)
	if dark {
		surface = core.RGB(0x191a1c)
	}
	return gitAnnotationRowColorOnSurface(idx, line, mode, surface)
}

func gitAnnotationRowColorOnSurface(idx blameCommitAgeIndex, line workspace.GitBlameLine, mode gitAnnotationColorMode, surface core.Color) (core.Color, bool) {
	if !line.Committed() || mode == gitAnnotationColorNone {
		return core.Transparent, false
	}
	switch mode {
	case gitAnnotationColorAuthor:
		slot, ok := idx.authorRanks[line.Author]
		if !ok {
			h := fnv.New32a()
			_, _ = h.Write([]byte(line.Author))
			slot = int(h.Sum32())
		}
		base := core.RGB(blameColorStops[slot%len(blameColorStops)])
		return ui.Mix(surface, base, blameTintStrength), true
	default:
		pos := idx.orderPosition(line) * float64(len(blameColorStops)-1)
		lo := int(pos)
		var base core.Color
		if lo >= len(blameColorStops)-1 {
			base = core.RGB(blameColorStops[len(blameColorStops)-1])
		} else {
			frac := pos - float64(lo)
			base = lerpRGBHex(blameColorStops[lo], blameColorStops[lo+1], frac)
		}
		return ui.Mix(surface, base, blameTintStrength), true
	}
}

func isNameSeparator(r rune) bool {
	switch r {
	case '.', ',', '<', '>', '(', ')', '"', ':', '_', '-':
		return true
	}
	return false
}

func formatAnnotationAuthorName(author string, mode gitAnnotationNameMode) string {
	trimmed := strings.Join(strings.Fields(author), " ")
	if trimmed == "" {
		return ""
	}
	raw := trimmed
	fromEmail := false
	lt := strings.IndexByte(raw, '<')
	gt := strings.IndexByte(raw, '>')
	at := strings.IndexByte(raw, '@')
	if lt >= 0 && lt < at && at < gt {
		email := strings.TrimSpace(raw[lt+1 : gt])
		left := strings.TrimSpace(raw[:lt])
		right := strings.TrimSpace(raw[gt+1:])
		var outsideParts []string
		if left != "" {
			outsideParts = append(outsideParts, left)
		}
		if right != "" {
			outsideParts = append(outsideParts, right)
		}
		outside := strings.Join(outsideParts, " ")
		if outside == "" {
			fromEmail = true
			raw = email
		} else {
			raw = outside
		}
	}
	if mode == gitAnnotationNameFullName {
		return raw
	}
	if idx := strings.IndexByte(raw, '@'); idx > 0 && !strings.ContainsRune(raw, ' ') {
		fromEmail = true
		raw = strings.Map(func(r rune) rune {
			if isNameSeparator(r) {
				return ' '
			}
			return r
		}, raw[:idx])
	}
	parts := strings.Fields(raw)
	if len(parts) == 0 {
		return trimmed
	}
	if mode == gitAnnotationNameInitials {
		var b strings.Builder
		for _, part := range parts {
			for _, tok := range strings.FieldsFunc(part, isNameSeparator) {
				for _, r := range tok {
					b.WriteRune(unicode.ToUpper(r))
					break
				}
			}
		}
		if b.Len() > 0 {
			return b.String()
		}
		return trimmed
	}
	chosen := parts[len(parts)-1]
	if mode == gitAnnotationNameFirstName {
		chosen = parts[0]
	}
	if fromEmail {
		runes := []rune(chosen)
		if len(runes) > 0 && unicode.IsLower(runes[0]) {
			runes[0] = unicode.ToUpper(runes[0])
			chosen = string(runes)
		}
	}
	return chosen
}

func formatAnnotationAuthor(author string, shortNames bool) string {
	if !shortNames {
		return formatAnnotationAuthorName(author, gitAnnotationNameFullName)
	}
	return formatAnnotationAuthorName(author, gitAnnotationNameLastName)
}

func formatAnnotationCoordinate(line workspace.GitBlameLine) string {
	if line.OriginalPath != "" && line.OriginalLine > 0 {
		return line.OriginalPath + ":" + strconv.Itoa(line.OriginalLine)
	}
	if line.OriginalLine > 0 {
		return strconv.Itoa(line.OriginalLine)
	}
	return ""
}

func splitCommitMessage(message string) (subject, body string) {
	trimmed := strings.TrimRightFunc(message, unicode.IsSpace)
	if trimmed == "" {
		return "", ""
	}
	first, rest, found := strings.Cut(trimmed, "\n")
	if !found {
		return first, ""
	}
	return first, strings.TrimLeft(rest, "\r\n")
}

func estimateAnnotationTextWidth(s string, bold bool) core.Points {
	var w float64
	for _, r := range s {
		switch {
		case r >= 0x1100:
			w += 13.4
		case r == ' ' || r == '.' || r == ',' || r == ':' || r == ';' || r == '/' || r == '-' || r == 'i' || r == 'l' || r == '1':
			w += 4.8
		case unicode.IsUpper(r) || unicode.IsDigit(r):
			w += 8.2
		default:
			w += 7.4
		}
	}
	if bold {
		w *= 1.07
	}
	return core.Points(w + 4)
}

type blameColumnLayout struct {
	revWidth    core.Points
	dateWidth   core.Points
	authorWidth core.Points
	totalWidth  core.Points
}

func computeBlameColumnLayout(cx *core.Scope, lines []workspace.GitBlameLine, latestCommit string, opts gitAnnotationOptions, now time.Time, datePrefs datePreferences) blameColumnLayout {
	if len(lines) == 0 {
		return blameColumnLayout{totalWidth: 164}
	}
	nameMode := opts.NameMode
	seen := make(map[string]struct{})
	var maxRev, maxDate, maxAuthor core.Points
	for _, line := range lines {
		if !line.Committed() {
			continue
		}
		if _, ok := seen[line.Commit]; ok {
			continue
		}
		seen[line.Commit] = struct{}{}
		bold := line.Commit == latestCommit
		if opts.ShowRevision {
			if w := estimateAnnotationTextWidth(line.ShortCommit(), bold); w > maxRev {
				maxRev = w
			}
		}
		if opts.showDate() {
			dt := formatAnnotationDate(cx, line.Date, now, datePrefs)
			if w := estimateAnnotationTextWidth(dt, bold); w > maxDate {
				maxDate = w
			}
		}
		if opts.showAuthor() {
			name := formatAnnotationAuthorName(line.Author, nameMode)
			if w := estimateAnnotationTextWidth(name, bold); w > maxAuthor {
				maxAuthor = w
			}
		}
	}
	var out blameColumnLayout
	cols := 0
	var inner core.Points
	if opts.ShowRevision {
		out.revWidth = min(max(maxRev, 62), 78)
		inner += out.revWidth
		cols++
	}
	if opts.showDate() {
		out.dateWidth = min(max(maxDate, 56), 140)
		inner += out.dateWidth
		cols++
	}
	if opts.showAuthor() {
		out.authorWidth = min(max(maxAuthor, 48), 180)
		inner += out.authorWidth
		cols++
	}
	if cols > 1 {
		inner += core.Points(cols-1) * 4
	}
	// Left padding 4 + right padding 8 + 1px border.
	out.totalWidth = max(inner+13, 64)
	return out
}

func blamePopupSurface(cx *core.Scope) core.Style {
	p := cx.Palette()
	return core.Style{
		Background:  p.Colors["popup"],
		BorderColor: p.Colors["popupBorder"],
		Color:       p.Colors["strong"],
		Shadows:     []core.BoxShadow{ui.Shadow(0, 6, 20, 0, p.Colors["popupShadow"])},
	}
}

func (a *editorGitAnnotations) setOptions(update func(*gitAnnotationOptions)) {
	a.w.storeSetting(a.w.gitAnnotationPrefs.Update(func(opts gitAnnotationOptions) gitAnnotationOptions {
		opts = normalizeGitAnnotationOptions(opts)
		update(&opts)
		return normalizeGitAnnotationOptions(opts)
	}))
}

func (a *editorGitAnnotations) pushRevision(commit, path string) {
	if commit == "" {
		return
	}
	a.tab.annotationPopup.Set(nil)
	a.tab.annotationSelected.Set("")
	a.tab.annotationHistory.Update(func(stack []gitAnnotationRevision) []gitAnnotationRevision {
		return append(slices.Clone(stack), gitAnnotationRevision{commit: commit, path: path})
	})
}

func (a *editorGitAnnotations) pushPreviousRevision(line workspace.GitBlameLine) {
	if !line.Committed() || line.PreviousCommit == "" {
		return
	}
	nextPath := line.PreviousPath
	if nextPath == "" {
		nextPath = line.OriginalPath
	}
	a.pushRevision(line.PreviousCommit, nextPath)
}

func (a *editorGitAnnotations) popRevision() {
	a.tab.annotationPopup.Set(nil)
	a.tab.annotationSelected.Set("")
	a.tab.annotationHistory.Update(func(stack []gitAnnotationRevision) []gitAnnotationRevision {
		if len(stack) == 0 {
			return nil
		}
		return slices.Clone(stack[:len(stack)-1])
	})
}

func (a *editorGitAnnotations) resetRevision() {
	a.tab.annotationPopup.Set(nil)
	a.tab.annotationSelected.Set("")
	a.tab.annotationHistory.Set(nil)
}

func (a *editorGitAnnotations) openLineDiff(tree *projectTree, rootRel string, commit, path string) {
	if tree == nil || commit == "" || path == "" {
		return
	}
	change := workspace.GitChange{Path: path}
	a.w.openGitFileDiff(&gitFileDiff{
		tree:     tree,
		key:      "blame\x00" + rootRel + "\x00" + commit + "\x00" + path,
		path:     path,
		rootRel:  rootRel,
		revision: commit,
		id:       "git-file-diff.patch",
		load: func(ctx context.Context) (string, error) {
			repo, err := tree.root.GitRootFolder(rootRel)
			if err != nil {
				return "", err
			}
			return repo.GitCommitPatch(ctx, commit, change)
		},
	})
}

func (a *editorGitAnnotations) contextMenuItems(cx *core.Scope, snap gitBlameSnapshot, line *workspace.GitBlameLine, anchor core.Bounds) []desktop.MenuItem {
	tr := locales.For(cx)
	opts := normalizeGitAnnotationOptions(a.w.gitAnnotationPrefs.Get())
	tree := a.w.project.Get()
	items := []desktop.MenuItem{
		{Label: tr.CloseGitAnnotations(), OnSelect: func() { a.w.closeGitAnnotations(a.tab) }},
	}
	if line != nil && line.Committed() {
		l := *line
		targetPath := l.OriginalPath
		if targetPath == "" {
			targetPath = snap.repoRel
		}
		items = append(items,
			desktop.MenuItem{Label: tr.ShowGitDiff(), OnSelect: func() {
				a.openLineDiff(tree, snap.rootRel, l.Commit, targetPath)
			}},
			desktop.MenuItem{Label: tr.GitCopyRevision(), OnSelect: func() { cx.SetClipboard(l.Commit) }},
			desktop.MenuItem{Separator: true},
			desktop.MenuItem{Label: tr.GitBlameAnnotateRevision(),
				OnSelect: func() { a.w.openGitAnnotateRevisionDialog(a.tab) }},
			desktop.MenuItem{Label: tr.GitBlameAnnotateThisRevision(),
				OnSelect: func() { a.pushRevision(l.Commit, l.OriginalPath) }},
			desktop.MenuItem{Label: tr.GitBlameAnnotatePrevious(), Disabled: l.PreviousCommit == "",
				OnSelect: func() { a.pushPreviousRevision(l) }},
			desktop.MenuItem{Label: tr.GitBlameShowCommitInLog(),
				Disabled: tree == nil || snap.rootRel != ".",
				OnSelect: func() { a.w.showGitCommitInLog(tree, l.Commit) }},
			desktop.MenuItem{Label: tr.GitBlameInspectCommit(), OnSelect: func() {
				a.tab.annotationSelected.Set(l.Commit)
				a.tab.annotationPopup.Set(&gitAnnotationPopupState{
					tree: tree, rootRel: snap.rootRel, repoRel: snap.repoRel,
					line: l, anchor: anchor, version: a.tab.version.GetUntracked(),
				})
			}},
		)
	}
	if len(a.tab.annotationHistory.Get()) > 0 {
		items = append(items,
			desktop.MenuItem{Separator: true},
			desktop.MenuItem{Label: tr.GitBlameReturnCurrent(), OnSelect: a.resetRevision},
		)
	}

	colCount := opts.visibleColumnCount()
	showDate := opts.showDate()
	showAuthor := opts.showAuthor()
	showRevision := opts.ShowRevision

	optionsSubmenu := []desktop.MenuItem{
		{Label: tr.SettingsVcsLogColDate(), Checkable: true, Checked: showDate, Disabled: showDate && colCount == 1,
			OnSelect: func() { a.setOptions(func(o *gitAnnotationOptions) { o.ShowDate = boolPtr(!o.showDate()) }) }},
		{Label: tr.SettingsVcsLogColAuthor(), Checkable: true, Checked: showAuthor, Disabled: showAuthor && colCount == 1,
			OnSelect: func() { a.setOptions(func(o *gitAnnotationOptions) { o.ShowAuthor = boolPtr(!o.showAuthor()) }) }},
		{Label: tr.SvnRevision(), Checkable: true, Checked: showRevision, Disabled: showRevision && colCount == 1,
			OnSelect: func() { a.setOptions(func(o *gitAnnotationOptions) { o.ShowRevision = !o.ShowRevision }) }},
		{Label: tr.GitBlameColors(), Items: []desktop.MenuItem{
			{Label: tr.SettingsVcsLogColAuthor(), Radio: true, Checked: opts.ColorMode == gitAnnotationColorAuthor,
				OnSelect: func() { a.setOptions(func(o *gitAnnotationOptions) { o.ColorMode = gitAnnotationColorAuthor }) }},
			{Label: tr.GitBlameColorOrder(), Radio: true, Checked: opts.ColorMode == gitAnnotationColorAge,
				OnSelect: func() { a.setOptions(func(o *gitAnnotationOptions) { o.ColorMode = gitAnnotationColorAge }) }},
			{Label: tr.HideToolWindowButton(), Radio: true, Checked: opts.ColorMode == gitAnnotationColorNone,
				OnSelect: func() { a.setOptions(func(o *gitAnnotationOptions) { o.ColorMode = gitAnnotationColorNone }) }},
		}},
		{Label: tr.GitBlameNames(), Items: []desktop.MenuItem{
			{Label: tr.GitBlameNameInitials(), Radio: true, Checked: opts.NameMode == gitAnnotationNameInitials,
				OnSelect: func() { a.setOptions(func(o *gitAnnotationOptions) { o.NameMode = gitAnnotationNameInitials }) }},
			{Label: tr.GitBlameNameLastName(), Radio: true, Checked: opts.NameMode == gitAnnotationNameLastName,
				OnSelect: func() { a.setOptions(func(o *gitAnnotationOptions) { o.NameMode = gitAnnotationNameLastName }) }},
			{Label: tr.GitBlameNameFirstName(), Radio: true, Checked: opts.NameMode == gitAnnotationNameFirstName,
				OnSelect: func() { a.setOptions(func(o *gitAnnotationOptions) { o.NameMode = gitAnnotationNameFirstName }) }},
			{Label: tr.GitBlameNameFullName(), Radio: true, Checked: opts.NameMode == gitAnnotationNameFullName,
				OnSelect: func() { a.setOptions(func(o *gitAnnotationOptions) { o.NameMode = gitAnnotationNameFullName }) }},
		}},
		{Separator: true},
		{Label: tr.GitBlameIgnoreWhitespaces(), Checkable: true, Checked: opts.IgnoreWhitespace,
			OnSelect: func() { a.setOptions(func(o *gitAnnotationOptions) { o.IgnoreWhitespace = !o.IgnoreWhitespace }) }},
		{Label: tr.GitBlameDetectMovementsWithinFile(), Checkable: true, Checked: opts.Movement != gitAnnotationMovementNone,
			OnSelect: func() {
				a.setOptions(func(o *gitAnnotationOptions) {
					if o.Movement == gitAnnotationMovementNone {
						o.Movement = gitAnnotationMovementWithinFile
					} else {
						o.Movement = gitAnnotationMovementNone
					}
				})
			}},
		{Label: tr.GitBlameDetectMovementsAcrossFiles(), Checkable: true, Checked: opts.Movement == gitAnnotationMovementAcrossFiles,
			OnSelect: func() {
				a.setOptions(func(o *gitAnnotationOptions) {
					if o.Movement == gitAnnotationMovementAcrossFiles {
						o.Movement = gitAnnotationMovementWithinFile
					} else {
						o.Movement = gitAnnotationMovementAcrossFiles
					}
				})
			}},
	}
	items = append(items,
		desktop.MenuItem{Separator: true},
		desktop.MenuItem{Label: tr.StructureOptions(), Items: optionsSubmenu},
	)
	return items
}

func (a *editorGitAnnotations) revisionBanner(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	return core.Show{
		When: func() bool { return a.tab.annotations.Get() && len(a.tab.annotationHistory.Get()) > 0 },
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: "editor-git-annotations.revision-banner",
				Role:   core.RoleStatus,
				Style:  row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(4, 10), FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					return core.Style{
						Background:  role(cx, "info")().Faded(.14),
						Borders:     core.Edges{Bottom: 1},
						BorderColor: role(cx, "line")(),
					}
				},
				Children: []core.Node{
					icons.View(icons.History, 14, role(cx, "info")),
					core.Text{
						TestID: "editor-git-annotations.revision-label",
						ContentFunc: func() string {
							stack := a.tab.annotationHistory.Get()
							if len(stack) == 0 {
								return ""
							}
							cur := stack[len(stack)-1]
							snap := a.snapshot()
							if cur.path != "" && cur.path != snap.repoRel {
								return tr.GitBlameViewingRevisionPath(cur.shortCommit(), cur.path)
							}
							return tr.GitBlameViewingRevision(cur.shortCommit())
						},
						MaxLines: 1,
						Style:    core.Style{FlexShrink: core.Shrink(1), FontSize: labelSize},
					},
					core.View{Style: fill},
					core.Show{
						When: func() bool { return len(a.tab.annotationHistory.Get()) > 1 },
						Then: func(cx *core.Scope) core.Node {
							return ui.Button{
								TestID:  "editor-git-annotations.revision-back",
								Text:    tr.GitBlameBackRevision(),
								Variant: ui.ButtonGhost,
								OnPress: a.popRevision,
							}
						},
					},
					ui.Button{
						TestID:  "editor-git-annotations.revision-reset",
						Text:    tr.GitBlameReturnCurrent(),
						Variant: ui.ButtonOutline,
						OnPress: a.resetRevision,
					},
					iconButton(cx, "editor-git-annotations.close", tr.CloseGitAnnotations, icons.Close, 20, func() {
						a.w.closeGitAnnotations(a.tab)
					}),
				},
			}
		},
	}
}

func (a *editorGitAnnotations) hoverCardOverlay(
	cx *core.Scope,
	hoverCard *core.Signal[*gitAnnotationHoverState],
	detailsCache map[string]workspace.GitCommitDetails,
	cancelClose func(),
	scheduleClose func(),
	dismissNow func(),
) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		state := hoverCard.Get()
		if state == nil || !state.line.Committed() {
			return nil
		}
		tr := locales.For(cx)
		line := state.line
		cacheKey := state.rootRel + "\x00" + line.Commit
		cached, hasCached := detailsCache[cacheKey]
		details := core.NewSignalFunc(cx, cached, nil)
		if !hasCached && state.tree != nil {
			cx.Effect(func() {
				ctx, cancel := context.WithCancel(cx.Context())
				cx.Cleanup(cancel)
				go func() {
					reqCtx, reqCancel := context.WithTimeout(ctx, 10*time.Second)
					defer reqCancel()
					repo, err := state.tree.root.GitRootFolder(state.rootRel)
					if err != nil {
						return
					}
					res, err := repo.GitCommitDetails(reqCtx, line.Commit)
					if err != nil {
						return
					}
					cx.Post(func() {
						if ctx.Err() != nil {
							return
						}
						if len(detailsCache) >= blameDetailsCacheMax {
							for k := range detailsCache {
								delete(detailsCache, k)
								break
							}
						}
						detailsCache[cacheKey] = res
						details.Set(res)
					})
				}()
			})
		}

		formattedDate := ""
		if !line.Date.IsZero() {
			formattedDate = a.w.datePreferences.Get().format(cx, line.Date, cx.WallTime().Local())
		}
		openCommit := func(core.PressEvent) {
			dismissNow()
			if state.tree != nil && state.rootRel == "." {
				a.w.showGitCommitInLog(state.tree, line.Commit)
				return
			}
			a.tab.annotationSelected.Set(line.Commit)
			a.tab.annotationPopup.Set(&gitAnnotationPopupState{
				tree: state.tree, rootRel: state.rootRel, repoRel: state.repoRel,
				line: line, anchor: state.anchor, version: a.tab.version.GetUntracked(),
			})
		}

		authorLineText := fmt.Sprintf("%s: %s", tr.SettingsVcsLogColAuthor(), line.Author)
		if line.AuthorEmail != "" {
			authorLineText = fmt.Sprintf("%s: %s <%s>", tr.SettingsVcsLogColAuthor(), line.Author, line.AuthorEmail)
		}
		messageText := func() string {
			if msg := details.Get().Message; msg != "" {
				return msg
			}
			return line.Summary
		}
		subjectText := func() string {
			sub, _ := splitCommitMessage(messageText())
			return sub
		}
		bodyText := func() string {
			_, body := splitCommitMessage(messageText())
			return body
		}

		var subjectNode, bodyNode core.Node
		if state.tree != nil {
			subjectNode = core.Show{
				When: func() bool { return subjectText() != "" },
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						TestID:    "editor-git-blame-hover.subject",
						SpansFunc: a.w.gitIssueSpans(cx, state.tree, subjectText),
						Style:     core.Style{Margin: core.Edges{Top: 12}, FontFamily: uiFont, FontSize: bodySize, FontWeight: ui.Semibold, LineHeight: 20},
						StyleFunc: ui.Colored(role(cx, "strong")),
					}
				},
			}
			bodyNode = core.Show{
				When: func() bool { return bodyText() != "" },
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						TestID:    "editor-git-blame-hover.body",
						SpansFunc: a.w.gitIssueSpans(cx, state.tree, bodyText),
						Style:     core.Style{Margin: core.Edges{Top: 8}, FontFamily: uiFont, FontSize: bodySize, LineHeight: 20},
						StyleFunc: ui.Colored(role(cx, "text")),
					}
				},
			}
		} else {
			subjectNode = core.Show{
				When: func() bool { return subjectText() != "" },
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						TestID:      "editor-git-blame-hover.subject",
						ContentFunc: subjectText,
						Style:       core.Style{Margin: core.Edges{Top: 12}, FontFamily: uiFont, FontSize: bodySize, FontWeight: ui.Semibold, LineHeight: 20},
						StyleFunc:   ui.Colored(role(cx, "strong")),
					}
				},
			}
			bodyNode = core.Show{
				When: func() bool { return bodyText() != "" },
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						TestID:      "editor-git-blame-hover.body",
						ContentFunc: bodyText,
						Style:       core.Style{Margin: core.Edges{Top: 8}, FontFamily: uiFont, FontSize: bodySize, LineHeight: 20},
						StyleFunc:   ui.Colored(role(cx, "text")),
					}
				},
			}
		}

		headerChildren := []core.Node{
			core.View{
				Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, Wrap: core.Wrap},
				Children: []core.Node{
					core.Text{
						Content:   "commit",
						Style:     core.Style{FontFamily: uiFont, FontSize: bodySize, LineHeight: 19},
						StyleFunc: ui.Colored(role(cx, "text")),
					},
					base.Button{
						TestID:  "editor-git-blame-hover.hash",
						Label:   line.Commit,
						OnPress: openCommit,
						Style:   core.Style{Cursor: core.CursorPointer, Group: "blame-hover-hash"},
						Children: []core.Node{
							core.Text{
								Content: line.Commit,
								Style: core.Style{
									FontFamily: uiFont,
									FontSize:   bodySize,
									LineHeight: 19,
									GroupStyle: &core.GroupStyle{
										Name:  "blame-hover-hash",
										Hover: &core.Style{TextDecoration: core.TextDecorationUnderline},
									},
								},
								StyleFunc: ui.Colored(role(cx, "link")),
							},
						},
					},
				},
			},
			core.Text{
				TestID:    "editor-git-blame-hover.author",
				Content:   authorLineText,
				Style:     core.Style{FontFamily: uiFont, FontSize: bodySize, LineHeight: 19},
				StyleFunc: ui.Colored(role(cx, "text")),
			},
		}
		if formattedDate != "" {
			headerChildren = append(headerChildren, core.Text{
				TestID:    "editor-git-blame-hover.date",
				Content:   fmt.Sprintf("%s: %s", tr.SettingsVcsLogColDate(), formattedDate),
				Style:     core.Style{FontFamily: uiFont, FontSize: bodySize, LineHeight: 19},
				StyleFunc: ui.Colored(role(cx, "text")),
			})
		}

		return core.Overlay{
			TestID:         "editor-git-blame-hover",
			Role:           core.RoleRegion,
			Label:          tr.GitBlameDetails(),
			AnchorBounds:   func() core.Bounds { return state.anchor },
			Placement:      core.PlaceRight,
			Align:          core.AlignStart,
			Offset:         6,
			Margin:         8,
			PointerEvents:  core.PointerEventsAuto,
			OnMouseEnter:   func(core.MouseEvent) { cancelClose() },
			OnMouseLeave:   func(core.MouseEvent) { scheduleClose() },
			OnPressOutside: func(core.Point) { dismissNow() },
			OnCancel:       dismissNow,
			Style: core.Style{
				Width:        core.Pt(420),
				MaxWidth:     core.Pct(80),
				MaxHeight:    core.Pt(480),
				CornerRadius: 10,
				BorderWidth:  1,
				Overflow:     core.Hidden,
			},
			StyleFunc: func() core.Style { return blamePopupSurface(cx) },
			Children: []core.Node{
				core.Scroll{
					Style: core.Style{MaxHeight: core.Pt(478)},
					Children: []core.Node{
						core.View{
							TestID: "editor-git-blame-hover.content",
							Style:  core.Style{Padding: core.Symmetric(10, 12)},
							Children: []core.Node{
								core.View{Style: core.Style{Gap: 1}, Children: headerChildren},
								subjectNode,
								bodyNode,
							},
						},
					},
				},
			},
		}
	})
}

func (a *editorGitAnnotations) historyPopup(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		popup := a.tab.annotationPopup.Get()
		if popup == nil {
			return nil
		}
		tr := locales.For(cx)
		closePopup := func() {
			a.tab.annotationPopup.Set(nil)
			a.tab.annotationSelected.Set("")
		}
		cx.Effect(func() {
			if !a.tab.annotations.Get() || a.w.active.Get() != a.tab || a.w.openDialog.Get() != "" {
				closePopup()
			}
		})
		details := core.NewSignalFunc(cx, workspace.GitCommitDetails{}, nil)
		loading := core.NewSignal(cx, true)
		errText := core.NewSignal(cx, "")
		cx.Effect(func() {
			ctx, cancel := context.WithCancel(cx.Context())
			cx.Cleanup(cancel)
			loading.Set(true)
			errText.Set("")
			go func() {
				reqCtx, reqCancel := context.WithTimeout(ctx, 10*time.Second)
				defer reqCancel()
				repo, err := popup.tree.root.GitRootFolder(popup.rootRel)
				if err != nil {
					cx.Post(func() {
						if ctx.Err() == nil {
							loading.Set(false)
							errText.Set(a.w.gitError(err))
						}
					})
					return
				}
				res, err := repo.GitCommitDetails(reqCtx, popup.line.Commit)
				cx.Post(func() {
					if ctx.Err() != nil {
						return
					}
					loading.Set(false)
					if err != nil {
						errText.Set(a.w.gitError(err))
						return
					}
					details.Set(res)
				})
			}()
		})
		line := popup.line
		coord := formatAnnotationCoordinate(line)
		authorLine := line.Author
		if line.AuthorEmail != "" {
			authorLine = fmt.Sprintf("%s <%s>", line.Author, line.AuthorEmail)
		}
		formattedDate := ""
		if !line.Date.IsZero() {
			formattedDate = a.w.datePreferences.Get().format(cx, line.Date, cx.WallTime().Local())
		}
		targetDiffPath := line.OriginalPath
		if targetDiffPath == "" {
			targetDiffPath = popup.repoRel
		}
		return core.Overlay{
			TestID:         "editor-git-blame-popup",
			Role:           core.RoleRegion,
			Label:          tr.GitBlameDetails(),
			AnchorBounds:   func() core.Bounds { return popup.anchor },
			Placement:      core.PlaceRight,
			Align:          core.AlignStart,
			Offset:         6,
			Margin:         8,
			PointerEvents:  core.PointerEventsAuto,
			OnPressOutside: func(core.Point) { closePopup() },
			OnCancel: func() {
				closePopup()
				a.tab.ref.Focus()
			},
			Style:     core.Style{Width: core.Pt(420), MaxWidth: core.Pct(90), MaxHeight: core.Pt(440), CornerRadius: 10, BorderWidth: 1, Overflow: core.Hidden},
			StyleFunc: func() core.Style { return blamePopupSurface(cx) },
			Children: []core.Node{
				core.View{
					Style: core.Style{Padding: core.All(10), Gap: 8},
					Children: []core.Node{
						// Header: short commit hash, date, close button
						core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
							core.Text{
								TestID:  "editor-git-blame-popup.hash",
								Content: line.ShortCommit(),
								Style:   core.Style{FontFamily: codeFont, FontSize: labelSize, FontWeight: ui.Semibold, Padding: core.Symmetric(2, 6), CornerRadius: 4},
								StyleFunc: func() core.Style {
									return core.Style{Background: role(cx, "accent")().Faded(.16), Color: role(cx, "link")()}
								},
							},
							core.Text{
								TestID:    "editor-git-blame-popup.date",
								Content:   formattedDate,
								MaxLines:  1,
								Style:     core.Style{FlexShrink: core.Shrink(1), FontSize: labelSize},
								StyleFunc: ui.Colored(role(cx, "textMuted")),
							},
							core.View{Style: fill},
							iconButton(cx, "editor-git-blame-popup.close", tr.Close, icons.Close, 20, func() {
								closePopup()
								a.tab.ref.Focus()
							}),
						}},
						// Author and source coordinate metadata
						core.View{Style: core.Style{Gap: 2}, Children: []core.Node{
							core.Text{
								TestID:   "editor-git-blame-popup.author",
								Content:  authorLine,
								MaxLines: 1,
								Style:    core.Style{FontWeight: ui.Semibold, FontSize: bodySize},
							},
							core.Show{When: func() bool { return coord != "" }, Then: func(cx *core.Scope) core.Node {
								return core.Text{
									TestID:    "editor-git-blame-popup.coordinate",
									Content:   tr.GitBlameSourceCoordinate(line.OriginalPath, strconv.Itoa(line.OriginalLine)),
									MaxLines:  1,
									Style:     core.Style{FontFamily: codeFont, FontSize: labelSize},
									StyleFunc: ui.Colored(role(cx, "secondary")),
								}
							}},
						}},
						// Commit message
						core.Scroll{
							Style: core.Style{MaxHeight: core.Pt(110), Padding: core.All(6), CornerRadius: 4},
							StyleFunc: func() core.Style {
								return core.Style{Background: role(cx, "surface")(), Borders: core.Edges{Top: 1, Bottom: 1, Left: 1, Right: 1}, BorderColor: role(cx, "line")()}
							},
							Children: []core.Node{
								core.Text{
									TestID: "editor-git-blame-popup.message",
									SpansFunc: a.w.gitIssueSpans(cx, popup.tree, func() string {
										if msg := details.Get().Message; msg != "" {
											return msg
										}
										return line.Summary
									}),
									Style: core.Style{FontSize: bodySize},
								},
							},
						},
						notice(cx, "editor-git-blame-popup.error", errText),
						// Affected files list
						core.Dynamic(func(cx *core.Scope) core.Node {
							if loading.Get() {
								return core.Text{Content: tr.Loading(), Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
							}
							changes := details.Get().Changes
							if len(changes) == 0 {
								return nil
							}
							countLabel := tr.GitBlameAffectedFiles(strconv.Itoa(len(changes)))
							if len(changes) == 1 {
								countLabel = tr.GitBlameOneAffectedFile()
							}
							var fileRows []core.Node
							for _, change := range changes {
								ch := change
								display := filepath.ToSlash(ch.Path)
								if ch.Original != "" {
									display = filepath.ToSlash(ch.Original) + " → " + display
								}
								fileRows = append(fileRows, base.Button{
									TestID:    "editor-git-blame-popup.file",
									Label:     display,
									Style:     row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(2, 6), CornerRadius: 4, Height: core.Pt(22)}),
									StyleFunc: func() core.Style { return hoverStyle(cx) },
									OnPress: func(core.PressEvent) {
										closePopup()
										a.openLineDiff(popup.tree, popup.rootRel, line.Commit, ch.Path)
									},
									Children: []core.Node{
										a.w.fileIconView(cx, "", func() string { return ch.Path }, 14, role(cx, "textMuted")),
										core.Text{Content: display, MaxLines: 1, Style: core.Style{FlexShrink: core.Shrink(1), FontSize: labelSize}},
									},
								})
							}
							return core.View{TestID: "editor-git-blame-popup.files", Style: core.Style{Gap: 4}, Children: []core.Node{
								core.Text{Content: countLabel, Style: core.Style{FontSize: labelSize, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "secondary"))},
								core.Scroll{Style: core.Style{MaxHeight: core.Pt(104)}, Children: []core.Node{
									core.View{Style: core.Style{Gap: 1}, Children: fileRows},
								}},
							}}
						}),
						// Action buttons
						core.View{Style: row.Merge(core.Style{Gap: 6, Wrap: core.Wrap, Padding: core.Edges{Top: 4}}),
							StyleFunc: func() core.Style {
								return core.Style{Borders: core.Edges{Top: 1}, BorderColor: role(cx, "line")()}
							},
							Children: []core.Node{
								ui.Button{
									TestID:  "editor-git-blame-popup.show-diff",
									Text:    tr.ShowGitDiff(),
									Variant: ui.ButtonOutline,
									OnPress: func() {
										closePopup()
										a.openLineDiff(popup.tree, popup.rootRel, line.Commit, targetDiffPath)
									},
								},
								ui.Button{
									TestID:   "editor-git-blame-popup.annotate-previous",
									Text:     tr.GitBlameAnnotatePrevious(),
									Variant:  ui.ButtonOutline,
									Disabled: func() bool { return line.PreviousCommit == "" },
									OnPress:  func() { a.pushPreviousRevision(line) },
								},
								ui.Button{
									TestID:  "editor-git-blame-popup.copy-revision",
									Text:    tr.GitCopyRevision(),
									Variant: ui.ButtonGhost,
									OnPress: func() { cx.SetClipboard(line.Commit) },
								},
								core.Show{When: func() bool { return popup.tree != nil && popup.rootRel == "." }, Then: func(cx *core.Scope) core.Node {
									return ui.Button{
										TestID:  "editor-git-blame-popup.show-log",
										Text:    tr.GitBlameShowInLog(),
										Variant: ui.ButtonGhost,
										OnPress: func() {
											closePopup()
											a.w.showGitCommitInLog(popup.tree, line.Commit)
										},
									}
								}},
							}},
					},
				},
			},
		}
	})
}

func (a *editorGitAnnotations) wrap(cx *core.Scope, content core.View) core.Node {
	if a == nil {
		return content
	}
	ref := new(core.Ref)
	columnBounds := core.NewSignal(cx, core.Bounds{})
	hoveredCommit := core.NewSignal(cx, "")
	hoverCard := core.NewSignal(cx, (*gitAnnotationHoverState)(nil))
	detailsCache := make(map[string]workspace.GitCommitDetails)
	b := a.tab
	tr := locales.For(cx)

	var openTimer, closeTimer func() bool
	cancelTimers := func() {
		if openTimer != nil {
			openTimer()
			openTimer = nil
		}
		if closeTimer != nil {
			closeTimer()
			closeTimer = nil
		}
	}
	cancelClose := func() {
		if closeTimer != nil {
			closeTimer()
			closeTimer = nil
		}
	}
	dismissHoverNow := func() {
		cancelTimers()
		hoveredCommit.Set("")
		hoverCard.Set(nil)
	}
	scheduleHoverClose := func() {
		if openTimer != nil {
			openTimer()
			openTimer = nil
		}
		cancelClose()
		closeTimer = cx.AfterFunc(blameHoverCloseDelay, func() {
			closeTimer = nil
			hoveredCommit.Set("")
			hoverCard.Set(nil)
		})
	}
	scheduleHoverOpen := func(next *gitAnnotationHoverState) {
		cancelClose()
		if next == nil || !next.line.Committed() {
			if openTimer != nil {
				openTimer()
				openTimer = nil
			}
			hoveredCommit.Set("")
			scheduleHoverClose()
			return
		}
		hoveredCommit.Set(next.line.Commit)
		if b.annotationPopup.GetUntracked() != nil {
			return
		}
		if cur := hoverCard.GetUntracked(); cur != nil {
			if cur.line.Commit != next.line.Commit || cur.anchor != next.anchor {
				if openTimer != nil {
					openTimer()
					openTimer = nil
				}
				hoverCard.Set(next)
			}
			return
		}
		if openTimer != nil {
			openTimer()
		}
		openTimer = cx.AfterFunc(blameHoverOpenDelay, func() {
			openTimer = nil
			if b.annotations.GetUntracked() && b.annotationPopup.GetUntracked() == nil && a.w.active.GetUntracked() == b {
				hoverCard.Set(next)
			}
		})
	}
	cx.Cleanup(cancelTimers)

	// Dismiss hover card cleanly on scroll, edit, tab switch, dialog open, or closing annotations.
	cx.Effect(func() {
		b.viewChanged.Get()
		b.version.Get()
		if hoverCard.GetUntracked() != nil || hoveredCommit.GetUntracked() != "" {
			dismissHoverNow()
		}
	})
	cx.Effect(func() {
		if !b.annotations.Get() || a.w.active.Get() != b || a.w.openDialog.Get() != "" || b.annotationPopup.Get() != nil {
			dismissHoverNow()
		}
	})

	layoutMemo := core.NewMemo(cx, func() blameColumnLayout {
		snap := a.snapshot()
		opts := normalizeGitAnnotationOptions(a.w.gitAnnotationPrefs.Get())
		ageIdx := buildBlameCommitAgeIndex(snap.lines)
		return computeBlameColumnLayout(cx, snap.lines, ageIdx.latestCommit, opts, cx.WallTime().Local(), a.w.datePreferences.Get())
	})

	column := core.Show{When: b.annotations.Get, Then: func(cx *core.Scope) core.Node {
		return core.View{
			TestID:       "editor-git-annotations",
			Ref:          ref,
			Role:         core.RoleRegion,
			Label:        tr.AnnotateWithGitBlame(),
			OnLayout:     func(bounds core.Bounds) { columnBounds.Set(bounds) },
			OnMouseLeave: func(core.MouseEvent) { scheduleHoverClose() },
			Style:        core.Style{FlexShrink: core.NoShrink, Overflow: core.Hidden},
			StyleFunc: func() core.Style {
				layout := layoutMemo.Get()
				return core.Style{
					Width:       core.Pt(layout.totalWidth),
					Background:  role(cx, "editorSurface")(),
					Borders:     core.Edges{Right: 1},
					BorderColor: role(cx, "editorGutterBorder")(),
				}
			},
			OnContextMenu: func(event core.ContextMenuEvent) {
				dismissHoverNow()
				snap := a.snapshot()
				showPopupMenu(cx, a.contextMenuItems(cx, snap, nil, core.Bounds{}), event.PagePosition, nil)
			},
			Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
				b.viewChanged.Get()
				columnBounds.Get()
				snap := a.snapshot()
				opts := normalizeGitAnnotationOptions(a.w.gitAnnotationPrefs.Get())
				colLayout := layoutMemo.Get()
				if snap.loading && len(snap.lines) == 0 {
					return core.Text{
						TestID:    "editor-git-annotations.status",
						Content:   tr.Loading(),
						Style:     core.Style{Padding: core.All(8), FontSize: labelSize},
						StyleFunc: ui.Colored(role(cx, "textMuted")),
					}
				}
				if snap.err != "" && len(snap.lines) == 0 {
					return core.Text{
						TestID:    "editor-git-annotations.error",
						Content:   snap.err,
						Style:     core.Style{Padding: core.All(8), FontSize: labelSize},
						StyleFunc: ui.Colored(role(cx, "textMuted")),
					}
				}
				frame, attached := ref.Bounds()
				if !attached {
					return nil
				}
				visible := b.ref.VisibleRange()
				ageIndex := buildBlameCommitAgeIndex(snap.lines)
				now := cx.WallTime().Local()
				datePrefs := a.w.datePreferences.Get()
				fontFamily := a.w.interfaceStyle(0).FontFamily
				var rows core.Group
				for i, line := range snap.lines {
					if i < visible.Start.Line || i > visible.End.Line || !b.refLineVisible(i) {
						continue
					}
					boxes := b.ref.RangeBounds(editor.Range{Start: editor.Position{Line: i}, End: editor.Position{Line: i + 1}})
					if len(boxes) == 0 {
						continue
					}
					rowTop := boxes[0].Page.Origin.Y - frame.Origin.Y
					rowAnchor := core.Bounds{
						Origin: core.Point{X: frame.Origin.X, Y: frame.Origin.Y + rowTop},
						Size:   core.Size{Width: frame.Size.Width, Height: a.editor.LineHeight},
					}
					isLatest := line.Committed() && line.Commit == ageIndex.latestCommit

					fullLabel := ""
					var cellNodes []core.Node
					if line.Committed() {
						var labelParts []string
						if opts.ShowRevision {
							revText := line.ShortCommit()
							labelParts = append(labelParts, revText)
							cellNodes = append(cellNodes, core.Text{
								Content:  revText,
								MaxLines: 1,
								Style:    core.Style{Width: core.Pt(colLayout.revWidth), FlexShrink: core.NoShrink},
							})
						}
						if opts.showDate() {
							dateText := formatAnnotationDate(cx, line.Date, now, datePrefs)
							labelParts = append(labelParts, dateText)
							cellNodes = append(cellNodes, core.Text{
								Content:  dateText,
								MaxLines: 1,
								Style:    core.Style{Width: core.Pt(colLayout.dateWidth), FlexShrink: core.NoShrink},
							})
						}
						if opts.showAuthor() {
							name := formatAnnotationAuthorName(line.Author, opts.NameMode)
							labelParts = append(labelParts, name)
							cellNodes = append(cellNodes, core.Text{
								Content:  name,
								MaxLines: 1,
								Style:    core.Style{Width: core.Pt(colLayout.authorWidth), FlexShrink: core.NoShrink},
							})
						}
						fullLabel = strings.Join(labelParts, "  ")
					}

					l := line
					anchor := rowAnchor
					baseStyle := core.Style{
						Position:   core.Absolute,
						Left:       core.Pt(0),
						Width:      core.Pct(100),
						Top:        core.Pt(rowTop),
						Height:     core.Pt(a.editor.LineHeight),
						Direction:  core.Row,
						AlignItems: core.AlignCenter,
						Gap:        4,
						Padding:    core.Edges{Left: 4, Right: 8},
						FontFamily: fontFamily,
						FontSize:   bodySize,
						LineHeight: a.editor.LineHeight,
					}
					if isLatest {
						baseStyle.FontWeight = ui.Bold
					}
					if l.Committed() {
						baseStyle.Cursor = core.CursorPointer
					}
					rows = append(rows, core.View{
						TestID: "editor-git-annotation",
						Role:   core.RoleButton,
						Label:  fullLabel,
						Style:  baseStyle,
						StyleFunc: func() core.Style {
							editorSurface := role(cx, "editorSurface")()
							strongColor := role(cx, "strong")()
							textColor := role(cx, "text")()
							secondaryColor := role(cx, "secondary")()
							rowBG, hasColor := gitAnnotationRowColorOnSurface(ageIndex, l, opts.ColorMode, editorSurface)
							hoverHash := hoveredCommit.Get()
							selectedCommit := b.annotationSelected.Get()
							isHighlighted := l.Committed() && ((hoverHash != "" && l.Commit == hoverHash) || (selectedCommit != "" && l.Commit == selectedCommit))
							fg := secondaryColor
							if isLatest {
								fg = textColor
							}
							bg := rowBG
							if isHighlighted {
								fg = strongColor
								if hasColor {
									bg = ui.Mix(rowBG, strongColor, 0.10)
								} else {
									uncoloredHoverBase := ui.Mix(editorSurface, strongColor, 0.06)
									bg = ui.Mix(uncoloredHoverBase, strongColor, 0.10)
								}
							}
							return core.Style{Background: bg, Color: fg}
						},
						OnMouseEnter: func(core.MouseEvent) {
							if !l.Committed() {
								scheduleHoverOpen(nil)
								return
							}
							scheduleHoverOpen(&gitAnnotationHoverState{
								tree:    a.w.project.Get(),
								rootRel: snap.rootRel,
								repoRel: snap.repoRel,
								line:    l,
								anchor:  anchor,
							})
						},
						OnPress: func(core.PressEvent) {
							dismissHoverNow()
							if !l.Committed() {
								return
							}
							b.annotationSelected.Set(l.Commit)
							b.annotationPopup.Set(&gitAnnotationPopupState{
								tree:    a.w.project.Get(),
								rootRel: snap.rootRel,
								repoRel: snap.repoRel,
								line:    l,
								anchor:  anchor,
								version: b.version.GetUntracked(),
							})
						},
						OnContextMenu: func(event core.ContextMenuEvent) {
							dismissHoverNow()
							showPopupMenu(cx, a.contextMenuItems(cx, snap, &l, anchor), event.PagePosition, nil)
						},
						Children: cellNodes,
					})
				}
				return rows
			})},
		}
	}}
	return core.View{
		Style: fill.Merge(core.Style{Overflow: core.Hidden}),
		Children: []core.Node{
			a.revisionBanner(cx),
			core.View{
				Style: fill.Merge(core.Style{Direction: core.Row, AlignItems: core.AlignStretch, Overflow: core.Hidden}),
				Children: []core.Node{
					column,
					core.View{
						Style:    fill.Merge(core.Style{Overflow: core.Hidden}),
						Children: []core.Node{content},
					},
				},
			},
			a.hoverCardOverlay(cx, hoverCard, detailsCache, cancelClose, scheduleHoverClose, dismissHoverNow),
			a.historyPopup(cx),
		},
	}
}
