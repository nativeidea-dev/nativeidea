package workbench

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const gitResetHeadID = "vcs.resetHead"

type gitResetDialog struct {
	tree    *projectTree
	invoker *core.Ref
	commit  workspace.GitCommit
}

var gitResetChoices = []struct {
	mode workspace.GitResetMode
	name func(locales.Messages) string
	hint func(locales.Messages) string
}{
	{workspace.GitResetSoft, locales.Messages.GitResetSoft, locales.Messages.GitResetSoftHint},
	{workspace.GitResetMixed, locales.Messages.GitResetMixed, locales.Messages.GitResetMixedHint},
	{workspace.GitResetHard, locales.Messages.GitResetHard, locales.Messages.GitResetHardHint},
	{workspace.GitResetKeep, locales.Messages.GitResetKeep, locales.Messages.GitResetKeepHint},
}

func (w *workbench) gitResetAction() workbenchAction {
	return workbenchAction{id: gitResetHeadID, label: locales.Messages.GitResetHead, menu: locales.Messages.Git,
		reason: w.gitResetReason, run: func() { w.openGitReset(w.project.Get(), workspace.GitCommit{}) }}
}

func (w *workbench) gitResetReason(tr locales.Messages) string {
	if why := w.gitWriteReason(tr); why != "" {
		return why
	}
	state := w.project.Get().git.conflicts.Get()
	if state.context.InProgress() || state.unresolved > 0 {
		return tr.GitOperationInProgress()
	}
	return ""
}

func (w *workbench) openGitReset(tree *projectTree, commit workspace.GitCommit) {
	if w.project.Get() == tree && w.openDialog.Get() == "" && !w.closing.Get() && w.gitResetReason(locales.For(w.cx)) == "" {
		w.resetDialog = &gitResetDialog{tree: tree, invoker: core.FocusedRef(w.cx), commit: commit}
		w.openDialog.Set(gitResetHeadID)
	}
}

func (w *workbench) gitResetView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	current := func() *gitResetDialog {
		if w.openDialog.Get() == gitResetHeadID {
			return w.resetDialog
		}
		return nil
	}
	dismiss := func() {
		if d := current(); d != nil && !d.tree.git.busy.Get() {
			w.openDialog.Set("")
			w.resetDialog = nil
			cx.Post(func() {
				if w.project.Get() == d.tree && w.openDialog.Get() == "" && d.invoker != nil {
					d.invoker.Focus()
				}
			})
		}
	}
	return ui.Dialog{TestID: "git-reset-dialog", TitleFunc: tr.GitResetTitle, Open: func() bool { return current() != nil },
		TitleStyle: core.Style{FontSize: bodySize, FontWeight: ui.Semibold}, NoCloseOnBackdropPress: true,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				dismiss()
			}
		},
		StyleFunc: func() core.Style { return gitReferenceDialogStyle(cx, 520) },
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			if d := current(); d != nil {
				return w.gitResetForm(cx, d, dismiss)
			}
			return nil
		})}}
}

func (w *workbench) gitResetForm(cx *core.Scope, d *gitResetDialog, dismiss func()) core.Node {
	tr, tree := locales.For(cx), d.tree
	revision := d.commit.Hash
	if revision == "" {
		revision = "HEAD"
	}
	target := core.NewSignal(cx, revision)
	mode := core.NewSignal(cx, workspace.GitResetMixed)
	state := core.NewSignal(cx, (*workspace.GitConflicts)(nil))
	reload := core.NewSignal(cx, uint64(0))
	message := core.NewSignal(cx, "")
	pending := core.NewSignal(cx, false)
	current := func() bool {
		return w.resetDialog == d && w.openDialog.Get() == gitResetHeadID && w.project.Get() == tree && !w.closing.Get()
	}
	cx.Effect(func() {
		reload.Get()
		state.Set(nil)
		request, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			snapshot, err := tree.root.GitConflicts(request)
			cx.Post(func() {
				if request.Err() != nil || !current() {
					return
				}
				if err != nil {
					message.Set(w.gitError(err))
					return
				}
				state.Set(&snapshot)
			})
		}()
	})
	busy := func() bool { return pending.Get() || tree.git.busy.Get() }
	disabled := func() bool {
		info := state.Get()
		return busy() || !tree.trusted.Get() || info == nil ||
			info.InProgress() || len(info.Files) != 0 || strings.TrimSpace(target.Get()) == ""
	}
	branch := func() string {
		head := tree.git.head.Get()
		if head == nil || head.Branch == "" {
			return tr.GitTagDetachedHead()
		}
		return head.Branch
	}
	submit := func() {
		if disabled() || !current() {
			return
		}
		review, rev, choice := state.Get().GitConflictContext, target.Get(), mode.Get()
		pending.Set(true)
		w.saveBeforeClose(w.allTabs(), func(clean bool) {
			pending.Set(false)
			if !clean || !current() || disabled() {
				return
			}
			message.Set("")
			w.gitMutation(tree, func(ctx context.Context) error {
				return tree.root.GitReset(ctx, review, rev, choice)
			}, func(err error) {
				w.syncProject(tree)
				if !current() {
					return
				}
				switch {
				case err == nil:
					dismiss()
					if d.commit.Hash != "" {
						rev = d.commit.Short
					}
					w.notify(tree, icons.Info, tr.GitResetDone(branch(), strings.TrimSpace(rev), string(choice)), "")
				case errors.Is(err, workspace.ErrGitHeadChanged):
					message.Set(tr.GitResetHeadChanged())
					reload.Update(func(n uint64) uint64 { return n + 1 })
				default:
					message.Set(w.gitError(err))
				}
			})
		})
	}
	contents := gitResetFields(cx, d, target, mode, branch, busy, submit)
	return core.View{Style: core.Style{Gap: 9, MinHeight: core.Pt(0), FlexShrink: core.Shrink(1)}, Children: []core.Node{
		core.Scroll{Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{contents}},
		notice(cx, "git-reset.error", message),
		gitDialogButtons(
			ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, Disabled: busy, OnPress: dismiss},
			ui.Button{TestID: "git-reset.apply", Text: tr.GitResetApply(), Variant: ui.ButtonPrimary, Disabled: disabled, OnPress: submit},
		),
	}}
}

func gitResetFields(cx *core.Scope, d *gitResetDialog, target *core.Signal[string], mode *core.Signal[workspace.GitResetMode],
	branch func() string, busy func() bool, submit func()) core.Node {
	tr := locales.For(cx)
	content := core.View{Style: core.Style{Gap: 8, Padding: core.All(1)}}
	if d.commit.Hash != "" {
		summary := d.commit.Short + " " + d.commit.Subject
		if d.commit.Author != "" {
			summary += " · " + d.commit.Author
		}
		var choices []core.Node
		for _, option := range gitResetChoices {
			choices = append(choices, ui.Radio{TestID: "git-reset.mode." + string(option.mode), Label: option.name(tr), Hint: option.hint(tr),
				Checked: func() bool { return mode.Get() == option.mode }, OnChange: func(bool) { mode.Set(option.mode) },
				Disabled: busy, Children: []core.Node{
					core.View{Style: fill.Merge(core.Style{Gap: 2}), Children: []core.Node{
						core.Text{Content: option.name(tr)},
						core.Text{Content: option.hint(tr), Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					}},
				}})
		}
		content.Children = []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 8, Padding: core.All(6), Wrap: core.Wrap}),
				Children: []core.Node{
					core.Text{ContentFunc: branch, Style: core.Style{FontWeight: ui.Semibold}},
					icons.View(icons.Right, 14, ui.Inherited), core.Text{Content: summary, Style: fill},
				}},
			core.Text{Content: tr.GitResetDescription()},
			ui.RadioGroup{Label: tr.GitResetType(), Children: choices},
		}
		return content
	}
	var options []ui.Option[workspace.GitResetMode]
	for _, item := range gitResetChoices {
		options = append(options, ui.Option[workspace.GitResetMode]{Value: item.mode, Label: item.name(tr)})
	}
	line := gitRepositoryFormRow(cx)
	content.Children = []core.Node{
		line(tr.GitTagRepository(), core.Text{Content: filepath.Base(d.tree.root.Path), Style: fill}),
		line(tr.GitTagCurrentBranch(), core.Text{ContentFunc: branch, Style: fill}),
		line(tr.GitResetTypeLabel(), core.View{Style: fill.Merge(core.Style{Gap: 4}), Children: []core.Node{
			ui.Select[workspace.GitResetMode]{TestID: "git-reset.mode", Label: tr.GitResetType(), Options: options, Value: mode.Get, OnChange: mode.Set, Disabled: busy},
			core.Text{ContentFunc: func() string {
				for _, item := range gitResetChoices {
					if item.mode == mode.Get() {
						return item.hint(tr)
					}
				}
				return ""
			}, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
		}}),
		line(tr.GitResetTarget(), ui.Input{TestID: "git-reset.target", Label: tr.GitResetTarget(), Value: target.Get, OnChange: target.Set,
			Disabled: busy, AutoFocus: true, NoAutoCorrect: true, Style: fill, OnSubmit: func(string) { submit() }}),
	}
	return content
}
