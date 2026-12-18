package workspace

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestParseGitHubRepositoriesUsesSelectedCloneProtocol(t *testing.T) {
	pages := `[[{"full_name":"team/app","description":" App description ","private":true,"fork":false,"archived":false,"clone_url":"https://github.com/team/app.git","ssh_url":"git@github.com:team/app.git"},{"full_name":"org/lib","description":"","fork":true,"archived":true,"clone_url":"https://github.com/org/lib.git","ssh_url":"git@github.com:org/lib.git"}]]`

	https, err := parseGitHubRepositories(pages, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(https) != 2 || https[0].NameWithOwner != "team/app" || https[0].Description != "App description" ||
		!https[0].Private || https[0].CloneURL != "https://github.com/team/app.git" || https[1].Description != "" || !https[1].Fork || !https[1].Archived {
		t.Fatalf("HTTPS repositories = %+v", https)
	}

	ssh, err := parseGitHubRepositories(pages, true)
	if err != nil {
		t.Fatal(err)
	}
	if ssh[1].CloneURL != "git@github.com:org/lib.git" {
		t.Fatalf("SSH clone URL = %q", ssh[1].CloneURL)
	}
}

func TestGitHubAccountRepositoriesRunsGitHubCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture uses a shell script")
	}
	bin := t.TempDir()
	gh := filepath.Join(bin, "gh")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = api ] && [ \"$2\" = user ]; then echo fixture-login; exit 0; fi\n" +
		"if [ \"$1\" = config ]; then echo ssh; exit 0; fi\n" +
		"if [ \"$1\" = api ]; then printf '%s\\n' '[[{\"full_name\":\"team/app\",\"clone_url\":\"https://github.com/team/app.git\",\"ssh_url\":\"git@github.com:team/app.git\"}]]'; exit 0; fi\n" +
		"exit 2\n"
	if err := os.WriteFile(gh, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	path := bin
	if existing := os.Getenv("PATH"); existing != "" {
		path += string(os.PathListSeparator) + existing
	}
	t.Setenv("PATH", path)

	result := GitHubAccountRepositories(context.Background())
	if result.Kind != GitHubRepositoriesReady || result.Login != "fixture-login" || len(result.Repos) != 1 ||
		result.Repos[0].CloneURL != "git@github.com:team/app.git" {
		t.Fatalf("GitHub CLI result = %+v", result)
	}
}
