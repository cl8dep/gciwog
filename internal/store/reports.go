package store

import (
	"encoding/json"
	"errors"
	"fmt"

	"gorm.io/gorm"
)

type reportRow struct {
	JobID        int64  `gorm:"primaryKey;autoIncrement:false"`
	ArtifactType string `gorm:"primaryKey"`
	Data         string `gorm:"type:text"`
}

func (reportRow) TableName() string { return "artifact_reports" }

// InsertReport saves the parsed report for a job, replacing any existing one of the same type.
func (s *Store) InsertReport(jobID int64, artifactType string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("marshal report: %w", err)
	}
	row := reportRow{JobID: jobID, ArtifactType: artifactType, Data: string(b)}
	return s.db.Save(&row).Error
}

// PipelineReports returns the reports of a given type of the pipeline's current jobs, keyed by job ID; retried attempts are left out.
func (s *Store) PipelineReports(pipelineID int64, artifactType string) (map[int64]json.RawMessage, error) {
	var rows []reportRow
	err := s.db.Raw(
		"SELECT ar.* FROM artifact_reports ar JOIN jobs j ON j.id = ar.job_id WHERE j.pipeline_id = ? AND ar.artifact_type = ? AND j.retried = ?",
		pipelineID, artifactType, false,
	).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[int64]json.RawMessage, len(rows))
	for _, r := range rows {
		out[r.JobID] = json.RawMessage(r.Data)
	}
	return out, nil
}

// Report returns the raw JSON data for a job's report, or nil if none exists.
func (s *Store) Report(jobID int64, artifactType string) (json.RawMessage, error) {
	var row reportRow
	err := s.db.First(&row, "job_id = ? AND artifact_type = ?", jobID, artifactType).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return json.RawMessage(row.Data), nil
}
