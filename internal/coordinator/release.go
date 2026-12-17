package coordinator

import (
	"fmt"
	"log/slog"

	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
)

// release publishes the release a job declares, after its script passed, then finishes the job.
// A forge that does not publish releases skips it: the job still passes.
func (s *Server) release(j *pipeline.Job, exitCode int) {
	p, r := j.Pipeline, *j.Spec.Release
	state, reason := pipeline.Success, ""
	var msg string
	if rel, ok := p.Forge.(forge.Releaser); !ok {
		msg = fmt.Sprintf("Skipping release %s: the forge does not publish releases", r.TagName)
	} else if url, err := rel.CreateRelease(p.Event, r); err != nil {
		msg = fmt.Sprintf("Creating release %s failed: %v", r.TagName, err)
		state, reason = pipeline.Failed, "script_failure"
	} else {
		msg = fmt.Sprintf("Created release %s: %s", r.TagName, url)
	}
	line := []byte("\x1b[0K\x1b[36;1m" + msg + "\x1b[0;m\n")

	s.mu.Lock()
	if j.State != pipeline.Running && j.State != pipeline.Canceling {
		s.mu.Unlock()
		return
	}
	if err := s.store.AppendTrace(j.ID, len(j.Trace), line); err != nil {
		slog.Info(fmt.Sprintf("job %d: saving log: %v", j.ID, err))
	} else {
		j.Trace = append(j.Trace, line...)
		s.bcast.notify(j.ID)
	}
	var changed []change
	if j.State == pipeline.Canceling {
		changed = s.finish(j, pipeline.Canceled, "", exitCode)
	} else {
		changed = s.finish(j, state, reason, exitCode)
	}
	s.mu.Unlock()
	slog.Info(fmt.Sprintf("job %d (%s): %s", j.ID, j.Name, msg))
	s.reportAll(changed)
}
