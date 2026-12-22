package workspace

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const maxJavaDiscoveryFiles = 20000

// JavaRunTarget describes an auto-discovered runnable Java/Spring Boot main class in a project.
type JavaRunTarget struct {
	ClassName    string // Fully qualified class name (e.g. com.example.sample.starter.SampleApplication)
	SimpleName   string // Unqualified class name (e.g. SampleApplication)
	FilePath     string // Project-relative slash path to the .java source file
	ModuleDir    string // Project-relative slash path to owning module dir (e.g. "sample-starter" or ".")
	ModuleName   string // Module artifactId/name
	BuildSystem  string // "maven", "gradle", or "java"
	IsSpringBoot bool   // True if annotated with @SpringBootApplication or invokes SpringApplication.run
}

// JavaSourceModuleInfo describes the Maven or Gradle module that owns a given Java source file.
type JavaSourceModuleInfo struct {
	InBuildModule bool   // True when file resides inside a Maven/Gradle module source root (src/...)
	BuildSystem   string // "maven", "gradle", or ""
	ModuleDir     string // Project-relative slash path of owning module dir
	RootBuildDir  string // Project-relative slash path of highest ancestor build root (usually ".")
	IsTestSource  bool   // True when file is under src/test/...
}

var (
	reSpringBootAppAnno = regexp.MustCompile(`@SpringBootApplication\b`)
	reSpringAppRunCall  = regexp.MustCompile(`\bSpringApplication\.run\s*\(`)
)

// IsSpringBootSource reports whether a Java/Kotlin source file declares a Spring Boot entry point.
func IsSpringBootSource(text string) bool {
	return reSpringBootAppAnno.MatchString(text) || reSpringAppRunCall.MatchString(text)
}

// JavaClassNameFromSource extracts the fully qualified Java class name from a file path and source text.
func JavaClassNameFromSource(filePath, text string) string {
	return javaClassNameFromSource(filePath, text)
}

// ResolveJavaSourceModule checks whether a project-relative .java file belongs to a Maven or Gradle
// module source root (such as <module>/src/main/java/... or <module>/src/test/java/...).
// Standalone .java files outside build source roots (e.g. root-level Hello.java) report InBuildModule=false.
func (f *Folder) ResolveJavaSourceModule(relFilePath string) JavaSourceModuleInfo {
	if f == nil || f.Path == "" {
		return JavaSourceModuleInfo{}
	}
	clean := filepath.Clean(relFilePath)
	if filepath.IsAbs(clean) {
		rel, err := filepath.Rel(f.Path, clean)
		if err != nil || !filepath.IsLocal(rel) {
			return JavaSourceModuleInfo{}
		}
		clean = filepath.Clean(rel)
	}
	if !filepath.IsLocal(clean) {
		return JavaSourceModuleInfo{}
	}
	slashPath := filepath.ToSlash(clean)

	// Walk upward from file directory within project root to find nearest and highest Maven/Gradle markers.
	var nearestMaven, rootMaven string
	var nearestGradle, rootGradle string
	for dir := filepath.Dir(clean); ; dir = filepath.Dir(dir) {
		dirSlash := filepath.ToSlash(filepath.Clean(dir))
		absDir := filepath.Join(f.Path, dir)
		if dirSlash == "." {
			absDir = f.Path
		}
		if fileIsRegular(filepath.Join(absDir, "pom.xml")) {
			if nearestMaven == "" {
				nearestMaven = dirSlash
			}
			rootMaven = dirSlash
		}
		if hasGradleMarkerInDir(absDir) {
			if nearestGradle == "" {
				nearestGradle = dirSlash
			}
			rootGradle = dirSlash
		}
		if dirSlash == "." || filepath.Dir(dir) == dir {
			break
		}
	}

	checkSourceRoot := func(moduleDir, buildSystem, rootDir string) (JavaSourceModuleInfo, bool) {
		if moduleDir == "" {
			return JavaSourceModuleInfo{}, false
		}
		relToMod := slashPath
		if moduleDir != "." {
			prefix := moduleDir + "/"
			if !strings.HasPrefix(slashPath, prefix) {
				return JavaSourceModuleInfo{}, false
			}
			relToMod = strings.TrimPrefix(slashPath, prefix)
		}
		if !strings.HasPrefix(relToMod, "src/") {
			return JavaSourceModuleInfo{}, false
		}
		isTest := strings.HasPrefix(relToMod, "src/test/")
		return JavaSourceModuleInfo{
			InBuildModule: true,
			BuildSystem:   buildSystem,
			ModuleDir:     moduleDir,
			RootBuildDir:  rootDir,
			IsTestSource:  isTest,
		}, true
	}

	if info, ok := checkSourceRoot(nearestMaven, "maven", rootMaven); ok {
		return info
	}
	if info, ok := checkSourceRoot(nearestGradle, "gradle", rootGradle); ok {
		return info
	}
	return JavaSourceModuleInfo{}
}

// DiscoverMavenReactorModules recursively collects all Maven modules declared from root pom.xml.
func (f *Folder) DiscoverMavenReactorModules() []MavenModule {
	if f == nil || !f.HasMavenProject() {
		return nil
	}
	model, err := f.InspectMavenProject()
	if err != nil || model == nil {
		return nil
	}
	var result []MavenModule
	seen := make(map[string]bool)
	var visit func(parentRel string, modules []MavenModule, depth int)
	visit = func(parentRel string, modules []MavenModule, depth int) {
		if depth > 6 {
			return
		}
		for _, mod := range modules {
			modRel := filepath.ToSlash(filepath.Clean(filepath.Join(filepath.FromSlash(parentRel), filepath.FromSlash(mod.Path))))
			if modRel == "." || !filepath.IsLocal(filepath.FromSlash(modRel)) || seen[modRel] {
				continue
			}
			seen[modRel] = true
			entry := mod
			entry.Path = modRel
			if entry.Name == "" {
				entry.Name = filepath.Base(modRel)
			}
			result = append(result, entry)

			// Check for nested <modules> in sub-pom.xml.
			subPomPath := filepath.Join(f.Path, filepath.FromSlash(modRel), "pom.xml")
			data, readErr := os.ReadFile(subPomPath)
			if readErr != nil {
				continue
			}
			if subPOM, parseErr := parseMavenPOM(data); parseErr == nil && len(subPOM.Modules.Module) > 0 {
				var nested []MavenModule
				for _, child := range subPOM.Modules.Module {
					child = strings.TrimSpace(child)
					if child == "" {
						continue
					}
					nested = append(nested, MavenModule{Name: filepath.Base(child), Path: child})
				}
				visit(modRel, nested, depth+1)
			}
		}
	}
	visit(".", model.Modules, 0)
	return result
}

// DiscoverJavaRunTargets scans a Maven or Gradle project (including all multi-module reactor
// modules / Gradle subprojects) for runnable Spring Boot and Java main classes.
func (f *Folder) DiscoverJavaRunTargets() []JavaRunTarget {
	if f == nil || f.Path == "" {
		return nil
	}
	var targets []JavaRunTarget
	seen := make(map[string]bool)
	scannedFiles := 0

	scanModuleSources := func(moduleDir, moduleName, buildSystem string) {
		moduleAbs := f.Path
		if moduleDir != "" && moduleDir != "." {
			moduleAbs = filepath.Join(f.Path, filepath.FromSlash(moduleDir))
		} else {
			moduleDir = "."
		}
		if moduleName == "" {
			if moduleDir == "." {
				moduleName = filepath.Base(f.Path)
			} else {
				moduleName = filepath.Base(moduleDir)
			}
		}
		srcRoots := []string{
			filepath.Join(moduleAbs, "src", "main", "java"),
		}
		if !dirExists(srcRoots[0]) {
			if alt := filepath.Join(moduleAbs, "src"); dirExists(alt) && !dirExists(filepath.Join(moduleAbs, "src", "main")) {
				srcRoots = []string{alt}
			} else {
				return
			}
		}
		for _, srcRoot := range srcRoots {
			if !dirExists(srcRoot) || scannedFiles >= maxJavaDiscoveryFiles {
				continue
			}
			// Breadth-first (shallow-first) traversal ensures root-package entry classes
			// (e.g. com.example.app.DemoApplication) are always discovered before deep
			// domain/model subpackages in large projects.
			queue := []string{srcRoot}
			for len(queue) > 0 && scannedFiles < maxJavaDiscoveryFiles {
				dir := queue[0]
				queue = queue[1:]
				entries, readDirErr := os.ReadDir(dir)
				if readDirErr != nil {
					continue
				}
				var subDirs []string
				var javaFiles []os.DirEntry
				for _, entry := range entries {
					name := entry.Name()
					if entry.IsDir() {
						if name == "target" || name == "build" || name == ".git" || name == "node_modules" || strings.HasPrefix(name, ".") {
							continue
						}
						subDirs = append(subDirs, filepath.Join(dir, name))
						continue
					}
					if strings.EqualFold(filepath.Ext(name), ".java") {
						javaFiles = append(javaFiles, entry)
					}
				}
				queue = append(queue, subDirs...)
				for _, entry := range javaFiles {
					if scannedFiles >= maxJavaDiscoveryFiles {
						break
					}
					scannedFiles++
					info, infoErr := entry.Info()
					if infoErr != nil || info.Size() > 512<<10 {
						continue
					}
					p := filepath.Join(dir, entry.Name())
					data, readErr := os.ReadFile(p)
					if readErr != nil {
						continue
					}
					// Fast byte pre-filter skips >99% of non-entry source files without regex overhead.
					if !bytes.Contains(data, []byte("main")) &&
						!bytes.Contains(data, []byte("SpringBootApplication")) &&
						!bytes.Contains(data, []byte("SpringApplication")) {
						continue
					}
					text := string(data)
					isSpring := IsSpringBootSource(text)
					hasMain := len(DetectJavaMainMethods(text)) > 0
					if !hasMain && !isSpring {
						continue
					}
					fqcn := javaClassNameFromSource(p, text)
					simple := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
					rel, relErr := filepath.Rel(f.Path, p)
					if relErr != nil || !filepath.IsLocal(rel) {
						continue
					}
					key := moduleDir + "\x00" + fqcn
					if seen[key] {
						continue
					}
					seen[key] = true
					targets = append(targets, JavaRunTarget{
						ClassName:    fqcn,
						SimpleName:   simple,
						FilePath:     filepath.ToSlash(rel),
						ModuleDir:    moduleDir,
						ModuleName:   moduleName,
						BuildSystem:  buildSystem,
						IsSpringBoot: isSpring,
					})
				}
			}
		}
	}

	if f.HasMavenProject() {
		rootName := filepath.Base(f.Path)
		if model, err := f.InspectMavenProject(); err == nil && model != nil && model.RootName != "" {
			rootName = model.RootName
		}
		scanModuleSources(".", rootName, "maven")
		for _, mod := range f.DiscoverMavenReactorModules() {
			modName := mod.ArtifactID
			if modName == "" {
				modName = mod.Name
			}
			scanModuleSources(mod.Path, modName, "maven")
		}
	}

	if f.HasGradleProject() {
		gradleModel, _ := f.InspectGradleProject()
		rootName := filepath.Base(f.Path)
		if gradleModel != nil && gradleModel.RootName != "" {
			rootName = gradleModel.RootName
		}
		scanModuleSources(".", rootName, "gradle")
		if gradleModel != nil {
			for _, sub := range gradleModel.Subprojects {
				scanModuleSources(sub.Path, strings.TrimPrefix(sub.Name, ":"), "gradle")
			}
			if gradleModel.MainClass != "" {
				key := ".\x00" + gradleModel.MainClass
				alreadyFound := seen[key]
				if !alreadyFound {
					for _, t := range targets {
						if t.ClassName == gradleModel.MainClass {
							alreadyFound = true
							break
						}
					}
				}
				if !alreadyFound {
					simple := gradleModel.MainClass
					if idx := strings.LastIndex(simple, "."); idx >= 0 {
						simple = simple[idx+1:]
					}
					targets = append(targets, JavaRunTarget{
						ClassName:   gradleModel.MainClass,
						SimpleName:  simple,
						ModuleDir:   ".",
						ModuleName:  rootName,
						BuildSystem: "gradle",
					})
				}
			}
		}
	}

	slices.SortFunc(targets, func(a, b JavaRunTarget) int {
		if a.IsSpringBoot != b.IsSpringBoot {
			if a.IsSpringBoot {
				return -1
			}
			return 1
		}
		if c := strings.Compare(a.SimpleName, b.SimpleName); c != 0 {
			return c
		}
		if c := strings.Compare(a.ModuleDir, b.ModuleDir); c != 0 {
			return c
		}
		return strings.Compare(a.ClassName, b.ClassName)
	})
	return targets
}

func fileIsRegular(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func hasGradleMarkerInDir(dir string) bool {
	for _, name := range []string{"build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts"} {
		if fileIsRegular(filepath.Join(dir, name)) {
			return true
		}
	}
	return false
}
