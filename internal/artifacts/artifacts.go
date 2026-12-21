// Package artifacts stores the files jobs upload, on disk or in S3-compatible object storage.
//
// To add a storage engine:
//  1. Implement Store (see disk.go and s3.go).
//  2. Register it: call Register("<id>", factory) from an init() in the engine's file.
//  3. Configure it: set artifacts.backend to the id and put the engine's settings under
//     artifacts.<id> in gciwog.yaml; the factory decodes that block with DecodeStrict and owns its env fallbacks.
//
// Run the shared conformance suite from the engine's tests: storetest.Run(t, newStore).
package artifacts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"gopkg.in/yaml.v3"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Store keeps one object per job and artifact type.
type Store interface {
	// Put streams r into the object, replacing any existing one, and returns the bytes stored.
	Put(ctx context.Context, job int64, typ string, r io.Reader) (int64, error)
	// Open returns the object; an io.ReadSeeker result lets callers serve ranges. A missing object is fs.ErrNotExist.
	Open(ctx context.Context, job int64, typ string) (io.ReadCloser, int64, error)
	// Delete removes one object; a missing one is not an error.
	Delete(job int64, typ string) error
	// DeleteJob removes every object of a job.
	DeleteJob(job int64) error
}

// TypePattern is what an artifact type must match; it keeps types from escaping a job's directory or key.
var TypePattern = regexp.MustCompile(`^[a-z_]+$`)

func checkType(typ string) error {
	if !TypePattern.MatchString(typ) {
		return fmt.Errorf("bad artifact type %q", typ)
	}
	return nil
}

// Disk keeps objects as <dir>/<job id>/<type>.
type Disk struct{ Dir string }

func (d Disk) jobDir(job int64) string { return filepath.Join(d.Dir, strconv.FormatInt(job, 10)) }

// path is the file of a type, checked to stay inside the job's directory.
func (d Disk) path(job int64, typ string) (string, error) {
	if err := checkType(typ); err != nil {
		return "", err
	}
	dir := d.jobDir(job)
	p := filepath.Join(dir, typ)
	if rel, err := filepath.Rel(dir, p); err != nil || strings.HasPrefix(rel, "..") || rel != typ {
		return "", fmt.Errorf("bad artifact type %q", typ)
	}
	return p, nil
}

func (d Disk) Put(_ context.Context, job int64, typ string, r io.Reader) (int64, error) {
	dest, err := d.path(job, typ)
	if err != nil {
		return 0, err
	}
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
		err = os.Rename(tmp.Name(), dest)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return 0, err
	}
	return n, nil
}

func (d Disk) Open(_ context.Context, job int64, typ string) (io.ReadCloser, int64, error) {
	p, err := d.path(job, typ)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(p)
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

func (d Disk) Delete(job int64, typ string) error {
	p, err := d.path(job, typ)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (d Disk) DeleteJob(job int64) error { return os.RemoveAll(d.jobDir(job)) }

// Factory builds a Store from the engine's own block of artifacts.<id> (nil when absent) and artifacts_dir.
type Factory func(dir string, block *yaml.Node) (Store, error)

var factories = map[string]Factory{}

// Register makes an engine selectable by id. It is called from init, so ids are fixed at build time.
func Register(id string, f Factory) { factories[id] = f }

// IDs lists the registered engines.
func IDs() []string {
	ids := make([]string, 0, len(factories))
	for id := range factories {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// New builds the engine id ("" means disk), failing with the list of known ids when it is not registered.
func New(id, dir string, blocks map[string]yaml.Node) (Store, error) {
	if id == "" {
		id = "disk"
	}
	f := factories[id]
	if f == nil {
		return nil, fmt.Errorf("unknown artifacts backend %q, registered: %s", id, strings.Join(IDs(), ", "))
	}
	var block *yaml.Node
	if n, ok := blocks[id]; ok {
		block = &n
	}
	return f(dir, block)
}

// DecodeStrict decodes a settings block into v, rejecting unknown keys like the rest of gciwog.yaml.
func DecodeStrict(block *yaml.Node, v any) error {
	if block == nil {
		return nil
	}
	raw, err := yaml.Marshal(block)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func init() {
	Register("disk", func(dir string, block *yaml.Node) (Store, error) {
		var c struct {
			Dir string `yaml:"dir"` // overrides artifacts_dir
		}
		if err := DecodeStrict(block, &c); err != nil {
			return nil, fmt.Errorf("artifacts.disk: %w", err)
		}
		if c.Dir != "" {
			dir = c.Dir
		}
		return Disk{Dir: dir}, nil
	})
}
