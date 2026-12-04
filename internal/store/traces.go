package store

import (
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
)

type traceChunk struct {
	JobID  int64 `gorm:"primaryKey;autoIncrement:false"`
	Offset int   `gorm:"primaryKey;autoIncrement:false"`
	Data   []byte
}

func (traceChunk) TableName() string { return "trace_chunks" }

func (s *Store) AppendTrace(jobID int64, offset int, data []byte) error {
	return s.db.Create(&traceChunk{JobID: jobID, Offset: offset, Data: data}).Error
}

// ExpireLogs deletes the logs of jobs that finished before cutoff and returns their IDs.
func (s *Store) ExpireLogs(cutoff time.Time) ([]int64, error) {
	var ids []int64
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&jobRow{}).Where("log_expired = ? AND finished > 0 AND finished < ?", false, cutoff.UnixMilli()).
			Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		if err := tx.Where("job_id IN ?", ids).Delete(&traceChunk{}).Error; err != nil {
			return err
		}
		return tx.Model(&jobRow{}).Where("id IN ?", ids).Update("log_expired", true).Error
	})
	return ids, err
}

// TraceSize is the length of a job's log.
func (s *Store) TraceSize(jobID int64) (int, error) {
	var size int
	err := s.db.Model(&traceChunk{}).Where("job_id = ?", jobID).Select("COALESCE(SUM(LENGTH(data)), 0)").Scan(&size).Error
	return size, err
}

// Trace reads up to limit bytes of a job's log from offset, and returns them with where they start
// and the log's size. The data holds whole UTF-8 characters: an offset inside one moves to the next,
// and the next read starts at start+len(data).
func (s *Store) Trace(jobID int64, offset, limit int) (data []byte, start, size int, err error) {
	var chunks []traceChunk
	// "offset" is a reserved word in PostgreSQL.
	err = s.db.Where(`job_id = ? AND "offset" + LENGTH(data) > ?`, jobID, offset).Order(`"offset"`).Find(&chunks).Error
	if err != nil {
		return nil, 0, 0, err
	}
	size = offset
	for _, c := range chunks {
		size = max(size, c.Offset+len(c.Data))
		from := max(offset-c.Offset, 0)
		if c.Offset+from == offset+len(data) && len(data) < limit+utf8.UTFMax {
			data = append(data, c.Data[from:min(len(c.Data), from+limit+utf8.UTFMax-len(data))]...)
		}
	}
	if len(chunks) == 0 {
		size, err = s.TraceSize(jobID) // offset is at or past the end
	}
	start = offset
	for len(data) > 0 && !utf8.RuneStart(data[0]) {
		data, start = data[1:], start+1
	}
	return wholeRunes(data[:min(len(data), limit)]), start, size, err
}

// wholeRunes drops an incomplete UTF-8 character at the end of b.
func wholeRunes(b []byte) []byte {
	for i := len(b) - 1; i >= 0 && i >= len(b)-utf8.UTFMax; i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				return b[:i]
			}
			break
		}
	}
	return b
}
