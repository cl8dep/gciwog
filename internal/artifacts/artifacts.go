// Package artifacts stores the files jobs upload, on disk or in S3-compatible object storage.
package artifacts

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Store keeps one object per job and artifact type.
type Store interface {
	// Put streams r into the object, replacing any existing one, and returns the bytes stored.
	Put(job int64, typ string, r io.Reader) (int64, error)
	// Open returns the object; an io.ReadSeeker result lets callers serve ranges. A missing object is fs.ErrNotExist.
	Open(job int64, typ string) (io.ReadCloser, int64, error)
	// List returns the artifact types stored for a job.
	List(job int64) ([]string, error)
	// Delete removes one object; a missing one is not an error.
	Delete(job int64, typ string) error
	// DeleteJob removes every object of a job.
	DeleteJob(job int64) error
}

// Disk keeps objects as <dir>/<job id>/<type>.
type Disk struct{ Dir string }

func (d Disk) jobDir(job int64) string { return filepath.Join(d.Dir, strconv.FormatInt(job, 10)) }

func (d Disk) Put(job int64, typ string, r io.Reader) (int64, error) {
	dir := d.jobDir(job)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(tmp, r)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(dir, typ))
	}
	if err != nil {
		os.Remove(tmp.Name())
		return 0, err
	}
	return n, nil
}

func (d Disk) Open(job int64, typ string) (io.ReadCloser, int64, error) {
	f, err := os.Open(filepath.Join(d.jobDir(job), typ))
	if err != nil {
		return nil, 0, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, info.Size(), nil
}

func (d Disk) List(job int64) ([]string, error) {
	es, err := os.ReadDir(d.jobDir(job))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var types []string
	for _, e := range es {
		if !strings.HasPrefix(e.Name(), ".upload-") {
			types = append(types, e.Name())
		}
	}
	return types, err
}

func (d Disk) Delete(job int64, typ string) error {
	if err := os.Remove(filepath.Join(d.jobDir(job), typ)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (d Disk) DeleteJob(job int64) error { return os.RemoveAll(d.jobDir(job)) }
