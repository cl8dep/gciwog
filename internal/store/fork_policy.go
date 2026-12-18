package store

import (
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Fork policies: what a merge request from a fork does.
const (
	ForkNever    = "never"    // no pipeline, the default
	ForkApproval = "approval" // a pipeline that waits until someone with write access runs it
	ForkAlways   = "always"   // runs at once, without the admin's variables and secrets
)

// ForkPolicies are the valid policies.
var ForkPolicies = []string{ForkNever, ForkApproval, ForkAlways}

// ForkPolicy is set for a forge (Org and Repo empty), an organization (Repo empty) or a repository.
type ForkPolicy struct {
	ID     int64
	Forge  string `gorm:"not null;index:idx_fork_policy,unique"`
	Org    string `gorm:"not null;index:idx_fork_policy,unique"`
	Repo   string `gorm:"not null;index:idx_fork_policy,unique"`
	Policy string `gorm:"not null"`
}

// SetForkPolicy sets the policy of a scope; an empty policy removes it, so the scope inherits its parent's.
func (s *Store) SetForkPolicy(forge, org, repo, policy string) error {
	if policy == "" {
		return s.db.Where("forge = ? AND org = ? AND repo = ?", forge, org, repo).Delete(&ForkPolicy{}).Error
	}
	return s.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "forge"}, {Name: "org"}, {Name: "repo"}},
		DoUpdates: clause.AssignmentColumns([]string{"policy"}),
	}).Create(&ForkPolicy{Forge: forge, Org: org, Repo: repo, Policy: policy}).Error
}

// ForkPolicyOf returns the policy set on exactly this scope, empty when it inherits.
func (s *Store) ForkPolicyOf(forge, org, repo string) (string, error) {
	var p ForkPolicy
	err := s.db.Where("forge = ? AND org = ? AND repo = ?", forge, org, repo).First(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	return p.Policy, err
}

// EffectiveForkPolicy is the policy of a repository: its own, else its organization's, else its forge's, else never.
func (s *Store) EffectiveForkPolicy(forge, org, repo string) (string, error) {
	for _, scope := range [][2]string{{org, repo}, {org, ""}, {"", ""}} {
		p, err := s.ForkPolicyOf(forge, scope[0], scope[1])
		if err != nil || p != "" {
			return p, err
		}
	}
	return ForkNever, nil
}
