package godebug

import dapclient "github.com/nativeidea-dev/nativeidea/internal/dap"

// Breakpoints is an immutable snapshot of a project's enabled breakpoints.
// Lines are zero-based and files use the paths known to the debug adapter.
type Breakpoints = dapclient.Breakpoints

// SourceLine identifies a zero-based line in a source file.
type SourceLine = dapclient.SourceLine

// FunctionBreakpoint describes a method/function breakpoint passed to DAP `setFunctionBreakpoints`.
type FunctionBreakpoint = dapclient.FunctionBreakpoint

// DataBreakpointAccessType matches DAP DataBreakpointAccessType ("read", "write", "readWrite").
type DataBreakpointAccessType = dapclient.DataBreakpointAccessType

const (
	DataBreakpointRead      = dapclient.DataBreakpointRead
	DataBreakpointWrite     = dapclient.DataBreakpointWrite
	DataBreakpointReadWrite = dapclient.DataBreakpointReadWrite
)

// DataBreakpoint describes a field watchpoint passed to DAP `dataBreakpointInfo`/`setDataBreakpoints`.
type DataBreakpoint = dapclient.DataBreakpoint

// DataBreakpointInfo holds the parsed response of DAP `dataBreakpointInfo`.
type DataBreakpointInfo = dapclient.DataBreakpointInfo

// BreakpointStatus describes the verification status of one method or field breakpoint.
type BreakpointStatus = dapclient.BreakpointStatus

// BreakpointVerification describes the enabled project breakpoints last sent to the adapter.
type BreakpointVerification = dapclient.BreakpointVerification

// Execution describes a stepping or resumption request sent to the active DAP session.
type Execution = dapclient.Execution
