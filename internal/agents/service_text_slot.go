package agents

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/Licoy/huncrow/internal/acp"
	"github.com/Licoy/huncrow/internal/netproxy"
)

const textGrace = 2 * time.Second

type textSlot struct {
	serial    chan struct{}
	process   *textProcess // guarded by Service.mu
	idle      time.Duration
	afterFunc func(time.Duration, func()) func() bool
	stopProxy func()
}

type textProcess struct {
	agentID  string
	launch   LaunchCommand
	revision uint64
	ctx      context.Context
	cancel   context.CancelFunc
	ready    chan struct{}
	done     chan struct{}
	// Startup publishes these fields by closing ready.
	conn *acp.Conn
	err  error
	dir  string

	// Guarded by Service.mu.
	active    bool
	idleEpoch uint64
	stopTimer func() bool

	updateMu sync.Mutex
	turn     *textTurn // guarded by updateMu
}

func (s *Service) initTextSlot() {
	s.text.serial = make(chan struct{}, 1)
	s.text.idle = s.opts.TextIdleTimeout
	if s.text.idle <= 0 {
		s.text.idle = 10 * time.Minute
	}
	s.text.afterFunc = func(delay time.Duration, f func()) func() bool {
		return time.AfterFunc(delay, f).Stop
	}
	if s.opts.Proxy != nil {
		s.text.stopProxy = sync.OnceFunc(s.opts.Proxy.OnChange(s.textProxyChanged))
	}
}

// ResetTextAgent stops and reaps the current background agent, if any.
func (s *Service) ResetTextAgent() {
	s.mu.Lock()
	p := s.text.process
	if p != nil {
		p.cancel()
	}
	s.mu.Unlock()
	if p != nil {
		<-p.done
	}
}

func (s *Service) textProxyChanged(snapshot netproxy.Snapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.text.process; p != nil && !p.active && p.revision < snapshot.Revision {
		p.cancel()
	}
}

func (s *Service) textProxyRevision() uint64 {
	if s.opts.Proxy != nil {
		return s.opts.Proxy.Current().Revision
	}
	return 0
}

// acquireText runs with the request gate held. A replacement waits until the
// previous worker has reaped its process and removed the working directory.
func (s *Service) acquireText(ctx context.Context, agent Agent) (*textProcess, error) {
	for {
		s.mu.Lock()
		if s.closed || ctx.Err() != nil {
			s.mu.Unlock()
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return nil, acp.ErrClosed
		}
		revision := s.textProxyRevision()
		p := s.text.process
		switch {
		case p == nil:
			p = s.startText(agent, revision)
			s.mu.Unlock()
			return p.waitReady(ctx)
		case p.matches(agent, revision):
			p.active = true
			p.stopIdle()
			s.mu.Unlock()
			return p, nil
		default:
			p.cancel()
			s.mu.Unlock()
			select {
			case <-p.done:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}
}

func (p *textProcess) matches(agent Agent, revision uint64) bool {
	return p.ctx.Err() == nil && p.conn.Err() == nil && p.revision == revision && p.agentID == agent.ID &&
		p.launch.Command == agent.Launch.Command && slices.Equal(p.launch.Args, agent.Launch.Args) &&
		(p.launch.Env == nil) == (agent.Launch.Env == nil) && slices.Equal(p.launch.Env, agent.Launch.Env)
}

// startText publishes a startup slot with Service.mu held so resets can cancel it.
func (s *Service) startText(agent Agent, revision uint64) *textProcess {
	ctx, cancel := context.WithCancel(context.Background())
	p := &textProcess{
		agentID: agent.ID, revision: revision, ctx: ctx, cancel: cancel,
		launch: LaunchCommand{Command: agent.Launch.Command, Args: slices.Clone(agent.Launch.Args), Env: slices.Clone(agent.Launch.Env)},
		ready:  make(chan struct{}), done: make(chan struct{}), active: true,
	}
	s.text.process = p
	go s.runText(p)
	return p
}

func (p *textProcess) waitReady(ctx context.Context) (*textProcess, error) {
	select {
	case <-ctx.Done():
		p.cancel()
		return nil, ctx.Err()
	case <-p.ready:
		if p.err != nil {
			if p.ctx.Err() != nil && errors.Is(p.err, context.Canceled) {
				return nil, acp.ErrClosed
			}
			return nil, sessionError(nil, p.agentID, p.err)
		}
		return p, nil
	}
}

func (s *Service) runText(p *textProcess) {
	defer s.finishText(p)
	p.dir, p.err = os.MkdirTemp("", "huncrow-acp-text-")
	if p.err == nil {
		spec := acp.LaunchSpec{Command: p.launch.Command, Args: p.launch.Args, Env: p.launch.Env, Dir: p.dir}
		p.conn, p.err = acp.Start(p.ctx, spec, s.opts.Client, p, acp.WithTextOnly(), acp.WithProxy(s.opts.Proxy))
	}
	if p.err != nil {
		p.cancel()
		close(p.ready)
		return
	}
	close(p.ready)
	select {
	case <-p.ctx.Done():
	case <-p.conn.Done():
	}
	if err := p.conn.Close(); err != nil {
		slog.Warn("ACP background agent cleanup failed", "error", err)
	}
}

func (s *Service) finishText(p *textProcess) {
	if p.dir != "" {
		if err := os.RemoveAll(p.dir); err != nil {
			slog.Warn("ACP background directory cleanup failed", "error", err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p.stopIdle()
	s.text.process = nil
	close(p.done)
}

func (s *Service) releaseText(p *textProcess) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p.active = false
	if p.ctx.Err() != nil || p.conn.Err() != nil {
		return
	}
	if p.revision != s.textProxyRevision() {
		p.cancel()
		return
	}
	epoch := p.idleEpoch
	p.stopTimer = s.text.afterFunc(s.text.idle, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.text.process == p && !p.active && p.idleEpoch == epoch {
			p.cancel()
		}
	})
}

// stopIdle invalidates a callback that already started but has not acquired Service.mu.
func (p *textProcess) stopIdle() {
	p.idleEpoch++
	if p.stopTimer != nil {
		p.stopTimer()
		p.stopTimer = nil
	}
}
