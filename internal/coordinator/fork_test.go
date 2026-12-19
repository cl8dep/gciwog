package coordinator_test

import (
	"bytes"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"gciwog/internal/api"
	"gciwog/internal/auth"
	"gciwog/internal/coordinator"
	"gciwog/internal/forge"
	"gciwog/internal/pipeline"
	"gciwog/internal/store"
)

func forkEvent() *forge.Event {
	return &forge.Event{Repo: "acme/app", Ref: "patch-1", Sha: "f0f0f0", Fork: "mallory/app",
		MergeRequest: &forge.MergeRequest{IID: 7, Title: "Fix typo", TargetBranch: "main", TargetSha: "aaa111"}}
}

// pipelineStatus waits until pipeline id exists and returns its status and job count.
func pipelineStatus(t *testing.T, srv *coordinator.Server, id int64) (string, int, string) {
	t.Helper()
	for range 200 {
		var status, approval string
		n := -1
		srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) {
			for _, p := range ps {
				if p.ID == id {
					status, n, approval = p.Status(), len(p.Jobs), p.Approval
				}
			}
		})
		if n >= 0 {
			return status, n, approval
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pipeline %d never appeared", id)
	return "", 0, ""
}

// waitStatus waits for the forge to get a commit status, which is sent in the background.
func waitStatus(t *testing.T, f *fakeForge, want string) {
	t.Helper()
	for range 200 {
		f.mu.Lock()
		ok := slices.Contains(f.statuses, want)
		f.mu.Unlock()
		if ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	t.Errorf("no status %s: %v", want, f.statuses)
}

// Use case: an outside contributor opens a pull request from a fork. By default nothing runs; with the
// approval policy the pipeline waits, reads nothing from the fork, and runs with the secrets once a
// maintainer approves it.
func TestForkApproval(t *testing.T) {
	f := &fakeForge{config: "variables: {SHARED: x}\ntest: {script: [x], rules: [{if: $CI_PIPELINE_SOURCE == \"merge_request_event\"}]}\n", event: forkEvent()}
	srv, ts, st, _ := newKeyedServer(t, f)
	if err := st.CreateScopeSecret(&store.ScopeSecret{Forge: "fake", Org: "acme", Key: "TOKEN", Value: "s3cret"}); err != nil {
		t.Fatal(err)
	}
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}

	// The default policy is never: the delivery is accepted and nothing is created.
	r.do("POST", "/hooks/fake", "", nil, nil)
	time.Sleep(100 * time.Millisecond)
	srv.Read(func(ps []*pipeline.Pipeline, _ map[int64]*pipeline.Job) {
		if len(ps) != 0 {
			t.Errorf("never policy created %d pipelines", len(ps))
		}
	})

	// The forge allows approval, the organization overrides it to never, and the repository back to approval.
	for _, p := range [][3]string{{"", "", store.ForkApproval}, {"acme", "", store.ForkNever}, {"acme", "app", store.ForkApproval}} {
		if err := st.SetForkPolicy("fake", p[0], p[1], p[2]); err != nil {
			t.Fatal(err)
		}
	}
	f.mu.Lock()
	reads := f.reads
	f.mu.Unlock()
	r.do("POST", "/hooks/fake", "", nil, nil)
	status, jobs, approval := pipelineStatus(t, srv, 1)
	if status != pipeline.Manual || jobs != 0 || approval != pipeline.Waiting {
		t.Fatalf("waiting pipeline: status %s, %d jobs, approval %q", status, jobs, approval)
	}
	f.mu.Lock()
	if f.reads != reads {
		t.Errorf("the fork's files were read before approval")
	}
	f.mu.Unlock()
	waitStatus(t, f, "gciwog-mr=pending")
	if r.take() != nil {
		t.Fatal("a job ran before approval")
	}

	if err := srv.Approve(1); err != nil {
		t.Fatal(err)
	}
	if err := srv.Approve(1); err == nil {
		t.Error("a second approval went through")
	}
	waitReady(t, srv, 1)
	j := r.take()
	if j == nil {
		t.Fatal("no job after approval")
	}
	if !slices.Equal(j.GitInfo.Refspecs, []string{"+refs/pull/7/head:refs/remotes/origin/patch-1"}) {
		t.Errorf("refspecs: %v", j.GitInfo.Refspecs)
	}
	for k, want := range map[string]string{"TOKEN": "s3cret", "SHARED": "x", "CI_MERGE_REQUEST_SOURCE_PROJECT_PATH": "mallory/app", "CI_MERGE_REQUEST_PROJECT_PATH": "acme/app"} {
		if got := j.variable(k); got != want {
			t.Errorf("%s=%q, want %q", k, got, want)
		}
	}
	waitStatus(t, f, "gciwog-mr=success") // the waiting status is cleared

	// Restarting keeps the approval and the fork.
	var reloaded *pipeline.Pipeline
	ps, _, _ := st.Pipelines(store.PipelineFilter{Limit: 1})
	if len(ps) == 1 {
		reloaded = ps[0]
	}
	if reloaded == nil || reloaded.Approval != pipeline.Approved || reloaded.Event.Fork != "mallory/app" || len(reloaded.Jobs) != 1 {
		t.Errorf("stored pipeline: %+v", reloaded)
	}
}

// Use case: a repository without secrets lets forks run at once. They get no admin values and cannot
// start other projects' pipelines, since nobody reviewed the code.
func TestForkAlways(t *testing.T) {
	f := &fakeForge{config: "test: {script: [x], rules: [{when: always}]}\ndeploy: {trigger: acme/infra, rules: [{when: always}]}\n",
		event: forkEvent(), files: map[string]string{"acme/infra:.gitlab-ci.yml": "job: {script: [x]}\n"}}
	srv, ts, st, _ := newKeyedServer(t, f)
	st.SetForkPolicy("fake", "acme", "", store.ForkAlways)
	if err := st.CreateScopeSecret(&store.ScopeSecret{Forge: "fake", Key: "TOKEN", Value: "s3cret"}); err != nil {
		t.Fatal(err)
	}
	st.CreateScopeVar(&store.ScopeVar{Forge: "fake", Key: "ADMIN_VAR", Value: "v"})
	r := runner{t, ts.URL, newRunner(t, srv, nil, true)}
	r.do("POST", "/hooks/fake", "", nil, nil)
	waitReady(t, srv, 1)
	j := r.take()
	if j == nil {
		t.Fatal("no job")
	}
	if j.variable("TOKEN") != "" || j.variable("ADMIN_VAR") != "" {
		t.Error("an unapproved fork got admin values")
	}
	var trigger *pipeline.Job
	for range 200 {
		srv.Read(func(_ []*pipeline.Pipeline, jobs map[int64]*pipeline.Job) {
			for _, x := range jobs {
				if x.Name == "deploy" && x.State == pipeline.Failed {
					trigger = x
				}
			}
		})
		if trigger != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if trigger == nil || !strings.Contains(string(trigger.Trace), "cannot start other projects") {
		t.Errorf("trigger:project from an unapproved fork: %+v", trigger)
	}
	if err := srv.Approve(1); err == nil {
		t.Error("a pipeline that did not wait was approved")
	}
}

// Use case: only people who can push approve, and admins set the policy per forge, organization and repository.
func TestForkAPI(t *testing.T) {
	f := &fakeForge{config: "test: {script: [x], rules: [{when: always}]}\n", event: forkEvent()}
	srv, ts, st, _ := newKeyedServer(t, f)
	st.SetForkPolicy("fake", "", "", store.ForkApproval)
	r := runner{t, ts.URL, ""}
	r.do("POST", "/hooks/fake", "", nil, nil)
	pipelineStatus(t, srv, 1)

	a := auth.New(nil, st, nil, "http://ci") // local mode: admin
	rt := gin.New()
	api.Routes(rt, st, srv, a, nil, "dev")
	do := func(method, path, body string) int {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, req)
		return w.Code
	}
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{"PUT", "/api/v1/fork-policy?forge=fake&org=acme", `{"policy":"sometimes"}`, 400},
		{"PUT", "/api/v1/fork-policy?forge=fake&repo=app", `{"policy":"never"}`, 400},
		{"PUT", "/api/v1/fork-policy?forge=fake&org=acme", `{"policy":"always"}`, 204},
		{"PUT", "/api/v1/fork-policy?forge=fake&org=acme&repo=app", `{"policy":""}`, 204},
		{"POST", "/api/v1/pipelines/1/approve", "", 204},
		{"POST", "/api/v1/pipelines/1/approve", "", 409},
	} {
		if got := do(c.method, c.path, c.body); got != c.want {
			t.Errorf("%s %s %s: %d, want %d", c.method, c.path, c.body, got, c.want)
		}
	}
	for path, want := range map[string]string{
		"forge=fake":                   `{"policy":"approval","inherited":"never"}`,
		"forge=fake&org=acme":          `{"policy":"always","inherited":"approval"}`,
		"forge=fake&org=acme&repo=app": `{"policy":"","inherited":"always"}`, // what the settings page shows
	} {
		req := httptest.NewRequest("GET", "/api/v1/fork-policy?"+path, nil)
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, req)
		if got := strings.TrimSpace(w.Body.String()); w.Code != 200 || got != want {
			t.Errorf("GET %s: %d %s, want %s", path, w.Code, got, want)
		}
	}
}

// Use case: a maintainer approves a fork whose .gitlab-ci.yml has no job for merge requests. Nothing
// runs, and the pull request is not marked failed, as GitLab would have made no pipeline at all.
func TestForkApprovedNothingToRun(t *testing.T) {
	f := &fakeForge{config: "test: {script: [x]}\n", event: forkEvent()} // no rules: branch pipelines only
	srv, ts, st, _ := newKeyedServer(t, f)
	st.SetForkPolicy("fake", "", "", store.ForkApproval)
	runner{t, ts.URL, ""}.do("POST", "/hooks/fake", "", nil, nil)
	pipelineStatus(t, srv, 1)
	if err := srv.Approve(1); err != nil {
		t.Fatal(err)
	}
	if status, jobs, approval := pipelineStatus(t, srv, 1); status != pipeline.Skipped || jobs != 0 || approval != pipeline.Approved {
		t.Errorf("pipeline: %s, %d jobs, approval %q", status, jobs, approval)
	}
	waitStatus(t, f, "gciwog-mr=skipped")
}
