//go:build race

package syntax

// Under Go's race detector, pure-Go Tree-sitter grammar setup and LR parsing
// run significantly slower on shared CI runners (heavy grammars like F# can
// take several seconds per parse under -race). Keep the 200ms production
// timeout for normal builds while giving -race builds ample headroom.
const parseTimeoutMicros = 10_000_000
