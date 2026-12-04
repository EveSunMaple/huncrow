package acp

import (
	"context"
	"errors"
	"time"
)

// PromptWithCancel runs a turn and uses grace to cancel an interrupted turn
// after its prompt frame is written. If tainted is true, the caller must close
// the connection before attempting another turn. It returns the context cause
// on interruption, including when the turn was stopped before sending.
func (c *Conn) PromptWithCancel(ctx context.Context, sessionID string, blocks []ContentBlock, grace time.Duration) (reason StopReason, tainted bool, err error) {
	finish, err := c.beginPrompt(ctx, sessionID)
	if err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return "", false, cause
		}
		return "", false, err
	}
	defer finish()
	request, response, forget := c.trackRequest("session/prompt", promptParams(sessionID, blocks))
	defer forget()
	write, err := c.enqueueWrite(ctx, request, nil)
	if err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return "", false, cause
		}
		return "", false, err
	}
	reply, err := c.waitPromptReply(ctx, write, response)
	if cause := context.Cause(ctx); cause != nil {
		if err == nil {
			return "", false, cause
		}
		return "", c.interruptPrompt(sessionID, write, response, grace), cause
	}
	if err != nil {
		return "", false, err
	}
	var result promptResult
	if err := c.decodeResponse(reply, &result); err != nil {
		return "", false, err
	}
	reason, err = result.reason()
	return reason, false, err
}

func (c *Conn) waitPromptReply(ctx context.Context, write *rpcWrite, response *rpcResponse) (rpcMessage, error) {
	if err := c.awaitWrite(ctx, write); err != nil && !errors.Is(err, ErrClosed) {
		return rpcMessage{}, err
	}
	return c.awaitResponse(ctx, response)
}

func (c *Conn) interruptPrompt(sessionID string, write *rpcWrite, response *rpcResponse, grace time.Duration) bool {
	if write.claimed.CompareAndSwap(false, true) {
		return false
	}
	ctx, cancel := context.WithTimeout(c.ctx, grace)
	defer cancel()
	// Once the writer has claimed the frame, a partial write must finish before
	// sending cancel. A timed-out partial frame makes the connection unusable.
	if err := c.awaitWrite(ctx, write); err != nil {
		return true
	}
	if response.received() {
		return false
	}
	if err := c.cancelSession(ctx, sessionID, response.ready); err != nil {
		return true
	}
	_, err := c.awaitResponse(ctx, response)
	return err != nil && !response.received()
}

func (r *rpcResponse) received() bool {
	select {
	case <-r.ready:
		return true
	default:
		return false
	}
}
