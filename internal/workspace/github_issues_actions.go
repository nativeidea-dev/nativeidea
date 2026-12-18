package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
)

// GitHubIssueLabel represents a label attached to a GitHub issue.
type GitHubIssueLabel struct {
	Name        string
	Color       string
	Description string
}

// GitHubIssueComment represents a comment on a GitHub issue.
type GitHubIssueComment struct {
	ID        int64
	Author    string
	Body      string
	CreatedAt string
	UpdatedAt string
}

// GitHubIssueSummary describes a repository issue in list views.
type GitHubIssueSummary struct {
	Number        int
	Title         string
	State         string
	Author        string
	Body          string
	CreatedAt     string
	UpdatedAt     string
	HTMLURL       string
	Labels        []GitHubIssueLabel
	Assignees     []string
	CommentsCount int
}

// GitHubIssueDetail contains an issue's full body, comments, and write permissions.
type GitHubIssueDetail struct {
	Summary     GitHubIssueSummary
	Comments    []GitHubIssueComment
	Permissions GitHubRepoPermissions
	ReadOnly    bool
}

// GitHubIssueFilter filters issues listed from a GitHub repository.
type GitHubIssueFilter struct {
	State    string // "open", "closed", "all"
	Labels   string // comma-separated label names
	Assignee string
	Query    string // client-side text search across number/title/body/author/labels
}

// GitHubCreateIssueInput describes a new GitHub issue to create.
type GitHubCreateIssueInput struct {
	Title     string
	Body      string
	Labels    []string
	Assignees []string
}

// GitHubWorkflow represents a GitHub Actions workflow definition.
type GitHubWorkflow struct {
	ID      int64
	Name    string
	Path    string
	State   string
	HTMLURL string
}

// GitHubWorkflowRun represents a single GitHub Actions workflow execution.
type GitHubWorkflowRun struct {
	ID           int64
	WorkflowID   int64
	RunNumber    int
	Name         string
	DisplayTitle string
	HeadBranch   string
	HeadSHA      string
	Event        string
	Status       string
	Conclusion   string
	Actor        string
	CreatedAt    string
	UpdatedAt    string
	HTMLURL      string
}

// GitHubWorkflowStep represents one step inside a GitHub Actions job.
type GitHubWorkflowStep struct {
	Number      int
	Name        string
	Status      string
	Conclusion  string
	StartedAt   string
	CompletedAt string
}

// GitHubWorkflowJob represents one job inside a GitHub Actions workflow run.
type GitHubWorkflowJob struct {
	ID          int64
	RunID       int64
	Name        string
	Status      string
	Conclusion  string
	StartedAt   string
	CompletedAt string
	HTMLURL     string
	Steps       []GitHubWorkflowStep
}

// GitHubWorkflowRunFilter filters GitHub Actions workflow runs.
type GitHubWorkflowRunFilter struct {
	WorkflowID int64
	Branch     string
	Status     string
}

// GitHubCreateRepoInput configures a new GitHub repository for Share Project.
type GitHubCreateRepoInput struct {
	Name        string
	Description string
	Private     bool
}

// GitHubCreatedRepo holds the metadata returned when a repository is created.
type GitHubCreatedRepo struct {
	FullName string
	CloneURL string
	SSHURL   string
	HTMLURL  string
	Private  bool
}

// GitHubCreateGistInput configures a new GitHub Gist.
type GitHubCreateGistInput struct {
	Description string
	Filename    string
	Content     string
	Public      bool
}

// GitHubCreatedGist holds the metadata returned when a Gist is created.
type GitHubCreatedGist struct {
	ID          string
	HTMLURL     string
	Description string
	Public      bool
}

// GitHubAuthTokenFromCLI retrieves an authenticated token for host from the
// local GitHub CLI (`gh auth token --hostname <host>`). The token is kept only
// in memory and never logged.
func GitHubAuthTokenFromCLI(ctx context.Context, host string) (string, error) {
	gh, err := exec.LookPath("gh")
	if err != nil {
		return "", err
	}
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		h = "github.com"
	}
	if strings.ContainsAny(h, "/\\ \t\r\n") {
		return "", fmt.Errorf("invalid GitHub host %q", host)
	}
	out, err := runGitHubCLI(ctx, gh, "auth", "token", "--hostname", h)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(out)
	if token == "" {
		return "", ErrGitHubUnauthorized
	}
	return token, nil
}

type githubIssueJSON struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	State  string `json:"state"`
	Body   string `json:"body"`
	User   struct {
		Login string `json:"login"`
	} `json:"user"`
	Labels []struct {
		Name        string `json:"name"`
		Color       string `json:"color"`
		Description string `json:"description"`
	} `json:"labels"`
	Assignees []struct {
		Login string `json:"login"`
	} `json:"assignees"`
	Comments    int            `json:"comments"`
	CreatedAt   string         `json:"created_at"`
	UpdatedAt   string         `json:"updated_at"`
	HTMLURL     string         `json:"html_url"`
	PullRequest map[string]any `json:"pull_request"`
}

func (raw githubIssueJSON) toSummary() GitHubIssueSummary {
	labels := make([]GitHubIssueLabel, 0, len(raw.Labels))
	for _, l := range raw.Labels {
		labels = append(labels, GitHubIssueLabel{
			Name:        strings.TrimSpace(l.Name),
			Color:       strings.TrimSpace(l.Color),
			Description: strings.TrimSpace(l.Description),
		})
	}
	assignees := make([]string, 0, len(raw.Assignees))
	for _, a := range raw.Assignees {
		if login := strings.TrimSpace(a.Login); login != "" {
			assignees = append(assignees, login)
		}
	}
	return GitHubIssueSummary{
		Number:        raw.Number,
		Title:         raw.Title,
		State:         strings.ToLower(strings.TrimSpace(raw.State)),
		Author:        strings.TrimSpace(raw.User.Login),
		Body:          raw.Body,
		CreatedAt:     raw.CreatedAt,
		UpdatedAt:     raw.UpdatedAt,
		HTMLURL:       raw.HTMLURL,
		Labels:        labels,
		Assignees:     assignees,
		CommentsCount: raw.Comments,
	}
}

func (c *GitHubPRClient) ListIssues(ctx context.Context, repo GitHubRepoRef, filter GitHubIssueFilter) ([]GitHubIssueSummary, GitHubRepoPermissions, bool, error) {
	if repo.Owner == "" || repo.Repo == "" {
		return nil, GitHubRepoPermissions{}, c.readOnly, fs.ErrInvalid
	}
	state := strings.ToLower(strings.TrimSpace(filter.State))
	switch state {
	case "", "open", "closed", "all":
	default:
		state = "open"
	}
	if state == "" {
		state = "open"
	}
	perms, readOnly, err := c.repoPermissions(ctx, repo)
	if err != nil {
		return nil, GitHubRepoPermissions{}, readOnly, err
	}
	params := url.Values{}
	params.Set("state", state)
	params.Set("per_page", "50")
	if labels := strings.TrimSpace(filter.Labels); labels != "" {
		params.Set("labels", labels)
	}
	if assignee := strings.TrimSpace(filter.Assignee); assignee != "" {
		params.Set("assignee", assignee)
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues?%s",
		c.apiBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), params.Encode())
	var raw []githubIssueJSON
	if _, err := c.doJSON(ctx, http.MethodGet, endpoint, nil, &raw); err != nil {
		return nil, perms, readOnly, err
	}
	query := strings.ToLower(strings.TrimSpace(filter.Query))
	out := make([]GitHubIssueSummary, 0, len(raw))
	for _, item := range raw {
		if len(item.PullRequest) > 0 {
			continue
		}
		summary := item.toSummary()
		if query != "" && !issueMatchesQuery(summary, query) {
			continue
		}
		out = append(out, summary)
	}
	return out, perms, readOnly, nil
}

func issueMatchesQuery(issue GitHubIssueSummary, query string) bool {
	var b strings.Builder
	b.WriteByte('#')
	b.WriteString(strconv.Itoa(issue.Number))
	b.WriteByte(' ')
	b.WriteString(issue.Title)
	b.WriteByte(' ')
	b.WriteString(issue.Body)
	b.WriteByte(' ')
	b.WriteString(issue.Author)
	for _, l := range issue.Labels {
		b.WriteByte(' ')
		b.WriteString(l.Name)
	}
	for _, a := range issue.Assignees {
		b.WriteByte(' ')
		b.WriteString(a)
	}
	return strings.Contains(strings.ToLower(b.String()), query)
}

func (c *GitHubPRClient) GetIssue(ctx context.Context, repo GitHubRepoRef, number int) (GitHubIssueDetail, error) {
	if repo.Owner == "" || repo.Repo == "" || number <= 0 {
		return GitHubIssueDetail{}, fs.ErrInvalid
	}
	perms, readOnly, err := c.repoPermissions(ctx, repo)
	if err != nil {
		return GitHubIssueDetail{}, err
	}
	base := fmt.Sprintf("%s/repos/%s/%s/issues/%d", c.apiBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), number)
	var raw githubIssueJSON
	if _, err := c.doJSON(ctx, http.MethodGet, base, nil, &raw); err != nil {
		return GitHubIssueDetail{}, err
	}
	var rawComments []struct {
		ID   int64 `json:"id"`
		User struct {
			Login string `json:"login"`
		} `json:"user"`
		Body      string `json:"body"`
		CreatedAt string `json:"created_at"`
		UpdatedAt string `json:"updated_at"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, base+"/comments?per_page=100", nil, &rawComments); err != nil {
		return GitHubIssueDetail{}, err
	}
	comments := make([]GitHubIssueComment, 0, len(rawComments))
	for _, cm := range rawComments {
		comments = append(comments, GitHubIssueComment{
			ID:        cm.ID,
			Author:    strings.TrimSpace(cm.User.Login),
			Body:      cm.Body,
			CreatedAt: cm.CreatedAt,
			UpdatedAt: cm.UpdatedAt,
		})
	}
	return GitHubIssueDetail{
		Summary:     raw.toSummary(),
		Comments:    comments,
		Permissions: perms,
		ReadOnly:    readOnly,
	}, nil
}

func (c *GitHubPRClient) CreateIssue(ctx context.Context, repo GitHubRepoRef, input GitHubCreateIssueInput) (GitHubIssueSummary, error) {
	if c.readOnly {
		return GitHubIssueSummary{}, ErrGitHubReadOnly
	}
	title := strings.TrimSpace(input.Title)
	if repo.Owner == "" || repo.Repo == "" || title == "" {
		return GitHubIssueSummary{}, fs.ErrInvalid
	}
	payload := map[string]any{
		"title": title,
		"body":  input.Body,
	}
	if len(input.Labels) > 0 {
		payload["labels"] = input.Labels
	}
	if len(input.Assignees) > 0 {
		payload["assignees"] = input.Assignees
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues", c.apiBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo))
	var raw githubIssueJSON
	if _, err := c.doJSON(ctx, http.MethodPost, endpoint, payload, &raw); err != nil {
		return GitHubIssueSummary{}, err
	}
	return raw.toSummary(), nil
}

func (c *GitHubPRClient) CreateIssueComment(ctx context.Context, repo GitHubRepoRef, number int, body string) (GitHubIssueComment, error) {
	if c.readOnly {
		return GitHubIssueComment{}, ErrGitHubReadOnly
	}
	body = strings.TrimSpace(body)
	if repo.Owner == "" || repo.Repo == "" || number <= 0 || body == "" {
		return GitHubIssueComment{}, fs.ErrInvalid
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues/%d/comments", c.apiBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), number)
	var raw struct {
		ID   int64 `json:"id"`
		User struct {
			Login string `json:"login"`
		} `json:"user"`
		Body      string `json:"body"`
		CreatedAt string `json:"created_at"`
		UpdatedAt string `json:"updated_at"`
	}
	if _, err := c.doJSON(ctx, http.MethodPost, endpoint, map[string]string{"body": body}, &raw); err != nil {
		return GitHubIssueComment{}, err
	}
	return GitHubIssueComment{
		ID:        raw.ID,
		Author:    strings.TrimSpace(raw.User.Login),
		Body:      raw.Body,
		CreatedAt: raw.CreatedAt,
		UpdatedAt: raw.UpdatedAt,
	}, nil
}

func (c *GitHubPRClient) SetIssueState(ctx context.Context, repo GitHubRepoRef, number int, state string) (GitHubIssueSummary, error) {
	if c.readOnly {
		return GitHubIssueSummary{}, ErrGitHubReadOnly
	}
	state = strings.ToLower(strings.TrimSpace(state))
	if repo.Owner == "" || repo.Repo == "" || number <= 0 || (state != "open" && state != "closed") {
		return GitHubIssueSummary{}, fs.ErrInvalid
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues/%d", c.apiBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), number)
	var raw githubIssueJSON
	if _, err := c.doJSON(ctx, http.MethodPatch, endpoint, map[string]string{"state": state}, &raw); err != nil {
		return GitHubIssueSummary{}, err
	}
	return raw.toSummary(), nil
}

// --- GitHub Actions ---

func (c *GitHubPRClient) ListWorkflows(ctx context.Context, repo GitHubRepoRef) ([]GitHubWorkflow, GitHubRepoPermissions, bool, error) {
	if repo.Owner == "" || repo.Repo == "" {
		return nil, GitHubRepoPermissions{}, c.readOnly, fs.ErrInvalid
	}
	perms, readOnly, err := c.repoPermissions(ctx, repo)
	if err != nil {
		return nil, GitHubRepoPermissions{}, readOnly, err
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/actions/workflows?per_page=50",
		c.apiBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo))
	var resp struct {
		Workflows []struct {
			ID      int64  `json:"id"`
			Name    string `json:"name"`
			Path    string `json:"path"`
			State   string `json:"state"`
			HTMLURL string `json:"html_url"`
		} `json:"workflows"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, endpoint, nil, &resp); err != nil {
		return nil, perms, readOnly, err
	}
	out := make([]GitHubWorkflow, 0, len(resp.Workflows))
	for _, wf := range resp.Workflows {
		out = append(out, GitHubWorkflow{
			ID:      wf.ID,
			Name:    wf.Name,
			Path:    wf.Path,
			State:   wf.State,
			HTMLURL: wf.HTMLURL,
		})
	}
	return out, perms, readOnly, nil
}

func (c *GitHubPRClient) ListWorkflowRuns(ctx context.Context, repo GitHubRepoRef, filter GitHubWorkflowRunFilter) ([]GitHubWorkflowRun, GitHubRepoPermissions, bool, error) {
	if repo.Owner == "" || repo.Repo == "" {
		return nil, GitHubRepoPermissions{}, c.readOnly, fs.ErrInvalid
	}
	perms, readOnly, err := c.repoPermissions(ctx, repo)
	if err != nil {
		return nil, GitHubRepoPermissions{}, readOnly, err
	}
	params := url.Values{}
	params.Set("per_page", "40")
	if branch := strings.TrimSpace(filter.Branch); branch != "" {
		params.Set("branch", branch)
	}
	if status := strings.TrimSpace(filter.Status); status != "" {
		params.Set("status", status)
	}
	var endpoint string
	if filter.WorkflowID > 0 {
		endpoint = fmt.Sprintf("%s/repos/%s/%s/actions/workflows/%d/runs?%s",
			c.apiBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), filter.WorkflowID, params.Encode())
	} else {
		endpoint = fmt.Sprintf("%s/repos/%s/%s/actions/runs?%s",
			c.apiBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), params.Encode())
	}
	var resp struct {
		WorkflowRuns []struct {
			ID           int64  `json:"id"`
			WorkflowID   int64  `json:"workflow_id"`
			RunNumber    int    `json:"run_number"`
			Name         string `json:"name"`
			DisplayTitle string `json:"display_title"`
			HeadBranch   string `json:"head_branch"`
			HeadSHA      string `json:"head_sha"`
			Event        string `json:"event"`
			Status       string `json:"status"`
			Conclusion   string `json:"conclusion"`
			Actor        struct {
				Login string `json:"login"`
			} `json:"actor"`
			CreatedAt string `json:"created_at"`
			UpdatedAt string `json:"updated_at"`
			HTMLURL   string `json:"html_url"`
		} `json:"workflow_runs"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, endpoint, nil, &resp); err != nil {
		return nil, perms, readOnly, err
	}
	out := make([]GitHubWorkflowRun, 0, len(resp.WorkflowRuns))
	for _, r := range resp.WorkflowRuns {
		title := strings.TrimSpace(r.DisplayTitle)
		if title == "" {
			title = strings.TrimSpace(r.Name)
		}
		out = append(out, GitHubWorkflowRun{
			ID:           r.ID,
			WorkflowID:   r.WorkflowID,
			RunNumber:    r.RunNumber,
			Name:         r.Name,
			DisplayTitle: title,
			HeadBranch:   r.HeadBranch,
			HeadSHA:      r.HeadSHA,
			Event:        r.Event,
			Status:       strings.ToLower(strings.TrimSpace(r.Status)),
			Conclusion:   strings.ToLower(strings.TrimSpace(r.Conclusion)),
			Actor:        strings.TrimSpace(r.Actor.Login),
			CreatedAt:    r.CreatedAt,
			UpdatedAt:    r.UpdatedAt,
			HTMLURL:      r.HTMLURL,
		})
	}
	return out, perms, readOnly, nil
}

func (c *GitHubPRClient) ListWorkflowRunJobs(ctx context.Context, repo GitHubRepoRef, runID int64) ([]GitHubWorkflowJob, error) {
	if repo.Owner == "" || repo.Repo == "" || runID <= 0 {
		return nil, fs.ErrInvalid
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/actions/runs/%d/jobs?per_page=100",
		c.apiBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), runID)
	var resp struct {
		Jobs []struct {
			ID          int64  `json:"id"`
			RunID       int64  `json:"run_id"`
			Name        string `json:"name"`
			Status      string `json:"status"`
			Conclusion  string `json:"conclusion"`
			StartedAt   string `json:"started_at"`
			CompletedAt string `json:"completed_at"`
			HTMLURL     string `json:"html_url"`
			Steps       []struct {
				Number      int    `json:"number"`
				Name        string `json:"name"`
				Status      string `json:"status"`
				Conclusion  string `json:"conclusion"`
				StartedAt   string `json:"started_at"`
				CompletedAt string `json:"completed_at"`
			} `json:"steps"`
		} `json:"jobs"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, endpoint, nil, &resp); err != nil {
		return nil, err
	}
	jobs := make([]GitHubWorkflowJob, 0, len(resp.Jobs))
	for _, j := range resp.Jobs {
		steps := make([]GitHubWorkflowStep, 0, len(j.Steps))
		for _, s := range j.Steps {
			steps = append(steps, GitHubWorkflowStep{
				Number:      s.Number,
				Name:        s.Name,
				Status:      strings.ToLower(strings.TrimSpace(s.Status)),
				Conclusion:  strings.ToLower(strings.TrimSpace(s.Conclusion)),
				StartedAt:   s.StartedAt,
				CompletedAt: s.CompletedAt,
			})
		}
		jobs = append(jobs, GitHubWorkflowJob{
			ID:          j.ID,
			RunID:       j.RunID,
			Name:        j.Name,
			Status:      strings.ToLower(strings.TrimSpace(j.Status)),
			Conclusion:  strings.ToLower(strings.TrimSpace(j.Conclusion)),
			StartedAt:   j.StartedAt,
			CompletedAt: j.CompletedAt,
			HTMLURL:     j.HTMLURL,
			Steps:       steps,
		})
	}
	return jobs, nil
}

func (c *GitHubPRClient) GetWorkflowJobLogs(ctx context.Context, repo GitHubRepoRef, jobID int64) (string, error) {
	if c.token == "" {
		return "", ErrGitHubUnauthorized
	}
	if repo.Owner == "" || repo.Repo == "" || jobID <= 0 {
		return "", fs.ErrInvalid
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/actions/jobs/%d/logs",
		c.apiBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), jobID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "NativeIDEA")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxGitHubResponseBytes))
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 400 {
		msg := parseGitHubErrorMessage(data)
		var sentinel error
		switch resp.StatusCode {
		case http.StatusUnauthorized:
			sentinel = ErrGitHubUnauthorized
		case http.StatusForbidden:
			sentinel = ErrGitHubForbidden
		case http.StatusUnprocessableEntity:
			sentinel = ErrGitHubRejected
		}
		return "", &GitHubAPIError{StatusCode: resp.StatusCode, Message: msg, Sentinel: sentinel}
	}
	return string(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))), nil
}

func (c *GitHubPRClient) RerunWorkflow(ctx context.Context, repo GitHubRepoRef, runID int64) error {
	if c.readOnly {
		return ErrGitHubReadOnly
	}
	if repo.Owner == "" || repo.Repo == "" || runID <= 0 {
		return fs.ErrInvalid
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/actions/runs/%d/rerun",
		c.apiBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), runID)
	_, err := c.doJSON(ctx, http.MethodPost, endpoint, map[string]any{}, nil)
	return err
}

func (c *GitHubPRClient) RerunFailedJobs(ctx context.Context, repo GitHubRepoRef, runID int64) error {
	if c.readOnly {
		return ErrGitHubReadOnly
	}
	if repo.Owner == "" || repo.Repo == "" || runID <= 0 {
		return fs.ErrInvalid
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/actions/runs/%d/rerun-failed-jobs",
		c.apiBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), runID)
	_, err := c.doJSON(ctx, http.MethodPost, endpoint, map[string]any{}, nil)
	return err
}

func (c *GitHubPRClient) CancelWorkflowRun(ctx context.Context, repo GitHubRepoRef, runID int64) error {
	if c.readOnly {
		return ErrGitHubReadOnly
	}
	if repo.Owner == "" || repo.Repo == "" || runID <= 0 {
		return fs.ErrInvalid
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/actions/runs/%d/cancel",
		c.apiBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), runID)
	_, err := c.doJSON(ctx, http.MethodPost, endpoint, map[string]any{}, nil)
	return err
}

// --- GitHub Extras: Share Project & Create Gist ---

func (c *GitHubPRClient) CreateRepository(ctx context.Context, input GitHubCreateRepoInput) (GitHubCreatedRepo, error) {
	if c.readOnly {
		return GitHubCreatedRepo{}, ErrGitHubReadOnly
	}
	name := strings.TrimSpace(input.Name)
	if !validGitHubSlug(name) {
		return GitHubCreatedRepo{}, fs.ErrInvalid
	}
	payload := map[string]any{
		"name":        name,
		"description": strings.TrimSpace(input.Description),
		"private":     input.Private,
	}
	var raw struct {
		FullName string `json:"full_name"`
		CloneURL string `json:"clone_url"`
		SSHURL   string `json:"ssh_url"`
		HTMLURL  string `json:"html_url"`
		Private  bool   `json:"private"`
	}
	if _, err := c.doJSON(ctx, http.MethodPost, c.apiBase+"/user/repos", payload, &raw); err != nil {
		return GitHubCreatedRepo{}, err
	}
	return GitHubCreatedRepo{
		FullName: raw.FullName,
		CloneURL: raw.CloneURL,
		SSHURL:   raw.SSHURL,
		HTMLURL:  raw.HTMLURL,
		Private:  raw.Private,
	}, nil
}

func (c *GitHubPRClient) CreateGist(ctx context.Context, input GitHubCreateGistInput) (GitHubCreatedGist, error) {
	if c.readOnly {
		return GitHubCreatedGist{}, ErrGitHubReadOnly
	}
	filename := strings.TrimSpace(input.Filename)
	if filename == "" || strings.ContainsAny(filename, "/\\\x00") || input.Content == "" {
		return GitHubCreatedGist{}, fs.ErrInvalid
	}
	payload := map[string]any{
		"description": strings.TrimSpace(input.Description),
		"public":      input.Public,
		"files": map[string]map[string]string{
			filename: {"content": input.Content},
		},
	}
	var raw struct {
		ID          string `json:"id"`
		HTMLURL     string `json:"html_url"`
		Description string `json:"description"`
		Public      bool   `json:"public"`
	}
	if _, err := c.doJSON(ctx, http.MethodPost, c.apiBase+"/gists", payload, &raw); err != nil {
		return GitHubCreatedGist{}, err
	}
	return GitHubCreatedGist{
		ID:          raw.ID,
		HTMLURL:     raw.HTMLURL,
		Description: raw.Description,
		Public:      raw.Public,
	}, nil
}

// GitShareOnGitHub configures a remote for a newly created GitHub repository
// (initializing Git if needed) and pushes the current branch when commits exist.
// Requires Project Trust.
func (f *Folder) GitShareOnGitHub(ctx context.Context, remoteName, remoteURL string) error {
	if err := f.RequireTrust(); err != nil {
		return err
	}
	remoteName = strings.TrimSpace(remoteName)
	remoteURL = strings.TrimSpace(remoteURL)
	if remoteName == "" || remoteURL == "" || strings.HasPrefix(remoteName, "-") || strings.HasPrefix(remoteURL, "-") {
		return fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.checkGitRoot(ctx); err != nil {
		if errors.Is(err, ErrNoGitRepository) {
			if _, initErr := f.git(ctx, "", "init"); initErr != nil {
				return initErr
			}
		} else {
			return err
		}
	}
	if _, err := f.git(ctx, "", "remote", "get-url", "--", remoteName); err == nil {
		if _, err := f.git(ctx, "", "remote", "set-url", "--", remoteName, remoteURL); err != nil {
			return err
		}
	} else {
		if _, err := f.git(ctx, "", "remote", "add", "--", remoteName, remoteURL); err != nil {
			return err
		}
	}
	// Push current branch if HEAD points to a valid commit.
	if _, err := f.git(ctx, "", "rev-parse", "--verify", "HEAD"); err == nil {
		branch, bErr := f.git(ctx, "", "symbolic-ref", "--short", "HEAD")
		if bErr == nil {
			branch = strings.TrimSpace(branch)
			if branch != "" {
				if _, pushErr := f.git(ctx, "", "push", "-u", "--", remoteName, branch); pushErr != nil {
					return pushErr
				}
			}
		}
	}
	return nil
}
