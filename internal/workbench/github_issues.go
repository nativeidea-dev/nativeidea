package workbench

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const gitHubIssuesActionID = "vcs.github.issues"

type gitIssuesSession struct {
	targets           *core.Signal[[]gitPRTarget]
	selectedTarget    *core.Signal[string]
	stateFilter       *core.Signal[string]
	labelFilter       *core.Signal[string]
	assigneeFilter    *core.Signal[string]
	queryFilter       *core.Signal[string]
	viewer            *core.Signal[workspace.GitHubViewer]
	signedIn          *core.Signal[bool]
	issues            *core.Signal[[]workspace.GitHubIssueSummary]
	selectedNumber    *core.Signal[int]
	detail            *core.Signal[*workspace.GitHubIssueDetail]
	repoReadOnly      *core.Signal[bool]
	loadingList       *core.Signal[bool]
	loadingDetail     *core.Signal[bool]
	mutating          *core.Signal[bool]
	errorMessage      *core.Signal[string]
	statusMessage     *core.Signal[string]
	refreshSeq        *core.Signal[uint64]
	detailSeq         *core.Signal[uint64]
	commentDraft      *core.Signal[string]
	createDialogOpen  *core.Signal[bool]
	accountDialogOpen *core.Signal[bool]
	fallbackToken     string
}

func newGitIssuesSession(cx *core.Scope) *gitIssuesSession {
	return &gitIssuesSession{
		targets:           core.NewSignalFunc(cx, []gitPRTarget(nil), slices.Equal),
		selectedTarget:    core.NewSignal(cx, ""),
		stateFilter:       core.NewSignal(cx, "open"),
		labelFilter:       core.NewSignal(cx, ""),
		assigneeFilter:    core.NewSignal(cx, ""),
		queryFilter:       core.NewSignal(cx, ""),
		viewer:            core.NewSignal(cx, workspace.GitHubViewer{}),
		signedIn:          core.NewSignal(cx, false),
		issues:            core.NewSignalFunc(cx, []workspace.GitHubIssueSummary(nil), nil),
		selectedNumber:    core.NewSignal(cx, 0),
		detail:            core.NewSignal(cx, (*workspace.GitHubIssueDetail)(nil)),
		repoReadOnly:      core.NewSignal(cx, false),
		loadingList:       core.NewSignal(cx, false),
		loadingDetail:     core.NewSignal(cx, false),
		mutating:          core.NewSignal(cx, false),
		errorMessage:      core.NewSignal(cx, ""),
		statusMessage:     core.NewSignal(cx, ""),
		refreshSeq:        core.NewSignal(cx, uint64(0)),
		detailSeq:         core.NewSignal(cx, uint64(0)),
		commentDraft:      core.NewSignal(cx, ""),
		createDialogOpen:  core.NewSignal(cx, false),
		accountDialogOpen: core.NewSignal(cx, false),
	}
}

func (s *gitIssuesSession) activeTarget() (gitPRTarget, bool) {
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

func (s *gitIssuesSession) effectiveReadOnly(w *workbench, tree *projectTree) bool {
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
	if s.viewer.Get().ReadOnly || s.repoReadOnly.Get() {
		return true
	}
	if d := s.detail.Get(); d != nil && d.ReadOnly {
		return true
	}
	return false
}

func (s *gitIssuesSession) triggerRefresh() {
	s.refreshSeq.Update(func(n uint64) uint64 { return n + 1 })
	s.detailSeq.Update(func(n uint64) uint64 { return n + 1 })
}

func (w *workbench) gitHubIssuesActions() actionCatalog {
	return actionCatalog{
		{
			id:       gitHubIssuesActionID,
			label:    locales.Messages.GitHubIssuesAction,
			menu:     locales.Messages.Git,
			keywords: []string{"github", "issues", "bugs", "tracker"},
			reason:   w.gitAnyRepositoryRequired,
			run: func() {
				tree := w.project.Get()
				w.showGitTab(tree, gitTab{kind: gitIssuesTab})
			},
		},
	}
}

type githubClientRequest struct {
	host          string
	apiBaseURL    string
	token         string
	readOnly      bool
	useGHCLI      bool
	secrets       core.Secrets
	fallbackToken string
	trusted       bool
	httpClient    *http.Client
}

// snapshotGitHubClientRequest reads all reactive NSGo signals on the engine
// goroutine and returns an immutable request safe to execute on a worker goroutine.
func (w *workbench) snapshotGitHubClientRequest(tree *projectTree, remoteHost, fallbackToken string) githubClientRequest {
	root := ""
	trusted := true
	if tree != nil {
		root = tree.root.Path
		trusted = tree.trusted.Get()
	}
	reviewPrefs := w.githubReviewPreferences.Get()
	prefs := w.resolveGitHubAccount(root, remoteHost)
	host := normalizeGitHubHost(prefs.Host)
	fallback := strings.TrimSpace(fallbackToken)
	if fallback == "" && tree != nil && tree.git.pullRequests != nil {
		fallback = strings.TrimSpace(tree.git.pullRequests.fallbackToken)
	}
	return githubClientRequest{
		host:          host,
		apiBaseURL:    prefs.APIBaseURL,
		secrets:       w.cx.Secrets(),
		fallbackToken: fallback,
		readOnly:      prefs.ReadOnly,
		useGHCLI:      reviewPrefs.UseGHCLI,
		trusted:       trusted,
		httpClient:    w.proxyHTTPClient(20 * time.Second),
	}
}

func (r githubClientRequest) build(ctx context.Context) (*workspace.GitHubPRClient, bool, error) {
	token := strings.TrimSpace(r.token)
	if token == "" {
		if secret, found, err := r.secrets.Get(githubPRSecretAccount(r.host)); err == nil && found && strings.TrimSpace(secret) != "" {
			token = strings.TrimSpace(secret)
		}
	}
	if token == "" && r.fallbackToken != "" {
		token = r.fallbackToken
	}
	if token == "" && r.useGHCLI && r.trusted {
		if cliToken, err := workspace.GitHubAuthTokenFromCLI(ctx, r.host); err == nil && cliToken != "" {
			token = cliToken
		}
	}
	if token == "" {
		return nil, false, nil
	}
	client, err := workspace.NewGitHubPRClient(workspace.GitHubPRClientConfig{
		Host:       r.host,
		APIBaseURL: r.apiBaseURL,
		Token:      token,
		ReadOnly:   r.readOnly,
		HTTPClient: r.httpClient,
	})
	if err != nil {
		return nil, false, err
	}
	return client, true, nil
}

func (w *workbench) watchGitHubTargets(cx *core.Scope, tree *projectTree, targets *core.Signal[[]gitPRTarget], selected *core.Signal[string], refreshSeq *core.Signal[uint64]) {
	cx.Effect(func() {
		roots := gitEffectiveRoots(tree)
		extraHosts := w.configuredGitHubHosts(tree)
		tree.git.refresh.Get()
		refreshSeq.Get()
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			var found []gitPRTarget
			for _, root := range roots {
				folder, err := tree.root.GitRootFolder(root.Relative)
				if err != nil {
					continue
				}
				remotes, err := folder.GitHubRemotesWithHosts(ctx, extraHosts...)
				if err != nil {
					continue
				}
				for _, remote := range remotes {
					found = append(found, gitPRTarget{
						RootRelative: root.Relative,
						RootPath:     root.Path,
						Repo:         remote,
					})
				}
			}
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree {
					return
				}
				targets.Set(found)
				if len(found) > 0 {
					cur := selected.Get()
					if !slices.ContainsFunc(found, func(t gitPRTarget) bool { return t.key() == cur }) {
						selected.Set(found[0].key())
					}
				}
			})
		}()
	})
}

func (w *workbench) watchGitIssuesList(cx *core.Scope, tree *projectTree, s *gitIssuesSession) {
	cx.Effect(func() {
		w.githubPRAccount.Get()
		w.githubReviewPreferences.Get()
		target, hasTarget := s.activeTarget()
		filter := workspace.GitHubIssueFilter{
			State:    s.stateFilter.Get(),
			Labels:   s.labelFilter.Get(),
			Assignee: s.assigneeFilter.Get(),
			Query:    s.queryFilter.Get(),
		}
		s.refreshSeq.Get()
		if !hasTarget {
			s.issues.Set(nil)
			s.detail.Set(nil)
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		clientReq := w.snapshotGitHubClientRequest(tree, target.Repo.Host, s.fallbackToken)
		s.loadingList.Set(true)
		go func() {
			client, hasToken, err := clientReq.build(ctx)
			if err != nil || !hasToken {
				cx.Post(func() {
					if ctx.Err() != nil || w.project.Get() != tree {
						return
					}
					s.loadingList.Set(false)
					s.signedIn.Set(false)
					s.issues.Set(nil)
					s.detail.Set(nil)
					if err != nil {
						s.errorMessage.Set(w.githubPRErrorText(err))
					}
				})
				return
			}
			viewer, vErr := client.Viewer(ctx)
			issues, _, readOnly, listErr := client.ListIssues(ctx, target.Repo, filter)
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree {
					return
				}
				s.loadingList.Set(false)
				if vErr != nil {
					s.signedIn.Set(false)
					s.errorMessage.Set(w.githubPRErrorText(vErr))
					return
				}
				s.signedIn.Set(true)
				s.viewer.Set(viewer)
				s.repoReadOnly.Set(readOnly)
				if listErr != nil {
					s.errorMessage.Set(w.githubPRErrorText(listErr))
					s.issues.Set(nil)
					return
				}
				s.errorMessage.Set("")
				s.issues.Set(issues)
				cur := s.selectedNumber.Get()
				if len(issues) == 0 {
					s.selectedNumber.Set(0)
					s.detail.Set(nil)
				} else if cur == 0 || !slices.ContainsFunc(issues, func(i workspace.GitHubIssueSummary) bool { return i.Number == cur }) {
					s.selectedNumber.Set(issues[0].Number)
				}
			})
		}()
	})
}

func (w *workbench) watchGitIssueDetail(cx *core.Scope, tree *projectTree, s *gitIssuesSession) {
	cx.Effect(func() {
		w.githubPRAccount.Get()
		w.githubReviewPreferences.Get()
		target, hasTarget := s.activeTarget()
		number := s.selectedNumber.Get()
		signedIn := s.signedIn.Get()
		s.detailSeq.Get()
		if !hasTarget || !signedIn || number <= 0 {
			s.detail.Set(nil)
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		clientReq := w.snapshotGitHubClientRequest(tree, target.Repo.Host, s.fallbackToken)
		s.loadingDetail.Set(true)
		go func() {
			client, hasToken, err := clientReq.build(ctx)
			if err != nil || !hasToken {
				cx.Post(func() {
					if ctx.Err() != nil || w.project.Get() != tree {
						return
					}
					s.loadingDetail.Set(false)
				})
				return
			}
			detail, dErr := client.GetIssue(ctx, target.Repo, number)
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree || s.selectedNumber.Get() != number {
					return
				}
				s.loadingDetail.Set(false)
				if dErr != nil {
					s.errorMessage.Set(w.githubPRErrorText(dErr))
					return
				}
				d := detail
				s.detail.Set(&d)
			})
		}()
	})
}

func (w *workbench) gitIssuesView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	s := tree.git.issues
	if s == nil {
		s = newGitIssuesSession(w.cx)
		tree.git.issues = s
	}
	w.watchGitHubTargets(cx, tree, s.targets, s.selectedTarget, s.refreshSeq)
	w.watchGitIssuesList(cx, tree, s)
	w.watchGitIssueDetail(cx, tree, s)

	return core.View{TestID: "git-issues-view", Ref: &tree.git.issuesRef, Style: fill, Children: []core.Node{
		w.gitIssuesToolbar(cx, tree, s),
		core.View{Style: core.Style{Height: core.Pt(1)}, StyleFunc: ui.Filled(role(cx, "line"))},
		core.Show{When: func() bool { return s.signedIn.Get() && s.effectiveReadOnly(w, tree) }, Then: func(cx *core.Scope) core.Node {
			return core.View{TestID: "git-issues.readonly-banner", Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 10), Borders: core.Edges{Bottom: 1}}),
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: role(cx, "warning")(), Background: role(cx, "warning")().Faded(.10)}
				},
				Children: []core.Node{
					icons.View(icons.Lock, 14, role(cx, "warning")),
					core.Text{Role: core.RoleStatus, ContentFunc: func() string {
						if !tree.trusted.Get() {
							return tr.ProjectRestricted()
						}
						return tr.GitPRReadOnlyNotice()
					}, Style: core.Style{FontSize: labelSize, FlexShrink: core.Shrink(1)}},
				}}
		}},
		notice(cx, "git-issues.error", s.errorMessage),
		core.Show{When: func() bool { return s.statusMessage.Get() != "" }, Then: func(cx *core.Scope) core.Node {
			return core.View{TestID: "git-issues.status", Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 10), Borders: core.Edges{Bottom: 1}}),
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
				return core.View{TestID: "git-issues.unauthenticated", Style: fill.Merge(center).Merge(core.Style{Gap: 10, Padding: core.All(16)}), Children: []core.Node{
					icons.View(icons.GitHub, 24, role(cx, "textMuted")),
					core.Text{ContentFunc: tr.GitPRNotSignedIn, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					ui.Button{TestID: "git-issues.sign-in-cta", TextFunc: tr.GitPRSignIn, Variant: ui.ButtonPrimary,
						OnPress: func() { w.showSettingsPage(githubSettingsPage) }},
				}}
			}
			return base.ResizablePanelGroup{Axis: base.Horizontal, TestID: "git-issues-split", Style: fill, HandleLabel: tr.ResizeGitDiff(),
				HandleStyleFunc: ui.Filled(role(cx, "line")),
				Panels: []base.ResizablePanel{
					{TestID: "git-issues-list-pane", MinSize: 220, Size: func() core.Points { return 290 }, Children: []core.Node{w.gitIssuesListPane(cx, s)}},
					{TestID: "git-issues-detail-pane", MinSize: 320, Children: []core.Node{w.gitIssuesDetailPane(cx, tree, s)}},
				}}
		}),
		w.gitIssuesCreateDialog(cx, tree, s),
	}}
}

func (w *workbench) gitIssuesToolbar(cx *core.Scope, tree *projectTree, s *gitIssuesSession) core.Node {
	tr := locales.For(cx)
	canWrite := func() bool { return s.signedIn.Get() && !s.effectiveReadOnly(w, tree) && !s.mutating.Get() }
	return core.View{TestID: "git-issues.toolbar", Role: core.RoleToolbar, LabelFunc: tr.GitHubIssues,
		Style: row.Merge(core.Style{MinHeight: core.Pt(34), Padding: core.Symmetric(4, 8), Gap: 8, FlexShrink: core.NoShrink}),
		Children: []core.Node{
			icons.View(icons.GitHub, 16, ui.Inherited),
			core.Show{When: func() bool { return len(s.targets.Get()) > 1 }, Then: func(cx *core.Scope) core.Node {
				return ui.Select[string]{
					TestID: "git-issues.repository", Label: tr.GitPRRepository(),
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
						s.selectedNumber.Set(0)
					},
				}
			}, Else: func(cx *core.Scope) core.Node {
				return core.Text{TestID: "git-issues.repo-name", MaxLines: 1, Style: core.Style{FontWeight: ui.Semibold}, ContentFunc: func() string {
					if t, ok := s.activeTarget(); ok {
						return t.Repo.FullName()
					}
					return ""
				}}
			}},
			core.Show{When: s.signedIn.Get, Then: func(cx *core.Scope) core.Node {
				return core.Text{TestID: "git-issues.viewer", MaxLines: 1, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted")),
					ContentFunc: func() string {
						if login := s.viewer.Get().Login; login != "" {
							return "@" + login
						}
						return ""
					}}
			}},
			core.View{Style: fill},
			ui.Button{TestID: "git-issues.new", TextFunc: tr.GitHubIssuesNew, Variant: ui.ButtonPrimary,
				Disabled: func() bool { return !canWrite() },
				OnPress:  func() { s.createDialogOpen.Set(true) }},
			iconButton(cx, "git-issues.refresh", tr.GitPRRefresh, icons.Refresh, 24, func() {
				s.errorMessage.Set("")
				s.statusMessage.Set("")
				s.triggerRefresh()
			}),
			ui.Button{TestID: "git-issues.settings", TextFunc: tr.GitPRAccount, Variant: ui.ButtonOutline,
				OnPress: func() { w.showSettingsPage(githubSettingsPage) }},
		}}
}

func (w *workbench) gitIssuesListPane(cx *core.Scope, s *gitIssuesSession) core.Node {
	tr := locales.For(cx)
	return core.View{Style: fill, Children: []core.Node{
		core.View{Style: core.Style{Padding: core.All(6), Gap: 4, FlexShrink: core.NoShrink}, Children: []core.Node{
			core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
				ui.Input{TestID: "git-issues.search", LabelFunc: tr.GitHubIssuesFilterQuery, PlaceholderFunc: tr.GitHubIssuesFilterQuery,
					Value: s.queryFilter.Get, OnChange: s.queryFilter.Set, Style: fill},
				ui.Select[string]{TestID: "git-issues.state-filter", Label: tr.GitPRFilterOpen(),
					Style: core.Style{Width: core.Pt(88), FlexShrink: core.NoShrink},
					Options: []ui.Option[string]{
						{Value: "open", Label: tr.GitPRFilterOpen()},
						{Value: "closed", Label: tr.GitPRFilterClosed()},
						{Value: "all", Label: tr.GitPRFilterAll()},
					},
					Value: s.stateFilter.Get, OnChange: s.stateFilter.Set},
			}},
			core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
				ui.Input{TestID: "git-issues.label-filter", LabelFunc: tr.GitHubIssuesFilterLabel, PlaceholderFunc: tr.GitHubIssuesFilterLabel,
					Value: s.labelFilter.Get, OnChange: s.labelFilter.Set, Style: fill},
				ui.Input{TestID: "git-issues.assignee-filter", LabelFunc: tr.GitHubIssuesFilterAssignee, PlaceholderFunc: tr.GitHubIssuesFilterAssignee,
					Value: s.assigneeFilter.Get, OnChange: s.assigneeFilter.Set, Style: fill},
			}},
		}},
		base.Tree{
			TestID: "git-issues.list", Label: tr.GitHubIssues(), Style: fill, EstimatedSize: 48,
			Items: func() []base.TreeItem {
				list := s.issues.Get()
				items := make([]base.TreeItem, 0, len(list))
				for _, issue := range list {
					items = append(items, base.TreeItem{ID: strconv.Itoa(issue.Number), Label: "#" + strconv.Itoa(issue.Number) + " " + issue.Title})
				}
				return items
			},
			Selected: func() *string {
				n := s.selectedNumber.Get()
				if n <= 0 {
					return nil
				}
				id := strconv.Itoa(n)
				return &id
			},
			OnSelectedChange: func(id string) {
				if n, err := strconv.Atoi(id); err == nil {
					s.selectedNumber.Set(n)
				}
			},
			Empty: core.Text{ContentFunc: func() string {
				if s.loadingList.Get() {
					return tr.Loading()
				}
				return tr.GitHubIssuesEmpty()
			}, Style: core.Style{Padding: core.All(10)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			RenderItem: func(item base.TreeEntry) core.Node {
				n, _ := strconv.Atoi(item.ID)
				var issue workspace.GitHubIssueSummary
				for _, candidate := range s.issues.Get() {
					if candidate.Number == n {
						issue = candidate
						break
					}
				}
				labelNames := make([]string, 0, len(issue.Labels))
				for _, l := range issue.Labels {
					labelNames = append(labelNames, l.Name)
				}
				meta := issue.Author
				if len(labelNames) > 0 {
					meta += " · " + strings.Join(labelNames, ", ")
				}
				if issue.CommentsCount > 0 {
					meta += " · " + strconv.Itoa(issue.CommentsCount)
				}
				return core.View{Style: core.Style{Padding: core.Symmetric(4, 8), Gap: 2}, Children: []core.Node{
					core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
						core.Text{Content: "#" + strconv.Itoa(issue.Number), Style: core.Style{FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						core.Text{Content: issue.Title, MaxLines: 1, Style: fill.Merge(core.Style{FontWeight: ui.Semibold})},
					}},
					core.Text{Content: meta, MaxLines: 1, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				}}
			},
		},
	}}
}

func (w *workbench) gitIssuesDetailPane(cx *core.Scope, tree *projectTree, s *gitIssuesSession) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		detail := s.detail.Get()
		if detail == nil {
			if s.loadingDetail.Get() {
				return gitPanelEmpty(cx, tr.Loading)
			}
			return gitPanelEmpty(cx, tr.GitHubIssuesSelectPrompt)
		}
		canWrite := func() bool { return !s.effectiveReadOnly(w, tree) && !s.mutating.Get() }
		isOpen := strings.EqualFold(detail.Summary.State, "open")
		nextState := "closed"
		toggleLabel := tr.GitHubIssuesClose
		if !isOpen {
			nextState = "open"
			toggleLabel = tr.GitHubIssuesReopen
		}

		toggleState := func() {
			if !canWrite() {
				return
			}
			target, ok := s.activeTarget()
			if !ok {
				return
			}
			num := detail.Summary.Number
			ctx := cx.Context()
			clientReq := w.snapshotGitHubClientRequest(tree, target.Repo.Host, s.fallbackToken)
			s.mutating.Set(true)
			s.errorMessage.Set("")
			go func() {
				client, hasToken, err := clientReq.build(ctx)
				if err == nil && hasToken {
					_, err = client.SetIssueState(ctx, target.Repo, num, nextState)
				}
				cx.Post(func() {
					s.mutating.Set(false)
					if err != nil {
						s.errorMessage.Set(w.githubPRErrorText(err))
						return
					}
					s.statusMessage.Set(tr.GitHubIssuesStateUpdated(strconv.Itoa(num), nextState))
					s.triggerRefresh()
				})
			}()
		}

		postComment := func() {
			body := strings.TrimSpace(s.commentDraft.Get())
			if !canWrite() || body == "" {
				return
			}
			target, ok := s.activeTarget()
			if !ok {
				return
			}
			num := detail.Summary.Number
			ctx := cx.Context()
			clientReq := w.snapshotGitHubClientRequest(tree, target.Repo.Host, s.fallbackToken)
			s.mutating.Set(true)
			s.errorMessage.Set("")
			go func() {
				client, hasToken, err := clientReq.build(ctx)
				if err == nil && hasToken {
					_, err = client.CreateIssueComment(ctx, target.Repo, num, body)
				}
				cx.Post(func() {
					s.mutating.Set(false)
					if err != nil {
						s.errorMessage.Set(w.githubPRErrorText(err))
						return
					}
					s.commentDraft.Set("")
					s.statusMessage.Set(tr.GitHubIssuesCommentPosted(strconv.Itoa(num)))
					s.detailSeq.Update(func(n uint64) uint64 { return n + 1 })
				})
			}()
		}

		labelChips := make([]core.Node, 0, len(detail.Summary.Labels))
		for _, l := range detail.Summary.Labels {
			labelChips = append(labelChips, core.Text{
				Content: l.Name,
				Style:   core.Style{FontSize: labelSize, Padding: core.Symmetric(1, 6), CornerRadius: 4},
				StyleFunc: func() core.Style {
					return core.Style{Background: role(cx, "accent")().Faded(.14), Color: role(cx, "accent")()}
				},
			})
		}

		commentNodes := make([]core.Node, 0, len(detail.Comments))
		for _, c := range detail.Comments {
			commentNodes = append(commentNodes, core.View{
				TestID: "git-issues.comment",
				Style:  core.Style{Padding: core.All(8), Gap: 4, CornerRadius: 4, BorderWidth: 1},
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: role(cx, "line")(), Background: cx.Palette().Surface}
				},
				Children: []core.Node{
					core.Text{Content: "@" + c.Author + "  " + c.CreatedAt, Style: core.Style{FontSize: labelSize, FontWeight: ui.Semibold}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					core.Text{Content: c.Body},
				},
			})
		}

		metaParts := []string{"@" + detail.Summary.Author}
		if len(detail.Summary.Assignees) > 0 {
			metaParts = append(metaParts, "→ "+strings.Join(detail.Summary.Assignees, ", "))
		}

		return core.View{TestID: "git-issues.detail", Style: fill, Children: []core.Node{
			core.View{Style: core.Style{Padding: core.Symmetric(8, 12), Gap: 6, Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
				Children: []core.Node{
					core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
						core.Text{TestID: "git-issues.detail-title", Content: "#" + strconv.Itoa(detail.Summary.Number) + " " + detail.Summary.Title,
							MaxLines: 1, Style: fill.Merge(core.Style{FontWeight: ui.Semibold})},
						core.Text{TestID: "git-issues.detail-state", Content: func() string {
							if strings.EqualFold(detail.Summary.State, "closed") {
								return tr.GitPRFilterClosed()
							}
							if strings.EqualFold(detail.Summary.State, "open") {
								return tr.GitPRFilterOpen()
							}
							return strings.ToUpper(detail.Summary.State)
						}(),
							Style: core.Style{FontSize: labelSize, Padding: core.Symmetric(2, 6), CornerRadius: 4},
							StyleFunc: func() core.Style {
								c := role(cx, "success")()
								if !isOpen {
									c = role(cx, "textMuted")()
								}
								return core.Style{Background: c.Faded(.16), Color: c}
							}},
						ui.Button{TestID: "git-issues.toggle-state", TextFunc: toggleLabel, Variant: ui.ButtonOutline,
							Disabled: func() bool { return !canWrite() }, OnPress: toggleState},
					}},
					core.View{Style: row.Merge(core.Style{Gap: 6, Wrap: core.Wrap}), Children: append([]core.Node{
						core.Text{Content: strings.Join(metaParts, " · "), Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					}, labelChips...)},
				}},
			core.Scroll{Style: fill.Merge(core.Style{Padding: core.All(12)}), Children: []core.Node{
				core.View{Style: core.Style{Gap: 10}, Children: []core.Node{
					core.Text{TestID: "git-issues.detail-body", Content: detail.Summary.Body},
					core.Text{Content: tr.GitHubIssuesComments(strconv.Itoa(len(detail.Comments))), Style: core.Style{FontWeight: ui.Semibold, FontSize: labelSize}},
					core.View{Style: core.Style{Gap: 6}, Children: commentNodes},
					core.View{Style: core.Style{Gap: 6, Margin: core.Edges{Top: 6}}, Children: []core.Node{
						ui.Input{TestID: "git-issues.comment-input", LabelFunc: tr.GitHubIssuesCommentPlaceholder,
							PlaceholderFunc: tr.GitHubIssuesCommentPlaceholder, Value: s.commentDraft.Get, OnChange: s.commentDraft.Set},
						core.View{Style: row.Merge(core.Style{JustifyContent: core.JustifyEnd}), Children: []core.Node{
							ui.Button{TestID: "git-issues.post-comment", TextFunc: tr.GitHubIssuesPostComment, Variant: ui.ButtonPrimary,
								Disabled: func() bool { return !canWrite() || strings.TrimSpace(s.commentDraft.Get()) == "" },
								OnPress:  postComment},
						}},
					}},
				}},
			}},
		}}
	})
}

func (w *workbench) gitIssuesCreateDialog(cx *core.Scope, tree *projectTree, s *gitIssuesSession) core.Node {
	tr := locales.For(cx)
	return core.Show{When: s.createDialogOpen.Get, Then: func(cx *core.Scope) core.Node {
		titleSig := core.NewSignal(cx, "")
		bodySig := core.NewSignal(cx, "")
		labelsSig := core.NewSignal(cx, "")
		assigneesSig := core.NewSignal(cx, "")
		closeDlg := func() { s.createDialogOpen.Set(false) }

		submit := func() {
			title := strings.TrimSpace(titleSig.Get())
			if title == "" || s.mutating.Get() || s.effectiveReadOnly(w, tree) {
				return
			}
			target, ok := s.activeTarget()
			if !ok {
				return
			}
			splitCSV := func(raw string) []string {
				var out []string
				for part := range strings.SplitSeq(raw, ",") {
					if v := strings.TrimSpace(part); v != "" {
						out = append(out, v)
					}
				}
				return out
			}
			input := workspace.GitHubCreateIssueInput{
				Title:     title,
				Body:      bodySig.Get(),
				Labels:    splitCSV(labelsSig.Get()),
				Assignees: splitCSV(assigneesSig.Get()),
			}
			ctx := cx.Context()
			clientReq := w.snapshotGitHubClientRequest(tree, target.Repo.Host, s.fallbackToken)
			s.mutating.Set(true)
			s.errorMessage.Set("")
			go func() {
				client, hasToken, err := clientReq.build(ctx)
				var created workspace.GitHubIssueSummary
				if err == nil && hasToken {
					created, err = client.CreateIssue(ctx, target.Repo, input)
				}
				cx.Post(func() {
					s.mutating.Set(false)
					if err != nil {
						s.errorMessage.Set(w.githubPRErrorText(err))
						return
					}
					s.createDialogOpen.Set(false)
					s.statusMessage.Set(tr.GitHubIssuesCreated(strconv.Itoa(created.Number)))
					s.selectedNumber.Set(created.Number)
					s.triggerRefresh()
				})
			}()
		}

		dialog := centeredDialog(cx, 520)
		dialog.TestID = "git-issues.create-dialog"
		dialog.LabelFunc = tr.GitHubIssuesCreateTitle
		dialog.DefaultOpen = true
		dialog.OnCancel = closeDlg
		dialog.Children = []core.Node{
			centeredDialogTitle(cx, tr.GitHubIssuesCreateTitle, closeDlg, s.mutating.Get),
			core.View{Style: core.Style{Padding: core.All(14), Gap: 8}, Children: []core.Node{
				ui.Input{TestID: "git-issues.create-title", LabelFunc: tr.GitHubIssuesTitleLabel,
					PlaceholderFunc: tr.GitHubIssuesTitlePlaceholder, Value: titleSig.Get, OnChange: titleSig.Set},
				ui.Input{TestID: "git-issues.create-body", LabelFunc: tr.GitHubIssuesBodyLabel,
					PlaceholderFunc: tr.GitHubIssuesBodyPlaceholder, Value: bodySig.Get, OnChange: bodySig.Set},
				core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
					ui.Input{TestID: "git-issues.create-labels", LabelFunc: tr.GitHubIssuesLabelsLabel,
						PlaceholderFunc: tr.GitHubIssuesLabelsPlaceholder, Value: labelsSig.Get, OnChange: labelsSig.Set, Style: fill},
					ui.Input{TestID: "git-issues.create-assignees", LabelFunc: tr.GitHubIssuesAssigneesLabel,
						PlaceholderFunc: tr.GitHubIssuesAssigneesPlaceholder, Value: assigneesSig.Get, OnChange: assigneesSig.Set, Style: fill},
				}},
				gitDialogButtons(
					ui.Button{TestID: "git-issues.create-cancel", TextFunc: tr.Cancel, Variant: ui.ButtonOutline, OnPress: closeDlg},
					ui.Button{TestID: "git-issues.create-submit", TextFunc: tr.GitHubIssuesNew, Variant: ui.ButtonPrimary,
						Disabled: func() bool { return s.mutating.Get() || strings.TrimSpace(titleSig.Get()) == "" },
						OnPress:  submit},
				),
			}},
		}
		return dialog
	}}
}
