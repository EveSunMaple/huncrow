package format

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"time"
)

type formatterCommand struct {
	*exec.Cmd
	release    func() error
	cleanupErr error
}

func (cmd *formatterCommand) capture(ctx context.Context, stdout *limitedOutput, redact func(string) string) (string, error) {
	var stderr stderrTail
	cmd.Stdout, cmd.Stderr = stdout, &stderr
	protected := proxyStderr{tail: &stderr, redact: redact}
	if redact != nil {
		cmd.Stderr = &protected
	}
	cmd.WaitDelay = 250 * time.Millisecond
	err := runProcess(cmd.Cmd)
	if cmd.release != nil {
		cmd.cleanupErr = cmd.release()
	}
	if protected.complete && ctx.Err() == nil && cmd.ProcessState != nil && cmd.ProcessState.Exited() {
		protected.flush(false)
	}
	return string(stderr), errors.Join(err, cmd.cleanupErr)
}

type limitedOutput struct {
	buf      bytes.Buffer
	limit    int
	size     int
	discard  bool
	exceeded bool
	cancel   context.CancelFunc
}

func (out *limitedOutput) Write(p []byte) (int, error) {
	if len(p) > out.limit-out.size {
		out.exceeded = true
		out.cancel()
		return 0, errOutputTooLarge
	}
	out.size += len(p)
	if out.discard {
		return len(p), nil
	}
	return out.buf.Write(p)
}

const stderrTailSize = 4 << 10

type stderrTail []byte

func (tail *stderrTail) Write(p []byte) (int, error) {
	if len(p) >= stderrTailSize {
		*tail = append((*tail)[:0], p[len(p)-stderrTailSize:]...)
		return len(p), nil
	}
	if excess := len(*tail) + len(p) - stderrTailSize; excess > 0 {
		*tail = (*tail)[:copy(*tail, (*tail)[excess:])]
	}
	*tail = append(*tail, p...)
	return len(p), nil
}
