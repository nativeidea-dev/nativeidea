package workbench

import (
	"context"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	gitBranchesID         = "vcs.branches"
	gitNewBranchID        = "vcs.newBranch"
	gitSyncCommitsID      = "vcs.syncCommits"
	gitCheckoutRevisionID = "vcs.checkoutRevision"
)

type gitBranchForm struct {
	source       workspace.GitRef
	rename       bool
	emptyInitial bool
}

type gitBranchPopupOptions struct {
	GroupByPrefix, ShowRecent, ShowTags bool
}

func persistedGitBranchPopupOptions(cx *core.Scope) *core.Persisted[gitBranchPopupOptions] {
	defaults := gitBranchPopupOptions{GroupByPrefix: true, ShowRecent: true, ShowTags: true}
	return core.NewPersisted(cx, "gitBranchPopupOptions", defaults, core.PersistOptions{
		Version: 1,
		Migrate: func(_ int, data json.RawMessage) (json.RawMessage, error) {
			prefs := defaults
			if err := json.Unmarshal(data, &prefs); err != nil {
				return nil, err
			}
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(data, &raw); err == nil {
				if _, ok := raw["ShowRecent"]; !ok {
					prefs.ShowRecent = true
				}
			}
			return json.Marshal(prefs)
		},
	})
}

const maxStoredRecentBranches = 20
const maxVisibleRecentBranches = 5

func (w *workbench) recordRecentGitBranch(root, name string) {
	if root == "" || name == "" {
		return
	}
	w.storeSetting(w.recentBranches.Update(func(previous map[string][]string) map[string][]string {
		next := maps.Clone(previous)
		if next == nil {
			next = make(map[string][]string)
		}
		list := make([]string, 0, min(len(next[root])+1, maxStoredRecentBranches))
		list = append(list, name)
		for _, item := range next[root] {
			if item != "" && item != name && len(list) < maxStoredRecentBranches {
				list = append(list, item)
			}
		}
		next[root] = list
		return next
	}))
}

func isDefaultFavoriteGitRef(ref workspace.GitRef) bool {
	if ref.Kind == workspace.GitTag {
		return false
	}
	name := ref.Name
	if ref.Kind == workspace.GitRemoteBranch {
		if _, rest, ok := strings.Cut(name, "/"); ok {
			name = rest
		}
	}
	return name == "main" || name == "master"
}

func (w *workbench) isFavoriteGitRef(root string, ref workspace.GitRef) bool {
	if ref.Kind == workspace.GitTag || ref.FullName == "" {
		return false
	}
	saved, ok := w.favoriteBranches.Get()[root]
	if ok {
		return slices.Contains(saved, ref.FullName)
	}
	return isDefaultFavoriteGitRef(ref)
}

func (w *workbench) toggleFavoriteGitRef(root string, ref workspace.GitRef, allRefs []workspace.GitRef) {
	if root == "" || ref.FullName == "" || ref.Kind == workspace.GitTag {
		return
	}
	w.storeSetting(w.favoriteBranches.Update(func(previous map[string][]string) map[string][]string {
		next := maps.Clone(previous)
		if next == nil {
			next = make(map[string][]string)
		}
		list, exists := next[root]
		if !exists {
			for _, item := range allRefs {
				if isDefaultFavoriteGitRef(item) {
					list = append(list, item.FullName)
				}
			}
		} else {
			list = slices.Clone(list)
		}
		if idx := slices.Index(list, ref.FullName); idx >= 0 {
			list = slices.Delete(list, idx, idx+1)
		} else {
			list = append(list, ref.FullName)
		}
		if list == nil {
			list = []string{}
		}
		next[root] = list
		return next
	}))
}

type gitBranchDialog struct {
	tree       *projectTree
	invoker    *core.Ref
	anchor     *core.Ref
	form       *core.Signal[*gitBranchForm]
	revision   *core.Signal[bool]
	composing  *core.Signal[bool]
	onClose    func()
	checkout   *core.Signal[*gitCheckoutReview]
	tagRemotes *core.Signal[[]workspace.GitTagRemote]
	saving     bool
}

func (w *workbench) gitBranchActions(projectRequired func(locales.Messages) string) actionCatalog {
	reason := func(tr locales.Messages) string {
		if why := projectRequired(tr); why != "" {
			return why
		}
		git := w.project.Get().git
		if git.busy.Get() {
			return tr.GitOperationInProgress()
		}
		if git.head.Get() == nil {
			return tr.NoGitRepository()
		}
		return ""
	}
	writeReason := func(tr locales.Messages) string {
		if why := reason(tr); why != "" {
			return why
		}
		return w.trustedProjectReason(tr)
	}
	branchesKey := "ctrl+shift+`"
	if w.cx.Env().OS() == core.OSMacOS {
		branchesKey = ""
	}
	return actionCatalog{
		{id: gitBranchesID, label: locales.Messages.GitBranches, menu: locales.Messages.Git, shortcut: branchesKey, reason: reason,
			run: func() { w.showGitBranches(nil) }},
		{id: gitNewBranchID, label: locales.Messages.NewGitBranch, menu: locales.Messages.Git, shortcut: "mod+alt+n", keyWhen: core.KeyAlways, reason: reason,
			run: func() { w.showGitBranches(&gitBranchForm{}) }},
		{id: gitSyncCommitsID, label: locales.Messages.GitIncomingOutgoing, menu: locales.Messages.Git, reason: reason,
			keywords: []string{"incoming", "outgoing", "ahead", "behind", "commits"},
			run:      func() { w.showGitSyncCommits("") }},
		{id: gitCheckoutRevisionID, label: locales.Messages.GitCheckoutRevision, menu: locales.Messages.Git, reason: writeReason,
			keywords: []string{"checkout", "tag", "revision", "commit", "detached"},
			run:      func() { w.showGitCheckoutRevision() }},
	}
}

func (w *workbench) branchWidget(cx *core.Scope, tree *projectTree) core.Node {
	return core.Show{When: func() bool { return tree.git.head.Get() != nil }, Then: func(cx *core.Scope) core.Node {
		ref := new(core.Ref)
		tree.branchWidgetAnchor = ref
		cx.Cleanup(func() {
			if tree.branchWidgetAnchor == ref {
				tree.branchWidgetAnchor = nil
			}
		})
		expanded := func() bool {
			if d := w.branchDialog; w.openDialog.Get() == gitBranchesID && d != nil {
				return d.form.Get() == nil && !d.revision.Get() && d.checkout.Get() == nil
			}
			return false
		}
		currentStatus := func() *workspace.GitStatus {
			head, status := tree.git.head.Get(), tree.git.status.Get()
			if head == nil || status == nil {
				return nil
			}
			if head.Branch != "" && status.Branch != "" && status.Branch != head.Branch {
				return nil
			}
			return status
		}
		tooltipText := func() string {
			tr := locales.For(cx)
			head := tree.git.head.Get()
			if head == nil {
				return tr.GitBranches()
			}
			name := head.Branch
			if name == "" {
				name = head.Commit
			}
			lines := []string{tr.GitBranchTooltip(name)}
			if status := currentStatus(); status != nil {
				if status.Upstream != "" {
					lines = append(lines, tr.GitTrackingBranch(status.Upstream))
				}
				switch {
				case status.Behind > 0 && status.Ahead > 0:
					lines = append(lines, tr.GitIncomingAndOutgoingCount(strconv.Itoa(status.Behind), strconv.Itoa(status.Ahead)))
				case status.Behind > 0:
					lines = append(lines, tr.GitIncomingCommitCount(strconv.Itoa(status.Behind)))
				case status.Ahead > 0:
					lines = append(lines, tr.GitOutgoingCommitCount(strconv.Itoa(status.Ahead)))
				}
			}
			return strings.Join(lines, "\n")
		}
		return core.View{Ref: ref, TestID: "git.branch", Role: core.RoleButton, LabelFunc: func() string { return locales.GitBranches(cx) },
			Tooltip:  core.Text{ContentFunc: tooltipText},
			Expanded: expanded, ShowsExpanded: true,
			Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOff},
			Style:   row.Merge(core.Style{Gap: 5, Height: core.Pt(30), Padding: core.Symmetric(0, 8), CornerRadius: 6}),
			StyleFunc: func() core.Style {
				style := hoverStyle(cx)
				style.Color = role(cx, "strong")()
				if w.compact.Get() {
					style.Height, style.CornerRadius = core.Pt(26), 4
				}
				if expanded() {
					style.Background = cx.Palette().SurfaceHover
				}
				return style
			},
			Disabled: tree.git.busy.Get, OnPress: func(core.PressEvent) {
				if expanded() {
					w.openDialog.Set("")
					return
				}
				w.runAction(gitBranchesID)
			},
			Children: []core.Node{
				icons.View(icons.Branch, 14, role(cx, "icon")),
				core.Text{TestID: "git.head", MaxLines: 1, Style: core.Style{MaxWidth: core.Pt(116), TextOverflow: core.EllipsizeTail}, ContentFunc: func() string {
					if head := tree.git.head.Get(); head != nil {
						if head.Branch != "" {
							return head.Branch
						}
						return head.Commit
					}
					return ""
				}, StyleFunc: func() core.Style { return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")()}) }},
				core.Dynamic(func(cx *core.Scope) core.Node {
					tr := locales.For(cx)
					status := currentStatus()
					if status == nil || (status.Behind == 0 && status.Ahead == 0) {
						return nil
					}
					var arrows []core.Node
					if status.Behind > 0 {
						label := tr.GitIncomingCommitCount(strconv.Itoa(status.Behind))
						arrows = append(arrows, core.View{
							TestID: "git.branch.incoming", Role: core.RoleImage, Label: label,
							Style:    center.Merge(core.Style{FlexShrink: core.NoShrink}),
							Children: []core.Node{icons.View(icons.GitIncoming, 12, ui.Inherited)},
						})
					}
					if status.Ahead > 0 {
						label := tr.GitOutgoingCommitCount(strconv.Itoa(status.Ahead))
						arrows = append(arrows, core.View{
							TestID: "git.branch.outgoing", Role: core.RoleImage, Label: label,
							Style:    center.Merge(core.Style{FlexShrink: core.NoShrink}),
							Children: []core.Node{icons.View(icons.GitOutgoing, 12, ui.Inherited)},
						})
					}
					return core.View{Style: row.Merge(core.Style{Gap: 2, FlexShrink: core.NoShrink}), Children: arrows}
				}),
				icons.View(icons.ChevronDown, 12, role(cx, "textMuted")),
			}}
	}}
}

func (w *workbench) showGitBranches(form *gitBranchForm) {
	w.openGitBranchesDialog(form, false)
}

func (w *workbench) showGitCheckoutRevision() {
	w.openGitBranchesDialog(nil, true)
}

func (w *workbench) openGitBranchesDialog(form *gitBranchForm, revision bool) {
	tree := w.project.Get()
	var anchor *core.Ref
	if tree != nil {
		anchor = tree.branchWidgetAnchor
	}
	invoker := core.FocusedRef(w.cx)
	if form == nil && !revision && anchor != nil {
		invoker = anchor
	}
	tree.git.errorMessage.Set("")
	w.branchDialog = &gitBranchDialog{
		tree:       tree,
		invoker:    invoker,
		anchor:     anchor,
		form:       core.NewSignal(w.cx, form),
		revision:   core.NewSignal(w.cx, revision),
		composing:  core.NewSignal(w.cx, false),
		checkout:   core.NewSignal(w.cx, (*gitCheckoutReview)(nil)),
		tagRemotes: core.NewSignalFunc(w.cx, []workspace.GitTagRemote(nil), slices.Equal),
	}
	w.openDialog.Set(gitBranchesID)
}

func (w *workbench) gitBranchesDialog(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { return w.openDialog.Get() == gitBranchesID },
		Then: func(cx *core.Scope) core.Node {
			d := w.branchDialog
			if d == nil {
				return nil
			}
			dismiss := func() {
				if !d.tree.git.busy.Get() && !d.composing.Get() {
					w.openDialog.Set("")
				}
			}
			cx.Cleanup(func() {
				if w.branchDialog != d {
					return
				}
				w.branchDialog = nil
				w.cx.Post(func() {
					if w.project.Get() != d.tree || w.openDialog.Get() != "" {
						return
					}
					if d.onClose != nil {
						d.onClose()
					} else if d.invoker != nil {
						d.invoker.Focus()
					}
				})
			})
			refs := core.NewSignalFunc(cx, []workspace.GitRef(nil), slices.Equal)
			loaded := core.NewSignal(cx, false)
			cx.Effect(func() {
				if w.project.Get() != d.tree {
					w.openDialog.Set("")
					return
				}
				d.tree.git.refresh.Get()
				w.loadGitBranchRefs(cx, d, refs, loaded)
			})
			return core.Dynamic(func(cx *core.Scope) core.Node {
				if review := d.checkout.Get(); review != nil {
					return w.gitBranchFormDialog(cx, d, locales.GitCheckoutProblem(cx), 600, dismiss,
						w.gitCheckoutReviewView(cx, d, review, dismiss))
				}
				if form := d.form.Get(); form != nil {
					return w.gitBranchFormDialog(cx, d, form.title(locales.For(cx)), 420, dismiss,
						w.gitBranchNameForm(cx, d, form, refs.Get, loaded.Get, dismiss))
				}
				if d.revision.Get() {
					return w.gitBranchFormDialog(cx, d, locales.GitCheckoutRevisionTitle(cx), 460, dismiss,
						w.gitCheckoutRevisionView(cx, d, refs.Get, loaded.Get, dismiss))
				}
				return w.gitBranchPopup(cx, d, refs.Get, loaded.Get, dismiss)
			})
		}}
}

func (w *workbench) loadGitBranchRefs(cx *core.Scope, d *gitBranchDialog, refs *core.Signal[[]workspace.GitRef], loaded *core.Signal[bool]) {
	ctx, cancel := context.WithCancel(cx.Context())
	cx.Cleanup(cancel)
	trusted := d.tree.trusted.Get()
	go func() {
		list, err := d.tree.root.GitRefs(ctx)
		var remotes []workspace.GitTagRemote
		if trusted && err == nil && slices.ContainsFunc(list, func(ref workspace.GitRef) bool { return ref.Kind == workspace.GitTag }) {
			remotes, _ = d.tree.root.GitTagRemotes(ctx)
		}
		cx.Post(func() {
			if w.branchDialog != d || w.project.Get() != d.tree || ctx.Err() != nil {
				return
			}
			if err != nil {
				d.tree.git.errorMessage.Set(w.gitError(err))
			}
			refs.Set(list)
			d.tagRemotes.Set(remotes)
			loaded.Set(true)
		})
	}()
}

func (w *workbench) gitBranchFormDialog(cx *core.Scope, d *gitBranchDialog, label string, width core.Points, dismiss func(), content core.Node) core.Node {
	return base.Dialog{DefaultOpen: true, Animation: core.ModalNone, TestID: "git-branches", Label: label,
		NoCloseOnEscape: true, NoCloseOnBackdropPress: true,
		LayerStyle: core.Style{JustifyContent: core.JustifyStart, AlignItems: core.AlignCenter},
		PopupStyle: core.Style{BorderWidth: 1, CornerRadius: 10, Overflow: core.Hidden},
		PopupStyleFunc: func() core.Style {
			p, size := cx.Palette(), cx.Env().Window()
			top := max(w.metrics().header, size.Height*.1)
			return core.Style{Width: core.Pt(min(width, max(0, size.Width-24))), MaxHeight: core.Pt(max(0, size.Height-top-12)),
				Margin: core.Edges{Top: top}, Background: p.Colors["popup"],
				BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{core.Func(func(cx *core.Scope) core.Node {
			cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, dismiss)
			return core.Group{content, notice(cx, "git-branch-error", d.tree.git.errorMessage)}
		})}}
}

func (form *gitBranchForm) title(tr locales.Messages) string {
	if form.rename {
		return tr.RenameGitBranch(form.source.Name)
	}
	if form.source.FullName != "" {
		return tr.CreateGitBranchFrom(form.source.Name)
	}
	return tr.CreateGitBranch()
}

func (w *workbench) gitBranchNameForm(cx *core.Scope, d *gitBranchDialog, form *gitBranchForm, refs func() []workspace.GitRef, loaded func() bool, dismiss func()) core.Node {
	tr := locales.For(cx)
	initial, label := form.source.Name, tr.CreateProject()
	if form.emptyInitial {
		initial = ""
	} else {
		if form.source.Kind == workspace.GitRemoteBranch {
			_, initial, _ = strings.Cut(initial, "/")
		}
		if initial == "" {
			if head := d.tree.git.head.Get(); head != nil {
				initial = head.Branch
			}
		}
	}
	if form.rename {
		label = tr.RenameTitle()
	}
	name := core.NewSignal(cx, initial)
	checkout := core.NewSignal(cx, true)
	field := new(core.Ref)
	problem := func() string {
		value := name.Get()
		if value == "" {
			return ""
		}
		if !workspace.ValidGitBranchName(value) {
			return tr.InvalidGitBranchName()
		}
		for _, ref := range refs() {
			if ref.Kind != workspace.GitTag && ref.Name == value {
				return tr.GitBranchExists(value)
			}
			if ref.Kind == workspace.GitLocalBranch && (strings.HasPrefix(ref.Name, value+"/") || strings.HasPrefix(value, ref.Name+"/")) {
				return tr.GitBranchNameConflict(ref.Name)
			}
		}
		return ""
	}
	busy := d.tree.git.busy.Get
	disabled := func() bool { return !loaded() || busy() || d.composing.Get() || name.Get() == "" || problem() != "" }
	submit := func() {
		if disabled() {
			return
		}
		next, switchTo := name.Get(), checkout.Get()
		previousBranch := ""
		if head := d.tree.git.head.Get(); head != nil {
			previousBranch = head.Branch
		}
		w.runBranchMutation(d, func(ctx context.Context) error {
			if form.rename {
				return d.tree.root.GitRenameBranch(ctx, form.source, next)
			}
			err := d.tree.root.GitCreateBranch(ctx, next, form.source, switchTo)
			if err == nil && switchTo && previousBranch != "" && previousBranch != next {
				w.cx.Post(func() { w.recordRecentGitBranch(d.tree.root.Path, previousBranch) })
			}
			return err
		})
	}
	return core.View{Style: core.Style{Padding: core.All(14), Gap: 10}, Children: []core.Node{
		core.Text{Content: form.title(tr), Role: core.RoleHeader, Style: core.Style{FontWeight: ui.Semibold}},
		ui.Input{Ref: field, TestID: "git-branch.name", Label: tr.NewGitBranchName(), Placeholder: tr.NewGitBranchName(),
			Value: name.Get, Disabled: busy, AutoFocus: true, NoAutoCorrect: true, SubmitBehavior: core.SubmitBehaviorSubmit,
			Invalid: func() bool { return problem() != "" }, AccessibilityDescriptionFunc: problem,
			OnFocus: func() { field.SetSelection(0, core.UTF16Len(name.Get())) }, OnSubmit: func(string) { submit() },
			OnCompositionChange: func(e core.Composition) { d.composing.Set(e.Composing) },
			OnChange: func(value string) {
				cleaned := cleanBranchName(value)
				if cleaned != value {
					// The unchanged suffix starts after the inserted text. Keep
					// the caret there when the native field receives the repair.
					old, tail := name.Get(), value
					for len(old) > 0 && len(tail) > 0 {
						a, aw := utf8.DecodeLastRuneInString(old)
						b, bw := utf8.DecodeLastRuneInString(tail)
						if a != b {
							break
						}
						old, tail = old[:len(old)-aw], tail[:len(tail)-bw]
					}
					caret := min(core.UTF16Len(cleanBranchName(tail)), core.UTF16Len(cleaned))
					cx.Post(func() { field.SetSelection(caret, caret) })
				}
				name.Set(cleaned)
			}},
		core.Show{When: func() bool { return problem() != "" }, Then: func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: problem, StyleFunc: ui.Colored(role(cx, "danger"))}
		}},
		core.Show{When: func() bool { return !form.rename }, Then: func(*core.Scope) core.Node {
			return ui.Checkbox{TestID: "git-branch.checkout", Text: tr.CheckoutNewGitBranch(), Checked: checkout.Get, OnChange: checkout.Set, Disabled: busy}
		}},
		core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd}), Children: []core.Node{
			ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, Disabled: busy, OnPress: dismiss},
			ui.Button{TestID: "git-branch.apply", Text: label, Variant: ui.ButtonPrimary, Disabled: disabled, OnPress: submit},
		}},
	}}
}

var branchSeparators = regexp.MustCompile("[-\\p{Cc}\\p{Zs}]*[\\p{Cc}\\p{Zs}][-\\p{Cc}\\p{Zs}]*")
var branchForbidden = strings.NewReplacer("~", "", ":", "", "^", "", "?", "", "*", "", "\"", "", "[", "", "\\", "", "@{", "")
var branchPathCleanup = strings.NewReplacer("//", "/", "..", ".", "./", "/", "/.", "/")

func cleanBranchName(name string) string {
	for {
		clean := branchForbidden.Replace(strings.TrimLeft(name, ".-/"))
		clean = branchPathCleanup.Replace(clean)
		clean = branchSeparators.ReplaceAllString(clean, "-")
		if clean == name {
			return clean
		}
		name = clean
	}
}

func (w *workbench) runBranchMutation(d *gitBranchDialog, run func(context.Context) error) {
	if w.branchDialog != d || w.project.Get() != d.tree || d.tree.git.busy.Get() {
		return
	}
	w.gitMutation(d.tree, run, func(err error) {
		if err == nil {
			w.openDialog.Set("")
			w.syncProject(d.tree)
		}
	})
}

type gitRevisionCandidate struct {
	key    string
	rev    string
	label  string
	detail string
	icon   glyph
}

func (w *workbench) gitCheckoutRevisionView(cx *core.Scope, d *gitBranchDialog, refs func() []workspace.GitRef, loaded func() bool, dismiss func()) core.Node {
	tr := locales.For(cx)
	query := core.NewSignal(cx, "")
	active := core.NewSignal(cx, 0)
	searchFocused := core.NewSignal(cx, false)
	field := new(core.Ref)
	busy := func() bool { return d.tree.git.busy.Get() || !d.tree.trusted.Get() }

	candidates := core.NewMemoFunc(cx, func() []gitRevisionCandidate {
		raw := strings.TrimSpace(query.Get())
		needle := strings.ToLower(raw)
		var items []gitRevisionCandidate
		exact := false
		for _, ref := range refs() {
			if needle != "" && !strings.Contains(strings.ToLower(ref.Name), needle) && !strings.Contains(strings.ToLower(ref.Tip), needle) {
				continue
			}
			icon, detail := icons.Branch, tr.LocalGitBranches()
			switch ref.Kind {
			case workspace.GitRemoteBranch:
				detail = tr.RemoteGitBranches()
			case workspace.GitTag:
				icon, detail = icons.Tag, tr.GitTags()
			}
			if raw != "" && ref.Name == raw {
				exact = true
			}
			items = append(items, gitRevisionCandidate{
				key:    ref.FullName,
				rev:    ref.FullName,
				label:  ref.Name,
				detail: detail,
				icon:   icon,
			})
		}
		if raw != "" && !exact {
			items = append(items, gitRevisionCandidate{
				key:    "rev:" + raw,
				rev:    raw,
				label:  raw,
				detail: tr.GitRevisionKind(),
				icon:   icons.Commit,
			})
		}
		return items
	}, nil)

	selectedItem := func() (gitRevisionCandidate, bool) {
		list := candidates.Get()
		if len(list) == 0 {
			return gitRevisionCandidate{}, false
		}
		idx := min(max(active.Get(), 0), len(list)-1)
		return list[idx], true
	}

	submit := func() {
		if busy() || d.composing.Get() {
			return
		}
		if item, ok := selectedItem(); ok {
			w.checkoutGitRevision(d, item.rev, item.label, workspace.GitCheckoutNormal)
		}
	}

	cx.Effect(func() {
		if !searchFocused.Get() || d.composing.Get() {
			return
		}
		bindings := core.KeyOptions{When: core.KeyAlways, Repeat: true}
		cx.OnKeyWith("down", bindings, func() {
			if n := len(candidates.Get()); n > 0 {
				active.Set((min(active.Get(), n-1) + 1) % n)
			}
		})
		cx.OnKeyWith("up", bindings, func() {
			if n := len(candidates.Get()); n > 0 {
				active.Set((min(active.Get(), n-1) - 1 + n) % n)
			}
		})
		cx.OnKeyWith("enter", core.KeyOptions{When: core.KeyAlways}, submit)
	})

	disabled := func() bool {
		if busy() || d.composing.Get() {
			return true
		}
		_, ok := selectedItem()
		return !ok
	}

	return core.View{TestID: "git-checkout-revision", Style: core.Style{Padding: core.All(14), Gap: 10}, Children: []core.Node{
		core.Text{Content: tr.GitCheckoutRevisionTitle(), Role: core.RoleHeader, Style: core.Style{FontWeight: ui.Semibold}},
		ui.Input{
			Ref: field, TestID: "git-checkout-revision.input",
			Label: tr.GitCheckoutRevisionTitle(), Placeholder: tr.GitCheckoutRevisionPlaceholder(),
			Value: query.Get, Disabled: busy, AutoFocus: true, NoAutoCorrect: true,
			SubmitBehavior:      core.SubmitBehaviorSubmit,
			OnFocus:             func() { searchFocused.Set(true) },
			OnBlur:              func() { searchFocused.Set(false) },
			OnCompositionChange: func(e core.Composition) { d.composing.Set(e.Composing) },
			OnChange: func(value string) {
				d.tree.git.errorMessage.Set("")
				query.Set(value)
				active.Set(0)
			},
			OnSubmit: func(string) { submit() },
		},
		core.Scroll{
			TestID: "git-checkout-revision.list", Role: core.RoleListbox, Label: tr.GitCheckoutRevisionTitle(),
			Style: core.Style{Height: core.Pt(240), BorderWidth: 1, CornerRadius: 6, Padding: core.Symmetric(4, 0)},
			StyleFunc: func() core.Style {
				return core.Style{BorderColor: role(cx, "popupBorder")()}
			},
			Children: []core.Node{
				core.Dynamic(func(cx *core.Scope) core.Node {
					list := candidates.Get()
					if len(list) == 0 {
						text := tr.NoGitBranchesMatch()
						if !loaded() {
							text = tr.Loading()
						}
						return core.Text{Content: text, Style: core.Style{Padding: core.Symmetric(8, 10)}, StyleFunc: ui.Colored(role(cx, "faint"))}
					}
					return core.Each(candidates.Get, func(item gitRevisionCandidate) string { return item.key }, func(cx *core.Scope, item func() gitRevisionCandidate, index func() int) core.Node {
						ref := new(core.Ref)
						isSelected := func() bool {
							list := candidates.Get()
							return len(list) > 0 && min(max(active.Get(), 0), len(list)-1) == index()
						}
						cx.Effect(func() {
							if isSelected() {
								cx.Post(func() { ref.Reveal(core.RevealOptions{Vertical: core.ScrollAlignNearest}) })
							}
						})
						return core.View{
							Ref: ref, Role: core.RoleOption, LabelFunc: func() string { return item().label },
							NoFocus: true, Selected: isSelected,
							Style: row.Merge(core.Style{Gap: 8, Height: core.Pt(w.metrics().row), Padding: core.Symmetric(0, 8), Margin: core.Symmetric(0, 4), CornerRadius: 4}),
							StyleFunc: func() core.Style {
								style := core.Style{Hover: &core.Style{Background: cx.Palette().SurfaceHover}}
								if isSelected() {
									style.Background = cx.Palette().Selection
								}
								return style
							},
							OnMouseEnter: func(core.MouseEvent) { active.Set(index()) },
							OnPress: func(core.PressEvent) {
								cur := item()
								w.checkoutGitRevision(d, cur.rev, cur.label, workspace.GitCheckoutNormal)
							},
							Children: []core.Node{
								icons.ViewOf(func() icons.Name { return item().icon }, 14, role(cx, "icon")),
								core.Text{ContentFunc: func() string { return item().label }, MaxLines: 1,
									Style:     fill.Merge(core.Style{FontFamily: codeFont, TextOverflow: core.EllipsizeTail}),
									StyleFunc: ui.Colored(role(cx, "strong"))},
								core.Text{ContentFunc: func() string { return item().detail }, MaxLines: 1,
									Style:     core.Style{FlexShrink: core.NoShrink, FontSize: labelSize},
									StyleFunc: ui.Colored(role(cx, "textMuted"))},
							},
						}
					})
				}),
			},
		},
		core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd}), Children: []core.Node{
			ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, Disabled: d.tree.git.busy.Get, OnPress: dismiss},
			ui.Button{TestID: "git-checkout-revision.apply", Text: tr.GitCheckout(), Variant: ui.ButtonPrimary, Disabled: disabled, OnPress: submit},
		}},
	}}
}
