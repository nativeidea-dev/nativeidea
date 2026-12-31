package workbench

import (
	"archive/zip"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base/editor"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

// openConsoleSourceLink resolves a clickable console source link (file:line, JVM stack frame,
// or JVM exception class name) off the engine goroutine and opens the target in the editor.
func (w *workbench) openConsoleSourceLink(tree *projectTree, workingDir string, link workspace.ConsoleSourceLink) {
	if tree == nil || tree.root == nil || (link.Path == "" && link.ClassName == "") {
		return
	}
	root := tree.root
	rootPath := root.Path
	ctx := tree.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	cx := w.cx
	var jdkHome string
	var attachedSources []string
	if link.ClassName != "" {
		jdkHome = w.effectiveJavaHome(rootPath)
		attachedSources = slices.Clone(w.effectiveJavaPreferences(rootPath).AttachedSources)
	}

	go func() {
		if ctx.Err() != nil {
			return
		}
		if link.ClassName != "" {
			// 1. If link.Path already contains a directory component (or is absolute), try direct project path first.
			var rel string
			var resolvedLine int
			if trimmedPath := strings.TrimSpace(link.Path); trimmedPath != "" &&
				(filepath.IsAbs(trimmedPath) || strings.ContainsAny(trimmedPath, `/\`)) {
				if r, ok := resolvePythonProjectFile(rootPath, workingDir, trimmedPath); ok {
					rel = r
					if link.Line <= 0 {
						if osRoot, err := os.OpenRoot(filepath.Clean(rootPath)); err == nil {
							simple := link.ClassName
							if dollar := strings.IndexByte(simple, '$'); dollar >= 0 {
								simple = simple[:dollar]
							}
							if dot := strings.LastIndexByte(simple, '.'); dot >= 0 {
								simple = simple[dot+1:]
							}
							resolvedLine = findMethodOrClassLineInRoot(osRoot, rel, simple, link.MethodName)
							_ = osRoot.Close()
						}
					}
				}
			}

			// 2. Resolve JVM class across main/test source roots and multi-module subtrees.
			if rel == "" {
				rel, resolvedLine = resolveJavaClassSourceFileWithHint(ctx, rootPath, workingDir, link.ClassName, link.MethodName, link.Path)
			}

			if rel != "" {
				if ctx.Err() != nil {
					return
				}
				targetLine := max(0, resolvedLine)
				if link.Line > 0 {
					targetLine = link.Line - 1
				}
				cx.Post(func() {
					if w.project.Get() == tree && ctx.Err() == nil {
						at := editor.Position{Line: targetLine}
						w.openEditor(root, rel, editorOpening{position: &at})
					}
				})
				return
			}

			// 3. Fallback: check attached source dirs/archives and JDK src.zip (read-only, no external processes).
			extTarget, extReadOnly, extLine := resolveExternalJavaClassSource(ctx, jdkHome, attachedSources, link.ClassName, link.MethodName, link.Path)
			if extTarget == "" || ctx.Err() != nil {
				return
			}
			targetLine := max(0, extLine)
			if link.Line > 0 {
				targetLine = link.Line - 1
			}
			cx.Post(func() {
				if w.project.Get() == tree && ctx.Err() == nil {
					at := editor.Position{Line: targetLine}
					w.openEditor(root, extTarget, editorOpening{position: &at, externalReadOnly: extReadOnly})
				}
			})
			return
		}

		// Non-JVM file:line link (Python, Go, Rust, JS/TS, C/C++, or standalone short filename).
		rel, ok := resolvePythonProjectFile(rootPath, workingDir, link.Path)
		if !ok && isSafeSingleFileName(strings.TrimSpace(link.Path)) {
			rel, ok = resolveProjectFileByBasename(ctx, rootPath, workingDir, strings.TrimSpace(link.Path))
		}
		if !ok || ctx.Err() != nil {
			return
		}
		if _, err := root.OpenDocument(rel); err != nil {
			return
		}
		cx.Post(func() {
			if w.project.Get() == tree && ctx.Err() == nil {
				at := editor.Position{Line: max(0, link.Line-1)}
				w.openEditor(root, rel, editorOpening{position: &at})
			}
		})
	}()
}

// resolveProjectFileByBasename performs a bounded, symlink-safe project search via os.OpenRoot
// for a bare filename (e.g. "Foo.java" or "Main.kt") when direct root/workingDir lookup misses.
func resolveProjectFileByBasename(ctx context.Context, rootPath, workingDir, baseName string) (string, bool) {
	if strings.TrimSpace(rootPath) == "" || !isSafeSingleFileName(baseName) {
		return "", false
	}
	cleanRoot := filepath.Clean(rootPath)
	osRoot, err := os.OpenRoot(cleanRoot)
	if err != nil {
		return "", false
	}
	defer osRoot.Close()

	walkFrom := func(startDir string) (string, bool) {
		var found string
		visited := 0
		_ = fs.WalkDir(osRoot.FS(), startDir, func(p string, d fs.DirEntry, wErr error) error {
			if wErr != nil || ctx.Err() != nil {
				return fs.SkipDir
			}
			visited++
			if visited > 4000 {
				return fs.SkipAll
			}
			if d.Type()&fs.ModeSymlink != 0 {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				name := d.Name()
				if name == ".git" || name == "target" || name == "build" || name == "node_modules" || name == ".gradle" {
					return fs.SkipDir
				}
				return nil
			}
			if d.Name() == baseName {
				found = p
				return fs.SkipAll
			}
			return nil
		})
		return found, found != ""
	}

	if wd := strings.TrimSpace(workingDir); wd != "" && wd != "." {
		cand := wd
		if !filepath.IsAbs(cand) {
			cand = filepath.Join(cleanRoot, filepath.FromSlash(wd))
		}
		if relWD, rErr := filepath.Rel(cleanRoot, filepath.Clean(cand)); rErr == nil && relWD != "." && filepath.IsLocal(relWD) {
			if found, ok := walkFrom(filepath.ToSlash(relWD)); ok {
				return found, true
			}
		}
	}
	return walkFrom(".")
}

// resolveExternalJavaClassSource looks up an external JVM class (such as JDK or attached library
// sources) strictly from explicitly attached source directories/archives or the configured JDK's
// src.zip. It performs read-only filesystem/zip reads and never spawns external processes.
func resolveExternalJavaClassSource(ctx context.Context, jdkHome string, attachedSources []string, fqcn, methodName, fileHint string) (targetPath string, externalReadOnly bool, line int) {
	cleanClass := strings.TrimSpace(fqcn)
	if dollar := strings.IndexByte(cleanClass, '$'); dollar >= 0 {
		cleanClass = cleanClass[:dollar]
	}
	if !isSafeJavaFQCN(cleanClass) || ctx.Err() != nil {
		return "", false, 0
	}
	relBase := strings.ReplaceAll(cleanClass, ".", "/")
	pkgSlash := ""
	simpleName := cleanClass
	if dot := strings.LastIndexByte(cleanClass, '.'); dot >= 0 {
		pkgSlash = strings.ReplaceAll(cleanClass[:dot], ".", "/")
		simpleName = cleanClass[dot+1:]
	}

	var candidates []string
	if hint := strings.TrimSpace(fileHint); isSafeSingleFileName(hint) {
		if pkgSlash != "" {
			candidates = append(candidates, pkgSlash+"/"+hint)
		} else {
			candidates = append(candidates, hint)
		}
	}
	for _, ext := range []string{".java", ".kt"} {
		cand := relBase + ext
		if !slices.Contains(candidates, cand) {
			candidates = append(candidates, cand)
		}
	}

	for _, src := range attachedSources {
		if ctx.Err() != nil {
			return "", false, 0
		}
		cleanSrc := filepath.Clean(strings.TrimSpace(src))
		if cleanSrc == "" {
			continue
		}
		info, err := os.Stat(cleanSrc)
		if err != nil {
			continue
		}
		if info.IsDir() {
			osRoot, rErr := os.OpenRoot(cleanSrc)
			if rErr != nil {
				continue
			}
			for _, cand := range candidates {
				if fi, sErr := osRoot.Lstat(cand); sErr == nil && !fi.IsDir() && fi.Mode()&os.ModeSymlink == 0 {
					ln := findMethodOrClassLineInRoot(osRoot, cand, simpleName, methodName)
					_ = osRoot.Close()
					return filepath.Join(cleanSrc, filepath.FromSlash(cand)), true, ln
				}
			}
			_ = osRoot.Close()
			continue
		}
		lower := strings.ToLower(cleanSrc)
		if strings.HasSuffix(lower, ".jar") || strings.HasSuffix(lower, ".zip") {
			if entry, ln, ok := findJavaSourceInArchive(ctx, cleanSrc, candidates, simpleName, methodName); ok {
				return cleanSrc + "!/" + entry, false, ln
			}
		}
	}

	if jdk := strings.TrimSpace(jdkHome); jdk != "" && ctx.Err() == nil {
		for _, srcZip := range []string{
			filepath.Join(jdk, "lib", "src.zip"),
			filepath.Join(jdk, "src.zip"),
		} {
			if info, err := os.Stat(srcZip); err == nil && !info.IsDir() {
				if entry, ln, ok := findJavaSourceInArchive(ctx, srcZip, candidates, simpleName, methodName); ok {
					return srcZip + "!/" + entry, false, ln
				}
			}
		}
	}
	return "", false, 0
}

func findJavaSourceInArchive(ctx context.Context, archivePath string, candidates []string, simpleName, methodName string) (string, int, bool) {
	if ctx.Err() != nil {
		return "", 0, false
	}
	r, err := zip.OpenReader(archivePath)
	if err != nil {
		return "", 0, false
	}
	defer r.Close()

	var matchedEntry string
	for _, f := range r.File {
		if ctx.Err() != nil {
			return "", 0, false
		}
		if f.FileInfo().IsDir() {
			continue
		}
		name := strings.TrimPrefix(filepath.ToSlash(f.Name), "/")
		for _, cand := range candidates {
			if name == cand {
				matchedEntry = name
				break
			}
			// JDK 9+ src.zip prefixes entries with a single module directory (e.g. "java.base/java/lang/String.java").
			if strings.HasSuffix(name, "/"+cand) {
				prefix := strings.TrimSuffix(name, "/"+cand)
				if prefix != "" && !strings.Contains(prefix, "/") {
					matchedEntry = name
					break
				}
			}
		}
		if matchedEntry != "" {
			break
		}
	}
	if matchedEntry == "" {
		return "", 0, false
	}
	ln := 0
	if raw, rErr := workspace.ReadJarEntry(archivePath, matchedEntry); rErr == nil {
		ln = findMethodOrClassLineInSource(string(raw), simpleName, methodName)
	}
	return matchedEntry, ln, true
}
