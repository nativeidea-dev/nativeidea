package dap

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// TransportKind identifies how the workbench communicates with a debug adapter.
type TransportKind string

const (
	TransportStdio TransportKind = "stdio"
	TransportTCP   TransportKind = "tcp"
)

var (
	// ErrInvalidAdapterSpec reports an incomplete or malformed AdapterSpec.
	ErrInvalidAdapterSpec = errors.New("invalid debug adapter spec")
	// ErrAdapterNotFound reports that no debug adapter matches the requested ID or language.
	ErrAdapterNotFound = errors.New("debug adapter not found")
	// ErrAdapterBinaryMissing reports that the required debug adapter executable could not be found.
	ErrAdapterBinaryMissing = errors.New("debug adapter binary not found")
	// ErrUnsupportedMode reports that an adapter does not support the requested launch/attach mode.
	ErrUnsupportedMode = errors.New("unsupported debug session mode")
	// ErrFunctionBreakpointsUnsupported reports that the active adapter does not support DAP setFunctionBreakpoints.
	ErrFunctionBreakpointsUnsupported = errors.New("debug adapter does not support function breakpoints")
	// ErrDataBreakpointsUnsupported reports that the active adapter does not support DAP data breakpoints.
	ErrDataBreakpointsUnsupported = errors.New("debug adapter does not support data breakpoints")
)

// Capabilities describes optional features supported by a debug adapter.
type Capabilities struct {
	SupportsLaunch                    bool `json:"supportsLaunch,omitempty"`
	SupportsAttach                    bool `json:"supportsAttach,omitempty"`
	SupportsLiveWatches               bool `json:"supportsLiveWatches,omitempty"`
	SupportsJustMyCode                bool `json:"supportsJustMyCode,omitempty"`
	SupportsSubProcess                bool `json:"supportsSubProcess,omitempty"`
	SupportsConditionalBreakpoints    bool `json:"supportsConditionalBreakpoints,omitempty"`
	SupportsHitConditionalBreakpoints bool `json:"supportsHitConditionalBreakpoints,omitempty"`
	SupportsLogPoints                 bool `json:"supportsLogPoints,omitempty"`
	SupportsFunctionBreakpoints       bool `json:"supportsFunctionBreakpoints,omitempty"`
	SupportsDataBreakpoints           bool `json:"supportsDataBreakpoints,omitempty"`
	SupportsSkipFiles                 bool `json:"supportsSkipFiles,omitempty"`
	SupportsPathMappings              bool `json:"supportsPathMappings,omitempty"`
	SupportsReadMemory                bool `json:"supportsReadMemory,omitempty"`
	SupportsDisassemble               bool `json:"supportsDisassemble,omitempty"`
	SupportsInstructionStepping       bool `json:"supportsInstructionStepping,omitempty"`
}

// FunctionBreakpoint describes a method/function breakpoint passed to DAP `setFunctionBreakpoints`.
type FunctionBreakpoint struct {
	ID           string
	Name         string
	Condition    string
	HitCondition string
	LogMessage   string
	MethodEntry  bool
	MethodExit   bool
}

// DataBreakpointAccessType matches DAP DataBreakpointAccessType ("read", "write", "readWrite").
type DataBreakpointAccessType string

const (
	DataBreakpointRead      DataBreakpointAccessType = "read"
	DataBreakpointWrite     DataBreakpointAccessType = "write"
	DataBreakpointReadWrite DataBreakpointAccessType = "readWrite"
)

// DataBreakpoint describes a field watchpoint resolved via `dataBreakpointInfo`
// and synchronized with DAP `setDataBreakpoints`.
type DataBreakpoint struct {
	ID                 string
	Name               string
	LookupName         string
	VariablesReference int
	FrameID            int
	AccessType         DataBreakpointAccessType
	Condition          string
	HitCondition       string
}

// DataBreakpointInfo holds the parsed response of DAP `dataBreakpointInfo`.
type DataBreakpointInfo struct {
	DataID      string
	Description string
	AccessTypes []DataBreakpointAccessType
	CanPersist  bool
}

// BreakpointStatus describes the verification result of one method or data breakpoint.
type BreakpointStatus struct {
	Verified bool
	Message  string
	DataID   string
}

// Breakpoints is an immutable snapshot of a project's enabled breakpoints.
// Lines are zero-based and files use the paths known to the debug adapter.
type Breakpoints struct {
	Revision      uint64
	Files         map[string][]int
	Conditions    map[SourceLine]string
	HitConditions map[SourceLine]string
	LogMessages   map[SourceLine]string
	Functions     []FunctionBreakpoint
	Data          []DataBreakpoint
	ActiveFrameID int
}

// SourceLine identifies a zero-based line in a source file.
type SourceLine struct {
	Path string
	Line int
}

// BreakpointVerification describes the enabled project breakpoints last sent to the adapter.
type BreakpointVerification struct {
	Revision             uint64
	Verified             map[SourceLine]bool
	Messages             map[SourceLine]string
	ConditionalSupported bool
	HitCountSupported    bool
	LogPointsSupported   bool
	FunctionSupported    bool
	FunctionVerified     map[string]BreakpointStatus
	DataSupported        bool
	DataVerified         map[string]BreakpointStatus
}

// Execution describes a stepping or resumption request sent to an active DAP session.
type Execution struct {
	Method            string
	Thread            int
	Cursor            *SourceLine
	IgnoreBreakpoints bool
	Granularity       string // "", "statement", "line", "instruction"
}

// MemoryRow represents one 16-byte row in a formatted hex + ASCII memory dump.
type MemoryRow struct {
	Address string
	Hex     string
	ASCII   string
}

// MemoryDump holds decoded bytes and formatted rows returned by a DAP `readMemory` request.
type MemoryDump struct {
	Address         string
	UnreadableBytes int
	Data            []byte
	Rows            []MemoryRow
}

// LaunchOptions holds language-neutral inputs consumed by an AdapterSpec's
// BuildLaunchArgs or BuildAttachArgs hooks.
type LaunchOptions struct {
	Mode              string
	Program           string
	Module            string
	Arguments         []string
	Directory         string
	Environment       []string
	RuntimeExecutable string
	RuntimeArgs       []string
	Host              string
	Port              int
	URL               string
	LocalRoot         string
	RemoteRoot        string
	PathMappings      map[string]string
	Classpath         []string
	ProjectName       string
	MainClass         string
	VMArgs            string
	ProcessID         int
	JustMyCode        bool
	SubProcess        bool
	Gevent            bool
	Django            bool
	Jinja             bool
	Listen            bool
	SkipLibraryCode   bool
	SkipFiles         []string
	StopOnEntry       bool
	DisableSourceMaps bool
	MaxConnections    int
	UseBundler        bool
	Flutter           bool
	DartSDKPath       string
	FlutterSDKPath    string
	ToolchainPath     string
	Extra             map[string]any
}

// ArgBuilder converts LaunchOptions into DAP initialize adapterID, request type
// ("launch" or "attach"), and the JSON-serializable request arguments map.
type ArgBuilder func(opts LaunchOptions) (adapterID string, requestType string, args map[string]any, err error)

// AdapterSpec declaratively defines a debug adapter in the registry.
type AdapterSpec struct {
	ID              string
	AdapterID       string
	Name            string
	Languages       []string
	ToolID          string
	FallbackToolIDs []string
	Command         string
	Args            []string
	Transport       TransportKind
	Capabilities    Capabilities
	SettingsPageID  string
	BuildLaunchArgs ArgBuilder
	BuildAttachArgs ArgBuilder
}

// Validate verifies that an AdapterSpec has all required metadata.
func (s AdapterSpec) Validate() error {
	if strings.TrimSpace(s.ID) == "" {
		return fmt.Errorf("%w: missing adapter ID", ErrInvalidAdapterSpec)
	}
	if strings.TrimSpace(s.Name) == "" {
		return fmt.Errorf("%w: missing adapter name for %q", ErrInvalidAdapterSpec, s.ID)
	}
	if len(s.Languages) == 0 {
		return fmt.Errorf("%w: adapter %q must declare at least one language", ErrInvalidAdapterSpec, s.ID)
	}
	if strings.TrimSpace(s.ToolID) == "" {
		return fmt.Errorf("%w: adapter %q must declare a ToolID", ErrInvalidAdapterSpec, s.ID)
	}
	if s.Transport != TransportStdio && s.Transport != TransportTCP {
		return fmt.Errorf("%w: adapter %q has invalid transport %q", ErrInvalidAdapterSpec, s.ID, s.Transport)
	}
	if s.BuildLaunchArgs == nil && s.BuildAttachArgs == nil {
		return fmt.Errorf("%w: adapter %q must provide BuildLaunchArgs or BuildAttachArgs", ErrInvalidAdapterSpec, s.ID)
	}
	return nil
}

// Normalize returns a cleaned copy of AdapterSpec.
func (s AdapterSpec) Normalize() AdapterSpec {
	out := s
	out.ID = strings.TrimSpace(out.ID)
	out.AdapterID = strings.TrimSpace(out.AdapterID)
	if out.AdapterID == "" {
		out.AdapterID = out.ID
	}
	out.Name = strings.TrimSpace(out.Name)
	out.ToolID = strings.TrimSpace(out.ToolID)
	out.Command = strings.TrimSpace(out.Command)
	out.SettingsPageID = strings.TrimSpace(out.SettingsPageID)
	out.Languages = cleanStrings(out.Languages)
	out.FallbackToolIDs = cleanStrings(out.FallbackToolIDs)
	if len(out.Args) > 0 {
		out.Args = slices.Clone(out.Args)
	}
	return out
}

// MatchesLanguage reports whether this adapter handles languageID (case-insensitive).
func (s AdapterSpec) MatchesLanguage(languageID string) bool {
	languageID = strings.TrimSpace(languageID)
	if languageID == "" {
		return false
	}
	for _, lang := range s.Languages {
		if strings.EqualFold(lang, languageID) {
			return true
		}
	}
	return false
}

// MissingAdapterError reports that a debug adapter binary could not be located.
type MissingAdapterError struct {
	Spec        AdapterSpec
	BinaryNames []string
	Detail      string
}

func (e *MissingAdapterError) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("%s debug adapter not found: %s", e.Spec.Name, e.Detail)
	}
	if len(e.BinaryNames) > 0 {
		return fmt.Sprintf("%s debug adapter not found (expected %s)", e.Spec.Name, strings.Join(e.BinaryNames, " or "))
	}
	return fmt.Sprintf("%s debug adapter not found", e.Spec.Name)
}

func (e *MissingAdapterError) Unwrap() error {
	return ErrAdapterBinaryMissing
}

func cleanStrings(in []string) []string {
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func envSliceToMap(entries []string) map[string]string {
	env := make(map[string]string, len(entries))
	for _, pair := range entries {
		if key, value, ok := strings.Cut(pair, "="); ok && key != "" {
			env[key] = value
		}
	}
	return env
}
