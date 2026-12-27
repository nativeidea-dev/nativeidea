package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

const maxRPCMessageBytes = 64 << 20 // 64 MiB safety cap

// RPCError represents a JSON-RPC 2.0 error object.
type RPCError struct {
	Code    int64           `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("jsonrpc2 error %d: %s", e.Code, e.Message)
}

const (
	CodeMethodNotFound   = -32601
	CodeRequestCancelled = -32800
	CodeContentModified  = -32801
)

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RequestHandler handles incoming server-to-client requests and notifications.
// For notifications (hasID == false), the returned result and error are ignored.
type RequestHandler func(ctx context.Context, method string, params json.RawMessage, hasID bool) (any, error)

// Conn is a JSON-RPC 2.0 Content-Length framed transport over any io.ReadWriteCloser
// (local stdio pipes or remote streams such as nativeidea-server).
type Conn struct {
	stream  io.ReadWriteCloser
	reader  *bufio.Reader
	handler RequestHandler

	writeMu      sync.Mutex
	shutdownSent bool
	beforeWrite  func(method string, isReply bool) error
	nextID       atomic.Int64

	pendingMu sync.Mutex
	pending   map[int64]chan rpcResponse

	closed     chan struct{}
	closedFlag atomic.Bool
	closeOnce  sync.Once
	cancelRead context.CancelFunc
	readCtx    context.Context

	notifyMu    sync.Mutex
	notifyCond  *sync.Cond
	notifyQueue []rpcMessage
	notifyDone  bool
}

type rpcResponse struct {
	result json.RawMessage
	err    error
}

// NewConn starts reading JSON-RPC 2.0 Content-Length messages from stream.
func NewConn(stream io.ReadWriteCloser, handler RequestHandler) *Conn {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Conn{
		stream:     stream,
		reader:     bufio.NewReaderSize(stream, 32*1024),
		handler:    handler,
		pending:    make(map[int64]chan rpcResponse),
		closed:     make(chan struct{}),
		cancelRead: cancel,
		readCtx:    ctx,
	}
	c.notifyCond = sync.NewCond(&c.notifyMu)
	go c.notifyLoop()
	go c.readLoop()
	return c
}

// SetBeforeWrite registers a final authorization callback invoked INSIDE
// writeMu right before the first byte of every non-shutdown/non-exit frame is
// written to the underlying stream (P1-B).
func (c *Conn) SetBeforeWrite(fn func(method string, isReply bool) error) {
	c.writeMu.Lock()
	c.beforeWrite = fn
	c.writeMu.Unlock()
}

// Done is closed when the underlying transport disconnects or closes.
func (c *Conn) Done() <-chan struct{} {
	return c.closed
}

// Close closes the underlying transport and wakes all pending callers.
// P1-02: NEVER acquire writeMu before closing c.stream so Close() immediately
// interrupts any goroutine blocked in Write()!
func (c *Conn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.closedFlag.Store(true)
		c.cancelRead()
		err = c.stream.Close()
		close(c.closed)
		c.failAllPending(ErrServerStopped)
		c.stopNotifyLoop()
	})
	return err
}

// Notify sends a JSON-RPC 2.0 notification (no response expected).
func (c *Conn) Notify(ctx context.Context, method string, params any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		rawParams = b
	}
	return c.writeMessage(rpcMessage{
		JSONRPC: "2.0",
		Method:  method,
		Params:  rawParams,
	})
}

// Call sends a JSON-RPC 2.0 request and waits for the matching response.
// If ctx is cancelled while waiting, Call sends $/cancelRequest to the server.
func (c *Conn) Call(ctx context.Context, method string, params any, result any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id := c.nextID.Add(1)
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		rawParams = b
	}
	ch := make(chan rpcResponse, 1)
	c.pendingMu.Lock()
	select {
	case <-c.closed:
		c.pendingMu.Unlock()
		return ErrServerStopped
	default:
		c.pending[id] = ch
	}
	c.pendingMu.Unlock()

	rawID := json.RawMessage(strconv.FormatInt(id, 10))
	if err := c.writeMessage(rpcMessage{
		JSONRPC: "2.0",
		ID:      rawID,
		Method:  method,
		Params:  rawParams,
	}); err != nil {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return err
	}

	select {
	case resp := <-ch:
		if resp.err != nil {
			return resp.err
		}
		if result != nil && len(resp.result) > 0 && string(resp.result) != "null" {
			return json.Unmarshal(resp.result, result)
		}
		return nil
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		// Best-effort LSP request cancellation notification.
		_ = c.writeMessage(rpcMessage{
			JSONRPC: "2.0",
			Method:  "$/cancelRequest",
			Params:  json.RawMessage(fmt.Sprintf(`{"id":%d}`, id)),
		})
		return ctx.Err()
	case <-c.closed:
		return ErrServerStopped
	}
}

func (c *Conn) writeMessage(msg rpcMessage) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body))
	isReply := msg.Method == "" && len(msg.ID) > 0
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	// P1-02: Check independent atomic close flag inside writeMu so Close() never
	// needs to wait on writeMu while writes still reject closed connections cleanly.
	if c.closedFlag.Load() {
		return ErrServerStopped
	}
	// P1-B: Serialize shutdown and all outbound configuration/reply frames under
	// writeMu. Once shutdown has been emitted, allow ONLY "exit".
	if c.shutdownSent && msg.Method != "exit" {
		return ErrServerStopped
	}
	// P1-B: Final generation/client/trust authorization check INSIDE writeMu
	// right before writing the first byte of the frame!
	if c.beforeWrite != nil && msg.Method != "shutdown" && msg.Method != "exit" {
		if err := c.beforeWrite(msg.Method, isReply); err != nil {
			return err
		}
	}
	if msg.Method == "shutdown" {
		c.shutdownSent = true
	}
	if _, err := io.WriteString(c.stream, header); err != nil {
		return err
	}
	_, err = c.stream.Write(body)
	return err
}

func (c *Conn) readLoop() {
	defer func() {
		c.closeOnce.Do(func() {
			c.closedFlag.Store(true)
			c.cancelRead()
			_ = c.stream.Close()
			close(c.closed)
			c.failAllPending(ErrServerStopped)
			c.stopNotifyLoop()
		})
	}()
	for {
		body, err := readFramedMessage(c.reader)
		if err != nil {
			return
		}
		var msg rpcMessage
		if err := json.Unmarshal(body, &msg); err != nil {
			continue
		}
		if msg.Method != "" {
			hasID := len(msg.ID) > 0 && string(msg.ID) != "null"
			if hasID {
				go c.handleIncoming(msg, true)
			} else {
				c.enqueueNotification(msg)
			}
			continue
		}
		// Response to a pending Call.
		if len(msg.ID) == 0 {
			continue
		}
		id, err := strconv.ParseInt(strings.Trim(string(msg.ID), `"`), 10, 64)
		if err != nil {
			continue
		}
		c.pendingMu.Lock()
		ch, ok := c.pending[id]
		if ok {
			delete(c.pending, id)
		}
		c.pendingMu.Unlock()
		if ok {
			var respErr error
			if msg.Error != nil {
				respErr = msg.Error
			}
			ch <- rpcResponse{result: msg.Result, err: respErr}
		}
	}
}

func (c *Conn) enqueueNotification(msg rpcMessage) {
	c.notifyMu.Lock()
	if !c.notifyDone {
		c.notifyQueue = append(c.notifyQueue, msg)
		c.notifyCond.Signal()
	}
	c.notifyMu.Unlock()
}

func (c *Conn) stopNotifyLoop() {
	c.notifyMu.Lock()
	c.notifyDone = true
	c.notifyCond.Broadcast()
	c.notifyMu.Unlock()
}

func (c *Conn) notifyLoop() {
	for {
		c.notifyMu.Lock()
		for len(c.notifyQueue) == 0 && !c.notifyDone {
			c.notifyCond.Wait()
		}
		if len(c.notifyQueue) == 0 && c.notifyDone {
			c.notifyMu.Unlock()
			return
		}
		msg := c.notifyQueue[0]
		c.notifyQueue[0] = rpcMessage{}
		c.notifyQueue = c.notifyQueue[1:]
		if len(c.notifyQueue) == 0 {
			c.notifyQueue = nil
		}
		c.notifyMu.Unlock()
		c.handleIncoming(msg, false)
	}
}

func (c *Conn) handleIncoming(msg rpcMessage, hasID bool) {
	if c.handler == nil {
		if hasID {
			_ = c.writeMessage(rpcMessage{
				JSONRPC: "2.0",
				ID:      msg.ID,
				Error:   &RPCError{Code: CodeMethodNotFound, Message: msg.Method},
			})
		}
		return
	}
	res, err := c.handler(c.readCtx, msg.Method, msg.Params, hasID)
	if !hasID {
		return
	}
	// P1-2: When a handler aborts with ErrServerStopped (superseded or revoked
	// generation), drop the reply without writing any bytes onto the old client!
	if errors.Is(err, ErrServerStopped) {
		return
	}
	reply := rpcMessage{JSONRPC: "2.0", ID: msg.ID}
	if err != nil {
		var rpcErr *RPCError
		if errors.As(err, &rpcErr) {
			reply.Error = rpcErr
		} else {
			reply.Error = &RPCError{Code: -32603, Message: err.Error()}
		}
	} else {
		if res == nil {
			reply.Result = json.RawMessage("null")
		} else if b, mErr := json.Marshal(res); mErr == nil {
			reply.Result = b
		} else {
			reply.Error = &RPCError{Code: -32603, Message: mErr.Error()}
		}
	}
	_ = c.writeMessage(reply)
}

func (c *Conn) failAllPending(err error) {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	for id, ch := range c.pending {
		ch <- rpcResponse{err: err}
		delete(c.pending, id)
	}
}

func readFramedMessage(r *bufio.Reader) ([]byte, error) {
	contentLength := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if contentLength < 0 {
				continue
			}
			break
		}
		name, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(name), "Content-Length") {
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil || n < 0 || n > maxRPCMessageBytes {
				return nil, fmt.Errorf("invalid Content-Length %q", val)
			}
			contentLength = n
		}
	}
	body := make([]byte, contentLength)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}
