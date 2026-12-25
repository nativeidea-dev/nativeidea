package workbench

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/diff"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const gitInteractiveRebaseID = "git-interactive-rebase"

type gitInteractiveRebaseDialog struct {
	tree    *projectTree
	invoker *core.Ref
	target  workspace.GitCommit
	review  workspace.GitInteractiveRebaseReview
}

func (w *workbench) openGitInteractiveRebase(tree *projectTree, target workspace.GitCommit) {
	if !w.canApplyGitLogCommits(tree, []workspace.GitCommit{target}) || tree.git.head.Get().Branch == "" {
		return
	}
	ctx := tree.tools
	invoker := core.FocusedRef(w.cx)
	go func() {
		review, err := tree.root.GitReviewInteractiveRebase(ctx, target.Hash)
		w.cx.Post(func() {
			if ctx.Err() != nil || !w.canApplyGitLogCommits(tree, []workspace.GitCommit{target}) {
				return
			}
			tr := locales.For(w.cx)
			if err != nil {
				w.notify(tree, icons.Warning, tr.GitInteractiveRebaseAction(), w.gitDropError(err))
				return
			}
			w.gitInteractiveRebaseDialog = &gitInteractiveRebaseDialog{tree: tree, invoker: invoker, target: target, review: review}
			w.openDialog.Set(gitInteractiveRebaseID)
		})
	}()
}

func (w *workbench) closeGitInteractiveRebase(d *gitInteractiveRebaseDialog) {
	if w.gitInteractiveRebaseDialog != d || w.openDialog.Get() != gitInteractiveRebaseID {
		return
	}
	w.gitInteractiveRebaseDialog = nil
	w.openDialog.Set("")
	w.cx.Post(func() {
		if w.project.Get() == d.tree && w.openDialog.Get() == "" && d.invoker != nil {
			d.invoker.Focus()
		}
	})
}

func (w *workbench) gitInteractiveRebaseView(cx *core.Scope) core.Node {
	return core.Show{When: func() bool {
		return w.openDialog.Get() == gitInteractiveRebaseID && w.gitInteractiveRebaseDialog != nil
	}, Then: func(cx *core.Scope) core.Node {
		d, tr := w.gitInteractiveRebaseDialog, locales.For(cx)
		if d == nil {
			return nil
		}
		initialPlan := d.review.InitialPlan()
		initialSelected := ""
		if len(initialPlan) > 0 {
			initialSelected = initialPlan[0].Commit.Hash
		}
		entries := core.NewSignalFunc(cx, initialPlan, func(a, b []workspace.GitInteractiveRebaseEntry) bool { return slices.Equal(a, b) })
		selectedHash := core.NewSignal(cx, initialSelected)
		messages := make(map[string]*core.Signal[string], len(initialPlan))
		for _, entry := range initialPlan {
			messages[entry.Commit.Hash] = core.NewSignal(cx, entry.Commit.Message)
		}
		pending := core.NewSignal(cx, false)
		problem := core.NewSignal(cx, "")
		validationMessage := core.NewSignal(cx, "")
		valid := func() bool {
			return w.gitInteractiveRebaseDialog == d && w.project.Get() == d.tree && d.tree.trusted.Get() && !w.closing.Get()
		}
		busy := func() bool { return pending.Get() || d.tree.git.busy.Get() }
		setEntry := func(hash string, update func(*workspace.GitInteractiveRebaseEntry)) {
			plan := slices.Clone(entries.Get())
			for i := range plan {
				if plan[i].Commit.Hash == hash {
					update(&plan[i])
					entries.Set(plan)
					return
				}
			}
		}
		applyAction := func(hash string, action workspace.GitRebaseAction) {
			if hash == "" {
				return
			}
			plan := entries.Get()
			var commitMsg string
			var prevAction workspace.GitRebaseAction
			for _, e := range plan {
				if e.Commit.Hash == hash {
					commitMsg = e.Commit.Message
					prevAction = e.Action
					break
				}
			}
			if prevAction == action {
				return
			}
			if action == workspace.GitRebaseReword {
				if messages[hash] == nil {
					messages[hash] = core.NewSignal(cx, commitMsg)
				} else if messages[hash].GetUntracked() == "" {
					messages[hash].Set(commitMsg)
				}
			}
			setEntry(hash, func(current *workspace.GitInteractiveRebaseEntry) {
				current.Action = action
				if action != workspace.GitRebaseReword {
					current.Message = current.Commit.Message
				}
			})
		}
		moveEntry := func(hash string, delta int) {
			plan := slices.Clone(entries.Get())
			for i := range plan {
				if plan[i].Commit.Hash == hash && i+delta >= 0 && i+delta < len(plan) {
					plan[i], plan[i+delta] = plan[i+delta], plan[i]
					entries.Set(plan)
					return
				}
			}
		}
		selectedIndex := func() int {
			h := selectedHash.Get()
			for i, e := range entries.Get() {
				if e.Commit.Hash == h {
					return i
				}
			}
			return -1
		}
		selectedEntry := func() (workspace.GitInteractiveRebaseEntry, bool) {
			idx := selectedIndex()
			plan := entries.Get()
			if idx < 0 || idx >= len(plan) {
				return workspace.GitInteractiveRebaseEntry{}, false
			}
			return plan[idx], true
		}
		currentPlan := func() []workspace.GitInteractiveRebaseEntry {
			plan := slices.Clone(entries.Get())
			for i := range plan {
				if plan[i].Action == workspace.GitRebaseReword {
					if message := messages[plan[i].Commit.Hash]; message != nil {
						plan[i].Message = message.Get()
					}
				}
			}
			return plan
		}
		validation := func() string {
			plan := currentPlan()
			firstKept := workspace.GitRebaseAction("")
			previousKept := false
			for _, entry := range plan {
				if entry.Action == workspace.GitRebaseDrop {
					continue
				}
				if firstKept == "" {
					firstKept = entry.Action
				}
				if entry.Action == workspace.GitRebaseSquash && !previousKept {
					return tr.GitInteractiveRebaseSquashFirst()
				}
				if (entry.Action == workspace.GitRebaseFixup || entry.Action == workspace.GitRebaseFixupReplace ||
					entry.Action == workspace.GitRebaseFixupEdit) && !previousKept {
					return tr.GitInteractiveRebaseFixupFirst()
				}
				if entry.Action == workspace.GitRebaseReword && entry.Message == "" {
					return tr.GitInteractiveRebaseRewordMessageRequired()
				}
				previousKept = true
			}
			if firstKept == "" {
				return tr.GitInteractiveRebaseKeptCommitRequired()
			}
			return ""
		}
		cx.Effect(func() {
			entries.Get()
			for _, message := range messages {
				message.Get()
			}
			validationMessage.Set(validation())
		})
		closeDlg := func() { w.closeGitInteractiveRebase(d) }
		start := func() {
			if busy() || !valid() || validation() != "" {
				return
			}
			plan := currentPlan()
			pending.Set(true)
			w.saveBeforeClose(w.allTabs(), func(clean bool) {
				pending.Set(false)
				if !clean || !valid() || busy() {
					return
				}
				problem.Set("")
				w.gitMutation(d.tree, func(ctx context.Context) error {
					return d.tree.root.GitInteractiveRebase(ctx, d.review, plan)
				}, func(err error) {
					w.syncProject(d.tree)
					var stash *workspace.GitUpdateStashError
					var conflict *workspace.GitOperationConflictError
					switch {
					case err == nil:
						closeDlg()
						w.notify(d.tree, icons.Info, tr.GitInteractiveRebaseFinished(), "")
					case errors.As(err, &stash):
						closeDlg()
						w.notify(d.tree, icons.Warning, tr.GitRebase(), w.gitError(stash.Cause))
						if stash.Conflicts || errors.As(stash.Cause, &conflict) {
							w.showGitConflicts(d.tree, "")
						}
					case errors.As(err, &conflict):
						closeDlg()
						w.showGitConflicts(d.tree, "")
					default:
						problem.Set(w.gitError(err))
					}
				})
			})
		}

		// Right-side commit preview state (details + file list + diff patch).
		detailsCache := make(map[string]workspace.GitCommitDetails)
		patchCache := make(map[string]string)
		previewDetails := core.NewSignalFunc(cx, workspace.GitCommitDetails{}, nil)
		previewLoading := core.NewSignal(cx, false)
		previewError := core.NewSignal(cx, "")
		selectedChange := core.NewSignal(cx, workspace.GitChange{})
		previewPatch := core.NewSignal(cx, "")
		previewPatchLoading := core.NewSignal(cx, false)
		previewPatchError := core.NewSignal(cx, "")

		cx.Effect(func() {
			hash := selectedHash.Get()
			previewError.Set("")
			previewPatchError.Set("")
			if hash == "" {
				previewLoading.Set(false)
				previewDetails.Set(workspace.GitCommitDetails{})
				selectedChange.Set(workspace.GitChange{})
				previewPatch.Set("")
				return
			}
			if cached, ok := detailsCache[hash]; ok {
				previewLoading.Set(false)
				previewDetails.Set(cached)
				if len(cached.Changes) > 0 {
					selectedChange.Set(cached.Changes[0])
				} else {
					selectedChange.Set(workspace.GitChange{})
					previewPatch.Set("")
				}
				return
			}
			previewLoading.Set(true)
			previewDetails.Set(workspace.GitCommitDetails{})
			selectedChange.Set(workspace.GitChange{})
			previewPatch.Set("")
			ctx, cancel := context.WithCancel(cx.Context())
			cx.Cleanup(cancel)
			go func() {
				reqCtx, reqCancel := context.WithTimeout(ctx, 10*time.Second)
				defer reqCancel()
				details, err := d.tree.root.GitCommitDetails(reqCtx, hash)
				cx.Post(func() {
					if ctx.Err() != nil || selectedHash.GetUntracked() != hash {
						return
					}
					previewLoading.Set(false)
					if err != nil {
						previewError.Set(w.gitError(err))
						return
					}
					detailsCache[hash] = details
					previewDetails.Set(details)
					if len(details.Changes) > 0 {
						selectedChange.Set(details.Changes[0])
					}
				})
			}()
		})

		cx.Effect(func() {
			hash := selectedHash.Get()
			change := selectedChange.Get()
			previewPatchError.Set("")
			if hash == "" || change.Path == "" {
				previewPatchLoading.Set(false)
				previewPatch.Set("")
				return
			}
			cacheKey := hash + "\x00" + change.Path + "\x00" + change.Original
			if cached, ok := patchCache[cacheKey]; ok {
				previewPatchLoading.Set(false)
				previewPatch.Set(cached)
				return
			}
			previewPatchLoading.Set(true)
			previewPatch.Set("")
			ctx, cancel := context.WithCancel(cx.Context())
			cx.Cleanup(cancel)
			go func() {
				reqCtx, reqCancel := context.WithTimeout(ctx, 10*time.Second)
				defer reqCancel()
				text, err := d.tree.root.GitCommitPatch(reqCtx, hash, change)
				cx.Post(func() {
					if ctx.Err() != nil || selectedHash.GetUntracked() != hash || selectedChange.GetUntracked() != change {
						return
					}
					previewPatchLoading.Set(false)
					if err != nil {
						previewPatchError.Set(w.gitError(err))
						return
					}
					patchCache[cacheKey] = text
					previewPatch.Set(text)
				})
			}()
		})

		options := []ui.Option[workspace.GitRebaseAction]{
			{Value: workspace.GitRebasePick, Label: tr.GitRebasePick()},
			{Value: workspace.GitRebaseReword, Label: tr.GitRebaseReword()},
			{Value: workspace.GitRebaseEdit, Label: tr.GitRebaseEdit()},
			{Value: workspace.GitRebaseSquash, Label: tr.GitRebaseSquash()},
			{Value: workspace.GitRebaseFixup, Label: tr.GitRebaseFixup()},
			{Value: workspace.GitRebaseFixupReplace, Label: tr.GitRebaseFixupReplace()},
			{Value: workspace.GitRebaseFixupEdit, Label: tr.GitRebaseFixupEdit()},
			{Value: workspace.GitRebaseDrop, Label: tr.GitRebaseDrop()},
		}

		quickButton := func(id string, label func() string, action workspace.GitRebaseAction) core.Node {
			return base.Button{
				TestID:    "git-rebase-plan.quick." + id,
				LabelFunc: label,
				Disabled:  func() bool { return busy() || selectedHash.Get() == "" },
				Selected: func() bool {
					e, ok := selectedEntry()
					return ok && e.Action == action
				},
				Style: row.Merge(core.Style{
					Height:       core.Pt(24),
					Padding:      core.Symmetric(0, 8),
					CornerRadius: 4,
					BorderWidth:  1,
					Cursor:       core.CursorPointer,
				}),
				StyleFunc: func() core.Style {
					p := cx.Palette()
					s := core.Style{BorderColor: p.Colors["line"], Color: p.Colors["text"], Hover: &core.Style{Background: p.SurfaceHover}}
					if e, ok := selectedEntry(); ok && e.Action == action {
						s.Background = role(cx, "toolbarSelected")()
						s.Color = role(cx, "strong")()
					}
					return s
				},
				OnPress: func(core.PressEvent) { applyAction(selectedHash.Get(), action) },
				Children: []core.Node{
					core.Text{ContentFunc: label, Style: core.Style{FontSize: labelSize}},
				},
			}
		}

		quickToolbar := core.View{
			TestID: "git-rebase-plan.toolbar",
			Role:   core.RoleToolbar,
			Label:  tr.GitInteractiveRebasePlan(),
			Style:  row.Merge(core.Style{Gap: 4, Wrap: core.Wrap, Padding: core.Edges{Bottom: 6}, FlexShrink: core.NoShrink}),
			Children: []core.Node{
				quickButton("pick", tr.GitRebasePick, workspace.GitRebasePick),
				quickButton("reword", tr.GitRebaseReword, workspace.GitRebaseReword),
				quickButton("edit", tr.GitRebaseEdit, workspace.GitRebaseEdit),
				quickButton("squash", tr.GitRebaseSquash, workspace.GitRebaseSquash),
				quickButton("fixup", tr.GitRebaseFixup, workspace.GitRebaseFixup),
				quickButton("drop", tr.GitRebaseDrop, workspace.GitRebaseDrop),
				ui.Button{
					TestID:   "git-rebase-plan.quick.up",
					TextFunc: tr.GitInteractiveRebaseMoveUp,
					Size:     ui.SizeSmall,
					Variant:  ui.ButtonOutline,
					Disabled: func() bool { return busy() || selectedIndex() <= 0 },
					OnPress:  func() { moveEntry(selectedHash.Get(), -1) },
				},
				ui.Button{
					TestID:   "git-rebase-plan.quick.down",
					TextFunc: tr.GitInteractiveRebaseMoveDown,
					Size:     ui.SizeSmall,
					Variant:  ui.ButtonOutline,
					Disabled: func() bool {
						idx := selectedIndex()
						return busy() || idx < 0 || idx >= len(entries.Get())-1
					},
					OnPress: func() { moveEntry(selectedHash.Get(), 1) },
				},
			},
		}

		// Use core.List with bool RowType and MaxCells so neither ui.Select nor
		// ui.Input is ever remounted inside core.Dynamic during editing or scroll.
		innerList := core.List{
			Style:         fill.Merge(core.Style{MinHeight: core.Pt(180), Padding: core.All(4)}),
			EstimatedSize: 52,
			MaxCells:      64,
			Count:         func() int { return len(entries.Get()) },
			Key: func(i int) any {
				plan := entries.Get()
				if i < 0 || i >= len(plan) {
					return i
				}
				return plan[i].Commit.Hash
			},
			RowType: func(i int) any {
				plan := entries.Get()
				if i < 0 || i >= len(plan) {
					return false
				}
				return plan[i].Action == workspace.GitRebaseReword
			},
			Row: func(rowScope *core.Scope, listRow core.ListRow) core.Node {
				isReword, _ := listRow.Type().(bool)
				entryAt := func() (workspace.GitInteractiveRebaseEntry, int, bool) {
					plan := entries.Get()
					idx := listRow.Index()
					if idx >= 0 && idx < len(plan) {
						return plan[idx], idx, true
					}
					return workspace.GitInteractiveRebaseEntry{}, -1, false
				}
				initialID := ""
				if e, _, ok := entryAt(); ok {
					initialID = e.Commit.Hash
				}
				messageFor := func(hash, fallback string) *core.Signal[string] {
					if hash == "" {
						return nil
					}
					if msg := messages[hash]; msg != nil {
						return msg
					}
					msg := core.NewSignal(cx, fallback)
					messages[hash] = msg
					return msg
				}
				selectAction := ui.Select[workspace.GitRebaseAction]{
					TestID: "git-rebase-plan.action." + initialID,
					LabelFunc: func() string {
						if e, _, ok := entryAt(); ok {
							return tr.GitInteractiveRebaseActionFor(e.Commit.Short)
						}
						return tr.GitInteractiveRebasePlan()
					},
					Options: options,
					Value: func() workspace.GitRebaseAction {
						if e, _, ok := entryAt(); ok {
							return e.Action
						}
						return workspace.GitRebasePick
					},
					Disabled: busy,
					OnChange: func(action workspace.GitRebaseAction) {
						if e, _, ok := entryAt(); ok {
							selectedHash.Set(e.Commit.Hash)
							applyAction(e.Commit.Hash, action)
						}
					},
				}
				controls := core.View{Style: row.Merge(core.Style{Gap: 4, FlexShrink: core.NoShrink}), Children: []core.Node{
					selectAction,
					ui.Button{
						TestID:   "git-rebase-plan.move-up." + initialID,
						TextFunc: tr.GitInteractiveRebaseMoveUp,
						Size:     ui.SizeSmall,
						Variant:  ui.ButtonOutline,
						Disabled: func() bool {
							_, idx, ok := entryAt()
							return busy() || !ok || idx <= 0
						},
						OnPress: func() {
							if e, _, ok := entryAt(); ok {
								selectedHash.Set(e.Commit.Hash)
								moveEntry(e.Commit.Hash, -1)
							}
						},
					},
					ui.Button{
						TestID:   "git-rebase-plan.move-down." + initialID,
						TextFunc: tr.GitInteractiveRebaseMoveDown,
						Size:     ui.SizeSmall,
						Variant:  ui.ButtonOutline,
						Disabled: func() bool {
							_, idx, ok := entryAt()
							return busy() || !ok || idx >= len(entries.Get())-1
						},
						OnPress: func() {
							if e, _, ok := entryAt(); ok {
								selectedHash.Set(e.Commit.Hash)
								moveEntry(e.Commit.Hash, 1)
							}
						},
					},
				}}
				children := []core.Node{
					core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
						core.Text{
							ContentFunc: func() string {
								if e, _, ok := entryAt(); ok {
									return e.Commit.Short
								}
								return ""
							},
							Style:     core.Style{FontFamily: codeFont, FontSize: labelSize, FlexShrink: core.NoShrink},
							StyleFunc: ui.Colored(role(rowScope, "textMuted")),
						},
						core.Text{
							ContentFunc: func() string {
								if e, _, ok := entryAt(); ok {
									return e.Commit.Subject
								}
								return ""
							},
							MaxLines: 1,
							Style:    core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
							StyleFunc: func() core.Style {
								if e, _, ok := entryAt(); ok && e.Action == workspace.GitRebaseDrop {
									return core.Style{Color: role(rowScope, "textMuted")(), TextDecoration: core.TextDecorationLineThrough}
								}
								return core.Style{}
							},
						},
						controls,
					}},
				}
				if isReword {
					children = append(children, ui.Input{
						TestID: "git-rebase-plan.message." + initialID,
						LabelFunc: func() string {
							if e, _, ok := entryAt(); ok {
								return tr.GitInteractiveRebaseMessageFor(e.Commit.Short)
							}
							return tr.GitRebaseReword()
						},
						Value: func() string {
							if e, _, ok := entryAt(); ok {
								if msg := messageFor(e.Commit.Hash, e.Commit.Message); msg != nil {
									return msg.Get()
								}
							}
							return ""
						},
						OnChange: func(text string) {
							if e, _, ok := entryAt(); ok {
								if msg := messageFor(e.Commit.Hash, e.Commit.Message); msg != nil {
									msg.Set(text)
								}
							}
						},
						Multiline: true,
						Disabled:  busy,
						Style:     core.Style{Height: core.Pt(78), MinWidth: core.Pt(0)},
					})
				}
				return core.View{
					TestIDFunc: func() string {
						if e, _, ok := entryAt(); ok {
							return "git-rebase-plan-row." + e.Commit.Hash
						}
						return "git-rebase-plan-row." + initialID
					},
					Style: core.Style{Gap: 5, Padding: core.Symmetric(5, 8), CornerRadius: 4, MinWidth: core.Pt(0), Cursor: core.CursorPointer},
					StyleFunc: func() core.Style {
						p := rowScope.Palette()
						if e, _, ok := entryAt(); ok && selectedHash.Get() == e.Commit.Hash {
							return core.Style{Background: p.Selection, Color: ui.ColorsOf(rowScope).Now().Text}
						}
						return core.Style{Color: ui.ColorsOf(rowScope).Now().Text, Hover: &core.Style{Background: p.SurfaceHover}}
					},
					OnPress: func(core.PressEvent) {
						if e, _, ok := entryAt(); ok {
							selectedHash.Set(e.Commit.Hash)
						}
					},
					Children: children,
				}
			},
		}

		leftPanel := core.View{
			Style: fill.Merge(core.Style{MinWidth: core.Pt(0), Padding: core.Edges{Right: 6}}),
			Children: []core.Node{
				quickToolbar,
				core.View{
					TestID:    "git-rebase-plan",
					LabelFunc: tr.GitInteractiveRebasePlan,
					Style:     fill.Merge(core.Style{CornerRadius: ui.RadiusControl, BorderWidth: 1, Overflow: core.Hidden}),
					StyleFunc: func() core.Style {
						return core.Style{Background: role(cx, "surface")(), BorderColor: role(cx, "line")()}
					},
					Children: []core.Node{innerList},
				},
			},
		}

		previewFiles := base.Tree{
			TestID:        "git-rebase-plan.preview.files",
			Label:         tr.GitCommitFiles(),
			Style:         core.Style{Height: core.Pt(132), MinHeight: core.Pt(64), FlexShrink: core.NoShrink},
			EstimatedSize: w.metrics().row,
			Selected: func() *string {
				if p := selectedChange.Get().Path; p != "" {
					return &p
				}
				return nil
			},
			Items: func() []base.TreeItem {
				var rows []base.TreeItem
				for _, ch := range previewDetails.Get().Changes {
					rows = append(rows, base.TreeItem{ID: ch.Path, Label: filepath.ToSlash(ch.Path)})
				}
				return rows
			},
			OnSelectedChange: func(path string) {
				for _, ch := range previewDetails.Get().Changes {
					if ch.Path == path {
						selectedChange.Set(ch)
						return
					}
				}
			},
			ItemStyleFunc: func() core.Style {
				p := cx.Palette()
				return core.Style{
					Padding:      core.Symmetric(0, 6),
					Height:       core.Pt(w.metrics().row),
					CornerRadius: 4,
					Hover:        &core.Style{Background: p.SurfaceHover},
					AriaSelected: &core.Style{Background: p.Selection},
				}
			},
			RenderItem: func(entry base.TreeEntry) core.Node {
				return core.View{Style: row.Merge(core.Style{Gap: 5}), Children: []core.Node{
					w.fileIconView(cx, "", func() string { return entry.ID }, 14, role(cx, "textMuted")),
					core.Text{Content: entry.Label, MaxLines: 1, Style: fill.Merge(core.Style{FontSize: labelSize})},
				}}
			},
		}

		rightPanel := core.View{
			TestID: "git-rebase-plan.preview",
			Role:   core.RoleRegion,
			Label:  tr.GitInteractiveRebasePreview(),
			Style:  fill.Merge(core.Style{MinWidth: core.Pt(0), Padding: core.Edges{Left: 6}, Gap: 6}),
			Children: []core.Node{
				core.View{
					Style: core.Style{Padding: core.All(8), CornerRadius: 6, BorderWidth: 1, Gap: 4, FlexShrink: core.NoShrink},
					StyleFunc: func() core.Style {
						return core.Style{Background: role(cx, "raised")(), BorderColor: role(cx, "line")()}
					},
					Children: []core.Node{
						core.Text{
							TestID: "git-rebase-plan.preview.header",
							ContentFunc: func() string {
								if e, ok := selectedEntry(); ok {
									return e.Commit.Short + " — " + e.Commit.Subject
								}
								return tr.GitInteractiveRebaseSelectCommit()
							},
							MaxLines:  1,
							Style:     core.Style{FontWeight: ui.Semibold, FontSize: labelSize},
							StyleFunc: ui.Colored(role(cx, "strong")),
						},
						core.Text{
							TestID: "git-rebase-plan.preview.message",
							ContentFunc: func() string {
								if msg := previewDetails.Get().Message; msg != "" {
									return msg
								}
								if e, ok := selectedEntry(); ok {
									return e.Commit.Message
								}
								return ""
							},
							MaxLines:  3,
							Style:     core.Style{FontSize: labelSize},
							StyleFunc: ui.Colored(role(cx, "secondary")),
						},
					},
				},
				notice(cx, "git-rebase-plan.preview.error", previewError),
				core.Show{When: previewLoading.Get, Then: func(cx *core.Scope) core.Node {
					return core.Text{ContentFunc: tr.Loading, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
				}},
				core.Show{When: func() bool { return !previewLoading.Get() && len(previewDetails.Get().Changes) > 0 }, Then: func(cx *core.Scope) core.Node {
					return core.View{
						Style: core.Style{CornerRadius: 6, BorderWidth: 1, Overflow: core.Hidden, FlexShrink: core.NoShrink},
						StyleFunc: func() core.Style {
							return core.Style{Background: role(cx, "surface")(), BorderColor: role(cx, "line")()}
						},
						Children: []core.Node{previewFiles},
					}
				}},
				notice(cx, "git-rebase-plan.preview.patch-error", previewPatchError),
				core.View{
					Style: fill.Merge(core.Style{CornerRadius: 6, BorderWidth: 1, Overflow: core.Hidden, MinHeight: core.Pt(120)}),
					StyleFunc: func() core.Style {
						return core.Style{Background: role(cx, "surface")(), BorderColor: role(cx, "line")()}
					},
					Children: []core.Node{
						core.Show{When: previewPatchLoading.Get, Then: func(cx *core.Scope) core.Node {
							return core.Text{ContentFunc: tr.Loading, Style: core.Style{Padding: core.All(8), FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
						}},
						core.Show{When: func() bool { return !previewPatchLoading.Get() }, Then: func(cx *core.Scope) core.Node {
							return diff.View{
								TestID:          "git-rebase-plan.preview.diff",
								Patch:           previewPatch.Get,
								Unified:         true,
								Selectable:      true,
								SoftWrap:        true,
								StylesFunc:      w.gitDiffStyles(cx),
								FontFamily:      codeFont,
								FontSize:        labelSize,
								SeparatorHeight: 20,
								Style:           fill,
							}
						}},
					},
				},
			},
		}

		splitBody := base.ResizablePanelGroup{
			Axis:        base.Horizontal,
			Style:       core.Style{Height: core.Pt(440), MinHeight: core.Pt(220)},
			HandleLabel: tr.GitInteractiveRebaseResize(),
			Panels: []base.ResizablePanel{
				{MinSize: 320, Children: []core.Node{leftPanel}},
				{MinSize: 260, Children: []core.Node{rightPanel}},
			},
		}

		dialog := ui.Dialog{
			TestID:                 gitInteractiveRebaseID,
			Open:                   func() bool { return true },
			TitleFunc:              func() string { return tr.GitInteractiveRebaseTitle(d.target.Short) },
			NoCloseOnBackdropPress: true,
			OnOpenChange: func(open bool, _ base.Reason) {
				if !open && !busy() {
					closeDlg()
				}
			},
			StyleFunc: func() core.Style {
				window := cx.Env().Window()
				return core.Style{Width: core.Pt(max(0, min(1080, window.Width-32))), MaxHeight: core.Pt(max(0, window.Height-32)), Gap: 10}
			},
			Children: []core.Node{
				core.Text{ContentFunc: tr.GitInteractiveRebasePlan, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				core.Show{When: func() bool { return d.review.PublishedBranch() != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Text{Content: tr.GitInteractiveRebasePublished(d.review.PublishedBranch()),
						StyleFunc: ui.Colored(role(cx, "warning"))}
				}},
				splitBody,
				notice(cx, "git-rebase-plan.error", problem),
				notice(cx, "git-rebase-plan.validation", validationMessage),
			},
			Footer: []core.Node{
				ui.Button{TextFunc: tr.Cancel, Variant: ui.ButtonOutline, Disabled: busy, OnPress: closeDlg},
				ui.Button{
					TestID:   "git-rebase-plan.start",
					TextFunc: tr.GitInteractiveRebaseStart,
					Disabled: func() bool { return busy() || !valid() || validation() != "" },
					Busy:     pending.Get,
					OnPress:  start,
				},
			},
		}
		return dialog
	}}
}
