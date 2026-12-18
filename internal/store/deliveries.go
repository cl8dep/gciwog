package store

import (
	"errors"
	"time"

	"gorm.io/gorm"
)

type DeliveryStatus string

const (
	DeliveryAccepted DeliveryStatus = "accepted"
	DeliveryRejected DeliveryStatus = "rejected" // bad signature or parse error
	DeliveryIgnored  DeliveryStatus = "ignored"  // unknown event
)

// Delivery records one incoming webhook.
type Delivery struct {
	ID         int64
	ReceivedAt time.Time      `gorm:"type:bigint;serializer:ms"`
	Forge      string         // forgejo, github, gogs, bitbucket
	Repo       string         // owner/name
	Event      string         // push, pull_request, tag
	Ref        string         // branch or tag ref
	Sha        string         // commit sha (may be empty for some events)
	Status     DeliveryStatus // accepted | rejected | ignored
	PipelineID *int64         // set when a pipeline was created
	Error      string         // set on rejected
	Headers    string         `gorm:"type:text"` // JSON: relevant request headers
	Payload    string         `gorm:"type:text"` // JSON: raw webhook body
}

type DeliveryFilter struct {
	Forge string
	Repo  string
	Page
}

func (s *Store) InsertDelivery(d *Delivery) error {
	return s.db.Create(d).Error
}

func (s *Store) Deliveries(f DeliveryFilter) ([]*Delivery, int64, error) {
	q := s.db.Model(&Delivery{})
	if f.Forge != "" {
		q = q.Where("forge = ?", f.Forge)
	}
	if f.Repo != "" {
		q = q.Where("repo = ?", f.Repo)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var out []*Delivery
	err := q.Order("id desc").Limit(f.Limit).Offset(f.Offset).Find(&out).Error
	return out, total, err
}

func (s *Store) Delivery(id int64) (*Delivery, error) {
	var d Delivery
	err := s.db.First(&d, id).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &d, nil
}

func (s *Store) UpdateDeliveryPipeline(id, pipelineID int64) {
	s.db.Model(&Delivery{ID: id}).Update("pipeline_id", pipelineID)
}

func (s *Store) ExpireDeliveries(before time.Time) error {
	return s.db.Where("received_at < ?", before.UnixMilli()).Delete(&Delivery{}).Error
}
