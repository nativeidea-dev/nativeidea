package workspace

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseGitUpstreamTrack(t *testing.T) {
	tests := []struct {
		track          string
		ahead, behind int
	}{
		{"", 0, 0},
		{"gone", 0, 0},
		{"ahead 3", 3, 0},
		{"behind 9", 0, 9},
		{"ahead 2, behind 4", 2, 4},
		{"behind 5, ahead 1", 1, 5},
		{"ahead -1, behind abc", 0, 0},
	}
	for _, tc := range tests {
		ahead, behind := parseGitUpstreamTrack(tc.track)
		if ahead != tc.ahead || behind != tc.behind {
			t.Errorf("parseGitUpstreamTrack(%q) = (%d, %d), want (%d, %d)", tc.track, ahead, behind, tc.ahead, tc.behind)
		}
	}
}

func TestGitRefsUpstreamAheadBehindAndCheckoutRevision(t *testing.T) {
	ctx := t.Context()
	remote := t.TempDir()
	local := t.TempDir()

	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{"--literal-pathspecs"}, args...)...)
		cmd.Dir, cmd.Env = dir, gitEnvironment()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(dir, rel, content string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	runGit(remote, "init", "--bare", "-q", "-b", "main")
	runGit(local, "init", "-q", "-b", "main")
	runGit(local, "config", "user.name", "Fixture")
	runGit(local, "config", "user.email", "fixture@example.test")
	runGit(local, "config", "commit.gpgsign", "false")
	runGit(local, "remote", "add", "origin", remote)

	write(local, "app.txt", "v1\n")
	runGit(local, "add", "app.txt")
	runGit(local, "commit", "-qm", "Initial")
	initialHash := runGit(local, "rev-parse", "HEAD")
	runGit(local, "tag", "v1.0")
	runGit(local, "push", "-qu", "origin", "main")

	// Create a second commit and push so main can be reset behind origin/main.
	write(local, "app.txt", "v2\n")
	runGit(local, "commit", "-qam", "Remote ahead 1")
	write(local, "app.txt", "v3\n")
	runGit(local, "commit", "-qam", "Remote ahead 2")
	runGit(local, "push", "-q", "origin", "main")

	// Create diverged branch tracking origin/main: 1 ahead, 2 behind.
	runGit(local, "switch", "-qc", "diverged", initialHash)
	runGit(local, "branch", "--set-upstream-to=origin/main", "diverged")
	write(local, "local.txt", "local only\n")
	runGit(local, "add", "local.txt")
	runGit(local, "commit", "-qm", "Local diverged commit")

	// Reset main back 2 commits behind origin/main.
	runGit(local, "switch", "-q", "main")
	runGit(local, "reset", "--hard", "-q", initialHash)

	// Create untracked local branch with no upstream.
	runGit(local, "branch", "scratch")

	folder, err := OpenFolder(local)
	if err != nil {
		t.Fatal(err)
	}

	checkRefs := func(mode string) {
		t.Helper()
		refs, err := folder.GitRefs(ctx)
		if err != nil {
			t.Fatalf("%s: GitRefs: %v", mode, err)
		}
		byName := make(map[string]GitRef)
		for _, ref := range refs {
			if ref.Kind == GitLocalBranch {
				byName[ref.Name] = ref
			}
		}
		mainRef := byName["main"]
		if !mainRef.Current || mainRef.Upstream != "origin/main" || mainRef.Ahead != 0 || mainRef.Behind != 2 {
			t.Fatalf("%s: main ref = %+v, want Current=true Upstream=origin/main Ahead=0 Behind=2", mode, mainRef)
		}
		divRef := byName["diverged"]
		if divRef.Current || divRef.Upstream != "origin/main" || divRef.Ahead != 1 || divRef.Behind != 2 {
			t.Fatalf("%s: diverged ref = %+v, want Current=false Upstream=origin/main Ahead=1 Behind=2", mode, divRef)
		}
		scratchRef := byName["scratch"]
		if scratchRef.Upstream != "" || scratchRef.Ahead != 0 || scratchRef.Behind != 0 {
			t.Fatalf("%s: scratch ref = %+v, want empty upstream and 0 counts", mode, scratchRef)
		}
	}
	checkRefs("trusted")
	folder.SetRestricted(true)
	checkRefs("restricted")
	folder.SetRestricted(false)

	// Verify GitLog supports incoming and outgoing commit ranges.
	incoming, err := folder.GitLog(ctx, "main..origin/main", "", "", 20)
	if err != nil || len(incoming) != 2 {
		t.Fatalf("incoming GitLog = %d commits (err=%v), want 2", len(incoming), err)
	}
	outgoing, err := folder.GitLog(ctx, "origin/main..diverged", "", "", 20)
	if err != nil || len(outgoing) != 1 || outgoing[0].Subject != "Local diverged commit" {
		t.Fatalf("outgoing GitLog = %+v (err=%v), want 1 commit", outgoing, err)
	}

	// Verify GitResolveRevision and GitCheckoutRevision.
	resolved, err := folder.GitResolveRevision(ctx, "v1.0")
	if err != nil || resolved.Commit != initialHash {
		t.Fatalf("GitResolveRevision(v1.0) = (%+v, %v), want %q", resolved, err, initialHash)
	}
	if err := folder.GitCheckoutRevision(ctx, "no-such-revision-xyz", GitCheckoutNormal, nil); !errors.Is(err, ErrGitRevisionNotFound) {
		t.Fatalf("GitCheckoutRevision(missing) err = %v, want ErrGitRevisionNotFound", err)
	}
	if err := folder.GitCheckoutRevision(ctx, "--help", GitCheckoutNormal, nil); !errors.Is(err, ErrGitRevisionNotFound) {
		t.Fatalf("GitCheckoutRevision(--help) err = %v, want ErrGitRevisionNotFound", err)
	}
	if err := folder.GitCheckoutRevision(ctx, "origin/main~1", GitCheckoutNormal, nil); err != nil {
		t.Fatalf("GitCheckoutRevision(origin/main~1): %v", err)
	}
	head, err := folder.GitHead(ctx)
	if err != nil || head.Branch != "" || head.Commit == "" {
		t.Fatalf("GitHead after checkout revision = %+v (err=%v), want detached HEAD", head, err)
	}
}
