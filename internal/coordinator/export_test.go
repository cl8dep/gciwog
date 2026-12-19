package coordinator

import "time"

// AgeRunnerContacts makes the next request of every runner save its contact.
func (s *Server) AgeRunnerContacts() {
	s.runnersMu.Lock()
	defer s.runnersMu.Unlock()
	clear(s.contactSaved)
}

// SetRunAt moves a scheduled job's start time, as if the server had been down while it passed.
func (s *Server) SetRunAt(id int64, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jobs[id].RunAt = at
	s.save(s.jobs[id])
}

// CloseStore closes the server's store, to exercise storage errors.
func (s *Server) CloseStore() error { return s.store.Close() }
