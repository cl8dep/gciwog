// Package store persists pipelines, jobs, their logs and the runners through GORM,
// on SQLite (default) or PostgreSQL.
package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/glebarez/sqlite"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type Store struct {
	db *gorm.DB
}

// Open connects to dsn: a postgres:// URL, or else the path of a SQLite file, created with its directory if needed.
func Open(dsn string) (*Store, error) {
	sqliteFile := !strings.HasPrefix(dsn, "postgres://") && !strings.HasPrefix(dsn, "postgresql://")
	dialect := postgres.Open(dsn)
	if sqliteFile {
		if err := os.MkdirAll(filepath.Dir(dsn), 0o700); err != nil {
			return nil, err
		}
		dialect = sqlite.Open("file:" + dsn + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	}
	db, err := gorm.Open(dialect, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return nil, err
	}
	s := &Store{db: db}
	if sqliteFile {
		sqlDB, err := db.DB()
		if err != nil {
			return nil, err
		}
		sqlDB.SetMaxOpenConns(1) // SQLite has one writer; serializing avoids SQLITE_BUSY
	}
	if err := db.AutoMigrate(&pipelineRow{}, &jobRow{}, &traceChunk{}, &Runner{}, &sessionRow{}, &reportRow{}, &Delivery{}, &ServerLog{}); err != nil {
		s.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if sqliteFile {
		// Job and runner tokens live here, so keep the file private.
		if err := os.Chmod(dsn, 0o600); err != nil {
			s.Close()
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) Close() error {
	sqlDB, err := s.db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}
