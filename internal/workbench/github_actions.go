package workbench

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	gitHubActionsPaneID   = "githubActions"
	gitHubActionsToolID   = "toolwindow.githubActions"
	gitHubActionsActionID = "vcs.github.actions"
)

type gitActionsSession struct {
	targets         *core.Signal[[]gitPRTarget]
	selectedTarget  *core.Signal[string]
	workflows       *core.Signal[[]workspace.GitHubWorkflow]
	workflowFilter  *core.Signal[int64]
	branchFilter    *core.Signal[string]
	viewer          *core.Signal[workspace.GitHubViewer]
	signedIn        *core.Signal[bool]
	runs            *core.Signal[[]workspace.GitHubWorkflowRun]
	selectedRunID   *core.Signal[int64]
	jobs            *core.Signal[[]workspace.GitHubWorkflowJob]
	selectedJobID   *core.Signal[int64]
	jobLogs         *core.Signal[string]
	repoReadOnly    *core.Signal[bool]
	loadingRuns     *core.Signal[bool]
	loadingJobs     *core.Signal[bool]
	loadingLogs     *core.Signal[bool]
	mutating        *core.Signal[bool]
	errorMessage    *core.Signal[string]
	statusMessage   *core.Signal[string]
	refreshSeq      *core.Signal[uint64]
	fallbackToken   string
}

func newGitActionsSession(cx *core.Scope) *gitActionsSession {
	return &gitActionsSession{
		targets:        core.NewSignalFunc(cx, []gitPRTarget(nil), slices.Equal),
		selectedTarget: core.NewSignal(cx, ""),
		workflows:      core.NewSignalFunc(cx, []workspace.GitHubWorkflow(nil), slices.Equal),
		workflowFilter: core.NewSignal(cx, int64(0)),
		branchFilter:   core.NewSignal(cx, ""),
		viewer:         core.NewSignal(cx, workspace.GitHubViewer{}),
		signedIn:       core.NewSignal(cx, false),
		runs:           core.NewSignalFunc(cx, []workspace.GitHubWorkflowRun(nil), slices.Equal),
		selectedRunID:  core.NewSignal(cx, int64(0)),
		jobs:           core.NewSignalFunc(cx, []workspace.GitHubWorkflowJob(nil), nil),
		selectedJobID:  core.NewSignal(cx, int64(0)),
		jobLogs:        core.NewSignal(cx, ""),
		repoReadOnly:   core.NewSignal(cx, false),
		loadingRuns:    core.NewSignal(cx, false),
		loadingJobs:    core.NewSignal(cx, false),
		loadingLogs:    core.NewSignal(cx, false),
		mutating:       core.NewSignal(cx, false),
		errorMessage:   core.NewSignal(cx, ""),
		statusMessage:  core.NewSignal(cx, ""),
		refreshSeq:     core.NewSignal(cx, uint64(0)),
	}
}

func (s *gitActionsSession) activeTarget() (gitPRTarget, bool) {
	list := s.targets.Get()
	if len(list) == 0 {
		return gitPRTarget{}, false
	}
	want := s.selectedTarget.Get()
	for _, t := range list {
		if t.key() == want {
			return t, true
		}
	}
	return list[0], true
}

func (s *gitActionsSession) effectiveReadOnly(w *workbench, tree *projectTree) bool {
	if tree != nil && !tree.trusted.Get() {
		return true
	}
	remoteHost := ""
	if t, ok := s.activeTarget(); ok {
		remoteHost = t.Repo.Host
	}
	root := ""
	if tree != nil {
		root = tree.root.Path
	}
	if w.resolveGitHubAccount(root, remoteHost).ReadOnly {
		return true
	}
	return s.viewer.Get().ReadOnly || s.repoReadOnly.Get()
}

func (s *gitActionsSession) triggerRefresh() {
	s.refreshSeq.Update(func(n uint64) uint64 { return n + 1 })
}

func (w *workbench) gitHubActionsCatalog(projectRequired func(locales.Messages) string) actionCatalog {
	return actionCatalog{
		{
			id:       gitHubActionsToolID,
			label:    locales.Messages.GitHubActions,
			menu:     locales.Messages.ViewMenu,
			keywords: []string{"github", "actions", "workflows", "ci", "runs", "logs"},
			reason:   projectRequired,
			run:      w.toggleGitHubActionsToolWindow,
		},
		{
			id:       gitHubActionsActionID,
			label:    locales.Messages.GitHubActionsAction,
			menu:     locales.Messages.Git,
			keywords: []string{"github", "actions", "workflows", "ci", "runs"},
			reason:   w.gitAnyRepositoryRequired,
			run: func() {
				tree := w.project.Get()
				w.showGitTab(tree, gitTab{kind: gitActionsTab})
			},
		},
	}
}

func (w *workbench) toggleGitHubActionsToolWindow() {
	tree := w.project.Get()
	if tree == nil {
		return
	}
	if w.hideFocusedDock(tree, gitHubActionsPaneID) {
		return
	}
	tree.git.actionsOpened.Set(true)
	tree.docks.show(gitHubActionsPaneID)
	w.focusDock(tree, gitHubActionsPaneID, tree.git.actionsRef.Focus)
}

func (w *workbench) gitHubActionsToolWindowView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	return core.View{TestID: "github-actions-tool-window", Role: core.RoleRegion, Label: tr.GitHubActions(), Style: fill.Merge(core.Style{Overflow: core.Hidden}),
		StyleFunc: func() core.Style {
			return core.Style{Background: w.toolWindowSurface(cx), CornerRadius: w.metrics().radius}
		},
		Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Height: core.Pt(39), Gap: 8, Padding: core.Edges{Left: 12, Right: 6}}), Children: []core.Node{
				icons.View(icons.GitHub, 16, ui.Inherited),
				core.Text{Content: tr.GitHubActions(), Style: core.Style{FontWeight: ui.Semibold}},
				core.View{Style: fill},
				w.dockControls(cx, tree, gitHubActionsPaneID, "github-actions.hide", tr.HideToolWindow),
			}},
			core.View{Style: core.Style{Height: core.Pt(1), AlignSelf: core.AlignStretch}, StyleFunc: ui.Filled(role(cx, "line"))},
			w.gitActionsView(cx, tree),
		}}
}

func (w *workbench) watchGitActionsRuns(cx *core.Scope, tree *projectTree, s *gitActionsSession) {
	cx.Effect(func() {
		w.githubPRAccount.Get()
		w.githubReviewPreferences.Get()
		target, hasTarget := s.activeTarget()
		wfID := s.workflowFilter.Get()
		branch := s.branchFilter.Get()
		s.refreshSeq.Get()
		if !hasTarget {
			s.workflows.Set(nil)
			s.runs.Set(nil)
			s.jobs.Set(nil)
			s.jobLogs.Set("")
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		clientReq := w.snapshotGitHubClientRequest(tree, target.Repo.Host, s.fallbackToken)
		s.loadingRuns.Set(true)
		go func() {
			client, hasToken, err := clientReq.build(ctx)
			if err != nil || !hasToken {
				cx.Post(func() {
					if ctx.Err() != nil || w.project.Get() != tree {
						return
					}
					s.loadingRuns.Set(false)
					s.signedIn.Set(false)
					s.runs.Set(nil)
					s.jobs.Set(nil)
					if err != nil {
						s.errorMessage.Set(w.githubPRErrorText(err))
					}
				})
				return
			}
			viewer, vErr := client.Viewer(ctx)
			workflows, _, wfRO, wfErr := client.ListWorkflows(ctx, target.Repo)
			runs, _, runRO, runErr := client.ListWorkflowRuns(ctx, target.Repo, workspace.GitHubWorkflowRunFilter{
				WorkflowID: wfID,
				Branch:     branch,
			})
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree {
					return
				}
				s.loadingRuns.Set(false)
				if vErr != nil {
					s.signedIn.Set(false)
					s.errorMessage.Set(w.githubPRErrorText(vErr))
					return
				}
				s.signedIn.Set(true)
				s.viewer.Set(viewer)
				s.repoReadOnly.Set(wfRO || runRO)
				if wfErr == nil {
					s.workflows.Set(workflows)
				}
				if runErr != nil {
					s.errorMessage.Set(w.githubPRErrorText(runErr))
					s.runs.Set(nil)
					return
				}
				s.errorMessage.Set("")
				s.runs.Set(runs)
				cur := s.selectedRunID.Get()
				if len(runs) == 0 {
					s.selectedRunID.Set(0)
					s.jobs.Set(nil)
					s.selectedJobID.Set(0)
					s.jobLogs.Set("")
				} else if cur == 0 || !slices.ContainsFunc(runs, func(r workspace.GitHubWorkflowRun) bool { return r.ID == cur }) {
					s.selectedRunID.Set(runs[0].ID)
				}
			})
		}()
	})
}

func (w *workbench) watchGitActionsJobs(cx *core.Scope, tree *projectTree, s *gitActionsSession) {
	cx.Effect(func() {
		target, hasTarget := s.activeTarget()
		runID := s.selectedRunID.Get()
		signedIn := s.signedIn.Get()
		s.refreshSeq.Get()
		if !hasTarget || !signedIn || runID <= 0 {
			s.jobs.Set(nil)
			s.selectedJobID.Set(0)
			s.jobLogs.Set("")
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		clientReq := w.snapshotGitHubClientRequest(tree, target.Repo.Host, s.fallbackToken)
		s.loadingJobs.Set(true)
		go func() {
			client, hasToken, err := clientReq.build(ctx)
			if err != nil || !hasToken {
				cx.Post(func() { s.loadingJobs.Set(false) })
				return
			}
			jobs, jErr := client.ListWorkflowRunJobs(ctx, target.Repo, runID)
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree || s.selectedRunID.Get() != runID {
					return
				}
				s.loadingJobs.Set(false)
				if jErr != nil {
					s.errorMessage.Set(w.githubPRErrorText(jErr))
					s.jobs.Set(nil)
					return
				}
				s.jobs.Set(jobs)
				curJob := s.selectedJobID.Get()
				if len(jobs) == 0 {
					s.selectedJobID.Set(0)
					s.jobLogs.Set("")
				} else if curJob == 0 || !slices.ContainsFunc(jobs, func(j workspace.GitHubWorkflowJob) bool { return j.ID == curJob }) {
					s.selectedJobID.Set(jobs[0].ID)
				}
			})
		}()
	})
}

func (w *workbench) watchGitActionsLogs(cx *core.Scope, tree *projectTree, s *gitActionsSession) {
	cx.Effect(func() {
		target, hasTarget := s.activeTarget()
		jobID := s.selectedJobID.Get()
		signedIn := s.signedIn.Get()
		s.refreshSeq.Get()
		if !hasTarget || !signedIn || jobID <= 0 {
			s.jobLogs.Set("")
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		clientReq := w.snapshotGitHubClientRequest(tree, target.Repo.Host, s.fallbackToken)
		s.loadingLogs.Set(true)
		go func() {
			client, hasToken, err := clientReq.build(ctx)
			if err != nil || !hasToken {
				cx.Post(func() { s.loadingLogs.Set(false) })
				return
			}
			logs, lErr := client.GetWorkflowJobLogs(ctx, target.Repo, jobID)
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree || s.selectedJobID.Get() != jobID {
					return
				}
				s.loadingLogs.Set(false)
				if lErr != nil {
					s.jobLogs.Set(w.githubPRErrorText(lErr))
					return
				}
				s.jobLogs.Set(logs)
			})
		}()
	})
}

func actionsStatusRole(status, conclusion string) string {
	switch conclusion {
	case "success":
		return "success"
	case "failure", "timed_out", "action_required":
		return "danger"
	case "cancelled", "skipped", "neutral":
		return "textMuted"
	}
	switch status {
	case "in_progress", "queued", "waiting", "pending":
		return "warning"
	default:
		return "accent"
	}
}

func actionsBadgeText(tr locales.Messages, status, conclusion string) string {
	key := conclusion
	if key == "" {
		key = status
	}
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "success":
		return tr.GitHubActionsStatusSuccess()
	case "failure":
		return tr.GitHubActionsStatusFailure()
	case "cancelled":
		return tr.GitHubActionsStatusCancelled()
	case "skipped":
		return tr.GitHubActionsStatusSkipped()
	case "timed_out":
		return tr.GitHubActionsStatusTimedOut()
	case "action_required":
		return tr.GitHubActionsStatusActionRequired()
	case "neutral":
		return tr.GitHubActionsStatusNeutral()
	case "in_progress":
		return tr.GitHubActionsStatusInProgress()
	case "queued":
		return tr.GitHubActionsStatusQueued()
	case "waiting":
		return tr.GitHubActionsStatusWaiting()
	case "pending":
		return tr.GitHubActionsStatusPending()
	case "":
		return tr.GitHubActionsStatusUnknown()
	default:
		return key
	}
}

func (w *workbench) gitActionsView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	s := tree.git.actions
	if s == nil {
		s = newGitActionsSession(w.cx)
		tree.git.actions = s
	}
	w.watchGitHubTargets(cx, tree, s.targets, s.selectedTarget, s.refreshSeq)
	w.watchGitActionsRuns(cx, tree, s)
	w.watchGitActionsJobs(cx, tree, s)
	w.watchGitActionsLogs(cx, tree, s)

	return core.View{TestID: "git-actions-view", Ref: &tree.git.actionsRef, Style: fill, Children: []core.Node{
		w.gitActionsToolbar(cx, tree, s),
		core.View{Style: core.Style{Height: core.Pt(1)}, StyleFunc: ui.Filled(role(cx, "line"))},
		notice(cx, "git-actions.error", s.errorMessage),
		core.Show{When: func() bool { return s.statusMessage.Get() != "" }, Then: func(cx *core.Scope) core.Node {
			return core.View{TestID: "git-actions.status", Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 10), Borders: core.Edges{Bottom: 1}}),
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: role(cx, "line")(), Background: role(cx, "inactiveRow")()}
				},
				Children: []core.Node{
					icons.View(icons.Info, 14, role(cx, "accent")),
					core.Text{Role: core.RoleStatus, ContentFunc: s.statusMessage.Get, Style: core.Style{FontSize: labelSize, FlexShrink: core.Shrink(1)}},
				}}
		}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			if len(s.targets.Get()) == 0 {
				return gitPanelEmpty(cx, tr.GitPRNoGitHubRemote)
			}
			if !s.signedIn.Get() {
				return core.View{TestID: "git-actions.unauthenticated", Style: fill.Merge(center).Merge(core.Style{Gap: 10, Padding: core.All(16)}), Children: []core.Node{
					icons.View(icons.GitHub, 24, role(cx, "textMuted")),
					core.Text{ContentFunc: tr.GitPRNotSignedIn, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					ui.Button{TestID: "git-actions.sign-in-cta", TextFunc: tr.GitPRSignIn, Variant: ui.ButtonPrimary,
						OnPress: func() { w.showSettingsPage(githubSettingsPage) }},
				}}
			}
			return base.ResizablePanelGroup{Axis: base.Horizontal, TestID: "git-actions-split", Style: fill, HandleLabel: tr.ResizeGitDiff(),
				HandleStyleFunc: ui.Filled(role(cx, "line")),
				Panels: []base.ResizablePanel{
					{TestID: "git-actions-runs-pane", MinSize: 220, Size: func() core.Points { return 290 }, Children: []core.Node{w.gitActionsRunsPane(cx, s)}},
					{TestID: "git-actions-detail-pane", MinSize: 340, Children: []core.Node{w.gitActionsDetailPane(cx, tree, s)}},
				}}
		}),
	}}
}

func (w *workbench) gitActionsToolbar(cx *core.Scope, tree *projectTree, s *gitActionsSession) core.Node {
	tr := locales.For(cx)
	return core.View{TestID: "git-actions.toolbar", Role: core.RoleToolbar, LabelFunc: tr.GitHubActions,
		Style: row.Merge(core.Style{MinHeight: core.Pt(34), Padding: core.Symmetric(4, 8), Gap: 8, FlexShrink: core.NoShrink}),
		Children: []core.Node{
			icons.View(icons.GitHub, 16, ui.Inherited),
			core.Show{When: func() bool { return len(s.targets.Get()) > 1 }, Then: func(cx *core.Scope) core.Node {
				return ui.Select[string]{
					TestID: "git-actions.repository", Label: tr.GitPRRepository(),
					OptionsFunc: func() []ui.Option[string] {
						list := s.targets.Get()
						multi := len(gitEffectiveRoots(tree)) > 1
						opts := make([]ui.Option[string], 0, len(list))
						for _, t := range list {
							opts = append(opts, ui.Option[string]{Value: t.key(), Label: t.label(multi)})
						}
						return opts
					},
					Value: func() string {
						if t, ok := s.activeTarget(); ok {
							return t.key()
						}
						return ""
					},
					OnChange: func(key string) {
						s.selectedTarget.Set(key)
						s.selectedRunID.Set(0)
					},
				}
			}, Else: func(cx *core.Scope) core.Node {
				return core.Text{TestID: "git-actions.repo-name", MaxLines: 1, Style: core.Style{FontWeight: ui.Semibold}, ContentFunc: func() string {
					if t, ok := s.activeTarget(); ok {
						return t.Repo.FullName()
					}
					return ""
				}}
			}},
			core.View{Style: fill},
			iconButton(cx, "git-actions.refresh", tr.GitPRRefresh, icons.Refresh, 24, func() {
				s.errorMessage.Set("")
				s.statusMessage.Set("")
				s.triggerRefresh()
			}),
			ui.Button{TestID: "git-actions.settings", TextFunc: tr.GitPRAccount, Variant: ui.ButtonOutline,
				OnPress: func() { w.showSettingsPage(githubSettingsPage) }},
		}}
}

func (w *workbench) gitActionsRunsPane(cx *core.Scope, s *gitActionsSession) core.Node {
	tr := locales.For(cx)
	return core.View{Style: fill, Children: []core.Node{
		core.View{Style: core.Style{Padding: core.All(6), Gap: 4, FlexShrink: core.NoShrink}, Children: []core.Node{
			ui.Select[int64]{
				TestID: "git-actions.workflow-filter", Label: tr.GitHubActionsWorkflowAll(),
				OptionsFunc: func() []ui.Option[int64] {
					opts := []ui.Option[int64]{{Value: 0, Label: tr.GitHubActionsWorkflowAll()}}
					for _, wf := range s.workflows.Get() {
						opts = append(opts, ui.Option[int64]{Value: wf.ID, Label: wf.Name})
					}
					return opts
				},
				Value:    s.workflowFilter.Get,
				OnChange: s.workflowFilter.Set,
			},
			ui.Input{TestID: "git-actions.branch-filter", LabelFunc: tr.GitHubActionsBranchPlaceholder,
				PlaceholderFunc: tr.GitHubActionsBranchPlaceholder, Value: s.branchFilter.Get, OnChange: s.branchFilter.Set},
		}},
		base.Tree{
			TestID: "git-actions.runs", Label: tr.GitHubActions(), Style: fill, EstimatedSize: 48,
			Items: func() []base.TreeItem {
				list := s.runs.Get()
				items := make([]base.TreeItem, 0, len(list))
				for _, run := range list {
					items = append(items, base.TreeItem{ID: strconv.FormatInt(run.ID, 10), Label: "#" + strconv.Itoa(run.RunNumber) + " " + run.DisplayTitle})
				}
				return items
			},
			Selected: func() *string {
				id := s.selectedRunID.Get()
				if id <= 0 {
					return nil
				}
				str := strconv.FormatInt(id, 10)
				return &str
			},
			OnSelectedChange: func(id string) {
				if parsed, err := strconv.ParseInt(id, 10, 64); err == nil {
					s.selectedRunID.Set(parsed)
				}
			},
			Empty: core.Text{ContentFunc: func() string {
				if s.loadingRuns.Get() {
					return tr.Loading()
				}
				return tr.GitHubActionsNoRuns()
			}, Style: core.Style{Padding: core.All(10)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			RenderItem: func(item base.TreeEntry) core.Node {
				id, _ := strconv.ParseInt(item.ID, 10, 64)
				var run workspace.GitHubWorkflowRun
				for _, candidate := range s.runs.Get() {
					if candidate.ID == id {
						run = candidate
						break
					}
				}
				badgeRole := actionsStatusRole(run.Status, run.Conclusion)
				badge := actionsBadgeText(tr, run.Status, run.Conclusion)
				return core.View{Style: core.Style{Padding: core.Symmetric(4, 8), Gap: 2}, Children: []core.Node{
					core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
						core.Text{Content: badge, Style: core.Style{FontSize: labelSize, Padding: core.Symmetric(1, 5), CornerRadius: 4},
							StyleFunc: func() core.Style {
								c := role(cx, badgeRole)()
								return core.Style{Background: c.Faded(.16), Color: c}
							}},
						core.Text{Content: run.DisplayTitle, MaxLines: 1, Style: fill.Merge(core.Style{FontWeight: ui.Semibold})},
					}},
					core.Text{Content: "#" + strconv.Itoa(run.RunNumber) + " · " + run.Name + " · " + run.HeadBranch + " · " + run.Actor,
						MaxLines: 1, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				}}
			},
		},
	}}
}

func (w *workbench) gitActionsDetailPane(cx *core.Scope, tree *projectTree, s *gitActionsSession) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		runID := s.selectedRunID.Get()
		var activeRun *workspace.GitHubWorkflowRun
		for _, r := range s.runs.Get() {
			if r.ID == runID {
				cp := r
				activeRun = &cp
				break
			}
		}
		if activeRun == nil {
			return gitPanelEmpty(cx, tr.GitHubActionsSelectRun)
		}
		canWrite := func() bool { return !s.effectiveReadOnly(w, tree) && !s.mutating.Get() }
		isActive := activeRun.Status == "in_progress" || activeRun.Status == "queued" || activeRun.Status == "waiting"

		runAction := func(kind string) {
			if !canWrite() {
				return
			}
			target, ok := s.activeTarget()
			if !ok {
				return
			}
			rID, rNum := activeRun.ID, activeRun.RunNumber
			ctx := cx.Context()
			clientReq := w.snapshotGitHubClientRequest(tree, target.Repo.Host, s.fallbackToken)
			s.mutating.Set(true)
			s.errorMessage.Set("")
			go func() {
				client, hasToken, err := clientReq.build(ctx)
				if err == nil && hasToken {
					switch kind {
					case "rerun":
						err = client.RerunWorkflow(ctx, target.Repo, rID)
					case "rerun-failed":
						err = client.RerunFailedJobs(ctx, target.Repo, rID)
					case "cancel":
						err = client.CancelWorkflowRun(ctx, target.Repo, rID)
					}
				}
				cx.Post(func() {
					s.mutating.Set(false)
					if err != nil {
						s.errorMessage.Set(w.githubPRErrorText(err))
						return
					}
					if kind == "cancel" {
						s.statusMessage.Set(tr.GitHubActionsCancelRequested(strconv.Itoa(rNum)))
					} else {
						s.statusMessage.Set(tr.GitHubActionsRerunQueued(strconv.Itoa(rNum)))
					}
					s.triggerRefresh()
				})
			}()
		}

		badgeRole := actionsStatusRole(activeRun.Status, activeRun.Conclusion)
		badge := actionsBadgeText(tr, activeRun.Status, activeRun.Conclusion)

		return core.View{TestID: "git-actions.detail", Style: fill, Children: []core.Node{
			core.View{Style: core.Style{Padding: core.Symmetric(8, 12), Gap: 6, Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
				Children: []core.Node{
					core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
						core.Text{TestID: "git-actions.run-title", Content: "#" + strconv.Itoa(activeRun.RunNumber) + " " + activeRun.DisplayTitle,
							MaxLines: 1, Style: fill.Merge(core.Style{FontWeight: ui.Semibold})},
						core.Text{TestID: "git-actions.run-badge", Content: badge,
							Style: core.Style{FontSize: labelSize, Padding: core.Symmetric(2, 6), CornerRadius: 4},
							StyleFunc: func() core.Style {
								c := role(cx, badgeRole)()
								return core.Style{Background: c.Faded(.16), Color: c}
							}},
						ui.Button{TestID: "git-actions.rerun", TextFunc: tr.GitHubActionsRerun, Variant: ui.ButtonOutline,
							Disabled: func() bool { return !canWrite() }, OnPress: func() { runAction("rerun") }},
						ui.Button{TestID: "git-actions.rerun-failed", TextFunc: tr.GitHubActionsRerunFailed, Variant: ui.ButtonOutline,
							Disabled: func() bool { return !canWrite() }, OnPress: func() { runAction("rerun-failed") }},
						ui.Button{TestID: "git-actions.cancel", TextFunc: tr.GitHubActionsCancelRun, Variant: ui.ButtonOutline,
							Disabled: func() bool { return !canWrite() || !isActive }, OnPress: func() { runAction("cancel") }},
					}},
					core.Text{Content: activeRun.Name + " · " + activeRun.HeadBranch + " · " + activeRun.Event + " · @" + activeRun.Actor,
						MaxLines: 1, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				}},
			base.ResizablePanelGroup{Axis: base.Horizontal, Style: fill, HandleLabel: tr.ResizeGitDiff(),
				HandleStyleFunc: ui.Filled(role(cx, "line")),
				Panels: []base.ResizablePanel{
					{TestID: "git-actions-jobs-pane", MinSize: 180, Size: func() core.Points { return 240 }, Children: []core.Node{w.gitActionsJobsPane(cx, s)}},
					{TestID: "git-actions-logs-pane", MinSize: 220, Children: []core.Node{w.gitActionsLogsPane(cx, s)}},
				}},
		}}
	})
}

func (w *workbench) gitActionsJobsPane(cx *core.Scope, s *gitActionsSession) core.Node {
	tr := locales.For(cx)
	return core.Scroll{Style: fill.Merge(core.Style{Padding: core.All(8)}), Children: []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node {
			jobs := s.jobs.Get()
			if len(jobs) == 0 {
				if s.loadingJobs.Get() {
					return core.Text{Content: tr.Loading(), StyleFunc: ui.Colored(role(cx, "textMuted"))}
				}
				return core.Text{Content: tr.GitHubActionsSelectJob(), StyleFunc: ui.Colored(role(cx, "textMuted"))}
			}
			nodes := make([]core.Node, 0, len(jobs))
			selID := s.selectedJobID.Get()
			for _, job := range jobs {
				j := job
				jRole := actionsStatusRole(j.Status, j.Conclusion)
				selected := j.ID == selID
				stepNodes := make([]core.Node, 0, len(j.Steps))
				for _, step := range j.Steps {
					sRole := actionsStatusRole(step.Status, step.Conclusion)
					stepNodes = append(stepNodes, core.View{Style: row.Merge(core.Style{Gap: 6, Padding: core.Edges{Left: 12, Top: 2, Bottom: 2}}), Children: []core.Node{
						core.Text{Content: strconv.Itoa(step.Number) + ".", Style: core.Style{FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						core.Text{Content: step.Name, MaxLines: 1, Style: fill.Merge(core.Style{FontSize: labelSize})},
						core.Text{Content: actionsBadgeText(tr, step.Status, step.Conclusion), Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, sRole))},
					}})
				}
				nodes = append(nodes, core.View{
					TestID: "git-actions.job." + strconv.FormatInt(j.ID, 10),
					Style:  core.Style{Gap: 2, Padding: core.All(6), CornerRadius: 4, BorderWidth: 1},
					StyleFunc: func() core.Style {
						bg := cx.Palette().Surface
						if selected {
							bg = role(cx, "selection")()
						}
						return core.Style{Background: bg, BorderColor: role(cx, "line")()}
					},
					Children: append([]core.Node{
						base.Button{
							TestID: "git-actions.job-select." + strconv.FormatInt(j.ID, 10),
							Label:  j.Name,
							Style:  row.Merge(core.Style{Gap: 6}),
							OnPress: func(core.PressEvent) {
								s.selectedJobID.Set(j.ID)
							},
							Children: []core.Node{
								core.Text{Content: j.Name, MaxLines: 1, Style: fill.Merge(core.Style{FontWeight: ui.Semibold})},
								core.Text{Content: actionsBadgeText(tr, j.Status, j.Conclusion), Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, jRole))},
							},
						},
					}, stepNodes...),
				})
			}
			return core.View{TestID: "git-actions.jobs", Style: core.Style{Gap: 6}, Children: nodes}
		}),
	}}
}

func (w *workbench) gitActionsLogsPane(cx *core.Scope, s *gitActionsSession) core.Node {
	tr := locales.For(cx)
	return core.View{Style: fill, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Padding: core.Symmetric(4, 8), Gap: 8, Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
			Children: []core.Node{
				core.Text{ContentFunc: tr.GitHubActionsLogs, Style: core.Style{FontWeight: ui.Semibold, FontSize: labelSize}},
				core.View{Style: fill},
				ui.Button{TestID: "git-actions.copy-logs", TextFunc: tr.GitHubActionsCopyLogs, Variant: ui.ButtonGhost,
					Disabled: func() bool { return strings.TrimSpace(s.jobLogs.Get()) == "" },
					OnPress:  func() { cx.SetClipboard(s.jobLogs.Get()) }},
			}},
		core.Scroll{TestID: "git-actions.logs-scroll", Style: fill.Merge(core.Style{Padding: core.All(8)}), Children: []core.Node{
			core.Text{
				TestID: "git-actions.logs",
				ContentFunc: func() string {
					if s.loadingLogs.Get() {
						return tr.Loading()
					}
					if logs := s.jobLogs.Get(); logs != "" {
						return logs
					}
					return tr.GitHubActionsSelectJob()
				},
				Style: core.Style{FontFamily: codeFont, FontSize: labelSize},
			},
		}},
	}}
}
