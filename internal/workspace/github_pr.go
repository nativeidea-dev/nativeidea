package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const maxGitHubResponseBytes = 16 << 20

var (
	ErrGitHubUnauthorized = errors.New("GitHub authentication is required or invalid")
	ErrGitHubForbidden    = errors.New("GitHub denied permission for this action")
	ErrGitHubRejected     = errors.New("GitHub rejected the request")
	ErrGitHubReadOnly     = errors.New("GitHub access is read-only for this account or repository")
)

type GitHubAPIError struct {
	StatusCode int
	Message    string
	Sentinel   error
}

func (e *GitHubAPIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("GitHub API (%d): %s", e.StatusCode, e.Message)
	}
	if e.Sentinel != nil {
		return e.Sentinel.Error()
	}
	return fmt.Sprintf("GitHub API error (%d)", e.StatusCode)
}

func (e *GitHubAPIError) Unwrap() error { return e.Sentinel }

// GitHubRepoRef identifies a GitHub repository derived from a local Git remote.
type GitHubRepoRef struct {
	Host       string
	Owner      string
	Repo       string
	RemoteName string
	RemoteURL  string
}

func (r GitHubRepoRef) FullName() string {
	if r.Owner == "" || r.Repo == "" {
		return ""
	}
	return r.Owner + "/" + r.Repo
}

// ParseGitHubRemote extracts host, owner and repository name from HTTPS or SSH
// Git remote URLs (including GitHub Enterprise hosts).
func ParseGitHubRemote(remoteURL string) (GitHubRepoRef, bool) {
	raw := strings.TrimSpace(remoteURL)
	if raw == "" || strings.ContainsFunc(raw, unicode.IsControl) {
		return GitHubRepoRef{}, false
	}
	var host, pathPart string
	if schemeIdx := strings.Index(raw, "://"); schemeIdx >= 0 {
		afterScheme := raw[schemeIdx+3:]
		authority := afterScheme
		if end := strings.IndexAny(afterScheme, "/?#"); end >= 0 {
			authority = afterScheme[:end]
		}
		if strings.Count(authority, "@") > 1 {
			return GitHubRepoRef{}, false
		}
		parsed, err := url.Parse(raw)
		if err != nil {
			return GitHubRepoRef{}, false
		}
		scheme := strings.ToLower(parsed.Scheme)
		if scheme != "https" && scheme != "http" && scheme != "ssh" && scheme != "git" {
			return GitHubRepoRef{}, false
		}
		normHost, ok := normalizeGitHubHost(parsed.Hostname())
		if !ok {
			return GitHubRepoRef{}, false
		}
		host = normHost
		pathPart = parsed.Path
	} else if at := strings.IndexByte(raw, '@'); at >= 0 {
		rest := raw[at+1:]
		colon := strings.IndexByte(rest, ':')
		if colon <= 0 {
			return GitHubRepoRef{}, false
		}
		scpHost := rest[:colon]
		if strings.ContainsAny(scpHost, "@:/\\") ||
			strings.ContainsFunc(scpHost, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
			return GitHubRepoRef{}, false
		}
		normHost, ok := normalizeGitHubHost(scpHost)
		if !ok {
			return GitHubRepoRef{}, false
		}
		host = normHost
		pathPart = rest[colon+1:]
	} else {
		return GitHubRepoRef{}, false
	}
	if host == "" {
		return GitHubRepoRef{}, false
	}
	pathPart = strings.Trim(strings.TrimSpace(pathPart), "/")
	pathPart = strings.TrimSuffix(pathPart, ".git")
	segments := strings.Split(pathPart, "/")
	if len(segments) != 2 {
		return GitHubRepoRef{}, false
	}
	owner, repo := segments[0], segments[1]
	if !validGitHubSlug(owner) || !validGitHubSlug(repo) {
		return GitHubRepoRef{}, false
	}
	return GitHubRepoRef{Host: host, Owner: owner, Repo: repo, RemoteURL: raw}, true
}

func validGitHubSlug(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) || r == '/' || r == '\\' || r == '?' || r == '#' {
			return false
		}
	}
	return true
}

func normalizeGitHubHost(raw string) (string, bool) {
	h := strings.TrimSpace(raw)
	if h == "" || strings.ContainsAny(h, "@/\\") ||
		strings.ContainsFunc(h, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
		return "", false
	}
	if strings.ContainsRune(h, ':') {
		hostPart, portPart, err := net.SplitHostPort(h)
		if err != nil || hostPart == "" || portPart == "" {
			return "", false
		}
		port, err := strconv.Atoi(portPart)
		if err != nil || port <= 0 || port > 65535 {
			return "", false
		}
		h = hostPart
	}
	if strings.ContainsRune(h, ':') || strings.ContainsAny(h, "@/\\") ||
		strings.ContainsFunc(h, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
		return "", false
	}
	h = strings.TrimSuffix(h, ".")
	if h == "" || strings.HasPrefix(h, ".") || strings.HasSuffix(h, ".") || strings.Contains(h, "..") {
		return "", false
	}
	return strings.ToLower(h), true
}

// IsGitHubHost reports whether host is an official GitHub domain
// (github.com, *.github.com, ghe.com, or *.ghe.com). Non-official enterprise
// hosts must be matched explicitly via HasGitHubRemote's extraHosts.
func IsGitHubHost(host string) bool {
	h, ok := normalizeGitHubHost(host)
	if !ok {
		return false
	}
	return h == "github.com" ||
		strings.HasSuffix(h, ".github.com") ||
		h == "ghe.com" ||
		strings.HasSuffix(h, ".ghe.com")
}

// HasGitHubRemote reports whether any remote in remotes points to an official
// GitHub host or one of the explicitly configured enterprise hosts.
func HasGitHubRemote(remotes []GitRemote, extraHosts []string) bool {
	configured := normalizedGitHubHostSet(extraHosts)
	for _, remote := range remotes {
		ref, ok := ParseGitHubRemote(remote.URL)
		if !ok {
			continue
		}
		if IsGitHubHost(ref.Host) || configured[ref.Host] {
			return true
		}
	}
	return false
}

func normalizedGitHubHostSet(extraHosts []string) map[string]bool {
	if len(extraHosts) == 0 {
		return nil
	}
	configured := make(map[string]bool, len(extraHosts))
	for _, h := range extraHosts {
		if norm, ok := normalizeGitHubHost(h); ok {
			configured[norm] = true
		}
	}
	return configured
}

// GitHubRemotes discovers remotes on the repository that point to official
// GitHub hosts, ordered with origin and upstream first.
func (f *Folder) GitHubRemotes(ctx context.Context) ([]GitHubRepoRef, error) {
	return f.GitHubRemotesWithHosts(ctx)
}

// GitHubRemotesWithHosts discovers remotes on the repository that point to
// official GitHub hosts or any explicitly configured enterprise host in
// extraHosts, ordered with origin and upstream first.
func (f *Folder) GitHubRemotesWithHosts(ctx context.Context, extraHosts ...string) ([]GitHubRepoRef, error) {
	remotes, err := f.GitRemotes(ctx)
	if err != nil {
		return nil, err
	}
	configured := normalizedGitHubHostSet(extraHosts)
	var refs []GitHubRepoRef
	for _, remote := range remotes {
		ref, ok := ParseGitHubRemote(remote.URL)
		if !ok || (!IsGitHubHost(ref.Host) && !configured[ref.Host]) {
			continue
		}
		ref.RemoteName = remote.Name
		refs = append(refs, ref)
	}
	slices.SortStableFunc(refs, func(a, b GitHubRepoRef) int {
		pa, pb := githubRemotePriority(a.RemoteName), githubRemotePriority(b.RemoteName)
		if pa != pb {
			return pa - pb
		}
		return strings.Compare(a.RemoteName, b.RemoteName)
	})
	return refs, nil
}

func githubRemotePriority(name string) int {
	switch name {
	case "origin":
		return 0
	case "upstream":
		return 1
	default:
		return 2
	}
}

// ResolveGitHubAPIBase returns the REST API base URL for host or an explicit
// apiBaseOverride (for GitHub Enterprise or loopback test servers).
func ResolveGitHubAPIBase(host, apiBaseOverride string) (string, error) {
	override := strings.TrimRight(strings.TrimSpace(apiBaseOverride), "/")
	if override != "" {
		parsed, err := url.Parse(override)
		if err != nil || parsed.Host == "" {
			return "", fmt.Errorf("invalid GitHub API URL")
		}
		scheme := strings.ToLower(parsed.Scheme)
		if scheme != "https" && scheme != "http" {
			return "", fmt.Errorf("unsupported GitHub API URL scheme %q", parsed.Scheme)
		}
		return override, nil
	}
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" || h == "github.com" {
		return "https://api.github.com", nil
	}
	if strings.ContainsAny(h, "/\\ \t") {
		return "", fmt.Errorf("invalid GitHub host %q", host)
	}
	return "https://" + h + "/api/v3", nil
}

// GitHubPRClientConfig configures an authenticated GitHub Pull Requests client.
// Tokens live only in memory and are never logged or serialized.
type GitHubPRClientConfig struct {
	Host       string
	APIBaseURL string
	Token      string
	ReadOnly   bool
	HTTPClient *http.Client
}

type GitHubViewer struct {
	Login    string
	Name     string
	ReadOnly bool
}

type GitHubRepoPermissions struct {
	Pull     bool
	Triage   bool
	Push     bool
	Maintain bool
	Admin    bool
}

func (p GitHubRepoPermissions) CanWrite() bool {
	return p.Push || p.Triage || p.Maintain || p.Admin
}

type GitHubPullRequestSummary struct {
	Number            int
	Title             string
	State             string
	Draft             bool
	Merged            bool
	Author            string
	BaseRef           string
	BaseSHA           string
	HeadRef           string
	HeadSHA           string
	UpdatedAt         string
	ReviewDecision    string
	UnresolvedThreads int
}

type GitHubPullRequestFile struct {
	Filename         string
	PreviousFilename string
	Status           string
	Additions        int
	Deletions        int
	Changes          int
	Patch            string
}

type GitHubReview struct {
	ID          int64
	Author      string
	State       string
	Body        string
	SubmittedAt string
}

type GitHubReviewComment struct {
	ID         string
	DatabaseID int64
	Author     string
	Body       string
	Path       string
	Line       int
	CreatedAt  string
}

type GitHubReviewThread struct {
	ID                 string
	Path               string
	Line               int
	DiffSide           string
	IsResolved         bool
	ResolvedBy         string
	ViewerCanResolve   bool
	ViewerCanUnresolve bool
	Comments           []GitHubReviewComment
}

type GitHubPullRequestDetail struct {
	Summary        GitHubPullRequestSummary
	Body           string
	HeadCloneURL   string
	MergeableState string
	Permissions    GitHubRepoPermissions
	ReadOnly       bool
	Files          []GitHubPullRequestFile
	Reviews        []GitHubReview
	Threads        []GitHubReviewThread
}

type GitHubFileCommentInput struct {
	Path     string
	Line     int
	Side     string
	Body     string
	CommitID string
}

type GitHubReviewEvent string

const (
	GitHubReviewEventComment        GitHubReviewEvent = "COMMENT"
	GitHubReviewEventApprove        GitHubReviewEvent = "APPROVE"
	GitHubReviewEventRequestChanges GitHubReviewEvent = "REQUEST_CHANGES"
)

type GitHubPRClient struct {
	apiBase    string
	graphqlURL string
	originHost string
	originSch  string
	token      string
	readOnly   bool
	http       *http.Client
}

func NewGitHubPRClient(cfg GitHubPRClientConfig) (*GitHubPRClient, error) {
	base, err := ResolveGitHubAPIBase(cfg.Host, cfg.APIBaseURL)
	if err != nil {
		return nil, err
	}
	parsed, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	graphqlURL := base + "/graphql"
	if strings.HasSuffix(base, "/api/v3") {
		graphqlURL = strings.TrimSuffix(base, "/v3") + "/graphql"
	}
	baseClient := cfg.HTTPClient
	var transport http.RoundTripper
	timeout := 20 * time.Second
	if baseClient != nil {
		transport = baseClient.Transport
		if baseClient.Timeout > 0 {
			timeout = baseClient.Timeout
		}
	}
	originScheme := strings.ToLower(parsed.Scheme)
	originHost := strings.ToLower(parsed.Host)
	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if strings.ToLower(req.URL.Scheme) != originScheme || strings.ToLower(req.URL.Host) != originHost {
				req.Header.Del("Authorization")
				req.Header.Del("Cookie")
			}
			return nil
		},
	}
	return &GitHubPRClient{
		apiBase:    base,
		graphqlURL: graphqlURL,
		originHost: originHost,
		originSch:  originScheme,
		token:      strings.TrimSpace(cfg.Token),
		readOnly:   cfg.ReadOnly,
		http:       client,
	}, nil
}

func (c *GitHubPRClient) ReadOnly() bool { return c.readOnly }

func (c *GitHubPRClient) doJSON(ctx context.Context, method, fullURL string, payload any, out any) (http.Header, error) {
	if c.token == "" {
		return nil, ErrGitHubUnauthorized
	}
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "NativeIDEA")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxGitHubResponseBytes))
	if err != nil {
		return resp.Header, err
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
		return resp.Header, &GitHubAPIError{StatusCode: resp.StatusCode, Message: msg, Sentinel: sentinel}
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.Header, fmt.Errorf("decode GitHub response: %w", err)
		}
	}
	return resp.Header, nil
}

func parseGitHubErrorMessage(data []byte) string {
	var body struct {
		Message string `json:"message"`
		Errors  []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return strings.TrimSpace(string(data))
	}
	if len(body.Errors) > 0 && body.Errors[0].Message != "" {
		if body.Message != "" {
			return body.Message + ": " + body.Errors[0].Message
		}
		return body.Errors[0].Message
	}
	return strings.TrimSpace(body.Message)
}

func (c *GitHubPRClient) Viewer(ctx context.Context) (GitHubViewer, error) {
	var user struct {
		Login string `json:"login"`
		Name  string `json:"name"`
	}
	headers, err := c.doJSON(ctx, http.MethodGet, c.apiBase+"/user", nil, &user)
	if err != nil {
		return GitHubViewer{}, err
	}
	readOnly := c.readOnly || strings.EqualFold(strings.TrimSpace(headers.Get("X-NativeIDEA-ReadOnly")), "true")
	return GitHubViewer{
		Login:    strings.TrimSpace(user.Login),
		Name:     strings.TrimSpace(user.Name),
		ReadOnly: readOnly,
	}, nil
}

func (c *GitHubPRClient) repoPermissions(ctx context.Context, repo GitHubRepoRef) (GitHubRepoPermissions, bool, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/%s", c.apiBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo))
	var payload struct {
		Permissions *struct {
			Pull     bool `json:"pull"`
			Triage   bool `json:"triage"`
			Push     bool `json:"push"`
			Maintain bool `json:"maintain"`
			Admin    bool `json:"admin"`
		} `json:"permissions"`
		Archived bool `json:"archived"`
	}
	headers, err := c.doJSON(ctx, http.MethodGet, endpoint, nil, &payload)
	if err != nil {
		return GitHubRepoPermissions{}, c.readOnly, err
	}
	var perms GitHubRepoPermissions
	readOnly := c.readOnly || payload.Archived || strings.EqualFold(strings.TrimSpace(headers.Get("X-NativeIDEA-ReadOnly")), "true")
	if payload.Permissions != nil {
		perms = GitHubRepoPermissions{
			Pull:     payload.Permissions.Pull,
			Triage:   payload.Permissions.Triage,
			Push:     payload.Permissions.Push,
			Maintain: payload.Permissions.Maintain,
			Admin:    payload.Permissions.Admin,
		}
		if !perms.CanWrite() {
			readOnly = true
		}
	}
	return perms, readOnly, nil
}

type githubPRJSON struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	State  string `json:"state"`
	Draft  bool   `json:"draft"`
	Merged bool   `json:"merged"`
	User   struct {
		Login string `json:"login"`
	} `json:"user"`
	Base struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"base"`
	Head struct {
		Ref  string `json:"ref"`
		SHA  string `json:"sha"`
		Repo *struct {
			CloneURL string `json:"clone_url"`
		} `json:"repo"`
	} `json:"head"`
	UpdatedAt      string `json:"updated_at"`
	MergeableState string `json:"mergeable_state"`
	ReviewDecision string `json:"review_decision"`
}

func (p githubPRJSON) toSummary() GitHubPullRequestSummary {
	state := strings.ToLower(strings.TrimSpace(p.State))
	if p.Merged {
		state = "merged"
	}
	return GitHubPullRequestSummary{
		Number:         p.Number,
		Title:          p.Title,
		State:          state,
		Draft:          p.Draft,
		Merged:         p.Merged,
		Author:         p.User.Login,
		BaseRef:        p.Base.Ref,
		BaseSHA:        p.Base.SHA,
		HeadRef:        p.Head.Ref,
		HeadSHA:        p.Head.SHA,
		UpdatedAt:      p.UpdatedAt,
		ReviewDecision: strings.TrimSpace(p.ReviewDecision),
	}
}

func (c *GitHubPRClient) ListPullRequests(ctx context.Context, repo GitHubRepoRef, state string) ([]GitHubPullRequestSummary, GitHubRepoPermissions, bool, error) {
	if repo.Owner == "" || repo.Repo == "" {
		return nil, GitHubRepoPermissions{}, c.readOnly, fs.ErrInvalid
	}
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
	endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls?state=%s&per_page=50",
		c.apiBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), url.QueryEscape(state))
	var items []githubPRJSON
	if _, err := c.doJSON(ctx, http.MethodGet, endpoint, nil, &items); err != nil {
		return nil, perms, readOnly, err
	}
	result := make([]GitHubPullRequestSummary, 0, len(items))
	for _, item := range items {
		result = append(result, item.toSummary())
	}
	return result, perms, readOnly, nil
}

func (c *GitHubPRClient) GetPullRequest(ctx context.Context, repo GitHubRepoRef, number int) (GitHubPullRequestDetail, error) {
	if repo.Owner == "" || repo.Repo == "" || number <= 0 {
		return GitHubPullRequestDetail{}, fs.ErrInvalid
	}
	perms, readOnly, err := c.repoPermissions(ctx, repo)
	if err != nil {
		return GitHubPullRequestDetail{}, err
	}
	prBase := fmt.Sprintf("%s/repos/%s/%s/pulls/%d", c.apiBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), number)
	var pr githubPRJSON
	if _, err := c.doJSON(ctx, http.MethodGet, prBase, nil, &pr); err != nil {
		return GitHubPullRequestDetail{}, err
	}
	var rawFiles []struct {
		Filename         string `json:"filename"`
		PreviousFilename string `json:"previous_filename"`
		Status           string `json:"status"`
		Additions        int    `json:"additions"`
		Deletions        int    `json:"deletions"`
		Changes          int    `json:"changes"`
		Patch            string `json:"patch"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, prBase+"/files?per_page=100", nil, &rawFiles); err != nil {
		return GitHubPullRequestDetail{}, err
	}
	files := make([]GitHubPullRequestFile, 0, len(rawFiles))
	for _, f := range rawFiles {
		files = append(files, GitHubPullRequestFile{
			Filename:         f.Filename,
			PreviousFilename: f.PreviousFilename,
			Status:           f.Status,
			Additions:        f.Additions,
			Deletions:        f.Deletions,
			Changes:          f.Changes,
			Patch:            f.Patch,
		})
	}
	var rawReviews []struct {
		ID   int64 `json:"id"`
		User struct {
			Login string `json:"login"`
		} `json:"user"`
		State       string `json:"state"`
		Body        string `json:"body"`
		SubmittedAt string `json:"submitted_at"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, prBase+"/reviews?per_page=100", nil, &rawReviews); err != nil {
		return GitHubPullRequestDetail{}, err
	}
	reviews := make([]GitHubReview, 0, len(rawReviews))
	for _, r := range rawReviews {
		reviews = append(reviews, GitHubReview{
			ID:          r.ID,
			Author:      r.User.Login,
			State:       r.State,
			Body:        r.Body,
			SubmittedAt: r.SubmittedAt,
		})
	}

	threads, decision, gqlErr := c.fetchReviewThreadsGraphQL(ctx, repo, number)
	if gqlErr != nil {
		restThreads, restErr := c.fetchReviewThreadsREST(ctx, prBase)
		if restErr != nil {
			return GitHubPullRequestDetail{}, restErr
		}
		threads = restThreads
	}

	summary := pr.toSummary()
	if decision != "" {
		summary.ReviewDecision = decision
	} else if summary.ReviewDecision == "" {
		summary.ReviewDecision = deriveReviewDecision(reviews)
	}
	unresolved := 0
	for i := range threads {
		if readOnly {
			threads[i].ViewerCanResolve = false
			threads[i].ViewerCanUnresolve = false
		}
		if !threads[i].IsResolved {
			unresolved++
		}
	}
	summary.UnresolvedThreads = unresolved
	headCloneURL := ""
	if pr.Head.Repo != nil {
		headCloneURL = pr.Head.Repo.CloneURL
	}
	return GitHubPullRequestDetail{
		Summary:        summary,
		Body:           pr.Body,
		HeadCloneURL:   headCloneURL,
		MergeableState: pr.MergeableState,
		Permissions:    perms,
		ReadOnly:       readOnly,
		Files:          files,
		Reviews:        reviews,
		Threads:        threads,
	}, nil
}

func deriveReviewDecision(reviews []GitHubReview) string {
	latestByAuthor := make(map[string]string)
	for _, r := range reviews {
		state := strings.ToUpper(strings.TrimSpace(r.State))
		if state == "APPROVED" || state == "CHANGES_REQUESTED" {
			latestByAuthor[r.Author] = state
		}
	}
	approved := false
	for _, state := range latestByAuthor {
		if state == "CHANGES_REQUESTED" {
			return "CHANGES_REQUESTED"
		}
		if state == "APPROVED" {
			approved = true
		}
	}
	if approved {
		return "APPROVED"
	}
	return ""
}

const pullRequestThreadsQuery = `query($owner:String!,$repo:String!,$number:Int!){
  repository(owner:$owner,name:$repo){
    pullRequest(number:$number){
      reviewDecision
      reviewThreads(first:100){
        nodes{
          id
          path
          line
          originalLine
          diffSide
          isResolved
          viewerCanResolve
          viewerCanUnresolve
          resolvedBy{ login }
          comments(first:100){
            nodes{
              id
              databaseId
              body
              path
              line
              originalLine
              createdAt
              author{ login }
            }
          }
        }
      }
    }
  }
}`

func (c *GitHubPRClient) fetchReviewThreadsGraphQL(ctx context.Context, repo GitHubRepoRef, number int) ([]GitHubReviewThread, string, error) {
	reqBody := map[string]any{
		"query": pullRequestThreadsQuery,
		"variables": map[string]any{
			"owner":  repo.Owner,
			"repo":   repo.Repo,
			"number": number,
		},
	}
	var resp struct {
		Data struct {
			Repository struct {
				PullRequest *struct {
					ReviewDecision string `json:"reviewDecision"`
					ReviewThreads  struct {
						Nodes []struct {
							ID                 string `json:"id"`
							Path               string `json:"path"`
							Line               *int   `json:"line"`
							OriginalLine       *int   `json:"originalLine"`
							DiffSide           string `json:"diffSide"`
							IsResolved         bool   `json:"isResolved"`
							ViewerCanResolve   bool   `json:"viewerCanResolve"`
							ViewerCanUnresolve bool   `json:"viewerCanUnresolve"`
							ResolvedBy         *struct {
								Login string `json:"login"`
							} `json:"resolvedBy"`
							Comments struct {
								Nodes []struct {
									ID           string `json:"id"`
									DatabaseID   int64  `json:"databaseId"`
									Body         string `json:"body"`
									Path         string `json:"path"`
									Line         *int   `json:"line"`
									OriginalLine *int   `json:"originalLine"`
									CreatedAt    string `json:"createdAt"`
									Author       *struct {
										Login string `json:"login"`
									} `json:"author"`
								} `json:"nodes"`
							} `json:"comments"`
						} `json:"nodes"`
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if _, err := c.doJSON(ctx, http.MethodPost, c.graphqlURL, reqBody, &resp); err != nil {
		return nil, "", err
	}
	if len(resp.Errors) > 0 {
		return nil, "", fmt.Errorf("GraphQL error: %s", resp.Errors[0].Message)
	}
	pr := resp.Data.Repository.PullRequest
	if pr == nil {
		return nil, "", errors.New("pull request not found in GraphQL response")
	}
	threads := make([]GitHubReviewThread, 0, len(pr.ReviewThreads.Nodes))
	for _, n := range pr.ReviewThreads.Nodes {
		line := 0
		if n.Line != nil {
			line = *n.Line
		} else if n.OriginalLine != nil {
			line = *n.OriginalLine
		}
		resolvedBy := ""
		if n.ResolvedBy != nil {
			resolvedBy = n.ResolvedBy.Login
		}
		comments := make([]GitHubReviewComment, 0, len(n.Comments.Nodes))
		for _, cm := range n.Comments.Nodes {
			cLine := line
			if cm.Line != nil {
				cLine = *cm.Line
			} else if cm.OriginalLine != nil {
				cLine = *cm.OriginalLine
			}
			author := ""
			if cm.Author != nil {
				author = cm.Author.Login
			}
			comments = append(comments, GitHubReviewComment{
				ID:         cm.ID,
				DatabaseID: cm.DatabaseID,
				Author:     author,
				Body:       cm.Body,
				Path:       cm.Path,
				Line:       cLine,
				CreatedAt:  cm.CreatedAt,
			})
		}
		threads = append(threads, GitHubReviewThread{
			ID:                 n.ID,
			Path:               n.Path,
			Line:               line,
			DiffSide:           n.DiffSide,
			IsResolved:         n.IsResolved,
			ResolvedBy:         resolvedBy,
			ViewerCanResolve:   n.ViewerCanResolve,
			ViewerCanUnresolve: n.ViewerCanUnresolve,
			Comments:           comments,
		})
	}
	return threads, pr.ReviewDecision, nil
}

func (c *GitHubPRClient) fetchReviewThreadsREST(ctx context.Context, prBase string) ([]GitHubReviewThread, error) {
	var raw []struct {
		ID           int64  `json:"id"`
		NodeID       string `json:"node_id"`
		InReplyToID  int64  `json:"in_reply_to_id"`
		Path         string `json:"path"`
		Line         *int   `json:"line"`
		OriginalLine *int   `json:"original_line"`
		Side         string `json:"side"`
		Body         string `json:"body"`
		CreatedAt    string `json:"created_at"`
		User         struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, prBase+"/comments?per_page=100", nil, &raw); err != nil {
		return nil, err
	}
	index := make(map[int64]int)
	var threads []GitHubReviewThread
	for _, item := range raw {
		line := 0
		if item.Line != nil {
			line = *item.Line
		} else if item.OriginalLine != nil {
			line = *item.OriginalLine
		}
		comment := GitHubReviewComment{
			ID:         item.NodeID,
			DatabaseID: item.ID,
			Author:     item.User.Login,
			Body:       item.Body,
			Path:       item.Path,
			Line:       line,
			CreatedAt:  item.CreatedAt,
		}
		if item.InReplyToID != 0 {
			if idx, ok := index[item.InReplyToID]; ok {
				threads[idx].Comments = append(threads[idx].Comments, comment)
				continue
			}
		}
		threadID := item.NodeID
		if threadID == "" {
			threadID = "comment-" + strconv.FormatInt(item.ID, 10)
		}
		index[item.ID] = len(threads)
		threads = append(threads, GitHubReviewThread{
			ID:                 threadID,
			Path:               item.Path,
			Line:               line,
			DiffSide:           item.Side,
			ViewerCanResolve:   !c.readOnly,
			ViewerCanUnresolve: !c.readOnly,
			Comments:           []GitHubReviewComment{comment},
		})
	}
	return threads, nil
}

func (c *GitHubPRClient) CreateFileComment(ctx context.Context, repo GitHubRepoRef, number int, input GitHubFileCommentInput) (GitHubReviewComment, error) {
	if c.readOnly {
		return GitHubReviewComment{}, ErrGitHubReadOnly
	}
	body := strings.TrimSpace(input.Body)
	if repo.Owner == "" || repo.Repo == "" || number <= 0 || strings.TrimSpace(input.Path) == "" || body == "" || input.Line <= 0 {
		return GitHubReviewComment{}, fs.ErrInvalid
	}
	side := strings.ToUpper(strings.TrimSpace(input.Side))
	if side != "LEFT" && side != "RIGHT" {
		side = "RIGHT"
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls/%d/comments", c.apiBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), number)
	req := map[string]any{
		"body": body,
		"path": input.Path,
		"line": input.Line,
		"side": side,
	}
	if strings.TrimSpace(input.CommitID) != "" {
		req["commit_id"] = strings.TrimSpace(input.CommitID)
	}
	var created struct {
		ID        int64  `json:"id"`
		NodeID    string `json:"node_id"`
		Path      string `json:"path"`
		Line      *int   `json:"line"`
		Body      string `json:"body"`
		CreatedAt string `json:"created_at"`
		User      struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	if _, err := c.doJSON(ctx, http.MethodPost, endpoint, req, &created); err != nil {
		return GitHubReviewComment{}, err
	}
	line := input.Line
	if created.Line != nil {
		line = *created.Line
	}
	return GitHubReviewComment{
		ID:         created.NodeID,
		DatabaseID: created.ID,
		Author:     created.User.Login,
		Body:       created.Body,
		Path:       created.Path,
		Line:       line,
		CreatedAt:  created.CreatedAt,
	}, nil
}

func (c *GitHubPRClient) ReplyToReviewThread(ctx context.Context, repo GitHubRepoRef, number int, threadID string, replyToCommentID int64, body string) (GitHubReviewComment, error) {
	if c.readOnly {
		return GitHubReviewComment{}, ErrGitHubReadOnly
	}
	body = strings.TrimSpace(body)
	if repo.Owner == "" || repo.Repo == "" || number <= 0 || body == "" || (replyToCommentID <= 0 && strings.TrimSpace(threadID) == "") {
		return GitHubReviewComment{}, fs.ErrInvalid
	}
	if replyToCommentID > 0 {
		endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls/%d/comments/%d/replies",
			c.apiBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), number, replyToCommentID)
		var created struct {
			ID        int64  `json:"id"`
			NodeID    string `json:"node_id"`
			Path      string `json:"path"`
			Line      *int   `json:"line"`
			Body      string `json:"body"`
			CreatedAt string `json:"created_at"`
			User      struct {
				Login string `json:"login"`
			} `json:"user"`
		}
		if _, err := c.doJSON(ctx, http.MethodPost, endpoint, map[string]any{"body": body}, &created); err != nil {
			return GitHubReviewComment{}, err
		}
		line := 0
		if created.Line != nil {
			line = *created.Line
		}
		return GitHubReviewComment{
			ID:         created.NodeID,
			DatabaseID: created.ID,
			Author:     created.User.Login,
			Body:       created.Body,
			Path:       created.Path,
			Line:       line,
			CreatedAt:  created.CreatedAt,
		}, nil
	}
	const mutation = `mutation($threadId:ID!,$body:String!){
	  addPullRequestReviewThreadReply(input:{pullRequestReviewThreadId:$threadId,body:$body}){
	    comment{ id databaseId body path line createdAt author{ login } }
	  }
	}`
	var resp struct {
		Data struct {
			AddPullRequestReviewThreadReply struct {
				Comment struct {
					ID         string `json:"id"`
					DatabaseID int64  `json:"databaseId"`
					Body       string `json:"body"`
					Path       string `json:"path"`
					Line       *int   `json:"line"`
					CreatedAt  string `json:"createdAt"`
					Author     *struct {
						Login string `json:"login"`
					} `json:"author"`
				} `json:"comment"`
			} `json:"addPullRequestReviewThreadReply"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if _, err := c.doJSON(ctx, http.MethodPost, c.graphqlURL, map[string]any{
		"query":     mutation,
		"variables": map[string]any{"threadId": threadID, "body": body},
	}, &resp); err != nil {
		return GitHubReviewComment{}, err
	}
	if len(resp.Errors) > 0 {
		return GitHubReviewComment{}, &GitHubAPIError{StatusCode: http.StatusUnprocessableEntity, Message: resp.Errors[0].Message, Sentinel: ErrGitHubRejected}
	}
	cm := resp.Data.AddPullRequestReviewThreadReply.Comment
	line := 0
	if cm.Line != nil {
		line = *cm.Line
	}
	author := ""
	if cm.Author != nil {
		author = cm.Author.Login
	}
	return GitHubReviewComment{
		ID:         cm.ID,
		DatabaseID: cm.DatabaseID,
		Author:     author,
		Body:       cm.Body,
		Path:       cm.Path,
		Line:       line,
		CreatedAt:  cm.CreatedAt,
	}, nil
}

func (c *GitHubPRClient) SetReviewThreadResolved(ctx context.Context, threadID string, resolved bool) (bool, error) {
	if c.readOnly {
		return false, ErrGitHubReadOnly
	}
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return false, fs.ErrInvalid
	}
	mutation := `mutation($threadId:ID!){ unresolveReviewThread(input:{threadId:$threadId}){ thread{ id isResolved } } }`
	if resolved {
		mutation = `mutation($threadId:ID!){ resolveReviewThread(input:{threadId:$threadId}){ thread{ id isResolved } } }`
	}
	var resp struct {
		Data struct {
			ResolveReviewThread *struct {
				Thread struct {
					ID         string `json:"id"`
					IsResolved bool   `json:"isResolved"`
				} `json:"thread"`
			} `json:"resolveReviewThread"`
			UnresolveReviewThread *struct {
				Thread struct {
					ID         string `json:"id"`
					IsResolved bool   `json:"isResolved"`
				} `json:"thread"`
			} `json:"unresolveReviewThread"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if _, err := c.doJSON(ctx, http.MethodPost, c.graphqlURL, map[string]any{
		"query":     mutation,
		"variables": map[string]any{"threadId": threadID},
	}, &resp); err != nil {
		return false, err
	}
	if len(resp.Errors) > 0 {
		msg := resp.Errors[0].Message
		sentinel := ErrGitHubRejected
		if strings.Contains(strings.ToLower(msg), "forbidden") || strings.Contains(strings.ToLower(msg), "permission") {
			sentinel = ErrGitHubForbidden
		}
		return false, &GitHubAPIError{StatusCode: http.StatusForbidden, Message: msg, Sentinel: sentinel}
	}
	if resolved && resp.Data.ResolveReviewThread != nil {
		return resp.Data.ResolveReviewThread.Thread.IsResolved, nil
	}
	if !resolved && resp.Data.UnresolveReviewThread != nil {
		return resp.Data.UnresolveReviewThread.Thread.IsResolved, nil
	}
	return resolved, nil
}

func (c *GitHubPRClient) SubmitReview(ctx context.Context, repo GitHubRepoRef, number int, event GitHubReviewEvent, body string) (GitHubReview, error) {
	if c.readOnly {
		return GitHubReview{}, ErrGitHubReadOnly
	}
	if repo.Owner == "" || repo.Repo == "" || number <= 0 {
		return GitHubReview{}, fs.ErrInvalid
	}
	body = strings.TrimSpace(body)
	switch event {
	case GitHubReviewEventApprove:
	case GitHubReviewEventComment, GitHubReviewEventRequestChanges:
		if body == "" {
			return GitHubReview{}, fs.ErrInvalid
		}
	default:
		return GitHubReview{}, fs.ErrInvalid
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/pulls/%d/reviews", c.apiBase, url.PathEscape(repo.Owner), url.PathEscape(repo.Repo), number)
	req := map[string]any{
		"event": string(event),
		"body":  body,
	}
	var created struct {
		ID   int64 `json:"id"`
		User struct {
			Login string `json:"login"`
		} `json:"user"`
		State       string `json:"state"`
		Body        string `json:"body"`
		SubmittedAt string `json:"submitted_at"`
	}
	if _, err := c.doJSON(ctx, http.MethodPost, endpoint, req, &created); err != nil {
		return GitHubReview{}, err
	}
	return GitHubReview{
		ID:          created.ID,
		Author:      created.User.Login,
		State:       created.State,
		Body:        created.Body,
		SubmittedAt: created.SubmittedAt,
	}, nil
}

type GitPRCheckoutOptions struct {
	Remote      string
	Number      int
	HeadRef     string
	LocalBranch string
}

type GitPRCheckoutResult struct {
	Branch string
	Commit string
	Remote string
}

// GitCheckoutPullRequest fetches the pull request head from the selected remote
// and checks out a local review branch. It requires project trust and refuses
// to overwrite conflicting uncommitted working-tree changes.
func (f *Folder) GitCheckoutPullRequest(ctx context.Context, opts GitPRCheckoutOptions) (GitPRCheckoutResult, error) {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	ctx = f.GitOperationContext(ctx)
	if err := f.RequireTrust(); err != nil {
		return GitPRCheckoutResult{}, err
	}
	if opts.Number <= 0 || !ValidGitRemoteName(opts.Remote) {
		return GitPRCheckoutResult{}, fs.ErrInvalid
	}
	localBranch := strings.TrimSpace(opts.LocalBranch)
	if localBranch == "" {
		localBranch = fmt.Sprintf("pr/%d", opts.Number)
		if clean := sanitizePRBranchSuffix(opts.HeadRef); clean != "" {
			localBranch = fmt.Sprintf("pr/%d-%s", opts.Number, clean)
		}
	}
	if !ValidGitBranchName(localBranch) {
		return GitPRCheckoutResult{}, fs.ErrInvalid
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return GitPRCheckoutResult{}, err
	}
	conflictFiles, err := f.gitConflictFiles(ctx, "--unmerged")
	if err != nil {
		return GitPRCheckoutResult{}, err
	}
	operation, err := f.gitConflictContext(ctx, conflictFiles)
	if err != nil {
		return GitPRCheckoutResult{}, err
	}
	if operation.InProgress() || len(conflictFiles) > 0 {
		return GitPRCheckoutResult{}, ErrGitOperationInProgress
	}
	remotes, err := f.GitRemotes(ctx)
	if err != nil {
		return GitPRCheckoutResult{}, err
	}
	if !slices.ContainsFunc(remotes, func(r GitRemote) bool { return r.Name == opts.Remote }) {
		return GitPRCheckoutResult{}, ErrGitRemoteChanged
	}
	trackingRef := fmt.Sprintf("refs/remotes/%s/pr/%d", opts.Remote, opts.Number)
	prRefspec := fmt.Sprintf("+refs/pull/%d/head:%s", opts.Number, trackingRef)
	if _, err := f.git(ctx, "", "fetch", "--", opts.Remote, prRefspec); err != nil {
		headRef := strings.TrimSpace(opts.HeadRef)
		if headRef == "" || !ValidGitBranchName(headRef) {
			return GitPRCheckoutResult{}, err
		}
		fallbackSpec := fmt.Sprintf("+refs/heads/%s:%s", headRef, trackingRef)
		if _, fallbackErr := f.git(ctx, "", "fetch", "--", opts.Remote, fallbackSpec); fallbackErr != nil {
			return GitPRCheckoutResult{}, err
		}
	}
	if err := f.switchWithReview(ctx, []string{"switch", "-C", localBranch, "--", trackingRef}, GitCheckoutNormal, nil); err != nil {
		return GitPRCheckoutResult{}, err
	}
	commit, err := f.gitCommitID(ctx, "HEAD")
	if err != nil {
		return GitPRCheckoutResult{}, err
	}
	return GitPRCheckoutResult{Branch: localBranch, Commit: commit, Remote: opts.Remote}, nil
}

func sanitizePRBranchSuffix(headRef string) string {
	headRef = strings.TrimSpace(headRef)
	if headRef == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range headRef {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		case r == '/':
			b.WriteRune('-')
		}
	}
	out := strings.Trim(b.String(), "-.")
	if len(out) > 48 {
		out = strings.Trim(out[:48], "-.")
	}
	return out
}
