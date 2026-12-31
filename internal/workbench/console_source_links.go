package workbench

import (
	"archive/zip"
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

const consoleSourceLinkLookupTimeout = 5 * time.Second

func consoleLinkModuleDir(cfg goRunConfig) string {
	if m := strings.TrimSpace(cfg.ModuleDir); m != "" && m != "." {
		return m
	}
	return strings.TrimSpace(cfg.WorkingDirectory)
}

// openConsoleSourceLink resolves a clickable console source link (file:line, JVM stack frame,
// or JVM exception class name) off the engine goroutine and opens the target in the editor.
func (w *workbench) openConsoleSourceLink(tree *projectTree, workingDir string, link workspace.ConsoleSourceLink) {
	if w.disposed || tree == nil || tree.root == nil || (link.Path == "" && link.ClassName == "") {
		return
	}
	if w.consoleLinkCancel != nil {
		w.consoleLinkCancel()
		w.consoleLinkCancel = nil
	}
	root := tree.root
	rootPath := root.Path
	baseCtx := tree.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	lookupCtx, cancel := context.WithTimeout(baseCtx, consoleSourceLinkLookupTimeout)
	w.consoleLinkCancel = cancel
	w.request++
	req := w.request
	beforeResolve := w.consoleLinkBeforeResolve
	cx := w.cx
	var jdkHome string
	var attachedSources []string
	if link.ClassName != "" {
		jdkHome = w.effectiveJavaHome(rootPath)
		attachedSources = slices.Clone(w.effectiveJavaPreferences(rootPath).AttachedSources)
	}

	posted := false
	postOpen := func(target string, open editorOpening) {
		posted = true
		cx.Post(func() {
			defer cancel()
			if !w.disposed && w.request == req && w.project.Get() == tree && lookupCtx.Err() == nil {
				w.openEditor(root, target, open)
			}
		})
	}

	go func() {
		defer func() {
			if !posted {
				cancel()
			}
		}()
		if beforeResolve != nil {
			beforeResolve(lookupCtx)
		}
		if lookupCtx.Err() != nil {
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
							_, outerSimple, innerSimple := splitJavaOuterAndInnerSimple(link.ClassName)
							resolvedLine = findMethodOrClassLineInRoot(osRoot, rel, outerSimple, innerSimple, link.MethodName)
							_ = osRoot.Close()
						}
					}
				}
			}

			// 2. Resolve JVM class across main/test source roots and multi-module subtrees.
			if rel == "" {
				rel, resolvedLine = resolveJavaClassSourceFileWithHint(lookupCtx, rootPath, workingDir, link.ClassName, link.MethodName, link.Path)
			}

			if rel != "" {
				if lookupCtx.Err() != nil {
					return
				}
				targetLine := max(0, resolvedLine)
				if link.Line > 0 {
					targetLine = link.Line - 1
				}
				at := editor.Position{Line: targetLine}
				postOpen(rel, editorOpening{position: &at})
				return
			}

			// 3. Fallback: check attached source dirs/archives and JDK src.zip (read-only, no external processes).
			needLine := link.Line <= 0
			extTarget, extReadOnly, extLine := resolveExternalJavaClassSource(lookupCtx, jdkHome, attachedSources, link.ClassName, link.MethodName, link.Path, needLine)
			if extTarget == "" || lookupCtx.Err() != nil {
				return
			}
			targetLine := max(0, extLine)
			if link.Line > 0 {
				targetLine = link.Line - 1
			}
			at := editor.Position{Line: targetLine}
			postOpen(extTarget, editorOpening{position: &at, externalReadOnly: extReadOnly})
			return
		}

		// Non-JVM file:line link (Python, Go, Rust, JS/TS, C/C++, or standalone short filename).
		rel, ok := resolvePythonProjectFile(rootPath, workingDir, link.Path)
		if !ok && isSafeSingleFileName(strings.TrimSpace(link.Path)) {
			rel, ok = resolveProjectFileByBasename(lookupCtx, rootPath, workingDir, strings.TrimSpace(link.Path))
		}
		if !ok || lookupCtx.Err() != nil {
			return
		}
		if _, err := root.OpenDocument(rel); err != nil {
			return
		}
		if lookupCtx.Err() != nil {
			return
		}
		at := editor.Position{Line: max(0, link.Line-1)}
		postOpen(rel, editorOpening{position: &at})
	}()
}

// resolveProjectFileByBasename performs a bounded, symlink-safe project search via os.OpenRoot
// for a bare filename (e.g. "Foo.java" or "Main.kt") when direct root/workingDir lookup misses.
func resolveProjectFileByBasename(ctx context.Context, rootPath, workingDir, baseName string) (string, bool) {
	if strings.TrimSpace(rootPath) == "" || !isSafeSingleFileName(baseName) || ctx.Err() != nil {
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
			if ctx.Err() != nil {
				return fs.SkipAll
			}
			if wErr != nil {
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
		if ctx.Err() != nil {
			return "", false
		}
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

func isSafeArchiveEntryName(rawName string) bool {
	if rawName == "" || strings.Contains(rawName, "!/") || strings.ContainsRune(rawName, '\x00') || strings.ContainsRune(rawName, '\\') {
		return false
	}
	name := strings.TrimPrefix(rawName, "/")
	if name == "" {
		return false
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// resolveExternalJavaClassSource looks up an external JVM class (such as JDK or attached library
// sources) strictly from explicitly attached source directories/archives or the configured JDK's
// src.zip. It performs read-only filesystem/zip reads and never spawns external processes.
func resolveExternalJavaClassSource(ctx context.Context, jdkHome string, attachedSources []string, fqcn, methodName, fileHint string, needLine bool) (targetPath string, externalReadOnly bool, line int) {
	cleanClass, simpleName, innerSimple := splitJavaOuterAndInnerSimple(fqcn)
	if !isSafeJavaFQCN(cleanClass) || ctx.Err() != nil {
		return "", false, 0
	}
	relBase := strings.ReplaceAll(cleanClass, ".", "/")
	pkgSlash := ""
	if dot := strings.LastIndexByte(cleanClass, '.'); dot >= 0 {
		pkgSlash = strings.ReplaceAll(cleanClass[:dot], ".", "/")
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
		trimmedSrc := strings.TrimSpace(src)
		if trimmedSrc == "" {
			continue
		}
		cleanSrc := filepath.Clean(trimmedSrc)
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
					ln := 0
					if needLine {
						ln = findMethodOrClassLineInRoot(osRoot, cand, simpleName, innerSimple, methodName)
					}
					_ = osRoot.Close()
					return filepath.Join(cleanSrc, filepath.FromSlash(cand)), true, ln
				}
			}
			_ = osRoot.Close()
			continue
		}
		lower := strings.ToLower(cleanSrc)
		if strings.HasSuffix(lower, ".jar") || strings.HasSuffix(lower, ".zip") {
			if entry, ln, ok := findJavaSourceInArchive(ctx, cleanSrc, candidates, simpleName, innerSimple, methodName, needLine); ok {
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
				if entry, ln, ok := findJavaSourceInArchive(ctx, srcZip, candidates, simpleName, innerSimple, methodName, needLine); ok {
					return srcZip + "!/" + entry, false, ln
				}
			}
		}
	}
	return "", false, 0
}

func findJavaSourceInArchive(ctx context.Context, archivePath string, candidates []string, simpleName, innerSimple, methodName string, needLine bool) (string, int, bool) {
	if ctx.Err() != nil {
		return "", 0, false
	}
	r, err := zip.OpenReader(archivePath)
	if err != nil {
		return "", 0, false
	}
	defer r.Close()

	var matchedEntry string
	var matchedFile *zip.File
	for _, f := range r.File {
		if ctx.Err() != nil {
			return "", 0, false
		}
		if f.FileInfo().IsDir() || !isSafeArchiveEntryName(f.Name) {
			continue
		}
		name := strings.TrimPrefix(f.Name, "/")
		for _, cand := range candidates {
			if name == cand {
				matchedEntry = name
				matchedFile = f
				break
			}
			// JDK 9+ src.zip prefixes entries with a single module directory (e.g. "java.base/java/lang/String.java").
			if strings.HasSuffix(name, "/"+cand) {
				prefix := strings.TrimSuffix(name, "/"+cand)
				if prefix != "" && !strings.Contains(prefix, "/") {
					matchedEntry = name
					matchedFile = f
					break
				}
			}
		}
		if matchedEntry != "" {
			break
		}
	}
	if matchedEntry == "" || matchedFile == nil {
		return "", 0, false
	}
	ln := 0
	if needLine {
		if rc, openErr := matchedFile.Open(); openErr == nil {
			raw, readErr := io.ReadAll(io.LimitReader(rc, javaSourceMaxReadBytes))
			_ = rc.Close()
			if readErr == nil {
				ln = findMethodOrClassLineInSource(string(raw), simpleName, innerSimple, methodName)
			}
		}
	}
	return matchedEntry, ln, true
}
