package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestParseGitHubRemote(t *testing.T) {
	cases := []struct {
		raw   string
		ok    bool
		host  string
		owner string
		repo  string
	}{
		{"https://github.com/octocat/hello-world.git", true, "github.com", "octocat", "hello-world"},
		{"https://github.com/octocat/hello-world/", true, "github.com", "octocat", "hello-world"},
		{"git@github.com:octocat/hello-world.git", true, "github.com", "octocat", "hello-world"},
		{"ssh://git@github.example.com:2222/team/service.git", true, "github.example.com", "team", "service"},
		{"git@ghe.internal:core/nativeidea", true, "ghe.internal", "core", "nativeidea"},
		{"git@acme.ghe.com:team/app.git", true, "acme.ghe.com", "team", "app"},
		{"git@github.com@evil.com:org/repo.git", false, "", "", ""},
		{"http://user@github.com@untrusted.example/org/repo", false, "", "", ""},
		{"git@github.com :org/repo.git", false, "", "", ""},
		{"git@github.com/evil:org/repo.git", false, "", "", ""},
		{"git@github.com\\evil:org/repo.git", false, "", "", ""},
		{"/local/path/repo.git", false, "", "", ""},
		{"https://github.com/only-owner", false, "", "", ""},
		{"https://github.com/owner/repo/extra", false, "", "", ""},
		{"", false, "", "", ""},
	}
	for _, tc := range cases {
		got, ok := ParseGitHubRemote(tc.raw)
		if ok != tc.ok {
			t.Errorf("ParseGitHubRemote(%q) ok=%v, want %v (%+v)", tc.raw, ok, tc.ok, got)
			continue
		}
		if ok && (got.Host != tc.host || got.Owner != tc.owner || got.Repo != tc.repo) {
			t.Errorf("ParseGitHubRemote(%q) = %+v, want %s/%s/%s", tc.raw, got, tc.host, tc.owner, tc.repo)
		}
	}
}

func TestIsGitHubHostAndHasGitHubRemote(t *testing.T) {
	hostCases := []struct {
		host string
		want bool
	}{
		{"github.com", true},
		{"GITHUB.COM", true},
		{"github.com.", true},
		{"github.com:443", true},
		{"sub.github.com", true},
		{"ghe.com", true},
		{"acme.ghe.com", true},
		{"acme.ghe.com:443", true},
		{"acme.ghe.com.", true},
		// Spoofing and non-official domains must be rejected
		{"github.com.evil.com", false},
		{"foo.github.com.evil.com", false},
		{"github.evil.com", false},
		{"notgithub.com", false},
		{"mygithub.com", false},
		{"ghe.evil.com", false},
		{"github.corp.example", false},
		{"git.github.internal", false},
		{"ghe.internal", false},
		{"github.com:evil", false},
		{"github.com:0", false},
		{"github.com:99999", false},
		{"github.com/evil", false},
		{"github.com\\evil", false},
		{"github.com@evil.com", false},
		{"github.com..", false},
		{"github.com evil", false},
		{"gitlab.com", false},
		{"bitbucket.org", false},
		{"192.168.10.20", false},
		{"git.corp.example", false},
		{"", false},
	}
	for _, tc := range hostCases {
		if got := IsGitHubHost(tc.host); got != tc.want {
			t.Errorf("IsGitHubHost(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}

	if HasGitHubRemote(nil, nil) {
		t.Fatal("empty remotes reported GitHub remote")
	}
	localOnly := []GitRemote{{Name: "origin", URL: "/tmp/local/bare.git"}}
	if HasGitHubRemote(localOnly, nil) {
		t.Fatal("local path remote reported GitHub remote")
	}
	nonGitHub := []GitRemote{
		{Name: "origin", URL: "http://192.168.10.20/team/app.git"},
		{Name: "mirror", URL: "https://gitlab.com/team/app.git"},
		{Name: "path-spoof", URL: "https://gitlab.com/github.com/repo"},
		{Name: "spoof1", URL: "https://github.com.evil.com/team/app.git"},
		{Name: "spoof2", URL: "git@github.com@evil.com:team/app.git"},
		{Name: "spoof3", URL: "http://user@github.com@untrusted.example/org/repo"},
		{Name: "spoof4", URL: "https://notgithub.com/org/repo.git"},
		{Name: "spoof5", URL: "https://mygithub.com/org/repo.git"},
	}
	if HasGitHubRemote(nonGitHub, nil) {
		t.Fatal("non-GitHub / spoofed remotes reported GitHub remote")
	}
	githubRemote := []GitRemote{{Name: "origin", URL: "https://github.com/acme/demo.git"}}
	if !HasGitHubRemote(githubRemote, nil) {
		t.Fatal("github.com remote was not recognized")
	}
	gheRemote := []GitRemote{{Name: "origin", URL: "https://acme.ghe.com/team/demo.git"}}
	if !HasGitHubRemote(gheRemote, nil) {
		t.Fatal("acme.ghe.com remote was not recognized")
	}
	customGHE := []GitRemote{{Name: "origin", URL: "https://git.corp.example/acme/demo.git"}}
	if HasGitHubRemote(customGHE, nil) {
		t.Fatal("unconfigured custom host should not be recognized as GitHub")
	}
	if !HasGitHubRemote(customGHE, []string{"Git.Corp.Example.:443"}) {
		t.Fatal("configured custom enterprise host (normalized port/dot/case) should be recognized as GitHub")
	}

	// Folder.GitHubRemotes filters by IsGitHubHost; Folder.GitHubRemotesWithHosts includes configured enterprise hosts
	dir := t.TempDir()
	initGitTestRepo(t, dir)
	runGitFixtureCmd(t, dir, "remote", "add", "gitlab", "https://gitlab.com/github.com/repo.git")
	runGitFixtureCmd(t, dir, "remote", "add", "spoof", "https://github.com.evil.com/team/app.git")
	runGitFixtureCmd(t, dir, "remote", "add", "corp", "https://git.corp.example/team/app.git")
	runGitFixtureCmd(t, dir, "remote", "add", "origin", "https://acme.ghe.com/team/app.git")
	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	ghRemotes, err := folder.GitHubRemotes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(ghRemotes) != 1 || ghRemotes[0].Host != "acme.ghe.com" || ghRemotes[0].RemoteName != "origin" {
		t.Fatalf("Folder.GitHubRemotes() = %+v, want only origin (acme.ghe.com)", ghRemotes)
	}
	withCustom, err := folder.GitHubRemotesWithHosts(context.Background(), "Git.Corp.Example.:443")
	if err != nil {
		t.Fatal(err)
	}
	if len(withCustom) != 2 || withCustom[0].RemoteName != "origin" || withCustom[1].RemoteName != "corp" || withCustom[1].Host != "git.corp.example" {
		t.Fatalf("Folder.GitHubRemotesWithHosts() = %+v, want [origin, corp]", withCustom)
	}
}

type mockGitHubPRServer struct {
	mu            sync.Mutex
	token         string
	allowWrite    bool
	reject403     bool
	mutationCount int
	threads       []mockThread
	reviews       []mockReview
}

type mockComment struct {
	ID         string
	DatabaseID int64
	Author     string
	Body       string
	Path       string
	Line       int
	CreatedAt  string
}

type mockThread struct {
	ID         string
	Path       string
	Line       int
	DiffSide   string
	IsResolved bool
	ResolvedBy string
	Comments   []mockComment
}

type mockReview struct {
	ID          int64
	Author      string
	State       string
	Body        string
	SubmittedAt string
}

func newMockGitHubPRServer(t *testing.T, token string, allowWrite bool) (*httptest.Server, *mockGitHubPRServer) {
	t.Helper()
	state := &mockGitHubPRServer{
		token:      token,
		allowWrite: allowWrite,
		threads: []mockThread{
			{
				ID:       "PRRT_thread1",
				Path:     "auth.go",
				Line:     12,
				DiffSide: "RIGHT",
				Comments: []mockComment{
					{ID: "PRRC_1", DatabaseID: 101, Author: "reviewer", Body: "Please validate empty tokens.", Path: "auth.go", Line: 12, CreatedAt: "2026-12-08T10:00:00Z"},
				},
			},
		},
		reviews: []mockReview{
			{ID: 501, Author: "reviewer", State: "COMMENTED", Body: "Initial pass", SubmittedAt: "2026-12-08T10:00:00Z"},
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
				"body":            "Validates GitHub tokens safely.",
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
					"additions": 4,
					"deletions": 1,
					"changes":   5,
					"patch":     "@@ -10,3 +10,6 @@\n func check(t string) bool {\n-\treturn true\n+\tif t == \"\" {\n+\t\treturn false\n+\t}\n+\treturn true\n }",
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/pulls/42/reviews":
			out := make([]map[string]any, 0, len(state.reviews))
			for _, rv := range state.reviews {
				out = append(out, map[string]any{
					"id":           rv.ID,
					"user":         map[string]string{"login": rv.Author},
					"state":        rv.State,
					"body":         rv.Body,
					"submitted_at": rv.SubmittedAt,
				})
			}
			_ = json.NewEncoder(w).Encode(out)
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/pulls/42/comments":
			var req struct {
				Body string `json:"body"`
				Path string `json:"path"`
				Line int    `json:"line"`
				Side string `json:"side"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			id := int64(200 + len(state.threads))
			nodeID := "PRRC_new"
			state.threads = append(state.threads, mockThread{
				ID:       "PRRT_thread2",
				Path:     req.Path,
				Line:     req.Line,
				DiffSide: req.Side,
				Comments: []mockComment{{ID: nodeID, DatabaseID: id, Author: "alice", Body: req.Body, Path: req.Path, Line: req.Line, CreatedAt: "2026-12-08T10:05:00Z"}},
			})
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": id, "node_id": nodeID, "path": req.Path, "line": req.Line, "body": req.Body,
				"created_at": "2026-12-08T10:05:00Z", "user": map[string]string{"login": "alice"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/pulls/42/comments/101/replies":
			var req struct {
				Body string `json:"body"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			reply := mockComment{ID: "PRRC_reply1", DatabaseID: 102, Author: "alice", Body: req.Body, Path: "auth.go", Line: 12, CreatedAt: "2026-12-08T10:06:00Z"}
			state.threads[0].Comments = append(state.threads[0].Comments, reply)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": reply.DatabaseID, "node_id": reply.ID, "path": reply.Path, "line": reply.Line, "body": reply.Body,
				"created_at": reply.CreatedAt, "user": map[string]string{"login": reply.Author},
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
			rv := mockReview{ID: int64(502 + len(state.reviews)), Author: "alice", State: st, Body: req.Body, SubmittedAt: "2026-12-08T10:07:00Z"}
			state.reviews = append(state.reviews, rv)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": rv.ID, "user": map[string]string{"login": rv.Author}, "state": rv.State, "body": rv.Body, "submitted_at": rv.SubmittedAt,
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
						"line": cm.Line, "createdAt": cm.CreatedAt, "author": map[string]string{"login": cm.Author},
					})
				}
				var resolvedBy any
				if th.ResolvedBy != "" {
					resolvedBy = map[string]string{"login": th.ResolvedBy}
				}
				nodes = append(nodes, map[string]any{
					"id": th.ID, "path": th.Path, "line": th.Line, "diffSide": th.DiffSide,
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

func TestGitHubPRClientReviewCommentsResolutionAndRefresh(t *testing.T) {
	srv, mock := newMockGitHubPRServer(t, "secret-token-123", true)
	client, err := NewGitHubPRClient(GitHubPRClientConfig{
		Host:       "github.com",
		APIBaseURL: srv.URL,
		Token:      "secret-token-123",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	repo := GitHubRepoRef{Host: "github.com", Owner: "acme", Repo: "app"}

	viewer, err := client.Viewer(ctx)
	if err != nil || viewer.Login != "alice" || viewer.ReadOnly {
		t.Fatalf("Viewer = %+v, err=%v", viewer, err)
	}
	list, perms, readOnly, err := client.ListPullRequests(ctx, repo, "open")
	if err != nil || len(list) != 1 || list[0].Number != 42 || !perms.CanWrite() || readOnly {
		t.Fatalf("ListPullRequests = %+v, perms=%+v, readOnly=%v, err=%v", list, perms, readOnly, err)
	}
	detail, err := client.GetPullRequest(ctx, repo, 42)
	if err != nil {
		t.Fatal(err)
	}
	if detail.ReadOnly || len(detail.Files) != 1 || len(detail.Threads) != 1 || detail.Threads[0].IsResolved || detail.Summary.UnresolvedThreads != 1 {
		t.Fatalf("unexpected initial PR detail: %+v", detail)
	}

	if _, err := client.ReplyToReviewThread(ctx, repo, 42, "PRRT_thread1", 101, "Fixed in latest commit."); err != nil {
		t.Fatal(err)
	}
	resolved, err := client.SetReviewThreadResolved(ctx, "PRRT_thread1", true)
	if err != nil || !resolved {
		t.Fatalf("resolve thread = %v, err=%v", resolved, err)
	}
	if _, err := client.CreateFileComment(ctx, repo, 42, GitHubFileCommentInput{
		Path: "auth.go", Line: 14, Side: "RIGHT", Body: "Add unit test for empty token.", CommitID: detail.Summary.HeadSHA,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.SubmitReview(ctx, repo, 42, GitHubReviewEventApprove, "Looks good overall."); err != nil {
		t.Fatal(err)
	}

	refreshed, err := client.GetPullRequest(ctx, repo, 42)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.Summary.ReviewDecision != "APPROVED" {
		t.Fatalf("refreshed ReviewDecision = %q, want APPROVED", refreshed.Summary.ReviewDecision)
	}
	if len(refreshed.Threads) != 2 || !refreshed.Threads[0].IsResolved || len(refreshed.Threads[0].Comments) != 2 || refreshed.Summary.UnresolvedThreads != 1 {
		t.Fatalf("refreshed threads = %+v, unresolved=%d", refreshed.Threads, refreshed.Summary.UnresolvedThreads)
	}

	resolved, err = client.SetReviewThreadResolved(ctx, "PRRT_thread1", false)
	if err != nil || resolved {
		t.Fatalf("unresolve thread = %v, err=%v", resolved, err)
	}
	refreshed, err = client.GetPullRequest(ctx, repo, 42)
	if err != nil || refreshed.Threads[0].IsResolved || refreshed.Summary.UnresolvedThreads != 2 {
		t.Fatalf("after unresolve: err=%v, threads=%+v", err, refreshed.Threads)
	}

	mock.mu.Lock()
	mock.reject403 = true
	mock.mu.Unlock()
	_, err = client.SubmitReview(ctx, repo, 42, GitHubReviewEventComment, "Should fail")
	if !errors.Is(err, ErrGitHubForbidden) {
		t.Fatalf("expected ErrGitHubForbidden on 403, got %v", err)
	}
	if strings.Contains(err.Error(), "secret-token-123") {
		t.Fatal("error message leaked authentication token")
	}
}

func TestGitHubPRClientReadOnlyBlocksMutationsAndCrossOriginRedirectDropsAuth(t *testing.T) {
	srv, mock := newMockGitHubPRServer(t, "readonly-token", false)
	client, err := NewGitHubPRClient(GitHubPRClientConfig{
		Host:       "github.com",
		APIBaseURL: srv.URL,
		Token:      "readonly-token",
		ReadOnly:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	repo := GitHubRepoRef{Host: "github.com", Owner: "acme", Repo: "app"}

	detail, err := client.GetPullRequest(ctx, repo, 42)
	if err != nil || !detail.ReadOnly {
		t.Fatalf("expected read-only detail, got readOnly=%v err=%v", detail.ReadOnly, err)
	}
	if _, err := client.CreateFileComment(ctx, repo, 42, GitHubFileCommentInput{Path: "auth.go", Line: 12, Body: "blocked"}); !errors.Is(err, ErrGitHubReadOnly) {
		t.Fatalf("CreateFileComment read-only err = %v", err)
	}
	if _, err := client.ReplyToReviewThread(ctx, repo, 42, "PRRT_thread1", 101, "blocked"); !errors.Is(err, ErrGitHubReadOnly) {
		t.Fatalf("ReplyToReviewThread read-only err = %v", err)
	}
	if _, err := client.SetReviewThreadResolved(ctx, "PRRT_thread1", true); !errors.Is(err, ErrGitHubReadOnly) {
		t.Fatalf("SetReviewThreadResolved read-only err = %v", err)
	}
	if _, err := client.SubmitReview(ctx, repo, 42, GitHubReviewEventApprove, "blocked"); !errors.Is(err, ErrGitHubReadOnly) {
		t.Fatalf("SubmitReview read-only err = %v", err)
	}
	mock.mu.Lock()
	mutations := mock.mutationCount
	mock.mu.Unlock()
	if mutations != 0 {
		t.Fatalf("read-only client sent %d mutation requests, want 0", mutations)
	}

	// Verify cross-origin redirect strips Authorization header.
	var redirectedAuth string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectedAuth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]string{"login": "other"})
	}))
	t.Cleanup(other.Close)
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/user", http.StatusFound)
	}))
	t.Cleanup(redirector.Close)
	rc, err := NewGitHubPRClient(GitHubPRClientConfig{APIBaseURL: redirector.URL, Token: "super-secret"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rc.Viewer(ctx); err != nil {
		t.Fatal(err)
	}
	if redirectedAuth != "" {
		t.Fatalf("cross-origin redirect leaked Authorization header: %q", redirectedAuth)
	}
}

func runGitPRTestCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestFolderGitCheckoutPullRequestTrustCleanAndConflict(t *testing.T) {
	bare := t.TempDir()
	runGitPRTestCmd(t, bare, "init", "--bare", "-b", "main")

	seed := t.TempDir()
	runGitPRTestCmd(t, seed, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(seed, "auth.go"), []byte("package app\n// main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGitPRTestCmd(t, seed, "add", "auth.go")
	runGitPRTestCmd(t, seed, "commit", "-m", "Initial main")
	runGitPRTestCmd(t, seed, "remote", "add", "origin", bare)
	runGitPRTestCmd(t, seed, "push", "-q", "origin", "main")

	runGitPRTestCmd(t, seed, "switch", "-c", "feature/auth")
	if err := os.WriteFile(filepath.Join(seed, "auth.go"), []byte("package app\n// pr 42\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGitPRTestCmd(t, seed, "commit", "-am", "PR 42 change")
	prCommit := runGitPRTestCmd(t, seed, "rev-parse", "HEAD")
	// Publish GitHub-style PR ref refs/pull/42/head on bare remote.
	runGitPRTestCmd(t, seed, "push", "-q", "origin", "HEAD:refs/pull/42/head")

	local := t.TempDir()
	runGitPRTestCmd(t, local, "clone", "-q", bare, local)

	folder, err := OpenFolder(local)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Restricted (untrusted) folder must refuse PR checkout.
	folder.SetRestricted(true)
	if _, err := folder.GitCheckoutPullRequest(ctx, GitPRCheckoutOptions{Remote: "origin", Number: 42, HeadRef: "feature/auth"}); !errors.Is(err, ErrRestricted) {
		t.Fatalf("untrusted checkout err = %v, want ErrRestricted", err)
	}

	folder.SetRestricted(false)

	// Conflicting uncommitted edit must be refused without moving HEAD.
	if err := os.WriteFile(filepath.Join(local, "auth.go"), []byte("package app\n// uncommitted edit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	beforeHead := runGitPRTestCmd(t, local, "rev-parse", "HEAD")
	_, err = folder.GitCheckoutPullRequest(ctx, GitPRCheckoutOptions{Remote: "origin", Number: 42, HeadRef: "feature/auth"})
	var localProblem *GitLocalChangesProblem
	if !errors.As(err, &localProblem) {
		t.Fatalf("expected *GitLocalChangesProblem on dirty checkout, got %v", err)
	}
	if afterHead := runGitPRTestCmd(t, local, "rev-parse", "HEAD"); afterHead != beforeHead {
		t.Fatalf("conflicting checkout moved HEAD from %s to %s", beforeHead, afterHead)
	}

	// Clean working tree checks out refs/pull/42/head onto local review branch.
	runGitPRTestCmd(t, local, "checkout", "--", "auth.go")
	res, err := folder.GitCheckoutPullRequest(ctx, GitPRCheckoutOptions{Remote: "origin", Number: 42, HeadRef: "feature/auth"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Branch != "pr/42-feature-auth" || res.Commit != prCommit {
		t.Fatalf("checkout result = %+v, want branch pr/42-feature-auth commit %s", res, prCommit)
	}
	if branch := runGitPRTestCmd(t, local, "rev-parse", "--abbrev-ref", "HEAD"); branch != "pr/42-feature-auth" {
		t.Fatalf("HEAD branch = %q, want pr/42-feature-auth", branch)
	}
	content, err := os.ReadFile(filepath.Join(local, "auth.go"))
	if err != nil || !strings.Contains(string(content), "// pr 42") {
		t.Fatalf("checked out auth.go = %q, err=%v", string(content), err)
	}
}
