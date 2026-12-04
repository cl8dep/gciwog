package store

import (
	"time"
)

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
