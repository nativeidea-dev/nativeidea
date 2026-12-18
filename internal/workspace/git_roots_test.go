package workspace

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestGitRootsDiscoveryAndRouting(t *testing.T) {
	ctx := t.Context()
	gitAt := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "git", append([]string{"--literal-pathspecs"}, args...)...)
		cmd.Dir, cmd.Env = dir, gitEnvironment()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
		}
		return string(out)
	}
	initRepo := func(dir string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		gitAt(dir, "init", "-q", "-b", "main")
		gitAt(dir, "config", "user.name", "Fixture")
		gitAt(dir, "config", "user.email", "fixture@example.test")
		gitAt(dir, "config", "commit.gpgsign", "false")
	}
	writeFile := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	// Workspace with root repo "." plus nested repo "services/api" and an external symlinked repo.
	root := t.TempDir()
	initRepo(root)
	writeFile(filepath.Join(root, "root.txt"), "root v1\n")
	gitAt(root, "add", "root.txt")
	gitAt(root, "commit", "-qm", "Root initial")
	rootHead := strings.TrimSpace(gitAt(root, "rev-parse", "HEAD"))

	nested := filepath.Join(root, "services", "api")
	initRepo(nested)
	writeFile(filepath.Join(nested, "api.txt"), "api base\n")
	gitAt(nested, "add", "api.txt")
	gitAt(nested, "commit", "-qm", "API initial")
	gitAt(nested, "switch", "-qc", "feature/api")
	writeFile(filepath.Join(nested, "api.txt"), "api feature\n")
	gitAt(nested, "commit", "-qam", "API feature")
	gitAt(nested, "switch", "-q", "main")

	outside := t.TempDir()
	initRepo(outside)
	if err := os.Symlink(outside, filepath.Join(root, "linked-repo")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	roots, err := folder.GitRoots(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var rels []string
	for _, r := range roots {
		rels = append(rels, r.Relative)
	}
	if !slices.Equal(rels, []string{".", "services/api"}) {
		t.Fatalf("discovered roots = %v, want [. services/api]", rels)
	}
	if got := ContainingGitRoot(roots, "services/api/handler.go"); got != "services/api" {
		t.Fatalf("ContainingGitRoot(nested) = %q", got)
	}
	if got := ContainingGitRoot(roots, "root.txt"); got != "." {
		t.Fatalf("ContainingGitRoot(root) = %q", got)
	}

	// Reject traversal outside project root.
	if _, err := folder.GitRootFolder("../outside"); err == nil {
		t.Fatal("GitRootFolder accepted path traversal")
	}

	sub1, err := folder.GitRootFolder("services/api")
	if err != nil {
		t.Fatal(err)
	}
	sub2, err := folder.GitRootFolder("services/api")
	if err != nil {
		t.Fatal(err)
	}
	if sub1 != sub2 {
		t.Fatal("GitRootFolder did not preserve sub-repo identity")
	}
	if rel, ok := folder.GitRootRelativePath(sub1); !ok || rel != "services/api" {
		t.Fatalf("GitRootRelativePath = %q, %t", rel, ok)
	}

	// Inherit trust from parent project.
	folder.SetRestricted(true)
	if !errors.Is(sub1.RequireTrust(), ErrRestricted) {
		t.Fatalf("sub-root RequireTrust() = %v, want ErrRestricted", sub1.RequireTrust())
	}
	folder.SetRestricted(false)
	if err := sub1.RequireTrust(); err != nil {
		t.Fatalf("sub-root RequireTrust() after trust = %v", err)
	}

	// Merge on selected nested root leaves parent root untouched.
	conflicts, err := sub1.GitConflicts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := sub1.GitRefs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(refs, func(r GitRef) bool { return r.Name == "feature/api" })
	if idx < 0 {
		t.Fatalf("nested refs missing feature/api: %+v", refs)
	}
	if _, err := sub1.GitMerge(ctx, conflicts.GitConflictContext, refs[idx], GitMergeOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(gitAt(root, "rev-parse", "HEAD")); got != rootHead {
		t.Fatalf("parent root HEAD changed from %s to %s", rootHead, got)
	}
	data, err := os.ReadFile(filepath.Join(nested, "api.txt"))
	if err != nil || string(data) != "api feature\n" {
		t.Fatalf("nested api.txt = %q, %v", data, err)
	}

	// Sibling-only workspace (no .git at project root) discovers both siblings.
	siblingRoot := t.TempDir()
	initRepo(filepath.Join(siblingRoot, "repo-a"))
	initRepo(filepath.Join(siblingRoot, "repo-b"))
	siblingFolder, err := OpenFolder(siblingRoot)
	if err != nil {
		t.Fatal(err)
	}
	siblingRoots, err := siblingFolder.GitRoots(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rels = nil
	for _, r := range siblingRoots {
		rels = append(rels, r.Relative)
	}
	if !slices.Equal(rels, []string{"repo-a", "repo-b"}) {
		t.Fatalf("sibling roots = %v, want [repo-a repo-b]", rels)
	}
}
