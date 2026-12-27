package procutil

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
)

// SessionEnvKey is the unique per-session marker environment variable injected
// into spawned LSP/DAP/probe processes so detached-session children (even with
// close_fds=True after launcher exit) remain unambiguously bound to their
// originating session for teardown and shared-ref protection (P1-03, P2-06).
const SessionEnvKey = "NATIVEIDEA_TOOL_SESSION_ID"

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
