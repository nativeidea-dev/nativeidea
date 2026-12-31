package workbench

import (
	"context"
	"hash/fnv"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

const (
	gitStatusWatchInterval       = 2500 * time.Millisecond
	gitStatusWatchBackgroundSkip = 4
	gitStatusWatchDebounce       = 250 * time.Millisecond
	gitStatusWatchFocusDelay     = 300 * time.Millisecond
	gitStatusWatchMaxStats       = 2048
)

func (w *workbench) watchNestedGitStatuses(cx *core.Scope, tree *projectTree) {
	g := tree.git
	cx.Effect(func() {
		revision := g.refresh.Get()
		if !w.gitIntegrationEnabled() {
			g.nestedStatus.Set(nil)
			return
		}
		if g.busy.Get() {
			return
		}
		roots := g.roots.Get()
		var nested []workspace.GitRoot
		for _, root := range roots {
			if root.Relative != "" && root.Relative != "." {
				nested = append(nested, root)
			}
		}
		if len(nested) == 0 {
			g.nestedStatus.Set(nil)
			return
		}
		ctx, cancel := context.WithCancel(cx.Context())
		cx.Cleanup(cancel)
		ctx = tree.root.GitOperationContext(ctx)
		go func() {
			merged := workspace.GitStatus{}
			for _, root := range nested {
				if ctx.Err() != nil {
					return
				}
				sub, err := tree.root.GitRootFolder(root.Relative)
				if err != nil {
					continue
				}
				status, err := sub.GitStatus(ctx)
				if err != nil {
					continue
				}
				prefix := strings.TrimSuffix(filepath.ToSlash(root.Relative), "/") + "/"
				for _, change := range status.Changes {
					prefixed := change
					prefixed.Path = prefix + strings.TrimPrefix(change.Path, "/")
					if prefixed.Original != "" {
						prefixed.Original = prefix + strings.TrimPrefix(prefixed.Original, "/")
					}
					merged.Changes = append(merged.Changes, prefixed)
				}
				for _, ignored := range status.Ignored {
					merged.Ignored = append(merged.Ignored, prefix+strings.TrimPrefix(ignored, "/"))
				}
			}
			cx.Post(func() {
				if ctx.Err() != nil || g.refresh.Get() != revision || g.busy.Get() {
					return
				}
				if len(merged.Changes) == 0 && len(merged.Ignored) == 0 {
					g.nestedStatus.Set(nil)
					return
				}
				g.nestedStatus.Set(&merged)
			})
		}()
	})
}

type gitWatchSnapshot struct {
	mu       sync.RWMutex
	roots    []string
	expanded []string
}

func (s *gitWatchSnapshot) setRoots(roots []string) {
	s.mu.Lock()
	s.roots = roots
	s.mu.Unlock()
}

func (s *gitWatchSnapshot) setExpanded(expanded []string) {
	s.mu.Lock()
	s.expanded = expanded
	s.mu.Unlock()
}

func (s *gitWatchSnapshot) get() (roots, expanded []string) {
	s.mu.RLock()
	roots = slices.Clone(s.roots)
	expanded = slices.Clone(s.expanded)
	s.mu.RUnlock()
	return roots, expanded
}

func (w *workbench) watchProjectGitFiles(cx *core.Scope, tree *projectTree) {
	if tree.remote != nil {
		return
	}
	g := tree.git
	var active atomic.Bool
	var foreground atomic.Bool
	var enabled atomic.Bool
	wake := make(chan struct{}, 1)
	snap := &gitWatchSnapshot{}

	cx.Effect(func() {
		isActive := cx.Env().Lifecycle() == core.LifecycleActive && cx.Env().WindowFocused()
		prev := active.Swap(isActive)
		if isActive && !prev {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	})
	cx.Effect(func() {
		isFG := w.project.Get() == tree
		prev := foreground.Swap(isFG)
		if isFG && !prev {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	})
	cx.Effect(func() {
		enabled.Store(w.gitIntegrationEnabled())
	})
	cx.Effect(func() {
		roots := g.roots.Get()
		paths := make([]string, 0, len(roots)+1)
		for _, root := range roots {
			if root.Path != "" {
				paths = append(paths, root.Path)
			}
		}
		if len(paths) == 0 && slices.ContainsFunc(tree.root.Entries, func(entry fs.DirEntry) bool { return entry.Name() == ".git" }) {
			paths = append(paths, tree.root.Path)
		}
		snap.setRoots(paths)
		if len(paths) > 0 && !tree.focusGitMeta.isReady() {
			seedRoots := slices.Clone(paths)
			go func() {
				if tree.ctx.Err() != nil {
					return
				}
				tree.focusGitMeta.seedIfUnset(computeGitMetadataFingerprint(seedRoots))
			}()
		}
	})
	cx.Effect(func() {
		ids := tree.expanded.Get()
		dirs := make([]string, 0, len(ids))
		for _, id := range ids {
			if id == "" || isVirtualProjectTreeID(id) {
				continue
			}
			clean := filepath.Clean(id)
			if clean == "." || filepath.IsLocal(clean) {
				dirs = append(dirs, clean)
			}
		}
		if len(dirs) == 0 {
			dirs = append(dirs, ".")
		}
		snap.setExpanded(dirs)
	})

	ctx, cancel := context.WithCancel(cx.Context())
	cx.Cleanup(cancel)

	go func() {
		ticker := time.NewTicker(gitStatusWatchInterval)
		defer ticker.Stop()

		var (
			haveBaseline    bool
			lastMetaHash    uint64
			lastExpanded    []string
			lastDirMtime    map[string]int64
			lastFingerprint time.Time
			bgTicks         int
		)
		for {
			woke := false
			select {
			case <-ctx.Done():
				return
			case <-wake:
				woke = true
				bgTicks = 0
			case <-ticker.C:
			}
			if !enabled.Load() || !active.Load() {
				continue
			}
			if woke && haveBaseline {
				if time.Since(lastFingerprint) < gitStatusWatchInterval {
					continue
				}
				// Let immediate focus-regain clicks/keystrokes finish before running
				// the up-to-2048-stat fingerprint scan after an idle/unfocused period.
				settle := time.NewTimer(gitStatusWatchFocusDelay)
				select {
				case <-ctx.Done():
					settle.Stop()
					return
				case <-settle.C:
				}
				if !enabled.Load() || !active.Load() {
					continue
				}
			}
			if !woke && !foreground.Load() {
				bgTicks++
				if bgTicks < gitStatusWatchBackgroundSkip {
					continue
				}
				bgTicks = 0
			} else {
				bgTicks = 0
			}
			roots, expanded := snap.get()
			if len(roots) == 0 {
				haveBaseline = false
				lastExpanded = nil
				lastDirMtime = nil
				tree.focusGitMeta.reset()
				continue
			}
			gitMetaHash := computeGitMetadataFingerprint(roots)
			metaHash, dirMtime := computeGitWatchFingerprintWithMeta(tree.root.Path, gitMetaHash, expanded)
			lastFingerprint = time.Now()
			if !haveBaseline || !slices.Equal(expanded, lastExpanded) {
				if !haveBaseline {
					tree.focusGitMeta.seedIfUnset(gitMetaHash)
				}
				haveBaseline = true
				lastMetaHash = metaHash
				lastExpanded = expanded
				lastDirMtime = dirMtime
				continue
			}
			if metaHash == lastMetaHash {
				continue
			}
			// Debounce rapid bursts of external writes or multi-step Git commands.
			timer := time.NewTimer(gitStatusWatchDebounce)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			roots, expanded = snap.get()
			gitMetaHash = computeGitMetadataFingerprint(roots)
			metaHash, dirMtime = computeGitWatchFingerprintWithMeta(tree.root.Path, gitMetaHash, expanded)
			changedDirs := diffDirMtimes(lastDirMtime, dirMtime)
			lastMetaHash = metaHash
			lastExpanded = expanded
			lastDirMtime = dirMtime
			tree.focusGitMeta.update(gitMetaHash)
			var preloadedDirs []dirBatchResult
			for _, dir := range changedDirs {
				if ctx.Err() != nil {
					return
				}
				clean := filepath.Clean(dir)
				folder, err := tree.root.List(clean)
				preloadedDirs = append(preloadedDirs, dirBatchResult{path: clean, dir: folder, err: err})
			}
			cx.Post(func() {
				if ctx.Err() != nil || !w.gitIntegrationEnabled() || g.busy.Get() {
					return
				}
				cx.Batch(func() {
					if len(preloadedDirs) > 0 {
						for i := range preloadedDirs {
							tree.reads[preloadedDirs[i].path]++
							preloadedDirs[i].id = tree.reads[preloadedDirs[i].path]
						}
						tree.applyDirBatchResults(preloadedDirs)
					}
					if tree.javaHierarchy != nil {
						tree.javaHierarchy.Invalidate()
					}
					if tree.springIndex != nil {
						tree.springIndex.Invalidate()
					}
					if len(preloadedDirs) > 0 && (tree.javaHierarchy != nil || tree.springIndex != nil) {
						tree.invalidateJavaFileCache()
					}
					tree.todo.invalidate()
					g.refresh.Update(func(n uint64) uint64 { return n + 1 })
				})
			})
		}
	}()
}

func computeGitMetadataFingerprint(repoRoots []string) uint64 {
	h := fnv.New64a()
	statFile := func(label, p string) {
		info, err := os.Lstat(p)
		_, _ = h.Write([]byte(label))
		if err != nil {
			_, _ = h.Write([]byte{0})
			return
		}
		_, _ = h.Write([]byte{1})
		_, _ = h.Write([]byte(strconv.FormatInt(info.ModTime().UnixNano(), 16)))
		_, _ = h.Write([]byte(":"))
		_, _ = h.Write([]byte(strconv.FormatInt(info.Size(), 16)))
		_, _ = h.Write([]byte(":"))
		_, _ = h.Write([]byte(strconv.FormatUint(uint64(info.Mode()), 16)))
	}
	for _, repo := range repoRoots {
		gitDir := resolveGitMetadataDir(repo)
		if gitDir != "" {
			for _, name := range []string{"index", "HEAD", "MERGE_HEAD", "REBASE_HEAD", "CHERRY_PICK_HEAD", "packed-refs"} {
				statFile("git:"+repo+":"+name, filepath.Join(gitDir, name))
			}
		}
		statFile("ignore:"+repo, filepath.Join(repo, ".gitignore"))
	}
	return h.Sum64()
}

func computeGitWatchFingerprint(projectRoot string, repoRoots, expandedDirs []string) (uint64, map[string]int64) {
	return computeGitWatchFingerprintWithMeta(projectRoot, computeGitMetadataFingerprint(repoRoots), expandedDirs)
}

func computeGitWatchFingerprintWithMeta(projectRoot string, gitMetaHash uint64, expandedDirs []string) (uint64, map[string]int64) {
	h := fnv.New64a()
	_, _ = h.Write([]byte("meta:" + strconv.FormatUint(gitMetaHash, 16)))

	dirMtimes := make(map[string]int64, len(expandedDirs))
	remaining := gitStatusWatchMaxStats
	for _, rel := range expandedDirs {
		if remaining <= 0 {
			break
		}
		absDir := projectRoot
		if rel != "." {
			absDir = filepath.Join(projectRoot, rel)
		}
		info, err := os.Stat(absDir)
		if err != nil || !info.IsDir() {
			continue
		}
		mtime := info.ModTime().UnixNano()
		dirMtimes[rel] = mtime
		_, _ = h.Write([]byte("dir:" + rel + ":" + strconv.FormatInt(mtime, 16)))
		entries, err := os.ReadDir(absDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if remaining <= 0 {
				break
			}
			name := entry.Name()
			if name == ".git" {
				continue
			}
			remaining--
			entryInfo, err := entry.Info()
			if err != nil {
				continue
			}
			_, _ = h.Write([]byte("e:" + path.Join(filepath.ToSlash(rel), name) + ":"))
			_, _ = h.Write([]byte(strconv.FormatInt(entryInfo.ModTime().UnixNano(), 16)))
			_, _ = h.Write([]byte(":"))
			_, _ = h.Write([]byte(strconv.FormatInt(entryInfo.Size(), 16)))
		}
	}
	return h.Sum64(), dirMtimes
}

func resolveGitMetadataDir(repoRoot string) string {
	dotGit := filepath.Join(repoRoot, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return ""
	}
	if info.IsDir() {
		return dotGit
	}
	data, err := os.ReadFile(dotGit)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(data))
	target, ok := strings.CutPrefix(line, "gitdir:")
	if !ok {
		return ""
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(repoRoot, target)
	}
	return filepath.Clean(target)
}

func diffDirMtimes(prev, next map[string]int64) []string {
	var changed []string
	for dir, mtime := range next {
		if old, ok := prev[dir]; ok && old != mtime {
			changed = append(changed, dir)
		}
	}
	return changed
}
