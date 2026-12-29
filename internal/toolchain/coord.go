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
			approvedID  uint64
			approved    bool
			liveDenyErr error
			cancelErr   error
		)
		for _, w := range snapshot {
			if w.ctx != nil && w.ctx.Err() != nil {
				if cancelErr == nil {
					cancelErr = w.ctx.Err()
				}
				continue
			}
			if w.policy != nil {
				if err := w.policy(); err != nil {
					if w.ctx != nil && w.ctx.Err() != nil {
						if cancelErr == nil {
							cancelErr = w.ctx.Err()
						}
					} else if liveDenyErr == nil {
						liveDenyErr = err
					}
					continue
				}
			}
			if w.ctx != nil && w.ctx.Err() != nil {
				if cancelErr == nil {
					cancelErr = w.ctx.Err()
				}
				continue
			}
			approvedID = w.id
			approved = true
			break
		}

		// P2-1 & P1-2: Re-check memberGen on BOTH allow and deny branches so a
		// joining/leaving waiter during out-of-lock policy evaluation always
		// triggers fresh evaluation against the current live waiter set!
		f.mu.Lock()
		if f.canceled || len(f.waiters) == 0 {
			f.mu.Unlock()
			return context.Canceled
		}
		if f.memberGen != snapGen {
			f.mu.Unlock()
			continue
		}
		if approved {
			w, stillLive := f.waiters[approvedID]
			if !stillLive || (w.ctx != nil && w.ctx.Err() != nil) {
				f.mu.Unlock()
				continue
			}
			f.mu.Unlock()
			return nil
		}
		f.mu.Unlock()

		// P2-1: Prioritize a remaining live waiter's policy denial error over a
		// departed waiter's context.Canceled!
		if liveDenyErr != nil {
			return liveDenyErr
		}
		if cancelErr != nil {
			return cancelErr
		}
		return ErrPolicyCanceled
	}
}

// commitWithAuthorizedWaiter enforces P1-1, P1-2, P1-B, P1-C, and P2-1 atomically:
//  1. Evaluates live waiter policies OUTSIDE f.mu while binding any result
//     to the exact (waiterID, memberGen) snapshot.
//  2. Re-acquires f.mu (serializing against concurrent waiter join/departure!)
//     and checks f.memberGen == snapGen on BOTH allow AND deny branches!
//  3. Verifies that the SPECIFIC approving waiter is STILL present in f.waiters
//     with w.ctx.Err() == nil AND canCommitLocked() still holds.
//  4. While holding f.mu, executes ONLY the fast atomic commitRename()
//     (os.Rename of pre-synced .state-*.tmp -> state.json) and publishes a
//     deep-copied f.commitState so post-commit pruning NEVER races callers!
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
			approvedID  uint64
			approved    bool
			liveDenyErr error
			cancelErr   error
		)
		for _, w := range snapshot {
			if w.ctx != nil && w.ctx.Err() != nil {
				if cancelErr == nil {
					cancelErr = w.ctx.Err()
				}
				continue
			}
			if w.policy != nil {
				if err := w.policy(); err != nil {
					if w.ctx != nil && w.ctx.Err() != nil {
						if cancelErr == nil {
							cancelErr = w.ctx.Err()
						}
					} else if liveDenyErr == nil {
						liveDenyErr = err
					}
					continue
				}
			}
			if w.ctx != nil && w.ctx.Err() != nil {
				if cancelErr == nil {
					cancelErr = w.ctx.Err()
				}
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
			// P2-1: Prioritize a remaining live waiter's policy denial error over
			// any departed waiter's context.Canceled!
			if liveDenyErr != nil {
				return liveDenyErr
			}
			if cancelErr != nil {
				return cancelErr
			}
			return ErrPolicyCanceled
		}

		// Commit Critical Section under f.mu:
		f.mu.Lock()
		if f.canceled || len(f.waiters) == 0 {
			f.mu.Unlock()
			return context.Canceled
		}
		// P1-2: Enforce f.memberGen == snapGen on the ALLOW branch too! If any
		// waiter joined or departed while policy ran out-of-lock, discard the
		// entire stale batch and re-evaluate against the current waiter set!
		if f.memberGen != snapGen {
			f.mu.Unlock()
			continue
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
		// P1-1: Deep-copy committedState BEFORE publishing into f.commitState!
		f.commitState = cloneToolState(committedState)
		f.mu.Unlock()
		return nil
	}
}

// inflightWaiterCountForTest returns the total number of live single-flight
// waiters currently attached for (m.toolsDir, toolID) so tests can synchronize
// deterministically without fixed sleeps (P2-1).
func (m *Manager) inflightWaiterCountForTest(toolID string) int {
	coord := getToolCoord(m.toolsDir, toolID)
	coord.flightMu.Lock()
	defer coord.flightMu.Unlock()
	total := 0
	for _, call := range coord.flights {
		call.mu.Lock()
		if !call.canceled {
			total += len(call.waiters)
		}
		call.mu.Unlock()
	}
	return total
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
