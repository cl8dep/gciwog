package coordinator_test

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/johannesboyne/gofakes3"
	"github.com/johannesboyne/gofakes3/backend/s3mem"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gciwog/internal/api"
	"gciwog/internal/artifacts"
	"gciwog/internal/auth"
	"gciwog/internal/coordinator"
	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
	"gciwog/internal/store"
	"github.com/gin-gonic/gin"
)

// fakeForge accepts any webhook as a push and records statuses.
type fakeForge struct {
	config     string
	files      map[string]string // "repo:path", for other repos
	open       []int             // open merge requests of every branch
	event      *forge.Event      // what the next webhook delivers; default a push to acme/app main
	mu         sync.Mutex
	statuses   []string
	releases   []forge.Release
	releaseErr error
	reads      int      // ReadFile calls
	scopes     []string // the credential scope of each Resolve
}

func (f *fakeForge) CreateRelease(_ forge.Event, r forge.Release) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.releaseErr != nil {
		return "", f.releaseErr
	}
	f.releases = append(f.releases, r)
	return "https://forge/releases/" + r.TagName, nil
}

func (f *fakeForge) ParseWebhook(r *http.Request) (*forge.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.event != nil {
		ev := *f.event
		return &ev, nil
	}
	return &forge.Event{Repo: "acme/app", Ref: "main", Sha: "abc123"}, nil
}

func (f *fakeForge) OpenMergeRequests(forge.Event) ([]int, error) { return f.open, nil }
func (f *fakeForge) ReadFile(ev forge.Event, path string) ([]byte, error) {
	f.mu.Lock()
	f.reads++
	f.mu.Unlock()
	if data, ok := f.files[ev.Repo+":"+path]; ok {
		return []byte(data), nil
	}
	if ev.Repo != "acme/app" || path != coordinator.ConfigPath {
		return nil, forge.ErrNotFound
	}
	return []byte(f.config), nil
}
func (f *fakeForge) ListFiles(forge.Event) ([]string, error) { return []string{".gitlab-ci.yml"}, nil }
func (f *fakeForge) ChangedFiles(forge.Event, string) ([]string, error) {
	return []string{"src/main.go"}, nil
}
func (f *fakeForge) Resolve(ev forge.Event) (forge.Event, error) {
	if ev.Ref == "missing" {
		return ev, errors.New("no such ref")
	}
	f.mu.Lock()
	f.scopes = append(f.scopes, ev.Scope)
	f.mu.Unlock()
	if ev.Ref == "" {
		ev.Ref = "main"
	}
	ev.Sha, ev.DefaultBranch = "fff999", "main"
	return ev, nil
}
func (f *fakeForge) CloneURL(forge.Event) (string, error) {
	return "https://example.com/acme/app.git", nil
}
func (f *fakeForge) SetStatus(_ forge.Event, st forge.Status) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses = append(f.statuses, st.Context+"="+st.State)
	return nil
}

type runner struct {
	t     *testing.T
	url   string
	token string
}

type takenJob struct {
	ID      int64                 `json:"id"`
	Token   string                `json:"token"`
	JobInfo struct{ Name string } `json:"job_info"`
	GitInfo struct {
		RepoURL          string   `json:"repo_url"`
		RefType          string   `json:"ref_type"`
		Refspecs         []string `json:"refspecs"`
		RepoObjectFormat string   `json:"repo_object_format"`
	} `json:"git_info"`
	Variables []struct {
		Key, Value          string
		Public, Masked, Raw bool
	} `json:"variables"`
	Dependencies []struct {
		ID            int64  `json:"id"`
		Token         string `json:"token"`
		ArtifactsFile struct {
			Filename string `json:"filename"`
		} `json:"artifacts_file"`
	} `json:"dependencies"`
}

// take asks for a job; it returns nil when there is none for this runner.
func (r runner) take() *takenJob {
	resp := r.do("POST", "/api/v4/jobs/request", "", []byte(`{"token":"`+r.token+`","info":{"version":"19.6.2","platform":"linux","architecture":"amd64","executor":"docker"}}`), nil)
	switch resp.StatusCode {
	case http.StatusNoContent:
		return nil
	case http.StatusCreated:
		var job takenJob
		json.NewDecoder(resp.Body).Decode(&job)
		return &job
	}
	r.t.Fatalf("request job: %d", resp.StatusCode)
	return nil
}

func (r runner) finish(j *takenJob, state string) {
	if resp := r.do("PUT", "/api/v4/jobs/"+itoa(j.ID), j.Token, []byte(`{"state":"`+state+`"}`), nil); resp.StatusCode != http.StatusOK {
		r.t.Fatalf("update: %d", resp.StatusCode)
	}
}

func (r runner) do(method, path, jobToken string, body []byte, hdr map[string]string) *http.Response {
	req, _ := http.NewRequest(method, r.url+path, bytes.NewReader(body))
	if jobToken != "" {
		req.Header.Set("JOB-TOKEN", jobToken)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	return resp
}

// run takes one job and finishes it with the given state, like gitlab-runner would.
func (r runner) run(state, log string) (name string) {
	job := r.take()
	if job == nil {
		r.t.Fatal("no job for the runner")
	}
	if job.GitInfo.RepoURL != "https://example.com/acme/app.git" {
		r.t.Fatalf("repo_url = %q", job.GitInfo.RepoURL)
	}
	id := "/api/v4/jobs/" + itoa(job.ID)
	resp := r.do("PATCH", id+"/trace", job.Token, []byte(log), map[string]string{"Content-Range": "0-" + itoa(int64(len(log)-1))})
	if resp.StatusCode != http.StatusAccepted || resp.Header.Get("Range") != "0-"+itoa(int64(len(log))) {
		r.t.Fatalf("trace: %d %s", resp.StatusCode, resp.Header.Get("Range"))
	}
	// A second patch from a wrong offset must be rejected with the current range.
	resp = r.do("PATCH", id+"/trace", job.Token, []byte("x"), map[string]string{"Content-Range": "0-0"})
	if resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		r.t.Fatalf("range mismatch: %d", resp.StatusCode)
	}
	if resp := r.do("PUT", id, "wrong", []byte(`{"state":"success"}`), nil); resp.StatusCode != http.StatusForbidden {
		r.t.Fatalf("wrong job token: %d", resp.StatusCode)
	}
	r.finish(job, state)
	return job.JobInfo.Name
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// getJSON reads an API response into v.
func getJSON(t *testing.T, url string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(get(t, url)), v); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, url string) string {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %d %s", url, resp.StatusCode, b)
	}
	return string(b)
}

// newServer starts a coordinator with its API on a fresh HTTP server. Closing the test closes both.
func newServer(t *testing.T, dbPath string, f *fakeForge) (*coordinator.Server, *httptest.Server) {
	t.Helper()
	return newServerWithLogin(t, dbPath, f, nil, nil)
}

// artifactStore replaces the disk store of the next server when set.
var artifactStore artifacts.Store

// fakeS3 starts an in-process S3 server holding the bucket and returns its URL.
func fakeS3(t *testing.T, bucket string) string {
	t.Helper()
	mem := s3mem.New()
	if err := mem.CreateBucket(bucket); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(gofakes3.New(mem).Server())
	t.Cleanup(ts.Close)
	return ts.URL
}

// wrapCanRead lets a test watch or replace the sign-in lookup of the next server.
var wrapCanRead func(func(string, string, string) bool) func(string, string, string) bool

// newServerWithLogin is newServer with people signing in through login; nil means local mode.
func newServerWithLogin(t *testing.T, dbPath string, f *fakeForge, login forge.Login, admins []string) (*coordinator.Server, *httptest.Server) { //nolint:unparam
	t.Helper()
	artifactsDir := filepath.Join(filepath.Dir(dbPath), "artifacts")
	if dsn := os.Getenv("GCIWOG_TEST_DATABASE"); dsn != "" {
		dbPath = dsn // a postgres URL; the caller empties it between tests
	}
	st, err := store.Open(dbPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	var logins map[string]forge.Login
	if login != nil {
		logins = map[string]forge.Login{"fake": login}
	}
	a := auth.New(logins, st, admins, "http://ci")
	opts := coordinator.Options{PublicURL: "http://ci", ArtifactsDir: artifactsDir, Forges: map[string]forge.Forge{"fake": f}, Store: st}
	opts.Artifacts = artifactStore
	if artifactStore == nil && os.Getenv("GCIWOG_TEST_ARTIFACTS") == "s3" { // run the whole suite against S3: a real endpoint if given, else the in-process fake
		cfg := artifacts.S3Config{Endpoint: os.Getenv("GCIWOG_TEST_S3_ENDPOINT"), Region: "us-east-1", Bucket: "test-bucket", Prefix: t.Name(), AccessKey: "minioadmin", SecretKey: "minioadmin", PathStyle: true}
		if cfg.Endpoint == "" {
			cfg.Endpoint = fakeS3(t, cfg.Bucket)
		}
		opts.Artifacts, err = artifacts.NewS3(cfg)
		if err != nil {
			t.Fatal(err)
		}
	}
	if a.Enabled() {
		opts.CanRead = a.CanRead
		if wrapCanRead != nil {
			opts.CanRead = wrapCanRead(a.CanRead)
		}
	}
	srv, err := coordinator.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	mux := gin.New()
	srv.Routes(mux)
	a.Routes(mux)
	api.Routes(mux, st, srv, a, nil, "dev")
	ts := httptest.NewServer(mux)
	t.Cleanup(func() { ts.Close(); srv.Close(); st.Close() })
	return srv, ts
}

func newRunner(t *testing.T, srv *coordinator.Server, tags []string, untagged bool) string {
	t.Helper()
	_, token, err := srv.CreateRunner("test", tags, untagged)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func waitReady(t *testing.T, srv *coordinator.Server, n int) {
	t.Helper()
	for i := 0; i < 200; i++ {
		ready := false
		srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) { ready = len(ps) == n && ps[n-1].Ready })
		if ready {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pipeline %d never became ready", n)
}

func TestPushRunsPipelineAndReportsStatuses(t *testing.T) {
	f := &fakeForge{config: `
stages: [build, test, deploy]
build: {stage: build, script: [make]}
test: {stage: test, script: [make test]}
deploy: {stage: deploy, script: [make deploy]}
`}
	srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), f)
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}

	if resp := r.do("POST", "/api/v4/jobs/request", "", []byte(`{"token":"nope"}`), nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bad runner token: %d", resp.StatusCode)
	}
	if resp := r.do("POST", "/hooks/fake", "", nil, nil); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("webhook: %d", resp.StatusCode)
	}

	waitReady(t, srv, 1)

	trace := "2026-12-04T17:15:59.561624Z 00O section_start:1:step_script\r\x1b[0K\n2026-12-04T17:15:59.6Z 01O hello from build\n2026-12-04T17:16:00Z 00O section_end:3:step_script\r\x1b[0K\n"
	if got := r.run("success", trace); got != "build" {
		t.Fatalf("first job = %s", got)
	}
	if got := r.run("failed", "boom\n"); got != "test" {
		t.Fatalf("second job = %s", got)
	}
	if j := r.take(); j != nil {
		t.Fatalf("deploy should be skipped, got %s", j.JobInfo.Name)
	}

	want := []string{
		"gciwog/build=pending", "gciwog/test=pending", "gciwog/deploy=pending",
		"gciwog/build=running", "gciwog/build=success",
		"gciwog/test=running", "gciwog/test=failed", "gciwog/deploy=skipped",
	}
	f.mu.Lock()
	got := slices.Clone(f.statuses)
	f.mu.Unlock()
	if !slices.Equal(got, want) {
		t.Fatalf("statuses:\n got %v\nwant %v", got, want)
	}

	var ps []api.Pipeline
	if getJSON(t, ts.URL+"/api/v1/pipelines", &ps); len(ps) != 1 || ps[0].Repo != "acme/app" || ps[0].Status != pipeline.Failed {
		t.Fatalf("pipelines: %+v", ps)
	}
	var p api.PipelineDetail
	getJSON(t, ts.URL+"/api/v1/pipelines/1", &p)
	if len(p.Jobs) != 3 || p.Jobs[0].ID != 3 || p.Jobs[0].Status != pipeline.Skipped {
		t.Fatalf("pipeline misses jobs: %+v", p.Jobs)
	}
	var tr api.Trace
	if getJSON(t, ts.URL+"/api/v1/jobs/1/trace", &tr); !strings.Contains(tr.Content, "hello from build") || !tr.Complete {
		t.Fatalf("job log: %+v", tr)
	}
}

func TestStateSurvivesRestartAndLogsExpire(t *testing.T) {
	db := filepath.Join(t.TempDir(), "ci.db")
	f := &fakeForge{config: "stages: [a, b]\nfirst: {stage: a, script: [x]}\nsecond: {stage: b, script: [y]}\n"}

	srv, ts := newServer(t, db, f)
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	r.run("success", "first log\n")
	ts.Close() // "restart": a new server reads the same database

	srv, ts = newServer(t, db, f)
	r = runner{t, ts.URL, r.token} // runners survive the restart too
	var trace string
	srv.Read(func(ps []*pipeline.Pipeline, jobs map[int64]*pipeline.Job) {
		if len(ps) != 1 || jobs[1].State != "success" || jobs[2].State != "pending" || jobs[1].Finished.IsZero() {
			t.Fatalf("state not restored: %+v %+v", jobs[1], jobs[2])
		}
		trace = string(jobs[1].Trace)
	})
	if trace != "first log\n" {
		t.Fatalf("log not restored: %q", trace)
	}
	if got := r.run("success", "second log\n"); got != "second" {
		t.Fatalf("pending job after restart = %q", got)
	}

	if err := srv.ExpireLogs(time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	var j api.JobDetail
	var tr api.Trace
	getJSON(t, ts.URL+"/api/v1/jobs/1", &j)
	if getJSON(t, ts.URL+"/api/v1/jobs/1/trace", &tr); !j.LogExpired || strings.Contains(tr.Content, "first log") {
		t.Fatalf("expired log still shown: %v %q", j.LogExpired, tr.Content)
	}
	ts.Close()

	srv, _ = newServer(t, db, f)
	srv.Read(func(_ []*pipeline.Pipeline, jobs map[int64]*pipeline.Job) {
		if !jobs[2].LogExpired || len(jobs[2].Trace) != 0 {
			t.Fatalf("expiry not persisted: %+v", jobs[2])
		}
	})
}

func TestRunnersTagsParallelStagesAndLostJobs(t *testing.T) {
	f := &fakeForge{config: `
stages: [build, test, deploy]
tagged: {stage: build, tags: [docker], script: [x]}
plain: {stage: build, script: [x]}
test: {stage: test, script: [x]}
deploy: {stage: deploy, script: [x]}
`}
	srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), f)
	docker := runner{t, ts.URL, newRunner(t, srv, []string{"docker", "linux"}, false)}
	general := runner{t, ts.URL, newRunner(t, srv, nil, true)}

	resp := docker.do("POST", "/api/v4/runners/verify", "", []byte(`{"token":"`+docker.token+`"}`), nil)
	var verified struct{ ID int64 }
	json.NewDecoder(resp.Body).Decode(&verified)
	if resp.StatusCode != http.StatusOK || verified.ID == 0 {
		t.Fatalf("verify: %d %+v", resp.StatusCode, verified)
	}

	docker.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)

	tagged := docker.take()
	if tagged == nil || tagged.JobInfo.Name != "tagged" || docker.take() != nil {
		t.Fatalf("docker runner takes only the tagged job: %+v", tagged)
	}
	plain := general.take() // same stage, so it runs in parallel
	if plain == nil || plain.JobInfo.Name != "plain" || general.take() != nil {
		t.Fatalf("untagged runner: %+v; test must wait for its stage", plain)
	}
	docker.finish(tagged, "failed")
	general.finish(plain, "success") // a failure does not stop its own stage
	if j := general.take(); j != nil {
		t.Fatalf("later stages are skipped after a failure, got %s", j.JobInfo.Name)
	}

	// A second pipeline whose job loses its runner.
	docker.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 2)
	lost := docker.take()
	srv.Read(func(_ []*pipeline.Pipeline, jobs map[int64]*pipeline.Job) {
		jobs[lost.ID].Seen = time.Now().Add(-coordinator.LostAfter - time.Second)
	})
	srv.FailLostJobs()
	srv.Read(func(_ []*pipeline.Pipeline, jobs map[int64]*pipeline.Job) {
		if j := jobs[lost.ID]; j.State != "failed" || j.FailureReason != "stuck_or_timeout_failure" {
			t.Fatalf("lost job: %s %s", j.State, j.FailureReason)
		}
	})

	var runners []api.Runner
	getJSON(t, ts.URL+"/api/v1/runners", &runners)
	if !slices.ContainsFunc(runners, func(r api.Runner) bool { return r.Version == "19.6.2" && slices.Contains(r.Tags, "docker") }) {
		t.Fatalf("runners: %+v", runners)
	}
	if resp := docker.do("DELETE", "/api/v4/runners", "", []byte(`{"token":"`+docker.token+`"}`), nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("unregister: %d", resp.StatusCode)
	}
	if resp := docker.do("POST", "/api/v4/jobs/request", "", []byte(`{"token":"`+docker.token+`"}`), nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("deleted runner: %d", resp.StatusCode)
	}
}

func TestNeedsAllowFailureManualAndArtifacts(t *testing.T) {
	f := &fakeForge{config: `
stages: [build, test, deploy]
build:
  stage: build
  script: [make]
  artifacts: {paths: [bin/]}
lint:
  stage: test
  needs: []
  script: [lint]
  allow_failure: true
unit:
  stage: test
  needs: [build]
  script: [test]
notify:
  stage: deploy
  when: on_failure
  script: [notify]
deploy:
  stage: deploy
  when: manual
  allow_failure: false
  script: [deploy]
`}
	srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), f)
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	status := func() (st string) {
		srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) { st = ps[0].Status() })
		return st
	}

	// needs: [] lets lint start next to build.
	build, lint := r.take(), r.take()
	if build == nil || lint == nil || build.JobInfo.Name != "build" || lint.JobInfo.Name != "lint" {
		t.Fatalf("build and lint should run together: %+v %+v", build, lint)
	}
	if r.take() != nil {
		t.Fatal("unit must wait for build")
	}
	r.finish(lint, "failed")

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "artifacts.zip")
	io.WriteString(fw, "zipdata")
	mw.Close()
	resp := r.do("POST", "/api/v4/jobs/"+itoa(build.ID)+"/artifacts?artifact_type=archive&artifact_format=zip&expire_in=1+week", build.Token,
		body.Bytes(), map[string]string{"Content-Type": mw.FormDataContentType()})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload: %d", resp.StatusCode)
	}
	r.finish(build, "success")

	unit := r.take()
	if unit == nil || unit.JobInfo.Name != "unit" || len(unit.Dependencies) != 1 || unit.Dependencies[0].ArtifactsFile.Filename != "artifacts.zip" {
		t.Fatalf("unit should get build's artifacts: %+v", unit)
	}
	dep := unit.Dependencies[0]
	if resp := r.do("GET", "/api/v4/jobs/"+itoa(dep.ID)+"/artifacts", "wrong", nil, nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("download with a wrong token: %d", resp.StatusCode)
	}
	resp = r.do("GET", "/api/v4/jobs/"+itoa(dep.ID)+"/artifacts", dep.Token, nil, nil)
	if b, _ := io.ReadAll(resp.Body); resp.StatusCode != http.StatusOK || string(b) != "zipdata" {
		t.Fatalf("download: %d %q", resp.StatusCode, b)
	}
	r.finish(unit, "success")

	// Nothing failed for real, so notify is skipped and deploy waits for a person.
	if j := r.take(); j != nil {
		t.Fatalf("deploy is manual, got %s", j.JobInfo.Name)
	}
	if st := status(); st != pipeline.Manual {
		t.Fatalf("pipeline should wait on the manual job: %s", st)
	}
	if err := srv.Play(5, nil); err != nil {
		t.Fatal(err)
	}
	if got := r.run("success", "deployed\n"); got != "deploy" {
		t.Fatalf("played job = %s", got)
	}
	if st := status(); st != pipeline.Success {
		t.Fatalf("an allowed failure should leave the pipeline passed: %s", st)
	}
	var built api.JobDetail
	if getJSON(t, ts.URL+"/api/v1/jobs/1", &built); len(built.Artifacts) == 0 || built.Artifacts[0].Type != "archive" {
		t.Fatalf("job misses its artifacts: %+v", built.Artifacts)
	}
	if b := get(t, ts.URL+"/api/v1/jobs/1/artifacts/archive"); b != "zipdata" {
		t.Fatalf("API download: %q", b)
	}

	f.mu.Lock()
	got := strings.Join(f.statuses, " ")
	f.mu.Unlock()
	for _, want := range []string{"gciwog/lint=success", "gciwog/notify=skipped", "gciwog/deploy=success"} {
		if !strings.Contains(got, want) {
			t.Errorf("statuses miss %s: %s", want, got)
		}
	}
}

func (j *takenJob) variable(key string) string {
	for _, v := range j.Variables {
		if v.Key == key {
			return v.Value
		}
	}
	return ""
}

func TestRetryChildAndMultiProjectPipelines(t *testing.T) {
	f := &fakeForge{config: `
stages: [build, test, deploy]
gen:
  stage: build
  script: [gen]
  artifacts: {paths: [child.yml]}
flaky:
  stage: build
  script: [x]
  retry: {max: 1, when: script_failure}
child:
  stage: test
  trigger:
    include: [{artifact: child.yml, job: gen}]
    strategy: depend
  variables: {FROM_PARENT: "yes"}
other:
  stage: deploy
  trigger: {project: acme/deployer}
`, files: map[string]string{"acme/deployer:.gitlab-ci.yml": "deploy-it: {script: [d]}\n"}}
	srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), f)
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)

	gen, flaky := r.take(), r.take()
	if gen == nil || flaky == nil || gen.JobInfo.Name != "gen" || flaky.JobInfo.Name != "flaky" {
		t.Fatalf("build jobs: %+v %+v", gen, flaky)
	}
	var zipped bytes.Buffer
	zw := zip.NewWriter(&zipped)
	w, _ := zw.Create("child.yml")
	io.WriteString(w, "child-job: {script: [echo $FROM_PARENT]}\n")
	zw.Close()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "artifacts.zip")
	fw.Write(zipped.Bytes())
	mw.Close()
	if resp := r.do("POST", "/api/v4/jobs/"+itoa(gen.ID)+"/artifacts", gen.Token, body.Bytes(), map[string]string{"Content-Type": mw.FormDataContentType()}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload: %d", resp.StatusCode)
	}
	r.finish(gen, "success")

	// script_failure is retried once, as a new job.
	r.do("PUT", "/api/v4/jobs/"+itoa(flaky.ID), flaky.Token, []byte(`{"state":"failed","failure_reason":"script_failure","exit_code":1}`), nil)
	again := r.take()
	if again == nil || again.JobInfo.Name != "flaky" || again.ID == flaky.ID {
		t.Fatalf("flaky should be retried: %+v", again)
	}
	r.finish(again, "success")

	// The child pipeline comes from gen's artifacts and gets the trigger's variables.
	waitReady(t, srv, 2)
	cj := r.take()
	if cj == nil || cj.JobInfo.Name != "child-job" || cj.variable("FROM_PARENT") != "yes" || cj.variable("CI_PIPELINE_SOURCE") != "parent_pipeline" {
		t.Fatalf("child job: %+v", cj)
	}
	r.finish(cj, "success")

	// strategy: depend passes the trigger job once the child passed; then the other project runs.
	waitReady(t, srv, 3)
	dj := r.take()
	if dj == nil || dj.JobInfo.Name != "deploy-it" || dj.variable("CI_PROJECT_PATH") != "acme/deployer" || dj.variable("CI_PIPELINE_SOURCE") != "pipeline" {
		t.Fatalf("multi-project job: %+v", dj)
	}
	r.finish(dj, "success")
	statuses := func() (out []string) {
		srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) {
			for _, p := range ps {
				out = append(out, p.Status())
			}
		})
		return out
	}
	if got := strings.Join(statuses(), ","); got != "success,success,success" {
		t.Fatalf("pipelines: %s", got)
	}

	// A retry by hand adds another attempt.
	if err := srv.Retry(again.ID, nil); err != nil {
		t.Fatal(err)
	}
	if j := r.take(); j == nil || j.JobInfo.Name != "flaky" {
		t.Fatalf("manual retry: %+v", j)
	} else {
		r.finish(j, "success")
	}
	if err := srv.Retry(flaky.ID, nil); err == nil {
		t.Fatal("a retried attempt cannot be retried again")
	}

	var parent api.PipelineDetail
	getJSON(t, ts.URL+"/api/v1/pipelines/1", &parent)
	var down []int64
	for _, j := range parent.Jobs {
		if j.Downstream != nil {
			down = append(down, j.Downstream.ID)
		}
	}
	if slices.Sort(down); !slices.Equal(down, []int64{2, 3}) {
		t.Fatalf("downstream pipelines: %v", down)
	}
	var retried api.JobDetail
	if getJSON(t, ts.URL+"/api/v1/jobs/"+itoa(flaky.ID), &retried); !retried.Retried || retried.LatestID == 0 {
		t.Fatalf("the job does not say it was retried: %+v", retried)
	}
	f.mu.Lock()
	got := strings.Join(f.statuses, " ")
	f.mu.Unlock()
	for _, want := range []string{"gciwog/flaky=failed", "gciwog/child/child-job=success", "gciwog/child=success", "gciwog/deploy-it=success"} {
		if !strings.Contains(got, want) {
			t.Errorf("statuses miss %s: %s", want, got)
		}
	}
}

func TestOpenModeAllowsAllRequests(t *testing.T) {
	_, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), &fakeForge{config: "a: {script: [x]}\n"})
	// Without OAuth, all requests are admin regardless of origin or proxy headers.
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/api/v1/runners", ""},
		{"GET", "/api/v1/pipelines", ""},
	} {
		req, _ := http.NewRequest(c.method, ts.URL+c.path, nil)
		req.Header.Set("X-Forwarded-For", "203.0.113.9")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s %s: got %d, want 200", c.method, c.path, resp.StatusCode)
		}
	}
}

// fakeLogin signs in whoever the code names.
type fakeLogin map[string]forge.User

func (fakeLogin) AuthURL(state, redirect string) string {
	return "https://forge.example/authorize?state=" + state + "&redirect=" + redirect
}

func (l fakeLogin) Login(code, _ string) (forge.User, error) {
	if u, ok := l[code]; ok {
		return u, nil
	}
	return forge.User{}, errors.New("bad code")
}

// browser is a client with cookies that does not follow redirects, so the test sees them.
func browser(t *testing.T) *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func send(t *testing.T, c *http.Client, method, url string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

// signIn goes through the forge login the way a browser does and returns the client with its session.
func signIn(t *testing.T, base, code string) *http.Client {
	t.Helper()
	c := browser(t)
	if resp, _ := send(t, c, "GET", base+"/api/v1/pipelines/1"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("not signed in: %d", resp.StatusCode)
	}
	resp, _ := send(t, c, "GET", base+"/auth/start?provider=fake&next=/pipelines/1")
	to, _ := url.Parse(resp.Header.Get("Location"))
	if to.Host != "forge.example" || to.Query().Get("redirect") != "http://ci/auth/callback" {
		t.Fatalf("start: %s", to)
	}
	resp, body := send(t, c, "GET", base+"/auth/callback?code="+code+"&state="+to.Query().Get("state"))
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/pipelines/1" {
		t.Fatalf("callback: %d %s %s", resp.StatusCode, resp.Header.Get("Location"), body)
	}
	return c
}

func TestSignInAndRepositoryAccess(t *testing.T) {
	login := fakeLogin{
		"ana":  {Login: "ana", Name: "Ana", Repos: map[string]forge.Access{"acme/app": forge.Read}},
		"bob":  {Login: "bob", Name: "Bob", Repos: map[string]forge.Access{"acme/app": forge.Write}},
		"root": {Login: "root", Name: "Root"},
		"eve":  {Login: "eve", Name: "Eve", Repos: map[string]forge.Access{"acme/other": forge.Write}},
		"zoe":  {Login: "zoe", Name: "Zoe", Repos: map[string]forge.Access{}},
	}
	f := &fakeForge{config: "build: {script: [x]}\ndeploy: {script: [y], when: manual}\n"}
	srv, ts := newServerWithLogin(t, filepath.Join(t.TempDir(), "ci.db"), f, login, []string{"root"})
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	j := r.take()
	r.finish(j, "success")
	deploy := itoa(j.ID + 1)

	// Nothing is shown before signing in, and a sign in that did not start here is refused.
	if resp, _ := send(t, browser(t), "GET", ts.URL+"/api/v1/jobs/"+itoa(j.ID)); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("job without a session: %d", resp.StatusCode)
	}
	if resp, _ := send(t, browser(t), "POST", ts.URL+"/api/v1/jobs/"+deploy+"/play"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("play without a session: %d", resp.StatusCode)
	}
	if resp, _ := send(t, browser(t), "GET", ts.URL+"/auth/callback?code=ana&state=forged"); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("callback without its state cookie: %d", resp.StatusCode)
	}

	// An account with no repository where the App is installed gets no session at all.
	zoe := browser(t)
	resp, _ := send(t, zoe, "GET", ts.URL+"/auth/start?provider=fake")
	to, _ := url.Parse(resp.Header.Get("Location"))
	if resp, body := send(t, zoe, "GET", ts.URL+"/auth/callback?code=zoe&state="+to.Query().Get("state")); resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "no access") {
		t.Fatalf("zoe signs in: %d %s", resp.StatusCode, body)
	}
	if resp, _ := send(t, zoe, "GET", ts.URL+"/api/v1/pipelines"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("zoe has a session: %d", resp.StatusCode)
	}

	ana := signIn(t, ts.URL, "ana")
	if _, body := send(t, ana, "GET", ts.URL+"/api/v1/user"); !strings.Contains(body, `"admin":false`) {
		t.Fatalf("ana: %s", body)
	}
	if _, body := send(t, ana, "GET", ts.URL+"/api/v1/pipelines/1"); !strings.Contains(body, `"can_write":false`) {
		t.Fatal("a reader cannot run jobs")
	}
	if resp, _ := send(t, ana, "GET", ts.URL+"/api/v1/jobs/"+itoa(j.ID)+"/artifacts/archive"); resp.StatusCode == http.StatusForbidden {
		t.Fatal("a reader may download artifacts")
	}
	for path, want := range map[string]int{"/jobs/" + deploy + "/play": 403, "/jobs/" + itoa(j.ID) + "/retry": 403, "/runners": 403} {
		if resp, _ := send(t, ana, "POST", ts.URL+"/api/v1"+path); resp.StatusCode != want {
			t.Errorf("ana POST %s: %d, want %d", path, resp.StatusCode, want)
		}
	}

	eve := signIn(t, ts.URL, "eve")
	if _, body := send(t, eve, "GET", ts.URL+"/api/v1/pipelines"); body != "[]" {
		t.Fatal("eve sees a pipeline of a repository she cannot read")
	}
	for _, path := range []string{"/pipelines/1", "/jobs/" + itoa(j.ID), "/jobs/" + itoa(j.ID) + "/artifacts/archive"} {
		if resp, _ := send(t, eve, "GET", ts.URL+"/api/v1"+path); resp.StatusCode != http.StatusNotFound {
			t.Errorf("eve GET %s: %d", path, resp.StatusCode)
		}
	}
	if resp, _ := send(t, eve, "POST", ts.URL+"/api/v1/jobs/"+deploy+"/play"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("eve play: %d", resp.StatusCode)
	}

	bob := signIn(t, ts.URL, "bob")
	if resp, _ := send(t, bob, "POST", ts.URL+"/api/v1/jobs/"+deploy+"/play"); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("a writer runs a manual job: %d", resp.StatusCode)
	}
	if resp, _ := send(t, bob, "GET", ts.URL+"/api/v1/runners"); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bob is no admin: %d", resp.StatusCode)
	}

	root := signIn(t, ts.URL, "root")
	if resp, body := send(t, root, "GET", ts.URL+"/api/v1/runners"); resp.StatusCode != 200 || !strings.Contains(body, `"test"`) {
		t.Fatalf("admin runners: %d", resp.StatusCode)
	}
	if _, body := send(t, root, "GET", ts.URL+"/api/v1/pipelines"); !strings.Contains(body, `"id":1`) {
		t.Fatal("admins see every pipeline")
	}

	// Signing out ends the session on the server, not only in the browser.
	cookies := ana.Jar.Cookies(must(url.Parse(ts.URL)))
	if resp, _ := send(t, ana, "POST", ts.URL+"/auth/logout"); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("logout: %d", resp.StatusCode)
	}
	stolen := browser(t)
	stolen.Jar.SetCookies(must(url.Parse(ts.URL)), cookies)
	if resp, _ := send(t, stolen, "GET", ts.URL+"/api/v1/pipelines/1"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("an old session cookie still works: %d", resp.StatusCode)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestMergeRequestPipeline(t *testing.T) {
	f := &fakeForge{config: `
plain: {script: [x]}
mr:
  script: [x]
  rules:
    - if: $CI_PIPELINE_SOURCE == "merge_request_event"
      changes: [src/**/*]
`, event: &forge.Event{Repo: "acme/app", Ref: "feature", Sha: "def456", MergeRequest: &forge.MergeRequest{IID: 3, Title: "Login", TargetBranch: "main", TargetSha: "aaa111", Labels: []string{"ui"}}}}
	srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), f)
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	j := r.take()
	if j == nil || j.JobInfo.Name != "mr" {
		t.Fatalf("merge request job: %+v", j)
	}
	for k, want := range map[string]string{"CI_PIPELINE_SOURCE": "merge_request_event", "CI_MERGE_REQUEST_IID": "3", "CI_MERGE_REQUEST_TARGET_BRANCH_NAME": "main",
		"CI_MERGE_REQUEST_SOURCE_BRANCH_NAME": "feature", "CI_MERGE_REQUEST_LABELS": "ui", "CI_COMMIT_REF_NAME": "feature", "CI_COMMIT_BRANCH": ""} {
		if got := j.variable(k); got != want {
			t.Errorf("%s=%q, want %q", k, got, want)
		}
	}
	if r.take() != nil {
		t.Fatal("a job without rules ran in a merge request pipeline")
	}
	r.finish(j, "success")
	f.mu.Lock()
	got := strings.Join(f.statuses, " ")
	f.mu.Unlock()
	if !strings.Contains(got, "gciwog-mr/mr=success") {
		t.Fatalf("statuses: %s", got)
	}
	var mr api.PipelineDetail
	if getJSON(t, ts.URL+"/api/v1/pipelines/1", &mr); mr.MergeRequest == nil || mr.MergeRequest.IID != 3 {
		t.Fatalf("the pipeline does not link the merge request: %+v", mr.MergeRequest)
	}

	// A push to a branch with open merge requests says so, for workflow rules.
	f.mu.Lock()
	f.event, f.open = &forge.Event{Repo: "acme/app", Ref: "feature", Sha: "def456"}, []int{3}
	f.mu.Unlock()
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 2)
	if j := r.take(); j == nil || j.JobInfo.Name != "plain" || j.variable("CI_OPEN_MERGE_REQUESTS") != "acme/app!3" || j.variable("CI_COMMIT_BRANCH") != "feature" {
		t.Fatalf("branch job: %+v", j)
	}
}

func TestCancelJobsAndPipelines(t *testing.T) {
	f := &fakeForge{config: `
stages: [build, test]
long: {stage: build, script: [sleep 600]}
quick: {stage: build, script: [x]}
after: {stage: test, script: [x]}
notify: {stage: test, script: [x], when: on_failure}
cleanup: {stage: test, script: [x], when: always}
`}
	srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), f)
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	long, quick := r.take(), r.take()
	r.finish(quick, "success")

	// Through the API, as someone on this machine (local mode).
	resp := r.do("POST", "/api/v1/jobs/"+itoa(long.ID)+"/cancel", "", nil, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("cancel: %d", resp.StatusCode)
	}
	state := func(id int64) (s string) {
		srv.Read(func(_ []*pipeline.Pipeline, jobs map[int64]*pipeline.Job) { s = jobs[id].State })
		return s
	}
	if got := state(long.ID); got != pipeline.Canceling {
		t.Fatalf("a running job waits for its runner: %s", got)
	}
	// The runner hears it on its next trace update, stops, and reports.
	resp = r.do("PATCH", "/api/v4/jobs/"+itoa(long.ID)+"/trace", long.Token, []byte("still going\n"), map[string]string{"Content-Range": "0-11"})
	if resp.StatusCode != http.StatusAccepted || resp.Header.Get("Job-Status") != "canceling" {
		t.Fatalf("trace while canceling: %d %q", resp.StatusCode, resp.Header.Get("Job-Status"))
	}
	r.do("PUT", "/api/v4/jobs/"+itoa(long.ID), long.Token, []byte(`{"state":"failed","failure_reason":"script_failure","exit_code":1}`), nil)
	if got := state(long.ID); got != pipeline.Canceled {
		t.Fatalf("after the runner stopped: %s", got)
	}
	// A cancel is no failure: on_success and on_failure jobs are skipped, always jobs run.
	c := r.take()
	if c == nil || c.JobInfo.Name != "cleanup" || r.take() != nil {
		t.Fatalf("after a cancel only cleanup runs: %+v", c)
	}
	r.finish(c, "success")
	var status string
	srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) { status = ps[0].Status() })
	if status != pipeline.Canceled {
		t.Fatalf("pipeline: %s", status)
	}
	if err := srv.Cancel(long.ID); err == nil {
		t.Fatal("a canceled job is canceled again")
	}

	// Cancelling a pipeline stops what is pending and running, and leaves manual jobs.
	f.mu.Lock()
	f.config = "a: {script: [x]}\nb: {script: [x]}\nm: {script: [x], when: manual}\n"
	f.mu.Unlock()
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 2)
	a := r.take()
	if resp := r.do("POST", "/api/v1/pipelines/2/cancel", "", nil, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("cancel pipeline: %d", resp.StatusCode)
	}
	if got := state(a.ID); got != pipeline.Canceling {
		t.Fatalf("running job: %s", got)
	}
	if got := state(a.ID + 1); got != pipeline.Canceled {
		t.Fatalf("pending job: %s", got)
	}
	if got := state(a.ID + 2); got != pipeline.Manual {
		t.Fatalf("manual job: %s", got)
	}
	if r.take() != nil {
		t.Fatal("a canceled job was handed to a runner")
	}
	r.finish(a, "success") // it ended before hearing of the cancel: still canceled
	if got := state(a.ID); got != pipeline.Canceled {
		t.Fatalf("finished while canceling: %s", got)
	}

	f.mu.Lock()
	got := strings.Join(f.statuses, " ")
	f.mu.Unlock()
	for _, want := range []string{"gciwog/long=canceling", "gciwog/long=canceled", "gciwog/after=skipped", "gciwog/b=canceled"} {
		if !strings.Contains(got, want) {
			t.Errorf("statuses miss %s: %s", want, got)
		}
	}
	var canceled api.JobDetail
	if getJSON(t, ts.URL+"/api/v1/jobs/"+itoa(long.ID), &canceled); canceled.Status != pipeline.Canceled {
		t.Fatalf("canceled job reads as %s", canceled.Status)
	}
}

func TestAutoCancelRedundantPipelines(t *testing.T) {
	f := &fakeForge{config: `
stages: [build, test]
lint: {stage: build, script: [x], interruptible: true}
slow: {stage: test, script: [x]}
`}
	srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), f)
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	statusOf := func(id int) (s string) {
		srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) { s = ps[id-1].Status() })
		return s
	}
	push := func(n int, sha string) {
		f.mu.Lock()
		f.event = &forge.Event{Repo: "acme/app", Ref: "main", Sha: sha}
		f.mu.Unlock()
		r.do("POST", "/hooks/fake", "", nil, nil)
		waitReady(t, srv, n)
	}

	// Conservative (the default): only interruptible jobs have started, so a new commit cancels it all.
	push(1, "aaa")
	lint := r.take()
	push(2, "bbb")
	if s := statusOf(1); s != pipeline.Running { // lint is canceling, waiting for its runner
		t.Fatalf("pipeline 1: %s", s)
	}
	r.finish(lint, "success")
	if s := statusOf(1); s != pipeline.Canceled {
		t.Fatalf("pipeline 1 after its runner stopped: %s", s)
	}

	// Once a job that must not be interrupted has started, the pipeline is left alone.
	lint2 := r.take() // pipeline 2
	r.finish(lint2, "success")
	slow := r.take()
	push(3, "ccc")
	if s := statusOf(2); s != pipeline.Running {
		t.Fatalf("pipeline 2 with a non-interruptible job running: %s", s)
	}
	r.finish(slow, "success")

	// on_new_commit: interruptible cancels only the interruptible jobs; on_job_failure: all stops the rest.
	f.mu.Lock()
	f.config = `
workflow:
  auto_cancel: {on_new_commit: interruptible, on_job_failure: all}
a: {script: [x], interruptible: true}
b: {script: [x]}
c: {script: [x]}
`
	f.mu.Unlock()
	for j := r.take(); j != nil; j = r.take() { // drain pipeline 3
		r.finish(j, "success")
	}
	push(4, "ddd")
	a := r.take()
	b := r.take()
	push(5, "eee")
	state := func(id int64) (s string) {
		srv.Read(func(_ []*pipeline.Pipeline, jobs map[int64]*pipeline.Job) { s = jobs[id].State })
		return s
	}
	if state(a.ID) != pipeline.Canceling || state(b.ID) != pipeline.Running {
		t.Fatalf("interruptible only: a=%s b=%s", state(a.ID), state(b.ID))
	}
	r.do("PUT", "/api/v4/jobs/"+itoa(b.ID), b.Token, []byte(`{"state":"failed","failure_reason":"script_failure","exit_code":1}`), nil)
	if s := state(b.ID + 1); s != pipeline.Canceled { // c, still pending
		t.Fatalf("on_job_failure: all left c %s", s)
	}
	if s := statusOf(5); s != pipeline.Pending {
		t.Fatalf("the newest pipeline is untouched: %s", s)
	}
}

// waitJob waits for job id to reach state and returns its log.
func waitJob(t *testing.T, srv *coordinator.Server, id int64, state string) string {
	t.Helper()
	for i := 0; i < 200; i++ {
		var got, trace string
		srv.Read(func(_ []*pipeline.Pipeline, jobs map[int64]*pipeline.Job) {
			got, trace = jobs[id].State, string(jobs[id].Trace)
		})
		if got == state {
			return trace
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("job %d never became %s", id, state)
	return ""
}

func TestRepoObjectFormat(t *testing.T) {
	for sha, want := range map[string]string{strings.Repeat("a", 40): "sha1", strings.Repeat("b", 64): "sha256"} {
		f := &fakeForge{config: "build:\n  script: [x]\n", event: &forge.Event{Repo: "acme/app", Ref: "main", Sha: sha}}
		srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), f)
		r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
		r.do("POST", "/hooks/fake", "", nil, nil)
		waitReady(t, srv, 1)
		j := r.take()
		if j == nil {
			t.Fatalf("sha of %d chars: no job", len(sha))
		}
		if j.GitInfo.RepoObjectFormat != want {
			t.Errorf("sha of %d chars: repo_object_format %q, want %q", len(sha), j.GitInfo.RepoObjectFormat, want)
		}
	}
}

func TestTagPipelinesAndReleases(t *testing.T) {
	f := &fakeForge{config: `
build:
  script: [x]
  rules: [{if: $CI_COMMIT_BRANCH}]
release:
  script: [x]
  rules: [{if: $CI_COMMIT_TAG}]
  release:
    tag_name: $CI_COMMIT_TAG
    name: Release $CI_COMMIT_TAG
    description: $CI_COMMIT_TAG_MESSAGE
`, event: &forge.Event{Repo: "acme/app", Ref: "v1.0", Tag: true, TagMessage: "First release", Sha: "abc123"}}
	srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), f)
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	j := r.take()
	if j == nil || j.JobInfo.Name != "release" {
		t.Fatalf("tag job: %+v", j)
	}
	if j.GitInfo.RefType != "tag" || !slices.Equal(j.GitInfo.Refspecs, []string{"+refs/tags/v1.0:refs/tags/v1.0"}) {
		t.Errorf("git info: %+v", j.GitInfo)
	}
	for k, want := range map[string]string{"CI_COMMIT_TAG": "v1.0", "CI_COMMIT_TAG_MESSAGE": "First release", "CI_COMMIT_REF_NAME": "v1.0", "CI_COMMIT_BRANCH": ""} {
		if got := j.variable(k); got != want {
			t.Errorf("%s=%q, want %q", k, got, want)
		}
	}
	r.finish(j, "success")
	if log := waitJob(t, srv, j.ID, pipeline.Success); !strings.Contains(log, "Created release v1.0: https://forge/releases/v1.0") {
		t.Fatalf("log: %q", log)
	}
	f.mu.Lock()
	got := f.releases
	f.mu.Unlock()
	if want := []forge.Release{{TagName: "v1.0", Name: "Release v1.0", Description: "First release"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("releases: %+v", got)
	}

	var tagged []api.Pipeline
	if getJSON(t, ts.URL+"/api/v1/pipelines?scope=tags", &tagged); len(tagged) != 1 || !tagged[0].Tag {
		t.Fatalf("tag pipelines: %+v", tagged)
	}

	// A failed release fails the job.
	f.mu.Lock()
	f.releaseErr = errors.New("already exists")
	f.mu.Unlock()
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 2)
	j = r.take()
	r.finish(j, "success")
	if log := waitJob(t, srv, j.ID, pipeline.Failed); !strings.Contains(log, "already exists") {
		t.Fatalf("log: %q", log)
	}

	// Without a forge that publishes releases, the release is skipped and the job passes.
	p := &pipeline.Pipeline{Event: forge.Event{Repo: "local", Ref: "v2", Tag: true, Sha: "def"}, Created: time.Now(), Ready: true, Source: "push"}
	cfg := must(pipeline.ParseConfig([]byte(f.config), &pipeline.Context{Vars: srv.Predefined(p)}))
	p.Apply(cfg)
	if err := srv.Add(p); err != nil {
		t.Fatal(err)
	}
	j = r.take()
	r.finish(j, "success")
	if log := waitJob(t, srv, j.ID, pipeline.Success); !strings.Contains(log, "Skipping release v2") {
		t.Fatalf("log: %q", log)
	}
}

func TestJobTokenLimits(t *testing.T) {
	f := &fakeForge{config: "build: {script: [make]}\n"}
	srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), f)
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	job := r.take()
	id := "/api/v4/jobs/" + itoa(job.ID)

	big := bytes.Repeat([]byte("x"), 8<<20+1)
	if resp := r.do("PATCH", id+"/trace", job.Token, big, map[string]string{"Content-Range": "0-" + itoa(int64(len(big)-1))}); resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("log upload over the limit: %d", resp.StatusCode)
	}
	r.finish(job, pipeline.Success)

	// A finished job's token no longer works.
	if resp := r.do("PATCH", id+"/trace", job.Token, []byte("late\n"), map[string]string{"Content-Range": "0-4"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("log after the job finished: %d", resp.StatusCode)
	}
	if resp := r.do("PUT", id, job.Token, []byte(`{"state":"failed"}`), nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("update after the job finished: %d", resp.StatusCode)
	}
	if resp := r.do("POST", id+"/artifacts", job.Token, nil, nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("artifacts after the job finished: %d", resp.StatusCode)
	}
}

// newKeyedServer is newServer with a secrets key, returning the store to seed scope data
// and its database file for tests that corrupt rows.
func newKeyedServer(t *testing.T, f *fakeForge) (*coordinator.Server, *httptest.Server, *store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "ci.db"), bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	srv, err := coordinator.New(coordinator.Options{PublicURL: "http://ci", ArtifactsDir: filepath.Join(dir, "artifacts"),
		Forges: map[string]forge.Forge{"fake": f}, Store: st})
	if err != nil {
		t.Fatal(err)
	}
	mux := gin.New()
	srv.Routes(mux)
	ts := httptest.NewServer(mux)
	t.Cleanup(func() { ts.Close(); srv.Close(); st.Close() })
	return srv, ts, st, filepath.Join(dir, "ci.db")
}

type payloadVar struct {
	values []string
	masked bool
}

func payloadVars(j *takenJob) map[string]payloadVar {
	out := map[string]payloadVar{}
	for _, kv := range j.Variables {
		pv := out[kv.Key]
		pv.values = append(pv.values, kv.Value)
		pv.masked = kv.Masked
		out[kv.Key] = pv
	}
	return out
}

// Use case: one push runs jobs in no environment, staging and production, plus a
// multi-project trigger. Variables and secrets overlap at forge, org and repo level,
// with and without environment scope. Each job must receive exactly its effective set.
func TestScopedVariablesAcrossPipelineJobs(t *testing.T) {
	f := &fakeForge{config: `
build: {script: [x], variables: {FROM_YAML: yaml, SHARED: yaml}}
deploy_staging: {script: [x], environment: staging}
deploy_prod: {script: [x], environment: {name: production, url: "https://example.com"}}
release:
  trigger: {project: acme/deployer}
  variables: {PASSED_DOWN: "yes"}
`, files: map[string]string{"acme/deployer:.gitlab-ci.yml": "deployer-job: {script: [d]}\n"}}
	srv, ts, st, _ := newKeyedServer(t, f)

	v := func(org, repo, env, key, value string) {
		t.Helper()
		if err := st.CreateScopeVar(&store.ScopeVar{Forge: "fake", Org: org, Repo: repo, Env: env, Key: key, Value: value}); err != nil {
			t.Fatal(err)
		}
	}
	sec := func(org, repo, env, key, value string) {
		t.Helper()
		if err := st.CreateScopeSecret(&store.ScopeSecret{Forge: "fake", Org: org, Repo: repo, Env: env, Key: key, Value: value}); err != nil {
			t.Fatal(err)
		}
	}
	// forge level
	v("", "", "", "TOKEN", "forge-public")
	v("", "", "", "SHARED", "forge")
	v("", "", "", "LEVEL", "forge")
	v("", "", "", "REGION", "forge")
	sec("", "", "", "DB_PASS", "forge-secret")
	// org level: a secret replaces a forge var
	v("acme", "", "", "LEVEL", "org")
	sec("acme", "", "", "REGION", "org-secret")
	// repo level, with environment scope
	v("acme", "app", "", "LEVEL", "app")
	v("acme", "app", "production", "LEVEL", "app-prod")
	v("acme", "app", "staging", "STAGING_ONLY", "s")
	v("acme", "app", "", "DB_PASS", "app-public-pass")       // a var replaces the forge secret...
	sec("acme", "app", "production", "DB_PASS", "prod-pass") // ...and a prod secret replaces that var
	sec("acme", "app", "", "TOKEN", "app-secret")
	// Same level: an all-env secret loses to a production var, even though secrets load after vars.
	sec("acme", "app", "", "API_KEY", "app-secret-key")
	v("acme", "app", "production", "API_KEY", "prod-public-key")
	v("acme", "deployer", "", "LEVEL", "deployer")
	// never reach acme/app or acme/deployer
	v("other", "app", "", "LEAK", "other-org")
	v("acme", "app2", "", "LEAK", "sibling-repo")
	if err := st.CreateScopeVar(&store.ScopeVar{Forge: "elsewhere", Key: "LEAK", Value: "other-forge"}); err != nil {
		t.Fatal(err)
	}

	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	if resp := r.do("POST", "/hooks/fake", "", nil, nil); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("webhook: %d", resp.StatusCode)
	}
	waitReady(t, srv, 2)
	jobs := map[string]map[string]payloadVar{}
	for j := r.take(); j != nil; j = r.take() {
		jobs[j.JobInfo.Name] = payloadVars(j)
	}
	if len(jobs) != 4 {
		t.Fatalf("jobs taken: %v", slices.Collect(maps.Keys(jobs)))
	}

	type want struct {
		value  string
		masked bool
	}
	expect := map[string]map[string]want{
		"build": {
			"TOKEN": {"app-secret", true}, "SHARED": {"forge", false}, "FROM_YAML": {"yaml", false},
			"LEVEL": {"app", false}, "REGION": {"org-secret", true}, "DB_PASS": {"app-public-pass", false},
		},
		"deploy_staging": {
			"LEVEL": {"app", false}, "STAGING_ONLY": {"s", false}, "DB_PASS": {"app-public-pass", false},
			"API_KEY":             {"app-secret-key", true},
			"CI_ENVIRONMENT_NAME": {"staging", false},
		},
		"deploy_prod": {
			"LEVEL": {"app-prod", false}, "DB_PASS": {"prod-pass", true}, "TOKEN": {"app-secret", true},
			"API_KEY":             {"prod-public-key", false},
			"CI_ENVIRONMENT_NAME": {"production", false},
		},
		"deployer-job": {
			"LEVEL": {"deployer", false}, "TOKEN": {"forge-public", false}, "REGION": {"org-secret", true},
			"DB_PASS": {"forge-secret", true}, "PASSED_DOWN": {"yes", false},
		},
	}
	for job, keys := range expect {
		got := jobs[job]
		for k, w := range keys {
			if pv := got[k]; len(pv.values) != 1 || pv.values[0] != w.value || pv.masked != w.masked {
				t.Errorf("%s: %s = %v masked=%v, want exactly %q masked=%v", job, k, pv.values, pv.masked, w.value, w.masked)
			}
		}
		for _, k := range []string{"LEAK"} {
			if _, ok := got[k]; ok {
				t.Errorf("%s: %s must not reach this job", job, k)
			}
		}
	}
	for _, job := range []string{"build", "deploy_prod", "deployer-job"} {
		if _, ok := jobs[job]["STAGING_ONLY"]; ok {
			t.Errorf("%s: STAGING_ONLY must only reach staging jobs", job)
		}
	}

	// The webhook registered the repos it saw, so they show up in the admin lists.
	repos, err := st.ListAllRepos()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, rp := range repos {
		names = append(names, rp.Org+"/"+rp.Name)
	}
	if !slices.Contains(names, "acme/app") {
		t.Errorf("registered repos: %v", names)
	}
}

// Use case: without a secret key and scope data, jobs still run.
func TestJobRunsWithoutSecretKey(t *testing.T) {
	f := &fakeForge{config: "job: {script: [x]}\n"}
	srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), f)
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	if j := r.take(); j == nil {
		t.Fatal("job must run without scope data or key")
	}
}

// Use case: a secret that stops decrypting while the server runs is logged, and the
// job still runs with its plain variables instead of failing to be handed out.
func TestCorruptedSecretAtJobTime(t *testing.T) {
	f := &fakeForge{config: "job: {script: [x]}\n"}
	srv, ts, st, dbPath := newKeyedServer(t, f)
	if err := st.CreateScopeVar(&store.ScopeVar{Forge: "fake", Key: "PLAIN", Value: "ok"}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateScopeSecret(&store.ScopeSecret{Forge: "fake", Key: "BROKEN", Value: "v"}); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("UPDATE scope_secrets SET encrypted_value = x'01'"); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	j := r.take()
	if j == nil {
		t.Fatal("job must still be handed out")
	}
	got := payloadVars(j)
	if got["PLAIN"].values == nil {
		t.Error("plain variables must still be injected")
	}
	if _, ok := got["BROKEN"]; ok {
		t.Error("an undecryptable secret must not be injected")
	}
}

// gciwog runner create and delete write to the store from another process.
func TestRunnersChangedByAnotherProcess(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ci.db")
	srv, ts := newServer(t, dbPath, &fakeForge{})
	if dsn := os.Getenv("GCIWOG_TEST_DATABASE"); dsn != "" {
		dbPath = dsn
	}
	other, err := store.Open(dbPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	rn, token, err := other.CreateRunner("cli", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	r := runner{t, ts.URL, token}
	verify := func() int {
		return r.do("POST", "/api/v4/runners/verify", "", []byte(`{"token":"`+token+`"}`), nil).StatusCode
	}
	if code := verify(); code != http.StatusOK {
		t.Fatalf("a runner created by another process: %d", code)
	}
	// A polling runner's contact reaches the store, which the runners page reads.
	before, _ := other.RunnerByToken(token)
	time.Sleep(5 * time.Millisecond)
	srv.AgeRunnerContacts()
	verify()
	if after, _ := other.RunnerByToken(token); !after.Contacted.After(before.Contacted) {
		t.Errorf("contact not saved: %v, then %v", before.Contacted, after.Contacted)
	}

	if err := other.DeleteRunner(rn.ID); err != nil {
		t.Fatal(err)
	}
	if code := verify(); code != http.StatusForbidden {
		t.Fatalf("a runner deleted by another process: %d", code)
	}
}

// gitlab-runner unregister right after an admin deleted the runner.
func TestUnregisterDeletedRunner(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ci.db")
	srv, ts := newServer(t, dbPath, &fakeForge{})
	if dsn := os.Getenv("GCIWOG_TEST_DATABASE"); dsn != "" {
		dbPath = dsn
	}
	other, err := store.Open(dbPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	_, token, err := srv.CreateRunner("gone", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	r := runner{t, ts.URL, token}
	body := []byte(`{"token":"` + token + `"}`)
	r.do("POST", "/api/v4/runners/verify", "", body, nil)
	rs, _ := other.Runners()
	if err := other.DeleteRunner(rs[0].ID); err != nil {
		t.Fatal(err)
	}
	if code := r.do("DELETE", "/api/v4/runners", "", body, nil).StatusCode; code != http.StatusNoContent {
		t.Errorf("unregister: %d", code)
	}
}

// A runner deleted while it runs a job: the job finishes with its job token, the runner is refused
// at once, and the next stage goes to another runner that can take it.
func TestDeleteBusyRunner(t *testing.T) {
	f := &fakeForge{config: `
stages: [first, second]
a: {stage: first, script: [x]}
b: {stage: second, script: [y]}
`}
	dbPath := filepath.Join(t.TempDir(), "ci.db")
	srv, ts := newServer(t, dbPath, f)
	if dsn := os.Getenv("GCIWOG_TEST_DATABASE"); dsn != "" {
		dbPath = dsn
	}
	other, err := store.Open(dbPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	busy, busyToken, err := srv.CreateRunner("busy", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	r1 := runner{t, ts.URL, busyToken}
	r2 := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r1.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)

	job := r1.take()
	if job == nil || job.JobInfo.Name != "a" {
		t.Fatalf("first job: %+v", job)
	}
	if running, err := other.RunningJobs(); err != nil || !slices.Equal(running[busy.ID], []int64{job.ID}) {
		t.Fatalf("running jobs: %v %v", running, err)
	}

	// A busy runner stops polling for jobs: its job's log counts as contact.
	before, _ := other.RunnerByToken(busyToken)
	time.Sleep(5 * time.Millisecond)
	srv.AgeRunnerContacts()
	log := "working\n"
	if resp := r1.do("PATCH", "/api/v4/jobs/"+itoa(job.ID)+"/trace", job.Token, []byte(log), map[string]string{"Content-Range": "0-" + itoa(int64(len(log)-1))}); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("trace: %d", resp.StatusCode)
	}
	if after, _ := other.RunnerByToken(busyToken); !after.Contacted.After(before.Contacted) {
		t.Errorf("contact from a job's log not saved: %v, then %v", before.Contacted, after.Contacted)
	}

	if err := srv.DeleteRunner(busy.ID); err != nil {
		t.Fatal(err)
	}
	if resp := r1.do("POST", "/api/v4/jobs/request", "", []byte(`{"token":"`+busyToken+`"}`), nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a deleted runner asking for a job: %d", resp.StatusCode)
	}
	r1.finish(job, "success")
	if next := r2.take(); next == nil || next.JobInfo.Name != "b" {
		t.Fatalf("the next stage on the other runner: %+v", next)
	}
}

func TestRunnerStorageErrors(t *testing.T) {
	srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), &fakeForge{})
	token := newRunner(t, srv, nil, true)
	r := runner{t, ts.URL, token}
	if err := srv.CloseStore(); err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"token":"` + token + `"}`)
	if code := r.do("POST", "/api/v4/runners/verify", "", body, nil).StatusCode; code != http.StatusInternalServerError {
		t.Errorf("verify with the store down: %d", code)
	}
	if code := r.do("DELETE", "/api/v4/runners", "", body, nil).StatusCode; code != http.StatusInternalServerError {
		t.Errorf("unregister with the store down: %d", code)
	}
}
