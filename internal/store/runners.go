package store

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"gciwog/internal/pipeline"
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

// CreateRunner registers a runner and returns it with its token, which is not stored.
func (s *Store) CreateRunner(name string, tags []string, runUntagged bool) (*Runner, string, error) {
	b := make([]byte, 16)
	rand.Read(b)
	token := "glrt-" + hex.EncodeToString(b) // the prefix makes gitlab-runner register use the authentication token flow
	r := &Runner{Name: name, TokenHash: hashToken(token), Tags: tags, RunUntagged: runUntagged, Created: time.Now()}
	if err := s.db.Create(r).Error; err != nil {
		return nil, "", err
	}
	return r, token, nil
}

// RunnerByToken returns the runner that authenticates with token, or nil.
func (s *Store) RunnerByToken(token string) (*Runner, error) {
	var r Runner
	err := s.db.Where("token_hash = ?", hashToken(token)).First(&r).Error
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// UpdateRunnerContact saves what changes on each contact.
func (s *Store) UpdateRunnerContact(r *Runner) error {
	return s.db.Model(r).Select("Contacted", "Version", "Platform", "Executor", "IP").Updates(r).Error
}

// TouchRunner saves a contact that comes without the runner's details, from one of its jobs.
func (s *Store) TouchRunner(id int64, at time.Time) error {
	// Updates with a struct, not Update with a value, so the column's ms serializer applies.
	return s.db.Model(&Runner{ID: id}).Select("Contacted").Updates(&Runner{Contacted: at}).Error
}

func (s *Store) DeleteRunner(id int64) error {
	res := s.db.Delete(&Runner{}, id)
	if res.Error == nil && res.RowsAffected == 0 {
		return ErrNotFound
	}
	return res.Error
}

// RunningJobs returns the IDs of the jobs each runner is running, by runner ID.
func (s *Store) RunningJobs() (map[int64][]int64, error) {
	var rows []jobRow
	if err := s.db.Select("id", "runner_id").Where("state = ? AND runner_id <> 0", pipeline.Running).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := map[int64][]int64{}
	for _, r := range rows {
		out[r.RunnerID] = append(out[r.RunnerID], r.ID)
	}
	return out, nil
}

func (s *Store) Runners() ([]*Runner, error) {
	var out []*Runner
	err := s.db.Order("id").Find(&out).Error
	return out, err
}

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}
