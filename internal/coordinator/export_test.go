package coordinator

import "time"

// ExpireRunnerCache makes the next request of every cached runner read the store again.
func (s *Server) ExpireRunnerCache() {
	s.runnersMu.Lock()
	defer s.runnersMu.Unlock()
	for t, c := range s.runners {
		c.loaded = time.Time{}
		s.runners[t] = c
	}
}

// AgeRunnerContacts makes the next request of every cached runner save its contact.
func (s *Server) AgeRunnerContacts() {
	s.runnersMu.Lock()
	defer s.runnersMu.Unlock()
	for t, c := range s.runners {
		c.saved = time.Time{}
		s.runners[t] = c
	}
}
