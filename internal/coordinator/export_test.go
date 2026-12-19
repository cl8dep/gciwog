package coordinator

// AgeRunnerContacts makes the next request of every runner save its contact.
func (s *Server) AgeRunnerContacts() {
	s.runnersMu.Lock()
	defer s.runnersMu.Unlock()
	clear(s.contactSaved)
}

// CloseStore closes the server's store, to exercise storage errors.
func (s *Server) CloseStore() error { return s.store.Close() }
