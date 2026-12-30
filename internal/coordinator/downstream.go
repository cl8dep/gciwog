package coordinator

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
)

// parseContext gives the parser what it reads from the forge for pipeline p.
func (s *Server) parseContext(p *pipeline.Pipeline, f forge.Forge) *pipeline.Context {
	ev := p.Event
	return &pipeline.Context{
		Vars:      s.Predefined(p),
		Variables: p.Variables,
		ReadFile:  func(path string) ([]byte, error) { return f.ReadFile(ev, path) },
		ListFiles: func() ([]string, error) { return f.ListFiles(ev) },
		ReadProject: func(project, ref, path string) ([]byte, error) {
			return f.ReadFile(forge.Event{Repo: project, Sha: ref, Scope: ev.Scope}, path)
		},
		Changes: func(compareTo string) ([]string, bool, error) {
			base := compareTo
			if base == "" && ev.MergeRequest != nil {
				base = ev.MergeRequest.TargetSha // three-dot compare: the changes since the branches split
			}
			if base == "" {
				// GitLab counts every file as changed for a new branch and outside push pipelines.
				if p.Source != "push" || strings.Trim(ev.Before, "0") == "" {
					return nil, true, nil
				}
				base = ev.Before
			}
			files, err := f.ChangedFiles(ev, base)
			return files, false, err
		},
	}
}

// launch saves a parsed pipeline, sends its first statuses and lets its jobs start.
func (s *Server) launch(p *pipeline.Pipeline) error {
	if err := s.checkCross(p); err != nil {
		if p.ParentJob != 0 {
			return err // fails the trigger job
		}
		p.Error, p.Jobs = err.Error(), nil
	}
	if err := s.Add(p); err != nil {
		return err
	}
	if p.Error != "" {
		s.setStatus(p, forge.Status{Context: strings.TrimSuffix(prefix(p), "/"), State: pipeline.Failed, Description: p.Error, TargetURL: s.pipelineURL(p)})
		return nil
	}
	s.ready(p)
	return nil
}

// ready lets p's jobs start once their pending statuses are out.
func (s *Server) ready(p *pipeline.Pipeline) {
	// Statuses go out before any job starts, so the forge never sees them out of order.
	s.mu.Lock()
	initial := states(p.Current())
	s.mu.Unlock()
	s.reportAll(initial)
	s.mu.Lock()
	p.Ready = true
	changed := s.advance(p)
	changed = append(changed, s.cancelRedundant(p)...)
	s.mu.Unlock()
	s.reportAll(changed)
}

// cancelRedundant is GitLab's auto-cancel of redundant pipelines: the older pipelines of the same branch,
// or of the same merge request, stop when p starts, as their workflow:auto_cancel:on_new_commit says.
// Call it with the lock held.
func (s *Server) cancelRedundant(p *pipeline.Pipeline) []change {
	if p.ParentJob != 0 || p.Source != "push" && p.Source != "merge_request_event" {
		return nil
	}
	var changed []change
	for _, q := range s.pipelines {
		if q == p || q.ID > p.ID || q.ParentJob != 0 || q.Source != p.Source || q.ForgeName != p.ForgeName ||
			q.Event.Repo != p.Event.Repo || q.Event.Ref != p.Event.Ref || q.Event.Tag != p.Event.Tag || mrID(q) != mrID(p) || !pipeline.Active(q.Status()) {
			continue
		}
		switch q.AutoCancel.OnNewCommit {
		case "none":
		case "interruptible":
			for _, j := range q.Current() {
				if j.Spec.Interruptible && pipeline.Active(j.State) && j.State != pipeline.Canceling {
					changed = append(changed, s.cancel(j)...)
				}
			}
			changed = append(changed, s.advance(q)...)
			changed = append(changed, s.settle(q)...)
		default: // conservative: only while no job that must not be interrupted has started
			if !slices.ContainsFunc(q.Current(), func(j *pipeline.Job) bool { return !j.Started.IsZero() && !j.Spec.Interruptible }) {
				slog.Info(fmt.Sprintf("pipeline %d is redundant with pipeline %d, canceling it", q.ID, p.ID))
				changed = append(changed, s.cancelAll(q)...)
			}
		}
	}
	return changed
}

func mrID(p *pipeline.Pipeline) int {
	if p.Event.MergeRequest == nil {
		return 0
	}
	return p.Event.MergeRequest.IID
}

// prefix starts the commit status context of p's jobs. A child pipeline reports on the parent's
// commit, so its jobs are named after the trigger job.
func prefix(p *pipeline.Pipeline) string {
	if p.Prefix != "" {
		return p.Prefix
	}
	if p.Source == "merge_request_event" {
		return "gciwog-mr/" // the branch pipeline of the same commit reports as gciwog/
	}
	return "gciwog/"
}

// startTrigger runs a trigger job whose turn came. Call it with the lock held.
func (s *Server) startTrigger(j *pipeline.Job) change {
	j.State, j.Started = pipeline.Running, time.Now()
	s.save(j)
	go s.runTrigger(j)
	return change{j, pipeline.Running}
}

// runTrigger creates the pipeline a trigger job asks for: a child pipeline from its include,
// or the pipeline of another project. With strategy: depend the job then waits for it.
func (s *Server) runTrigger(j *pipeline.Job) {
	s.mu.Lock()
	parent, t, actor := j.Pipeline, *j.Spec.Trigger, j.Actor
	vars := map[string]string{}
	if t.ForwardPipeline {
		for k, v := range parent.Variables {
			vars[k] = v
		}
	}
	if t.ForwardYAML {
		// Values like $CI_PIPELINE_ID mean the parent's, so they are expanded here, as in GitLab.
		env := s.Predefined(parent)
		id := strconv.FormatInt(parent.ID, 10)
		env["CI_PIPELINE_ID"], env["CI_PIPELINE_IID"] = id, id
		for k, v := range parent.Variables {
			env[k] = v
		}
		for k, v := range j.Variables {
			env[k] = v
		}
		// Only what the parent defines is resolved here; admin variables and secrets are never copied into the child.
		for k, v := range j.Variables {
			if !slices.Contains(j.Spec.Raw, k) {
				v = pipeline.ExpandKnown(v, env)
			}
			vars[k] = v
		}
	}
	s.mu.Unlock()

	child := &pipeline.Pipeline{
		ForgeName: parent.ForgeName, Forge: parent.Forge, Created: time.Now(), ParentJob: j.ID, Variables: vars,
		CloneURL: parent.CloneURL,
	}
	err := func() error {
		var data []byte
		var ctx *pipeline.Context
		if t.Include != "" {
			child.Source, child.Event, child.Prefix = "parent_pipeline", parent.Event, prefix(parent)+j.Name+"/"
			child.Approval = parent.Approval // a child runs the fork's code too, trusted only when the parent is
			data = []byte(t.Include)
			if parent.Forge != nil {
				ctx = s.parseContext(child, parent.Forge)
			} else {
				ctx = &pipeline.Context{Vars: s.Predefined(child), Variables: vars}
			}
			ctx.ReadArtifact = func(job, path string) ([]byte, error) { return s.readArtifactFile(parent, job, path) }
		} else {
			if parent.Forge == nil {
				return errors.New("trigger:project needs a forge")
			}
			// Same message whether the project is missing or off limits, so it does not tell who has access.
			who := parent.Event.Author
			if actor != nil {
				who = actor // a trigger played by hand runs with the access of whoever played it
			}
			if err := s.readDenied(parent.ForgeName, parent.Event.Repo, who, actor != nil, parent.Trusted(), t.Project, "start other projects' pipelines"); err != nil {
				return err
			}
			child.Source = "pipeline"
			ev, err := parent.Forge.Resolve(forge.Event{Repo: t.Project, Ref: t.Branch, Scope: parent.Event.Scope})
			if err != nil {
				return fmt.Errorf("project %s: %w", t.Project, err)
			}
			ev.Author = parent.Event.Author // whoever triggered the parent triggers this one too, as in GitLab; the actor only decides access
			child.Event, child.CloneURL = ev, ""
			var path string
			if data, path, err = readConfig(parent.Forge, ev); err != nil {
				return fmt.Errorf("project %s: %s: %w", t.Project, path, err)
			}
			ctx = s.parseContext(child, parent.Forge)
		}
		cfg, err := pipeline.ParseConfig(data, ctx)
		if err == nil {
			child.Apply(cfg)
			for _, cj := range child.Jobs {
				cj.Actor = actor // the child's own needs:project checks use the actor's access too
			}
		}
		return err
	}()

	if err == nil {
		err = s.launch(child)
	}
	s.mu.Lock()
	var changed []change
	switch {
	case err != nil:
		slog.Info(fmt.Sprintf("job %d (%s): downstream pipeline: %v", j.ID, j.Name, err))
		msg := []byte("Downstream pipeline creation failed: " + err.Error() + "\n")
		if s.store.AppendTrace(j.ID, len(j.Trace), msg) == nil {
			j.Trace = append(j.Trace, msg...)
			s.bcast.notify(j.ID)
		}
		changed = s.finish(j, pipeline.Failed, "downstream_pipeline_creation_failed", 0)
	case t.Strategy != "depend":
		slog.Info(fmt.Sprintf("job %d (%s): started pipeline %d", j.ID, j.Name, child.ID))
		changed = s.finish(j, pipeline.Success, "", 0)
	default:
		slog.Info(fmt.Sprintf("job %d (%s): started pipeline %d and waits for it", j.ID, j.Name, child.ID))
		changed = s.settle(child) // it may be over already, e.g. only manual jobs
	}
	s.mu.Unlock()
	s.reportAll(changed)
}

// settle finishes the trigger job that waits for p (strategy: depend) once p is over. Call it with the lock held.
func (s *Server) settle(p *pipeline.Pipeline) []change {
	j := s.jobs[p.ParentJob]
	if j == nil || j.State != pipeline.Running || j.Spec.Trigger == nil || j.Spec.Trigger.Strategy != "depend" {
		return nil
	}
	switch p.Status() {
	case pipeline.Success:
		return s.finish(j, pipeline.Success, "", 0)
	case pipeline.Failed:
		return s.finish(j, pipeline.Failed, "downstream_pipeline_failure", 0)
	case pipeline.Skipped:
		return s.finish(j, pipeline.Skipped, "", 0)
	case pipeline.Canceled:
		return s.finish(j, pipeline.Canceled, "", 0)
	}
	return nil
}

// Cancel stops a pending, scheduled or running job; the jobs after it are skipped.
func (s *Server) Cancel(id int64) error {
	s.mu.Lock()
	j := s.jobs[id]
	if j == nil || !pipeline.Active(j.State) || j.State == pipeline.Canceling {
		s.mu.Unlock()
		return fmt.Errorf("job %d is not pending, scheduled or running", id)
	}
	changed := s.cancel(j)
	changed = append(changed, s.advance(j.Pipeline)...)
	changed = append(changed, s.settle(j.Pipeline)...)
	s.mu.Unlock()
	slog.Info(fmt.Sprintf("job %d (%s) canceled", j.ID, j.Name))
	s.reportAll(changed)
	return nil
}

// CancelPipeline stops every pending and running job of pipeline id and of the pipelines it triggered.
// Manual jobs stay as they are, as in GitLab.
func (s *Server) CancelPipeline(id int64) error {
	s.mu.Lock()
	p := s.pipelinesMap[id]
	if p == nil || !pipeline.Active(p.Status()) {
		s.mu.Unlock()
		return fmt.Errorf("pipeline %d is not running", id)
	}
	changed := s.cancelAll(p)
	s.mu.Unlock()
	slog.Info(fmt.Sprintf("pipeline %d canceled", id))
	s.reportAll(changed)
	return nil
}

// cancelAll cancels every active job of p, then lets the rest of p settle. Call it with the lock held.
func (s *Server) cancelAll(p *pipeline.Pipeline) []change {
	var changed []change
	for _, j := range p.Current() {
		if pipeline.Active(j.State) && j.State != pipeline.Canceling {
			changed = append(changed, s.cancel(j)...)
		}
	}
	changed = append(changed, s.advance(p)...)
	return append(changed, s.settle(p)...)
}

// cancel stops one job without moving the pipeline on. A running job keeps running until its runner
// hears of it; a trigger job takes its downstream pipeline with it. Call it with the lock held.
func (s *Server) cancel(j *pipeline.Job) []change {
	if j.State == pipeline.Running && j.Spec.Trigger == nil {
		j.State = pipeline.Canceling
		s.save(j)
		return []change{{j, pipeline.Canceling}}
	}
	j.State, j.Finished = pipeline.Canceled, time.Now()
	s.save(j)
	changed := []change{{j, pipeline.Canceled}}
	for _, d := range s.pipelines {
		if d.ParentJob == j.ID && pipeline.Active(d.Status()) {
			changed = append(changed, s.cancelAll(d)...)
		}
	}
	return changed
}

// readArtifactFile reads one file from the archive a job of p uploaded, for include:artifact.
func (s *Server) readArtifactFile(p *pipeline.Pipeline, job, path string) ([]byte, error) {
	s.mu.Lock()
	j := p.Job(job)
	ok := j != nil && j.Archive() != nil
	var id int64
	if j != nil {
		id = j.ID
	}
	s.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("job %s has no artifacts", job)
	}
	// Sized for a whole spool copy; ranged readers also time each request themselves.
	const readTimeout = 10 * time.Minute
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	f0, size, err := s.artifacts.Open(ctx, id, "archive")
	if err != nil {
		return nil, err
	}
	timedOut := func(err error) error {
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("reading the artifacts of %s timed out after %s", job, readTimeout)
		}
		return err
	}
	defer f0.Close()
	// zip needs random access: a file or a ranged remote object reads in place, anything else is spooled.
	ra, ok := f0.(io.ReaderAt)
	if !ok {
		tmp, err := os.CreateTemp("", "gciwog-archive-*")
		if err != nil {
			return nil, err
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		if size, err = io.Copy(tmp, f0); err != nil {
			return nil, timedOut(err)
		}
		ra = tmp
	}
	zr, err := zip.NewReader(ra, size)
	if err != nil {
		return nil, timedOut(err)
	}
	f, err := zr.Open(strings.TrimPrefix(path, "/"))
	if err != nil {
		return nil, fmt.Errorf("%s is not in the artifacts of %s", path, job)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 1<<20))
	return data, timedOut(err)
}

// autoRetry follows retry: the job failed for a listed reason (and exit code) and has attempts left.
func autoRetry(j *pipeline.Job) bool {
	r := j.Spec.Retry
	if r == nil || j.Attempt > r.Max {
		return false
	}
	reason := j.FailureReason
	if reason == "" {
		reason = "unknown_failure"
	}
	if !slices.Contains(r.When, "always") && !slices.Contains(r.When, reason) {
		return false
	}
	return len(r.ExitCodes) == 0 || slices.Contains(r.ExitCodes, j.ExitCode)
}

// retry replaces a finished job with a new attempt right after it, run on behalf of actor (nil: the pipeline author). Call it with the lock held.
func (s *Server) retry(j *pipeline.Job, actor *forge.Author) (*pipeline.Job, error) {
	n := &pipeline.Job{
		ID: s.lastJobID + 1, Token: randToken(), Name: j.Name, Stage: j.Stage, Image: j.Image,
		Script: j.Script, After: j.After, Variables: j.Variables, Tags: j.Tags, State: pipeline.Pending,
		Pipeline: j.Pipeline, When: j.When, AllowFailure: j.AllowFailure, Needs: j.Needs, Spec: j.Spec,
		Attempt: j.Attempt + 1, Seen: time.Now(), Actor: actor,
	}
	if err := s.store.InsertJob(n); err != nil {
		return nil, err
	}
	s.lastJobID = n.ID
	s.index(n)
	j.Retried = true
	p := j.Pipeline
	i := slices.Index(p.Jobs, j)
	p.Jobs = slices.Insert(p.Jobs, i+1, n)
	s.save(j) // after n is in p.Jobs, so the stored pipeline status counts it
	slog.Info(fmt.Sprintf("job %d (%s): retried as job %d, attempt %d", j.ID, j.Name, n.ID, n.Attempt))
	return n, nil
}

// Retry runs a finished job again. Jobs skipped because of it get another chance.
func (s *Server) Retry(id int64, actor *forge.Author) error {
	s.mu.Lock()
	j := s.jobs[id]
	if j == nil || j.Retried || pipeline.Active(j.State) || j.State == pipeline.Manual || j.Pipeline.Error != "" {
		s.mu.Unlock()
		return fmt.Errorf("job %d cannot be retried now", id)
	}
	n, err := s.retry(j, actor)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	changed := []change{{n, pipeline.Pending}}
	for _, o := range j.Pipeline.Current() {
		if o.State == pipeline.Skipped {
			o.State = pipeline.Pending // advance skips it again if it still should be
			s.save(o)
			changed = append(changed, change{o, pipeline.Pending})
		}
	}
	changed = append(changed, s.advance(j.Pipeline)...)
	s.mu.Unlock()
	s.reportAll(changed)
	return nil
}
