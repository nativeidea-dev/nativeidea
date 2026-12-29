package procutil

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
)

// SessionEnvKey is the unique per-session marker environment variable injected
// into spawned LSP/DAP/probe processes so detached-session children (even with
// close_fds=True after launcher exit) remain unambiguously bound to their
// originating session for teardown and shared-ref protection (P1-03, P2-06).
const SessionEnvKey = "NATIVEIDEA_TOOL_SESSION_ID"

// AliveStatus is a tri-state process-tree liveness result (P1-3, P1-4).
// ProcessUnknown indicates OS process or environment enumeration failed or
// timed out so callers MUST fail closed (never releasing shared tool refs on
// indeterminate state).
type AliveStatus uint8

const (
	ProcessDead AliveStatus = iota
	ProcessAlive
	ProcessUnknown
)

// ProbeForceKillExitCode is a distinct non-1 sentinel exit code ("NIDK") used
// on Windows when a health probe forcefully terminates a live persistent server
// so spontaneous exit(1) crashes are never confused with probe-initiated kills.
const ProbeForceKillExitCode uint32 = 0x4E49444B

var sessionTokenSeq atomic.Uint64

// NewSessionToken returns a globally unique, unguessable session marker token.
func NewSessionToken() string {
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	seq := sessionTokenSeq.Add(1)
	return fmt.Sprintf("ni-%d-%d-%s", os.Getpid(), seq, hex.EncodeToString(buf[:]))
}

// InjectSessionToken returns a copy of env with SessionEnvKey set to token
// (removing any prior SessionEnvKey entry).
func InjectSessionToken(env []string, token string) []string {
	if token == "" {
		return env
	}
	prefix := SessionEnvKey + "="
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, prefix+token)
}

// Process-local registry of active NativeIDEA session tokens (P1-1).
// A non-matching NATIVEIDEA_TOOL_SESSION_ID=<val> in another process's envp
// ONLY excludes that process as belonging to a sibling NativeIDEA session when
// <val> is actively registered here; arbitrary/tampered values such as
// "cleared" or "" are NEVER trusted as another session!
var (
	registeredSessionTokensMu sync.RWMutex
	registeredSessionTokens   = make(map[string]int)
)

func registerActiveSessionToken(token string) {
	token = strings.TrimSpace(token)
	if token == "" {
		return
	}
	registeredSessionTokensMu.Lock()
	registeredSessionTokens[token]++
	registeredSessionTokensMu.Unlock()
}

func unregisterActiveSessionToken(token string) {
	token = strings.TrimSpace(token)
	if token == "" {
		return
	}
	registeredSessionTokensMu.Lock()
	if n := registeredSessionTokens[token]; n <= 1 {
		delete(registeredSessionTokens, token)
	} else {
		registeredSessionTokens[token] = n - 1
	}
	registeredSessionTokensMu.Unlock()
}

func isRegisteredOtherSessionToken(candidateToken, selfToken string) bool {
	candidateToken = strings.TrimSpace(candidateToken)
	selfToken = strings.TrimSpace(selfToken)
	if candidateToken == "" || candidateToken == selfToken {
		return false
	}
	registeredSessionTokensMu.RLock()
	ok := registeredSessionTokens[candidateToken] > 0
	registeredSessionTokensMu.RUnlock()
	return ok
}

// RegisterActiveSessionTokenForTest registers a token in the process-local
// active-session registry and returns an unregister cleanup function.
func RegisterActiveSessionTokenForTest(token string) func() {
	registerActiveSessionToken(token)
	var once sync.Once
	return func() {
		once.Do(func() { unregisterActiveSessionToken(token) })
	}
}
