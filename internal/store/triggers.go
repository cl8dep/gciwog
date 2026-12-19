package store

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"
)

// TriggerToken lets a client start pipelines in one repository through the trigger API.
type TriggerToken struct {
	ID          int64
	Forge       string `gorm:"not null;index:idx_trigger_repo"`
	Org         string `gorm:"not null;index:idx_trigger_repo"`
	Repo        string `gorm:"not null;index:idx_trigger_repo"`
	Description string
	TokenHash   string    `gorm:"uniqueIndex"` // sha256 of the token; the token itself is shown once
	Created     time.Time `gorm:"type:bigint;serializer:ms"`
	LastUsed    time.Time `gorm:"type:bigint;serializer:ms"` // zero until first used
}

// CreateTriggerToken makes a token for a repository and returns it with the token, which is not stored.
func (s *Store) CreateTriggerToken(forge, org, repo, description string) (*TriggerToken, string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return nil, "", err
	}
	token := "glptt-" + hex.EncodeToString(b)
	t := &TriggerToken{Forge: forge, Org: org, Repo: repo, Description: description, TokenHash: hashToken(token), Created: time.Now()}
	if err := s.db.Create(t).Error; err != nil {
		return nil, "", err
	}
	return t, token, nil
}

func (s *Store) TriggerTokens(forge, org, repo string) ([]*TriggerToken, error) {
	var out []*TriggerToken
	err := s.db.Where("forge = ? AND org = ? AND repo = ?", forge, org, repo).Order("id").Find(&out).Error
	return out, err
}

// DeleteTriggerToken revokes a token of the repository.
func (s *Store) DeleteTriggerToken(id int64, forge, org, repo string) error {
	res := s.db.Where("id = ? AND forge = ? AND org = ? AND repo = ?", id, forge, org, repo).Delete(&TriggerToken{})
	if res.Error == nil && res.RowsAffected == 0 {
		return ErrNotFound
	}
	return res.Error
}

// TriggerTokenByToken returns the token row for token, or nil when no token matches. The row is found by the
// sha256 of a 128-bit random token, so the lookup reveals nothing a guesser can use.
func (s *Store) TriggerTokenByToken(token string) (*TriggerToken, error) {
	var t TriggerToken
	err := s.db.Where("token_hash = ?", hashToken(token)).First(&t).Error
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// TouchTriggerToken records that the token started a pipeline.
func (s *Store) TouchTriggerToken(id int64) error {
	return s.db.Model(&TriggerToken{ID: id}).Select("LastUsed").Updates(&TriggerToken{LastUsed: time.Now()}).Error
}
