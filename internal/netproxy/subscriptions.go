package netproxy

import (
	"slices"

	"github.com/Licoy/huncrow/internal/settings"
)

type subscription struct {
	fn func(Snapshot) // protected by Service.mu
}

type notification struct {
	state       *snapshotState
	subscribers []*subscription
}

// OnChange queues the current snapshot and all future revisions in order.
// Callbacks may reenter the service and run outside its write lock. Canceling
// removes future delivery and leaves any callback already selected to finish.
func (s *Service) OnChange(fn func(Snapshot)) (stop func()) {
	sub := &subscription{fn: fn}
	s.mu.Lock()
	s.subscribers = append(s.subscribers, sub)
	s.changed = append(s.changed, notification{s.state, []*subscription{sub}})
	s.mu.Unlock()
	s.deliver()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		sub.fn = nil
		s.subscribers = slices.DeleteFunc(s.subscribers, func(candidate *subscription) bool {
			return candidate == sub
		})
	}
}

// publish is called with writeMu held. The caller delivers after unlocking it.
func (s *Service) publish(source settings.ProxySource, invalid *Error) *snapshotState {
	s.source = &source
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = s.sourceState(source, s.state.revision+1, invalid)
	if len(s.subscribers) > 0 {
		s.changed = append(s.changed, notification{s.state, slices.Clone(s.subscribers)})
	}
	return s.state
}

func (s *Service) deliver() {
	s.mu.Lock()
	if s.delivering {
		s.mu.Unlock()
		return
	}
	s.delivering = true
	for len(s.changed) > 0 {
		event := s.changed[0]
		s.changed[0] = notification{}
		s.changed = s.changed[1:]
		for _, sub := range event.subscribers {
			fn := sub.fn
			if fn != nil {
				s.mu.Unlock()
				fn(event.state.snapshot())
				s.mu.Lock()
			}
		}
	}
	s.changed = nil
	s.delivering = false
	s.mu.Unlock()
}
