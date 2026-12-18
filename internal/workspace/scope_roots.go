package workspace

import (
	"context"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// ScopeContext discovers source, test, resource and excluded folders from
// build metadata without running a build tool. The walk has the same six-level and
// 4,000-directory bounds as the reference project-root discovery.
func (f *Folder) ScopeContext(ctx context.Context) (ScopeContext, error) {
	result := ScopeContext{ProjectRoot: f.Path, Modules: []ScopeModule{{Name: filepath.Base(f.Path)}}}
	root, err := f.project.open()
	if err != nil {
		return result, err
	}
	defer root.Close()
	type directory struct {
		path  string
		depth int
	}
	queue := []directory{{path: "."}}
	roots := make(map[string]bool)
	modules := map[string]bool{"": true}
	for visited := 0; len(queue) > 0 && visited < 4000; visited++ {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		dir := queue[0]
		queue = queue[1:]
		entries, err := fs.ReadDir(root.FS(), dir.path)
		if err != nil {
			continue
		}
		files := make(map[string]bool)
		for _, entry := range entries {
			if entry.Type().IsRegular() {
				files[entry.Name()] = true
			}
		}
		found := make(map[string]bool)
		add := func(sub, kind, from string) {
			relative := path.Join(dir.path, sub)
			if relative == "." {
				relative = ""
			}
			info, err := root.Stat(filepath.FromSlash(path.Join(dir.path, sub)))
			if err != nil || !info.IsDir() || roots[relative] {
				return
			}
			roots[relative] = true
			found[relative] = true
			result.Roots = append(result.Roots, ScopeRoot{Path: relative, Kind: kind})
			module := path.Dir(path.Join(dir.path, from))
			if from != "" && !modules[module] && module != "." {
				modules[module] = true
				result.Modules = append(result.Modules, ScopeModule{Name: path.Base(module), Path: module})
			}
		}
		stat := func(sub string) fs.FileInfo {
			info, _ := root.Stat(filepath.FromSlash(path.Join(dir.path, sub)))
			return info
		}
		assets, version := stat("Assets"), stat("ProjectSettings/ProjectVersion.txt")
		if assets != nil && assets.IsDir() && version != nil && version.Mode().IsRegular() {
			for _, entry := range []ScopeRoot{{Path: "Assets", Kind: "source"}, {Path: "Packages", Kind: "source"}, {Path: "ProjectSettings", Kind: "resources"}} {
				add(entry.Path, entry.Kind, "ProjectSettings/ProjectVersion.txt")
			}
			for _, name := range []string{"Library", "Temp", "Obj", "obj", "Logs", "Build", "Builds", "UserSettings"} {
				relative := path.Join(dir.path, name)
				if !roots[relative] {
					roots[relative] = true
					result.Roots = append(result.Roots, ScopeRoot{Path: relative, Kind: "excluded"})
				}
			}
			continue
		}
		read := func(name string) string {
			return readScopeBuildFile(root, filepath.FromSlash(path.Join(dir.path, name)))
		}
		jvm := files["pom.xml"] || files["build.gradle.kts"] || files["build.gradle"]
		if files["pom.xml"] {
			for _, language := range []string{"java", "kotlin", "groovy", "scala"} {
				add("src/main/"+language, "source", "pom.xml")
				add("src/test/"+language, "test", "pom.xml")
			}
			add("src/main/resources", "resources", "pom.xml")
			add("src/test/resources", "testResources", "pom.xml")
			for _, extra := range mavenScopeRoots(read("pom.xml")) {
				add(extra.Path, extra.Kind, "pom.xml")
			}
			add("target", "excluded", "pom.xml")
		}
		if files["build.gradle.kts"] || files["build.gradle"] {
			buildFile := "build.gradle.kts"
			if !files[buildFile] {
				buildFile = "build.gradle"
			}
			sets, _ := fs.ReadDir(root.FS(), path.Join(dir.path, "src"))
			for _, set := range sets {
				if !set.IsDir() {
					continue
				}
				for _, language := range []string{"java", "kotlin", "groovy", "scala", "resources"} {
					add("src/"+set.Name()+"/"+language, gradleScopeRootKind(set.Name(), language), buildFile)
				}
			}
			for _, extra := range gradleScopeRoots(read(buildFile)) {
				add(extra.Path, extra.Kind, buildFile)
			}
			add("build", "excluded", buildFile)
			add(".gradle", "excluded", buildFile)
		}
		if files["Cargo.toml"] {
			add("src", "source", "Cargo.toml")
			add("examples", "source", "Cargo.toml")
			add("tests", "test", "Cargo.toml")
			add("benches", "test", "Cargo.toml")
			add("target", "excluded", "Cargo.toml")
		}
		if files["go.mod"] {
			add("", "source", "go.mod")
			modulePath := dir.path
			if modulePath == "." {
				modulePath = ""
			}
			result.GoModules = append(result.GoModules, modulePath)
		}
		for _, build := range []string{"pyproject.toml", "setup.py", "setup.cfg", "Pipfile", "requirements.txt"} {
			if !files[build] {
				continue
			}
			if info, err := root.Stat(filepath.FromSlash(path.Join(dir.path, "src"))); err == nil && info.IsDir() {
				add("src", "source", build)
			} else {
				add("", "source", build)
			}
			add("tests", "test", build)
			add("test", "test", build)
			for _, excluded := range []string{".venv", "venv", "__pycache__", "build", "dist"} {
				add(excluded, "excluded", build)
			}
			break
		}
		if files[".classpath"] && !jvm {
			for _, extra := range eclipseScopeRoots(read(".classpath")) {
				add(extra.Path, extra.Kind, ".classpath")
			}
		}
		if files["composer.json"] {
			for _, extra := range composerScopeRoots(read("composer.json")) {
				add(extra.Path, extra.Kind, "composer.json")
			}
		}
		if files["package.json"] {
			if !jvm {
				add("src", "source", "package.json")
				add("public", "resources", "package.json")
				for _, test := range []string{"test", "tests", "__tests__"} {
					add(test, "test", "package.json")
				}
			}
			for _, excluded := range []string{"node_modules", "dist", "build"} {
				add(excluded, "excluded", "package.json")
			}
		}
		if dir.depth >= 6 {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			child := path.Join(dir.path, entry.Name())
			if found[child] || found[""] && entry.Name() == "src" {
				continue
			}
			info, markerErr := root.Stat(filepath.FromSlash(path.Join(child, "pyvenv.cfg")))
			virtual := markerErr == nil && info.Mode().IsRegular()
			info, markerErr = root.Stat(filepath.FromSlash(path.Join(child, "conda-meta")))
			if virtual || markerErr == nil && info.IsDir() {
				if !roots[child] {
					roots[child] = true
					result.Roots = append(result.Roots, ScopeRoot{Path: child, Kind: "excluded"})
					if !modules[child] {
						modules[child] = true
						result.Modules = append(result.Modules, ScopeModule{Name: path.Base(child), Path: child})
					}
				}
				continue
			}
			if strings.HasPrefix(entry.Name(), ".") || slices.Contains([]string{"node_modules", "target", "build", "dist", "out", "venv", "__pycache__", "vendor", "bower_components"}, entry.Name()) {
				continue
			}
			queue = append(queue, directory{path: child, depth: dir.depth + 1})
		}
	}
	slices.SortFunc(result.Roots, func(a, b ScopeRoot) int { return strings.Compare(a.Path, b.Path) })
	slices.SortFunc(result.Modules, func(a, b ScopeModule) int { return strings.Compare(a.Path, b.Path) })
	slices.Sort(result.GoModules)
	return result, nil
}
