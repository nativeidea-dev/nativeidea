package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestGitHubIssuesActionsAndExtrasClient(t *testing.T) {
	var mu sync.Mutex
	var rerunCount, rerunFailedCount, cancelCount int
	var postedComments []string
	var issueState = "open"
	var createdIssues int
	var createdRepos int
	var createdGists int

	logServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Cross-origin redirect target must NOT receive Authorization header.
		if r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("leaked authorization header on redirect"))
			return
		}
		_, _ = w.Write([]byte("2026-12-09T01:00:00Z Step 1: go test ./...\r\nPASS\r\n"))
	}))
	defer logServer.Close()

	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer secret-token" {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "Bad credentials"})
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"permissions": map[string]bool{"pull": true, "push": true},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/issues":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"number":    10,
					"title":     "Crash on empty config",
					"state":     issueState,
					"body":      "Steps to reproduce",
					"user":      map[string]string{"login": "alice"},
					"labels":    []map[string]string{{"name": "bug", "color": "d73a4a"}},
					"assignees": []map[string]string{{"login": "bob"}},
					"comments":  1,
				},
				{
					"number":       11,
					"title":        "PR disguised as issue",
					"state":        "open",
					"pull_request": map[string]string{"url": "https://api.github.com/repos/acme/app/pulls/11"},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/issues/10":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number":    10,
				"title":     "Crash on empty config",
				"state":     issueState,
				"body":      "Steps to reproduce",
				"user":      map[string]string{"login": "alice"},
				"labels":    []map[string]string{{"name": "bug"}},
				"assignees": []map[string]string{{"login": "bob"}},
				"comments":  1 + len(postedComments),
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/issues/10/comments":
			comments := []map[string]any{
				{"id": 1, "user": map[string]string{"login": "bob"}, "body": "Investigating now", "created_at": "2026-12-08T10:00:00Z"},
			}
			for i, body := range postedComments {
				comments = append(comments, map[string]any{
					"id": int64(2 + i), "user": map[string]string{"login": "alice"}, "body": body, "created_at": "2026-12-09T01:00:00Z",
				})
			}
			_ = json.NewEncoder(w).Encode(comments)
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/issues/10/comments":
			var body struct {
				Body string `json:"body"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			postedComments = append(postedComments, body.Body)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 99, "user": map[string]string{"login": "alice"}, "body": body.Body,
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/acme/app/issues/10":
			var body struct {
				State string `json:"state"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			issueState = body.State
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 10, "title": "Crash on empty config", "state": issueState})
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/issues":
			createdIssues++
			var body struct {
				Title string `json:"title"`
				Body  string `json:"body"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 12, "title": body.Title, "body": body.Body, "state": "open"})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/actions/workflows":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"workflows": []map[string]any{{"id": 100, "name": "CI", "path": ".github/workflows/ci.yml", "state": "active"}},
			})
		case r.Method == http.MethodGet && (r.URL.Path == "/repos/acme/app/actions/runs" || r.URL.Path == "/repos/acme/app/actions/workflows/100/runs"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"workflow_runs": []map[string]any{{
					"id": 500, "workflow_id": 100, "run_number": 42, "name": "CI",
					"display_title": "Run unit tests", "head_branch": "main", "event": "push",
					"status": "completed", "conclusion": "failure", "actor": map[string]string{"login": "alice"},
				}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/actions/runs/500/jobs":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jobs": []map[string]any{{
					"id": 700, "run_id": 500, "name": "test-macos", "status": "completed", "conclusion": "failure",
					"steps": []map[string]any{
						{"number": 1, "name": "Checkout", "status": "completed", "conclusion": "success"},
						{"number": 2, "name": "Go Test", "status": "completed", "conclusion": "failure"},
					},
				}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/actions/jobs/700/logs":
			http.Redirect(w, r, logServer.URL+"/raw.log", http.StatusFound)
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/actions/runs/500/rerun":
			rerunCount++
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/actions/runs/500/rerun-failed-jobs":
			rerunFailedCount++
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/actions/runs/500/cancel":
			cancelCount++
			w.WriteHeader(http.StatusAccepted)
		case r.Method == http.MethodPost && r.URL.Path == "/user/repos":
			createdRepos++
			var body struct {
				Name    string `json:"name"`
				Private bool   `json:"private"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"full_name": "alice/" + body.Name,
				"clone_url": "https://github.com/alice/" + body.Name + ".git",
				"html_url":  "https://github.com/alice/" + body.Name,
				"private":   body.Private,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/gists":
			createdGists++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "gist123", "html_url": "https://gist.github.com/alice/gist123", "public": false,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer apiServer.Close()

	// Enterprise Server API base resolution
	gheBase, err := ResolveGitHubAPIBase("git.corp.example", "")
	if err != nil || gheBase != "https://git.corp.example/api/v3" {
		t.Fatalf("ResolveGitHubAPIBase GHE = (%q, %v)", gheBase, err)
	}

	client, err := NewGitHubPRClient(GitHubPRClientConfig{
		Host:       "git.corp.example",
		APIBaseURL: apiServer.URL,
		Token:      "secret-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	repo := GitHubRepoRef{Host: "git.corp.example", Owner: "acme", Repo: "app"}
	ctx := context.Background()

	// Issues list filters out PRs and honors query
	issues, _, readOnly, err := client.ListIssues(ctx, repo, GitHubIssueFilter{State: "open", Labels: "bug", Assignee: "bob", Query: "empty"})
	if err != nil || readOnly || len(issues) != 1 || issues[0].Number != 10 {
		t.Fatalf("ListIssues = (%+v, ro=%v, err=%v)", issues, readOnly, err)
	}
	// Post comment + close + reopen + create issue
	cm, err := client.CreateIssueComment(ctx, repo, 10, "Fixed in HEAD")
	if err != nil || cm.Body != "Fixed in HEAD" {
		t.Fatalf("CreateIssueComment = (%+v, %v)", cm, err)
	}
	detail, err := client.GetIssue(ctx, repo, 10)
	if err != nil || len(detail.Comments) != 2 {
		t.Fatalf("GetIssue = (%+v, %v)", detail, err)
	}
	closed, err := client.SetIssueState(ctx, repo, 10, "closed")
	if err != nil || closed.State != "closed" {
		t.Fatalf("SetIssueState closed = (%+v, %v)", closed, err)
	}
	created, err := client.CreateIssue(ctx, repo, GitHubCreateIssueInput{Title: "Add SVN", Body: "Support .svn", Labels: []string{"feature"}})
	if err != nil || created.Number != 12 || createdIssues != 1 {
		t.Fatalf("CreateIssue = (%+v, %v)", created, err)
	}

	// Actions workflows, runs, jobs, logs (cross-origin redirect), rerun/cancel
	wfs, _, _, err := client.ListWorkflows(ctx, repo)
	if err != nil || len(wfs) != 1 || wfs[0].ID != 100 {
		t.Fatalf("ListWorkflows = (%+v, %v)", wfs, err)
	}
	runs, _, _, err := client.ListWorkflowRuns(ctx, repo, GitHubWorkflowRunFilter{WorkflowID: 100, Branch: "main"})
	if err != nil || len(runs) != 1 || runs[0].ID != 500 {
		t.Fatalf("ListWorkflowRuns = (%+v, %v)", runs, err)
	}
	jobs, err := client.ListWorkflowRunJobs(ctx, repo, 500)
	if err != nil || len(jobs) != 1 || len(jobs[0].Steps) != 2 {
		t.Fatalf("ListWorkflowRunJobs = (%+v, %v)", jobs, err)
	}
	logs, err := client.GetWorkflowJobLogs(ctx, repo, 700)
	if err != nil || !strings.Contains(logs, "Step 1: go test ./...") {
		t.Fatalf("GetWorkflowJobLogs = (%q, %v)", logs, err)
	}
	if err := client.RerunWorkflow(ctx, repo, 500); err != nil || rerunCount != 1 {
		t.Fatalf("RerunWorkflow err=%v count=%d", err, rerunCount)
	}
	if err := client.RerunFailedJobs(ctx, repo, 500); err != nil || rerunFailedCount != 1 {
		t.Fatalf("RerunFailedJobs err=%v count=%d", err, rerunFailedCount)
	}
	if err := client.CancelWorkflowRun(ctx, repo, 500); err != nil || cancelCount != 1 {
		t.Fatalf("CancelWorkflowRun err=%v count=%d", err, cancelCount)
	}

	// Share project + Gist
	newRepo, err := client.CreateRepository(ctx, GitHubCreateRepoInput{Name: "my-app", Private: true})
	if err != nil || newRepo.FullName != "alice/my-app" || createdRepos != 1 {
		t.Fatalf("CreateRepository = (%+v, %v)", newRepo, err)
	}
	gist, err := client.CreateGist(ctx, GitHubCreateGistInput{Filename: "main.go", Content: "package main\n", Description: "Demo"})
	if err != nil || gist.ID != "gist123" || createdGists != 1 {
		t.Fatalf("CreateGist = (%+v, %v)", gist, err)
	}

	// Read-only enforcement
	roClient, err := NewGitHubPRClient(GitHubPRClientConfig{Host: "github.com", APIBaseURL: apiServer.URL, Token: "secret-token", ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := roClient.CreateIssue(ctx, repo, GitHubCreateIssueInput{Title: "Nope"}); !errors.Is(err, ErrGitHubReadOnly) {
		t.Fatalf("read-only CreateIssue = %v, want ErrGitHubReadOnly", err)
	}
	if err := roClient.RerunWorkflow(ctx, repo, 500); !errors.Is(err, ErrGitHubReadOnly) {
		t.Fatalf("read-only RerunWorkflow = %v, want ErrGitHubReadOnly", err)
	}
	if _, err := roClient.CreateGist(ctx, GitHubCreateGistInput{Filename: "a.go", Content: "x"}); !errors.Is(err, ErrGitHubReadOnly) {
		t.Fatalf("read-only CreateGist = %v, want ErrGitHubReadOnly", err)
	}
}

func TestGitHubAuthTokenFromCLIFixture(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	binDir := t.TempDir()
	fakeGH := filepath.Join(binDir, "gh")
	script := "#!/bin/sh\nif [ \"$1\" = \"auth\" ] && [ \"$2\" = \"token\" ]; then echo \"ghp_fixture_token_123\"; exit 0; fi\nexit 1\n"
	if err := os.WriteFile(fakeGH, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	token, err := GitHubAuthTokenFromCLI(context.Background(), "git.corp.example")
	if err != nil || token != "ghp_fixture_token_123" {
		t.Fatalf("GitHubAuthTokenFromCLI = (%q, %v)", token, err)
	}
}

func TestGitShareOnGitHubRestrictedRefusal(t *testing.T) {
	dir := t.TempDir()
	folder, err := OpenFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(true)
	if err := folder.GitShareOnGitHub(context.Background(), "origin", "https://github.com/acme/demo.git"); !errors.Is(err, ErrRestricted) {
		t.Fatalf("restricted GitShareOnGitHub = %v, want ErrRestricted", err)
	}
}
