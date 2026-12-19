package api

import (
	"strings"
	"time"

	"gciwog/internal/pipeline"
	"gciwog/internal/store"
)

type User struct {
	Login    string `json:"login"`
	Name     string `json:"name"`
	Admin    bool   `json:"admin"`
	Local    bool   `json:"local"`     // Local mode: nobody signs in
	ReadOnly bool   `json:"read_only"` // Read-only mode: everyone is a guest who only reads
	Version  string `json:"version"`   // Version of the running server
}

type Author struct {
	ID     string `json:"id,omitempty"` // The forge's own ID
	Name   string `json:"name"`
	Avatar string `json:"avatar,omitempty"` // Image URL
}

type MergeRequest struct {
	IID          int    `json:"iid"`
	Title        string `json:"title"`
	URL          string `json:"url"`
	TargetBranch string `json:"target_branch"`
}

// PipelineRef is a pipeline mentioned from elsewhere.
type PipelineRef struct {
	ID     int64  `json:"id"`
	Repo   string `json:"repo"`
	Status string `json:"status"`
}

type Pipeline struct {
	ID           int64         `json:"id"`
	Title        string        `json:"title"` // workflow:name, else the commit title
	Status       string        `json:"status"`
	Repo         string        `json:"repo"`
	Ref          string        `json:"ref"`
	Tag          bool          `json:"tag"`
	Sha          string        `json:"sha"`
	CommitURL    string        `json:"commit_url,omitempty"`
	RepoURL      string        `json:"repo_url,omitempty"` // the repository on its forge, when the forge has a URL
	Author       *Author       `json:"author,omitempty"`   // Who triggered the pipeline
	Source       string        `json:"source"`
	Forge        string        `json:"forge,omitempty"`
	Error        string        `json:"error,omitempty"` // Why the pipeline could not be created
	Created      time.Time     `json:"created"`
	Finished     *time.Time    `json:"finished,omitempty"`
	Duration     float64       `json:"duration"` // Seconds the jobs ran, wall clock
	MergeRequest *MergeRequest `json:"merge_request,omitempty"`
	Fork         string        `json:"fork,omitempty"`     // Source repository of a merge request from a fork
	Approval     string        `json:"approval,omitempty"` // waiting or approved, for a pipeline from a fork that needed it
	JobCount     int           `json:"job_count"`
	Stages       []Stage       `json:"stages"`
}

type Stage struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Jobs   []Job  `json:"jobs,omitempty"`
}

type Artifact struct {
	Type     string     `json:"type"`
	Filename string     `json:"filename"`
	Size     int64      `json:"size"`
	ExpireAt *time.Time `json:"expire_at,omitempty"`
}

type Job struct {
	ID                 int64        `json:"id"`
	Name               string       `json:"name"`
	Stage              string       `json:"stage"`
	Status             string       `json:"status"` // As GitLab shows it: an allowed failure is a warning
	When               string       `json:"when"`
	AllowFailure       bool         `json:"allow_failure"`
	ManualConfirmation string       `json:"manual_confirmation,omitempty"` // asked in the UI before playing the job
	Image              string       `json:"image,omitempty"`
	Started            *time.Time   `json:"started,omitempty"`
	Finished           *time.Time   `json:"finished,omitempty"`
	RunAt              *time.Time   `json:"run_at,omitempty"` // when a scheduled job starts
	Duration           float64      `json:"duration"`
	FailureReason      string       `json:"failure_reason,omitempty"`
	Retried            bool         `json:"retried,omitempty"`
	Downstream         *PipelineRef `json:"downstream,omitempty"`
	PipelineID         int64        `json:"pipeline_id"`
}

// JobListItem is a job in a list, with what it needs of its pipeline.
type JobListItem struct {
	Job
	Pipeline Pipeline `json:"pipeline"`
	CanWrite bool     `json:"can_write"`
}

type JobDetail struct {
	Job
	Queued      float64    `json:"queued"` // Seconds between the pipeline's creation and the job's start
	ExitCode    int        `json:"exit_code,omitempty"`
	Attempt     int        `json:"attempt"`
	Tags        []string   `json:"tags"`
	Runner      *Runner    `json:"runner,omitempty"`
	Environment string     `json:"environment,omitempty"`
	Artifacts   []Artifact `json:"artifacts"`
	LogExpired  bool       `json:"log_expired,omitempty"`
	Pipeline    Pipeline   `json:"pipeline"`
	StageJobs   []Job      `json:"stage_jobs"`          // The jobs of the same stage, for the sidebar
	LatestID    int64      `json:"latest_id,omitempty"` // The latest attempt, when this one was retried
	CanWrite    bool       `json:"can_write"`
}

// PipelineArtifact is an artifact of one of the pipeline's current jobs.
type PipelineArtifact struct {
	JobID int64 `json:"job_id"`
	Artifact
}

type PipelineDetail struct {
	Pipeline
	Jobs      []Job              `json:"jobs"`      // Every job, retried attempts included
	Artifacts []PipelineArtifact `json:"artifacts"` // Of the current jobs, archive first, expired ones left out
	Upstream  *PipelineRef       `json:"upstream,omitempty"`
	CanWrite  bool               `json:"can_write"`
}

type Runner struct {
	ID          int64      `json:"id"`
	Name        string     `json:"name"`
	Tags        []string   `json:"tags"`
	RunUntagged bool       `json:"run_untagged"`
	Contacted   *time.Time `json:"contacted,omitempty"`
	Online      bool       `json:"online"`
	Version     string     `json:"version,omitempty"`
	Platform    string     `json:"platform,omitempty"`
	Executor    string     `json:"executor,omitempty"`
	IP          string     `json:"ip,omitempty"`
	RunningJobs []int64    `json:"running_jobs"` // Jobs it is running now
}

type Trace struct {
	Offset   int    `json:"offset"` // Where content starts in the log
	Size     int    `json:"size"`   // The log's length so far
	Next     int    `json:"next"`   // Where to read on from: content is not valid UTF-8 byte for byte, so its length can differ
	Content  string `json:"content"`
	Complete bool   `json:"complete"` // The job is over: the log will not grow
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func title(p *pipeline.Pipeline) string {
	switch {
	case p.Name != "":
		return p.Name
	case p.Event.Title != "":
		return p.Event.Title
	}
	return "Commit " + p.Event.Sha[:min(8, len(p.Event.Sha))]
}

// jobStatus is the status GitLab shows for a job: an allowed failure is a warning.
func jobStatus(j *pipeline.Job) string {
	if j.Warning() {
		return "warning"
	}
	return j.State
}

func took(start, end time.Time) float64 {
	if start.IsZero() {
		return 0
	}
	if end.IsZero() {
		end = time.Now()
	}
	return end.Sub(start).Seconds()
}

// toPipeline summarizes p. Its stages leave out their jobs.
func (s *server) toPipeline(p *pipeline.Pipeline) Pipeline {
	start, end := p.Span()
	out := Pipeline{
		ID: p.ID, Title: title(p), Status: p.Status(), Repo: p.Event.Repo, Ref: p.Event.Ref, Tag: p.Event.Tag,
		Sha: p.Event.Sha, CommitURL: p.Event.CommitURL, Source: p.Source, Forge: p.ForgeName,
		Error: p.Error, Created: p.Created, Finished: timePtr(end), Duration: took(start, end), JobCount: len(p.Jobs),
		Fork: p.Event.Fork, Approval: p.Approval,
		Stages: []Stage{},
	}
	if base := s.forgeURLs[p.ForgeName]; base != "" {
		out.RepoURL = strings.TrimSuffix(base, "/") + "/" + p.Event.Repo
	}
	if a := p.Event.Author; a != nil {
		out.Author = &Author{ID: a.ID, Name: a.Name, Avatar: a.Avatar}
	}
	if mr := p.Event.MergeRequest; mr != nil {
		out.MergeRequest = &MergeRequest{IID: mr.IID, Title: mr.Title, URL: mr.URL, TargetBranch: mr.TargetBranch}
	}
	for _, s := range p.Stages() {
		out.Stages = append(out.Stages, Stage{Name: s.Name, Status: s.Status()})
	}
	return out
}

func toJob(j *pipeline.Job, down map[int64]*pipeline.Pipeline) Job {
	out := Job{
		ID: j.ID, Name: j.Name, Stage: j.Stage, Status: jobStatus(j), When: j.When, AllowFailure: j.AllowFailure, ManualConfirmation: j.Spec.ManualConfirmation,
		Image: j.Image, Started: timePtr(j.Started), Finished: timePtr(j.Finished), RunAt: timePtr(j.RunAt), Duration: took(j.Started, j.Finished),
		FailureReason: j.FailureReason, Retried: j.Retried, PipelineID: j.Pipeline.ID,
	}
	if d := down[j.ID]; d != nil {
		out.Downstream = &PipelineRef{ID: d.ID, Repo: d.Event.Repo, Status: d.Status()}
	}
	return out
}

func toRunner(r *store.Runner) Runner {
	return Runner{ID: r.ID, Name: r.Name, Tags: orEmpty(r.Tags), RunUntagged: r.RunUntagged, Contacted: timePtr(r.Contacted), RunningJobs: []int64{},
		Online:  !r.Contacted.IsZero() && time.Since(r.Contacted) < time.Minute,
		Version: r.Version, Platform: r.Platform, Executor: r.Executor, IP: r.IP}
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
