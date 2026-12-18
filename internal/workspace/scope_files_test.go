package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestScopeFiles(t *testing.T) {
	root := t.TempDir()
	for path, text := range map[string]string{
		".gitignore": "ignored/\n*.generated.ts\n", ".git/hidden.ts": "",
		"src/a.ts": "", "src/a.test.ts": "", "src/a/z.ts": "",
		"src/b.generated.ts": "", "src/lib/util.ts": "", "ignored/app.ts": "",
		"web/app.ts": "", "web/lib/helper.ts": "", "note.txt": "",
	} {
		path = filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(root, "note.txt"), filepath.Join(root, "link.ts")); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	scope := ScopeContext{ProjectRoot: root, Modules: []ScopeModule{{Name: "project"}, {Name: "web", Path: "web"}}}
	want := []string{"src/a.ts", "src/a/z.ts", "src/b.generated.ts", "src/lib/util.ts"}
	for i := range want {
		want[i] = filepath.FromSlash(want[i])
	}
	for _, limit := range []int{0, 2, 4, 20} {
		files, truncated, err := folder.ScopeFiles(context.Background(), scope, "file:src//*.ts && !file:*.test.ts", limit)
		if err != nil || truncated != (limit < len(want)) || !slices.Equal(files, want[:min(limit, len(want))]) {
			t.Errorf("limit %d = %v, truncated %t, %v", limit, files, truncated, err)
		}
	}
	files, truncated, err := folder.ScopeFiles(context.Background(), scope, "file[we*]:*.ts", 20)
	if err != nil || truncated || !slices.Equal(files, []string{filepath.FromSlash("web/app.ts"), filepath.FromSlash("web/lib/helper.ts")}) {
		t.Fatalf("module scope = %v, truncated %t, %v", files, truncated, err)
	}
	files, truncated, err = folder.ScopeFiles(context.Background(), scope, "file:missing//*", 20)
	if err != nil || truncated || len(files) != 0 {
		t.Fatalf("empty scope = %v, truncated %t, %v", files, truncated, err)
	}
	_, _, err = folder.ScopeFiles(context.Background(), scope, "file:资料😀)", 20)
	var syntax *ScopeSyntaxError
	if !errors.As(err, &syntax) || syntax.At != 9 {
		t.Fatalf("UTF-16 syntax offset = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := folder.ScopeFiles(ctx, scope, "file:*.ts", 20); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled scope = %v", err)
	}
}
