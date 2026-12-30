package workbench

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type wbMockPRServer struct {
	mu            sync.Mutex
	token         string
	allowWrite    bool
	reject403     bool
	mutationCount int
	threads       []wbMockThread
	reviews       []wbMockReview
}

type wbMockComment struct {
	ID         string
	DatabaseID int64
	Author     string
	Body       string
	Path       string
	Line       int
}

type wbMockThread struct {
	ID         string
	Path       string
	Line       int
	IsResolved bool
	ResolvedBy string
	Comments   []wbMockComment
}

type wbMockReview struct {
	ID     int64
	Author string
	State  string
	Body   string
}

func startMockGitHubPRServer(t *testing.T, token string, allowWrite bool) (*httptest.Server, *wbMockPRServer) {
	t.Helper()
	state := &wbMockPRServer{
		token:      token,
		allowWrite: allowWrite,
		threads: []wbMockThread{
			{
				ID:   "PRRT_thread1",
				Path: "auth.go",
				Line: 3,
				Comments: []wbMockComment{
					{ID: "PRRC_1", DatabaseID: 101, Author: "reviewer", Body: "Please validate empty tokens.", Path: "auth.go", Line: 3},
				},
			},
		},
		reviews: []wbMockReview{
			{ID: 501, Author: "reviewer", State: "COMMENTED", Body: "Initial pass"},
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state.mu.Lock()
		defer state.mu.Unlock()
		if got := r.Header.Get("Authorization"); got != "Bearer "+state.token {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "Bad credentials"})
			return
		}
		if r.Method != http.MethodGet && !(r.Method == http.MethodPost && r.URL.Path == "/graphql") {
			state.mutationCount++
			if state.reject403 {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]string{"message": "Resource not accessible by integration"})
				return
			}
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"login": "alice", "name": "Alice Dev"})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"permissions": map[string]bool{
					"pull":   true,
					"triage": state.allowWrite,
					"push":   state.allowWrite,
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/pulls":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"number": 42,
					"title":  "Add token validation",
					"state":  "open",
					"user":   map[string]string{"login": "bob"},
					"base":   map[string]string{"ref": "main", "sha": "aaa111"},
					"head":   map[string]string{"ref": "feature/auth", "sha": "bbb222"},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/pulls/42":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number":          42,
				"title":           "Add token validation",
				"body":            "Validates tokens safely.",
				"state":           "open",
				"mergeable_state": "clean",
				"user":            map[string]string{"login": "bob"},
				"base":            map[string]string{"ref": "main", "sha": "aaa111"},
				"head":            map[string]string{"ref": "feature/auth", "sha": "bbb222"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/pulls/42/files":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"filename":  "auth.go",
					"status":    "modified",
					"additions": 3,
					"deletions": 1,
					"changes":   4,
					"patch":     "@@ -1,3 +1,5 @@\n package app\n-// main\n+// pr 42\n+func Validate(t string) bool { return t != \"\" }",
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/pulls/42/reviews":
			out := make([]map[string]any, 0, len(state.reviews))
			for _, rv := range state.reviews {
				out = append(out, map[string]any{
					"id": rv.ID, "user": map[string]string{"login": rv.Author}, "state": rv.State, "body": rv.Body,
				})
			}
			_ = json.NewEncoder(w).Encode(out)
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/pulls/42/comments":
			var req struct {
				Body string `json:"body"`
				Path string `json:"path"`
				Line int    `json:"line"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			id := int64(200 + len(state.threads))
			state.threads = append(state.threads, wbMockThread{
				ID:   "PRRT_thread2",
				Path: req.Path,
				Line: req.Line,
				Comments: []wbMockComment{
					{ID: "PRRC_new", DatabaseID: id, Author: "alice", Body: req.Body, Path: req.Path, Line: req.Line},
				},
			})
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": id, "node_id": "PRRC_new", "path": req.Path, "line": req.Line, "body": req.Body,
				"user": map[string]string{"login": "alice"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/pulls/42/comments/101/replies":
			var req struct {
				Body string `json:"body"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			reply := wbMockComment{ID: "PRRC_reply1", DatabaseID: 102, Author: "alice", Body: req.Body, Path: "auth.go", Line: 3}
			state.threads[0].Comments = append(state.threads[0].Comments, reply)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": reply.DatabaseID, "node_id": reply.ID, "path": reply.Path, "line": reply.Line, "body": reply.Body,
				"user": map[string]string{"login": reply.Author},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/pulls/42/reviews":
			var req struct {
				Event string `json:"event"`
				Body  string `json:"body"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			st := "COMMENTED"
			switch req.Event {
			case "APPROVE":
				st = "APPROVED"
			case "REQUEST_CHANGES":
				st = "CHANGES_REQUESTED"
			}
			rv := wbMockReview{ID: int64(502 + len(state.reviews)), Author: "alice", State: st, Body: req.Body}
			state.reviews = append(state.reviews, rv)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": rv.ID, "user": map[string]string{"login": rv.Author}, "state": rv.State, "body": rv.Body,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/graphql":
			var req struct {
				Query     string         `json:"query"`
				Variables map[string]any `json:"variables"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if strings.Contains(req.Query, "resolveReviewThread") && !strings.Contains(req.Query, "unresolveReviewThread") {
				state.mutationCount++
				if state.reject403 {
					w.WriteHeader(http.StatusForbidden)
					_ = json.NewEncoder(w).Encode(map[string]string{"message": "Forbidden"})
					return
				}
				tid, _ := req.Variables["threadId"].(string)
				for i := range state.threads {
					if state.threads[i].ID == tid {
						state.threads[i].IsResolved = true
						state.threads[i].ResolvedBy = "alice"
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{"resolveReviewThread": map[string]any{"thread": map[string]any{"id": tid, "isResolved": true}}},
				})
				return
			}
			if strings.Contains(req.Query, "unresolveReviewThread") {
				state.mutationCount++
				tid, _ := req.Variables["threadId"].(string)
				for i := range state.threads {
					if state.threads[i].ID == tid {
						state.threads[i].IsResolved = false
						state.threads[i].ResolvedBy = ""
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{"unresolveReviewThread": map[string]any{"thread": map[string]any{"id": tid, "isResolved": false}}},
				})
				return
			}
			nodes := make([]map[string]any, 0, len(state.threads))
			for _, th := range state.threads {
				cmNodes := make([]map[string]any, 0, len(th.Comments))
				for _, cm := range th.Comments {
					cmNodes = append(cmNodes, map[string]any{
						"id": cm.ID, "databaseId": cm.DatabaseID, "body": cm.Body, "path": cm.Path,
						"line": cm.Line, "author": map[string]string{"login": cm.Author},
					})
				}
				var resolvedBy any
				if th.ResolvedBy != "" {
					resolvedBy = map[string]string{"login": th.ResolvedBy}
				}
				nodes = append(nodes, map[string]any{
					"id": th.ID, "path": th.Path, "line": th.Line, "diffSide": "RIGHT",
					"isResolved": th.IsResolved, "resolvedBy": resolvedBy,
					"viewerCanResolve": state.allowWrite, "viewerCanUnresolve": state.allowWrite,
					"comments": map[string]any{"nodes": cmNodes},
				})
			}
			decision := ""
			for _, rv := range state.reviews {
				if rv.State == "APPROVED" || rv.State == "CHANGES_REQUESTED" {
					decision = rv.State
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"repository": map[string]any{
						"pullRequest": map[string]any{
							"reviewDecision": decision,
							"reviewThreads":  map[string]any{"nodes": nodes},
						},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, state
}

func setupGitHubPRRepoFixture(t *testing.T) (localDir string, prCommit string) {
	t.Helper()
	bare := t.TempDir()
	execGit(t, bare, "init", "--bare", "-b", "main")

	seed := t.TempDir()
	initGitFixture(t, seed)
	writeSearchFixture(t, seed, "auth.go", "package app\n// main\n")
	execGit(t, seed, "add", "auth.go")
	execGit(t, seed, "commit", "-qm", "Initial main")
	execGit(t, seed, "remote", "add", "origin", bare)
	execGit(t, seed, "push", "-q", "origin", "main")

	execGit(t, seed, "switch", "-qc", "feature/auth")
	writeSearchFixture(t, seed, "auth.go", "package app\n// pr 42\nfunc Validate(t string) bool { return t != \"\" }\n")
	execGit(t, seed, "commit", "-qam", "PR 42 change")
	prCommit = strings.TrimSpace(execGit(t, seed, "rev-parse", "HEAD"))
	execGit(t, seed, "push", "-q", "origin", "HEAD:refs/pull/42/head")

	localDir = t.TempDir()
	execGit(t, localDir, "clone", "-q", bare, localDir)
	execGit(t, localDir, "config", "user.name", "Test User")
	execGit(t, localDir, "config", "user.email", "test@example.com")
	// Configure a GitHub-style remote URL alongside a fetch-reachable URL via insteadOf,
	// so ParseGitHubRemote recognizes acme/app while git fetch hits the local bare repo.
	execGit(t, localDir, "remote", "set-url", "origin", "https://github.com/acme/app.git")
	execGit(t, localDir, "config", "url."+bare+".insteadOf", "https://github.com/acme/app.git")
	return localDir, prCommit
}

func startGitHubPRWorkbench(t *testing.T, root, apiBase, token string, readOnly, autoMarkViewed bool) *nsgotest.App {
	t.Helper()
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		w.storeSetting(w.githubPRAccount.Set(githubPRAccountPrefs{
			Host:       "github.com",
			APIBaseURL: apiBase,
			ReadOnly:   readOnly,
		}))
		w.storeSetting(w.githubReviewPreferences.Set(githubReviewPreferences{
			AutoMarkViewed: autoMarkViewed,
		}))
		openTrustedFixture(t, w, root)
		return w.view()
	},
		nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}),
		nsgotest.Size(1200, 760),
		nsgotest.Secrets(map[string]string{githubPRSecretAccount("github.com"): token}),
	)
	app.WaitFor("id:git.head", uiWait)
	return app
}

func waitTextEquals(t *testing.T, app *nsgotest.App, selector, want string) {
	t.Helper()
	app.WaitUntil(uiWait, func() bool {
		return app.Exists(selector) && strings.Contains(app.Find(selector).Text, want)
	})
}

func TestGitHubPullRequestsCheckoutReviewCommentsAndRefresh(t *testing.T) {
	const token = "ghp_fixture_secret_write_token"
	srv, mock := startMockGitHubPRServer(t, token, true)
	localDir, prCommit := setupGitHubPRRepoFixture(t)

	app := startGitHubPRWorkbench(t, localDir, srv.URL, token, false, true)
	app.ChooseMenu("Git", "GitHub", "View Pull Requests")
	waitTextEquals(t, app, "id:git-pr.detail-title", "#42 Add token validation")
	waitTextEquals(t, app, "id:git-pr.viewer", "@alice")
	waitTextEquals(t, app, "id:git-pr.thread.PRRT_thread1.state", "Unresolved")
	// AutoMarkViewed preference marks the automatically opened file viewed.
	if !app.Find("id:git-pr.file-viewed.auth_go").Props.Checked {
		t.Fatal("AutoMarkViewed did not mark opened PR file as viewed")
	}

	// 1. Declined write actions: checkout, resolve thread, and submit review all cancel cleanly with 0 mutations.
	app.Press("id:git-pr.checkout")
	app.WaitFor("id:git-pr.confirm-dialog", uiWait)
	app.Press("id:git-pr.confirm.cancel")
	app.WaitForGone("id:git-pr.confirm-dialog", uiWait)
	app.WaitFor("id:git-pr.status >> text:Checkout cancelled. Repository state was not modified.", uiWait)
	if branch := strings.TrimSpace(execGit(t, localDir, "rev-parse", "--abbrev-ref", "HEAD")); branch != "main" {
		t.Fatalf("declined checkout changed branch to %q", branch)
	}

	app.ScrollIntoView("id:git-pr.thread.PRRT_thread1.toggle-resolve")
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:git-pr.thread.PRRT_thread1.toggle-resolve").Props.Disabled })
	app.Press("id:git-pr.thread.PRRT_thread1.toggle-resolve")
	app.WaitFor("id:git-pr.confirm-dialog", uiWait)
	app.Press("id:git-pr.confirm.cancel")
	app.WaitForGone("id:git-pr.confirm-dialog", uiWait)
	app.WaitFor("id:git-pr.status >> text:Action cancelled. No changes were sent to GitHub.", uiWait)

	app.Press("id:git-pr.submit-review")
	app.WaitFor("id:git-pr.review-dialog", uiWait)
	app.Press("id:git-pr.review.approve")
	app.Press("id:git-pr.review.cancel")
	app.WaitForGone("id:git-pr.review-dialog", uiWait)
	app.WaitFor("id:git-pr.status >> text:Review submission cancelled.", uiWait)

	mock.mu.Lock()
	declinedMutations := mock.mutationCount
	mock.mu.Unlock()
	if declinedMutations != 0 {
		t.Fatalf("declined write actions sent %d mutations, want 0", declinedMutations)
	}

	// 2. Confirmed PR checkout updates local repository to PR branch and commit.
	app.Press("id:git-pr.checkout")
	app.WaitFor("id:git-pr.confirm-dialog", uiWait)
	app.Press("id:git-pr.confirm.apply")
	app.WaitForGone("id:git-pr.confirm-dialog", uiWait)
	app.WaitFor("id:git-pr.status >> text:Checked out PR #42 on branch pr/42-feature-auth", uiWait)
	if app.Exists("id:notifications.dismiss") {
		app.Press("id:notifications.dismiss")
		app.WaitForGone("id:notifications.balloon", uiWait)
	}
	if branch := strings.TrimSpace(execGit(t, localDir, "rev-parse", "--abbrev-ref", "HEAD")); branch != "pr/42-feature-auth" {
		t.Fatalf("checked out branch = %q, want pr/42-feature-auth", branch)
	}
	if head := strings.TrimSpace(execGit(t, localDir, "rev-parse", "HEAD")); head != prCommit {
		t.Fatalf("checked out HEAD = %q, want %q", head, prCommit)
	}
	data, err := os.ReadFile(filepath.Join(localDir, "auth.go"))
	if err != nil || !strings.Contains(string(data), "// pr 42") {
		t.Fatalf("checked out file content = %q, err=%v", string(data), err)
	}

	// 3. Reply to review thread, resolve thread, add new file comment, submit review, and verify refreshed state.
	app.ScrollIntoView("id:git-pr.thread.PRRT_thread1.reply-input")
	app.Type("id:git-pr.thread.PRRT_thread1.reply-input", "Fixed in latest commit.")
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:git-pr.thread.PRRT_thread1.reply-send").Props.Disabled })
	app.Press("id:git-pr.thread.PRRT_thread1.reply-send")
	app.WaitFor("id:git-pr.confirm-dialog", uiWait)
	app.Press("id:git-pr.confirm.apply")
	app.WaitForGone("id:git-pr.confirm-dialog", uiWait)
	app.WaitFor("id:git-pr.thread.PRRT_thread1 >> text:Fixed in latest commit.", uiWait)

	app.ScrollIntoView("id:git-pr.thread.PRRT_thread1.toggle-resolve")
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:git-pr.thread.PRRT_thread1.toggle-resolve").Props.Disabled })
	app.Press("id:git-pr.thread.PRRT_thread1.toggle-resolve")
	app.WaitFor("id:git-pr.confirm-dialog", uiWait)
	app.Press("id:git-pr.confirm.apply")
	app.WaitForGone("id:git-pr.confirm-dialog", uiWait)
	waitTextEquals(t, app, "id:git-pr.thread.PRRT_thread1.state", "Resolved")

	app.ScrollIntoView("id:git-pr.new-comment.line")
	app.Type("id:git-pr.new-comment.line", "4")
	app.Type("id:git-pr.new-comment.body", "Add unit test for empty token.")
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:git-pr.new-comment.submit").Props.Disabled })
	app.Press("id:git-pr.new-comment.submit")
	app.WaitFor("id:git-pr.confirm-dialog", uiWait)
	app.Press("id:git-pr.confirm.apply")
	app.WaitForGone("id:git-pr.confirm-dialog", uiWait)
	app.WaitFor("id:git-pr.thread.PRRT_thread2 >> text:Add unit test for empty token.", uiWait)

	app.Press("id:git-pr.submit-review")
	app.WaitFor("id:git-pr.review-dialog", uiWait)
	app.Press("id:git-pr.review.approve")
	app.Type("id:git-pr.review.body", "Ship it.")
	app.Press("id:git-pr.review.submit")
	app.WaitForGone("id:git-pr.review-dialog", uiWait)
	waitTextEquals(t, app, "id:git-pr.review-decision", "Approved")
	if app.Exists("id:notifications.dismiss") {
		app.Press("id:notifications.dismiss")
		app.WaitForGone("id:notifications.balloon", uiWait)
	}

	// 4. External remote update + manual Refresh pulls refreshed review state.
	mock.mu.Lock()
	mock.threads[0].IsResolved = false
	mock.reviews = append(mock.reviews, wbMockReview{ID: 999, Author: "lead", State: "CHANGES_REQUESTED", Body: "Need edge case"})
	mock.mu.Unlock()
	app.Press("id:git-pr.refresh")
	waitTextEquals(t, app, "id:git-pr.thread.PRRT_thread1.state", "Unresolved")
	waitTextEquals(t, app, "id:git-pr.review-decision", "Changes Requested")

	// 5. Server 403 rejection reports clean error without leaking token.
	mock.mu.Lock()
	mock.reject403 = true
	mock.mu.Unlock()
	app.ScrollIntoView("id:git-pr.thread.PRRT_thread1.toggle-resolve")
	app.WaitUntil(uiWait, func() bool { return !app.Find("id:git-pr.thread.PRRT_thread1.toggle-resolve").Props.Disabled })
	app.Press("id:git-pr.thread.PRRT_thread1.toggle-resolve")
	app.WaitFor("id:git-pr.confirm-dialog", uiWait)
	app.Press("id:git-pr.confirm.apply")
	app.WaitForGone("id:git-pr.confirm-dialog", uiWait)
	app.WaitFor("id:git-pr.error", uiWait)
	if errMsg := app.Find("id:git-pr.error").Text; strings.Contains(errMsg, token) {
		t.Fatalf("error banner leaked GitHub token: %q", errMsg)
	}
}

func TestGitHubPullRequestsReadOnlyAccess(t *testing.T) {
	const token = "ghp_fixture_readonly_token"
	srv, mock := startMockGitHubPRServer(t, token, false)
	localDir, _ := setupGitHubPRRepoFixture(t)

	app := startGitHubPRWorkbench(t, localDir, srv.URL, token, false, false)
	app.Press("id:git.toggle")
	app.WaitFor("id:git-pr.tab", uiWait)
	app.Press("id:git-pr.tab")

	waitTextEquals(t, app, "id:git-pr.detail-title", "#42 Add token validation")
	app.WaitFor("id:git-pr.thread.PRRT_thread1 >> text:Please validate empty tokens.", uiWait)
	waitTextEquals(t, app, "id:git-pr.thread.PRRT_thread1.state", "Unresolved")
	waitTextEquals(t, app, "id:git-pr.readonly-badge", "Read-only")
	app.WaitFor("id:git-pr.readonly-banner", uiWait)

	for _, id := range []string{
		"id:git-pr.checkout",
		"id:git-pr.submit-review",
		"id:git-pr.thread.PRRT_thread1.toggle-resolve",
		"id:git-pr.thread.PRRT_thread1.reply-send",
		"id:git-pr.new-comment.submit",
	} {
		if !app.Find(id).Props.Disabled {
			t.Errorf("control %s is enabled in read-only mode", id)
		}
	}
	mock.mu.Lock()
	mutations := mock.mutationCount
	mock.mu.Unlock()
	if mutations != 0 {
		t.Fatalf("read-only mode sent %d mutation requests, want 0", mutations)
	}
	if branch := strings.TrimSpace(execGit(t, localDir, "rev-parse", "--abbrev-ref", "HEAD")); branch != "main" {
		t.Fatalf("read-only mode changed Git branch to %q", branch)
	}
}
