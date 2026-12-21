package coordinator_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gciwog/internal/artifacts"
	"gciwog/internal/coordinator"
	"gciwog/internal/pipeline"
	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"
)

// lockWatch fails the test when a delete runs while the server's lock is held.
type lockWatch struct {
	artifacts.Store
	t   *testing.T
	srv *coordinator.Server
}

func (l *lockWatch) Delete(job int64, typ string) error {
	if l.srv.MuHeld() {
		l.t.Error("Delete ran under the server lock")
	}
	return l.Store.Delete(job, typ)
}

func (l *lockWatch) DeleteJob(job int64) error {
	if l.srv.MuHeld() {
		l.t.Error("DeleteJob ran under the server lock")
	}
	return l.Store.DeleteJob(job)
}

func TestArtifactBackends(t *testing.T) {
	ctx := context.Background()
	for _, backend := range []string{"disk", "s3"} {
		t.Run(backend, func(t *testing.T) {
			var store artifacts.Store = artifacts.Disk{Dir: t.TempDir()}
			if backend == "s3" {
				s3, err := artifacts.NewS3(artifacts.S3Config{Endpoint: fakeS3(t, "test-bucket"), Region: "us-east-1", Bucket: "test-bucket", Prefix: "ci", AccessKey: "k", SecretKey: "s", PathStyle: true})
				if err != nil {
					t.Fatal(err)
				}
				store = s3
			}
			watch := &lockWatch{Store: store, t: t}
			artifactStore = watch
			defer func() { artifactStore = nil }()

			f := &fakeForge{config: "make:\n  script: [m]\n  artifacts: {paths: [a.txt]}\n"}
			srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), f)
			watch.srv = srv
			r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
			r.do("POST", "/hooks/fake", "", nil, nil)
			waitReady(t, srv, 1)
			j := r.take()
			if j == nil {
				t.Fatal("no job")
			}
			put := func(query string, content []byte) int {
				var body bytes.Buffer
				mw := multipart.NewWriter(&body)
				fw, _ := mw.CreateFormFile("file", "artifacts.zip")
				fw.Write(content)
				mw.Close()
				return r.do("POST", "/api/v4/jobs/"+itoa(j.ID)+"/artifacts"+query, j.Token, body.Bytes(), map[string]string{"Content-Type": mw.FormDataContentType()}).StatusCode
			}
			var zipped bytes.Buffer
			zw := zip.NewWriter(&zipped)
			w, _ := zw.Create("a.txt")
			io.WriteString(w, "hello")
			zw.Close()
			if c := put("", zipped.Bytes()); c != http.StatusCreated {
				t.Fatalf("upload archive: %d", c)
			}
			junit := `<testsuite tests="1"><testcase name="a" classname="b"/></testsuite>`
			if c := put("?artifact_type=junit&artifact_format=gzip&expire_in=1+hour", []byte(junit)); c != http.StatusCreated {
				t.Fatalf("upload junit: %d", c)
			}
			if got := get(t, ts.URL+"/api/v1/jobs/"+itoa(j.ID)+"/report/junit"); !strings.Contains(got, "a") {
				t.Errorf("report: %q", got)
			}

			// An oversize re-upload is refused and leaves the stored artifact alone.
			defer coordinator.SetMaxArtifactSize(100)()
			if c := put("", bytes.Repeat([]byte("x"), 1000)); c != http.StatusRequestEntityTooLarge {
				t.Fatalf("oversize upload: %d", c)
			}
			if got := get(t, ts.URL+"/api/v1/jobs/"+itoa(j.ID)+"/artifacts/archive"); got != zipped.String() {
				t.Errorf("archive after oversize re-upload: %d bytes, want %d", len(got), zipped.Len())
			}
			r.finish(j, "success")

			var p *pipeline.Pipeline
			srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) { p = ps[0] })
			if b, err := srv.ReadArtifactFile(p, "make", "a.txt"); err != nil || string(b) != "hello" {
				t.Errorf("include:artifact read = %q, %v", b, err)
			}

			srv.ExpireArtifacts(time.Now().Add(2 * time.Hour)) // only the junit report is due
			if _, _, err := store.Open(ctx, j.ID, "junit"); err == nil {
				t.Error("junit should be deleted")
			}
			if _, _, err := store.Open(ctx, j.ID, "archive"); err != nil {
				t.Errorf("archive must stay: %v", err)
			}
			if err := srv.ExpireLogs(time.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			if _, _, err := store.Open(ctx, j.ID, "archive"); err == nil {
				t.Error("archive should be deleted with the job's logs")
			}
		})
	}
}

// A store whose credentials are rejected after startup must answer uploads with a clear 500, not hang or panic.
func TestArtifactUploadWhenStorageRejects(t *testing.T) {
	mem := s3mem.New()
	mem.CreateBucket("test-bucket")
	good := gofakes3.New(mem).Server()
	var broken atomic.Bool
	s3srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken.Load() {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `<?xml version="1.0"?><Error><Code>SignatureDoesNotMatch</Code><Message>no</Message></Error>`)
			return
		}
		good.ServeHTTP(w, r)
	}))
	defer s3srv.Close()
	store, err := artifacts.NewS3(artifacts.S3Config{Endpoint: s3srv.URL, Region: "us-east-1", Bucket: "test-bucket", AccessKey: "k", SecretKey: "s", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	artifactStore = store
	defer func() { artifactStore = nil }()
	f := &fakeForge{config: "make:\n  script: [m]\n"}
	srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), f)
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	j := r.take()
	broken.Store(true)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "a.zip")
	fw.Write([]byte("data"))
	mw.Close()
	resp := r.do("POST", "/api/v4/jobs/"+itoa(j.ID)+"/artifacts", j.Token, body.Bytes(), map[string]string{"Content-Type": mw.FormDataContentType()})
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("upload with rejected credentials: %d", resp.StatusCode)
	}
}

type jobEnv struct {
	t   *testing.T
	srv *coordinator.Server
	ts  *httptest.Server
	r   runner
	j   *takenJob
}

// startJob runs one job on a server that keeps artifacts in store.
func startJob(t *testing.T, store artifacts.Store) *jobEnv {
	artifactStore = store
	t.Cleanup(func() { artifactStore = nil })
	f := &fakeForge{config: "make:\n  script: [m]\n  artifacts: {paths: [a.txt]}\n"}
	srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), f)
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	j := r.take()
	if j == nil {
		t.Fatal("no job")
	}
	return &jobEnv{t, srv, ts, r, j}
}

func (e *jobEnv) put(typ string, content []byte) int {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "f.bin")
	fw.Write(content)
	mw.Close()
	return e.r.do("POST", "/api/v4/jobs/"+itoa(e.j.ID)+"/artifacts?artifact_type="+typ+"&expire_in=1+hour", e.j.Token, body.Bytes(), map[string]string{"Content-Type": mw.FormDataContentType()}).StatusCode
}

// hookStore runs hooks around the real store's deletes.
type hookStore struct {
	artifacts.Store
	beforeDelete    func()
	failDeleteJobs  int
	deleteJobCalled int
}

func (h *hookStore) Delete(job int64, typ string) error {
	if h.beforeDelete != nil {
		h.beforeDelete()
	}
	return h.Store.Delete(job, typ)
}

func (h *hookStore) DeleteJob(job int64) error {
	h.deleteJobCalled++
	if h.failDeleteJobs > 0 {
		h.failDeleteJobs--
		return errors.New("storage unavailable")
	}
	return h.Store.DeleteJob(job)
}

func TestExpireLogsRetriesFailedArtifactDeletes(t *testing.T) {
	disk := artifacts.Disk{Dir: t.TempDir()}
	h := &hookStore{Store: disk, failDeleteJobs: 1}
	e := startJob(t, h)
	if c := e.put("archive", []byte("data")); c != http.StatusCreated {
		t.Fatalf("upload: %d", c)
	}
	e.r.finish(e.j, "success")
	cutoff := time.Now().Add(time.Hour)
	e.srv.ExpireLogs(cutoff)
	if _, _, err := disk.Open(context.Background(), e.j.ID, "archive"); err != nil {
		t.Fatalf("the failed delete should leave the object: %v", err)
	}
	e.srv.ExpireLogs(cutoff) // the logs are already expired; the sweep must still retry the objects
	if _, _, err := disk.Open(context.Background(), e.j.ID, "archive"); err == nil {
		t.Error("the retry should delete the object")
	}
	e.srv.ExpireLogs(cutoff)
	if h.deleteJobCalled != 2 {
		t.Errorf("DeleteJob called %d times, want 2 (a job without artifacts is not retried)", h.deleteJobCalled)
	}
}

func TestExpireArtifactsKeepsAReupload(t *testing.T) {
	disk := artifacts.Disk{Dir: t.TempDir()}
	h := &hookStore{Store: disk}
	e := startJob(t, h)
	if c := e.put("archive", []byte("old")); c != http.StatusCreated {
		t.Fatalf("upload: %d", c)
	}
	uploaded := make(chan int, 1)
	h.beforeDelete = func() { // a re-upload arrives while the expiry deletes the old one
		h.beforeDelete = nil
		go func() { uploaded <- e.put("archive", []byte("fresh")) }()
		time.Sleep(200 * time.Millisecond)
	}
	e.srv.ExpireArtifacts(time.Now().Add(2 * time.Hour))
	if c := <-uploaded; c != http.StatusCreated {
		t.Fatalf("re-upload: %d", c)
	}
	if got := get(t, e.ts.URL+"/api/v1/jobs/"+itoa(e.j.ID)+"/artifacts/archive"); got != "fresh" {
		t.Errorf("download after expiry and re-upload = %q, want the fresh upload", got)
	}
}

func TestOversizeUploadAbortsMultipartOnS3(t *testing.T) {
	url := fakeS3(t, "test-bucket")
	st, err := artifacts.NewS3(artifacts.S3Config{Endpoint: url, Bucket: "test-bucket", AccessKey: "k", SecretKey: "s", PathStyle: true})
	if err != nil {
		t.Fatal(err)
	}
	e := startJob(t, st)
	defer coordinator.SetMaxArtifactSize(17 << 20)() // just above one 16 MiB part
	if c := e.put("archive", bytes.Repeat([]byte("x"), 20<<20)); c != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize upload: %d", c)
	}
	if got := get(t, url+"/test-bucket?uploads"); strings.Contains(got, "<UploadId>") {
		t.Errorf("incomplete multipart upload remains: %s", got)
	}
	if _, _, err := st.Open(context.Background(), e.j.ID, "archive"); err == nil {
		t.Error("the refused upload left an object")
	}
}
