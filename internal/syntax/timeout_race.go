//go:build race

package syntax

// Under Go's race detector, pure-Go Tree-sitter grammar setup and LR parsing
// run significantly slower on shared CI runners. Keep the 200ms production
// timeout for normal builds while giving -race builds headroom.
const parseTimeoutMicros = 2_000_000
