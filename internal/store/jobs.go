package store

import (
	"errors"
	"time"

	"gorm.io/gorm"

	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
)

// JobFilter selects jobs of the repositories in Repos (nil: every one).
type JobFilter struct {
	Repos []string
	Scope string // "", "pending", "running" or "finished"
	Page
}

type jobRow struct {
	ID            int64 `gorm:"autoIncrement:false"`
	PipelineID    int64 `gorm:"index"`
	Token         string
	Name          string
	Stage         string
	Image         string
	Script        []string          `gorm:"serializer:json"`
	AfterScript   []string          `gorm:"serializer:json"`
	Variables     map[string]string `gorm:"serializer:json"`
	Tags          []string          `gorm:"serializer:json;default:'null'"`
	State         string
	Started       time.Time `gorm:"type:bigint;serializer:ms"`
	Finished      time.Time `gorm:"type:bigint;serializer:ms;index"`
	RunAt         time.Time `gorm:"type:bigint;serializer:ms"`
	FailureReason string
	ExitCode      int
	LogExpired    bool
	RunnerID      int64 `gorm:"default:0"`
	// "when" is an SQL keyword, hence the column name.
	When         string              `gorm:"column:run_when;default:''"`
	AllowFailure bool                `gorm:"default:false"`
	Needs        []pipeline.Need     `gorm:"serializer:json;default:'null'"`
	Spec         pipeline.Spec       `gorm:"serializer:json;default:'{}'"`
	Artifacts    []pipeline.Artifact `gorm:"serializer:json;default:'null'"`
	Attempt      int                 `gorm:"default:1"`
	Retried      bool                `gorm:"default:false"`
	Actor        *forge.Author       `gorm:"serializer:json;default:'null'"`
}

func (jobRow) TableName() string { return "jobs" }

func toJobRow(j *pipeline.Job) jobRow {
	return jobRow{
		ID: j.ID, PipelineID: j.Pipeline.ID, Token: j.Token, Name: j.Name, Stage: j.Stage, Image: j.Image,
		Script: j.Script, AfterScript: j.After, Variables: j.Variables, Tags: j.Tags,
		State: j.State, Started: j.Started, Finished: j.Finished, RunAt: j.RunAt,
		FailureReason: j.FailureReason, ExitCode: j.ExitCode, LogExpired: j.LogExpired, RunnerID: j.RunnerID,
		When: j.When, AllowFailure: j.AllowFailure, Needs: j.Needs, Spec: j.Spec, Artifacts: j.Artifacts,
		Attempt: j.Attempt, Retried: j.Retried, Actor: j.Actor,
	}
}

// UpdateJob saves the fields that change while a job runs.
func (s *Store) UpdateJob(j *pipeline.Job) error {
	row := toJobRow(j)
	return s.db.Model(&row).Select("State", "Started", "Finished", "RunAt", "FailureReason", "ExitCode", "LogExpired", "RunnerID", "Artifacts", "When", "Retried", "Actor").Updates(&row).Error
}

// InsertJob adds a job to a saved pipeline: a retry.
func (s *Store) InsertJob(j *pipeline.Job) error {
	row := toJobRow(j)
	return s.db.Create(&row).Error
}

func (r *jobRow) job(p *pipeline.Pipeline) *pipeline.Job {
	j := &pipeline.Job{
		ID: r.ID, Token: r.Token, Name: r.Name, Stage: r.Stage, Image: r.Image,
		Script: r.Script, After: r.AfterScript, Variables: r.Variables, Tags: r.Tags,
		State: r.State, Started: r.Started, Finished: r.Finished, RunAt: r.RunAt, Pipeline: p,
		FailureReason: r.FailureReason, ExitCode: r.ExitCode, LogExpired: r.LogExpired, RunnerID: r.RunnerID,
		When: r.When, AllowFailure: r.AllowFailure, Needs: r.Needs, Spec: r.Spec, Artifacts: r.Artifacts,
		Attempt: r.Attempt, Retried: r.Retried, Actor: r.Actor,
	}
	if j.When == "" {
		j.When = "on_success" // saved before when: existed
	}
	return j
}

// Job returns a job inside its pipeline, with the pipeline's other jobs, or nil.
func (s *Store) Job(id int64) (*pipeline.Job, error) {
	var row jobRow
	err := s.db.Where("id = ?", id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p, err := s.Pipeline(row.PipelineID)
	if err != nil || p == nil {
		return nil, err
	}
	return p.JobByID(id), nil
}

// Jobs returns a page of jobs, newest first, each with its pipeline but not the pipeline's other jobs.
func (s *Store) Jobs(f JobFilter) ([]*pipeline.Job, int64, error) {
	q := s.db.Model(&jobRow{})
	if f.Repos != nil {
		q = q.Where("pipeline_id IN (?)", repos(s.db.Model(&pipelineRow{}).Select("id"), "repo", f.Repos))
	}
	switch f.Scope {
	case "pending", "running", "scheduled":
		q = q.Where("state = ?", f.Scope)
	case "finished":
		q = q.Where("state IN ?", []string{pipeline.Success, pipeline.Failed, pipeline.Canceled})
	}
	q = q.Session(&gorm.Session{}) // reused for the count and the page
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []jobRow
	if err := q.Order("id DESC").Limit(f.Limit).Offset(f.Offset).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	ids := map[int64]bool{}
	for _, r := range rows {
		ids[r.PipelineID] = true
	}
	var prows []pipelineRow
	if err := s.db.Where("id IN ?", keys(ids)).Find(&prows).Error; err != nil {
		return nil, 0, err
	}
	// Each pipeline comes with all its jobs: its status and stages depend on them.
	ps, err := s.withJobs(prows)
	if err != nil {
		return nil, 0, err
	}
	byID := map[int64]*pipeline.Job{}
	for _, p := range ps {
		for _, j := range p.Jobs {
			byID[j.ID] = j
		}
	}
	out := make([]*pipeline.Job, 0, len(rows))
	for _, r := range rows {
		out = append(out, byID[r.ID])
	}
	return out, total, nil
}
