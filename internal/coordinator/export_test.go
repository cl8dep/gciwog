package coordinator

import "time"

// ExpireRunnerCache makes the next request of every cached runner read the store again.
func (s *Server) ExpireRunnerCache() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for t, c := range s.runners {
		c.loaded = time.Time{}
		s.runners[t] = c
	}
}
