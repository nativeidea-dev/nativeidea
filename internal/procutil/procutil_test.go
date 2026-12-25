package procutil_test

import (
	"context"
	"go/ast"
	"go/build/constraint"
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
// specific *_windows.go, *_darwin.go, *_linux.go, *_unix.go, and untagged .go
// files) to guarantee:
//  1. No non-test code outside internal/procutil calls exec.Command or
//     exec.CommandContext directly, constructs exec.Cmd{} / &exec.Cmd{}
//     composite literals, or uses dot-imports of subprocess packages
//     ("os/exec", "os", "syscall", "golang.org/x/sys/windows").
//  2. No non-test code bypasses procutil via os.StartProcess,
//     syscall.StartProcess, syscall.ForkExec, or direct CreateProcess* calls
//     (including LazyDLL.NewProc("CreateProcess...")).
//  3. No file that can compile on Windows (including untagged generic .go
//     files, evaluated via filename GOOS suffixes and go/build/constraint)
//     outside internal/procutil overwrites SysProcAttr with '=' or assigns
//     CreationFlags with '=' instead of '|=', which would wipe out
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
		fileViolations, auditErr := auditGoFile(rel, path, nil)
		if auditErr != nil {
			return auditErr
		}
		violations = append(violations, fileViolations...)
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

func TestSubprocessAuditDetectsViolations(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		rel          string
		src          string
		wantContains string
	}{
		{
			name: "direct exec.Command",
			rel:  "internal/example/run.go",
			src: `package example
import "os/exec"
func f() { _ = exec.Command("java") }
`,
			wantContains: "direct exec.Command",
		},
		{
			name: "exec.Cmd composite literal value",
			rel:  "internal/example/run.go",
			src: `package example
import "os/exec"
func f() { _ = exec.Cmd{Path: "java"} }
`,
			wantContains: "exec.Cmd composite literal",
		},
		{
			name: "exec.Cmd pointer composite literal",
			rel:  "internal/example/run.go",
			src: `package example
import e "os/exec"
func f() { _ = &e.Cmd{Path: "java"} }
`,
			wantContains: "e.Cmd composite literal",
		},
		{
			name: "dot import os/exec",
			rel:  "internal/example/run.go",
			src: `package example
import . "os/exec"
func f() { _ = Command("java") }
`,
			wantContains: `dot-import of "os/exec"`,
		},
		{
			name: "direct syscall.CreateProcess",
			rel:  "internal/example/run_windows.go",
			src: `//go:build windows
package example
import "syscall"
func f() { _ = syscall.CreateProcess(nil, nil, nil, nil, false, 0, nil, nil, nil, nil) }
`,
			wantContains: "CreateProcess",
		},
		{
			name: "direct windows.CreateProcess",
			rel:  "internal/example/run_windows.go",
			src: `//go:build windows
package example
import "golang.org/x/sys/windows"
func f() { _ = windows.CreateProcess(nil, nil, nil, nil, false, 0, nil, nil, nil, nil) }
`,
			wantContains: "CreateProcess",
		},
		{
			name: "LazyDLL NewProc CreateProcessW",
			rel:  "internal/example/run_windows.go",
			src: `//go:build windows
package example
import "syscall"
var p = syscall.NewLazyDLL("kernel32.dll").NewProc("CreateProcessW")
`,
			wantContains: "CreateProcess",
		},
		{
			name: "SysProcAttr overwrite in untagged generic file",
			rel:  "internal/example/generic.go",
			src: `package example
import (
	"os/exec"
	"syscall"
)
func f(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{} }
`,
			wantContains: "direct SysProcAttr overwrite",
		},
		{
			name: "CreationFlags assign with = in untagged generic file",
			rel:  "internal/example/generic.go",
			src: `package example
import "os/exec"
func f(cmd *exec.Cmd) { cmd.SysProcAttr.CreationFlags = 0x200 }
`,
			wantContains: "CreationFlags assigned with '='",
		},
		{
			name: "SysProcAttr overwrite allowed in unix-only file",
			rel:  "internal/example/proc_unix.go",
			src: `//go:build unix
package example
import (
	"os/exec"
	"syscall"
)
func f(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
`,
			wantContains: "",
		},
		{
			name: "CreationFlags bitwise-OR allowed in windows file",
			rel:  "internal/example/proc_windows.go",
			src: `//go:build windows
package example
import (
	"os/exec"
	"syscall"
)
func f(cmd *exec.Cmd) { cmd.SysProcAttr.CreationFlags |= syscall.CREATE_NEW_PROCESS_GROUP }
`,
			wantContains: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			violations, err := auditGoFile(tc.rel, tc.rel, []byte(tc.src))
			if err != nil {
				t.Fatalf("auditGoFile: %v", err)
			}
			if tc.wantContains == "" {
				if len(violations) != 0 {
					t.Fatalf("expected no violations, got: %v", violations)
				}
				return
			}
			joined := strings.Join(violations, "\n")
			if !strings.Contains(joined, tc.wantContains) {
				t.Fatalf("expected violation containing %q, got: %q", tc.wantContains, joined)
			}
		})
	}
}

func auditGoFile(rel, path string, src any) ([]string, error) {
	fset := token.NewFileSet()
	file, parseErr := parser.ParseFile(fset, path, src, parser.ParseComments)
	if parseErr != nil {
		return nil, parseErr
	}

	var violations []string
	aliases := map[string]string{} // local identifier -> import path
	for _, imp := range file.Imports {
		impPath, unqErr := strconv.Unquote(imp.Path.Value)
		if unqErr != nil {
			continue
		}
		if imp.Name != nil && imp.Name.Name == "." {
			switch impPath {
			case "os/exec", "os", "syscall", "golang.org/x/sys/windows":
				pos := fset.Position(imp.Pos())
				violations = append(violations, rel+":"+strconv.Itoa(pos.Line)+": dot-import of "+strconv.Quote(impPath)+" bypasses subprocess audit")
			}
			continue
		}
		local := filepath.Base(impPath)
		if imp.Name != nil {
			local = imp.Name.Name
		}
		if local == "_" {
			continue
		}
		aliases[local] = impPath
	}

	canBuildWindows := fileCanBuildOnWindows(path, file)

	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CompositeLit:
			sel, ok := node.Type.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkgIdent, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			if aliases[pkgIdent.Name] == "os/exec" && sel.Sel.Name == "Cmd" {
				pos := fset.Position(node.Pos())
				violations = append(violations, rel+":"+strconv.Itoa(pos.Line)+": direct "+pkgIdent.Name+".Cmd composite literal; use procutil.Command/CommandContext instead")
			}

		case *ast.CallExpr:
			pos := fset.Position(node.Pos())
			switch fun := node.Fun.(type) {
			case *ast.Ident:
				if strings.HasPrefix(fun.Name, "CreateProcess") {
					violations = append(violations, rel+":"+strconv.Itoa(pos.Line)+": direct "+fun.Name+" call bypasses Windows console suppression")
				}
			case *ast.SelectorExpr:
				if strings.HasPrefix(fun.Sel.Name, "CreateProcess") {
					violations = append(violations, rel+":"+strconv.Itoa(pos.Line)+": direct "+fun.Sel.Name+" call bypasses Windows console suppression")
					return true
				}
				if (fun.Sel.Name == "NewProc" || fun.Sel.Name == "MustFindProc" || fun.Sel.Name == "FindProc") && len(node.Args) > 0 {
					if lit, ok := node.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						if procName, err := strconv.Unquote(lit.Value); err == nil && strings.HasPrefix(procName, "CreateProcess") {
							violations = append(violations, rel+":"+strconv.Itoa(pos.Line)+": dynamic lookup of "+procName+" bypasses Windows console suppression")
							return true
						}
					}
				}
				pkgIdent, ok := fun.X.(*ast.Ident)
				if !ok {
					return true
				}
				impPath := aliases[pkgIdent.Name]
				switch {
				case impPath == "os/exec" && (fun.Sel.Name == "Command" || fun.Sel.Name == "CommandContext"):
					violations = append(violations, rel+":"+strconv.Itoa(pos.Line)+": direct "+pkgIdent.Name+"."+fun.Sel.Name+" call; use procutil."+fun.Sel.Name+" instead")
				case impPath == "os" && fun.Sel.Name == "StartProcess":
					violations = append(violations, rel+":"+strconv.Itoa(pos.Line)+": direct os.StartProcess call bypasses Windows console suppression")
				case impPath == "syscall" && (fun.Sel.Name == "StartProcess" || fun.Sel.Name == "ForkExec"):
					violations = append(violations, rel+":"+strconv.Itoa(pos.Line)+": direct syscall."+fun.Sel.Name+" call bypasses Windows console suppression")
				}
			}

		case *ast.AssignStmt:
			if !canBuildWindows {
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
					// Overwriting cmd.SysProcAttr = ... in any file that can build on
					// Windows risks clobbering CREATE_NO_WINDOW or other flags.
					if node.Tok == token.ASSIGN && i < len(node.Rhs) {
						violations = append(violations, rel+":"+strconv.Itoa(pos.Line)+": direct SysProcAttr overwrite in Windows-buildable file; call procutil.HideWindow(cmd) and mutate fields with |= instead")
					}
				case "CreationFlags":
					if node.Tok == token.ASSIGN {
						violations = append(violations, rel+":"+strconv.Itoa(pos.Line)+": CreationFlags assigned with '=' in Windows-buildable file; use '|=' to preserve CREATE_NO_WINDOW")
					}
				}
			}
		}
		return true
	})

	return violations, nil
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

var nonWindowsGOOS = map[string]bool{
	"aix":       true,
	"android":   true,
	"darwin":    true,
	"dragonfly": true,
	"freebsd":   true,
	"hurd":      true,
	"illumos":   true,
	"ios":       true,
	"js":        true,
	"linux":     true,
	"netbsd":    true,
	"openbsd":   true,
	"plan9":     true,
	"solaris":   true,
	"unix":      true,
	"wasip1":    true,
	"zos":       true,
}

var knownGOARCH = map[string]bool{
	"386":      true,
	"amd64":    true,
	"arm":      true,
	"arm64":    true,
	"loong64":  true,
	"mips":     true,
	"mips64":   true,
	"mips64le": true,
	"mipsle":   true,
	"ppc64":    true,
	"ppc64le":  true,
	"riscv64":  true,
	"s390x":    true,
	"wasm":     true,
}

// fileCanBuildOnWindows reports whether a Go source file can compile under any
// GOOS=windows configuration (amd64/arm64/386, cgo on or off), accounting for
// both Go's _GOOS/_GOARCH filename conventions and //go:build (or legacy
// // +build) constraints via go/build/constraint.
func fileCanBuildOnWindows(path string, file *ast.File) bool {
	base := strings.TrimSuffix(filepath.Base(path), ".go")
	base = strings.TrimSuffix(base, "_test")
	parts := strings.Split(base, "_")
	if len(parts) >= 2 {
		last := parts[len(parts)-1]
		if nonWindowsGOOS[last] {
			return false
		}
		if len(parts) >= 3 && knownGOARCH[last] && nonWindowsGOOS[parts[len(parts)-2]] {
			return false
		}
	}

	var goBuildExpr constraint.Expr
	var plusBuildExprs []constraint.Expr
	for _, cg := range file.Comments {
		if cg.Pos() >= file.Package {
			break
		}
		for _, c := range cg.List {
			line := strings.TrimSpace(c.Text)
			if constraint.IsGoBuild(line) {
				if expr, err := constraint.Parse(line); err == nil {
					goBuildExpr = expr
				}
			} else if constraint.IsPlusBuild(line) {
				if expr, err := constraint.Parse(line); err == nil {
					plusBuildExprs = append(plusBuildExprs, expr)
				}
			}
		}
	}

	if goBuildExpr == nil && len(plusBuildExprs) == 0 {
		return true
	}

	evalOnWindows := func(expr constraint.Expr) bool {
		for _, arch := range []string{"amd64", "arm64", "386"} {
			for _, cgo := range []bool{false, true} {
				ok := expr.Eval(func(tag string) bool {
					switch {
					case tag == "windows":
						return true
					case tag == arch:
						return true
					case tag == "cgo":
						return cgo
					case strings.HasPrefix(tag, "go1."):
						return true
					default:
						return false
					}
				})
				if ok {
					return true
				}
			}
		}
		return false
	}

	if goBuildExpr != nil {
		return evalOnWindows(goBuildExpr)
	}
	for _, expr := range plusBuildExprs {
		if !evalOnWindows(expr) {
			return false
		}
	}
	return true
}
