package toolchain

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/nativeidea-dev/nativeidea/internal/toolpath"
)

// syncFlightKey ensures single-flight deduplication only coalesces requests
// with compatible sync policies (e.g. a pinned-version request never shares
// an unpinned upgrade flight).
type syncFlightKey struct {
	toolID           string
	mode             ResolutionMode
	pinnedVersion    string
	requireIntegrity bool
	forceCheck       bool
}

type syncFlightCtxKey struct{}

func withSyncFlight(ctx context.Context, flight *inflightSync) context.Context {
	if flight == nil {
		return ctx
	}
	return context.WithValue(ctx, syncFlightCtxKey{}, flight)
}

func syncFlightFromContext(ctx context.Context) *inflightSync {
	if ctx == nil {
		return nil
	}
	flight, _ := ctx.Value(syncFlightCtxKey{}).(*inflightSync)
	return flight
}

type syncWaiter struct {
	id     uint64
	ctx    context.Context
	policy func() error
}

type inflightSync struct {
	mu           sync.Mutex
	waiters      map[uint64]syncWaiter
	nextWaiterID uint64
	memberGen    uint64
	canceled     bool
	committed    bool
	commitAction SyncAction
	commitState  ToolState
	cancel       context.CancelFunc
	done         chan struct{}
	result       SyncToolResult
}

func (f *inflightSync) removeWaiterPolicy(id uint64) {
	f.mu.Lock()
	if _, ok := f.waiters[id]; ok {
		delete(f.waiters, id)
		f.memberGen++
	}
	f.mu.Unlock()
}

func (f *inflightSync) anyPolicyAllowed() error {
	f.mu.Lock()
	if f.canceled || len(f.waiters) == 0 {
		f.mu.Unlock()
		return context.Canceled
	}
	snapshot := make([]syncWaiter, 0, len(f.waiters))
	for _, w := range f.waiters {
		snapshot = append(snapshot, w)
	}
	f.mu.Unlock()
	var lastErr error
	for _, w := range snapshot {
		if w.ctx != nil && w.ctx.Err() != nil {
			lastErr = w.ctx.Err()
			continue
		}
		if w.policy != nil {
			if err := w.policy(); err != nil {
				lastErr = err
				continue
			}
		}
		if w.ctx != nil && w.ctx.Err() != nil {
			lastErr = w.ctx.Err()
			continue
		}
		return nil
	}
	if lastErr != nil {
		return lastErr
	}
	return context.Canceled
}

// commitWithAuthorizedWaiter enforces P1-B & P1-C atomically:
//  1. Evaluates live waiter policies OUTSIDE f.mu while binding any approval
//     to the exact (waiterID, memberGen) snapshot.
//  2. Re-acquires f.mu (serializing against concurrent waiter departure!) and
//     verifies that the SPECIFIC approving waiter is STILL present in f.waiters
//     with w.ctx.Err() == nil AND canCommitLocked() still holds.
//  3. If the approving waiter departed/canceled (e.g. Waiter A approved then
//     canceled leaving only denying Waiter B), loops back to re-evaluate the
//     remaining live waiters instead of committing with Waiter A's stale approval!
//  4. While holding f.mu, executes ONLY the fast atomic commitRename()
//     (os.Rename of pre-synced .state-*.tmp -> state.json) and sets f.committed = true!
func (f *inflightSync) commitWithAuthorizedWaiter(
	canCommitLocked func() error,
	commitRename func() error,
	committedAction SyncAction,
	committedState ToolState,
) error {
	for {
		f.mu.Lock()
		if f.canceled || len(f.waiters) == 0 {
			f.mu.Unlock()
			return context.Canceled
		}
		snapGen := f.memberGen
		snapshot := make([]syncWaiter, 0, len(f.waiters))
		for _, w := range f.waiters {
			snapshot = append(snapshot, w)
		}
		f.mu.Unlock()

		var (
			approvedID uint64
			approved   bool
			lastErr    error
		)
		for _, w := range snapshot {
			if w.ctx != nil && w.ctx.Err() != nil {
				lastErr = w.ctx.Err()
				continue
			}
			if w.policy != nil {
				if err := w.policy(); err != nil {
					lastErr = err
					continue
				}
			}
			if w.ctx != nil && w.ctx.Err() != nil {
				lastErr = w.ctx.Err()
				continue
			}
			approvedID = w.id
			approved = true
			break
		}

		if !approved {
			f.mu.Lock()
			changed := !f.canceled && len(f.waiters) > 0 && f.memberGen != snapGen
			empty := f.canceled || len(f.waiters) == 0
			f.mu.Unlock()
			if changed {
				continue
			}
			if empty {
				return context.Canceled
			}
			if lastErr == nil {
				lastErr = ErrPolicyCanceled
			}
			return lastErr
		}

		// Commit Critical Section under f.mu:
		f.mu.Lock()
		if f.canceled || len(f.waiters) == 0 {
			f.mu.Unlock()
			return context.Canceled
		}
		w, stillLive := f.waiters[approvedID]
		if !stillLive || (w.ctx != nil && w.ctx.Err() != nil) {
			f.mu.Unlock()
			continue
		}
		if canCommitLocked != nil {
			if err := canCommitLocked(); err != nil {
				f.mu.Unlock()
				return err
			}
		}
		if err := commitRename(); err != nil {
			f.mu.Unlock()
			return err
		}
		f.committed = true
		f.commitAction = committedAction
		f.commitState = committedState
		f.mu.Unlock()
		return nil
	}
}

// toolCoord coordinates locking, version reference counting, and single-flight
// deduplication across all Manager instances sharing the same canonical
// (managedToolsDir, toolID).
type toolCoord struct {
	ioMu sync.Mutex

	useMu      sync.Mutex
	inUseCount map[string]int

	flightMu sync.Mutex
	flights  map[syncFlightKey]*inflightSync
}

var (
	coordRegistryMu sync.Mutex
	coordRegistry   = make(map[string]*toolCoord)
)

func canonicalCoordKey(toolsDir, toolID string) string {
	clean := filepath.Clean(strings.TrimSpace(toolsDir))
	if clean != "" {
		if eval, err := toolpath.EvalSymlinksPrefix(clean); err == nil && eval != "" {
			clean = filepath.Clean(eval)
		}
	}
	if runtime.GOOS == "windows" {
		clean = strings.ToLower(clean)
	}
	return clean + "\x00" + strings.TrimSpace(toolID)
}

func getToolCoord(toolsDir, toolID string) *toolCoord {
	key := canonicalCoordKey(toolsDir, toolID)
	coordRegistryMu.Lock()
	defer coordRegistryMu.Unlock()
	c, ok := coordRegistry[key]
	if !ok {
		c = &toolCoord{
			inUseCount: make(map[string]int),
			flights:    make(map[syncFlightKey]*inflightSync),
		}
		coordRegistry[key] = c
	}
	return c
}

func (c *toolCoord) acquireVersion(version string) func() {
	version = strings.TrimSpace(version)
	if c == nil || version == "" {
		return func() {}
	}
	c.useMu.Lock()
	c.inUseCount[version]++
	c.useMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			c.useMu.Lock()
			if n := c.inUseCount[version]; n <= 1 {
				delete(c.inUseCount, version)
			} else {
				c.inUseCount[version] = n - 1
			}
			c.useMu.Unlock()
		})
	}
}

func (c *toolCoord) isVersionInUse(version string) bool {
	if c == nil || strings.TrimSpace(version) == "" {
		return false
	}
	c.useMu.Lock()
	defer c.useMu.Unlock()
	return c.inUseCount[strings.TrimSpace(version)] > 0
}

func (c *toolCoord) hasAnyInUse() bool {
	if c == nil {
		return false
	}
	c.useMu.Lock()
	defer c.useMu.Unlock()
	for _, n := range c.inUseCount {
		if n > 0 {
			return true
		}
	}
	return false
}

// AcquireVersion marks version of toolID as actively in use across all Manager
// instances sharing the same canonical managed tools directory so concurrent
// upgrades/pruning cannot delete it until the returned release function runs.
func (m *Manager) AcquireVersion(toolID, version string) func() {
	if m == nil || m.toolsDir == "" || strings.TrimSpace(toolID) == "" || strings.TrimSpace(version) == "" {
		return func() {}
	}
	return getToolCoord(m.toolsDir, toolID).acquireVersion(version)
}

// IsVersionInUse reports whether any Manager sharing this tools directory
// currently holds a live reference to version of toolID.
func (m *Manager) IsVersionInUse(toolID, version string) bool {
	if m == nil || m.toolsDir == "" || strings.TrimSpace(toolID) == "" || strings.TrimSpace(version) == "" {
		return false
	}
	return getToolCoord(m.toolsDir, toolID).isVersionInUse(version)
}

// IsAnyVersionInUse reports whether any Manager sharing this tools directory
// currently holds a live reference to any version of toolID.
func (m *Manager) IsAnyVersionInUse(toolID string) bool {
	if m == nil || m.toolsDir == "" || strings.TrimSpace(toolID) == "" {
		return false
	}
	return getToolCoord(m.toolsDir, toolID).hasAnyInUse()
}

// ResolveAndAcquire atomically resolves spec and acquires a shared-directory
// version reference inside the same coord.ioMu critical section when the
// resolved executable comes from NativeIDEA's managed directory.
func (m *Manager) ResolveAndAcquire(spec ToolSpec, opts ResolveOptions) (Resolution, func()) {
	if m == nil || m.toolsDir == "" || strings.TrimSpace(spec.ID) == "" {
		return Resolution{}, func() {}
	}
	coord := getToolCoord(m.toolsDir, spec.ID)
	coord.ioMu.Lock()
	res := m.Resolve(spec, opts)
	var release func()
	if res.Found && res.Source == SourceIDEManaged && res.Version != "" {
		release = coord.acquireVersion(res.Version)
	}
	coord.ioMu.Unlock()
	if release == nil {
		return res, func() {}
	}
	return res, release
}

// AcquireForPath atomically determines which managed version directory under
// tools/<toolID>/<version>/ contains exePath and acquires a shared-directory
// version reference inside coord.ioMu. If exePath is not inside this Manager's
// managed directory for toolID, returns ("", noop).
func (m *Manager) AcquireForPath(toolID, exePath string) (string, func()) {
	if m == nil || m.toolsDir == "" || strings.TrimSpace(toolID) == "" || strings.TrimSpace(exePath) == "" {
		return "", func() {}
	}
	if validateSegment(toolID) != nil {
		return "", func() {}
	}
	coord := getToolCoord(m.toolsDir, toolID)
	coord.ioMu.Lock()
	defer coord.ioMu.Unlock()

	toolDir := filepath.Join(filepath.Clean(m.toolsDir), toolID)
	canonToolDir, err := toolpath.EvalSymlinksPrefix(toolDir)
	if err != nil || canonToolDir == "" {
		return "", func() {}
	}
	canonExe, err := toolpath.EvalSymlinksPrefix(exePath)
	if err != nil || canonExe == "" {
		return "", func() {}
	}
	if !toolpath.IsSubpathForOS(canonToolDir, canonExe, runtime.GOOS) {
		return "", func() {}
	}
	rel, err := filepath.Rel(canonToolDir, canonExe)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", func() {}
	}
	ver, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
	if validateSegment(ver) != nil {
		return "", func() {}
	}
	return ver, coord.acquireVersion(ver)
}
