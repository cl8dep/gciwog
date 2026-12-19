// Package pipeline holds the pipeline model and the .gitlab-ci.yml parser.
package pipeline

import (
	"slices"
	"time"

	"gciwog/internal/forge"
)

// Delayed is the when: of a job that starts start_in after its upstream is over.
const Delayed = "delayed"

// Job states.
const (
	Pending = "pending"
	Running = "running"
	Success = "success"
	Failed  = "failed"
	Skipped = "skipped"
	Manual  = "manual" // waits for someone to start it
	// Scheduled is a delayed job waiting for its run_at; it becomes Pending then, or when someone starts it.
	Scheduled = "scheduled"
	// Canceling is a running job told to stop; it is Canceled once its runner confirms.
	Canceling = "canceling"
	Canceled  = "canceled"
)

type Job struct {
	ID        int64
	Token     string // authenticates the runner on this job's endpoints
	Name      string
	Stage     string
	Image     string
	Script    []string // before_script + script, as GitLab sends them
	After     []string
	Variables map[string]string
	Tags      []string // a runner must have all of them
	State     string
	Trace     []byte
	Started   time.Time
	RunAt     time.Time // when a scheduled job starts
	Finished  time.Time
	Pipeline  *Pipeline
	RunnerID  int64     // the runner that took the job
	Seen      time.Time // last request from its runner; not persisted

	FailureReason string // as reported by the runner, e.g. script_failure
	ExitCode      int
	LogExpired    bool // the log was deleted by the retention policy

	When         string // on_success, on_failure, always or manual
	AllowFailure bool
	Attempt      int    // 1, then 2, 3, ... for each retry
	Retried      bool   // a later attempt replaced it
	Group        string // the definition a parallel job comes from; only used while parsing
	Needs        []Need // nil: waits for every earlier stage; empty: starts at once
	Spec         Spec
	Artifacts    []Artifact    // what the runner uploaded
	Actor        *forge.Author // who started it by hand (play or retry), whose access counts instead of the pipeline author's; not persisted
	Fetch        []*Job        // jobs of other pipelines it was cleared to download from when it started; not persisted
}

// Warning is a failure that was allowed: GitLab shows it as a warning and the pipeline passes.
func (j *Job) Warning() bool {
	return j.State == Failed && (j.AllowFailure || slices.Contains(j.Spec.AllowExitCodes, j.ExitCode))
}

type Need struct {
	Job       string     `json:"job"`
	Artifacts bool       `json:"artifacts"`
	Optional  bool       `json:"optional,omitempty"`
	Pipeline  int64      `json:"pipeline,omitempty"` // needs:pipeline:job, a pipeline of the same parent-child hierarchy; 0 for the job's own pipeline
	Project   string     `json:"project,omitempty"`  // needs:project, with Ref: the latest successful run of Job there
	Ref       string     `json:"ref,omitempty"`
	instances [][]string // needs:parallel:matrix values, expanded to job names while parsing
}

// Remote tells whether the need points outside the job's own pipeline.
func (n Need) Remote() bool { return n.Pipeline != 0 || n.Project != "" }

type Retry struct {
	Max       int      `json:"max"`
	When      []string `json:"when"`
	ExitCodes []int    `json:"exit_codes"`
}

// Trigger runs another pipeline: a child pipeline from Include, or the pipeline of another Project.
type Trigger struct {
	Project         string `json:"project,omitempty"`
	Branch          string `json:"branch,omitempty"`
	Include         string `json:"include,omitempty"` // the trigger:include entries, as an include: document
	Strategy        string `json:"strategy,omitempty"`
	ForwardYAML     bool   `json:"forward_yaml"`
	ForwardPipeline bool   `json:"forward_pipeline"`
}

// Spec is the part of a job that goes to the runner as is.
type Spec struct {
	Image              map[string]any      `json:"image"`
	Services           []map[string]any    `json:"services"`
	Cache              []map[string]any    `json:"cache"`
	Artifacts          []map[string]any    `json:"artifacts"`
	Timeout            int                 `json:"timeout"`      // seconds
	Dependencies       []string            `json:"dependencies"` // nil: every earlier job, or the needs
	Environment        string              `json:"environment"`
	Retry              *Retry              `json:"retry,omitempty"`
	AllowExitCodes     []int               `json:"allow_exit_codes,omitempty"`
	Trigger            *Trigger            `json:"trigger,omitempty"`
	StartIn            int                 `json:"start_in,omitempty"`            // seconds, for when: delayed
	ManualConfirmation string              `json:"manual_confirmation,omitempty"` // asked before a manual job is played
	Interruptible      bool                `json:"interruptible,omitempty"`
	Release            *forge.Release      `json:"release,omitempty"`
	ResourceGroup      string              `json:"resource_group,omitempty"`
	Raw                []string            `json:"raw,omitempty"`       // variables with expand: false, sent unexpanded
	IDTokens           map[string][]string `json:"id_tokens,omitempty"` // variable name: audiences of its OIDC token
}

// Apply sets the pipeline's jobs and workflow settings from c.
func (p *Pipeline) Apply(c *Config) {
	p.Jobs, p.Name, p.AutoCancel = c.Jobs, c.Name, c.AutoCancel
}

// Config is a parsed .gitlab-ci.yml: its jobs and the workflow settings for the pipeline.
type Config struct {
	Jobs       []*Job
	Name       string // workflow:name, with variables expanded
	AutoCancel AutoCancel
}

// AutoCancel is workflow:auto_cancel. Empty fields mean GitLab's defaults: conservative and none.
type AutoCancel struct {
	OnNewCommit  string `json:"on_new_commit,omitempty"`  // conservative, interruptible or none
	OnJobFailure string `json:"on_job_failure,omitempty"` // none or all
}

// Artifact is a file the runner uploaded: the zip archive or one report.
type Artifact struct {
	Type     string    `json:"type"` // archive, junit, sast, ...
	Format   string    `json:"format"`
	Filename string    `json:"filename"`
	Size     int64     `json:"size"`
	ExpireAt time.Time `json:"expire_at"`
}

// Archive returns the uploaded zip archive, if any.
func (j *Job) Archive() *Artifact {
	for i := range j.Artifacts {
		if j.Artifacts[i].Type == "archive" {
			return &j.Artifacts[i]
		}
	}
	return nil
}

type Pipeline struct {
	ID         int64
	ForgeName  string      // empty when started locally
	Forge      forge.Forge // nil when started locally
	Event      forge.Event
	CloneURL   string
	Error      string // config or forge error; the pipeline has no jobs then
	Created    time.Time
	Ready      bool              // pending statuses were sent, so jobs may start
	Jobs       []*Job            // retried attempts stay, marked Retried
	Source     string            // push, merge_request_event, web, trigger, parent_pipeline (child) or pipeline (multi-project)
	ParentJob  int64             // the trigger job that started it, 0 for none
	Variables  map[string]string // pipeline variables, e.g. forwarded by a trigger job
	Name       string            // workflow:name
	AutoCancel AutoCancel        // workflow:auto_cancel
	Prefix     string            // commit status prefix for a child pipeline; not persisted
	// Approval is Waiting or Approved for a merge request from a fork that needs someone to run it, else empty.
	Approval string
}

// Approval states of a pipeline from a fork.
const (
	Waiting  = "waiting"
	Approved = "approved"
)

// Trusted tells whether p may use the admin's variables and secrets and start other projects' pipelines:
// it does not come from a fork, or someone with write access ran it.
func (p *Pipeline) Trusted() bool {
	return p.Event.Fork == "" || p.Approval == Approved
}

// Current returns the jobs that count: every job but the attempts that were retried.
func (p *Pipeline) Current() []*Job {
	var out []*Job
	for _, j := range p.Jobs {
		if !j.Retried {
			out = append(out, j)
		}
	}
	return out
}

func (p *Pipeline) Status() string {
	if p.Error != "" {
		return Failed
	}
	if p.Approval == Waiting {
		return Manual
	}
	if len(p.Jobs) == 0 {
		return Skipped // only an approved pipeline from a fork can be left with nothing to run
	}
	return status(p.Current())
}

// JobByID returns the job with that ID, retried attempts included, or nil.
func (p *Pipeline) JobByID(id int64) *Job {
	for _, j := range p.Jobs {
		if j.ID == id {
			return j
		}
	}
	return nil
}

// Job returns the current attempt of the job called name, or nil.
func (p *Pipeline) Job(name string) *Job {
	for _, j := range p.Jobs {
		if j.Name == name && !j.Retried {
			return j
		}
	}
	return nil
}

// Stage groups the jobs of one stage, in pipeline order.
type Stage struct {
	Name string
	Jobs []*Job
}

func (s Stage) Status() string { return status(s.Jobs) }

func (p *Pipeline) Stages() []Stage {
	var out []Stage
	for _, j := range p.Current() {
		if len(out) == 0 || out[len(out)-1].Name != j.Stage {
			out = append(out, Stage{Name: j.Stage})
		}
		out[len(out)-1].Jobs = append(out[len(out)-1].Jobs, j)
	}
	return out
}

// Span returns when the first job started and the last one finished; zero values when unknown.
func (p *Pipeline) Span() (start, end time.Time) {
	for _, j := range p.Jobs {
		if !j.Started.IsZero() && (start.IsZero() || j.Started.Before(start)) {
			start = j.Started
		}
		if j.Finished.After(end) {
			end = j.Finished
		}
	}
	if Active(p.Status()) {
		end = time.Time{}
	}
	return start, end
}

// status aggregates job states the way GitLab does for pipelines and stages.
func status(jobs []*Job) string {
	seen := map[string]bool{}
	for _, j := range jobs {
		switch {
		case j.Warning():
			seen[Success] = true
		case j.State == Manual && j.AllowFailure: // optional manual jobs never hold anything up
		default:
			seen[j.State] = true
		}
	}
	switch {
	case len(seen) == 0 && len(jobs) > 0:
		return Manual
	case seen[Running], seen[Canceling], seen[Scheduled], seen[Pending] && (seen[Success] || seen[Failed] || seen[Canceled]):
		return Running
	case seen[Failed]:
		return Failed
	case seen[Manual]:
		return Manual
	case seen[Canceled]:
		return Canceled
	case seen[Pending]:
		return Pending
	case seen[Skipped] && !seen[Success]:
		return Skipped
	}
	return Success
}

// Active reports whether a state can still change.
func Active(state string) bool {
	return state == Pending || state == Running || state == Canceling || state == Scheduled
}
