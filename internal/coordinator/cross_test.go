package coordinator_test

import (
	"archive/zip"
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gciwog/internal/coordinator"
	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
)

const crossParent = `
stages: [build, test]
make:
  stage: build
  script: [m]
  artifacts: {paths: [a.txt]}
bad:
  stage: build
  script: [b]
  allow_failure: true
kid:
  stage: test
  when: always
  trigger: {include: [{local: child.yml}], strategy: depend}
  variables: {PARENT_PIPELINE_ID: $CI_PIPELINE_ID}
`

func upload(r runner, j *takenJob, name string) {
	var zipped bytes.Buffer
	zw := zip.NewWriter(&zipped)
	w, _ := zw.Create(name)
	io.WriteString(w, "hello")
	zw.Close()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "artifacts.zip")
	fw.Write(zipped.Bytes())
	mw.Close()
	if resp := r.do("POST", "/api/v4/jobs/"+itoa(j.ID)+"/artifacts", j.Token, body.Bytes(), map[string]string{"Content-Type": mw.FormDataContentType()}); resp.StatusCode != http.StatusCreated {
		r.t.Fatalf("upload: %d", resp.StatusCode)
	}
}

type hier struct {
	t    *testing.T
	srv  *coordinator.Server
	f    *fakeForge
	r    runner
	make *takenJob
	bad  *takenJob
}

// startHier runs the parent's build stage (make succeeds with an artifact, bad fails), which starts the child pipeline.
func startHier(t *testing.T, parent, child string) *hier {
	f := &fakeForge{config: parent, files: map[string]string{"acme/app:child.yml": child, "acme/other:.gitlab-ci.yml": "x: {script: [x]}\n"}}
	srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), f)
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	h := &hier{t: t, srv: srv, f: f, r: r, make: r.take(), bad: r.take()}
	if h.make == nil || h.make.JobInfo.Name != "make" || h.bad == nil || h.bad.JobInfo.Name != "bad" {
		t.Fatalf("build jobs: %+v %+v", h.make, h.bad)
	}
	upload(r, h.make, "a.txt")
	r.finish(h.make, "success")
	r.finish(h.bad, "failed")
	return h
}

func (h *hier) state(pid int, job string) (state, reason string) {
	h.srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) {
		for _, p := range ps {
			if p.ID == int64(pid) && p.Job(job) != nil {
				state, reason = p.Job(job).State, p.Job(job).FailureReason
			}
		}
	})
	return
}

func (h *hier) waitState(pid int, job, want string) {
	h.t.Helper()
	for range 200 {
		if s, _ := h.state(pid, job); s == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	s, _ := h.state(pid, job)
	h.t.Fatalf("pipeline %d job %s: %q, want %q", pid, job, s, want)
}

func (h *hier) trace(id int64) string {
	var b strings.Builder
	h.srv.Read(func(_ []*pipeline.Pipeline, jobs map[int64]*pipeline.Job) { b.Write(jobs[id].Trace) })
	return b.String()
}

// childJob waits for the child pipeline and takes its job, nil when the job failed instead of starting.
func (h *hier) childJob() *takenJob {
	waitReady(h.t, h.srv, 2)
	return h.r.take()
}

func TestNeedsPipelineDownloadsParentArtifact(t *testing.T) {
	h := startHier(t, crossParent, "use: {script: [x], needs: [{pipeline: $PARENT_PIPELINE_ID, job: make}]}\n")
	use := h.childJob()
	if use == nil || len(use.Dependencies) != 1 || use.Dependencies[0].ID != h.make.ID {
		t.Fatalf("dependencies: %+v", use)
	}
	d := use.Dependencies[0]
	if resp := h.r.do("GET", "/api/v4/jobs/"+itoa(d.ID)+"/artifacts", d.Token, nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("download: %d", resp.StatusCode)
	}
	// The token reaches the jobs the child needs, not the rest of the parent.
	if resp := h.r.do("GET", "/api/v4/jobs/"+itoa(h.bad.ID)+"/artifacts", use.Token, nil, nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("job it does not need: %d", resp.StatusCode)
	}
	// Nor can the parent's jobs download what the child made.
	if resp := h.r.do("GET", "/api/v4/jobs/"+itoa(use.ID)+"/artifacts", h.make.Token, nil, nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("parent job token: %d", resp.StatusCode)
	}
}

func TestNeedsPipelineTokenOutsideHierarchy(t *testing.T) {
	h := startHier(t, crossParent, "use: {script: [x], needs: [{pipeline: $PARENT_PIPELINE_ID, job: make}]}\n")
	use := h.childJob()
	if use == nil {
		t.Fatal("child job did not start")
	}
	// Another repository's pipeline.
	h.f.mu.Lock()
	h.f.event = &forge.Event{Repo: "acme/other", Ref: "main", Sha: "def456"}
	h.f.mu.Unlock()
	h.r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, h.srv, 3)
	x := h.r.take()
	if x == nil || x.JobInfo.Name != "x" {
		t.Fatalf("other pipeline job: %+v", x)
	}
	if resp := h.r.do("GET", "/api/v4/jobs/"+itoa(h.make.ID)+"/artifacts", x.Token, nil, nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("other hierarchy: %d", resp.StatusCode)
	}
	// Another pipeline of the same repository.
	h.f.mu.Lock()
	h.f.event = nil
	h.f.mu.Unlock()
	h.r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, h.srv, 4)
	m := h.r.take()
	if m == nil || m.JobInfo.Name != "make" {
		t.Fatalf("unrelated pipeline job: %+v", m)
	}
	if resp := h.r.do("GET", "/api/v4/jobs/"+itoa(h.make.ID)+"/artifacts", m.Token, nil, nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("unrelated pipeline: %d", resp.StatusCode)
	}
}

func TestNeedsPipelineSibling(t *testing.T) {
	parent := `
stages: [build, one, two]
make:
  stage: build
  script: [m]
kid1:
  stage: one
  trigger: {include: [{local: child1.yml}], strategy: depend}
kid2:
  stage: two
  trigger: {include: [{local: child2.yml}]}
  variables: {SIBLING: "2"}
`
	f := &fakeForge{config: parent, files: map[string]string{
		"acme/app:child1.yml": "prod: {script: [p], artifacts: {paths: [a.txt]}}\n",
		"acme/app:child2.yml": "use: {script: [x], needs: [{pipeline: $SIBLING, job: prod}]}\n",
	}}
	srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), f)
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	r.finish(r.take(), "success")
	waitReady(t, srv, 2)
	prod := r.take()
	if prod == nil || prod.JobInfo.Name != "prod" {
		t.Fatalf("prod: %+v", prod)
	}
	upload(r, prod, "a.txt")
	r.finish(prod, "success")
	waitReady(t, srv, 3)
	use := r.take()
	if use == nil || len(use.Dependencies) != 1 || use.Dependencies[0].ID != prod.ID {
		t.Fatalf("sibling dependencies: %+v", use)
	}
	d := use.Dependencies[0]
	if resp := r.do("GET", "/api/v4/jobs/"+itoa(d.ID)+"/artifacts", d.Token, nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("download: %d", resp.StatusCode)
	}
}

func TestNeedsPipelineFailures(t *testing.T) {
	for _, c := range []struct {
		name, need string
		expire     bool
		wantState  string
		wantDeps   int
		wantMsg    string
	}{
		{"missing job", "{pipeline: $PARENT_PIPELINE_ID, job: nope}", false, "failed", 0, "no successfully finished job"},
		{"optional missing job", "{pipeline: $PARENT_PIPELINE_ID, job: nope, optional: true}", false, "running", 0, ""},
		{"failed job", "{pipeline: $PARENT_PIPELINE_ID, job: bad}", false, "failed", 0, "no successfully finished job"},
		{"expired artifacts", "{pipeline: $PARENT_PIPELINE_ID, job: make}", true, "failed", 0, "expired"},
		{"artifacts false", "{pipeline: $PARENT_PIPELINE_ID, job: make, artifacts: false}", false, "running", 0, ""},
		{"artifacts false and expired", "{pipeline: $PARENT_PIPELINE_ID, job: make, artifacts: false}", true, "running", 0, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := startHier(t, crossParent, "use: {script: [x], needs: ["+c.need+"]}\n")
			waitReady(t, h.srv, 2)
			if c.expire {
				h.srv.ExpireArtifacts(time.Now().Add(365 * 24 * time.Hour))
			}
			use := h.r.take()
			if state, _ := h.state(2, "use"); state != c.wantState {
				t.Fatalf("state %q, want %q", state, c.wantState)
			}
			if c.wantState == "running" {
				if use == nil || len(use.Dependencies) != c.wantDeps {
					t.Fatalf("job: %+v", use)
				}
				return
			}
			if use != nil {
				t.Fatalf("a failed job was handed out: %+v", use)
			}
			var id int64
			h.srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) { id = ps[1].Job("use").ID })
			if tr := h.trace(id); !strings.Contains(tr, c.wantMsg) {
				t.Fatalf("trace %q misses %q", tr, c.wantMsg)
			}
			if _, reason := h.state(2, "use"); reason != "missing_dependency_failure" {
				t.Fatalf("failure reason %q", reason)
			}
		})
	}
}

func TestNeedsPipelineRejected(t *testing.T) {
	t.Run("pipeline outside the hierarchy", func(t *testing.T) {
		h := startHier(t, crossParent, "use: {script: [x], needs: [{pipeline: 99, job: make}]}\n")
		h.waitState(1, "kid", "failed")
		if tr := h.trace(h.kidID()); !strings.Contains(tr, "not in the parent-child hierarchy") {
			t.Fatalf("trace: %q", tr)
		}
	})
	t.Run("not a pipeline id", func(t *testing.T) {
		h := startHier(t, crossParent, "use: {script: [x], needs: [{pipeline: $NOPE, job: make}]}\n")
		h.waitState(1, "kid", "failed")
		if tr := h.trace(h.kidID()); !strings.Contains(tr, "is not a pipeline ID") {
			t.Fatalf("trace: %q", tr)
		}
	})
	t.Run("top-level pipeline", func(t *testing.T) {
		f := &fakeForge{config: "a: {script: [x]}\nb: {script: [x], needs: [{pipeline: 1, job: a}]}\n"}
		srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), f)
		r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
		r.do("POST", "/hooks/fake", "", nil, nil)
		var msg string
		for range 200 {
			srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) {
				if len(ps) == 1 {
					msg = ps[0].Error
				}
			})
			if msg != "" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !strings.Contains(msg, "only for child pipelines") {
			t.Errorf("error: %q", msg)
		}
	})
}

func (h *hier) kidID() (id int64) {
	h.srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) { id = ps[0].Job("kid").ID })
	return
}

func TestNeedsPipelineDependenciesWin(t *testing.T) {
	h := startHier(t, crossParent, "use: {script: [x], dependencies: [], needs: [{pipeline: $PARENT_PIPELINE_ID, job: make}]}\n")
	if use := h.childJob(); use == nil || len(use.Dependencies) != 0 {
		t.Fatalf("job: %+v", use)
	}
}

func TestTriggerVariablesExpandOnlyWhatTheParentDefines(t *testing.T) {
	parent := `
kid:
  trigger: {include: [{local: child.yml}]}
  variables: {ID: $CI_PIPELINE_ID, ADMIN: $ADMIN_SECRET, DOLLARS: "a$$b", HOME_CMD: "echo $HOME"}
`
	f := &fakeForge{config: parent, files: map[string]string{"acme/app:child.yml": "use: {script: [x]}\n"}}
	srv, ts := newServer(t, filepath.Join(t.TempDir(), "ci.db"), f)
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 2)
	use := r.take()
	if use == nil {
		t.Fatal("no child job")
	}
	for k, want := range map[string]string{"ID": "1", "ADMIN": "$ADMIN_SECRET", "DOLLARS": "a$$b", "HOME_CMD": "echo $HOME"} {
		if got := use.variable(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}
