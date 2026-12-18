package workbench

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func revealInFileManagerLabel(cx *core.Scope) string {
	tr := locales.For(cx)
	switch cx.Env().OS() {
	case core.OSMacOS:
		return tr.WelcomeRevealInFinder()
	case core.OSWindows:
		return tr.SettingsGitShowExplorer()
	default:
		return tr.SettingsGitShowFiles()
	}
}

func gitPatchRevealLabel(cx *core.Scope) string {
	tr := locales.For(cx)
	switch cx.Env().OS() {
	case core.OSMacOS:
		return tr.SettingsGitShowFinder()
	case core.OSWindows:
		return tr.SettingsGitShowExplorer()
	default:
		return tr.SettingsGitShowFiles()
	}
}

func (w *workbench) revealSavedGitPatch(tree *projectTree, path string) {
	w.cx.RevealFile(path, func(err error) {
		if err != nil && w.project.Get() == tree {
			w.notify(tree, icons.Warning, locales.GitCreatePatchTitle(w.cx), w.reason(err))
		}
	})
}

func (w *workbench) gitPatchSavedDialog(cx *core.Scope, d *gitPatchDialog, path string) core.Node {
	tr := locales.For(cx)
	remember := core.NewSignal(cx, false)
	choose := func(show bool) {
		if !w.currentGitPatch(d) {
			return
		}
		if remember.Get() {
			action := patchSavedNo
			if show {
				action = patchSavedReveal
			}
			w.rememberGitConfirmation(d.tree.root.Path,
				func(p gitConfirmationValues) bool { return p.PatchSaved != patchSavedDefault },
				func(p *gitConfirmationValues) { p.PatchSaved = action })
		}
		w.closeGitPatch(d)
		if show {
			w.revealSavedGitPatch(d.tree, path)
		}
	}
	cancel := func() { choose(false) }
	prompt := tr.SettingsGitPatchSavedFiles
	switch cx.Env().OS() {
	case core.OSMacOS:
		prompt = tr.SettingsGitPatchSavedFinder
	case core.OSWindows:
		prompt = tr.SettingsGitPatchSavedExplorer
	}
	dialog := centeredDialog(cx, 480)
	dialog.TestID, dialog.LabelFunc, dialog.DefaultOpen = "git-patch.saved", tr.GitCreatePatchTitle, true
	dialog.NoCloseOnEscape, dialog.OnCancel = true, cancel
	dialog.Children = []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node {
			cx.OnKeyWith("escape", core.KeyOptions{When: core.KeyAlways}, func() { core.TriggerBack(cx) })
			return centeredDialogTitle(cx, tr.GitCreatePatchTitle, cancel, nil)
		}),
		core.View{Style: core.Style{Gap: 14, Padding: core.Edges{Top: 6, Right: 14, Bottom: 12, Left: 14}}, Children: []core.Node{
			core.Text{ContentFunc: prompt},
			welcomeCheckbox(cx, "git-patch.saved.remember", tr.SettingsGitDontAsk, remember.Get, remember.Set),
			gitDialogButtons(
				ui.Button{TestID: "git-patch.saved.cancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline, OnPress: cancel},
				ui.Button{TestID: "git-patch.saved.show", TextFunc: tr.SettingsGitShow, OnPress: func() { choose(true) }},
			),
		}},
	}
	return dialog
}
