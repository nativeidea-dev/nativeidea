package workbench

import (
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) gitAnyRepositoryRequired(tr locales.Messages) string {
	tree := w.project.Get()
	if tree == nil {
		return tr.RequiresProject()
	}
	if tree.git.head.Get() == nil && len(tree.git.roots.Get()) == 0 {
		return tr.NoGitRepository()
	}
	return ""
}

func (w *workbench) gitMultiRootWriteReason(tr locales.Messages) string {
	if why := w.gitAnyRepositoryRequired(tr); why != "" {
		return why
	}
	if why := w.trustedProjectReason(tr); why != "" {
		return why
	}
	if w.project.Get().git.busy.Get() {
		return tr.GitOperationInProgress()
	}
	return ""
}

func (w *workbench) gitIntegrationReason(tr locales.Messages) string {
	if why := w.gitMultiRootWriteReason(tr); why != "" {
		return why
	}
	tree := w.project.Get()
	if len(tree.git.roots.Get()) <= 1 {
		state := tree.git.conflicts.Get()
		if state.context.InProgress() || state.unresolved > 0 {
			return tr.GitOperationInProgress()
		}
	}
	return ""
}

func gitEffectiveRoots(tree *projectTree) []workspace.GitRoot {
	if roots := tree.git.roots.Get(); len(roots) > 0 {
		return roots
	}
	return []workspace.GitRoot{{Relative: ".", Path: tree.root.Path}}
}

func gitRootDisplayLabel(tree *projectTree, root workspace.GitRoot, all []workspace.GitRoot) string {
	if root.Relative != "." {
		return root.Relative
	}
	base := filepath.Base(tree.root.Path)
	if slices.ContainsFunc(all, func(other workspace.GitRoot) bool {
		return other.Relative != "." && other.Relative == base
	}) {
		return base + " (.)"
	}
	return base
}

func gitRootOptions(tree *projectTree, roots []workspace.GitRoot) []ui.Option[string] {
	options := make([]ui.Option[string], 0, len(roots))
	for _, root := range roots {
		options = append(options, ui.Option[string]{
			Value:   root.Relative,
			Label:   gitRootDisplayLabel(tree, root, roots),
			Leading: icons.View(icons.Folder, 14, ui.Inherited),
		})
	}
	return options
}

func (w *workbench) initialGitRoot(tree *projectTree, roots []workspace.GitRoot) string {
	if len(roots) == 0 {
		return "."
	}
	if tab := w.active.Get(); tab != nil && tab.disk != nil {
		if matched := workspace.ContainingGitRoot(roots, tab.path.Get()); matched != "" {
			return matched
		}
	}
	return roots[0].Relative
}

func gitProjectPathForRepo(tree *projectTree, repo *workspace.Folder, repoPath string) string {
	if tree == nil || repo == nil || repo == tree.root {
		return repoPath
	}
	rel, ok := tree.root.GitRootRelativePath(repo)
	if !ok || rel == "." || rel == "" {
		return repoPath
	}
	return path.Join(rel, filepath.ToSlash(repoPath))
}

func resolveFileGitRoot(tree *projectTree, projectPath string) (rootRel, repoRel string, ok bool) {
	if tree == nil {
		return "", "", false
	}
	clean := path.Clean(filepath.ToSlash(strings.TrimSpace(projectPath)))
	if clean == "" || clean == "." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		return "", "", false
	}
	roots := tree.git.roots.Get()
	best := ""
	bestLen := -1
	for _, root := range roots {
		if root.Relative == "." {
			if bestLen < 0 {
				best, bestLen = ".", 0
			}
			continue
		}
		if clean == root.Relative || strings.HasPrefix(clean, root.Relative+"/") {
			if len(root.Relative) > bestLen {
				best, bestLen = root.Relative, len(root.Relative)
			}
		}
	}
	if best == "" {
		if len(roots) == 0 && tree.git.head.Get() != nil {
			return ".", clean, true
		}
		return "", "", false
	}
	if best == "." {
		return ".", clean, true
	}
	rel := strings.TrimPrefix(clean, best+"/")
	if rel == "" || rel == best {
		return "", "", false
	}
	return best, rel, true
}
