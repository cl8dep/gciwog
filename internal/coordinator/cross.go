package coordinator

import (
	"errors"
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
		if n.Project != "" {
			t, err := s.projectDep(j.Pipeline, n)
			if err != nil {
				return nil, err
			}
			out = append(out, t)
			continue
		}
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

// projectDep is the latest successful run of the job n names in another project, if p's author may read it.
// Call it with the lock held.
func (s *Server) projectDep(p *pipeline.Pipeline, n pipeline.Need) (*pipeline.Job, error) {
	what := fmt.Sprintf("needs project %s job %s ref %s", n.Project, n.Job, n.Ref)
	if err := s.authorize(p, n.Project); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	t := s.latestSuccess(p.ForgeName, n)
	switch {
	case t == nil:
		return nil, fmt.Errorf("%s: no successful run", what)
	case t.Archive() == nil:
		return nil, fmt.Errorf("%s: the artifacts of its latest successful run expired", what)
	}
	return t, nil
}

// authorize checks that the person who ran p can read repo. Pipelines that came from a fork nobody approved
// and pipelines with no known author cannot, unless nobody signs in (then everyone is admin) or repo is p's own.
func (s *Server) authorize(p *pipeline.Pipeline, repo string) error {
	a := p.Event.Author
	switch {
	case repo == p.Event.Repo || s.canRead == nil:
		return nil
	case !p.Trusted():
		return errors.New("a pipeline from a fork that nobody approved cannot read other projects' artifacts")
	case a == nil || !s.canRead(a.Name, repo):
		return errors.New("the user who ran the pipeline cannot read that project (they must have signed in with access to it)")
	}
	return nil
}

// fromRef tells whether t's pipeline is a plain pipeline of repo's ref: not a child, merge request or fork pipeline.
func fromRef(p *pipeline.Pipeline, forgeName string, n pipeline.Need) bool {
	return p.ForgeName == forgeName && p.Event.Repo == n.Project && p.Event.Ref == n.Ref &&
		p.Source != "parent_pipeline" && p.Event.MergeRequest == nil && p.Event.Fork == ""
}

// latestSuccess is the job n names in the newest pipeline of that project and ref where it succeeded.
func (s *Server) latestSuccess(forgeName string, n pipeline.Need) *pipeline.Job {
	var best *pipeline.Job
	for _, q := range s.pipelines {
		if j := q.Job(n.Job); j != nil && j.State == pipeline.Success && fromRef(q, forgeName, n) && (best == nil || q.ID > best.Pipeline.ID) {
			best = j
		}
	}
	return best
}

// mayDownload tells whether running job o may download the archive of t: t is in o's pipeline, a
// needs:pipeline:job target in o's hierarchy, or a successful run of a needs:project entry of o (the
// same project, ref and job name, whatever newer runs appeared since o started). Call it with the lock held.
func (s *Server) mayDownload(o, t *pipeline.Job) bool {
	if o.Pipeline == t.Pipeline {
		return true
	}
	for _, n := range o.Needs {
		if n.Project != "" && n.Job == t.Name && t.State == pipeline.Success && fromRef(t.Pipeline, o.Pipeline.ForgeName, n) && s.authorize(o.Pipeline, n.Project) == nil {
			return true
		}
		if n.Pipeline == t.Pipeline.ID && n.Job == t.Name && n.Artifacts && s.crossTarget(o.Pipeline, n) == t {
			return true
		}
	}
	return false
}
