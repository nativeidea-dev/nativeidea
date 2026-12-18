// Package lsp provides a unified JSON-RPC 2.0 Language Server Protocol engine,
// declarative ServerSpec catalog, deterministic multi-LSP selection, and
// 3-mode capability-based routing across primary and auxiliary servers.
package lsp

import (
	"encoding/json"
	"errors"
)

var (
	ErrUntrustedProject = errors.New("language servers are disabled in untrusted projects")
	ErrStaleResult      = errors.New("language server result superseded by newer document version")
	ErrUnsupported      = errors.New("capability not supported by active language servers")
	ErrServerStopped    = errors.New("language server session is not running")
	ErrInvalidSpec      = errors.New("invalid language server specification")
)

// PositionEncoding is the negotiated LSP character offset encoding.
type PositionEncoding string

const (
	EncodingUTF8  PositionEncoding = "utf-8"
	EncodingUTF16 PositionEncoding = "utf-16"
)

// Capability names an LSP feature for capability masking and 3-mode routing.
type Capability string

const (
	// Mode 1: Fan-out & Merge
	CapDiagnostics   Capability = "diagnostics"
	CapCompletion    Capability = "completion"
	CapCodeAction    Capability = "codeAction"
	CapHover         Capability = "hover"
	CapInlayHints    Capability = "inlayHints"
	CapDocumentColor Capability = "documentColor"

	// Mode 2: Single Winner
	CapFormatting      Capability = "formatting"
	CapRangeFormatting Capability = "rangeFormatting"
	CapRename          Capability = "rename"
	CapPrepareRename   Capability = "prepareRename"
	CapDocumentSymbol  Capability = "documentSymbol"
	CapSemanticTokens  Capability = "semanticTokens"
	CapFoldingRange    Capability = "foldingRange"

	// Mode 3: Ordered Fallback
	CapDefinition     Capability = "definition"
	CapTypeDefinition Capability = "typeDefinition"
	CapImplementation Capability = "implementation"
	CapReferences     Capability = "references"
	CapSignatureHelp  Capability = "signatureHelp"
	CapCallHierarchy  Capability = "callHierarchy"
	CapTypeHierarchy  Capability = "typeHierarchy"
)

// AllCapabilities lists every routed LSP capability in UI display order.
var AllCapabilities = []Capability{
	CapDiagnostics,
	CapCompletion,
	CapCodeAction,
	CapHover,
	CapInlayHints,
	CapDocumentColor,
	CapFormatting,
	CapRangeFormatting,
	CapRename,
	CapPrepareRename,
	CapDocumentSymbol,
	CapSemanticTokens,
	CapFoldingRange,
	CapDefinition,
	CapTypeDefinition,
	CapImplementation,
	CapReferences,
	CapSignatureHelp,
	CapCallHierarchy,
	CapTypeHierarchy,
}

// RoutingMode describes how the multi-LSP router dispatches a capability.
type RoutingMode string

const (
	RouteFanOutMerge      RoutingMode = "fan-out-merge"
	RouteSingleWinner     RoutingMode = "single-winner"
	RouteOrderedFallback  RoutingMode = "ordered-fallback"
)

// RoutingModeFor returns the routing mode for a capability.
func RoutingModeFor(cap Capability) RoutingMode {
	switch cap {
	case CapDiagnostics, CapCompletion, CapCodeAction, CapHover, CapInlayHints, CapDocumentColor:
		return RouteFanOutMerge
	case CapFormatting, CapRangeFormatting, CapRename, CapPrepareRename, CapDocumentSymbol, CapSemanticTokens, CapFoldingRange:
		return RouteSingleWinner
	default:
		return RouteOrderedFallback
	}
}

type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

type Location struct {
	URI   string `json:"uri"`
	Range Range  `json:"range"`
}

type TextEdit struct {
	Range   Range  `json:"range"`
	NewText string `json:"newText"`
}

type VersionedTextDocumentIdentifier struct {
	URI     string `json:"uri"`
	Version *int   `json:"version,omitempty"`
}

type TextDocumentEdit struct {
	TextDocument VersionedTextDocumentIdentifier `json:"textDocument"`
	Edits        []TextEdit                      `json:"edits"`
}

type WorkspaceEdit struct {
	Changes         map[string][]TextEdit `json:"changes,omitempty"`
	DocumentChanges []TextDocumentEdit    `json:"documentChanges,omitempty"`
}

// AllChanges returns edits keyed by URI combining both Changes and DocumentChanges.
func (w *WorkspaceEdit) AllChanges() map[string][]TextEdit {
	if w == nil {
		return nil
	}
	out := make(map[string][]TextEdit, len(w.Changes)+len(w.DocumentChanges))
	for uri, edits := range w.Changes {
		out[uri] = append(out[uri], edits...)
	}
	for _, dc := range w.DocumentChanges {
		if dc.TextDocument.URI == "" || len(dc.Edits) == 0 {
			continue
		}
		out[dc.TextDocument.URI] = append(out[dc.TextDocument.URI], dc.Edits...)
	}
	return out
}

type ContentChangeEvent struct {
	Range *Range `json:"range,omitempty"`
	Text  string `json:"text"`
}

type Diagnostic struct {
	Range    Range           `json:"range"`
	Severity int             `json:"severity,omitempty"`
	Code     json.RawMessage `json:"code,omitempty"`
	Source   string          `json:"source,omitempty"`
	Message  string          `json:"message"`
	// ServerID tags which language server produced this diagnostic so multiple
	// servers never overwrite each other and Inspections filtering works cleanly.
	ServerID string `json:"serverId,omitempty"`
}

type PublishDiagnosticsParams struct {
	URI         string       `json:"uri"`
	Version     *int         `json:"version,omitempty"`
	Diagnostics []Diagnostic `json:"diagnostics"`
}

type CompletionItem struct {
	Label               string          `json:"label"`
	Kind                int             `json:"kind,omitempty"`
	Detail              string          `json:"detail,omitempty"`
	Documentation       json.RawMessage `json:"documentation,omitempty"`
	InsertText          string          `json:"insertText,omitempty"`
	InsertTextFormat    int             `json:"insertTextFormat,omitempty"`
	FilterText          string          `json:"filterText,omitempty"`
	SortText            string          `json:"sortText,omitempty"`
	TextEdit            *TextEdit       `json:"textEdit,omitempty"`
	AdditionalTextEdits []TextEdit      `json:"additionalTextEdits,omitempty"`
	ServerID            string          `json:"serverId,omitempty"`
}

// DocumentationText extracts plain or markdown text from a CompletionItem's Documentation field.
func (c CompletionItem) DocumentationText() string {
	if len(c.Documentation) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(c.Documentation, &s) == nil {
		return s
	}
	var mc MarkupContent
	if json.Unmarshal(c.Documentation, &mc) == nil {
		return mc.Value
	}
	return ""
}

type CompletionList struct {
	IsIncomplete bool             `json:"isIncomplete"`
	Items        []CompletionItem `json:"items"`
}

type CodeAction struct {
	Title       string         `json:"title"`
	Kind        string         `json:"kind,omitempty"`
	Diagnostics []Diagnostic   `json:"diagnostics,omitempty"`
	IsPreferred bool           `json:"isPreferred,omitempty"`
	Edit        *WorkspaceEdit `json:"edit,omitempty"`
	ServerID    string         `json:"serverId,omitempty"`
}

type MarkupContent struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

type Hover struct {
	Contents MarkupContent `json:"contents"`
	Range    *Range        `json:"range,omitempty"`
	ServerID string        `json:"serverId,omitempty"`
}

type InlayHint struct {
	Position     Position        `json:"position"`
	Label        json.RawMessage `json:"label"`
	Kind         int             `json:"kind,omitempty"`
	PaddingLeft  bool            `json:"paddingLeft,omitempty"`
	PaddingRight bool            `json:"paddingRight,omitempty"`
	ServerID     string          `json:"serverId,omitempty"`
}

// LabelText decodes the LSP InlayHint label (string or []InlayHintLabelPart) into plain text.
func (h InlayHint) LabelText() string {
	if len(h.Label) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(h.Label, &s) == nil {
		return s
	}
	var parts []struct {
		Value string `json:"value"`
	}
	if json.Unmarshal(h.Label, &parts) == nil {
		var b []byte
		for _, p := range parts {
			b = append(b, p.Value...)
		}
		return string(b)
	}
	return ""
}

type Color struct {
	Red   float64 `json:"red"`
	Green float64 `json:"green"`
	Blue  float64 `json:"blue"`
	Alpha float64 `json:"alpha"`
}

type ColorInformation struct {
	Range    Range  `json:"range"`
	Color    Color  `json:"color"`
	ServerID string `json:"serverId,omitempty"`
}

type DocumentSymbol struct {
	Name           string           `json:"name"`
	Detail         string           `json:"detail,omitempty"`
	Kind           int              `json:"kind"`
	Range          Range            `json:"range"`
	SelectionRange Range            `json:"selectionRange"`
	Children       []DocumentSymbol `json:"children,omitempty"`
}

type SemanticTokens struct {
	ResultID string   `json:"resultId,omitempty"`
	Data     []uint32 `json:"data"`
}

type FoldingRange struct {
	StartLine      int    `json:"startLine"`
	StartCharacter *int   `json:"startCharacter,omitempty"`
	EndLine        int    `json:"endLine"`
	EndCharacter   *int   `json:"endCharacter,omitempty"`
	Kind           string `json:"kind,omitempty"`
}

type PrepareRenameResult struct {
	Range       Range  `json:"range"`
	Placeholder string `json:"placeholder,omitempty"`
}

type SignatureInformation struct {
	Label         string          `json:"label"`
	Documentation json.RawMessage `json:"documentation,omitempty"`
}

type SignatureHelp struct {
	Signatures      []SignatureInformation `json:"signatures"`
	ActiveSignature int                    `json:"activeSignature,omitempty"`
	ActiveParameter int                    `json:"activeParameter,omitempty"`
}

type CallHierarchyItem struct {
	Name           string          `json:"name"`
	Kind           int             `json:"kind"`
	Detail         string          `json:"detail,omitempty"`
	URI            string          `json:"uri"`
	Range          Range           `json:"range"`
	SelectionRange Range           `json:"selectionRange"`
	Data           json.RawMessage `json:"data,omitempty"`
}

type CallHierarchyIncomingCall struct {
	From       CallHierarchyItem `json:"from"`
	FromRanges []Range           `json:"fromRanges"`
}

type CallHierarchyOutgoingCall struct {
	To         CallHierarchyItem `json:"to"`
	FromRanges []Range           `json:"fromRanges"`
}

type TypeHierarchyItem struct {
	Name           string          `json:"name"`
	Kind           int             `json:"kind"`
	Detail         string          `json:"detail,omitempty"`
	URI            string          `json:"uri"`
	Range          Range           `json:"range"`
	SelectionRange Range           `json:"selectionRange"`
	Data           json.RawMessage `json:"data,omitempty"`
}

type FormattingOptions struct {
	TabSize                int  `json:"tabSize"`
	InsertSpaces           bool `json:"insertSpaces"`
	TrimTrailingWhitespace bool `json:"trimTrailingWhitespace,omitempty"`
	InsertFinalNewline     bool `json:"insertFinalNewline,omitempty"`
}

// TextDocumentSyncKind follows LSP TextDocumentSyncKind.
const (
	SyncNone        = 0
	SyncFull        = 1
	SyncIncremental = 2
)

// ServerCapabilities holds parsed capabilities returned by initialize.
type ServerCapabilities struct {
	PositionEncoding PositionEncoding
	SyncKind         int
	SaveSupported    bool
	Supported        map[Capability]bool
}

// Supports reports whether the server advertised cap.
func (c ServerCapabilities) Supports(cap Capability) bool {
	if cap == CapDiagnostics {
		return true
	}
	return c.Supported[cap]
}
