package workbench

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/locales"
)

const runRerunConfirmationID = "run.confirmRerun"

type runRerunConfirmation struct {
	tree   *projectTree
	name   string
	stop   []runInstance
	launch func()
}

type runInstance struct {
	stop func()
	done <-chan struct{}
}

func (w *workbench) confirmRunRerun(tree *projectTree, config goRunConfig, prompt bool, launch func()) bool {
	if tree == nil {
		return false
	}
	if w.runRerunConfirmation.Get() != nil {
		return true
	}
	var instances []runInstance
	for _, session := range tree.executions.tabs.Get() {
		if session.active.Get() && sameRunConfig(config, session.config) && session.done != nil {
			instances = append(instances, runInstance{stop: session.cancel, done: session.done})
		}
	}
	if tree.services != nil {
		for _, session := range tree.services.allRunSessions() {
			if session.active.Get() && sameRunConfig(config, session.config) && session.done != nil {
				instances = append(instances, runInstance{stop: session.cancel, done: session.done})
			}
		}
	}
	for _, session := range tree.debug.tabs.Get() {
		if session.active.Get() && sameRunConfig(config, session.config) && session.done != nil {
			instances = append(instances, runInstance{stop: session.cancel, done: session.done})
		}
	}
	if len(instances) == 0 {
		return false
	}
	preferences := w.effectiveRunPreferences(tree.root.Path)
	if prompt && preferences.ConfirmRerun {
		confirmation := &runRerunConfirmation{tree: tree, name: config.Name, stop: instances, launch: launch}
		w.runRerunConfirmation.Set(confirmation)
		w.openDialog.Set(runRerunConfirmationID)
		return true
	}
	w.stopAndWaitForRunInstances(tree, instances, launch)
	return true
}

func (w *workbench) stopAndWaitForRunInstances(tree *projectTree, instances []runInstance, launch func()) {
	for _, instance := range instances {
		instance.stop()
	}
	go func() {
		for _, instance := range instances {
			<-instance.done
		}
		w.cx.Post(func() {
			if w.project.Get() == tree && tree.tools != nil {
				launch()
			}
		})
	}()
}

func (w *workbench) runRerunConfirmationView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	return core.Show{When: func() bool {
		return w.openDialog.Get() == runRerunConfirmationID && w.runRerunConfirmation.Get() != nil
	}, Then: func(cx *core.Scope) core.Node {
		confirmation := w.runRerunConfirmation.Get()
		remember := core.NewSignal(cx, false)
		close := func() {
			if w.runRerunConfirmation.Get() == confirmation {
				w.runRerunConfirmation.Set(nil)
				w.openDialog.Set("")
			}
		}
		cancel := close
		accept := func() {
			close()
			if w.project.Get() != confirmation.tree {
				return
			}
			if remember.Get() {
				w.disableRunConfirmation(confirmation.tree.root.Path, "ConfirmRerun")
			}
			w.stopAndWaitForRunInstances(confirmation.tree, confirmation.stop, confirmation.launch)
		}
		dialog := centeredDialog(cx, 440)
		dialog.TestID, dialog.LabelFunc = runRerunConfirmationID, tr.RunProcessRunningTitle
		dialog.Open = func() bool { return w.runRerunConfirmation.Get() == confirmation }
		dialog.OnCancel, dialog.OnConfirm = cancel, accept
		dialog.Children = []core.Node{
			core.View{Style: core.Style{Padding: core.All(18), Gap: 12}, Children: []core.Node{
				core.Text{Role: core.RoleHeader, ContentFunc: tr.RunProcessRunningTitle, Style: core.Style{FontWeight: ui.Semibold}},
				core.Text{Content: confirmation.name, Style: core.Style{FontWeight: ui.Semibold}},
				core.Text{ContentFunc: tr.RunProcessRerunPrompt},
				welcomeCheckbox(cx, runRerunConfirmationID+".remember", tr.SettingsDoNotAskAgain, remember.Get, remember.Set),
				core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd}), Children: []core.Node{
					recentRemovalButton(cx, runRerunConfirmationID+".cancel", tr.Cancel, cancel, false),
					recentRemovalButton(cx, runRerunConfirmationID+".confirm", tr.RunProcessRerun, accept, true),
				}},
			}},
		}
		return dialog
	}}
}

func (w *workbench) disableRunConfirmation(root, key string) {
	settings := cloneRunSettings(w.runPreferences.Get())
	setValue := func(preferences *runPreferences) bool {
		switch key {
		case "ConfirmRerun":
			preferences.ConfirmRerun = false
		case "ConfirmTerminate":
			preferences.ConfirmTerminate = false
		default:
			return false
		}
		return true
	}
	if root == "" {
		if !setValue(&settings.Global) {
			return
		}
	} else {
		overrides := settings.Projects[root]
		switch key {
		case "ConfirmRerun":
			overrides = updateEditorOverride(overrides, key, settings.Global.ConfirmRerun, false)
		case "ConfirmTerminate":
			overrides = updateEditorOverride(overrides, key, settings.Global.ConfirmTerminate, false)
		default:
			return
		}
		if len(overrides) == 0 {
			delete(settings.Projects, root)
		} else {
			settings.Projects[root] = overrides
		}
	}
	w.storeSetting(w.runPreferences.Set(settings))
}
