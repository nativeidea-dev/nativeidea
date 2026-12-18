package workspace

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
)

type GitPatchDirectoryMatch struct {
	Path    string
	Mapping GitPatchMapping
}

func (f *Folder) GitReviewPatch(ctx context.Context, patch string, options GitPatchOptions) (GitPatchReview, error) {
	review, err := f.reviewGitPatch(ctx, patch, options)
	if err != nil || !options.Discover {
		return review, err
	}
	matches, err := f.gitPatchDirectoryMatches(ctx, review, options.Mappings)
	if err != nil {
		return GitPatchReview{}, err
	}
	targets := make(map[string]int, len(review.files))
	for _, file := range review.files {
		if candidates := matches[file.Source]; len(candidates) == 1 {
			targets[mapGitPatchPath(file.Path, candidates[0].Mapping)]++
		} else {
			targets[file.Path]++
		}
	}
	manual := options.Mappings
	mappings := make(map[string]GitPatchMapping, len(manual)+len(matches))
	maps.Copy(mappings, manual)
	for _, file := range review.files {
		if candidates := matches[file.Source]; len(candidates) == 1 {
			candidate := candidates[0]
			if targets[mapGitPatchPath(file.Path, candidate.Mapping)] == 1 {
				mappings[file.Source] = candidate.Mapping
			}
		}
	}
	inferNewPatchFileMappings(review.files, mappings)
	if len(mappings) != len(manual) {
		options.Mappings = mappings
		review, err = f.reviewGitPatch(ctx, patch, options)
	}
	review.matches = matches
	return review, err
}

func inferNewPatchFileMappings(files []GitPatchFile, mappings map[string]GitPatchMapping) {
	directories := make(map[string]string)
	reserved := make(map[string]bool)
	for _, file := range files {
		if mapping, mapped := mappings[file.Source]; mapped && mapping.File == "" && mapping != (GitPatchMapping{}) {
			if file.Mapping == mapping {
				reserved[file.Path] = true
				continue
			}
			destination := mapGitPatchPath(file.Path, mapping)
			reserved[destination] = true
			sourceDir, destinationDir := path.Dir(file.Path), path.Dir(destination)
			if prior, exists := directories[sourceDir]; exists && prior != destinationDir {
				destinationDir = ""
			}
			directories[sourceDir] = destinationDir
		} else {
			reserved[file.Path] = true
		}
	}
	for _, file := range files {
		if _, explicit := mappings[file.Source]; !file.AddsFile || explicit {
			continue
		}
		directory := directories[path.Dir(file.Path)]
		destination := path.Join(directory, path.Base(file.Path))
		if directory == "" || reserved[destination] {
			continue
		}
		reserved[destination] = true
		mappings[file.Source] = GitPatchMapping{Directory: directory, Strip: strings.Count(file.Path, "/")}
	}
}

func (f *Folder) gitPatchDirectoryMatches(ctx context.Context, review GitPatchReview, manual map[string]GitPatchMapping) (map[string][]GitPatchDirectoryMatch, error) {
	root, err := f.project.open()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	type missingFile struct {
		file GitPatchFile
		path string
	}
	var missing []missingFile
	byName := make(map[string][]string)
	for _, file := range review.files {
		if _, overridden := manual[file.Source]; file.Problem == "" || overridden {
			continue
		}
		source := file.Path
		if file.Original != "" {
			source = file.Original
		}
		if _, err := root.Lstat(source); errors.Is(err, fs.ErrNotExist) {
			missing = append(missing, missingFile{file: file, path: source})
			byName[path.Base(source)] = nil
		}
	}
	if len(missing) == 0 {
		return nil, nil
	}
	paths, err := f.git(ctx, "", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	for entry := range strings.SplitSeq(paths, "\x00") {
		name := path.Base(entry)
		if matches, wanted := byName[name]; wanted && validConflictPath(entry) {
			byName[name] = append(matches, entry)
		}
	}
	for name, paths := range byName {
		slices.Sort(paths)
		byName[name] = slices.Compact(paths)
	}
	options := GitPatchOptions{Strip: 1, Reverse: review.options.Reverse}
	args := append(gitPatchArgs(options), "--check", "-")
	matches := make(map[string][]GitPatchDirectoryMatch)
	for _, entry := range missing {
		best := -1
		for _, candidate := range byName[path.Base(entry.path)] {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			mapping, score := matchingPatchDirectory(entry.path, candidate)
			if score < best || mapping.Strip > entry.file.MaxStrip {
				continue
			}
			if info, err := root.Lstat(candidate); err != nil || !info.Mode().IsRegular() {
				continue
			}
			mapped, err := mapGitPatchFile(entry.file, mapping, options.Reverse)
			if err != nil {
				continue
			}
			if _, err := f.git(ctx, mapped.Diff, args...); err != nil {
				continue
			}
			if score > best {
				matches[entry.file.Source] = nil
				best = score
			}
			matches[entry.file.Source] = append(matches[entry.file.Source], GitPatchDirectoryMatch{Path: candidate, Mapping: mapping})
		}
	}
	return matches, ctx.Err()
}

func matchingPatchDirectory(source, candidate string) (GitPatchMapping, int) {
	before, after := strings.Split(source, "/"), strings.Split(candidate, "/")
	common := 0
	for common < min(len(before), len(after)) && before[len(before)-1-common] == after[len(after)-1-common] {
		common++
	}
	return GitPatchMapping{Directory: strings.Join(after[:len(after)-common], "/"), Strip: len(before) - common}, common
}
