package workbench

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/nativeidea-dev/nativeidea/internal/icons"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

const (
	maxJVMFileCacheEntries = 4096
	jvmClassifyBatchSize   = 64
)

type jvmFileCacheEntry struct {
	mtime  int64
	pres   workspace.JavaFilePresentation
	loaded bool
}

func (t *projectTree) refreshJVMLayout() {
	if t == nil || t.root == nil || t.w == nil || t.w.cx.Disposed() || t.w.disposed {
		return
	}
	t.jvmLayoutRequest++
	req := t.jvmLayoutRequest
	rootPath := t.root.Path
	structure := t.w.projectStructureConfig(rootPath)
	var mavenModel *workspace.MavenProjectModel
	if t.maven != nil {
		mavenModel = t.maven.model.GetUntracked()
	}
	var mavenSettings workspace.MavenExecutionSettings
	var jdkHome string
	var allowIdeaProfileFallback bool
	needMavenInspect := mavenModel == nil
	if needMavenInspect {
		prefs := t.w.effectiveMavenPreferences(rootPath)
		runnerJRE := prefs.RunnerJRE
		if runnerJRE == "" {
			runnerJRE = t.w.effectiveJavaHome(rootPath)
		}
		activeProfiles := mergeMavenActiveProfiles(prefs.ActiveProfiles, parseMavenProfileChoices(prefs.ProfileChoices))
		allowIdeaProfileFallback = activeProfiles == "" && rootPath != "" &&
			strings.TrimSpace(prefs.ActiveProfiles) == "" && strings.TrimSpace(prefs.ProfileChoices) == ""
		mavenSettings = workspace.MavenExecutionSettings{
			Home: prefs.Home, UserSettings: prefs.UserSettings, LocalRepository: prefs.LocalRepository,
			Toolchains: prefs.Toolchains, RunnerJRE: runnerJRE, ActiveProfiles: activeProfiles,
			Threads: prefs.Threads, DaemonHome: prefs.DaemonHome,
			UpdateSnapshots: prefs.UpdateSnapshots, Daemon: prefs.Daemon,
			Offline: prefs.Offline, SkipTests: prefs.SkipTests,
		}
		jdkHome = t.w.effectiveJavaJDKForRoot(rootPath, mavenSettings.RunnerJRE)
	}
	var gradleModel *workspace.GradleProjectModel
	if t.gradle != nil {
		gradleModel = t.gradle.model.GetUntracked()
	}
	go func() {
		if t.ctx.Err() != nil || t.w.cx.Disposed() {
			return
		}
		if needMavenInspect && t.root.HasMavenProject() {
			if allowIdeaProfileFallback {
				mavenSettings.ActiveProfiles = workspace.ResolveIdeaMavenActiveProfiles(rootPath, workspace.ProjectPOMProfileIDs(rootPath))
			}
			// Read-only release file lookup only: never spawn `java -version` during layout refresh
			// so project open and Restricted Mode never execute external binaries.
			jdkVersion := workspace.ReadJavaSDKVersionFromRelease(jdkHome)
			actCtx := workspace.DefaultMavenProfileActivationContext(rootPath, jdkVersion, mavenSettings.ActiveProfiles)
			if inspected, err := t.root.InspectMavenProjectWithOptions(actCtx, mavenSettings); err == nil {
				mavenModel = inspected
			}
		}
		layout := workspace.DetectJVMProjectLayout(rootPath, mavenModel, gradleModel, structure)
		if t.ctx.Err() != nil || t.w.cx.Disposed() {
			return
		}
		t.w.cx.Post(func() {
			if t.ctx.Err() != nil || t.w.cx.Disposed() || t.w.disposed || t.w.project.Get() != t || t.jvmLayoutRequest != req {
				return
			}
			t.jvmLayout.Set(layout)
		})
	}()
}

func (t *projectTree) projectRelPath(path string) string {
	if t == nil || path == "" || strings.HasPrefix(path, "\x00") {
		return ""
	}
	if _, _, isJar := splitJarEntryPath(path); isJar {
		return ""
	}
	if filepath.IsAbs(path) {
		if t.root == nil || t.root.Path == "" {
			return ""
		}
		rel, err := filepath.Rel(t.root.Path, filepath.Clean(path))
		if err != nil {
			return ""
		}
		return cleanTreeRelPath(rel)
	}
	return cleanTreeRelPath(path)
}

func (t *projectTree) invalidateJavaFileCache(paths ...string) {
	if t == nil {
		return
	}
	if len(paths) == 0 {
		if t.javaHierarchy != nil {
			t.javaHierarchy.Invalidate()
		}
		if t.springIndex != nil {
			t.springIndex.Invalidate()
		}
		if t.jvmRev != nil {
			t.jvmRev.Update(func(n int) int { return n + 1 })
		}
		return
	}
	if t.jvmVersions == nil {
		t.jvmVersions = make(map[string]int)
	}
	changed := false
	var reclassify []string
	var invalidatedJVM []string
	for _, p := range paths {
		key := t.projectRelPath(p)
		if key == "" {
			continue
		}
		ext := strings.ToLower(filepath.Ext(key))
		if ext == ".java" || ext == ".kt" {
			invalidatedJVM = append(invalidatedJVM, key)
		}
		if ext != ".java" {
			continue
		}
		t.jvmVersions[key]++
		_, hadEntry := t.jvmFiles[key]
		wasPending := t.jvmPending[key]
		if hadEntry {
			delete(t.jvmFiles, key)
			changed = true
		}
		if wasPending {
			delete(t.jvmPending, key)
			changed = true
		}
		if hadEntry || wasPending {
			reclassify = append(reclassify, key)
		}
	}
	if len(invalidatedJVM) > 0 {
		if t.javaHierarchy != nil {
			t.javaHierarchy.Invalidate(invalidatedJVM...)
		}
		if t.springIndex != nil {
			t.springIndex.Invalidate(invalidatedJVM...)
		}
		changed = true
	}
	if changed && t.jvmRev != nil {
		t.jvmRev.Update(func(n int) int { return n + 1 })
	}
	if len(reclassify) > 0 {
		t.enqueueJavaClassification(reclassify)
	}
}

func (t *projectTree) enqueueJavaClassification(relPaths []string) {
	if t == nil || t.root == nil || len(relPaths) == 0 {
		return
	}
	if t.jvmFiles == nil {
		t.jvmFiles = make(map[string]jvmFileCacheEntry)
	}
	if t.jvmPending == nil {
		t.jvmPending = make(map[string]bool)
	}
	var layout workspace.JVMProjectLayout
	if t.jvmLayout != nil {
		layout = t.jvmLayout.GetUntracked()
	}
	enqueued := false
	for _, raw := range relPaths {
		key := t.projectRelPath(raw)
		if key == "" || !strings.EqualFold(filepath.Ext(key), ".java") {
			continue
		}
		if t.isExcludedFolderOrInside(key, layout) {
			continue
		}
		if entry, ok := t.jvmFiles[key]; ok && entry.loaded {
			continue
		}
		if t.jvmPending[key] {
			continue
		}
		t.jvmPending[key] = true
		enqueued = true
	}
	if enqueued && !t.jvmBatchRunning {
		t.flushJavaClassificationBatch()
	}
}

func (t *projectTree) flushJavaClassificationBatch() {
	if t == nil || t.root == nil || t.jvmBatchRunning || len(t.jvmPending) == 0 {
		return
	}
	type batchItem struct {
		rel     string
		version int
	}
	batchKeys := make([]string, 0, min(len(t.jvmPending), jvmClassifyBatchSize))
	for rel := range t.jvmPending {
		batchKeys = append(batchKeys, rel)
		if len(batchKeys) >= jvmClassifyBatchSize {
			break
		}
	}
	slices.Sort(batchKeys)
	batch := make([]batchItem, 0, len(batchKeys))
	for _, rel := range batchKeys {
		delete(t.jvmPending, rel)
		batch = append(batch, batchItem{rel: rel, version: t.jvmVersions[rel]})
	}
	t.jvmBatchRunning = true
	rootPath := t.root.Path
	go func() {
		if t.ctx.Err() != nil {
			return
		}
		type result struct {
			rel     string
			version int
			entry   jvmFileCacheEntry
		}
		results := make([]result, 0, len(batch))
		for _, item := range batch {
			if t.ctx.Err() != nil {
				return
			}
			abs := filepath.Join(rootPath, filepath.FromSlash(item.rel))
			pres, mtime, err := workspace.ClassifyJavaFile(abs)
			if err != nil {
				results = append(results, result{rel: item.rel, version: item.version, entry: jvmFileCacheEntry{loaded: true}})
				continue
			}
			results = append(results, result{rel: item.rel, version: item.version, entry: jvmFileCacheEntry{mtime: mtime, pres: pres, loaded: true}})
		}
		t.w.cx.Post(func() {
			t.jvmBatchRunning = false
			if t.w.project.Get() != t {
				return
			}
			if t.jvmFiles == nil {
				t.jvmFiles = make(map[string]jvmFileCacheEntry)
			}
			if len(t.jvmFiles)+len(results) > maxJVMFileCacheEntries {
				clear(t.jvmFiles)
			}
			applied := 0
			for _, r := range results {
				if t.jvmVersions[r.rel] != r.version {
					continue
				}
				t.jvmFiles[r.rel] = r.entry
				applied++
			}
			if applied > 0 {
				t.jvmRev.Update(func(n int) int { return n + 1 })
			}
			if len(t.jvmPending) > 0 {
				t.flushJavaClassificationBatch()
			}
		})
	}()
}

func cleanTreeRelPath(id string) string {
	if id == "" || strings.HasPrefix(id, "\x00") || filepath.IsAbs(id) {
		return ""
	}
	trimmed := strings.TrimSuffix(id, string(filepath.Separator))
	trimmed = strings.TrimSuffix(trimmed, "/")
	clean := filepath.ToSlash(filepath.Clean(trimmed))
	if clean == "." || clean == "" || strings.HasPrefix(clean, "../") || clean == ".." {
		return ""
	}
	return clean
}

// projectTreeJavaDisplayName returns the display label for a file entry in the Project Tree.
// Inside a JVM source/test root, a .java file whose primary top-level type matches its stem
// displays without the .java extension.
func (t *projectTree) projectTreeJavaDisplayName(relPath, fileName string, layout workspace.JVMProjectLayout) string {
	if !strings.HasSuffix(fileName, ".java") {
		return fileName
	}
	stem := strings.TrimSuffix(fileName, ".java")
	if !workspace.IsJavaIdentifier(stem) {
		return fileName
	}
	rel := cleanTreeRelPath(relPath)
	if rel == "" {
		return fileName
	}
	if _, inSrc := layout.IsInJVMSourceOrTestRoot(rel); !inSrc {
		return fileName
	}
	if t.isExcludedFolderOrInside(rel, layout) {
		return fileName
	}
	entry, ok := t.jvmFiles[rel]
	if !ok || !entry.loaded {
		t.enqueueJavaClassification([]string{rel})
		return fileName
	}
	if entry.pres.Kind != workspace.JavaKindNone && entry.pres.PrimaryName == stem {
		return stem
	}
	return fileName
}

// projectTreeJVMIcon resolves the semantic JVM / Maven / Gradle icon for a Project Tree row.
// Returns "" when standard file/folder theme resolution should handle the row.
func (t *projectTree) projectTreeJVMIcon(id string, folder bool, layout workspace.JVMProjectLayout) (icons.Name, bool) {
	if strings.HasPrefix(id, "\x00") || filepath.IsAbs(id) {
		return "", false
	}
	if id == "." {
		// Project roots always use the standard module-folder badge icon (icons.Module)
		// via projectTreeSpecialIcon rather than a standalone build-tool glyph.
		return "", false
	}
	rel := cleanTreeRelPath(id)
	if rel == "" {
		return "", false
	}
	if folder {
		role := layout.FolderRoleFor(rel)
		output := layout.OutputFolderKind(rel)
		_, containing := layout.ContainingRootRole(rel)

		// Generated output roots inside target/ or build/ take priority over excluded styling.
		if output == "generatedSource" {
			return icons.GeneratedSourceRoot, false
		}
		if output == "generatedTest" {
			return icons.GeneratedTestRoot, false
		}
		switch role {
		case workspace.FolderRoleSource:
			return icons.SourceRoot, false
		case workspace.FolderRoleTest:
			return icons.TestRoot, false
		case workspace.FolderRoleResources:
			return icons.ResourcesRoot, false
		case workspace.FolderRoleTestResources:
			return icons.TestResourcesRoot, false
		case workspace.FolderRoleExcluded:
			return icons.ExcludeRoot, true
		}
		switch output {
		case "compiled":
			return icons.CompiledClassesFolder, false
		case "javadoc":
			return icons.JavadocFolder, false
		}
		if containing == workspace.FolderRoleExcluded || t.isExcludedFolderOrInside(rel, layout) {
			return icons.ExcludeRoot, true
		}
		if layout.IsJVMPackageFolder(rel) {
			return icons.Package, false
		}
		if _, ok := layout.IsSubmoduleFolder(rel); ok {
			return icons.Module, false
		}
		return "", false
	}

	// File rows: Spring Boot config files and semantic Java class icons inside source/test roots.
	baseName := filepath.Base(rel)
	_, containingRole := layout.ContainingRootRole(rel)
	if workspace.IsSpringBootConfigFileName(baseName) &&
		(layout.SpringProject || containingRole == workspace.FolderRoleResources || containingRole == workspace.FolderRoleTestResources) {
		return icons.SpringBoot, false
	}
	if !strings.EqualFold(filepath.Ext(baseName), ".java") {
		return "", false
	}
	srcRole, inSrc := layout.IsInJVMSourceOrTestRoot(rel)
	if !inSrc {
		return "", false
	}
	if t.isExcludedFolderOrInside(rel, layout) {
		return "", false
	}
	entry, ok := t.jvmFiles[rel]
	if !ok || !entry.loaded {
		t.enqueueJavaClassification([]string{rel})
		return "", false
	}
	if entry.pres.Kind == workspace.JavaKindNone {
		return "", false
	}
	if entry.pres.SpringBoot {
		return icons.SpringBootApplication, false
	}
	if srcRole == workspace.FolderRoleTest || workspace.IsJVMTestFileName(baseName) {
		return icons.JVMTest, false
	}
	switch entry.pres.Kind {
	case workspace.JavaKindClass:
		return icons.Class, false
	case workspace.JavaKindAbstractClass:
		return icons.ClassAbstract, false
	case workspace.JavaKindInterface:
		return icons.Interface, false
	case workspace.JavaKindEnum:
		return icons.Enum, false
	case workspace.JavaKindRecord:
		return icons.Record, false
	case workspace.JavaKindAnnotation:
		return icons.Annotation, false
	case workspace.JavaKindException:
		return icons.Exception, false
	}
	return "", false
}

func (t *projectTree) isJavaFileDeprecated(id string) bool {
	rel := cleanTreeRelPath(id)
	if rel == "" {
		return false
	}
	if entry, ok := t.jvmFiles[rel]; ok && entry.loaded {
		return entry.pres.Deprecated
	}
	return false
}

// isJavaFileRunnable reports whether the cached JVM classification marks a Project Tree
// Java class file as runnable and eligible for the RunnableMark overlay (excluding
// Spring Boot applications and JVM tests, which already carry dedicated icons).
func (t *projectTree) isJavaFileRunnable(id string, layout workspace.JVMProjectLayout) bool {
	if t == nil || strings.HasPrefix(id, "\x00") || filepath.IsAbs(id) {
		return false
	}
	rel := cleanTreeRelPath(id)
	if rel == "" {
		return false
	}
	baseName := filepath.Base(rel)
	if !strings.EqualFold(filepath.Ext(baseName), ".java") {
		return false
	}
	srcRole, inSrc := layout.IsInJVMSourceOrTestRoot(rel)
	if !inSrc || srcRole == workspace.FolderRoleTest || workspace.IsJVMTestFileName(baseName) {
		return false
	}
	entry, ok := t.jvmFiles[rel]
	if !ok || !entry.loaded || entry.pres.Kind == workspace.JavaKindNone {
		return false
	}
	if entry.pres.SpringBoot {
		return false
	}
	return entry.pres.Runnable
}

// semanticFileIcon resolves the cached semantic icon for a project file across
// Editor Tabs, Breadcrumbs, Recent Files, Search Everywhere and other file lists.
// It subscribes to jvmLayout and jvmRev so icons update reactively without any
// UI-thread filesystem I/O.
func (t *projectTree) semanticFileIcon(path string) icons.Name {
	if t == nil || path == "" || isJavaClassFile(path) {
		return ""
	}
	if t.jvmLayout == nil || t.jvmRev == nil {
		return ""
	}
	layout := t.jvmLayout.Get()
	t.jvmRev.Get()
	rel := t.projectRelPath(path)
	if rel == "" {
		return ""
	}
	icon, _ := t.projectTreeJVMIcon(rel, false, layout)
	return icon
}

// isFileDeprecated reports whether the cached JVM classification marks path as @Deprecated.
func (t *projectTree) isFileDeprecated(path string) bool {
	if t == nil || path == "" || isJavaClassFile(path) || t.jvmRev == nil {
		return false
	}
	t.jvmRev.Get()
	rel := t.projectRelPath(path)
	if rel == "" {
		return false
	}
	return t.isJavaFileDeprecated(rel)
}

func (t *projectTree) isSubmoduleFolder(id string, layout workspace.JVMProjectLayout) bool {
	rel := cleanTreeRelPath(id)
	if rel == "" {
		return false
	}
	_, ok := layout.IsSubmoduleFolder(rel)
	return ok
}

func mavenOverriddenDefaultTargets(layout workspace.JVMProjectLayout) []string {
	if len(layout.MavenOutputDirs) == 0 {
		return nil
	}
	var targets []string
	for modRel, configuredOut := range layout.MavenOutputDirs {
		if layout.Modules[modRel] != "maven" {
			continue
		}
		defaultTarget := "target"
		if modRel != "" {
			defaultTarget = modRel + "/target"
		}
		if configuredOut != defaultTarget {
			targets = append(targets, defaultTarget)
		}
	}
	return targets
}

func (t *projectTree) isExcludedFolderOrInside(id string, layout workspace.JVMProjectLayout) bool {
	if strings.HasPrefix(id, "\x00") || filepath.IsAbs(id) || id == "." {
		return false
	}
	rel := cleanTreeRelPath(id)
	if rel == "" {
		return false
	}
	if layout.OutputFolderKind(rel) == "generatedSource" || layout.OutputFolderKind(rel) == "generatedTest" {
		return false
	}
	_, role := layout.ContainingRootRole(rel)
	if role == workspace.FolderRoleExcluded {
		return true
	}
	if t.root == nil {
		return false
	}
	exempt := mavenOverriddenDefaultTargets(layout)
	if len(exempt) == 0 {
		return t.root.ExcludedPath(rel)
	}
	return t.root.ExcludedPathExcludingDefaultTargets(rel, exempt)
}
