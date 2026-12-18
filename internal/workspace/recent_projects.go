package workspace

import (
	"context"
	"os"
	"path/filepath"
)

type RecentProjectDetails struct {
	Branch  string
	Missing bool
}

// InspectRecentProject checks the recorded directory and reads only its Git
// head. It does not enable project tooling or follow Git configuration.
func InspectRecentProject(ctx context.Context, path string) RecentProjectDetails {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return RecentProjectDetails{Missing: true}
	}
	if _, err := os.Lstat(filepath.Join(path, ".git")); err != nil {
		return RecentProjectDetails{}
	}
	root := &Folder{Path: path, Dir: ".", project: &project{path: path, info: info}}
	root.SetRestricted(true)
	head, err := root.GitHead(ctx)
	if err != nil {
		return RecentProjectDetails{}
	}
	if head.Branch != "" {
		return RecentProjectDetails{Branch: head.Branch}
	}
	return RecentProjectDetails{Branch: head.Commit}
}
