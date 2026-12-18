package godebug

import dapclient "github.com/nativeidea-dev/nativeidea/internal/dap"

// Breakpoints is an immutable snapshot of a project's enabled line breakpoints.
// Lines are zero-based and files use the paths known to the debug adapter.
type Breakpoints = dapclient.Breakpoints

// SourceLine identifies a zero-based line in a source file.
type SourceLine = dapclient.SourceLine

// BreakpointVerification describes the enabled project breakpoints last sent to the adapter.
type BreakpointVerification = dapclient.BreakpointVerification

// Execution describes a stepping or resumption request sent to the active DAP session.
type Execution = dapclient.Execution
