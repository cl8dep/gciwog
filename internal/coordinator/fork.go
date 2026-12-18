package coordinator

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
	"gciwog/internal/store"
)

// forkAllowed applies the fork policy of p's repository to a merge request from a fork. It reports
// whether p runs now. With the approval policy it saves p waiting, without reading the fork's files.
func (s *Server) forkAllowed(p *pipeline.Pipeline, deliveryID int64) bool {
	ev := p.Event
	org, repo, _ := strings.Cut(ev.Repo, "/")
	policy, err := s.store.EffectiveForkPolicy(p.ForgeName, org, repo)
	if err != nil {
		slog.Error(fmt.Sprintf("%s!%d: fork policy: %v", ev.Repo, ev.MergeRequest.IID, err))
		return false
	}
	switch policy {
	case store.ForkAlways:
		return true
	case store.ForkApproval:
		p.Approval = pipeline.Waiting
		if err := s.Add(p); err != nil {
			slog.Info(fmt.Sprintf("%s@%.8s: %v", ev.Repo, ev.Sha, err))
			return false
		}
		s.store.UpdateDeliveryPipeline(deliveryID, p.ID)
		s.setStatus(p, forge.Status{Context: strings.TrimSuffix(prefix(p), "/"), State: pipeline.Pending,
			Description: "Waiting for someone with write access to run it", TargetURL: s.pipelineURL(p)})
	default:
		slog.Info(fmt.Sprintf("%s!%d comes from the fork %s, which the fork policy does not run", ev.Repo, ev.MergeRequest.IID, ev.Fork))
	}
	return false
}

// Approve runs a pipeline from a fork that waits for approval: it reads the fork's .gitlab-ci.yml now,
// and the jobs get the admin's variables and secrets.
func (s *Server) Approve(id int64) error {
	s.mu.Lock()
	p := s.pipelinesMap[id]
	if p == nil || p.Approval != pipeline.Waiting {
		s.mu.Unlock()
		return fmt.Errorf("pipeline %d is not waiting for approval", id)
	}
	f := p.Forge
	if f == nil {
		s.mu.Unlock()
		return fmt.Errorf("forge %q is not configured", p.ForgeName)
	}
	p.Approval = pipeline.Approved // claimed: a second approval is refused
	s.mu.Unlock()

	var cfg *pipeline.Config
	data, err := f.ReadFile(p.Event, ConfigPath)
	if err == nil {
		cfg, err = pipeline.ParseConfig(data, s.parseContext(p, f))
	}
	if errors.Is(err, forge.ErrNotFound) {
		err = fmt.Errorf("%s not found", ConfigPath)
	}
	// The rules leaving nothing to run is no failure: GitLab would not have created the pipeline at all.
	nothing := errors.Is(err, pipeline.ErrFiltered)
	if nothing {
		err = nil
	}

	s.mu.Lock()
	switch {
	case err != nil:
		p.Error = err.Error()
	case cfg != nil:
		p.Apply(cfg)
	}
	if err := s.addJobs(p, s.store.ApprovePipeline); err != nil {
		p.Jobs, p.Approval = nil, pipeline.Waiting
		s.mu.Unlock()
		return fmt.Errorf("saving pipeline: %w", err)
	}
	s.bus.publish("pipeline", pipelineEvent{ID: p.ID, Status: p.Status()})
	for _, j := range p.Jobs {
		s.bus.publish("job", jobEvent{ID: j.ID, PipelineID: p.ID, Name: j.Name, Status: j.State})
	}
	s.mu.Unlock()
	slog.Info(fmt.Sprintf("pipeline %d: approved, %d jobs %s", p.ID, len(p.Jobs), p.Error))

	state, desc := pipeline.Success, "Approved"
	switch {
	case p.Error != "":
		state, desc = pipeline.Failed, p.Error
	case nothing:
		state, desc = pipeline.Skipped, "Approved, but the rules leave nothing to run"
	}
	s.setStatus(p, forge.Status{Context: strings.TrimSuffix(prefix(p), "/"), State: state, Description: desc, TargetURL: s.pipelineURL(p)})
	if p.Error == "" && !nothing {
		s.ready(p)
	}
	return nil
}
