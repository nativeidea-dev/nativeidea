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

const gitNewTagID = "vcs.newTag"

type gitTagDialog struct {
	tree    *projectTree
	invoker *core.Ref
	commit  workspace.GitCommit
}

func (w *workbench) gitTagAction() workbenchAction {
	return workbenchAction{id: gitNewTagID, label: locales.Messages.GitNewTag, menu: locales.Messages.Git,
		reason: w.gitWriteReason, run: func() { w.openGitTag(w.project.Get(), workspace.GitCommit{}) }}
}

func (w *workbench) openGitTag(tree *projectTree, commit workspace.GitCommit) {
	if w.project.Get() == tree && w.openDialog.Get() == "" && !w.closing.Get() && w.gitWriteReason(locales.For(w.cx)) == "" {
		w.tagDialog = &gitTagDialog{tree: tree, invoker: core.FocusedRef(w.cx), commit: commit}
		w.openDialog.Set(gitNewTagID)
	}
}

func (w *workbench) gitTagView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	current := func() *gitTagDialog {
		if w.openDialog.Get() == gitNewTagID {
			return w.tagDialog
		}
		return nil
	}
	dismiss := func() {
		if d := current(); d != nil && !d.tree.git.busy.Get() {
			w.openDialog.Set("")
			w.tagDialog = nil
			cx.Post(func() {
				if w.project.Get() == d.tree && w.openDialog.Get() == "" && d.invoker != nil {
					d.invoker.Focus()
				}
			})
		}
	}
	return ui.Dialog{TestID: "git-tag-dialog", Open: func() bool { return current() != nil },
		TitleFunc: func() string {
			if d := current(); d != nil && d.commit.Hash != "" {
				return tr.GitTagOnCommit(d.commit.Short)
			}
			return tr.GitTagTitle()
		},
		TitleStyle: core.Style{FontSize: bodySize, FontWeight: ui.Semibold}, NoCloseOnBackdropPress: true,
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				dismiss()
			}
		},
		StyleFunc: func() core.Style { return gitReferenceDialogStyle(cx, 500) },
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			if d := current(); d != nil {
				return w.gitTagForm(cx, d, dismiss)
			}
			return nil
		})}}
}

func (w *workbench) gitTagForm(cx *core.Scope, d *gitTagDialog, dismiss func()) core.Node {
	tr, tree := locales.For(cx), d.tree
	revision := "HEAD"
	nameLabel, createLabel := tr.GitTagName(), tr.GitTagCreate()
	fromLog := d.commit.Hash != ""
	if fromLog {
		revision = d.commit.Hash
		nameLabel, createLabel = tr.GitLogTagName(), tr.GitLogTagCreate()
	}
	name, commit, message := core.NewSignal(cx, ""), core.NewSignal(cx, revision), core.NewSignal(cx, "")
	force, ready := core.NewSignal(cx, false), core.NewSignal(cx, false)
	reload := core.NewSignal(cx, uint64(0))
	existing := core.NewSignalFunc(cx, map[string]string(nil), nil)
	operationError := core.NewSignal(cx, "")
	cx.Effect(func() {
		reload.Get()
		ready.Set(false)
		request, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			refs, err := tree.root.GitRefs(request)
			tags := make(map[string]string)
			for _, ref := range refs {
				if ref.Kind == workspace.GitTag {
					tags[ref.Name] = ref.Tip
				}
			}
			cx.Post(func() {
				if request.Err() != nil || w.tagDialog != d || w.project.Get() != tree {
					return
				}
				ready.Set(err == nil)
				if err != nil {
					operationError.Set(w.gitError(err))
					return
				}
				existing.Set(tags)
			})
		}()
	})
	validation := func() string {
		tag := strings.TrimSpace(name.Get())
		switch {
		case name.Get() == "":
			return ""
		case !workspace.ValidGitTagName(tag):
			return tr.GitInvalidTagName()
		case !force.Get() && existing.Get()[tag] != "":
			return tr.GitTagExists(tag)
		}
		return ""
	}
	busy := func() bool { return tree.git.busy.Get() || !tree.trusted.Get() }
	disabled := func() bool {
		return busy() || !ready.Get() || strings.TrimSpace(name.Get()) == "" || validation() != ""
	}
	create := func() {
		if disabled() || w.tagDialog != d || w.project.Get() != tree {
			return
		}
		tag, revision, text := strings.TrimSpace(name.Get()), commit.Get(), message.Get()
		previous := ""
		if force.Get() {
			previous = existing.Get()[tag]
		}
		operationError.Set("")
		w.gitMutation(tree, func(ctx context.Context) error {
			return tree.root.GitCreateTag(ctx, tag, revision, text, previous)
		}, func(err error) {
			if w.tagDialog != d {
				return
			}
			if err != nil {
				if errors.Is(err, workspace.ErrGitRefChanged) {
					force.Set(false)
					reload.Update(func(n uint64) uint64 { return n + 1 })
					operationError.Set(tr.GitTagChanged())
					return
				}
				operationError.Set(w.gitError(err))
				return
			}
			dismiss()
			title := tr.GitTagCreated(tag)
			if fromLog {
				title = tr.GitTagCreatedOn(tag, d.commit.Short)
			}
			w.notify(tree, icons.Info, title, "")
		})
	}
	line := gitRepositoryFormRow(cx)
	nameInput := core.View{Style: fill, Children: []core.Node{
		ui.Input{TestID: "git-tag.name", Label: nameLabel, Value: name.Get, OnChange: name.Set,
			AutoFocus: true, NoAutoCorrect: true, Disabled: busy, Invalid: func() bool { return validation() != "" },
			OnSubmit: func(string) { create() }},
		core.Show{When: func() bool { return validation() != "" }, Then: func(cx *core.Scope) core.Node {
			return core.Text{TestID: "git-tag.validation", Role: core.RoleStatus, ContentFunc: validation,
				Style: core.Style{FontSize: labelSize, Padding: core.Edges{Top: 3}}, StyleFunc: ui.Colored(role(cx, "danger"))}
		}},
	}}
	var fields []core.Node
	if fromLog {
		fields = []core.Node{core.Text{Content: nameLabel}, nameInput}
	} else {
		fields = []core.Node{
			line(tr.GitTagRepository(), core.Text{Content: filepath.Base(tree.root.Path), MaxLines: 1, Style: fill}),
			line(tr.GitTagCurrentBranch(), core.Text{ContentFunc: func() string {
				head := tree.git.head.Get()
				if head == nil || head.Branch == "" {
					return tr.GitTagDetachedHead()
				}
				return head.Branch
			}, MaxLines: 1, Style: fill}),
			line(nameLabel, nameInput),
			line("", ui.Checkbox{TestID: "git-tag.force", Text: tr.GitTagForce(), Checked: force.Get, OnChange: force.Set, Disabled: busy}),
			line(tr.GitTagCommit(), ui.Input{TestID: "git-tag.commit", Label: tr.GitTagCommit(), Value: commit.Get,
				OnChange: commit.Set, Disabled: busy, Style: fill, NoAutoCorrect: true, OnSubmit: func(string) { create() }}),
			line(tr.GitTagMessage(), ui.Input{TestID: "git-tag.message", Label: tr.GitTagMessage(), Value: message.Get,
				Placeholder: tr.GitTagMessageHint(), OnChange: message.Set, Disabled: busy, Multiline: true,
				Style: fill.Merge(core.Style{Height: core.Pt(86)})}),
		}
	}
	return core.View{Style: core.Style{Gap: 9, FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.Scroll{Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{
			core.View{Style: core.Style{Gap: 8, Padding: core.All(1)}, Children: fields},
		}},
		notice(cx, "git-tag.error", operationError),
		gitDialogButtons(
			ui.Button{Text: tr.Cancel(), Variant: ui.ButtonOutline, Disabled: tree.git.busy.Get, OnPress: dismiss},
			ui.Button{TestID: "git-tag.create", Text: createLabel, Variant: ui.ButtonPrimary, Disabled: disabled, OnPress: create},
		),
	}}
}
