package workspace

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
)

// ScopeFiles lists regular project files matching a named scope's expression.
func (f *Folder) ScopeFiles(ctx context.Context, scope ScopeContext, expression string, limit int) (files []string, truncated bool, err error) {
	if strings.TrimSpace(expression) == "" {
		return nil, false, nil
	}
	pattern, err := ParseScope(expression)
	if err != nil {
		return nil, false, err
	}
	root, err := f.project.open()
	if err != nil {
		return nil, false, err
	}
	defer root.Close()
	err = walkSearchFiles(ctx, root, ".", f.project.fileRules(), false, func(name string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		relative := filepath.ToSlash(name)
		if !pattern.matches(relative, scope.moduleOf(relative, filepath.Join(f.Path, name))) {
			return nil
		}
		files = append(files, name)
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	slices.Sort(files)
	if len(files) > max(limit, 0) {
		return files[:max(limit, 0)], true, nil
	}
	return files, false, nil
}
