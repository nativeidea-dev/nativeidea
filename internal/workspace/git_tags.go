package workspace

import (
	"context"
	"fmt"
	"io/fs"
	"slices"
	"strings"
)

func ValidGitTagName(name string) bool { return validGitRefName(name) }

func validGitTag(ref GitRef) bool {
	return ref.Kind == GitTag && ValidGitTagName(ref.Name) && ref.FullName == "refs/tags/"+ref.Name && fullGitHash(ref.Tip)
}

// GitCreateTag creates a tag or replaces the exact tag object the user reviewed.
func (f *Folder) GitCreateTag(ctx context.Context, name, revision, message, previous string) error {
	if !ValidGitTagName(name) || strings.ContainsRune(message, 0) || previous != "" && !fullGitHash(previous) {
		return fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	if revision = strings.TrimSpace(revision); revision == "" {
		revision = "HEAD"
	}
	commit, err := f.gitCommitID(ctx, revision)
	if err != nil {
		return err
	}
	if !fullGitHash(commit) {
		return fs.ErrInvalid
	}
	object := commit
	if message != "" {
		identity, err := f.git(ctx, "", "var", "GIT_COMMITTER_IDENT")
		if err != nil {
			return err
		}
		if !strings.HasSuffix(message, "\n") {
			message += "\n"
		}
		tag := fmt.Sprintf("object %s\ntype commit\ntag %s\ntagger %s\n\n%s", commit, name, strings.TrimRight(identity, "\r\n"), message)
		object, err = f.git(ctx, tag, "mktag")
		if err != nil {
			return err
		}
		object = strings.TrimSpace(object)
		if !fullGitHash(object) {
			return fs.ErrInvalid
		}
	}
	ref := "refs/tags/" + name
	expected := previous
	if expected == "" {
		expected = strings.Repeat("0", len(commit))
	}
	_, err = f.git(ctx, "", "update-ref", "--no-deref", ref, object, expected)
	if err != nil && ctx.Err() == nil {
		current, _ := f.git(ctx, "", "rev-parse", "--verify", "--end-of-options", ref)
		if strings.TrimSpace(current) != previous {
			return ErrGitRefChanged
		}
	}
	return err
}

func (f *Folder) GitDeleteTag(ctx context.Context, ref GitRef) error {
	return f.changeGitTagRef(ctx, ref, true)
}

func (f *Folder) GitRestoreTag(ctx context.Context, ref GitRef) error {
	return f.changeGitTagRef(ctx, ref, false)
}

func (f *Folder) changeGitTagRef(ctx context.Context, ref GitRef, remove bool) error {
	if !validGitTag(ref) {
		return fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return err
	}
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	args := []string{"update-ref", "--no-deref"}
	expected := ref.Tip
	if remove {
		args = append(args, "-d", ref.FullName, expected)
	} else {
		args = append(args, ref.FullName, ref.Tip, strings.Repeat("0", len(ref.Tip)))
		expected = ""
	}
	_, err := f.git(ctx, "", args...)
	if err != nil && ctx.Err() == nil {
		current, _ := f.git(ctx, "", "rev-parse", "--verify", "--end-of-options", ref.FullName)
		if strings.TrimSpace(current) != expected {
			return ErrGitRefChanged
		}
	}
	return err
}

type GitTagRemote struct {
	GitRemote
	pushURLs string
}

func (f *Folder) GitTagRemotes(ctx context.Context) ([]GitTagRemote, error) {
	remotes, err := f.GitRemotes(ctx)
	if err != nil {
		return nil, err
	}
	var result []GitTagRemote
	for _, remote := range remotes {
		if !ValidGitRemoteName(remote.Name) {
			continue
		}
		urls, err := f.git(ctx, "", "remote", "get-url", "--push", "--all", "--", remote.Name)
		if err != nil {
			return nil, err
		}
		if urls != "" {
			result = append(result, GitTagRemote{GitRemote: remote, pushURLs: urls})
		}
	}
	return result, nil
}

func (f *Folder) GitPushTag(ctx context.Context, ref GitRef, remote GitTagRemote) error {
	return f.gitWriteRemoteTag(ctx, ref, remote, false)
}

func (f *Folder) GitDeleteRemoteTag(ctx context.Context, ref GitRef, remote GitTagRemote) error {
	return f.gitWriteRemoteTag(ctx, ref, remote, true)
}

func (f *Folder) gitWriteRemoteTag(ctx context.Context, ref GitRef, remote GitTagRemote, remove bool) error {
	if !validGitTag(ref) || !ValidGitRemoteName(remote.Name) || remote.pushURLs == "" {
		return fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.RequireTrust(); err != nil {
		return err
	}
	found, err := f.GitTagRemotes(ctx)
	if err != nil {
		return err
	}
	if !slices.Contains(found, remote) {
		return ErrGitRemoteChanged
	}
	args := []string{"push", "--no-follow-tags", "--no-mirror"}
	source := ref.Tip
	if remove {
		args = append(args, "--force-with-lease="+ref.FullName+":"+ref.Tip)
		source = ""
	} else if err := f.checkGitRef(ctx, ref); err != nil {
		return err
	}
	_, err = f.gitWithEnvironment(ctx, "", []string{"GIT_TERMINAL_PROMPT=0"},
		append(args, "--", remote.Name, source+":"+ref.FullName)...)
	return err
}
