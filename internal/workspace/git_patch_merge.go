package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func (f *Folder) gitApplyPatchWithMerge(ctx context.Context, patch string, args, paths []string) (GitPatchResult, error) {
	var result GitPatchResult
	indexArgs := append([]string{"ls-files", "--stage", "-z", "--"}, paths...)
	before, err := f.git(ctx, "", indexArgs...)
	if err != nil {
		return result, err
	}
	dir, err := os.MkdirTemp("", "nativeidea-patch-")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(dir)
	environment := []string{"GIT_INDEX_FILE=" + filepath.Join(dir, "index")}
	updateIndex := []string{"update-index", "-z", "--index-info"}
	if _, err := f.gitWithEnvironment(ctx, before, environment, updateIndex...); err != nil {
		return result, err
	}
	if _, err := f.gitWithEnvironment(ctx, "", environment, append([]string{"update-index", "--refresh", "--"}, paths...)...); err != nil {
		return result, err
	}
	if _, err := f.gitWithEnvironment(ctx, patch, environment, append(args, "--3way", "--check", "-")...); err != nil {
		return result, err
	}
	// Three-way apply implies --index. Run it against a temporary index so
	// clean applications preserve the user's staging state.
	_, applyErr := f.gitWithEnvironment(ctx, patch, environment, append(args, "--3way", "-")...)
	unmerged, err := f.gitWithEnvironment(ctx, "", environment, append([]string{"ls-files", "--unmerged", "-z", "--"}, paths...)...)
	if err != nil {
		return result, errors.Join(applyErr, err)
	}
	conflicts, err := parseGitConflictFiles(unmerged)
	if err != nil {
		return result, errors.Join(applyErr, err)
	}
	if len(conflicts) == 0 {
		return result, applyErr
	}
	current, err := f.git(ctx, "", indexArgs...)
	if err != nil {
		return result, err
	}
	if current != before {
		return result, ErrGitIndexChanged
	}
	var entries strings.Builder
	for _, file := range conflicts {
		writeGitConflictStages(&entries, file)
	}
	if _, err := f.git(ctx, entries.String(), updateIndex...); err != nil {
		return result, err
	}
	f.project.patchConflicts = append(f.project.patchConflicts, conflicts...)
	result.Conflicts = conflicts
	return result, nil
}

func writeGitConflictStages(index *strings.Builder, file GitConflictFile) {
	// Remove the stage-zero entry before installing the conflict stages.
	for _, stage := range file.stages {
		if stage.object != "" {
			fmt.Fprintf(index, "0 %s\t%s\x00", strings.Repeat("0", len(stage.object)), file.Path)
			break
		}
	}
	for i, stage := range file.stages {
		if stage.object != "" {
			fmt.Fprintf(index, "%s %s %d\t%s\x00", stage.mode, stage.object, i+1, file.Path)
		}
	}
}

func (f *Folder) retainGitPatchConflicts(files []GitConflictFile) {
	f.project.patchConflicts = slices.DeleteFunc(f.project.patchConflicts, func(file GitConflictFile) bool {
		return !slices.Contains(files, file)
	})
}
