package workbench

import (
	"maps"
	"path/filepath"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

func (w *workbench) gitPatchMappingItems(cx *core.Scope, d *gitPatchDialog, repo *workspace.Folder, file workspace.GitPatchFile, candidates []workspace.GitPatchDirectoryMatch,
	mappings *core.Signal[map[string]workspace.GitPatchMapping]) []desktop.MenuItem {
	if file.Source == "" {
		return nil
	}
	if repo == nil {
		repo = d.tree.root
	}
	tr := locales.For(cx)
	mapping, manual := mappings.Get()[file.Source]
	if !manual {
		mapping = file.Mapping
	}
	set := func(mapping workspace.GitPatchMapping) {
		if !w.currentGitPatch(d) || d.busy.Get() {
			return
		}
		next := make(map[string]workspace.GitPatchMapping, len(mappings.Get())+1)
		maps.Copy(next, mappings.Get())
		if mapping == (workspace.GitPatchMapping{}) && len(candidates) == 0 {
			delete(next, file.Source)
		} else {
			next[file.Source] = mapping
		}
		mappings.Set(next)
	}
	resolve := func(path string, err error, use func(string)) {
		if !w.currentGitPatch(d) {
			return
		}
		if err != nil {
			d.message.Set(w.reason(err))
			return
		}
		if path == "" {
			return
		}
		relative, ok := gitPatchRepoPath(d.tree, repo, path)
		if !ok {
			d.message.Set(tr.GitPatchOutsideRoot())
			return
		}
		use(filepath.ToSlash(relative))
	}
	chooseDirectory := func() {
		root := repo.Path
		cx.PickDirectories(core.PickDirectoriesOptions{Title: tr.GitPatchMapDirectory(), Start: filepath.Join(root, mapping.Directory)},
			func(selection []core.Directory, err error) {
				path := ""
				if len(selection) > 0 {
					path = selection[0].Path
				}
				resolve(path, err, func(relative string) {
					mapping.File, mapping.Directory = "", relative
					set(mapping)
				})
			})
	}
	chooseFile := func() {
		cx.PickFiles(core.PickFilesOptions{Title: tr.GitPatchSelectBase(), Start: filepath.Join(repo.Path, filepath.Dir(file.Path))},
			func(selection []core.File, err error) {
				path := ""
				if len(selection) > 0 {
					path = selection[0].Path
				}
				resolve(path, err, func(relative string) { set(workspace.GitPatchMapping{File: relative}) })
			})
	}
	strip := func(n int) func() {
		return func() {
			updated := mapping
			updated.Strip = n
			set(updated)
		}
	}
	canStrip := mapping.File == "" && mapping.Strip < file.MaxStrip
	canRestore := mapping.File == "" && mapping.Strip > 0
	mapDirectory := desktop.MenuItem{Label: tr.GitPatchMapDirectory(), OnSelect: chooseDirectory}
	if len(candidates) > 0 {
		mapDirectory.OnSelect = nil
		for _, candidate := range candidates {
			mapDirectory.Items = append(mapDirectory.Items, desktop.MenuItem{Label: candidate.Path,
				Checked: candidate.Mapping == mapping, OnSelect: func() { set(candidate.Mapping) }})
		}
		mapDirectory.Items = append(mapDirectory.Items, desktop.MenuItem{Separator: true},
			desktop.MenuItem{Label: tr.GitPatchChooseDirectory(), OnSelect: chooseDirectory})
	}
	return []desktop.MenuItem{
		{Label: tr.GitPatchSelectBase(), Disabled: file.Original != "", OnSelect: chooseFile},
		mapDirectory,
		{Separator: true},
		{Label: tr.GitPatchRemoveDirectory(), Disabled: !canStrip, OnSelect: strip(mapping.Strip + 1)},
		{Label: tr.GitPatchRemoveAllDirectories(), Disabled: !canStrip, OnSelect: strip(file.MaxStrip)},
		{Label: tr.GitPatchRestoreDirectory(), Disabled: !canRestore, OnSelect: strip(max(0, mapping.Strip-1))},
		{Label: tr.GitPatchRestoreAllDirectories(), Disabled: !canRestore, OnSelect: strip(0)},
		{Label: tr.GitPatchResetMapping(), Disabled: mapping == (workspace.GitPatchMapping{}), OnSelect: func() { set(workspace.GitPatchMapping{}) }},
	}
}

func gitPatchRepoPath(tree *projectTree, repo *workspace.Folder, path string) (string, bool) {
	roots := []string{repo.Path}
	if repo == tree.root && tree.canonical != "" {
		roots = append(roots, tree.canonical)
	} else if canonical, err := repo.CanonicalPath(); err == nil && canonical != "" {
		roots = append(roots, canonical)
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		relative, err := filepath.Rel(root, path)
		if err == nil && filepath.IsLocal(relative) {
			return relative, true
		}
	}
	return "", false
}
