package artifacts_test

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"gciwog/internal/artifacts"
	"gciwog/internal/artifacts/storetest"

	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"
	"gopkg.in/yaml.v3"
)

// memStore is a throwaway engine proving that implementing Store and registering it is enough.
type memStore struct {
	mu sync.Mutex
	m  map[string][]byte
}

func key(job int64, typ string) string { return strconv.FormatInt(job, 10) + "/" + typ }

func (s *memStore) Put(_ context.Context, job int64, typ string, r io.Reader) (int64, error) {
	if !artifacts.TypePattern.MatchString(typ) {
		return 0, fs.ErrInvalid
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[key(job, typ)] = b
	return int64(len(b)), nil
}

func (s *memStore) Open(_ context.Context, job int64, typ string) (io.ReadCloser, int64, error) {
	if !artifacts.TypePattern.MatchString(typ) {
		return nil, 0, fs.ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.m[key(job, typ)]
	if !ok {
		return nil, 0, fs.ErrNotExist
	}
	return io.NopCloser(bytes.NewReader(b)), int64(len(b)), nil
}

func (s *memStore) Delete(job int64, typ string) error {
	if !artifacts.TypePattern.MatchString(typ) {
		return fs.ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, key(job, typ))
	return nil
}

func (s *memStore) DeleteJob(job int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.m {
		if strings.HasPrefix(k, strconv.FormatInt(job, 10)+"/") {
			delete(s.m, k)
		}
	}
	return nil
}

func init() {
	artifacts.Register("mem-test", func(string, *yaml.Node) (artifacts.Store, error) {
		return &memStore{m: map[string][]byte{}}, nil
	})
}

func TestDiskConformance(t *testing.T) {
	storetest.Run(t, func(t *testing.T) artifacts.Store { return artifacts.Disk{Dir: t.TempDir()} })
}

func TestS3Conformance(t *testing.T) {
	storetest.Run(t, func(t *testing.T) artifacts.Store {
		mem := s3mem.New()
		mem.CreateBucket("bkt")
		ts := httptest.NewServer(gofakes3.New(mem).Server())
		t.Cleanup(ts.Close)
		st, err := artifacts.NewS3(artifacts.S3Config{Endpoint: ts.URL, Bucket: "bkt", Prefix: "ci/", AccessKey: "k", SecretKey: "s", PathStyle: true})
		if err != nil {
			t.Fatal(err)
		}
		return st
	})
}

func TestRegisteredEngineConformance(t *testing.T) {
	storetest.Run(t, func(t *testing.T) artifacts.Store {
		st, err := artifacts.New("mem-test", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		return st
	})
}

func TestNewByID(t *testing.T) {
	if _, err := artifacts.New("nope", "", nil); err == nil || !strings.Contains(err.Error(), "disk, mem-test, s3") {
		t.Errorf("unknown id: %v", err)
	}
	st, err := artifacts.New("", t.TempDir(), nil)
	if _, ok := st.(artifacts.Disk); !ok || err != nil {
		t.Errorf("default engine = %T, %v", st, err)
	}
	var n yaml.Node
	yaml.Unmarshal([]byte("bucket: b\nbogus: 1\n"), &n)
	if _, err := artifacts.New("s3", "", map[string]yaml.Node{"s3": *n.Content[0]}); err == nil {
		t.Error("an unknown s3 key must fail")
	}
}
