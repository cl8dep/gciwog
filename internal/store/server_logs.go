package store

import (
	"time"
)

type ServerLog struct {
	ID       int64
	LoggedAt time.Time `gorm:"type:bigint;serializer:ms"`
	Level    string
	Msg      string
	Fields   string `gorm:"type:text"`
}

type ServerLogFilter struct {
	Level string
	Q     string
	Page
}

func (s *Store) InsertLog(l *ServerLog) error { return s.db.Create(l).Error }

func (s *Store) ServerLogs(f ServerLogFilter) ([]*ServerLog, int64, error) {
	q := s.db.Model(&ServerLog{})
	if f.Level != "" {
		q = q.Where("level = ?", f.Level)
	}
	if f.Q != "" {
		q = q.Where("msg LIKE ? OR fields LIKE ?", "%"+f.Q+"%", "%"+f.Q+"%")
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var out []*ServerLog
	err := q.Order("id desc").Limit(f.Limit).Offset(f.Offset).Find(&out).Error
	return out, total, err
}

func (s *Store) ExpireServerLogs(before time.Time) error {
	return s.db.Where("logged_at < ?", before.UnixMilli()).Delete(&ServerLog{}).Error
}
