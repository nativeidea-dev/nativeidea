package workbench

import (
	"context"
	"maps"
	"path/filepath"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	trustProjectID   = "project.trust"
	revokeTrustID    = "project.revokeTrust"
	projectTrustPage = "projectTrust"
)

type trustPrompt struct {
	path        string
	request     uint64
	invoker     *core.Ref
	open        func()
	cancel      func()
	allowFolder bool
	accepted    bool
}

func (w *workbench) trustPromptFor(path string, open func()) {
	w.trustPrompt = &trustPrompt{path: path, request: w.projectRequest, invoker: core.FocusedRef(w.cx), open: open, allowFolder: true}
	w.openDialog.Set(trustProjectID)
}

func (w *workbench) trustPromptForRemote(path string, open, cancel func()) {
	w.trustPrompt = &trustPrompt{path: path, request: w.projectRequest, invoker: core.FocusedRef(w.cx), open: open, cancel: cancel}
	w.openDialog.Set(trustProjectID)
}

func (w *workbench) trustActions(projectRequired func(locales.Messages) string) actionCatalog {
	return actionCatalog{
		{id: trustProjectID, label: locales.Messages.TrustProject, menu: locales.Messages.FileMenu, reason: func(tr locales.Messages) string {
			if reason := projectRequired(tr); reason != "" {
				return reason
			}
			if w.project.Get().trusted.Get() {
				return tr.ProjectAlreadyTrusted()
			}
			return ""
		}, run: func() {
			tree := w.project.Get()
			if tree.remote != nil {
				w.trustPromptForRemote(tree.canonical, nil, nil)
				return
			}
			w.trustPromptFor(tree.canonical, nil)
		}},
		{id: revokeTrustID, label: locales.Messages.RevokeProjectTrust, menu: locales.Messages.FileMenu, reason: w.trustedProjectReason,
			run: func() { w.setProjectTrust(w.project.Get().canonical, false, false) }},
	}
}

func (w *workbench) trustedProjectReason(tr locales.Messages) string {
	tree := w.project.Get()
	if tree == nil {
		return tr.RequiresProject()
	}
	if !tree.trusted.Get() {
		return tr.ProjectRestricted()
	}
	return ""
}

func (w *workbench) guardExecutionActions(actions actionCatalog) {
	for i := range actions {
		switch actions[i].id {
		case runAnythingID, goBuildID, buildModuleID, rebuildProjectID, buildArtifactsID, cmakeConfigureID, cmakeBuildID,
			dotnetRestoreID, dotnetBuildID, dotnetRunID, dotnetTestID,
			goRunID, goTestID, goRerunID, goCoverageID, profilerRunID, debugGoID, debugRerunID, goRunContextID, goDebugContextID,
			terminalToolID, newTerminalID, pythonConsoleExecID,
			goDeclarationID, goCompletionID, goFindUsagesID, reformatGoID, optimizeImportsID, codeCleanupID, renameGoID,
			gitCommitID, gitCommitAndPushID, gitRollbackID, gitCreateRepoID, gitAddToVcsID, gitIgnoreSharedID, gitIgnoreLocalID,
			gitStageID, gitUnstageID, gitNewBranchID, gitNewWorktreeID, gitStashID, gitUnstashID,
			httpRunID, httpRunAllID, httpCurlID, httpPublicID, httpPrivateID, graphqlRunID, graphqlIntrospectID,
			frameworksRunSelectedID, frameworksRailsRoutesID, frameworksRailsMigrateStatusID, frameworksRailsTestID,
			deploymentUploadDefaultID, deploymentUploadID, deploymentDownloadDefaultID, deploymentDownloadID, deploymentDeleteID,
			deploymentSyncDefaultID, deploymentSyncID, deploymentToggleAutoID, deploymentBrowseRemoteID, deploymentOpenBrowserID:
			original := actions[i].reason
			actions[i].reason = func(tr locales.Messages) string {
				if reason := w.trustedProjectReason(tr); reason != "" {
					return reason
				}
				if original != nil {
					return original(tr)
				}
				return ""
			}
		}
	}
}

func (w *workbench) setProjectTrust(path string, trusted, folder bool) bool {
	if !trusted && w.plugins != nil && w.plugins.database != nil {
		w.plugins.database.clearPendingEventsAndRoutes()
	}
	err := w.projectTrust.Update(func(d workspace.TrustDecisions) workspace.TrustDecisions {
		d.SetProject(path, trusted)
		if trusted && folder {
			d.AddLocation(filepath.Dir(path))
		}
		return d
	})
	w.storeSetting(err)
	return err == nil
}

func (w *workbench) projectTrustDialog(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	close := func() { w.openDialog.Set("") }
	return base.Dialog{Animation: core.ModalNone, TestID: "project-trust.dialog", Label: tr.TrustAndOpenProject(),
		Open: func() bool { return w.openDialog.Get() == trustProjectID }, OnCancel: close,
		OnClose: func() {
			prompt := w.trustPrompt
			w.trustPrompt = nil
			if prompt == nil {
				return
			}
			if prompt.accepted && prompt.open != nil && prompt.request == w.projectRequest {
				open := prompt.open
				w.cx.Post(open)
			} else {
				if prompt.cancel != nil {
					prompt.cancel()
				}
				if prompt.invoker != nil {
					prompt.invoker.Focus()
				}
			}
		},
		PopupStyle: core.Style{Width: core.Pt(600), MaxWidth: core.Pct(96), Padding: core.All(16), CornerRadius: 10, BorderWidth: 1},
		PopupStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Background: p.Colors["raised"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p)}
		},
		Children: []core.Node{core.Func(func(cx *core.Scope) core.Node {
			prompt := w.trustPrompt
			if prompt == nil {
				return nil
			}
			folder := core.NewSignal(cx, false)
			message := core.NewSignal(cx, "")
			choose := func(trusted bool) {
				if prompt.request != w.projectRequest {
					close()
					return
				}
				if !w.setProjectTrust(prompt.path, trusted, folder.Get()) {
					message.Set(tr.ProjectTrustSaveFailed())
					return
				}
				prompt.accepted = true
				close()
			}
			title := tr.TrustAndOpenProject()
			cancelLabel := tr.DontOpenProject()
			if prompt.open == nil {
				title = tr.TrustProject()
				cancelLabel = tr.Cancel()
			}
			actions := make([]core.Node, 0, 3)
			if prompt.open != nil {
				actions = append(actions, ui.Button{TestID: "project-trust.preview", Text: tr.PreviewRestricted(), Variant: ui.ButtonOutline, AutoFocus: true, OnPress: func() { choose(false) }})
			}
			actions = append(actions,
				ui.Button{TestID: "project-trust.cancel", Text: cancelLabel, Variant: ui.ButtonOutline, OnPress: close},
				ui.Button{TestID: "project-trust.accept", TextFunc: func() string {
					if folder.Get() {
						return tr.TrustProjectFolder()
					}
					return tr.TrustProject()
				}, Variant: ui.ButtonPrimary, AutoFocus: prompt.open == nil, OnPress: func() { choose(true) }},
			)
			return core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
				core.View{Style: row.Merge(core.Style{Gap: 9}), Children: []core.Node{
					icons.View(icons.Warning, 22, nil),
					core.Text{Role: core.RoleHeader, Content: title, Style: core.Style{FontWeight: ui.Semibold, FontSize: querySize}},
				}},
				core.Text{TestID: "project-trust.path", Content: prompt.path, MaxLines: 1,
					Style: core.Style{TextOverflow: core.EllipsizeMiddle, Color: core.ColorTextMuted}},
				core.Text{Content: tr.ProjectTrustExecution()},
				core.Text{Content: tr.ProjectTrustPreview()},
				core.Show{When: func() bool { return prompt.allowFolder }, Then: func(cx *core.Scope) core.Node {
					return ui.Checkbox{TestID: "project-trust.location", Checked: folder.Get, OnChange: folder.Set,
						Text: tr.TrustProjectsIn(filepath.Dir(prompt.path))}
				}},
				notice(cx, "project-trust.error", message),
				core.View{Style: row.Merge(core.Style{Gap: 8, JustifyContent: core.JustifyEnd, Wrap: core.Wrap}), Children: actions},
			}}
		})},
	}
}

func (w *workbench) watchTrust(cx *core.Scope, tree *projectTree) {
	cx.Effect(func() {
		trusted, _ := w.projectTrust.Get().Decision(tree.canonical)
		if trusted == tree.trusted.GetUntracked() {
			return
		}
		tree.root.SetRestricted(!trusted)
		if tree.remote != nil {
			tree.remote.setTrustState(trusted)
		}
		if trusted {
			tree.tools, tree.stopTools = context.WithCancel(tree.ctx)
			tree.trusted.Set(true)
			// P1-02: Restore router event/diagnostics delivery immediately on
			// re-trust even when existing Session instances are reused without AddSession!
			if tree.lsp != nil {
				tree.lsp.resumeTrust()
			}
			if w.tsWatchEnabledForProject(tree) && tree.problems.tsTab.Get() {
				w.startTypeScriptWatch(tree)
			}
			return
		}
		w.stopTypeScriptWatch(tree)
		tree.problems.tsWatch.diagnostics.Set(map[string][]editor.Diagnostic{})
		tree.problems.tsWatch.errorCount.Set(0)
		// Synchronously mark project untrusted in liveToolPolicy and cancel in-flight
		// auto-sync BEFORE stopping running tools so exiting debug/LSP sessions cannot
		// promote a pending version during trust revocation.
		w.updateLiveToolPolicy(tree, false)
		if tree.toolSync != nil {
			tree.toolSync.stop()
		}
		if tree.lombok != nil {
			tree.lombok.clearInjectedOnRevoke()
		}
		tree.lsp.revokeTrust()
		tree.stopTools()
		tree.tools, tree.stopTools = nil, nil
		tree.trusted.Set(false)
		if w.plugins != nil && w.plugins.database != nil {
			w.plugins.database.clearPendingEventsAndRoutes()
		}
		if active := tree.goService.GetUntracked(); active != nil {
			if active.cancel != nil {
				active.cancel()
			}
			active.running.Set(false)
		}
		tree.goService.Set(nil)
		if tree.goReadyGen != nil {
			tree.goReadyGen.Set(0)
		}
		if tree.goSessionGen != nil {
			tree.goSessionGen.Update(func(n uint64) uint64 { return n + 1 })
		}
		if tree.problems != nil {
			clear(tree.problems.lastSeq)
			tree.problems.lastSeqGen = 0
			tree.problems.reports.Set(map[string]goProblemFile{})
		}
		tree.git.refresh.Update(func(n uint64) uint64 { return n + 1 })
		for _, tab := range tree.terminals.tabs.GetUntracked() {
			w.closeTerminal(tree, tab)
		}
		for _, id := range []string{servicesPaneID, runPaneID, buildPaneID, debugPaneID} {
			w.hideDock(tree, id)
		}
	})
}

func (w *workbench) restrictedBanner(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	return core.Show{When: func() bool { return !tree.trusted.Get() }, Then: func(cx *core.Scope) core.Node {
		return core.View{TestID: "project-trust.banner", Role: core.RoleStatus, Style: row.Merge(core.Style{Gap: 8, Padding: core.Symmetric(5, 10), Borders: core.Edges{Bottom: 1}}),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				return core.Style{Background: ui.Mix(p.Surface, p.Warning, 0.16), BorderColor: p.Colors["line"]}
			},
			Children: []core.Node{
				icons.View(icons.Warning, 16, nil),
				core.Text{Content: tr.ProjectRestricted(), Style: fill},
				ui.Button{TestID: trustProjectID, Text: tr.TrustProject(), Variant: ui.ButtonOutline, OnPress: func() { w.runAction(trustProjectID) }},
			}}
	}}
}

func (w *workbench) editTrustedLocation(cx *core.Scope) {
	tr := locales.For(cx)
	cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.AddTrustedLocation()}, func(dirs []core.Directory, err error) {
		if err != nil || len(dirs) == 0 {
			w.storeSetting(err)
			return
		}
		go func() {
			path, err := filepath.EvalSymlinks(dirs[0].Path)
			cx.Post(func() {
				if err == nil {
					err = w.projectTrust.Update(func(d workspace.TrustDecisions) workspace.TrustDecisions {
						d.AddLocation(path)
						return d
					})
				}
				w.storeSetting(err)
			})
		}()
	})
}

func (w *workbench) trustSettingsView(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	rowFor := func(path, label string, action func()) core.Node {
		return core.View{Style: row.Merge(core.Style{Gap: 8, MaxWidth: core.Pt(620), AlignSelf: core.AlignStretch}), Children: []core.Node{
			core.Text{Content: path, MaxLines: 1, Style: fill.Merge(core.Style{TextOverflow: core.EllipsizeTail})},
			ui.Button{Text: label, Variant: ui.ButtonOutline, Style: core.Style{FlexShrink: core.NoShrink}, OnPress: action},
		}}
	}
	return settingsPage(cx, "settings.projectTrust", []func() string{tr.AppearanceAndBehavior, tr.ProjectTrustSettings},
		core.Dynamic(func(cx *core.Scope) core.Node {
			d := w.projectTrust.Get()
			trustedHeading := settingsSectionTitle(cx, tr.TrustedProjects)
			trustedHeading.Style.Margin.Top = 6
			trusted := []core.Node{trustedHeading}
			restricted := []core.Node{settingsSectionTitle(cx, tr.RestrictedProjects)}
			for _, path := range slices.Sorted(maps.Keys(d.Projects)) {
				if d.Projects[path] {
					trusted = append(trusted, rowFor(path, tr.RevokeProjectTrust(), func() {
						w.setProjectTrust(path, false, false)
					}))
				} else {
					restricted = append(restricted, rowFor(path, tr.TrustProject(), func() { w.setProjectTrust(path, true, false) }))
				}
			}
			nodes := []core.Node{
				core.Text{Content: tr.ProjectTrustImmediate(), Style: core.Style{Color: core.ColorTextMuted}},
			}
			nodes = append(nodes, trusted...)
			if len(restricted) > 1 {
				nodes = append(nodes, restricted...)
			}
			nodes = append(nodes, settingsSectionTitle(cx, tr.TrustedLocations))
			for _, path := range d.Locations {
				nodes = append(nodes, rowFor(path, tr.RemoveTrustedLocation(), func() {
					w.storeSetting(w.projectTrust.Update(func(next workspace.TrustDecisions) workspace.TrustDecisions {
						next.RemoveLocation(path)
						return next
					}))
				}))
			}
			nodes = append(nodes, ui.Button{TestID: "project-trust.add-location", Text: tr.AddTrustedLocation(), Variant: ui.ButtonOutline,
				Style:   core.Style{AlignSelf: core.AlignStart},
				OnPress: func() { w.editTrustedLocation(cx) }})
			return core.View{Style: core.Style{Gap: 10, AlignSelf: core.AlignStretch}, Children: nodes}
		}),
	)
}
