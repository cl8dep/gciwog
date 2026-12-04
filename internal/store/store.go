// Package store persists pipelines, jobs, their logs and the runners through GORM,
// on SQLite (default) or PostgreSQL.
package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"

	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
)

// Times are stored as Unix milliseconds, 0 when unset (see the ms serializer).

// Runner is a gitlab-runner registered with its authentication token.
type Runner struct {
	ID          int64
	Name        string
	TokenHash   string   `gorm:"uniqueIndex"` // sha256 of the token; the token itself is shown once
	Tags        []string `gorm:"serializer:json"`
	RunUntagged bool
	Created     time.Time `gorm:"type:bigint;serializer:ms"`
	// Last contact and what the runner reported about itself.
	Contacted                   time.Time `gorm:"type:bigint;serializer:ms"`
	Version, Platform, Executor string
	IP                          string
}

// Session is a signed-in person. ID is the sha256 of the cookie, which is never stored.
type Session struct {
	ID      string `gorm:"primaryKey"`
	Login   string
	Name    string
	Repos   map[string]forge.Access `gorm:"serializer:json"`
	Expires time.Time               `gorm:"type:bigint;serializer:ms;index"`
}

type pipelineRow struct {
	ID         int64 `gorm:"autoIncrement:false"`
	Forge      string
	Repo       string
	Ref        string
	Tag        bool   `gorm:"default:false"`
	TagMessage string `gorm:"default:''"`
	Sha        string
	DefBranch  string            `gorm:"default:''"`
	Before     string            `gorm:"default:''"`
	Source     string            `gorm:"default:'push'"`
	ParentJob  int64             `gorm:"default:0;index"`
	Variables  map[string]string `gorm:"serializer:json;default:'null'"`
	Scope      string
	Title      string
	Author     string
	CommitURL  string
	CloneURL   string              // only for local pipelines; forge URLs carry short-lived tokens and are built per job
	MergeReq   *forge.MergeRequest `gorm:"serializer:json;default:'null'"`
	OpenMRs    []int               `gorm:"serializer:json;default:'null'"`
	Name       string              `gorm:"default:''"`
	AutoCancel pipeline.AutoCancel `gorm:"serializer:json;default:'{}'"`
	Error      string
	Created    time.Time `gorm:"type:bigint;serializer:ms"`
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
}

type traceChunk struct {
	JobID  int64 `gorm:"primaryKey;autoIncrement:false"`
	Offset int   `gorm:"primaryKey;autoIncrement:false"`
	Data   []byte
}

func (pipelineRow) TableName() string { return "pipelines" }
func (jobRow) TableName() string      { return "jobs" }
func (traceChunk) TableName() string  { return "trace_chunks" }

type Store struct {
	db *gorm.DB
}

// Open connects to dsn: a postgres:// URL, or else the path of a SQLite file, created with its directory if needed.
func Open(dsn string) (*Store, error) {
	sqliteFile := !strings.HasPrefix(dsn, "postgres://") && !strings.HasPrefix(dsn, "postgresql://")
	dialect := postgres.Open(dsn)
	if sqliteFile {
		if err := os.MkdirAll(filepath.Dir(dsn), 0o700); err != nil {
			return nil, err
		}
		dialect = sqlite.Open("file:" + dsn + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	}
	db, err := gorm.Open(dialect, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return nil, err
	}
	s := &Store{db: db}
	if sqliteFile {
		sqlDB, err := db.DB()
		if err != nil {
			return nil, err
		}
		sqlDB.SetMaxOpenConns(1) // SQLite has one writer; serializing avoids SQLITE_BUSY
	}
	if err := db.AutoMigrate(&pipelineRow{}, &jobRow{}, &traceChunk{}, &Runner{}, &Session{}); err != nil {
		s.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if sqliteFile {
		// Job and runner tokens live here, so keep the file private.
		if err := os.Chmod(dsn, 0o600); err != nil {
			s.Close()
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) Close() error {
	sqlDB, err := s.db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

func toJobRow(j *pipeline.Job) jobRow {
	return jobRow{
		ID: j.ID, PipelineID: j.Pipeline.ID, Token: j.Token, Name: j.Name, Stage: j.Stage, Image: j.Image,
		Script: j.Script, AfterScript: j.After, Variables: j.Variables, Tags: j.Tags,
		State: j.State, Started: j.Started, Finished: j.Finished,
		FailureReason: j.FailureReason, ExitCode: j.ExitCode, LogExpired: j.LogExpired, RunnerID: j.RunnerID,
		When: j.When, AllowFailure: j.AllowFailure, Needs: j.Needs, Spec: j.Spec, Artifacts: j.Artifacts,
		Attempt: j.Attempt, Retried: j.Retried,
	}
}

func (s *Store) InsertPipeline(p *pipeline.Pipeline) error {
	ev := p.Event
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&pipelineRow{
			ID: p.ID, Forge: p.ForgeName, Repo: ev.Repo, Ref: ev.Ref, Sha: ev.Sha, DefBranch: ev.DefaultBranch, Before: ev.Before,
			Source: p.Source, ParentJob: p.ParentJob, Variables: p.Variables, Scope: ev.Scope, Title: ev.Title,
			Author: ev.Author, CommitURL: ev.CommitURL, CloneURL: p.CloneURL, Error: p.Error, Created: p.Created,
			MergeReq: ev.MergeRequest, OpenMRs: ev.OpenMergeRequests, Name: p.Name, AutoCancel: p.AutoCancel,
			Tag: ev.Tag, TagMessage: ev.TagMessage,
		}).Error; err != nil {
			return err
		}
		for _, j := range p.Jobs {
			row := toJobRow(j)
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// UpdateJob saves the fields that change while a job runs.
func (s *Store) UpdateJob(j *pipeline.Job) error {
	row := toJobRow(j)
	return s.db.Model(&row).Select("State", "Started", "Finished", "FailureReason", "ExitCode", "LogExpired", "RunnerID", "Artifacts", "When", "Retried").Updates(&row).Error
}

// InsertJob adds a job to a saved pipeline: a retry.
func (s *Store) InsertJob(j *pipeline.Job) error {
	row := toJobRow(j)
	return s.db.Create(&row).Error
}

func (s *Store) AppendTrace(jobID int64, offset int, data []byte) error {
	return s.db.Create(&traceChunk{JobID: jobID, Offset: offset, Data: data}).Error
}

// Load returns every pipeline with its jobs and logs, oldest first.
// Forge is left nil: the caller maps ForgeName to an implementation.
func (s *Store) Load() ([]*pipeline.Pipeline, error) {
	var prows []pipelineRow
	if err := s.db.Order("id").Find(&prows).Error; err != nil {
		return nil, err
	}
	out := make([]*pipeline.Pipeline, 0, len(prows))
	byID := map[int64]*pipeline.Pipeline{}
	for _, r := range prows {
		p := &pipeline.Pipeline{
			ID: r.ID, ForgeName: r.Forge, CloneURL: r.CloneURL, Error: r.Error, Created: r.Created,
			Source: r.Source, ParentJob: r.ParentJob, Variables: r.Variables, Name: r.Name, AutoCancel: r.AutoCancel,
			Event: forge.Event{Repo: r.Repo, Ref: r.Ref, Sha: r.Sha, DefaultBranch: r.DefBranch, Before: r.Before, Scope: r.Scope, Title: r.Title, Author: r.Author, CommitURL: r.CommitURL,
				MergeRequest: r.MergeReq, OpenMergeRequests: r.OpenMRs, Tag: r.Tag, TagMessage: r.TagMessage},
		}
		out = append(out, p)
		byID[p.ID] = p
	}

	var jrows []jobRow
	if err := s.db.Order("id").Find(&jrows).Error; err != nil {
		return nil, err
	}
	jobs := map[int64]*pipeline.Job{}
	for _, r := range jrows {
		p := byID[r.PipelineID]
		if p == nil {
			return nil, fmt.Errorf("job %d: pipeline %d is missing", r.ID, r.PipelineID)
		}
		j := &pipeline.Job{
			ID: r.ID, Token: r.Token, Name: r.Name, Stage: r.Stage, Image: r.Image,
			Script: r.Script, After: r.AfterScript, Variables: r.Variables, Tags: r.Tags,
			State: r.State, Started: r.Started, Finished: r.Finished, Pipeline: p,
			FailureReason: r.FailureReason, ExitCode: r.ExitCode, LogExpired: r.LogExpired, RunnerID: r.RunnerID,
			When: r.When, AllowFailure: r.AllowFailure, Needs: r.Needs, Spec: r.Spec, Artifacts: r.Artifacts,
			Attempt: r.Attempt, Retried: r.Retried,
		}
		if j.When == "" {
			j.When = "on_success" // saved before when: existed
		}
		p.Jobs = append(p.Jobs, j)
		jobs[j.ID] = j
	}

	// "offset" is reserved in PostgreSQL, so the order goes through clause to be quoted.
	rows, err := s.db.Model(&traceChunk{}).Order(clause.OrderBy{Columns: []clause.OrderByColumn{
		{Column: clause.Column{Name: "job_id"}}, {Column: clause.Column{Name: "offset"}},
	}}).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c traceChunk
		if err := s.db.ScanRows(rows, &c); err != nil {
			return nil, err
		}
		if j := jobs[c.JobID]; j != nil {
			j.Trace = append(j.Trace, c.Data...)
		}
	}
	return out, rows.Err()
}

// ExpireLogs deletes the logs of jobs that finished before cutoff and returns their IDs.
func (s *Store) ExpireLogs(cutoff time.Time) ([]int64, error) {
	var ids []int64
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&jobRow{}).Where("log_expired = ? AND finished > 0 AND finished < ?", false, cutoff.UnixMilli()).
			Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		if err := tx.Where("job_id IN ?", ids).Delete(&traceChunk{}).Error; err != nil {
			return err
		}
		return tx.Model(&jobRow{}).Where("id IN ?", ids).Update("log_expired", true).Error
	})
	return ids, err
}

func (s *Store) InsertRunner(r *Runner) error { return s.db.Create(r).Error }

// UpdateRunnerContact saves what changes on each contact.
func (s *Store) UpdateRunnerContact(r *Runner) error {
	return s.db.Model(r).Select("Contacted", "Version", "Platform", "Executor", "IP").Updates(r).Error
}

func (s *Store) DeleteRunner(id int64) error {
	return s.db.Delete(&Runner{}, id).Error
}

func (s *Store) Runners() ([]*Runner, error) {
	var out []*Runner
	err := s.db.Order("id").Find(&out).Error
	return out, err
}

func (s *Store) CreateSession(ss *Session) error { return s.db.Create(ss).Error }

// Session returns the session with id, or nil when there is none or it expired.
func (s *Store) Session(id string) (*Session, error) {
	var out []Session
	if err := s.db.Where("id = ? AND expires > ?", id, time.Now().UnixMilli()).Limit(1).Find(&out).Error; err != nil || len(out) == 0 {
		return nil, err
	}
	return &out[0], nil
}

func (s *Store) DeleteSession(id string) error { return s.db.Delete(&Session{}, "id = ?", id).Error }

func (s *Store) DeleteExpiredSessions(now time.Time) error {
	return s.db.Where("expires <= ?", now.UnixMilli()).Delete(&Session{}).Error
}
