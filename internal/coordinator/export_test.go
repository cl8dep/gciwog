package coordinator

import (
	"time"

	"gciwog/internal/pipeline"
)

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

// SetMaxArtifactSize lowers the upload limit; the returned func restores it.
func SetMaxArtifactSize(n int64) func() {
	old := maxArtifactSize
	maxArtifactSize = n
	return func() { maxArtifactSize = old }
}

// ReadArtifactFile exposes include:artifact's reader.
func (s *Server) ReadArtifactFile(p *pipeline.Pipeline, job, path string) ([]byte, error) {
	return s.readArtifactFile(p, job, path)
}

// MuHeld tells whether the server's main lock is taken right now.
func (s *Server) MuHeld() bool {
	if s.mu.TryLock() {
		s.mu.Unlock()
		return false
	}
	return true
}
