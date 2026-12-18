package store

import (
	"errors"

	"gorm.io/gorm"
)

// Environment is a named deployment target of a repo. Scoped vars and secrets
// with Env set to Name apply only to jobs whose environment.name equals it.
type Environment struct {
	ID          int64
	Forge       string `gorm:"not null;index:idx_environment,unique"`
	Org         string `gorm:"not null;index:idx_environment,unique"`
	Repo        string `gorm:"not null;index:idx_environment,unique"`
	Name        string `gorm:"not null;index:idx_environment,unique"`
	Description string
}

func (s *Store) ListEnvironments(forge, org, repo string) ([]*Environment, error) {
	var out []*Environment
	err := s.db.Where("forge = ? AND org = ? AND repo = ?", forge, org, repo).Order("name").Find(&out).Error
	return out, err
}

func (s *Store) CreateEnvironment(e *Environment) error { return s.db.Create(e).Error }

// UpdateEnvironment changes only the description: renaming would orphan the vars scoped to it.
func (s *Store) UpdateEnvironment(id int64, description string) error {
	return s.db.Model(&Environment{ID: id}).Update("description", description).Error
}

// ErrNotFound is returned when a row looked up by id does not exist.
var ErrNotFound = gorm.ErrRecordNotFound

// ErrDuplicate is returned when a unique scope+name/key already exists.
var ErrDuplicate = gorm.ErrDuplicatedKey

// ErrEnvironmentInUse means vars or secrets are still scoped to the environment.
var ErrEnvironmentInUse = errors.New("environment is used by variables or secrets; delete or rescope them first")

// DeleteEnvironment refuses while vars or secrets reference it: they would keep
// injecting into jobs with that name but could no longer be edited.
func (s *Store) DeleteEnvironment(id int64) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		var e Environment
		if err := tx.First(&e, id).Error; err != nil {
			return err
		}
		where := "forge = ? AND org = ? AND repo = ? AND env = ?"
		var n, m int64
		if err := tx.Model(&ScopeVar{}).Where(where, e.Forge, e.Org, e.Repo, e.Name).Count(&n).Error; err != nil {
			return err
		}
		if err := tx.Model(&ScopeSecret{}).Where(where, e.Forge, e.Org, e.Repo, e.Name).Count(&m).Error; err != nil {
			return err
		}
		if n+m > 0 {
			return ErrEnvironmentInUse
		}
		return tx.Delete(&e).Error
	})
}

func (s *Store) EnvironmentExists(forge, org, repo, name string) (bool, error) {
	var n int64
	err := s.db.Model(&Environment{}).Where("forge = ? AND org = ? AND repo = ? AND name = ?", forge, org, repo, name).Count(&n).Error
	return n > 0, err
}
