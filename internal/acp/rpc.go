package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
)

const rpcVersion = "2.0"

type rpcMessage struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type rpcRequest struct {
	Version string `json:"jsonrpc"`
	ID      uint64 `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcWrite struct {
	ctx     context.Context
	data    []byte
	done    chan struct{}
	until   <-chan struct{} // optional reply that makes this notification unnecessary
	claimed atomic.Bool     // claimed either by the writer or by cancellation before writing
}

type rpcResponse struct {
	ready chan struct{}
	reply rpcMessage // published by closing ready
}

func (c *Conn) trackRequest(method string, params any) (rpcRequest, *rpcResponse, func()) {
	response := &rpcResponse{ready: make(chan struct{})}
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.pending[id] = response
	c.mu.Unlock()
	forget := func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}
	return rpcRequest{Version: rpcVersion, ID: id, Method: method, Params: params}, response, forget
}

func (c *Conn) call(ctx context.Context, method string, params, result any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	msg, response, forget := c.trackRequest(method, params)
	defer forget()
	if err := c.send(ctx, msg); err != nil && !errors.Is(err, ErrClosed) {
		return err
	}
	reply, err := c.awaitResponse(ctx, response)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.decodeResponse(reply, result)
}

func (c *Conn) awaitResponse(ctx context.Context, response *rpcResponse) (rpcMessage, error) {
	select {
	case <-ctx.Done():
		return rpcMessage{}, ctx.Err()
	case <-response.ready:
		return response.reply, nil
	case <-c.done:
		// The reader may have buffered the last response immediately before EOF.
		select {
		case <-response.ready:
			return response.reply, nil
		default:
			if err := ctx.Err(); err != nil {
				return rpcMessage{}, err
			}
			return rpcMessage{}, c.Err()
		}
	}
}

func (c *Conn) decodeResponse(reply rpcMessage, result any) error {
	if c.textOnly && reply.Error != nil {
		return &RPCError{Code: reply.Error.Code, Message: "background agent request failed"}
	}
	err := reply.decode(result, c.diagnostics)
	if c.textOnly && err != nil {
		return diagnosticError{message: "acp: invalid background agent response", cause: err}
	}
	return err
}

func (msg rpcMessage) decode(result any, diagnostics agentDiagnostics) error {
	if msg.Error != nil {
		return diagnostics.rpcError(msg.Error)
	}
	if result != nil {
		if err := json.Unmarshal(msg.Result, result); err != nil {
			return diagnostics.wrap(fmt.Errorf("acp: decode response: %w", err))
		}
	}
	return nil
}

func (c *Conn) reply(id json.RawMessage, result any, rpcErr *RPCError) error {
	msg := rpcMessage{Version: rpcVersion, ID: id, Error: rpcErr}
	if rpcErr == nil {
		body, err := json.Marshal(result)
		if err != nil {
			return fmt.Errorf("acp: encode response: %w", err)
		}
		msg.Result = body
	}
	return c.send(c.ctx, msg)
}

func (c *Conn) send(ctx context.Context, msg any) error {
	return c.sendUntil(ctx, msg, nil)
}

func (c *Conn) sendUntil(ctx context.Context, msg any, until <-chan struct{}) error {
	write, err := c.enqueueWrite(ctx, msg, until)
	if err != nil || write == nil {
		select {
		case <-until:
			return nil
		default:
		}
		return err
	}
	return c.awaitWrite(ctx, write)
}

func (c *Conn) enqueueWrite(ctx context.Context, msg any, until <-chan struct{}) (*rpcWrite, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.ctx.Err() != nil {
		return nil, ErrClosed
	}
	data, err := json.Marshal(msg)
	if err != nil {
		return nil, fmt.Errorf("acp: encode message: %w", err)
	}
	write := &rpcWrite{ctx: ctx, data: append(data, '\n'), done: make(chan struct{}), until: until}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.ctx.Done():
		return nil, ErrClosed
	case <-until:
		return nil, nil
	case c.writes <- write:
		return write, nil
	}
}

func (c *Conn) awaitWrite(ctx context.Context, write *rpcWrite) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.ctx.Done():
		return ErrClosed
	case <-write.done:
		return ctx.Err()
	}
}

func (c *Conn) writeLoop(w io.Writer) {
	for {
		select {
		case <-c.ctx.Done():
			return
		case msg := <-c.writes:
			if c.ctx.Err() != nil {
				return
			}
			if msg.ctx.Err() != nil || !msg.claimed.CompareAndSwap(false, true) {
				continue
			}
			select {
			case <-msg.until:
				close(msg.done)
				continue
			default:
			}
			// Once started, the complete frame must be written to preserve framing.
			if _, err := w.Write(msg.data); err != nil {
				c.stop(fmt.Errorf("acp: write message: %w", err))
				return
			}
			close(msg.done)
		}
	}
}

func (c *Conn) readLoop(r io.Reader) error {
	reader := bufio.NewReader(r)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) != 0 {
			if err := c.route(line); err != nil {
				return err
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return io.EOF
			}
			return fmt.Errorf("acp: read message: %w", err)
		}
	}
}

func (c *Conn) route(line []byte) error {
	var msg rpcMessage
	if err := json.Unmarshal(line, &msg); err != nil || msg.Version != rpcVersion {
		// Some launchers (npx, wrappers) print stray lines to stdout; a line that
		// is not a JSON-RPC message carries nothing to route, so skip it.
		return nil
	}
	if msg.Method != "" {
		if msg.ID != nil {
			if c.ctx.Err() != nil {
				return nil
			}
			if !validRequestID(msg.ID) {
				go c.reply(json.RawMessage("null"), nil, &RPCError{Code: -32600, Message: "Invalid Request"})
				return nil
			}
			c.dispatchRequest(msg.Method, msg.ID, msg.Params)
			return nil
		}
		return c.dispatchNotification(msg.Method, msg.Params)
	}
	if msg.ID == nil || (msg.Result == nil) == (msg.Error == nil) {
		return errors.New("acp: invalid JSON-RPC response")
	}
	c.routeResponse(msg)
	return nil
}

func validRequestID(id json.RawMessage) bool {
	var number int64
	// ACP accepts JSON strings, int64 numbers and null as request IDs.
	return id[0] == '"' || json.Unmarshal(id, &number) == nil
}

func (c *Conn) routeResponse(msg rpcMessage) {
	var id uint64
	if err := json.Unmarshal(msg.ID, &id); err != nil || id == 0 {
		return
	}
	c.mu.Lock()
	response := c.pending[id]
	delete(c.pending, id)
	if response != nil {
		response.reply = msg
		close(response.ready)
	}
	c.mu.Unlock()
}
