package captain

// SubscribeWork registers a wake callback fired after every committed
// mutation. The callback must not reenter the service; the runner pattern is
// a non-blocking channel send. Returns an unsubscribe func.
func (s *Service) SubscribeWork(wake func()) func() {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	if s.subs == nil {
		s.subs = map[chan struct{}]bool{}
	}
	s.subs[ch] = true
	s.mu.Unlock()
	done := make(chan struct{})
	go func() {
		for {
			select {
			case _, ok := <-ch:
				if !ok {
					return
				}
				wake()
			case <-done:
				return
			}
		}
	}()
	return func() {
		s.mu.Lock()
		if s.subs[ch] {
			delete(s.subs, ch)
			close(ch)
		}
		s.mu.Unlock()
		close(done)
	}
}

// notifySubsLocked pings every subscriber; callers hold s.mu. Non-blocking:
// a slow consumer coalesces to one pending wake. Sends are safe because
// unsubscription deletes and closes under the same lock.
func (s *Service) notifySubsLocked() {
	for ch := range s.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
