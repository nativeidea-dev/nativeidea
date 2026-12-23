package workbench

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/diff"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) gitPullRequestsView(cx *core.Scope, tree *projectTree) core.Node {
	tr := locales.For(cx)
	s := tree.git.pullRequests
	if s == nil {
		s = newGitPRSession(w.cx)
		tree.git.pullRequests = s
	}
	w.watchGitPRTargets(cx, tree, s)
	w.watchGitPRList(cx, tree, s)
	w.watchGitPRDetail(cx, tree, s)

	return core.View{TestID: "git-pr-view", Ref: &tree.git.pullRequestsRef, Style: fill, Children: []core.Node{
		w.gitPRToolbar(cx, tree, s),
		core.View{Style: core.Style{Height: core.Pt(1)}, StyleFunc: ui.Filled(role(cx, "line"))},
		core.Show{When: func() bool { return s.signedIn.Get() && s.effectiveReadOnly(w) }, Then: func(cx *core.Scope) core.Node {
			return core.View{TestID: "git-pr.readonly-banner", Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 10), Borders: core.Edges{Bottom: 1}}),
				StyleFunc: func() core.Style {
					return core.Style{BorderColor: role(cx, "warning")(), Background: role(cx, "warning")().Faded(.10)}
				},
				Children: []core.Node{
					icons.View(icons.Lock, 14, role(cx, "warning")),
					core.Text{Role: core.RoleStatus, ContentFunc: tr.GitPRReadOnlyNotice, Style: core.Style{FontSize: labelSize, FlexShrink: core.Shrink(1)}},
				}}
		}},
		notice(cx, "git-pr.error", s.errorMessage),
		core.Show{When: func() bool { return s.statusMessage.Get() != "" }, Then: func(cx *core.Scope) core.Node {
			return core.View{TestID: "git-pr.status", Style: row.Merge(core.Style{Gap: 6, Padding: core.Symmetric(4, 10), Borders: core.Edges{Bottom: 1}}),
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
				return core.View{TestID: "git-pr.unauthenticated", Style: fill.Merge(center).Merge(core.Style{Gap: 10, Padding: core.All(16)}), Children: []core.Node{
					icons.View(icons.GitHub, 24, role(cx, "textMuted")),
					core.Text{ContentFunc: tr.GitPRNotSignedIn, StyleFunc: ui.Colored(role(cx, "textMuted"))},
					ui.Button{TestID: "git-pr.sign-in-cta", TextFunc: tr.GitPRSignIn, Variant: ui.ButtonPrimary,
						OnPress: func() { s.accountDialogOpen.Set(true) }},
				}}
			}
			return base.ResizablePanelGroup{Axis: base.Horizontal, TestID: "git-pr-split", Style: fill, HandleLabel: tr.ResizeGitDiff(),
				HandleStyleFunc: ui.Filled(role(cx, "line")),
				Panels: []base.ResizablePanel{
					{TestID: "git-pr-list-pane", MinSize: 210, Size: func() core.Points { return 270 }, Children: []core.Node{w.gitPRListPane(cx, s)}},
					{TestID: "git-pr-detail-pane", MinSize: 320, Children: []core.Node{w.gitPRDetailPane(cx, tree, s)}},
				}}
		}),
		w.gitPRAccountDialog(cx, s),
		w.gitPRConfirmDialog(cx, s),
		w.gitPRReviewDialog(cx, tree, s),
	}}
}

func (w *workbench) gitPRToolbar(cx *core.Scope, tree *projectTree, s *gitPRSession) core.Node {
	tr := locales.For(cx)
	return core.View{TestID: "git-pr.toolbar", Role: core.RoleToolbar, LabelFunc: tr.GitPullRequests,
		Style: row.Merge(core.Style{MinHeight: core.Pt(34), Padding: core.Symmetric(4, 8), Gap: 8, FlexShrink: core.NoShrink}),
		Children: []core.Node{
			icons.View(icons.GitHub, 16, ui.Inherited),
			core.Show{When: func() bool { return len(s.targets.Get()) > 1 }, Then: func(cx *core.Scope) core.Node {
				return ui.Select[string]{
					TestID: "git-pr.repository", Label: tr.GitPRRepository(),
					OptionsFunc: func() []ui.Option[string] {
						list := s.targets.Get()
						multi := len(gitEffectiveRoots(tree)) > 1
						opts := make([]ui.Option[string], 0, len(list))
						for _, t := range list {
							opts = append(opts, ui.Option[string]{Value: t.key(), Label: t.label(multi), Leading: icons.View(icons.RepositoryFolder, 14, ui.Inherited)})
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
				return core.Text{TestID: "git-pr.repo-name", MaxLines: 1, Style: core.Style{FontWeight: ui.Semibold}, ContentFunc: func() string {
					if t, ok := s.activeTarget(); ok {
						return t.Repo.FullName()
					}
					return ""
				}}
			}},
			core.Show{When: func() bool { return s.signedIn.Get() }, Then: func(cx *core.Scope) core.Node {
				return core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
					core.Text{TestID: "git-pr.viewer", MaxLines: 1, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted")),
						ContentFunc: func() string {
							login := s.viewer.Get().Login
							if login == "" {
								login = w.githubPRAccount.Get().Login
							}
							if login == "" {
								return ""
							}
							return "@" + login
						}},
					core.Show{When: func() bool { return s.effectiveReadOnly(w) }, Then: func(cx *core.Scope) core.Node {
						return core.Text{TestID: "git-pr.readonly-badge", ContentFunc: tr.GitPRReadOnlyBadge,
							Style: core.Style{FontSize: labelSize, Padding: core.Symmetric(1, 6), CornerRadius: 4},
							StyleFunc: func() core.Style {
								return core.Style{Background: role(cx, "warning")().Faded(.18), Color: role(cx, "warning")()}
							}}
					}},
				}}
			}},
			core.View{Style: fill},
			iconButton(cx, "git-pr.refresh", tr.GitPRRefresh, icons.Refresh, 24, func() {
				s.errorMessage.Set("")
				s.statusMessage.Set("")
				s.triggerRefresh()
			}),
			ui.Button{TestID: "git-pr.account", TextFunc: func() string {
				if s.signedIn.Get() {
					return tr.GitPRAccount()
				}
				return tr.GitPRSignIn()
			}, Variant: ui.ButtonOutline, OnPress: func() { s.accountDialogOpen.Set(true) }},
		}}
}

func (w *workbench) gitPRListPane(cx *core.Scope, s *gitPRSession) core.Node {
	tr := locales.For(cx)
	filtered := core.NewMemoFunc(cx, func() []workspace.GitHubPullRequestSummary {
		query := strings.ToLower(strings.TrimSpace(s.search.Get()))
		list := s.pulls.Get()
		if query == "" {
			return list
		}
		var out []workspace.GitHubPullRequestSummary
		for _, pr := range list {
			haystack := strings.ToLower("#" + strconv.Itoa(pr.Number) + " " + pr.Title + " " + pr.Author + " " + pr.HeadRef)
			if strings.Contains(haystack, query) {
				out = append(out, pr)
			}
		}
		return out
	}, slices.Equal)

	return core.View{Style: fill, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Padding: core.All(6), Gap: 6, FlexShrink: core.NoShrink}), Children: []core.Node{
			ui.Input{TestID: "git-pr.search", Label: tr.GitPRSearchPlaceholder(), Placeholder: tr.GitPRSearchPlaceholder(),
				Value: s.search.Get, OnChange: s.search.Set, Style: fill},
			ui.Select[string]{TestID: "git-pr.state-filter", Label: tr.GitPRFilterOpen(),
				Style: core.Style{Width: core.Pt(88), FlexShrink: core.NoShrink},
				Options: []ui.Option[string]{
					{Value: "open", Label: tr.GitPRFilterOpen()},
					{Value: "closed", Label: tr.GitPRFilterClosed()},
					{Value: "all", Label: tr.GitPRFilterAll()},
				},
				Value: s.stateFilter.Get, OnChange: s.stateFilter.Set},
		}},
		base.Tree{
			TestID: "git-pr.list", Label: tr.GitPullRequests(), Style: fill, EstimatedSize: 44,
			Items: func() []base.TreeItem {
				list := filtered.Get()
				items := make([]base.TreeItem, 0, len(list))
				for _, pr := range list {
					items = append(items, base.TreeItem{ID: strconv.Itoa(pr.Number), Label: "#" + strconv.Itoa(pr.Number) + " " + pr.Title})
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
				return tr.GitPRNoPullRequests()
			}, Style: core.Style{Padding: core.All(10)}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			RenderItem: func(item base.TreeEntry) core.Node {
				n, _ := strconv.Atoi(item.ID)
				var pr workspace.GitHubPullRequestSummary
				for _, p := range filtered.Get() {
					if p.Number == n {
						pr = p
						break
					}
				}
				return core.View{Style: core.Style{Padding: core.Symmetric(4, 8), Gap: 2}, Children: []core.Node{
					core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
						core.Text{Content: "#" + strconv.Itoa(pr.Number), Style: core.Style{FontFamily: codeFont, FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						core.Text{Content: pr.Title, MaxLines: 1, Style: fill.Merge(core.Style{FontWeight: ui.Semibold})},
					}},
					core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
						core.Text{Content: pr.Author, MaxLines: 1, Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
						core.Text{Content: pr.HeadRef + " → " + pr.BaseRef, MaxLines: 1, Style: fill.Merge(core.Style{FontSize: labelSize, FontFamily: codeFont}), StyleFunc: ui.Colored(role(cx, "textMuted"))},
					}},
				}}
			},
		},
	}}
}

func (w *workbench) gitPRDetailPane(cx *core.Scope, tree *projectTree, s *gitPRSession) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		detail := s.detail.Get()
		if detail == nil {
			if s.loadingDetail.Get() {
				return gitPanelEmpty(cx, tr.Loading)
			}
			return gitPanelEmpty(cx, tr.GitPRSelectPrompt)
		}
		readOnly := func() bool { return s.effectiveReadOnly(w) }
		busy := func() bool { return s.mutating.Get() || tree.git.busy.Get() }
		canWrite := func() bool { return !readOnly() && !busy() }
		canCheckout := func() bool { return canWrite() && tree.trusted.Get() }

		stateLabel := prStateLabel(tr, detail.Summary)
		decisionLabel := prDecisionLabel(tr, detail.Summary.ReviewDecision)
		headerMeta := detail.Summary.Author + " · " + detail.Summary.HeadRef + " → " + detail.Summary.BaseRef

		return core.View{TestID: "git-pr.detail", Style: fill, Children: []core.Node{
			core.View{TestID: "git-pr.detail-header", Style: core.Style{Padding: core.Symmetric(8, 12), Gap: 6, Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink},
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
				Children: []core.Node{
					core.View{Style: row.Merge(core.Style{Gap: 8}), Children: []core.Node{
						core.Text{TestID: "git-pr.detail-title", Content: "#" + strconv.Itoa(detail.Summary.Number) + " " + detail.Summary.Title,
							MaxLines: 1, Style: fill.Merge(core.Style{FontWeight: ui.Semibold})},
						core.Text{TestID: "git-pr.detail-state", Content: stateLabel,
							Style:     core.Style{FontSize: labelSize, Padding: core.Symmetric(2, 6), CornerRadius: 4},
							StyleFunc: ui.Filled(role(cx, "inactiveRow"))},
						core.Show{When: func() bool { return decisionLabel != "" }, Then: func(cx *core.Scope) core.Node {
							return core.Text{TestID: "git-pr.review-decision", Content: decisionLabel,
								Style: core.Style{FontSize: labelSize, Padding: core.Symmetric(2, 6), CornerRadius: 4},
								StyleFunc: func() core.Style {
									c := role(cx, "accent")()
									if detail.Summary.ReviewDecision == "CHANGES_REQUESTED" {
										c = role(cx, "danger")()
									}
									return core.Style{Background: c.Faded(.16), Color: c}
								}}
						}},
						ui.Button{TestID: "git-pr.checkout", TextFunc: tr.GitPRCheckout, Variant: ui.ButtonOutline,
							Disabled: func() bool { return !canCheckout() },
							OnPress:  func() { w.requestPRCheckout(tree, s) }},
						ui.Button{TestID: "git-pr.submit-review", TextFunc: tr.GitPRSubmitReview, Variant: ui.ButtonPrimary,
							Disabled: func() bool { return !canWrite() },
							OnPress:  func() { s.reviewDialogOpen.Set(true) }},
					}},
					core.Text{TestID: "git-pr.detail-meta", Content: headerMeta, MaxLines: 1,
						Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				}},
			base.ResizablePanelGroup{Axis: base.Horizontal, TestID: "git-pr-review-split", Style: fill, HandleLabel: tr.ResizeGitDiff(),
				HandleStyleFunc: ui.Filled(role(cx, "line")),
				Panels: []base.ResizablePanel{
					{TestID: "git-pr-files-pane", MinSize: 170, Size: func() core.Points { return 210 }, Children: []core.Node{w.gitPRFilesPane(cx, s, detail)}},
					{TestID: "git-pr-file-review-pane", MinSize: 260, Children: []core.Node{w.gitPRFileReviewPane(cx, tree, s, detail)}},
				}},
		}}
	})
}

func (w *workbench) gitPRFilesPane(cx *core.Scope, s *gitPRSession, detail *workspace.GitHubPullRequestDetail) core.Node {
	tr := locales.For(cx)
	threadCounts := make(map[string]int)
	for _, th := range detail.Threads {
		if !th.IsResolved {
			threadCounts[th.Path]++
		}
	}
	return core.View{Style: fill, Children: []core.Node{
		core.View{Style: row.Merge(core.Style{Padding: core.Symmetric(4, 8), Borders: core.Edges{Bottom: 1}, FlexShrink: core.NoShrink}),
			StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
			Children: []core.Node{
				core.Text{Role: core.RoleHeader, Content: tr.GitPRFiles(), Style: core.Style{FontSize: labelSize, FontWeight: ui.Semibold}},
				core.View{Style: fill},
				core.Text{Content: strconv.Itoa(len(detail.Files)), Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
			}},
		base.Tree{
			TestID: "git-pr.files", Label: tr.GitPRFiles(), Style: fill, EstimatedSize: w.metrics().row,
			Items: func() []base.TreeItem {
				items := make([]base.TreeItem, 0, len(detail.Files))
				for _, f := range detail.Files {
					items = append(items, base.TreeItem{ID: f.Filename, Label: f.Filename})
				}
				return items
			},
			Selected: func() *string {
				f := s.selectedFile.Get()
				if f == "" {
					return nil
				}
				return &f
			},
			OnSelectedChange: func(path string) {
				w.selectPRFile(s, detail.Summary.Number, path)
			},
			RenderItem: func(item base.TreeEntry) core.Node {
				var file workspace.GitHubPullRequestFile
				for _, f := range detail.Files {
					if f.Filename == item.ID {
						file = f
						break
					}
				}
				viewedKey := prViewedFileKey(detail.Summary.Number, file.Filename)
				unresolved := threadCounts[file.Filename]
				return core.View{Style: row.Merge(core.Style{Gap: 5, Padding: core.Symmetric(0, 6)}), Children: []core.Node{
					ui.Checkbox{
						TestID:   "git-pr.file-viewed." + sanitizeTestIDSegment(file.Filename),
						Label:    tr.GitPRViewed() + " " + file.Filename,
						Checked:  func() bool { return s.viewedFiles.Get()[viewedKey] },
						OnChange: func(v bool) { w.togglePRFileViewed(s, detail.Summary.Number, file.Filename, v) },
					},
					w.fileIconView(cx, "", func() string { return file.Filename }, 14, ui.Inherited),
					core.Text{Content: file.Filename, MaxLines: 1, Style: fill},
					core.Show{When: func() bool { return unresolved > 0 }, Then: func(cx *core.Scope) core.Node {
						return core.Text{Content: strconv.Itoa(unresolved), Style: core.Style{FontSize: labelSize, Padding: core.Symmetric(0, 4), CornerRadius: 4},
							StyleFunc: func() core.Style {
								return core.Style{Background: role(cx, "warning")().Faded(.18), Color: role(cx, "warning")()}
							}}
					}},
					core.Text{Content: "+" + strconv.Itoa(file.Additions) + " −" + strconv.Itoa(file.Deletions), MaxLines: 1,
						Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				}}
			},
		},
	}}
}

func (w *workbench) gitPRFileReviewPane(cx *core.Scope, tree *projectTree, s *gitPRSession, detail *workspace.GitHubPullRequestDetail) core.Node {
	tr := locales.For(cx)
	return core.Dynamic(func(cx *core.Scope) core.Node {
		selectedPath := s.selectedFile.Get()
		var file workspace.GitHubPullRequestFile
		foundFile := false
		for _, f := range detail.Files {
			if f.Filename == selectedPath {
				file = f
				foundFile = true
				break
			}
		}
		var fileThreads []workspace.GitHubReviewThread
		for _, th := range detail.Threads {
			if selectedPath == "" || th.Path == selectedPath {
				fileThreads = append(fileThreads, th)
			}
		}
		readOnly := func() bool { return s.effectiveReadOnly(w) }
		busy := func() bool { return s.mutating.Get() }

		var diffNode core.Node
		if foundFile && strings.Contains(file.Patch, "@@ ") {
			patchText := "--- a/" + file.Filename + "\n+++ b/" + file.Filename + "\n" + file.Patch + "\n"
			diffNode = diff.View{TestID: "git-pr.diff", Patch: func() string { return patchText }, Unified: true,
				FitContent: true, Selectable: true, StylesFunc: w.gitDiffStyles(cx), SoftWrap: true, FontFamily: codeFont, FontSize: bodySize,
				Style: core.Style{FlexShrink: core.NoShrink}}
		} else if foundFile {
			diffNode = core.Text{TestID: "git-pr.diff", Content: file.Patch,
				Style: core.Style{FontFamily: codeFont, FontSize: bodySize, Padding: core.All(8)}}
		}

		threadNodes := make([]core.Node, 0, len(fileThreads))
		for _, th := range fileThreads {
			thread := th
			stateText := tr.GitPRUnresolved()
			toggleText := tr.GitPRResolve()
			canToggle := thread.ViewerCanResolve
			if thread.IsResolved {
				stateText = tr.GitPRResolved()
				toggleText = tr.GitPRUnresolve()
				canToggle = thread.ViewerCanUnresolve
			}
			commentNodes := make([]core.Node, 0, len(thread.Comments))
			for _, cm := range thread.Comments {
				commentNodes = append(commentNodes, core.View{Style: core.Style{Gap: 2, Padding: core.Symmetric(3, 6), CornerRadius: 4},
					StyleFunc: ui.Filled(role(cx, "inactiveRow")),
					Children: []core.Node{
						core.Text{Content: "@" + cm.Author, Style: core.Style{FontSize: labelSize, FontWeight: ui.Semibold}},
						core.Text{Content: cm.Body, Style: core.Style{FontSize: bodySize}},
					}})
			}
			tid := sanitizeTestIDSegment(thread.ID)
			threadNodes = append(threadNodes, core.View{
				TestID:    "git-pr.thread." + tid,
				Style:     core.Style{Padding: core.All(8), Gap: 6, Borders: core.All(1), CornerRadius: 6},
				StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
				Children: []core.Node{
					core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
						core.Text{Content: thread.Path + ":" + strconv.Itoa(thread.Line), Style: core.Style{FontFamily: codeFont, FontSize: labelSize, FontWeight: ui.Semibold}},
						core.Text{TestID: "git-pr.thread." + tid + ".state", Content: stateText,
							Style: core.Style{FontSize: labelSize, Padding: core.Symmetric(1, 6), CornerRadius: 4},
							StyleFunc: func() core.Style {
								c := role(cx, "warning")()
								if thread.IsResolved {
									c = role(cx, "accent")()
								}
								return core.Style{Background: c.Faded(.18), Color: c}
							}},
						core.View{Style: fill},
						ui.Button{
							TestID:   "git-pr.thread." + tid + ".toggle-resolve",
							Text:     toggleText,
							Variant:  ui.ButtonOutline,
							Disabled: func() bool { return readOnly() || busy() || !canToggle },
							OnPress:  func() { w.requestPRToggleResolve(tree, s, thread) },
						},
					}},
					core.View{Style: core.Style{Gap: 4}, Children: commentNodes},
					core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
						ui.Input{
							TestID:      "git-pr.thread." + tid + ".reply-input",
							Label:       tr.GitPRReplyPlaceholder(),
							Placeholder: tr.GitPRReplyPlaceholder(),
							Disabled:    func() bool { return readOnly() || busy() },
							Style:       fill,
							Value:       func() string { return s.replyDrafts.Get()[thread.ID] },
							OnChange: func(text string) {
								s.replyDrafts.Update(func(prev map[string]string) map[string]string {
									next := maps.Clone(prev)
									if next == nil {
										next = map[string]string{}
									}
									next[thread.ID] = text
									return next
								})
							},
						},
						ui.Button{
							TestID:   "git-pr.thread." + tid + ".reply-send",
							Text:     tr.GitPRReply(),
							Variant:  ui.ButtonOutline,
							Disabled: func() bool { return readOnly() || busy() || strings.TrimSpace(s.replyDrafts.Get()[thread.ID]) == "" },
							OnPress:  func() { w.requestPRReply(tree, s, thread) },
						},
					}},
				},
			})
		}

		var threadsContent core.Node
		if len(threadNodes) == 0 {
			threadsContent = core.Text{Content: tr.GitPRNoThreads(), Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))}
		} else {
			threadsContent = core.View{Style: core.Style{Gap: 8}, Children: threadNodes}
		}

		return core.Scroll{TestID: "git-pr.file-review-scroll", Style: fill, Children: []core.Node{
			core.View{Style: core.Style{Padding: core.All(8), Gap: 10}, Children: []core.Node{
				diffNode,
				core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
					core.Text{Role: core.RoleHeader, Content: tr.GitPRThreads(), Style: core.Style{FontWeight: ui.Semibold}},
					core.Text{Content: "(" + strconv.Itoa(len(fileThreads)) + ")", Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				}},
				threadsContent,
				core.View{TestID: "git-pr.new-comment-box", Style: core.Style{Padding: core.All(8), Gap: 6, Borders: core.All(1), CornerRadius: 6},
					StyleFunc: func() core.Style { return core.Style{BorderColor: role(cx, "line")()} },
					Children: []core.Node{
						core.Text{Content: tr.GitPRNewComment(), Style: core.Style{FontSize: labelSize, FontWeight: ui.Semibold}},
						core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
							ui.Input{TestID: "git-pr.new-comment.line", Label: tr.GitPRLine(), Placeholder: tr.GitPRLine(),
								Value: s.newCommentLine.Get, OnChange: s.newCommentLine.Set,
								Disabled: func() bool { return readOnly() || busy() || !foundFile },
								Style:    core.Style{Width: core.Pt(76)}},
							ui.Input{TestID: "git-pr.new-comment.body", Label: tr.GitPRCommentPlaceholder(), Placeholder: tr.GitPRCommentPlaceholder(),
								Value: s.newCommentBody.Get, OnChange: s.newCommentBody.Set,
								Disabled: func() bool { return readOnly() || busy() || !foundFile },
								Style:    fill},
							ui.Button{TestID: "git-pr.new-comment.submit", Text: tr.GitPRAddComment(), Variant: ui.ButtonOutline,
								Disabled: func() bool {
									if readOnly() || busy() || !foundFile || strings.TrimSpace(s.newCommentBody.Get()) == "" {
										return true
									}
									n, err := strconv.Atoi(strings.TrimSpace(s.newCommentLine.Get()))
									return err != nil || n <= 0
								},
								OnPress: func() { w.requestPRNewComment(tree, s) }},
						}},
					}},
			}},
		}}
	})
}

func (w *workbench) gitPRAccountDialog(cx *core.Scope, s *gitPRSession) core.Node {
	tr := locales.For(cx)
	return ui.Dialog{
		TestID: "git-pr.account-dialog", Open: s.accountDialogOpen.Get, NoCloseOnBackdropPress: true,
		TitleFunc: tr.GitPRAccount, TitleStyle: core.Style{FontSize: bodySize, FontWeight: ui.Semibold},
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				s.accountDialogOpen.Set(false)
			}
		},
		StyleFunc: func() core.Style { return gitReferenceDialogStyle(cx, 480) },
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			if !s.accountDialogOpen.Get() {
				return nil
			}
			saved := w.githubPRAccount.Get()
			host := core.NewSignal(cx, normalizeGitHubHost(saved.Host))
			apiBase := core.NewSignal(cx, saved.APIBaseURL)
			token := core.NewSignal(cx, s.fallbackToken)
			tokenEdited := core.NewSignal(cx, false)
			savingToken := core.NewSignal(cx, false)
			readOnly := core.NewSignal(cx, saved.ReadOnly)
			errText := core.NewSignal(cx, "")
			secrets := w.cx.Secrets()
			fallback := s.fallbackToken
			savedHost := saved.Host
			dialogCtx := cx.Context()
			go func() {
				loaded, _ := loadGitHubPRTokenFromSecrets(secrets, fallback, savedHost)
				cx.Post(func() {
					if dialogCtx.Err() != nil || cx.Disposed() || tokenEdited.Get() {
						return
					}
					if loaded != "" {
						token.Set(loaded)
					}
				})
			}()
			save := func() {
				if savingToken.Get() {
					return
				}
				h := normalizeGitHubHost(host.Get())
				tok := strings.TrimSpace(token.Get())
				if tok == "" {
					errText.Set(tr.GitPRNotSignedIn())
					return
				}
				apiBaseVal := strings.TrimSpace(apiBase.Get())
				if _, err := workspace.ResolveGitHubAPIBase(h, apiBaseVal); err != nil {
					errText.Set(err.Error())
					return
				}
				readOnlyVal := readOnly.Get()
				savingToken.Set(true)
				errText.Set("")
				w.saveGitHubPRTokenAsync(s, h, tok, func(err error) {
					if dialogCtx.Err() != nil || cx.Disposed() {
						return
					}
					savingToken.Set(false)
					if err != nil {
						errText.Set(err.Error())
						return
					}
					w.storeSetting(w.githubPRAccount.Set(githubPRAccountPrefs{
						Host:       h,
						APIBaseURL: apiBaseVal,
						Login:      saved.Login,
						ReadOnly:   readOnlyVal,
					}))
					s.accountDialogOpen.Set(false)
					s.errorMessage.Set("")
					s.statusMessage.Set("")
					s.triggerRefresh()
				})
			}
			signOut := func() {
				if savingToken.Get() {
					return
				}
				savingToken.Set(true)
				w.saveGitHubPRTokenAsync(s, saved.Host, "", func(err error) {
					if dialogCtx.Err() != nil || cx.Disposed() {
						return
					}
					savingToken.Set(false)
					if err != nil {
						errText.Set(err.Error())
						return
					}
					w.storeSetting(w.githubPRAccount.Set(githubPRAccountPrefs{Host: normalizeGitHubHost(saved.Host)}))
					s.signedIn.Set(false)
					s.viewer.Set(workspace.GitHubViewer{})
					s.pulls.Set(nil)
					s.detail.Set(nil)
					s.selectedNumber.Set(0)
					s.accountDialogOpen.Set(false)
				})
			}
			return core.View{Style: core.Style{Gap: 10}, Children: []core.Node{
				gitPatchField(tr.GitPRHost(), ui.Input{TestID: "git-pr.account.host", Label: tr.GitPRHost(), Value: host.Get, OnChange: host.Set, NoAutoCorrect: true}),
				gitPatchField(tr.GitPRAPIEndpoint(), ui.Input{TestID: "git-pr.account.api-base", Label: tr.GitPRAPIEndpoint(), Value: apiBase.Get, OnChange: apiBase.Set, NoAutoCorrect: true}),
				gitPatchField(tr.GitPRToken(), ui.Input{TestID: "git-pr.account.token", Label: tr.GitPRToken(), Masked: true, Value: token.Get, OnChange: func(v string) { tokenEdited.Set(true); token.Set(v) }, NoAutoCorrect: true}),
				core.Text{Content: tr.GitPRTokenHint(), Style: core.Style{FontSize: labelSize}, StyleFunc: ui.Colored(role(cx, "textMuted"))},
				ui.Checkbox{TestID: "git-pr.account.readonly", Text: tr.GitPRReadOnlyMode(), Checked: readOnly.Get, OnChange: readOnly.Set},
				notice(cx, "git-pr.account.error", errText),
				core.View{Style: row.Merge(core.Style{Gap: 6}), Children: []core.Node{
					core.Show{When: s.signedIn.Get, Then: func(cx *core.Scope) core.Node {
						return ui.Button{TestID: "git-pr.account.sign-out", Text: tr.GitPRSignOut(), Variant: ui.ButtonOutline, OnPress: signOut}
					}},
					core.View{Style: fill},
					ui.Button{TestID: "git-pr.account.cancel", Text: tr.Cancel(), Variant: ui.ButtonOutline, OnPress: func() { s.accountDialogOpen.Set(false) }},
					ui.Button{TestID: "git-pr.account.save", Text: tr.Save(), Variant: ui.ButtonPrimary, OnPress: save},
				}},
			}}
		})},
	}
}

func (w *workbench) gitPRConfirmDialog(cx *core.Scope, s *gitPRSession) core.Node {
	tr := locales.For(cx)
	decline := func() {
		action := s.pendingAction.Get()
		s.pendingAction.Set(nil)
		if action != nil && action.declineNotice != "" {
			s.statusMessage.Set(action.declineNotice)
		}
	}
	confirm := func() {
		action := s.pendingAction.Get()
		s.pendingAction.Set(nil)
		if action != nil && action.run != nil {
			action.run()
		}
	}
	return ui.Dialog{
		TestID: "git-pr.confirm-dialog", Open: func() bool { return s.pendingAction.Get() != nil }, NoCloseOnBackdropPress: true,
		TitleFunc: func() string {
			if a := s.pendingAction.Get(); a != nil {
				return a.title
			}
			return tr.GitPRConfirmWriteTitle()
		},
		TitleStyle: core.Style{FontSize: bodySize, FontWeight: ui.Semibold},
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				decline()
			}
		},
		StyleFunc: func() core.Style { return gitReferenceDialogStyle(cx, 440) },
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			action := s.pendingAction.Get()
			if action == nil {
				return nil
			}
			return core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
				core.Text{TestID: "git-pr.confirm.prompt", Content: action.prompt},
				gitDialogButtons(
					ui.Button{TestID: "git-pr.confirm.cancel", Text: tr.Cancel(), Variant: ui.ButtonOutline, OnPress: decline},
					ui.Button{TestID: "git-pr.confirm.apply", Text: action.confirmLabel, Variant: ui.ButtonPrimary, OnPress: confirm},
				),
			}}
		})},
	}
}

func (w *workbench) gitPRReviewDialog(cx *core.Scope, tree *projectTree, s *gitPRSession) core.Node {
	tr := locales.For(cx)
	decline := func() {
		s.reviewDialogOpen.Set(false)
		s.statusMessage.Set(tr.GitPRReviewDeclined())
	}
	return ui.Dialog{
		TestID: "git-pr.review-dialog", Open: s.reviewDialogOpen.Get, NoCloseOnBackdropPress: true,
		TitleFunc: func() string {
			if d := s.detail.Get(); d != nil {
				return tr.GitPRSubmitReviewTitle(strconv.Itoa(d.Summary.Number))
			}
			return tr.GitPRSubmitReview()
		},
		TitleStyle: core.Style{FontSize: bodySize, FontWeight: ui.Semibold},
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				decline()
			}
		},
		StyleFunc: func() core.Style { return gitReferenceDialogStyle(cx, 480) },
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			if !s.reviewDialogOpen.Get() {
				return nil
			}
			event := core.NewSignal(cx, workspace.GitHubReviewEventComment)
			body := core.NewSignal(cx, "")
			disabled := func() bool {
				if s.effectiveReadOnly(w) || s.mutating.Get() {
					return true
				}
				if event.Get() != workspace.GitHubReviewEventApprove && strings.TrimSpace(body.Get()) == "" {
					return true
				}
				return false
			}
			submit := func() {
				if disabled() {
					return
				}
				w.executePRSubmitReview(tree, s, event.Get(), body.Get(), func() {
					s.reviewDialogOpen.Set(false)
				})
			}
			return core.View{Style: core.Style{Gap: 10}, Children: []core.Node{
				ui.RadioGroup{Label: tr.GitPRReviewEvent(), Children: []core.Node{
					ui.Radio{TestID: "git-pr.review.comment", Text: tr.GitPRReviewComment(),
						Checked:  func() bool { return event.Get() == workspace.GitHubReviewEventComment },
						OnChange: func(bool) { event.Set(workspace.GitHubReviewEventComment) }},
					ui.Radio{TestID: "git-pr.review.approve", Text: tr.GitPRReviewApprove(),
						Checked:  func() bool { return event.Get() == workspace.GitHubReviewEventApprove },
						OnChange: func(bool) { event.Set(workspace.GitHubReviewEventApprove) }},
					ui.Radio{TestID: "git-pr.review.request-changes", Text: tr.GitPRReviewRequestChanges(),
						Checked:  func() bool { return event.Get() == workspace.GitHubReviewEventRequestChanges },
						OnChange: func(bool) { event.Set(workspace.GitHubReviewEventRequestChanges) }},
				}},
				gitPatchField(tr.GitPRReviewBody(), ui.Input{TestID: "git-pr.review.body", Label: tr.GitPRReviewBody(),
					Value: body.Get, OnChange: body.Set, Multiline: true, Style: core.Style{Height: core.Pt(88)}}),
				gitDialogButtons(
					ui.Button{TestID: "git-pr.review.cancel", Text: tr.Cancel(), Variant: ui.ButtonOutline, OnPress: decline},
					ui.Button{TestID: "git-pr.review.submit", Text: tr.GitPRConfirmWriteAction(), Variant: ui.ButtonPrimary, Disabled: disabled, OnPress: submit},
				),
			}}
		})},
	}
}

func prStateLabel(tr locales.Messages, s workspace.GitHubPullRequestSummary) string {
	switch {
	case s.Merged || s.State == "merged":
		return tr.GitPRStateMerged()
	case s.State == "closed":
		return tr.GitPRStateClosed()
	case s.Draft:
		return tr.GitPRStateDraft()
	default:
		return tr.GitPRStateOpen()
	}
}

func prDecisionLabel(tr locales.Messages, decision string) string {
	switch strings.ToUpper(strings.TrimSpace(decision)) {
	case "APPROVED":
		return tr.GitPRDecisionApproved()
	case "CHANGES_REQUESTED":
		return tr.GitPRDecisionChangesRequested()
	case "REVIEW_REQUIRED":
		return tr.GitPRDecisionReviewRequired()
	default:
		return ""
	}
}

func sanitizeTestIDSegment(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}
