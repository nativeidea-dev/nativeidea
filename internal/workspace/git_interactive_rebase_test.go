package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitInteractiveRebaseReviewAutosquashAndRewrite(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		command := exec.Command("git", args...)
		command.Dir = root
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
		return string(output)
	}
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	git("config", "user.name", "NativeIDEA Fixture")
	git("config", "user.email", "fixture@example.invalid")
	git("config", "commit.gpgsign", "false")
	write("base.txt", "base\n")
	git("add", ".")
	git("commit", "-qm", "Baseline")
	base := strings.TrimSpace(git("rev-parse", "HEAD"))
	write("first.txt", "first\n")
	git("add", ".")
	git("commit", "-qm", "Add first")
	first := strings.TrimSpace(git("rev-parse", "HEAD"))
	write("second.txt", "second\n")
	git("add", ".")
	git("commit", "-qm", "Add second")
	second := strings.TrimSpace(git("rev-parse", "HEAD"))
	write("third.txt", "third\n")
	git("add", ".")
	git("commit", "-qm", "fixup! Add first")
	fixup := strings.TrimSpace(git("rev-parse", "HEAD"))
	write("fourth.txt", "fourth\n")
	git("add", ".")
	git("commit", "-qm", "Add fourth")
	fourth := strings.TrimSpace(git("rev-parse", "HEAD"))

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	folder.SetRestricted(false)
	review, err := folder.GitReviewInteractiveRebase(context.Background(), first)
	if err != nil {
		t.Fatal(err)
	}
	plan := review.InitialPlan()
	want := []string{first, fixup, second, fourth}
	for i, entry := range plan {
		if entry.Commit.Hash != want[i] {
			t.Fatalf("autosquash plan[%d] = %s, want %s", i, entry.Commit.Hash, want[i])
		}
	}
	if plan[1].Action != GitRebaseFixup {
		t.Fatalf("autosquash action = %q, want fixup", plan[1].Action)
	}
	invalid := append([]GitInteractiveRebaseEntry(nil), plan...)
	invalid[0].Action = GitRebaseDrop
	invalid[1].Action = GitRebaseDrop
	invalid[2].Action = GitRebaseDrop
	invalid[3].Action = GitRebaseDrop
	if validGitInteractiveRebasePlan(invalid, review.commits) {
		t.Fatal("accepted a plan that drops every commit")
	}

	// Keep the automatically positioned fixup, squash the fourth commit into
	// the first commit and reword the second after moving it below the fixup.
	plan[3], plan[2] = plan[2], plan[3]
	plan[2].Action = GitRebaseSquash
	plan[3].Action = GitRebaseReword
	plan[3].Message = "Edited second\n\nReviewed body."
	if !validGitInteractiveRebasePlan(plan, review.commits) {
		t.Fatal("rejected a valid reordered rebase plan")
	}
	t.Setenv("GIT_EDITOR", "true")
	t.Setenv("GIT_SEQUENCE_EDITOR", "true")
	if err := folder.GitInteractiveRebase(context.Background(), review, plan); err != nil {
		t.Fatal(err)
	}
	messages := strings.TrimSpace(git("log", "--reverse", "--format=%s", base+"..HEAD"))
	lines := strings.Split(messages, "\n")
	if len(lines) != 2 || lines[0] != "Add first" || lines[1] != "Edited second" {
		t.Fatalf("rebased messages = %q", messages)
	}
	if message := git("show", "-s", "--format=%B", "HEAD"); !strings.Contains(message, "Reviewed body.") {
		t.Fatalf("rewritten commit body = %q", message)
	}
	if got := git("show", "HEAD:first.txt"); got != "first\n" {
		t.Fatalf("first commit content = %q", got)
	}
	if got := git("show", "HEAD:third.txt"); got != "third\n" {
		t.Fatalf("autosquashed fixup content = %q", got)
	}
	if got := git("show", "HEAD~1:fourth.txt"); got != "fourth\n" {
		t.Fatalf("squashed commit content = %q", got)
	}
	if got := git("rev-parse", "HEAD~1^"); strings.TrimSpace(got) != base {
		t.Fatalf("new root parent = %q, want %q", got, base)
	}

	missing, err := folder.GitReviewInteractiveRebase(context.Background(), second)
	if err == nil || !errors.Is(err, ErrGitInteractiveRebaseNotOnBranch) {
		t.Fatalf("review of rewritten commit returned %+v, %v", missing, err)
	}
}
