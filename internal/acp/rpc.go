package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	ctx  context.Context
	data []byte
	done chan struct{}
}

func (c *Conn) call(ctx context.Context, method string, params, result any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	response := make(chan rpcMessage, 1)
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.pending[id] = response
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	msg := rpcRequest{Version: rpcVersion, ID: id, Method: method, Params: params}
	if err := c.send(ctx, msg); err != nil && !errors.Is(err, ErrClosed) {
		return err
	}
	var reply rpcMessage
	select {
	case <-ctx.Done():
		return ctx.Err()
	case reply = <-response:
	case <-c.done:
		// The reader may have buffered the last response immediately before EOF.
		select {
		case reply = <-response:
		default:
			if err := ctx.Err(); err != nil {
				return err
			}
			return c.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return reply.decode(result, c.diagnostics)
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

func (c *Conn) notify(ctx context.Context, method string, params any) error {
	return c.send(ctx, rpcRequest{Version: rpcVersion, Method: method, Params: params})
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
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.ctx.Err() != nil {
		return ErrClosed
	}
	data, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("acp: encode message: %w", err)
	}
	write := rpcWrite{ctx: ctx, data: append(data, '\n'), done: make(chan struct{})}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.ctx.Done():
		return ErrClosed
	case c.writes <- write:
	}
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
			if msg.ctx.Err() != nil {
				continue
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
	c.mu.Unlock()
	if response != nil {
		response <- msg
	}
}
