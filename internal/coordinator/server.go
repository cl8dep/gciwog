// Package coordinator turns forge webhooks into pipelines, hands their jobs to
// gitlab-runner through the GitLab job API and reports results back to the forge.
package coordinator

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"gciwog/internal/artifacts"
	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
	"gciwog/internal/store"
	"github.com/gin-gonic/gin"
)

// ConfigPath is where pipelines are read from in each repo.
const ConfigPath = ".gitlab-ci.yml"

type Options struct {
	PublicURL    string
	ArtifactsDir string                 // disk location of artifacts, used when Artifacts is nil
	Artifacts    artifacts.Store        // where uploaded artifacts are kept; nil means disk under ArtifactsDir
	Forges       map[string]forge.Forge // name used in /hooks/{name} -> implementation
	Store        *store.Store
	// CanRead tells whether a signed-in person can read a repository, for needs:project. Nil when nobody signs in.
	CanRead func(forge, login, repo string) bool
}

type Server struct {
	publicURL string
	signer    *rsa.PrivateKey // signs jobs' ID tokens; nil without secret_key
	kid       string
	artifacts artifacts.Store
	jobLocks  sync.Map // job id -> *sync.Mutex, serializes uploads with expiry of one job
	forges    map[string]forge.Forge
	canRead   func(forge, login, repo string) bool
	store     *store.Store

	// shortcut: everything, logs included, is kept in memory as well as in the store;
	// bounded by log retention; page from the store when memory pressure demands it.
	mu             sync.Mutex
	pipelines      []*pipeline.Pipeline
	pipelinesMap   map[int64]*pipeline.Pipeline
	jobs           map[int64]*pipeline.Job
	tokens         map[string]*pipeline.Job // running or not, by job token
	lastPipelineID int64
	lastJobID      int64
	runnersMu      sync.Mutex
	contactSaved   map[int64]time.Time // by runner ID: when its contact was last saved

	bcast logBroadcaster
	bus   eventBus

	timer   *time.Timer // fires scheduled jobs; guarded by mu
	timerAt time.Time   // when timer fires; zero when it is not set
}

// Event is a typed coordinator event pushed to global SSE subscribers.
type Event struct {
	Kind string `json:"kind"` // "pipeline" | "job" | "runner"
	Data any    `json:"data"`
}

type pipelineEvent struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
}

type jobEvent struct {
	ID         int64  `json:"id"`
	PipelineID int64  `json:"pipeline_id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
}

type runnerEvent struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	LastContact string `json:"last_contact"` // RFC3339
}

// eventBus fans out coordinator events to global SSE subscribers.
type eventBus struct {
	mu   sync.Mutex
	subs []chan Event
}

func (b *eventBus) subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 32)
	b.mu.Lock()
	b.subs = append(b.subs, ch)
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		b.subs = slices.DeleteFunc(b.subs, func(c chan Event) bool { return c == ch })
		b.mu.Unlock()
		close(ch)
	}
}

// publish sends an event to all subscribers. Safe to call with the main mutex held.
func (b *eventBus) publish(kind string, data any) {
	ev := Event{Kind: kind, Data: data}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, ch := range b.subs {
		select {
		case ch <- ev:
		default: // slow subscriber: drop rather than block
		}
	}
}

// logBroadcaster fans out per-job log notifications to SSE subscribers.
// Its own mutex is always taken after the main server mutex when both are needed.
type logBroadcaster struct {
	mu   sync.Mutex
	subs map[int64][]chan struct{}
}

func (b *logBroadcaster) subscribe(jobID int64) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	b.mu.Lock()
	if b.subs == nil {
		b.subs = make(map[int64][]chan struct{})
	}
	b.subs[jobID] = append(b.subs[jobID], ch)
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		list := b.subs[jobID]
		for i, c := range list {
			if c == ch {
				b.subs[jobID] = append(list[:i], list[i+1:]...)
				break
			}
		}
		b.mu.Unlock()
	}
}

// notify signals all SSE subscribers for jobID that new data is available.
// Safe to call with the main mutex held.
func (b *logBroadcaster) notify(jobID int64) {
	b.mu.Lock()
	list := b.subs[jobID]
	b.mu.Unlock()
	for _, ch := range list {
		select {
		case ch <- struct{}{}:
		default: // subscriber already has a pending notification
		}
	}
}

// close signals all SSE subscribers for jobID that the job is done and cleans up.
// Safe to call with the main mutex held.
func (b *logBroadcaster) close(jobID int64) {
	b.mu.Lock()
	list := b.subs[jobID]
	delete(b.subs, jobID)
	b.mu.Unlock()
	for _, ch := range list {
		close(ch)
	}
}

// New creates a coordinator and loads the pipelines saved in the store.
func New(o Options) (*Server, error) {
	if o.Artifacts == nil {
		o.Artifacts = artifacts.Disk{Dir: o.ArtifactsDir}
	}
	s := &Server{
		publicURL: o.PublicURL, artifacts: o.Artifacts, forges: o.Forges, canRead: o.CanRead,
		store: o.Store, jobs: map[int64]*pipeline.Job{}, tokens: map[string]*pipeline.Job{}, pipelinesMap: map[int64]*pipeline.Pipeline{}, contactSaved: map[int64]time.Time{},
	}
	switch key, err := o.Store.SigningKey(); {
	case errors.Is(err, store.ErrNoSecretKey):
	case err != nil:
		slog.Info(fmt.Sprintf("id_tokens are disabled: %v", err))
	default:
		s.signer, s.kid = key, thumbprint(&key.PublicKey)
	}
	ps, err := o.Store.Load()
	if err != nil {
		return nil, fmt.Errorf("loading pipelines: %w", err)
	}
	for _, p := range ps {
		p.Forge = s.forges[p.ForgeName]
		if p.ForgeName != "" && p.Forge == nil {
			slog.Info(fmt.Sprintf("pipeline %d: forge %q is not configured, its jobs will not run", p.ID, p.ForgeName))
		}
		// A crash may have left a pipeline between saving and sending pending statuses.
		p.Ready = true
		if err := s.store.UpdatePipelineStatus(p.ID, p.Status()); err != nil { // fills in rows saved before the column existed
			return nil, err
		}
		for _, j := range p.Jobs {
			s.index(j)
			s.lastJobID = max(s.lastJobID, j.ID)
			j.Seen = time.Now() // give a running job's runner time to report again before it counts as lost
		}
		s.pipelinesMap[p.ID] = p
		s.lastPipelineID = max(s.lastPipelineID, p.ID)
	}
	s.pipelines = ps
	for _, p := range ps {
		if p.Source == "parent_pipeline" {
			if t := s.jobs[p.ParentJob]; t != nil {
				p.Prefix = prefix(t.Pipeline) + t.Name + "/"
			}
		}
	}
	// A trigger job that was running when the server stopped may not have made its pipeline yet.
	for _, j := range s.jobs {
		if j.Spec.Trigger != nil && j.State == pipeline.Running && !slices.ContainsFunc(ps, func(p *pipeline.Pipeline) bool { return p.ParentJob == j.ID }) {
			j.State = pipeline.Pending
			s.save(j)
		}
	}
	s.mu.Lock() // advance may start trigger jobs, which take the lock
	for _, p := range ps {
		s.advance(p)
	}
	for _, j := range s.jobs {
		if j.State == pipeline.Scheduled {
			s.arm(j.RunAt) // a time already past fires at once
		}
	}
	s.mu.Unlock()
	slog.Info(fmt.Sprintf("loaded %d pipelines, %d jobs", len(ps), len(s.jobs)))
	return s, nil
}

// save persists a job's state. Call it with the lock held.
func (s *Server) save(j *pipeline.Job) {
	if err := s.store.UpdateJob(j); err != nil {
		slog.Info(fmt.Sprintf("job %d: saving state: %v", j.ID, err))
	}
	if err := s.store.UpdatePipelineStatus(j.Pipeline.ID, j.Pipeline.Status()); err != nil {
		slog.Info(fmt.Sprintf("pipeline %d: saving status: %v", j.Pipeline.ID, err))
	}
}

// ExpireDeliveries deletes delivery records received before cutoff.
func (s *Server) ExpireDeliveries(cutoff time.Time) error {
	return s.store.ExpireDeliveries(cutoff)
}

// ExpireLogs deletes the logs and artifacts of jobs that finished before cutoff.
func (s *Server) ExpireLogs(cutoff time.Time) error {
	s.mu.Lock()
	ids, err := s.store.ExpireLogs(cutoff)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	for _, id := range ids {
		if j := s.jobs[id]; j != nil {
			j.Trace, j.LogExpired = nil, true
		}
	}
	// Every expired job that still lists artifacts, so a delete that failed before is retried by the next sweep.
	var withFiles []*pipeline.Job
	for _, j := range s.jobs {
		if j.LogExpired && len(j.Artifacts) > 0 {
			withFiles = append(withFiles, j)
		}
	}
	s.mu.Unlock()
	// Object storage may be remote, so its calls run without the lock.
	var gone []*pipeline.Job
	for _, j := range withFiles {
		unlock := s.lockJobArtifacts(j.ID)
		err := s.artifacts.DeleteJob(j.ID)
		unlock()
		if err != nil {
			slog.Info(fmt.Sprintf("job %d: deleting artifacts: %v", j.ID, err))
			continue
		}
		gone = append(gone, j)
	}
	s.mu.Lock()
	for _, j := range gone {
		j.Artifacts = nil
		s.save(j)
	}
	s.mu.Unlock()
	if len(ids) > 0 {
		slog.Info(fmt.Sprintf("expired the logs of %d jobs finished before %s", len(ids), cutoff.Format(time.DateTime)))
	}
	return nil
}

// Routes registers the runner API and the forge webhooks.
func (s *Server) Routes(rt gin.IRouter) {
	s.runnerAPI(rt.Group("/api/v4"))
	s.oidcRoutes(rt)
	rt.POST("/hooks/:forge", s.webhook)
}

// Read gives fn a consistent view of all pipelines and jobs. fn must not keep references
// or call back into the server.
func (s *Server) Read(fn func(pipelines []*pipeline.Pipeline, jobs map[int64]*pipeline.Job)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s.pipelines, s.jobs)
}

// Add assigns IDs, saves and queues a pipeline.
func (s *Server) Add(p *pipeline.Pipeline) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastPipelineID++
	p.ID = s.lastPipelineID
	if err := s.addJobs(p, s.store.InsertPipeline); err != nil {
		return fmt.Errorf("saving pipeline: %w", err)
	}
	s.pipelines = append(s.pipelines, p)
	s.pipelinesMap[p.ID] = p
	s.advance(p) // first-stage manual jobs, and jobs with nothing upstream that do not run
	slog.Info(fmt.Sprintf("pipeline %d: %s@%s %.8s, %d jobs %s", p.ID, p.Event.Repo, p.Event.Ref, p.Event.Sha, len(p.Jobs), p.Error))
	s.bus.publish("pipeline", pipelineEvent{ID: p.ID, Status: p.Status()})
	for _, j := range p.Jobs {
		s.bus.publish("job", jobEvent{ID: j.ID, PipelineID: p.ID, Name: j.Name, Status: j.State})
	}
	return nil
}

// addJobs numbers p's jobs, saves p with them, and indexes them once saved. Call it with the lock held.
func (s *Server) addJobs(p *pipeline.Pipeline, save func(*pipeline.Pipeline) error) error {
	nextID := s.lastJobID
	for _, j := range p.Jobs {
		nextID++
		j.ID, j.Token, j.Pipeline = nextID, randToken(), p
	}
	if err := save(p); err != nil {
		return err
	}
	s.lastJobID = nextID
	for _, j := range p.Jobs {
		s.index(j)
	}
	return nil
}

func (s *Server) webhook(c *gin.Context) {
	w, r, name := c.Writer, c.Request, c.Param("forge")
	f := s.forges[name]
	if f == nil {
		http.NotFound(w, r)
		return
	}

	body, _ := io.ReadAll(io.LimitReader(r.Body, 25<<20))
	r.Body = io.NopCloser(bytes.NewReader(body))

	d := &store.Delivery{
		ReceivedAt: time.Now(),
		Forge:      name,
		Headers:    webhookHeaders(r),
		Payload:    string(body),
	}

	ev, err := f.ParseWebhook(r)
	if err != nil {
		slog.Info(fmt.Sprintf("webhook %s rejected: %v", name, err))
		d.Status = store.DeliveryRejected
		d.Error = err.Error()
		s.store.InsertDelivery(d)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	if ev == nil {
		d.Status = store.DeliveryIgnored
		s.store.InsertDelivery(d)
		w.WriteHeader(http.StatusAccepted)
		return
	}

	d.Repo = ev.Repo
	d.Event = ev.EventType()
	d.Ref = ev.Ref
	d.Sha = ev.Sha
	d.Status = store.DeliveryAccepted
	s.store.InsertDelivery(d)
	if org, repo, ok := strings.Cut(ev.Repo, "/"); ok {
		s.store.RegisterRepo(name, org, repo, ev.Scope)
	}

	w.WriteHeader(http.StatusAccepted)
	go s.start(name, f, *ev, d.ID) //nolint:errcheck
}

// webhookHeaders returns the relevant request headers as a JSON string.
func webhookHeaders(r *http.Request) string {
	keep := []string{
		"X-Forgejo-Event", "X-Gitea-Event", "X-GitHub-Event",
		"X-Hub-Signature-256", "X-Forgejo-Signature", "X-Gitea-Signature",
		"X-Gitlab-Event", "Content-Type", "User-Agent",
	}
	m := make(map[string]string, len(keep))
	for _, k := range keep {
		if v := r.Header.Get(k); v != "" {
			m[k] = v
		}
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func (s *Server) start(name string, f forge.Forge, ev forge.Event, deliveryID int64) {
	p := &pipeline.Pipeline{ForgeName: name, Forge: f, Event: ev, Created: time.Now(), Source: "push"}
	switch {
	case ev.MergeRequest != nil:
		p.Source = "merge_request_event"
	case !ev.Tag: // tags have no merge requests
		open, err := f.OpenMergeRequests(ev)
		if err != nil {
			slog.Info(fmt.Sprintf("%s@%s: open merge requests: %v", ev.Repo, ev.Ref, err)) // CI_OPEN_MERGE_REQUESTS stays unset
		}
		p.Event.OpenMergeRequests = open
	}
	if ev.Fork != "" && !s.forkAllowed(p, deliveryID) {
		return
	}
	data, _, err := readConfig(f, ev)
	if errors.Is(err, forge.ErrNotFound) {
		slog.Info(fmt.Sprintf("%s@%.8s has no pipeline file (%s), skipping", ev.Repo, ev.Sha, strings.Join(configPaths, ", ")))
		return
	}
	if err == nil {
		var cfg *pipeline.Config
		if cfg, err = pipeline.ParseConfig(data, s.parseContext(p, f)); err == nil {
			p.Apply(cfg)
		}
	}
	if errors.Is(err, pipeline.ErrFiltered) {
		slog.Info(fmt.Sprintf("%s@%.8s: %v", ev.Repo, ev.Sha, err))
		return
	}
	if err != nil {
		p.Error = err.Error()
	}
	if err := s.launch(p); err != nil {
		slog.Info(fmt.Sprintf("%s@%.8s: %v", ev.Repo, ev.Sha, err))
		return
	}
	s.store.UpdateDeliveryPipeline(deliveryID, p.ID)
}

// index makes j findable by ID and by token. Call it with the lock held.
func (s *Server) index(j *pipeline.Job) {
	s.jobs[j.ID] = j
	if j.Token != "" {
		s.tokens[j.Token] = j
	}
}

// upstream is what j waits for: its needs, or every job of the earlier stages.
func upstream(j *pipeline.Job) []*pipeline.Job {
	var out []*pipeline.Job
	if j.Needs != nil {
		for _, n := range j.Needs {
			if o := j.Pipeline.Job(n.Job); o != nil && !n.Remote() {
				out = append(out, o)
			}
		}
		return out
	}
	for _, o := range j.Pipeline.Current() {
		if o.Stage == j.Stage { // jobs are ordered by stage
			break
		}
		out = append(out, o)
	}
	return out
}

// gate reports whether everything j waits for is over, whether any of it failed, and whether any was canceled.
// A manual job holds up later stages unless it may fail, and always holds up the jobs that need it.
func gate(j *pipeline.Job) (done, failed, canceled bool) {
	for _, o := range upstream(j) {
		switch {
		case pipeline.Active(o.State):
			return false, false, false
		case o.State == pipeline.Manual && (!o.AllowFailure || j.Needs != nil):
			return false, false, false
		case o.State == pipeline.Failed && !o.AllowFailure:
			failed = true
		case o.State == pipeline.Skipped && j.Needs != nil:
			failed = true // what it needs never ran
		case o.State == pipeline.Canceled:
			canceled = true
		}
	}
	return true, failed, canceled
}

type change struct {
	job   *pipeline.Job
	state string
}

func states(jobs []*pipeline.Job) []change {
	out := make([]change, len(jobs))
	for i, j := range jobs {
		out[i] = change{j, j.State}
	}
	return out
}

// advance settles the pending jobs whose upstream is over: by their when:, they stay pending
// to run, wait for someone to start them, or are skipped. Call it with the lock held.
func (s *Server) advance(p *pipeline.Pipeline) (changed []change) {
	for again := true; again; {
		again = false
		for _, j := range p.Current() {
			if j.State != pipeline.Pending {
				continue
			}
			done, failed, canceled := gate(j)
			if !done {
				continue
			}
			// A canceled job did not fail: on_failure jobs do not run for it, on_success ones do not either.
			next := ""
			switch j.When {
			case "on_success":
				if failed || canceled {
					next = pipeline.Skipped
				}
			case "on_failure":
				if !failed {
					next = pipeline.Skipped
				}
			case pipeline.Manual:
				next = pipeline.Manual
				if failed || canceled {
					next = pipeline.Skipped
				}
			case pipeline.Delayed:
				next = pipeline.Scheduled
				if failed || canceled {
					next = pipeline.Skipped
				}
			}
			switch {
			case next != "":
				j.State = next
				if next == pipeline.Scheduled {
					j.RunAt = time.Now().Add(time.Duration(j.Spec.StartIn) * time.Second)
					s.arm(j.RunAt)
				}
				s.save(j)
				changed = append(changed, change{j, next})
				again = true
			case j.Spec.Trigger != nil && p.Ready:
				changed = append(changed, s.startTrigger(j))
			}
		}
	}
	return changed
}

// next returns a pending job that runner r can take and whose upstream is over. Call it with the lock held.
func (s *Server) next(r *store.Runner) *pipeline.Job {
	for _, p := range s.pipelines {
		if !p.Ready || (p.ForgeName != "" && p.Forge == nil) {
			continue
		}
		for _, j := range p.Current() {
			if j.State != pipeline.Pending || j.Spec.Trigger != nil || !canRun(r, j) {
				continue
			}
			if j.Spec.ResourceGroup != "" {
				occupied := false
			outer:
				for _, p2 := range s.pipelines {
					for _, j2 := range p2.Current() {
						if j2.ID != j.ID &&
							j2.Spec.ResourceGroup == j.Spec.ResourceGroup &&
							j2.State == pipeline.Running {
							occupied = true
							break outer
						}
					}
				}
				if occupied {
					continue
				}
			}
			if done, _, _ := gate(j); done {
				return j
			}
		}
	}
	return nil
}

// canRun follows GitLab: the runner needs every tag of the job, and untagged jobs need run_untagged.
func canRun(r *store.Runner, j *pipeline.Job) bool {
	if len(j.Tags) == 0 {
		return r.RunUntagged
	}
	for _, t := range j.Tags {
		if !slices.Contains(r.Tags, t) {
			return false
		}
	}
	return true
}

// finish records a job's final state and settles what depended on it. Call it with the lock
// held and report the returned changes to the forge after releasing it.
func (s *Server) finish(j *pipeline.Job, state, reason string, exitCode int) []change {
	j.State, j.Finished = state, time.Now()
	j.FailureReason, j.ExitCode = reason, exitCode
	s.save(j)
	s.bcast.close(j.ID)
	out := []change{{j, state}}
	retried := false
	if state == pipeline.Failed && autoRetry(j) {
		if n, err := s.retry(j, j.Actor); err != nil {
			slog.Info(fmt.Sprintf("job %d: retry: %v", j.ID, err))
		} else {
			out = append(out, change{n, pipeline.Pending})
			retried = true
		}
	}
	if state == pipeline.Failed && !retried && !j.Warning() && j.Pipeline.AutoCancel.OnJobFailure == "all" {
		slog.Info(fmt.Sprintf("job %d (%s) failed, canceling pipeline %d (auto_cancel:on_job_failure)", j.ID, j.Name, j.Pipeline.ID))
		out = append(out, s.cancelAll(j.Pipeline)...)
	}
	out = append(out, s.advance(j.Pipeline)...)
	return append(out, s.settle(j.Pipeline)...)
}

// Close stops the timer that starts scheduled jobs.
func (s *Server) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timer != nil {
		s.timer.Stop()
	}
}

// arm makes the timer fire at or before at. Call it with the lock held.
func (s *Server) arm(at time.Time) {
	if !s.timerAt.IsZero() && !at.Before(s.timerAt) {
		return
	}
	s.timerAt = at
	if s.timer == nil {
		s.timer = time.AfterFunc(time.Until(at), s.fireScheduled)
	} else {
		s.timer.Reset(time.Until(at))
	}
}

// fireScheduled starts the scheduled jobs whose time has come and arms the timer for the next one.
func (s *Server) fireScheduled() {
	var out []change
	s.mu.Lock()
	s.timerAt = time.Time{}
	now := time.Now()
	for _, j := range s.jobs {
		switch {
		case j.State != pipeline.Scheduled:
		case j.RunAt.After(now):
			s.arm(j.RunAt)
		default:
			out = append(out, s.unschedule(j)...)
		}
	}
	s.mu.Unlock()
	s.reportAll(out)
}

// unschedule moves a scheduled job on: it waits for a runner, or starts its pipeline if it is a trigger.
// Its upstream was over when it was scheduled. When becomes on_success, so a retry of a job that
// already ran its delay starts at once. Call it with the lock held.
func (s *Server) unschedule(j *pipeline.Job) []change {
	j.State, j.When, j.RunAt = pipeline.Pending, "on_success", time.Time{}
	s.save(j)
	slog.Info(fmt.Sprintf("job %d (%s) starts", j.ID, j.Name))
	return append([]change{{j, pipeline.Pending}}, s.advance(j.Pipeline)...)
}

// Play starts a manual job, or a scheduled one ahead of its time.
func (s *Server) Play(id int64, actor *forge.Author) error {
	s.mu.Lock()
	j := s.jobs[id]
	if j != nil && j.State == pipeline.Scheduled {
		j.Actor = actor
		changed := s.unschedule(j)
		s.mu.Unlock()
		s.reportAll(changed)
		return nil
	}
	if j == nil || j.State != pipeline.Manual {
		s.mu.Unlock()
		return fmt.Errorf("job %d is not waiting to be started", id)
	}
	j.Actor = actor
	j.State, j.When = pipeline.Pending, "on_success" // its upstream already passed
	s.save(j)
	slog.Info(fmt.Sprintf("job %d (%s) started by hand", j.ID, j.Name))
	if j.Spec.Trigger != nil {
		// A trigger job starts from advance, not when a runner asks, so only what advance did is reported.
		started := s.advance(j.Pipeline)
		s.mu.Unlock()
		s.reportAll(started)
		return nil
	}
	pid, pstatus := j.Pipeline.ID, j.Pipeline.Status()
	s.mu.Unlock()
	s.report(j, pipeline.Pending)
	s.bus.publish("job", jobEvent{ID: j.ID, PipelineID: pid, Name: j.Name, Status: pipeline.Pending})
	s.bus.publish("pipeline", pipelineEvent{ID: pid, Status: pstatus})
	return nil
}

// LostAfter is how long a running job may go without hearing from its runner.
const LostAfter = 10 * time.Minute

// FailLostJobs fails running jobs whose runner stopped reporting, e.g. because it was shut down.
func (s *Server) FailLostJobs() {
	var out []change
	s.mu.Lock()
	for _, j := range s.jobs {
		if j.Spec.Trigger != nil || time.Since(j.Seen) <= LostAfter {
			continue
		}
		switch j.State {
		case pipeline.Running:
			slog.Info(fmt.Sprintf("job %d (%s): no news from its runner for %s, failing it", j.ID, j.Name, LostAfter))
			out = append(out, s.finish(j, pipeline.Failed, "stuck_or_timeout_failure", 0)...)
		case pipeline.Canceling:
			out = append(out, s.finish(j, pipeline.Canceled, "", 0)...)
		}
	}
	s.mu.Unlock()
	s.reportAll(out)
}

// CreateRunner registers a runner and returns it with its token, which is not stored.
func (s *Server) CreateRunner(name string, tags []string, runUntagged bool) (store.Runner, string, error) {
	r, token, err := s.store.CreateRunner(name, tags, runUntagged)
	if err != nil {
		return store.Runner{}, "", err
	}
	slog.Info(fmt.Sprintf("runner %d (%s) created", r.ID, r.Name))
	return *r, token, nil
}

// DeleteRunner removes a runner; it gets 403 on its next request. Jobs it is running keep their job tokens.
func (s *Server) DeleteRunner(id int64) error {
	// Already gone, e.g. deleted from the command line meanwhile.
	if err := s.store.DeleteRunner(id); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	slog.Info(fmt.Sprintf("runner %d deleted", id))
	return nil
}

// Runners returns the registered runners, oldest first.
func (s *Server) Runners() ([]*store.Runner, error) { return s.store.Runners() }

// SubscribeTrace returns a channel that is signaled when new log data arrives for jobID
// and closed when the job ends. The caller must invoke the returned cancel func when done.
func (s *Server) SubscribeTrace(jobID int64) (<-chan struct{}, func()) {
	return s.bcast.subscribe(jobID)
}

// SubscribeEvents returns a channel that receives coordinator events and a cancel func.
func (s *Server) SubscribeEvents() (<-chan Event, func()) {
	return s.bus.subscribe()
}

// PublicURL is where runners and browsers reach this server.
func (s *Server) PublicURL() string { return s.publicURL }

func (s *Server) pipelineURL(p *pipeline.Pipeline) string {
	return fmt.Sprintf("%s/pipelines/%d", s.publicURL, p.ID)
}

func (s *Server) jobURL(j *pipeline.Job) string {
	return fmt.Sprintf("%s/jobs/%d", s.publicURL, j.ID)
}

// setStatus calls the forge. Never call it with the lock held.
// If the first attempt fails it retries twice in a goroutine with exponential backoff.
func (s *Server) setStatus(p *pipeline.Pipeline, st forge.Status) {
	if p.Forge == nil {
		return
	}
	if err := p.Forge.SetStatus(p.Event, st); err == nil {
		return
	}
	go func() {
		for _, d := range []time.Duration{2 * time.Second, 8 * time.Second} {
			time.Sleep(d)
			if err := p.Forge.SetStatus(p.Event, st); err == nil {
				return
			}
		}
		slog.Info(fmt.Sprintf("pipeline %d: status %s=%s failed after 3 attempts", p.ID, st.Context, st.State))
	}()
}

// report sends a job's state as a commit status. Allowed failures and optional manual jobs
// count as passed, as they do for the pipeline.
func (s *Server) report(j *pipeline.Job, state string) {
	desc := map[string]string{
		pipeline.Pending: "queued", pipeline.Running: "running", pipeline.Success: "passed",
		pipeline.Failed: "failed", pipeline.Skipped: "skipped", pipeline.Scheduled: "scheduled", pipeline.Canceling: "canceling", pipeline.Canceled: "canceled",
	}[state]
	switch {
	case state == pipeline.Failed && j.AllowFailure:
		state, desc = pipeline.Success, "failed, allowed to fail"
	case state == pipeline.Scheduled:
		state = pipeline.Pending
	case state == pipeline.Manual && j.AllowFailure:
		state, desc = pipeline.Success, "manual job, not started"
	case state == pipeline.Manual:
		state, desc = pipeline.Pending, "manual job, waiting to be started"
	}
	s.setStatus(j.Pipeline, forge.Status{Context: prefix(j.Pipeline) + j.Name, State: state, Description: desc, TargetURL: s.jobURL(j)})
}

func (s *Server) reportAll(cs []change) {
	s.mu.Lock() // pipeline statuses must not be read while a runner changes a job
	pstatus := map[int64]string{}
	for _, c := range cs {
		pstatus[c.job.Pipeline.ID] = c.job.Pipeline.Status()
	}
	s.mu.Unlock()
	seen := map[int64]bool{}
	for _, c := range cs {
		s.report(c.job, c.state)
		s.bus.publish("job", jobEvent{ID: c.job.ID, PipelineID: c.job.Pipeline.ID, Name: c.job.Name, Status: c.state})
		if !seen[c.job.Pipeline.ID] {
			seen[c.job.Pipeline.ID] = true
			s.bus.publish("pipeline", pipelineEvent{ID: c.job.Pipeline.ID, Status: pstatus[c.job.Pipeline.ID]})
		}
	}
}

func randToken() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}
