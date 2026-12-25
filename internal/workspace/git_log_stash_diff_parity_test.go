package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func initTestGitRepo(t *testing.T, dir string) {
	t.Helper()
	initGitTestRepo(t, dir)
}

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return runGitFixtureCmd(t, dir, args...)
}

func runGitCmdWithEnv(t *testing.T, dir string, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return string(out)
}

func TestGitLogWithOptionsFiltersAndSorting(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	initTestGitRepo(t, root)

	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeFile("alpha/a.txt", "a1\n")
	runGitCmd(t, root, "add", ".")
	runGitCmdWithEnv(t, root, []string{
		"GIT_AUTHOR_NAME=Alice", "GIT_AUTHOR_EMAIL=alice@example.com",
		"GIT_AUTHOR_DATE=2025-01-10T10:00:00Z", "GIT_COMMITTER_DATE=2025-01-10T10:00:00Z",
	}, "commit", "-qm", "Alpha initial 100")

	writeFile("beta/b.txt", "b1\n")
	runGitCmd(t, root, "add", ".")
	runGitCmdWithEnv(t, root, []string{
		"GIT_AUTHOR_NAME=Bob", "GIT_AUTHOR_EMAIL=bob@example.com",
		"GIT_AUTHOR_DATE=2025-06-15T10:00:00Z", "GIT_COMMITTER_DATE=2025-06-15T10:00:00Z",
	}, "commit", "-qm", "BETA feature 200")

	runGitCmd(t, root, "switch", "-qc", "side")
	writeFile("side.txt", "side\n")
	runGitCmd(t, root, "add", ".")
	runGitCmdWithEnv(t, root, []string{
		"GIT_AUTHOR_NAME=Alice", "GIT_AUTHOR_EMAIL=alice@example.com",
		"GIT_AUTHOR_DATE=2025-07-01T10:00:00Z", "GIT_COMMITTER_DATE=2025-07-01T10:00:00Z",
	}, "commit", "-qm", "Side branch work")
	runGitCmd(t, root, "switch", "-q", "main")
	runGitCmdWithEnv(t, root, []string{
		"GIT_AUTHOR_NAME=Alice", "GIT_AUTHOR_EMAIL=alice@example.com",
		"GIT_AUTHOR_DATE=2025-07-02T10:00:00Z", "GIT_COMMITTER_DATE=2025-07-02T10:00:00Z",
	}, "merge", "--no-ff", "-m", "Merge side into main", "side")

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	// Author filter
	bobCommits, err := folder.GitLogWithOptions(ctx, GitLogOptions{Author: "Bob", Limit: 20})
	if err != nil || len(bobCommits) != 1 || bobCommits[0].Subject != "BETA feature 200" {
		t.Fatalf("author filter = %+v (err=%v)", bobCommits, err)
	}

	// Authors list
	authors, err := folder.GitLogAuthors(ctx, 50)
	if err != nil || !slices.Contains(authors, "Alice") || !slices.Contains(authors, "Bob") {
		t.Fatalf("authors = %+v (err=%v)", authors, err)
	}

	// Date filter
	midCommits, err := folder.GitLogWithOptions(ctx, GitLogOptions{After: "2025-06-01", Before: "2025-06-30", Limit: 20})
	if err != nil || len(midCommits) != 1 || midCommits[0].Subject != "BETA feature 200" {
		t.Fatalf("date filter = %+v (err=%v)", midCommits, err)
	}

	// Paths filter
	alphaCommits, err := folder.GitLogWithOptions(ctx, GitLogOptions{Paths: []string{"alpha"}, Limit: 20})
	if err != nil || len(alphaCommits) != 1 || alphaCommits[0].Subject != "Alpha initial 100" {
		t.Fatalf("paths filter = %+v (err=%v)", alphaCommits, err)
	}

	// Regex + MatchCase
	regexCommits, err := folder.GitLogWithOptions(ctx, GitLogOptions{Query: "BETA.*[0-9]{3}", Regex: true, MatchCase: true, Limit: 20})
	if err != nil || len(regexCommits) != 1 || regexCommits[0].Subject != "BETA feature 200" {
		t.Fatalf("regex match-case filter = %+v (err=%v)", regexCommits, err)
	}
	noMatch, err := folder.GitLogWithOptions(ctx, GitLogOptions{Query: "beta", MatchCase: true, Limit: 20})
	if err != nil || len(noMatch) != 0 {
		t.Fatalf("case-sensitive lowercase query matched = %+v (err=%v)", noMatch, err)
	}

	// NoMerges & FirstParent & SortOrder
	noMerges, err := folder.GitLogWithOptions(ctx, GitLogOptions{NoMerges: true, SortOrder: GitLogSortTopo, Limit: 20})
	if err != nil || slices.ContainsFunc(noMerges, func(c GitCommit) bool { return len(c.Parents) > 1 }) {
		t.Fatalf("no-merges still returned merge commit: %+v (err=%v)", noMerges, err)
	}
	firstParent, err := folder.GitLogWithOptions(ctx, GitLogOptions{Ref: "HEAD", FirstParent: true, SortOrder: GitLogSortAuthorDate, Limit: 20})
	if err != nil || slices.ContainsFunc(firstParent, func(c GitCommit) bool { return c.Subject == "Side branch work" }) {
		t.Fatalf("first-parent included side branch commit: %+v (err=%v)", firstParent, err)
	}

	// ResolveRef
	resolved, err := folder.GitResolveRef(ctx, "main")
	if err != nil || !fullGitHash(resolved) {
		t.Fatalf("GitResolveRef(main) = %q, %v", resolved, err)
	}
	if _, err := folder.GitResolveRef(ctx, "--bad-flag"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("GitResolveRef(--bad-flag) err = %v, want ErrInvalid", err)
	}

	// P2 #1: Query + Author combined with Regex & MatchCase isolates author filtering
	// so regex metacharacters and case differences in Author still match literally.
	writeFile("cpp.txt", "cpp\n")
	runGitCmd(t, root, "add", "cpp.txt")
	runGitCmdWithEnv(t, root, []string{
		"GIT_AUTHOR_NAME=Ada (C++ Team)", "GIT_AUTHOR_EMAIL=ada@example.com",
	}, "commit", "-qm", "FIX-42 regex author test")
	isolated, err := folder.GitLogWithOptions(ctx, GitLogOptions{
		Query:     "FIX-[0-9]+",
		Regex:     true,
		MatchCase: true,
		Author:    "ada (c++ team)",
		Limit:     10,
	})
	if err != nil || len(isolated) != 1 || isolated[0].Subject != "FIX-42 regex author test" {
		t.Fatalf("isolated regex+author query = %+v (err=%v)", isolated, err)
	}

	// P2 #5: GitLogAuthors on unborn repo returns empty slice with nil error.
	unborn := t.TempDir()
	initTestGitRepo(t, unborn)
	unbornFolder, err := OpenFolder(unborn)
	if err != nil {
		t.Fatal(err)
	}
	unbornAuthors, err := unbornFolder.GitLogAuthors(ctx, 50)
	if err != nil || len(unbornAuthors) != 0 {
		t.Fatalf("unborn GitLogAuthors = %+v, err=%v; want empty, nil", unbornAuthors, err)
	}
}

func TestGitCommitDetailsMetadataAndStats(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	initTestGitRepo(t, root)

	if err := os.WriteFile(filepath.Join(root, "doc.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, root, "add", ".")
	runGitCmd(t, root, "commit", "-qm", "Base")

	if err := os.WriteFile(filepath.Join(root, "doc.txt"), []byte("one\ntwo\nthree\nfour\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmdWithEnv(t, root, []string{
		"GIT_AUTHOR_NAME=Author Name", "GIT_AUTHOR_EMAIL=author@example.com",
		"GIT_COMMITTER_NAME=Committer Name", "GIT_COMMITTER_EMAIL=committer@example.com",
	}, "commit", "-qam", "Update doc", "-m", "Detailed body line.")

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	headHash := strings.TrimSpace(runGitCmd(t, root, "rev-parse", "HEAD"))
	details, err := folder.GitCommitDetails(ctx, headHash)
	if err != nil {
		t.Fatal(err)
	}
	if details.Hash != headHash || details.Short == "" || len(details.Parents) != 1 {
		t.Fatalf("unexpected commit ids/parents: %+v", details)
	}
	if details.AuthorName != "Author Name" || details.AuthorEmail != "author@example.com" {
		t.Fatalf("unexpected author: %+v", details)
	}
	if details.CommitterName != "Committer Name" || details.CommitterEmail != "committer@example.com" {
		t.Fatalf("unexpected committer: %+v", details)
	}
	if details.AuthorDate.IsZero() || details.CommitterDate.IsZero() {
		t.Fatalf("missing commit dates: %+v", details)
	}
	if !slices.Contains(details.Branches, "main") {
		t.Fatalf("branches = %+v, want main", details.Branches)
	}
	stat := details.Stats["doc.txt"]
	if stat.Added != 2 || stat.Deleted != 0 || stat.Binary {
		t.Fatalf("stats[doc.txt] = %+v, want +2/-0", stat)
	}
	if !details.Head || !slices.ContainsFunc(details.Refs, func(r GitRef) bool { return r.Name == "main" && r.Kind == GitLocalBranch }) {
		t.Fatalf("decorations = head:%v refs:%+v, want HEAD -> main", details.Head, details.Refs)
	}
}

func TestGitCommitDetailsMergeCombinedDiffAndDecorations(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	initTestGitRepo(t, root)

	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeFile("shared.txt", "base\n")
	runGitCmd(t, root, "add", ".")
	runGitCmd(t, root, "commit", "-qm", "Base commit")

	// Clean merge branch (touches a disjoint file)
	runGitCmd(t, root, "switch", "-qc", "clean-side")
	writeFile("side-only.txt", "from side\n")
	runGitCmd(t, root, "add", ".")
	runGitCmd(t, root, "commit", "-qm", "Side file")

	runGitCmd(t, root, "switch", "-q", "main")
	writeFile("main-only.txt", "from main\n")
	runGitCmd(t, root, "add", ".")
	runGitCmd(t, root, "commit", "-qm", "Main file")
	runGitCmd(t, root, "merge", "--no-ff", "-m", "Clean merge side into main", "clean-side")
	cleanMergeHash := strings.TrimSpace(runGitCmd(t, root, "rev-parse", "HEAD"))

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	// Default combined diff (--cc) on a clean merge shows 0 files
	cleanDetails, err := folder.GitCommitDetails(ctx, cleanMergeHash)
	if err != nil {
		t.Fatal(err)
	}
	if len(cleanDetails.Parents) != 2 {
		t.Fatalf("clean merge parents = %v, want 2", cleanDetails.Parents)
	}
	if len(cleanDetails.Changes) != 0 {
		t.Fatalf("clean merge combined diff changes = %+v, want 0 files", cleanDetails.Changes)
	}
	if !cleanDetails.Head || !slices.ContainsFunc(cleanDetails.Refs, func(r GitRef) bool { return r.Name == "main" && r.Current }) {
		t.Fatalf("clean merge decorations = head:%v refs:%+v", cleanDetails.Head, cleanDetails.Refs)
	}

	// Explicit first-parent diff option shows the merged branch's file
	firstParentDetails, err := folder.GitCommitDetailsWithOptions(ctx, cleanMergeHash, GitCommitDetailsOptions{MergeFirstParent: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(firstParentDetails.Changes) != 1 || firstParentDetails.Changes[0].Path != "side-only.txt" {
		t.Fatalf("clean merge first-parent changes = %+v, want [side-only.txt]", firstParentDetails.Changes)
	}

	// Conflict-resolution merge commit shows ONLY the conflict-resolved file under --cc
	runGitCmd(t, root, "switch", "-qc", "conflict-side")
	writeFile("shared.txt", "side version\n")
	writeFile("conflict-side-extra.txt", "extra\n")
	runGitCmd(t, root, "add", ".")
	runGitCmd(t, root, "commit", "-qm", "Conflict side change")

	runGitCmd(t, root, "switch", "-q", "main")
	writeFile("shared.txt", "main version\n")
	runGitCmd(t, root, "add", ".")
	runGitCmd(t, root, "commit", "-qm", "Conflict main change")

	mergeCmd := exec.Command("git", "merge", "--no-ff", "conflict-side")
	mergeCmd.Dir = root
	_ = mergeCmd.Run() // expected conflict exit
	writeFile("shared.txt", "resolved both\n")
	runGitCmd(t, root, "add", "shared.txt")
	runGitCmd(t, root, "commit", "-qm", "Merge conflict-side with resolution")
	conflictMergeHash := strings.TrimSpace(runGitCmd(t, root, "rev-parse", "HEAD"))

	conflictDetails, err := folder.GitCommitDetails(ctx, conflictMergeHash)
	if err != nil {
		t.Fatal(err)
	}
	if len(conflictDetails.Changes) != 1 || conflictDetails.Changes[0].Path != "shared.txt" {
		t.Fatalf("conflict merge combined diff changes = %+v, want only [shared.txt]", conflictDetails.Changes)
	}
}

func TestGitLogCommitOperationsEditUndoFixupSquashAndRestore(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	initTestGitRepo(t, root)

	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, root, "add", ".")
	runGitCmd(t, root, "commit", "-qm", "First")

	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, root, "commit", "-qam", "Second")
	secondHash := strings.TrimSpace(runGitCmd(t, root, "rev-parse", "HEAD"))

	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("v3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, root, "commit", "-qam", "Third")
	thirdHash := strings.TrimSpace(runGitCmd(t, root, "rev-parse", "HEAD"))

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	// Edit HEAD message
	if err := folder.GitEditCommitMessage(ctx, thirdHash, "Third edited"); err != nil {
		t.Fatalf("GitEditCommitMessage(HEAD) = %v", err)
	}
	if got := strings.TrimSpace(runGitCmd(t, root, "log", "-1", "--format=%s")); got != "Third edited" {
		t.Fatalf("HEAD subject = %q", got)
	}

	// Edit earlier commit message via interactive rebase
	if err := folder.GitEditCommitMessage(ctx, secondHash, "Second reworded"); err != nil {
		t.Fatalf("GitEditCommitMessage(earlier) = %v", err)
	}
	if got := strings.TrimSpace(runGitCmd(t, root, "log", "-2", "--format=%s")); got != "Third edited\nSecond reworded" {
		t.Fatalf("subjects after reword = %q", got)
	}

	// Squash newest 2 commits with custom message
	commits, err := folder.GitLog(ctx, "HEAD", "", "", 10)
	if err != nil || len(commits) != 3 {
		t.Fatalf("log = %+v, %v", commits, err)
	}
	if err := folder.GitSquashCommits(ctx, []string{commits[0].Hash, commits[1].Hash}, false, "Squashed second and third"); err != nil {
		t.Fatalf("GitSquashCommits(squash) = %v", err)
	}
	if got := strings.TrimSpace(runGitCmd(t, root, "log", "--format=%s")); got != "Squashed second and third\nFirst" {
		t.Fatalf("subjects after squash = %q", got)
	}

	// Add another commit, then Fixup into parent
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("v4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, root, "commit", "-qam", "Temporary fixup")
	tempHash := strings.TrimSpace(runGitCmd(t, root, "rev-parse", "HEAD"))
	if err := folder.GitSquashCommits(ctx, []string{tempHash}, true, ""); err != nil {
		t.Fatalf("GitSquashCommits(fixup) = %v", err)
	}
	if got := strings.TrimSpace(runGitCmd(t, root, "log", "--format=%s")); got != "Squashed second and third\nFirst" {
		t.Fatalf("subjects after fixup = %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "f.txt")); string(got) != "v4\n" {
		t.Fatalf("f.txt after fixup = %q", string(got))
	}

	// Compare commit with local & restore file from commit
	firstHash := strings.TrimSpace(runGitCmd(t, root, "rev-parse", "HEAD~1"))
	diffText, err := folder.GitCompareCommitWithLocal(ctx, firstHash, "f.txt", GitDiffOptions{})
	if err != nil || !strings.Contains(diffText, "+v4") {
		t.Fatalf("GitCompareCommitWithLocal = %q, %v", diffText, err)
	}
	if err := folder.GitRestoreFileFromCommit(ctx, firstHash, GitChange{Path: "f.txt"}, false); err != nil {
		t.Fatalf("GitRestoreFileFromCommit = %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "f.txt")); string(got) != "v1\n" {
		t.Fatalf("f.txt after restore = %q", string(got))
	}
	runGitCmd(t, root, "restore", "--", "f.txt")

	// Symlink traversal check on GitRestoreFileFromCommit
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err == nil {
		if err := folder.GitRestoreFileFromCommit(ctx, firstHash, GitChange{Path: "escape/victim.txt"}, false); !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("symlink escape restore err = %v, want ErrPermission", err)
		}
		_ = os.Remove(filepath.Join(root, "escape"))
	}

	// Undo HEAD commit (keeps changes staged/working)
	headNow := strings.TrimSpace(runGitCmd(t, root, "rev-parse", "HEAD"))
	if err := folder.GitUndoCommit(ctx, headNow); err != nil {
		t.Fatalf("GitUndoCommit = %v", err)
	}
	if got := strings.TrimSpace(runGitCmd(t, root, "log", "--format=%s")); got != "First" {
		t.Fatalf("subjects after undo = %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "f.txt")); string(got) != "v4\n" {
		t.Fatalf("f.txt after undo = %q, want v4", string(got))
	}

	// P1 #2: GitUndoCommit rejects merge commits.
	runGitCmd(t, root, "commit", "-qam", "Restore v4")
	runGitCmd(t, root, "switch", "-qc", "merge-branch")
	if err := os.WriteFile(filepath.Join(root, "side.txt"), []byte("side\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, root, "add", "side.txt")
	runGitCmd(t, root, "commit", "-qm", "Side change")
	runGitCmd(t, root, "switch", "-q", "main")
	runGitCmd(t, root, "merge", "--no-ff", "-m", "Merge side", "merge-branch")
	mergeHash := strings.TrimSpace(runGitCmd(t, root, "rev-parse", "HEAD"))
	if err := folder.GitUndoCommit(ctx, mergeHash); !errors.Is(err, ErrGitMergeMainline) {
		t.Fatalf("GitUndoCommit(merge) err = %v, want ErrGitMergeMainline", err)
	}

	// P1 #5: GitRestoreFileFromCommit refuses restoring 120000 symlink objects.
	if err := os.Symlink("f.txt", filepath.Join(root, "sym.txt")); err == nil {
		runGitCmd(t, root, "add", "sym.txt")
		runGitCmd(t, root, "commit", "-qm", "Add symlink")
		symHash := strings.TrimSpace(runGitCmd(t, root, "rev-parse", "HEAD"))
		_ = os.Remove(filepath.Join(root, "sym.txt"))
		if err := folder.GitRestoreFileFromCommit(ctx, symHash, GitChange{Path: "sym.txt"}, false); !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("GitRestoreFileFromCommit(120000 symlink) err = %v, want ErrPermission", err)
		}
	}

	// P0 #2: verifyNoSymlinkTraversal checks intermediate IsDir() and target IsRegular().
	if err := os.MkdirAll(filepath.Join(root, "adir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := folder.verifyNoSymlinkTraversal("f.txt/child.txt"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("non-dir intermediate err = %v, want ErrInvalid", err)
	}
	if err := folder.verifyNoSymlinkTraversal("adir"); !errors.Is(err, ErrRegular) {
		t.Fatalf("directory target err = %v, want ErrRegular", err)
	}
}

func TestGitStashFilesDiffAndClear(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	initTestGitRepo(t, root)

	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, root, "add", ".")
	runGitCmd(t, root, "commit", "-qm", "Initial")

	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("stashed tracked\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "extra.txt"), []byte("stashed untracked\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, root, "stash", "push", "--include-untracked", "-m", "My saved work")

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	stashes, err := folder.GitStashes(ctx)
	if err != nil || len(stashes) != 1 {
		t.Fatalf("stashes = %+v, %v", stashes, err)
	}
	if stashes[0].Branch != "main" || stashes[0].Summary != "My saved work" || stashes[0].Date.IsZero() {
		t.Fatalf("parsed stash metadata = %+v", stashes[0])
	}

	files, err := folder.GitStashFiles(ctx, stashes[0])
	if err != nil || len(files) != 2 {
		t.Fatalf("stash files = %+v, %v", files, err)
	}
	var tracked, untracked GitChange
	for _, f := range files {
		if f.Path == "tracked.txt" {
			tracked = f
		}
		if f.Path == "extra.txt" {
			untracked = f
		}
	}
	if tracked.Path == "" || untracked.Path == "" || !untracked.Untracked() {
		t.Fatalf("missing expected stash files: %+v", files)
	}

	parentDiff, err := folder.GitStashFileDiff(ctx, stashes[0], tracked, true, nil, GitDiffOptions{})
	if err != nil || !strings.Contains(parentDiff, "+stashed tracked") {
		t.Fatalf("parentDiff = %q, %v", parentDiff, err)
	}
	untrackedDiff, err := folder.GitStashFileDiff(ctx, stashes[0], untracked, true, nil, GitDiffOptions{})
	if err != nil || !strings.Contains(untrackedDiff, "+stashed untracked") {
		t.Fatalf("untrackedDiff = %q, %v", untrackedDiff, err)
	}
	localDiff, err := folder.GitStashFileDiff(ctx, stashes[0], tracked, false, map[string]string{"tracked.txt": "draft local\n"}, GitDiffOptions{})
	if err != nil || !strings.Contains(localDiff, "-draft local") || !strings.Contains(localDiff, "+stashed tracked") {
		t.Fatalf("localDiff = %q, %v", localDiff, err)
	}

	// P1 #4: GitStashFileDiff with withParent==false forwards GitDiffOptions (ignore whitespace).
	wsDiff, err := folder.GitStashFileDiff(ctx, stashes[0], tracked, false, map[string]string{"tracked.txt": "stashed   tracked   \n"}, GitDiffOptions{Whitespace: GitDiffIgnoreAllSpace})
	if err != nil || wsDiff != "" {
		t.Fatalf("localDiff ignoring whitespace = %q, err=%v; want empty", wsDiff, err)
	}

	// P1 #3: GitPushStash and GitUseStash enforce RequireTrust before mutating state.
	folder.SetRestricted(true)
	if err := folder.GitPushStash(ctx, "blocked", false, false); !errors.Is(err, ErrRestricted) {
		t.Fatalf("untrusted GitPushStash err = %v, want ErrRestricted", err)
	}
	sentinel := &gitManualStash{head: stashes[0].Hash, files: []GitConflictFile{{Path: "tracked.txt"}}}
	folder.project.manualStash = sentinel
	if err := folder.GitUseStash(ctx, stashes[0], GitStashApply, false, ""); !errors.Is(err, ErrRestricted) {
		t.Fatalf("untrusted GitUseStash err = %v, want ErrRestricted", err)
	}
	if folder.project.manualStash != sentinel {
		t.Fatal("untrusted GitUseStash cleared manualStash before failing RequireTrust")
	}
	folder.project.manualStash = nil
	folder.SetRestricted(false)

	if err := folder.GitClearStashes(ctx); err != nil {
		t.Fatalf("GitClearStashes = %v", err)
	}
	after, err := folder.GitStashes(ctx)
	if err != nil || len(after) != 0 {
		t.Fatalf("stashes after clear = %+v, %v", after, err)
	}
}

func TestGitDiffWithOptionsAndRevertHunk(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	initTestGitRepo(t, root)

	original := "line 1\nline 2\nline 3\nline 4\nline 5\nline 6\nline 7\nline 8\nline 9\nline 10\n"
	modified := "line 1 changed\nline 2\nline 3\nline 4\nline 5\nline 6\nline 7\nline 8\nline 9\nline 10   \n"
	if err := os.WriteFile(filepath.Join(root, "multi.txt"), []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, root, "add", ".")
	runGitCmd(t, root, "commit", "-qm", "Base")
	if err := os.WriteFile(filepath.Join(root, "multi.txt"), []byte(modified), 0o644); err != nil {
		t.Fatal(err)
	}

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	status, err := folder.GitStatus(ctx)
	if err != nil || len(status.Changes) != 1 {
		t.Fatalf("status = %+v, %v", status, err)
	}
	change := status.Changes[0]

	fullDiff, err := folder.GitDiffWithOptions(ctx, change, false, GitDiffOptions{})
	if err != nil || strings.Count(fullDiff, "\n@@ ") != 2 {
		t.Fatalf("default diff hunks = %d (err=%v):\n%s", strings.Count(fullDiff, "\n@@ "), err, fullDiff)
	}
	ignoreWS, err := folder.GitDiffWithOptions(ctx, change, false, GitDiffOptions{Whitespace: GitDiffIgnoreAllSpace})
	if err != nil || strings.Count(ignoreWS, "\n@@ ") != 1 {
		t.Fatalf("ignore-whitespace diff hunks = %d (err=%v):\n%s", strings.Count(ignoreWS, "\n@@ "), err, ignoreWS)
	}

	// Revert only the first hunk (line 1), preserving the second hunk (line 10).
	if err := folder.GitRevertHunk(ctx, change, false, fullDiff, 0); err != nil {
		t.Fatalf("GitRevertHunk = %v", err)
	}
	gotBytes, err := os.ReadFile(filepath.Join(root, "multi.txt"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(gotBytes)
	if !strings.HasPrefix(got, "line 1\n") || !strings.HasSuffix(got, "line 10   \n") {
		t.Fatalf("file after reverting hunk 0 = %q", got)
	}
}

func TestGitReviewPushCommitUpToHere(t *testing.T) {
	ctx := context.Background()
	remote := t.TempDir()
	runGitCmd(t, remote, "init", "--bare", "-b", "main")
	root := t.TempDir()
	initTestGitRepo(t, root)
	runGitCmd(t, root, "remote", "add", "origin", remote)

	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, root, "add", ".")
	runGitCmd(t, root, "commit", "-qm", "First")
	runGitCmd(t, root, "push", "-u", "origin", "main")

	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, root, "commit", "-qam", "Second")
	secondHash := strings.TrimSpace(runGitCmd(t, root, "rev-parse", "HEAD"))

	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, root, "commit", "-qam", "Third")

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}

	state, err := folder.GitRemoteState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var mainRef GitRef
	for _, r := range state.References {
		if r.Kind == GitLocalBranch && r.Name == "main" {
			mainRef = r
			break
		}
	}
	review, err := folder.GitReviewPushCommit(ctx, state.Remotes[0], mainRef, secondHash, "main")
	if err != nil {
		t.Fatal(err)
	}
	if len(review.Commits) != 1 || review.Commits[0].Hash != secondHash {
		t.Fatalf("push review commits = %+v, want only %s", review.Commits, secondHash)
	}
	if err := folder.GitPush(ctx, review, GitPushOptions{}); err != nil {
		t.Fatalf("GitPush up to commit = %v", err)
	}
	if remoteTip := strings.TrimSpace(runGitCmd(t, remote, "rev-parse", "refs/heads/main")); remoteTip != secondHash {
		t.Fatalf("remote tip = %q, want %q", remoteTip, secondHash)
	}

	// P1 #3: GitReviewPushCommit rejects commit hashes that are not ancestors of source.Tip.
	runGitCmd(t, root, "switch", "-qc", "diverged", "HEAD~2")
	if err := os.WriteFile(filepath.Join(root, "diverged.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, root, "add", "diverged.txt")
	runGitCmd(t, root, "commit", "-qm", "Diverged")
	divergedHash := strings.TrimSpace(runGitCmd(t, root, "rev-parse", "HEAD"))
	runGitCmd(t, root, "switch", "-q", "main")
	state2, err := folder.GitRemoteState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range state2.References {
		if r.Kind == GitLocalBranch && r.Name == "main" {
			mainRef = r
			break
		}
	}
	if _, err := folder.GitReviewPushCommit(ctx, state2.Remotes[0], mainRef, divergedHash, "main"); !errors.Is(err, fs.ErrInvalid) {
		t.Fatalf("GitReviewPushCommit(non-ancestor) err = %v, want ErrInvalid", err)
	}
}

func TestGitCommitDetailsContainingRefsSlashBranchesAndRemote(t *testing.T) {
	ctx := context.Background()
	bare := t.TempDir()
	runGitCmd(t, bare, "init", "--bare", "-b", "main")

	root := t.TempDir()
	initTestGitRepo(t, root)
	if err := os.WriteFile(filepath.Join(root, "app.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, root, "add", "app.txt")
	runGitCmd(t, root, "commit", "-qm", "Base commit")
	baseHash := strings.TrimSpace(runGitCmd(t, root, "rev-parse", "HEAD"))

	runGitCmd(t, root, "branch", "fix/slash-branch")
	runGitCmd(t, root, "remote", "add", "origin", bare)
	runGitCmd(t, root, "push", "-q", "origin", "main")
	runGitCmd(t, root, "remote", "set-head", "origin", "main")

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	details, err := folder.GitCommitDetails(ctx, baseHash)
	if err != nil {
		t.Fatalf("GitCommitDetails() error = %v", err)
	}
	var gotLocalSlash, gotRemoteMain bool
	for _, ref := range details.ContainingRefs {
		if strings.HasSuffix(ref.FullName, "/HEAD") {
			t.Fatalf("ContainingRefs unexpectedly included symbolic HEAD: %+v", ref)
		}
		if ref.FullName == "refs/heads/fix/slash-branch" {
			gotLocalSlash = true
			if ref.ShortName != "fix/slash-branch" || ref.IsRemote {
				t.Fatalf("slash-named local branch misclassified: %+v", ref)
			}
		}
		if ref.FullName == "refs/remotes/origin/main" {
			gotRemoteMain = true
			if ref.ShortName != "origin/main" || !ref.IsRemote {
				t.Fatalf("remote branch misclassified: %+v", ref)
			}
		}
	}
	if !gotLocalSlash || !gotRemoteMain {
		t.Fatalf("ContainingRefs = %+v, want both refs/heads/fix/slash-branch and refs/remotes/origin/main", details.ContainingRefs)
	}
	if !slices.Contains(details.Branches, "fix/slash-branch") || !slices.Contains(details.Branches, "origin/main") {
		t.Fatalf("Branches = %+v, want backward-compatible short names", details.Branches)
	}

	// Verify parseGitContainingRefs strips disambiguated heads/ and remotes/ prefixes cleanly
	parsed, names := parseGitContainingRefs(
		"refs/heads/feat/v1\theads/feat/v1\n" +
			"refs/remotes/origin/HEAD\torigin/HEAD\n" +
			"refs/remotes/origin/feat/v1\tremotes/origin/feat/v1\n",
	)
	if len(parsed) != 2 {
		t.Fatalf("parseGitContainingRefs len = %d, want 2: %+v", len(parsed), parsed)
	}
	if parsed[0] != (GitContainingRef{FullName: "refs/heads/feat/v1", ShortName: "feat/v1", IsRemote: false}) {
		t.Fatalf("parsed[0] = %+v", parsed[0])
	}
	if parsed[1] != (GitContainingRef{FullName: "refs/remotes/origin/feat/v1", ShortName: "origin/feat/v1", IsRemote: true}) {
		t.Fatalf("parsed[1] = %+v", parsed[1])
	}
	if !slices.Equal(names, []string{"feat/v1", "origin/feat/v1"}) {
		t.Fatalf("names = %+v", names)
	}
}
