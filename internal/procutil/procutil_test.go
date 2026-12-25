package procutil_test

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/nativeidea-dev/nativeidea/internal/procutil"
)

func TestCommandAndCommandContext(t *testing.T) {
	t.Parallel()

	procutil.HideWindow(nil)

	cmd := procutil.Command("echo", "hello", "world")
	if cmd == nil {
		t.Fatal("procutil.Command returned nil")
	}
	if len(cmd.Args) != 3 || cmd.Args[1] != "hello" || cmd.Args[2] != "world" {
		t.Fatalf("unexpected Command args: %v", cmd.Args)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctxCmd := procutil.CommandContext(ctx, "echo", "ctx")
	if ctxCmd == nil {
		t.Fatal("procutil.CommandContext returned nil")
	}
	if len(ctxCmd.Args) != 2 || ctxCmd.Args[1] != "ctx" {
		t.Fatalf("unexpected CommandContext args: %v", ctxCmd.Args)
	}
}

// TestNoUnguardedSubprocessSpawns is a cross-platform AST invariant audit that
// scans every non-test Go source file in the repository (including platform-
// specific *_windows.go, *_darwin.go, *_linux.go, and *_unix.go files) to
// guarantee:
//  1. No non-test code outside internal/procutil calls exec.Command or
//     exec.CommandContext directly (must use procutil.Command/CommandContext so
//     Windows 10/11 never pops up a console or Windows Terminal window).
//  2. No non-test code bypasses procutil via os.StartProcess,
//     syscall.StartProcess, or syscall.ForkExec.
//  3. No Windows-targeted code outside internal/procutil overwrites
//     cmd.SysProcAttr with a fresh struct literal or overwrites CreationFlags
//     with '=' instead of bitwise-OR '|=', which would wipe out HideWindow or
//     CREATE_NO_WINDOW.
func TestNoUnguardedSubprocessSpawns(t *testing.T) {
	t.Parallel()

	repoRoot := findRepoRoot(t)
	var violations []string
	scanned := 0

	err := filepath.WalkDir(repoRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(repoRoot, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)

		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "vendor" || name == "dist" || name == "node_modules" {
				return filepath.SkipDir
			}
			if rel == "docs/research" || strings.HasPrefix(rel, "docs/research/") || rel == "internal/procutil" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		scanned++
		fset := token.NewFileSet()
		file, parseErr := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if parseErr != nil {
			return parseErr
		}

		aliases := map[string]string{} // local identifier -> import path
		for _, imp := range file.Imports {
			impPath, unqErr := strconv.Unquote(imp.Path.Value)
			if unqErr != nil {
				continue
			}
			local := filepath.Base(impPath)
			if imp.Name != nil {
				local = imp.Name.Name
			}
			if local == "_" || local == "." {
				continue
			}
			aliases[local] = impPath
		}

		isWindowsFile := strings.HasSuffix(path, "_windows.go") || hasWindowsBuildConstraint(file)

		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CallExpr:
				sel, ok := node.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pkgIdent, ok := sel.X.(*ast.Ident)
				if !ok {
					return true
				}
				impPath := aliases[pkgIdent.Name]
				pos := fset.Position(node.Pos())
				switch {
				case impPath == "os/exec" && (sel.Sel.Name == "Command" || sel.Sel.Name == "CommandContext"):
					violations = append(violations, rel+":"+strconv.Itoa(pos.Line)+": direct "+pkgIdent.Name+"."+sel.Sel.Name+" call; use procutil."+sel.Sel.Name+" instead")
				case impPath == "os" && sel.Sel.Name == "StartProcess":
					violations = append(violations, rel+":"+strconv.Itoa(pos.Line)+": direct os.StartProcess call bypasses Windows console suppression")
				case impPath == "syscall" && (sel.Sel.Name == "StartProcess" || sel.Sel.Name == "ForkExec"):
					violations = append(violations, rel+":"+strconv.Itoa(pos.Line)+": direct syscall."+sel.Sel.Name+" call bypasses Windows console suppression")
				}

			case *ast.AssignStmt:
				if !isWindowsFile {
					return true
				}
				for i, lhs := range node.Lhs {
					sel, ok := lhs.(*ast.SelectorExpr)
					if !ok {
						continue
					}
					pos := fset.Position(node.Pos())
					switch sel.Sel.Name {
					case "SysProcAttr":
						// Overwriting cmd.SysProcAttr = &syscall.SysProcAttr{...} on Windows
						// risks clobbering HideWindow or CREATE_NO_WINDOW.
						if node.Tok == token.ASSIGN && i < len(node.Rhs) {
							violations = append(violations, rel+":"+strconv.Itoa(pos.Line)+": direct SysProcAttr overwrite on Windows; call procutil.HideWindow(cmd) and mutate fields with |= instead")
						}
					case "CreationFlags":
						if node.Tok == token.ASSIGN {
							violations = append(violations, rel+":"+strconv.Itoa(pos.Line)+": CreationFlags assigned with '=' on Windows; use '|=' to preserve CREATE_NO_WINDOW")
						}
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk repository: %v", err)
	}
	if scanned < 50 {
		t.Fatalf("expected to scan at least 50 Go source files, scanned %d", scanned)
	}
	if len(violations) > 0 {
		t.Fatalf("found %d unguarded subprocess spawn violation(s):\n%s", len(violations), strings.Join(violations, "\n"))
	}
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate go.mod above %s", dir)
		}
		dir = parent
	}
}

func hasWindowsBuildConstraint(file *ast.File) bool {
	for _, cg := range file.Comments {
		if cg.Pos() >= file.Package {
			break
		}
		for _, c := range cg.List {
			text := strings.TrimSpace(c.Text)
			if strings.HasPrefix(text, "//go:build ") && strings.Contains(text, "windows") && !strings.Contains(text, "!windows") {
				return true
			}
		}
	}
	return false
}
