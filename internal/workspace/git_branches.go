package workspace

import (
	"context"
	"errors"
	"io/fs"
	"strconv"
	"strings"
	"unicode"
)

var (
	ErrGitRefChanged       = errors.New("the Git reference changed")
	ErrGitRevisionNotFound = errors.New("the Git revision was not found")
)

type GitHead struct {
	Branch string
	Commit string // Abbreviated commit for a detached HEAD.
}

type GitRefKind int

const (
	GitLocalBranch GitRefKind = iota
	GitRemoteBranch
	GitTag
)

type GitRef struct {
	FullName string
	Name     string
	Tip      string
	Kind     GitRefKind
	Current  bool
	Upstream string
	Ahead    int
	Behind   int
}

func (f *Folder) GitHead(ctx context.Context) (GitHead, error) {
	if err := f.checkGitRoot(ctx); err != nil {
		return GitHead{}, err
	}
	name, err := f.git(ctx, "", "symbolic-ref", "--quiet", "HEAD")
	if err == nil {
		name = strings.TrimPrefix(strings.TrimRight(name, "\r\n"), "refs/heads/")
		return GitHead{Branch: name}, nil
	}
	commit, err := f.git(ctx, "", "rev-parse", "--short", "HEAD")
	return GitHead{Commit: strings.TrimSpace(commit)}, err
}

func (f *Folder) GitRefs(ctx context.Context) ([]GitRef, error) {
	if err := f.checkGitRoot(ctx); err != nil {
		return nil, err
	}
	output, err := f.gitWithEnvironment(ctx, "", []string{"LC_ALL=C"}, "for-each-ref", "--sort=refname",
		"--format=%(refname)%00%(objectname)%00%(HEAD)%00%(symref)%00%(upstream:short)%00%(upstream:track,nobracket)",
		"refs/heads", "refs/remotes", "refs/tags")
	if err != nil {
		return nil, err
	}
	var refs []GitRef
	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimSuffix(line, "\r")
		fields := strings.Split(line, "\x00")
		if len(fields) != 6 || fields[3] != "" {
			continue
		}
		ref := GitRef{FullName: fields[0], Tip: fields[1], Current: fields[2] == "*"}
		switch {
		case strings.HasPrefix(ref.FullName, "refs/heads/"):
			ref.Kind, ref.Name = GitLocalBranch, strings.TrimPrefix(ref.FullName, "refs/heads/")
			ref.Upstream = fields[4]
			ref.Ahead, ref.Behind = parseGitUpstreamTrack(fields[5])
		case strings.HasPrefix(ref.FullName, "refs/remotes/"):
			ref.Kind, ref.Name = GitRemoteBranch, strings.TrimPrefix(ref.FullName, "refs/remotes/")
		case strings.HasPrefix(ref.FullName, "refs/tags/"):
			ref.Kind, ref.Name = GitTag, strings.TrimPrefix(ref.FullName, "refs/tags/")
		default:
			continue
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

func parseGitUpstreamTrack(track string) (ahead, behind int) {
	track = strings.TrimSpace(track)
	if track == "" || track == "gone" {
		return 0, 0
	}
	for part := range strings.SplitSeq(track, ",") {
		direction, raw, ok := strings.Cut(strings.TrimSpace(part), " ")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || n < 0 {
			continue
		}
		switch direction {
		case "ahead":
			ahead = n
		case "behind":
			behind = n
		}
	}
	return ahead, behind
}

func validGitRevisionInput(rev string) bool {
	if rev == "" || rev[0] == '-' {
		return false
	}
	for _, r := range rev {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func (f *Folder) GitCheckoutRevision(ctx context.Context, rev string, mode GitCheckoutMode, reviewed *GitLocalChangesProblem) error {
	rev = strings.TrimSpace(rev)
	if !validGitRevisionInput(rev) {
		return ErrGitRevisionNotFound
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	if err := f.RequireTrust(); err != nil {
		return err
	}
	out, err := f.git(ctx, "", "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return ErrGitRevisionNotFound
	}
	commit := strings.TrimSpace(out)
	if !fullGitHash(commit) {
		return ErrGitRevisionNotFound
	}
	return f.switchWithReview(ctx, []string{"switch", "--detach", "--no-overwrite-ignore", "--", commit}, mode, reviewed)
}

func ValidGitBranchName(name string) bool {
	return !strings.EqualFold(name, "HEAD") && validGitRefName(name)
}

func validGitRefName(name string) bool {
	if name == "" || name == "@" || name[0] == '-' ||
		strings.HasSuffix(name, ".") || strings.Contains(name, "..") || strings.Contains(name, "@{") ||
		strings.ContainsAny(name, "~^:?*[\\") {
		return false
	}
	for _, r := range name {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

func (f *Folder) checkGitRef(ctx context.Context, ref GitRef) error {
	tip, err := f.git(ctx, "", "rev-parse", "--verify", "--end-of-options", ref.FullName)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || strings.TrimSpace(tip) != ref.Tip {
		return ErrGitRefChanged
	}
	return nil
}

func (f *Folder) GitCheckout(ctx context.Context, ref GitRef) error {
	return f.checkoutGitRef(ctx, ref, GitCheckoutNormal, nil)
}

func checkoutArguments(ref GitRef) ([]string, error) {
	args := []string{"switch", "--no-guess", "--no-overwrite-ignore"}
	switch ref.Kind {
	case GitLocalBranch:
		return append(args, "--", ref.Name), nil
	case GitRemoteBranch:
		return append(args, "--track", "--", ref.FullName), nil
	case GitTag:
		return append(args, "--detach", "--", ref.FullName), nil
	default:
		return nil, fs.ErrInvalid
	}
}

func (f *Folder) checkoutGitRef(ctx context.Context, ref GitRef, mode GitCheckoutMode, reviewed *GitLocalChangesProblem) error {
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	if err := f.checkGitRef(ctx, ref); err != nil {
		return err
	}
	if err := f.RequireTrust(); err != nil {
		return err
	}
	args, err := checkoutArguments(ref)
	if err != nil {
		return err
	}
	return f.switchWithReview(ctx, args, mode, reviewed)
}

func (f *Folder) GitCreateBranch(ctx context.Context, name string, source GitRef, checkout bool) error {
	if !ValidGitBranchName(name) {
		return fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	args := []string{"branch", "--no-track", "--", name}
	if checkout {
		args = []string{"switch", "--no-track", "-c", name, "--"}
	}
	if source.FullName != "" {
		if err := f.checkGitRef(ctx, source); err != nil {
			return err
		}
		args = append(args, source.Tip)
	}
	_, err := f.git(ctx, "", args...)
	return err
}

func (f *Folder) GitRenameBranch(ctx context.Context, ref GitRef, name string) error {
	if ref.Kind != GitLocalBranch || !ValidGitBranchName(name) {
		return fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	if err := f.checkGitRef(ctx, ref); err != nil {
		return err
	}
	_, err := f.git(ctx, "", "branch", "--move", "--", ref.Name, name)
	return err
}

func (f *Folder) GitDeleteBranch(ctx context.Context, ref GitRef) error {
	if ref.Kind != GitLocalBranch {
		return fs.ErrInvalid
	}
	f.project.saves.Lock()
	defer f.project.saves.Unlock()
	if err := f.checkGitRoot(ctx); err != nil {
		return err
	}
	if err := f.checkGitRef(ctx, ref); err != nil {
		return err
	}
	_, err := f.git(ctx, "", "branch", "--delete", "--", ref.Name)
	return err
}
