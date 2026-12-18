package workbench

import (
	"strconv"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) projectGitBranchStatus(cx *core.Scope, tree *projectTree) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if !w.gitProjectSettings(tree.root.Path).showProjectBranch() {
			return nil
		}
		tr := locales.For(cx)
		status, head := tree.git.status.Get(), tree.git.head.Get()
		if status == nil || head == nil || head.Branch == "" || status.Branch != head.Branch {
			return nil
		}
		branchColor := "accent"
		if status.Upstream != "" {
			branchColor = "link"
		}
		branch := core.Text{Content: head.Branch, MaxLines: 1, Style: core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
			StyleFunc: ui.Colored(role(cx, branchColor))}
		children := []core.Node{branch}
		count := func(id string, number int, icon icons.Name, describe func(string) string) {
			if number == 0 {
				return
			}
			value := strconv.Itoa(number)
			label := describe(value)
			children = append(children, core.View{TestID: "project.git." + id, Label: label, Tooltip: core.Text{Content: label},
				Style: row.Merge(core.Style{Gap: 2, FlexShrink: core.NoShrink}), Children: []core.Node{
					icons.View(icon, 12, ui.Inherited), core.Text{Content: value, StyleFunc: ui.Colored(role(cx, "accent"))},
				}})
		}
		count("outgoing", status.Ahead, icons.GitOutgoing, tr.GitOutgoingCommitCount)
		count("incoming", status.Behind, icons.GitIncoming, tr.GitIncomingCommitCount)
		label, changes, tint := tr.GitNoLocalChanges(), "∅", "accent"
		if n := len(status.Changes); n != 0 {
			number := strconv.Itoa(n)
			label, changes, tint = tr.GitChangedFileCount(number), number+" Δ", "vcsModified"
		}
		children = append(children,
			core.Text{Content: "/", StyleFunc: ui.Colored(role(cx, "accent"))},
			core.View{Label: label, Tooltip: core.Text{Content: label}, Children: []core.Node{
				core.Text{Content: changes, StyleFunc: ui.Colored(role(cx, tint))},
			}})
		return core.View{TestID: "project.git.branchStatus",
			Style: row.Merge(core.Style{Gap: 4, FlexShrink: core.NoShrink, MaxWidth: core.Pct(80)}), Children: children}
	})
}
