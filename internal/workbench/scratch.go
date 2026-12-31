package workbench

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

const (
	newScratchID            = "file.newScratchFile"
	scratchRootID           = "\x00scratches"
	externalLibrariesRootID = "\x00external-libraries"
	externalGoSDKID         = "\x00external-go-sdk"
	externalGoModulesID     = "\x00external-go-modules"
	externalPythonSDKID     = "\x00external-python-sdk"
	externalJavaJDKID       = "\x00external-java-jdk"
	externalJavaDepsID      = "\x00external-java-deps"
	externalJarPrefix       = "\x00jar:"
)

type scratchLanguage struct{ name, extension, template string }

var scratchLanguages = []scratchLanguage{
	{".env", "env", ""},
	{"Arduino", "ino", ""},
	{"AsciiDoc", "adoc", ""},
	{"Astro", "astro", ""},
	{"Avalonia XAML", "axaml", ""},
	{"Batch", "bat", ""},
	{"C", "c", "int main(void) {\n    $END$\n    return 0;\n}\n"},
	{"C#", "cs", ""},
	{"C++", "cpp", "int main() {\n    $END$\n    return 0;\n}\n"},
	{"Clojure", "clj", ""},
	{"CMake", "cmake", ""},
	{"CSS", "css", ""},
	{"D", "d", ""},
	{"Dart", "dart", ""},
	{"Diff", "diff", ""},
	{"Django Template", "djhtml", ""},
	{"Dockerfile", "dockerfile", ""},
	{"Elixir", "ex", ""},
	{"ERB", "erb", ""},
	{"Erlang", "erl", ""},
	{"F#", "fs", ""},
	{"FreeMarker", "ftl", ""},
	{"GDScript", "gd", ""},
	{"Gherkin", "feature", ""},
	{"Go", "go", "package main\n\nfunc main() {\n\t$END$\n}\n"},
	{"Go Template", "gotmpl", ""},
	{"Godot Resource", "tscn", ""},
	{"Godot Shader", "gdshader", ""},
	{"GraphQL", "graphql", ""},
	{"Groovy", "groovy", ""},
	{"Haskell", "hs", ""},
	{"HCL", "hcl", ""},
	{"HTML", "html", ""},
	{"Ignore File", "gitignore", ""},
	{"INI", "ini", ""},
	{"Java", "java", "class Scratch {\n    public static void main(String[] args) {\n        $END$\n    }\n}\n"},
	{"JavaScript", "js", ""},
	{"JavaScript JSX", "jsx", ""},
	{"JSON", "json", ""},
	{"JSON with Comments", "jsonc", ""},
	{"JSP", "jsp", ""},
	{"Julia", "jl", ""},
	{"Kotlin", "kt", "fun main() {\n    $END$\n}\n"},
	{"LaTeX", "tex", ""},
	{"Less", "less", ""},
	{"Log", "log", ""},
	{"Lua", "lua", ""},
	{"Makefile", "mk", ""},
	{"Markdown", "md", ""},
	{"Nix", "nix", ""},
	{"Objective-C", "m", ""},
	{"Objective-C++", "mm", ""},
	{"OCaml", "ml", ""},
	{"OCaml Interface", "mli", ""},
	{"Perl", "pl", ""},
	{"PHP", "php", ""},
	{"Plain Text", "txt", ""},
	{"PowerShell", "ps1", ""},
	{"Prisma", "prisma", ""},
	{"Properties", "properties", ""},
	{"Protocol Buffers", "proto", ""},
	{"Python", "py", ""},
	{"R", "r", ""},
	{"reStructuredText", "rst", ""},
	{"Ruby", "rb", ""},
	{"Rust", "rs", "fn main() {\n    $END$\n}\n"},
	{"Sass", "sass", ""},
	{"Scala", "scala", ""},
	{"SCSS", "scss", ""},
	{"Shell Script", "sh", ""},
	{"Slint", "slint", ""},
	{"SQL", "sql", ""},
	{"Svelte", "svelte", ""},
	{"Swift", "swift", ""},
	{"Terraform", "tf", ""},
	{"Terraform Variables", "tfvars", ""},
	{"TOML", "toml", ""},
	{"TypeScript", "ts", ""},
	{"TypeScript JSX", "tsx", ""},
	{"Typst", "typ", ""},
	{"Vue", "vue", ""},
	{"XML", "xml", ""},
	{"YAML", "yaml", ""},
	{"Zig", "zig", ""},
}

func (w *workbench) scratchDirectory() string {
	if data := w.cx.DataDir(); data != "" {
		return filepath.Join(data, "scratches")
	}
	return ""
}

func scratchFilePath(dir, path string) bool {
	return dir != "" && filepath.IsAbs(path) && filepath.Clean(path) == path && filepath.Dir(path) == dir && filepath.Base(path) != "."
}

func openWorkbenchDocumentAs(root *workspace.Folder, scratches, path string, asText bool, options ...workspace.EncodingOptions) (*workspace.Document, error) {
	folder, name, err := workbenchFileScope(root, scratches, path)
	if err != nil {
		return nil, err
	}
	encodingOptions := workspace.EncodingOptions{Fallback: "utf-8"}
	if len(options) > 0 {
		encodingOptions = options[0]
	}
	return folder.OpenEditorDocumentWithEncoding(name, asText, encodingOptions)
}

func workbenchFileScope(root *workspace.Folder, scratches, path string) (*workspace.Folder, string, error) {
	if scratchFilePath(scratches, path) {
		folder, err := workspace.OpenScratches(scratches, false)
		return folder, filepath.Base(path), err
	}
	return root, path, nil
}

func (t *projectTree) readScratches() {
	if t.scratchDir == "" {
		return
	}
	t.reads[scratchRootID]++
	revision := t.reads[scratchRootID]
	go func() {
		var items []base.TreeItem
		folder, err := workspace.OpenScratches(t.scratchDir, false)
		if err == nil {
			for _, file := range folder.Entries {
				if file.Type().IsRegular() && !strings.HasPrefix(file.Name(), ".nativeidea-") {
					items = append(items, base.TreeItem{ID: filepath.Join(folder.Path, file.Name()), Label: file.Name()})
				}
			}
		}
		t.w.cx.Post(func() {
			if t.w.project.Get() != t || t.reads[scratchRootID] != revision {
				return
			}
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.w.reportFolderError(locales.ProjectEntryFailed(t.w.cx, t.w.reason(err)))
			}
			t.scratchFiles.Set(items)
		})
	}()
}

func (t *projectTree) scratchTree(tr locales.Messages) base.TreeItem {
	items := t.scratchFiles.Get()
	if len(items) == 0 {
		items = []base.TreeItem{{ID: "\x00scratches-empty", Label: tr.EmptyFolder(), Disabled: true}}
	}
	return base.TreeItem{ID: scratchRootID, Label: tr.Scratches(), Children: items}
}

func externalLibrariesTree(tr locales.Messages, goModules []string, version string, tree *projectTree, open map[string]bool) base.TreeItem {
	children := make([]base.TreeItem, 0, 3)
	if len(goModules) != 0 {
		children = append(children,
			base.TreeItem{ID: externalGoSDKID, Label: tr.ProjectGoSDK(version)},
			base.TreeItem{ID: externalGoModulesID, Label: tr.ProjectGoModules()},
		)
	}
	if tree != nil {
		if pyNode, ok := tree.pythonExternalLibraryNode(tr, open); ok {
			children = append(children, pyNode)
		}
		children = append(children, tree.javaExternalLibraryNodes(tr, open)...)
	}
	if len(children) == 0 {
		children = append(children, base.TreeItem{ID: "\x00external-libraries-empty", Label: tr.EmptyFolder(), Disabled: true})
	}
	return base.TreeItem{ID: externalLibrariesRootID, Label: tr.ProjectExternalLibraries(), Children: children}
}

func (t *projectTree) externalLibraryRoots() []string {
	if t == nil {
		return nil
	}
	var roots []string
	// Prioritize explicitly attached project/global library sources before
	// large system stdlib trees so bounded external scans never starve them.
	for _, src := range t.w.effectiveJavaPreferences(t.root.Path).AttachedSources {
		clean := filepath.Clean(src)
		if info, err := os.Stat(clean); err == nil && info.IsDir() && !slices.Contains(roots, clean) {
			roots = append(roots, clean)
		}
	}
	if py := t.pythonSDK.Get(); py.Valid && py.Path != "" {
		for _, sp := range py.SitePackages {
			if sp != "" {
				clean := filepath.Clean(sp)
				if !slices.Contains(roots, clean) {
					roots = append(roots, clean)
				}
			}
		}
		if py.StdlibPath != "" {
			clean := filepath.Clean(py.StdlibPath)
			if !slices.Contains(roots, clean) {
				roots = append(roots, clean)
			}
		}
	}
	return roots
}

func (t *projectTree) javaExternalLibraryNodes(tr locales.Messages, open map[string]bool) []base.TreeItem {
	if t == nil || !javaProjectPresent(t) {
		return nil
	}
	var nodes []base.TreeItem
	javaPrefs := t.w.effectiveJavaPreferences(t.root.Path)
	jdkLabel := "JDK"
	if javaPrefs.JDKHome != "" {
		jdkLabel = filepath.Base(javaPrefs.JDKHome)
	}
	nodes = append(nodes, base.TreeItem{
		ID:    externalJavaJDKID,
		Label: tr.ProjectJavaJDK(jdkLabel),
	})
	if !open[externalLibrariesRootID] && !open[externalJavaDepsID] {
		return nodes
	}

	var depItems []base.TreeItem
	seen := make(map[string]bool)
	addJarNode := func(label, jarPath string) {
		clean := filepath.Clean(jarPath)
		if clean == "" || seen[clean] {
			return
		}
		seen[clean] = true
		jarID := externalJarPrefix + clean
		depItems = append(depItems, base.TreeItem{
			ID:       jarID,
			Label:    label,
			Children: t.externalJarChildren(clean, open, tr),
		})
	}

	// Include explicitly attached source directories and source JARs from Java Settings.
	for _, src := range javaPrefs.AttachedSources {
		clean := filepath.Clean(src)
		info, err := os.Stat(clean)
		if err != nil {
			continue
		}
		if info.IsDir() {
			if !seen[clean] {
				seen[clean] = true
				depItems = append(depItems, base.TreeItem{
					ID:       clean + string(filepath.Separator),
					Label:    filepath.Base(clean) + " (sources)",
					Children: t.externalDirChildren(clean, open, tr),
				})
			}
		} else if strings.HasSuffix(strings.ToLower(clean), ".jar") {
			addJarNode(filepath.Base(clean), clean)
		}
	}

	// Include resolved Maven / Gradle dependency JARs (preferring sibling *-sources.jar when available).
	mavenPrefs := t.w.effectiveMavenExecutionSettings(t.root.Path)
	gradlePrefs := t.w.effectiveGradlePreferences(t.root.Path)
	if layout, err := t.root.ResolveJavaProjectClasspath(workspace.JavaBuildOptions{
		MavenLocalRepository: mavenPrefs.LocalRepository,
		GradleUserHome:       gradlePrefs.UserHome,
	}); err == nil {
		for _, cpEntry := range layout.TestClasspath {
			if !strings.HasSuffix(strings.ToLower(cpEntry), ".jar") {
				continue
			}
			display := filepath.Base(cpEntry)
			targetJar := cpEntry
			if srcJar := workspace.LocateDependencySourcesJar(cpEntry); srcJar != "" {
				targetJar = srcJar
				display += " [sources]"
			}
			addJarNode(display, targetJar)
		}
	}

	if len(depItems) > 0 {
		nodes = append(nodes, base.TreeItem{
			ID:       externalJavaDepsID,
			Label:    tr.ProjectJavaDependencies(),
			Children: depItems,
		})
	}
	return nodes
}

func (t *projectTree) externalJarChildren(jarPath string, open map[string]bool, tr locales.Messages) []base.TreeItem {
	jarID := externalJarPrefix + jarPath
	entries, loaded := t.jarEntries[jarPath]
	if !open[jarID] || !loaded {
		return []base.TreeItem{{ID: "\x00jar-loading:" + jarPath, Label: tr.Loading(), Disabled: true}}
	}
	if len(entries) == 0 {
		return []base.TreeItem{{ID: "\x00jar-empty:" + jarPath, Label: tr.EmptyFolder(), Disabled: true}}
	}
	items := make([]base.TreeItem, 0, len(entries))
	for _, entry := range entries {
		items = append(items, base.TreeItem{
			ID:    jarPath + "!/" + entry,
			Label: entry,
		})
	}
	return items
}

func (t *projectTree) readExternalJar(jarPath string) {
	clean := filepath.Clean(jarPath)
	if clean == "" {
		return
	}
	key := externalJarPrefix + clean
	t.reads[key]++
	id := t.reads[key]
	go func() {
		if t.ctx.Err() != nil {
			return
		}
		entries, err := workspace.ListJarEntries(clean, 300)
		t.w.cx.Post(func() {
			if t.w.project.Get() != t || t.reads[key] != id {
				return
			}
			if err != nil {
				t.jarEntries[clean] = nil
			} else {
				t.jarEntries[clean] = entries
			}
			t.revision.Update(func(n int) int { return n + 1 })
		})
	}()
}

func (t *projectTree) externalLibraryRootFor(path string) string {
	root, _ := t.resolveExternalLibraryPath(path)
	return root
}

// resolveExternalLibraryPath matches path against the project's external library
// roots, tolerating macOS /var -> /private/var and framework/Cellar symlinks.
// It returns the matched root directory and the clean relative path within it.
func (t *projectTree) resolveExternalLibraryPath(path string) (string, string) {
	if t == nil {
		return "", ""
	}
	return resolveExternalLibraryPathInRoots(t.externalLibraryRoots(), path)
}

func resolveExternalLibraryPathInRoots(roots []string, path string) (string, string) {
	if len(roots) == 0 || path == "" || isVirtualProjectTreeID(path) {
		return "", ""
	}
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return "", ""
	}
	for _, root := range roots {
		if clean == root {
			return root, "."
		}
		if rel, err := filepath.Rel(root, clean); err == nil && filepath.IsLocal(rel) && rel != "." {
			return root, rel
		}
	}
	realPath, errPath := filepath.EvalSymlinks(clean)
	if errPath != nil {
		return "", ""
	}
	realPath = filepath.Clean(realPath)
	for _, root := range roots {
		realRoot, errRoot := filepath.EvalSymlinks(root)
		if errRoot != nil {
			continue
		}
		realRoot = filepath.Clean(realRoot)
		if realPath == realRoot {
			return realRoot, "."
		}
		if rel, err := filepath.Rel(realRoot, realPath); err == nil && filepath.IsLocal(rel) && rel != "." {
			return realRoot, rel
		}
	}
	return "", ""
}

func (t *projectTree) pythonExternalLibraryNode(tr locales.Messages, open map[string]bool) (base.TreeItem, bool) {
	hasPythonOverride := t.w.pythonProjectPreferences.Get()[t.root.Path].InterpreterPath != ""
	if !hasPythonOverride && !t.isPythonProject() {
		return base.TreeItem{}, false
	}
	py := t.pythonSDK.Get()
	if !py.Valid || py.Path == "" {
		return base.TreeItem{}, false
	}
	ver := py.Version
	if ver == "" {
		ver = "3"
	}
	var roots []base.TreeItem
	for _, sp := range py.SitePackages {
		clean := filepath.Clean(sp)
		label := tr.ProjectPythonSitePackages()
		if len(py.SitePackages) > 1 {
			label = filepath.Base(filepath.Dir(clean)) + "/" + filepath.Base(clean)
		}
		roots = append(roots, base.TreeItem{
			ID:       clean + string(filepath.Separator),
			Label:    label,
			Children: t.externalDirChildren(clean, open, tr),
		})
	}
	if py.StdlibPath != "" {
		clean := filepath.Clean(py.StdlibPath)
		roots = append(roots, base.TreeItem{
			ID:       clean + string(filepath.Separator),
			Label:    tr.ProjectPythonStdlib(),
			Children: t.externalDirChildren(clean, open, tr),
		})
	}
	if len(roots) == 0 {
		roots = []base.TreeItem{{ID: "\x00external-python-empty", Label: tr.EmptyFolder(), Disabled: true}}
	}
	return base.TreeItem{
		ID:       externalPythonSDKID,
		Label:    tr.ProjectPythonSDK(ver),
		Children: roots,
	}, true
}

func (t *projectTree) externalDirChildren(dirPath string, open map[string]bool, tr locales.Messages) []base.TreeItem {
	if t.externalDirsRev != nil {
		t.externalDirsRev.Get()
	}
	hint := base.TreeItem{ID: "\x00ext:" + dirPath, Disabled: true}
	dir := t.externalDirs[dirPath]
	if !open[dirPath] || dir == nil {
		hint.Label = tr.Loading()
		return []base.TreeItem{hint}
	}
	entries := slices.Clone(dir.Entries)
	if !t.w.projectFoldersFirst.Get() {
		slices.SortStableFunc(entries, func(a, b fs.DirEntry) int {
			return strings.Compare(strings.ToLower(a.Name()), strings.ToLower(b.Name()))
		})
	}
	items := make([]base.TreeItem, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if name == "__pycache__" || strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(dirPath, name)
		if entry.IsDir() {
			items = append(items, base.TreeItem{
				ID:       full + string(filepath.Separator),
				Label:    name,
				Children: t.externalDirChildren(full, open, tr),
			})
		} else {
			items = append(items, base.TreeItem{
				ID:    full,
				Label: name,
			})
		}
	}
	if len(items) == 0 {
		hint.Label = tr.EmptyFolder()
		return []base.TreeItem{hint}
	}
	return items
}

func (t *projectTree) readExternalDir(dirPath string) {
	t.readExternalDirWithRevision(dirPath, true)
}

func (t *projectTree) readExternalDirQuiet(dirPath string) {
	t.readExternalDirWithRevision(dirPath, false)
}

func (t *projectTree) readExternalDirWithRevision(dirPath string, bumpTreeRevision bool) {
	clean := filepath.Clean(dirPath)
	if t.externalLibraryRootFor(clean) == "" {
		return
	}
	t.reads[clean]++
	id := t.reads[clean]
	go func() {
		if t.ctx.Err() != nil {
			return
		}
		dir, err := workspace.OpenFolder(clean)
		t.w.cx.Post(func() {
			if t.w.project.Get() != t || t.reads[clean] != id {
				return
			}
			if err != nil {
				t.expanded.Update(func(open []string) []string {
					return slices.DeleteFunc(slices.Clone(open), func(item string) bool { return filepath.Clean(item) == clean })
				})
				return
			}
			if t.externalDirs == nil {
				t.externalDirs = make(map[string]*workspace.Folder)
			}
			t.externalDirs[clean] = dir
			if t.externalDirsRev != nil {
				t.externalDirsRev.Update(func(n uint64) uint64 { return n + 1 })
			}
			if bumpTreeRevision {
				t.revision.Update(func(n int) int { return n + 1 })
			}
		})
	}()
}

func (w *workbench) createScratch(prefix, extension, text string, caret *editor.Position) {
	tree := w.project.Get()
	go func() {
		folder, err := workspace.OpenScratches(tree.scratchDir, true)
		path := ""
		if err == nil {
			path, err = folder.CreateScratch(tree.ctx, prefix, extension, text)
		}
		w.cx.Post(func() {
			if w.project.Get() != tree {
				return
			}
			if err != nil {
				w.showWorkbenchError("", locales.ProjectEntryFailed(w.cx, w.reason(err)))
				return
			}
			if !slices.Contains(tree.expanded.Get(), scratchRootID) {
				tree.expanded.Update(func(ids []string) []string { return append(slices.Clone(ids), scratchRootID) })
			}
			tree.readScratches()
			w.openEditor(tree.root, filepath.Join(folder.Path, path), editorOpening{position: caret})
		})
	}()
}

func (t *projectTree) entryFolder(path string, create bool) (*workspace.Folder, string, error) {
	if path == scratchRootID || scratchFilePath(t.scratchDir, path) || t.scratchDir != "" && path == t.scratchDir {
		folder, err := workspace.OpenScratches(t.scratchDir, create)
		relative := "."
		if scratchFilePath(t.scratchDir, path) {
			relative = filepath.Base(path)
		}
		return folder, relative, err
	}
	return t.root, path, nil
}

func (w *workbench) scratchChooser(cx *core.Scope) core.Node {
	tr := locales.For(cx)
	return base.Dialog{Animation: core.ModalNone, TestID: "scratch-dialog", Label: tr.NewScratch(),
		Open: func() bool { return w.openDialog.Get() == newScratchID },
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				w.openDialog.Set("")
			}
		},
		OnClose:       func() { w.focusActiveEditor() },
		BackdropStyle: core.Style{Background: core.Transparent},
		LayerStyle:    core.Style{JustifyContent: core.JustifyStart},
		PopupStyle:    core.Style{Width: core.Pt(360), MaxWidth: core.Pct(92), Height: core.Pt(440), MaxHeight: core.Pct(80), CornerRadius: 10, BorderWidth: 1},
		PopupStyleFunc: func() core.Style {
			p := cx.Palette()
			return core.Style{Background: p.Colors["popup"], BorderColor: p.Colors["popupBorder"], Shadows: dialogShadows(p),
				Margin: core.Edges{Top: cx.Env().Window().Height * .1}}
		},
		Children: []core.Node{core.Func(func(cx *core.Scope) core.Node {
			recent := core.Untracked(cx, w.scratchRecent.Get)
			var langs []scratchLanguage
			for _, id := range recent {
				for _, lang := range scratchLanguages {
					if lang.extension == id {
						langs = append(langs, lang)
					}
				}
			}
			for _, lang := range scratchLanguages {
				if !slices.Contains(recent, lang.extension) {
					langs = append(langs, lang)
				}
			}
			items := make([]base.CommandItem, 0, len(langs))
			for _, lang := range langs {
				items = append(items, base.CommandItem{ID: lang.extension, Label: lang.name, Keywords: []string{lang.extension}, Icon: fileIcon("scratch."+lang.extension).SVG(cx.Dark(), 16)})
			}
			return base.Command{TestID: "scratch-languages", Label: tr.NewScratch(),
				SearchLabelFunc: func() string { return locales.ChooseScratchLanguage(cx) }, AutoFocus: true,
				PlaceholderFunc: func() string { return locales.ChooseScratchLanguage(cx) }, Items: func() []base.CommandItem { return items }, Style: fill,
				SearchBarStyle: row.Merge(core.Style{Padding: core.All(8), Gap: 6}), SearchPrefix: icons.View(icons.Search, 16, role(cx, "textMuted")),
				SearchField: func(in core.Input) core.Node { in.TestID = "scratch.query"; in.NoAutoCorrect = true; return in },
				ItemStyle:   core.Style{Height: core.Pt(w.metrics().row), CornerRadius: 4, Padding: core.Symmetric(0, 8)},
				ItemStyleFunc: func() core.Style {
					p := cx.Palette()
					return core.Style{AriaSelected: &core.Style{Background: p.Selection}, Hover: &core.Style{Background: p.SurfaceHover}}
				},
				OnCancel: func() { w.openDialog.Set("") },
				OnSelect: func(id string) {
					for _, lang := range langs {
						if lang.extension != id {
							continue
						}
						w.rememberRecent(w.scratchRecent, id, 5)
						w.openDialog.Set("")
						text := lang.template
						var caret *editor.Position
						if at := strings.Index(text, "$END$"); at >= 0 {
							pos := editor.Position(workspace.IndexText(text).Position(at))
							caret = &pos
							text = strings.ReplaceAll(text, "$END$", "")
						}
						w.createScratch("scratch", id, text, caret)
						break
					}
				},
			}
		})},
	}
}
