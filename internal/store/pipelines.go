package store

import (
	"fmt"
	"slices"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
)

// Page selects a slice of a list, newest first.
type Page struct {
	Limit, Offset int
}

// PipelineFilter selects pipelines. Repos nil means every repository; empty means none.
type PipelineFilter struct {
	Repos []string
	Scope string // "", "finished", "branches" or "tags"
	Page
}

func repos(q *gorm.DB, column string, list []string) *gorm.DB {
	if list == nil {
		return q
	}
	if len(list) == 0 {
		return q.Where("1 = 0")
	}
	return q.Where(column+" IN ?", list)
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
	Author     string        // the commit's author; the column predates Trigger
	Trigger    *forge.Author `gorm:"serializer:json;default:'null'"`
	CommitURL  string
	CloneURL   string              // only for local pipelines; forge URLs carry short-lived tokens and are built per job
	MergeReq   *forge.MergeRequest `gorm:"serializer:json;default:'null'"`
	Fork       string              `gorm:"default:''"`
	Approval   string              `gorm:"default:''"`
	OpenMRs    []int               `gorm:"serializer:json;default:'null'"`
	Name       string              `gorm:"default:''"`
	Status     string              `gorm:"default:'';index"` // kept in step with the jobs, for filtering
	AutoCancel pipeline.AutoCancel `gorm:"serializer:json;default:'{}'"`
	Error      string
	Created    time.Time `gorm:"type:bigint;serializer:ms"`
}

func (pipelineRow) TableName() string { return "pipelines" }

func (s *Store) InsertPipeline(p *pipeline.Pipeline) error {
	ev := p.Event
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&pipelineRow{
			ID: p.ID, Forge: p.ForgeName, Repo: ev.Repo, Ref: ev.Ref, Sha: ev.Sha, DefBranch: ev.DefaultBranch, Before: ev.Before,
			Source: p.Source, ParentJob: p.ParentJob, Variables: p.Variables, Scope: ev.Scope, Title: ev.Title,
			Author: ev.CommitAuthor, Trigger: ev.Author, CommitURL: ev.CommitURL, CloneURL: p.CloneURL, Error: p.Error, Created: p.Created,
			MergeReq: ev.MergeRequest, OpenMRs: ev.OpenMergeRequests, Name: p.Name, AutoCancel: p.AutoCancel,
			Tag: ev.Tag, TagMessage: ev.TagMessage, Status: p.Status(), Fork: ev.Fork, Approval: p.Approval,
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

// trigger is who triggered the pipeline. Pipelines from before it was stored show the commit's author.
func (r *pipelineRow) trigger() *forge.Author {
	if r.Trigger == nil && r.Author != "" {
		return &forge.Author{Name: r.Author}
	}
	return r.Trigger
}

func (r *pipelineRow) pipeline() *pipeline.Pipeline {
	return &pipeline.Pipeline{
		ID: r.ID, ForgeName: r.Forge, CloneURL: r.CloneURL, Error: r.Error, Created: r.Created,
		Source: r.Source, ParentJob: r.ParentJob, Variables: r.Variables, Name: r.Name, AutoCancel: r.AutoCancel, Approval: r.Approval,
		Event: forge.Event{Repo: r.Repo, Ref: r.Ref, Sha: r.Sha, DefaultBranch: r.DefBranch, Before: r.Before, Scope: r.Scope, Title: r.Title, CommitAuthor: r.Author, Author: r.trigger(), CommitURL: r.CommitURL,
			MergeRequest: r.MergeReq, OpenMergeRequests: r.OpenMRs, Tag: r.Tag, TagMessage: r.TagMessage, Fork: r.Fork},
	}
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
		p := r.pipeline()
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
		j := r.job(p)
		p.Jobs = append(p.Jobs, j)
		jobs[j.ID] = j
	}
	for _, p := range out {
		retriesInPlace(p)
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

// UpdatePipelineStatus records a pipeline's status, which follows from its jobs, so lists can filter on it.
// ApprovePipeline saves what running a waiting pipeline from a fork gave it: its jobs, or the error that stopped it.
func (s *Store) ApprovePipeline(p *pipeline.Pipeline) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		// Select writes the zero values too; the struct keeps auto_cancel's JSON serializer.
		if err := tx.Model(&pipelineRow{ID: p.ID}).Select("approval", "error", "name", "auto_cancel", "status").Updates(&pipelineRow{
			Approval: p.Approval, Error: p.Error, Name: p.Name, AutoCancel: p.AutoCancel, Status: p.Status(),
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

func (s *Store) UpdatePipelineStatus(id int64, status string) error {
	return s.db.Model(&pipelineRow{}).Where("id = ? AND status <> ?", id, status).Update("status", status).Error
}

// Pipelines returns a page of pipelines with their jobs, newest first, and how many match in all.
func (s *Store) Pipelines(f PipelineFilter) ([]*pipeline.Pipeline, int64, error) {
	q := repos(s.db.Model(&pipelineRow{}), "repo", f.Repos)
	switch f.Scope {
	case "finished":
		q = q.Where("status IN ?", []string{pipeline.Success, pipeline.Failed, pipeline.Canceled, pipeline.Skipped})
	case "branches":
		q = q.Where("tag = ?", false)
	case "tags":
		q = q.Where("tag = ?", true)
	}
	q = q.Session(&gorm.Session{}) // reused for the count and the page
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []pipelineRow
	if err := q.Order("id DESC").Limit(f.Limit).Offset(f.Offset).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	ps, err := s.withJobs(rows)
	return ps, total, err
}

// Pipeline returns a pipeline with its jobs, or nil.
func (s *Store) Pipeline(id int64) (*pipeline.Pipeline, error) {
	var rows []pipelineRow
	if err := s.db.Where("id = ?", id).Find(&rows).Error; err != nil {
		return nil, err
	}
	ps, err := s.withJobs(rows)
	if len(ps) == 0 {
		return nil, err
	}
	return ps[0], err
}

// Downstream returns the pipelines started by the trigger jobs in jobIDs, with their jobs.
func (s *Store) Downstream(jobIDs []int64) ([]*pipeline.Pipeline, error) {
	if len(jobIDs) == 0 {
		return nil, nil
	}
	var rows []pipelineRow
	if err := s.db.Where("parent_job IN ?", jobIDs).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	return s.withJobs(rows)
}

// withJobs turns rows into pipelines with their jobs, in the same order.
func (s *Store) withJobs(rows []pipelineRow) ([]*pipeline.Pipeline, error) {
	out := make([]*pipeline.Pipeline, 0, len(rows))
	byID := map[int64]*pipeline.Pipeline{}
	for _, r := range rows {
		p := r.pipeline()
		out = append(out, p)
		byID[p.ID] = p
	}
	if len(out) == 0 {
		return out, nil
	}
	var jrows []jobRow
	if err := s.db.Where("pipeline_id IN ?", keys(byID)).Order("id").Find(&jrows).Error; err != nil {
		return nil, err
	}
	for _, r := range jrows {
		p := byID[r.PipelineID]
		p.Jobs = append(p.Jobs, r.job(p))
	}
	for _, p := range out {
		retriesInPlace(p)
	}
	return out, nil
}

// retriesInPlace puts each retry, which gets a later ID than every job of its pipeline, right after
// its earlier attempts, where the coordinator keeps it, so stages stay together.
func retriesInPlace(p *pipeline.Pipeline) {
	first := map[string]int{}
	for i, j := range p.Jobs {
		if _, ok := first[j.Name]; !ok {
			first[j.Name] = i
		}
	}
	slices.SortStableFunc(p.Jobs, func(a, b *pipeline.Job) int { return first[a.Name] - first[b.Name] })
}

func keys[V any](m map[int64]V) []int64 {
	out := make([]int64, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
