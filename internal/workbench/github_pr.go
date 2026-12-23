package workbench

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	gitPullRequestsID = "vcs.pullRequests"
	gitPRSecretPrefix = "github-pr-token:"
)

// githubPRAccountPrefs stores non-secret GitHub Pull Requests account metadata.
// Access tokens are always stored in core.Secrets under githubPRSecretAccount.
type githubPRAccountPrefs struct {
	Host       string `json:"host"`
	APIBaseURL string `json:"apiBaseURL,omitempty"`
	Login      string `json:"login,omitempty"`
	ReadOnly   bool   `json:"readOnly,omitempty"`
}

func normalizeGitHubHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return "github.com"
	}
	return h
}

func githubPRSecretAccount(host string) string {
	return gitPRSecretPrefix + normalizeGitHubHost(host)
}

type gitPRTarget struct {
	RootRelative string
	RootPath     string
	Repo         workspace.GitHubRepoRef
}

func (t gitPRTarget) key() string {
	return t.RootRelative + ":" + t.Repo.RemoteName
}

func (t gitPRTarget) label(multiRoot bool) string {
	name := t.Repo.FullName()
	if name == "" {
		name = t.Repo.RemoteName
	}
	if multiRoot && t.RootRelative != "." && t.RootRelative != "" {
		return t.RootRelative + " (" + name + ")"
	}
	return name
}

type gitPRConfirmAction struct {
	title         string
	prompt        string
	confirmLabel  string
	declineNotice string
	run           func()
}

type gitPRSession struct {
	targets           *core.Signal[[]gitPRTarget]
	selectedTarget    *core.Signal[string]
	stateFilter       *core.Signal[string]
	search            *core.Signal[string]
	viewer            *core.Signal[workspace.GitHubViewer]
	signedIn          *core.Signal[bool]
	pulls             *core.Signal[[]workspace.GitHubPullRequestSummary]
	selectedNumber    *core.Signal[int]
	detail            *core.Signal[*workspace.GitHubPullRequestDetail]
	selectedFile      *core.Signal[string]
	viewedFiles       *core.Signal[map[string]bool]
	repoReadOnly      *core.Signal[bool]
	loadingList       *core.Signal[bool]
	loadingDetail     *core.Signal[bool]
	mutating          *core.Signal[bool]
	errorMessage      *core.Signal[string]
	statusMessage     *core.Signal[string]
	refreshSeq        *core.Signal[uint64]
	detailSeq         *core.Signal[uint64]
	accountDialogOpen *core.Signal[bool]
	reviewDialogOpen  *core.Signal[bool]
	pendingAction     *core.Signal[*gitPRConfirmAction]
	replyDrafts       *core.Signal[map[string]string]
	newCommentLine    *core.Signal[string]
	newCommentBody    *core.Signal[string]
	fallbackToken     string
}

func newGitPRSession(cx *core.Scope) *gitPRSession {
	return &gitPRSession{
		targets:           core.NewSignalFunc(cx, []gitPRTarget(nil), slices.Equal),
		selectedTarget:    core.NewSignal(cx, ""),
		stateFilter:       core.NewSignal(cx, "open"),
		search:            core.NewSignal(cx, ""),
		viewer:            core.NewSignal(cx, workspace.GitHubViewer{}),
		signedIn:          core.NewSignal(cx, false),
		pulls:             core.NewSignalFunc(cx, []workspace.GitHubPullRequestSummary(nil), slices.Equal),
		selectedNumber:    core.NewSignal(cx, 0),
		detail:            core.NewSignal(cx, (*workspace.GitHubPullRequestDetail)(nil)),
		selectedFile:      core.NewSignal(cx, ""),
		viewedFiles:       core.NewSignalFunc(cx, map[string]bool{}, maps.Equal),
		repoReadOnly:      core.NewSignal(cx, false),
		loadingList:       core.NewSignal(cx, false),
		loadingDetail:     core.NewSignal(cx, false),
		mutating:          core.NewSignal(cx, false),
		errorMessage:      core.NewSignal(cx, ""),
		statusMessage:     core.NewSignal(cx, ""),
		refreshSeq:        core.NewSignal(cx, uint64(0)),
		detailSeq:         core.NewSignal(cx, uint64(0)),
		accountDialogOpen: core.NewSignal(cx, false),
		reviewDialogOpen:  core.NewSignal(cx, false),
		pendingAction:     core.NewSignal(cx, (*gitPRConfirmAction)(nil)),
		replyDrafts:       core.NewSignalFunc(cx, map[string]string{}, maps.Equal),
		newCommentLine:    core.NewSignal(cx, ""),
		newCommentBody:    core.NewSignal(cx, ""),
	}
}

func (w *workbench) gitPullRequestsActions() actionCatalog {
	return actionCatalog{
		{
			id:       gitPullRequestsID,
			label:    locales.Messages.GitPullRequestsAction,
			menu:     locales.Messages.Git,
			keywords: []string{"github", "pull requests", "pr", "review", "checkout"},
			reason:   w.gitAnyRepositoryRequired,
			run: func() {
				tree := w.project.Get()
				w.showGitTab(tree, gitTab{kind: gitPullRequestsTab})
			},
		},
	}
}

func (s *gitPRSession) activeTarget() (gitPRTarget, bool) {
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

func (s *gitPRSession) effectiveReadOnly(w *workbench) bool {
	if w.githubPRAccount.Get().ReadOnly {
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

func (s *gitPRSession) triggerRefresh() {
	s.refreshSeq.Update(func(n uint64) uint64 { return n + 1 })
	s.detailSeq.Update(func(n uint64) uint64 { return n + 1 })
}

func loadGitHubPRTokenFromSecrets(secrets core.Secrets, fallbackToken, host string) (string, error) {
	token, found, err := secrets.Get(githubPRSecretAccount(host))
	if errors.Is(err, core.ErrSecretsUnavailable) {
		if fallbackToken != "" {
			return fallbackToken, nil
		}
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if found && strings.TrimSpace(token) != "" {
		return strings.TrimSpace(token), nil
	}
	return fallbackToken, nil
}

func (w *workbench) loadGitHubPRToken(s *gitPRSession, host string) (string, error) {
	return loadGitHubPRTokenFromSecrets(w.cx.Secrets(), s.fallbackToken, host)
}

func (w *workbench) recordGitCredentialHost(host string) {
	host = normalizeGitHubHost(host)
	if host == "" || w.gitCredentialHosts == nil {
		return
	}
	_ = w.gitCredentialHosts.Update(func(old []string) []string {
		if slices.Contains(old, host) {
			return old
		}
		next := append(slices.Clone(old), host)
		slices.Sort(next)
		return next
	})
}

func (w *workbench) removeGitCredentialHost(host string) {
	host = strings.TrimSpace(host)
	if host == "" || w.gitCredentialHosts == nil {
		return
	}
	_ = w.gitCredentialHosts.Update(func(old []string) []string {
		return slices.DeleteFunc(slices.Clone(old), func(h string) bool { return h == host })
	})
}

func (w *workbench) saveGitHubPRToken(s *gitPRSession, host, token string) error {
	token = strings.TrimSpace(token)
	s.fallbackToken = token
	normHost := normalizeGitHubHost(host)
	if token == "" {
		err := w.cx.Secrets().Delete(githubPRSecretAccount(host))
		w.removeGitCredentialHost(normHost)
		if errors.Is(err, core.ErrSecretsUnavailable) {
			return nil
		}
		return err
	}
	err := w.cx.Secrets().Set(githubPRSecretAccount(host), token)
	if err == nil {
		w.recordGitCredentialHost(normHost)
	}
	if errors.Is(err, core.ErrSecretsUnavailable) {
		return nil
	}
	return err
}

func (w *workbench) saveGitHubPRTokenAsync(s *gitPRSession, host, token string, done func(error)) {
	token = strings.TrimSpace(token)
	normHost := normalizeGitHubHost(host)
	account := githubPRSecretAccount(host)
	secrets := w.cx.Secrets()
	cx := w.cx
	go func() {
		var err error
		if token == "" {
			err = secrets.Delete(account)
		} else {
			err = secrets.Set(account, token)
		}
		cx.Post(func() {
			if cx.Disposed() || w.disposed {
				return
			}
			if errors.Is(err, core.ErrSecretsUnavailable) {
				err = nil
			}
			if err == nil {
				s.fallbackToken = token
				if token == "" {
					w.removeGitCredentialHost(normHost)
				} else {
					w.recordGitCredentialHost(normHost)
				}
			}
			if done != nil {
				done(err)
			}
		})
	}()
}

func newGitHubPRClientWithSecrets(secrets core.Secrets, fallbackToken string, httpClient *http.Client, prefs githubPRAccountPrefs) (*workspace.GitHubPRClient, bool, error) {
	host := normalizeGitHubHost(prefs.Host)
	token, err := loadGitHubPRTokenFromSecrets(secrets, fallbackToken, host)
	if err != nil {
		return nil, false, err
	}
	if token == "" {
		return nil, false, nil
	}
	client, err := workspace.NewGitHubPRClient(workspace.GitHubPRClientConfig{
		Host:       host,
		APIBaseURL: prefs.APIBaseURL,
		Token:      token,
		ReadOnly:   prefs.ReadOnly,
		HTTPClient: httpClient,
	})
	if err != nil {
		return nil, false, err
	}
	return client, true, nil
}

func (w *workbench) newGitHubPRClient(s *gitPRSession, prefs githubPRAccountPrefs) (*workspace.GitHubPRClient, bool, error) {
	return newGitHubPRClientWithSecrets(w.cx.Secrets(), s.fallbackToken, w.proxyHTTPClient(20*time.Second), prefs)
}

func (w *workbench) githubPRErrorText(err error) string {
	tr := locales.For(w.cx)
	switch {
	case err == nil:
		return ""
	case errors.Is(err, workspace.ErrGitHubReadOnly):
		return tr.GitPRReadOnlyNotice()
	case errors.Is(err, workspace.ErrGitHubUnauthorized):
		return err.Error()
	case errors.Is(err, workspace.ErrGitHubForbidden):
		return err.Error()
	case errors.Is(err, workspace.ErrGitHubRejected):
		return err.Error()
	default:
		return err.Error()
	}
}

func (w *workbench) watchGitPRTargets(cx *core.Scope, tree *projectTree, s *gitPRSession) {
	cx.Effect(func() {
		roots := gitEffectiveRoots(tree)
		tree.git.refresh.Get()
		s.refreshSeq.Get()
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			var found []gitPRTarget
			for _, root := range roots {
				folder, err := tree.root.GitRootFolder(root.Relative)
				if err != nil {
					continue
				}
				remotes, err := folder.GitHubRemotes(ctx)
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
				s.targets.Set(found)
				if len(found) > 0 {
					cur := s.selectedTarget.Get()
					if !slices.ContainsFunc(found, func(t gitPRTarget) bool { return t.key() == cur }) {
						s.selectedTarget.Set(found[0].key())
					}
				}
			})
		}()
	})
}

func (w *workbench) watchGitPRList(cx *core.Scope, tree *projectTree, s *gitPRSession) {
	cx.Effect(func() {
		prefs := w.githubPRAccount.Get()
		target, hasTarget := s.activeTarget()
		state := s.stateFilter.Get()
		s.refreshSeq.Get()
		if !hasTarget {
			s.pulls.Set(nil)
			s.detail.Set(nil)
			s.selectedNumber.Set(0)
			return
		}
		secrets := w.cx.Secrets()
		fallback := s.fallbackToken
		httpClient := w.proxyHTTPClient(20 * time.Second)
		s.loadingList.Set(true)
		s.errorMessage.Set("")
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			client, ok, clientErr := newGitHubPRClientWithSecrets(secrets, fallback, httpClient, prefs)
			if clientErr != nil || !ok {
				cx.Post(func() {
					if ctx.Err() != nil || w.project.Get() != tree {
						return
					}
					s.loadingList.Set(false)
					s.signedIn.Set(false)
					if clientErr != nil {
						s.errorMessage.Set(w.githubPRErrorText(clientErr))
						return
					}
					s.viewer.Set(workspace.GitHubViewer{})
					s.pulls.Set(nil)
					s.detail.Set(nil)
					s.selectedNumber.Set(0)
				})
				return
			}
			viewer, vErr := client.Viewer(ctx)
			var pulls []workspace.GitHubPullRequestSummary
			var readOnly bool
			var lErr error
			if vErr == nil {
				pulls, _, readOnly, lErr = client.ListPullRequests(ctx, target.Repo, state)
			}
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree {
					return
				}
				s.signedIn.Set(true)
				s.loadingList.Set(false)
				if vErr != nil {
					s.errorMessage.Set(w.githubPRErrorText(vErr))
					return
				}
				s.viewer.Set(viewer)
				if viewer.Login != "" && prefs.Login != viewer.Login {
					updated := prefs
					updated.Login = viewer.Login
					w.storeSetting(w.githubPRAccount.Set(updated))
				}
				if lErr != nil {
					s.errorMessage.Set(w.githubPRErrorText(lErr))
					return
				}
				s.repoReadOnly.Set(readOnly || viewer.ReadOnly)
				s.pulls.Set(pulls)
				cur := s.selectedNumber.Get()
				if len(pulls) == 0 {
					s.selectedNumber.Set(0)
					s.detail.Set(nil)
				} else if !slices.ContainsFunc(pulls, func(p workspace.GitHubPullRequestSummary) bool { return p.Number == cur }) {
					s.selectedNumber.Set(pulls[0].Number)
				}
			})
		}()
	})
}

func (w *workbench) watchGitPRDetail(cx *core.Scope, tree *projectTree, s *gitPRSession) {
	cx.Effect(func() {
		prefs := w.githubPRAccount.Get()
		target, hasTarget := s.activeTarget()
		number := s.selectedNumber.Get()
		s.detailSeq.Get()
		if !hasTarget || number <= 0 {
			s.detail.Set(nil)
			s.selectedFile.Set("")
			return
		}
		secrets := w.cx.Secrets()
		fallback := s.fallbackToken
		httpClient := w.proxyHTTPClient(20 * time.Second)
		s.loadingDetail.Set(true)
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		go func() {
			client, ok, clientErr := newGitHubPRClientWithSecrets(secrets, fallback, httpClient, prefs)
			if clientErr != nil || !ok {
				cx.Post(func() {
					if ctx.Err() != nil || w.project.Get() != tree || s.selectedNumber.Get() != number {
						return
					}
					s.loadingDetail.Set(false)
				})
				return
			}
			detail, dErr := client.GetPullRequest(ctx, target.Repo, number)
			cx.Post(func() {
				if ctx.Err() != nil || w.project.Get() != tree || s.selectedNumber.Get() != number {
					return
				}
				s.loadingDetail.Set(false)
				if dErr != nil {
					s.errorMessage.Set(w.githubPRErrorText(dErr))
					return
				}
				s.detail.Set(&detail)
				s.repoReadOnly.Set(detail.ReadOnly)
				// Sync summary back into the PR list so review decision & unresolved counts refresh.
				s.pulls.Update(func(items []workspace.GitHubPullRequestSummary) []workspace.GitHubPullRequestSummary {
					next := slices.Clone(items)
					for i := range next {
						if next[i].Number == detail.Summary.Number {
							next[i] = detail.Summary
							break
						}
					}
					return next
				})
				curFile := s.selectedFile.Get()
				if len(detail.Files) == 0 {
					s.selectedFile.Set("")
				} else if !slices.ContainsFunc(detail.Files, func(f workspace.GitHubPullRequestFile) bool { return f.Filename == curFile }) {
					w.selectPRFile(s, detail.Summary.Number, detail.Files[0].Filename)
				}
			})
		}()
	})
}

func prViewedFileKey(number int, filename string) string {
	return strconv.Itoa(number) + ":" + filename
}

func (w *workbench) selectPRFile(s *gitPRSession, number int, filename string) {
	s.selectedFile.Set(filename)
	if filename != "" && number > 0 && w.githubReviewPreferences.Get().AutoMarkViewed {
		key := prViewedFileKey(number, filename)
		s.viewedFiles.Update(func(prev map[string]bool) map[string]bool {
			if prev[key] {
				return prev
			}
			next := maps.Clone(prev)
			if next == nil {
				next = map[string]bool{}
			}
			next[key] = true
			return next
		})
	}
}

func (w *workbench) togglePRFileViewed(s *gitPRSession, number int, filename string, viewed bool) {
	key := prViewedFileKey(number, filename)
	s.viewedFiles.Update(func(prev map[string]bool) map[string]bool {
		next := maps.Clone(prev)
		if next == nil {
			next = map[string]bool{}
		}
		if viewed {
			next[key] = true
		} else {
			delete(next, key)
		}
		return next
	})
}

func defaultPRLocalBranch(number int, headRef string) string {
	clean := strings.TrimSpace(headRef)
	if clean == "" {
		return fmt.Sprintf("pr/%d", number)
	}
	var b strings.Builder
	for _, r := range clean {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		case r == '/':
			b.WriteRune('-')
		}
	}
	suffix := strings.Trim(b.String(), "-.")
	if suffix == "" {
		return fmt.Sprintf("pr/%d", number)
	}
	return fmt.Sprintf("pr/%d-%s", number, suffix)
}

func (w *workbench) requestPRCheckout(tree *projectTree, s *gitPRSession) {
	if s.effectiveReadOnly(w) || !tree.trusted.Get() || s.mutating.Get() || tree.git.busy.Get() {
		return
	}
	detail := s.detail.Get()
	target, ok := s.activeTarget()
	if detail == nil || !ok {
		return
	}
	tr := locales.For(w.cx)
	number := detail.Summary.Number
	headRef := detail.Summary.HeadRef
	localBranch := defaultPRLocalBranch(number, headRef)
	s.pendingAction.Set(&gitPRConfirmAction{
		title:         tr.GitPRCheckoutTitle(strconv.Itoa(number)),
		prompt:        tr.GitPRCheckoutPrompt(strconv.Itoa(number), headRef, localBranch),
		confirmLabel:  tr.GitPRCheckout(),
		declineNotice: tr.GitPRCheckoutDeclined(),
		run: func() {
			w.executePRCheckout(tree, s, target, number, headRef, localBranch)
		},
	})
}

func (w *workbench) executePRCheckout(tree *projectTree, s *gitPRSession, target gitPRTarget, number int, headRef, localBranch string) {
	if s.effectiveReadOnly(w) || !tree.trusted.Get() || s.mutating.Get() || tree.git.busy.Get() {
		return
	}
	tr := locales.For(w.cx)
	s.errorMessage.Set("")
	s.statusMessage.Set("")
	s.mutating.Set(true)
	var result workspace.GitPRCheckoutResult
	w.gitMutation(tree, func(ctx context.Context) error {
		folder, err := tree.root.GitRootFolder(target.RootRelative)
		if err != nil {
			return err
		}
		result, err = folder.GitCheckoutPullRequest(ctx, workspace.GitPRCheckoutOptions{
			Remote:      target.Repo.RemoteName,
			Number:      number,
			HeadRef:     headRef,
			LocalBranch: localBranch,
		})
		return err
	}, func(err error) {
		s.mutating.Set(false)
		w.syncProject(tree)
		if err != nil {
			s.errorMessage.Set(w.gitError(err))
			return
		}
		msg := tr.GitPRCheckedOut(strconv.Itoa(number), result.Branch)
		s.statusMessage.Set(msg)
		w.notify(tree, icons.Info, msg, "")
	})
}

func (w *workbench) requestPRNewComment(tree *projectTree, s *gitPRSession) {
	if s.effectiveReadOnly(w) || s.mutating.Get() {
		return
	}
	detail := s.detail.Get()
	target, ok := s.activeTarget()
	file := s.selectedFile.Get()
	body := strings.TrimSpace(s.newCommentBody.Get())
	line, err := strconv.Atoi(strings.TrimSpace(s.newCommentLine.Get()))
	if detail == nil || !ok || file == "" || body == "" || err != nil || line <= 0 {
		return
	}
	tr := locales.For(w.cx)
	number := detail.Summary.Number
	commitID := detail.Summary.HeadSHA
	s.pendingAction.Set(&gitPRConfirmAction{
		title:         tr.GitPRConfirmWriteTitle(),
		prompt:        tr.GitPRConfirmCommentPrompt(file, strconv.Itoa(line)),
		confirmLabel:  tr.GitPRConfirmWriteAction(),
		declineNotice: tr.GitPRWriteDeclined(),
		run: func() {
			w.runGitHubPRMutation(tree, s, func(ctx context.Context, client *workspace.GitHubPRClient) error {
				_, err := client.CreateFileComment(ctx, target.Repo, number, workspace.GitHubFileCommentInput{
					Path:     file,
					Line:     line,
					Side:     "RIGHT",
					Body:     body,
					CommitID: commitID,
				})
				return err
			}, func() {
				s.newCommentBody.Set("")
				s.detailSeq.Update(func(n uint64) uint64 { return n + 1 })
			})
		},
	})
}

func (w *workbench) requestPRReply(tree *projectTree, s *gitPRSession, thread workspace.GitHubReviewThread) {
	if s.effectiveReadOnly(w) || s.mutating.Get() {
		return
	}
	detail := s.detail.Get()
	target, ok := s.activeTarget()
	body := strings.TrimSpace(s.replyDrafts.Get()[thread.ID])
	if detail == nil || !ok || body == "" {
		return
	}
	var rootCommentID int64
	if len(thread.Comments) > 0 {
		rootCommentID = thread.Comments[0].DatabaseID
	}
	tr := locales.For(w.cx)
	number := detail.Summary.Number
	s.pendingAction.Set(&gitPRConfirmAction{
		title:         tr.GitPRConfirmWriteTitle(),
		prompt:        tr.GitPRConfirmReplyPrompt(thread.Path, strconv.Itoa(thread.Line)),
		confirmLabel:  tr.GitPRConfirmWriteAction(),
		declineNotice: tr.GitPRWriteDeclined(),
		run: func() {
			w.runGitHubPRMutation(tree, s, func(ctx context.Context, client *workspace.GitHubPRClient) error {
				_, err := client.ReplyToReviewThread(ctx, target.Repo, number, thread.ID, rootCommentID, body)
				return err
			}, func() {
				s.replyDrafts.Update(func(prev map[string]string) map[string]string {
					next := maps.Clone(prev)
					delete(next, thread.ID)
					return next
				})
				s.detailSeq.Update(func(n uint64) uint64 { return n + 1 })
			})
		},
	})
}

func (w *workbench) requestPRToggleResolve(tree *projectTree, s *gitPRSession, thread workspace.GitHubReviewThread) {
	if s.effectiveReadOnly(w) || s.mutating.Get() {
		return
	}
	resolve := !thread.IsResolved
	if resolve && !thread.ViewerCanResolve {
		return
	}
	if !resolve && !thread.ViewerCanUnresolve {
		return
	}
	tr := locales.For(w.cx)
	prompt := tr.GitPRConfirmResolvePrompt(thread.Path, strconv.Itoa(thread.Line))
	confirmLabel := tr.GitPRResolve()
	if !resolve {
		prompt = tr.GitPRConfirmUnresolvePrompt(thread.Path, strconv.Itoa(thread.Line))
		confirmLabel = tr.GitPRUnresolve()
	}
	s.pendingAction.Set(&gitPRConfirmAction{
		title:         tr.GitPRConfirmWriteTitle(),
		prompt:        prompt,
		confirmLabel:  confirmLabel,
		declineNotice: tr.GitPRWriteDeclined(),
		run: func() {
			w.runGitHubPRMutation(tree, s, func(ctx context.Context, client *workspace.GitHubPRClient) error {
				_, err := client.SetReviewThreadResolved(ctx, thread.ID, resolve)
				return err
			}, func() {
				s.detailSeq.Update(func(n uint64) uint64 { return n + 1 })
			})
		},
	})
}

func (w *workbench) executePRSubmitReview(tree *projectTree, s *gitPRSession, event workspace.GitHubReviewEvent, body string, onSuccess func()) {
	if s.effectiveReadOnly(w) || s.mutating.Get() {
		return
	}
	detail := s.detail.Get()
	target, ok := s.activeTarget()
	if detail == nil || !ok {
		return
	}
	tr := locales.For(w.cx)
	number := detail.Summary.Number
	w.runGitHubPRMutation(tree, s, func(ctx context.Context, client *workspace.GitHubPRClient) error {
		_, err := client.SubmitReview(ctx, target.Repo, number, event, body)
		return err
	}, func() {
		if onSuccess != nil {
			onSuccess()
		}
		msg := tr.GitPRReviewSubmitted(strconv.Itoa(number))
		s.statusMessage.Set(msg)
		w.notify(tree, icons.Info, msg, "")
		s.triggerRefresh()
	})
}

func (w *workbench) runGitHubPRMutation(tree *projectTree, s *gitPRSession, fn func(context.Context, *workspace.GitHubPRClient) error, onSuccess func()) {
	if s.effectiveReadOnly(w) || s.mutating.Get() {
		return
	}
	prefs := w.githubPRAccount.Get()
	secrets := w.cx.Secrets()
	fallback := s.fallbackToken
	httpClient := w.proxyHTTPClient(20 * time.Second)
	s.errorMessage.Set("")
	s.statusMessage.Set("")
	s.mutating.Set(true)
	ctx := tree.ctx
	go func() {
		client, ok, clientErr := newGitHubPRClientWithSecrets(secrets, fallback, httpClient, prefs)
		if clientErr != nil || !ok {
			w.cx.Post(func() {
				if w.project.Get() != tree {
					return
				}
				s.mutating.Set(false)
				if clientErr != nil {
					s.errorMessage.Set(w.githubPRErrorText(clientErr))
					return
				}
				s.errorMessage.Set(locales.GitPRNotSignedIn(w.cx))
			})
			return
		}
		mutErr := fn(ctx, client)
		w.cx.Post(func() {
			if w.project.Get() != tree {
				return
			}
			s.mutating.Set(false)
			if mutErr != nil {
				s.errorMessage.Set(w.githubPRErrorText(mutErr))
				return
			}
			if onSuccess != nil {
				onSuccess()
			}
		})
	}()
}
