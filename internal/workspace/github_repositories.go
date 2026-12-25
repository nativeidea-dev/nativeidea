package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

type GitHubRepository struct {
	NameWithOwner string
	Description   string
	Private       bool
	Fork          bool
	Archived      bool
	CloneURL      string
}

type GitHubRepositories struct {
	Kind    string
	Login   string
	Repos   []GitHubRepository
	Message string
}

const (
	GitHubRepositoriesReady        = "ready"
	GitHubRepositoriesNotInstalled = "notInstalled"
	GitHubRepositoriesNotLoggedIn  = "notLoggedIn"
	GitHubRepositoriesError        = "error"
)

type githubAPIRepository struct {
	NameWithOwner string  `json:"full_name"`
	Description   *string `json:"description"`
	Private       bool    `json:"private"`
	Fork          bool    `json:"fork"`
	Archived      bool    `json:"archived"`
	CloneURL      string  `json:"clone_url"`
	SSHURL        string  `json:"ssh_url"`
}

func GitHubAccountRepositories(ctx context.Context) GitHubRepositories {
	gh, err := exec.LookPath("gh")
	if err != nil {
		return GitHubRepositories{Kind: GitHubRepositoriesNotInstalled}
	}

	login, err := runGitHubCLI(ctx, gh, "api", "user", "--jq", ".login")
	if err != nil {
		message := strings.TrimSpace(err.Error())
		if githubAuthenticationFailure(message) {
			return GitHubRepositories{Kind: GitHubRepositoriesNotLoggedIn, Message: message}
		}
		return GitHubRepositories{Kind: GitHubRepositoriesError, Message: message}
	}

	protocol, _ := runGitHubCLI(ctx, gh, "config", "get", "git_protocol", "--host", "github.com")
	useSSH := strings.EqualFold(strings.TrimSpace(protocol), "ssh")
	pages, err := runGitHubCLI(ctx, gh, "api", "user/repos?per_page=100&sort=pushed&affiliation=owner,collaborator,organization_member", "--paginate", "--slurp")
	if err != nil {
		message := strings.TrimSpace(err.Error())
		if githubAuthenticationFailure(message) {
			return GitHubRepositories{Kind: GitHubRepositoriesNotLoggedIn, Message: message}
		}
		return GitHubRepositories{Kind: GitHubRepositoriesError, Message: message}
	}

	repositories, err := parseGitHubRepositories(pages, useSSH)
	if err != nil {
		return GitHubRepositories{Kind: GitHubRepositoriesError, Message: fmt.Sprintf("unexpected gh output: %v", err)}
	}
	return GitHubRepositories{Kind: GitHubRepositoriesReady, Login: strings.TrimSpace(login), Repos: repositories}
}

func runGitHubCLI(ctx context.Context, executable string, args ...string) (string, error) {
	command := procutil.CommandContext(ctx, executable, args...)
	command.Dir = os.TempDir()
	command.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GIT_TERMINAL_PROMPT=0")
	command.WaitDelay = time.Second
	useProcessGroup(command)
	output, err := command.CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(output))
		if message == "" {
			message = err.Error()
		}
		return "", fmt.Errorf("%s", message)
	}
	return string(output), nil
}

func githubAuthenticationFailure(message string) bool {
	message = strings.ToLower(message)
	return strings.Contains(message, "not logged in") || strings.Contains(message, "not authenticated") ||
		strings.Contains(message, "authentication token") || strings.Contains(message, "bad credentials") ||
		strings.Contains(message, "http 401")
}

func parseGitHubRepositories(pages string, useSSH bool) ([]GitHubRepository, error) {
	var responses [][]githubAPIRepository
	if err := json.Unmarshal([]byte(pages), &responses); err != nil {
		return nil, err
	}
	repositories := make([]GitHubRepository, 0)
	for _, page := range responses {
		for _, repository := range page {
			cloneURL := repository.CloneURL
			if useSSH {
				cloneURL = repository.SSHURL
			}
			description := ""
			if repository.Description != nil {
				description = strings.TrimSpace(*repository.Description)
			}
			repositories = append(repositories, GitHubRepository{
				NameWithOwner: repository.NameWithOwner,
				Description:   description,
				Private:       repository.Private,
				Fork:          repository.Fork,
				Archived:      repository.Archived,
				CloneURL:      cloneURL,
			})
		}
	}
	return repositories, nil
}
