package store

import "time"

type Org struct {
	ID          int64     `gorm:"primaryKey"`
	Forge       string    `gorm:"not null;index:idx_org,unique"`
	Name        string    `gorm:"not null;index:idx_org,unique"` // namespace slug, e.g. "acme-corp"
	DisplayName string    // human-readable, e.g. "Acme Corp"
	CreatedAt   time.Time `gorm:"autoCreateTime"`
}

type Repo struct {
	ID        int64     `gorm:"primaryKey"`
	Forge     string    `gorm:"not null;index:idx_repo,unique"`
	Org       string    `gorm:"not null;index:idx_repo,unique"`
	Name      string    `gorm:"not null;index:idx_repo,unique"`
	CreatedAt time.Time `gorm:"autoCreateTime"`
}

// RegisterRepo upserts the org and repo, called on every accepted webhook.
func (s *Store) RegisterRepo(forge, org, name string) {
	s.db.Where(Org{Forge: forge, Name: org}).FirstOrCreate(&Org{})
	s.db.Where(Repo{Forge: forge, Org: org, Name: name}).FirstOrCreate(&Repo{})
}

func (s *Store) CreateOrg(forge, name, displayName string) error {
	var org Org
	result := s.db.Where(Org{Forge: forge, Name: name}).FirstOrCreate(&org)
	if result.Error != nil {
		return result.Error
	}
	if displayName != "" && org.DisplayName != displayName {
		return s.db.Model(&org).Update("display_name", displayName).Error
	}
	return nil
}

func (s *Store) CreateRepo(forge, org, name string) error {
	s.db.Where(Org{Forge: forge, Name: org}).FirstOrCreate(&Org{})
	return s.db.Where(Repo{Forge: forge, Org: org, Name: name}).FirstOrCreate(&Repo{}).Error
}

func (s *Store) ListOrgs(forge string) ([]Org, error) {
	var out []Org
	return out, s.db.Where("forge = ?", forge).Order("name").Find(&out).Error
}

func (s *Store) ListAllOrgs() ([]Org, error) {
	var out []Org
	return out, s.db.Order("forge, name").Find(&out).Error
}

func (s *Store) ListRepos(forge, org string) ([]Repo, error) {
	var out []Repo
	return out, s.db.Where("forge = ? AND org = ?", forge, org).Order("name").Find(&out).Error
}

func (s *Store) ListAllRepos() ([]Repo, error) {
	var out []Repo
	return out, s.db.Order("forge, org, name").Find(&out).Error
}
