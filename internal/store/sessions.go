package store

import (
	"time"

	"gciwog/internal/auth"
	"gciwog/internal/forge"
)

type sessionRow struct {
	ID      string `gorm:"primaryKey"` // sha256 of the cookie, which is never stored
	Forge   string
	Login   string
	Name    string
	Repos   map[string]forge.Access `gorm:"serializer:json"`
	Expires time.Time               `gorm:"type:bigint;serializer:ms;index"`
}

func (sessionRow) TableName() string { return "sessions" }

var _ auth.Sessions = (*Store)(nil)

func (s *Store) CreateSession(ss auth.Session) error {
	return s.db.Create(&sessionRow{ID: ss.ID, Forge: ss.Forge, Login: ss.Login, Name: ss.Name, Repos: ss.Repos, Expires: ss.Expires}).Error
}

// Session returns the session with id, or nil when there is none or it expired.
func (s *Store) Session(id string) (*auth.Session, error) {
	var out []sessionRow
	if err := s.db.Where("id = ? AND expires > ?", id, time.Now().UnixMilli()).Limit(1).Find(&out).Error; err != nil || len(out) == 0 {
		return nil, err
	}
	r := out[0]
	return &auth.Session{ID: r.ID, Forge: r.Forge, Login: r.Login, Name: r.Name, Repos: r.Repos, Expires: r.Expires}, nil
}

func (s *Store) DeleteSession(id string) error { return s.db.Delete(&sessionRow{}, "id = ?", id).Error }

func (s *Store) DeleteExpiredSessions(now time.Time) error {
	return s.db.Where("expires <= ?", now.UnixMilli()).Delete(&sessionRow{}).Error
}

func (s *Store) LoginSessions(forge, login string, now time.Time) ([]auth.Session, error) {
	var rows []sessionRow
	if err := s.db.Where("forge = ? AND lower(login) = lower(?) AND expires > ?", forge, login, now.UnixMilli()).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]auth.Session, len(rows))
	for i, r := range rows {
		out[i] = auth.Session{ID: r.ID, Forge: r.Forge, Login: r.Login, Name: r.Name, Repos: r.Repos, Expires: r.Expires}
	}
	return out, nil
}
