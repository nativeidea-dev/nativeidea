package workbench

import (
	"context"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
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
	gitBranchesID  = "vcs.branches"
	gitNewBranchID = "vcs.newBranch"
)

type gitBranchForm struct {
	source workspace.GitRef
	rename bool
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

type gitBranchDialog struct {
	tree       *projectTree
	invoker    *core.Ref
	anchor     *core.Ref
	form       *core.Signal[*gitBranchForm]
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
	branchesKey := "ctrl+shift+`"
	if w.cx.Env().OS() == core.OSMacOS {
		branchesKey = ""
	}
	return actionCatalog{
		{id: gitBranchesID, label: locales.Messages.GitBranches, menu: locales.Messages.Git, shortcut: branchesKey, reason: reason,
			run: func() { w.showGitBranches(nil) }},
		{id: gitNewBranchID, label: locales.Messages.NewGitBranch, menu: locales.Messages.Git, shortcut: "mod+alt+n", reason: reason,
			run: func() { w.showGitBranches(&gitBranchForm{}) }},
	}
}

func (w *workbench) branchWidget(cx *core.Scope, tree *projectTree) core.Node {
	return core.Show{When: func() bool { return tree.git.head.Get() != nil }, Then: func(cx *core.Scope) core.Node {
		ref := new(core.Ref)
		w.branchWidgetAnchor = ref
		cx.Cleanup(func() {
			if w.branchWidgetAnchor == ref {
				w.branchWidgetAnchor = nil
			}
		})
		expanded := func() bool {
			if d := w.branchDialog; w.openDialog.Get() == gitBranchesID && d != nil {
				return d.form.Get() == nil && d.checkout.Get() == nil
			}
			return false
		}
		return core.View{Ref: ref, TestID: "git.branch", Role: core.RoleButton, LabelFunc: func() string { return locales.GitBranches(cx) },
			Expanded: expanded, ShowsExpanded: true,
			Desktop: core.DesktopViewProps{WindowDrag: core.WindowDragOff},
			Style:   row.Merge(core.Style{Gap: 6, Height: core.Pt(30), Padding: core.Symmetric(0, 8), CornerRadius: 6}),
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
				core.Text{TestID: "git.head", MaxLines: 1, Style: core.Style{MaxWidth: core.Pt(116)}, ContentFunc: func() string {
					if head := tree.git.head.Get(); head != nil {
						if head.Branch != "" {
							return head.Branch
						}
						return head.Commit
					}
					return ""
				}, StyleFunc: func() core.Style { return w.textStyle(bodySize).Merge(core.Style{Color: role(cx, "strong")()}) }},
				icons.View(icons.ChevronDown, 12, role(cx, "textMuted")),
			}}
	}}
}

func (w *workbench) showGitBranches(form *gitBranchForm) {
	tree := w.project.Get()
	invoker, anchor := core.FocusedRef(w.cx), w.branchWidgetAnchor
	if form == nil && anchor != nil {
		invoker = anchor
	}
	tree.git.errorMessage.Set("")
	w.branchDialog = &gitBranchDialog{tree: tree, invoker: invoker, anchor: anchor, form: core.NewSignal(w.cx, form),
		composing: core.NewSignal(w.cx, false), checkout: core.NewSignal(w.cx, (*gitCheckoutReview)(nil)),
		tagRemotes: core.NewSignalFunc(w.cx, []workspace.GitTagRemote(nil), slices.Equal)}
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
	if form.source.Kind == workspace.GitRemoteBranch {
		_, initial, _ = strings.Cut(initial, "/")
	}
	if initial == "" {
		if head := d.tree.git.head.Get(); head != nil {
			initial = head.Branch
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
