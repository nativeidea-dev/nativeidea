package dap

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	godap "github.com/google/go-dap"
)

// Client is a language-neutral Debug Adapter Protocol (DAP) client supporting
// stdio, loopback TCP, and arbitrary net.Conn transports.
type Client struct {
	reader      io.ReadCloser
	writer      io.WriteCloser
	deadline    interface{ SetWriteDeadline(time.Time) error }
	stopAdapter func()
	localErr    error
	onClose     func()
	inbox       chan godap.EventMessage
	initialized chan struct{}
	initOnce    sync.Once
	done        chan struct{}
	closing     chan struct{}
	closeOnce   sync.Once
	mu          sync.Mutex
	write       sync.Mutex
	seq         int
	pending     map[int]chan godap.ResponseMessage
	caps        godap.Capabilities

	stderrMu  sync.Mutex
	stderrBuf strings.Builder

	breakpointMu sync.Mutex
	breakpoints  Breakpoints
	configured   map[string]configuredBreakpoints
	verification BreakpointVerification
	overridden   bool
	terminate    bool
}

// NewFailed returns a closed Client whose requests fail with err.
func NewFailed(err error) *Client {
	done := make(chan struct{})
	close(done)
	inbox := make(chan godap.EventMessage)
	close(inbox)
	initialized := make(chan struct{})
	close(initialized)
	return &Client{
		localErr:    err,
		inbox:       inbox,
		initialized: initialized,
		done:        done,
		closing:     make(chan struct{}),
		pending:     make(map[int]chan godap.ResponseMessage),
		configured:  make(map[string]configuredBreakpoints),
		terminate:   true,
	}
}

// NewWithConn creates a DAP client over an established stream connection.
func NewWithConn(owner context.Context, conn net.Conn, terminateOnClose bool) *Client {
	c := NewTransport(owner, conn, conn, conn, nil, nil)
	c.terminate = terminateOnClose
	return c
}

// NewStdio creates a DAP client speaking over arbitrary read/write streams.
func NewStdio(owner context.Context, r io.ReadCloser, w io.WriteCloser, onClose func()) *Client {
	return NewTransport(owner, r, w, nil, nil, onClose)
}

// NewTransport creates a DAP client over custom reader/writer streams with optional
// write-deadline support, adapter stopper, and close callback.
func NewTransport(
	owner context.Context,
	r io.ReadCloser,
	w io.WriteCloser,
	deadline interface{ SetWriteDeadline(time.Time) error },
	stopAdapter func(),
	onClose func(),
) *Client {
	if owner == nil {
		owner = context.Background()
	}
	c := &Client{
		reader:      r,
		writer:      w,
		deadline:    deadline,
		stopAdapter: stopAdapter,
		onClose:     onClose,
		inbox:       make(chan godap.EventMessage, 256),
		initialized: make(chan struct{}),
		done:        make(chan struct{}),
		closing:     make(chan struct{}),
		pending:     make(map[int]chan godap.ResponseMessage),
		configured:  make(map[string]configuredBreakpoints),
		terminate:   true,
	}
	go c.read()
	go func() {
		select {
		case <-owner.Done():
			c.Close()
		case <-c.done:
			c.stopTransport()
		}
	}()
	return c
}

// ConnectTCP opens a DAP connection to a TCP DAP server (loopback or remote).
func ConnectTCP(owner context.Context, address string) (*Client, error) {
	if owner == nil {
		owner = context.Background()
	}
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(owner, "tcp", address)
	if err != nil {
		return nil, err
	}
	return NewTransport(owner, conn, conn, conn, nil, nil), nil
}

// StartProcess launches an external DAP adapter subprocess speaking DAP over stdio,
// capturing stderr and guaranteeing cross-platform process-tree teardown on Close or cancel.
func StartProcess(owner context.Context, cmd *exec.Cmd, grace time.Duration) (*Client, error) {
	if owner == nil {
		owner = context.Background()
	}
	if cmd == nil {
		return nil, errors.New("nil debug adapter command")
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	configureAdapterProcessGroup(cmd)
	cmd.WaitDelay = 2 * time.Second
	if grace > 0 {
		cmd.WaitDelay += grace
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	waitDone := make(chan struct{})
	var waitOnce sync.Once
	finishWait := func() {
		waitOnce.Do(func() {
			_ = cmd.Wait()
			close(waitDone)
		})
	}
	var client *Client
	client = NewStdio(owner, stdout, stdin, func() {
		t1 := time.NewTimer(300 * time.Millisecond)
		var stopKill func()
		select {
		case <-waitDone:
			t1.Stop()
			return
		case <-t1.C:
			stopKill = terminateAdapterProcessGroup(cmd, grace)
		}
		defer stopKill()
		t2 := time.NewTimer(2 * time.Second)
		select {
		case <-waitDone:
			t2.Stop()
		case <-t2.C:
		}
	})
	go func() {
		buf := make([]byte, 4096)
		for {
			n, readErr := stderr.Read(buf)
			if n > 0 {
				client.appendStderr(string(buf[:n]))
			}
			if readErr != nil {
				break
			}
		}
		finishWait()
	}()
	return client, nil
}

// StartTCPProcess launches an external DAP adapter subprocess that listens on
// loopback TCP address, dials it with retries until ready, and guarantees
// process-tree teardown when the client closes.
func StartTCPProcess(owner context.Context, cmd *exec.Cmd, address string, startupTimeout, grace time.Duration) (*Client, error) {
	if owner == nil {
		owner = context.Background()
	}
	if cmd == nil {
		return nil, errors.New("nil debug adapter command")
	}
	if startupTimeout <= 0 {
		startupTimeout = 5 * time.Second
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	configureAdapterProcessGroup(cmd)
	cmd.WaitDelay = 2 * time.Second
	if grace > 0 {
		cmd.WaitDelay += grace
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	var stderrMu sync.Mutex
	var stderrBuf strings.Builder
	waitDone := make(chan struct{})
	var waitOnce sync.Once
	finishWait := func() {
		waitOnce.Do(func() {
			_ = cmd.Wait()
			close(waitDone)
		})
	}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, readErr := stderr.Read(buf)
			if n > 0 {
				stderrMu.Lock()
				if stderrBuf.Len() < 16<<10 {
					stderrBuf.Write(buf[:n])
				}
				stderrMu.Unlock()
			}
			if readErr != nil {
				break
			}
		}
		finishWait()
	}()

	deadline := time.Now().Add(startupTimeout)
	var conn net.Conn
	var dialErr error
	for time.Now().Before(deadline) {
		select {
		case <-owner.Done():
			stopKill := terminateAdapterProcessGroup(cmd, grace)
			go func() {
				<-waitDone
				stopKill()
			}()
			return nil, owner.Err()
		case <-waitDone:
			stderrMu.Lock()
			msg := strings.TrimSpace(stderrBuf.String())
			stderrMu.Unlock()
			if msg != "" {
				return nil, fmt.Errorf("debug adapter exited before listening on %s: %s", address, msg)
			}
			return nil, fmt.Errorf("debug adapter exited before listening on %s", address)
		default:
		}
		conn, dialErr = (&net.Dialer{Timeout: 250 * time.Millisecond}).DialContext(owner, "tcp", address)
		if dialErr == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if conn == nil {
		stopKill := terminateAdapterProcessGroup(cmd, grace)
		go func() {
			<-waitDone
			stopKill()
		}()
		if dialErr != nil {
			return nil, dialErr
		}
		return nil, fmt.Errorf("timed out waiting for debug adapter on %s", address)
	}

	client := NewTransport(owner, conn, conn, conn, nil, func() {
		t1 := time.NewTimer(300 * time.Millisecond)
		var stopKill func()
		select {
		case <-waitDone:
			t1.Stop()
			return
		case <-t1.C:
			stopKill = terminateAdapterProcessGroup(cmd, grace)
		}
		defer stopKill()
		t2 := time.NewTimer(2 * time.Second)
		select {
		case <-waitDone:
			t2.Stop()
		case <-t2.C:
		}
	})
	stderrMu.Lock()
	if stderrBuf.Len() > 0 {
		client.appendStderr(stderrBuf.String())
	}
	stderrMu.Unlock()
	return client, nil
}

// Events returns the channel of incoming DAP events.
func (c *Client) Events() <-chan godap.EventMessage { return c.inbox }

// Done is closed when the underlying DAP transport terminates.
func (c *Client) Done() <-chan struct{} { return c.done }

// Initialized is closed when the adapter emits the DAP `initialized` event.
func (c *Client) Initialized() <-chan struct{} { return c.initialized }

// Capabilities returns the adapter capabilities returned by `initialize`.
func (c *Client) Capabilities() godap.Capabilities {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.caps
}

// SetTerminateOnClose controls the `terminateDebuggee` flag sent in `disconnect`.
func (c *Client) SetTerminateOnClose(terminate bool) {
	c.mu.Lock()
	c.terminate = terminate
	c.mu.Unlock()
}

func (c *Client) read() {
	defer close(c.done)
	defer close(c.inbox)
	reader := bufio.NewReader(c.reader)
	for {
		msg, err := godap.ReadProtocolMessage(reader)
		if err != nil {
			return
		}
		switch value := msg.(type) {
		case godap.ResponseMessage:
			c.mu.Lock()
			pending := c.pending[value.GetResponse().RequestSeq]
			c.mu.Unlock()
			if pending != nil {
				pending <- value
			}
		case godap.RequestMessage:
			go c.replyReverseRequest(value)
		case godap.EventMessage:
			if _, ok := value.(*godap.InitializedEvent); ok {
				c.initOnce.Do(func() { close(c.initialized) })
			}
			select {
			case c.inbox <- value:
			case <-c.closing:
				return
			}
		}
	}
}

func (c *Client) replyReverseRequest(req godap.RequestMessage) {
	baseReq := req.GetRequest()
	c.write.Lock()
	defer c.write.Unlock()
	c.mu.Lock()
	c.seq++
	seq := c.seq
	c.mu.Unlock()
	resp := &godap.Response{
		ProtocolMessage: godap.ProtocolMessage{Seq: seq, Type: "response"},
		RequestSeq:      baseReq.Seq,
		Success:         true,
		Command:         baseReq.Command,
	}
	_ = godap.WriteProtocolMessage(c.writer, resp)
}

// Request sends a raw DAP request and waits for its matching response.
func (c *Client) Request(ctx context.Context, method string, value godap.RequestMessage) (godap.ResponseMessage, error) {
	if c.localErr != nil {
		return nil, c.localErr
	}
	c.write.Lock()
	if err := ctx.Err(); err != nil {
		c.write.Unlock()
		return nil, err
	}
	c.mu.Lock()
	c.seq++
	seq := c.seq
	reply := make(chan godap.ResponseMessage, 1)
	c.pending[seq] = reply
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, seq)
		c.mu.Unlock()
	}()
	*value.GetRequest() = godap.Request{ProtocolMessage: godap.ProtocolMessage{Seq: seq, Type: "request"}, Command: method}
	if c.deadline != nil {
		if deadline, ok := ctx.Deadline(); ok {
			_ = c.deadline.SetWriteDeadline(deadline)
		}
	}
	err := godap.WriteProtocolMessage(c.writer, value)
	if c.deadline != nil {
		_ = c.deadline.SetWriteDeadline(time.Time{})
	}
	c.write.Unlock()
	if err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.done:
		return nil, net.ErrClosed
	case answer := <-reply:
		if failure, ok := answer.(*godap.ErrorResponse); ok && failure.Body.Error != nil {
			return nil, errors.New(failure.Body.Error.Format)
		}
		if !answer.GetResponse().Success {
			return nil, fmt.Errorf("%s: %s", method, answer.GetResponse().Message)
		}
		return answer, nil
	}
}

// Initialize sends the DAP `initialize` request and records the adapter capabilities.
func (c *Client) Initialize(ctx context.Context, adapterID string) (godap.Capabilities, error) {
	resp, err := c.Request(ctx, "initialize", &godap.InitializeRequest{
		Arguments: godap.InitializeRequestArguments{
			AdapterID:             adapterID,
			PathFormat:            "path",
			LinesStartAt1:         true,
			ColumnsStartAt1:       true,
			SupportsVariableType:  true,
			SupportsMemoryReferences: true,
			SupportsMemoryEvent:   true,
		},
	})
	if err != nil {
		return godap.Capabilities{}, err
	}
	if initResp, ok := resp.(*godap.InitializeResponse); ok {
		c.mu.Lock()
		c.caps = initResp.Body
		c.mu.Unlock()
		return initResp.Body, nil
	}
	return godap.Capabilities{}, nil
}

// StartSession runs the DAP handshake (initialize -> launch/attach <-> initialized ->
// setBreakpoints -> configurationDone). It handles both synchronous adapters (where
// launch/attach responds immediately) and asynchronous adapters (like debugpy, codelldb,
// netcoredbg, dart, where launch/attach responds only after configurationDone).
func (c *Client) StartSession(
	ctx context.Context,
	adapterID string,
	requestType string,
	arguments map[string]any,
	breakpoints Breakpoints,
) error {
	if _, err := c.Initialize(ctx, adapterID); err != nil {
		return err
	}
	data, err := json.Marshal(arguments)
	if err != nil {
		return err
	}
	method := "launch"
	var req godap.RequestMessage = &godap.LaunchRequest{Arguments: data}
	terminate := true
	if strings.EqualFold(strings.TrimSpace(requestType), "attach") {
		method = "attach"
		req = &godap.AttachRequest{Arguments: data}
		terminate = false
	}
	c.SetTerminateOnClose(terminate)
	return c.completeHandshake(ctx, method, req, breakpoints)
}

// LaunchDAP runs initialize -> launch -> setBreakpoints -> configurationDone.
func (c *Client) LaunchDAP(ctx context.Context, adapterID string, arguments map[string]any, breakpoints Breakpoints) error {
	return c.StartSession(ctx, adapterID, "launch", arguments, breakpoints)
}

// AttachDAP runs initialize -> attach -> setBreakpoints -> configurationDone.
func (c *Client) AttachDAP(ctx context.Context, adapterID string, arguments map[string]any, breakpoints Breakpoints) error {
	return c.StartSession(ctx, adapterID, "attach", arguments, breakpoints)
}

func (c *Client) completeHandshake(ctx context.Context, method string, req godap.RequestMessage, breakpoints Breakpoints) error {
	doneCh := make(chan error, 1)
	go func() {
		_, reqErr := c.Request(ctx, method, req)
		doneCh <- reqErr
	}()

	var reqErr error
	reqCompleted := false

	select {
	case <-c.initialized:
	case reqErr = <-doneCh:
		reqCompleted = true
		if reqErr != nil {
			return reqErr
		}
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return io.EOF
	}

	if err := c.UpdateBreakpoints(ctx, breakpoints); err != nil {
		return err
	}
	if _, err := c.Request(ctx, "configurationDone", &godap.ConfigurationDoneRequest{}); err != nil {
		return err
	}
	if !reqCompleted {
		select {
		case reqErr = <-doneCh:
			if reqErr != nil {
				return reqErr
			}
		case <-ctx.Done():
			return ctx.Err()
		case <-c.done:
			return io.EOF
		}
	}
	return nil
}

// Frames returns the top stack frames for thread.
func (c *Client) Frames(ctx context.Context, thread int) ([]godap.StackFrame, error) {
	result, err := c.Request(ctx, "stackTrace", &godap.StackTraceRequest{Arguments: godap.StackTraceArguments{ThreadId: thread, Levels: 30}})
	if err != nil {
		return nil, err
	}
	return result.(*godap.StackTraceResponse).Body.StackFrames, nil
}

// Threads returns the active threads reported by the debug adapter.
func (c *Client) Threads(ctx context.Context) ([]godap.Thread, error) {
	result, err := c.Request(ctx, "threads", &godap.ThreadsRequest{})
	if err != nil {
		return nil, err
	}
	return result.(*godap.ThreadsResponse).Body.Threads, nil
}

// Scopes returns the variable scopes for a stack frame.
func (c *Client) Scopes(ctx context.Context, frame int) ([]godap.Scope, error) {
	result, err := c.Request(ctx, "scopes", &godap.ScopesRequest{Arguments: godap.ScopesArguments{FrameId: frame}})
	if err != nil {
		return nil, err
	}
	return result.(*godap.ScopesResponse).Body.Scopes, nil
}

// Variables fetches non-expensive local variables across all scopes in frame.
func (c *Client) Variables(ctx context.Context, frame int) ([]godap.Variable, error) {
	scopes, err := c.Scopes(ctx, frame)
	if err != nil {
		return nil, err
	}
	var vars []godap.Variable
	for _, scope := range scopes {
		if scope.Expensive {
			continue
		}
		children, err := c.Children(ctx, scope.VariablesReference)
		if err != nil {
			return nil, err
		}
		vars = append(vars, children...)
	}
	return vars, nil
}

// Children returns nested variables for a variable container reference.
func (c *Client) Children(ctx context.Context, reference int) ([]godap.Variable, error) {
	result, err := c.Request(ctx, "variables", &godap.VariablesRequest{Arguments: godap.VariablesArguments{
		VariablesReference: reference, Count: 80,
	}})
	if err != nil {
		return nil, err
	}
	return result.(*godap.VariablesResponse).Body.Variables, nil
}

// Evaluate evaluates expression in frame within evalContext ("watch", "hover", "repl", etc.).
func (c *Client) Evaluate(ctx context.Context, frame int, expression string, evalContext string) (godap.EvaluateResponseBody, error) {
	result, err := c.Request(ctx, "evaluate", &godap.EvaluateRequest{Arguments: godap.EvaluateArguments{
		FrameId: frame, Expression: expression, Context: evalContext,
	}})
	if err != nil {
		return godap.EvaluateResponseBody{}, err
	}
	return result.(*godap.EvaluateResponse).Body, nil
}

// Continue resumes execution of thread.
func (c *Client) Continue(ctx context.Context, thread int) error {
	return c.advance(ctx, "continue", thread, "")
}

// Next steps over the current line on thread.
func (c *Client) Next(ctx context.Context, thread int) error {
	return c.advance(ctx, "next", thread, "")
}

// NextWithGranularity steps over on thread using the given DAP SteppingGranularity
// (e.g. "instruction", "statement", "line").
func (c *Client) NextWithGranularity(ctx context.Context, thread int, granularity string) error {
	return c.advance(ctx, "next", thread, granularity)
}

// StepIn steps into the current call on thread.
func (c *Client) StepIn(ctx context.Context, thread int) error {
	return c.advance(ctx, "stepIn", thread, "")
}

// StepInWithGranularity steps into on thread using the given DAP SteppingGranularity.
func (c *Client) StepInWithGranularity(ctx context.Context, thread int, granularity string) error {
	return c.advance(ctx, "stepIn", thread, granularity)
}

// StepOut steps out of the current frame on thread.
func (c *Client) StepOut(ctx context.Context, thread int) error {
	return c.advance(ctx, "stepOut", thread, "")
}

// StepOutWithGranularity steps out on thread using the given DAP SteppingGranularity.
func (c *Client) StepOutWithGranularity(ctx context.Context, thread int, granularity string) error {
	return c.advance(ctx, "stepOut", thread, granularity)
}

// ReadMemory issues a DAP `readMemory` request and returns decoded bytes plus
// formatted 16-byte hex + ASCII rows for the Memory View.
func (c *Client) ReadMemory(ctx context.Context, memoryReference string, offset, count int) (MemoryDump, error) {
	memoryReference = strings.TrimSpace(memoryReference)
	if memoryReference == "" {
		return MemoryDump{}, errors.New("memory reference is required")
	}
	if count <= 0 {
		count = 256
	}
	result, err := c.Request(ctx, "readMemory", &godap.ReadMemoryRequest{
		Arguments: godap.ReadMemoryArguments{
			MemoryReference: memoryReference,
			Offset:          offset,
			Count:           count,
		},
	})
	if err != nil {
		return MemoryDump{}, err
	}
	resp := result.(*godap.ReadMemoryResponse)
	var raw []byte
	if resp.Body.Data != "" {
		decoded, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(resp.Body.Data))
		if decErr != nil {
			return MemoryDump{}, fmt.Errorf("decode readMemory data: %w", decErr)
		}
		raw = decoded
	}
	addr := strings.TrimSpace(resp.Body.Address)
	if addr == "" {
		addr = memoryReference
	}
	return MemoryDump{
		Address:         addr,
		UnreadableBytes: resp.Body.UnreadableBytes,
		Data:            raw,
		Rows:            FormatMemoryRows(addr, raw, 16),
	}, nil
}

// Disassemble issues a DAP `disassemble` request and returns machine instructions
// around memoryReference for the Disassembly View.
func (c *Client) Disassemble(ctx context.Context, memoryReference string, offset, instructionOffset, instructionCount int, resolveSymbols bool) ([]godap.DisassembledInstruction, error) {
	memoryReference = strings.TrimSpace(memoryReference)
	if memoryReference == "" {
		return nil, errors.New("memory reference is required")
	}
	if instructionCount <= 0 {
		instructionCount = 64
	}
	result, err := c.Request(ctx, "disassemble", &godap.DisassembleRequest{
		Arguments: godap.DisassembleArguments{
			MemoryReference:   memoryReference,
			Offset:            offset,
			InstructionOffset: instructionOffset,
			InstructionCount:  instructionCount,
			ResolveSymbols:    resolveSymbols,
		},
	})
	if err != nil {
		return nil, err
	}
	return result.(*godap.DisassembleResponse).Body.Instructions, nil
}

// FormatMemoryRows formats raw bytes starting at baseAddress into hex + ASCII dump rows.
func FormatMemoryRows(baseAddress string, data []byte, bytesPerRow int) []MemoryRow {
	if bytesPerRow <= 0 {
		bytesPerRow = 16
	}
	if len(data) == 0 {
		return nil
	}
	base, hasBase := parseHexAddress(baseAddress)
	rows := make([]MemoryRow, 0, (len(data)+bytesPerRow-1)/bytesPerRow)
	for off := 0; off < len(data); off += bytesPerRow {
		end := min(off+bytesPerRow, len(data))
		chunk := data[off:end]
		addrStr := fmt.Sprintf("+0x%04x", off)
		if hasBase {
			addrStr = fmt.Sprintf("0x%016x", base+uint64(off))
		}
		var hexBuf strings.Builder
		var asciiBuf strings.Builder
		for i := 0; i < bytesPerRow; i++ {
			if i > 0 {
				hexBuf.WriteByte(' ')
			}
			if i == bytesPerRow/2 {
				hexBuf.WriteByte(' ')
			}
			if i < len(chunk) {
				b := chunk[i]
				fmt.Fprintf(&hexBuf, "%02x", b)
				if b >= 0x20 && b <= 0x7e {
					asciiBuf.WriteByte(b)
				} else {
					asciiBuf.WriteByte('.')
				}
			} else {
				hexBuf.WriteString("  ")
				asciiBuf.WriteByte(' ')
			}
		}
		rows = append(rows, MemoryRow{
			Address: addrStr,
			Hex:     hexBuf.String(),
			ASCII:   asciiBuf.String(),
		})
	}
	return rows
}

func parseHexAddress(s string) (uint64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		v, err := strconv.ParseUint(s[2:], 16, 64)
		return v, err == nil
	}
	v, err := strconv.ParseUint(s, 10, 64)
	return v, err == nil
}

func (c *Client) advance(ctx context.Context, method string, thread int, granularity string) error {
	gran := godap.SteppingGranularity(strings.TrimSpace(granularity))
	var msg godap.RequestMessage
	switch method {
	case "pause":
		msg = &godap.PauseRequest{Arguments: godap.PauseArguments{ThreadId: thread}}
	case "next":
		msg = &godap.NextRequest{Arguments: godap.NextArguments{ThreadId: thread, Granularity: gran}}
	case "stepIn":
		msg = &godap.StepInRequest{Arguments: godap.StepInArguments{ThreadId: thread, Granularity: gran}}
	case "stepOut":
		msg = &godap.StepOutRequest{Arguments: godap.StepOutArguments{ThreadId: thread, Granularity: gran}}
	case "continue":
		msg = &godap.ContinueRequest{Arguments: godap.ContinueArguments{ThreadId: thread}}
	default:
		return errors.New("unknown debug command")
	}
	_, err := c.Request(ctx, method, msg)
	return err
}

// Terminate sends a DAP `terminate` request to gracefully stop the debuggee.
func (c *Client) Terminate(ctx context.Context) error {
	_, err := c.Request(ctx, "terminate", &godap.TerminateRequest{})
	return err
}

// Disconnect sends a DAP `disconnect` request.
func (c *Client) Disconnect(ctx context.Context, terminateDebuggee bool) error {
	_, err := c.Request(ctx, "disconnect", &godap.DisconnectRequest{
		Arguments: &godap.DisconnectArguments{TerminateDebuggee: terminateDebuggee},
	})
	return err
}

func (c *Client) stopTransport() {
	c.closeOnce.Do(func() {
		close(c.closing)
		if c.writer != nil {
			_ = c.writer.Close()
		}
		if c.reader != nil && any(c.reader) != any(c.writer) {
			_ = c.reader.Close()
		}
		if c.stopAdapter != nil {
			c.stopAdapter()
		}
		if c.onClose != nil {
			c.onClose()
		}
	})
}

// Stderr returns any stderr text captured from a subprocess DAP adapter.
func (c *Client) Stderr() string {
	c.stderrMu.Lock()
	defer c.stderrMu.Unlock()
	return strings.TrimSpace(c.stderrBuf.String())
}

func (c *Client) appendStderr(chunk string) {
	c.stderrMu.Lock()
	defer c.stderrMu.Unlock()
	const maxStderr = 16 << 10
	if c.stderrBuf.Len() >= maxStderr {
		return
	}
	if len(chunk) > maxStderr-c.stderrBuf.Len() {
		chunk = chunk[:maxStderr-c.stderrBuf.Len()]
	}
	c.stderrBuf.WriteString(chunk)
}

// Close disconnects cleanly from the adapter and tears down the transport/process tree.
func (c *Client) Close() {
	c.mu.Lock()
	terminate := c.terminate
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	_ = c.Disconnect(ctx, terminate)
	c.stopTransport()
}
