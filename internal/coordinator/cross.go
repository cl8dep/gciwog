package coordinator

import (
	"fmt"

	"gciwog/internal/pipeline"
)

// root is the top pipeline of p's parent-child hierarchy. Multi-project pipelines are another hierarchy.
// Call it with the lock held.
func (s *Server) root(p *pipeline.Pipeline) *pipeline.Pipeline {
	for p.ParentJob != 0 && p.Source == "parent_pipeline" {
		parent := s.jobs[p.ParentJob]
		if parent == nil {
			break
		}
		p = parent.Pipeline
	}
	return p
}

// sameHierarchy tells whether two different pipelines are in the same parent-child hierarchy.
func (s *Server) sameHierarchy(p, q *pipeline.Pipeline) bool {
	return p != q && s.root(p) == s.root(q)
}

// checkCross rejects needs:pipeline:job on pipelines outside the hierarchy of p, a child pipeline not yet added.
func (s *Server) checkCross(p *pipeline.Pipeline) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range p.Jobs {
		for _, n := range j.Needs {
			if n.Pipeline == 0 {
				continue
			}
			t := s.pipelinesMap[n.Pipeline]
			if p.Source != "parent_pipeline" {
				return fmt.Errorf("job %s: needs:pipeline is only for child pipelines", j.Name)
			}
			if t == nil || s.root(t) != s.root(p) {
				return fmt.Errorf("job %s: needs pipeline %d, which is not in the parent-child hierarchy of this pipeline", j.Name, n.Pipeline)
			}
		}
	}
	return nil
}

// crossDeps are the jobs of other pipelines whose artifacts j downloads, or why it cannot start. Call it with the lock held.
// A cross-pipeline need must already be a success: unlike needs in the same pipeline, the job does not wait for it, as in GitLab.
func (s *Server) crossDeps(j *pipeline.Job) ([]*pipeline.Job, error) {
	if j.Spec.Dependencies != nil {
		return nil, nil // dependencies: picks the jobs to download from and wins over needs, as for same-pipeline needs
	}
	var out []*pipeline.Job
	for _, n := range j.Needs {
		if n.Pipeline == 0 {
			continue
		}
		t := s.crossTarget(j.Pipeline, n)
		switch {
		case t == nil || t.State != pipeline.Success:
			if n.Optional && t == nil {
				continue
			}
			return nil, fmt.Errorf("needs pipeline %d job %s: no successfully finished job with that name in a pipeline of this hierarchy", n.Pipeline, n.Job)
		case !n.Artifacts:
		case t.Archive() == nil:
			if n.Optional {
				continue
			}
			return nil, fmt.Errorf("needs pipeline %d job %s: the job has no artifacts, or they expired", n.Pipeline, n.Job)
		default:
			out = append(out, t)
		}
	}
	return out, nil
}

// crossTarget is the job n points at from pipeline p, nil when it is missing or outside p's hierarchy.
func (s *Server) crossTarget(p *pipeline.Pipeline, n pipeline.Need) *pipeline.Job {
	t := s.pipelinesMap[n.Pipeline]
	if t == nil || !s.sameHierarchy(p, t) {
		return nil
	}
	return t.Job(n.Job)
}

// mayDownload tells whether running job o may download the archive of t: t is in o's pipeline, or o needs it
// from another pipeline of its hierarchy. Call it with the lock held.
func (s *Server) mayDownload(o, t *pipeline.Job) bool {
	if o.Pipeline == t.Pipeline {
		return true
	}
	for _, n := range o.Needs {
		if n.Pipeline == t.Pipeline.ID && n.Job == t.Name && n.Artifacts && s.crossTarget(o.Pipeline, n) == t {
			return true
		}
	}
	return false
}
