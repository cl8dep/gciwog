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
