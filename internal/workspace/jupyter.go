package workspace

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/websocket"
)

// JupyterNotebook represents a standard nbformat v4 (.ipynb) document.
type JupyterNotebook struct {
	Cells         []JupyterCell   `json:"cells"`
	Metadata      JupyterMetadata `json:"metadata"`
	NBFormat      int             `json:"nbformat"`
	NBFormatMinor int             `json:"nbformat_minor"`
}

// JupyterMetadata stores notebook-level kernelspec and language metadata.
type JupyterMetadata struct {
	KernelSpec   *JupyterKernelSpec   `json:"kernelspec,omitempty"`
	LanguageInfo *JupyterLanguageInfo `json:"language_info,omitempty"`
}

// JupyterKernelSpec identifies the Jupyter kernel associated with a notebook.
type JupyterKernelSpec struct {
	DisplayName string `json:"display_name"`
	Language    string `json:"language"`
	Name        string `json:"name"`
}

// JupyterLanguageInfo describes the notebook programming language.
type JupyterLanguageInfo struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// JupyterCell represents one code, markdown, or raw cell in an .ipynb notebook.
type JupyterCell struct {
	ID             string          `json:"id,omitempty"`
	CellType       string          `json:"cell_type"` // "code", "markdown", "raw"
	ExecutionCount *int            `json:"execution_count,omitempty"`
	Metadata       map[string]any  `json:"metadata"`
	Source         string          `json:"-"`
	Outputs        []JupyterOutput `json:"outputs,omitempty"`
}

// JupyterOutput represents one execution output entry on a code cell.
type JupyterOutput struct {
	OutputType     string            `json:"output_type"` // "stream", "execute_result", "display_data", "error"
	Name           string            `json:"name,omitempty"`
	Text           string            `json:"-"`
	Data           map[string]string `json:"-"`
	ExecutionCount *int              `json:"execution_count,omitempty"`
	EName          string            `json:"ename,omitempty"`
	EValue         string            `json:"evalue,omitempty"`
	Traceback      []string          `json:"traceback,omitempty"`
}

// JupyterVariable describes a live variable inspected from an active Jupyter kernel.
type JupyterVariable struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Shape string `json:"shape,omitempty"`
	Size  string `json:"size,omitempty"`
	Value string `json:"value"`
}

// JupyterServerConfig configures a local or remote Jupyter Server connection.
type JupyterServerConfig struct {
	URL   string `json:"url"`
	Token string `json:"token,omitempty"`
}

// JupyterKernelInfo describes a running kernel returned by GET /api/kernels.
type JupyterKernelInfo struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	ExecutionState string `json:"execution_state,omitempty"`
}

// JupyterWireMessage is a Jupyter messaging protocol v5.3 envelope (execute_request, debug_request, etc.).
type JupyterWireMessage struct {
	Channel      string             `json:"channel,omitempty"`
	Header       JupyterWireHeader  `json:"header"`
	ParentHeader *JupyterWireHeader `json:"parent_header,omitempty"`
	Metadata     map[string]any     `json:"metadata"`
	Content      map[string]any     `json:"content"`
}

// JupyterWireHeader holds standard Jupyter message header fields.
type JupyterWireHeader struct {
	MsgID    string `json:"msg_id"`
	Username string `json:"username"`
	Session  string `json:"session"`
	Date     string `json:"date"`
	MsgType  string `json:"msg_type"`
	Version  string `json:"version"`
}

func newJupyterID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func decodeJupyterStringOrLines(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var lines []string
	if err := json.Unmarshal(raw, &lines); err == nil {
		return strings.Join(lines, "")
	}
	return ""
}

func encodeJupyterLines(text string) []string {
	if text == "" {
		return []string{}
	}
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	parts := strings.Split(norm, "\n")
	out := make([]string, 0, len(parts))
	for i, part := range parts {
		if i < len(parts)-1 {
			out = append(out, part+"\n")
		} else if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// UnmarshalJSON parses a JupyterCell supporting both string and []string `source`.
func (c *JupyterCell) UnmarshalJSON(data []byte) error {
	var raw struct {
		ID             string          `json:"id"`
		CellType       string          `json:"cell_type"`
		ExecutionCount *int            `json:"execution_count"`
		Metadata       map[string]any  `json:"metadata"`
		Source         json.RawMessage `json:"source"`
		Outputs        []JupyterOutput `json:"outputs"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	c.ID = raw.ID
	if c.ID == "" {
		c.ID = "cell-" + newJupyterID()[:8]
	}
	c.CellType = raw.CellType
	if c.CellType == "" {
		c.CellType = "code"
	}
	c.ExecutionCount = raw.ExecutionCount
	c.Metadata = raw.Metadata
	if c.Metadata == nil {
		c.Metadata = map[string]any{}
	}
	c.Source = decodeJupyterStringOrLines(raw.Source)
	c.Outputs = raw.Outputs
	return nil
}

// MarshalJSON serializes a JupyterCell into standard nbformat v4.5 JSON.
func (c JupyterCell) MarshalJSON() ([]byte, error) {
	meta := c.Metadata
	if meta == nil {
		meta = map[string]any{}
	}
	cellType := c.CellType
	if cellType == "" {
		cellType = "code"
	}
	m := map[string]any{
		"cell_type": cellType,
		"metadata":  meta,
		"source":    encodeJupyterLines(c.Source),
	}
	if c.ID != "" {
		m["id"] = c.ID
	}
	if cellType == "code" {
		m["execution_count"] = c.ExecutionCount
		outputs := c.Outputs
		if outputs == nil {
			outputs = []JupyterOutput{}
		}
		m["outputs"] = outputs
	}
	return json.Marshal(m)
}

// UnmarshalJSON parses a JupyterOutput supporting string/[]string text and MIME bundles.
func (o *JupyterOutput) UnmarshalJSON(data []byte) error {
	var raw struct {
		OutputType     string                     `json:"output_type"`
		Name           string                     `json:"name"`
		Text           json.RawMessage            `json:"text"`
		Data           map[string]json.RawMessage `json:"data"`
		ExecutionCount *int                       `json:"execution_count"`
		EName          string                     `json:"ename"`
		EValue         string                     `json:"evalue"`
		Traceback      []string                   `json:"traceback"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	o.OutputType = raw.OutputType
	o.Name = raw.Name
	o.Text = decodeJupyterStringOrLines(raw.Text)
	o.ExecutionCount = raw.ExecutionCount
	o.EName = raw.EName
	o.EValue = raw.EValue
	o.Traceback = raw.Traceback
	if len(raw.Data) > 0 {
		o.Data = make(map[string]string, len(raw.Data))
		for mime, val := range raw.Data {
			o.Data[mime] = decodeJupyterStringOrLines(val)
		}
	}
	return nil
}

// MarshalJSON serializes a JupyterOutput into standard nbformat v4 JSON.
func (o JupyterOutput) MarshalJSON() ([]byte, error) {
	m := map[string]any{
		"output_type": o.OutputType,
	}
	if o.Name != "" {
		m["name"] = o.Name
	}
	if o.Text != "" {
		m["text"] = encodeJupyterLines(o.Text)
	}
	if len(o.Data) > 0 {
		dataMap := make(map[string]any, len(o.Data))
		for mime, val := range o.Data {
			if strings.HasPrefix(mime, "image/png") || strings.HasPrefix(mime, "image/jpeg") {
				dataMap[mime] = val
			} else {
				dataMap[mime] = encodeJupyterLines(val)
			}
		}
		m["data"] = dataMap
		m["metadata"] = map[string]any{}
	}
	if o.ExecutionCount != nil {
		m["execution_count"] = *o.ExecutionCount
	}
	if o.EName != "" {
		m["ename"] = o.EName
		m["evalue"] = o.EValue
		m["traceback"] = o.Traceback
	}
	return json.Marshal(m)
}

// ParseJupyterNotebook decodes an .ipynb JSON document into a JupyterNotebook.
func ParseJupyterNotebook(data []byte) (JupyterNotebook, error) {
	var nb JupyterNotebook
	if err := json.Unmarshal(data, &nb); err != nil {
		return JupyterNotebook{}, fmt.Errorf("parse ipynb: %w", err)
	}
	if nb.NBFormat == 0 {
		nb.NBFormat = 4
		nb.NBFormatMinor = 5
	}
	if nb.Metadata.KernelSpec == nil {
		nb.Metadata.KernelSpec = &JupyterKernelSpec{
			DisplayName: "Python 3",
			Language:    "python",
			Name:        "python3",
		}
	}
	if nb.Metadata.LanguageInfo == nil {
		nb.Metadata.LanguageInfo = &JupyterLanguageInfo{Name: "python"}
	}
	return nb, nil
}

// FormatJupyterNotebook serializes nb as formatted nbformat 4.5 JSON.
func FormatJupyterNotebook(nb JupyterNotebook) ([]byte, error) {
	if nb.NBFormat == 0 {
		nb.NBFormat = 4
		nb.NBFormatMinor = 5
	}
	if nb.Metadata.KernelSpec == nil {
		nb.Metadata.KernelSpec = &JupyterKernelSpec{
			DisplayName: "Python 3",
			Language:    "python",
			Name:        "python3",
		}
	}
	if nb.Metadata.LanguageInfo == nil {
		nb.Metadata.LanguageInfo = &JupyterLanguageInfo{Name: "python"}
	}
	if nb.Cells == nil {
		nb.Cells = []JupyterCell{}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(nb); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// NotebookToPythonScript converts a JupyterNotebook to a percent-format Python script using `# %%` cell markers.
func NotebookToPythonScript(nb JupyterNotebook) string {
	var sb strings.Builder
	for i, cell := range nb.Cells {
		if i > 0 {
			sb.WriteString("\n\n")
		}
		src := strings.ReplaceAll(cell.Source, "\r\n", "\n")
		src = strings.TrimRight(src, "\n")
		switch cell.CellType {
		case "markdown":
			sb.WriteString("# %% [markdown]\n")
			if src != "" {
				for _, line := range strings.Split(src, "\n") {
					if line == "" {
						sb.WriteString("#\n")
					} else {
						sb.WriteString("# " + line + "\n")
					}
				}
			}
		case "raw":
			sb.WriteString("# %% [raw]\n")
			if src != "" {
				for _, line := range strings.Split(src, "\n") {
					if line == "" {
						sb.WriteString("#\n")
					} else {
						sb.WriteString("# " + line + "\n")
					}
				}
			}
		default:
			sb.WriteString("# %%\n")
			if src != "" {
				sb.WriteString(src)
				sb.WriteString("\n")
			}
		}
	}
	return sb.String()
}

// PythonScriptToNotebook parses a Python script with `# %%` / `# %% [markdown]` / `# %% [raw]`
// cell markers into an nbformat 4.5 JupyterNotebook. Scripts without `# %%` become a single code cell.
func PythonScriptToNotebook(script string) JupyterNotebook {
	norm := strings.ReplaceAll(script, "\r\n", "\n")
	lines := strings.Split(norm, "\n")

	nb := JupyterNotebook{
		NBFormat:      4,
		NBFormatMinor: 5,
		Metadata: JupyterMetadata{
			KernelSpec:   &JupyterKernelSpec{DisplayName: "Python 3", Language: "python", Name: "python3"},
			LanguageInfo: &JupyterLanguageInfo{Name: "python"},
		},
	}

	hasMarker := false
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "# %%") {
			hasMarker = true
			break
		}
	}
	if !hasMarker {
		trimmed := strings.TrimRight(norm, "\n")
		if trimmed != "" {
			nb.Cells = append(nb.Cells, JupyterCell{
				ID:       "cell-1",
				CellType: "code",
				Metadata: map[string]any{},
				Source:   trimmed,
			})
		}
		return nb
	}

	curType := ""
	var curLines []string
	cellNum := 0

	flush := func() {
		if curType == "" {
			return
		}
		// Trim leading/trailing empty lines introduced as cell separators
		for len(curLines) > 0 && strings.TrimSpace(curLines[len(curLines)-1]) == "" {
			curLines = curLines[:len(curLines)-1]
		}
		var source string
		if curType == "markdown" || curType == "raw" {
			uncommented := make([]string, 0, len(curLines))
			for _, l := range curLines {
				switch {
				case strings.HasPrefix(l, "# "):
					uncommented = append(uncommented, l[2:])
				case l == "#":
					uncommented = append(uncommented, "")
				default:
					uncommented = append(uncommented, l)
				}
			}
			source = strings.Join(uncommented, "\n")
		} else {
			source = strings.Join(curLines, "\n")
		}
		cellNum++
		nb.Cells = append(nb.Cells, JupyterCell{
			ID:       fmt.Sprintf("cell-%d", cellNum),
			CellType: curType,
			Metadata: map[string]any{},
			Source:   source,
		})
		curLines = nil
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "# %%") {
			flush()
			rest := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trimmed, "# %%")))
			switch {
			case strings.HasPrefix(rest, "[markdown]"):
				curType = "markdown"
			case strings.HasPrefix(rest, "[raw]"):
				curType = "raw"
			default:
				curType = "code"
			}
			continue
		}
		if curType == "" {
			if trimmed == "" {
				continue
			}
			curType = "code"
		}
		curLines = append(curLines, line)
	}
	flush()
	return nb
}

// ExtractNotebookPlotFigures scans cell outputs for image/png and image/svg+xml display_data payloads.
func ExtractNotebookPlotFigures(nb JupyterNotebook, sourceName string) []PlotFigure {
	var figures []PlotFigure
	for idx, cell := range nb.Cells {
		for _, out := range cell.Outputs {
			if pngB64, ok := out.Data["image/png"]; ok && strings.TrimSpace(pngB64) != "" {
				if fig, err := DecodeBase64PlotFigure(pngB64, "png", fmt.Sprintf("Cell [%d] Plot", idx+1), sourceName); err == nil {
					figures = append(figures, fig)
				}
			} else if svgText, ok := out.Data["image/svg+xml"]; ok && strings.TrimSpace(svgText) != "" {
				figures = append(figures, NewPlotFigure(fmt.Sprintf("Cell [%d] Plot", idx+1), "svg", sourceName, []byte(svgText)))
			}
		}
	}
	return figures
}

// --- Jupyter Server Client & Kernel DAP Protocol ---

// JupyterClient connects to a local or remote Jupyter Server via REST + WebSocket channels.
type JupyterClient struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
	SessionID  string
}

// NewJupyterClient validates cfg and returns a ready JupyterClient.
func NewJupyterClient(cfg JupyterServerConfig) (*JupyterClient, error) {
	raw := strings.TrimSpace(cfg.URL)
	if raw == "" {
		return nil, errors.New("Jupyter server URL is required")
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("invalid Jupyter server URL: %q", raw)
	}
	// Support token passed via query string (?token=...) as well as explicit Token field.
	token := strings.TrimSpace(cfg.Token)
	if qToken := parsed.Query().Get("token"); qToken != "" && token == "" {
		token = qToken
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	base := strings.TrimRight(parsed.String(), "/")
	return &JupyterClient{
		BaseURL:    base,
		Token:      token,
		HTTPClient: &http.Client{Timeout: 15 * time.Second},
		SessionID:  newJupyterID(),
	}, nil
}

func (c *JupyterClient) newRequest(ctx context.Context, method, apiPath string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+apiPath, body)
	if err != nil {
		return nil, err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "token "+c.Token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

// CheckConnection verifies connectivity and authentication against GET /api/status or /api/kernels.
func (c *JupyterClient) CheckConnection(ctx context.Context) error {
	_, err := c.ListKernels(ctx)
	return err
}

// ListKernels fetches active kernels from GET /api/kernels.
func (c *JupyterClient) ListKernels(ctx context.Context) ([]JupyterKernelInfo, error) {
	req, err := c.newRequest(ctx, http.MethodGet, "/api/kernels", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("jupyter server returned HTTP %d", resp.StatusCode)
	}
	var kernels []JupyterKernelInfo
	if err := json.NewDecoder(resp.Body).Decode(&kernels); err != nil {
		return nil, err
	}
	return kernels, nil
}

// StartKernel starts a new kernel via POST /api/kernels.
func (c *JupyterClient) StartKernel(ctx context.Context, kernelName string) (JupyterKernelInfo, error) {
	if strings.TrimSpace(kernelName) == "" {
		kernelName = "python3"
	}
	payload, _ := json.Marshal(map[string]string{"name": kernelName})
	req, err := c.newRequest(ctx, http.MethodPost, "/api/kernels", bytes.NewReader(payload))
	if err != nil {
		return JupyterKernelInfo{}, err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return JupyterKernelInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return JupyterKernelInfo{}, fmt.Errorf("start kernel failed: HTTP %d", resp.StatusCode)
	}
	var info JupyterKernelInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return JupyterKernelInfo{}, err
	}
	return info, nil
}

// InterruptKernel interrupts a running kernel via POST /api/kernels/{id}/interrupt.
func (c *JupyterClient) InterruptKernel(ctx context.Context, kernelID string) error {
	req, err := c.newRequest(ctx, http.MethodPost, "/api/kernels/"+url.PathEscape(kernelID)+"/interrupt", nil)
	if err != nil {
		return err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("interrupt kernel failed: HTTP %d", resp.StatusCode)
	}
	return nil
}

// RestartKernel restarts a kernel via POST /api/kernels/{id}/restart.
func (c *JupyterClient) RestartKernel(ctx context.Context, kernelID string) error {
	req, err := c.newRequest(ctx, http.MethodPost, "/api/kernels/"+url.PathEscape(kernelID)+"/restart", nil)
	if err != nil {
		return err
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("restart kernel failed: HTTP %d", resp.StatusCode)
	}
	return nil
}

// BuildExecuteRequest constructs a Jupyter wire protocol execute_request message.
func (c *JupyterClient) BuildExecuteRequest(code string, silent bool) JupyterWireMessage {
	return JupyterWireMessage{
		Channel: "shell",
		Header: JupyterWireHeader{
			MsgID:    newJupyterID(),
			Username: "nativeidea",
			Session:  c.SessionID,
			Date:     time.Now().UTC().Format(time.RFC3339),
			MsgType:  "execute_request",
			Version:  "5.3",
		},
		Metadata: map[string]any{},
		Content: map[string]any{
			"code":             code,
			"silent":           silent,
			"store_history":    !silent,
			"user_expressions": map[string]any{},
			"allow_stdin":      false,
			"stop_on_error":    true,
		},
	}
}

// BuildDebugRequest constructs a Jupyter Kernel DAP `debug_request` envelope carrying a DAP command
// (e.g. "initialize", "dumpCell", "setBreakpoints", "configurationDone", "stackTrace", "variables", "continue", "next", "disconnect").
func (c *JupyterClient) BuildDebugRequest(seq int, command string, arguments map[string]any) JupyterWireMessage {
	content := map[string]any{
		"type":    "request",
		"seq":     seq,
		"command": command,
	}
	if arguments != nil {
		content["arguments"] = arguments
	}
	return JupyterWireMessage{
		Channel: "control",
		Header: JupyterWireHeader{
			MsgID:    newJupyterID(),
			Username: "nativeidea",
			Session:  c.SessionID,
			Date:     time.Now().UTC().Format(time.RFC3339),
			MsgType:  "debug_request",
			Version:  "5.3",
		},
		Metadata: map[string]any{},
		Content:  content,
	}
}

// ChannelWebSocketURL returns the ws:// or wss:// channel URL for kernelID.
func (c *JupyterClient) ChannelWebSocketURL(kernelID string) string {
	wsBase := strings.Replace(c.BaseURL, "https://", "wss://", 1)
	wsBase = strings.Replace(wsBase, "http://", "ws://", 1)
	u := wsBase + "/api/kernels/" + url.PathEscape(kernelID) + "/channels"
	if c.Token != "" {
		u += "?token=" + url.QueryEscape(c.Token)
	}
	return u
}

func (c *JupyterClient) dialKernelChannel(ctx context.Context, kernelID string) (*websocket.Conn, error) {
	wsURL := c.ChannelWebSocketURL(kernelID)
	cfg, err := websocket.NewConfig(wsURL, c.BaseURL)
	if err != nil {
		return nil, err
	}
	if c.Token != "" {
		cfg.Header.Set("Authorization", "token "+c.Token)
	}
	conn, err := websocket.DialConfig(cfg)
	if err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	return conn, nil
}

// ExecuteCell runs code on kernelID over the Jupyter WebSocket channel and collects outputs.
func (c *JupyterClient) ExecuteCell(ctx context.Context, kernelID, code string) ([]JupyterOutput, int, error) {
	conn, err := c.dialKernelChannel(ctx, kernelID)
	if err != nil {
		return nil, 0, err
	}
	defer conn.Close()

	req := c.BuildExecuteRequest(code, false)
	if err := websocket.JSON.Send(conn, req); err != nil {
		return nil, 0, err
	}

	var outputs []JupyterOutput
	execCount := 0
	for {
		if ctx.Err() != nil {
			return outputs, execCount, ctx.Err()
		}
		var msg JupyterWireMessage
		if err := websocket.JSON.Receive(conn, &msg); err != nil {
			return outputs, execCount, err
		}
		if msg.ParentHeader == nil || msg.ParentHeader.MsgID != req.Header.MsgID {
			continue
		}
		switch msg.Header.MsgType {
		case "stream":
			name, _ := msg.Content["name"].(string)
			text, _ := msg.Content["text"].(string)
			outputs = append(outputs, JupyterOutput{OutputType: "stream", Name: name, Text: text})
		case "display_data", "execute_result":
			dataMap := make(map[string]string)
			if rawData, ok := msg.Content["data"].(map[string]any); ok {
				for k, v := range rawData {
					if s, ok := v.(string); ok {
						dataMap[k] = s
					}
				}
			}
			var countPtr *int
			if ec, ok := msg.Content["execution_count"].(float64); ok && ec > 0 {
				v := int(ec)
				execCount = v
				countPtr = &v
			}
			outputs = append(outputs, JupyterOutput{
				OutputType:     msg.Header.MsgType,
				Data:           dataMap,
				ExecutionCount: countPtr,
			})
		case "error":
			ename, _ := msg.Content["ename"].(string)
			evalue, _ := msg.Content["evalue"].(string)
			var tb []string
			if rawTB, ok := msg.Content["traceback"].([]any); ok {
				for _, item := range rawTB {
					if s, ok := item.(string); ok {
						tb = append(tb, s)
					}
				}
			}
			outputs = append(outputs, JupyterOutput{
				OutputType: "error",
				EName:      ename,
				EValue:     evalue,
				Traceback:  tb,
			})
		case "execute_reply":
			if ec, ok := msg.Content["execution_count"].(float64); ok && ec > 0 {
				execCount = int(ec)
			}
			return outputs, execCount, nil
		}
	}
}

// SendDebugRequest sends one Jupyter Kernel DAP `debug_request` and awaits its matching `debug_reply`.
func (c *JupyterClient) SendDebugRequest(ctx context.Context, kernelID string, seq int, command string, arguments map[string]any) (map[string]any, error) {
	conn, err := c.dialKernelChannel(ctx, kernelID)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	req := c.BuildDebugRequest(seq, command, arguments)
	if err := websocket.JSON.Send(conn, req); err != nil {
		return nil, err
	}
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var msg JupyterWireMessage
		if err := websocket.JSON.Receive(conn, &msg); err != nil {
			return nil, err
		}
		if msg.ParentHeader == nil || msg.ParentHeader.MsgID != req.Header.MsgID {
			continue
		}
		if msg.Header.MsgType == "debug_reply" {
			if okVal, has := msg.Content["success"].(bool); has && !okVal {
				errMsg, _ := msg.Content["message"].(string)
				if errMsg == "" {
					errMsg = "kernel debug_request failed"
				}
				return msg.Content, errors.New(errMsg)
			}
			return msg.Content, nil
		}
	}
}

// JupyterInspectVariablesSnippet is executed silently on a kernel to collect user namespace variables.
const JupyterInspectVariablesSnippet = `import json as _ni_json
_ni_out = []
for _ni_k, _ni_v in list(globals().items()):
    if _ni_k.startswith("_") or _ni_k in ("In", "Out", "get_ipython", "exit", "quit", "open"):
        continue
    _ni_t = type(_ni_v).__name__
    if _ni_t in ("module", "function", "type", "builtin_function_or_method"):
        continue
    _ni_shape = ""
    if hasattr(_ni_v, "shape"):
        try:
            _ni_shape = str(getattr(_ni_v, "shape"))
        except Exception:
            pass
    _ni_size = ""
    if hasattr(_ni_v, "__len__"):
        try:
            _ni_size = str(len(_ni_v))
        except Exception:
            pass
    try:
        _ni_repr = repr(_ni_v)
    except Exception:
        _ni_repr = "<unrepresentable>"
    if len(_ni_repr) > 120:
        _ni_repr = _ni_repr[:117] + "..."
    _ni_out.append({"name": _ni_k, "type": _ni_t, "shape": _ni_shape, "size": _ni_size, "value": _ni_repr})
print("__NATIVEIDEA_VARS__:" + _ni_json.dumps(_ni_out))
`

// ParseJupyterVariablesOutput parses the __NATIVEIDEA_VARS__ JSON payload emitted by JupyterInspectVariablesSnippet.
func ParseJupyterVariablesOutput(text string) ([]JupyterVariable, error) {
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if payload, ok := strings.CutPrefix(strings.TrimSpace(line), "__NATIVEIDEA_VARS__:"); ok {
			var vars []JupyterVariable
			if err := json.Unmarshal([]byte(payload), &vars); err != nil {
				return nil, err
			}
			return vars, nil
		}
	}
	return nil, errors.New("no variable inspection payload found")
}

// InspectVariables runs the variable inspection snippet on kernelID and returns parsed variables.
func (c *JupyterClient) InspectVariables(ctx context.Context, kernelID string) ([]JupyterVariable, error) {
	outputs, _, err := c.ExecuteCell(ctx, kernelID, JupyterInspectVariablesSnippet)
	if err != nil {
		return nil, err
	}
	var sb strings.Builder
	for _, out := range outputs {
		if out.Text != "" {
			sb.WriteString(out.Text)
		}
	}
	return ParseJupyterVariablesOutput(sb.String())
}
