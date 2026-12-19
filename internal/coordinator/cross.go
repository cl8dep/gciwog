package coordinator

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"gciwog/internal/forge"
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
func (s *Server) crossDeps(j *pipeline.Job, denied map[string]error) ([]*pipeline.Job, error) {
	if j.Spec.Dependencies != nil {
		return nil, nil // dependencies: picks the jobs to download from and wins over needs, as for same-pipeline needs
	}
	var out []*pipeline.Job
	for _, n := range j.Needs {
		if n.Project != "" {
			t, err := s.projectDep(j.Pipeline, n, denied)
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
func (s *Server) projectDep(p *pipeline.Pipeline, n pipeline.Need, denied map[string]error) (*pipeline.Job, error) {
	what := fmt.Sprintf("needs project %s job %s ref %s", n.Project, n.Job, n.Ref)
	if err := denied[n.Project]; err != nil {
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

// projectAccess is why j's pipeline cannot read each project j needs artifacts from; readable ones are left out.
// Call it without the lock: the sign-in sessions come from the database. A pipeline from a fork nobody approved
// reads nothing, not even its own repository. Otherwise the repository of the pipeline itself is fine, and so is
// anything when nobody signs in; else the author must be known by their forge login (not a display name) and
// have read access from their last sign in.
func (s *Server) projectAccess(j *pipeline.Job) map[string]error {
	s.mu.Lock()
	p := j.Pipeline
	own, forgeName, author, trusted := p.Event.Repo, p.ForgeName, p.Event.Author, p.Trusted()
	actor := j.Actor != nil
	if actor {
		author = j.Actor
	}
	var repos []string
	for _, n := range j.Needs {
		if n.Project != "" && !slices.Contains(repos, n.Project) {
			repos = append(repos, n.Project)
		}
	}
	s.mu.Unlock()
	out := map[string]error{}
	for _, repo := range repos {
		if err := s.readDenied(forgeName, own, author, actor, trusted, repo, "read other projects' artifacts"); err != nil {
			out[repo] = err
		}
	}
	return out
}

// readDenied is why a pipeline of own, run by who, cannot use repo (what is the action refused), nil when it can.
// who is the pipeline's author, or the user who played or retried the job when actor is set. The reason never
// tells whether repo exists.
func (s *Server) readDenied(forgeName, own string, who *forge.Author, actor, trusted bool, repo, what string) error {
	const cannot = "the user who ran the pipeline cannot read that project: "
	switch {
	case !trusted:
		return fmt.Errorf("a pipeline from a fork that nobody approved cannot %s", what)
	case s.canRead == nil || strings.EqualFold(repo, own):
		return nil
	case who == nil:
		return errors.New(cannot + "the pipeline has no known user")
	case who.Login == "" && actor:
		return errors.New(cannot + "they signed in through a different forge than the pipeline's")
	case who.Login == "":
		return errors.New(cannot + "the forge gave only a display name, not a login")
	case !s.canRead(forgeName, who.Login, repo):
		return errors.New(cannot + "they have no gciwog session with read access (they must sign in with access to it)")
	}
	return nil
}

// fromRef tells whether p is a plain branch pipeline of n's project and ref: a push to the branch with no variables set by someone: not a tag, child, trigger, manual, merge request or fork pipeline.
func fromRef(p *pipeline.Pipeline, forgeName string, n pipeline.Need) bool {
	return p.ForgeName == forgeName && strings.EqualFold(p.Event.Repo, n.Project) && p.Event.Ref == n.Ref && !p.Event.Tag &&
		(p.Source == "push" || p.Source == "") && len(p.Variables) == 0 && p.Event.MergeRequest == nil && p.Event.Fork == ""
}

// latestSuccess is the job n names in the newest pipeline of that project and ref where it succeeded.
func (s *Server) latestSuccess(forgeName string, n pipeline.Need) *pipeline.Job {
	for i := len(s.pipelines) - 1; i >= 0; i-- { // oldest first, so the first match from the end is the newest
		q := s.pipelines[i]
		if !fromRef(q, forgeName, n) {
			continue
		}
		if j := q.Job(n.Job); j != nil && j.State == pipeline.Success {
			return j
		}
	}
	return nil
}

// mayDownload tells whether running job o may download the archive of t: t is in o's pipeline, or one of the
// jobs of other pipelines o was cleared for when it started. Call it with the lock held.
func (s *Server) mayDownload(o, t *pipeline.Job) bool {
	return o.Pipeline == t.Pipeline || slices.Contains(o.Fetch, t)
}
